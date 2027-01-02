//! Native macOS `PlatformBackend` coordinating real `ScreenCaptureKit`, `VideoToolbox`,
//! `AudioToolbox` `Opus`, `AVAssetReader`, `CGEvent` + `NSPasteboard` + passive `CGEventTap`,
//! `AXUIElement`, `AppKit` `NSWindowSharingNone` HUD, and continuous monitoring of what ends or
//! interrupts a session.

mod accessibility;
mod action_desktop;
pub(crate) mod bridge;
mod capture;
mod cursor;
mod desktop_window;
mod display_power;
mod hud;
mod input;
mod keyboard;
mod permissions;
#[cfg(test)]
mod test_desktop;

use std::collections::{BTreeMap, BTreeSet};
use std::io::{self, Write};
use std::path::PathBuf;
use std::time::{Duration, Instant};

use super::action::{
    self, Action, AppVerb, KeyPhase, Modifier, Operation, Place, PointerKind, Use,
};
use super::known_elements::KnownElements;
use super::menu::{menu_result, MenuMiss};
use super::pictures::{describe, highest_frame_rate, stream_bitrate_kbps, LOW_TIER_KBPS};
use super::recording::{DECODING_TOO_SLOW, RECORDING_FPS};
use super::request::Transcode;
use super::target;
use super::tracked_input::TrackedInput;
use crate::backend::{
    BackendError, BackendEvent, Execution, Inspection, Job, PlatformBackend, RecognitionRequest,
    HOST_OS, STOP_SHORTCUT_PRESSED,
};
use crate::diff::{compute_action_diff, RgbaFrame, EFFECT_LIMIT, NO_EFFECT_TIME};
use crate::flow::FlowController;
use crate::held_inputs::SharedInput;
use crate::inspect::{self, ElementSearch, FoundElements};
use crate::macos_permissions;
use crate::proto::leapmux::computer_ipc::v1::{
    DecodeRecordingFramesRequest, DecodeRecordingFramesResponse, ExecuteActionRequest,
    ExecuteActionResponse, HitTestRequest, HitTestResponse, InspectRequest, MediaFeedbackPush,
    ReleaseHeldInputsResponse, StartRecordingEncoderRequest, StartSessionRequest,
    StartSessionResponse, StopRecordingEncoderRequest, StopSessionRequest, TranscodeFrameRequest,
    TranscodeFrameResponse, UpdateOverlayRequest, UpdateStreamConfigRequest,
};
use crate::proto::leapmux::v1::{
    inspect_computer_request::Query, inspect_computer_response::Result as InspectResult,
    media_packet, AudioCodec, ComputerActionEffect, ComputerActionEffectStatus, ComputerAppList,
    ComputerAvailability, ComputerBlockedReason, ComputerDisplay, ComputerDisplayList,
    ComputerPick, ComputerRect, ComputerScreenshot, ComputerSessionMode, ComputerSnapshot,
    ComputerWindow, ComputerWindowList, MediaAudioPacket, MediaCursorUpdate, MediaStreamConfig,
    MediaVideoFrame, StillImageFormat,
};
use crate::recognition::recognize;
use crate::runner::Meanwhile;
use crate::session::{
    viewer_has_size, CapturePermit, InputPermit, InterruptionChange, RecordedPicture, SessionCore,
    SoundPermit,
};
use crate::shots::{Element, RefSource, ShotRing};
use crate::stop::{ReleaseAtStop, StopSignal};

use self::accessibility::{AxHandle, AxSnapshot, EnabledTrees, MacAxElement, TreeSwitch};
use self::action_desktop::ActionDesktop;
use self::capture::{
    EncodedVideoPacket, MacCaptureConfig, NativeCaptureStream, NativeVtEncoder, Picture,
    PictureSize, PictureSource, StreamStop,
};
use self::cursor::CursorTracker;
use self::desktop_window::{front_window, shows_indicator, DesktopApp, DesktopWindow};
use self::display_power::DisplayPower;
use self::hud::{indicator_area, MacHudOverlay};
use self::input::{ActionPort, ClickCounter, Clicks, InputEvent, InputSender, NativeInputMonitor};
use self::keyboard::{key_stroke, KeyStroke, KeyboardLayout};
use self::permissions::SessionAuthoritySnapshot;
#[cfg(test)]
use self::test_desktop::TestDesktop;

/// The time between two attempts to hide the control indicator from a capture. Each attempt
/// blocks the backend thread, and with it every video.
const INDICATOR_RETRY_INTERVAL: Duration = Duration::from_secs(1);

/// The time between two attempts to capture a lock screen of which macOS gives no picture.
const CAPTURE_RETRY_INTERVAL: Duration = Duration::from_secs(5);

/// The time between two pictures of the comparison after an action.
const EFFECT_INTERVAL: Duration = Duration::from_millis(20);

/// The quality of a screenshot for an agent. It keeps the complete resolution of the colors.
const SCREENSHOT_JPEG_QUALITY: u8 = 90;

/// The number of elements that a hit reads: the innermost one and its parents.
const MAX_HIT_ELEMENTS: usize = 10;

/// The time to search the applications at a point. One that does not answer takes 0.5 seconds.
const HIT_SEARCH_LIMIT: Duration = Duration::from_secs(2);

const STOP_SHORTCUT_UNSEEN: &str =
    "LeapMux can no longer watch for the stop shortcut on this Mac, so it paused. Hand control back to try again";

/// The path of this program.
fn own_program() -> PathBuf {
    std::env::current_exe().unwrap_or_else(|_| "leapmux-computer-use".into())
}

/// What the user must do for the permission to record the screen. Empty when LeapMux has it.
fn screen_recording_help(snapshot: &SessionAuthoritySnapshot) -> String {
    let program = own_program();
    let app = permissions::app_bundle(&program).to_string_lossy();
    macos_permissions::screen_recording_help(snapshot.screen_recording_granted, &app)
}

/// What the user must do for the permission to control applications. Empty when LeapMux has it.
fn control_help(snapshot: &SessionAuthoritySnapshot) -> String {
    let program = own_program();
    let app = permissions::app_bundle(&program).to_string_lossy();
    macos_permissions::control_help(
        snapshot.control_access(),
        permissions::macos_version(),
        &app,
    )
}

/// Changes an attribute of a process, as `accessibility::switch_tree` does.
type SwitchTree = Box<dyn Fn(i32, &str, bool) -> TreeSwitch>;

/// Selects a menu item of a process, as `accessibility::select_menu_item` does.
type SelectMenu = Box<dyn Fn(&InputPermit, i32, &[String]) -> Result<(), MenuMiss>>;

/// The stream of the low tier. `SessionCore` has its flow control.
struct MacLiveTier {
    config: MacCaptureConfig,
    stream: Option<NativeCaptureStream>,
}

/// A recording, with a capture of its own: a viewer changes the size of the primary stream, and one
/// video file holds one size.
struct ActiveRecording {
    id: String,
    keyframe_interval_ms: i32,
    /// `None` during an interruption. The next stream continues the recording.
    stream: Option<NativeCaptureStream>,
    /// The size of its first picture. Each later one gets the same size, because one video file holds
    /// one size.
    size: Option<(i32, i32)>,
}

struct MacSessionState {
    core: SessionCore,
    /// The display that the session controls, as it was when the session selected it.
    display: ComputerDisplay,
    capture_config: MacCaptureConfig,
    stream: Option<NativeCaptureStream>,
    /// The last primary stream while an interruption takes the picture away. It gives only its
    /// sound, until a new primary stream replaces it.
    sound_stream: Option<NativeCaptureStream>,
    low_stream: Option<MacLiveTier>,
    input_monitor: Option<NativeInputMonitor>,
    /// Releases `held` at once after the stop shortcut.
    _release_at_stop: ReleaseAtStop,
    recording: Option<ActiveRecording>,
    /// When to capture the lock screen again, because macOS gives no picture of it. `None` when
    /// nothing is wrong with the capture.
    capture_retry_at: Option<Instant>,
    separate_cursor: bool,
    pointer: CursorTracker,
    /// The keys with their virtual keycodes.
    held: SharedInput<u16>,
    clicks: ClickCounter,
    trees: EnabledTrees,
    /// The elements behind the refs of the last snapshot and of the picks.
    elements: KnownElements<AxHandle>,
    audio_seq: u64,
}

impl MacSessionState {
    fn streams(&self) -> impl Iterator<Item = &NativeCaptureStream> {
        let low = self.low_stream.as_ref().and_then(|low| low.stream.as_ref());
        let recorded = self
            .recording
            .as_ref()
            .and_then(|recording| recording.stream.as_ref());
        self.stream.iter().chain(low).chain(recorded)
    }

    fn streams_mut(&mut self) -> impl Iterator<Item = &mut NativeCaptureStream> {
        let low = self.low_stream.as_mut().and_then(|low| low.stream.as_mut());
        let recorded = self
            .recording
            .as_mut()
            .and_then(|recording| recording.stream.as_mut());
        self.stream.iter_mut().chain(low).chain(recorded)
    }

    /// The input of one action. `flags` holds the modifiers of the action, and `stroke` the key that it
    /// presses.
    fn input<'a>(
        &'a mut self,
        sender: &'a InputSender,
        permit: &'a InputPermit,
        flags: u64,
        stroke: Option<KeyStroke>,
    ) -> TrackedInput<'a, ActionPort<'a>> {
        TrackedInput {
            port: ActionPort {
                sender,
                permit,
                stroke,
                flags,
                clicks: Clicks::OfViewer(&mut self.clicks),
            },
            held: &self.held,
            permit,
        }
    }

    /// Sends a key with its modifiers. Returns false when macOS did not take it.
    ///
    /// # Errors
    /// Returns an error for a key that the keyboard does not have.
    fn send_key(
        &mut self,
        (sender, permit): (&InputSender, &InputPermit),
        layout: Option<&KeyboardLayout>,
        phase: KeyPhase,
        key: &str,
        modifiers: &[Modifier],
    ) -> Result<bool, BackendError> {
        // Another layout can have this key name at another code.
        let is_down = phase == KeyPhase::Up && self.held.lock().code_of(key).is_some();
        let stroke = if is_down {
            None
        } else {
            let stroke = key_stroke(key, modifiers, layout);
            Some(stroke.ok_or_else(|| BackendError::invalid_argument("unknown key"))?)
        };
        let flags = stroke.map_or_else(|| input::modifier_flags(modifiers), |stroke| stroke.flags);
        // The flags carry the modifiers.
        let mut input = self.input(sender, permit, flags, stroke);
        Ok(input.key_action(phase, key, Vec::new()))
    }

    /// Reports whether somebody sees the desktop, or would see it without an interruption.
    const fn is_watched(&self) -> bool {
        self.core.is_active()
            && (self.core.viewer_has_size()
                || self.recording.is_some()
                || self.low_stream.is_some())
    }

    /// Reports whether each stream that the session needs shows the screen.
    fn is_captured(&self) -> bool {
        let shows = |stream: &NativeCaptureStream| stream.shows_picture();
        let is_recorded =
            |recording: &ActiveRecording| recording.stream.as_ref().is_some_and(shows);
        (!self.core.viewer_has_size() || self.stream.as_ref().is_some_and(shows))
            && self.recording.as_ref().is_none_or(is_recorded)
            && !self.streams().any(NativeCaptureStream::lost_picture)
    }

    /// Ends the streams for which `ends` is true. The low tier keeps its configuration. A viewer
    /// that hears the desktop still hears the primary stream.
    fn end_streams(&mut self, ends: impl Fn(&NativeCaptureStream) -> bool) {
        let hears_sound = self.capture_config.audio_enabled;
        let ended = self.stream.take_if(|stream| ends(stream));
        if let Some(mut stream) = ended.filter(|stream| hears_sound && stream.stopped().is_none()) {
            stream.end_pictures();
            self.sound_stream = Some(stream);
        }
        if let Some(low) = &mut self.low_stream {
            low.stream.take_if(|stream| ends(stream));
        }
        if let Some(recording) = &mut self.recording {
            recording.stream.take_if(|stream| ends(stream));
        }
    }

    fn sends_pointer(&self) -> bool {
        self.core.viewer_has_size() && self.separate_cursor && !self.core.is_private()
    }
}

/// Applies the choices of a viewer of `display`. The Worker sends them again at the begin and at the
/// end of Private Entry.
fn configure_capture(
    capture: &mut MacCaptureConfig,
    viewer: &MediaStreamConfig,
    display: &ComputerDisplay,
    is_private: bool,
) {
    capture.codec = crate::flow::live_codec(Some(viewer), &capture::live_codecs());
    if viewer_has_size(viewer) {
        // Private Entry sends no still: see `SessionCore::still_patch_is_due`.
        capture.fit(display, viewer, viewer.enable_still_patches && !is_private);
    }
    let (width, height) = capture.size;
    capture.target_bitrate_kbps = stream_bitrate_kbps(viewer, (width as u32, height as u32));
    // An absent rate keeps the present one, as in `FlowController::apply_config`.
    if viewer.max_fps > 0 {
        capture.max_fps = highest_frame_rate(viewer);
    }
}

/// Gives the adaptive rate and quality to the live encoder of a stream.
fn apply_live_rate(
    stream: &mut NativeCaptureStream,
    flow: &FlowController,
    config: &MacCaptureConfig,
) {
    stream.set_live_rate(
        flow.target_fps(),
        flow.live_bitrate(config.target_bitrate_kbps),
        flow.jpeg_quality(),
    );
}

/// Makes a running live stream match `config`. Returns false for another display, and when macOS
/// refuses the new settings. Only another stream can follow then.
fn update_live_stream(
    stream: &mut NativeCaptureStream,
    flow: &mut FlowController,
    config: &MacCaptureConfig,
) -> bool {
    let old_size = stream.still_size();
    if stream.display_id() != config.display_id || !stream.update_settings(config) {
        return false;
    }
    if stream.still_size() != old_size {
        flow.note_new_size(Instant::now());
    }
    stream.set_live_codec(config.codec);
    apply_live_rate(stream, flow, config);
    true
}

/// Returns why a session cannot continue on `selected`, or `None`.
///
/// The Worker and the viewers know the displays from the start of the session. After a change, a
/// point of a viewer would reach another place.
fn display_change(
    selected: &ComputerDisplay,
    displays: &[ComputerDisplay],
) -> Option<&'static str> {
    let area = |display: &ComputerDisplay| {
        (
            (display.origin_x, display.origin_y),
            (display.logical_width, display.logical_height),
            (display.physical_width, display.physical_height),
        )
    };
    let present = displays
        .iter()
        .find(|display| display.display_id == selected.display_id);
    match present {
        None => {
            Some("The selected display is disconnected. Hand control back to use another display")
        }
        Some(present) if area(present) != area(selected) => Some(
            "The selected display changed its size or its position. Hand control back to continue",
        ),
        Some(_) => None,
    }
}

fn unknown_display() -> BackendError {
    BackendError::not_found("The selected macOS display is unavailable")
}

/// Ends each use of the desktop by a session. The held inputs go first, because the rest can wait
/// for an application that does not answer.
fn end_desktop_use(
    session: &mut MacSessionState,
    sender: &InputSender,
    switch_tree: &dyn Fn(i32, &str, bool) -> TreeSwitch,
) {
    session.held.lock().release_all(sender.release());
    session.stream = None;
    session.sound_stream = None;
    session.low_stream = None;
    session.input_monitor = None;
    session.recording = None;
    session.capture_config.audio_enabled = false;
    session.trees.disable(switch_tree);
}

/// The process of the companion, which owns the window of the control indicator.
fn companion_pid() -> i32 {
    std::process::id() as i32
}

/// Describes an encoded picture of a recording.
fn recorded_picture(display: &ComputerDisplay, mut picture: EncodedVideoPacket) -> RecordedPicture {
    RecordedPicture {
        captured_unix_us: picture.captured_unix_us,
        still_jpeg: std::mem::take(&mut picture.still_jpeg),
        video: Some(MediaVideoFrame {
            display_id: String::new(),
            ..describe(display, picture.into_frame(), 0)
        }),
    }
}

/// Sends the pending pictures of one tier, and lets its encoder take the next ones.
fn drain_live_tier(
    stream: &mut NativeCaptureStream,
    core: &mut SessionCore,
    permit: &CapturePermit,
    display: &ComputerDisplay,
    low_tier: bool,
    events: &mut Vec<BackendEvent>,
) {
    while let Some(packet) = stream.pop_live_video(permit) {
        core.emit_video(events, low_tier, display, packet.into_frame());
    }
    // Update pre-encoder flow budget strictly BEFORE encoding so P-frames are never dropped post-encoder.
    let flow = core.visible_flow(low_tier).filter(|flow| flow.has_credit());
    let force_keyframe = flow.map(FlowController::take_keyframe_request);
    stream.set_flow_budget(force_keyframe.is_some(), force_keyframe == Some(true));
}

/// Reads the pending sound of a session.
fn drain_sound(
    session: &mut MacSessionState,
    permit: &SoundPermit,
    events: &mut Vec<BackendEvent>,
) {
    if !session.core.viewer_has_size() || !session.capture_config.audio_enabled {
        return;
    }
    let stream = session.stream.as_mut().or(session.sound_stream.as_mut());
    let sounds = stream
        .into_iter()
        .flat_map(|stream| std::iter::from_fn(|| stream.pop_audio(permit)));
    for sound in sounds {
        session.audio_seq += 1;
        let packet = media_packet::Packet::Audio(MediaAudioPacket {
            seq: session.audio_seq,
            pts_us: sound.pts_us,
            duration_us: 20_000,
            codec: AudioCodec::Opus as i32,
            sample_rate: sound.sample_rate as u32,
            channels: sound.channels as u32,
            data: sound.opus_data,
            ..Default::default()
        });
        session.core.emit(events, false, packet);
    }
}

/// Reads the pending pictures of a session. Without `media_ready`, each encoder waits.
fn drain_pictures(
    session: &mut MacSessionState,
    permit: CapturePermit,
    media_ready: bool,
    cursor: Option<MediaCursorUpdate>,
    events: &mut Vec<BackendEvent>,
) {
    let MacSessionState {
        core,
        display,
        stream,
        low_stream,
        recording,
        pointer,
        ..
    } = session;
    if let Some(update) = cursor.and_then(|cursor| pointer.update(cursor, &mut core.flow)) {
        core.emit(events, false, media_packet::Packet::Cursor(update));
    }
    let low_stream = low_stream.as_mut().and_then(|low| low.stream.as_mut());
    for (low_tier, stream) in [(true, low_stream), (false, stream.as_mut())] {
        let Some(stream) = stream else { continue };
        let is_damaged = stream.take_damage();
        if let Some(flow) = core.flow_of(low_tier).filter(|_| is_damaged) {
            flow.note_damage(Instant::now());
        }
        if media_ready {
            drain_live_tier(stream, core, &permit, display, low_tier, events);
        } else {
            stream.set_flow_budget(false, false);
        }
    }
    let Some(ActiveRecording {
        id,
        stream: Some(stream),
        size,
        ..
    }) = recording.as_mut().filter(|_| media_ready)
    else {
        return;
    };
    while let Some(picture) = stream.pop_recording_video(&permit) {
        size.get_or_insert((picture.encoded_width, picture.encoded_height));
        core.emit_recording(events, id, recorded_picture(display, picture));
    }
}

/// Native macOS Computer Use backend running inside the user's authorized desktop session.
pub struct MacosBackend {
    stop: StopSignal,
    hud: MacHudOverlay,
    sessions: BTreeMap<String, MacSessionState>,
    /// The inputs of ended sessions whose release failed. They are still down on this Mac.
    unreleased: Vec<SharedInput<u16>>,
    transcoders: BTreeMap<String, NativeVtEncoder>,
    events: Vec<BackendEvent>,
    send_input: InputSender,
    switch_tree: SwitchTree,
    select_menu: SelectMenu,
    display_power: DisplayPower,
    /// Optional synthetic authority override used ONLY by isolated unit tests.
    test_authority_override: Option<SessionAuthoritySnapshot>,
    /// What the isolated backend of a unit test reads in place of the host desktop.
    #[cfg(test)]
    test_desktop: TestDesktop,
    /// The backend reads and changes the real desktop. False only in a unit test.
    live_os: bool,
}

impl MacosBackend {
    #[must_use]
    pub fn new(stop: StopSignal) -> Self {
        Self {
            stop,
            hud: MacHudOverlay::new(),
            sessions: BTreeMap::new(),
            unreleased: Vec::new(),
            transcoders: BTreeMap::new(),
            events: Vec::new(),
            send_input: InputSender::system(),
            switch_tree: Box::new(accessibility::switch_tree),
            select_menu: Box::new(accessibility::select_menu_item),
            display_power: DisplayPower::system(),
            test_authority_override: None,
            #[cfg(test)]
            test_desktop: TestDesktop::new(),
            live_os: true,
        }
    }

    #[cfg(test)]
    fn new_isolated_for_test(snapshot: SessionAuthoritySnapshot) -> Self {
        let test_desktop = TestDesktop::new();
        Self {
            stop: StopSignal::new(),
            hud: MacHudOverlay::synthetic(),
            sessions: BTreeMap::new(),
            unreleased: Vec::new(),
            transcoders: BTreeMap::new(),
            events: Vec::new(),
            send_input: test_desktop.input_recorder(),
            switch_tree: test_desktop.tree_recorder(),
            select_menu: test_desktop.menu_recorder(),
            display_power: DisplayPower::new(test_desktop.power.calls()),
            test_authority_override: Some(snapshot),
            test_desktop,
            live_os: false,
        }
    }

    fn current_authority_snapshot(&self) -> SessionAuthoritySnapshot {
        if let Some(ref snapshot) = self.test_authority_override {
            #[cfg(test)]
            self.test_desktop.count_authority_read();
            #[cfg(test)]
            if let Some(changed) = self.test_desktop.changed_authority() {
                return changed;
            }
            return snapshot.clone();
        }
        permissions::sample_live_authority()
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn current_displays(&self) -> Vec<ComputerDisplay> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.displays.clone();
        }
        capture::enumerate_displays()
    }

    // A synthetic desktop can supply focus directly on its windows and applications.
    // A real desktop always returns a PID or zero during an activation.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            clippy::unnecessary_wraps,
            reason = "only synthetic desktops can provide focus flags directly"
        )
    )]
    fn keyboard_pid(&self) -> Option<i32> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.keyboard_pid;
        }
        // SAFETY: The bridge owns and releases the Accessibility objects.
        Some(unsafe { bridge::lmx_macos_keyboard_pid() })
    }

    fn current_windows(&self, display_id: &str) -> Vec<DesktopWindow> {
        #[cfg(test)]
        let mut windows = if self.live_os {
            desktop_window::list_windows(display_id)
        } else {
            self.test_desktop.read_windows()
        };
        #[cfg(not(test))]
        let mut windows = desktop_window::list_windows(display_id);
        if let Some(pid) = self.keyboard_pid() {
            let mut found = false;
            for window in &mut windows {
                window.info.focused =
                    pid > 0 && !found && window.is_ordinary() && window.info.pid == pid;
                found |= window.info.focused;
            }
        }
        windows
    }

    fn current_apps(&self) -> Vec<DesktopApp> {
        let pid = self.keyboard_pid();
        #[cfg(test)]
        let mut apps = if self.live_os {
            desktop_window::list_apps(pid.unwrap_or_default())
        } else {
            self.test_desktop.apps.clone()
        };
        #[cfg(not(test))]
        let mut apps = desktop_window::list_apps(pid.unwrap_or_default());
        if let Some(pid) = pid {
            for app in &mut apps {
                app.info.frontmost = pid > 0 && app.info.pid == pid;
            }
        }
        apps
    }

    fn current_elements(
        &mut self,
        pid: i32,
        search: &ElementSearch,
        meanwhile: &mut Meanwhile<'_>,
    ) -> AxSnapshot {
        #[cfg(test)]
        if !self.live_os {
            self.change_test_authority();
            meanwhile.poll(self);
            return self.test_desktop.search(pid, search);
        }
        accessibility::live_ax_snapshot(pid, search, &mut || meanwhile.poll(self))
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn hit(&self, point: (f64, f64), pid: i32, max_elements: usize) -> Vec<MacAxElement> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.hit(point, pid);
        }
        accessibility::hit(point, pid, max_elements)
    }

    /// Returns the element that receives the pointer at a point, with up to `max_elements - 1` of its
    /// parents, and the window of its application.
    ///
    /// An ordinary window receives the pointer also when its application shows no element there, or
    /// does not answer. No window behind it counts then.
    fn element_at<'a>(
        &self,
        windows: &'a [DesktopWindow],
        point: (f64, f64),
        max_elements: usize,
    ) -> Option<(Vec<MacAxElement>, &'a ComputerWindow)> {
        let started = Instant::now();
        // The control indicator covers the display, and nobody selects it.
        let mut asked = BTreeSet::from([companion_pid()]);
        for window in windows {
            let info = &window.info;
            let is_answered = !window.is_ordinary() && asked.contains(&info.pid);
            if is_answered || !desktop_window::covers(info, point) {
                continue;
            }
            if started.elapsed() >= HIT_SEARCH_LIMIT {
                return None;
            }
            asked.insert(info.pid);
            let hit = self.hit(point, info.pid, max_elements);
            if window.is_ordinary() {
                return (!hit.is_empty()).then_some((hit, info));
            }
            // A window above the ordinary ones can be empty at most of its points, such as the one
            // with which the Dock covers a display. The next window then follows.
            if hit.first().is_some_and(|element| element.covers(point)) {
                return Some((hit, info));
            }
        }
        None
    }

    /// The result of the queries `snapshot` and `find`: the elements of the frontmost application.
    fn search_elements(
        &mut self,
        tab_id: &str,
        session_generation: u64,
        search: &ElementSearch,
        preserve_refs: bool,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<ComputerSnapshot, BackendError> {
        let displays = self.current_displays();
        let app = self
            .current_apps()
            .into_iter()
            .map(|app| app.info)
            .find(|app| app.frontmost);
        let mut starts_now = false;
        let app_name = app.as_ref().map_or_default(|app| app.name.clone());
        let snapshot = app.map_or_default(|app| {
            if let Some(session) = self.sessions.get_mut(tab_id) {
                starts_now = session.trees.enable(&app, &self.switch_tree);
            }
            self.current_elements(app.pid, search, meanwhile)
        });
        let nodes = snapshot.elements.into_iter();
        let candidates = nodes
            .filter_map(|node| Some((node.handle.clone()?, node.into_element(&displays))))
            .map(|(handle, mut element)| {
                if search.context {
                    element.parent = handle.parent_label();
                }
                (element, handle)
            });
        let session = &self.sessions[tab_id];
        let (elements, handles) = session.elements.selected(
            &session.core.shots,
            search,
            candidates,
            accessibility::AxHandle::is_inside,
        )?;
        let found = FoundElements {
            elements,
            incomplete: if starts_now {
                Some(search.starts_now())
            } else {
                snapshot.is_truncated.then(|| search.incomplete())
            },
            notice: snapshot
                .is_unanswered
                .then(|| inspect::unanswered(&app_name)),
        };
        let MacSessionState { core, elements, .. } = self.session_mut(tab_id)?;
        let keep = |shots: &mut ShotRing, found: Vec<Element>| {
            let found = found.into_iter().zip(handles).collect();
            elements.register(shots, search.source(), found)
        };
        inspect::search_result(core, session_generation, found, preserve_refs, keep)
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn current_cursor(&self, permit: &CapturePermit) -> Option<MediaCursorUpdate> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.cursor.clone();
        }
        capture::read_cursor_image(permit)
    }

    /// # Errors
    /// Returns an error for a display that is not connected.
    fn display_for(&self, display_id: &str) -> Result<ComputerDisplay, BackendError> {
        self.current_displays()
            .into_iter()
            .find(|display| display.display_id == display_id)
            .ok_or_else(unknown_display)
    }

    /// Captures one picture of a display, without the control indicator.
    ///
    /// # Errors
    /// Returns an error when macOS gives no picture.
    fn capture_picture(
        &self,
        permit: CapturePermit,
        display_id: &str,
        size: PictureSize,
    ) -> Result<Picture, BackendError> {
        let capture = |permit| PictureSource::open(display_id, size)?.capture(permit);
        #[cfg(test)]
        let picture = if self.live_os {
            capture(permit)
        } else {
            self.test_desktop.capture_picture(permit, size)
        };
        #[cfg(not(test))]
        let picture = capture(permit);
        picture.ok_or_else(|| {
            if self.current_authority_snapshot().screen_locked {
                return BackendError::interrupted(permissions::LOCK_SCREEN_WITHOUT_PICTURE);
            }
            BackendError::unavailable(
                "LeapMux could not capture the screen. Make sure that LeapMux Computer Use is on in \
                 System Settings > Privacy & Security > Screen & System Audio Recording",
            )
        })
    }

    /// Sends the sharp picture of each tier whose viewers need it now.
    ///
    /// It is the last picture of the stream. When that one has another size, this function captures a
    /// picture of the right size: after a change of the size, and in JPEG.
    fn emit_stills(&mut self, tab_id: &str, events: &mut Vec<BackendEvent>) {
        for low_tier in [true, false] {
            let now = Instant::now();
            let Some(session) = self.sessions.get_mut(tab_id) else {
                return;
            };
            if !session.core.still_patch_is_due(low_tier, now) {
                continue;
            }
            let MacSessionState { core, stream, .. } = session;
            let stream = if low_tier {
                let low = session.low_stream.as_mut();
                low.and_then(|low| low.stream.as_mut())
            } else {
                stream.as_mut()
            };
            let Some((stream, permit)) = stream.zip(core.authorize_media()) else {
                continue;
            };
            let (width, height) = stream.still_size();
            let is_shown = |last| last == (width, height);
            let picture = if stream.last_picture_size().is_none_or(is_shown) {
                stream.settled_picture(&permit)
            } else {
                let display_id = session.display.display_id.clone();
                let size = PictureSize::Video(width, height);
                self.capture_picture(permit, &display_id, size).ok()
            };
            if let Some(session) = self.sessions.get_mut(tab_id) {
                let encode = |quality| {
                    let still = picture.as_ref()?.encode(quality)?;
                    Some((still.image, still.width as i32, still.height as i32))
                };
                let core = &mut session.core;
                core.emit_still_patch(events, low_tier, now, encode);
            }
        }
    }

    /// Captures the desktop for the comparison of an action. Without a source, it gives no picture.
    fn action_picture(&self, tab_id: &str, source: Option<&PictureSource>) -> Option<RgbaFrame> {
        let core = &self.sessions.get(tab_id)?.core;
        let permit = core.authorize_read(core.generation()).ok()?;
        #[cfg(test)]
        if !self.live_os {
            return self
                .test_desktop
                .capture_picture(permit, PictureSize::Points)?
                .pixels();
        }
        source?.capture(permit)?.pixels()
    }

    /// Compares the desktop with its picture from before an action. It waits at most `NO_EFFECT_TIME`
    /// for a change, and only `EFFECT_LIMIT` when a small part changed.
    ///
    /// The result is UNVERIFIED when one of the two pictures is absent.
    fn action_effect(
        &mut self,
        tab_id: &str,
        source: Option<&PictureSource>,
        before: Option<&RgbaFrame>,
        display: &ComputerDisplay,
        meanwhile: &mut Meanwhile<'_>,
    ) -> ComputerActionEffect {
        let started = Instant::now();
        loop {
            let after = before.and_then(|_| self.action_picture(tab_id, source));
            let Some((before, after)) = before.zip(after) else {
                return ComputerActionEffect {
                    status: ComputerActionEffectStatus::Unverified as i32,
                    ..Default::default()
                };
            };
            let effect = compute_action_diff(before, &after, display);
            let limit = match effect.status() {
                ComputerActionEffectStatus::Confirmed => return effect,
                ComputerActionEffectStatus::None => NO_EFFECT_TIME,
                ComputerActionEffectStatus::Unverified
                | ComputerActionEffectStatus::Unspecified => EFFECT_LIMIT,
            };
            if started.elapsed() >= limit {
                return effect;
            }
            meanwhile.sleep(self, EFFECT_INTERVAL);
        }
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "Only a test build reads a synthetic desktop"
        )
    )]
    fn open_stream(&self, config: &MacCaptureConfig) -> Option<NativeCaptureStream> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.open_stream(config);
        }
        NativeCaptureStream::start(config)
    }

    /// Starts the watch for the stop shortcut. A test backend has none by default.
    ///
    /// # Errors
    /// Returns an error when macOS does not turn the event tap on.
    fn watch_stop_shortcut(&self) -> Result<Option<NativeInputMonitor>, BackendError> {
        #[cfg(test)]
        if !self.live_os {
            return (self.test_desktop.event_tap)(self.stop.clone());
        }
        let monitor = NativeInputMonitor::start(self.stop.clone()).ok_or_else(|| {
            BackendError::unavailable(
                "LeapMux cannot watch for the stop shortcut on this Mac, so it does not start",
            )
        })?;
        monitor.set_panic_hotkey(self.hud.panic_hotkey());
        Ok(Some(monitor))
    }

    /// Opens the primary stream of a session.
    fn open_primary_stream(&mut self, tab_id: &str) -> bool {
        let Some(config) = self
            .sessions
            .get(tab_id)
            .map(|session| session.capture_config.clone())
        else {
            return false;
        };
        let Some(mut stream) = self.open_stream(&config) else {
            return false;
        };
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return false;
        };
        apply_live_rate(&mut stream, &session.core.flow, &config);
        session.stream = Some(stream);
        session.sound_stream = None;
        true
    }

    /// Opens the stream of a recording on the present display, and continues the recording on it.
    /// Returns false when macOS refuses it.
    fn sync_recording(&mut self, tab_id: &str) -> bool {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return false;
        };
        let config = MacCaptureConfig::of_recording(&session.display);
        let Some(recording) = &mut session.recording else {
            return true;
        };
        let stream = &recording.stream;
        if stream
            .as_ref()
            .is_some_and(|stream| stream.display_id() == config.display_id)
        {
            return true;
        }
        recording.stream = None;
        let (interval, size) = (recording.keyframe_interval_ms, recording.size);
        let Some(mut stream) = self.open_stream(&config) else {
            return false;
        };
        let is_recorded = stream.start_recording(interval, size);
        let session = self.sessions.get_mut(tab_id);
        if let Some(recording) = session.and_then(|session| session.recording.as_mut()) {
            recording.stream = Some(stream);
        }
        is_recorded
    }

    /// Makes the primary stream match the configuration of the session. Returns false when the
    /// capture cannot continue.
    fn sync_primary_stream(&mut self, tab_id: &str) -> bool {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return false;
        };
        if !session.core.viewer_has_size() {
            session.stream = None;
            return true;
        }
        if let Some(stream) = &mut session.stream {
            if update_live_stream(stream, &mut session.core.flow, &session.capture_config) {
                return true;
            }
        }
        session.stream = None;
        self.open_primary_stream(tab_id)
    }

    /// Makes the low tier match the configuration of its viewers, or ends it without one.
    ///
    /// A low tier that does not start is no error of the request: the primary stream, the input
    /// and the metadata already use the new display. The next configuration tries again.
    fn sync_low_tier(&mut self, tab_id: &str, viewer: Option<&MediaStreamConfig>) {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        let has_low_tier = session.core.configure_low_tier(viewer);
        let Some(viewer) = viewer.filter(|_| has_low_tier) else {
            session.low_stream = None;
            return;
        };
        let low = session.low_stream.get_or_insert_with(|| MacLiveTier {
            config: session.capture_config.clone(),
            stream: None,
        });
        let mut next = session.capture_config.clone();
        let is_private = session.core.is_private();
        configure_capture(&mut next, viewer, &session.display, is_private);
        next.target_bitrate_kbps = LOW_TIER_KBPS;
        next.audio_enabled = false;
        low.config = next;
        if let (Some(stream), Some(flow)) = (&mut low.stream, session.core.flow_of(true)) {
            if !update_live_stream(stream, flow, &low.config) {
                low.stream = None;
                flow.reset();
            }
        }
        // The end of an interruption opens the stream with this configuration.
        if !session.core.is_interrupted() {
            self.open_low_stream(tab_id);
        }
    }

    /// Opens the stream of the low tier, when a viewer needs it and it is not open.
    fn open_low_stream(&mut self, tab_id: &str) {
        let low = self
            .sessions
            .get(tab_id)
            .filter(|session| !session.core.is_private())
            .and_then(|session| session.low_stream.as_ref());
        let Some(config) = low
            .filter(|low| low.stream.is_none())
            .map(|low| low.config.clone())
        else {
            return;
        };
        let stream = self.open_stream(&config);
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        let low = session.low_stream.as_mut().zip(session.core.flow_of(true));
        if let (Some(mut stream), Some((low, flow))) = (stream, low) {
            apply_live_rate(&mut stream, flow, &low.config);
            low.stream = Some(stream);
        } else {
            session.low_stream = None;
            session.core.end_low_tier();
            let _ = writeln!(
                io::stderr(),
                "leapmux-computer-use: could not start the reduced video of display {}. \
                 Only the full video continues",
                config.display_id
            );
        }
    }

    // The lock screen can turn off a display between the authority check and the
    // enumeration. A display that remains online can return without a handback.
    #[cfg_attr(
        not(test),
        expect(clippy::unused_self, reason = "Only tests supply a synthetic display")
    )]
    fn inactive_display_sleeps(
        &self,
        selected: &ComputerDisplay,
        displays: &[ComputerDisplay],
        locked: bool,
    ) -> bool {
        if displays.iter().any(|d| d.display_id == selected.display_id) {
            return false;
        }
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.inactive_online_display.as_ref()
                == Some(&selected.display_id);
        }
        capture::still_online(&selected.display_id, locked)
    }

    /// Returns why a session must pause now, or `None`. What an interruption explains is no reason.
    fn pause_reason(
        &mut self,
        tab_id: &str,
        windows: &[DesktopWindow],
        displays: &[ComputerDisplay],
        snapshot: &SessionAuthoritySnapshot,
    ) -> Option<(ComputerBlockedReason, String)> {
        let session = self.sessions.get(tab_id)?;
        let is_unwatched = session
            .input_monitor
            .as_ref()
            .is_some_and(NativeInputMonitor::is_off);
        if is_unwatched && snapshot.accessibility_granted {
            let reason = ComputerBlockedReason::SessionAuthorityLost;
            return Some((reason, STOP_SHORTCUT_UNSEEN.into()));
        }
        // macOS does not list a display that sleeps.
        let change = (!snapshot.display_asleep)
            .then(|| display_change(&session.display, displays))
            .flatten();
        if let Some(message) = change {
            return Some((ComputerBlockedReason::SessionAuthorityLost, message.into()));
        }
        if self.hud.is_missing(Instant::now()) {
            return Some((
                ComputerBlockedReason::SessionAuthorityLost,
                "LeapMux could not show the control indicator on this Mac, so it paused the session"
                    .into(),
            ));
        }
        // macOS can end the other stream during an interruption, and a new one follows it.
        let sound_stop = session
            .sound_stream
            .as_ref()
            .and_then(NativeCaptureStream::stopped)
            .filter(|stop| *stop == StreamStop::User);
        let stop = session.streams().find_map(NativeCaptureStream::stopped);
        match stop.or(sound_stop) {
            Some(StreamStop::User) => {
                return Some((
                    ComputerBlockedReason::LocalKillSwitch,
                    "Someone stopped the screen capture in the menu bar of this Mac. Hand control back to start it again".into(),
                ));
            }
            Some(StreamStop::System(code))
                if !snapshot.screen_locked && permissions::interruption(snapshot).is_none() =>
            {
                return Some((
                    ComputerBlockedReason::SessionAuthorityLost,
                    format!("macOS ended the screen capture (error {code}). Hand control back to try again"),
                ));
            }
            Some(StreamStop::System(_)) | None => {}
        }
        if !self.hide_indicator(tab_id, windows) {
            return Some((
                ComputerBlockedReason::SessionAuthorityLost,
                "LeapMux could not keep its control indicator out of the picture, so it stopped the capture"
                    .into(),
            ));
        }
        None
    }

    /// Adds the companion to the filter of each stream that shows the control indicator.
    ///
    /// ScreenCaptureKit does not know the companion before its first window exists, and AppKit
    /// creates that window after the stream started.
    fn hide_indicator(&mut self, tab_id: &str, windows: &[DesktopWindow]) -> bool {
        let is_shown = shows_indicator(windows, companion_pid());
        let needs_update = |stream: &NativeCaptureStream| {
            is_shown
                && !stream.hides_indicator()
                && !stream.lost_picture()
                && stream
                    .filter_updated_at()
                    .is_none_or(|updated| updated.elapsed() >= INDICATOR_RETRY_INTERVAL)
        };
        self.sessions.get_mut(tab_id).is_some_and(|session| {
            session
                .streams_mut()
                .filter(|stream| needs_update(stream))
                .all(NativeCaptureStream::update_filter)
        })
    }

    /// Begins, changes or ends the interruption of a session, and tells it to the Worker. `cause` is
    /// the message for the user, or `None` when nothing interrupts the session.
    fn change_interruption(
        &mut self,
        tab_id: &str,
        cause: Option<&str>,
    ) -> Option<InterruptionChange> {
        let session = self.sessions.get_mut(tab_id)?;
        let change = session.core.interrupt(&mut self.events, cause)?;
        if change == InterruptionChange::Begin {
            let mut held = session.held.lock();
            held.release_all(self.send_input.release());
        }
        Some(change)
    }

    /// Lets a session wait for a picture that macOS refused. Returns false when the lock screen does
    /// not explain the refusal, so that the capture failed.
    fn await_lock_screen(&mut self, tab_id: &str) -> bool {
        if !self.current_authority_snapshot().screen_locked {
            return false;
        }
        if let Some(session) = self.sessions.get_mut(tab_id) {
            session.capture_retry_at = Some(Instant::now() + CAPTURE_RETRY_INTERVAL);
        }
        self.change_interruption(tab_id, Some(permissions::LOCK_SCREEN_WITHOUT_PICTURE));
        true
    }

    /// Opens each stream again that a session needs and that shows no picture. Returns false when
    /// macOS refuses the primary one or the one of a recording.
    fn resume_capture(&mut self, tab_id: &str) -> bool {
        if let Some(session) = self.sessions.get_mut(tab_id) {
            session.end_streams(NativeCaptureStream::lost_picture);
        }
        let is_open = self.sync_primary_stream(tab_id) && self.sync_recording(tab_id);
        if is_open {
            self.open_low_stream(tab_id);
        }
        is_open
    }

    /// Follows what macOS takes away from an active session and gives back to it. Returns why the
    /// session must pause, because it cannot continue after an interruption.
    fn follow_interruption(
        &mut self,
        tab_id: &str,
        snapshot: &SessionAuthoritySnapshot,
    ) -> Option<&'static str> {
        let now = Instant::now();
        let session = self.sessions.get_mut(tab_id)?;
        let mut cause = permissions::interruption(snapshot);
        if cause.is_some() {
            session.end_streams(|_| true);
            session.capture_retry_at = None;
            if !snapshot.accessibility_granted {
                // Its event tap never works again.
                session.input_monitor = None;
            }
        } else if snapshot.screen_locked {
            // macOS can give the picture later, and somebody must see it to unlock the screen.
            if session.streams().any(NativeCaptureStream::lost_picture) {
                session.capture_retry_at.get_or_insert(now);
            } else if session.is_captured() {
                session.capture_retry_at = None;
            }
            if let Some(retry_at) = session.capture_retry_at {
                cause = Some(permissions::LOCK_SCREEN_WITHOUT_PICTURE);
                if retry_at <= now {
                    session.capture_retry_at = Some(now + CAPTURE_RETRY_INTERVAL);
                    let _ = self.resume_capture(tab_id);
                }
            }
        }
        if self.change_interruption(tab_id, cause) != Some(InterruptionChange::End) {
            return None;
        }
        self.sessions.get_mut(tab_id)?.capture_retry_at = None;
        if !self.resume_capture(tab_id) && !self.await_lock_screen(tab_id) {
            return Some("macOS does not start the screen capture again, so LeapMux paused. Hand control back to try again");
        }
        let has_monitor = |session: &MacSessionState| session.input_monitor.is_some();
        if !self.sessions.get(tab_id).is_some_and(has_monitor) {
            let Ok(monitor) = self.watch_stop_shortcut() else {
                return Some(STOP_SHORTCUT_UNSEEN);
            };
            self.sessions.get_mut(tab_id)?.input_monitor = monitor;
        }
        None
    }

    /// Stops every use of the desktop by a session, and waits for an explicit handback.
    fn pause_session(&mut self, tab_id: &str, reason: ComputerBlockedReason, message: &str) {
        let session = self.sessions.get_mut(tab_id);
        let Some(session) = session.filter(|session| session.core.can_pause()) else {
            return;
        };
        end_desktop_use(session, &self.send_input, &self.switch_tree);
        self.hud.hide();
        session.core.pause(&mut self.events, reason, message);
    }

    /// Pauses a session, and returns the error for the request that found the reason.
    fn pause_for_request(&mut self, tab_id: &str, message: &str) -> BackendError {
        let reason = ComputerBlockedReason::SessionAuthorityLost;
        self.pause_session(tab_id, reason, message);
        BackendError::protected_state(reason, message)
    }

    /// Ends the use of the desktop by a session that goes away. The backend keeps each input that
    /// macOS does not release now, and `poll` tries again.
    fn retire_session(&mut self, mut session: MacSessionState) {
        end_desktop_use(&mut session, &self.send_input, &self.switch_tree);
        if !session.held.lock().is_empty() {
            self.unreleased.push(session.held);
        }
    }

    fn release_retired_input(&mut self) {
        self.unreleased.retain(|held| {
            let mut held = held.lock();
            held.release_overdue(self.send_input.release());
            !held.is_empty()
        });
    }

    fn active_sessions(&self) -> Vec<String> {
        self.sessions
            .iter()
            .filter(|(_, session)| session.core.is_active())
            .map(|(tab_id, _)| tab_id.clone())
            .collect()
    }

    fn session_mut(&mut self, tab_id: &str) -> Result<&mut MacSessionState, BackendError> {
        self.sessions
            .get_mut(tab_id)
            .ok_or_else(|| BackendError::not_found(format!("computer session {tab_id} not found")))
    }

    /// Checks the session of a request, and returns the present state of the desktop. A session with
    /// an interruption passes. A lost authority pauses the session.
    fn require_authorized(
        &mut self,
        tab_id: &str,
        generation: u64,
    ) -> Result<SessionAuthoritySnapshot, BackendError> {
        self.session_mut(tab_id)?.core.check(generation)?;
        let snapshot = self.current_authority_snapshot();
        match permissions::lost_authority(&snapshot) {
            Some(message) => Err(self.pause_for_request(tab_id, message)),
            None => Ok(snapshot),
        }
    }

    /// As `require_authorized`, for an action or a read, which needs the picture and the input now. It
    /// turns on a display that sleeps, so that the next request succeeds.
    fn require_desktop(
        &mut self,
        tab_id: &str,
        generation: u64,
    ) -> Result<SessionAuthoritySnapshot, BackendError> {
        let snapshot = self.require_authorized(tab_id, generation)?;
        self.display_power
            .report_use(Instant::now(), snapshot.display_asleep);
        // The next poll tells this interruption to the Worker.
        match permissions::interruption(&snapshot) {
            Some(message) => Err(BackendError::interrupted(message)),
            None => Ok(snapshot),
        }
    }
}

impl PlatformBackend for MacosBackend {
    fn request_screen_recording(&self) {
        if self.live_os {
            // SAFETY: The bridge schedules a parameterless call on the AppKit main queue.
            unsafe { bridge::lmx_macos_request_screen_recording() };
        }
    }

    fn availability(&self) -> ComputerAvailability {
        let snapshot = self.current_authority_snapshot();
        let exe_name = own_program()
            .file_name()
            .map_or_default(|name| name.to_string_lossy().into_owned());
        ComputerAvailability {
            os: HOST_OS.into(),
            companion_installed: true,
            companion_connected: true,
            screen_recording_granted: snapshot.screen_recording_granted,
            accessibility_granted: snapshot.accessibility_granted,
            virtual_mode_available: false,
            virtual_backend: String::new(),
            hw_encoders: capture::probe_hw_encoders(),
            diagnostics: permissions::other_program_note(&exe_name)
                .into_iter()
                .collect(),
            screen_recording_help: screen_recording_help(&snapshot),
            accessibility_help: control_help(&snapshot),
            // AVFoundation decodes H.264 on every Mac.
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
        let stopped: Vec<_> = self
            .sessions
            .iter()
            .filter(|(_, session)| session.core.is_stopped())
            .map(|(tab_id, _)| tab_id.clone())
            .collect();
        for tab_id in stopped {
            let reason = ComputerBlockedReason::LocalKillSwitch;
            self.pause_session(&tab_id, reason, STOP_SHORTCUT_PRESSED);
        }
    }

    fn update_policy(&mut self, panic_hotkey: crate::backend::PanicHotkey) {
        self.hud.set_panic_hotkey(panic_hotkey);
        for session in self.sessions.values() {
            if let Some(monitor) = &session.input_monitor {
                monitor.set_panic_hotkey(panic_hotkey);
            }
        }
    }

    fn start_session(
        &mut self,
        req: StartSessionRequest,
    ) -> Result<StartSessionResponse, BackendError> {
        // macOS has only the desktop of the user. A session of another mode would show it without
        // the Private Entry of the physical session.
        if req.mode != ComputerSessionMode::Physical as i32 {
            return Err(BackendError::unavailable(
                "macOS has no virtual desktop. Start a physical session",
            ));
        }
        let gen = req.session_generation;
        let permit = self.stop.permit();
        let present = self.sessions.get(&req.tab_id).map(|session| &session.core);
        SessionCore::check_start(present, gen)?;
        let snapshot = self.current_authority_snapshot();
        if let Some(message) = permissions::lost_authority(&snapshot) {
            let reason = ComputerBlockedReason::SessionAuthorityLost;
            return Err(BackendError::protected_state(reason, message));
        }
        if !snapshot.screen_recording_granted {
            return Err(BackendError::unavailable(screen_recording_help(&snapshot)));
        }
        // Without it, LeapMux can neither send input nor watch for the stop shortcut.
        if !snapshot.accessibility_granted {
            return Err(BackendError::unavailable(control_help(&snapshot)));
        }

        self.display_power
            .report_use(Instant::now(), snapshot.display_asleep);
        // The permission is there, so only a sleeping display can interrupt the new session.
        let sleeps = permissions::interruption(&snapshot);
        let displays = self.current_displays();
        let display = if req.display_id.is_empty() {
            displays.iter().find(|d| d.primary).or(displays.first())
        } else {
            displays.iter().find(|d| d.display_id == req.display_id)
        };
        // macOS does not list a display that sleeps.
        let display = display
            .cloned()
            .ok_or_else(|| sleeps.map_or_else(unknown_display, BackendError::interrupted))?;

        // A viewer comes only with a later configuration, which opens the stream.
        let no_viewer = MediaStreamConfig::default();
        let capture_config = MacCaptureConfig::new(
            display.display_id.clone(),
            crate::flow::live_codec(None, &capture::live_codecs()),
            highest_frame_rate(&no_viewer),
            stream_bitrate_kbps(&no_viewer, (0, 0)),
            false,
        );
        let input_monitor = self.watch_stop_shortcut()?;
        let held = SharedInput::default();
        let (stopped, sender) = (held.clone(), self.send_input.clone());

        let state = MacSessionState {
            core: SessionCore::new(&req.tab_id, gen, Some(permit.clone())),
            display,
            capture_config,
            stream: None,
            sound_stream: None,
            low_stream: None,
            input_monitor,
            _release_at_stop: self.stop.release_at_stop(permit, move || {
                stopped.lock().release_all(sender.release());
            }),
            recording: None,
            capture_retry_at: None,
            separate_cursor: false,
            pointer: CursorTracker::default(),
            held,
            clicks: ClickCounter::default(),
            trees: EnabledTrees::default(),
            elements: KnownElements::default(),
            audio_seq: 0,
        };
        if let Some(replaced) = self.sessions.remove(&req.tab_id) {
            self.retire_session(replaced);
        }
        let active_display_id = state.display.display_id.clone();
        self.sessions.insert(req.tab_id.clone(), state);
        self.change_interruption(&req.tab_id, sleeps);
        Ok(StartSessionResponse {
            session_generation: gen,
            displays,
            active_display_id,
        })
    }

    fn stop_session(&mut self, req: StopSessionRequest) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get(&req.tab_id) {
            session.core.check_generation(req.session_generation)?;
        }
        if let Some(session) = self.sessions.remove(&req.tab_id) {
            session.core.discard_media(&mut self.events);
            self.retire_session(session);
            self.hud.hide();
        }
        Ok(())
    }

    fn update_stream_config(&mut self, req: UpdateStreamConfigRequest) -> Result<(), BackendError> {
        let snapshot = self.require_authorized(&req.tab_id, req.session_generation)?;
        let cause = permissions::interruption(&snapshot);
        let present = &self.session_mut(&req.tab_id)?.display.display_id;
        let is_present = req.display_id.is_empty() || req.display_id == *present;
        let next_display = if is_present {
            None
        } else {
            // macOS does not list a display that sleeps.
            let display = self.display_for(&req.display_id);
            Some(display.map_err(|unknown| cause.map_or(unknown, BackendError::interrupted))?)
        };
        let displays = self.current_displays();
        if cause.is_some() {
            self.change_interruption(&req.tab_id, cause);
        }
        let session = self
            .sessions
            .get_mut(&req.tab_id)
            .expect("authorized session exists");
        if let Some(display) = next_display {
            session
                .capture_config
                .display_id
                .clone_from(&display.display_id);
            self.hud
                .set_area(indicator_area(&display, &displays), display.scale_factor);
            session.display = display;
        }
        if let Some(config) = req.stream_config {
            session.core.configure(&config);
            session.separate_cursor = config.separate_cursor;
            let is_private = session.core.is_private();
            let capture = &mut session.capture_config;
            configure_capture(capture, &config, &session.display, is_private);
            session.capture_config.audio_enabled =
                session.core.viewer_has_size() && config.enable_audio && !session.core.is_private();
            if !session.capture_config.audio_enabled {
                session.sound_stream = None;
            }
        }
        // The end of an interruption opens the stream with this configuration.
        let is_open = session.core.is_interrupted()
            || (self.sync_primary_stream(&req.tab_id) && self.sync_recording(&req.tab_id));
        if !is_open && !self.await_lock_screen(&req.tab_id) {
            return Err(self.pause_for_request(
                &req.tab_id,
                "LeapMux could not capture the screen with the new settings of the viewer. Hand control back to try again",
            ));
        }
        self.sync_low_tier(&req.tab_id, req.low_tier_config.as_ref());
        Ok(())
    }

    fn apply_media_feedback(&mut self, req: MediaFeedbackPush) -> Result<(), BackendError> {
        let session = self.session_mut(&req.tab_id)?;
        session.core.apply_feedback(&req)?;
        let (stream, config) = if req.low_tier {
            let Some(low) = &mut session.low_stream else {
                return Ok(());
            };
            (&mut low.stream, &low.config)
        } else {
            (&mut session.stream, &session.capture_config)
        };
        if let Some((stream, flow)) = stream.as_mut().zip(session.core.flow_of(req.low_tier)) {
            apply_live_rate(stream, flow, config);
        }
        Ok(())
    }

    fn start_recording_encoder(
        &mut self,
        req: StartRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        self.require_authorized(&req.tab_id, req.session_generation)?;
        let session = self.session_mut(&req.tab_id)?;
        session.core.check_recording(req.session_generation)?;
        session.recording = Some(ActiveRecording {
            id: req.recording_id,
            keyframe_interval_ms: req.keyframe_interval_ms,
            stream: None,
            size: None,
        });
        // The end of an interruption opens the stream.
        let is_recorded = session.core.is_interrupted() || self.sync_recording(&req.tab_id);
        if is_recorded || self.await_lock_screen(&req.tab_id) {
            return Ok(());
        }
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            session.recording = None;
        }
        Err(BackendError::unavailable(
            "LeapMux could not start the recording",
        ))
    }

    fn stop_recording_encoder(
        &mut self,
        req: StopRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            let ended = session
                .recording
                .take_if(|recording| recording.id == req.recording_id);
            let mut stream = ended.and_then(|recording| recording.stream);
            let last_pictures = stream
                .as_mut()
                .map_or_default(NativeCaptureStream::stop_recording);
            for picture in last_pictures {
                let picture = recorded_picture(&session.display, picture);
                let core = &session.core;
                core.emit_recording(&mut self.events, &req.recording_id, picture);
            }
        }
        Ok(())
    }

    fn transcode_frame(
        &mut self,
        req: TranscodeFrameRequest,
    ) -> Result<TranscodeFrameResponse, BackendError> {
        let job = match Transcode::parse(req)? {
            Transcode::Done(reply) => return Ok(reply),
            Transcode::Encode(job) => job,
        };
        let bitrate_kbps = job.bitrate_kbps as i32;
        let is_ready = self
            .transcoders
            .get(&job.stream_id)
            .is_some_and(|encoder| encoder.is_for(job.target, bitrate_kbps));
        if !is_ready {
            let fps = RECORDING_FPS as i32;
            let encoder = NativeVtEncoder::new(1280, 720, job.target, fps, bitrate_kbps)
                .ok_or_else(|| BackendError::unavailable("macOS could not open a video encoder"))?;
            self.transcoders.insert(job.stream_id.clone(), encoder);
        }
        let encoder = self
            .transcoders
            .get_mut(&job.stream_id)
            .expect("the stream has an encoder now");
        let frame = encoder
            .transcode_jpeg(&job.jpeg, job.force_keyframe, job.fit)
            .ok_or_else(|| BackendError::unavailable("macOS could not encode the picture"))?;
        Ok(TranscodeFrameResponse { frame: Some(frame) })
    }

    fn end_transcode_stream(&mut self, stream_id: &str) {
        self.transcoders.remove(stream_id);
    }

    fn inspect(
        &mut self,
        req: InspectRequest,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Inspection, BackendError> {
        let query = inspect::query(req.req)?;
        let generation = req.session_generation;
        self.require_desktop(&req.tab_id, generation)?;
        let session = self.session_mut(&req.tab_id)?;
        let permit = session.core.authorize_read(generation)?;

        let target_display_id = match inspect::requested_display(&query) {
            "" => session.display.display_id.clone(),
            requested => requested.into(),
        };
        let display = self.display_for(&target_display_id)?;

        let result = match query {
            Query::Displays(()) => InspectResult::Displays(ComputerDisplayList {
                displays: self.current_displays(),
            }),
            Query::Windows(()) => {
                let windows = self.current_windows(&target_display_id);
                let windows = desktop_window::application_windows(&windows);
                InspectResult::Windows(ComputerWindowList {
                    windows: windows.cloned().collect(),
                })
            }
            Query::Apps(()) => {
                let apps = self.current_apps().into_iter();
                let ordinary = apps.filter(|app| app.regular).map(|app| app.info);
                InspectResult::Apps(ComputerAppList {
                    apps: ordinary.collect(),
                })
            }
            Query::Snapshot(query) => InspectResult::Snapshot(self.search_elements(
                &req.tab_id,
                generation,
                &ElementSearch::filtered(&query),
                query.preserve_refs,
                meanwhile,
            )?),
            Query::Find(query) => InspectResult::Find(self.search_elements(
                &req.tab_id,
                generation,
                &ElementSearch::find(&query)?,
                query.preserve_refs,
                meanwhile,
            )?),
            Query::Element(ref_id) => {
                let shots = &self.sessions[&req.tab_id].core.shots;
                let element = shots.element(&ref_id).map_err(BackendError::not_found)?;
                InspectResult::Element(inspect::element(&ref_id, element))
            }
            Query::Screenshot(query) => {
                let as_jpeg = query.format() == StillImageFormat::Jpeg;
                let shot = self
                    .capture_picture(permit, &target_display_id, PictureSize::Points)?
                    .encode(as_jpeg.then_some(SCREENSHOT_JPEG_QUALITY))
                    .ok_or_else(|| {
                        BackendError::unavailable("macOS could not encode the picture")
                    })?;
                let shots = &mut self.session_mut(&req.tab_id)?.core.shots;
                let shot_id = shots.record_shot(&display, generation, shot.width, shot.height);
                InspectResult::Screenshot(ComputerScreenshot {
                    shot_id,
                    display_id: display.display_id,
                    width: shot.width as i32,
                    height: shot.height as i32,
                    image: shot.image,
                })
            }
            Query::Ocr(query) => {
                let picture =
                    self.capture_picture(permit, &target_display_id, PictureSize::Pixels)?;
                let request = RecognitionRequest {
                    tab_id: req.tab_id,
                    session_generation: generation,
                    preserve_refs: query.preserve_refs,
                    text: query.text,
                };
                let active = self.sessions[&request.tab_id].core.active_time();
                let job = move |deadline| {
                    let frame = picture.pixels().ok_or_else(|| {
                        BackendError::unavailable("macOS could not read the picture")
                    })?;
                    recognize(frame, query.region, &display, deadline, &active)
                };
                return Ok(Inspection::Recognize(request, Box::new(job)));
            }
            Query::Clipboard(()) => InspectResult::Clipboard(if self.live_os {
                input::read_clipboard()?
            } else {
                String::new()
            }),
        };
        Ok(Inspection::Reply(inspect::reply(generation, result)))
    }

    fn hit_test(&mut self, req: HitTestRequest) -> Result<HitTestResponse, BackendError> {
        let inner = req
            .req
            .ok_or_else(|| BackendError::invalid_argument("hit_test request is empty"))?;
        let generation = req.session_generation;
        self.require_desktop(&req.tab_id, generation)?;
        let session = self.session_mut(&req.tab_id)?;
        let _ = session.core.authorize_read(generation)?;
        let display_id = if inner.display_id.is_empty() {
            session.display.display_id.clone()
        } else {
            inner.display_id.clone()
        };

        let displays = self.current_displays();
        if !displays.iter().any(|d| d.display_id == display_id) {
            return Err(unknown_display());
        }
        let windows = self.current_windows(&display_id);
        if let Some((mut hit, window)) = self.element_at(&windows, (inner.x, inner.y), 1) {
            let mut node = hit.remove(0);
            // The window can hide the center of the element.
            if let Some(area) = window.bounds {
                node.clip = area;
            }
            let handle = node.handle.clone().ok_or_else(action::unavailable)?;
            let element = node.into_element(&displays);
            let session = self.session_mut(&req.tab_id)?;
            let found = vec![(element.clone(), handle)];
            let ref_id = session
                .elements
                .register(&mut session.core.shots, RefSource::Pick, found)
                .remove(0);
            return Ok(HitTestResponse {
                pick: Some(accessibility::element_pick(
                    element, ref_id, display_id, generation,
                )),
            });
        }

        Ok(HitTestResponse {
            pick: Some(ComputerPick {
                display_id,
                role: "region".into(),
                bounds: Some(ComputerRect {
                    x: inner.x,
                    y: inner.y,
                    width: 1.0,
                    height: 1.0,
                }),
                region_pick: true,
                session_generation: generation,
                ..Default::default()
            }),
        })
    }

    fn execute_action(
        &mut self,
        req: ExecuteActionRequest,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Execution, BackendError> {
        let action = req
            .action
            .ok_or_else(|| BackendError::invalid_argument("action payload is missing"))?;
        let live = self.live_os;
        let mut snapshot = self.require_desktop(&req.tab_id, req.session_generation)?;
        let session = &self.sessions[&req.tab_id];
        let mut permit = session.core.authorize_input(req.session_generation)?;

        let action = Action::parse(action)?;
        action::refuse_stop_shortcut(
            &action.operation,
            session.held.lock().modifiers(),
            self.hud.panic_hotkey(),
        )?;
        action::refuse_program(&action.operation)?;
        let displays = self.current_displays();
        if self.inactive_display_sleeps(&session.display, &displays, snapshot.screen_locked) {
            self.display_power.report_use(Instant::now(), true);
            return Err(BackendError::interrupted(permissions::DISPLAY_ASLEEP));
        }
        if let Some(message) = display_change(&session.display, &displays) {
            return Err(self.pause_for_request(&req.tab_id, message));
        }
        let display = session.display.clone();

        let compares = req.verify_effect && action.operation.shows_on_desktop();
        let source = (live && compares)
            .then(|| PictureSource::open(&display.display_id, PictureSize::Points))
            .flatten();
        let mut before = None;
        if compares {
            before = self.action_picture(&req.tab_id, source.as_ref());
            // The capture takes time, so each check of the desktop comes again after it.
            snapshot = self.require_desktop(&req.tab_id, req.session_generation)?;
            permit = self.sessions[&req.tab_id]
                .core
                .authorize_input(req.session_generation)?;
        }
        let windows = self.current_windows(&display.display_id);
        let front = front_window(
            &windows,
            ComputerWindow {
                pid: snapshot.frontmost_pid,
                app_id: snapshot.frontmost_bundle_id,
                app_name: snapshot.frontmost_app_name,
                ..Default::default()
            },
        );
        // The active application can have no window. Only use the earlier sample for
        // that case if it still owns the keyboard.
        let current = front.focused
            || self
                .keyboard_pid()
                .is_none_or(|pid| pid > 0 && pid == front.pid);
        action::require_expected_target(&action, current.then_some(&front))?;
        let mut action = action;
        let purpose = if matches!(action.operation, Operation::Fill { .. }) {
            Use::Fill
        } else {
            Use::Click
        };
        let shots = &self.sessions[&req.tab_id].core.shots;
        let expected = action::expected_elements(shots, &action.operation)?;
        let mut desktop = ActionDesktop {
            backend: self,
            tab_id: &req.tab_id,
            generation: req.session_generation,
            windows: &windows,
            meanwhile,
        };
        let element = action::locate_elements(expected, &mut action.operation, |expected| {
            target::locate(&mut desktop, &permit, expected, purpose)
        })?;
        let operation = action
            .locate(&desktop.backend.sessions[&req.tab_id].core.shots, &display)?
            .operation;
        // The read of the element can take seconds. A `fill` has happened also when the permit ends
        // after it.
        permit.check()?;
        let mut filled = None;
        if let Operation::Fill { target, text } = &operation {
            let field = if let Some(field) = element {
                field
            } else {
                let hit = desktop
                    .backend
                    .element_at(&windows, target.point, MAX_HIT_ELEMENTS);
                target::field_of(hit.map_or_default(|(hit, _)| hit))?
            };
            let segmented =
                |role: &str| matches!(role, "AXDateField" | "AXTimeField" | "AXDateTimeArea");
            if (segmented(&field.element.role) || segmented(&field.element.subrole))
                && super::calendar::iso(text).is_none()
            {
                permit.check()?;
                return Ok(Execution::Reply(ExecuteActionResponse {
                    effect: Some(action::segmented_field_effect()),
                    ..Default::default()
                }));
            }
            // A terminal or editor can expose only a caret-sized input buffer. Its
            // value says nothing about the complete line on the screen.
            let node = &field.element;
            let input_buffer = node.in_web_area
                && !node.is_password_field()
                && node.bounds.width <= node.bounds.height;
            let result = target::fill(&mut desktop, &permit, &field, (target.point, text))?;
            filled = Some((result, input_buffer));
        }
        let apps = match &operation {
            Operation::App {
                verb: AppVerb::Focus | AppVerb::Quit,
                ..
            } => self.current_apps(),
            _ => Vec::new(),
        };

        let session = self
            .sessions
            .get_mut(&req.tab_id)
            .expect("authorized session exists");
        if operation.is_pointer_input() {
            session.core.note_pointer(Instant::now());
        }
        // An isolated backend changes no real application.
        #[cfg(test)]
        let isolated = self.test_desktop.obeys;
        #[cfg(not(test))]
        let isolated = false;
        // The search for an application on the disk can take time.
        let perform = |change: &dyn Fn() -> bool| {
            !permit.is_ended() && if live { change() } else { isolated }
        };
        let sender = &self.send_input;
        let dispatched = match &operation {
            Operation::Pointer {
                kind,
                target: Place { point, .. },
                end,
                button,
                modifiers,
            } => {
                let end = end.as_ref().map(|end| end.point);
                let flags = input::modifier_flags(modifiers);
                let mut input = session.input(sender, &permit, flags, None);
                if matches!(kind, PointerKind::Click(_) | PointerKind::Drag) {
                    input.port.clicks = Clicks::OfAction(0);
                }
                input.pointer_action(*kind, *point, end, *button, Vec::new())
            }
            Operation::Scroll {
                target,
                delta: (delta_x, delta_y),
                modifiers,
            } => {
                let flags = input::modifier_flags(modifiers);
                let mut input = session.input(sender, &permit, flags, None);
                target
                    .as_ref()
                    .is_none_or(|target| input.move_pointer(target.point))
                    && sender.send(
                        &permit,
                        &InputEvent::Scroll {
                            delta_x: *delta_x,
                            delta_y: *delta_y,
                            flags: flags | input::held_flags(&session.held.lock()),
                        },
                    )
            }
            Operation::Key {
                phase,
                key,
                modifiers,
            } => {
                let layout = live.then(KeyboardLayout::active).flatten();
                session.send_key((sender, &permit), layout.as_ref(), *phase, key, modifiers)?
            }
            Operation::Type(text) => self.type_text(&permit, text)?,
            Operation::Fill { .. } => filled.is_some(),
            Operation::ClipboardWrite(text) => perform(&|| input::write_clipboard(&permit, text)),
            // `require_expected_target` checked this application, and another one can be active now.
            Operation::Menu(path) => {
                let selected = (self.select_menu)(&permit, front.pid, path);
                menu_result(&permit, path, selected)?;
                true
            }
            Operation::App {
                verb: AppVerb::Open,
                app,
            } => {
                let app = accessibility::find_installed_app(app).ok_or_else(|| {
                    BackendError::not_found(
                        "The application was not found. Use its name, such as TextEdit, or its bundle ID",
                    )
                })?;
                perform(&|| accessibility::open_app(&permit, &app))
            }
            Operation::App {
                verb: verb @ (AppVerb::Focus | AppVerb::Quit),
                app: name,
            } => {
                let app = apps
                    .iter()
                    .filter(|app| app.regular)
                    .map(|app| &app.info)
                    .find(|app| {
                        app.app_id.eq_ignore_ascii_case(name)
                            || app.name.eq_ignore_ascii_case(name)
                            || name.parse::<i32>() == Ok(app.pid)
                    })
                    .ok_or_else(|| BackendError::not_found("application was not found"))?;
                perform(&|| {
                    if *verb == AppVerb::Focus {
                        accessibility::focus_app(&permit, app.pid)
                    } else {
                        accessibility::quit_app(&permit, app.pid)
                    }
                })
            }
            // `refuse_program` refused it already.
            Operation::Run(_) => false,
            Operation::Window { id, change } => {
                let window = desktop_window::application_windows(&windows)
                    .find(|window| window.window_id == *id)
                    .ok_or_else(|| BackendError::not_found("window was not found"))?;
                perform(&|| accessibility::perform_window_action(&permit, *change, id, window.pid))
            }
        };
        action::require_dispatched(&permit, dispatched)?;

        let mut effect = self.action_effect(
            &req.tab_id,
            source.as_ref(),
            before.as_ref(),
            &display,
            meanwhile,
        );
        if let Some((filled, input_buffer)) = filled.filter(|_| req.verify_effect) {
            if input_buffer {
                effect.set_status(ComputerActionEffectStatus::Unverified);
                effect.error_message = "The input buffer may contain only the last text. Check the full line in a screenshot before pressing Enter".into();
            } else {
                let mut desktop = ActionDesktop {
                    backend: self,
                    tab_id: &req.tab_id,
                    generation: req.session_generation,
                    windows: &windows,
                    meanwhile,
                };
                let (text, shown) = target::filled_text(&mut desktop, &permit, filled);
                effect = action::filled_effect(effect, &text, &shown);
            }
        }
        Ok(Execution::Reply(ExecuteActionResponse {
            effect: Some(operation.proven_effect(effect)),
            pointer: action::reported_pointer(&operation),
        }))
    }

    fn release_held_inputs(
        &mut self,
        tab_id: &str,
        session_generation: u64,
    ) -> Result<ReleaseHeldInputsResponse, BackendError> {
        // An input of an ended session is still down for every other session.
        self.release_retired_input();
        let is_retired_input_released = self.unreleased.is_empty();
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return Ok(ReleaseHeldInputsResponse {
                held_inputs_released: is_retired_input_released,
            });
        };
        session.core.check_generation(session_generation)?;
        let mut held = session.held.lock();
        held.release_all(self.send_input.release());
        Ok(ReleaseHeldInputsResponse {
            held_inputs_released: is_retired_input_released && held.is_empty(),
        })
    }

    fn update_overlay(&mut self, req: UpdateOverlayRequest) -> Result<(), BackendError> {
        let displays = self.current_displays();
        let is_asleep = self.current_authority_snapshot().display_asleep;
        let Some(session) = self.sessions.get_mut(&req.tab_id) else {
            return Ok(());
        };
        if session.core.check(req.session_generation).is_err() {
            return Ok(());
        }
        self.hud.apply(
            &req,
            indicator_area(&session.display, &displays),
            session.display.scale_factor,
        );
        if req.active_control || req.private_entry {
            self.display_power.report_use(Instant::now(), is_asleep);
        }
        let events = &mut self.events;
        if session.core.set_private_entry(events, req.private_entry) {
            session.recording = None;
            session.capture_config.audio_enabled = false;
            // The next `UpdateStreamConfig` opens the primary stream again, without audio. Each old
            // stream takes its queued pictures and its queued audio with it.
            session.stream = None;
            session.sound_stream = None;
            session.low_stream = None;
            // The Worker forgets the pointer now, so the first update after Private Entry must have
            // the image again.
            session.pointer = CursorTracker::default();
        }
        Ok(())
    }

    fn decode_recording_frames(
        &self,
        req: DecodeRecordingFramesRequest,
    ) -> Result<Job<DecodeRecordingFramesResponse>, BackendError> {
        if req.mp4_path.is_empty() {
            return Err(BackendError::invalid_argument("mp4_path is required"));
        }
        if req.start_offset_ms < 0 || req.target_fps < 0 {
            return Err(BackendError::invalid_argument(
                "start_offset_ms and target_fps must not be negative",
            ));
        }
        Ok(Box::new(move |deadline| {
            let frames = capture::decode_mp4_recording_frames(
                &req.mp4_path,
                req.start_offset_ms,
                req.max_frames,
                req.target_fps,
                deadline,
            )
            .ok_or_else(|| {
                if Instant::now() >= deadline {
                    return BackendError::unavailable(DECODING_TOO_SLOW);
                }
                BackendError::not_found(format!(
                    "The recording has no readable picture at {} ms. Its file can be damaged",
                    req.start_offset_ms
                ))
            })?;
            Ok(DecodeRecordingFramesResponse { frames })
        }))
    }

    fn drain_events(&mut self) -> Vec<BackendEvent> {
        std::mem::take(&mut self.events)
    }

    fn poll(&mut self, media_ready: bool) -> Vec<BackendEvent> {
        let is_watched = self.sessions.values().any(MacSessionState::is_watched);
        let view_begins = self.display_power.set_watched(is_watched);
        if self.sessions.is_empty() && self.unreleased.is_empty() {
            return self.drain_events();
        }
        self.pause_stopped();
        let mut fresh = Vec::new();
        for tab_id in self.active_sessions() {
            let session = &self.sessions[&tab_id];
            let permit = session.core.authorize_media();
            let cursor = permit
                .as_ref()
                .filter(|_| media_ready && session.sends_pointer())
                .and_then(|permit| self.current_cursor(permit));
            // The viewer keeps its last picture during an interruption.
            let Some(session) = self.sessions.get_mut(&tab_id) else {
                continue;
            };
            let mut packets = Vec::new();
            if let Some(permit) = permit {
                drain_pictures(session, permit, media_ready, cursor, &mut packets);
            }
            if let Some(permit) = session.core.authorize_sound().filter(|_| media_ready) {
                drain_sound(session, &permit, &mut packets);
            }
            if media_ready {
                self.emit_stills(&tab_id, &mut packets);
            }
            fresh.push((tab_id, packets));
        }

        // Each check below reads the desktop after the drain. So a packet leaves only when the
        // session could still use the desktop after its capture.
        let snapshot = self.current_authority_snapshot();
        if let Some(message) = permissions::lost_authority(&snapshot) {
            let tab_ids: Vec<_> = self.sessions.keys().cloned().collect();
            for tab_id in tab_ids {
                let reason = ComputerBlockedReason::SessionAuthorityLost;
                self.pause_session(&tab_id, reason, message);
            }
            return self.drain_events();
        }
        if view_begins {
            self.display_power
                .report_use(Instant::now(), snapshot.display_asleep);
        }

        self.release_retired_input();
        for session in self.sessions.values_mut() {
            // An input whose release failed must go up, also in an active session.
            let mut held = session.held.lock();
            held.release_overdue(self.send_input.release());
            session.core.desktop_returned(&mut self.events);
        }

        let is_capturing = fresh
            .iter()
            .any(|(tab_id, _)| self.sessions[tab_id].streams().next().is_some());
        let windows = if is_capturing {
            self.current_windows("")
        } else {
            Vec::new()
        };
        let displays = if fresh.is_empty() {
            Vec::new()
        } else {
            self.current_displays()
        };
        let mut snapshot = snapshot;
        let all_asleep = snapshot.display_asleep;
        for (tab_id, packets) in fresh {
            snapshot.display_asleep = all_asleep
                || self.inactive_display_sleeps(
                    &self.sessions[&tab_id].display,
                    &displays,
                    snapshot.screen_locked,
                );
            if let Some((reason, message)) =
                self.pause_reason(&tab_id, &windows, &displays, &snapshot)
            {
                self.pause_session(&tab_id, reason, &message);
                continue;
            }
            self.events.extend(packets);
            if let Some(message) = self.follow_interruption(&tab_id, &snapshot) {
                let reason = ComputerBlockedReason::SessionAuthorityLost;
                self.pause_session(&tab_id, reason, message);
            }
        }
        self.drain_events()
    }

    fn shutdown(&mut self) {
        for session in std::mem::take(&mut self.sessions).into_values() {
            self.retire_session(session);
        }
        self.release_retired_input();
        self.transcoders.clear();
        self.display_power.release_all();
        self.hud.hide();
    }
}

#[cfg(test)]
pub(super) mod tests {
    use super::super::action::{Button, PointerPhase};
    use super::accessibility::{ElementAction, MacAxElement};
    use super::test_desktop::PowerCall;
    use super::*;
    use crate::inspect::samples::{self as replies, refs};
    use crate::platform::action::samples::{self, chord, key};
    use crate::proto::leapmux::v1::{
        ComputerAction, ComputerFindQuery, ComputerMouseButton, ComputerScreenshotQuery,
        MediaCodec, RpcErrorReason,
    };
    use crate::runner::samples::{polled_each, Served as _};

    #[test]
    fn macos_private_entry_primary_video_stops_on_authority_loss() {
        let authorized = SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        };
        let mut backend = MacosBackend::new_isolated_for_test(authorized.clone());
        backend
            .start_session(StartSessionRequest {
                tab_id: "private-video".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        backend
            .update_stream_config(UpdateStreamConfigRequest {
                tab_id: "private-video".into(),
                session_generation: 1,
                stream_config: Some(MediaStreamConfig {
                    max_width: 128,
                    max_height: 96,
                    enable_audio: true,
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap();
        assert!(
            backend.sessions["private-video"]
                .capture_config
                .audio_enabled
        );
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "private-video".into(),
                session_generation: 1,
                private_entry: true,
                ..Default::default()
            })
            .unwrap();
        let session = &backend.sessions["private-video"];
        assert!(session.core.is_private() && session.core.authorize_media().is_some());
        assert!(!session.capture_config.audio_enabled);
        assert!(session.recording.is_none());
        backend.test_authority_override = Some(SessionAuthoritySnapshot {
            on_console: false,
            ..authorized
        });
        let events = backend.poll(true);
        assert!(matches!(
            events.as_slice(),
            [BackendEvent::SessionAuthority(ev)] if !ev.authority_available
        ));
        let core = &backend.sessions["private-video"].core;
        assert!(core.authorize_media().is_none());
    }

    #[test]
    fn an_absent_action_and_the_start_of_a_program_send_no_input() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });
        backend
            .start_session(StartSessionRequest {
                tab_id: "dispatch".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        for (action, reason) in [
            (ComputerAction::default(), "the action is missing"),
            (
                samples::run(&["ls"]),
                "Only a Linux desktop can start a program",
            ),
        ] {
            let result = backend.executed(ExecuteActionRequest {
                tab_id: "dispatch".into(),
                session_generation: 1,
                action: Some(action),
                ..Default::default()
            });
            let refused = result.unwrap_err();
            assert_eq!((refused.code, refused.message.as_str()), (3, reason));
        }
        assert_eq!(backend.test_desktop.take_input(), []);
    }

    #[test]
    fn native_regression_stale_overlay_cannot_change_session() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });
        backend
            .start_session(StartSessionRequest {
                tab_id: "test-tab".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 5,
                ..Default::default()
            })
            .unwrap();
        let _ = backend.update_overlay(UpdateOverlayRequest {
            tab_id: "test-tab".into(),
            session_generation: 4,
            active_control: true,
            private_entry: true,
            ..Default::default()
        });
        assert!(!backend.sessions["test-tab"].core.is_private());
    }

    #[test]
    fn native_regression_old_stop_preserves_new_recording() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });
        backend
            .start_session(StartSessionRequest {
                tab_id: "test-tab".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 5,
                ..Default::default()
            })
            .unwrap();
        backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "test-tab".into(),
                recording_id: "new-recording".into(),
                session_generation: 5,
                ..Default::default()
            })
            .unwrap();
        backend
            .stop_recording_encoder(StopRecordingEncoderRequest {
                tab_id: "test-tab".into(),
                recording_id: "old-recording".into(),
            })
            .unwrap();
        let recording = backend.sessions["test-tab"].recording.as_ref();
        assert_eq!(recording.unwrap().id, "new-recording");
    }

    #[test]
    fn native_regression_feedback_rejects_stale_generation() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });
        backend
            .start_session(StartSessionRequest {
                tab_id: "test-tab".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 5,
                ..Default::default()
            })
            .unwrap();
        let result = backend.apply_media_feedback(MediaFeedbackPush {
            tab_id: "test-tab".into(),
            session_generation: 4,
            feedback: Some(crate::proto::leapmux::v1::MediaFeedback {
                decode_queue_depth: 9,
                ..Default::default()
            }),
            ..Default::default()
        });
        assert_eq!(
            result.unwrap_err().reason,
            RpcErrorReason::ComputerGenerationStale
        );
    }

    #[test]
    fn stale_cleanup_preserves_the_current_session_and_held_inputs() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });
        backend
            .start_session(StartSessionRequest {
                tab_id: "mac-stale".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 9,
                ..Default::default()
            })
            .unwrap();
        backend
            .sessions
            .get_mut("mac-stale")
            .unwrap()
            .held
            .lock()
            .key_down("Cmd", 0x37);
        assert!(backend.release_held_inputs("mac-stale", 8).is_err());
        assert!(!backend.sessions["mac-stale"].held.lock().is_empty());
        assert!(backend
            .stop_session(StopSessionRequest {
                tab_id: "mac-stale".into(),
                session_generation: 8,
            })
            .is_err());
        assert!(backend.sessions.contains_key("mac-stale"));
    }

    #[test]
    fn another_user_at_the_console_ends_the_use_of_the_desktop_until_a_handback() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        start_recording(&mut backend).unwrap();
        act(&mut backend, key("key_down", "Cmd")).unwrap();

        let other_user = SessionAuthoritySnapshot {
            on_console: false,
            ..authorized("Editor")
        };
        backend.test_authority_override = Some(other_user);
        let events = backend.poll(true);
        assert!(
            matches!(
                events.as_slice(),
                [BackendEvent::SessionAuthority(event)]
                    if !event.authority_available
                        && event.reason() == ComputerBlockedReason::SessionAuthorityLost
            ),
            "{events:?}"
        );
        let state = session(&mut backend);
        assert!(state.held.lock().is_empty());
        assert!(state.stream.is_none() && state.recording.is_none());

        backend.test_authority_override = Some(authorized("Editor"));
        let events = backend.poll(true);
        assert!(matches!(
            events.as_slice(),
            [BackendEvent::SessionAuthority(event)]
                if event.authority_available && event.session_generation == 1
        ));
        assert!(backend.poll(true).is_empty());
        let refused = act(&mut backend, at("click", 10.0, 10.0)).unwrap_err();
        assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
    }

    #[test]
    fn each_request_that_finds_the_authority_lost_pauses_the_session() {
        type Request = fn(&mut MacosBackend) -> Result<(), BackendError>;
        let update_config: Request = |backend| watch(backend, viewer());
        let requests: [(&str, Request); 5] = [
            ("action", |backend| {
                act(backend, at("click", 10.0, 10.0)).map(|_| ())
            }),
            ("read", |backend| {
                inspect(backend, "displays", "", false).map(|_| ())
            }),
            ("pick", |backend| {
                let request = HitTestRequest {
                    tab_id: "t".into(),
                    session_generation: 1,
                    req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest::default()),
                };
                backend.hit_test(request).map(|_| ())
            }),
            ("recording", start_recording),
            ("configuration", update_config),
        ];
        for (name, request) in requests {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, Some(viewer()));
            request(&mut backend).unwrap();
            act(&mut backend, key("key_down", "Shift")).unwrap();
            backend.test_desktop.take_input();
            backend.test_authority_override = Some(SessionAuthoritySnapshot {
                on_console: false,
                ..authorized("Editor")
            });
            for _ in 0..2 {
                let refused = request(&mut backend).unwrap_err();
                assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
            }
            assert_eq!(backend.test_desktop.take_input().len(), 1, "{name}");
            assert!(session(&mut backend).stream.is_none(), "{name}");
            let lost = (ComputerBlockedReason::SessionAuthorityLost, false);
            assert_eq!(authority_events(&backend.drain_events()), [lost], "{name}");
            assert!(backend.poll(true).is_empty(), "{name}: it was reported");
            backend.test_authority_override = Some(authorized("Editor"));
            let available = (ComputerBlockedReason::Unspecified, true);
            assert_eq!(authority_events(&backend.poll(true)), [available], "{name}");
            // A request of a paused session still fails after the return of the desktop.
            request(&mut backend).unwrap_err();
            assert!(backend.poll(true).is_empty(), "{name}");
        }
    }

    #[test]
    fn a_feedback_of_a_viewer_reads_nothing_of_the_desktop() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend.test_desktop.take_reads();
        let feedback = || MediaFeedbackPush {
            tab_id: "t".into(),
            session_generation: 1,
            feedback: Some(crate::proto::leapmux::v1::MediaFeedback::default()),
            ..Default::default()
        };
        backend.apply_media_feedback(feedback()).unwrap();
        assert_eq!(backend.test_desktop.take_reads(), (0, 0));
        backend.pause_session("t", ComputerBlockedReason::LocalKillSwitch, "paused");
        backend.apply_media_feedback(feedback()).unwrap_err();
    }

    #[test]
    fn macos_backend_transcode_frame_encodes_synthetic_jpeg_to_h264_and_decodes_synthetic_mp4() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            frontmost_bundle_id: "com.example.App".into(),
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });

        // Build synthetic 160x120 JPEG via ImageIO (never touches user screen).
        let rgba = vec![128_u8; 160 * 120 * 4];
        let jpeg = bridge::take_byte_buf(
            // SAFETY: `rgba` has 160*120*4 valid bytes.
            unsafe { bridge::lmx_macos_encode_rgba_to_jpeg(rgba.as_ptr(), 160, 120, 0.85) },
        );
        let resp = backend
            .transcode_frame(TranscodeFrameRequest {
                stream_id: "browser-tab-1".into(),
                jpeg,
                target_codec: MediaCodec::H264 as i32,
                force_keyframe: true,
                target_bitrate_kbps: 1500,
                ..Default::default()
            })
            .expect("VideoToolbox transcode succeeds");
        let frame = resp.frame.expect("frame present");
        assert_eq!(frame.codec, MediaCodec::H264 as i32);
        assert!(frame.keyframe);
        assert!(frame.data.starts_with(&[0, 0, 0, 1]));

        // Decode synthetic MP4 via real AVAssetReader / AVAssetImageGenerator.
        let mp4 =
            std::env::temp_dir().join(format!("leapmux-backend-decode-{}.mp4", std::process::id()));
        let path_str = mp4.to_string_lossy().into_owned();
        let c_path = bridge::to_cstring_lossy(&path_str);
        // SAFETY: Writes a synthetic MP4 in temp dir.
        assert!(unsafe { bridge::lmx_macos_write_synthetic_mp4(c_path.as_ptr(), 160, 120, 6, 10) });

        let decoded = backend
            .decoded(DecodeRecordingFramesRequest {
                mp4_path: path_str,
                start_offset_ms: 100,
                max_frames: 1,
                target_fps: 0,
            })
            .expect("real AVAssetImageGenerator exact decode succeeds");
        assert_eq!(decoded.frames.len(), 1);
        assert!(decoded.frames[0].image.starts_with(&[0xFF, 0xD8]));
        let _ = std::fs::remove_file(&mp4);
    }

    #[test]
    fn an_indicator_that_stays_in_the_picture_ends_the_capture() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            on_console: true,
            frontmost_bundle_id: "com.example.App".into(),
            screen_recording_granted: true,
            accessibility_granted: true,
            ..Default::default()
        });
        backend.test_desktop.knows_companion = false;
        backend
            .start_session(StartSessionRequest {
                tab_id: "t".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 4,
                ..Default::default()
            })
            .unwrap();
        backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "t".into(),
                recording_id: "rec".into(),
                session_generation: 4,
                keyframe_interval_ms: 10_000,
            })
            .unwrap();

        // The indicator appears after the stream started, and the filter does not take it.
        backend.test_desktop.show_indicator();
        let stream = backend
            .sessions
            .get_mut("t")
            .unwrap()
            .recording
            .as_mut()
            .unwrap()
            .stream
            .as_mut()
            .unwrap();
        stream.synthetic.as_mut().unwrap().refuses_updates = true;
        let events = backend.poll(true);

        let session = backend.sessions.get("t").unwrap();
        assert!(session.stream.is_none());
        assert!(session.recording.is_none());
        assert!(!session.core.is_active());

        assert!(events.iter().any(|e| matches!(
            e,
            BackendEvent::SessionAuthority(ev)
                if !ev.authority_available
                    && ev.reason == ComputerBlockedReason::SessionAuthorityLost as i32
        )));
    }

    pub(crate) fn authorized(front_app: &str) -> SessionAuthoritySnapshot {
        SessionAuthoritySnapshot {
            on_console: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            frontmost_app_name: front_app.into(),
            ..Default::default()
        }
    }

    fn viewer() -> MediaStreamConfig {
        MediaStreamConfig {
            max_width: 1280,
            max_height: 800,
            max_fps: 30,
            enable_still_patches: true,
            ..Default::default()
        }
    }

    const VAULT: i32 = 41;
    pub(crate) const EDITOR: i32 = 42;

    /// Starts a session, and then sends the configuration of a viewer, as the Worker does.
    pub(crate) fn start(backend: &mut MacosBackend, viewer: Option<MediaStreamConfig>) {
        backend
            .start_session(StartSessionRequest {
                tab_id: "t".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        if let Some(viewer) = viewer {
            watch(backend, viewer).unwrap();
        }
    }

    fn watch(backend: &mut MacosBackend, viewer: MediaStreamConfig) -> Result<(), BackendError> {
        backend.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "t".into(),
            session_generation: 1,
            stream_config: Some(viewer),
            ..Default::default()
        })
    }

    fn session(backend: &mut MacosBackend) -> &mut MacSessionState {
        backend.sessions.get_mut("t").unwrap()
    }

    fn stream(backend: &mut MacosBackend) -> &mut NativeCaptureStream {
        session(backend).stream.as_mut().unwrap()
    }

    pub(crate) fn act(
        backend: &mut MacosBackend,
        action: ComputerAction,
    ) -> Result<ExecuteActionResponse, BackendError> {
        backend.executed(ExecuteActionRequest {
            tab_id: "t".into(),
            session_generation: 1,
            action: Some(action),
            ..Default::default()
        })
    }

    pub(crate) fn at(kind: &str, x: f64, y: f64) -> ComputerAction {
        samples::action(kind, samples::at(x, y))
    }

    pub(crate) fn inspect(
        backend: &mut MacosBackend,
        query_kind: &str,
        selector: &str,
        preserve_refs: bool,
    ) -> Result<InspectResult, BackendError> {
        ask(backend, replies::query(query_kind, selector, preserve_refs))
    }

    fn ask(backend: &mut MacosBackend, query: Query) -> Result<InspectResult, BackendError> {
        backend
            .inspected(InspectRequest {
                tab_id: "t".into(),
                session_generation: 1,
                req: Some(replies::request(query)),
            })
            .map(replies::result)
    }

    fn start_recording(backend: &mut MacosBackend) -> Result<(), BackendError> {
        backend.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: "t".into(),
            recording_id: "rec".into(),
            session_generation: 1,
            ..Default::default()
        })
    }

    pub(crate) fn pick_at(backend: &mut MacosBackend, x: f64, y: f64) -> ComputerPick {
        let request = HitTestRequest {
            tab_id: "t".into(),
            session_generation: 1,
            req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest {
                x,
                y,
                ..Default::default()
            }),
        };
        backend.hit_test(request).unwrap().pick.unwrap()
    }

    fn recording_stream(backend: &mut MacosBackend) -> &mut NativeCaptureStream {
        let recording = session(backend).recording.as_mut().unwrap();
        recording.stream.as_mut().unwrap()
    }

    /// Lets the live encoder take a frame, and shows a picture to the viewer and to the recording.
    fn show_picture(backend: &mut MacosBackend) {
        backend.poll(true);
        stream(backend).push_picture(64, 48);
        if session(backend).recording.is_some() {
            recording_stream(backend).push_picture(64, 48);
        }
    }

    fn authority_events(events: &[BackendEvent]) -> Vec<(ComputerBlockedReason, bool)> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::SessionAuthority(event) => {
                    Some((event.reason(), event.authority_available))
                }
                _ => None,
            })
            .collect()
    }

    #[test]
    fn a_session_that_is_not_physical_is_refused() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized(""));
        for mode in [
            ComputerSessionMode::Unspecified as i32,
            ComputerSessionMode::Virtual as i32,
            99,
        ] {
            let refused = backend
                .start_session(StartSessionRequest {
                    tab_id: "t".into(),
                    mode,
                    session_generation: 1,
                    ..Default::default()
                })
                .unwrap_err();
            assert_eq!(refused.reason, RpcErrorReason::ComputerUnavailable);
        }
        assert!(backend.sessions.is_empty());
    }

    #[test]
    fn generation_zero_is_no_wildcard() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized(""));
        start(&mut backend, None);
        let stale = |result: Result<(), BackendError>| {
            assert_eq!(
                result.unwrap_err().reason,
                RpcErrorReason::ComputerGenerationStale
            );
        };
        stale(
            backend
                .executed(ExecuteActionRequest {
                    tab_id: "t".into(),
                    action: Some(at("click", 10.0, 10.0)),
                    ..Default::default()
                })
                .map(|_| ()),
        );
        stale(
            backend
                .inspected(InspectRequest {
                    tab_id: "t".into(),
                    req: Some(crate::proto::leapmux::v1::InspectComputerRequest {
                        query: Some(Query::Displays(())),
                        expected_session_generation: 1,
                        ..Default::default()
                    }),
                    ..Default::default()
                })
                .map(|_| ()),
        );
        stale(backend.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "t".into(),
            ..Default::default()
        }));
        stale(
            backend
                .start_session(StartSessionRequest {
                    tab_id: "new".into(),
                    mode: ComputerSessionMode::Physical as i32,
                    ..Default::default()
                })
                .map(|_| ()),
        );
    }

    #[test]
    fn the_end_of_a_transcode_stream_releases_its_encoder() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized(""));
        let rgba = vec![128_u8; 160 * 120 * 4];
        let jpeg = bridge::take_byte_buf(
            // SAFETY: `rgba` has 160*120*4 valid bytes.
            unsafe { bridge::lmx_macos_encode_rgba_to_jpeg(rgba.as_ptr(), 160, 120, 0.85) },
        );
        // The Browser window changed its size during the recording.
        let fitted = backend.transcode_frame(TranscodeFrameRequest {
            stream_id: "browser-rec-3".into(),
            jpeg: jpeg.clone(),
            fit_width: 320,
            fit_height: 180,
            ..Default::default()
        });
        let fitted = fitted.unwrap().frame.unwrap();
        assert_eq!((fitted.encoded_width, fitted.encoded_height), (320, 180));
        backend.end_transcode_stream("browser-rec-3");
        let mut transcode = |stream_id: &str, codec: MediaCodec| {
            let reply = backend.transcode_frame(TranscodeFrameRequest {
                stream_id: stream_id.into(),
                jpeg: jpeg.clone(),
                target_codec: codec as i32,
                ..Default::default()
            });
            let frame = reply.unwrap().frame.unwrap();
            assert_eq!((frame.codec, frame.keyframe), (codec as i32, true));
        };
        transcode("browser-rec-1", MediaCodec::H264);
        transcode("browser-rec-2", MediaCodec::H264);
        // Another codec for the same stream needs another encoder.
        transcode("browser-rec-2", MediaCodec::Hevc444);
        backend.end_transcode_stream("browser-rec-1");
        backend.end_transcode_stream("unknown");
        assert_eq!(
            backend.transcoders.keys().collect::<Vec<_>>(),
            ["browser-rec-2"]
        );
    }

    #[test]
    fn the_keyboard_owner_changes_before_the_workspace_updates() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Safari"));
        start(&mut backend, None);
        let d = &mut backend.test_desktop;
        d.activate_app(7, "com.apple.Safari", "Safari");
        d.open_window(7, "Safari", 0);
        d.windows[0].info.focused = true;
        d.windows[0].info.title = "Old".into();
        for pid in [8, 9] {
            d.run_app(pid, "Chrome");
            d.open_window(pid, "Chrome", 0);
            d.windows[0].info.title = format!("Document {pid}");
        }
        for pid in [7, 8, 9, 7] {
            backend.test_desktop.keyboard_pid = Some(pid);
            let matches = |backend: &MacosBackend| {
                backend
                    .current_apps()
                    .into_iter()
                    .find(|a| a.info.frontmost)
                    .map(|a| a.info.pid)
            };
            assert_eq!(matches(&backend), Some(pid));
            let active = backend
                .current_windows("")
                .into_iter()
                .find(|w| w.info.focused)
                .unwrap();
            assert_eq!(active.info.pid, pid);
            if pid != 7 {
                for (app, title) in [("Safari", ""), ("", "Old")] {
                    let guarded = samples::expecting(at("move", 50.0, 30.0), app, title);
                    assert_eq!(
                        act(&mut backend, guarded).unwrap_err().reason,
                        RpcErrorReason::ComputerExpectationMismatch
                    );
                }
                assert_eq!(backend.test_desktop.take_input(), []);
                let correct = samples::expecting(
                    at("move", 50.0, 30.0),
                    "Chrome",
                    &format!("Document {pid}"),
                );
                act(&mut backend, correct).unwrap();
                assert_eq!(backend.test_desktop.take_input().len(), 1);
            }
        }
    }

    #[test]
    fn no_keyboard_owner_cannot_reuse_the_previous_guard() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            frontmost_pid: 7,
            ..authorized("Safari")
        });
        start(&mut backend, None);
        backend.test_desktop.keyboard_pid = Some(0);
        let guarded = samples::expecting(at("move", 20.0, 30.0), "Safari", "");
        assert_eq!(
            act(&mut backend, guarded).unwrap_err().reason,
            RpcErrorReason::ComputerExpectationMismatch
        );
        assert_eq!(backend.test_desktop.take_input(), []);
    }

    #[test]
    fn an_expected_application_matches_its_name_or_its_bundle_id() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            frontmost_bundle_id: "com.google.Chrome".into(),
            ..authorized("Google Chrome")
        });
        start(&mut backend, None);
        let mut expect =
            |app: &str| act(&mut backend, samples::expecting(key("press", "c"), app, ""));
        expect("Google Chrome").unwrap();
        expect("com.google.chrome").unwrap();
        assert_eq!(
            expect("Safari").unwrap_err().reason,
            RpcErrorReason::ComputerExpectationMismatch
        );

        // A refused release would leave the key down.
        act(&mut backend, key("key_down", "Shift")).unwrap();
        let release = samples::expecting(key("key_up", "Shift"), "Safari", "");
        act(&mut backend, release).unwrap();
        assert!(session(&mut backend).held.lock().is_empty());
    }

    #[test]
    fn a_reply_holds_the_point_that_the_pointer_reached() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        let mut pointer = |action| {
            act(&mut backend, action)
                .unwrap()
                .pointer
                .map(|point| (point.x, point.y))
        };
        assert_eq!(pointer(at("click", 30.0, 40.0)), Some((30.0, 40.0)));
        let normalized = samples::action("move", samples::normalized(500.0, 1000.0));
        assert_eq!(pointer(normalized), Some((756.0, 982.0)));
        let drag = samples::drag(samples::at(30.0, 40.0), samples::at(70.0, 80.0));
        assert_eq!(pointer(drag), Some((70.0, 80.0)));
        assert_eq!(pointer(key("press", "Enter")), None);
        assert_eq!(pointer(at("scroll", 0.0, 0.0)), Some((0.0, 0.0)));
        assert_eq!(pointer(samples::scroll(None, (0.0, 40.0))), None);
    }

    #[test]
    fn only_a_scroll_without_a_target_leaves_the_pointer_where_it_is() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        act(&mut backend, at("move", 30.0, 40.0)).unwrap();
        for (target, moves) in [(None, &[][..]), (samples::at(0.0, 0.0), &[(0.0, 0.0)])] {
            backend.test_desktop.take_input();
            act(&mut backend, samples::scroll(target, (3.0, -4.0))).unwrap();
            let sent = backend.test_desktop.take_input();
            let moved: Vec<_> = sent
                .iter()
                .filter_map(|event| match event {
                    InputEvent::Mouse { point, .. } => Some(*point),
                    _ => None,
                })
                .collect();
            assert_eq!(moved, moves);
            assert!(matches!(
                sent.last(),
                Some(InputEvent::Scroll { delta_x, delta_y, .. })
                    if (*delta_x, *delta_y) == (3.0, -4.0)
            ));
        }
    }

    #[test]
    fn a_move_drags_with_the_first_button_that_is_down() {
        use ComputerMouseButton::{Left, Right};

        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        let turn = |backend: &mut MacosBackend, kind, button| {
            act(backend, samples::with_button(at(kind, 10.0, 10.0), button)).unwrap();
        };
        let dragged = |backend: &mut MacosBackend| {
            backend.test_desktop.take_input();
            act(backend, at("move", 50.0, 10.0)).unwrap();
            match backend.test_desktop.take_input().as_slice() {
                [InputEvent::Mouse { button, phase, .. }] => phase.map(|phase| (*button, phase)),
                other => panic!("{other:?}"),
            }
        };
        assert_eq!(dragged(&mut backend), None);
        turn(&mut backend, "mouse_down", Right);
        let right = Some((Button::Right, PointerPhase::Drag));
        assert_eq!(dragged(&mut backend), right);
        turn(&mut backend, "mouse_down", Left);
        let left = Some((Button::Left, PointerPhase::Drag));
        assert_eq!(dragged(&mut backend), left);
        turn(&mut backend, "mouse_up", Left);
        assert_eq!(dragged(&mut backend), right);
        turn(&mut backend, "mouse_up", Right);
        assert_eq!(dragged(&mut backend), None);
    }

    #[test]
    fn the_capture_leaves_out_the_indicator_that_opens_after_its_start() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        backend.test_desktop.knows_companion = false;
        start(&mut backend, Some(viewer()));
        assert!(!stream(&mut backend).hides_indicator());

        backend.test_desktop.show_indicator();
        for _ in 0..3 {
            assert_eq!(authority_events(&backend.poll(true)), []);
        }
        let stream = stream(&mut backend);
        assert!(stream.hides_indicator());
        assert_eq!(stream.synthetic.unwrap().filter_updates, 1);
    }

    #[test]
    fn a_stream_that_macos_ended_pauses_the_session() {
        for (code, is_low_tier, reason) in [
            (-3817, false, ComputerBlockedReason::LocalKillSwitch),
            (-3821, false, ComputerBlockedReason::SessionAuthorityLost),
            (-3815, true, ComputerBlockedReason::SessionAuthorityLost),
        ] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, Some(viewer()));
            configure(&mut backend, "", Some(low_viewer()));
            assert_eq!(authority_events(&backend.poll(true)), []);

            let session = session(&mut backend);
            let low = session.low_stream.as_mut().unwrap().stream.as_mut();
            let stream = if is_low_tier {
                low
            } else {
                session.stream.as_mut()
            };
            stream.unwrap().report_stop(code);
            assert_eq!(authority_events(&backend.poll(true)), [(reason, false)]);
        }
    }

    fn low_viewer() -> MediaStreamConfig {
        MediaStreamConfig {
            max_width: 390,
            max_height: 800,
            device_pixel_ratio: 2.0,
            max_fps: 10,
            ..Default::default()
        }
    }

    /// Sends the configuration of `viewer`, as each acknowledgement of a viewer does.
    fn configure(
        backend: &mut MacosBackend,
        display_id: &str,
        low_tier_config: Option<MediaStreamConfig>,
    ) {
        backend
            .update_stream_config(UpdateStreamConfigRequest {
                tab_id: "t".into(),
                session_generation: 1,
                display_id: display_id.into(),
                stream_config: Some(viewer()),
                low_tier_config,
            })
            .unwrap();
    }

    #[test]
    fn the_bitrate_of_a_capture_follows_the_shared_rule() {
        for stream_config in [None, Some(viewer()), Some(low_viewer())] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            let config = stream_config.clone().unwrap_or_default();
            let expected = stream_bitrate_kbps(&config, (1, 1));
            start(&mut backend, stream_config);
            let config = &session(&mut backend).capture_config;
            assert_eq!(config.target_bitrate_kbps, expected);
        }
    }

    #[test]
    fn a_repeated_configuration_keeps_both_streams_while_the_rate_adapts() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        configure(&mut backend, "", Some(low_viewer()));
        let low = |backend: &mut MacosBackend| {
            let low = session(backend).low_stream.as_ref().unwrap();
            let updates = low.stream.as_ref().unwrap().synthetic.unwrap();
            (low.config.clone(), updates.settings_updates)
        };
        let (low_config, _) = low(&mut backend);
        // The view has 780 pixels, and 5 of 16 steps of the display cover it.
        assert_eq!(low_config.size, (944, 612));

        for decode_queue_depth in [3, 3, 0, 0] {
            for low_tier in [false, true] {
                backend
                    .apply_media_feedback(MediaFeedbackPush {
                        tab_id: "t".into(),
                        session_generation: 1,
                        low_tier,
                        feedback: Some(crate::proto::leapmux::v1::MediaFeedback {
                            decode_queue_depth,
                            ..Default::default()
                        }),
                    })
                    .unwrap();
            }
            configure(&mut backend, "", Some(low_viewer()));
        }
        assert!(session(&mut backend).core.flow.target_fps() < 30);
        assert_eq!(session(&mut backend).capture_config.max_fps, 30);
        let updates = stream(&mut backend).synthetic.unwrap();
        assert_eq!((updates.settings_updates, updates.filter_updates), (0, 0));
        assert_eq!(low(&mut backend), (low_config, 0));
    }

    fn recorded_ids(events: Vec<BackendEvent>) -> Vec<String> {
        events
            .into_iter()
            .filter_map(|event| match event {
                BackendEvent::RecordingChunk(chunk) => Some(chunk.recording_id),
                _ => None,
            })
            .collect()
    }

    fn live_displays(events: &[BackendEvent]) -> Vec<&str> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                    media_packet::Packet::Video(frame) => Some(frame.display_id.as_str()),
                    _ => None,
                },
                _ => None,
            })
            .collect()
    }

    #[test]
    fn a_picture_leaves_for_the_viewer_and_for_the_recording() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        start_recording(&mut backend).unwrap();
        show_picture(&mut backend);
        let events = backend.poll(true);
        assert_eq!(live_displays(&events), ["cg-1"]);
        assert_eq!(recorded_ids(events), ["rec"]);
    }

    #[test]
    fn the_last_pictures_of_a_recording_leave_at_its_stop() {
        for stream_config in [None, Some(viewer())] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, stream_config);
            start_recording(&mut backend).unwrap();
            recording_stream(&mut backend).push_picture(64, 48);
            recording_stream(&mut backend).push_picture(64, 48);
            let mut stop = |recording_id: &str| {
                backend
                    .stop_recording_encoder(StopRecordingEncoderRequest {
                        tab_id: "t".into(),
                        recording_id: recording_id.into(),
                    })
                    .unwrap();
                recorded_ids(backend.drain_events())
            };
            assert_eq!(stop("other"), Vec::<String>::new());
            assert_eq!(stop("rec"), ["rec", "rec"]);
            assert_eq!(stop("rec"), Vec::<String>::new());

            // The next recording has only its own pictures.
            start_recording(&mut backend).unwrap();
            backend.poll(true);
            recording_stream(&mut backend).push_picture(64, 48);
            assert_eq!(recorded_ids(backend.poll(true)), ["rec"]);
        }
    }

    #[test]
    fn a_display_switch_continues_the_recording() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "t".into(),
                recording_id: "rec".into(),
                session_generation: 1,
                keyframe_interval_ms: 2_000,
            })
            .unwrap();
        configure(&mut backend, "cg-2", None);
        assert_eq!(stream(&mut backend).display_id(), "cg-2");
        assert_eq!(recording_stream(&mut backend).display_id(), "cg-2");
        show_picture(&mut backend);
        assert_eq!(recorded_ids(backend.poll(true)), ["rec"]);
    }

    #[test]
    fn a_recording_keeps_the_size_of_its_first_picture() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        start_recording(&mut backend).unwrap();
        // Returns the size in the file, and the still picture of a keyframe.
        let record = |backend: &mut MacosBackend, width, height| {
            recording_stream(backend).push_picture(width, height);
            let chunks: Vec<_> = backend
                .poll(true)
                .into_iter()
                .filter_map(|event| match event {
                    BackendEvent::RecordingChunk(chunk) => Some(chunk),
                    _ => None,
                })
                .collect();
            let [chunk] = &chunks[..] else {
                panic!("{chunks:?}");
            };
            let Some(media_packet::Packet::Video(frame)) =
                chunk.packet.as_ref().unwrap().packet.as_ref()
            else {
                panic!("{chunk:?}");
            };
            let size = (frame.encoded_width, frame.encoded_height);
            (size, chunk.still_image.clone())
        };
        assert_eq!(record(&mut backend, 320, 240).0, (320, 240));
        // The next displays are wider, higher and smaller, in this order.
        for (display_id, width, height, bar) in [
            ("cg-2", 640, 240, (160, 10)),
            ("cg-1", 320, 480, (10, 120)),
            ("cg-2", 160, 60, (160, 10)),
        ] {
            configure(&mut backend, display_id, None);
            let (size, still) = record(&mut backend, width, height);
            assert_eq!(size, (320, 240), "{width}x{height}");
            let (rgba, width, height) =
                crate::platform::media::decode_jpeg_to_rgba(&still).unwrap();
            assert_eq!((width, height), (320, 240));
            let tone = |(x, y): (usize, usize)| rgba[(y * 320 + x) * 4];
            assert!(tone(bar) < 10, "a black bar: {}", tone(bar));
            assert!(tone((160, 120)).abs_diff(0x80) < 10, "the picture");
        }

        // Another recording has the size of its own first picture.
        start_recording(&mut backend).unwrap();
        assert_eq!(record(&mut backend, 160, 60).0, (160, 60));
    }

    #[test]
    fn the_control_indicator_follows_the_controlled_display() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "t".into(),
                session_generation: 1,
                active_control: true,
                ..Default::default()
            })
            .unwrap();
        let left_edge = |backend: &MacosBackend| {
            let state = backend.hud.native_state();
            assert!(state.visible && state.is_isolated);
            assert_eq!((state.area.y, state.area.height), (0.0, 982.0));
            state.area.x
        };
        assert!(left_edge(&backend).abs() < 1.0);
        configure(&mut backend, "cg-2", None);
        assert!((left_edge(&backend) - 1512.0).abs() < 1.0);
    }

    #[test]
    fn a_low_tier_that_does_not_start_leaves_the_display_switch_complete() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend.test_desktop.refuses_stream = |config| config.size.0 < 1000;
        configure(&mut backend, "cg-2", Some(low_viewer()));
        assert_eq!(session(&mut backend).display.display_id, "cg-2");
        assert_eq!(stream(&mut backend).display_id(), "cg-2");
        assert!(session(&mut backend).low_stream.is_none());

        backend.test_desktop.refuses_stream = |_| false;
        configure(&mut backend, "", Some(low_viewer()));
        let low = session(&mut backend).low_stream.as_ref().unwrap();
        assert_eq!(low.stream.as_ref().unwrap().display_id(), "cg-2");
    }

    #[test]
    fn a_settled_picture_without_a_patch_is_tried_once() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        let now = std::time::Instant::now();
        let long_ago = now.checked_sub(Duration::from_secs(1)).unwrap();
        // The stream holds no picture, so the encoder of the patch gives nothing.
        let flow = &mut session(&mut backend).core.flow;
        flow.apply_config(&viewer());
        flow.commit_encoded_frame();
        flow.note_damage(long_ago);
        assert!(flow.should_emit_still_patch(now));
        assert!(backend.poll(true).is_empty());
        assert!(!session(&mut backend).core.flow.should_emit_still_patch(now));
    }

    /// A white picture with the size of a test display, as PNG.
    fn picture_of_display() -> Vec<u8> {
        // SAFETY: Draws an empty text into a picture in memory.
        bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_render_synthetic_text_png(c"".as_ptr(), 1512, 982)
        })
    }

    #[test]
    fn a_screenshot_has_the_requested_format_and_the_size_of_the_display() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.picture = Some(picture_of_display());
        for (format, start) in [
            (StillImageFormat::Unspecified, &b"\x89PNG"[..]),
            (StillImageFormat::Png, b"\x89PNG"),
            (StillImageFormat::Jpeg, &[0xFF, 0xD8]),
        ] {
            let query = Query::Screenshot(ComputerScreenshotQuery {
                format: format as i32,
                ..Default::default()
            });
            let Ok(InspectResult::Screenshot(shot)) = ask(&mut backend, query) else {
                panic!("the reply is a screenshot");
            };
            assert!(shot.image.starts_with(start), "{format:?}");
            assert_eq!((shot.width, shot.height), (1512, 982));
            assert_eq!(shot.display_id, "cg-1");
            assert_ne!(shot.shot_id, "");
        }

        // Only the text recognition needs each pixel of a Retina display.
        inspect(&mut backend, "ocr", "", false).unwrap();
        assert_eq!(
            *backend.test_desktop.picture_sizes.lock().unwrap(),
            [
                PictureSize::Points,
                PictureSize::Points,
                PictureSize::Points,
                PictureSize::Pixels
            ]
        );

        // macOS gives no picture.
        backend.test_desktop.picture = None;
        for query in ["screenshot", "ocr"] {
            let failed = inspect(&mut backend, query, "", false).unwrap_err();
            assert_eq!(failed.reason, RpcErrorReason::ComputerUnavailable);
            assert!(failed.message.contains("could not capture"), "{failed:?}");
        }
    }

    fn click_ref(backend: &mut MacosBackend, ref_id: &str) -> Result<(f64, f64), BackendError> {
        let action = samples::action("click", samples::by_ref(ref_id));
        let pointer = act(backend, action)?.pointer.unwrap();
        Ok((pointer.x, pointer.y))
    }

    #[test]
    fn a_text_block_has_a_ref_that_a_click_accepts() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        let text = bridge::to_cstring_lossy("LEAPMUX 2027");
        // SAFETY: Draws the text into a picture in memory.
        let image = bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_render_synthetic_text_png(text.as_ptr(), 1512, 982)
        });
        backend.test_desktop.picture = Some(image);
        let reply = inspect(&mut backend, "ocr", "", false).unwrap();
        let blocks = refs(&reply);
        let InspectResult::Ocr(text) = &reply else {
            panic!("the reply is a recognized text");
        };
        assert!(text.text.contains(&format!("[{}]", blocks[0])));
        let (x, y) = click_ref(&mut backend, &blocks[0]).unwrap();
        assert!((0.0..1512.0).contains(&x) && (0.0..982.0).contains(&y));

        // A later run replaces the blocks, and a wait does not.
        let waiting = inspect(&mut backend, "ocr", "", true).unwrap();
        assert!(refs(&waiting).iter().all(String::is_empty));
        click_ref(&mut backend, &blocks[0]).unwrap();
        inspect(&mut backend, "ocr", "", false).unwrap();
        assert_eq!(click_ref(&mut backend, &blocks[0]).unwrap_err().code, 5);
    }

    #[test]
    fn each_element_of_a_snapshot_and_of_a_pick_has_its_own_ref() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        let window = ComputerRect {
            width: 400.0,
            height: 300.0,
            ..Default::default()
        };
        backend.test_desktop.open_window(EDITOR, "Editor", 0);
        backend.test_desktop.activate_app(EDITOR, "", "Editor");
        let node = |role: &str, y, value: &str| MacAxElement {
            pid: EDITOR,
            app_name: "Editor".into(),
            role: role.into(),
            value: value.into(),
            bounds: ComputerRect {
                x: 10.0,
                y,
                width: 80.0,
                height: 20.0,
            },
            clip: window,
            ..Default::default()
        };
        backend.test_desktop.snapshot.elements = vec![
            node("AXStaticText", 40.0, "Total: 42"),
            MacAxElement {
                title: "Password".into(),
                ..node("AXSecureTextField", 80.0, "hunter2")
            },
            node("AXRow", 500.0, "below the window"),
        ];
        let reply = inspect(&mut backend, "snapshot", "", false).unwrap();
        assert!(!format!("{reply:?}").contains("hunter2"));
        let elements = refs(&reply);
        assert_eq!(click_ref(&mut backend, &elements[0]).unwrap(), (50.0, 50.0));
        assert!(replies::snapshot(&reply).text.contains("Password"));
        assert_eq!(click_ref(&mut backend, &elements[1]).unwrap(), (50.0, 90.0));
        let hidden = click_ref(&mut backend, &elements[2]).unwrap_err();
        assert!(hidden.message.contains("not visible"), "{hidden:?}");

        // A wait keeps the refs, and a read returns one element.
        inspect(&mut backend, "snapshot", "", true).unwrap();
        let read = inspect(&mut backend, "element", &elements[0], false);
        let Ok(InspectResult::Element(read)) = read else {
            panic!("the reply is an element");
        };
        assert_eq!(read.ref_id, elements[0]);
        assert_eq!(read.value, "Total: 42");
        let unknown = inspect(&mut backend, "element", "e0", false).unwrap_err();
        assert_eq!(unknown.code, 5);

        let mut pick = |y| {
            backend
                .hit_test(HitTestRequest {
                    tab_id: "t".into(),
                    session_generation: 1,
                    req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest {
                        x: 20.0,
                        y,
                        ..Default::default()
                    }),
                })
                .unwrap()
                .pick
                .unwrap()
        };
        let (label, password, region) = (pick(45.0), pick(85.0), pick(200.0));
        assert_eq!(label.ocr_text, "Total: 42");
        // The text of the pick is the label, and never the value.
        assert_eq!(
            (password.name.as_str(), password.ocr_text.as_str()),
            ("Password", "Password")
        );
        assert_ne!(label.ref_id, password.ref_id);
        assert!(region.region_pick && region.ref_id.is_empty());
        // The Worker assigns the ID of a pick.
        assert!([&label, &password, &region]
            .iter()
            .all(|pick| pick.pick_id.is_empty()));
        assert_eq!(
            click_ref(&mut backend, &label.ref_id).unwrap(),
            (50.0, 50.0)
        );
    }

    #[test]
    fn a_picked_element_is_clicked_in_the_part_that_its_window_shows() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.open_window(EDITOR, "Editor", 0);
        // The window ends at 982 points, and the row continues below it.
        backend.test_desktop.snapshot.elements = vec![MacAxElement {
            pid: EDITOR,
            app_name: "Editor".into(),
            role: "AXRow".into(),
            bounds: ComputerRect {
                x: 0.0,
                y: 962.0,
                width: 100.0,
                height: 1000.0,
            },
            clip: ComputerRect {
                width: 5000.0,
                height: 5000.0,
                ..Default::default()
            },
            ..Default::default()
        }];
        let picked = backend
            .hit_test(HitTestRequest {
                tab_id: "t".into(),
                session_generation: 1,
                req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest {
                    x: 10.0,
                    y: 970.0,
                    ..Default::default()
                }),
            })
            .unwrap();
        let ref_id = picked.pick.unwrap().ref_id;
        assert_eq!(click_ref(&mut backend, &ref_id).unwrap(), (50.0, 972.0));
    }

    #[test]
    fn a_poll_reads_only_what_a_session_needs() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        assert!(backend.poll(true).is_empty());
        assert_eq!(backend.test_desktop.take_reads(), (0, 0));

        start(&mut backend, Some(viewer()));
        backend.test_desktop.take_reads();
        backend.poll(true);
        assert_eq!(backend.test_desktop.take_reads(), (1, 1));

        backend.pause_session("t", ComputerBlockedReason::LocalKillSwitch, "paused");
        backend.poll(true);
        assert_eq!(backend.test_desktop.take_reads(), (1, 0));
    }

    #[test]
    fn the_window_list_holds_only_ordinary_windows() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.open_window(EDITOR, "Editor", 0);
        backend.test_desktop.open_window(VAULT, "1Password", 25);
        backend.test_desktop.show_indicator();
        let reply = inspect(&mut backend, "windows", "", false).unwrap();
        let InspectResult::Windows(list) = reply else {
            panic!("the reply is a list of windows");
        };
        let names: Vec<_> = list.windows.iter().map(|window| &window.app_name).collect();
        assert_eq!(names, ["Editor"]);
    }

    #[test]
    fn a_search_returns_the_elements_that_match_with_refs_that_an_action_accepts() {
        const CHROME: i32 = 45;
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Google Chrome"));
        start(&mut backend, None);
        backend.test_desktop.open_window(CHROME, "Google Chrome", 0);
        backend
            .test_desktop
            .activate_app(CHROME, "com.google.Chrome", "Google Chrome");
        let of_browser = |role: &str, title: &str, y| MacAxElement {
            pid: CHROME,
            app_name: "Google Chrome".into(),
            ..element(role, title, y)
        };
        backend.test_desktop.snapshot.elements = vec![
            of_browser("AXButton", "Save", 40.0),
            of_browser("AXMenuItem", "Save as", 80.0),
            MacAxElement {
                value: "save-the-world".into(),
                ..of_browser("AXSecureTextField", "Password", 120.0)
            },
        ];
        let find = |backend: &mut MacosBackend, role: &str, limit| {
            let query = Query::Find(ComputerFindQuery {
                text: "SAVE".into(),
                role: role.into(),
                limit,
                ..Default::default()
            });
            let found = ask(backend, query).unwrap();
            let snapshot = replies::snapshot(&found);
            let names: Vec<_> = snapshot.elements.iter().map(|e| e.name.clone()).collect();
            (
                names,
                snapshot.truncated,
                snapshot.text.clone(),
                refs(&found),
            )
        };
        // The browser only starts to show its web content.
        let (names, truncated, text, _) = find(&mut backend, "", 0);
        assert_eq!((names.len(), truncated), (2, true));
        assert!(text.contains("Search again in 3 seconds"), "{text}");

        let (names, truncated, ..) = find(&mut backend, "", 0);
        assert_eq!(names, ["Save", "Save as"]);
        assert!(!truncated);
        let (names, truncated, text, _) = find(&mut backend, "", 1);
        assert_eq!((names.len(), truncated), (1, true));
        assert!(text.contains("More elements can match"), "{text}");
        let (names, _, _, refs) = find(&mut backend, "push button", 0);
        assert_eq!(names, ["Save"]);
        assert_eq!(click_ref(&mut backend, &refs[0]).unwrap(), (50.0, 50.0));
        let empty = ask(&mut backend, Query::Find(ComputerFindQuery::default()));
        assert_eq!(empty.unwrap_err().code, 3);
    }

    #[test]
    fn an_input_of_the_pointer_delays_the_sharp_picture() {
        let long_ago = Instant::now().checked_sub(Duration::from_secs(5)).unwrap();
        for (action, is_due) in [
            (key("press", "a"), true),
            (at("move", 10.0, 10.0), false),
            (samples::scroll(None, (0.0, 40.0)), false),
        ] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, Some(viewer()));
            let flow = &mut session(&mut backend).core.flow;
            flow.note_damage(long_ago);
            flow.commit_encoded_frame();
            let now = Instant::now();
            act(&mut backend, action).unwrap();
            let core = &mut session(&mut backend).core;
            assert_eq!(core.still_patch_is_due(false, now), is_due);
        }
    }

    /// The type, the count and the flags of each mouse event that the backend sent.
    fn mouse_events(backend: &MacosBackend) -> Vec<(Option<PointerPhase>, u16, u64)> {
        let sent = backend.test_desktop.take_input();
        sent.iter()
            .map(|event| match event {
                InputEvent::Mouse {
                    phase,
                    clicks,
                    flags,
                    ..
                } => (*phase, *clicks, *flags),
                other => panic!("{other:?}"),
            })
            .collect()
    }

    #[test]
    fn two_quick_presses_of_a_viewer_are_a_double_click() {
        use PointerPhase::{Down, Drag, Up};
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        for (kind, x) in [
            ("mouse_down", 100.0),
            ("mouse_up", 100.0),
            ("mouse_down", 102.0),
            // A drag after the second press selects words.
            ("move", 160.0),
            ("mouse_up", 160.0),
            ("move", 170.0),
            ("mouse_down", 400.0),
            ("mouse_up", 400.0),
        ] {
            act(&mut backend, at(kind, x, 50.0)).unwrap();
        }
        assert_eq!(
            mouse_events(&backend),
            [
                (Some(Down), 1, 0),
                (Some(Up), 1, 0),
                (Some(Down), 2, 0),
                (Some(Drag), 2, 0),
                (Some(Up), 2, 0),
                (None, 0, 0),
                (Some(Down), 1, 0),
                (Some(Up), 1, 0),
            ]
        );
        act(&mut backend, at("dblclick", 700.0, 50.0)).unwrap();
        let counts: Vec<_> = mouse_events(&backend).iter().map(|event| event.1).collect();
        assert_eq!(counts, [1, 1, 2, 2]);
    }

    #[test]
    fn a_click_whose_release_fails_keeps_its_button_held() {
        for kind in ["click", "drag"] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            backend.test_desktop.input.lock().unwrap().refuses = |event| {
                matches!(
                    event,
                    InputEvent::Mouse {
                        phase: Some(PointerPhase::Up),
                        ..
                    }
                )
            };
            act(&mut backend, at(kind, 100.0, 50.0)).unwrap_err();
            let refused = backend.release_held_inputs("t", 1).unwrap();
            assert!(!refused.held_inputs_released);
            let held = session(&mut backend).held.clone();
            assert!(held.lock().buttons().eq([Button::Left]));

            backend.test_desktop.input.lock().unwrap().refuses = |_| false;
            backend.test_desktop.take_input();
            let released = backend.release_held_inputs("t", 1).unwrap();
            assert!(released.held_inputs_released);
            assert_eq!(mouse_events(&backend), [(Some(PointerPhase::Up), 1, 0)]);
        }
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        assert!(
            backend
                .release_held_inputs("unknown", 1)
                .unwrap()
                .held_inputs_released
        );
    }

    #[test]
    fn a_poll_repeats_a_release_that_failed() {
        for is_paused in [false, true] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            act(&mut backend, key("key_down", "a")).unwrap();
            act(&mut backend, at("mouse_down", 100.0, 50.0)).unwrap();
            backend.test_desktop.input.lock().unwrap().refuses = |_| true;
            if is_paused {
                backend.pause_session("t", ComputerBlockedReason::LocalKillSwitch, "paused");
            } else {
                act(&mut backend, key("key_up", "a")).unwrap_err();
                act(&mut backend, at("mouse_up", 100.0, 50.0)).unwrap_err();
            }
            backend.poll(true);
            assert!(!session(&mut backend).held.lock().is_empty());

            backend.test_desktop.input.lock().unwrap().refuses = |_| false;
            backend.poll(true);
            assert!(
                session(&mut backend).held.lock().is_empty(),
                "paused: {is_paused}"
            );
        }
        // Nobody released this key, so it stays down.
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        act(&mut backend, key("key_down", "Shift")).unwrap();
        backend.poll(true);
        assert!(!session(&mut backend).held.lock().is_empty());
    }

    #[test]
    fn a_held_modifier_affects_the_next_click_and_key() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        let shift = input::modifier_flags(&[action::Modifier::Shift]);
        let command = input::modifier_flags(&[action::Modifier::Meta]);
        act(&mut backend, key("key_down", "Shift")).unwrap();
        act(&mut backend, chord("press", "Cmd+z")).unwrap();
        act(&mut backend, key("key_up", "Shift")).unwrap();
        let sent: Vec<_> = backend
            .test_desktop
            .take_input()
            .iter()
            .map(|event| match event {
                InputEvent::Key { is_down, flags, .. } => (*is_down, *flags),
                other => panic!("{other:?}"),
            })
            .collect();
        assert_eq!(
            sent,
            [
                (true, shift),
                (true, shift | command),
                (false, shift | command),
                (false, 0)
            ]
        );

        act(&mut backend, key("key_down", "Shift")).unwrap();
        backend.test_desktop.take_input();
        act(&mut backend, at("click", 100.0, 50.0)).unwrap();
        assert!(mouse_events(&backend).iter().all(|event| event.2 == shift));
    }

    #[test]
    fn an_unknown_display_is_refused_and_changes_nothing() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        let refused = backend
            .start_session(StartSessionRequest {
                tab_id: "t".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                display_id: "cg-9".into(),
            })
            .unwrap_err();
        assert_eq!(refused.code, 5);
        assert!(backend.sessions.is_empty());

        start(&mut backend, Some(viewer()));
        let update = backend.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "t".into(),
            session_generation: 1,
            display_id: "cg-9".into(),
            stream_config: Some(low_viewer()),
            ..Default::default()
        });
        let query = backend.inspected(InspectRequest {
            tab_id: "t".into(),
            session_generation: 1,
            req: Some(crate::proto::leapmux::v1::InspectComputerRequest {
                query: Some(Query::Screenshot(ComputerScreenshotQuery {
                    display_id: "cg-9".into(),
                    ..Default::default()
                })),
                ..Default::default()
            }),
        });
        let pick = backend.hit_test(HitTestRequest {
            tab_id: "t".into(),
            session_generation: 1,
            req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest {
                display_id: "cg-9".into(),
                ..Default::default()
            }),
        });
        for error in [update.unwrap_err(), query.unwrap_err(), pick.unwrap_err()] {
            assert_eq!(error.code, 5, "{error:?}");
        }
        let session = session(&mut backend);
        assert_eq!(session.display.display_id, "cg-1");
        assert_eq!(session.capture_config.size, (1322, 858));
        assert!(session.core.is_active());

        backend.test_desktop.displays.clear();
        backend.sessions.clear();
        let without_display = backend.start_session(StartSessionRequest {
            tab_id: "t".into(),
            mode: ComputerSessionMode::Physical as i32,
            session_generation: 2,
            ..Default::default()
        });
        assert_eq!(without_display.unwrap_err().code, 5);
    }

    #[test]
    fn a_change_of_the_selected_display_pauses_the_session() {
        let disconnect = |displays: &mut Vec<ComputerDisplay>| {
            displays.pop();
        };
        let move_away = |displays: &mut Vec<ComputerDisplay>| displays[1].origin_x = -1512;
        let resize = |displays: &mut Vec<ComputerDisplay>| displays[1].logical_width = 1280.0;
        for change in [disconnect, move_away, resize] {
            for acts_first in [false, true] {
                let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
                start(&mut backend, Some(viewer()));
                configure(&mut backend, "cg-2", None);
                assert_eq!(authority_events(&backend.poll(true)), []);

                change(&mut backend.test_desktop.displays);
                if acts_first {
                    let refused = act(&mut backend, at("click", 1600.0, 50.0)).unwrap_err();
                    assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
                    assert_eq!(backend.test_desktop.take_input(), []);
                }
                let events = authority_events(&backend.poll(true));
                assert_eq!(
                    events[0],
                    (ComputerBlockedReason::SessionAuthorityLost, false)
                );
                assert!(session(&mut backend).stream.is_none());
            }
        }

        // Another display does not matter, and neither does the name of this one.
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend.test_desktop.displays.pop();
        backend.test_desktop.displays[0].name = "Another name".into();
        assert_eq!(authority_events(&backend.poll(true)), []);
    }

    #[test]
    fn a_missing_accessibility_permission_is_the_reason_in_the_error() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            accessibility_granted: false,
            ..authorized("Editor")
        });
        let refused = backend
            .start_session(StartSessionRequest {
                tab_id: "t".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap_err();
        assert!(
            refused.message.contains("System Settings > Privacy"),
            "{refused:?}"
        );
        assert!(backend.sessions.is_empty());
    }

    fn app_action(backend: &mut MacosBackend, kind: &str, app: &str) -> BackendError {
        act(backend, samples::app(kind, app)).unwrap_err()
    }

    #[test]
    fn an_application_is_found_before_an_action_on_it() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend
            .test_desktop
            .activate_app(EDITOR, "com.example.Editor", "Editor");
        // The isolated backend finds the application, and it starts, activates and ends nothing.
        for (kind, app) in [
            ("app_open", "TextEdit"),
            ("app_focus", "editor"),
            ("app_quit", "com.example.editor"),
            ("app_quit", "42"),
        ] {
            let found = app_action(&mut backend, kind, app);
            assert_eq!(found.reason, RpcErrorReason::ComputerUnavailable, "{app}");
        }
        for kind in ["app_open", "app_focus", "app_quit"] {
            let unknown = app_action(&mut backend, kind, "LeapMux No Such App");
            assert_eq!(unknown.code, 5, "{unknown:?}");
        }
    }

    #[test]
    fn an_open_password_manager_is_an_ordinary_application() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("1Password"));
        start(&mut backend, None);
        backend.test_desktop.open_window(VAULT, "1Password", 0);
        backend.test_desktop.windows[0].info.title = "Vault Entry".into();
        backend
            .test_desktop
            .activate_app(VAULT, "com.1password.1password", "1Password");
        backend.test_desktop.snapshot.elements = vec![MacAxElement {
            pid: VAULT,
            app_id: "com.1password.1password".into(),
            app_name: "1Password".into(),
            ..element("AXButton", "Copy Password", 40.0)
        }];

        let windows = inspect(&mut backend, "windows", "", false).unwrap();
        assert!(format!("{windows:?}").contains("Vault Entry"));
        let snapshot = inspect(&mut backend, "snapshot", "", false).unwrap();
        assert!(replies::snapshot(&snapshot).text.contains("Copy Password"));
        let button = refs(&snapshot)[0].clone();
        click_ref(&mut backend, &button).unwrap();
        for action in [
            at("click", 100.0, 100.0),
            key("press", "c"),
            samples::expecting(samples::scroll(None, (0.0, 40.0)), "", "vault entry"),
            samples::menu(&["Edit", "Copy"]),
        ] {
            backend.test_desktop.windows[0].info.focused = true;
            act(&mut backend, action).unwrap();
        }
        let focus = app_action(&mut backend, "app_focus", "1Password");
        assert_eq!(focus.reason, RpcErrorReason::ComputerUnavailable);
    }

    #[test]
    fn nobody_presses_the_stop_shortcut_remotely() {
        use crate::backend::PanicHotkey;
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        for (held, text) in [
            (&[][..], "Ctrl+Alt+Escape"),
            (&["Control", "Alt"], "Escape"),
            (&["Control"], "Option+Esc"),
        ] {
            for modifier in held {
                act(&mut backend, key("key_down", modifier)).unwrap();
            }
            backend.test_desktop.take_input();
            for kind in ["press", "key_down"] {
                let refused = act(&mut backend, chord(kind, text)).unwrap_err();
                assert_eq!(refused.code, 3, "{refused:?}");
                assert!(refused.message.contains("stop shortcut"), "{refused:?}");
            }
            assert_eq!(backend.test_desktop.take_input(), []);
            backend.release_held_inputs("t", 1).unwrap();
        }
        // The configured shortcut counts, and every other chord is an ordinary one.
        act(&mut backend, chord("press", "Ctrl+Shift+Escape")).unwrap();
        act(&mut backend, key("press", "Escape")).unwrap();
        backend.update_policy(PanicHotkey::ControlShift);
        act(&mut backend, chord("press", "Ctrl+Shift+Escape")).unwrap_err();
    }

    pub(crate) fn element(role: &str, title: &str, y: f64) -> MacAxElement {
        let area = |y, height| ComputerRect {
            x: 10.0,
            y,
            width: 80.0,
            height,
        };
        MacAxElement {
            pid: EDITOR,
            app_name: "Editor".into(),
            role: role.into(),
            title: title.into(),
            bounds: area(y, 20.0),
            clip: area(0.0, 900.0),
            // The window of `TestDesktop::open_window`.
            window: ComputerRect {
                width: 756.0,
                height: 982.0,
                ..Default::default()
            },
            ..Default::default()
        }
    }

    pub(crate) fn by_ref(kind: &str, ref_id: &str) -> ComputerAction {
        samples::action(kind, samples::by_ref(ref_id))
    }

    #[test]
    fn a_password_field_takes_a_fill_and_never_shows_its_value() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.open_window(EDITOR, "Editor", 0);
        backend.test_desktop.activate_app(EDITOR, "", "Editor");
        backend.test_desktop.snapshot.elements = vec![MacAxElement {
            value: "hunter2".into(),
            ..element("AXSecureTextField", "Password", 40.0)
        }];
        let snapshot = inspect(&mut backend, "snapshot", "", false).unwrap();
        let field = refs(&snapshot)[0].clone();
        let read = inspect(&mut backend, "element", &field, false).unwrap();
        let pick = pick_at(&mut backend, 20.0, 45.0);
        for reply in [
            format!("{snapshot:?}"),
            format!("{read:?}"),
            format!("{pick:?}"),
        ] {
            assert!(reply.contains("Password"), "{reply}");
            assert!(!reply.contains("hunter2"), "{reply}");
        }

        for action in [
            by_ref("fill", &field),
            at("fill", 20.0, 45.0),
            samples::fill(samples::by_ref(&field), ""),
        ] {
            let reply = act(&mut backend, action).unwrap();
            assert!(!format!("{reply:?}").contains("new text"));
        }
        assert_eq!(
            backend.test_desktop.element_actions,
            ["new text", "new text", ""]
                .map(|text| ElementAction::SetValue("Password".into(), text.into()))
        );
        // Another place has no element.
        let nothing_there = act(&mut backend, at("fill", 20.0, 200.0)).unwrap_err();
        assert_eq!(nothing_there.code, 5);
    }

    #[test]
    fn a_pick_ignores_the_indicator_and_an_empty_overlay() {
        const DOCK: i32 = 44;
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.open_window(EDITOR, "Editor", 0);
        backend.test_desktop.open_window(DOCK, "Dock", 20);
        backend.test_desktop.show_indicator();
        backend.test_desktop.snapshot.elements = vec![
            element("AXButton", "Send", 40.0),
            MacAxElement {
                pid: companion_pid(),
                ..element("AXWindow", "indicator", 40.0)
            },
        ];
        // The Dock reports its bar for each point of its window.
        let bar = element("AXList", "Dock", 900.0);
        backend.test_desktop.elsewhere = Some(MacAxElement { pid: DOCK, ..bar });
        let pick = backend
            .hit_test(HitTestRequest {
                tab_id: "t".into(),
                session_generation: 1,
                req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest {
                    x: 20.0,
                    y: 45.0,
                    ..Default::default()
                }),
            })
            .unwrap()
            .pick
            .unwrap();
        assert_eq!(
            (pick.name.as_str(), pick.role.as_str()),
            ("Send", "AXButton")
        );
    }

    #[test]
    fn a_snapshot_states_that_it_is_incomplete() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.activate_app(EDITOR, "", "Editor");
        let mut snapshot = |is_truncated, is_unanswered| {
            let desktop = &mut backend.test_desktop.snapshot;
            (desktop.is_truncated, desktop.is_unanswered) = (is_truncated, is_unanswered);
            let reply = inspect(&mut backend, "snapshot", "", false).unwrap();
            let snapshot = replies::snapshot(&reply);
            let is_incomplete = snapshot.text.contains("incomplete");
            (snapshot.truncated, is_incomplete, snapshot.notice.clone())
        };
        assert_eq!(snapshot(true, false), (true, true, String::new()));
        assert_eq!(snapshot(false, false), (false, false, String::new()));
        let reason = inspect::unanswered("Editor");
        assert!(reason.starts_with("Editor did not answer"), "{reason}");
        assert_eq!(snapshot(true, true), (true, true, reason));
    }

    #[test]
    fn a_browser_builds_its_tree_only_while_a_session_reads_it() {
        const CHROME: i32 = 45;
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Google Chrome"));
        start(&mut backend, None);
        backend
            .test_desktop
            .activate_app(CHROME, "com.google.Chrome", "Google Chrome");
        let is_incomplete = |backend: &mut MacosBackend| {
            let reply = inspect(backend, "snapshot", "", false).unwrap();
            replies::snapshot(&reply).truncated
        };
        // The browser needs some time before the web content is there.
        assert!(is_incomplete(&mut backend));
        assert!(!is_incomplete(&mut backend));
        backend.pause_session("t", ComputerBlockedReason::LocalKillSwitch, "paused");
        backend.shutdown();
        let attribute = "AXEnhancedUserInterface".to_string();
        assert_eq!(
            *backend.test_desktop.tree_switches.lock().unwrap(),
            [
                (CHROME, attribute.clone(), true),
                (CHROME, attribute, false)
            ]
        );
    }

    fn pointer_updates(events: &[BackendEvent]) -> Vec<(f64, usize)> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                    media_packet::Packet::Cursor(cursor) => Some((cursor.x, cursor.rgba.len())),
                    _ => None,
                },
                _ => None,
            })
            .collect()
    }

    #[test]
    fn the_pointer_returns_with_its_image_after_private_entry() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        let with_pointer = MediaStreamConfig {
            separate_cursor: true,
            ..viewer()
        };
        start(&mut backend, Some(with_pointer));
        backend.test_desktop.cursor = Some(MediaCursorUpdate {
            visible: true,
            x: 7.0,
            width: 2,
            height: 1,
            rgba: vec![9; 8],
            ..Default::default()
        });
        assert_eq!(pointer_updates(&backend.poll(true)), [(7.0, 8)]);
        assert_eq!(pointer_updates(&backend.poll(true)), []);

        let set_private = |backend: &mut MacosBackend, private_entry| {
            let overlay = UpdateOverlayRequest {
                tab_id: "t".into(),
                session_generation: 1,
                active_control: true,
                private_entry,
                ..Default::default()
            };
            backend.update_overlay(overlay).unwrap();
            pointer_updates(&backend.poll(true))
        };
        assert_eq!(set_private(&mut backend, true), []);
        assert_eq!(set_private(&mut backend, false), [(7.0, 8)]);
    }

    #[test]
    fn an_indicator_that_never_appears_pauses_the_session() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        let control = UpdateOverlayRequest {
            tab_id: "t".into(),
            session_generation: 1,
            active_control: true,
            controller_label: "Claude".into(),
            ..Default::default()
        };
        backend.update_overlay(control).unwrap();
        backend.update_policy(crate::backend::PanicHotkey::ControlShift);
        let text = backend.hud.native_state().text;
        assert_eq!(text, "LeapMux · Claude in control ⌃⇧Esc to stop");
        assert_eq!(authority_events(&backend.poll(true)), []);

        backend.hud.lose_window();
        assert_eq!(
            authority_events(&backend.poll(true)),
            [(ComputerBlockedReason::SessionAuthorityLost, false)]
        );
        assert!(!backend.hud.native_state().visible);
    }

    fn retina_viewer(max_width: i32) -> MediaStreamConfig {
        MediaStreamConfig {
            max_width,
            max_height: 982,
            device_pixel_ratio: 2.0,
            max_fps: 30,
            ..Default::default()
        }
    }

    #[test]
    fn a_viewer_gets_the_pixels_of_its_view_and_a_recording_keeps_the_points() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(retina_viewer(1512)));
        start_recording(&mut backend).unwrap();
        assert_eq!(stream(&mut backend).size(), (3024, 1964));
        assert_eq!(recording_stream(&mut backend).size(), (1512, 982));
        // The data grow with the picture.
        let bitrate = |backend: &mut MacosBackend| {
            let config = &session(backend).capture_config;
            config.target_bitrate_kbps
        };
        assert_eq!(bitrate(&mut backend), 6_093);

        // A smaller pane changes the running stream, and not the recording.
        watch(&mut backend, retina_viewer(400)).unwrap();
        assert_eq!(stream(&mut backend).size(), (944, 612));
        assert_eq!(bitrate(&mut backend), LOW_TIER_KBPS);
        watch(&mut backend, retina_viewer(1000)).unwrap();
        assert_eq!(stream(&mut backend).size(), (2078, 1350));
        let updates = |stream: &NativeCaptureStream| stream.synthetic.unwrap().settings_updates;
        assert_eq!(updates(stream(&mut backend)), 2);
        assert_eq!(updates(recording_stream(&mut backend)), 0);
        recording_stream(&mut backend).push_picture(64, 48);
        assert_eq!(recorded_ids(backend.poll(true)), ["rec"]);

        // The viewer leaves, and the recording continues.
        watch(&mut backend, MediaStreamConfig::default()).unwrap();
        assert!(session(&mut backend).stream.is_none());
        recording_stream(&mut backend).push_picture(64, 48);
        assert_eq!(recorded_ids(backend.poll(true)), ["rec"]);
    }

    fn retina_viewer_of_stills(max_width: i32) -> MediaStreamConfig {
        MediaStreamConfig {
            enable_still_patches: true,
            ..retina_viewer(max_width)
        }
    }

    /// The sizes of the still patches, in the order of their events.
    fn still_sizes(events: &[BackendEvent]) -> Vec<(i32, i32)> {
        let packets = events.iter().filter_map(|event| match event {
            BackendEvent::MediaPacket(event) => event.packet.as_ref()?.packet.as_ref(),
            _ => None,
        });
        packets
            .filter_map(|packet| match packet {
                media_packet::Packet::StillPatch(patch) => Some((patch.width, patch.height)),
                _ => None,
            })
            .collect()
    }

    /// Lets the desktop rest for longer than each delay of a still, and returns the sizes of the
    /// stills.
    fn stills_after_a_rest(backend: &mut MacosBackend) -> Vec<(i32, i32)> {
        let mut stills = still_sizes(&backend.poll(true));
        let long_ago = Instant::now().checked_sub(Duration::from_secs(10)).unwrap();
        session(backend).core.flow.note_damage(long_ago);
        stills.extend(still_sizes(&backend.poll(true)));
        stills
    }

    #[test]
    fn a_still_desktop_gets_a_sharp_picture_of_the_new_size_from_no_stream() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        // The size of this picture shows that the still comes from it.
        backend.test_desktop.picture = Some(picture_with_square(1));
        let asked = |backend: &MacosBackend| {
            std::mem::take(&mut *backend.test_desktop.picture_sizes.lock().unwrap())
        };
        start(&mut backend, Some(retina_viewer_of_stills(1000)));
        backend.poll(true);
        stream(&mut backend).push_picture(2078, 1350);
        // The stream has a picture of this size.
        assert_eq!(stills_after_a_rest(&mut backend), [(2078, 1350)]);
        assert_eq!(asked(&backend), []);

        // The pane grows, and the stream gives nothing.
        watch(&mut backend, retina_viewer_of_stills(1512)).unwrap();
        assert_eq!(stills_after_a_rest(&mut backend), [(151, 98)]);
        assert_eq!(asked(&backend), [PictureSize::Video(3024, 1964)]);
        // The same configuration again needs no other picture.
        watch(&mut backend, retina_viewer_of_stills(1512)).unwrap();
        assert_eq!(stills_after_a_rest(&mut backend), []);

        // The pictures of the stream are enough from its first one of the new size.
        stream(&mut backend).push_picture(3024, 1964);
        assert_eq!(stills_after_a_rest(&mut backend), [(3024, 1964)]);
        assert_eq!(asked(&backend), []);
    }

    #[test]
    fn each_tier_gets_the_still_of_its_own_stream() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        let low = MediaStreamConfig {
            enable_still_patches: true,
            ..low_viewer()
        };
        configure(&mut backend, "", Some(low));
        backend.poll(true);
        let size = stream(&mut backend).size();
        stream(&mut backend).push_picture(size.0, size.1);
        let low = session(&mut backend).low_stream.as_mut().unwrap();
        let low = low.stream.as_mut().unwrap();
        let low_size = low.size();
        low.push_picture(low_size.0, low_size.1);
        backend.poll(true);

        let long_ago = Instant::now().checked_sub(Duration::from_secs(10)).unwrap();
        for low_tier in [true, false] {
            let flow = session(&mut backend).core.flow_of(low_tier).unwrap();
            flow.note_damage(long_ago);
        }
        // No picture leaves while the IPC queue is full.
        assert_eq!(still_sizes(&backend.poll(false)), []);
        let events = backend.poll(true);
        let of_tier = |low_tier| {
            let events = events.iter().filter(|event| {
                matches!(event, BackendEvent::MediaPacket(event) if event.low_tier == low_tier)
            });
            still_sizes(&events.cloned().collect::<Vec<_>>())
        };
        assert_eq!(of_tier(true), [low_size]);
        assert_eq!(of_tier(false), [size]);
        assert_ne!(low_size, size);
    }

    /// A PNG of a photo needs about three bytes for each pixel, and a still has a limit.
    #[test]
    fn a_photo_that_is_too_large_as_png_is_a_still_in_jpeg() {
        let (width, height) = (2400_i32, 1600_i32);
        let noise: Vec<u8> = crate::platform::pictures::tests::random()
            .take((width * height) as usize)
            .flat_map(u32::to_le_bytes)
            .collect();
        // SAFETY: `noise` holds each pixel of the picture.
        let photo = bridge::take_byte_buf(unsafe {
            bridge::lmx_macos_encode_rgba_to_jpeg(noise.as_ptr(), width, height, 1.0)
        });
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        backend.test_desktop.picture = Some(photo);
        start(&mut backend, Some(retina_viewer_of_stills(1000)));
        backend.poll(true);
        // The stream has no picture of the right size, so the still comes from `test_desktop`.
        stream(&mut backend).push_picture(64, 48);
        backend.poll(true);
        let long_ago = Instant::now().checked_sub(Duration::from_secs(10)).unwrap();
        session(&mut backend).core.flow.note_damage(long_ago);
        let events = backend.poll(true);
        assert_eq!(still_sizes(&events), [(width, height)]);
        let still = events.iter().find_map(|event| match event {
            BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                media_packet::Packet::StillPatch(patch) => Some(patch),
                _ => None,
            },
            _ => None,
        });
        let still = still.unwrap();
        assert_eq!(still.format(), StillImageFormat::Jpeg);
        assert!(
            still.image.starts_with(&[0xFF, 0xD8])
                && super::capture::tests::has_full_color(&still.image)
        );
    }

    /// A JPEG has no limit for its data, so its video has one pixel for each point.
    #[test]
    fn a_view_in_jpeg_gets_points_and_a_still_with_each_pixel() {
        let in_jpeg = |max_width| MediaStreamConfig {
            supported_codecs: vec![MediaCodec::Jpeg as i32],
            ..retina_viewer_of_stills(max_width)
        };
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        backend.test_desktop.picture = Some(picture_with_square(1));
        start(&mut backend, Some(in_jpeg(1000)));
        assert_eq!(stream(&mut backend).size(), (1512, 982));
        backend.poll(true);
        stream(&mut backend).push_picture(1512, 982);
        assert_eq!(stills_after_a_rest(&mut backend), [(151, 98)]);
        // The pane grows. Only the still needs more pixels.
        watch(&mut backend, in_jpeg(1512)).unwrap();
        let updates = stream(&mut backend).synthetic.unwrap().settings_updates;
        assert_eq!(updates, 0);
        assert_eq!(stills_after_a_rest(&mut backend), [(151, 98)]);
        let asked = std::mem::take(&mut *backend.test_desktop.picture_sizes.lock().unwrap());
        let of_video = [(2078, 1350), (3024, 1964)].map(|(w, h)| PictureSize::Video(w, h));
        assert_eq!(asked, of_video);
        // The page can decode a video now.
        watch(&mut backend, retina_viewer_of_stills(1512)).unwrap();
        assert_eq!(stream(&mut backend).size(), (3024, 1964));
    }

    /// Private Entry sends no still, so only the video can be sharp.
    #[test]
    fn a_view_in_jpeg_has_each_pixel_when_no_still_follows() {
        let in_jpeg = |viewer: MediaStreamConfig| MediaStreamConfig {
            supported_codecs: vec![MediaCodec::Jpeg as i32],
            ..viewer
        };
        let (points, pixels) = ((1512, 982), (3024, 1964));
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(in_jpeg(retina_viewer(1512))));
        assert_eq!(stream(&mut backend).size(), pixels, "without stills");
        let viewer = in_jpeg(retina_viewer_of_stills(1512));
        watch(&mut backend, viewer.clone()).unwrap();
        assert_eq!(stream(&mut backend).size(), points);
        // The viewer has a slow network.
        for seq in 1..=3 {
            let request = MediaFeedbackPush {
                tab_id: "t".into(),
                session_generation: 1,
                feedback: Some(crate::proto::leapmux::v1::MediaFeedback {
                    last_decoded_seq: seq,
                    decode_queue_depth: 3,
                    ..Default::default()
                }),
                ..Default::default()
            };
            backend.apply_media_feedback(request).unwrap();
        }
        let rate = |backend: &mut MacosBackend| stream(backend).synthetic.unwrap().live_rate;
        let slow = rate(&mut backend);
        assert!(slow.0 < 30 && slow.1 < 88, "{slow:?}");

        // The Worker sends the configuration again after each change of Private Entry.
        enter_private_entry(&mut backend);
        watch(&mut backend, viewer.clone()).unwrap();
        assert_eq!(stream(&mut backend).size(), pixels);
        assert_eq!(rate(&mut backend), slow);
        backend.poll(true);
        stream(&mut backend).push_picture(pixels.0, pixels.1);
        assert_eq!(stills_after_a_rest(&mut backend), []);

        let end = UpdateOverlayRequest {
            tab_id: "t".into(),
            session_generation: 1,
            ..Default::default()
        };
        backend.update_overlay(end).unwrap();
        watch(&mut backend, viewer).unwrap();
        assert_eq!(stream(&mut backend).size(), points);
        assert_eq!(rate(&mut backend), slow);
        // The desktop still rests, and the last picture has the right size for the still.
        assert_eq!(stills_after_a_rest(&mut backend), [pixels]);
        let asked = backend.test_desktop.picture_sizes.lock().unwrap();
        assert_eq!(*asked, []);
    }

    #[test]
    fn a_new_size_of_the_small_viewer_changes_its_running_stream() {
        let small = |max_width| MediaStreamConfig {
            max_width,
            enable_still_patches: true,
            ..low_viewer()
        };
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        backend.test_desktop.picture = Some(picture_with_square(1));
        start(&mut backend, Some(viewer()));
        configure(&mut backend, "", Some(small(390)));
        let low = |backend: &mut MacosBackend| {
            let low = session(backend).low_stream.as_mut().unwrap();
            let stream = low.stream.as_mut().unwrap();
            (stream.size(), stream.synthetic.unwrap().settings_updates)
        };
        assert_eq!(low(&mut backend), ((944, 612), 0));
        backend.poll(true);
        let stream = session(&mut backend).low_stream.as_mut().unwrap();
        stream.stream.as_mut().unwrap().push_picture(944, 612);
        backend.poll(true);
        let rest = |backend: &mut MacosBackend| {
            let long_ago = Instant::now().checked_sub(Duration::from_secs(10)).unwrap();
            let flow = session(backend).core.flow_of(true).unwrap();
            flow.note_damage(long_ago);
            still_sizes(&backend.poll(true))
        };
        assert_eq!(rest(&mut backend), [(944, 612)]);
        for (max_width, expected) in [(700, (1512, 982)), (700, (1512, 982))] {
            configure(&mut backend, "", Some(small(max_width)));
            assert_eq!(low(&mut backend), (expected, 1));
        }
        // The desktop stays as it is, and the small viewer gets a sharp picture of its new size.
        assert_eq!(rest(&mut backend), [(151, 98)]);
        let asked = backend.test_desktop.picture_sizes.lock().unwrap().clone();
        assert_eq!(asked, [PictureSize::Video(1512, 982)]);

        // macOS refuses the next size, so the tier gets another stream.
        let stream = session(&mut backend).low_stream.as_mut().unwrap();
        let stream = stream.stream.as_mut().unwrap();
        stream.synthetic.as_mut().unwrap().refuses_updates = true;
        configure(&mut backend, "", Some(small(390)));
        assert_eq!(low(&mut backend), ((944, 612), 0));
    }

    #[test]
    fn a_picture_of_the_new_size_that_macos_refuses_is_tried_once() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(retina_viewer_of_stills(1000)));
        backend.poll(true);
        stream(&mut backend).push_picture(2078, 1350);
        assert_eq!(stills_after_a_rest(&mut backend), [(2078, 1350)]);
        watch(&mut backend, retina_viewer_of_stills(1512)).unwrap();
        for _ in 0..2 {
            assert_eq!(stills_after_a_rest(&mut backend), []);
        }
        assert!(session(&mut backend).core.is_active());
        let asked = backend.test_desktop.picture_sizes.lock().unwrap();
        assert_eq!(*asked, [PictureSize::Video(3024, 1964)]);
    }

    #[test]
    fn a_stream_that_refuses_its_new_size_gets_a_successor() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(retina_viewer(400)));
        let old = stream(&mut backend).synthetic.as_mut().unwrap();
        old.refuses_updates = true;
        watch(&mut backend, retina_viewer(1512)).unwrap();
        assert_eq!(stream(&mut backend).size(), (3024, 1964));
        assert_eq!(stream(&mut backend).synthetic.unwrap().settings_updates, 0);
        // macOS starts no other one.
        let new = stream(&mut backend).synthetic.as_mut().unwrap();
        new.refuses_updates = true;
        backend.test_desktop.refuses_stream = |_| true;
        watch(&mut backend, retina_viewer(400)).unwrap_err();
        assert!(!session(&mut backend).core.is_active());
    }

    #[test]
    fn a_recording_needs_no_stream_for_a_viewer() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        start_recording(&mut backend).unwrap();
        assert!(session(&mut backend).stream.is_none());
        assert_eq!(session(&mut backend).streams().count(), 1);
        // A stop in the menu bar of macOS ends the control also through this stream.
        recording_stream(&mut backend).report_stop(-3817);
        let stopped = [(ComputerBlockedReason::LocalKillSwitch, false)];
        assert_eq!(authority_events(&backend.poll(true)), stopped);
    }

    /// A picture of the display in one tone, with a black square.
    fn picture_with_square(size: u32) -> Vec<u8> {
        let mut frame = RgbaFrame::solid(151, 98, [200, 200, 200, 255]);
        frame.fill_rect(10, 20, size, size, [0, 0, 0, 255]);
        crate::platform::media::encode_rgba_to_png(&frame.rgba, 151, 98).unwrap()
    }

    /// Sends an action as the Worker does for an agent, and returns its effect.
    fn effect_of(backend: &mut MacosBackend, action: ComputerAction) -> ComputerActionEffect {
        let reply = backend.executed(ExecuteActionRequest {
            tab_id: "t".into(),
            session_generation: 1,
            action: Some(action),
            verify_effect: true,
        });
        reply.unwrap().effect.unwrap()
    }

    #[test]
    fn an_agent_learns_whether_its_action_changed_the_desktop() {
        use ComputerActionEffectStatus::{Confirmed, None as NoEffect, Unverified};
        let plain = || Some(picture_with_square(0));
        let changed = || Some(picture_with_square(20));
        // One pixel of a caret is no proof.
        let caret = || Some(picture_with_square(1));
        let moments = Duration::from_millis;
        for (name, pictures, expected, shortest, longest) in [
            ("at once", vec![plain(), changed()], Confirmed, 0, 400),
            (
                "later",
                vec![plain(), plain(), plain(), changed()],
                Confirmed,
                40,
                450,
            ),
            ("never", vec![plain()], NoEffect, 500, 2_000),
            ("only a caret", vec![plain(), caret()], Unverified, 150, 450),
            ("no picture before", vec![None], Unverified, 0, 100),
            ("no picture after", vec![plain(), None], Unverified, 0, 100),
        ] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            backend.test_desktop.picture = pictures.last().unwrap().clone();
            *backend.test_desktop.next_pictures.lock().unwrap() = pictures.into();
            let started = Instant::now();
            let effect = effect_of(&mut backend, at("click", 30.0, 40.0));
            let waited = started.elapsed();
            assert_eq!(effect.status(), expected, "{name}");
            assert!(waited >= moments(shortest), "{name}: {waited:?}");
            // The limit leaves time for a busy machine.
            assert!(waited < moments(longest + 1_500), "{name}: {waited:?}");
            assert_eq!(backend.test_desktop.take_input().len(), 2, "{name}");
            if expected == Confirmed {
                // The square in the points of the display.
                let area = effect.changed_rect.unwrap();
                assert!(
                    (area.x - 100.0).abs() < 1.0 && (area.y - 200.0).abs() < 1.0,
                    "{area:?}"
                );
                assert!((area.width - 200.0).abs() < 1.0, "{area:?}");
            }
            let sizes = backend.test_desktop.picture_sizes.lock().unwrap();
            assert!(sizes.iter().all(|size| *size == PictureSize::Points));
            if name == "no picture before" {
                assert_eq!(sizes.len(), 1, "nothing to compare with");
            }
        }

        // The input of a viewer captures nothing.
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.picture = plain();
        let reply = act(&mut backend, at("click", 30.0, 40.0)).unwrap();
        assert_eq!(reply.effect.unwrap().status(), Unverified);
        assert_eq!(*backend.test_desktop.picture_sizes.lock().unwrap(), []);
    }

    #[test]
    fn a_still_desktop_proves_no_failure_of_an_application_that_starts() {
        use ComputerActionEffectStatus::{None as NoEffect, Unverified};
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.obeys = true;
        backend.test_desktop.picture = Some(picture_with_square(0));
        backend
            .test_desktop
            .activate_app(EDITOR, "com.example.Editor", "Editor");
        for (kind, app, expected) in [
            ("app_open", "TextEdit", Unverified),
            ("app_quit", "Editor", Unverified),
            ("app_focus", "Editor", NoEffect),
        ] {
            let effect = effect_of(&mut backend, samples::app(kind, app));
            assert_eq!(effect.status(), expected, "{kind}");
        }
    }

    #[test]
    fn a_clipboard_write_needs_no_picture() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.picture = Some(picture_with_square(0));
        let write = || samples::clipboard_write("text");
        let request = |action| ExecuteActionRequest {
            tab_id: "t".into(),
            session_generation: 1,
            action: Some(action),
            verify_effect: true,
        };
        // The system refuses the write.
        let refused = backend.executed(request(write())).unwrap_err();
        assert_eq!(refused.message, action::unavailable().message);
        backend.test_desktop.obeys = true;
        let effect = effect_of(&mut backend, write());
        assert_eq!(effect.status(), ComputerActionEffectStatus::Confirmed);
        assert_eq!(effect.changed_rect, None);
        assert_eq!(*backend.test_desktop.picture_sizes.lock().unwrap(), []);
    }

    #[test]
    fn a_change_of_the_desktop_during_the_first_picture_stops_the_action() {
        // The capture takes time, and another user can sign in meanwhile.
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.picture = Some(picture_with_square(0));
        backend.test_desktop.authority_after_picture = Some(SessionAuthoritySnapshot {
            on_console: false,
            ..authorized("Editor")
        });
        let refused = backend.executed(ExecuteActionRequest {
            tab_id: "t".into(),
            session_generation: 1,
            action: Some(at("click", 30.0, 40.0)),
            verify_effect: true,
        });
        assert_eq!(
            refused.unwrap_err().reason,
            RpcErrorReason::ComputerAwaitingHandback
        );
        assert_eq!(backend.test_desktop.take_input(), []);
    }

    /// A search takes up to two seconds, and a poll in the middle of it finds the change.
    #[test]
    fn a_change_of_the_desktop_in_the_middle_of_a_search_gives_no_elements() {
        for kind in ["snapshot", "find"] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            backend.test_desktop.activate_app(EDITOR, "", "Editor");
            backend.test_desktop.snapshot.elements = vec![element("AXButton", "Send", 40.0)];
            backend.test_desktop.authority_during_wait = Some(SessionAuthoritySnapshot {
                on_console: false,
                ..authorized("Editor")
            });
            let request = InspectRequest {
                tab_id: "t".into(),
                session_generation: 1,
                req: Some(replies::request(replies::query(kind, "Send", false))),
            };
            let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
                backend.inspect(request, meanwhile)
            });
            let refused = reply.err().unwrap();
            assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
            let lost = (ComputerBlockedReason::SessionAuthorityLost, false);
            assert_eq!(authority_events(&events), [lost], "{kind}");
        }
    }

    type BackendCall<'a> = &'a dyn Fn(&mut MacosBackend);

    #[test]
    fn the_display_stays_on_while_somebody_watches_and_wakes_at_the_begin() {
        let wake = |id| PowerCall::Activity { last: 0, id };
        let hide = |backend: &mut MacosBackend| {
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: "t".into(),
                    session_generation: 1,
                    stream_config: Some(MediaStreamConfig::default()),
                    ..Default::default()
                })
                .unwrap();
            backend.poll(true);
        };
        let other_user = SessionAuthoritySnapshot {
            on_console: false,
            ..authorized("Editor")
        };
        let ends: [(&str, BackendCall); 4] = [
            ("the viewer leaves", &hide),
            ("a pause", &|backend| {
                backend.test_authority_override = Some(other_user.clone());
                backend.poll(true);
                // The next poll finds no active session.
                backend.poll(true);
            }),
            ("the end of the session", &|backend| {
                backend
                    .stop_session(StopSessionRequest {
                        tab_id: "t".into(),
                        session_generation: 1,
                    })
                    .unwrap();
                backend.poll(true);
            }),
            // Nothing polls after it.
            ("the end of the companion", &|backend| backend.shutdown()),
        ];
        for (name, end) in ends {
            let mut backend = MacosBackend::new_isolated_for_test(asleep());
            let power = backend.test_desktop.power.clone();
            start(&mut backend, None);
            // The start turned the display on, and nobody watches yet.
            assert_eq!(power.take(), [wake(1)]);
            backend.poll(true);
            assert_eq!(power.take(), []);

            backend.display_power.forget_last_report();
            configure(&mut backend, "", None);
            backend.poll(true);
            let begin = [PowerCall::KeepOn(2), PowerCall::Release(1), wake(3)];
            assert_eq!(power.take(), begin, "{name}");
            backend.poll(true);
            assert_eq!(power.take(), [], "the interruption ends no view");

            end(&mut backend);
            let calls = power.take();
            assert_eq!(calls.first(), Some(&PowerCall::Release(2)), "{name}");
            backend.poll(true);
            assert_eq!(power.take(), [], "{name}");
        }

        // A recording needs the picture also, and so does a viewer with only the small one.
        let views: [(&str, BackendCall); 2] = [
            ("a recording", &|backend| start_recording(backend).unwrap()),
            ("a small viewer", &|backend| {
                backend
                    .update_stream_config(UpdateStreamConfigRequest {
                        tab_id: "t".into(),
                        session_generation: 1,
                        low_tier_config: Some(low_viewer()),
                        ..Default::default()
                    })
                    .unwrap();
            }),
        ];
        for (name, begin) in views {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            let power = backend.test_desktop.power.clone();
            power.take();
            begin(&mut backend);
            backend.poll(true);
            assert_eq!(power.take(), [PowerCall::KeepOn(2)], "{name}");
        }
    }

    #[test]
    fn each_use_from_remote_wakes_the_display() {
        let overlay = |active_control, private_entry| UpdateOverlayRequest {
            tab_id: "t".into(),
            session_generation: 1,
            active_control,
            private_entry,
            ..Default::default()
        };
        let uses: [(&str, bool, BackendCall); 6] = [
            ("an action", true, &|backend| {
                assert_interrupted(act(backend, at("click", 10.0, 10.0)), "sleeps");
            }),
            ("a read", true, &|backend| {
                assert_interrupted(inspect(backend, "snapshot", "", false), "sleeps");
            }),
            ("Take Control", true, &|backend| {
                backend.update_overlay(overlay(true, false)).unwrap();
            }),
            ("Private Entry", true, &|backend| {
                backend.update_overlay(overlay(false, true)).unwrap();
            }),
            ("the end of the control", false, &|backend| {
                backend.update_overlay(overlay(false, false)).unwrap();
            }),
            ("a poll", false, &|backend| {
                backend.poll(true);
            }),
        ];
        for (name, wakes, perform) in uses {
            let mut backend = MacosBackend::new_isolated_for_test(asleep());
            start(&mut backend, None);
            let power = backend.test_desktop.power.clone();
            power.take();
            backend.display_power.forget_last_report();
            perform(&mut backend);
            let expected = [
                PowerCall::Release(1),
                PowerCall::Activity { last: 0, id: 2 },
            ];
            let expected = if wakes { &expected[..] } else { &[] };
            assert_eq!(power.take(), expected, "{name}");
        }
    }

    fn locked() -> SessionAuthoritySnapshot {
        SessionAuthoritySnapshot {
            screen_locked: true,
            frontmost_bundle_id: "com.apple.loginwindow".into(),
            ..authorized("loginwindow")
        }
    }

    fn asleep() -> SessionAuthoritySnapshot {
        SessionAuthoritySnapshot {
            display_asleep: true,
            ..authorized("Editor")
        }
    }

    /// The message of each interruption event. It is empty at the end of an interruption.
    fn interruptions(events: &[BackendEvent]) -> Vec<&str> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::Interruption(event) => {
                    assert_eq!((event.tab_id.as_str(), event.session_generation), ("t", 1));
                    Some(event.message.as_str())
                }
                _ => None,
            })
            .collect()
    }

    fn assert_interrupted<T: std::fmt::Debug>(result: Result<T, BackendError>, text: &str) {
        let refused = result.unwrap_err();
        assert_eq!(refused.reason, RpcErrorReason::ComputerInterrupted);
        assert!(refused.message.contains(text), "{refused:?}");
    }

    #[test]
    fn a_prompt_and_a_lock_screen_are_ordinary_content() {
        let prompt = SessionAuthoritySnapshot {
            frontmost_bundle_id: "com.apple.SecurityAgent".into(),
            ..authorized("SecurityAgent")
        };
        for (snapshot, app) in [(prompt, "SecurityAgent"), (locked(), "loginwindow")] {
            let mut backend = MacosBackend::new_isolated_for_test(snapshot);
            backend.test_desktop.open_window(EDITOR, app, 1000);
            backend.test_desktop.activate_app(EDITOR, "", app);
            backend.test_desktop.picture = Some(picture_of_display());
            start(&mut backend, Some(viewer()));
            start_recording(&mut backend).unwrap();
            show_picture(&mut backend);
            let events = backend.poll(true);
            assert_eq!(live_displays(&events), ["cg-1"]);
            assert_eq!(events.len(), 2, "a picture for each side: {events:?}");

            act(&mut backend, at("click", 100.0, 100.0)).unwrap();
            act(&mut backend, key("press", "Enter")).unwrap();
            assert_eq!(backend.test_desktop.take_input().len(), 4);
            for query in ["windows", "snapshot", "screenshot", "ocr"] {
                inspect(&mut backend, query, "", false).unwrap();
            }
            let events = backend.poll(true);
            assert_eq!(authority_events(&events), [], "{app}");
            assert_eq!(interruptions(&events), [] as [&str; 0], "{app}");
        }
    }

    #[test]
    fn the_lock_display_can_leave_the_active_list_before_sleep_is_reported() {
        let mut backend = MacosBackend::new_isolated_for_test(locked());
        start(&mut backend, Some(viewer()));
        start_recording(&mut backend).unwrap();
        let active = std::mem::take(&mut backend.test_desktop.displays);
        backend.test_desktop.inactive_online_display = Some("cg-1".into());
        let events = backend.poll(true);
        assert_eq!(authority_events(&events), []);
        assert_eq!(interruptions(&events).len(), 1);
        assert_interrupted(act(&mut backend, at("click", 10.0, 10.0)), "sleeps");
        assert_eq!(backend.test_desktop.take_input(), []);
        assert!(backend.poll(true).is_empty());
        backend.test_desktop.displays = active;
        let events = backend.poll(true);
        assert_eq!(interruptions(&events), [""]);
        assert_eq!(authority_events(&events), []);
        assert!(session(&mut backend).recording.is_some());
        // A physical disconnect is still a pause, even while locked.
        backend.test_desktop.inactive_online_display = None;
        backend.test_desktop.displays.clear();
        assert_eq!(authority_events(&backend.poll(true)).len(), 1);
    }

    #[test]
    fn a_sleeping_display_interrupts_the_session_until_it_wakes() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        configure(&mut backend, "", Some(low_viewer()));
        start_recording(&mut backend).unwrap();
        show_picture(&mut backend);
        act(&mut backend, key("key_down", "Shift")).unwrap();
        act(&mut backend, at("mouse_down", 10.0, 10.0)).unwrap();
        backend.test_desktop.take_input();
        backend.test_desktop.picture = Some(picture_of_display());

        // macOS does not list a display that sleeps.
        let displays = std::mem::take(&mut backend.test_desktop.displays);
        backend.test_authority_override = Some(asleep());
        // A request can come before the next poll.
        assert_interrupted(act(&mut backend, at("click", 10.0, 10.0)), "sleeps");
        let events = backend.poll(true);
        assert!(matches!(events.last(), Some(BackendEvent::Interruption(_))));
        assert_eq!(interruptions(&events).len(), 1, "{events:?}");
        assert_eq!(authority_events(&events), []);
        assert_eq!(
            backend.test_desktop.take_input().len(),
            2,
            "both inputs go up"
        );
        let state = session(&mut backend);
        assert!(state.held.lock().is_empty());
        assert_eq!(state.streams().count(), 0);

        assert!(backend.poll(true).is_empty(), "the message comes once");
        for query in [
            "displays",
            "windows",
            "apps",
            "snapshot",
            "screenshot",
            "ocr",
            "clipboard",
        ] {
            assert_interrupted(inspect(&mut backend, query, "", false), "sleeps");
        }
        let pick = backend.hit_test(HitTestRequest {
            tab_id: "t".into(),
            session_generation: 1,
            req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest::default()),
        });
        assert_interrupted(pick, "sleeps");
        // A viewer can change its configuration, and it gets the stream later.
        configure(&mut backend, "", Some(low_viewer()));
        assert_eq!(session(&mut backend).streams().count(), 0);

        backend.test_desktop.displays = displays;
        backend.test_authority_override = Some(authorized("Editor"));
        let events = backend.poll(true);
        assert_eq!(interruptions(&events), [""]);
        assert_eq!(events.len(), 1, "{events:?}");
        assert_eq!(session(&mut backend).streams().count(), 3);
        show_picture(&mut backend);
        let events = backend.poll(true);
        let is_keyframe = |packet: &Option<crate::proto::leapmux::v1::MediaPacket>| {
            matches!(
                packet.as_ref().and_then(|packet| packet.packet.as_ref()),
                Some(media_packet::Packet::Video(frame)) if frame.keyframe
            )
        };
        assert!(events.iter().all(|event| match event {
            BackendEvent::MediaPacket(event) => is_keyframe(&event.packet),
            BackendEvent::RecordingChunk(chunk) => is_keyframe(&chunk.packet),
            _ => false,
        }));
        assert_eq!(live_displays(&events), ["cg-1"]);
        assert_eq!(recorded_ids(events), ["rec"], "the recording continues");
        act(&mut backend, at("click", 10.0, 10.0)).unwrap();
    }

    #[test]
    fn a_session_starts_with_an_interruption() {
        // macOS gives the area of the display, and the capture starts when the display wakes.
        let mut backend = MacosBackend::new_isolated_for_test(asleep());
        start(&mut backend, Some(viewer()));
        assert_eq!(interruptions(&backend.drain_events()).len(), 1);
        start_recording(&mut backend).unwrap();
        assert!(session(&mut backend).stream.is_none());
        backend.test_authority_override = Some(authorized("Editor"));
        assert_eq!(interruptions(&backend.poll(true)), [""]);
        recording_stream(&mut backend).push_picture(64, 48);
        assert_eq!(recorded_ids(backend.poll(true)), ["rec"]);

        // Without the area, no session can start.
        let mut backend = MacosBackend::new_isolated_for_test(asleep());
        backend.test_desktop.displays.clear();
        let refused = backend.start_session(StartSessionRequest {
            tab_id: "t".into(),
            mode: ComputerSessionMode::Physical as i32,
            session_generation: 1,
            ..Default::default()
        });
        assert_interrupted(refused, "sleeps");
        assert!(backend.sessions.is_empty());
    }

    #[test]
    fn a_lock_screen_without_a_picture_is_captured_again() {
        const BLANK: i32 = 2;
        let waiting = [permissions::LOCK_SCREEN_WITHOUT_PICTURE];
        let due = |backend: &mut MacosBackend| {
            session(backend).capture_retry_at = Some(Instant::now());
        };
        for (is_ended, unlocks) in [(false, false), (false, true), (true, false), (true, true)] {
            let mut backend = MacosBackend::new_isolated_for_test(locked());
            start(&mut backend, Some(viewer()));
            start_recording(&mut backend).unwrap();
            show_picture(&mut backend);
            backend.poll(true);
            for stream in session(&mut backend).streams_mut() {
                if is_ended {
                    stream.report_stop(-3821);
                } else {
                    assert!(!stream.report_status(BLANK));
                }
            }
            backend.test_desktop.refuses_stream = |_| true;
            let events = backend.poll(true);
            assert_eq!(interruptions(&events), waiting);
            assert_eq!(authority_events(&events), []);
            assert_interrupted(act(&mut backend, at("click", 10.0, 10.0)), "lock screen");

            // macOS still refuses, and the next attempt waits.
            due(&mut backend);
            assert!(backend.poll(true).is_empty());
            assert!(session(&mut backend).stream.is_none());
            backend.test_desktop.refuses_stream = |_| false;
            assert!(backend.poll(true).is_empty());
            assert!(session(&mut backend).stream.is_none());

            if unlocks {
                backend.test_authority_override = Some(authorized("Editor"));
                assert_eq!(interruptions(&backend.poll(true)), [""]);
            } else {
                due(&mut backend);
                for _ in 0..2 {
                    assert!(backend.poll(true).is_empty(), "no picture came yet");
                }
                stream(&mut backend).push_picture(64, 48);
                assert!(backend.poll(true).is_empty(), "the recording has none yet");
                recording_stream(&mut backend).push_picture(64, 48);
                assert_eq!(interruptions(&backend.poll(true)), [""]);
            }
            assert!(session(&mut backend).capture_retry_at.is_none());
            show_picture(&mut backend);
            let events = backend.poll(true);
            assert_ne!(live_displays(&events), Vec::<&str>::new());
            assert_ne!(recorded_ids(events), Vec::<String>::new());
        }
    }

    #[test]
    fn a_refused_capture_waits_only_for_the_end_of_a_lock() {
        let mut backend = MacosBackend::new_isolated_for_test(locked());
        backend.test_desktop.refuses_stream = |_| true;
        start(&mut backend, Some(viewer()));
        let waiting = [permissions::LOCK_SCREEN_WITHOUT_PICTURE];
        assert_eq!(interruptions(&backend.drain_events()), waiting);
        // A session without a viewer needs no capture, and a read needs one.
        assert_interrupted(
            inspect(&mut backend, "screenshot", "", false),
            "lock screen",
        );

        // The screen is unlocked now, so nothing explains the refusal.
        backend.test_authority_override = Some(authorized("Editor"));
        let events = backend.poll(true);
        assert_eq!(
            authority_events(&events),
            [(ComputerBlockedReason::SessionAuthorityLost, false)]
        );

        for (request, has_viewer) in [("display", true), ("recording", false)] {
            let mut backend = MacosBackend::new_isolated_for_test(locked());
            start(&mut backend, has_viewer.then(viewer));
            backend.test_desktop.refuses_stream = |_| true;
            if request == "display" {
                configure(&mut backend, "cg-2", None);
            } else {
                assert_interrupted(inspect(&mut backend, "ocr", "", false), "lock screen");
                start_recording(&mut backend).unwrap();
            }
            assert_eq!(interruptions(&backend.drain_events()), waiting, "{request}");
            backend.test_desktop.refuses_stream = |_| false;
            backend.test_authority_override = Some(authorized("Editor"));
            assert_eq!(interruptions(&backend.poll(true)), [""]);
            assert_eq!(session(&mut backend).streams().count(), 1);
        }
    }

    /// A monitor whose event tap macOS turned off when `is_off` is set.
    fn monitor(is_off: bool) -> NativeInputMonitor {
        NativeInputMonitor::synthetic(StopSignal::new(), is_off)
    }

    #[test]
    fn a_lost_accessibility_permission_interrupts_the_session_until_its_return() {
        let without_permission = || SessionAuthoritySnapshot {
            accessibility_granted: false,
            ..authorized("Editor")
        };
        // The end of a monitor waits for its thread.
        crate::test_limit::run_with_limit(move || {
            for is_watched_again in [true, false] {
                let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
                start(&mut backend, Some(viewer()));
                // macOS turns the event tap off, and drops the input.
                session(&mut backend).input_monitor = Some(monitor(true));
                act(&mut backend, at("mouse_down", 10.0, 10.0)).unwrap();
                backend.test_desktop.input.lock().unwrap().refuses = |_| true;
                backend.test_authority_override = Some(without_permission());
                for query in ["windows", "snapshot"] {
                    assert_interrupted(
                        inspect(&mut backend, query, "", false),
                        "lost the permission",
                    );
                }
                let events = backend.poll(true);
                assert!(interruptions(&events)[0].contains("lost the permission"));
                assert_eq!(events.len(), 1, "{events:?}");
                assert!(session(&mut backend).input_monitor.is_none());
                let released = backend.release_held_inputs("t", 1).unwrap();
                assert!(!released.held_inputs_released);
                assert!(backend.poll(true).is_empty());

                backend.test_desktop.event_tap = if is_watched_again {
                    |_| Ok(Some(monitor(false)))
                } else {
                    |_| Err(BackendError::unavailable("no event tap"))
                };
                backend.test_desktop.input.lock().unwrap().refuses = |_| false;
                backend.test_authority_override = Some(authorized("Editor"));
                let events = backend.poll(true);
                assert_eq!(interruptions(&events), [""]);
                assert!(session(&mut backend).held.lock().is_empty());
                if is_watched_again {
                    assert_eq!(events.len(), 1, "{events:?}");
                    assert!(session(&mut backend).input_monitor.is_some());
                    act(&mut backend, at("click", 10.0, 10.0)).unwrap();
                } else {
                    // Nobody could stop the control at this Mac.
                    assert_eq!(
                        authority_events(&events),
                        [(ComputerBlockedReason::SessionAuthorityLost, false)]
                    );
                }
            }
        });
    }

    #[test]
    fn the_stop_shortcut_pauses_also_during_an_interruption() {
        crate::test_limit::run_with_limit(|| {
            for begins_first in [false, true] {
                let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
                start(&mut backend, Some(viewer()));
                backend.test_authority_override = Some(asleep());
                if begins_first {
                    assert_eq!(interruptions(&backend.poll(true)).len(), 1);
                }
                backend.stop.press();
                let events = backend.poll(true);
                // The user can hand control back at once.
                let handback = (ComputerBlockedReason::Unspecified, true);
                assert_eq!(
                    authority_events(&events),
                    [(ComputerBlockedReason::LocalKillSwitch, false), handback]
                );
                assert_eq!(events.len(), 2, "{events:?}");
                let refused = act(&mut backend, at("click", 10.0, 10.0)).unwrap_err();
                assert_eq!(refused.reason, RpcErrorReason::ComputerHostPaused);
                // The session does not continue by itself after the display wakes.
                backend.test_authority_override = Some(authorized("Editor"));
                assert_eq!(interruptions(&backend.poll(true)), [] as [&str; 0]);
            }
        });
    }

    #[test]
    fn the_stop_shortcut_and_its_loss_pause_the_session_and_release_its_inputs() {
        use ComputerBlockedReason::{LocalKillSwitch, SessionAuthorityLost};
        // The end of a monitor waits for its thread.
        crate::test_limit::run_with_limit(|| {
            for (is_pressed, reason, text) in [
                (true, LocalKillSwitch, "stop shortcut"),
                // macOS keeps the event tap off.
                (false, SessionAuthorityLost, "no longer watch"),
            ] {
                let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
                start(&mut backend, Some(viewer()));
                session(&mut backend).input_monitor = Some(monitor(false));
                act(&mut backend, at("mouse_down", 10.0, 10.0)).unwrap();
                show_picture(&mut backend);
                assert_eq!(authority_events(&backend.poll(true)), [], "no signal");

                if is_pressed {
                    backend.stop.press();
                } else {
                    session(&mut backend).input_monitor = Some(monitor(true));
                }
                stream(&mut backend).push_picture(64, 48);
                let events = backend.poll(true);
                let authority = authority_events(&events);
                assert_eq!(authority[0], (reason, false), "{text}");
                assert_eq!(events.len(), authority.len(), "no picture leaves");
                let state = session(&mut backend);
                let refused = state.core.check(1).unwrap_err();
                assert!(refused.message.contains(text), "{refused:?}");
                assert!(state.held.lock().is_empty());
                assert!(state.stream.is_none() && state.input_monitor.is_none());
                act(&mut backend, at("click", 10.0, 10.0)).unwrap_err();
            }
        });
    }

    /// Each call to an application can hang, so the release does not wait for the backend thread.
    #[test]
    fn the_stop_shortcut_releases_the_held_inputs_without_a_poll() {
        crate::test_limit::run_with_limit(|| {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            act(&mut backend, at("mouse_down", 10.0, 20.0)).unwrap();
            act(&mut backend, key("key_down", "Shift")).unwrap();
            backend.test_desktop.take_input();
            backend.stop.press();
            let held = session(&mut backend).held.clone();
            while !held.lock().is_empty() {
                std::thread::yield_now();
            }
            let sent = backend.test_desktop.take_input();
            let [InputEvent::Key { is_down: false, .. }, InputEvent::Mouse { phase, point, .. }] =
                sent[..]
            else {
                panic!("{sent:?}");
            };
            assert_eq!(phase, Some(PointerPhase::Up));
            assert_eq!(point, (10.0, 20.0), "the held item stays where it is");
        });
    }

    #[test]
    fn a_key_goes_up_at_the_code_where_it_went_down() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        // "a" went down on a French layout, and the layout changed.
        session(&mut backend).held.lock().key_down("a", 0x0C);
        act(&mut backend, key("key_up", "a")).unwrap();
        assert!(session(&mut backend).held.lock().is_empty());

        backend.test_desktop.take_input();

        // Each later press uses the present layout, also after a release of every input.
        let codes = |backend: &mut MacosBackend, kinds: &[&str]| -> Vec<u16> {
            for kind in kinds {
                act(backend, key(kind, "a")).unwrap();
            }
            let sent = backend.test_desktop.take_input();
            sent.iter()
                .map(|event| match event {
                    InputEvent::Key { keycode, .. } => *keycode,
                    other => panic!("{other:?}"),
                })
                .collect()
        };
        assert_eq!(codes(&mut backend, &["key_down", "key_up"]), [0, 0]);
        session(&mut backend).held.lock().key_down("a", 0x0C);
        backend.release_held_inputs("t", 1).unwrap();
        assert_eq!(codes(&mut backend, &["key_up"]), [0x0C, 0]);
    }

    #[test]
    fn an_input_of_an_ended_session_stays_held_until_macos_releases_it() {
        let released = |backend: &mut MacosBackend, tab_id, generation| {
            let reply = backend.release_held_inputs(tab_id, generation).unwrap();
            let session = backend.sessions.get(tab_id);
            assert!(
                session.is_none_or(|session| session.held.lock().is_empty()),
                "no session holds it"
            );
            reply.held_inputs_released
        };
        for is_replaced in [false, true] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, None);
            act(&mut backend, at("mouse_down", 100.0, 50.0)).unwrap();
            backend.test_desktop.input.lock().unwrap().refuses = |_| true;
            if is_replaced {
                backend
                    .start_session(StartSessionRequest {
                        tab_id: "t".into(),
                        mode: ComputerSessionMode::Physical as i32,
                        session_generation: 2,
                        ..Default::default()
                    })
                    .unwrap();
                assert!(!released(&mut backend, "t", 2));
            } else {
                backend
                    .stop_session(StopSessionRequest {
                        tab_id: "t".into(),
                        session_generation: 1,
                    })
                    .unwrap();
                assert!(backend.sessions.is_empty());
            }
            assert!(!released(&mut backend, "unknown", 0));

            // Nobody can release an input while another user has the console, so the backend waits.
            backend.test_desktop.input.lock().unwrap().refuses = |_| false;
            backend.test_desktop.take_input();
            backend.test_authority_override = Some(SessionAuthoritySnapshot {
                on_console: false,
                ..authorized("Editor")
            });
            backend.poll(true);
            assert_eq!(backend.test_desktop.take_input(), []);
            backend.test_authority_override = Some(authorized("Editor"));
            backend.poll(true);
            assert_eq!(
                backend.test_desktop.take_input(),
                [InputEvent::Mouse {
                    button: Button::Left,
                    phase: Some(PointerPhase::Up),
                    point: (100.0, 50.0),
                    flags: 0,
                    clicks: 1,
                }]
            );
            assert!(released(&mut backend, "unknown", 0));
        }
    }

    #[test]
    fn a_menu_item_is_selected_only_in_the_application_that_was_checked() {
        let mut backend = MacosBackend::new_isolated_for_test(SessionAuthoritySnapshot {
            frontmost_pid: 7,
            ..authorized("Finder")
        });
        start(&mut backend, None);
        let menu = || samples::menu(&["Edit", "Copy"]);
        act(&mut backend, menu()).unwrap();
        // The window list is newer than the name of the active application.
        backend.test_desktop.open_window(EDITOR, "Editor", 0);
        backend.test_desktop.windows[0].info.focused = true;
        act(&mut backend, menu()).unwrap();
        assert_eq!(
            *backend.test_desktop.menu_selections.lock().unwrap(),
            [7, EDITOR].map(|pid| (pid, vec!["Edit".to_string(), "Copy".to_string()]))
        );
    }

    #[test]
    fn a_missing_menu_entry_is_an_error_with_the_entries_of_its_menu() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Finder"));
        start(&mut backend, None);
        *backend.test_desktop.menu_miss.lock().unwrap() = Some(MenuMiss::NoEntry {
            level: 1,
            entries: vec!["Undo".into(), "Copy".into()],
        });
        let error = act(&mut backend, samples::menu(&["Edit", "Paste All"])).unwrap_err();
        assert_eq!(
            error.message,
            r#"the menu "Edit" has no entry "Paste All". It has: "Undo", "Copy""#
        );
    }

    fn sound_times(events: &[BackendEvent]) -> Vec<i64> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                    media_packet::Packet::Audio(sound) => Some(sound.pts_us),
                    _ => None,
                },
                _ => None,
            })
            .collect()
    }

    #[test]
    fn a_viewer_hears_no_sound_from_before_the_mute() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        let with_audio = |enable_audio| MediaStreamConfig {
            enable_audio,
            ..viewer()
        };
        let sound = |frames| bridge::LmxTestSound {
            channels: 2,
            frames,
            is_float: true,
            is_planar: true,
        };
        start(&mut backend, Some(with_audio(true)));
        // Five packets of 20 ms, and a part of the next one.
        stream(&mut backend).push_audio(sound(5_300), 5_000_000);
        for enable_audio in [false, true] {
            watch(&mut backend, with_audio(enable_audio)).unwrap();
        }
        assert_eq!(sound_times(&backend.poll(true)), Vec::<i64>::new());
        stream(&mut backend).push_audio(sound(960), 9_000_000);
        assert_eq!(sound_times(&backend.poll(true)), [9_000_000]);
    }

    const STEREO: bridge::LmxTestSound = bridge::LmxTestSound {
        channels: 2,
        frames: 960,
        is_float: true,
        is_planar: true,
    };

    #[test]
    fn a_viewer_hears_the_desktop_while_macos_gives_no_picture() {
        const BLANK: i32 = 2;
        let hearing = || MediaStreamConfig {
            enable_audio: true,
            ..viewer()
        };
        for snapshot in [asleep(), locked()] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, Some(hearing()));
            start_recording(&mut backend).unwrap();
            show_picture(&mut backend);
            backend.poll(true);

            if snapshot.screen_locked {
                stream(&mut backend).report_status(BLANK);
            }
            backend.test_authority_override = Some(snapshot);
            backend.test_desktop.refuses_stream = |_| true;
            assert_eq!(interruptions(&backend.poll(true)).len(), 1);
            // No picture of the old stream leaves, also not after the interruption.
            for time in [1_000_000, 2_000_000] {
                let old = session(&mut backend).sound_stream.as_mut().unwrap();
                old.push_picture(64, 48);
                old.push_audio(STEREO, time);
                // A queue of pictures that nobody reads would grow for the complete interruption.
                assert!(old.pop_live_video(&CapturePermit::for_test()).is_none());
                let events = backend.poll(true);
                assert_eq!(sound_times(&events), [time]);
                assert_eq!(events.len(), 1, "{events:?}");
            }

            backend.test_desktop.refuses_stream = |_| false;
            backend.test_authority_override = Some(authorized("Editor"));
            let events = backend.poll(true);
            assert_eq!(interruptions(&events), [""]);
            assert_eq!(events.len(), 1, "{events:?}");
            assert!(session(&mut backend).sound_stream.is_none());
            stream(&mut backend).push_audio(STEREO, 3_000_000);
            assert_eq!(sound_times(&backend.poll(true)), [3_000_000]);
            show_picture(&mut backend);
            assert_eq!(recorded_ids(backend.poll(true)), ["rec"]);
        }
    }

    #[test]
    fn the_sound_of_an_interruption_ends_with_its_reason() {
        let hearing = |enable_audio| MediaStreamConfig {
            enable_audio,
            ..viewer()
        };
        for end in ["mute", "private", "pause", "menu bar"] {
            let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
            start(&mut backend, Some(hearing(true)));
            backend.test_authority_override = Some(asleep());
            backend.poll(true);
            let old = session(&mut backend).sound_stream.as_mut().unwrap();
            old.push_audio(STEREO, 1_000_000);
            let mut is_paused = false;
            match end {
                "mute" => watch(&mut backend, hearing(false)).unwrap(),
                "private" => enter_private_entry(&mut backend),
                "pause" => {
                    let reason = ComputerBlockedReason::LocalKillSwitch;
                    backend.pause_session("t", reason, "paused");
                    is_paused = true;
                }
                _ => {
                    old.report_stop(-3817);
                    is_paused = true;
                }
            }
            let events = backend.poll(true);
            assert_eq!(sound_times(&events), Vec::<i64>::new(), "{end}");
            let pause = (ComputerBlockedReason::LocalKillSwitch, false);
            let is_reported = authority_events(&events).contains(&pause);
            assert_eq!(is_reported, is_paused, "{end}: {events:?}");
            assert!(session(&mut backend).sound_stream.is_none(), "{end}");
        }
    }

    fn enter_private_entry(backend: &mut MacosBackend) {
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "t".into(),
                session_generation: 1,
                private_entry: true,
                ..Default::default()
            })
            .unwrap();
    }

    #[test]
    fn private_entry_refuses_each_read_and_each_recording_and_keeps_the_low_tier_closed() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend.test_desktop.picture = Some(picture_of_display());
        enter_private_entry(&mut backend);
        // The viewer in Private Entry sends its configuration again.
        configure(&mut backend, "", Some(low_viewer()));
        assert_eq!(stream(&mut backend).display_id(), "cg-1");
        let low = session(&mut backend).low_stream.as_ref();
        assert!(low.is_none_or(|low| low.stream.is_none()));

        let is_private = |error: BackendError| {
            assert_eq!(error.reason, RpcErrorReason::ComputerHostPaused);
            assert!(error.message.contains("Private Entry"), "{error:?}");
        };
        for query in [
            "displays",
            "windows",
            "apps",
            "snapshot",
            "element",
            "screenshot",
            "ocr",
            "clipboard",
        ] {
            is_private(inspect(&mut backend, query, "", false).unwrap_err());
        }
        let pick = backend.hit_test(HitTestRequest {
            tab_id: "t".into(),
            session_generation: 1,
            req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest::default()),
        });
        is_private(pick.unwrap_err());
        is_private(start_recording(&mut backend).unwrap_err());
        assert!(session(&mut backend).recording.is_none());
    }

    #[test]
    fn private_entry_ends_the_picture_of_each_other_viewer_at_once() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        configure(&mut backend, "", Some(low_viewer()));
        assert!(session(&mut backend).low_stream.is_some());
        enter_private_entry(&mut backend);
        let session = session(&mut backend);
        assert!(session.low_stream.is_none() && session.stream.is_none());
    }

    #[test]
    fn a_display_that_cannot_be_captured_pauses_the_session() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, Some(viewer()));
        backend.test_desktop.refuses_stream = |config| config.display_id == "cg-2";
        let refused = backend.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "t".into(),
            session_generation: 1,
            display_id: "cg-2".into(),
            stream_config: Some(viewer()),
            ..Default::default()
        });
        assert_eq!(
            refused.unwrap_err().reason,
            RpcErrorReason::ComputerAwaitingHandback
        );
        assert_eq!(
            authority_events(&backend.drain_events()),
            [(ComputerBlockedReason::SessionAuthorityLost, false)]
        );
        let session = session(&mut backend);
        assert!(!session.core.is_active() && session.stream.is_none());
    }

    #[test]
    fn a_recording_that_does_not_start_leaves_no_recording() {
        let mut backend = MacosBackend::new_isolated_for_test(authorized("Editor"));
        start(&mut backend, None);
        backend.test_desktop.refuses_stream = |_| true;
        start_recording(&mut backend).unwrap_err();
        assert!(session(&mut backend).recording.is_none());

        backend.test_desktop.refuses_stream = |_| false;
        start_recording(&mut backend).unwrap();
    }
}
