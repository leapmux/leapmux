//! Deterministic in-memory `FakeBackend` (`--fake`) for cross-platform Rust unit,
//! Go Worker integration, and Playwright E2E testing without real displays or OS prompts.
//!
//! The control hooks simulate a protected state, the loss of the session authority, the return of
//! the authorized desktop, and an interruption. A test calls them directly, or writes their
//! commands to the control file. The synthetic desktop also holds a password manager, which is an
//! ordinary application, and a password field in each window. The action log beside the control
//! file lists the performed actions.
//!
//! A scene (`fake_scene`) replaces the synthetic desktop for a picture of the documentation.

use std::collections::{BTreeMap, BTreeSet};
use std::io::Write;
use std::sync::Arc;
use std::time::Instant;

use serde_json::json;

use crate::backend::{
    unix_time_us, BackendError, BackendEvent, Execution, Inspection, Job, PlatformBackend,
    RecognitionRequest, HOST_OS, STOP_SHORTCUT_PRESSED,
};
use crate::diff::{compute_action_diff, RgbaFrame};
use crate::fake_scene::{Scene, SceneElement, SceneState};
use crate::flow::EncodeDecision;
use crate::held_inputs::{HeldInputs, SharedInput};
use crate::inspect::{self, ElementSearch, FoundElements};
use crate::macos_permissions::{control_help, ControlAccess};
use crate::platform::action::{
    self, Action, AppVerb, Button, KeyPhase, Modifier, Operation, Place, PointerKind, Target,
    WindowChange,
};
use crate::platform::pictures::{describe, jpeg_frame};
use crate::platform::recording::DecodePacing;
use crate::platform::tracked_input::{InputPort, TrackedInput};
use crate::proto::leapmux::computer_ipc::v1::{
    DecodeRecordingFramesRequest, DecodeRecordingFramesResponse, ExecuteActionRequest,
    ExecuteActionResponse, HitTestRequest, HitTestResponse, InspectRequest, MediaFeedbackPush,
    ReleaseHeldInputsResponse, StartRecordingEncoderRequest, StartSessionRequest,
    StartSessionResponse, StopRecordingEncoderRequest, StopSessionRequest, TranscodeFrameRequest,
    TranscodeFrameResponse, UpdateOverlayRequest, UpdateStreamConfigRequest,
};
use crate::proto::leapmux::v1::{
    computer_action, computer_input, inspect_computer_request::Query,
    inspect_computer_response::Result as InspectResult, media_packet, ComputerAction,
    ComputerActionEffect, ComputerActionEffectStatus, ComputerApp, ComputerAppList,
    ComputerAvailability, ComputerBlockedReason, ComputerDisplay, ComputerDisplayList,
    ComputerInput, ComputerKeyInput, ComputerPick, ComputerPolicyMode, ComputerRect,
    ComputerScreenshot, ComputerSessionMode, ComputerSnapshot, ComputerWindow, ComputerWindowList,
    MediaCodec, MediaRecordedStill, MediaStillPatch, MediaVideoFrame, StillImageFormat,
};
use crate::recognition::recognize;
use crate::runner::Meanwhile;
use crate::session::{
    CapturePermit, InputPermit, InterruptionChange, RecordedPicture, SessionCore,
};
use crate::shots::{click_point, Element, RefSource, ShotRing};
use crate::stop::{ReleaseAtStop, StopSignal};

/// Minimal valid 1x1 JPEG image bytes for deterministic fake screenshots and frames.
const FAKE_JPEG_1X1: &[u8] = &[
    0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0x00, 0x01, 0x01, 0x01, 0x00, 0x48,
    0x00, 0x48, 0x00, 0x00, 0xFF, 0xDB, 0x00, 0x43, 0x00, 0x08, 0x06, 0x06, 0x07, 0x06, 0x05, 0x08,
    0x07, 0x07, 0x07, 0x09, 0x09, 0x08, 0x0A, 0x0C, 0x14, 0x0D, 0x0C, 0x0B, 0x0B, 0x0C, 0x19, 0x12,
    0x13, 0x0F, 0x14, 0x1D, 0x1A, 0x1F, 0x1E, 0x1D, 0x1A, 0x1C, 0x1C, 0x20, 0x24, 0x2E, 0x27, 0x20,
    0x22, 0x2C, 0x23, 0x1C, 0x1C, 0x28, 0x37, 0x29, 0x2C, 0x30, 0x31, 0x34, 0x34, 0x34, 0x1F, 0x27,
    0x39, 0x3D, 0x38, 0x32, 0x3C, 0x2E, 0x33, 0x34, 0x32, 0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x01,
    0x00, 0x01, 0x01, 0x01, 0x11, 0x00, 0xFF, 0xC4, 0x00, 0x14, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xFF, 0xC4, 0x00, 0x14,
    0x10, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x00, 0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00, 0x3F, 0xFF, 0xD9,
];

/// Minimal valid 1x1 PNG image bytes for deterministic fake screenshots and lossless patches.
const FAKE_PNG_1X1: &[u8] = &[
    0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
    0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
    0x89, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x60, 0xF8, 0xCF, 0xC0,
    0x00, 0x00, 0x03, 0x02, 0x01, 0x00, 0x99, 0x9B, 0x3B, 0x94, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
    0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
];

/// The size of the first display, in the units of the desktop.
const DESKTOP_SIZE: (f64, f64) = (1280.0, 800.0);

/// The text of each password field. No reply may hold it.
const PASSWORD_VALUE: &str = "fake-password-value";

/// Why the system gives no picture during an interruption of the control file.
const INTERRUPTED: &str =
    "The system shows its separate screen. LeapMux has no picture of it, and continues after it";

#[derive(Clone, Debug)]
struct FakeWindow {
    window_id: String,
    app_id: String,
    app_name: String,
    pid: i32,
    title: String,
    display_id: String,
    bounds: ComputerRect,
    focused: bool,
}

#[derive(Clone, Debug)]
struct FakeAxNode {
    app_id: String,
    app_name: String,
    role: String,
    name: String,
    value: String,
    is_password: bool,
    bounds: ComputerRect,
}

/// The input of the synthetic desktop, which accepts each event. The code of a key is its name.
struct FakePort;

impl InputPort for FakePort {
    type Code = String;

    const FAILED_PRESS_CAN_ARRIVE: bool = false;

    fn key_code(&mut self, key: &str) -> Option<String> {
        Some(key.into())
    }

    fn send_key(&mut self, _: &String, _down: bool, _: &HeldInputs<String>) -> bool {
        true
    }

    fn send_pointer(
        &mut self,
        _point: (f64, f64),
        _: Button,
        _down: Option<bool>,
        _: &HeldInputs<String>,
    ) -> bool {
        true
    }
}

struct FakeSession {
    core: SessionCore,
    mode: ComputerSessionMode,
    active_display_id: String,
    held: SharedInput<String>,
    /// `None` for a virtual desktop.
    _release_at_stop: Option<ReleaseAtStop>,
    framebuffer: RgbaFrame,
    scene: Option<Arc<Scene>>,
    /// True after the first click on a scene.
    shows_scene_change: bool,
    active_recording_id: Option<String>,
    recording_seq: u64,
    queued_action: Option<ExecuteActionRequest>,
    action_count: u64,
}

impl FakeSession {
    fn new(
        core: SessionCore,
        mode: ComputerSessionMode,
        display_id: String,
        held: SharedInput<String>,
        release_at_stop: Option<ReleaseAtStop>,
        scene: Option<Arc<Scene>>,
    ) -> Self {
        // The changed part of a scene needs a finer picture than the one of the synthetic desktop.
        let (width, height) = if scene.is_some() {
            (320, 200)
        } else {
            (64, 48)
        };
        Self {
            core,
            mode,
            active_display_id: display_id,
            held,
            _release_at_stop: release_at_stop,
            framebuffer: RgbaFrame::solid(width, height, [245, 242, 235, 255]),
            scene,
            shows_scene_change: false,
            active_recording_id: None,
            recording_seq: 0,
            queued_action: None,
            action_count: 0,
        }
    }

    /// Performs an action on the synthetic desktop, which changes its picture.
    fn perform(
        &mut self,
        permit: &InputPermit,
        operation: &Operation<Place>,
    ) -> Result<(), BackendError> {
        permit.check()?;
        if operation.is_pointer_input() {
            self.core.note_pointer(Instant::now());
        }
        let mut input = TrackedInput {
            port: FakePort,
            held: &self.held,
            permit,
        };
        let is_done = match operation {
            Operation::Key {
                phase,
                key,
                modifiers,
            } => input.key_action(*phase, key, modifiers.clone()),
            Operation::Pointer {
                kind,
                target,
                end,
                button,
                modifiers,
            } => {
                let end = end.as_ref().map(|end| end.point);
                input.pointer_action(*kind, target.point, end, *button, modifiers.clone())
            }
            _ => true,
        };
        action::require_dispatched(permit, is_done)?;
        self.action_count += 1;
        let shade = ((self.action_count * 37) % 200) as u8;
        let (x, y, width, height) = match &self.scene {
            None => (8, 8, 16, 12),
            Some(scene) => {
                let is_click = matches!(
                    operation,
                    Operation::Pointer {
                        kind: PointerKind::Click(_),
                        ..
                    }
                );
                if !is_click || self.shows_scene_change {
                    return Ok(());
                }
                self.shows_scene_change = true;
                let scale = f64::from(self.framebuffer.width) / DESKTOP_SIZE.0;
                let pixels = |units: f64| (units * scale).round() as u32;
                let change = &scene.change;
                (
                    pixels(change.x),
                    pixels(change.y),
                    pixels(change.width),
                    pixels(change.height),
                )
            }
        };
        self.framebuffer
            .fill_rect(x, y, width, height, [shade, 120, 200, 255]);
        Ok(())
    }

    /// The state of the scene that the desktop shows now, when it shows a scene.
    fn scene_state(&self) -> Option<&SceneState> {
        self.scene.as_ref().map(|scene| {
            if self.shows_scene_change {
                &scene.after
            } else {
                &scene.before
            }
        })
    }

    /// Captures the synthetic desktop, and returns the display of the picture.
    fn capture<'a>(
        &self,
        _: CapturePermit,
        displays: &'a [ComputerDisplay],
    ) -> &'a ComputerDisplay {
        displays
            .iter()
            .find(|display| display.display_id == self.active_display_id)
            .unwrap_or(&displays[0])
    }

    /// Sends the next picture of the recording, when one runs.
    fn record(&mut self, display: &ComputerDisplay, events: &mut Vec<BackendEvent>) {
        let Some(recording_id) = &self.active_recording_id else {
            return;
        };
        self.recording_seq += 1;
        let (synthetic, color) = fake_recording_video(self.recording_seq % 2 == 0);
        let encoded = self
            .scene_state()
            .map_or(synthetic, |state| state.recorded.clone());
        let captured_unix_us = unix_time_us();
        let video = MediaVideoFrame {
            display_id: String::new(),
            captured_unix_us,
            ..describe(display, encoded, self.recording_seq)
        };
        let picture = RecordedPicture {
            captured_unix_us,
            video: Some(video),
            still_jpeg: encode_rgb_jpeg(&RgbaFrame::solid(16, 16, color)),
        };
        self.core.emit_recording(events, recording_id, picture);
    }

    fn pause(
        &mut self,
        events: &mut Vec<BackendEvent>,
        reason: ComputerBlockedReason,
        message: &str,
    ) {
        if !self.core.can_pause() {
            return;
        }
        self.held.lock().release_all(|_| true);
        self.active_recording_id = None;
        self.core.pause(events, reason, message);
    }
}

/// Deterministic in-memory companion backend for tests and E2E runs.
pub struct FakeBackend {
    stop: StopSignal,
    displays: Vec<ComputerDisplay>,
    windows: Vec<FakeWindow>,
    ax_nodes: Vec<FakeAxNode>,
    scene: Option<Arc<Scene>>,
    panic_hotkey: crate::backend::PanicHotkey,
    sessions: BTreeMap<String, FakeSession>,
    pending_events: Vec<BackendEvent>,
    transcode_seq: u64,
    /// The size of the first picture of each Browser recording.
    recorded_streams: BTreeMap<String, (i32, i32)>,
    clipboard_text: String,
    /// The tabs whose next start the stop shortcut ends at once.
    stops_next_start: BTreeSet<String>,
    /// The tabs whose system gives no picture now, also before their start.
    interrupted_tabs: BTreeSet<String>,
    control_file: Option<std::path::PathBuf>,
    control_file_offset: usize,
}

#[cfg(test)]
impl Default for FakeBackend {
    fn default() -> Self {
        Self::new(StopSignal::new())
    }
}

impl FakeBackend {
    /// Replaces the synthetic desktop with the one of a scene.
    #[must_use]
    pub fn with_scene(mut self, scene: Scene) -> Self {
        self.windows = vec![FakeWindow {
            window_id: "win-scene".into(),
            app_id: scene.app_id.clone(),
            app_name: scene.app_name.clone(),
            pid: 4201,
            title: scene.title.clone(),
            display_id: self.displays[0].display_id.clone(),
            bounds: scene.window,
            focused: true,
        }];
        let node = |element: &SceneElement| FakeAxNode {
            app_id: scene.app_id.clone(),
            app_name: scene.app_name.clone(),
            role: element.role.clone(),
            name: element.name.clone(),
            value: String::new(),
            is_password: false,
            bounds: element.bounds,
        };
        self.ax_nodes = scene.elements.iter().map(node).collect();
        self.scene = Some(Arc::new(scene));
        self
    }

    #[must_use]
    pub fn with_control_file(mut self, path: std::path::PathBuf) -> Self {
        self.control_file = Some(path);
        self.control_file_offset = 0;
        self
    }

    /// Appends the line of a performed action to the file `<control file>.actions`, so that an E2E
    /// test sees what reached the desktop.
    fn log_action(&self, line: &serde_json::Value) -> Result<(), BackendError> {
        let Some(control_file) = &self.control_file else {
            return Ok(());
        };
        let line = format!("{line}\n");
        let mut path = control_file.clone().into_os_string();
        path.push(".actions");
        // One write for the complete line, because the test reads the file at any time.
        std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(path)
            .and_then(|mut file| file.write_all(line.as_bytes()))
            .map_err(|error| {
                BackendError::unavailable(format!("the action log cannot be written: {error}"))
            })
    }

    fn poll_control_file(&mut self, media_ready: bool) {
        let Some(path) = self.control_file.clone() else {
            return;
        };
        let Ok(raw) = std::fs::read_to_string(&path) else {
            return;
        };
        if raw.len() < self.control_file_offset {
            self.control_file_offset = 0;
        }
        let slice = &raw[self.control_file_offset..];
        let Some(last_nl) = slice.rfind('\n') else {
            return;
        };
        let complete = &slice[..last_nl];
        self.control_file_offset += last_nl + 1;
        for line in complete.lines() {
            let trimmed = line.trim();
            if trimmed.is_empty() {
                continue;
            }
            let mut parts = trimmed.splitn(2, ' ');
            let cmd = parts.next().unwrap_or_default();
            let target = parts.next().unwrap_or_default().trim();
            let tab_ids: Vec<String> = if target.is_empty() || target == "*" {
                self.sessions.keys().cloned().collect()
            } else {
                vec![target.to_string()]
            };
            for tab_id in tab_ids {
                match cmd {
                    // The local user presses the stop shortcut, which ends each physical session.
                    "stop_shortcut" => self.press_stop_shortcut(),
                    "recover" => self.recover_authority(&tab_id),
                    // The press comes during the next start of the tab. The start succeeds, and the
                    // Worker gets the event of the pause before the reply to the start.
                    "stop_next_start" => {
                        self.stops_next_start.insert(tab_id);
                    }
                    // The system takes the picture away from the tab until `end_interruption`,
                    // also over a new start.
                    "interrupt" => {
                        self.interrupted_tabs.insert(tab_id.clone());
                        self.update_interruption(&tab_id);
                    }
                    "end_interruption" => {
                        self.interrupted_tabs.remove(&tab_id);
                        self.update_interruption(&tab_id);
                    }
                    "frame" if media_ready => self.emit_synthetic_frame(&tab_id),
                    "queue_action_media" => self.queue_action_media(&tab_id, media_ready),
                    "queue_action_media_then_stop" => {
                        self.queue_action_media(&tab_id, media_ready);
                        self.press_stop_shortcut();
                    }
                    _ => {}
                }
            }
        }
    }

    /// Acts as the thread that watches the keyboard. The transport then learns the press itself.
    fn press_stop_shortcut(&mut self) {
        self.stop.press();
        self.pause_stopped();
    }

    pub fn queue_action_media(&mut self, tab_id: &str, media_ready: bool) {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        if !session.core.is_active() {
            return;
        }
        // Model a queued input that has not reached the desktop.
        session.queued_action = Some(ExecuteActionRequest {
            tab_id: tab_id.into(),
            session_generation: session.core.generation(),
            action: Some(ComputerAction {
                action: Some(computer_action::Action::Input(ComputerInput {
                    event: Some(computer_input::Event::KeyDown(ComputerKeyInput {
                        key: "A".into(),
                        ..Default::default()
                    })),
                })),
                ..Default::default()
            }),
            ..Default::default()
        });
        if let Some(flow) = session.core.visible_flow(false).filter(|_| media_ready) {
            let video = MediaVideoFrame {
                seq: flow.commit_encoded_frame(),
                captured_unix_us: unix_time_us(),
                source_width: 1,
                source_height: 1,
                logical_width: 1.0,
                logical_height: 1.0,
                display_id: session.active_display_id.clone(),
                ..jpeg_frame(FAKE_JPEG_1X1.to_vec(), 1, 1)
            };
            let packet = media_packet::Packet::Video(video);
            session.core.emit(&mut self.pending_events, false, packet);
        }
    }

    #[must_use]
    pub fn new(stop: StopSignal) -> Self {
        let displays = vec![
            ComputerDisplay {
                display_id: "display-1".into(),
                name: "Primary Synthetic Display".into(),
                primary: true,
                origin_x: 0,
                origin_y: 0,
                physical_width: 2560,
                physical_height: 1600,
                logical_width: DESKTOP_SIZE.0,
                logical_height: DESKTOP_SIZE.1,
                scale_factor: 2.0,
                ..Default::default()
            },
            ComputerDisplay {
                display_id: "display-2".into(),
                name: "Secondary Synthetic Display".into(),
                primary: false,
                origin_x: 1280,
                origin_y: 0,
                physical_width: 1920,
                physical_height: 1080,
                logical_width: 1920.0,
                logical_height: 1080.0,
                scale_factor: 1.0,
                ..Default::default()
            },
        ];

        let windows = vec![
            FakeWindow {
                window_id: "win-editor".into(),
                app_id: "com.example.editor".into(),
                app_name: "Demo Editor".into(),
                pid: 4201,
                title: "notes.md — Demo Editor".into(),
                display_id: "display-1".into(),
                bounds: ComputerRect {
                    x: 40.0,
                    y: 40.0,
                    width: 800.0,
                    height: 600.0,
                },
                focused: true,
            },
            FakeWindow {
                window_id: "win-vault".into(),
                app_id: "com.agilebits.onepassword7".into(),
                app_name: "1Password".into(),
                pid: 4202,
                title: "SuperSecret Vault Entry".into(),
                display_id: "display-1".into(),
                bounds: ComputerRect {
                    x: 860.0,
                    y: 80.0,
                    width: 380.0,
                    height: 500.0,
                },
                focused: false,
            },
        ];

        let ax_nodes = vec![
            FakeAxNode {
                app_id: "com.example.editor".into(),
                app_name: "Demo Editor".into(),
                role: "button".into(),
                name: "Run Tests".into(),
                value: String::new(),
                is_password: false,
                bounds: ComputerRect {
                    x: 120.0,
                    y: 90.0,
                    width: 120.0,
                    height: 36.0,
                },
            },
            FakeAxNode {
                app_id: "com.example.editor".into(),
                app_name: "Demo Editor".into(),
                role: "secure_text_field".into(),
                name: "API Token".into(),
                value: PASSWORD_VALUE.into(),
                is_password: true,
                bounds: ComputerRect {
                    x: 120.0,
                    y: 160.0,
                    width: 240.0,
                    height: 32.0,
                },
            },
            FakeAxNode {
                app_id: "com.agilebits.onepassword7".into(),
                app_name: "1Password".into(),
                role: "text_field".into(),
                name: "Master Password".into(),
                value: PASSWORD_VALUE.into(),
                is_password: true,
                bounds: ComputerRect {
                    x: 900.0,
                    y: 140.0,
                    width: 260.0,
                    height: 32.0,
                },
            },
        ];

        Self {
            stop,
            displays,
            windows,
            ax_nodes,
            scene: None,
            panic_hotkey: crate::backend::PanicHotkey::default(),
            sessions: BTreeMap::new(),
            pending_events: Vec::new(),
            transcode_seq: 0,
            recorded_streams: BTreeMap::new(),
            clipboard_text: String::new(),
            stops_next_start: BTreeSet::new(),
            interrupted_tabs: BTreeSet::new(),
            control_file: None,
            control_file_offset: 0,
        }
    }

    #[cfg(test)]
    pub fn held_inputs(&self, tab_id: &str) -> SharedInput<String> {
        self.sessions[tab_id].held.clone()
    }

    #[cfg(test)]
    pub fn has_sessions(&self) -> bool {
        !self.sessions.is_empty()
    }

    /// Deterministically triggers a simulated protected state or authority loss on `tab_id`
    /// (or all active physical sessions when `tab_id` is empty), executing atomic teardown:
    /// releases held inputs, stops recording, clears screenshot ring & flow state, and emits
    /// `SessionAuthorityEvent`.
    #[cfg(test)]
    pub fn inject_protected_state(
        &mut self,
        tab_id: &str,
        reason: ComputerBlockedReason,
        message: impl Into<String>,
    ) {
        let message = message.into();
        for (id, session) in &mut self.sessions {
            let is_affected = if tab_id.is_empty() {
                session.mode == ComputerSessionMode::Physical
            } else {
                id == tab_id
            };
            if is_affected {
                session.pause(&mut self.pending_events, reason, &message);
            }
        }
    }

    /// Simulates the ordinary authorized desktop returning. Control remains paused until the Worker sends explicit
    /// handback with a fresh generation.
    pub fn recover_authority(&mut self, tab_id: &str) {
        for (id, session) in &mut self.sessions {
            if tab_id.is_empty() || id == tab_id {
                session.core.desktop_returned(&mut self.pending_events);
            }
        }
    }

    /// Begins or ends the interruption of a tab, as `interrupted_tabs` states.
    fn update_interruption(&mut self, tab_id: &str) {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        let cause = self
            .interrupted_tabs
            .contains(tab_id)
            .then_some(INTERRUPTED);
        match session.core.interrupt(&mut self.pending_events, cause) {
            Some(InterruptionChange::Begin) => {
                session.held.lock().release_all(|_| true);
            }
            Some(InterruptionChange::End) => self.emit_synthetic_frame(tab_id),
            Some(InterruptionChange::NewMessage) | None => {}
        }
    }

    /// The help of the newest macOS for a scene without the permission to control applications.
    fn accessibility_help(&self) -> String {
        let is_granted = self
            .scene
            .as_ref()
            .is_none_or(|scene| scene.accessibility_granted);
        let access = if is_granted {
            ControlAccess::AllApplications
        } else {
            ControlAccess::Nothing
        };
        control_help(access, (27, 3), "/Applications/Fake.app")
    }

    fn display_for(&self, display_id: &str) -> Result<&ComputerDisplay, BackendError> {
        self.displays
            .iter()
            .find(|d| d.display_id == display_id)
            .ok_or_else(|| BackendError::not_found("the selected display is unavailable"))
    }

    fn emit_synthetic_frame(&mut self, tab_id: &str) {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        let Some(permit) = session.core.authorize_media() else {
            return;
        };
        let now = Instant::now();
        let display = session.capture(permit, &self.displays);
        let picture = match session.scene_state() {
            Some(state) => state.live.clone(),
            None => jpeg_frame(
                encode_rgb_jpeg(&session.framebuffer),
                session.framebuffer.width,
                session.framebuffer.height,
            ),
        };
        let encoded = MediaVideoFrame {
            captured_unix_us: unix_time_us(),
            ..picture
        };
        for low_tier in [false, true] {
            let Some(flow) = session.core.visible_flow(low_tier) else {
                continue;
            };
            if let EncodeDecision::Encode { force_keyframe } = flow.on_raw_frame(now) {
                let frame = MediaVideoFrame {
                    keyframe: force_keyframe,
                    ..encoded.clone()
                };
                session
                    .core
                    .emit_video(&mut self.pending_events, low_tier, display, frame);
            }
        }
        session.record(display, &mut self.pending_events);
    }

    fn session_mut(&mut self, tab_id: &str) -> Result<&mut FakeSession, BackendError> {
        self.sessions
            .get_mut(tab_id)
            .ok_or_else(|| BackendError::not_found(format!("no active computer session {tab_id}")))
    }

    fn window_list(&self) -> Vec<ComputerWindow> {
        self.windows
            .iter()
            .map(|w| ComputerWindow {
                window_id: w.window_id.clone(),
                app_id: w.app_id.clone(),
                app_name: w.app_name.clone(),
                pid: w.pid,
                title: w.title.clone(),
                display_id: w.display_id.clone(),
                bounds: Some(w.bounds),
                focused: w.focused,
                ..Default::default()
            })
            .collect()
    }

    /// Refuses an application or window action whose target is absent.
    fn require_target_window<T>(
        operation: &Operation<T>,
        windows: &[ComputerWindow],
    ) -> Result<(), BackendError> {
        let target = match operation {
            Operation::App {
                verb: AppVerb::Focus | AppVerb::Quit,
                app,
            } => windows.iter().find(|window| {
                window.app_id.eq_ignore_ascii_case(app)
                    || window.app_name.eq_ignore_ascii_case(app)
                    || app.parse::<i32>() == Ok(window.pid)
            }),
            Operation::Window { id, .. } => windows.iter().find(|window| window.window_id == *id),
            _ => return Ok(()),
        };
        target
            .map(|_| ())
            .ok_or_else(|| BackendError::not_found("window was not found"))
    }

    /// The search of the queries `snapshot` and `find`.
    fn search(&self, search: &ElementSearch) -> FoundElements {
        let mut elements = self.elements();
        elements.retain(|element| search.visible_match(element) && search.accepts_element(element));
        let incomplete = (elements.len() > search.max_elements).then(|| search.incomplete());
        elements.truncate(search.max_elements);
        if search.context {
            for element in &mut elements {
                element.parent.clone_from(&element.app_name);
            }
        }
        FoundElements {
            elements,
            incomplete,
            notice: None,
        }
    }

    /// The result of the queries `snapshot` and `find`.
    fn search_result(
        &mut self,
        tab_id: &str,
        session_generation: u64,
        search: &ElementSearch,
        preserve_refs: bool,
    ) -> Result<ComputerSnapshot, BackendError> {
        let mut found = self.search(search);
        if !search.within.is_empty() {
            let root = self
                .session_mut(tab_id)?
                .core
                .shots
                .element(&search.within)
                .map_err(BackendError::not_found)?;
            found.elements.retain(|el| {
                el.role == root.role && el.name == root.name && el.bounds == root.bounds
            });
        }
        for el in &mut found.elements {
            el.offscreen = search.offscreen && el.click_point.is_none();
        }
        let core = &mut self.session_mut(tab_id)?.core;
        let keep = |shots: &mut ShotRing, found| shots.register(search.source(), found);
        inspect::search_result(core, session_generation, found, preserve_refs, keep)
    }

    /// The nodes of the accessibility tree, without the value of a password field.
    fn elements(&self) -> Vec<Element> {
        self.ax_nodes
            .iter()
            .map(|node| {
                let window = self
                    .windows
                    .iter()
                    .find(|window| window.app_id == node.app_id)
                    .map(|window| &window.bounds);
                let mut element = Element {
                    app_id: node.app_id.clone(),
                    app_name: node.app_name.clone(),
                    role: node.role.clone(),
                    name: node.name.clone(),
                    value: node.value.clone(),
                    value_available: !node.is_password,
                    click_point: click_point(&node.bounds, window.as_slice()),
                    bounds: node.bounds,
                    ..Default::default()
                };
                if node.is_password {
                    element.hide_value();
                }
                element
            })
            .collect()
    }

    /// Performs an action, also one of the queue, which a poll takes.
    fn perform_action(
        &mut self,
        req: ExecuteActionRequest,
    ) -> Result<ExecuteActionResponse, BackendError> {
        let action = req
            .action
            .ok_or_else(|| BackendError::invalid_argument("action is required"))?;
        let core = &self.session_mut(&req.tab_id)?.core;
        let permit = core.authorize_input(req.session_generation)?;

        let action = Action::parse(action)?;
        let session = &self.sessions[&req.tab_id];
        if session.mode == ComputerSessionMode::Physical {
            let held = session.held.lock();
            action::refuse_stop_shortcut(&action.operation, held.modifiers(), self.panic_hotkey)?;
        }
        let windows = self.window_list();
        let display = self.display_for(&session.active_display_id)?.clone();
        let log_line = log_line(&req.tab_id, &action.operation);
        let action = action.locate(&session.core.shots, &display)?;
        let focused = windows.iter().find(|window| window.focused);
        action::require_expected_target(&action, focused)?;
        Self::require_target_window(&action.operation, &windows)?;

        let session = self.session_mut(&req.tab_id)?;
        let compares = req.verify_effect && action.operation.shows_on_desktop();
        let before = compares.then(|| session.framebuffer.clone());
        session.perform(&permit, &action.operation)?;
        let effect = if let Some(before) = before {
            compute_action_diff(&before, &session.framebuffer, &display)
        } else {
            ComputerActionEffect {
                status: ComputerActionEffectStatus::Unverified as i32,
                ..Default::default()
            }
        };
        let effect = match &action.operation {
            Operation::Fill { text, .. } if req.verify_effect => {
                action::filled_effect(effect, text, &action::FieldValue::Missing)
            }
            _ => effect,
        };
        let pointer = action::reported_pointer(&action.operation);
        self.log_action(&log_line)?;
        if let Operation::ClipboardWrite(text) = &action.operation {
            self.clipboard_text.clone_from(text);
        }
        self.emit_synthetic_frame(&req.tab_id);

        Ok(ExecuteActionResponse {
            effect: Some(action.operation.proven_effect(effect)),
            pointer,
        })
    }

    /// Checks that a picture of a Browser recording asks for the size of the first one. One video file
    /// holds one size.
    fn require_recorded_size(
        &mut self,
        req: &TranscodeFrameRequest,
        video: &MediaVideoFrame,
    ) -> Result<(), BackendError> {
        let fit = (req.fit_width, req.fit_height);
        let expected = self.recorded_streams.get(&req.stream_id);
        if fit != expected.copied().unwrap_or_default() {
            return Err(BackendError::invalid_argument(format!(
                "the picture asks for the size {fit:?}, and the recording has the size {expected:?}"
            )));
        }
        let size = (video.encoded_width, video.encoded_height);
        self.recorded_streams.insert(req.stream_id.clone(), size);
        Ok(())
    }

    fn app_list(&self) -> Vec<ComputerApp> {
        self.windows
            .iter()
            .map(|w| ComputerApp {
                app_id: w.app_id.clone(),
                name: w.app_name.clone(),
                pid: w.pid,
                frontmost: w.focused,
            })
            .collect()
    }
}

impl PlatformBackend for FakeBackend {
    fn availability(&self) -> ComputerAvailability {
        let diagnostics = match self.scene {
            Some(_) => vec![],
            None => vec!["running deterministic fake companion backend".into()],
        };
        ComputerAvailability {
            os: HOST_OS.into(),
            companion_installed: true,
            companion_connected: true,
            screen_recording_granted: true,
            accessibility_granted: self.accessibility_help().is_empty(),
            accessibility_help: self.accessibility_help(),
            worker_has_macos_tcc_warning: false,
            virtual_mode_available: true,
            virtual_backend: "fake".into(),
            hw_encoders: vec!["fake-jpeg".into(), "fake-h264".into()],
            openh264_available: false,
            openh264_download_allowed: false,
            effective_policy: ComputerPolicyMode::Control as i32,
            local_opt_in_ceiling: ComputerPolicyMode::Control as i32,
            diagnostics,
            physical_unavailable_reason: String::new(),
            h264_decode_available: true,
            ..Default::default()
        }
    }

    fn configure(
        &mut self,
        panic_hotkey: crate::backend::PanicHotkey,
        _wayland_restore_token: String,
    ) {
        self.update_policy(panic_hotkey);
    }

    fn session_core(&mut self, tab_id: &str) -> Result<&mut SessionCore, BackendError> {
        self.session_mut(tab_id).map(|session| &mut session.core)
    }

    fn pause_stopped(&mut self) {
        for session in self.sessions.values_mut() {
            if session.core.is_stopped() {
                let reason = ComputerBlockedReason::LocalKillSwitch;
                session.pause(&mut self.pending_events, reason, STOP_SHORTCUT_PRESSED);
            }
        }
    }

    fn update_policy(&mut self, panic_hotkey: crate::backend::PanicHotkey) {
        self.panic_hotkey = panic_hotkey;
    }

    fn start_session(
        &mut self,
        req: StartSessionRequest,
    ) -> Result<StartSessionResponse, BackendError> {
        if req.tab_id.is_empty() {
            return Err(BackendError::invalid_argument("tab_id is required"));
        }
        let instruction = self.accessibility_help();
        if !instruction.is_empty() {
            return Err(BackendError::unavailable(instruction));
        }
        let is_virtual = req.mode == ComputerSessionMode::Virtual as i32;
        let (mode, permit) = if is_virtual {
            (ComputerSessionMode::Virtual, None)
        } else {
            (ComputerSessionMode::Physical, Some(self.stop.permit()))
        };
        let display_id = if req.display_id.is_empty() {
            self.displays[0].display_id.clone()
        } else {
            self.display_for(&req.display_id)?.display_id.clone()
        };
        let generation = req.session_generation;
        let existing = self.sessions.get(&req.tab_id).map(|session| &session.core);
        SessionCore::check_start(existing, generation)?;
        if let Some(existing) = existing {
            existing.check_desktop_returned()?;
            existing.discard_media(&mut self.pending_events);
        }
        let core = SessionCore::new(&req.tab_id, generation, permit.clone());
        let held = SharedInput::default();
        let release_at_stop = permit.map(|permit| {
            let held = held.clone();
            self.stop
                .release_at_stop(permit, move || held.lock().release_all(|_| true))
        });
        let scene = self.scene.clone();
        let session =
            FakeSession::new(core, mode, display_id.clone(), held, release_at_stop, scene);
        self.sessions.insert(req.tab_id.clone(), session);
        self.update_interruption(&req.tab_id);
        if self.stops_next_start.remove(&req.tab_id) {
            self.press_stop_shortcut();
        }
        Ok(StartSessionResponse {
            session_generation: generation,
            displays: self.displays.clone(),
            active_display_id: display_id,
        })
    }

    fn stop_session(&mut self, req: StopSessionRequest) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get(&req.tab_id) {
            session.core.check_generation(req.session_generation)?;
            session.core.discard_media(&mut self.pending_events);
            self.sessions.remove(&req.tab_id);
        }
        Ok(())
    }

    fn update_stream_config(&mut self, req: UpdateStreamConfigRequest) -> Result<(), BackendError> {
        let display_id = if req.display_id.is_empty() {
            None
        } else {
            Some(self.display_for(&req.display_id)?.display_id.clone())
        };
        let session = self.session_mut(&req.tab_id)?;
        session.core.check(req.session_generation)?;
        if let Some(id) = display_id {
            session.active_display_id = id;
        }
        if let Some(config) = &req.stream_config {
            session.core.configure(config);
        }
        session
            .core
            .configure_low_tier(req.low_tier_config.as_ref());
        self.emit_synthetic_frame(&req.tab_id);
        Ok(())
    }

    fn apply_media_feedback(&mut self, req: MediaFeedbackPush) -> Result<(), BackendError> {
        self.session_mut(&req.tab_id)?.core.apply_feedback(&req)?;
        if req
            .feedback
            .is_some_and(|feedback| feedback.request_keyframe)
        {
            self.emit_synthetic_frame(&req.tab_id);
        }
        Ok(())
    }

    fn start_recording_encoder(
        &mut self,
        req: StartRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        if req.recording_id.is_empty() {
            return Err(BackendError::invalid_argument("recording_id is required"));
        }
        let session = self.session_mut(&req.tab_id)?;
        session.core.check_recording(req.session_generation)?;
        session.active_recording_id = Some(req.recording_id);
        session.recording_seq = 0;
        self.emit_synthetic_frame(&req.tab_id);
        Ok(())
    }

    fn stop_recording_encoder(
        &mut self,
        req: StopRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            if session.active_recording_id.as_deref() == Some(req.recording_id.as_str()) {
                // An encoder can hold its last picture until the stop.
                if let Some(permit) = session.core.authorize_media() {
                    let display = session.capture(permit, &self.displays);
                    session.record(display, &mut self.pending_events);
                }
                session.active_recording_id = None;
            }
        }
        Ok(())
    }

    fn transcode_frame(
        &mut self,
        req: TranscodeFrameRequest,
    ) -> Result<TranscodeFrameResponse, BackendError> {
        if req.jpeg.is_empty() {
            return Err(BackendError::invalid_argument("jpeg payload is empty"));
        }
        let mut video = if req.stream_id.starts_with("browser-rec-") {
            let video = fake_recording_video(false).0;
            self.require_recorded_size(&req, &video)?;
            video
        } else {
            MediaVideoFrame {
                codec: MediaCodec::Jpeg as i32,
                keyframe: true,
                data: req.jpeg,
                ..Default::default()
            }
        };
        self.transcode_seq += 1;
        video.seq = self.transcode_seq;
        video.captured_unix_us = unix_time_us();
        video.source_width = 1280;
        video.source_height = 800;
        video.logical_width = 1280.0;
        video.logical_height = 800.0;
        if video.codec == MediaCodec::Jpeg as i32 {
            let mut decoder = jpeg_decoder::Decoder::new(video.data.as_slice());
            if decoder.read_info().is_ok() {
                if let Some(info) = decoder.info() {
                    video.encoded_width = i32::from(info.width);
                    video.encoded_height = i32::from(info.height);
                }
            }
        }
        Ok(TranscodeFrameResponse { frame: Some(video) })
    }

    fn end_transcode_stream(&mut self, stream_id: &str) {
        self.recorded_streams.remove(stream_id);
    }

    fn inspect(
        &mut self,
        req: InspectRequest,
        _: &mut Meanwhile<'_>,
    ) -> Result<Inspection, BackendError> {
        let query = inspect::query(req.req)?;
        let generation = req.session_generation;
        let session = self.session_mut(&req.tab_id)?;
        let permit = session.core.authorize_read(generation)?;
        let active_display_id = session.active_display_id.clone();
        let display = match inspect::requested_display(&query) {
            "" => self.display_for(&active_display_id)?,
            requested => self.display_for(requested)?,
        }
        .clone();
        let result = match query {
            Query::Displays(()) => InspectResult::Displays(ComputerDisplayList {
                displays: self.displays.clone(),
            }),
            Query::Windows(()) => InspectResult::Windows(ComputerWindowList {
                windows: self.window_list(),
            }),
            Query::Apps(()) => InspectResult::Apps(ComputerAppList {
                apps: self.app_list(),
            }),
            Query::Snapshot(query) => InspectResult::Snapshot(self.search_result(
                &req.tab_id,
                generation,
                &ElementSearch::filtered(&query),
                query.preserve_refs,
            )?),
            Query::Find(query) => InspectResult::Find(self.search_result(
                &req.tab_id,
                generation,
                &ElementSearch::find(&query)?,
                query.preserve_refs,
            )?),
            Query::Element(ref_id) => {
                let shots = &self.session_mut(&req.tab_id)?.core.shots;
                let element = shots.element(&ref_id).map_err(BackendError::not_found)?;
                InspectResult::Element(inspect::element(&ref_id, element))
            }
            Query::Ocr(query) => {
                let (frame, place) = labeled_control(permit, &self.ax_nodes[0]);
                let active = self.session_mut(&req.tab_id)?.core.active_time();
                let request = RecognitionRequest {
                    tab_id: req.tab_id,
                    session_generation: generation,
                    preserve_refs: query.preserve_refs,
                    text: query.text,
                };
                let job = move |deadline| recognize(frame, query.region, &place, deadline, &active);
                return Ok(Inspection::Recognize(request, Box::new(job)));
            }
            Query::Screenshot(query) => {
                let (width, height) = (display.physical_width, display.physical_height);
                let image = screenshot(permit, query.format());
                let shots = &mut self.session_mut(&req.tab_id)?.core.shots;
                let shot_id = shots.record_shot(&display, generation, width as u32, height as u32);
                InspectResult::Screenshot(ComputerScreenshot {
                    shot_id,
                    display_id: display.display_id,
                    width,
                    height,
                    image,
                })
            }
            Query::Clipboard(()) => InspectResult::Clipboard(self.clipboard_text.clone()),
        };
        Ok(Inspection::Reply(inspect::reply(generation, result)))
    }

    fn hit_test(&mut self, req: HitTestRequest) -> Result<HitTestResponse, BackendError> {
        let inner = req
            .req
            .ok_or_else(|| BackendError::invalid_argument("hit_test request is empty"))?;
        let generation = req.session_generation;
        let session = self.session_mut(&req.tab_id)?;
        let _ = session.core.authorize_read(generation)?;
        let active_display_id = session.active_display_id.clone();
        let display_id = if inner.display_id.is_empty() {
            active_display_id
        } else {
            self.display_for(&inner.display_id)?.display_id.clone()
        };

        let matched = self.elements().into_iter().find(|n| {
            inner.x >= n.bounds.x
                && inner.x <= n.bounds.x + n.bounds.width
                && inner.y >= n.bounds.y
                && inner.y <= n.bounds.y + n.bounds.height
        });

        let pick = if let Some(element) = matched {
            let shots = &mut self.session_mut(&req.tab_id)?.core.shots;
            let ref_id = shots
                .register(RefSource::Pick, vec![element.clone()])
                .remove(0);
            ComputerPick {
                display_id,
                ref_id,
                breadcrumb: format!("{} > {}", element.app_name, element.role),
                ocr_text: element.name.clone(),
                app_id: element.app_id,
                app_name: element.app_name,
                role: element.role,
                name: element.name,
                bounds: Some(element.bounds),
                session_generation: generation,
                ..Default::default()
            }
        } else {
            ComputerPick {
                display_id,
                app_id: "com.example.editor".into(),
                app_name: "Demo Editor".into(),
                role: "region".into(),
                name: "Selected Region".into(),
                ref_id: String::new(),
                breadcrumb: "Demo Editor > region".into(),
                bounds: Some(ComputerRect {
                    x: inner.x,
                    y: inner.y,
                    width: 64.0,
                    height: 32.0,
                }),
                region_pick: true,
                ocr_text: String::new(),
                session_generation: generation,
                ..Default::default()
            }
        };

        Ok(HitTestResponse { pick: Some(pick) })
    }

    fn execute_action(
        &mut self,
        req: ExecuteActionRequest,
        _: &mut Meanwhile<'_>,
    ) -> Result<Execution, BackendError> {
        self.perform_action(req).map(Execution::Reply)
    }

    fn release_held_inputs(
        &mut self,
        tab_id: &str,
        session_generation: u64,
    ) -> Result<ReleaseHeldInputsResponse, BackendError> {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return Ok(ReleaseHeldInputsResponse {
                held_inputs_released: true,
            });
        };
        session.core.check_generation(session_generation)?;
        let mut held = session.held.lock();
        held.release_all(|_| true);
        Ok(ReleaseHeldInputsResponse {
            held_inputs_released: held.is_empty(),
        })
    }

    fn update_overlay(&mut self, req: UpdateOverlayRequest) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            let events = &mut self.pending_events;
            if session.core.check(req.session_generation).is_ok()
                && session.core.set_private_entry(events, req.private_entry)
            {
                session.active_recording_id = None;
            }
        }
        Ok(())
    }

    fn decode_recording_frames(
        &self,
        req: DecodeRecordingFramesRequest,
    ) -> Result<Job<DecodeRecordingFramesResponse>, BackendError> {
        if req.start_offset_ms < 0 || req.target_fps < 0 {
            return Err(BackendError::invalid_argument(
                "start_offset_ms and target_fps must not be negative",
            ));
        }
        if req.mp4_path.is_empty() {
            return Err(BackendError::invalid_argument("mp4_path is required"));
        }
        Ok(Box::new(move |_| {
            // The synthetic recording has a picture at each time that the page asks for.
            let mut pacing = DecodePacing::new(req.start_offset_ms, req.max_frames, req.target_fps);
            let mut frames = Vec::new();
            while !pacing.is_full() {
                let offset_ms = pacing.next_due_ms();
                pacing.takes(offset_ms);
                frames.push(MediaRecordedStill {
                    index: frames.len() as i32,
                    offset_ms,
                    time_unix_ms: offset_ms,
                    media_type: "image/jpeg".into(),
                    image: FAKE_JPEG_1X1.to_vec(),
                });
            }
            Ok(DecodeRecordingFramesResponse { frames })
        }))
    }

    fn drain_events(&mut self) -> Vec<BackendEvent> {
        std::mem::take(&mut self.pending_events)
    }

    fn poll(&mut self, media_ready: bool) -> Vec<BackendEvent> {
        self.pause_stopped();
        self.poll_control_file(media_ready);
        if !media_ready {
            return self.drain_events();
        }
        let actions: Vec<_> = self
            .sessions
            .values_mut()
            .filter_map(|session| session.queued_action.take())
            .collect();
        for action in actions {
            let _ = self.perform_action(action);
        }
        let now = Instant::now();
        for session in self.sessions.values_mut() {
            if session.core.still_patch_is_due(false, now) {
                let seq = session.core.flow.commit_still_patch(now);
                let patch = MediaStillPatch {
                    seq,
                    base_video_seq: seq.saturating_sub(1),
                    format: StillImageFormat::Png as i32,
                    x: 0,
                    y: 0,
                    width: 1,
                    height: 1,
                    frame_width: 1280,
                    frame_height: 800,
                    image: FAKE_PNG_1X1.to_vec(),
                    ..Default::default()
                };
                let packet = media_packet::Packet::StillPatch(patch);
                session.core.emit(&mut self.pending_events, false, packet);
            }
        }
        self.drain_events()
    }

    fn shutdown(&mut self) {
        for session in std::mem::take(&mut self.sessions).into_values() {
            session.held.lock().release_all(|_| true);
        }
    }
}

/// The line of an action in the action log. It holds the name of a program without its arguments,
/// and never the text of the action.
fn log_line(tab_id: &str, operation: &Operation) -> serde_json::Value {
    const fn button_name(button: Button) -> &'static str {
        match button {
            Button::Left => "left",
            Button::Middle => "middle",
            Button::Right => "right",
        }
    }
    let names = |modifiers: &[Modifier]| {
        let name = |modifier: &Modifier| match modifier {
            Modifier::Control => "ctrl",
            Modifier::Alt => "alt",
            Modifier::Shift => "shift",
            Modifier::Meta => "meta",
        };
        json!(modifiers.iter().map(name).collect::<Vec<_>>())
    };
    let mut line = json!({
        "tab_id": tab_id,
        "kind": "",
        "key": "",
        "modifiers": [],
        "button": "",
        "ref_id": "",
        "x": 0.0,
        "y": 0.0,
        "end_x": 0.0,
        "end_y": 0.0,
        "delta_x": 0.0,
        "delta_y": 0.0,
        "app": "",
        "window_id": "",
        "menu_path": [],
    });
    let set_target = |line: &mut serde_json::Value, target: &Target| match target {
        Target::Ref(ref_id) | Target::LinePart { ref_id, .. } => line["ref_id"] = json!(ref_id),
        Target::Desktop(x, y) | Target::Shot { x, y, .. } | Target::Normalized(x, y) => {
            line["x"] = json!(x);
            line["y"] = json!(y);
        }
    };
    let kind = match operation {
        Operation::Pointer {
            kind,
            target,
            end,
            button,
            modifiers,
        } => {
            set_target(&mut line, target);
            line["modifiers"] = names(modifiers);
            match end {
                Some(Target::Ref(ref_id) | Target::LinePart { ref_id, .. }) => {
                    line["end_ref_id"] = json!(ref_id);
                }
                Some(
                    Target::Desktop(x, y) | Target::Shot { x, y, .. } | Target::Normalized(x, y),
                ) => {
                    line["end_x"] = json!(x);
                    line["end_y"] = json!(y);
                }
                None => {}
            }
            if *kind != PointerKind::Move {
                line["button"] = json!(button_name(*button));
            }
            match kind {
                PointerKind::Move => "move",
                PointerKind::Down => "mouse_down",
                PointerKind::Up => "mouse_up",
                PointerKind::Click(2) => "dblclick",
                PointerKind::Click(3) => "triple_click",
                PointerKind::Click(_) => "click",
                PointerKind::Drag => "drag",
            }
        }
        Operation::Scroll {
            target,
            delta,
            modifiers,
        } => {
            if let Some(target) = target {
                set_target(&mut line, target);
            }
            line["modifiers"] = names(modifiers);
            line["delta_x"] = json!(delta.0);
            line["delta_y"] = json!(delta.1);
            "scroll"
        }
        Operation::Key {
            phase,
            key,
            modifiers,
        } => {
            line["key"] = json!(key);
            line["modifiers"] = names(modifiers);
            match phase {
                KeyPhase::Down => "key_down",
                KeyPhase::Up => "key_up",
                KeyPhase::Press => "press",
            }
        }
        Operation::Type(_) => "type",
        Operation::Fill { target, .. } => {
            set_target(&mut line, target);
            "fill"
        }
        Operation::ClipboardWrite(_) => "clipboard_write",
        Operation::Menu(path) => {
            line["menu_path"] = json!(path);
            "menu"
        }
        Operation::App { verb, app } => {
            line["app"] = json!(app);
            match verb {
                AppVerb::Open => "app_open",
                AppVerb::Focus => "app_focus",
                AppVerb::Quit => "app_quit",
            }
        }
        Operation::Run(command) => {
            let program = std::path::Path::new(&command[0]).file_name();
            line["app"] = json!(program.unwrap_or_default().to_string_lossy());
            "app_run"
        }
        Operation::Window { id, change } => {
            line["window_id"] = json!(id);
            match change {
                WindowChange::Focus => "window_focus",
                WindowChange::Close => "window_close",
                WindowChange::Move(x, y) | WindowChange::Resize(x, y) => {
                    line["x"] = json!(x);
                    line["y"] = json!(y);
                    if matches!(change, WindowChange::Move(..)) {
                        "window_move"
                    } else {
                        "window_resize"
                    }
                }
            }
        }
    };
    line["kind"] = json!(kind);
    line
}

/// The label "Run Tests", with a character for each pixel.
pub const LABEL: [&str; 11] = [
    "######                          #########                            ",
    "#    ##                             #                    #           ",
    "#     #                             #                    #           ",
    "#     #  #     #   # ####           #     ###     ####  #####   #### ",
    "#    ##  #     #   ##   ##          #    #   #   #    #  #     #    #",
    "######   #     #   #     #          #   #     #  #       #     #     ",
    "#    #   #     #   #     #          #   #######  ###     #     ###   ",
    "#     #  #     #   #     #          #   #           ##   #        ## ",
    "#     #  #     #   #     #          #   #             #  #          #",
    "#      # ##   ##   #     #          #    #    #  #    #  #     #    #",
    "#      #  #### #   #     #          #     ####    ####    ###   #### ",
];

/// The first control and its place. The simulated desktop shows a text nowhere else.
fn labeled_control(_: CapturePermit, control: &FakeAxNode) -> (RgbaFrame, ComputerDisplay) {
    let bounds = control.bounds;
    let (width, height) = (bounds.width as usize, bounds.height as usize);
    let (left, top) = ((width - LABEL[0].len()) / 2, (height - LABEL.len()) / 2);
    let mut frame = RgbaFrame::solid(width as u32, height as u32, [255; 4]);
    for (row, pixels) in LABEL.iter().enumerate() {
        for (column, _) in pixels.match_indices('#') {
            let pixel = ((top + row) * width + left + column) * 4;
            frame.rgba[pixel..pixel + 3].fill(0);
        }
    }
    let place = ComputerDisplay {
        origin_x: bounds.x as i32,
        origin_y: bounds.y as i32,
        logical_width: bounds.width,
        logical_height: bounds.height,
        ..Default::default()
    };
    (frame, place)
}

/// The picture of a screenshot.
fn screenshot(_: CapturePermit, format: StillImageFormat) -> Vec<u8> {
    if format == StillImageFormat::Jpeg {
        FAKE_JPEG_1X1.to_vec()
    } else {
        FAKE_PNG_1X1.to_vec()
    }
}

// Constrained-baseline Annex B IDR frames for two synthetic 16 x 16 colors.
fn fake_recording_video(alternate: bool) -> (MediaVideoFrame, [u8; 4]) {
    const PARAMETER_SETS: &[u8] = &[
        0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xc0, 0x0a, 0xdd, 0xec, 0x04, 0x40, 0x00, 0x00, 0x03,
        0x00, 0x40, 0x00, 0x00, 0x0f, 0x03, 0xc4, 0x89, 0xe0, 0x00, 0x00, 0x00, 0x01, 0x68, 0xce,
        0x0f, 0x2c, 0x80,
    ];
    const BLUE: &[u8] = &[
        0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x04, 0xbc, 0x46, 0x28, 0x00, 0x0b, 0xd3, 0xc7,
        0x00, 0x01, 0x45, 0x68, 0xe0, 0x00, 0x21, 0x1b, 0x80,
    ];
    const RED: &[u8] = &[
        0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x04, 0xbc, 0x46, 0x28, 0x00, 0x09, 0xfd, 0xc7,
        0x00, 0x01, 0x1d, 0x78, 0xe0, 0x00, 0x28, 0x89, 0x80,
    ];
    let (data, color) = if alternate {
        (RED, [0xba, 0x2f, 0x1f, 255])
    } else {
        (BLUE, [0x21, 0x20, 0xb0, 255])
    };
    (
        MediaVideoFrame {
            keyframe: true,
            encoded_width: 16,
            encoded_height: 16,
            codec: MediaCodec::H264 as i32,
            codec_config: PARAMETER_SETS.to_vec(),
            data: data.to_vec(),
            ..Default::default()
        },
        color,
    )
}

fn encode_rgb_jpeg(frame: &RgbaFrame) -> Vec<u8> {
    let mut rgb = Vec::with_capacity((frame.width * frame.height * 3) as usize);
    for px in frame.rgba.as_chunks::<4>().0 {
        rgb.push(px[0]);
        rgb.push(px[1]);
        rgb.push(px[2]);
    }
    let mut out = Vec::new();
    let enc = jpeg_encoder::Encoder::new(&mut out, 85);
    if enc
        .encode(
            &rgb,
            frame.width as u16,
            frame.height as u16,
            jpeg_encoder::ColorType::Rgb,
        )
        .is_ok()
        && !out.is_empty()
    {
        return out;
    }
    FAKE_JPEG_1X1.to_vec()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::platform::action::samples::{self, at, by_ref, key};
    use crate::proto::leapmux::v1::{
        computer_target, ComputerElement, ComputerFindQuery, ComputerLinePart, ComputerModifier,
        ComputerMouseButton, ComputerRefsQuery, ComputerScreenshotQuery, ComputerTextQuery,
        HitTestComputerElementRequest, InspectComputerRequest, MediaStreamConfig, RpcErrorReason,
    };
    use crate::runner::samples::Served as _;

    /// The configuration that the Worker sends after the start of a session with a viewer.
    fn viewer_config(tab_id: &str, session_generation: u64) -> UpdateStreamConfigRequest {
        UpdateStreamConfigRequest {
            tab_id: tab_id.into(),
            session_generation,
            stream_config: Some(MediaStreamConfig {
                max_width: 640,
                max_height: 480,
                ..Default::default()
            }),
            ..Default::default()
        }
    }

    #[test]
    fn a_browser_recording_keeps_the_size_of_its_first_picture() {
        let fake = std::cell::RefCell::new(FakeBackend::default());
        let send = |stream_id: &str, fit_width, fit_height| {
            let mut fake = fake.borrow_mut();
            fake.transcode_frame(TranscodeFrameRequest {
                stream_id: stream_id.into(),
                jpeg: vec![1],
                fit_width,
                fit_height,
                ..Default::default()
            })
            .map(|reply| {
                let video = reply.frame.unwrap();
                (video.encoded_width, video.encoded_height)
            })
        };
        let refused = send("browser-rec-1", 640, 480).unwrap_err();
        assert_eq!(refused.code, 3, "nothing has a size before the first one");
        let (width, height) = send("browser-rec-1", 0, 0).unwrap();
        assert!(width > 0 && height > 0);
        for (fit_width, fit_height) in
            [(0, 0), (width, 0), (width + 2, height), (width, height + 2)]
        {
            let refused = send("browser-rec-1", fit_width, fit_height);
            assert!(refused.is_err(), "{fit_width} {fit_height}");
        }
        assert_eq!(send("browser-rec-1", width, height), Ok((width, height)));
        // Another recording has its own size, and a screencast has none.
        send("browser-rec-2", 0, 0).unwrap();
        for fit in [(0, 0), (640, 480)] {
            send("browser-1", fit.0, fit.1).unwrap();
        }
        fake.borrow_mut().end_transcode_stream("browser-rec-1");
        assert!(send("browser-rec-1", 0, 0).is_ok(), "a new first picture");
    }

    #[test]
    fn low_tier_sequence_advances_when_reenabled() {
        let mut fake = FakeBackend::default();
        let tab_id = "two-tiers";
        let session_generation = 3;
        fake.start_session(StartSessionRequest {
            tab_id: tab_id.into(),
            session_generation,
            ..Default::default()
        })
        .unwrap();
        let request = |enable_low: bool| UpdateStreamConfigRequest {
            tab_id: tab_id.into(),
            session_generation,
            stream_config: Some(crate::proto::leapmux::v1::MediaStreamConfig {
                max_width: 1280,
                max_height: 720,
                ..Default::default()
            }),
            low_tier_config: enable_low.then_some(crate::proto::leapmux::v1::MediaStreamConfig {
                max_width: 640,
                max_height: 360,
                ..Default::default()
            }),
            ..Default::default()
        };
        let low_video_seq = |fake: &mut FakeBackend| {
            fake.drain_events()
                .into_iter()
                .find_map(|event| match event {
                    BackendEvent::MediaPacket(event) if event.low_tier => {
                        match event.packet?.packet? {
                            media_packet::Packet::Video(video) => Some(video.seq),
                            _ => None,
                        }
                    }
                    _ => None,
                })
                .expect("fake companion emits low-tier video")
        };

        fake.update_stream_config(request(true)).unwrap();
        let before = low_video_seq(&mut fake);
        fake.update_stream_config(request(false)).unwrap();
        fake.update_stream_config(request(true)).unwrap();
        assert!(low_video_seq(&mut fake) > before);
    }

    #[test]
    fn native_regression_fake_emits_independent_tiers_and_matching_capture_times() {
        use crate::proto::leapmux::v1::MediaStreamConfig;

        let mut fake = FakeBackend::default();
        fake.start_session(StartSessionRequest {
            tab_id: "two-tiers".into(),
            session_generation: 3,
            ..Default::default()
        })
        .unwrap();
        let config = |width, height, fps| MediaStreamConfig {
            max_width: width,
            max_height: height,
            max_fps: fps,
            ..Default::default()
        };
        fake.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "two-tiers".into(),
            session_generation: 3,
            stream_config: Some(config(1920, 1080, 30)),
            low_tier_config: Some(config(640, 360, 10)),
            ..Default::default()
        })
        .unwrap();
        let tiers: Vec<_> = fake
            .drain_events()
            .into_iter()
            .filter_map(|event| match event {
                BackendEvent::MediaPacket(event) => Some(event.low_tier),
                _ => None,
            })
            .collect();
        assert_eq!(tiers, vec![false, true]);
        fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "two-tiers".into(),
            recording_id: "rec".into(),
            session_generation: 3,
            ..Default::default()
        })
        .unwrap();
        fake.emit_synthetic_frame("two-tiers");
        let recordings: Vec<_> = fake
            .drain_events()
            .into_iter()
            .filter_map(|event| match event {
                BackendEvent::RecordingChunk(event) => Some(event),
                _ => None,
            })
            .collect();
        assert_eq!(recordings.len(), 2);
        assert_ne!(recordings[0].still_image, recordings[1].still_image);
        let frames: Vec<_> = recordings
            .iter()
            .map(|recording| {
                let media_packet::Packet::Video(video) =
                    recording.packet.as_ref().unwrap().packet.as_ref().unwrap()
                else {
                    panic!("expected a recorded video frame");
                };
                assert!(recording.captured_unix_us > 0);
                assert_eq!(recording.captured_unix_us, video.captured_unix_us);
                &video.data
            })
            .collect();
        assert_ne!(frames[0], frames[1]);
    }

    #[test]
    fn unsized_viewer_leaves_recording_available_and_positive_size_starts_live_media() {
        let mut fake = FakeBackend::default();
        fake.start_session(StartSessionRequest {
            tab_id: "no-viewport".into(),
            session_generation: 3,
            ..Default::default()
        })
        .unwrap();
        assert!(fake.poll(true).is_empty());
        fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "no-viewport".into(),
            session_generation: 3,
            recording_id: "rec-viewport".into(),
            ..Default::default()
        })
        .unwrap();
        let recording = fake.drain_events();
        assert!(
            matches!(recording.as_slice(), [BackendEvent::RecordingChunk(chunk)]
                if matches!(chunk.packet.as_ref().and_then(|packet| packet.packet.as_ref()),
                    Some(media_packet::Packet::Video(video)) if video.codec == MediaCodec::H264 as i32
                        && video.encoded_width == 16 && video.data.starts_with(&[0, 0, 0, 1, 0x65])
                        && video.codec_config.starts_with(&[0, 0, 0, 1, 0x67])
                )
            )
        );
        let config = |width, height| UpdateStreamConfigRequest {
            tab_id: "no-viewport".into(),
            session_generation: 3,
            stream_config: Some(crate::proto::leapmux::v1::MediaStreamConfig {
                max_width: width,
                max_height: height,
                ..Default::default()
            }),
            ..Default::default()
        };
        fake.update_stream_config(config(640, 480)).unwrap();
        assert!(fake
            .drain_events()
            .iter()
            .any(|event| matches!(event, BackendEvent::MediaPacket(_))));
        fake.update_stream_config(config(0, 480)).unwrap();
        assert!(fake
            .drain_events()
            .iter()
            .all(|event| matches!(event, BackendEvent::RecordingChunk(_))));
    }

    #[test]
    fn fake_backend_enforces_generations_redaction_and_protected_state_teardown() {
        let mut fake = FakeBackend::default();
        let start = fake
            .start_session(StartSessionRequest {
                tab_id: "c1".into(),
                mode: ComputerSessionMode::Physical as i32,
                display_id: String::new(),
                session_generation: 3,
            })
            .unwrap();
        assert_eq!(start.session_generation, 3);
        assert_eq!(start.displays.len(), 2);

        // Stale generation is rejected.
        let stale = fake.executed(ExecuteActionRequest {
            tab_id: "c1".into(),
            session_generation: 2,
            action: Some(samples::action("click", at(10.0, 10.0))),
            ..Default::default()
        });
        assert_eq!(
            stale.unwrap_err().reason,
            RpcErrorReason::ComputerGenerationStale
        );

        // A snapshot hides only the value of a password field.
        let snap = fake
            .inspected(InspectRequest {
                tab_id: "c1".into(),
                session_generation: 3,
                req: Some(InspectComputerRequest {
                    tab_id: "c1".into(),
                    query: Some(Query::Snapshot(ComputerRefsQuery::default())),
                    ..Default::default()
                }),
            })
            .unwrap();
        let Some(InspectResult::Snapshot(snapshot)) = snap.resp.unwrap().result else {
            panic!("the reply is a snapshot");
        };
        let txt = snapshot.text;
        assert!(txt.contains("Run Tests"));
        assert!(txt.contains("API Token") && !txt.contains(PASSWORD_VALUE));
        assert!(txt.contains("Master Password"));

        // Hold a key and mouse button, then lose the authority -> atomic teardown releases both.
        fake.executed(ExecuteActionRequest {
            tab_id: "c1".into(),
            session_generation: 3,
            action: Some(key("key_down", "Meta")),
            ..Default::default()
        })
        .unwrap();
        fake.executed(ExecuteActionRequest {
            tab_id: "c1".into(),
            session_generation: 3,
            action: Some(samples::action("mouse_down", at(0.0, 0.0))),
            ..Default::default()
        })
        .unwrap();

        assert_eq!(fake.sessions["c1"].held.lock().key_names(), ["Meta"]);
        assert!(fake.sessions["c1"].held.lock().buttons().eq([Button::Left]));
        let lost = ComputerBlockedReason::SessionAuthorityLost;
        fake.inject_protected_state("c1", lost, "lost");
        assert!(fake.sessions["c1"].held.lock().is_empty());

        // Actions and hit-test are rejected while protected state holds.
        let blocked = fake.hit_test(HitTestRequest {
            tab_id: "c1".into(),
            session_generation: 3,
            req: Some(HitTestComputerElementRequest {
                tab_id: "c1".into(),
                x: 150.0,
                y: 100.0,
                ..Default::default()
            }),
        });
        assert_eq!(
            blocked.unwrap_err().reason,
            RpcErrorReason::ComputerAwaitingHandback
        );

        let events = fake.drain_events();
        let auth = events.iter().find_map(|e| match e {
            BackendEvent::SessionAuthority(ev) => Some(ev),
            _ => None,
        });
        let auth = auth.expect("SessionAuthorityEvent emitted");
        assert!(!auth.authority_available);
    }

    #[test]
    fn control_file_triggers_protected_state_recovery_and_frames_on_poll() {
        let dir = std::env::temp_dir().join(format!("lmx-fake-ctl-{}", std::process::id()));
        let _ = std::fs::create_dir_all(&dir);
        let ctl = dir.join("control.txt");
        std::fs::write(&ctl, "").unwrap();

        let mut fake = FakeBackend::default().with_control_file(ctl.clone());
        fake.start_session(StartSessionRequest {
            tab_id: "c-ctl".into(),
            mode: ComputerSessionMode::Physical as i32,
            session_generation: 1,
            display_id: String::new(),
        })
        .unwrap();
        fake.update_stream_config(viewer_config("c-ctl", 1))
            .unwrap();
        let _ = fake.drain_events();

        let commands = "queue_action_media_then_stop c-ctl\n";
        let request = |generation| StartSessionRequest {
            tab_id: "c-ctl".into(),
            mode: ComputerSessionMode::Physical as i32,
            session_generation: generation,
            ..Default::default()
        };
        std::fs::write(&ctl, commands).unwrap();
        let evs = fake.poll(true);
        let stopped = evs.iter().find_map(|e| match e {
            BackendEvent::SessionAuthority(ev) => Some(ev),
            _ => None,
        });
        assert!(!stopped.expect("stop event").authority_available);

        assert!(evs.iter().all(|event| event.session_payload().is_none()));
        assert_eq!(fake.sessions["c-ctl"].action_count, 0);
        assert!(fake.sessions["c-ctl"].queued_action.is_none());
        assert!(fake.start_session(request(2)).is_err());
        std::fs::write(&ctl, format!("{commands}recover c-ctl\nframe c-ctl\n")).unwrap();
        let evs2 = fake.poll(true);
        assert!(evs2.iter().any(|e| matches!(
            e,
            BackendEvent::SessionAuthority(ev) if ev.authority_available && ev.session_generation == 1
        )));
        assert!(!evs2
            .iter()
            .any(|e| matches!(e, BackendEvent::MediaPacket(_))));
        assert!(fake.start_session(request(1)).is_err());
        fake.start_session(request(2)).unwrap();
        fake.update_stream_config(viewer_config("c-ctl", 2))
            .unwrap();
        assert!(fake
            .drain_events()
            .iter()
            .any(|event| event.session_payload() == Some(("c-ctl", 2))));
        let _ = std::fs::remove_dir_all(&dir);
    }

    fn started_fake(tab_id: &str) -> FakeBackend {
        let mut fake = FakeBackend::default();
        fake.start_session(StartSessionRequest {
            tab_id: tab_id.into(),
            mode: ComputerSessionMode::Physical as i32,
            session_generation: 1,
            ..Default::default()
        })
        .unwrap();
        fake.update_stream_config(viewer_config(tab_id, 1)).unwrap();
        fake.drain_events();
        fake
    }

    fn act(
        fake: &mut FakeBackend,
        tab_id: &str,
        action: ComputerAction,
    ) -> Result<ExecuteActionResponse, BackendError> {
        fake.executed(ExecuteActionRequest {
            tab_id: tab_id.into(),
            session_generation: 1,
            action: Some(action),
            ..Default::default()
        })
    }

    fn inspect(
        fake: &mut FakeBackend,
        tab_id: &str,
        query: Query,
    ) -> Result<InspectResult, BackendError> {
        let reply = fake.inspected(InspectRequest {
            tab_id: tab_id.into(),
            session_generation: 1,
            req: Some(InspectComputerRequest {
                query: Some(query),
                ..Default::default()
            }),
        })?;
        let reply = reply.resp.unwrap();
        assert_eq!(reply.session_generation, 1);
        Ok(reply.result.unwrap())
    }

    fn screenshot_query() -> Query {
        Query::Screenshot(ComputerScreenshotQuery::default())
    }

    fn snapshot_of(fake: &mut FakeBackend, tab_id: &str, preserve_refs: bool) -> ComputerSnapshot {
        let query = Query::Snapshot(ComputerRefsQuery {
            preserve_refs,
            ..Default::default()
        });
        match inspect(fake, tab_id, query) {
            Ok(InspectResult::Snapshot(snapshot)) => snapshot,
            other => panic!("{other:?}"),
        }
    }

    #[test]
    fn an_action_that_every_native_backend_refuses_fails() {
        let mut fake = started_fake("refuse");
        let refused = act(&mut fake, "refuse", ComputerAction::default());
        assert_eq!(refused.unwrap_err().code, 3);
        assert_eq!(fake.sessions["refuse"].action_count, 0);
    }

    #[test]
    fn a_password_field_takes_input_and_its_value_is_in_no_reply() {
        let mut fake = started_fake("password");
        let snapshot = snapshot_of(&mut fake, "password", false);
        let password = snapshot
            .elements
            .iter()
            .find(|element| element.role == "secure_text_field")
            .unwrap();
        assert_eq!(password.name, "API Token");
        assert!(password.redacted);
        let pick = fake
            .hit_test(HitTestRequest {
                tab_id: "password".into(),
                session_generation: 1,
                req: Some(HitTestComputerElementRequest {
                    x: 130.0,
                    y: 170.0,
                    ..Default::default()
                }),
            })
            .unwrap()
            .pick
            .unwrap();
        assert_eq!(pick.name, "API Token");
        for reply in [format!("{snapshot:?}"), format!("{pick:?}")] {
            assert!(!reply.contains(PASSWORD_VALUE), "{reply}");
        }
        for kind in ["click", "fill"] {
            let action = samples::action(kind, by_ref(&password.ref_id));
            act(&mut fake, "password", action).unwrap();
        }
    }

    /// Writes a command of the control file, and returns the events of the next poll.
    fn command(fake: &mut FakeBackend, command: &str) -> Vec<BackendEvent> {
        let path = fake.control_file.clone().expect("the fake has a file");
        let mut file = std::fs::OpenOptions::new()
            .append(true)
            .create(true)
            .open(path)
            .unwrap();
        writeln!(file, "{command}").unwrap();
        drop(file);
        fake.poll(true)
    }

    #[test]
    fn an_interrupted_session_continues_without_a_handback() {
        let directory = tempfile::tempdir().unwrap();
        let mut fake = started_fake("tab").with_control_file(directory.path().join("control"));
        fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "tab".into(),
            recording_id: "rec".into(),
            session_generation: 1,
            ..Default::default()
        })
        .unwrap();
        let hold = |fake: &mut FakeBackend| act(fake, "tab", key("key_down", "Shift"));
        hold(&mut fake).unwrap();
        fake.drain_events();
        // The viewer received each picture, so the next one has credit.
        fake.apply_media_feedback(MediaFeedbackPush {
            tab_id: "tab".into(),
            session_generation: 1,
            feedback: Some(crate::proto::leapmux::v1::MediaFeedback {
                last_decoded_seq: fake.sessions["tab"].core.flow.last_packet_seq(),
                ..Default::default()
            }),
            ..Default::default()
        })
        .unwrap();

        let begin = command(&mut fake, "interrupt tab");
        assert!(
            matches!(begin.as_slice(), [BackendEvent::Interruption(event)]
                if event.message == INTERRUPTED && event.session_generation == 1),
            "{begin:?}"
        );
        assert!(fake.sessions["tab"].held.lock().is_empty());
        // No picture leaves, and each action and each read fails at once.
        assert!(command(&mut fake, "frame tab").is_empty());
        let screenshot = inspect(&mut fake, "tab", screenshot_query());
        let pick = fake.hit_test(HitTestRequest {
            tab_id: "tab".into(),
            session_generation: 1,
            req: Some(HitTestComputerElementRequest::default()),
        });
        for error in [
            hold(&mut fake).unwrap_err(),
            screenshot.unwrap_err(),
            pick.unwrap_err(),
        ] {
            assert_eq!(error.reason, RpcErrorReason::ComputerInterrupted);
            assert_eq!(error.message, INTERRUPTED);
        }
        assert!(command(&mut fake, "interrupt tab").is_empty());

        let end = command(&mut fake, "end_interruption tab");
        let [BackendEvent::Interruption(event), BackendEvent::MediaPacket(live), BackendEvent::RecordingChunk(recorded)] =
            end.as_slice()
        else {
            panic!("{end:?}");
        };
        assert_eq!(event.message, "");
        assert!(matches!(
            live.packet.as_ref().and_then(|packet| packet.packet.as_ref()),
            Some(media_packet::Packet::Video(video)) if video.keyframe && video.seq > 1
        ));
        assert_eq!(recorded.recording_id, "rec");
        hold(&mut fake).unwrap();
    }

    #[test]
    fn a_scene_shows_its_pictures_and_changes_with_its_first_click() {
        let mut fake = FakeBackend::default().with_scene(crate::fake_scene::tests::scene());
        assert_eq!(fake.availability().diagnostics, Vec::<String>::new());
        let start = StartSessionRequest {
            tab_id: "tab".into(),
            session_generation: 1,
            ..Default::default()
        };
        fake.start_session(start).unwrap();
        fake.update_stream_config(viewer_config("tab", 1)).unwrap();
        fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "tab".into(),
            session_generation: 1,
            recording_id: "rec".into(),
            ..Default::default()
        })
        .unwrap();
        let pictures = |fake: &mut FakeBackend| {
            fake.drain_events();
            fake.apply_media_feedback(MediaFeedbackPush {
                tab_id: "tab".into(),
                session_generation: 1,
                feedback: Some(crate::proto::leapmux::v1::MediaFeedback {
                    last_decoded_seq: fake.sessions["tab"].core.flow.last_packet_seq(),
                    request_keyframe: true,
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap();
            let mut pictures = Vec::new();
            for event in fake.drain_events() {
                let packet = match event {
                    BackendEvent::MediaPacket(event) => event.packet,
                    BackendEvent::RecordingChunk(chunk) => chunk.packet,
                    event => panic!("{event:?}"),
                };
                match packet.unwrap().packet {
                    Some(media_packet::Packet::Video(video)) => pictures.push(video.data),
                    packet => panic!("{packet:?}"),
                }
            }
            pictures
        };
        let scene = fake.scene.clone().unwrap();
        let shown = |state: &SceneState| [state.live.data.clone(), state.recorded.data.clone()];
        assert_eq!(pictures(&mut fake), shown(&scene.before));

        let compared = |fake: &mut FakeBackend, kind| {
            let reply = fake.executed(ExecuteActionRequest {
                tab_id: "tab".into(),
                session_generation: 1,
                action: Some(samples::action(kind, at(2.0, 3.0))),
                verify_effect: true,
            });
            reply.unwrap().effect.unwrap().changed_rect
        };
        let found = fake.elements();
        assert_eq!(found.len(), 1);
        assert_eq!(found[0].name, "Export");
        assert_eq!(compared(&mut fake, "move"), None);
        assert_eq!(pictures(&mut fake), shown(&scene.before));
        assert_eq!(compared(&mut fake, "click"), Some(scene.change));
        assert_eq!(pictures(&mut fake), shown(&scene.after));
    }

    #[test]
    fn a_scene_without_the_accessibility_permission_starts_no_session() {
        let mut scene = crate::fake_scene::tests::scene();
        scene.accessibility_granted = false;
        let mut fake = FakeBackend::default().with_scene(scene);
        let availability = fake.availability();
        assert!(!availability.accessibility_granted);
        let start = StartSessionRequest {
            tab_id: "tab".into(),
            session_generation: 1,
            ..Default::default()
        };
        let error = fake.start_session(start).unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable);
        assert!(error.message.contains("Override System Protections"));
        assert_eq!(error.message, availability.accessibility_help);
    }

    #[test]
    fn a_pause_replaces_an_interruption_and_a_new_start_can_begin_with_one() {
        let directory = tempfile::tempdir().unwrap();
        let mut fake = started_fake("tab").with_control_file(directory.path().join("control"));
        command(&mut fake, "interrupt tab");
        let pause = command(&mut fake, "stop_shortcut tab");
        assert!(matches!(
            pause.as_slice(),
            [BackendEvent::SessionAuthority(_)]
        ));
        let error = inspect(&mut fake, "tab", screenshot_query()).unwrap_err();
        assert_eq!(error.message, STOP_SHORTCUT_PRESSED);
        // The pause replaced it, so its end needs no event.
        assert!(command(&mut fake, "end_interruption tab").is_empty());

        command(&mut fake, "interrupt tab");
        command(&mut fake, "recover tab");
        fake.start_session(StartSessionRequest {
            tab_id: "tab".into(),
            session_generation: 2,
            ..Default::default()
        })
        .unwrap();
        fake.update_stream_config(viewer_config("tab", 2)).unwrap();
        let events = fake.drain_events();
        assert!(
            matches!(events.as_slice(), [BackendEvent::Interruption(event)]
                if event.session_generation == 2 && !event.message.is_empty()),
            "{events:?}"
        );
    }

    #[test]
    fn a_refused_stop_shortcut_changes_nothing() {
        let mut fake = started_fake("stop");
        let escape = |kind, modifiers| samples::with_modifiers(key(kind, "Escape"), modifiers);
        let with_shift = || escape("press", &[ComputerModifier::Shift]);
        act(&mut fake, "stop", key("key_down", "Control")).unwrap();
        act(&mut fake, "stop", with_shift()).unwrap();
        let with_alt = escape("key_down", &[ComputerModifier::Alt]);
        let refused = act(&mut fake, "stop", with_alt).unwrap_err();
        assert_eq!(refused.code, 3);
        assert_eq!(fake.sessions["stop"].held.lock().key_names(), ["Control"]);
        assert_eq!(fake.sessions["stop"].action_count, 2);

        fake.update_policy(crate::backend::PanicHotkey::ControlShift);
        act(&mut fake, "stop", with_shift()).unwrap_err();
        // A viewer releases each of its keys, also the one that was refused.
        act(&mut fake, "stop", key("key_up", "Escape")).unwrap();
        act(&mut fake, "stop", key("key_up", "Control")).unwrap();
        assert!(fake.sessions["stop"].held.lock().is_empty());

        // Nobody sits at a virtual desktop, and no shortcut stops its control.
        fake.sessions.get_mut("stop").unwrap().mode = ComputerSessionMode::Virtual;
        let stop = escape("press", &[ComputerModifier::Control, ComputerModifier::Alt]);
        act(&mut fake, "stop", stop).unwrap();
    }

    #[test]
    fn only_the_stop_of_the_present_recording_gives_its_last_picture() {
        let mut fake = started_fake("rec");
        let stop = |recording_id: &str| StopRecordingEncoderRequest {
            tab_id: "rec".into(),
            recording_id: recording_id.into(),
        };
        let recorded = |fake: &mut FakeBackend| {
            let events = fake.drain_events();
            assert!(events
                .iter()
                .all(|event| matches!(event, BackendEvent::RecordingChunk(_))));
            events.len()
        };
        fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "rec".into(),
            recording_id: "second".into(),
            session_generation: 1,
            ..Default::default()
        })
        .unwrap();
        fake.drain_events();
        for (recording_id, pictures) in [("first", 0), ("second", 1), ("second", 0)] {
            fake.stop_recording_encoder(stop(recording_id)).unwrap();
            assert_eq!(recorded(&mut fake), pictures, "{recording_id}");
        }
    }

    #[test]
    fn private_entry_keeps_the_primary_video_and_refuses_a_recording() {
        let mut fake = started_fake("private");
        fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "private".into(),
            recording_id: "before".into(),
            session_generation: 1,
            ..Default::default()
        })
        .unwrap();
        let Ok(InspectResult::Screenshot(shot)) = inspect(&mut fake, "private", screenshot_query())
        else {
            panic!("the reply is a screenshot");
        };
        fake.update_overlay(UpdateOverlayRequest {
            tab_id: "private".into(),
            session_generation: 1,
            private_entry: true,
            ..Default::default()
        })
        .unwrap();
        assert!(fake.drain_events().is_empty());
        // Give the credit of the earlier frames back.
        fake.apply_media_feedback(MediaFeedbackPush {
            tab_id: "private".into(),
            session_generation: 1,
            feedback: Some(crate::proto::leapmux::v1::MediaFeedback {
                last_decoded_seq: u64::MAX,
                ..Default::default()
            }),
            ..Default::default()
        })
        .unwrap();

        act(&mut fake, "private", samples::action("move", at(0.0, 0.0))).unwrap();
        let events = fake.drain_events();
        assert!(
            matches!(events.as_slice(), [BackendEvent::MediaPacket(event)] if !event.low_tier),
            "{events:?}"
        );
        // A viewer of the low tier that comes now waits for the end of Private Entry.
        let viewer = |max_width| MediaStreamConfig {
            max_width,
            max_height: 360,
            ..Default::default()
        };
        fake.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "private".into(),
            session_generation: 1,
            stream_config: Some(viewer(640)),
            low_tier_config: Some(viewer(320)),
            ..Default::default()
        })
        .unwrap();
        let events = fake.drain_events();
        assert!(
            matches!(events.as_slice(), [BackendEvent::MediaPacket(event)] if !event.low_tier),
            "{events:?}"
        );
        let refused = fake.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "private".into(),
            recording_id: "during".into(),
            session_generation: 1,
            ..Default::default()
        });
        assert_eq!(
            refused.unwrap_err().reason,
            RpcErrorReason::ComputerHostPaused
        );
        let target = samples::in_shot(&shot.shot_id, 1.0, 1.0);
        let stale_shot = act(&mut fake, "private", samples::action("click", target));
        assert!(stale_shot.is_err(), "Private Entry forgets the screenshots");
    }

    fn snapshot(fake: &mut FakeBackend, tab_id: &str, preserve_refs: bool) -> Vec<String> {
        let snapshot = snapshot_of(fake, tab_id, preserve_refs);
        let refs = snapshot.elements.into_iter().map(|element| element.ref_id);
        refs.collect()
    }

    fn click_ref(ref_id: &str) -> ComputerAction {
        samples::action("click", by_ref(ref_id))
    }

    #[test]
    fn a_wait_keeps_the_refs_and_the_element_query_reads_one_of_them() {
        let mut fake = started_fake("refs");
        let refs = snapshot(&mut fake, "refs", false);
        assert_eq!(snapshot(&mut fake, "refs", true), ["", "", ""]);
        let element = |fake: &mut FakeBackend, ref_id: &str| {
            inspect(fake, "refs", Query::Element(ref_id.into()))
        };
        let Ok(InspectResult::Element(found)) = element(&mut fake, &refs[0]) else {
            panic!("the reply is an element");
        };
        assert_eq!(found.ref_id, refs[0]);
        assert_eq!(found.name, "Run Tests");
        assert_eq!(found.app_name, "Demo Editor");
        assert_eq!(element(&mut fake, "e0").unwrap_err().code, 5);

        let clicked = act(&mut fake, "refs", click_ref(&refs[0])).unwrap();
        assert_eq!(
            clicked.pointer.map(|point| (point.x, point.y)),
            Some((180.0, 108.0))
        );
        snapshot(&mut fake, "refs", false);
        assert_eq!(
            act(&mut fake, "refs", click_ref(&refs[0]))
                .unwrap_err()
                .code,
            5,
            "a new snapshot replaces the refs"
        );
    }

    #[test]
    fn a_pick_and_a_text_block_have_refs_that_an_action_accepts() {
        let mut fake = started_fake("pick");
        let pick = |fake: &mut FakeBackend, y| {
            fake.hit_test(HitTestRequest {
                tab_id: "pick".into(),
                session_generation: 1,
                req: Some(HitTestComputerElementRequest {
                    tab_id: "pick".into(),
                    x: 150.0,
                    y,
                    ..Default::default()
                }),
            })
            .unwrap()
            .pick
            .unwrap()
        };
        let button = pick(&mut fake, 100.0);
        let password = pick(&mut fake, 170.0);
        assert_ne!(button.ref_id, password.ref_id);
        assert_eq!(pick(&mut fake, 100.0).ref_id, button.ref_id);
        assert_eq!(button.pick_id, "", "the Worker assigns the pick ID");
        assert_eq!(password.name, "API Token");
        snapshot(&mut fake, "pick", false);
        act(&mut fake, "pick", click_ref(&button.ref_id)).unwrap();
        act(&mut fake, "pick", click_ref(&password.ref_id)).unwrap();

        let query = Query::Ocr(ComputerTextQuery::default());
        let Ok(InspectResult::Ocr(text)) = inspect(&mut fake, "pick", query) else {
            panic!("the reply is a recognized text");
        };
        let block = &text.blocks[0].ref_id;
        assert!(text.text.starts_with(&format!("[{block}] ")));
        act(&mut fake, "pick", click_ref(block)).unwrap();
        let mut part = |text: &str| {
            let part = ComputerLinePart {
                ref_id: block.clone(),
                text: text.into(),
            };
            let target = Some(computer_target::Target::LinePart(part).into());
            act(&mut fake, "pick", samples::action("click", target))
                .map(|reply| reply.pointer.unwrap())
        };
        let button = text.blocks[0].bounds.unwrap();
        let (word, line) = (part("tests").unwrap(), part("Run Tests").unwrap());
        assert!((line.x - (button.x + button.width / 2.0)).abs() < 1e-6);
        assert!(word.x > line.x && word.x < button.x + button.width);
        assert_eq!(word.y, line.y);
        assert_eq!(part("Stop").unwrap_err().code, 5);
        assert_eq!(part(" ").unwrap_err().code, 3);
    }

    #[test]
    fn a_recognition_gives_only_the_lines_with_the_text() {
        let mut fake = started_fake("text");
        let mut blocks = |text: &str| {
            let query = Query::Ocr(ComputerTextQuery {
                text: text.into(),
                preserve_refs: true,
                ..Default::default()
            });
            match inspect(&mut fake, "text", query) {
                Ok(InspectResult::Ocr(reply)) => reply.blocks,
                other => panic!("{other:?}"),
            }
        };
        for text in ["", "run tests", "Run", "n t"] {
            assert_eq!(blocks(text).len(), 1, "{text}");
        }
        assert_eq!(blocks("Run Tests")[0].ref_id, "", "a wait keeps the refs");
        for text in ["Stop", "RunTests"] {
            assert_eq!(blocks(text), [], "{text}");
        }
    }

    #[test]
    fn only_an_absent_target_is_refused() {
        let mut fake = started_fake("target");
        let mut code = |action: ComputerAction| match act(&mut fake, "target", action) {
            Ok(_) => 0,
            Err(error) => error.code,
        };
        let click = |x| samples::action("click", at(x, 100.0));
        assert_eq!(code(click(100.0)), 0);
        // A password manager is an ordinary application.
        assert_eq!(code(click(900.0)), 0);
        assert_eq!(code(samples::drag(at(100.0, 100.0), at(900.0, 100.0))), 0);
        let app = samples::app;
        assert_eq!(code(app("app_focus", "Demo Editor")), 0);
        assert_eq!(code(app("app_focus", "Calculator")), 5);
        assert_eq!(code(app("app_quit", "1Password")), 0);
        assert_eq!(code(app("app_open", "1Password")), 0);
        let window = |window_id: &str| samples::window("window_close", window_id, 0.0, 0.0);
        assert_eq!(code(window("win-editor")), 0);
        assert_eq!(code(window("win-none")), 5);
        assert_eq!(code(window("win-vault")), 0);
        let expecting =
            |app: &str| samples::expecting(samples::action("move", at(100.0, 100.0)), app, "");
        assert_eq!(code(expecting("demo editor")), 0);
        assert_eq!(code(expecting("Calculator")), 9);
        let press = |modifier| samples::with_modifiers(key("press", "c"), &[modifier]);
        assert_eq!(code(press(ComputerModifier::Control)), 0);
        assert_eq!(code(press(ComputerModifier::Unspecified)), 3);
    }

    #[test]
    fn a_reply_states_whether_an_input_is_still_down() {
        let mut fake = started_fake("release");
        let nothing = fake.release_held_inputs("release", 1).unwrap();
        assert!(nothing.held_inputs_released);
        act(&mut fake, "release", key("key_down", "Shift")).unwrap();
        assert!(!fake.sessions["release"].held.lock().is_empty());
        let released = fake.release_held_inputs("release", 1).unwrap();
        assert!(released.held_inputs_released);
        assert!(fake.sessions["release"].held.lock().is_empty());
        let unknown = fake.release_held_inputs("unknown", 1).unwrap();
        assert!(unknown.held_inputs_released);
    }

    #[test]
    fn generation_zero_and_an_unknown_display_are_refused() {
        let mut fake = started_fake("strict");
        let refused = fake.executed(ExecuteActionRequest {
            tab_id: "strict".into(),
            action: Some(click_ref("e0")),
            ..Default::default()
        });
        assert_eq!(
            refused.unwrap_err().reason,
            RpcErrorReason::ComputerGenerationStale
        );
        let start = |tab_id: &str, session_generation, display_id: &str| StartSessionRequest {
            tab_id: tab_id.into(),
            session_generation,
            display_id: display_id.into(),
            ..Default::default()
        };
        let zero = fake.start_session(start("zero", 0, "")).unwrap_err();
        assert_eq!(zero.reason, RpcErrorReason::ComputerGenerationStale);
        let unknown = fake.start_session(start("other", 1, "display-9"));
        assert_eq!(unknown.unwrap_err().code, 5);
    }

    #[test]
    fn an_action_compares_the_screen_only_on_request() {
        let mut fake = started_fake("verify");
        let mut effect = |action, verify_effect| {
            fake.executed(ExecuteActionRequest {
                tab_id: "verify".into(),
                session_generation: 1,
                action: Some(action),
                verify_effect,
            })
            .unwrap()
            .effect
            .unwrap()
        };
        let to_corner = || samples::action("move", at(0.0, 0.0));
        let unverified = ComputerActionEffectStatus::Unverified;
        let confirmed = ComputerActionEffectStatus::Confirmed;
        assert_eq!(effect(to_corner(), false).status(), unverified);
        // The simulated desktop paints a change but exposes no field value.
        let fill = effect(samples::fill(at(10.0, 10.0), "pear"), true);
        assert_eq!(fill.status(), unverified);
        let moved = effect(to_corner(), true);
        assert_eq!(moved.status(), confirmed);
        assert!(moved.changed_rect.is_some());
        // The clipboard changes nothing on the screen.
        let written = effect(samples::clipboard_write("text"), true);
        assert_eq!(written.status(), confirmed);
        assert_eq!(written.changed_rect, None);
    }

    #[test]
    fn each_live_frame_states_its_display() {
        let mut fake = started_fake("display");
        fake.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "display".into(),
            session_generation: 1,
            display_id: "display-2".into(),
            ..Default::default()
        })
        .unwrap();
        let displays: Vec<_> = fake
            .drain_events()
            .into_iter()
            .filter_map(|event| match event {
                BackendEvent::MediaPacket(event) => match event.packet?.packet? {
                    media_packet::Packet::Video(video) => Some(video.display_id),
                    _ => None,
                },
                _ => None,
            })
            .collect();
        assert_eq!(displays, ["display-2"]);
    }

    #[test]
    fn the_action_log_holds_each_performed_action_without_its_text() {
        let dir = tempfile::tempdir().unwrap();
        let control = dir.path().join("control.txt");
        let mut fake = started_fake("log").with_control_file(control);
        let click = samples::with_button(
            samples::action("click", at(100.0, 100.0)),
            ComputerMouseButton::Right,
        );
        let secret = "hunter2";
        let performed = [
            samples::with_modifiers(click, &[ComputerModifier::Shift]),
            samples::text(secret),
            samples::clipboard_write(secret),
            samples::fill(at(1.0, 2.0), secret),
            samples::menu(&["File", "Save"]),
        ];
        for action in performed {
            act(&mut fake, "log", action).unwrap();
        }
        for refused in [
            samples::window("window_close", "win-none", 0.0, 0.0),
            ComputerAction::default(),
        ] {
            act(&mut fake, "log", refused).unwrap_err();
        }

        let log = std::fs::read_to_string(dir.path().join("control.txt.actions")).unwrap();
        assert!(log.ends_with('\n'));
        assert!(!log.contains(secret));
        assert!(!log.contains("text"));
        let lines: Vec<serde_json::Value> = log
            .lines()
            .map(|line| serde_json::from_str(line).unwrap())
            .collect();
        let kinds: Vec<_> = lines.iter().map(|line| line["kind"].clone()).collect();
        assert_eq!(kinds, ["click", "type", "clipboard_write", "fill", "menu"]);
        assert_eq!(
            lines[0],
            json!({
                "tab_id": "log", "kind": "click", "key": "", "modifiers": ["shift"],
                "button": "right", "ref_id": "", "x": 100.0, "y": 100.0,
                "end_x": 0.0, "end_y": 0.0, "delta_x": 0.0, "delta_y": 0.0,
                "app": "", "window_id": "", "menu_path": [],
            })
        );
        assert_eq!(lines[4]["menu_path"], json!(["File", "Save"]));
    }

    /// The E2E tests compare these words and values.
    #[test]
    fn the_action_log_states_each_action_in_flat_values() {
        let scroll = samples::scroll(None, (3.0, -4.0));
        let alt = [ComputerModifier::Control, ComputerModifier::Alt];
        for (action, kind, values) in [
            (
                samples::action("move", at(1.0, 2.0)),
                "move",
                json!({"x": 1.0, "y": 2.0}),
            ),
            (
                samples::action("dblclick", by_ref("e2")),
                "dblclick",
                json!({"ref_id": "e2", "button": "left"}),
            ),
            (
                samples::action("triple_click", at(1.0, 2.0)),
                "triple_click",
                json!({"button": "left"}),
            ),
            (
                samples::action("mouse_down", at(1.0, 2.0)),
                "mouse_down",
                json!({"button": "left"}),
            ),
            (
                samples::action("mouse_up", at(1.0, 2.0)),
                "mouse_up",
                json!({"button": "left"}),
            ),
            (
                samples::drag(at(1.0, 2.0), at(3.0, 4.0)),
                "drag",
                json!({"x": 1.0, "y": 2.0, "end_x": 3.0, "end_y": 4.0}),
            ),
            (
                samples::drag(by_ref("e1"), by_ref("e2")),
                "drag",
                json!({"ref_id": "e1", "end_ref_id": "e2"}),
            ),
            (
                scroll,
                "scroll",
                json!({"x": 0.0, "delta_x": 3.0, "delta_y": -4.0}),
            ),
            (
                samples::with_modifiers(key("key_down", "a"), &alt),
                "key_down",
                json!({"key": "a", "modifiers": ["ctrl", "alt"]}),
            ),
            (
                samples::with_modifiers(key("press", "a"), &[ComputerModifier::Meta]),
                "press",
                json!({"modifiers": ["meta"]}),
            ),
            (
                key("key_up", "a"),
                "key_up",
                json!({"key": "a", "modifiers": []}),
            ),
            (
                samples::app("app_open", "Notes"),
                "app_open",
                json!({"app": "Notes"}),
            ),
            (
                samples::app("app_focus", "Notes"),
                "app_focus",
                json!({"app": "Notes"}),
            ),
            (
                samples::app("app_quit", "Notes"),
                "app_quit",
                json!({"app": "Notes"}),
            ),
            (
                samples::run(&["/usr/bin/curl", "--user=secret"]),
                "app_run",
                json!({"app": "curl"}),
            ),
            (
                samples::window("window_focus", "w1", 0.0, 0.0),
                "window_focus",
                json!({"window_id": "w1"}),
            ),
            (
                samples::window("window_move", "w1", 5.0, 6.0),
                "window_move",
                json!({"window_id": "w1", "x": 5.0, "y": 6.0}),
            ),
            (
                samples::window("window_resize", "w1", 5.0, 6.0),
                "window_resize",
                json!({"x": 5.0, "y": 6.0}),
            ),
            (
                samples::window("window_close", "w1", 0.0, 0.0),
                "window_close",
                json!({"window_id": "w1"}),
            ),
        ] {
            let Ok(action) = Action::parse(action) else {
                panic!("{kind} is a valid action");
            };
            let line = log_line("tab", &action.operation);
            assert_eq!(line["kind"], kind);
            for (key, value) in values.as_object().unwrap() {
                assert_eq!(&line[key], value, "{kind} {key}");
            }
            assert!(!line.to_string().contains("secret"), "{line}");
        }
    }

    #[test]
    fn each_kind_of_desktop_starts_a_program() {
        let mut fake = started_fake("run");
        for mode in [ComputerSessionMode::Physical, ComputerSessionMode::Virtual] {
            fake.sessions.get_mut("run").unwrap().mode = mode;
            act(&mut fake, "run", samples::run(&["xeyes"])).unwrap();
        }
        assert_eq!(fake.sessions["run"].action_count, 2);
    }

    #[test]
    fn a_search_returns_only_the_elements_that_match() {
        let mut fake = started_fake("find");
        let mut find = |text: &str, role: &str, limit| {
            let query = Query::Find(ComputerFindQuery {
                text: text.into(),
                role: role.into(),
                limit,
                ..Default::default()
            });
            let found = match inspect(&mut fake, "find", query) {
                Ok(InspectResult::Find(found)) => found,
                other => panic!("{other:?}"),
            };
            let name = |element: &ComputerElement| element.name.clone();
            let names: Vec<_> = found.elements.iter().map(name).collect();
            (names, found)
        };
        let (names, found) = find("run", "AXButton", 0);
        assert_eq!(names, ["Run Tests"]);
        assert!(!found.truncated);
        assert_eq!(find("", "text field", 0).0, ["Master Password"]);
        let nothing: [&str; 0] = [];
        assert_eq!(find("run", "text field", 0).0, nothing);
        // The value of a password field helps no search.
        assert_eq!(find(PASSWORD_VALUE, "", 0).0, nothing);

        assert_eq!(find("o", "", 2).0, ["API Token", "Master Password"]);
        let (names, limited) = find("o", "", 1);
        assert_eq!(names, ["API Token"]);
        assert!(limited.truncated && limited.text.contains("search is incomplete"));

        // An action accepts the refs, as the ones of a snapshot.
        act(&mut fake, "find", click_ref(&limited.elements[0].ref_id)).unwrap();
    }

    #[test]
    fn a_pick_states_its_display_and_whether_it_is_a_region() {
        let mut fake = started_fake("pick");
        let picked = |fake: &mut FakeBackend, x, display_id: &str| {
            let reply = fake.hit_test(HitTestRequest {
                tab_id: "pick".into(),
                session_generation: 1,
                req: Some(HitTestComputerElementRequest {
                    display_id: display_id.into(),
                    x,
                    y: 100.0,
                    ..Default::default()
                }),
            });
            reply.unwrap().pick.unwrap()
        };
        let element = picked(&mut fake, 150.0, "");
        assert_eq!(
            (element.name.as_str(), element.region_pick),
            ("Run Tests", false)
        );
        assert_eq!(element.display_id, "display-1");
        let region = picked(&mut fake, 2000.0, "display-2");
        assert!(region.region_pick && region.ref_id.is_empty());
        assert_eq!(region.display_id, "display-2");
    }

    #[test]
    fn the_synthetic_images_are_valid() {
        let (rgba, width, height) =
            crate::platform::media::decode_png_to_rgba(FAKE_PNG_1X1).unwrap();
        assert_eq!((rgba.len(), width, height), (4, 1, 1));
        let jpeg = crate::platform::media::decode_jpeg_to_rgba(FAKE_JPEG_1X1);
        assert_eq!(jpeg, Ok((vec![128, 128, 128, 255], 1, 1)));
    }

    #[test]
    fn the_host_has_the_name_that_go_gives_it() {
        let expected = match std::env::consts::OS {
            "macos" => "darwin",
            other => other,
        };
        assert_eq!(FakeBackend::default().availability().os, expected);
    }

    #[test]
    fn the_stop_shortcut_pauses_a_session_now_and_once_during_its_next_start() {
        let directory = tempfile::tempdir().unwrap();
        let mut fake = started_fake("tab").with_control_file(directory.path().join("control"));
        let is_stop = |event: &BackendEvent, generation| {
            matches!(event, BackendEvent::SessionAuthority(event)
                if !event.authority_available
                    && event.reason == ComputerBlockedReason::LocalKillSwitch as i32
                    && event.message == STOP_SHORTCUT_PRESSED
                    && event.session_generation == generation)
        };
        // The second command also works while the session is paused.
        let events = command(
            &mut fake,
            "stop_shortcut tab\nstop_next_start tab\nrecover tab",
        );
        assert!(is_stop(&events[0], 1), "{events:?}");
        let mut start = |tab_id: &str, session_generation| {
            // The shortcut ends each physical session, and no virtual one.
            let mode = if tab_id == "tab" {
                ComputerSessionMode::Physical
            } else {
                ComputerSessionMode::Virtual
            };
            let started = fake.start_session(StartSessionRequest {
                tab_id: tab_id.into(),
                mode: mode as i32,
                session_generation,
                ..Default::default()
            });
            assert_eq!(started.unwrap().session_generation, session_generation);
            // A session that paused during its start refuses the configuration.
            let _ = fake.update_stream_config(viewer_config(tab_id, session_generation));
            let events = fake.drain_events();
            fake.recover_authority(tab_id);
            fake.drain_events();
            events
        };
        let is_picture =
            |events: Vec<BackendEvent>| matches!(events.as_slice(), [BackendEvent::MediaPacket(_)]);
        assert!(is_picture(start("other", 1)));
        let stopped = start("tab", 2);
        assert!(
            stopped.len() == 1 && is_stop(&stopped[0], 2),
            "no picture of the start leaves: {stopped:?}"
        );
        assert!(is_picture(start("tab", 3)));
    }

    #[test]
    fn a_pause_is_reported_again_only_after_the_return_of_the_desktop() {
        let directory = tempfile::tempdir().unwrap();
        let mut fake = started_fake("tab").with_control_file(directory.path().join("control"));
        let mut availability = |text: &str| -> Vec<bool> {
            command(&mut fake, &format!("{text} tab"))
                .iter()
                .map(|event| match event {
                    BackendEvent::SessionAuthority(event) => event.authority_available,
                    other => panic!("{other:?}"),
                })
                .collect()
        };
        for (text, reports) in [
            ("recover", &[][..]),
            ("stop_shortcut", &[false]),
            ("stop_shortcut", &[]),
            ("recover", &[true]),
            ("recover", &[]),
            // The shortcut ends only a session that has the control.
            ("stop_shortcut", &[]),
        ] {
            assert_eq!(availability(text), reports, "{text}");
        }
        let reason = ComputerBlockedReason::SessionAuthorityLost;
        for is_reported in [true, false] {
            fake.inject_protected_state("tab", reason, "the desktop went away again");
            assert_eq!(fake.drain_events().len(), usize::from(is_reported));
        }
    }

    #[test]
    fn a_queued_input_never_runs_after_the_command_that_pauses_its_session() {
        let directory = tempfile::tempdir().unwrap();
        let mut fake = started_fake("tab").with_control_file(directory.path().join("control"));
        let events = command(&mut fake, "queue_action_media_then_stop tab");
        assert!(
            matches!(events.as_slice(), [BackendEvent::SessionAuthority(_)]),
            "{events:?}"
        );
        assert_eq!(fake.sessions["tab"].action_count, 0);
    }

    #[test]
    fn a_command_for_each_session_acts_in_the_order_of_the_tab_ids() {
        let dir = tempfile::tempdir().unwrap();
        let control = dir.path().join("control.txt");
        let mut fake = FakeBackend::default().with_control_file(control.clone());
        let tabs: Vec<String> = (b'a'..=b'j').map(|name| char::from(name).into()).collect();
        for tab_id in tabs.iter().rev() {
            fake.start_session(StartSessionRequest {
                tab_id: tab_id.clone(),
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        }
        fake.drain_events();
        std::fs::write(&control, "stop_shortcut *\n").unwrap();
        let paused: Vec<_> = fake
            .poll(true)
            .into_iter()
            .map(|event| match event {
                BackendEvent::SessionAuthority(event) => event.tab_id,
                _ => panic!("a paused session emits no payload"),
            })
            .collect();
        assert_eq!(paused, tabs);
    }

    #[test]
    fn a_page_of_a_recording_has_the_requested_times() {
        let mut fake = FakeBackend::default();
        let mut offsets = |start_offset_ms, max_frames, target_fps| {
            fake.decoded(DecodeRecordingFramesRequest {
                mp4_path: "recording.mp4".into(),
                start_offset_ms,
                max_frames,
                target_fps,
            })
            .unwrap()
            .frames
            .iter()
            .map(|frame| frame.offset_ms)
            .collect::<Vec<_>>()
        };
        assert_eq!(offsets(50, 3, 10), [50, 150, 250]);
        assert_eq!(offsets(50, 3, 0), [50]);
        assert_eq!(offsets(0, 100, 60).len(), 30);
    }
}
