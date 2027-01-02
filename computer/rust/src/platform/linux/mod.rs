//! Native Linux `PlatformBackend` supporting:
//! - `VIRTUAL` mode: per-tab isolated headless `sway` (`WLR_BACKENDS=headless` + `Xwayland` +
//!   private D-Bus/AT-SPI2), or `Xvfb` (`X11SessionState`) when `sway` does not start.
//! - `PHYSICAL` mode requires local X11. The combined Wayland portal cannot attest
//!   that protected windows stay hidden and the local indicator remains visible.
//!   Keep the portal adapter isolated from physical session admission.
//! - Real runtime `dlopen` `OpenH264` C ABI encoder/decoder (separate live and recording encoders)
//!   plus pure-Rust JPEG/PNG/fMP4 parsing for live/recording encoding, `transcode_frame`, and
//!   `decode_recording_frames`.
//! - `AT-SPI2` (`zbus`), a local control indicator on X11, the stop shortcut from
//!   `evdev`, and a teardown when a poll finds an inactive `login1` session, a missing indicator, or
//!   no readable keyboard. A lock screen and a password prompt are ordinary content of the desktop.

mod accessibility;
#[cfg(target_os = "linux")]
mod action_desktop;
#[cfg(target_os = "linux")]
mod audio;
#[cfg(test)]
#[cfg(target_os = "linux")]
mod browser_tests;
mod clipboard;
#[cfg(target_os = "linux")]
mod dbus;
#[cfg(test)]
#[cfg(target_os = "linux")]
mod desktop_tests;
mod desktop_window;
#[cfg(target_os = "linux")]
mod display_power;
mod encode;
#[cfg(target_os = "linux")]
mod error_output;
mod hud;
#[cfg(any(target_os = "linux", test))]
mod input_method;
mod isolated;
mod keys;
#[cfg(target_os = "linux")]
mod launch;
#[cfg(target_os = "linux")]
#[cfg_attr(
    not(test),
    expect(
        dead_code,
        reason = "a physical Wayland session is unavailable, so no production code opens the portal"
    )
)]
mod pipewire_video;
#[cfg(target_os = "linux")]
mod program_scope;
#[cfg(test)]
#[cfg(target_os = "linux")]
mod program_tests;
mod programs;
#[cfg(target_os = "linux")]
mod runtime_dir;
mod session;
#[cfg(target_os = "linux")]
mod sway_client;
#[cfg(target_os = "linux")]
mod sway_ipc;
#[cfg(any(target_os = "linux", test))]
mod sway_keyboard;
#[cfg(test)]
#[cfg(target_os = "linux")]
mod test_bus;
#[cfg(test)]
#[cfg(target_os = "linux")]
mod test_requirements;
#[cfg(target_os = "linux")]
mod time_limit;
mod tool;
#[cfg(test)]
#[cfg(target_os = "linux")]
mod typing_tests;
#[cfg_attr(
    target_os = "linux",
    expect(
        dead_code,
        reason = "a physical Wayland session is unavailable, so no production code opens the portal"
    )
)]
#[cfg_attr(
    not(target_os = "linux"),
    expect(clippy::unused_self, reason = "only Linux opens the portal")
)]
mod wayland_live;
#[cfg(target_os = "linux")]
mod x11_extensions;
#[cfg(any(target_os = "linux", test))]
mod x11_keyboard;
mod x11_live;
#[cfg(any(target_os = "linux", test))]
mod x11_windows;
#[cfg(target_os = "linux")]
mod xcb;

use std::collections::BTreeMap;
use std::path::PathBuf;
use std::time::{Duration, Instant};

use super::action::{self, Action, AppVerb, Button, KeyPhase, Modifier, Operation, WindowChange};
use super::clipboard::ClipboardText;
use super::known_elements::KnownElements;
use super::media::{encode_rgba_to_jpeg, encode_rgba_to_png, encode_still};
use super::menu::menu_result;
use super::pictures::{
    fitted, highest_frame_rate, jpeg_frame, resized, stream_bitrate_kbps, LOW_TIER_KBPS,
};
use super::recording::{KeyframeSchedule, RecordingPace, RECORDING_FPS};
use super::request::Transcode;
use super::text::typed_characters;
use super::tracked_input::{InputPort, TrackedInput};
use crate::backend::{
    BackendError, BackendEvent, Execution, Inspection, Job, PanicHotkey, PlatformBackend,
    RecognitionRequest, STOP_SHORTCUT_PRESSED,
};
use crate::diff::{action_diff, compute_action_diff, RgbaFrame, EFFECT_LIMIT, NO_EFFECT_TIME};
use crate::held_inputs::{HeldInput, HeldInputs, SharedInput};
use crate::inspect::{self, ElementSearch, FoundElements};
use crate::proto::leapmux::computer_ipc::v1::{
    DecodeRecordingFramesRequest, DecodeRecordingFramesResponse, ExecuteActionRequest,
    ExecuteActionResponse, HitTestRequest, HitTestResponse, InspectRequest, MediaFeedbackPush,
    ReleaseHeldInputsResponse, StartRecordingEncoderRequest, StartSessionRequest,
    StartSessionResponse, StopRecordingEncoderRequest, StopSessionRequest, TranscodeFrameRequest,
    TranscodeFrameResponse, UpdateOverlayRequest, UpdateStreamConfigRequest,
};
use crate::proto::leapmux::v1::{
    inspect_computer_request::Query, inspect_computer_response::Result as InspectResult,
    media_packet, ComputerActionEffect, ComputerActionEffectStatus, ComputerApp, ComputerAppList,
    ComputerAvailability, ComputerBlockedReason, ComputerDisplay, ComputerDisplayList,
    ComputerPick, ComputerRect, ComputerScreenshot, ComputerSessionMode, ComputerSnapshot,
    ComputerWindow, ComputerWindowList, MediaCodec, MediaStreamConfig, MediaVideoFrame,
    StillImageFormat,
};
use crate::recognition::recognize;
use crate::runner::Meanwhile;
use crate::session::{
    CapturePermit, InputPermit, InterruptionChange, RecordedPicture, SessionCore, TierNeed,
};
use crate::shots::{Element, RefSource, ShotRing};
use crate::stop::{ReleaseAtStop, StopPermit, StopSignal};

use self::accessibility::{AccessibilityBus, AccessibleNode};
use self::desktop_window::{applications, topmost_at, DesktopWindow};
use self::hud::LinuxHudOverlay;
use self::isolated::{CompositorFailure, IsolatedDesktopInstance, VirtualCompositorKind};
use self::keys::KeyCode;
use self::programs::{missing_programs, Desktop};
#[cfg(test)]
use self::session::ScreenOwner;
use self::session::{evaluate_linux_authority, LinuxAuthoritySnapshot, LinuxAuthorityState};
use self::wayland_live::WaylandPortalState;
use self::x11_live::X11SessionState;

const NO_STOP_SHORTCUT: &str = "LeapMux cannot read a keyboard of this computer, so the stop shortcut would not work. Connect a keyboard, and add the user of the Worker to the group \"input\"";

const INDICATOR_MISSING: &str =
    "LeapMux could not show the control indicator on this desktop, so it paused the session";

const PHYSICAL_WAYLAND_UNAVAILABLE: &str = "Physical Wayland sessions are unavailable. LeapMux cannot verify that protected windows stay hidden and the local control indicator remains visible.";

const UNCONFIRMED_ORDER: &str = "The text arrived, but an input method handled it, and LeapMux could not confirm the order of the characters. Check the text";

/// The codecs of the live stream, in the order of preference.
const LIVE_CODECS: &[MediaCodec] = &[MediaCodec::H264, MediaCodec::Jpeg];

/// Time limit of one text. The Worker waits 15 s for an action, and then another person can
/// have the control, so the companion must not type any more.
const TYPING_LIMIT: Duration = Duration::from_secs(10);

/// How long an application can need after `NO_EFFECT_TIME` to tell that it read its input. A busy one
/// can still show the effect of the action later.
const ANSWER_LIMIT: Duration = Duration::from_millis(50);

/// The size of a virtual desktop.
const VIRTUAL_DESKTOP_SIZE: (i32, i32) = (1280, 800);

#[derive(Clone, Debug, PartialEq, Eq)]
enum PhysicalDesktop {
    Wayland,
    LocalX11,
    /// Holds the reason for the user.
    Unavailable(String),
}

impl PhysicalDesktop {
    /// Finds the kind of the desktop from the environment, and connects to its X11 display.
    ///
    /// A Worker that a service or an SSH session starts can have only `DISPLAY`. The display
    /// itself then shows whether it belongs to a Wayland desktop.
    fn open() -> (Self, Option<X11SessionState>) {
        let display = std::env::var("DISPLAY").ok();
        let desktop = Self::from_environment(
            std::env::var("XDG_SESSION_TYPE").ok().as_deref(),
            std::env::var_os("WAYLAND_DISPLAY").is_some_and(|value| !value.is_empty()),
            display.as_deref(),
        );
        #[cfg(target_os = "linux")]
        if let (Self::LocalX11, Some(display)) = (&desktop, display) {
            return Self::with_display(
                X11SessionState::open(&display, None),
                X11SessionState::is_xwayland,
            );
        }
        (desktop, None)
    }

    /// Completes the result of the environment with the X11 display that it gives.
    #[cfg(any(target_os = "linux", test))]
    fn with_display<D>(
        display: Result<D, String>,
        is_xwayland: impl FnOnce(&D) -> bool,
    ) -> (Self, Option<D>) {
        match display {
            Ok(display) if is_xwayland(&display) => (Self::Wayland, None),
            Ok(display) => (Self::LocalX11, Some(display)),
            Err(reason) => (Self::Unavailable(reason), None),
        }
    }

    fn from_environment(
        session_type: Option<&str>,
        wayland_display: bool,
        x11_display: Option<&str>,
    ) -> Self {
        if wayland_display
            || session_type.is_some_and(|value| value.eq_ignore_ascii_case("wayland"))
        {
            return Self::Wayland;
        }
        if x11_display
            .is_some_and(|display| display.starts_with(':') || display.starts_with("unix:"))
        {
            return Self::LocalX11;
        }
        Self::Unavailable("Physical Linux control requires a local X11 display".into())
    }

    fn apply_availability(&self, reads_keyboard: bool, availability: &mut ComputerAvailability) {
        availability.screen_recording_granted = matches!(self, Self::LocalX11);
        availability.accessibility_granted = matches!(self, Self::LocalX11);
        availability.linux_input_setup =
            (matches!(self, Self::LocalX11) && !reads_keyboard).then(Default::default);
        availability.physical_unavailable_reason = match self {
            Self::Wayland => PHYSICAL_WAYLAND_UNAVAILABLE.into(),
            Self::LocalX11 if reads_keyboard => String::new(),
            Self::LocalX11 => NO_STOP_SHORTCUT.into(),
            Self::Unavailable(reason) => reason.clone(),
        };
    }
}

fn select_linux_display<'a>(
    session: &'a LinuxSession,
    requested_id: &str,
) -> Result<&'a ComputerDisplay, BackendError> {
    let display_id = if requested_id.is_empty() {
        &session.active_display_id
    } else {
        requested_id
    };
    session
        .displays
        .iter()
        .find(|display| display.display_id == display_id)
        .ok_or_else(|| BackendError::not_found("The selected Linux display is unavailable"))
}

/// The consumers of pictures that have not received the present picture.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
struct WaitingConsumers {
    live: bool,
    low: bool,
    recording: bool,
    /// The comparison after an action. A poll can take the change from the desktop first.
    effect: bool,
}

impl WaitingConsumers {
    const ALL: Self = Self {
        live: true,
        low: true,
        recording: true,
        effect: true,
    };
}

/// A running recording. It has an encoder of its own.
struct Recording {
    id: String,
    keyframes: KeyframeSchedule,
    pace: RecordingPace,
    /// The number of the last picture.
    last_seq: u64,
    /// The size of its first picture. Each later one gets the same size, because one video file holds
    /// one size.
    size: Option<(u32, u32)>,
    encoder: encode::LinuxVideoEncoder,
}

impl Recording {
    const KBPS: u32 = 4_000;

    fn encoder(codecs: &encode::H264Codecs) -> encode::LinuxVideoEncoder {
        codecs.encoder(RECORDING_FPS, Self::KBPS)
    }
}

struct LinuxSession {
    core: SessionCore,
    mode: ComputerSessionMode,
    active_display_id: String,
    displays: Vec<ComputerDisplay>,
    recording: Option<Recording>,
    audio_enabled: bool,
    #[cfg(target_os = "linux")]
    desktop_audio: Option<audio::DesktopAudio>,
    #[cfg(target_os = "linux")]
    tried_desktop_audio: bool,
    target_bitrate_kbps: u32,
    live_config: MediaStreamConfig,
    low_stream: Option<LinuxLiveTier>,
    separate_cursor: bool,
    /// Keeps a change for each consumer that cannot take a picture now.
    waiting: WaitingConsumers,
    held: SharedInput<KeyCode>,
    /// Releases `held` at once after the stop shortcut. `None` for a virtual desktop.
    _release_at_stop: Option<ReleaseAtStop>,
    /// The indicator of a physical desktop. A virtual one has none.
    hud: Option<LinuxHudOverlay>,
    // Before `isolated`, because its connection must close before the X server ends.
    x11: Option<X11SessionState>,
    isolated: Option<IsolatedDesktopInstance>,
    opened_windows: accessibility::OpenedWindows,
    /// The elements behind the refs.
    elements: KnownElements<AccessibleNode>,
    live_h264: Option<encode::LinuxVideoEncoder>,
}

impl LinuxSession {
    /// Reports whether somebody watches the display of the user. A virtual desktop has none.
    fn needs_display(&self) -> bool {
        self.mode == ComputerSessionMode::Physical
            && self.core.is_active()
            && (self.core.viewer_has_size()
                || self.low_stream.is_some()
                || self.recording.is_some())
    }

    /// Reads the windows of the desktop, the visible ones in front-to-back order.
    fn windows(&self) -> Result<Vec<DesktopWindow>, BackendError> {
        let (windows, message) = if let Some(x11) = &self.x11 {
            (
                x11.windows(&self.active_display_id),
                "The X11 window list is unavailable. Capture paused for local handoff",
            )
        } else if let Some(isolated) = &self.isolated {
            (
                isolated.windows(&self.active_display_id),
                "The window list of the isolated desktop is unavailable. Capture paused",
            )
        } else {
            return Err(BackendError::unavailable("the session has no desktop"));
        };
        windows.ok_or_else(|| BackendError::host_paused(message))
    }

    /// Reports why the virtual desktop cannot continue. A handback then starts a new one.
    fn ended_desktop(&mut self) -> Option<&'static str> {
        // Only a request to the X server finds that it ended, so this question comes first.
        let has_new_layout = self
            .x11
            .as_ref()
            .is_some_and(X11SessionState::has_new_layout)
            || self
                .isolated
                .as_ref()
                .is_some_and(IsolatedDesktopInstance::has_new_layout);
        let has_exited = self.x11.as_ref().is_some_and(X11SessionState::is_lost)
            || self
                .isolated
                .as_mut()
                .is_some_and(IsolatedDesktopInstance::has_exited);
        if has_exited {
            return Some("The isolated desktop ended");
        }
        has_new_layout.then_some("The displays of the isolated desktop changed")
    }

    /// Evaluates a virtual desktop, which belongs to no login session.
    fn virtual_authority(&mut self, live_os: bool) -> LinuxAuthorityState {
        let ended = self.ended_desktop();
        match (self.core.is_active(), ended) {
            (true, Some(message)) => LinuxAuthorityState::Blocked {
                reason: ComputerBlockedReason::SessionAuthorityLost,
                message: message.into(),
            },
            (true, None) | (false, Some(_)) => LinuxAuthorityState::Authorized,
            (false, None) if !live_os => LinuxAuthorityState::Authorized,
            // A desktop that did not answer paused the session. It can continue when the desktop
            // answers again.
            (false, None) => match self.windows() {
                Ok(_) => LinuxAuthorityState::Authorized,
                Err(error) => LinuxAuthorityState::Blocked {
                    reason: ComputerBlockedReason::SessionAuthorityLost,
                    message: error.message,
                },
            },
        }
    }

    /// Releases every input that the session holds.
    fn release_inputs(&mut self, portal: &mut WaylandPortalState) {
        let held = self.held.clone();
        held.lock().release_all(self.release(portal));
    }

    /// As `release_inputs`, for the inputs whose release failed before.
    fn release_overdue_inputs(&mut self, portal: &mut WaylandPortalState) {
        let held = self.held.clone();
        held.lock().release_overdue(self.release(portal));
    }

    /// Returns the function that releases one input on the desktop of the session.
    fn release<'a>(
        &'a mut self,
        portal: &'a mut WaylandPortalState,
    ) -> impl FnMut(HeldInput<'_, KeyCode>) -> bool + 'a {
        let uses_portal = self.mode == ComputerSessionMode::Physical && portal.has_active_session();
        move |input| {
            let is_released = match (input, &self.x11, &mut self.isolated) {
                (HeldInput::Key(name, _), ..) if uses_portal => portal.release_key(name),
                (HeldInput::Button(button, _), ..) if uses_portal => portal.release_button(button),
                (_, Some(x11), _) => x11.release(input),
                (HeldInput::Button(button, _), None, Some(isolated)) => {
                    isolated.release_button(button)
                }
                (HeldInput::Key(_, key), None, Some(isolated)) => isolated.release_key(key.symbol),
                (_, None, None) => true,
            };
            #[cfg(test)]
            if is_released {
                tests::log_release(input);
            }
            is_released
        }
    }

    /// Reads the pixels of `display`. Only `capture` calls it.
    fn capture_display(
        &mut self,
        permit: &CapturePermit,
        portal: &WaylandPortalState,
        display: &ComputerDisplay,
    ) -> Option<(Vec<u8>, u32, u32)> {
        let has_display_size = |(_, width, height): &(Vec<u8>, u32, u32)| {
            (*width as i32, *height as i32) == (display.physical_width, display.physical_height)
        };
        if self.mode == ComputerSessionMode::Physical && portal.has_active_session() {
            let frame = portal.take_latest_video_frame(permit)?;
            return Some((frame.rgba, frame.width, frame.height)).filter(has_display_size);
        }
        if let Some(x11) = &mut self.x11 {
            return x11.capture_rgba(permit, display);
        }
        self.isolated
            .as_mut()?
            .capture_rgba(permit)
            .filter(has_display_size)
    }

    /// Captures `display`. Each picture that leaves the backend comes from here.
    ///
    /// `Ok(None)` means that no picture is available now. An error means that a point of the
    /// picture can be another point of the desktop, so the caller must not use the desktop.
    fn capture(
        &mut self,
        permit: CapturePermit,
        portal: &WaylandPortalState,
        display: &ComputerDisplay,
    ) -> Result<Option<RgbaFrame>, BackendError> {
        let pixels = self.capture_display(&permit, portal, display);
        if self.x11.is_none() {
            // Only a read of the windows finds a new size, scale or position of the output of
            // Sway. An X server reports it to each poll.
            self.windows()?;
        }
        Ok(pixels.map(|(rgba, width, height)| RgbaFrame {
            width,
            height,
            rgba,
        }))
    }

    /// Reports whether the desktop changed since the last call, and keeps the change for each
    /// consumer of pictures.
    fn take_damage(&mut self) -> bool {
        let has_damage = match (&mut self.x11, &mut self.isolated) {
            (Some(x11), _) => x11.has_new_damage(),
            (None, Some(isolated)) => isolated.has_new_damage(),
            (None, None) => true,
        };
        if has_damage {
            self.waiting = WaitingConsumers::ALL;
        }
        has_damage
    }

    /// Ends the recording, the sound and the low tier. Only the primary video can continue.
    fn end_other_media(&mut self) {
        self.recording = None;
        self.low_stream = None;
        self.end_sound();
    }

    #[cfg_attr(
        not(target_os = "linux"),
        expect(clippy::unused_self, reason = "only Linux captures the sound")
    )]
    fn end_sound(&mut self) {
        #[cfg(target_os = "linux")]
        {
            self.desktop_audio = None;
            self.tried_desktop_audio = false;
        }
    }

    /// Follows the present state of the desktop.
    fn follow(
        &mut self,
        state: LinuxAuthorityState,
        portal: &mut WaylandPortalState,
        events: &mut Vec<BackendEvent>,
    ) {
        let cause = match state {
            LinuxAuthorityState::Blocked { reason, message } => {
                self.pause(portal, events, reason, &message);
                return;
            }
            LinuxAuthorityState::Interrupted(message) => Some(message),
            LinuxAuthorityState::Authorized => None,
        };
        match self.core.interrupt(events, cause.as_deref()) {
            Some(InterruptionChange::Begin) => {
                self.release_inputs(portal);
            }
            Some(InterruptionChange::End) => {
                if let Some(recording) = &mut self.recording {
                    recording.keyframes.request();
                }
                // The desktop can be as before, and each consumer needs the keyframe.
                self.waiting = WaitingConsumers::ALL;
            }
            Some(InterruptionChange::NewMessage) | None => {}
        }
        // A handback can also start a session with an interruption.
        self.core.desktop_returned(events);
    }

    /// Stops every use of the desktop, and waits for an explicit handback.
    fn pause(
        &mut self,
        portal: &mut WaylandPortalState,
        events: &mut Vec<BackendEvent>,
        reason: ComputerBlockedReason,
        message: &str,
    ) {
        if !self.core.can_pause() {
            return;
        }
        self.release_inputs(portal);
        if self.mode == ComputerSessionMode::Physical {
            let _ = portal.teardown();
        }
        self.end_other_media();
        self.audio_enabled = false;
        self.live_h264 = None;
        if let Some(hud) = &mut self.hud {
            hud.hide();
        }
        self.core.pause(events, reason, message);
    }

    /// Lets a virtual desktop that still runs continue with a new session.
    fn restart(
        &mut self,
        portal: &mut WaylandPortalState,
        events: &mut Vec<BackendEvent>,
        core: SessionCore,
    ) {
        self.release_inputs(portal);
        self.core.discard_media(events);
        self.core = core;
        self.end_other_media();
        self.start_viewer();
        self.waiting = WaitingConsumers::ALL;
        self.live_config = MediaStreamConfig::default();
        self.audio_enabled = false;
        self.live_h264 = None;
    }

    /// Tells an X11 desktop that a new viewer knows neither its pointer nor the rest of a scroll.
    fn start_viewer(&mut self) {
        if let Some(x11) = &mut self.x11 {
            x11.start_viewer();
        }
    }

    /// Connects to the accessibility bus of the desktop.
    fn accessibility_bus(&self) -> Result<AccessibilityBus, BackendError> {
        let private_bus = match (self.mode, &self.isolated) {
            (ComputerSessionMode::Virtual, Some(isolated)) => {
                Some(isolated.plan.dbus_address.as_str())
            }
            // The bus of the user has the applications of another desktop.
            (ComputerSessionMode::Virtual, None) => return Err(action::unavailable()),
            _ => None,
        };
        AccessibilityBus::connect(private_bus, self.opened_windows.clone()).map_err(|error| {
            BackendError::unavailable(format!(
                "The elements of the applications cannot be read: {error}"
            ))
        })
    }

    /// Changes a window of the desktop.
    fn control_window(
        &self,
        permit: &InputPermit,
        window: &ComputerWindow,
        change: WindowChange,
    ) -> bool {
        // An application can have several windows to close, one after the other.
        if permit.is_ended() {
            return false;
        }
        if let Some(x11) = &self.x11 {
            x11.control_window(permit, &window.window_id, change)
        } else if let Some(isolated) = &self.isolated {
            isolated.control_window(permit, &window.window_id, change)
        } else {
            false
        }
    }

    /// Ends every use of the desktop. A virtual desktop ends with the drop of the result.
    #[must_use]
    fn leave_desktop(mut self, portal: &mut WaylandPortalState) -> Option<IsolatedDesktopInstance> {
        self.release_inputs(portal);
        if self.mode == ComputerSessionMode::Physical {
            let _ = portal.teardown();
            if let Some(x11) = &mut self.x11 {
                x11.remove_added_keys();
            }
        }
        // The X11 connection must close before its private server ends.
        self.x11 = None;
        self.isolated.take()
    }
}

/// Only Linux has elements, and starts a program. The other systems compile the callers for the tests.
#[cfg(not(target_os = "linux"))]
#[expect(clippy::unused_self, reason = "the same signatures as on Linux")]
impl LinuxBackend {
    fn open_application(
        &mut self,
        _tab_id: &str,
        _: &InputPermit,
        _id: &str,
        _: &mut Meanwhile<'_>,
    ) -> Result<Option<String>, BackendError> {
        Err(action::unavailable())
    }

    fn run_program(
        &mut self,
        _tab_id: &str,
        _: &InputPermit,
        _args: &[String],
        _: &mut Meanwhile<'_>,
    ) -> Result<Option<String>, BackendError> {
        Err(action::unavailable())
    }
}

fn display_area(display: &ComputerDisplay) -> ComputerRect {
    ComputerRect {
        x: f64::from(display.origin_x),
        y: f64::from(display.origin_y),
        width: display.logical_width,
        height: display.logical_height,
    }
}

/// The stream of the low tier. `SessionCore` has its flow control.
struct LinuxLiveTier {
    config: MediaStreamConfig,
    encoder: Option<encode::LinuxVideoEncoder>,
}

/// Native Linux Computer Use backend.
pub struct LinuxBackend {
    stop: StopSignal,
    panic_hotkey: PanicHotkey,
    portal: WaylandPortalState,
    openh264_path: Option<PathBuf>,
    /// The result of the search for encoders and decoders, which opens the devices of the host.
    codecs: encode::H264Codecs,
    sessions: BTreeMap<String, LinuxSession>,
    transcoders: BTreeMap<String, encode::LinuxVideoEncoder>,
    /// `None` when the system gave no thread. No physical session starts then.
    #[cfg(target_os = "linux")]
    keyboards: Option<hud::KeyboardWatch>,
    /// The compositors that did not start for the last virtual session.
    compositor_failures: Vec<CompositorFailure>,
    #[cfg(target_os = "linux")]
    login: std::sync::Mutex<session::LoginMonitor>,
    #[cfg(target_os = "linux")]
    display_power: display_power::DisplayPower,
    #[cfg(target_os = "linux")]
    service_manager: program_scope::ServiceManager,
    events: Vec<BackendEvent>,
    authority_override: Option<LinuxAuthoritySnapshot>,
    live_os: bool,
    /// Changes the desktop after each capture for an action, as an application can do then.
    #[cfg(test)]
    after_action_capture: Option<Box<dyn FnMut() + Send + Sync>>,
}

impl LinuxBackend {
    #[must_use]
    pub fn with_openh264_path(openh264_path: Option<PathBuf>, stop: StopSignal) -> Self {
        #[cfg(target_os = "linux")]
        for parent in [runtime_dir::parent(), runtime_dir::settings_parent()] {
            runtime_dir::remove_abandoned(&parent);
        }
        Self {
            panic_hotkey: PanicHotkey::default(),
            portal: WaylandPortalState::default(),
            codecs: encode::H264Codecs::probe(openh264_path.as_deref()),
            openh264_path,
            sessions: BTreeMap::new(),
            transcoders: BTreeMap::new(),
            #[cfg(target_os = "linux")]
            keyboards: hud::KeyboardWatch::start(
                hud::NativeEvdevMonitor::open_readable_devices(),
                stop.clone(),
            )
            .ok(),
            stop,
            compositor_failures: Vec::new(),
            #[cfg(target_os = "linux")]
            login: std::sync::Mutex::default(),
            #[cfg(target_os = "linux")]
            display_power: display_power::DisplayPower::default(),
            #[cfg(target_os = "linux")]
            service_manager: program_scope::ServiceManager::default(),
            events: Vec::new(),
            authority_override: None,
            live_os: true,
            #[cfg(test)]
            after_action_capture: None,
        }
    }

    #[cfg(test)]
    fn new_isolated_for_test(snapshot: LinuxAuthoritySnapshot) -> Self {
        Self {
            stop: StopSignal::new(),
            panic_hotkey: PanicHotkey::default(),
            portal: WaylandPortalState::default(),
            openh264_path: None,
            codecs: encode::H264Codecs::probe(None),
            sessions: BTreeMap::new(),
            transcoders: BTreeMap::new(),
            #[cfg(target_os = "linux")]
            keyboards: None,
            compositor_failures: Vec::new(),
            #[cfg(target_os = "linux")]
            login: std::sync::Mutex::default(),
            #[cfg(target_os = "linux")]
            display_power: display_power::DisplayPower::default(),
            #[cfg(target_os = "linux")]
            service_manager: program_scope::ServiceManager::default(),
            events: Vec::new(),
            authority_override: Some(snapshot),
            live_os: false,
            after_action_capture: None,
        }
    }

    /// Reports whether the stop shortcut works, because a keyboard is readable.
    #[cfg_attr(
        not(target_os = "linux"),
        expect(clippy::unused_self, reason = "only Linux reads the keyboards")
    )]
    fn reads_keyboard(&self) -> bool {
        #[cfg(target_os = "linux")]
        {
            self.keyboards
                .as_ref()
                .is_some_and(hud::KeyboardWatch::reads_keyboard)
        }
        #[cfg(not(target_os = "linux"))]
        {
            false
        }
    }

    /// Starts the first compositor that works, and records why the others did not start.
    #[cfg(target_os = "linux")]
    fn start_virtual_desktop(
        &mut self,
        compositors: Vec<(VirtualCompositorKind, PathBuf)>,
        tab_id: &str,
        parent: &std::path::Path,
        (width, height): (u32, u32),
    ) -> Result<(IsolatedDesktopInstance, Option<X11SessionState>), BackendError> {
        if compositors.is_empty() {
            return Err(BackendError::unavailable(
                "Linux VIRTUAL mode requires sway or Xvfb installed in PATH",
            ));
        }
        let (desktop, failures) = isolated::start_first(compositors, |kind, binary| {
            let desktop =
                IsolatedDesktopInstance::spawn_private(tab_id, parent, kind, binary, width, height)
                    .map_err(|error| error.to_string())?;
            let x11 = desktop
                .plan
                .x11_display
                .as_ref()
                .map(|display| X11SessionState::open(display, desktop.x11_server().as_ref()))
                .transpose()?;
            Ok((desktop, x11))
        });
        self.compositor_failures = failures;
        desktop.ok_or_else(|| {
            BackendError::unavailable(format!(
                "No isolated Linux desktop started. {}",
                self.failure_reasons().collect::<Vec<_>>().join(". ")
            ))
        })
    }

    #[cfg(not(target_os = "linux"))]
    #[expect(clippy::unused_self, reason = "the same signature as on Linux")]
    fn start_virtual_desktop(
        &mut self,
        _compositors: Vec<(VirtualCompositorKind, PathBuf)>,
        _tab_id: &str,
        _parent: &std::path::Path,
        _size: (u32, u32),
    ) -> Result<(IsolatedDesktopInstance, Option<X11SessionState>), BackendError> {
        Err(action::unavailable())
    }

    /// Returns the display of a new physical session. The stop shortcut must work on it.
    fn physical_display(
        &self,
        desktop: (PhysicalDesktop, Option<X11SessionState>),
    ) -> Result<X11SessionState, BackendError> {
        let x11 = match desktop {
            (PhysicalDesktop::LocalX11, Some(x11)) => x11,
            (PhysicalDesktop::Unavailable(reason), _) => {
                return Err(BackendError::unavailable(reason))
            }
            _ => return Err(BackendError::unavailable(PHYSICAL_WAYLAND_UNAVAILABLE)),
        };
        if !self.reads_keyboard() {
            return Err(BackendError::unavailable(NO_STOP_SHORTCUT));
        }
        Ok(x11)
    }

    /// Opens the indicator of a new physical session. Nothing may control a desktop that does not
    /// show it.
    fn open_indicator(
        &self,
        x11: Option<&X11SessionState>,
        display: &ComputerDisplay,
    ) -> Result<LinuxHudOverlay, BackendError> {
        #[cfg_attr(
            not(target_os = "linux"),
            expect(unused_mut, reason = "only Linux opens the window")
        )]
        let mut indicator = LinuxHudOverlay::new(self.panic_hotkey);
        #[cfg(target_os = "linux")]
        if let Some(x11) = x11 {
            indicator.attach_x11_display(&x11.display_name, None, display);
        }
        #[cfg(not(target_os = "linux"))]
        let _ = (x11, display);
        if self.live_os && !indicator.has_native_x11_window() {
            return Err(BackendError::host_paused(
                "Physical X11 control requires a visible local control indicator",
            ));
        }
        Ok(indicator)
    }

    fn failure_reasons(&self) -> impl Iterator<Item = String> + '_ {
        self.compositor_failures.iter().map(|failure| {
            format!(
                "{} did not start: {}",
                failure.kind.as_str(),
                failure.reason
            )
        })
    }

    /// Samples the state of the login session that shows the X11 display.
    fn current_authority(&self, x11: Option<&X11SessionState>) -> LinuxAuthoritySnapshot {
        if let Some(ref ov) = self.authority_override {
            return ov.clone();
        }
        let mut snapshot = LinuxAuthoritySnapshot {
            portal_closed: self.portal.is_session_closed(),
            ..Default::default()
        };
        #[cfg(target_os = "linux")]
        {
            snapshot.stop_monitor_available = self.reads_keyboard();
            if let Some(x11) = x11 {
                let screen = session::ControlledScreen {
                    display: x11.display_name.clone(),
                    virtual_terminal: x11.virtual_terminal(),
                };
                self.login
                    .lock()
                    .unwrap_or_else(std::sync::PoisonError::into_inner)
                    .sample(&screen, &mut snapshot);
            }
        }
        // Only a request to the X server finds that it ended, and the question for the console is
        // one.
        if x11.is_none_or(X11SessionState::is_lost) {
            snapshot.failure = Some("The X server of the display ended".into());
        }
        snapshot
    }

    /// Evaluates the authority over the physical desktop of `session`.
    fn physical_authority(&self, session: &LinuxSession) -> LinuxAuthorityState {
        let x11 = session.x11.as_ref();
        if session.core.is_active() {
            let lost = |message: &str| LinuxAuthorityState::Blocked {
                reason: ComputerBlockedReason::SessionAuthorityLost,
                message: message.into(),
            };
            if x11.is_some_and(X11SessionState::has_new_layout) {
                // The positions of the displays are unknown. A handback reads them again.
                return lost("The display layout changed; hand off to local user");
            }
            // The end of the X server closes the indicator also, and has a message of its own.
            let is_indicator_missing = x11.is_none_or(|x11| !x11.is_lost())
                && session
                    .hud
                    .as_ref()
                    .is_some_and(LinuxHudOverlay::is_missing);
            if is_indicator_missing {
                return lost(INDICATOR_MISSING);
            }
        }
        evaluate_linux_authority(&self.current_authority(x11))
    }

    /// Releases the held inputs of a physical desktop at once after the stop shortcut.
    ///
    /// # Errors
    /// Returns the reason of the X11 server.
    fn release_at_stop(
        &self,
        permit: &StopPermit,
        x11: Option<&X11SessionState>,
        held: &SharedInput<KeyCode>,
    ) -> Result<ReleaseAtStop, BackendError> {
        let mut release = x11
            .map(X11SessionState::release_elsewhere)
            .transpose()
            .map_err(BackendError::unavailable)?;
        let held = held.clone();
        let release_all = move || {
            held.lock().release_all(|input| {
                // Only a test has a session without a desktop.
                release.as_mut().is_none_or(|release| release(input))
            });
        };
        Ok(self.stop.release_at_stop(permit.clone(), release_all))
    }

    fn session_mut(&mut self, tab_id: &str) -> Result<&mut LinuxSession, BackendError> {
        self.sessions
            .get_mut(tab_id)
            .ok_or_else(|| BackendError::not_found(format!("computer session {tab_id} not found")))
    }

    /// Checks the session of a request, and follows the present state of a physical desktop. A
    /// session with an interruption passes. A lost authority pauses the session.
    fn require_authorized(
        &mut self,
        tab_id: &str,
        generation: u64,
    ) -> Result<&LinuxSession, BackendError> {
        let session = &*self.session_mut(tab_id)?;
        session.core.check(generation)?;
        if session.mode == ComputerSessionMode::Physical {
            let state = self.physical_authority(&self.sessions[tab_id]);
            if let Some(session) = self.sessions.get_mut(tab_id) {
                session.follow(state, &mut self.portal, &mut self.events);
                session.core.check(generation)?;
            }
        }
        Ok(&self.sessions[tab_id])
    }

    /// Reads the windows of a session. A test session without a desktop has none.
    fn session_windows(&self, session: &LinuxSession) -> Result<Vec<DesktopWindow>, BackendError> {
        if self.live_os {
            session.windows()
        } else {
            Ok(Vec::new())
        }
    }

    /// Captures a display for a reply to the Worker.
    fn capture_for_reply(
        &mut self,
        tab_id: &str,
        permit: CapturePermit,
        display: &ComputerDisplay,
    ) -> Result<RgbaFrame, BackendError> {
        let unavailable = || BackendError::unavailable("The Linux desktop gives no picture now");
        let session = self.sessions.get_mut(tab_id).ok_or_else(unavailable)?;
        session
            .capture(permit, &self.portal, display)?
            .ok_or_else(unavailable)
    }

    /// Captures the picture for the comparison of an action.
    fn capture_action_frame(
        &mut self,
        tab_id: &str,
        display: &ComputerDisplay,
    ) -> Option<RgbaFrame> {
        if !self.live_os {
            return None;
        }
        let session = self.sessions.get_mut(tab_id)?;
        let permit = session
            .core
            .authorize_read(session.core.generation())
            .ok()?;
        let frame = session
            .capture(permit, &self.portal, display)
            .ok()
            .flatten();
        #[cfg(test)]
        if let Some(change_desktop) = &mut self.after_action_capture {
            change_desktop();
        }
        frame
    }

    /// Compares the desktop with its picture from before an action. It waits at most `EFFECT_LIMIT`
    /// for a change that confirms the action, or `NO_EFFECT_TIME` while nothing changes. It starts no
    /// picture after that time when it has one.
    ///
    /// The result is NONE only when the application in `receiver` read its input and the desktop did
    /// not change. An agent repeats such an action.
    fn action_effect(
        &mut self,
        tab_id: &str,
        before: RgbaFrame,
        display: &ComputerDisplay,
        receiver: Option<&str>,
        meanwhile: &mut Meanwhile<'_>,
    ) -> ComputerActionEffect {
        const INTERVAL: Duration = Duration::from_millis(5);
        let started = Instant::now();
        let mut after = None;
        let mut limit = NO_EFFECT_TIME;
        loop {
            let has_damage = self.sessions.get_mut(tab_id).is_some_and(|session| {
                session.take_damage();
                std::mem::take(&mut session.waiting.effect)
            });
            if has_damage || after.is_none() && started.elapsed() >= EFFECT_LIMIT {
                after = self.capture_action_frame(tab_id, display);
                let Some(after) = &after else { break };
                let status = compute_action_diff(&before, after, display).status;
                if status == ComputerActionEffectStatus::Confirmed as i32 {
                    break;
                }
                limit = if status == ComputerActionEffectStatus::None as i32 {
                    NO_EFFECT_TIME
                } else {
                    EFFECT_LIMIT
                };
            }
            if after.is_some() && started.elapsed() >= limit {
                break;
            }
            meanwhile.sleep(self, INTERVAL);
        }
        let mut effect = action_diff(Some(before), after, display);
        let is_silent = || {
            let x11 = self.sessions.get(tab_id).and_then(|s| s.x11.as_ref());
            x11.zip(receiver)
                .is_some_and(|(x11, window)| x11.is_silent(window, ANSWER_LIMIT))
        };
        if effect.status == ComputerActionEffectStatus::None as i32 && is_silent() {
            effect.status = ComputerActionEffectStatus::Unverified as i32;
        }
        effect
    }

    /// Types a text in parts, and stops between two parts when `check_typing` refuses the next
    /// one, or after `limit`. The error states how many characters arrived.
    fn type_text(
        &mut self,
        tab_id: &str,
        permit: &InputPermit,
        text: &str,
        limit: Duration,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<(), BackendError> {
        let started = Instant::now();
        // Windows ends a line with two characters, which are one press of Return.
        let keys = &*text.replace("\r\n", "\n");
        let mut rest = keys;
        let mut next_permit = None;
        while !rest.is_empty() {
            let permit = next_permit.as_ref().unwrap_or(permit);
            let typed = permit
                .check()
                .and_then(|()| self.type_part(tab_id, permit, rest))
                .and_then(|length| {
                    rest = &rest[length..];
                    if rest.is_empty() {
                        return Ok(None);
                    }
                    if started.elapsed() >= limit {
                        return Err(BackendError::invalid_argument(
                            "the text is too long for one action",
                        ));
                    }
                    meanwhile.poll(self);
                    self.check_typing(tab_id).map(Some)
                });
            next_permit = typed.map_err(|error| {
                let typed = keys.chars().count() - rest.chars().count();
                error.with_typed_characters(typed_characters(text, typed))
            })?;
        }
        Ok(())
    }

    /// Checks the authority over every desktop before the rest of a text.
    fn check_typing(&mut self, tab_id: &str) -> Result<InputPermit, BackendError> {
        self.poll_authority();
        let core = &self.session_mut(tab_id)?.core;
        core.authorize_input(core.generation())
    }

    /// The result of the queries `snapshot` and `find`: elements of the applications on `display`.
    fn search_elements(
        &mut self,
        (tab_id, session_generation): (&str, u64),
        display: &ComputerDisplay,
        search: &ElementSearch,
        preserve_refs: bool,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<ComputerSnapshot, BackendError> {
        let session = &self.sessions[tab_id];
        let windows = self.session_windows(session)?;
        let bus = session.accessibility_bus()?;
        let area = display_area(display);
        let found = bus
            .search(&windows, &area, search, &mut || meanwhile.poll(self))
            .map_err(BackendError::unavailable)?;
        let candidates = found.elements.into_iter();
        let session = &self.sessions[tab_id];
        let (elements, nodes) = session.elements.selected(
            &session.core.shots,
            search,
            candidates,
            |handle, root| bus.is_inside(handle, root),
        )?;
        let found = FoundElements {
            elements,
            incomplete: found.is_truncated.then(|| search.incomplete()),
            notice: found.notice,
        };
        let LinuxSession { core, elements, .. } = self.session_mut(tab_id)?;
        let keep = |shots: &mut ShotRing, found: Vec<Element>| {
            let found = found.into_iter().zip(nodes).collect();
            elements.register(shots, search.source(), found)
        };
        inspect::search_result(core, session_generation, found, preserve_refs, keep)
    }

    /// Types the first characters of `text`, and returns their length in bytes.
    fn type_part(
        &mut self,
        tab_id: &str,
        permit: &InputPermit,
        text: &str,
    ) -> Result<usize, BackendError> {
        let live_os = self.live_os;
        let (mut port, held) = self
            .sessions
            .get_mut(tab_id)
            .and_then(|session| DesktopPort::of(session, permit, live_os))
            .ok_or_else(action::unavailable)?;
        port.type_part(held, text)
    }
}

/// Accepts an input for the desktop of a unit test, which keeps what it gets.
#[cfg_attr(
    not(test),
    expect(clippy::missing_const_for_fn, reason = "only a test keeps the input")
)]
fn send_to_fixture(input: &str) -> bool {
    #[cfg(test)]
    tests::log_input(input);
    let _ = input;
    true
}

/// The input functions of the desktop of a session, for one action.
struct DesktopPort<'a> {
    permit: &'a InputPermit,
    desktop: InputDesktop<'a>,
}

enum InputDesktop<'a> {
    X11(&'a mut X11SessionState),
    Sway(&'a mut IsolatedDesktopInstance),
    Fixture,
}

impl<'a> DesktopPort<'a> {
    /// Returns the desktop of a session and its held inputs, or `None` without a desktop.
    fn of(
        session: &'a mut LinuxSession,
        permit: &'a InputPermit,
        live_os: bool,
    ) -> Option<(Self, &'a SharedInput<KeyCode>)> {
        let desktop = if !live_os {
            InputDesktop::Fixture
        } else if let Some(x11) = &mut session.x11 {
            InputDesktop::X11(x11)
        } else {
            InputDesktop::Sway(session.isolated.as_mut()?)
        };
        Some((Self { permit, desktop }, &session.held))
    }

    /// Reports whether the key of a name needs Shift, or returns `None` when the keyboard has no
    /// key for it.
    fn needs_shift(&self, key: &str) -> Option<bool> {
        match &self.desktop {
            InputDesktop::X11(x11) => x11.needs_shift(key),
            InputDesktop::Sway(sway) => keys::symbol(key).map(|symbol| sway.needs_shift(symbol)),
            InputDesktop::Fixture => Some(false),
        }
    }

    /// Reports whether the user can select another layout of the keyboard, or Caps Lock. The
    /// keyboard of Sway belongs to LeapMux.
    fn has_keyboard_of_user(&self) -> bool {
        matches!(self.desktop, InputDesktop::X11(_))
    }

    /// Presses and releases the key of a character without regard to the selected layout, also
    /// one that the keyboard lacks. The keyboard of Sway has a key for each one.
    fn press_character(&mut self, held: &SharedInput<KeyCode>, key: &str) -> bool {
        match &mut self.desktop {
            InputDesktop::X11(x11) => x11.press_character(self.permit, held, key),
            InputDesktop::Sway(_) | InputDesktop::Fixture => false,
        }
    }

    fn scroll(&mut self, dx: f64, dy: f64) -> bool {
        match &mut self.desktop {
            InputDesktop::X11(x11) => x11.inject_scroll(self.permit, dx, dy),
            InputDesktop::Sway(sway) => sway.inject_scroll(self.permit, dx, dy),
            InputDesktop::Fixture => send_to_fixture("scroll"),
        }
    }

    /// Types the first characters of `text`, and returns their length in bytes. The length is 0 after
    /// the stop shortcut.
    fn type_part(
        &mut self,
        held: &SharedInput<KeyCode>,
        text: &str,
    ) -> Result<usize, BackendError> {
        match &mut self.desktop {
            InputDesktop::X11(x11) => x11
                .type_part(self.permit, held, text)
                .map_err(BackendError::unavailable),
            InputDesktop::Sway(sway) => sway
                .type_part(self.permit, text)
                .map_err(BackendError::unavailable),
            InputDesktop::Fixture => {
                send_to_fixture("text");
                Ok(text.len())
            }
        }
    }

    fn write_clipboard(&self, text: &str) -> bool {
        if self.permit.is_ended() {
            return false;
        }
        match &self.desktop {
            InputDesktop::X11(x11) => x11.write_clipboard(self.permit, text),
            InputDesktop::Sway(sway) => sway.write_clipboard(self.permit, text),
            InputDesktop::Fixture => false,
        }
    }
}

impl InputPort for DesktopPort<'_> {
    type Code = KeyCode;

    /// Sway can perform a request after the time limit of its answer.
    const FAILED_PRESS_CAN_ARRIVE: bool = true;

    fn key_code(&mut self, key: &str) -> Option<KeyCode> {
        let symbol = keys::symbol(key)?;
        let x11 = match &self.desktop {
            InputDesktop::X11(x11) => x11.key_code(symbol)?,
            InputDesktop::Sway(_) | InputDesktop::Fixture => 0,
        };
        Some(KeyCode { x11, symbol })
    }

    fn send_key(&mut self, key: &KeyCode, down: bool, _: &HeldInputs<KeyCode>) -> bool {
        match &mut self.desktop {
            InputDesktop::X11(x11) => x11.inject_key(self.permit, *key, down),
            InputDesktop::Sway(sway) => sway.inject_key(self.permit, key.symbol, down),
            InputDesktop::Fixture => send_to_fixture("key"),
        }
    }

    fn send_pointer(
        &mut self,
        point: (f64, f64),
        button: Button,
        down: Option<bool>,
        _: &HeldInputs<KeyCode>,
    ) -> bool {
        match &mut self.desktop {
            InputDesktop::X11(x11) => x11.inject_mouse(self.permit, point, button, down),
            InputDesktop::Sway(sway) => sway.inject_mouse(self.permit, point, button, down),
            InputDesktop::Fixture => send_to_fixture("pointer"),
        }
    }
}

/// Returns the input of a session for one action. It records in the session what it holds down.
fn tracked_input<'a>(
    session: &'a mut LinuxSession,
    permit: &'a InputPermit,
    live_os: bool,
) -> Result<TrackedInput<'a, DesktopPort<'a>>, BackendError> {
    let (port, held) = DesktopPort::of(session, permit, live_os).ok_or_else(action::unavailable)?;
    Ok(TrackedInput { port, held, permit })
}

fn perform_key_action(
    input: &mut TrackedInput<'_, DesktopPort<'_>>,
    phase: KeyPhase,
    key: &str,
    mut modifiers: Vec<Modifier>,
) -> Result<bool, BackendError> {
    if phase == KeyPhase::Up {
        // The keyboard can have another layout since the press, without this key.
        return Ok(input.key_action(phase, key, modifiers));
    }
    // With Ctrl, Alt or Meta, the key is a shortcut and types nothing.
    let types_character = phase == KeyPhase::Press
        && key.chars().count() == 1
        && modifiers
            .iter()
            .copied()
            .chain(input.held.lock().modifiers())
            .all(|modifier| modifier == Modifier::Shift);
    let press_character =
        |input: &mut TrackedInput<'_, DesktopPort<'_>>| input.port.press_character(input.held, key);
    if types_character && input.port.has_keyboard_of_user() {
        return Ok(input.with_modifiers(modifiers, press_character));
    }
    match input.port.needs_shift(key) {
        Some(needs_shift) => {
            if needs_shift && !modifiers.contains(&Modifier::Shift) {
                modifiers.push(Modifier::Shift);
            }
            Ok(input.key_action(phase, key, modifiers))
        }
        None if phase == KeyPhase::Press => Ok(input.with_modifiers(modifiers, press_character)),
        None => Err(BackendError::invalid_argument(
            "the keyboard has no key for this symbol. Press it, or type it as text",
        )),
    }
}

fn find_window(
    windows: &[DesktopWindow],
    is_target: impl Fn(&ComputerWindow) -> bool,
) -> Result<&ComputerWindow, BackendError> {
    applications(windows)
        .map(|window| &window.info)
        .find(|window| is_target(window))
        .ok_or_else(|| BackendError::not_found("window was not found"))
}

fn no_application() -> BackendError {
    BackendError::not_found("the target has no application window")
}

impl PlatformBackend for LinuxBackend {
    fn availability(&self) -> ComputerAvailability {
        let compositors = isolated::installed_compositors(isolated::find_in_path);
        let has_failed = |kind| {
            self.compositor_failures
                .iter()
                .any(|failure| failure.kind == kind)
        };
        let compositor = compositors
            .iter()
            .map(|(kind, _)| *kind)
            .find(|kind| !has_failed(*kind))
            .or_else(|| compositors.first().map(|(kind, _)| *kind));
        let hw_encoders = self.codecs.hardware_encoders();
        let (desktop, _) = PhysicalDesktop::open();
        let mut diagnostics = Vec::new();
        if compositor.is_none() {
            diagnostics.push(
                "install sway (headless Wayland) or Xvfb to enable Linux VIRTUAL Computer tabs"
                    .into(),
            );
        }
        diagnostics.extend(self.failure_reasons());
        let desktops: Vec<_> = (desktop == PhysicalDesktop::LocalX11)
            .then_some(Desktop::PhysicalX11)
            .into_iter()
            .chain(compositor.map(Desktop::Virtual))
            .collect();
        diagnostics.extend(missing_programs(&desktops, |program| {
            isolated::find_in_path(program).is_some()
        }));
        let detected_libraries = self.codecs.detected_libraries();
        if !detected_libraries.is_empty() && hw_encoders.is_empty() {
            diagnostics.push(format!(
                "detected media libraries ({}) have no usable hardware H.264 encode device; using fallback",
                detected_libraries.join(", ")
            ));
        }
        if let Some(error) = self.codecs.openh264_error() {
            diagnostics.push(error.into());
        }
        let mut availability = ComputerAvailability {
            os: crate::backend::HOST_OS.into(),
            companion_installed: true,
            companion_connected: true,
            virtual_mode_available: compositor.is_some(),
            virtual_backend: compositor.map_or_else(String::new, |kind| kind.as_str().into()),
            hw_encoders,
            openh264_available: self.codecs.openh264_available(),
            h264_decode_available: self.codecs.decode_available(),
            diagnostics,
            ..Default::default()
        };
        desktop.apply_availability(self.reads_keyboard(), &mut availability);
        availability
    }

    fn configure(
        &mut self,
        panic_hotkey: crate::backend::PanicHotkey,
        wayland_restore_token: String,
    ) {
        self.update_policy(panic_hotkey);
        self.portal.stored_restore_token = wayland_restore_token;
    }

    fn session_core(&mut self, tab_id: &str) -> Result<&mut SessionCore, BackendError> {
        self.session_mut(tab_id).map(|session| &mut session.core)
    }

    fn pause_stopped(&mut self) {
        for session in self.sessions.values_mut() {
            if session.core.is_stopped() {
                session.pause(
                    &mut self.portal,
                    &mut self.events,
                    ComputerBlockedReason::LocalKillSwitch,
                    STOP_SHORTCUT_PRESSED,
                );
            }
        }
    }

    fn set_openh264_path(&mut self, path: PathBuf) -> Result<(), BackendError> {
        if !path.is_absolute()
            || path.file_name() != Some("libopenh264.so".as_ref())
            || !path.is_file()
        {
            return Err(BackendError::invalid_argument(
                "Invalid OpenH264 library path",
            ));
        }
        // Every encoder keeps the codecs of its probe, so each stream needs a new one.
        self.codecs = encode::H264Codecs::probe(Some(&path));
        self.openh264_path = Some(path);
        self.transcoders.clear();
        for session in self.sessions.values_mut() {
            session.live_h264 = None;
            if let Some(recording) = &mut session.recording {
                recording.encoder = Recording::encoder(&self.codecs);
                recording.keyframes.request();
            }
            if let Some(low) = &mut session.low_stream {
                low.encoder = None;
            }
        }
        Ok(())
    }

    fn update_policy(&mut self, panic_hotkey: crate::backend::PanicHotkey) {
        self.panic_hotkey = panic_hotkey;
        for session in self.sessions.values_mut() {
            if let Some(hud) = &mut session.hud {
                hud.set_panic_hotkey(panic_hotkey);
            }
        }
        #[cfg(target_os = "linux")]
        if let Some(keyboards) = &self.keyboards {
            keyboards.set_panic_hotkey(panic_hotkey);
        }
    }

    fn start_session(
        &mut self,
        req: StartSessionRequest,
    ) -> Result<StartSessionResponse, BackendError> {
        let gen = req.session_generation;
        let permit = self.stop.permit();
        let present = self.sessions.get(&req.tab_id).map(|session| &session.core);
        SessionCore::check_start(present, gen)?;
        // A session of any other mode would control the desktop of the user without an indicator.
        let mode = ComputerSessionMode::try_from(req.mode)
            .ok()
            .filter(|mode| *mode != ComputerSessionMode::Unspecified)
            .ok_or_else(|| {
                BackendError::invalid_argument("start a virtual or a physical session")
            })?;
        if mode == ComputerSessionMode::Virtual {
            if let Some(session) = self
                .sessions
                .get_mut(&req.tab_id)
                .filter(|session| session.mode == mode)
            {
                session.core.check_desktop_returned()?;
                if session.ended_desktop().is_none() {
                    let core = SessionCore::new(&req.tab_id, gen, None);
                    session.restart(&mut self.portal, &mut self.events, core);
                    return Ok(StartSessionResponse {
                        session_generation: gen,
                        displays: session.displays.clone(),
                        active_display_id: session.active_display_id.clone(),
                    });
                }
            }
        }
        let (width, height) = VIRTUAL_DESKTOP_SIZE;
        let mut isolated_inst: Option<IsolatedDesktopInstance> = None;
        let mut x11_state: Option<X11SessionState> = None;
        let displays: Vec<ComputerDisplay>;
        let active_display_id: String;

        if mode == ComputerSessionMode::Virtual {
            if self.live_os {
                #[cfg(target_os = "linux")]
                let parent = runtime_dir::parent();
                #[cfg(not(target_os = "linux"))]
                let parent = std::env::temp_dir();
                let (inst, x11) = self.start_virtual_desktop(
                    isolated::installed_compositors(isolated::find_in_path),
                    &req.tab_id,
                    &parent,
                    (width as u32, height as u32),
                )?;
                x11_state = x11;
                let disp = inst.virtual_display();
                active_display_id = disp.display_id.clone();
                displays = vec![disp];
                isolated_inst = Some(inst);
            } else {
                active_display_id = "HEADLESS-1".into();
                displays = vec![ComputerDisplay {
                    display_id: active_display_id.clone(),
                    name: "Test Isolated Virtual Display".into(),
                    origin_x: 0,
                    origin_y: 0,
                    logical_width: f64::from(width),
                    logical_height: f64::from(height),
                    physical_width: width,
                    physical_height: height,
                    scale_factor: 1.0,
                    primary: true,
                    ..Default::default()
                }];
            }
        } else {
            if self.live_os {
                let x11 = self.physical_display(PhysicalDesktop::open())?;
                displays = x11.displays.clone();
                x11_state = Some(x11);
            } else {
                displays = vec![ComputerDisplay {
                    display_id: "linux-primary".into(),
                    name: "Test Linux Physical Display".into(),
                    origin_x: 0,
                    origin_y: 0,
                    logical_width: f64::from(width),
                    logical_height: f64::from(height),
                    physical_width: width,
                    physical_height: height,
                    scale_factor: 1.0,
                    primary: true,
                    ..Default::default()
                }];
            }

            if displays.is_empty() {
                return Err(BackendError::unavailable(
                    "no active Linux displays available",
                ));
            }
            active_display_id = if req.display_id.is_empty() {
                displays
                    .iter()
                    .find(|d| d.primary)
                    .or_else(|| displays.first())
                    .map_or_else(|| "linux-primary".into(), |d| d.display_id.clone())
            } else {
                req.display_id
            };
        }

        let Some(display) = displays
            .iter()
            .find(|display| display.display_id == active_display_id)
        else {
            return Err(BackendError::not_found(
                "The selected Linux display is unavailable",
            ));
        };
        let hud = if mode == ComputerSessionMode::Physical {
            Some(self.open_indicator(x11_state.as_ref(), display)?)
        } else {
            None
        };
        // A virtual desktop has no local user, so no shortcut stops its control.
        let permit = (mode == ComputerSessionMode::Physical).then_some(permit);
        let held = SharedInput::default();
        let release_at_stop = permit
            .as_ref()
            .map(|permit| self.release_at_stop(permit, x11_state.as_ref(), &held))
            .transpose()?;
        // A viewer comes only with a later configuration.
        let live_config = MediaStreamConfig::default();
        let mut session = LinuxSession {
            core: SessionCore::new(&req.tab_id, gen, permit),
            mode,
            active_display_id: active_display_id.clone(),
            displays: displays.clone(),
            recording: None,
            audio_enabled: false,
            #[cfg(target_os = "linux")]
            desktop_audio: None,
            #[cfg(target_os = "linux")]
            tried_desktop_audio: false,
            target_bitrate_kbps: stream_bitrate_kbps(&live_config, (0, 0)),
            live_config,
            low_stream: None,
            separate_cursor: false,
            waiting: WaitingConsumers::ALL,
            held,
            _release_at_stop: release_at_stop,
            hud,
            x11: x11_state,
            isolated: isolated_inst,
            opened_windows: accessibility::OpenedWindows::default(),
            elements: KnownElements::default(),
            live_h264: None,
        };
        if mode == ComputerSessionMode::Physical {
            let state = self.physical_authority(&session);
            if let LinuxAuthorityState::Blocked { reason, message } = state {
                return Err(BackendError::protected_state(reason, message));
            }
            session.follow(state, &mut self.portal, &mut self.events);
        }
        if let Some(replaced) = self.sessions.insert(req.tab_id, session) {
            drop(replaced.leave_desktop(&mut self.portal));
        }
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
            drop(session.leave_desktop(&mut self.portal));
        }
        Ok(())
    }

    fn update_stream_config(&mut self, req: UpdateStreamConfigRequest) -> Result<(), BackendError> {
        let session = self.session_mut(&req.tab_id)?;
        session.core.check(req.session_generation)?;
        let selected_display = select_linux_display(session, &req.display_id)?.clone();
        if session.active_display_id != selected_display.display_id {
            if let Some(hud) = &mut session.hud {
                hud.move_to(&selected_display);
            }
            session.active_display_id = selected_display.display_id;
            // Nobody has seen the present picture of this display.
            session.waiting = WaitingConsumers::ALL;
        }
        let low_config = req.low_tier_config;
        let has_low_tier = session.core.configure_low_tier(low_config.as_ref());
        if let Some(config) = low_config.filter(|_| has_low_tier) {
            let low = session.low_stream.get_or_insert_with(|| LinuxLiveTier {
                config: MediaStreamConfig::default(),
                encoder: None,
            });
            if low.config.max_fps != config.max_fps {
                low.encoder = None;
            }
            low.config = config;
        } else {
            session.low_stream = None;
        }
        if let Some(cfg) = req.stream_config {
            session.core.configure(&cfg);
            session.separate_cursor = cfg.separate_cursor;
            session.start_viewer();
            if session.live_config.max_fps != cfg.max_fps {
                session.live_h264 = None;
            }
            session.live_config = cfg.clone();
            session.audio_enabled = cfg.enable_audio;
            if !session.audio_enabled || !session.core.viewer_has_size() {
                session.end_sound();
            }
            let display = select_linux_display(session, "")?;
            let (width, height) = (display.physical_width, display.physical_height);
            let picture = crate::flow::stream_dimensions(width as u32, height as u32, &cfg);
            session.target_bitrate_kbps = stream_bitrate_kbps(&cfg, picture);
        }
        Ok(())
    }

    fn apply_media_feedback(&mut self, req: MediaFeedbackPush) -> Result<(), BackendError> {
        let session = self.session_mut(&req.tab_id)?;
        session.core.apply_feedback(&req)?;
        if req
            .feedback
            .is_some_and(|feedback| feedback.request_keyframe)
        {
            // The viewer starts again, so it does not know the pointer.
            session.start_viewer();
        }
        Ok(())
    }

    fn start_recording_encoder(
        &mut self,
        req: StartRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        self.require_authorized(&req.tab_id, req.session_generation)?
            .core
            .check_recording(req.session_generation)?;
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            session.recording = Some(Recording {
                id: req.recording_id,
                keyframes: KeyframeSchedule::new(req.keyframe_interval_ms),
                pace: RecordingPace::default(),
                last_seq: 0,
                size: None,
                encoder: Recording::encoder(&self.codecs),
            });
            // A recording of an idle desktop needs a first picture.
            session.waiting.recording = true;
        }
        Ok(())
    }

    fn stop_recording_encoder(
        &mut self,
        req: StopRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        let Some(session) = self.sessions.get_mut(&req.tab_id) else {
            return Ok(());
        };
        let is_waiting = session.waiting.recording;
        let Some(recording) = session
            .recording
            .as_mut()
            .filter(|recording| recording.id == req.recording_id)
        else {
            return Ok(());
        };
        if is_waiting && self.live_os {
            // The last change came too soon for the frame rate of the recording.
            recording.pace = RecordingPace::default();
            self.poll_media(&req.tab_id);
        }
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            session.recording = None;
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
        let picture = job.pixels()?;
        let encoder = self
            .transcoders
            .entry(job.stream_id)
            .or_insert_with(|| self.codecs.encoder(RECORDING_FPS, job.bitrate_kbps));
        encoder.set_bitrate(job.bitrate_kbps);
        let size = (picture.width as usize, picture.height as usize);
        let frame = encoder
            .encode_frame(&picture.rgba, size.0, size.1, job.force_keyframe)
            .map_err(BackendError::unavailable)?;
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
        let gen = req.session_generation;
        let session = self.require_authorized(&req.tab_id, gen)?;
        let permit = session.core.authorize_read(gen)?;
        let display = select_linux_display(session, inspect::requested_display(&query))?.clone();
        let session = &self.sessions[&req.tab_id];

        let result = match query {
            Query::Displays(()) => InspectResult::Displays(ComputerDisplayList {
                displays: session.displays.clone(),
            }),
            Query::Windows(()) => {
                let windows = self.session_windows(session)?;
                let windows = applications(&windows).map(|window| window.info.clone());
                InspectResult::Windows(ComputerWindowList {
                    windows: windows.collect(),
                })
            }
            Query::Apps(()) => {
                let windows = self.session_windows(session)?;
                let mut infos: Vec<_> = applications(&windows).map(|window| &window.info).collect();
                infos.sort_by_key(|info| !info.focused);
                let mut apps = BTreeMap::new();
                for info in infos {
                    apps.entry(info.app_id.as_str())
                        .or_insert_with(|| ComputerApp {
                            app_id: info.app_id.clone(),
                            name: info.app_name.clone(),
                            pid: info.pid,
                            frontmost: info.focused,
                        });
                }
                InspectResult::Apps(ComputerAppList {
                    apps: apps.into_values().collect(),
                })
            }
            Query::Snapshot(query) => InspectResult::Snapshot(self.search_elements(
                (&req.tab_id, gen),
                &display,
                &ElementSearch::filtered(&query),
                query.preserve_refs,
                meanwhile,
            )?),
            Query::Find(query) => InspectResult::Find(self.search_elements(
                (&req.tab_id, gen),
                &display,
                &ElementSearch::find(&query)?,
                query.preserve_refs,
                meanwhile,
            )?),
            Query::Element(ref_id) => {
                let shots = &session.core.shots;
                let element = shots.element(&ref_id).map_err(BackendError::not_found)?;
                InspectResult::Element(inspect::element(&ref_id, element))
            }
            Query::Screenshot(query) => {
                let RgbaFrame {
                    width: w,
                    height: h,
                    rgba,
                } = self.capture_for_reply(&req.tab_id, permit, &display)?;
                let image = if query.format() == StillImageFormat::Jpeg {
                    encode_rgba_to_jpeg(&rgba, w, h, 85)
                } else {
                    encode_rgba_to_png(&rgba, w, h)
                }
                .map_err(BackendError::invalid_argument)?;
                let shots = &mut self.session_mut(&req.tab_id)?.core.shots;
                let shot_id = shots.record_shot(&display, gen, w, h);
                InspectResult::Screenshot(ComputerScreenshot {
                    shot_id,
                    display_id: display.display_id,
                    width: w as i32,
                    height: h as i32,
                    image,
                })
            }
            Query::Ocr(query) => {
                let active = session.core.active_time();
                let frame = self.capture_for_reply(&req.tab_id, permit, &display)?;
                let request = RecognitionRequest {
                    tab_id: req.tab_id,
                    session_generation: gen,
                    preserve_refs: query.preserve_refs,
                    text: query.text,
                };
                let job =
                    move |deadline| recognize(frame, query.region, &display, deadline, &active);
                return Ok(Inspection::Recognize(request, Box::new(job)));
            }
            Query::Clipboard(()) => {
                let text = if let Some(x11) = &session.x11 {
                    x11.read_clipboard()
                } else if let Some(isolated) = &session.isolated {
                    isolated.read_clipboard()
                } else {
                    Ok(ClipboardText::default())
                }
                .map_err(|error| {
                    BackendError::unavailable(format!("The clipboard cannot be read: {error}"))
                })?
                .into_readable()?;
                InspectResult::Clipboard(text)
            }
        };
        Ok(Inspection::Reply(inspect::reply(gen, result)))
    }

    fn hit_test(&mut self, req: HitTestRequest) -> Result<HitTestResponse, BackendError> {
        let inner = req
            .req
            .ok_or_else(|| BackendError::invalid_argument("hit_test request is empty"))?;
        let gen = req.session_generation;
        let session = self.require_authorized(&req.tab_id, gen)?;
        let _ = session.core.authorize_read(gen)?;
        let display = select_linux_display(session, &inner.display_id)?.clone();
        let session = &self.sessions[&req.tab_id];
        let windows = self.session_windows(session)?;
        let hit = if self.live_os {
            session.accessibility_bus()?.element_at(
                &windows,
                &display_area(&display),
                (inner.x, inner.y),
            )
        } else {
            None
        };
        if let Some(((element, node), session)) = hit.zip(self.sessions.get_mut(&req.tab_id)) {
            let found = vec![(element.clone(), node)];
            let ref_id = session
                .elements
                .register(&mut session.core.shots, RefSource::Pick, found)
                .remove(0);
            return Ok(HitTestResponse {
                pick: Some(ComputerPick {
                    display_id: display.display_id,
                    ref_id,
                    breadcrumb: format!("{} > {}", element.app_name, element.role),
                    ocr_text: element.name.clone(),
                    app_id: element.app_id,
                    app_name: element.app_name,
                    role: element.role,
                    name: element.name,
                    bounds: Some(element.bounds),
                    session_generation: gen,
                    ..Default::default()
                }),
            });
        }

        Ok(HitTestResponse {
            pick: Some(ComputerPick {
                display_id: display.display_id,
                role: "region".into(),
                bounds: Some(ComputerRect {
                    x: inner.x,
                    y: inner.y,
                    width: 1.0,
                    height: 1.0,
                }),
                region_pick: true,
                session_generation: gen,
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
        // A refused action must not capture the desktop.
        let action = Action::parse(action)?;
        if let Operation::Key { key, .. } = &action.operation {
            if keys::symbol(key).is_none() {
                // Without the text, because it can be a part of a private input.
                return Err(BackendError::invalid_argument("unknown key"));
            }
        }
        let gen = req.session_generation;
        let session = self.require_authorized(&req.tab_id, gen)?;
        let mut permit = session.core.authorize_input(gen)?;
        let session = &self.sessions[&req.tab_id];
        if session.mode == ComputerSessionMode::Physical {
            let held = session.held.lock();
            action::refuse_stop_shortcut(&action.operation, held.modifiers(), self.panic_hotkey)?;
        }
        let display = select_linux_display(session, "")?.clone();
        #[cfg(target_os = "linux")]
        let mut action = action;
        let compares = req.verify_effect && action.operation.shows_on_desktop();
        let before_frame = if compares {
            let frame = self.capture_action_frame(&req.tab_id, &display);
            // The capture can take longer than the lock of the screen.
            let session = self.require_authorized(&req.tab_id, gen)?;
            permit = session.core.authorize_input(gen)?;
            frame
        } else {
            None
        };
        // The capture takes time, so the check of the expected window comes after it.
        let session = &self.sessions[&req.tab_id];
        // Nothing refuses a release, so it needs no window list.
        let windows = if action.operation.is_release() {
            Vec::new()
        } else {
            let windows = self.session_windows(session)?;
            let focused = windows
                .iter()
                .find(|window| window.visible && window.info.focused);
            action::require_expected_target(&action, focused.map(|window| &window.info))?;
            windows
        };
        #[cfg(target_os = "linux")]
        let area = display_area(&display);
        #[cfg(target_os = "linux")]
        let place = (&*windows, &area);
        // The desktop of a test has no elements.
        #[cfg(target_os = "linux")]
        let element = if self.live_os {
            self.locate_element(
                (&req.tab_id, &permit),
                place,
                &mut action.operation,
                meanwhile,
            )?
        } else {
            None
        };
        let session = self.sessions.get_mut(&req.tab_id).ok_or_else(|| {
            BackendError::not_found(format!("computer session {} not found", req.tab_id))
        })?;
        let operation = action.locate(&session.core.shots, &display)?.operation;
        if operation.is_pointer_input() {
            session.core.note_pointer(Instant::now());
        }
        permit.check()?;

        #[cfg(target_os = "linux")]
        let mut filled = None;
        // What a program wrote before it ended without a window.
        let mut last_line = None;
        let dispatched = match &operation {
            Operation::Key {
                phase,
                key,
                modifiers,
            } => {
                let mut input = tracked_input(session, &permit, self.live_os)?;
                perform_key_action(&mut input, *phase, key, modifiers.clone())?
            }
            Operation::Pointer {
                kind,
                target,
                end,
                button,
                modifiers,
            } => {
                let end = end.as_ref().map(|end| end.point);
                let mut input = tracked_input(session, &permit, self.live_os)?;
                input.pointer_action(*kind, target.point, end, *button, modifiers.clone())
            }
            Operation::Scroll {
                target,
                delta: (delta_x, delta_y),
                modifiers,
            } => {
                let mut input = tracked_input(session, &permit, self.live_os)?;
                input.with_modifiers(modifiers.clone(), |input| {
                    target
                        .as_ref()
                        .is_none_or(|target| input.move_pointer(target.point))
                        && input.port.scroll(*delta_x, *delta_y)
                })
            }
            Operation::Type(text) => {
                self.type_text(&req.tab_id, &permit, text, TYPING_LIMIT, meanwhile)?;
                true
            }
            #[cfg(not(target_os = "linux"))]
            Operation::Fill { .. } => return Err(action::unavailable()),
            #[cfg(target_os = "linux")]
            Operation::Fill { target, text } => {
                let session = (&*req.tab_id, &permit);
                let target = (element.as_ref(), target.point);
                filled = Some(self.fill(session, place, target, text, meanwhile)?);
                true
            }
            Operation::ClipboardWrite(text) => {
                let input = tracked_input(session, &permit, self.live_os)?;
                input.port.write_clipboard(text)
            }
            Operation::Menu(path) => {
                if !self.live_os {
                    return Err(action::unavailable());
                }
                let window = applications(&windows)
                    .find(|window| window.info.focused)
                    .ok_or_else(no_application)?;
                let bus = session.accessibility_bus()?;
                let poll = &mut || meanwhile.poll(self);
                let selected = bus.select_menu_item(&permit, (&windows, window), path, poll);
                menu_result(&permit, path, selected)?;
                true
            }
            Operation::App {
                verb: AppVerb::Open,
                app,
            } => {
                if !x11_live::is_desktop_app_id(app) {
                    return Err(BackendError::invalid_argument(
                        "give a registered Linux desktop application ID",
                    ));
                }
                if !self.live_os {
                    return Err(action::unavailable());
                }
                last_line = self.open_application(&req.tab_id, &permit, app, meanwhile)?;
                true
            }
            Operation::App {
                verb: verb @ (AppVerb::Focus | AppVerb::Quit),
                app,
            } => {
                let target = find_window(&windows, |window| {
                    window.app_id.eq_ignore_ascii_case(app)
                        || window.app_name.eq_ignore_ascii_case(app)
                        || app.parse::<i32>() == Ok(window.pid)
                })?;
                if *verb == AppVerb::Focus {
                    session.control_window(&permit, target, WindowChange::Focus)
                } else {
                    target.pid > 0
                        && applications(&windows)
                            .map(|window| &window.info)
                            .filter(|window| window.pid == target.pid)
                            .all(|window| {
                                session.control_window(&permit, window, WindowChange::Close)
                            })
                }
            }
            Operation::Run(command) => {
                if !self.live_os {
                    return Err(action::unavailable());
                }
                last_line = self.run_program(&req.tab_id, &permit, command, meanwhile)?;
                true
            }
            Operation::Window { id, change } => {
                let target = find_window(&windows, |window| window.window_id == *id)?;
                session.control_window(&permit, target, *change)
            }
        };
        action::require_dispatched(&permit, dispatched)?;

        let is_authorized = self
            .require_authorized(&req.tab_id, req.session_generation)
            .is_ok();
        let mut effect = match before_frame.filter(|_| is_authorized) {
            Some(before) => {
                let receiver = match operation.last_target() {
                    Some(target) => topmost_at(&windows, target.point),
                    None => windows
                        .iter()
                        .find(|window| window.visible && window.info.focused),
                };
                let receiver = receiver.map(|window| &*window.info.window_id);
                self.action_effect(&req.tab_id, before, &display, receiver, meanwhile)
            }
            None => action_diff(None, None, &display),
        };
        // The Worker asks for the effect of a long text only with its last part.
        let has_unconfirmed_order = matches!(operation, Operation::Type(_))
            && req.verify_effect
            && self
                .sessions
                .get_mut(&req.tab_id)
                .and_then(|session| session.x11.as_mut())
                .is_some_and(X11SessionState::take_unconfirmed_order);
        if has_unconfirmed_order {
            effect.status = ComputerActionEffectStatus::Unverified as i32;
            effect.error_message = UNCONFIRMED_ORDER.into();
        }
        // Chromium can publish the new text on AT-SPI after it accepts the input.
        // Verify the field after the picture comparison, as on macOS and Windows.
        #[cfg(target_os = "linux")]
        if let Some((filled, bus)) = filled {
            let mut desktop = action_desktop::ActionDesktop {
                backend: self,
                tab_id: &req.tab_id,
                bus,
                windows: &windows,
                display: &area,
                meanwhile,
            };
            let (text, shown) = super::target::filled_text(&mut desktop, &permit, filled);
            effect = action::filled_effect(effect, &text, &shown);
        }
        if let Some(line) = last_line {
            effect.error_message =
                format!("The program ended without a new window. Its last message: {line}");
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
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return Ok(ReleaseHeldInputsResponse {
                held_inputs_released: true,
            });
        };
        session.core.check_generation(session_generation)?;
        session.release_inputs(&mut self.portal);
        Ok(ReleaseHeldInputsResponse {
            held_inputs_released: session.held.lock().is_empty(),
        })
    }

    fn update_overlay(&mut self, req: UpdateOverlayRequest) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            if session.core.check(req.session_generation).is_err() {
                return Ok(());
            }
            if let Some(hud) = &mut session.hud {
                hud.apply(&req);
            }
            let events = &mut self.events;
            if session.core.set_private_entry(events, req.private_entry) {
                session.end_other_media();
            }
        }
        Ok(())
    }

    fn decode_recording_frames(
        &self,
        req: DecodeRecordingFramesRequest,
    ) -> Result<Job<DecodeRecordingFramesResponse>, BackendError> {
        if req.mp4_path.is_empty() || req.start_offset_ms < 0 || req.target_fps < 0 {
            return Err(BackendError::invalid_argument(
                "mp4_path must be non-empty and start_offset_ms/target_fps non-negative",
            ));
        }
        let codecs = self.codecs.clone();
        Ok(Box::new(move |deadline| {
            let frames = codecs
                .decode_recording(
                    &req.mp4_path,
                    req.start_offset_ms,
                    req.max_frames,
                    req.target_fps,
                    deadline,
                )
                .map_err(BackendError::unavailable)?;
            // Playback asks for a page after the last picture to learn that the recording ends.
            if frames.is_empty() && req.target_fps == 0 {
                return Err(BackendError::not_found(format!(
                    "no decodable frame at offset_ms={} in {}",
                    req.start_offset_ms, req.mp4_path
                )));
            }
            Ok(DecodeRecordingFramesResponse { frames })
        }))
    }

    fn drain_events(&mut self) -> Vec<BackendEvent> {
        #[cfg(target_os = "linux")]
        self.events.extend(self.portal.drain_token_events());
        std::mem::take(&mut self.events)
    }

    /// Checks the stop shortcut and the authority of every session, and then sends the media of
    /// the authorized ones.
    fn poll(&mut self, media_ready: bool) -> Vec<BackendEvent> {
        self.pause_stopped();
        self.poll_authority();
        #[cfg(target_os = "linux")]
        if self.live_os {
            let is_watched = self.sessions.values().any(LinuxSession::needs_display);
            self.display_power.set_watched(is_watched);
        }
        #[cfg(target_os = "linux")]
        for hud in self
            .sessions
            .values_mut()
            .filter_map(|session| session.hud.as_mut())
        {
            hud.poll();
        }
        if self.live_os && media_ready {
            let tab_ids: Vec<String> = self.sessions.keys().cloned().collect();
            for tab_id in tab_ids {
                self.poll_media(&tab_id);
            }
        } else if !media_ready {
            #[cfg(target_os = "linux")]
            for session in self.sessions.values_mut() {
                session.discard_audio();
            }
        }
        self.drain_events()
    }

    fn shutdown(&mut self) {
        let sessions = std::mem::take(&mut self.sessions).into_values();
        let desktops: Vec<_> = sessions
            .filter_map(|session| session.leave_desktop(&mut self.portal))
            .collect();
        // At the same time, because the companion has one time limit for its complete end, and the
        // programs of each desktop can use some of it.
        std::thread::scope(|scope| {
            for desktop in desktops {
                scope.spawn(move || drop(desktop));
            }
        });
        let _ = self.portal.teardown();
        self.transcoders.clear();
        #[cfg(target_os = "linux")]
        self.display_power.set_watched(false);
    }
}

/// The parts of `poll`.
impl LinuxBackend {
    /// Checks the authority over every desktop, also while media production is paused. A
    /// session that lost it stops, and offers a handback when the authority returns.
    fn poll_authority(&mut self) {
        let tab_ids: Vec<String> = self.sessions.keys().cloned().collect();
        for tab_id in tab_ids {
            let Some(session) = self.sessions.get_mut(&tab_id) else {
                continue;
            };
            let state = if session.mode == ComputerSessionMode::Virtual {
                session.virtual_authority(self.live_os)
            } else {
                self.physical_authority(&self.sessions[&tab_id])
            };
            let Some(session) = self.sessions.get_mut(&tab_id) else {
                continue;
            };
            // An input whose release failed must go up, also in an active session.
            session.release_overdue_inputs(&mut self.portal);
            session.follow(state, &mut self.portal, &mut self.events);
        }
    }

    /// Sends the audio, the cursor and the pictures of one authorized session.
    fn poll_media(&mut self, tab_id: &str) {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        #[cfg(target_os = "linux")]
        session.poll_audio(&mut self.events);
        let Some(permit) = session.core.authorize_media() else {
            return;
        };
        session.poll_cursor(&permit, &self.portal, &mut self.events);
        let pictures = session.poll_pictures(permit, &self.portal, &self.codecs, &mut self.events);
        if let Err(error) = pictures {
            // A virtual desktop that ended or changed gives no usable window list also.
            let ended = (session.mode == ComputerSessionMode::Virtual)
                .then(|| session.ended_desktop())
                .flatten();
            session.pause(
                &mut self.portal,
                &mut self.events,
                ComputerBlockedReason::SessionAuthorityLost,
                ended.unwrap_or(&error.message),
            );
        }
    }
}

/// Reports whether the viewer of this configuration can decode a codec of this backend.
fn has_live_codec(config: &MediaStreamConfig) -> bool {
    crate::flow::live_codec(Some(config), LIVE_CODECS) != MediaCodec::Unspecified
}

impl LinuxSession {
    #[cfg(target_os = "linux")]
    fn poll_audio(&mut self, events: &mut Vec<BackendEvent>) {
        let is_wanted = self.mode == ComputerSessionMode::Physical
            && self.audio_enabled
            && self.core.viewer_has_size();
        let Some(permit) = self.core.authorize_sound().filter(|_| is_wanted) else {
            self.end_sound();
            return;
        };
        if !self.tried_desktop_audio {
            self.tried_desktop_audio = true;
            self.desktop_audio = audio::DesktopAudio::start().ok();
        }
        let Some(capture) = self.desktop_audio.as_mut() else {
            return;
        };
        match capture.drain(&permit) {
            Ok(packets) => {
                for sound in packets {
                    let packet = media_packet::Packet::Audio(sound);
                    self.core.emit(events, false, packet);
                }
            }
            Err(_) => self.desktop_audio = None,
        }
    }

    /// Reads the sound that nobody can take now. The program stays, because a new one would lose
    /// more sound than a short wait of the transport.
    #[cfg(target_os = "linux")]
    fn discard_audio(&mut self) {
        let has_ended = self
            .desktop_audio
            .as_mut()
            .is_some_and(|audio| audio.discard().is_err());
        if has_ended {
            self.desktop_audio = None;
            self.tried_desktop_audio = false;
        }
    }

    fn poll_cursor(
        &mut self,
        permit: &CapturePermit,
        portal: &WaylandPortalState,
        events: &mut Vec<BackendEvent>,
    ) {
        if !self.core.viewer_has_size() || !self.separate_cursor || self.core.is_private() {
            return;
        }
        let cursor = match (&mut self.x11, &self.isolated) {
            (Some(x11), _) => x11.take_cursor_update(permit),
            // The headless output of Sway has no pointer of its own, so Sway draws the pointer into
            // each picture. A second one would cover the real shape.
            (None, Some(_)) => None,
            (None, None) => portal.take_latest_cursor_update(permit),
        };
        let Some(mut cursor) = cursor else { return };
        if !cursor.rgba.is_empty() {
            let (id, needs_bitmap) = self.core.flow.register_cursor_shape(
                cursor.width as u32,
                cursor.height as u32,
                &cursor.rgba,
            );
            cursor.cursor_id = id;
            if !needs_bitmap {
                cursor.rgba.clear();
            }
        }
        let packet = media_packet::Packet::Cursor(cursor);
        self.core.emit(events, false, packet);
    }

    /// Captures the desktop when a consumer needs a picture, and encodes it for each of them.
    ///
    /// An error has the meaning of `capture`. The caller stops the session.
    fn poll_pictures(
        &mut self,
        permit: CapturePermit,
        portal: &WaylandPortalState,
        codecs: &encode::H264Codecs,
        events: &mut Vec<BackendEvent>,
    ) -> Result<(), BackendError> {
        let has_viewer = self.core.viewer_has_size() && has_live_codec(&self.live_config);
        let has_low_viewer = self
            .low_stream
            .as_ref()
            .is_some_and(|low| has_live_codec(&low.config))
            && !self.core.is_private();
        let is_recording = self.recording.is_some();
        if !has_viewer && !has_low_viewer && !is_recording {
            // Nobody follows the changes now, so the next consumer needs a picture.
            self.waiting = WaitingConsumers::ALL;
            return Ok(());
        }

        let now = Instant::now();
        self.take_damage();
        // The flow control keeps a picture that must wait.
        let mut need = |has_viewer, low_tier, is_waiting: &mut bool| {
            if has_viewer {
                let is_changed = std::mem::take(is_waiting);
                self.core.tier_need(low_tier, is_changed, now)
            } else {
                TierNeed::default()
            }
        };
        let high = need(has_viewer, false, &mut self.waiting.live);
        let low = need(has_low_viewer, true, &mut self.waiting.low);
        let records = is_recording
            && self.waiting.recording
            && self
                .recording
                .as_mut()
                .is_some_and(|recording| recording.pace.takes(now));
        if [high, low] == [TierNeed::default(); 2] && !records {
            return Ok(());
        }

        let display = select_linux_display(self, "")?.clone();
        let tiers = [(false, high), (true, low)];
        let Some(frame) = self.capture(permit, portal, &display)? else {
            for (low_tier, need) in tiers {
                if let Some((flow, keyframe)) = self.core.flow_of(low_tier).zip(need.frame) {
                    flow.encode_failed(keyframe, now);
                }
            }
            return Ok(());
        };
        let picture = CapturedPicture {
            frame: &frame,
            display: &display,
            captured: now,
            captured_unix_us: crate::backend::unix_time_us(),
        };
        for (low_tier, need) in tiers {
            if let Some(keyframe) = need.frame {
                self.send_live_picture(&picture, low_tier, keyframe, codecs, events);
            }
        }
        let RgbaFrame {
            width,
            height,
            ref rgba,
        } = frame;
        if high.still_patch {
            let encode = |quality| encode_still(rgba, (width, height), quality);
            self.core.emit_still_patch(events, false, now, encode);
        }
        if let Some(tier) = self.low_stream.as_ref().filter(|_| low.still_patch) {
            let size = crate::flow::stream_dimensions(width, height, &tier.config);
            let pixels = resized(rgba, (width, height), size);
            let encode = |quality| encode_still(&pixels, size, quality);
            self.core.emit_still_patch(events, true, now, encode);
        }
        if records {
            self.waiting.recording = false;
            self.record_picture(&picture, events);
        }
        Ok(())
    }

    /// Encodes a picture for one tier of the live stream.
    fn send_live_picture(
        &mut self,
        picture: &CapturedPicture<'_>,
        low_tier: bool,
        keyframe: bool,
        codecs: &encode::H264Codecs,
        events: &mut Vec<BackendEvent>,
    ) {
        let RgbaFrame {
            width: w,
            height: h,
            ref rgba,
        } = *picture.frame;
        let target_bitrate_kbps = if low_tier {
            LOW_TIER_KBPS
        } else {
            self.target_bitrate_kbps
        };
        let (config, encoder) = if low_tier {
            let Some(low) = &mut self.low_stream else {
                return;
            };
            (&low.config, &mut low.encoder)
        } else {
            (&self.live_config, &mut self.live_h264)
        };
        let Some(flow) = self.core.flow_of(low_tier) else {
            return;
        };
        let codec = crate::flow::live_codec(Some(config), LIVE_CODECS);
        let (encode_width, encode_height) = crate::flow::stream_dimensions(w, h, config);
        let pixels = resized(rgba, (w, h), (encode_width, encode_height));
        let h264 = if codec == MediaCodec::H264 {
            let bitrate = flow.live_bitrate(target_bitrate_kbps);
            // The flow control selects the pictures, so the encoder needs only the highest rate.
            let encoder =
                encoder.get_or_insert_with(|| codecs.encoder(highest_frame_rate(config), bitrate));
            encoder.set_bitrate(bitrate);
            encoder
                .encode_frame(
                    &pixels,
                    encode_width as usize,
                    encode_height as usize,
                    keyframe,
                )
                .ok()
        } else {
            None
        };
        let permits_jpeg =
            crate::flow::live_codec(Some(config), &[MediaCodec::Jpeg]) == MediaCodec::Jpeg;
        let frame = if h264.is_none() && permits_jpeg {
            encode_rgba_to_jpeg(&pixels, encode_width, encode_height, flow.jpeg_quality())
                .ok()
                .map(|data| jpeg_frame(data, encode_width, encode_height))
        } else {
            h264
        };
        let Some(video) = frame else {
            flow.encode_failed(keyframe, Instant::now());
            return;
        };
        let video = MediaVideoFrame {
            captured_unix_us: picture.captured_unix_us,
            ..video
        };
        self.core
            .emit_video(events, low_tier, picture.display, video);
    }

    /// Encodes a picture for the recording. Each keyframe, and each picture on a host without an
    /// encoder, also gives a JPEG picture.
    fn record_picture(&mut self, picture: &CapturedPicture<'_>, events: &mut Vec<BackendEvent>) {
        let Some(recording) = &mut self.recording else {
            return;
        };
        let own_size = (picture.frame.width, picture.frame.height);
        let (width, height) = *recording
            .size
            .get_or_insert_with(|| crate::flow::encoded_dimensions(own_size.0, own_size.1));
        let rgba = &fitted(&picture.frame.rgba, own_size, (width, height));
        recording.last_seq += 1;
        let force_keyframe = recording.keyframes.is_due(picture.captured);
        let video = recording
            .encoder
            .encode_frame(rgba, width as usize, height as usize, force_keyframe)
            .ok()
            .map(|video| MediaVideoFrame {
                seq: recording.last_seq,
                captured_unix_us: picture.captured_unix_us,
                ..video
            });
        let still_jpeg = if video.as_ref().is_none_or(|video| video.keyframe) {
            recording.keyframes.sent(picture.captured);
            encode_rgba_to_jpeg(rgba, width, height, 82).unwrap_or_default()
        } else {
            Vec::new()
        };
        if video.is_none() && still_jpeg.is_empty() {
            return;
        }
        let picture = RecordedPicture {
            captured_unix_us: picture.captured_unix_us,
            video,
            still_jpeg,
        };
        self.core.emit_recording(events, &recording.id, picture);
    }
}

/// A picture for the encoders.
struct CapturedPicture<'a> {
    frame: &'a RgbaFrame,
    display: &'a ComputerDisplay,
    captured: Instant,
    captured_unix_us: i64,
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::inspect::samples::{self as replies, query};
    use crate::platform::action::samples::{self, at, by_ref, chord, key};
    use crate::proto::leapmux::v1::{ComputerAction, RpcErrorReason};
    use crate::runner::samples::{serve, Served as _};

    const SHIFT: KeyCode = KeyCode {
        x11: 0,
        symbol: keys::SHIFT,
    };

    thread_local! {
        /// The inputs that the sessions of this test released.
        static RELEASED: std::cell::RefCell<Vec<String>> = const { std::cell::RefCell::new(Vec::new()) };
        /// The inputs that the sessions of this test sent to a desktop without a server.
        static SENT: std::cell::RefCell<Vec<String>> = const { std::cell::RefCell::new(Vec::new()) };
    }

    pub(super) fn log_input(input: &str) {
        SENT.with_borrow_mut(|log| log.push(input.into()));
    }

    fn sent() -> Vec<String> {
        SENT.take()
    }

    pub(super) fn log_release(input: HeldInput<'_, KeyCode>) {
        let name = match input {
            HeldInput::Key(name, _) => name.into(),
            HeldInput::Button(button, _) => format!("{button:?}"),
        };
        RELEASED.with_borrow_mut(|log| log.push(name));
    }

    fn released() -> Vec<String> {
        RELEASED.take()
    }

    #[cfg(target_os = "linux")]
    pub(super) struct XvfbBackendFixture(pub(super) LinuxBackend);

    #[cfg(target_os = "linux")]
    impl Drop for XvfbBackendFixture {
        fn drop(&mut self) {
            self.0.shutdown();
        }
    }

    #[cfg(target_os = "linux")]
    pub(super) fn xvfb_backend_for_test(
        config: Option<MediaStreamConfig>,
    ) -> Option<XvfbBackendFixture> {
        test_requirements::program("Xvfb")?;
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        add_virtual_desktop(&mut backend, "isolated");
        if config.is_some() {
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: "isolated".into(),
                    session_generation: 1,
                    stream_config: config,
                    ..Default::default()
                })
                .unwrap();
        }
        backend.live_os = true;
        Some(XvfbBackendFixture(backend))
    }

    /// Starts a session on an X server of its own.
    #[cfg(target_os = "linux")]
    pub(super) fn add_virtual_desktop(backend: &mut LinuxBackend, tab_id: &str) {
        let xvfb = test_requirements::program("Xvfb").unwrap();
        let dir = std::env::current_dir().unwrap().join("target");
        std::fs::create_dir_all(&dir).unwrap();
        let live_os = std::mem::replace(&mut backend.live_os, false);
        backend
            .start_session(StartSessionRequest {
                tab_id: tab_id.into(),
                mode: ComputerSessionMode::Virtual as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        backend.live_os = live_os;
        let compositor = IsolatedDesktopInstance::spawn_private(
            tab_id,
            &dir,
            VirtualCompositorKind::Xvfb,
            xvfb,
            128,
            96,
        )
        .expect("spawn test Xvfb");
        let session = backend.sessions.get_mut(tab_id).unwrap();
        let display = compositor.virtual_display();
        session.x11 = Some(
            X11SessionState::open(&display.display_id, compositor.x11_server().as_ref()).unwrap(),
        );
        session.active_display_id.clone_from(&display.display_id);
        session.displays = vec![display];
        session.isolated = Some(compositor);
    }

    #[test]
    fn only_a_watched_desktop_of_the_user_needs_its_display() {
        let viewer = MediaStreamConfig {
            max_width: 640,
            max_height: 480,
            supported_codecs: vec![MediaCodec::H264 as i32],
            ..Default::default()
        };
        for (mode, is_expected) in [
            (ComputerSessionMode::Physical, true),
            (ComputerSessionMode::Virtual, false),
        ] {
            let mut backend =
                LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
            backend
                .start_session(StartSessionRequest {
                    tab_id: "t".into(),
                    mode: mode as i32,
                    session_generation: 1,
                    ..Default::default()
                })
                .unwrap();
            assert!(!backend.sessions["t"].needs_display(), "nobody watches");
            backend
                .start_recording_encoder(StartRecordingEncoderRequest {
                    tab_id: "t".into(),
                    session_generation: 1,
                    recording_id: "rec".into(),
                    ..Default::default()
                })
                .unwrap();
            assert_eq!(backend.sessions["t"].needs_display(), is_expected);
            backend
                .stop_recording_encoder(StopRecordingEncoderRequest {
                    tab_id: "t".into(),
                    recording_id: "rec".into(),
                })
                .unwrap();
            for (config, low_tier, is_watched) in [
                (None, None, false),
                (None, Some(viewer.clone()), true),
                (Some(viewer.clone()), None, true),
            ] {
                backend
                    .update_stream_config(UpdateStreamConfigRequest {
                        tab_id: "t".into(),
                        session_generation: 1,
                        stream_config: config.or_else(|| Some(MediaStreamConfig::default())),
                        low_tier_config: low_tier,
                        ..Default::default()
                    })
                    .unwrap();
                let needs_display = backend.sessions["t"].needs_display();
                assert_eq!(needs_display, is_expected && is_watched, "{mode:?}");
            }
            // Another user has the screen.
            backend.authority_override = Some(LinuxAuthoritySnapshot {
                screen_owner: ScreenOwner::AnotherLogin,
                ..Default::default()
            });
            backend.poll(true);
            assert!(!backend.sessions["t"].needs_display());
        }
    }

    #[test]
    fn a_low_tier_after_private_entry_continues_its_sequence() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "tab".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        let configure = |backend: &mut LinuxBackend| {
            let viewer = |max_width, max_height| MediaStreamConfig {
                max_width,
                max_height,
                ..Default::default()
            };
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: "tab".into(),
                    session_generation: 1,
                    stream_config: Some(viewer(1280, 720)),
                    low_tier_config: Some(viewer(640, 360)),
                    ..Default::default()
                })
                .unwrap();
        };
        let next_low_seq = |backend: &mut LinuxBackend| {
            let session = backend.sessions.get_mut("tab").unwrap();
            assert!(session.low_stream.is_some());
            session.core.flow_of(true).unwrap().commit_encoded_frame()
        };
        configure(&mut backend);
        assert_eq!(
            [next_low_seq(&mut backend), next_low_seq(&mut backend)],
            [1, 2]
        );
        for private_entry in [true, false] {
            backend
                .update_overlay(UpdateOverlayRequest {
                    tab_id: "tab".into(),
                    session_generation: 1,
                    private_entry,
                    ..Default::default()
                })
                .unwrap();
            assert!(backend.sessions["tab"].low_stream.is_none());
        }
        configure(&mut backend);
        assert_eq!(next_low_seq(&mut backend), 3);
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn isolated_private_entry_emits_only_primary_video() {
        let config = MediaStreamConfig {
            max_width: 128,
            max_height: 96,
            supported_codecs: vec![MediaCodec::Jpeg as i32],
            enable_audio: true,
            separate_cursor: true,
            enable_still_patches: true,
            ..Default::default()
        };
        let Some(mut fixture) = xvfb_backend_for_test(Some(config.clone())) else {
            return;
        };
        let backend = &mut fixture.0;
        backend
            .update_stream_config(UpdateStreamConfigRequest {
                tab_id: "isolated".into(),
                session_generation: 1,
                stream_config: Some(config.clone()),
                low_tier_config: Some(config),
                ..Default::default()
            })
            .unwrap();
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "isolated".into(),
                session_generation: 1,
                private_entry: true,
                ..Default::default()
            })
            .unwrap();
        assert!(backend.poll(false).is_empty());
        let packets = backend.poll(true);
        assert!(
            !packets.is_empty(),
            "the private viewer receives live video"
        );
        assert!(packets.iter().all(|event| matches!(
            event,
            BackendEvent::MediaPacket(packet)
                if !packet.low_tier
                    && matches!(
                        packet.packet.as_ref().and_then(|packet| packet.packet.as_ref()),
                        Some(media_packet::Packet::Video(video)) if !video.data.is_empty()
                    )
        )));
        let inspect = backend.inspected(InspectRequest {
            tab_id: "isolated".into(),
            session_generation: 1,
            req: Some(replies::request(query("screenshot", "", false))),
        });
        assert_eq!(
            inspect.unwrap_err().reason,
            RpcErrorReason::ComputerHostPaused
        );
        let action = backend
            .executed(ExecuteActionRequest {
                tab_id: "isolated".into(),
                session_generation: 1,
                action: Some(samples::action("move", at(0.0, 0.0))),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(
            action.effect.unwrap().status,
            crate::proto::leapmux::v1::ComputerActionEffectStatus::Unverified as i32
        );
        assert!(backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "isolated".into(),
                session_generation: 1,
                recording_id: "refused".into(),
                ..Default::default()
            })
            .is_err());
    }

    #[test]
    fn a_recording_keeps_the_size_of_its_first_picture() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "sizes".into(),
                mode: ComputerSessionMode::Virtual as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        let record = |backend: &mut LinuxBackend, width, height| {
            let session = backend.sessions.get_mut("sizes").unwrap();
            // Each picture is a keyframe, so each one has a still.
            if let Some(recording) = &mut session.recording {
                recording.keyframes.request();
            }
            let mut events = Vec::new();
            let picture = CapturedPicture {
                frame: &RgbaFrame::solid(width, height, [255; 4]),
                display: &ComputerDisplay::default(),
                captured: Instant::now(),
                captured_unix_us: 1,
            };
            session.record_picture(&picture, &mut events);
            let [BackendEvent::RecordingChunk(chunk)] = &events[..] else {
                panic!("{events:?}");
            };
            let (rgba, width, height) =
                crate::platform::media::decode_jpeg_to_rgba(&chunk.still_image).unwrap();
            ((width, height), rgba[0] > 200)
        };
        let start = |backend: &mut LinuxBackend| {
            backend.start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "sizes".into(),
                session_generation: 1,
                recording_id: "rec".into(),
                ..Default::default()
            })
        };
        start(&mut backend).unwrap();
        assert_eq!(record(&mut backend, 64, 32), ((64, 32), true));
        // A display with another shape leaves black bars, and one with the same shape does not.
        assert_eq!(record(&mut backend, 32, 64), ((64, 32), false));
        assert_eq!(record(&mut backend, 128, 64), ((64, 32), true));
        // The next recording has a size of its own.
        start(&mut backend).unwrap();
        assert_eq!(record(&mut backend, 32, 64), ((32, 64), true));
        // No encoder takes the pixels of a 5K display.
        start(&mut backend).unwrap();
        assert_eq!(record(&mut backend, 5120, 40), ((4096, 32), true));
    }

    #[test]
    fn a_larger_picture_gets_more_data() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "4k", ComputerSessionMode::Physical, 1);
        let display = &mut backend.sessions.get_mut("4k").unwrap().displays[0];
        (display.physical_width, display.physical_height) = (3840, 2160);
        // A view of 960x540 points, and one of the complete display.
        for (max_width, max_height, expected) in [(961, 540, 3_600), (1920, 1080, 7_200)] {
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: "4k".into(),
                    session_generation: 1,
                    stream_config: Some(MediaStreamConfig {
                        max_width,
                        max_height,
                        device_pixel_ratio: 2.0,
                        max_fps: 30,
                        ..Default::default()
                    }),
                    ..Default::default()
                })
                .unwrap();
            assert_eq!(backend.sessions["4k"].target_bitrate_kbps, expected);
        }
    }

    #[test]
    fn a_large_view_of_a_large_display_gets_no_larger_picture_than_an_encoder_accepts() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "large", ComputerSessionMode::Physical, 1);
        backend
            .update_stream_config(UpdateStreamConfigRequest {
                tab_id: "large".into(),
                session_generation: 1,
                stream_config: Some(MediaStreamConfig {
                    max_width: 3000,
                    max_height: 2000,
                    device_pixel_ratio: 2.0,
                    supported_codecs: vec![MediaCodec::Jpeg as i32],
                    ..Default::default()
                }),
                ..Default::default()
            })
            .unwrap();
        let session = backend.sessions.get_mut("large").unwrap();
        let picture = CapturedPicture {
            frame: &RgbaFrame::solid(5120, 40, [255; 4]),
            display: &ComputerDisplay::default(),
            captured: Instant::now(),
            captured_unix_us: 1,
        };
        let mut events = Vec::new();
        session.send_live_picture(&picture, false, true, &backend.codecs, &mut events);
        let [BackendEvent::MediaPacket(event)] = &events[..] else {
            panic!("{events:?}");
        };
        let packet = event.packet.as_ref().unwrap().packet.as_ref().unwrap();
        let media_packet::Packet::Video(frame) = packet else {
            panic!("{packet:?}");
        };
        assert_eq!((frame.encoded_width, frame.encoded_height), (4096, 32));
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn action_dispatch_headless_sway_accepts_scroll_and_drag() {
        use crate::proto::leapmux::v1::ComputerMouseButton;

        let Some(sway) = test_requirements::program("sway") else {
            return;
        };
        let fixture = tempfile::tempdir().expect("create a private fixture directory");
        let instance = IsolatedDesktopInstance::spawn_private(
            "dispatch",
            fixture.path(),
            VirtualCompositorKind::SwayHeadless,
            sway,
            800,
            600,
        )
        .expect("start Sway in the private fixture directory");
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "dispatch".into(),
                mode: ComputerSessionMode::Virtual as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        let session = backend.sessions.get_mut("dispatch").unwrap();
        session.displays = vec![instance.virtual_display()];
        session
            .active_display_id
            .clone_from(&session.displays[0].display_id);
        session.core.set_private_entry(&mut Vec::new(), true);
        session.isolated = Some(instance);
        backend.live_os = true;

        let drag = |button| {
            let action = samples::drag(at(100.0, 200.0), at(300.0, 240.0));
            samples::with_button(action, button)
        };
        for action in [
            samples::scroll(at(100.0, 200.0), (40.0, -80.0)),
            drag(ComputerMouseButton::Middle),
            drag(ComputerMouseButton::Right),
        ] {
            backend
                .executed(ExecuteActionRequest {
                    tab_id: "dispatch".into(),
                    session_generation: 1,
                    action: Some(action),
                    ..Default::default()
                })
                .unwrap();
        }
        assert!(backend.sessions["dispatch"].held.lock().is_empty());
    }

    #[test]
    fn an_action_without_a_content_sends_no_input() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "dispatch".into(),
                mode: crate::proto::leapmux::v1::ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        let result = backend.executed(ExecuteActionRequest {
            tab_id: "dispatch".into(),
            session_generation: 1,
            action: Some(ComputerAction::default()),
            ..Default::default()
        });
        assert_eq!(result.unwrap_err().code, 3);
        assert_eq!(sent(), [] as [&str; 0]);
    }

    #[test]
    fn action_dispatch_virtual_scroll_without_axis_injection_returns_error() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "dispatch".into(),
                mode: ComputerSessionMode::Virtual as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        // Enter the native dispatch path with no compositor, X11 connection, or portal.
        backend.live_os = true;
        let result = backend.executed(ExecuteActionRequest {
            tab_id: "dispatch".into(),
            session_generation: 1,
            action: Some(samples::scroll(None, (40.0, -80.0))),
            ..Default::default()
        });
        assert_eq!(
            result.unwrap_err().reason,
            RpcErrorReason::ComputerUnavailable
        );
        assert_eq!(sent(), [] as [&str; 0]);
    }

    #[test]
    fn native_regression_stale_overlay_cannot_change_session_or_policy() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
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
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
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
        let recording = |backend: &LinuxBackend| {
            let recording = backend.sessions["test-tab"].recording.as_ref();
            recording.map(|recording| recording.id.clone())
        };
        assert_eq!(recording(&backend).as_deref(), Some("new-recording"));
        backend
            .stop_recording_encoder(StopRecordingEncoderRequest {
                tab_id: "test-tab".into(),
                recording_id: "new-recording".into(),
            })
            .unwrap();
        assert_eq!(recording(&backend), None);
    }

    #[test]
    fn native_regression_feedback_rejects_stale_generation() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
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
    fn wayland_physical_availability_stays_blocked_with_xwayland_and_virtual_support() {
        for (session_type, wayland_display) in [(None, true), (Some("wayland"), false)] {
            let desktop =
                PhysicalDesktop::from_environment(session_type, wayland_display, Some(":0"));
            let mut availability = ComputerAvailability {
                virtual_mode_available: true,
                ..Default::default()
            };
            desktop.apply_availability(true, &mut availability);
            assert_eq!(
                availability.physical_unavailable_reason,
                PHYSICAL_WAYLAND_UNAVAILABLE
            );
            assert!(availability.linux_input_setup.is_none());
            assert!(!availability.screen_recording_granted);
            assert!(!availability.accessibility_granted);
            assert!(availability.virtual_mode_available);
            assert_eq!(availability.diagnostics, [] as [String; 0]);
        }
        let desktop = PhysicalDesktop::from_environment(Some("x11"), false, Some(":1"));
        let reason = |desktop: &PhysicalDesktop, reads_keyboard| {
            let mut availability = ComputerAvailability::default();
            desktop.apply_availability(reads_keyboard, &mut availability);
            assert_eq!(
                availability.linux_input_setup.is_some(),
                matches!(desktop, PhysicalDesktop::LocalX11) && !reads_keyboard
            );
            availability.physical_unavailable_reason
        };
        assert_eq!(reason(&desktop, true), "");
        assert!(reason(&desktop, false).contains("keyboard"));
        let closed = PhysicalDesktop::Unavailable("The display is closed".into());
        assert_eq!(reason(&closed, true), "The display is closed");
    }

    #[test]
    fn a_display_of_a_wayland_desktop_is_refused_without_its_environment() {
        // A Worker that a service or an SSH session starts can have only `DISPLAY`.
        let desktop = PhysicalDesktop::from_environment(None, false, Some(":0"));
        assert_eq!(desktop, PhysicalDesktop::LocalX11);
        let with_display = |display| {
            PhysicalDesktop::with_display(display, |display: &&str| *display == "xwayland")
        };
        assert_eq!(
            with_display(Ok("xwayland")),
            (PhysicalDesktop::Wayland, None)
        );
        assert_eq!(
            with_display(Ok("xorg")),
            (PhysicalDesktop::LocalX11, Some("xorg"))
        );
        assert_eq!(
            with_display(Err("The display is closed".into())),
            (
                PhysicalDesktop::Unavailable("The display is closed".into()),
                None
            )
        );
    }

    fn start(backend: &mut LinuxBackend, tab_id: &str, mode: ComputerSessionMode, generation: u64) {
        backend
            .start_session(StartSessionRequest {
                tab_id: tab_id.into(),
                mode: mode as i32,
                session_generation: generation,
                ..Default::default()
            })
            .unwrap();
    }

    #[test]
    fn a_virtual_session_never_changes_the_indicator_of_the_physical_one() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "physical".into(),
                session_generation: 1,
                active_control: true,
                ..Default::default()
            })
            .unwrap();
        let is_visible = |backend: &LinuxBackend| {
            backend.sessions["physical"]
                .hud
                .as_ref()
                .is_some_and(LinuxHudOverlay::is_visible)
        };
        assert!(is_visible(&backend));
        assert!(backend.sessions["virtual"].hud.is_none());
        let session = backend.sessions.get_mut("virtual").unwrap();
        session.pause(
            &mut backend.portal,
            &mut Vec::new(),
            ComputerBlockedReason::SessionAuthorityLost,
            "The desktop did not answer",
        );
        assert!(is_visible(&backend));
        backend
            .stop_session(StopSessionRequest {
                tab_id: "virtual".into(),
                session_generation: 1,
            })
            .unwrap();
        assert!(is_visible(&backend));

        backend.authority_override = Some(LinuxAuthoritySnapshot {
            screen_owner: ScreenOwner::AnotherLogin,
            ..Default::default()
        });
        assert_eq!(backend.poll(false).len(), 1);
        assert!(!is_visible(&backend));
    }

    #[test]
    fn a_desktop_of_another_user_starts_no_physical_session() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot {
            screen_owner: ScreenOwner::AnotherLogin,
            ..Default::default()
        });
        let error = backend
            .start_session(StartSessionRequest {
                tab_id: "physical".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerAwaitingHandback);
        assert!(backend.sessions.is_empty());
    }

    #[test]
    fn a_paused_session_releases_an_input_that_stayed_down() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        backend.authority_override = Some(LinuxAuthoritySnapshot {
            screen_owner: ScreenOwner::AnotherLogin,
            ..Default::default()
        });
        assert_eq!(backend.poll(false).len(), 1);
        // The release during the pause failed.
        {
            let mut held = backend.sessions["physical"].held.lock();
            held.key_down("Shift", SHIFT);
            held.key_up_failed(&SHIFT);
        }
        released();
        backend.authority_override = Some(LinuxAuthoritySnapshot::default());
        assert!(matches!(
            backend.poll(false).as_slice(),
            [BackendEvent::SessionAuthority(event)]
                if event.authority_available
        ));
        assert_eq!(released(), ["Shift"]);
        assert!(backend.sessions["physical"].held.lock().is_empty());
    }

    #[test]
    fn a_lost_stop_monitor_offers_no_handback_until_it_returns() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        backend.authority_override = Some(LinuxAuthoritySnapshot {
            stop_monitor_available: false,
            ..Default::default()
        });
        assert!(matches!(
            backend.poll(false).as_slice(),
            [BackendEvent::SessionAuthority(event)] if !event.authority_available
                && event.reason == ComputerBlockedReason::SessionAuthorityLost as i32
        ));
        assert!(backend.poll(false).is_empty());
        backend.authority_override = Some(LinuxAuthoritySnapshot::default());
        assert!(matches!(
            backend.poll(false).as_slice(),
            [BackendEvent::SessionAuthority(event)] if event.authority_available
        ));
    }

    fn click() -> ComputerAction {
        samples::action("click", at(0.0, 0.0))
    }

    fn act(
        backend: &mut LinuxBackend,
        tab_id: &str,
        action: ComputerAction,
    ) -> Result<(), BackendError> {
        backend
            .executed(ExecuteActionRequest {
                tab_id: tab_id.into(),
                session_generation: 1,
                action: Some(action),
                ..Default::default()
            })
            .map(|_| ())
    }

    fn another_login() -> LinuxAuthoritySnapshot {
        LinuxAuthoritySnapshot {
            screen_owner: ScreenOwner::AnotherLogin,
            ..Default::default()
        }
    }

    fn configure(backend: &mut LinuxBackend, display_id: &str) -> Result<(), BackendError> {
        backend.update_stream_config(UpdateStreamConfigRequest {
            tab_id: "physical".into(),
            session_generation: 1,
            display_id: display_id.into(),
            stream_config: Some(MediaStreamConfig {
                max_width: 640,
                max_height: 480,
                ..Default::default()
            }),
            ..Default::default()
        })
    }

    #[test]
    fn each_request_that_finds_the_authority_lost_pauses_the_session() {
        type Request = fn(&mut LinuxBackend) -> Result<(), BackendError>;
        let requests: [(&str, Request); 4] = [
            ("action", |backend| act(backend, "physical", click())),
            ("read", |backend| {
                let request = InspectRequest {
                    tab_id: "physical".into(),
                    session_generation: 1,
                    req: Some(replies::request(Query::Displays(()))),
                };
                backend.inspected(request).map(|_| ())
            }),
            ("pick", |backend| {
                let request = HitTestRequest {
                    tab_id: "physical".into(),
                    session_generation: 1,
                    req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest::default()),
                };
                backend.hit_test(request).map(|_| ())
            }),
            ("recording", |backend| {
                backend.start_recording_encoder(StartRecordingEncoderRequest {
                    tab_id: "physical".into(),
                    session_generation: 1,
                    recording_id: "rec".into(),
                    ..Default::default()
                })
            }),
        ];
        for (name, request) in requests {
            let mut backend =
                LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
            start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
            request(&mut backend).unwrap();
            let session = &backend.sessions["physical"];
            session.held.lock().key_down("Shift", SHIFT);
            released();
            backend.authority_override = Some(another_login());
            for _ in 0..2 {
                let refused = request(&mut backend).unwrap_err();
                assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
            }
            assert_eq!(released(), ["Shift"], "{name}");
            assert!(
                matches!(backend.drain_events().as_slice(),
                    [BackendEvent::SessionAuthority(event)] if !event.authority_available),
                "{name}"
            );
            assert!(backend.poll(false).is_empty(), "{name}: it was reported");
            let refused = configure(&mut backend, "").unwrap_err();
            assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
        }
    }

    #[test]
    fn another_display_keeps_the_screenshots_and_the_refs() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        let session = backend.sessions.get_mut("physical").unwrap();
        let first = session.displays[0].clone();
        session.displays.push(ComputerDisplay {
            display_id: "right".into(),
            origin_x: 1280,
            ..first.clone()
        });
        let shots = &mut session.core.shots;
        let shot_id = shots.record_shot(&first, 1, 1280, 800);
        let element = Element {
            click_point: Some((5.0, 6.0)),
            ..Default::default()
        };
        let ref_id = shots.register(RefSource::Snapshot, vec![element]).remove(0);
        configure(&mut backend, "right").unwrap();
        assert_eq!(backend.sessions["physical"].active_display_id, "right");
        for target in [samples::in_shot(&shot_id, 100.0, 100.0), by_ref(&ref_id)] {
            act(&mut backend, "physical", samples::action("move", target)).unwrap();
        }
    }

    #[test]
    fn a_sign_in_screen_interrupts_only_a_physical_session_and_also_a_new_one() {
        let sign_in_screen = || LinuxAuthoritySnapshot {
            screen_owner: ScreenOwner::SignInScreen,
            ..Default::default()
        };
        let messages = |events: &[BackendEvent]| -> Vec<(String, bool)> {
            events
                .iter()
                .map(|event| match event {
                    BackendEvent::Interruption(event) => {
                        (event.tab_id.clone(), event.message.is_empty())
                    }
                    other => panic!("{other:?}"),
                })
                .collect()
        };
        for starts_during_it in [false, true] {
            let mut backend =
                LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
            if starts_during_it {
                backend.authority_override = Some(sign_in_screen());
            }
            start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
            start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
            let session = &backend.sessions["physical"];
            session.held.lock().key_down("Shift", SHIFT);
            released();
            backend.authority_override = Some(sign_in_screen());
            assert_eq!(
                messages(&backend.poll(false)),
                [("physical".to_owned(), false)]
            );
            // Nobody can hold an input before a session that starts with the interruption.
            let expected: &[&str] = if starts_during_it { &[] } else { &["Shift"] };
            assert_eq!(released(), expected);
            sent();
            let refused = act(&mut backend, "physical", click()).unwrap_err();
            assert_eq!(refused.reason, RpcErrorReason::ComputerInterrupted);
            assert_eq!(sent(), [] as [&str; 0]);
            act(&mut backend, "virtual", click()).unwrap();
            assert_eq!(sent(), ["pointer", "pointer"]);
            // A viewer can configure its stream, and it gets a picture later.
            configure(&mut backend, "").unwrap();
            assert!(backend.poll(false).is_empty());

            backend.authority_override = Some(LinuxAuthoritySnapshot::default());
            act(&mut backend, "physical", click()).unwrap();
            assert_eq!(
                messages(&backend.drain_events()),
                [("physical".to_owned(), true)]
            );
        }
    }

    #[test]
    fn a_paused_virtual_session_can_be_handed_back() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        let session = backend.sessions.get_mut("virtual").unwrap();
        session.pause(
            &mut backend.portal,
            &mut Vec::new(),
            ComputerBlockedReason::SessionAuthorityLost,
            "The desktop did not answer",
        );
        assert!(matches!(
            backend.poll(false).as_slice(),
            [BackendEvent::SessionAuthority(event)] if event.authority_available
        ));
        assert!(backend.poll(false).is_empty());
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 2);
        assert!(backend.require_authorized("virtual", 2).is_ok());
    }

    #[test]
    fn a_new_physical_session_releases_the_inputs_of_the_old_one() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        backend
            .sessions
            .get_mut("physical")
            .unwrap()
            .held
            .lock()
            .key_down("Shift", SHIFT);
        released();
        start(&mut backend, "physical", ComputerSessionMode::Physical, 2);
        assert_eq!(released(), ["Shift"]);
        assert!(backend.sessions["physical"].held.lock().is_empty());
    }

    #[test]
    fn a_session_without_a_known_mode_is_refused() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        for mode in [ComputerSessionMode::Unspecified as i32, 99] {
            let refused = backend
                .start_session(StartSessionRequest {
                    tab_id: "t".into(),
                    mode,
                    session_generation: 1,
                    ..Default::default()
                })
                .unwrap_err();
            assert_eq!(refused.code, 3);
        }
        assert!(backend.sessions.is_empty());
    }

    #[test]
    fn nobody_presses_the_stop_shortcut_of_a_physical_desktop_remotely() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        let act = |backend: &mut LinuxBackend, tab_id: &str, kind: &str, text: &str| {
            act(backend, tab_id, chord(kind, text))
        };
        for tab_id in ["physical", "virtual"] {
            for key in ["Control", "Alt"] {
                act(&mut backend, tab_id, "key_down", key).unwrap();
            }
        }
        for kind in ["press", "key_down"] {
            let error = act(&mut backend, "physical", kind, "Escape").unwrap_err();
            assert!(error.message.contains("stop shortcut"), "{}", error.message);
        }
        assert_eq!(
            backend.sessions["physical"].held.lock().key_names(),
            ["Alt", "Control"]
        );
        // A virtual desktop has no local user, so the keys are ordinary ones there.
        act(&mut backend, "virtual", "press", "Escape").unwrap();

        // The configured shortcut is refused also.
        for key in ["Control", "Alt"] {
            act(&mut backend, "physical", "key_up", key).unwrap();
        }
        act(&mut backend, "physical", "press", "Ctrl+Shift+Escape").unwrap();
        backend.update_policy(PanicHotkey::ControlShift);
        assert!(act(&mut backend, "physical", "press", "Ctrl+Shift+Escape").is_err());
    }

    #[test]
    fn a_reply_states_whether_an_input_is_still_down() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        let mut reply = |tab_id| {
            let reply = backend.release_held_inputs(tab_id, 1).unwrap();
            (released(), reply.held_inputs_released)
        };
        assert_eq!(reply("unknown"), (vec![], true));
        assert_eq!(reply("physical"), (vec![], true));
        let session = &backend.sessions["physical"];
        session.held.lock().key_down("Shift", SHIFT);
        let reply = backend.release_held_inputs("physical", 1).unwrap();
        assert!(reply.held_inputs_released);
        assert_eq!(released(), ["Shift"]);
    }

    #[test]
    fn generation_zero_is_never_the_present_one() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        let stale = |error: BackendError| {
            assert_eq!(error.reason, RpcErrorReason::ComputerGenerationStale);
        };
        stale(
            backend
                .start_session(StartSessionRequest {
                    tab_id: "virtual".into(),
                    ..Default::default()
                })
                .unwrap_err(),
        );
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        stale(backend.require_authorized("virtual", 0).err().unwrap());
        stale(
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: "virtual".into(),
                    ..Default::default()
                })
                .unwrap_err(),
        );
        stale(inspect(&mut backend, 0, Query::Displays(())).unwrap_err());
    }

    fn inspect(
        backend: &mut LinuxBackend,
        session_generation: u64,
        query: Query,
    ) -> Result<InspectResult, BackendError> {
        backend
            .inspected(InspectRequest {
                tab_id: "virtual".into(),
                session_generation,
                req: Some(replies::request(query)),
            })
            .map(replies::result)
    }

    #[test]
    fn an_inspection_reads_only_a_desktop_that_exists() {
        use crate::proto::leapmux::v1::ComputerRefsQuery;

        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        let query = |kind: &str| query(kind, "", false);
        let displays = inspect(&mut backend, 1, query("displays")).unwrap();
        assert!(matches!(
            displays,
            InspectResult::Displays(list)
                if list.displays.len() == 1 && (list.displays[0].scale_factor - 1.0).abs() < 0.001
        ));
        let unknown_display = Query::Snapshot(ComputerRefsQuery {
            display_id: "missing".into(),
            ..Default::default()
        });
        assert_eq!(
            inspect(&mut backend, 1, unknown_display).unwrap_err().code,
            5
        );
        let pick = backend.hit_test(HitTestRequest {
            tab_id: "virtual".into(),
            session_generation: 1,
            req: Some(crate::proto::leapmux::v1::HitTestComputerElementRequest {
                display_id: "missing".into(),
                ..Default::default()
            }),
        });
        assert_eq!(pick.unwrap_err().code, 5);

        backend.live_os = true;
        for kind in ["windows", "apps", "snapshot"] {
            assert!(inspect(&mut backend, 1, query(kind)).is_err(), "{kind}");
        }
    }

    #[test]
    fn the_element_query_reads_a_ref_of_the_session() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        let element = Element {
            name: "Save".into(),
            ..Default::default()
        };
        let shots = &mut backend.sessions.get_mut("virtual").unwrap().core.shots;
        let known = shots.register(RefSource::Pick, vec![element]).remove(0);
        let element = |ref_id: &str| query("element", ref_id, false);
        let Ok(InspectResult::Element(read)) = inspect(&mut backend, 1, element(&known)) else {
            panic!("the reply is an element");
        };
        assert_eq!((read.name.as_str(), &read.ref_id), ("Save", &known));
        assert_eq!(inspect(&mut backend, 1, element("e0")).unwrap_err().code, 5);
    }

    #[test]
    fn the_end_of_the_login_stops_only_the_physical_session() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "phys-1".into(),
                mode: ComputerSessionMode::Physical as i32,
                display_id: String::new(),
                session_generation: 3,
            })
            .unwrap();
        backend
            .start_session(StartSessionRequest {
                tab_id: "virt-1".into(),
                mode: ComputerSessionMode::Virtual as i32,
                display_id: String::new(),
                session_generation: 1,
            })
            .unwrap();
        backend
            .executed(ExecuteActionRequest {
                tab_id: "phys-1".into(),
                session_generation: 3,
                action: Some(key("key_down", "Control")),
                ..Default::default()
            })
            .unwrap();

        released();
        backend.authority_override = Some(LinuxAuthoritySnapshot {
            screen_owner: ScreenOwner::AnotherLogin,
            ..LinuxAuthoritySnapshot::default()
        });
        let evs = backend.poll(true);
        assert_eq!(released(), ["Control"]);
        assert_eq!(evs.len(), 1);
        assert!(matches!(
            &evs[0],
            BackendEvent::SessionAuthority(ev)
                if ev.tab_id == "phys-1"
                    && !ev.authority_available
                    && ev.reason == ComputerBlockedReason::SessionAuthorityLost as i32
        ));
        assert!(backend.sessions["virt-1"].core.is_active());
        let old_generation = backend.sessions["phys-1"].core.generation();
        backend.authority_override = Some(LinuxAuthoritySnapshot::default());
        assert!(backend.poll(true).iter().any(|event| matches!(
            event, BackendEvent::SessionAuthority(ev)
                if ev.authority_available && ev.session_generation == old_generation
        )));
        assert!(!backend.sessions["phys-1"].core.is_active());
        assert!(backend.poll(true).is_empty());
        assert!(backend.sessions["phys-1"].held.lock().is_empty());

        backend
            .stop_session(StopSessionRequest {
                tab_id: "virt-1".into(),
                session_generation: 1,
            })
            .unwrap();
        assert!(!backend.sessions.contains_key("virt-1"));
    }

    #[test]
    fn linux_transcode_rejects_h264_without_encoder_library_instead_of_returning_jpeg() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        let valid_jpeg = encode_rgba_to_jpeg(&vec![128_u8; 16 * 16 * 4], 16, 16, 80).unwrap();
        let err = backend
            .transcode_frame(TranscodeFrameRequest {
                stream_id: "s1".into(),
                jpeg: valid_jpeg,
                target_codec: MediaCodec::H264 as i32,
                force_keyframe: true,
                target_bitrate_kbps: 1500,
                ..Default::default()
            })
            .unwrap_err();
        assert_eq!(err.reason, RpcErrorReason::ComputerUnavailable);
    }

    /// Real isolated Linux Xvfb + X11 capture + XTEST input + `NativeX11HudWindow` + process-group
    /// `reap()` integration test (runs in isolated Linux container with `Xvfb` installed).
    #[cfg(target_os = "linux")]
    #[test]
    fn isolated_xvfb_capture_xtest_hud_and_reap_end_to_end() {
        let Some(xvfb) = test_requirements::program("Xvfb") else {
            return;
        };
        let rt_dir = std::env::temp_dir().join(format!("lmx-xvfb-test-{}", std::process::id()));
        let plan = isolated::build_isolated_plan(
            "xvfb-it",
            &rt_dir,
            VirtualCompositorKind::Xvfb,
            xvfb,
            640,
            480,
        );
        let mut inst = IsolatedDesktopInstance::spawn(plan).expect("spawn isolated Xvfb");
        let disp = inst
            .plan
            .x11_display
            .clone()
            .expect("Xvfb reported its display");

        let server = inst.x11_server().expect("the private server has a key");
        let mut x11 = X11SessionState::open(&disp, Some(&server)).unwrap();
        let area = xcb::Area::of_display(&inst.virtual_display()).unwrap();
        let (rgba, w, h) = x11
            .capture_shared_frame(area)
            .expect("MIT-SHM capture from isolated Xvfb should succeed");
        assert_eq!((w, h), (640, 480));
        assert_eq!(rgba.len(), 640 * 480 * 4);
        let (permit, capture) = (InputPermit::for_test(), CapturePermit::for_test());
        assert!(x11.inject_mouse(&permit, (80.0, 60.0), Button::Left, Some(true)));
        assert!(x11.inject_mouse(&permit, (80.0, 60.0), Button::Left, Some(false)));
        assert!(x11.inject_scroll(&permit, 40.0, -80.0));
        let cursor = x11
            .take_cursor_update(&capture)
            .expect("XFixes cursor is available");
        assert!((cursor.x - 80.0).abs() < f64::EPSILON);
        assert!((cursor.y - 60.0).abs() < f64::EPSILON);
        assert_ne!(cursor.rgba, [] as [u8; 0]);
        assert!(x11.take_cursor_update(&capture).is_none());

        let mut hud = LinuxHudOverlay::new(PanicHotkey::default());
        hud.attach_x11_display(&disp, Some(&server.cookie), &inst.virtual_display());
        assert!(hud.has_native_x11_window());
        hud.apply(&UpdateOverlayRequest {
            tab_id: "xvfb-it".into(),
            session_generation: 1,
            active_control: true,
            controller_label: "Agent".into(),
            private_entry: false,
        });
        hud.hide();
        drop(hud);
        drop(x11);
        inst.reap();
        let _ = std::fs::remove_dir_all(&rt_dir);
    }

    #[test]
    fn controlled_shutdown_and_recording_failure_paths() {
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "t-rec".into(),
                mode: ComputerSessionMode::Physical as i32,
                display_id: String::new(),
                session_generation: 2,
            })
            .unwrap();

        // Recording failure path 1: stale session generation rejected.
        let stale_err = backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "t-rec".into(),
                recording_id: "rec-1".into(),
                session_generation: 1,
                keyframe_interval_ms: 10_000,
            })
            .unwrap_err();
        assert_eq!(stale_err.reason, RpcErrorReason::ComputerGenerationStale);

        // Recording failure path 2: Private Entry rejects recording start.
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "t-rec".into(),
                session_generation: 2,
                active_control: true,
                controller_label: "User".into(),
                private_entry: true,
            })
            .unwrap();
        let pe_err = backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "t-rec".into(),
                recording_id: "rec-1".into(),
                session_generation: 2,
                keyframe_interval_ms: 10_000,
            })
            .unwrap_err();
        assert_eq!(pe_err.reason, RpcErrorReason::ComputerHostPaused);

        // Clear Private Entry, start recording, hold key + button, then run controlled shutdown.
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "t-rec".into(),
                session_generation: 2,
                active_control: true,
                controller_label: "Agent".into(),
                private_entry: false,
            })
            .unwrap();
        backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "t-rec".into(),
                recording_id: "rec-2".into(),
                session_generation: 2,
                keyframe_interval_ms: 10_000,
            })
            .unwrap();
        assert!(backend.sessions["t-rec"].recording.is_some());

        backend
            .executed(ExecuteActionRequest {
                tab_id: "t-rec".into(),
                session_generation: 2,
                action: Some(key("key_down", "Shift")),
                ..Default::default()
            })
            .unwrap();
        backend
            .executed(ExecuteActionRequest {
                tab_id: "t-rec".into(),
                session_generation: 2,
                action: Some(samples::action("mouse_down", at(0.0, 0.0))),
                ..Default::default()
            })
            .unwrap();

        released();
        backend.shutdown();
        assert!(backend.sessions.is_empty());
        assert_eq!(released(), ["Shift", "Left"]);
    }

    #[test]
    fn a_stopped_text_states_how_many_characters_arrived() {
        // A line end of Windows has two characters, and one press types it.
        for (text, typed, characters) in [
            ("", 0, 0),
            ("aé日", 2, 2),
            ("a\r\nb", 1, 1),
            ("a\r\nb", 2, 3),
            ("a\r\nb", 3, 4),
            ("a\rb", 2, 2),
            ("ab", 9, 2),
        ] {
            assert_eq!(typed_characters(text, typed), characters, "{text:?}");
        }
        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        act(&mut backend, "virtual", samples::text("")).unwrap();
        assert_eq!(sent(), [] as [&str; 0], "an empty text is complete at once");
        act(&mut backend, "virtual", samples::text("a")).unwrap();
        assert_eq!(sent(), ["text"]);
        // No desktop takes the text.
        backend.live_os = true;
        let refused = act(&mut backend, "virtual", samples::text("a"));
        assert!(refused.is_err());
        assert_eq!(refused.unwrap_err().typed_characters, 0);
    }

    #[test]
    fn a_session_without_a_desktop_starts_no_program() {
        use crate::proto::leapmux::v1::computer_action::Action::AppOpen as OpenApp;

        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        start(&mut backend, "physical", ComputerSessionMode::Physical, 1);
        start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
        let open = || samples::of(OpenApp("notes".into()));
        for tab_id in ["physical", "virtual"] {
            for action in [samples::run(&["xeyes"]), open()] {
                let unavailable = act(&mut backend, tab_id, action).unwrap_err();
                assert_eq!(unavailable.reason, RpcErrorReason::ComputerUnavailable);
            }
        }
    }

    #[test]
    fn an_input_of_the_pointer_delays_the_sharp_picture() {
        let long_ago = Instant::now().checked_sub(Duration::from_secs(5)).unwrap();
        for (action, is_due) in [
            (key("press", "a"), true),
            (samples::action("move", at(10.0, 10.0)), false),
            (samples::scroll(None, (0.0, 40.0)), false),
        ] {
            let mut backend =
                LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
            start(&mut backend, "virtual", ComputerSessionMode::Virtual, 1);
            let core = &mut backend.sessions.get_mut("virtual").unwrap().core;
            core.configure(&MediaStreamConfig {
                max_width: 640,
                max_height: 480,
                enable_still_patches: true,
                ..Default::default()
            });
            core.flow.note_damage(long_ago);
            core.flow.commit_encoded_frame();
            let now = Instant::now();
            act(&mut backend, "virtual", action).unwrap();
            let core = &mut backend.sessions.get_mut("virtual").unwrap().core;
            assert_eq!(core.still_patch_is_due(false, now), is_due);
        }
    }

    #[test]
    fn external_companion_openh264_policy() {
        use crate::proto::leapmux::computer_ipc::v1::{ipc_envelope::Body, UpdatePolicyRequest};

        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        let fixture = tempfile::tempdir().unwrap();
        let path = fixture.path().join("libopenh264.so");
        let update = |backend: &mut LinuxBackend, value: String| {
            let request = UpdatePolicyRequest {
                panic_hotkey: "Ctrl+Alt+Escape".into(),
                openh264_path: value,
            };
            serve(backend, Body::UpdatePolicy(request))
        };
        let file = path.to_str().unwrap().to_owned();
        assert!(matches!(
            update(&mut backend, file.clone()),
            Err(error) if error.code == 3
        ));
        assert!(backend.openh264_path.is_none());
        std::fs::write(&path, b"fixture").unwrap();
        assert!(matches!(
            update(&mut backend, file),
            Ok(Some(Body::UpdatePolicyResp(_)))
        ));
        assert!(matches!(
            update(&mut backend, String::new()),
            Ok(Some(Body::UpdatePolicyResp(_)))
        ));
        assert_eq!(backend.openh264_path.as_ref(), Some(&path));
    }

    /// Real Linux `dlopen` `libopenh264` encode -> fMP4 -> `decode_recording_frames` &
    /// `transcode_frame` end-to-end test (runs when `LEAPMUX_OPENH264_PATH` gives the pinned
    /// library, because the backend refuses each other version).
    #[cfg(target_os = "linux")]
    #[test]
    fn real_openh264_transcode_and_fmp4_decode_roundtrip() {
        fn box_wrap(kind: [u8; 4], payload: &[u8]) -> Vec<u8> {
            let mut out = Vec::with_capacity(8 + payload.len());
            out.extend_from_slice(&((8 + payload.len()) as u32).to_be_bytes());
            out.extend_from_slice(&kind);
            out.extend_from_slice(payload);
            out
        }
        let Some(lib_path) = test_requirements::openh264_library() else {
            return;
        };

        let mut rgba = vec![0_u8; 64 * 48 * 4];
        for y in 0..48 {
            for x in 0..64 {
                let i = (y * 64 + x) * 4;
                rgba[i] = (x * 4) as u8;
                rgba[i + 1] = (y * 5) as u8;
                rgba[i + 2] = 128;
                rgba[i + 3] = 255;
            }
        }
        let jpeg = encode_rgba_to_jpeg(&rgba, 64, 48, 90).unwrap();

        let mut backend = LinuxBackend::new_isolated_for_test(LinuxAuthoritySnapshot::default());
        backend.set_openh264_path(lib_path).unwrap();
        assert!(backend.availability().h264_decode_available);
        let transcoded = backend
            .transcode_frame(TranscodeFrameRequest {
                stream_id: "test-s1".into(),
                jpeg,
                target_codec: MediaCodec::H264 as i32,
                force_keyframe: true,
                target_bitrate_kbps: 1_500,
                ..Default::default()
            })
            .expect("OpenH264 H.264 transcode should succeed");
        let frame = transcoded.frame.unwrap();
        assert_eq!(frame.codec, MediaCodec::H264 as i32);
        assert!(frame.keyframe);
        assert_ne!(frame.data.len(), 0);
        assert_ne!(frame.codec_config.len(), 0);
        assert!(backend.transcoders.contains_key("test-s1"));
        backend.end_transcode_stream("test-s1");
        backend.end_transcode_stream("unknown");
        assert!(backend.transcoders.is_empty());

        // Also package the real OpenH264 Annex-B IDR into an ISO BMFF fMP4 file and verify
        // `LinuxBackend::decode_recording_frames` decodes it to exact JPEG bytes!
        let mut sps = Vec::new();
        let mut pps = Vec::new();
        let mut sample_avcc = Vec::new();
        let mut pos = 0_usize;
        let mut starts = Vec::new();
        while pos + 3 < frame.data.len() {
            if frame.data[pos] == 0 && frame.data[pos + 1] == 0 {
                if frame.data[pos + 2] == 1 {
                    starts.push((pos, pos + 3));
                    pos += 3;
                    continue;
                }
                if pos + 4 < frame.data.len()
                    && frame.data[pos + 2] == 0
                    && frame.data[pos + 3] == 1
                {
                    starts.push((pos, pos + 4));
                    pos += 4;
                    continue;
                }
            }
            pos += 1;
        }
        for (i, &(_, ns)) in starts.iter().enumerate() {
            let end = starts.get(i + 1).map_or(frame.data.len(), |&(s, _)| s);
            let nalu = &frame.data[ns..end];
            if nalu.is_empty() {
                continue;
            }
            match nalu[0] & 0x1F {
                7 => sps = nalu.to_vec(),
                8 => pps = nalu.to_vec(),
                _ => {
                    sample_avcc.extend_from_slice(&(nalu.len() as u32).to_be_bytes());
                    sample_avcc.extend_from_slice(nalu);
                }
            }
        }
        assert_ne!(sps.len(), 0);
        assert_ne!(pps.len(), 0);
        assert_ne!(sample_avcc.len(), 0);

        let mut mdhd = vec![0_u8; 24];
        mdhd[12..16].copy_from_slice(&1000_u32.to_be_bytes());
        let mut avcc_payload = vec![1, sps[1], sps[2], sps[3], 0xFF, 0xE1];
        avcc_payload.extend_from_slice(&(sps.len() as u16).to_be_bytes());
        avcc_payload.extend_from_slice(&sps);
        avcc_payload.push(1);
        avcc_payload.extend_from_slice(&(pps.len() as u16).to_be_bytes());
        avcc_payload.extend_from_slice(&pps);
        let mut avc1_body = vec![0_u8; 78];
        avc1_body.extend_from_slice(&box_wrap(*b"avcC", &avcc_payload));
        let mut stsd_body = vec![0_u8; 8];
        stsd_body[4..8].copy_from_slice(&1_u32.to_be_bytes());
        stsd_body.extend_from_slice(&box_wrap(*b"avc1", &avc1_body));
        let mut mdia_body = box_wrap(*b"mdhd", &mdhd);
        mdia_body.extend_from_slice(&box_wrap(
            *b"minf",
            &box_wrap(*b"stbl", &box_wrap(*b"stsd", &stsd_body)),
        ));
        let init_box = box_wrap(
            *b"moov",
            &box_wrap(*b"trak", &box_wrap(*b"mdia", &mdia_body)),
        );
        let mut tfdt = vec![0_u8; 8];
        tfdt[4..8].copy_from_slice(&120_u32.to_be_bytes());
        let mut trun = vec![0_u8; 8];
        trun[2] = 0x02;
        trun[4..8].copy_from_slice(&1_u32.to_be_bytes());
        trun.extend_from_slice(&(sample_avcc.len() as u32).to_be_bytes());
        let mut traf_body = box_wrap(*b"tfdt", &tfdt);
        traf_body.extend_from_slice(&box_wrap(*b"trun", &trun));
        let frag_box = box_wrap(*b"moof", &box_wrap(*b"traf", &traf_body));
        let mdat = box_wrap(*b"mdat", &sample_avcc);
        let mut mp4_bytes = Vec::new();
        mp4_bytes.extend_from_slice(&init_box);
        mp4_bytes.extend_from_slice(&frag_box);
        mp4_bytes.extend_from_slice(&mdat);

        let mp4_path =
            std::env::temp_dir().join(format!("lmx-linux-rec-{}.mp4", std::process::id()));
        std::fs::write(&mp4_path, &mp4_bytes).unwrap();
        let decoded = backend
            .decoded(DecodeRecordingFramesRequest {
                mp4_path: mp4_path.display().to_string(),
                start_offset_ms: 120,
                max_frames: 1,
                target_fps: 0,
            })
            .expect("decode_recording_frames should decode real OpenH264 fMP4");
        // Playback asks for a page after the last picture.
        let end = backend
            .decoded(DecodeRecordingFramesRequest {
                mp4_path: mp4_path.display().to_string(),
                start_offset_ms: 10_000,
                max_frames: 5,
                target_fps: 5,
            })
            .unwrap();
        assert_eq!(end, DecodeRecordingFramesResponse::default());
        let _ = std::fs::remove_file(&mp4_path);
        assert_eq!(decoded.frames.len(), 1);
        assert_eq!(decoded.frames[0].offset_ms, 120);
        assert!(decoded.frames[0].image.starts_with(&[0xFF, 0xD8]));
    }
}
