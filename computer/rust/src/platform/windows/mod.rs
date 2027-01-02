//! Native Windows interactive-session `PlatformBackend`:
//! - `DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2` declared before Win32/DXGI/UIA calls
//! - Real `DXGI Desktop Duplication`, or `Windows.Graphics.Capture` when Desktop Duplication does not
//!   start for a reason other than another desktop or a new layout (no GDI substitute),
//!   `IMFDXGIDeviceManager` + GPU `ID3D11VideoProcessor` BGRA->NV12 surface path, async/sync Media
//!   Foundation HW MFT (separate live, recording, and Browser transcode encoders; zero JPEG work on
//!   encoded P-frames), `IMFSourceReader` fMP4 decode, and WASAPI loopback RFC 6716 Opus audio capture
//! - Real `SendInput` (`MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK` across negative origins
//!   and mixed DPI, `KEYEVENTF_SCANCODE`, `KEYEVENTF_UNICODE`), Win32 clipboard save/paste/restore,
//!   a passive `!LLKHF_INJECTED` `WH_KEYBOARD_LL` hook with a hot key for the stop shortcut, and
//!   release of the held input at the end of a session, or as soon as the ordinary desktop is back
//! - Real COM MTA `IUIAutomation2` (`IUIAutomationCacheRequest`),
//!   `WDA_EXCLUDEFROMCAPTURE` layered click-through HUD, and `WTSRegisterSessionNotification` +
//!   `OpenInputDesktop`: a disconnected session pauses, and the separate desktop of Windows for UAC
//!   or the lock interrupts a session.

mod accessibility;
mod action_desktop;
mod capture;
mod clipboard;
mod diagnostics;
mod display_power;
mod frames;
mod hud;
mod input;
#[cfg(target_os = "windows")]
mod message_thread;
mod session;

use std::collections::BTreeMap;
use std::sync::{Arc, Mutex, PoisonError};
use std::time::{Duration, Instant};

use super::action::{
    self, Action, AppVerb, Button, KeyPhase, Modifier, Operation, Place, PointerKind, Use,
    WindowChange,
};
use super::known_elements::KnownElements;
use super::media;
use super::menu::menu_result;
use super::pictures::stream_bitrate_kbps;
#[cfg(target_os = "windows")]
use super::pictures::{fitted, jpeg_frame, resized, LOW_TIER_KBPS};
#[cfg(target_os = "windows")]
use super::recording::RECORDING_FPS;
use super::recording::{KeyframeSchedule, RecordingPace};
use super::request::Transcode;
use super::target;
use super::text::type_in_parts;
use super::tracked_input::{InputPort, TrackedInput};
#[cfg(target_os = "windows")]
use crate::backend::unix_time_us;
use crate::backend::{
    BackendError, BackendEvent, Execution, Inspection, Job, PanicHotkey, PlatformBackend,
    RecognitionRequest, StartedAction, STOP_SHORTCUT_PRESSED,
};
use crate::diff::{action_diff, RgbaFrame};
#[cfg(any(target_os = "windows", test))]
use crate::flow::FlowController;
use crate::held_inputs::{HeldInput, HeldInputs, SharedInput};
use crate::inspect::{self, ElementSearch, FoundElements};
use crate::proto::leapmux::computer_ipc::v1::{
    DecodeRecordingFramesRequest, DecodeRecordingFramesResponse, ExecuteActionRequest,
    ExecuteActionResponse, HitTestRequest, HitTestResponse, InspectRequest, MediaFeedbackPush,
    ReleaseHeldInputsResponse, StartRecordingEncoderRequest, StartSessionRequest,
    StartSessionResponse, StopRecordingEncoderRequest, StopSessionRequest, TranscodeFrameRequest,
    TranscodeFrameResponse, UpdateOverlayRequest, UpdateStreamConfigRequest,
};
#[cfg(target_os = "windows")]
use crate::proto::leapmux::v1::media_packet;
#[cfg(any(target_os = "windows", test))]
use crate::proto::leapmux::v1::MediaCursorUpdate;
use crate::proto::leapmux::v1::{
    inspect_computer_request::Query, inspect_computer_response::Result as InspectResult,
    ComputerApp, ComputerAppList, ComputerAvailability, ComputerBlockedReason, ComputerDisplay,
    ComputerDisplayList, ComputerPick, ComputerRect, ComputerScreenshot, ComputerSessionMode,
    ComputerSnapshot, ComputerWindow, ComputerWindowList, MediaStreamConfig, StillImageFormat,
};
#[cfg(target_os = "windows")]
use crate::proto::leapmux::v1::{MediaCodec, MediaVideoFrame};
use crate::recognition::recognize;
use crate::runner::Meanwhile;
use crate::session::{CapturePermit, InputPermit, InterruptionChange, SessionCore};
#[cfg(target_os = "windows")]
use crate::session::{RecordedPicture, TierNeed};
use crate::shots::{Element, RefSource, ShotRing};
use crate::stop::{ReleaseAtStop, StopSignal};

use self::action_desktop::ActionDesktop;
use self::capture::{CaptureLoss, VirtualDesktopBounds};
use self::clipboard::UserClipboard;
use self::display_power::DisplayPower;
#[cfg(target_os = "windows")]
use self::frames::CaptureRead;
use self::hud::WindowsHudOverlay;
use self::session::{WindowsAuthoritySnapshot, WindowsAuthorityState};

/// RGBA pixels with their width and height.
type WindowsCapturePixels = (Vec<u8>, u32, u32);

/// Why the capture must stop, for the event that pauses the session.
type CaptureStop = (ComputerBlockedReason, String);

/// The message for input that Windows would discard without an error.
const INPUT_REFUSED_MESSAGE: &str = "Windows blocks the input of LeapMux in this window, because its program has higher rights. Ask the user to do this step on the computer";

/// The message for a request that gets no picture of a capture that fails.
const CAPTURE_FAILED_MESSAGE: &str = "LeapMux cannot read the screen of this computer. Run `leapmux doctor --computer` to see the reason";

/// The message for a stream that waited too long for the capture.
#[cfg(target_os = "windows")]
const STREAM_FAILED_MESSAGE: &str =
    "LeapMux cannot read the screen of this computer, so it paused. Hand control back to try again";

/// The number of elements that a hit reads: the innermost one and its parents.
const MAX_HIT_NODES: usize = 10;

/// The message for a snapshot of an application that is busy or that closed.
const NO_ANSWER_MESSAGE: &str = "The application did not answer. Try again";

/// How long a picture after an action waits for a change of the desktop. An application can react
/// several frames after the input.
const ACTION_RESULT_LIMIT: Duration = Duration::from_millis(150);

/// How long a request waits for the first picture of a new capture source, and how long each of
/// its reads waits.
#[cfg(target_os = "windows")]
const FIRST_PICTURE_LIMIT: Duration = Duration::from_millis(500);
#[cfg(target_os = "windows")]
const FIRST_PICTURE_READ: Duration = Duration::from_millis(16);

/// The keys and buttons that a session holds down, and what their release needs.
#[derive(Clone, Debug)]
struct PressedInput {
    /// The keys with their scan codes.
    held: SharedInput<u16>,
    desktop: VirtualDesktopBounds,
}

impl PressedInput {
    fn new(desktop: VirtualDesktopBounds) -> Self {
        Self {
            held: SharedInput::default(),
            desktop,
        }
    }

    /// Returns the input of an action, which records here what it holds down.
    const fn input<'a>(
        &'a self,
        permit: &'a InputPermit,
        host: HostInput,
    ) -> TrackedInput<'a, ActionPort<'a>> {
        TrackedInput {
            port: ActionPort {
                permit,
                host,
                desktop: self.desktop,
            },
            held: &self.held,
            permit,
        }
    }
}

/// Reports whether the direct action of an element does the same as this pointer action. The
/// direct action knows no modifier, also not one that an earlier action holds.
fn is_plain_click(
    kind: PointerKind,
    button: Button,
    modifiers: &[Modifier],
    held: &HeldInputs<u16>,
) -> bool {
    kind == PointerKind::Click(1)
        && button == Button::Left
        && modifiers.is_empty()
        && held.is_empty()
}

/// Returns each point at which an action reaches a window: its point, and the end point of a
/// drag. A scroll without a target reaches the window under the pointer, whose position
/// `pointer` reads.
///
/// # Errors
/// Returns an error for a scroll without a target when the position of the pointer is unknown,
/// because nothing can then check the window under it.
fn reached_points(
    operation: &Operation<Place>,
    pointer: impl FnOnce() -> Option<(f64, f64)>,
) -> Result<Vec<(f64, f64)>, BackendError> {
    Ok(match operation {
        Operation::Pointer { target, end, .. } => {
            let end = end.as_ref().map(|end| end.point);
            std::iter::once(target.point).chain(end).collect()
        }
        Operation::Fill { target, .. }
        | Operation::Scroll {
            target: Some(target),
            ..
        } => vec![target.point],
        Operation::Scroll { target: None, .. } => vec![pointer().ok_or_else(|| {
            BackendError::unavailable(
                "LeapMux cannot read the position of the pointer. Give the point of the scroll",
            )
        })?],
        _ => Vec::new(),
    })
}

fn find_window(
    windows: &[ComputerWindow],
    is_target: impl Fn(&ComputerWindow) -> bool,
) -> Result<&ComputerWindow, BackendError> {
    windows
        .iter()
        .find(|window| is_target(window))
        .ok_or_else(|| BackendError::not_found("window was not found"))
}

/// The state of a test desktop, which the release thread reads also.
type TestAuthority = Arc<Mutex<WindowsAuthoritySnapshot>>;

/// What receives the release of an input.
#[derive(Clone, Copy, Debug)]
enum InputReceiver {
    FocusedWindow,
    WindowAt((f64, f64)),
}

/// Sends input to the desktop of the user.
///
/// `SendInput` reports success also while the separate desktop of Windows, such as the lock screen,
/// takes the place of the ordinary one, or while a program with higher rights has the focus, and
/// Windows then drops the input. A key or a button is therefore released only when the ordinary
/// desktop was present before and after the call, and when the receiver accepts the input.
#[derive(Clone)]
struct HostInput {
    live: bool,
    /// The present state of a test desktop.
    authority_override: Option<TestAuthority>,
    /// A test window with higher rights has the focus.
    #[cfg(test)]
    test_focus_refuses_input: bool,
    #[cfg(test)]
    release_log: std::sync::Arc<std::sync::Mutex<Vec<(String, String)>>>,
}

impl HostInput {
    fn ordinary_desktop_is_present(&self) -> bool {
        self.authority_override.as_ref().map_or_else(
            || {
                let (accessible, name) = session::query_live_input_desktop();
                session::is_ordinary_desktop(accessible, &name)
            },
            |test| {
                let test = test.lock().unwrap_or_else(PoisonError::into_inner);
                session::is_ordinary_desktop(
                    test.input_desktop_accessible,
                    &test.input_desktop_name,
                )
            },
        )
    }

    fn accepts_input(&self, receiver: InputReceiver) -> bool {
        if self.live {
            let pid = match receiver {
                InputReceiver::FocusedWindow => accessibility::focused_process(),
                InputReceiver::WindowAt(point) => {
                    let (x, y) = input::desktop_pixel(point);
                    accessibility::process_at(x, y)
                }
            };
            // Without a window, no program can refuse the input.
            return pid.is_none_or(accessibility::process_accepts_input);
        }
        #[cfg(test)]
        if matches!(receiver, InputReceiver::FocusedWindow) {
            return !self.test_focus_refuses_input;
        }
        true
    }

    /// Runs `send` for the release of one input. Returns true when the ordinary desktop
    /// received it.
    fn release(&self, receiver: InputReceiver, send: impl FnOnce() -> bool) -> bool {
        self.ordinary_desktop_is_present()
            && self.accepts_input(receiver)
            && (!self.live || send())
            && self.ordinary_desktop_is_present()
    }

    /// Releases the held input of a session. An input that the ordinary desktop did not
    /// receive stays recorded for the next call.
    fn release_all(&self, pressed: &PressedInput) {
        let release = self.clone().into_release(pressed.desktop);
        pressed.held.lock().release_all(release);
    }

    /// As `release_all`, for the input whose release failed before.
    fn release_overdue(&self, pressed: &PressedInput) {
        let release = self.clone().into_release(pressed.desktop);
        pressed.held.lock().release_overdue(release);
    }

    /// Returns the function that releases a held input. Each thread can use it.
    fn into_release(
        self,
        desktop: VirtualDesktopBounds,
    ) -> impl FnMut(HeldInput<'_, u16>) -> bool + Send + 'static {
        move |input| {
            let is_released = match input {
                HeldInput::Key(_, scan_code) => self.release(InputReceiver::FocusedWindow, || {
                    input::release_key(*scan_code)
                }),
                HeldInput::Button(button, point) => self
                    .release(InputReceiver::WindowAt(point), || {
                        input::release_button(point, desktop, button)
                    }),
            };
            #[cfg(test)]
            if is_released {
                let input = match input {
                    HeldInput::Key(name, _) => ("key_up".into(), name.into()),
                    HeldInput::Button(button, _) => ("button_up".into(), format!("{button:?}")),
                };
                self.release_log.lock().unwrap().push(input);
            }
            is_released
        }
    }
}

/// Sends the input of one action to the desktop of the user.
struct ActionPort<'a> {
    permit: &'a InputPermit,
    host: HostInput,
    desktop: VirtualDesktopBounds,
}

impl InputPort for ActionPort<'_> {
    /// The scan code.
    type Code = u16;

    /// `SendInput` reports whether it inserted the event.
    const FAILED_PRESS_CAN_ARRIVE: bool = false;

    fn key_code(&mut self, key: &str) -> Option<u16> {
        input::key_stroke(key).map(|stroke| stroke.scan_code)
    }

    fn send_key(&mut self, scan_code: &u16, down: bool, _: &HeldInputs<u16>) -> bool {
        let inject = || input::send_key_input(self.permit, *scan_code, down);
        if down {
            return !self.host.live || inject();
        }
        self.host.release(InputReceiver::FocusedWindow, inject)
    }

    fn send_pointer(
        &mut self,
        point: (f64, f64),
        button: Button,
        down: Option<bool>,
        _: &HeldInputs<u16>,
    ) -> bool {
        let inject = || input::send_mouse_input(self.permit, point, self.desktop, button, down);
        if down == Some(false) {
            return self.host.release(InputReceiver::WindowAt(point), inject);
        }
        !self.host.live || inject()
    }
}

/// Types a text, or pastes a long one through the clipboard of the user.
///
/// # Errors
/// As `type_in_parts`. The stop shortcut does not end a paste after its shortcut, because the
/// application has the text already.
fn send_text(
    input: &mut TrackedInput<'_, ActionPort<'_>>,
    clipboard: &mut UserClipboard,
    text: &str,
    paste: bool,
) -> Result<bool, BackendError> {
    let permit = input.permit;
    if !input.port.host.live {
        return Ok(true);
    }
    if paste {
        permit.check()?;
        let press = || input.key_action(KeyPhase::Press, "v", vec![Modifier::Control]);
        if let Some(is_sent) = clipboard.paste(permit, text, press) {
            return Ok(is_sent);
        }
    }
    let is_typed = type_in_parts(permit, text, |part| input::type_text(permit, part))?;
    // Windows drops a text without an error when its separate desktop opened meanwhile.
    Ok(is_typed && input.port.host.ordinary_desktop_is_present())
}

#[cfg(target_os = "windows")]
type VideoEncoder = capture::StreamEncoder<capture::NativeMfVideoEncoder>;

/// The stream of the low tier. `SessionCore` has its flow control.
struct WindowsLiveTier {
    config: MediaStreamConfig,
    #[cfg(target_os = "windows")]
    encoder: VideoEncoder,
    #[cfg(target_os = "windows")]
    rate: (u32, u32),
}

struct WindowsSession {
    core: SessionCore,
    active_display_id: String,
    displays: Vec<ComputerDisplay>,
    pressed: PressedInput,
    /// Releases `pressed` at once after the stop shortcut.
    _release_at_stop: ReleaseAtStop,
    /// The elements behind the refs of the last snapshot and of the picks.
    elements: KnownElements<accessibility::UiaHandle>,
    recording_id: String,
    recording_active: bool,
    rec_keyframes: KeyframeSchedule,
    rec_pace: RecordingPace,
    /// A change of the desktop that the recording has not taken yet.
    rec_waiting: bool,
    /// The size of the first picture of the recording, which each later one keeps.
    #[cfg(target_os = "windows")]
    rec_size: Option<(u32, u32)>,
    /// Paces the attempts to open the capture source again.
    capture_retry: frames::CaptureRetry,
    rec_frame_seq: u64,
    audio_enabled: bool,
    target_bitrate_kbps: u32,
    #[cfg(target_os = "windows")]
    capture_src: Option<capture::NativeWindowsCapture>,
    #[cfg(target_os = "windows")]
    last_read: Option<Instant>,
    #[cfg(target_os = "windows")]
    inbox: frames::CaptureInbox<capture::CapturedGpuFrame>,
    #[cfg(target_os = "windows")]
    live_enc: VideoEncoder,
    #[cfg(target_os = "windows")]
    rec_enc: VideoEncoder,
    /// The JPEG of the keyframe that the recording encoder has not returned yet, with the
    /// capture time of that keyframe.
    #[cfg(target_os = "windows")]
    rec_still: Option<(i64, Vec<u8>)>,
    wasapi: Option<capture::NativeWasapiLoopback>,
    live_config: MediaStreamConfig,
    low_stream: Option<WindowsLiveTier>,
    #[cfg(target_os = "windows")]
    live_rate: (u32, u32),
    #[cfg(target_os = "windows")]
    separate_cursor: bool,
    #[cfg(target_os = "windows")]
    cursor_shape: Option<MediaCursorUpdate>,
}

impl WindowsSession {
    /// Reports whether somebody sees the desktop, or would see it without an interruption.
    const fn is_watched(&self) -> bool {
        self.core.is_active()
            && (self.core.viewer_has_size() || self.recording_active || self.low_stream.is_some())
    }

    /// Ends each use of the desktop, before the pause of the session.
    fn end_desktop_use(&mut self, host: &HostInput) {
        host.release_all(&self.pressed);
        self.recording_active = false;
        self.recording_id.clear();
        self.audio_enabled = false;
        self.low_stream = None;
        // The drop also flushes the sound.
        self.wasapi = None;
        #[cfg(target_os = "windows")]
        self.drop_gpu_state();
    }

    /// Drops the capture source, its pictures and each encoder. A picture belongs to one display
    /// and to one GPU device, so nothing of the old ones may reach the new ones.
    #[cfg(target_os = "windows")]
    fn drop_gpu_state(&mut self) {
        self.capture_src = None;
        self.last_read = None;
        self.inbox.clear();
        self.live_enc = VideoEncoder::default();
        self.rec_enc = VideoEncoder::default();
        self.rec_still = None;
        self.rec_keyframes.request();
        if let Some(low) = &mut self.low_stream {
            low.encoder = VideoEncoder::default();
        }
    }

    /// Ends the capture source after a loss. Without a pause, a later attempt opens a new source and
    /// new encoders. A separate desktop that lasts becomes an interruption, which forgets the
    /// failure.
    ///
    /// # Errors
    /// Returns the reason when the session must pause. No capture then starts before the user
    /// hands control back.
    fn apply_capture_loss(&mut self, loss: CaptureLoss, now: Instant) -> Result<(), CaptureStop> {
        match loss {
            CaptureLoss::Pause(message) => {
                Err((ComputerBlockedReason::SessionAuthorityLost, message))
            }
            CaptureLoss::Desktop(reason) | CaptureLoss::Device(reason) => {
                #[cfg(target_os = "windows")]
                self.drop_gpu_state();
                diagnostics::record(diagnostics::SCREEN_CAPTURE, reason);
                self.capture_retry.failed(now);
                Ok(())
            }
        }
    }

    /// Returns the error for a request that got no picture.
    fn missing_picture(&self) -> BackendError {
        BackendError::unavailable(if self.capture_retry.is_failing() {
            CAPTURE_FAILED_MESSAGE
        } else {
            "Windows returned no picture of the display. Try again"
        })
    }
}

fn selected_windows_display<'a>(
    session: &'a WindowsSession,
    requested: &str,
) -> Result<&'a ComputerDisplay, BackendError> {
    let id = if requested.is_empty() {
        &session.active_display_id
    } else {
        requested
    };
    session
        .displays
        .iter()
        .find(|display| display.display_id == id)
        .ok_or_else(|| BackendError::not_found("The selected Windows display is unavailable"))
}

/// Decides whether the inbox takes a picture that the source just returned. Each rule about the
/// picture or about the desktop directly after the capture belongs here.
///
/// The picture must have the `size` that the session knows for its display. Another size means a new
/// layout, and each point would then miss its place.
///
/// # Errors
/// Returns the loss that ends the capture.
fn permit_picture(size: (u32, u32), display: &ComputerDisplay) -> Result<(), CaptureLoss> {
    let known = (display.physical_width, display.physical_height);
    if (i64::from(size.0), i64::from(size.1)) == (i64::from(known.0), i64::from(known.1)) {
        return Ok(());
    }
    Err(CaptureLoss::Pause(capture::DISPLAY_CHANGED_MESSAGE.into()))
}

/// Reports whether Windows arranges its displays in another way than `known` states. Each point of
/// the session would then reach another place.
///
/// The name of a device and its area identify a display. Windows documents no order for its list.
fn has_new_layout(known: &[ComputerDisplay], present: &[ComputerDisplay]) -> bool {
    let place = |display: &ComputerDisplay| {
        (
            display.origin_x,
            display.origin_y,
            display.physical_width,
            display.physical_height,
        )
    };
    let is_present = |known: &ComputerDisplay| {
        present
            .iter()
            .any(|display| display.name == known.name && place(display) == place(known))
    };
    known.len() != present.len() || !known.iter().all(is_present)
}

/// A monitor with its own thread, which can end.
trait HostMonitor: Sized {
    /// Only the monitor of the keyboard presses `stop`.
    fn start(stop: &StopSignal) -> Result<Self, String>;
    fn is_running(&self) -> bool;
}

#[cfg(target_os = "windows")]
impl HostMonitor for input::NativeWindowsHookMonitor {
    fn start(stop: &StopSignal) -> Result<Self, String> {
        Self::start(stop.clone())
    }

    fn is_running(&self) -> bool {
        self.is_running()
    }
}

#[cfg(target_os = "windows")]
impl HostMonitor for session::NativeWtsSessionMonitor {
    fn start(_: &StopSignal) -> Result<Self, String> {
        Self::start()
    }

    fn is_running(&self) -> bool {
        self.is_running()
    }
}

/// The monitors that a session needs: the stop shortcut of the local user, and the connection of the
/// login session to its screen.
struct MonitorPair<H, S> {
    hooks: Option<H>,
    session: Option<S>,
}

impl<H, S> Default for MonitorPair<H, S> {
    fn default() -> Self {
        Self {
            hooks: None,
            session: None,
        }
    }
}

impl<H: HostMonitor, S: HostMonitor> MonitorPair<H, S> {
    /// Starts each monitor that does not run. Windows can refuse one shortly after a boot, so
    /// each new session tries again.
    fn ensure_running(&mut self, stop: &StopSignal) -> Result<(), String> {
        fn ensure<M: HostMonitor>(
            monitor: &mut Option<M>,
            stop: &StopSignal,
        ) -> Result<(), String> {
            if !monitor.as_ref().is_some_and(M::is_running) {
                // The old thread ends first, because only one thread can own a hot key.
                *monitor = None;
                *monitor = Some(M::start(stop)?);
            }
            Ok(())
        }
        ensure(&mut self.hooks, stop)?;
        ensure(&mut self.session, stop)
    }

    /// Reports whether each monitor runs that `ensure_running` started.
    fn are_running(&self) -> bool {
        self.hooks.as_ref().is_none_or(H::is_running)
            && self.session.as_ref().is_none_or(S::is_running)
    }
}

/// The monitors of this host, or the ones of a test desktop.
#[derive(Default)]
struct HostMonitors {
    #[cfg(target_os = "windows")]
    native: MonitorPair<input::NativeWindowsHookMonitor, session::NativeWtsSessionMonitor>,
    #[cfg(test)]
    test: MonitorPair<tests::TestHooks, tests::TestSessionMonitor>,
}

impl HostMonitors {
    fn ensure_running(&mut self, live: bool, stop: &StopSignal) -> Result<(), String> {
        #[cfg(target_os = "windows")]
        if live {
            return self.native.ensure_running(stop);
        }
        #[cfg(test)]
        if !live {
            return self.test.ensure_running(stop);
        }
        let _ = stop;
        Ok(())
    }

    fn are_running(&self) -> bool {
        #[cfg(target_os = "windows")]
        let are_running = self.native.are_running();
        #[cfg(not(target_os = "windows"))]
        let are_running = true;
        #[cfg(test)]
        let are_running = are_running && self.test.are_running();
        are_running
    }
}

/// The desktop that a test gives to the backend.
#[cfg(test)]
#[derive(Default)]
struct TestDesktop {
    displays: Vec<ComputerDisplay>,
    /// The windows from front to back.
    windows: Vec<ComputerWindow>,
    /// The processes with higher rights than the companion.
    elevated_pids: Vec<i32>,
    nodes: accessibility::UiaNodes,
    /// The focused application does not answer.
    is_hung: bool,
    /// The process that owns the window of the elements. An application from the Store has its
    /// window in another process.
    frame_pid: Option<i32>,
    /// The stop shortcut that somebody presses while the application serves a call.
    stop_during: Option<(Call, StopSignal)>,
    /// The state of Windows from the next poll during a request.
    authority_during_wait: Option<WindowsAuthoritySnapshot>,
    /// The setting of Windows that sends the wheel to the focused window.
    wheel_reaches_focus: bool,
    /// The elements that no application has any more, by their position in `nodes`.
    gone: Vec<usize>,
    /// The position and the new value of each direct action on an element. A press has no value.
    actions: Vec<(usize, Option<String>)>,
    /// The fields accept no value from an assistive application.
    refuses_values: bool,
    cannot_take_keys: bool,
    /// The element that gets the focus with a click or through UI Automation, by its position.
    focus: Option<usize>,
    /// The texts that replaced the one of a field with the keys.
    typed: Vec<String>,
    /// Another program does not hold the clipboard open.
    takes_clipboard: bool,
    /// The picture before and after an action.
    picture: Option<RgbaFrame>,
    action_captures: usize,
    /// Each request to keep the display on, and each end of one.
    display_requests: Arc<Mutex<Vec<bool>>>,
}

/// A call to the application of an element, which can wait for the answer.
#[cfg(test)]
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Call {
    Read,
    Hit,
    /// A new value, or the press of a button.
    Act,
}

#[cfg(test)]
impl TestDesktop {
    fn press_stop_during(&self, call: Call) {
        if let Some((_, stop)) = self.stop_during.as_ref().filter(|(at, _)| *at == call) {
            stop.press();
        }
    }

    fn power_recorder(&self) -> Box<dyn Fn(bool) -> bool> {
        let requests = Arc::clone(&self.display_requests);
        Box::new(move |is_kept_on| {
            requests.lock().unwrap().push(is_kept_on);
            true
        })
    }

    /// The elements that still exist, each one with its handle and its window.
    fn elements(&self) -> impl DoubleEndedIterator<Item = accessibility::UiaNode> + '_ {
        let nodes = self.nodes.nodes.iter().enumerate();
        nodes
            .filter(|(position, _)| !self.gone.contains(position))
            .map(|(position, node)| {
                let pid = self.frame_pid.unwrap_or(node.pid as i32);
                let window = self
                    .windows
                    .iter()
                    .find(|window| window.pid == pid && !window.title.is_empty());
                accessibility::UiaNode {
                    handle: Some(accessibility::UiaHandle::synthetic(position)),
                    window: node.window.clone().or_else(|| window.cloned()),
                    ..node.clone()
                }
            })
    }

    fn read(
        &self,
        handle: &accessibility::UiaHandle,
    ) -> Result<accessibility::UiaNode, target::NoState> {
        self.press_stop_during(Call::Read);
        if self.is_hung {
            return Err(target::NoState::Silent);
        }
        self.elements()
            .find(|node| node.handle.as_ref() == Some(handle))
            .ok_or(target::NoState::Gone)
    }

    fn act(&mut self, handle: &accessibility::UiaHandle, value: Option<&str>) -> bool {
        self.press_stop_during(Call::Act);
        if value.is_some() && self.refuses_values {
            return false;
        }
        let position = handle.position().unwrap();
        self.actions.push((position, value.map(Into::into)));
        true
    }

    /// Returns the nodes that a search wants, as the walk of the tree does.
    fn search(&self, window: &ComputerWindow, search: &ElementSearch) -> accessibility::UiaNodes {
        let mut nodes: Vec<_> = self.elements().collect();
        nodes.retain(|node| {
            let owner = node.window.as_ref();
            node.is_wanted_by(search)
                && owner.is_none_or(|owner| owner.window_id == window.window_id)
        });
        let is_truncated = self.nodes.is_truncated || nodes.len() > search.max_elements;
        nodes.truncate(search.max_elements);
        accessibility::UiaNodes {
            nodes,
            is_truncated,
            is_unanswered: self.nodes.is_unanswered,
        }
    }

    /// Returns the last element at a point, as the one in front.
    fn hit(&self, (x, y): (f64, f64)) -> Vec<accessibility::UiaNode> {
        self.press_stop_during(Call::Hit);
        let covers = |node: &accessibility::UiaNode| {
            let area = &node.bounds;
            (area.x..area.x + area.width).contains(&x)
                && (area.y..area.y + area.height).contains(&y)
        };
        self.elements().rev().find(covers).into_iter().collect()
    }
}

/// Native Windows interactive-session Computer Use backend.
pub struct WindowsBackend {
    stop: StopSignal,
    hud: WindowsHudOverlay,
    sessions: BTreeMap<String, WindowsSession>,
    /// The input of ended sessions that no ordinary desktop received a release for.
    unreleased: Vec<PressedInput>,
    /// The encoder of each Browser stream, until `EndTranscodeStream`.
    #[cfg(target_os = "windows")]
    transcoders: BTreeMap<String, VideoEncoder>,
    monitors: HostMonitors,
    display_power: DisplayPower,
    clipboard: UserClipboard,
    events: Vec<BackendEvent>,
    authority_override: Option<TestAuthority>,
    live_os: bool,
    #[cfg(test)]
    native_release_log: std::sync::Arc<std::sync::Mutex<Vec<(String, String)>>>,
    #[cfg(test)]
    test_desktop: TestDesktop,
    /// The last field, because the drop of each other one can still use COM.
    #[cfg(target_os = "windows")]
    _com: Option<capture::ComUsage>,
}

impl WindowsBackend {
    #[must_use]
    pub fn new(stop: StopSignal) -> Self {
        capture::init_per_monitor_dpi_v2();
        Self::with_authority(None, stop)
    }

    #[cfg(test)]
    fn new_isolated_for_test(snapshot: WindowsAuthoritySnapshot) -> Self {
        Self::with_authority(Some(snapshot), StopSignal::new())
    }

    /// Creates a backend for the desktop of this host, or for a test desktop whose state the
    /// caller gives. The second one never reads or changes the host.
    fn with_authority(
        authority_override: Option<WindowsAuthoritySnapshot>,
        stop: StopSignal,
    ) -> Self {
        let authority_override = authority_override.map(|test| Arc::new(Mutex::new(test)));
        #[cfg(test)]
        let test_desktop = TestDesktop {
            displays: vec![tests::test_display()],
            ..Default::default()
        };
        #[cfg(test)]
        let display_power = if authority_override.is_some() {
            DisplayPower::new(test_desktop.power_recorder())
        } else {
            DisplayPower::system()
        };
        #[cfg(not(test))]
        let display_power = DisplayPower::system();
        Self {
            stop,
            hud: WindowsHudOverlay::default(),
            sessions: BTreeMap::new(),
            unreleased: Vec::new(),
            #[cfg(target_os = "windows")]
            transcoders: BTreeMap::new(),
            monitors: HostMonitors::default(),
            display_power,
            clipboard: UserClipboard::default(),
            events: Vec::new(),
            live_os: authority_override.is_none(),
            #[cfg(target_os = "windows")]
            _com: authority_override
                .is_none()
                .then(capture::ComUsage::acquire)
                .flatten(),
            authority_override,
            #[cfg(test)]
            native_release_log: std::sync::Arc::default(),
            #[cfg(test)]
            test_desktop,
        }
    }

    fn current_authority(&self) -> WindowsAuthorityState {
        session::evaluate_windows_authority(&self.authority_snapshot())
    }

    fn authority_snapshot(&self) -> WindowsAuthoritySnapshot {
        if let Some(test) = &self.authority_override {
            let test = test.lock().unwrap_or_else(PoisonError::into_inner);
            return test.clone();
        }
        #[cfg(target_os = "windows")]
        if let Some(monitor) = &self.monitors.native.session {
            return monitor.sample_snapshot();
        }
        let (input_desktop_accessible, input_desktop_name) = session::query_live_input_desktop();
        WindowsAuthoritySnapshot {
            input_desktop_accessible,
            input_desktop_name,
            ..WindowsAuthoritySnapshot::default()
        }
    }

    fn host_input(&self) -> HostInput {
        HostInput {
            live: self.live_os,
            authority_override: self.authority_override.clone(),
            #[cfg(test)]
            test_focus_refuses_input: self
                .test_desktop
                .windows
                .iter()
                .any(|window| window.focused && !self.accepts_input(window)),
            #[cfg(test)]
            release_log: std::sync::Arc::clone(&self.native_release_log),
        }
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn current_displays(&self) -> Vec<ComputerDisplay> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.displays.clone();
        }
        capture::enumerate_monitors()
    }

    /// Releases the input of a session that ends. The backend keeps what it cannot release now,
    /// and `poll` tries again when the ordinary desktop is back.
    fn retire_input(&mut self, pressed: PressedInput) {
        self.host_input().release_all(&pressed);
        if !pressed.held.lock().is_empty() {
            self.unreleased.push(pressed);
        }
    }

    fn release_retired_input(&mut self) {
        for pressed in std::mem::take(&mut self.unreleased) {
            self.retire_input(pressed);
        }
    }

    /// Pauses each session that `affects` selects, and reports it.
    fn pause_sessions(
        &mut self,
        affects: impl Fn(&str, &WindowsSession) -> bool,
        reason: ComputerBlockedReason,
        message: &str,
    ) {
        let host = self.host_input();
        for (tab_id, session) in &mut self.sessions {
            if !session.core.can_pause() || !affects(tab_id, session) {
                continue;
            }
            session.end_desktop_use(&host);
            self.hud.hide();
            session.core.pause(&mut self.events, reason, message);
        }
    }

    /// Pauses one session, and returns the error for the request that found the reason.
    fn pause_for_request(&mut self, tab_id: &str, (reason, message): CaptureStop) -> BackendError {
        self.pause_sessions(|tab, _| tab == tab_id, reason, &message);
        BackendError::protected_state(reason, message)
    }

    /// Begins, changes or ends the interruption of each active session. `cause` holds the message for
    /// the user while the separate desktop of Windows is visible.
    fn update_interruptions(&mut self, cause: Option<&str>) {
        let host = self.host_input();
        for session in self.sessions.values_mut() {
            match session.core.interrupt(&mut self.events, cause) {
                Some(InterruptionChange::Begin) => {
                    // Windows refuses a release during its separate desktop. `poll` repeats it later.
                    host.release_all(&session.pressed);
                    #[cfg(target_os = "windows")]
                    session.drop_gpu_state();
                    // The capture can fail before the interruption begins, and that is no defect.
                    session.capture_retry = frames::CaptureRetry::default();
                    diagnostics::clear(diagnostics::SCREEN_CAPTURE);
                }
                Some(InterruptionChange::End) => session.rec_keyframes.request(),
                Some(InterruptionChange::NewMessage) | None => {}
            }
        }
    }

    /// Checks the session of a request, and reads the present state of the desktop. A session with an
    /// interruption passes. A lost authority pauses the session.
    fn require_authorized(
        &mut self,
        tab_id: &str,
        generation: u64,
    ) -> Result<&WindowsSession, BackendError> {
        self.session_mut(tab_id)?.core.check(generation)?;
        let authority = self.current_authority();
        let cause = authority.interruption();
        if let WindowsAuthorityState::Blocked { reason, message } = authority {
            return Err(self.pause_for_request(tab_id, (reason, message)));
        }
        self.update_interruptions(cause);
        let session = &self.sessions[tab_id];
        if !session.core.is_interrupted()
            && has_new_layout(&session.displays, &self.current_displays())
        {
            let stop = (
                ComputerBlockedReason::SessionAuthorityLost,
                capture::DISPLAY_CHANGED_MESSAGE.into(),
            );
            return Err(self.pause_for_request(tab_id, stop));
        }
        Ok(&self.sessions[tab_id])
    }

    fn session_mut(&mut self, tab_id: &str) -> Result<&mut WindowsSession, BackendError> {
        self.sessions
            .get_mut(tab_id)
            .ok_or_else(|| BackendError::not_found(format!("computer session {tab_id} not found")))
    }

    /// Moves the next picture of the active display into the inbox. Waits at most `timeout` for it.
    #[cfg(target_os = "windows")]
    fn read_capture(
        session: &mut WindowsSession,
        permit: &CapturePermit,
        timeout: Duration,
    ) -> Result<CaptureRead, CaptureStop> {
        let now = Instant::now();
        let is_outdated = session.capture_src.as_ref().is_some_and(|source| {
            let stays_current = source.stays_current_without_reads();
            frames::is_outdated(stays_current, session.last_read, now)
        });
        if is_outdated {
            session.drop_gpu_state();
        }
        session.last_read = Some(now);
        let display = selected_windows_display(session, "")
            .map_err(|err| (ComputerBlockedReason::SessionAuthorityLost, err.message))?
            .clone();
        if session.capture_src.is_none() {
            if !session.capture_retry.is_due(now) {
                return Ok(CaptureRead::Nothing);
            }
            match capture::NativeWindowsCapture::open(&display) {
                Ok(source) => session.capture_src = Some(source),
                Err(loss) => {
                    return session
                        .apply_capture_loss(loss, now)
                        .map(|()| CaptureRead::Nothing);
                }
            }
        }
        let source = session
            .capture_src
            .as_mut()
            .expect("Windows capture source opened");
        let capture = || match source.acquire_gpu(permit, timeout.as_millis() as u32) {
            capture::CaptureAcquireResult::Frame(mut picture) => {
                session.capture_retry.succeeded();
                diagnostics::clear(diagnostics::SCREEN_CAPTURE);
                Ok(Some(frames::Captured {
                    is_damaged: picture.desktop_presented
                        || capture::union_dxgi_dirty_rects(&picture.dirty_rects).is_some(),
                    cursor: picture.cursor.take(),
                    picture,
                }))
            }
            capture::CaptureAcquireResult::Timeout => Ok(None),
            capture::CaptureAcquireResult::Lost(loss) => Err(loss),
        };
        let accepts = |picture: &capture::CapturedGpuFrame| {
            permit_picture((picture.width, picture.height), &display)
        };
        session.inbox.read(capture, accepts).or_else(|loss| {
            session
                .apply_capture_loss(loss, now)
                .map(|()| CaptureRead::Nothing)
        })
    }

    /// Brings the inbox up to date for a request. Waits up to `limit` for a change of the desktop,
    /// and longer for the first picture of a source.
    #[cfg(target_os = "windows")]
    fn refresh_capture(
        session: &mut WindowsSession,
        permit: &CapturePermit,
        limit: Duration,
    ) -> Result<(), CaptureStop> {
        let deadline = Instant::now() + FIRST_PICTURE_LIMIT;
        frames::wait_for_change(limit, |timeout| {
            Self::read_capture(session, permit, timeout)
        })?;
        while session.inbox.latest().is_none() && Instant::now() < deadline {
            if session.capture_src.is_none() {
                // Nothing waits for a change of the desktop until the next attempt.
                std::thread::sleep(FIRST_PICTURE_READ);
            }
            Self::read_capture(session, permit, FIRST_PICTURE_READ)?;
        }
        Ok(())
    }

    /// Returns the pixels of the active display, or `None` without a picture. Waits up to `limit`
    /// for a change of the desktop.
    #[cfg(target_os = "windows")]
    fn present_pixels(
        &mut self,
        tab_id: &str,
        permit: CapturePermit,
        limit: Duration,
    ) -> Result<Option<WindowsCapturePixels>, BackendError> {
        #[cfg(test)]
        if !self.live_os {
            return self.session_mut(tab_id).map(|_| None);
        }
        let session = self.session_mut(tab_id)?;
        if let Err(stop) = Self::refresh_capture(session, &permit, limit) {
            return Err(self.pause_for_request(tab_id, stop));
        }
        let pixels = session
            .inbox
            .latest()
            .zip(session.capture_src.as_ref())
            .and_then(|(picture, source)| source.readback_rgba(&permit, picture).ok());
        Ok(pixels)
    }

    #[cfg(not(target_os = "windows"))]
    fn present_pixels(
        &mut self,
        tab_id: &str,
        _permit: CapturePermit,
        _limit: Duration,
    ) -> Result<Option<WindowsCapturePixels>, BackendError> {
        self.session_mut(tab_id).map(|_| None)
    }

    /// Returns the picture of the active display for a reply.
    fn capture_for_request(
        &mut self,
        tab_id: &str,
        permit: CapturePermit,
    ) -> Result<WindowsCapturePixels, BackendError> {
        // Check desktop interruption and session authorization before touching DXGI capture, so a
        // separate Windows desktop (UAC/Winlogon) returns ComputerInterrupted instead of pausing
        // the session on a capture-open failure.
        let generation = self.session_mut(tab_id)?.core.generation();
        let _ = self
            .require_authorized(tab_id, generation)?
            .core
            .authorize_read(generation)?;
        #[cfg(test)]
        if let Some(picture) = self.test_desktop.picture.clone() {
            return Ok((picture.rgba, picture.width, picture.height));
        }
        if let Some(pixels) = self.present_pixels(tab_id, permit, Duration::ZERO)? {
            return Ok(pixels);
        }
        // The separate desktop of Windows can be the reason.
        let generation = self.session_mut(tab_id)?.core.generation();
        let session = self.require_authorized(tab_id, generation)?;
        let _ = session.core.authorize_read(generation)?;
        Err(session.missing_picture())
    }

    /// Returns the picture before or after an action, for the comparison of the two.
    fn capture_action_frame(
        &mut self,
        tab_id: &str,
        permit: CapturePermit,
        limit: Duration,
    ) -> Result<Option<RgbaFrame>, BackendError> {
        #[cfg(test)]
        if !self.live_os {
            self.test_desktop.action_captures += 1;
            return Ok(self.test_desktop.picture.clone());
        }
        let pixels = self.present_pixels(tab_id, permit, limit)?;
        Ok(pixels.map(|(rgba, width, height)| RgbaFrame {
            width,
            height,
            rgba,
        }))
    }

    /// Returns the window that receives keyboard input.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn focused_window(&self) -> Option<ComputerWindow> {
        #[cfg(test)]
        if !self.live_os {
            let windows = &self.test_desktop.windows;
            return windows.iter().find(|window| window.focused).cloned();
        }
        accessibility::focused_window()
    }

    /// Returns the window that receives pointer input at a point of the desktop.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn window_at(&self, (x, y): (f64, f64)) -> Option<ComputerWindow> {
        #[cfg(test)]
        if !self.live_os {
            let windows = &self.test_desktop.windows;
            return windows
                .iter()
                .find(|window| {
                    window.bounds.is_some_and(|area| {
                        (area.x..area.x + area.width).contains(&x)
                            && (area.y..area.y + area.height).contains(&y)
                    })
                })
                .cloned();
        }
        let (x, y) = input::desktop_pixel((x, y));
        accessibility::window_at(x, y)
    }

    /// Reports whether Windows passes the input of the companion to a window.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn accepts_input(&self, window: &ComputerWindow) -> bool {
        #[cfg(test)]
        if !self.live_os {
            return !self.test_desktop.elevated_pids.contains(&window.pid);
        }
        u32::try_from(window.pid).is_ok_and(accessibility::process_accepts_input)
    }

    /// Lists the visible windows that have a title.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn titled_windows(&self, displays: &[ComputerDisplay]) -> Vec<ComputerWindow> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.windows.clone();
        }
        accessibility::list_titled_windows(displays)
    }

    fn uia_nodes(
        &mut self,
        window: &ComputerWindow,
        search: &ElementSearch,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<accessibility::UiaNodes, accessibility::NoAnswer> {
        #[cfg(test)]
        if !self.live_os {
            self.change_test_authority();
            meanwhile.poll(self);
            if self.test_desktop.is_hung {
                return Err(accessibility::NoAnswer);
            }
            return Ok(self.test_desktop.search(window, search));
        }
        accessibility::query_live_uia_nodes(window, search, &mut || meanwhile.poll(self))
    }

    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn uia_hit(&self, point: (f64, f64), max_nodes: usize) -> Vec<accessibility::UiaNode> {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.hit(point);
        }
        let (x, y) = input::desktop_pixel(point);
        accessibility::hit(x, y, max_nodes)
    }

    /// The result of the queries `snapshot` and `find`: elements of the focused window.
    fn search_elements(
        &mut self,
        (tab_id, session_generation): (&str, u64),
        display: &ComputerDisplay,
        search: &ElementSearch,
        preserve_refs: bool,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<ComputerSnapshot, BackendError> {
        let window = self.focused_window();
        let found = match &window {
            Some(window) => match self.uia_nodes(window, search, meanwhile) {
                Ok(found) => found,
                Err(accessibility::NoAnswer) if search.waiting => accessibility::UiaNodes {
                    is_truncated: true,
                    is_unanswered: true,
                    ..Default::default()
                },
                Err(accessibility::NoAnswer) => {
                    return Err(BackendError::unavailable(NO_ANSWER_MESSAGE))
                }
            },
            None => accessibility::UiaNodes::default(),
        };
        let nodes = found.nodes.into_iter();
        let candidates = nodes.filter_map(|node| {
            let handle = node.handle.clone()?.in_window(window.as_ref());
            let mut element = accessibility::element_from_node(node, window.as_ref(), display);
            if search.context {
                element.parent = handle.parent_label();
            }
            Some((element, handle))
        });
        let session = &self.sessions[tab_id];
        let (elements, handles) = session.elements.selected(
            &session.core.shots,
            search,
            candidates,
            accessibility::UiaHandle::is_inside,
        )?;
        let found = FoundElements {
            elements,
            incomplete: found.is_truncated.then(|| search.incomplete()),
            notice: window
                .filter(|_| found.is_unanswered)
                .map(|window| inspect::unanswered(&window.app_name)),
        };
        let WindowsSession { core, elements, .. } = self.session_mut(tab_id)?;
        let keep = |shots: &mut ShotRing, found: Vec<Element>| {
            let found = found.into_iter().zip(handles).collect();
            elements.register(shots, search.source(), found)
        };
        inspect::search_result(core, session_generation, found, preserve_refs, keep)
    }

    /// Reports whether the wheel can reach the focused window in place of the window under the
    /// pointer.
    #[cfg_attr(
        not(test),
        expect(
            clippy::unused_self,
            reason = "only a test desktop is a part of the backend"
        )
    )]
    fn wheel_reaches_focus(&self) -> bool {
        #[cfg(test)]
        if !self.live_os {
            return self.test_desktop.wheel_reaches_focus;
        }
        input::wheel_reaches_focus()
    }

    /// Returns the element at a point of the desktop.
    fn element_at(
        &self,
        point: (f64, f64),
        display: &ComputerDisplay,
    ) -> Option<(Element, accessibility::UiaHandle)> {
        let node = self.uia_hit(point, 1).into_iter().next()?;
        let window = self.window_at(point);
        let handle = node.handle.clone()?.in_window(window.as_ref());
        let element = accessibility::element_from_node(node, window.as_ref(), display);
        Some((element, handle))
    }

    /// Refuses an action whose expectation does not hold, or whose input Windows would discard,
    /// because its receiver has higher rights. A release always passes. `points` is the result of
    /// `reached_points`.
    fn authorize_input(
        &self,
        action: &Action<Place>,
        points: &[(f64, f64)],
    ) -> Result<(), BackendError> {
        if action.operation.is_release() {
            return Ok(());
        }
        let focused = self.focused_window();
        action::require_expected_target(action, focused.as_ref())?;
        let reaches_focus = match action.operation {
            Operation::Key { .. } | Operation::Type(_) => true,
            Operation::Scroll { .. } => self.wheel_reaches_focus(),
            _ => false,
        };
        let receivers = points.iter().filter_map(|point| self.window_at(*point));
        for window in receivers.chain(focused.filter(|_| reaches_focus)) {
            if !self.accepts_input(&window) {
                return Err(BackendError::unavailable(INPUT_REFUSED_MESSAGE));
            }
        }
        Ok(())
    }
}

impl PlatformBackend for WindowsBackend {
    fn availability(&self) -> ComputerAvailability {
        let encoders = capture::probe_encoders();
        ComputerAvailability {
            os: "windows".into(),
            companion_installed: true,
            companion_connected: true,
            screen_recording_granted: true,
            accessibility_granted: true,
            virtual_mode_available: false,
            virtual_backend: String::new(),
            hw_encoders: encoders,
            h264_decode_available: capture::has_h264_decoder(),
            diagnostics: diagnostics::lines(),
            ..Default::default()
        }
    }

    fn configure(&mut self, panic_hotkey: PanicHotkey, _wayland_restore_token: String) {
        self.update_policy(panic_hotkey);
    }

    fn session_core(&mut self, tab_id: &str) -> Result<&mut SessionCore, BackendError> {
        self.session_mut(tab_id).map(|session| &mut session.core)
    }

    /// The stop shortcut is the only input of the local user that ends the remote control.
    fn pause_stopped(&mut self) {
        self.pause_sessions(
            |_, session| session.core.is_stopped(),
            ComputerBlockedReason::LocalKillSwitch,
            STOP_SHORTCUT_PRESSED,
        );
    }

    fn update_policy(&mut self, panic_hotkey: PanicHotkey) {
        self.hud.set_panic_hotkey(panic_hotkey);
        #[cfg(target_os = "windows")]
        input::STOP_SHORTCUT.set(panic_hotkey);
    }

    fn start_session(
        &mut self,
        req: StartSessionRequest,
    ) -> Result<StartSessionResponse, BackendError> {
        let gen = req.session_generation;
        let permit = self.stop.permit();
        let present = self.sessions.get(&req.tab_id).map(|session| &session.core);
        SessionCore::check_start(present, gen)?;
        // Windows has no virtual desktop session. A session of any other mode would show and
        // control the desktop of the user, also during the Private Entry of another session.
        if ComputerSessionMode::try_from(req.mode) != Ok(ComputerSessionMode::Physical) {
            return Err(BackendError::unavailable(
                "Windows companion supports interactive PHYSICAL user-session control only",
            ));
        }
        self.monitors
            .ensure_running(self.live_os, &self.stop)
            .map_err(|detail| {
                BackendError::unavailable(format!(
                        "LeapMux cannot watch for the stop shortcut or for the end of the login, so it does not start. {detail}"
                    ),
                )
            })?;
        let authority = self.current_authority();
        let cause = authority.interruption();
        if let WindowsAuthorityState::Blocked { reason, message } = authority {
            return Err(BackendError::protected_state(reason, message));
        }

        if self.live_os {
            capture::init_per_monitor_dpi_v2();
        }
        let displays = self.current_displays();
        if displays.is_empty() {
            return Err(BackendError::unavailable(
                "no active Windows monitors found",
            ));
        }
        let active_display_id = if req.display_id.is_empty() {
            displays
                .iter()
                .find(|d| d.primary)
                .or_else(|| displays.first())
                .map_or_else(|| "win-1".into(), |d| d.display_id.clone())
        } else {
            req.display_id
        };
        if !displays
            .iter()
            .any(|display| display.display_id == active_display_id)
        {
            return Err(BackendError::not_found(
                "The selected Windows display is unavailable",
            ));
        }
        let virtual_bounds = VirtualDesktopBounds::from_displays(&displays);

        if self.live_os {
            // Ensure HUD window is capture-excluded (`WDA_EXCLUDEFROMCAPTURE`) before streaming.
            self.hud
                .ensure_native()
                .map_err(BackendError::host_paused)?;
        }

        let core = SessionCore::new(&req.tab_id, gen, Some(permit.clone()));
        let pressed = PressedInput::new(virtual_bounds);
        let held = pressed.held.clone();
        let mut release = self.host_input().into_release(virtual_bounds);
        let release_at_stop = self
            .stop
            .release_at_stop(permit, move || held.lock().release_all(&mut release));
        // A viewer comes only with a later configuration.
        let live_config = MediaStreamConfig::default();
        if let Some(replaced) = self.sessions.remove(&req.tab_id) {
            self.retire_input(replaced.pressed);
        }
        self.sessions.insert(
            req.tab_id,
            WindowsSession {
                core,
                active_display_id: active_display_id.clone(),
                displays: displays.clone(),
                pressed,
                _release_at_stop: release_at_stop,
                elements: KnownElements::default(),
                recording_id: String::new(),
                recording_active: false,
                rec_keyframes: KeyframeSchedule::default(),
                capture_retry: frames::CaptureRetry::default(),
                rec_frame_seq: 0,
                rec_pace: RecordingPace::default(),
                rec_waiting: false,
                #[cfg(target_os = "windows")]
                rec_size: None,
                audio_enabled: false,
                target_bitrate_kbps: stream_bitrate_kbps(&live_config, (0, 0)),
                #[cfg(target_os = "windows")]
                capture_src: None,
                #[cfg(target_os = "windows")]
                last_read: None,
                #[cfg(target_os = "windows")]
                inbox: frames::CaptureInbox::default(),
                #[cfg(target_os = "windows")]
                live_enc: VideoEncoder::default(),
                #[cfg(target_os = "windows")]
                rec_enc: VideoEncoder::default(),
                #[cfg(target_os = "windows")]
                rec_still: None,
                wasapi: None,
                low_stream: None,
                #[cfg(target_os = "windows")]
                live_rate: (0, 0),
                #[cfg(target_os = "windows")]
                separate_cursor: false,
                #[cfg(target_os = "windows")]
                cursor_shape: None,
                live_config,
            },
        );
        // A session can start during the separate desktop. It then begins with an interruption.
        self.update_interruptions(cause);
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
            self.retire_input(session.pressed);
            self.hud.hide();
        }
        Ok(())
    }

    fn update_stream_config(&mut self, req: UpdateStreamConfigRequest) -> Result<(), BackendError> {
        let session = self.sessions.get_mut(&req.tab_id).ok_or_else(|| {
            BackendError::not_found(format!("computer session {} not found", req.tab_id))
        })?;
        session.core.check(req.session_generation)?;
        selected_windows_display(session, &req.display_id)?;
        if !req.display_id.is_empty() && req.display_id != session.active_display_id {
            session.active_display_id = req.display_id;
            // The next display can work although the last one failed.
            session.capture_retry = frames::CaptureRetry::default();
            if self.hud.state.visible {
                self.hud.set_display(selected_windows_display(session, "")?);
            }
            #[cfg(target_os = "windows")]
            {
                session.drop_gpu_state();
                session.cursor_shape = None;
            }
        }
        let low_config = req.low_tier_config;
        let has_low_tier = session.core.configure_low_tier(low_config.as_ref());
        if let Some(config) = low_config.filter(|_| has_low_tier) {
            let low = session.low_stream.get_or_insert_with(|| WindowsLiveTier {
                config: MediaStreamConfig::default(),
                #[cfg(target_os = "windows")]
                encoder: VideoEncoder::default(),
                #[cfg(target_os = "windows")]
                rate: (0, 0),
            });
            low.config = config;
        } else {
            session.low_stream = None;
        }
        if let Some(cfg) = req.stream_config {
            session.core.configure(&cfg);
            #[cfg(target_os = "windows")]
            {
                session.separate_cursor = cfg.separate_cursor;
                if !session.core.viewer_has_size() {
                    session.live_enc.close();
                    if !session.recording_active {
                        session.drop_gpu_state();
                    }
                }
                let capture_audio = self.live_os
                    && session.core.viewer_has_size()
                    && cfg.enable_audio
                    && !session.core.is_private();
                if capture_audio {
                    if session.wasapi.is_none() {
                        session.wasapi = Some(capture::NativeWasapiLoopback::start(true));
                    }
                } else {
                    session.wasapi = None;
                }
            }
            session.audio_enabled = cfg.enable_audio;
            if let Some(ref wasapi) = session.wasapi {
                wasapi.set_enabled(cfg.enable_audio && !session.core.is_private());
            }
            // The next picture opens the encoder again when its rate differs.
            let display = selected_windows_display(session, "")?;
            let (width, height) = (display.physical_width, display.physical_height);
            let picture = crate::flow::stream_dimensions(width as u32, height as u32, &cfg);
            session.target_bitrate_kbps = stream_bitrate_kbps(&cfg, picture);
            session.live_config = cfg;
        }
        Ok(())
    }

    fn apply_media_feedback(&mut self, req: MediaFeedbackPush) -> Result<(), BackendError> {
        self.session_mut(&req.tab_id)?.core.apply_feedback(&req)
    }

    fn start_recording_encoder(
        &mut self,
        req: StartRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        self.require_authorized(&req.tab_id, req.session_generation)?
            .core
            .check_recording(req.session_generation)?;
        let session = self.session_mut(&req.tab_id)?;
        session.recording_id = req.recording_id;
        session.recording_active = true;
        session.rec_keyframes = KeyframeSchedule::new(req.keyframe_interval_ms);
        session.rec_frame_seq = 0;
        session.rec_pace = RecordingPace::default();
        session.rec_waiting = false;
        #[cfg(target_os = "windows")]
        {
            session.rec_enc = VideoEncoder::default();
            session.rec_still = None;
            session.rec_size = None;
        }
        Ok(())
    }

    fn stop_recording_encoder(
        &mut self,
        req: StopRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        let is_recording = self.sessions.get(&req.tab_id).is_some_and(|session| {
            session.recording_active && session.recording_id == req.recording_id
        });
        if !is_recording {
            return Ok(());
        }
        #[cfg(target_os = "windows")]
        self.finish_recording(&req.tab_id);
        let session = self.session_mut(&req.tab_id)?;
        session.recording_active = false;
        session.recording_id.clear();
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

        #[cfg(target_os = "windows")]
        {
            let (w, h) = (picture.width, picture.height);
            let target = job.target;
            let unavailable = BackendError::unavailable;
            let encoder = self.transcoders.entry(job.stream_id).or_default();
            let only_target = MediaStreamConfig {
                supported_codecs: vec![target as i32],
                ..Default::default()
            };
            if encoder.select(&only_target, (w, h)) != target {
                return Err(unavailable(format!(
                    "Windows has no working encoder for {}",
                    target.as_str_name()
                )));
            }
            let size = capture::encoder_dimensions(w as usize, h as usize);
            if !encoder.is_ready(target, |open| open.dimensions() == size) {
                let open = |first| {
                    let (width, height) = size;
                    let rate = job.bitrate_kbps;
                    capture::NativeMfVideoEncoder::open(
                        target,
                        width,
                        height,
                        RECORDING_FPS,
                        rate,
                        None,
                        first,
                    )
                };
                encoder.open(target, open).map_err(unavailable)?;
            }
            let frames = encoder.run(|open| {
                open.encode_rgba_now(&picture.rgba, (w, h), job.force_keyframe)
                    .map(|frame| vec![frame])
            });
            let mut frames = frames.expect("the encoder is open").map_err(unavailable)?;
            Ok(TranscodeFrameResponse {
                frame: frames.pop(),
            })
        }

        #[cfg(not(target_os = "windows"))]
        {
            let _ = picture;
            Err(BackendError::unavailable(
                "Windows Media Foundation H.264 transcoding is only available on Windows",
            ))
        }
    }

    fn end_transcode_stream(&mut self, stream_id: &str) {
        #[cfg(target_os = "windows")]
        self.transcoders.remove(stream_id);
        #[cfg(not(target_os = "windows"))]
        let _ = stream_id;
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
        let display =
            selected_windows_display(session, inspect::requested_display(&query))?.clone();
        if matches!(query, Query::Screenshot(_) | Query::Ocr(_))
            && display.display_id != session.active_display_id
        {
            return Err(BackendError::invalid_argument(
                "Select the requested Windows display before capturing it",
            ));
        }

        let result = match query {
            Query::Displays(()) => InspectResult::Displays(ComputerDisplayList {
                displays: self.session_mut(&req.tab_id)?.displays.clone(),
            }),
            Query::Windows(()) => {
                let displays = self.session_mut(&req.tab_id)?.displays.clone();
                InspectResult::Windows(ComputerWindowList {
                    windows: self.titled_windows(&displays),
                })
            }
            Query::Apps(()) => {
                let displays = self.session_mut(&req.tab_id)?.displays.clone();
                let mut apps = BTreeMap::new();
                for window in self.titled_windows(&displays) {
                    apps.entry(window.app_id.clone())
                        .or_insert_with(|| ComputerApp {
                            app_id: window.app_id,
                            name: window.app_name,
                            pid: window.pid,
                            frontmost: window.focused,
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
                let shots = &self.session_mut(&req.tab_id)?.core.shots;
                let element = shots.element(&ref_id).map_err(BackendError::not_found)?;
                InspectResult::Element(inspect::element(&ref_id, element))
            }
            Query::Screenshot(query) => {
                let (rgba, w, h) = self.capture_for_request(&req.tab_id, permit)?;
                let image = if query.format() == StillImageFormat::Jpeg {
                    media::encode_rgba_to_jpeg(&rgba, w, h, 85)
                } else {
                    media::encode_rgba_to_png(&rgba, w, h)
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
                let (rgba, w, h) = self.capture_for_request(&req.tab_id, permit)?;
                let request = RecognitionRequest {
                    tab_id: req.tab_id,
                    session_generation: gen,
                    preserve_refs: query.preserve_refs,
                    text: query.text,
                };
                let frame = RgbaFrame {
                    width: w,
                    height: h,
                    rgba,
                };
                let active = self.session_mut(&request.tab_id)?.core.active_time();
                let job =
                    move |deadline| recognize(frame, query.region, &display, deadline, &active);
                return Ok(Inspection::Recognize(request, Box::new(job)));
            }
            Query::Clipboard(()) => InspectResult::Clipboard(if self.live_os {
                self.clipboard.read().into_readable()?
            } else {
                String::new()
            }),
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
        let display = selected_windows_display(session, &inner.display_id)?.clone();

        let pick = if let Some((element, handle)) = self.element_at((inner.x, inner.y), &display) {
            let session = self.session_mut(&req.tab_id)?;
            let found = vec![(element.clone(), handle)];
            let ref_id = session
                .elements
                .register(&mut session.core.shots, RefSource::Pick, found)
                .remove(0);
            accessibility::pick_of_element(element, ref_id, display.display_id, gen)
        } else {
            ComputerPick {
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
            }
        };
        Ok(HitTestResponse { pick: Some(pick) })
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
        let mut action = Action::parse(action)?;
        let live = self.live_os;
        let gen = req.session_generation;
        let session = self.require_authorized(&req.tab_id, gen)?;
        let mut permit = session.core.authorize_input(gen)?;
        let session = &self.sessions[&req.tab_id];
        // A modifier of an ended session that is still down also counts for a hot key.
        let held = std::iter::once(&session.pressed)
            .chain(&self.unreleased)
            .flat_map(|pressed| pressed.held.lock().modifiers().collect::<Vec<_>>());
        action::refuse_stop_shortcut(&action.operation, held, self.hud.panic_hotkey())?;
        action::refuse_program(&action.operation)?;
        if let Operation::Key {
            phase,
            key,
            modifiers,
        } = &mut action.operation
        {
            let stroke = input::key_stroke(key);
            if *phase == KeyPhase::Up {
                // Another layout can have no key for a name that went down before.
                if stroke.is_none() && session.pressed.held.lock().code_of(key).is_none() {
                    return Err(BackendError::invalid_argument("unknown key"));
                }
            } else {
                let stroke = stroke.ok_or_else(|| BackendError::invalid_argument("unknown key"))?;
                for modifier in stroke.modifiers {
                    if !modifiers.contains(&modifier) {
                        modifiers.push(modifier);
                    }
                }
            }
        }
        let display = selected_windows_display(session, "")?.clone();

        let compare =
            req.verify_effect && action.operation.shows_on_desktop() && !session.core.is_private();
        let before_frame = if compare {
            let capture = session.core.authorize_read(gen)?;
            let frame = self.capture_action_frame(&req.tab_id, capture, Duration::ZERO)?;
            let session = self.require_authorized(&req.tab_id, gen)?;
            permit = session.core.authorize_input(gen)?;
            frame
        } else {
            None
        };
        let purpose = if matches!(action.operation, Operation::Fill { .. }) {
            Use::Fill
        } else {
            Use::Click
        };
        let shots = &self.sessions[&req.tab_id].core.shots;
        let expected = action::expected_elements(shots, &action.operation)?;
        let mut desktop = ActionDesktop {
            used_value_pattern: false,
            backend: self,
            tab_id: &req.tab_id,
            generation: gen,
            display: &display,
            meanwhile,
        };
        let element = action::locate_elements(expected, &mut action.operation, |expected| {
            target::locate(&mut desktop, &permit, expected, purpose)
        })?;
        let action = action.locate(&self.sessions[&req.tab_id].core.shots, &display)?;
        // The capture takes time, so the checks of the receiver come after it.
        let points = reached_points(&action.operation, || {
            if live {
                input::pointer_position()
            } else {
                Some(self.sessions[&req.tab_id].pressed.held.lock().cursor)
            }
        })?;
        self.authorize_input(&action, &points)?;
        let operation = action.operation;
        // The read of the element can take seconds. An action that LeapMux sends directly to the
        // element, as below, has happened also when the permit ends after it.
        permit.check()?;
        let mut filled = None;
        if let Operation::Fill { target, text } = &operation {
            let field = if let Some(field) = &element {
                field
            } else {
                &target::field_of(self.uia_hit(target.point, MAX_HIT_NODES))?
            };
            let mut desktop = ActionDesktop {
                used_value_pattern: false,
                backend: self,
                tab_id: &req.tab_id,
                generation: gen,
                display: &display,
                meanwhile,
            };
            let place = (target.point, text.as_str());
            let result = target::fill(&mut desktop, &permit, field, place)?;
            filled = Some((result, desktop.used_value_pattern));
        }
        let is_invoked = match (&operation, &element) {
            (
                Operation::Pointer {
                    kind,
                    button,
                    modifiers,
                    ..
                },
                Some(target),
            ) => {
                let held = self.sessions[&req.tab_id].pressed.held.lock();
                let is_plain = is_plain_click(*kind, *button, modifiers, &held);
                drop(held);
                // Invoking a row can open its file. A single click should select the row.
                let is_row = accessibility::is_row(&target.element.control_type);
                let handle = target
                    .element
                    .handle
                    .as_ref()
                    .filter(|_| is_plain && !is_row);
                handle.is_some_and(|handle| self.invoke(&permit, handle))
            }
            _ => false,
        };

        let host = self.host_input();
        let session = self.sessions.get_mut(&req.tab_id).ok_or_else(|| {
            BackendError::not_found(format!("computer session {} not found", req.tab_id))
        })?;
        if operation.is_pointer_input() {
            session.core.note_pointer(Instant::now());
        }
        if let Operation::App {
            verb: AppVerb::Open,
            app,
        } = &operation
        {
            if !accessibility::is_packaged_app_id(app) {
                return Err(BackendError::invalid_argument(
                    "give a registered Windows application ID",
                ));
            }
            let app = app.clone();
            let job = Box::new(move |_| {
                permit.check()?;
                let is_open = live && accessibility::open_packaged_app(&permit, &app);
                action::require_dispatched(&permit, is_open)
            });
            let action = StartedAction {
                tab_id: req.tab_id,
                session_generation: gen,
                operation,
                display,
                is_compared: compare,
                before: before_frame,
            };
            return Ok(Execution::Start(Box::new(action), job));
        }
        let mut input = session.pressed.input(&permit, host);
        let titled_windows = || {
            if live {
                Ok(accessibility::list_titled_windows(&session.displays))
            } else {
                Err(action::unavailable())
            }
        };

        let dispatched = match &operation {
            Operation::Key {
                phase,
                key,
                modifiers,
            } => input.key_action(*phase, key, modifiers.clone()),
            Operation::Type(text) => send_text(
                &mut input,
                &mut self.clipboard,
                text,
                input::needs_paste(text),
            )?,
            Operation::Pointer {
                kind,
                target,
                end,
                button,
                modifiers,
            } => {
                let end = end.as_ref().map(|end| end.point);
                is_invoked
                    || input.pointer_action(*kind, target.point, end, *button, modifiers.clone())
            }
            Operation::Scroll {
                target,
                delta: (delta_x, delta_y),
                modifiers,
            } => input.with_modifiers(modifiers.clone(), |input| {
                target
                    .as_ref()
                    .is_none_or(|target| input.move_pointer(target.point))
                    && (!live || input::send_mouse_scroll(&permit, *delta_x, *delta_y))
            }),
            Operation::Fill { .. } => filled.is_some(),
            #[cfg(test)]
            Operation::ClipboardWrite(_) if !live => self.test_desktop.takes_clipboard,
            Operation::ClipboardWrite(text) => live && self.clipboard.write(&permit, text),
            Operation::App { verb, app } => {
                let windows = titled_windows()?;
                let target = find_window(&windows, |window| {
                    window.app_id.eq_ignore_ascii_case(app)
                        || window.app_name.eq_ignore_ascii_case(app)
                        || app.parse::<i32>() == Ok(window.pid)
                })?;
                if *verb == AppVerb::Focus {
                    target.focused
                        || accessibility::control_window(&permit, target, WindowChange::Focus)
                } else {
                    windows
                        .iter()
                        .filter(|window| window.pid == target.pid)
                        .all(|window| {
                            accessibility::control_window(&permit, window, WindowChange::Close)
                        })
                }
            }
            // `refuse_program` refused it already.
            Operation::Run(_) => false,
            Operation::Menu(path) => {
                let windows = titled_windows()?;
                let target = find_window(&windows, |window| window.focused)?;
                let selected = accessibility::select_menu_item(&permit, target, path);
                menu_result(&permit, path, selected)?;
                true
            }
            Operation::Window { id, change } => {
                let windows = titled_windows()?;
                let target = find_window(&windows, |window| window.window_id == *id)?;
                accessibility::control_window(&permit, target, *change)
            }
        };
        let action = StartedAction {
            tab_id: req.tab_id.clone(),
            session_generation: gen,
            operation,
            display: display.clone(),
            is_compared: compare,
            before: before_frame,
        };
        let result = action::require_dispatched(&permit, dispatched);
        let mut reply = self.finish_action(action, result)?;
        if let Some((filled, used_value_pattern)) = filled.filter(|_| req.verify_effect) {
            let mut desktop = ActionDesktop {
                used_value_pattern: false,
                backend: self,
                tab_id: &req.tab_id,
                generation: gen,
                display: &display,
                meanwhile,
            };
            let (text, shown) = target::filled_text(&mut desktop, &permit, filled);
            reply.effect = reply.effect.map(|effect| {
                use crate::proto::leapmux::v1::ComputerActionEffectStatus::{Confirmed, Unverified};
                let mut effect = action::filled_effect(effect, &text, &shown);
                if used_value_pattern && effect.status() == Confirmed {
                    effect.set_status(Unverified);
                    effect.error_message = "Windows shows the requested text. Check that the application accepted it before continuing.".into();
                }
                effect
            });
        }
        Ok(Execution::Reply(reply))
    }

    fn finish_action(
        &mut self,
        action: StartedAction,
        result: Result<(), BackendError>,
    ) -> Result<ExecuteActionResponse, BackendError> {
        let StartedAction {
            tab_id,
            session_generation: gen,
            operation,
            display,
            is_compared,
            before,
        } = action;
        if result.is_err() {
            // The separate desktop of Windows can be the reason.
            let session = self.require_authorized(&tab_id, gen)?;
            let _ = session.core.authorize_input(gen)?;
        }
        result?;

        let effect = if is_compared {
            // The action can open the separate desktop, such as the one for a permission. It
            // succeeded then, and only the picture after it is missing. Without a picture from before
            // the action, there is nothing to compare.
            let session = self.require_authorized(&tab_id, gen)?;
            let capture = session.core.authorize_read(gen).ok();
            let after = match capture.filter(|_| before.is_some()) {
                Some(permit) => self.capture_action_frame(&tab_id, permit, ACTION_RESULT_LIMIT)?,
                None => None,
            };
            action_diff(before, after, &display)
        } else {
            action_diff(None, None, &display)
        };
        Ok(ExecuteActionResponse {
            effect: Some(operation.proven_effect(effect)),
            pointer: action::reported_pointer(&operation),
        })
    }

    fn release_held_inputs(
        &mut self,
        tab_id: &str,
        session_generation: u64,
    ) -> Result<ReleaseHeldInputsResponse, BackendError> {
        // An input of an ended session is still down for every other session.
        self.release_retired_input();
        let is_retired_input_released = self.unreleased.is_empty();
        let host = self.host_input();
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return Ok(ReleaseHeldInputsResponse {
                held_inputs_released: is_retired_input_released,
            });
        };
        session.core.check_generation(session_generation)?;
        host.release_all(&session.pressed);
        let is_released = session.pressed.held.lock().is_empty();
        Ok(ReleaseHeldInputsResponse {
            held_inputs_released: is_retired_input_released && is_released,
        })
    }

    fn update_overlay(&mut self, req: UpdateOverlayRequest) -> Result<(), BackendError> {
        if let Some(session) = self.sessions.get_mut(&req.tab_id) {
            if session.core.check(req.session_generation).is_err() {
                return Ok(());
            }
            self.hud.apply(&req, selected_windows_display(session, "")?);
            if req.private_entry == session.core.is_private() {
                return Ok(());
            }
            let events = &mut self.events;
            if session.core.set_private_entry(events, req.private_entry) {
                session.recording_active = false;
                session.recording_id.clear();
                session.low_stream = None;
                #[cfg(target_os = "windows")]
                {
                    session.rec_enc.close();
                    session.rec_still = None;
                }
            }
            if let Some(ref wasapi) = session.wasapi {
                // No sound from before the change reaches the viewer after it.
                wasapi.flush_privacy();
                wasapi.set_enabled(session.audio_enabled && !session.core.is_private());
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
        #[cfg(target_os = "windows")]
        {
            Ok(Box::new(move |deadline| {
                let frames = capture::decode_fmp4_with_mf(
                    &req.mp4_path,
                    req.start_offset_ms,
                    req.max_frames,
                    req.target_fps,
                    deadline,
                )
                .map_err(BackendError::unavailable)?;
                // A paced page after the last frame is empty. A request for one frame must get it.
                if frames.is_empty() && req.target_fps == 0 {
                    return Err(BackendError::not_found(format!(
                        "no decodable frame at offset_ms={} in {}",
                        req.start_offset_ms, req.mp4_path
                    )));
                }
                Ok(DecodeRecordingFramesResponse { frames })
            }))
        }
        #[cfg(not(target_os = "windows"))]
        Err(BackendError::unavailable(
            "Windows Media Foundation fMP4 decoding is only available on Windows",
        ))
    }

    fn drain_events(&mut self) -> Vec<BackendEvent> {
        std::mem::take(&mut self.events)
    }

    fn poll(&mut self, media_ready: bool) -> Vec<BackendEvent> {
        // 1. Follow the stop shortcut, and the threads that watch for it and for the end of the login.
        self.pause_stopped();
        if !self.monitors.are_running() {
            self.pause_sessions(
                |_, session| session.core.is_active(),
                ComputerBlockedReason::SessionAuthorityLost,
                "LeapMux can no longer watch for the stop shortcut or for the end of the login. Hand control back to try again",
            );
        }

        let is_watched = self.sessions.values().any(WindowsSession::is_watched);
        self.display_power.set_watched(is_watched);

        // 2. Check the connection of the login session, the separate desktop and the displays.
        let authority = self.current_authority();
        let cause = authority.interruption();
        if let WindowsAuthorityState::Blocked { reason, message } = authority {
            self.pause_sessions(|_, _| true, reason, &message);
            return self.drain_events();
        }
        self.update_interruptions(cause);
        let has_desktop = cause.is_none();

        self.release_retired_input();
        let host = self.host_input();
        for session in self.sessions.values_mut() {
            // The desktop can now receive a release that the separate desktop or a program with
            // higher rights prevented, also of an active session.
            host.release_overdue(&session.pressed);
            // Nobody gets the control while an input is still down, so the handback waits for the
            // desktop that takes the release.
            if has_desktop || session.pressed.held.lock().is_empty() {
                session.core.desktop_returned(&mut self.events);
            }
        }

        if has_desktop
            && self
                .sessions
                .values()
                .any(|session| session.core.is_active())
        {
            let displays = self.current_displays();
            self.pause_sessions(
                |_, session| {
                    session.core.is_active() && has_new_layout(&session.displays, &displays)
                },
                ComputerBlockedReason::SessionAuthorityLost,
                capture::DISPLAY_CHANGED_MESSAGE,
            );
        }

        #[cfg(target_os = "windows")]
        if has_desktop {
            self.hud.restore_if_needed();
        }
        if !media_ready {
            return self.drain_events();
        }
        // 3. Emit authorized live video, separate recording encoder chunks, and WASAPI audio.
        #[cfg(target_os = "windows")]
        if self.live_os {
            let tab_ids: Vec<String> = self.sessions.keys().cloned().collect();
            for tab_id in tab_ids {
                if let Err((reason, message)) = self.stream_session(&tab_id) {
                    self.pause_sessions(|tab, _| tab == tab_id, reason, &message);
                }
            }
        }
        self.drain_events()
    }

    fn shutdown(&mut self) {
        let sessions = std::mem::take(&mut self.sessions);
        for session in sessions.values() {
            self.retire_input(session.pressed.clone());
        }
        self.release_retired_input();
        // Nothing controls the desktop from here on. The indicator ends before the encoders and the
        // threads, because a driver or an application that does not answer can delay their end.
        self.hud.destroy();
        drop(sessions);
        #[cfg(target_os = "windows")]
        self.transcoders.clear();
        self.monitors = HostMonitors::default();
        self.display_power.set_watched(false);
        self.clipboard.close();
    }
}

#[cfg(target_os = "windows")]
impl WindowsBackend {
    /// Queues each picture that the recording of a session still misses.
    fn finish_recording(&mut self, tab_id: &str) {
        let is_waiting = self.sessions.get_mut(tab_id).is_some_and(|session| {
            // A change that came too early for the frame rate needs no further wait.
            session.rec_pace = RecordingPace::default();
            session.rec_waiting
        });
        if self.live_os && is_waiting {
            if let Err((reason, message)) = self.stream_session(tab_id) {
                // The pause also drops the pictures of the recording.
                self.pause_sessions(|tab, _| tab == tab_id, reason, &message);
                return;
            }
        }
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return;
        };
        let last = session.rec_enc.run(capture::NativeMfVideoEncoder::finish);
        for video in last.and_then(Result::ok).unwrap_or_default() {
            session.emit_recorded(&mut self.events, video);
        }
        session.rec_enc.close();
        session.rec_still = None;
    }

    /// Queues the sound, the pointer, the video and the recording of one session.
    ///
    /// # Errors
    /// Returns the reason when the capture must stop. The caller then pauses the session.
    fn stream_session(&mut self, tab_id: &str) -> Result<(), CaptureStop> {
        let Some(session) = self.sessions.get_mut(tab_id) else {
            return Ok(());
        };

        // 3a. Drain the sound, also during an interruption. The capture is off during Private Entry.
        if session.core.viewer_has_size() && session.audio_enabled {
            if let Some((wasapi, permit)) =
                session.wasapi.as_ref().zip(session.core.authorize_sound())
            {
                for audio in wasapi.drain_packets(&permit) {
                    let packet = media_packet::Packet::Audio(audio);
                    session.core.emit(&mut self.events, false, packet);
                }
            }
        }

        let Some(permit) = session.core.authorize_media() else {
            return Ok(());
        };
        let is_recording = session.recording_active;
        if !session.core.viewer_has_size() && !is_recording {
            return Ok(());
        }
        let now = Instant::now();
        let disp = selected_windows_display(session, "")
            .map_err(|err| (ComputerBlockedReason::SessionAuthorityLost, err.message))?
            .clone();

        // 3b. Send what an asynchronous encoder completed since the last poll. Its last picture
        // before a still desktop would otherwise wait for the next change.
        let WindowsSession {
            core,
            live_enc,
            low_stream,
            ..
        } = &mut *session;
        let low_enc = low_stream.as_mut().map(|low| &mut low.encoder);
        for (low_tier, encoder) in [(false, Some(live_enc)), (true, low_enc)] {
            match encoder.and_then(|encoder| encoder.run(capture::NativeMfVideoEncoder::collect)) {
                Some(Ok(frames)) => {
                    for video in frames {
                        core.emit_video(&mut self.events, low_tier, &disp, video);
                    }
                }
                Some(Err(_)) => {
                    if let Some(flow) = core.flow_of(low_tier) {
                        flow.encode_failed(true, now);
                    }
                }
                None => {}
            }
        }
        if is_recording {
            match session.rec_enc.run(capture::NativeMfVideoEncoder::collect) {
                Some(Ok(frames)) => {
                    for video in frames {
                        session.emit_recorded(&mut self.events, video);
                    }
                }
                Some(Err(_)) => {
                    session.rec_still = None;
                    session.rec_keyframes.request();
                }
                None => {}
            }
        }

        // 3c. Take the next picture (DXGI Desktop Duplication / WGC — never GDI). A still desktop
        // gives none, and a poll must not wait.
        let is_new = Self::read_capture(session, &permit, Duration::ZERO)? != CaptureRead::Nothing;
        if session.capture_retry.is_exhausted() {
            return Err((
                ComputerBlockedReason::SessionAuthorityLost,
                STREAM_FAILED_MESSAGE.into(),
            ));
        }
        // The pointer of Private Entry waits for its end.
        if session.core.viewer_has_size() && session.separate_cursor && !session.core.is_private() {
            if let Some(cursor) = session.inbox.take_cursor() {
                let flow = &mut session.core.flow;
                let cursor = resolve_cursor(&mut session.cursor_shape, flow, &disp, cursor);
                let packet = media_packet::Packet::Cursor(cursor);
                session.core.emit(&mut self.events, false, packet);
            }
        }
        let Some(picture) = session.inbox.latest().cloned() else {
            return Ok(());
        };

        // 3d. Decide what needs the present picture.
        let damaged = session.inbox.take_damage();
        let needs = [false, true].map(|low_tier| session.core.tier_need(low_tier, damaged, now));
        // The recording keeps a change that comes too early for its rate. One that starts on a
        // still desktop needs its first picture without a change.
        session.rec_waiting |= damaged;
        let record = is_recording
            && (session.rec_waiting || session.rec_keyframes.is_first())
            && session.rec_pace.takes(now);
        if needs == [TierNeed::default(); 2] && !record {
            return Ok(());
        }

        // 3e. Give a still desktop its sharp picture. The GPU encodes the picture directly, so only a
        // PNG, a JPEG or another size needs its pixels.
        let mut pixels = None;
        let (w, h) = (picture.width, picture.height);
        // An older picture still shows the present desktop, because no newer one exists.
        let captured_us = if is_new {
            picture.captured_unix_us
        } else {
            unix_time_us()
        };
        let source = session.capture_src.as_ref();
        let bundle = source.map(|source| std::rc::Rc::clone(&source.bundle));

        let [high, low] = needs;
        let low_tier = session.low_stream.as_ref();
        let low_size = low_tier.map(|tier| crate::flow::stream_dimensions(w, h, &tier.config));
        for (low_tier, need, size) in [(false, &high, Some((w, h))), (true, &low, low_size)] {
            let Some(size) = size.filter(|_| need.still_patch) else {
                continue;
            };
            let rgba = cpu_pixels(&permit, &mut pixels, source, &picture);
            let rgba = rgba.map(|rgba| resized(rgba, (w, h), size));
            let encode = |quality| media::encode_still(rgba.as_deref()?, size, quality);
            let events = &mut self.events;
            session.core.emit_still_patch(events, low_tier, now, encode);
        }

        // 3f. Encode the live tiers.
        let high_tier = high.frame.map(|keyframe| {
            (
                false,
                keyframe,
                session.target_bitrate_kbps,
                &session.live_config,
                &mut session.live_enc,
                &mut session.live_rate,
            )
        });
        let low_tier = session
            .low_stream
            .as_mut()
            .zip(low.frame)
            .map(|(low, keyframe)| {
                (
                    true,
                    keyframe,
                    LOW_TIER_KBPS,
                    &low.config,
                    &mut low.encoder,
                    &mut low.rate,
                )
            });
        for (is_low, keyframe, bitrate, config, encoder, rate) in
            [high_tier, low_tier].into_iter().flatten()
        {
            let Some(flow) = session.core.flow_of(is_low) else {
                continue;
            };
            let size = crate::flow::stream_dimensions(w, h, config);
            let is_resized = size != (w, h);
            let next_rate = (flow.target_fps(), flow.live_bitrate(bitrate));
            let frames = loop {
                let codec = encoder.select(config, size);
                if codec == MediaCodec::Unspecified {
                    break None;
                }
                // The encoder reads the texture itself only in the size of the display.
                let rgba = if is_resized || codec == MediaCodec::Jpeg {
                    let Some(rgba) = cpu_pixels(&permit, &mut pixels, source, &picture) else {
                        break None;
                    };
                    Some(resized(rgba, (w, h), size))
                } else {
                    None
                };
                if codec == MediaCodec::Jpeg {
                    encoder.close();
                    break rgba
                        .and_then(|rgba| {
                            media::encode_rgba_to_jpeg(&rgba, size.0, size.1, flow.jpeg_quality())
                                .ok()
                        })
                        .map(|data| {
                            vec![MediaVideoFrame {
                                captured_unix_us: captured_us,
                                ..jpeg_frame(data, size.0, size.1)
                            }]
                        });
                }
                let encoded_size = capture::encoder_dimensions(size.0 as usize, size.1 as usize);
                let is_ready = *rate == next_rate
                    && encoder.is_ready(codec, |open| open.dimensions() == encoded_size);
                if !is_ready {
                    let open = |first| {
                        capture::NativeMfVideoEncoder::open(
                            codec,
                            encoded_size.0,
                            encoded_size.1,
                            next_rate.0,
                            next_rate.1,
                            bundle.clone(),
                            first,
                        )
                    };
                    if encoder.open(codec, open).is_err() {
                        // The next codec can work.
                        continue;
                    }
                    *rate = next_rate;
                }
                let force_keyframe = keyframe || !is_ready;
                let encoded = encoder.run(|open| match &rgba {
                    Some(rgba) => open.encode_rgba_at(rgba, size, force_keyframe, captured_us),
                    None => open.encode_gpu_texture_at(
                        Arc::clone(&picture.texture),
                        force_keyframe,
                        captured_us,
                    ),
                });
                break encoded.and_then(Result::ok);
            };
            // An empty list is no failure: the encoder still holds the picture.
            if let Some(frames) = frames {
                for video in frames {
                    session
                        .core
                        .emit_video(&mut self.events, is_low, &disp, video);
                }
            } else {
                flow.encode_failed(keyframe, now);
            }
        }

        // 3g. Encode the recording.
        if !record {
            return Ok(());
        }
        let rec_size = *session
            .rec_size
            .get_or_insert_with(|| crate::flow::encoded_dimensions(w, h));
        let scaled = if rec_size == (w, h) {
            None
        } else {
            // A failed read keeps the change for the next poll.
            let Some(rgba) = cpu_pixels(&permit, &mut pixels, source, &picture) else {
                return Ok(());
            };
            Some(fitted(rgba, (w, h), rec_size).into_owned())
        };
        session.rec_waiting = false;
        session.rec_frame_seq += 1;
        let mut force_keyframe = session.rec_keyframes.is_due(now);
        let size = capture::encoder_dimensions(rec_size.0 as usize, rec_size.1 as usize);
        if !session
            .rec_enc
            .is_ready(MediaCodec::H264, |encoder| encoder.dimensions() == size)
        {
            force_keyframe = true;
            session.rec_enc.close();
            let h264 = MediaStreamConfig {
                supported_codecs: vec![MediaCodec::H264 as i32],
                ..Default::default()
            };
            if session.rec_enc.select(&h264, rec_size) == MediaCodec::H264 {
                // Without an encoder, the recording keeps the picture as a still below.
                let _ = session.rec_enc.open(MediaCodec::H264, |first| {
                    capture::NativeMfVideoEncoder::open(
                        MediaCodec::H264,
                        size.0,
                        size.1,
                        RECORDING_FPS,
                        4_000,
                        bundle,
                        first,
                    )
                });
            }
        }
        let mut is_keyframe = force_keyframe;
        let encoded = session.rec_enc.run(|encoder| {
            is_keyframe |= encoder.has_waiting_keyframe();
            match &scaled {
                Some(rgba) => encoder.encode_rgba_at(rgba, rec_size, force_keyframe, captured_us),
                None => encoder.encode_gpu_texture_at(
                    Arc::clone(&picture.texture),
                    force_keyframe,
                    captured_us,
                ),
            }
        });
        let mut still = || {
            let rgba = match &scaled {
                Some(rgba) => rgba,
                None => cpu_pixels(&permit, &mut pixels, source, &picture)?,
            };
            media::encode_rgba_to_jpeg(rgba, rec_size.0, rec_size.1, 82).ok()
        };
        // The encoder owns the request for the keyframe from here on. A failed one gives the
        // request to the next encoder, whose first picture is always a keyframe.
        if force_keyframe {
            session.rec_keyframes.sent(now);
        }
        if let Some(Ok(frames)) = encoded {
            if is_keyframe {
                session.rec_still = still().map(|jpeg| (captured_us, jpeg));
            }
            for video in frames {
                session.emit_recorded(&mut self.events, video);
            }
            return Ok(());
        }
        // Without an encoder, the recording keeps the picture as a still.
        session.rec_still = None;
        if let Some(jpeg) = still() {
            let picture = RecordedPicture {
                captured_unix_us: captured_us,
                video: None,
                still_jpeg: jpeg,
            };
            let recording_id = &session.recording_id;
            let core = &session.core;
            core.emit_recording(&mut self.events, recording_id, picture);
        }
        Ok(())
    }
}

/// Reads the pixels of `picture` once, however many encoders need them.
#[cfg(target_os = "windows")]
fn cpu_pixels<'a>(
    permit: &CapturePermit,
    cache: &'a mut Option<Vec<u8>>,
    source: Option<&capture::NativeWindowsCapture>,
    picture: &capture::CapturedGpuFrame,
) -> Option<&'a [u8]> {
    if cache.is_none() {
        *cache = source?
            .readback_rgba(permit, picture)
            .ok()
            .map(|(rgba, ..)| rgba);
    }
    cache.as_deref()
}

#[cfg(target_os = "windows")]
impl WindowsSession {
    /// Sends an encoded picture of the recording. A keyframe gets the still that was made from the
    /// same picture, which its capture time identifies.
    fn emit_recorded(&mut self, events: &mut Vec<BackendEvent>, video: MediaVideoFrame) {
        let still = self
            .rec_still
            .take_if(|(captured, _)| video.keyframe && *captured == video.captured_unix_us);
        let picture = RecordedPicture {
            captured_unix_us: video.captured_unix_us,
            still_jpeg: still.map_or_default(|(_, jpeg)| jpeg),
            video: Some(MediaVideoFrame {
                seq: self.rec_frame_seq,
                ..video
            }),
        };
        let recording_id = &self.recording_id;
        self.core.emit_recording(events, recording_id, picture);
    }
}

/// Completes a pointer update of the capture source for the viewer. Desktop Duplication gives
/// the top left corner of the shape on its display, and the shape only when it changed. `shape` keeps
/// the last one.
///
/// The update holds the image of each shape that `flow` did not send yet, also of an old one: a
/// reset of `flow`, such as at the begin of Private Entry, makes the viewers forget it.
#[cfg(any(target_os = "windows", test))]
fn resolve_cursor(
    shape: &mut Option<MediaCursorUpdate>,
    flow: &mut FlowController,
    display: &ComputerDisplay,
    mut cursor: MediaCursorUpdate,
) -> MediaCursorUpdate {
    let mut needs_image = false;
    if !cursor.rgba.is_empty() {
        let (width, height) = (cursor.width as u32, cursor.height as u32);
        let (cursor_id, is_new) = flow.register_cursor_shape(width, height, &cursor.rgba);
        needs_image = is_new;
        *shape = Some(MediaCursorUpdate {
            cursor_id,
            width: cursor.width,
            height: cursor.height,
            hotspot_x: cursor.hotspot_x,
            hotspot_y: cursor.hotspot_y,
            rgba: std::mem::take(&mut cursor.rgba),
            ..Default::default()
        });
    } else if let Some(shape) = shape {
        needs_image = flow.needs_cursor_image(&shape.cursor_id);
    }
    if let Some(shape) = shape {
        cursor.cursor_id.clone_from(&shape.cursor_id);
        cursor.width = shape.width;
        cursor.height = shape.height;
        cursor.hotspot_x = shape.hotspot_x;
        cursor.hotspot_y = shape.hotspot_y;
        if needs_image {
            cursor.rgba.clone_from(&shape.rgba);
        }
    }
    (cursor.x, cursor.y) = capture::pointer_on_desktop(&cursor, display);
    cursor
}

#[cfg(test)]
mod tests {
    use std::cell::RefCell;

    use super::*;
    use crate::inspect::samples::{self as replies, query, refs};
    use crate::platform::action::samples::{self, by_ref, chord, key, text};
    use crate::proto::leapmux::v1::{
        ComputerAction, ComputerActionEffectStatus, ComputerFindQuery, ComputerMouseButton,
        ComputerRefsQuery, ComputerScreenshotQuery, ComputerTextQuery,
        HitTestComputerElementRequest, InspectComputerRequest, MediaAudioPacket, RpcErrorReason,
    };
    use crate::runner::samples::{polled_each, Served as _};

    const TAB: &str = "test-tab";

    pub(super) fn test_display() -> ComputerDisplay {
        ComputerDisplay {
            display_id: "win-1".into(),
            name: "Test Windows Display".into(),
            logical_width: 1920.0,
            logical_height: 1080.0,
            physical_width: 1920,
            physical_height: 1080,
            scale_factor: 1.0,
            primary: true,
            ..Default::default()
        }
    }

    /// What Windows does with a monitor of the test desktop.
    #[derive(Clone, Copy, Default)]
    struct MonitorState {
        is_refused: bool,
        has_ended: bool,
        starts: usize,
    }

    thread_local! {
        /// The hooks, and the monitor of the session.
        static MONITORS: RefCell<[MonitorState; 2]> = RefCell::default();
    }

    fn monitor<R>(index: usize, run: impl FnOnce(&mut MonitorState) -> R) -> R {
        MONITORS.with_borrow_mut(|monitors| run(&mut monitors[index]))
    }

    pub(super) struct TestMonitor<const INDEX: usize>;
    pub(super) type TestHooks = TestMonitor<0>;
    pub(super) type TestSessionMonitor = TestMonitor<1>;

    impl<const INDEX: usize> HostMonitor for TestMonitor<INDEX> {
        fn start(_: &StopSignal) -> Result<Self, String> {
            monitor(INDEX, |state| {
                if state.is_refused {
                    return Err(format!("Windows refused monitor {INDEX}"));
                }
                state.has_ended = false;
                state.starts += 1;
                Ok(Self)
            })
        }

        fn is_running(&self) -> bool {
            monitor(INDEX, |state| !state.has_ended)
        }
    }

    impl WindowsBackend {
        fn set_authority(&self, snapshot: WindowsAuthoritySnapshot) {
            let test = self.authority_override.as_ref().unwrap();
            *test.lock().unwrap() = snapshot;
        }

        /// Applies the state that a test gave for the next poll during a request.
        pub(super) fn change_test_authority(&mut self) {
            if let Some(changed) = self.test_desktop.authority_during_wait.take() {
                self.set_authority(changed);
            }
        }
    }

    fn viewer(max_width: i32, max_height: i32) -> MediaStreamConfig {
        MediaStreamConfig {
            max_width,
            max_height,
            ..Default::default()
        }
    }

    /// Starts a session of generation 5 on a test desktop.
    fn started() -> WindowsBackend {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
        backend.start_session(start_request(5)).unwrap();
        backend
    }

    fn start_request(session_generation: u64) -> StartSessionRequest {
        StartSessionRequest {
            tab_id: TAB.into(),
            mode: ComputerSessionMode::Physical as i32,
            session_generation,
            ..Default::default()
        }
    }

    fn pick_at(backend: &mut WindowsBackend, x: f64, y: f64) -> Result<ComputerPick, BackendError> {
        let request = HitTestRequest {
            tab_id: TAB.into(),
            session_generation: 5,
            req: Some(HitTestComputerElementRequest {
                x,
                y,
                ..Default::default()
            }),
        };
        backend
            .hit_test(request)
            .map(|response| response.pick.unwrap())
    }

    fn act(
        backend: &mut WindowsBackend,
        action: ComputerAction,
    ) -> Result<ExecuteActionResponse, BackendError> {
        backend.executed(ExecuteActionRequest {
            tab_id: TAB.into(),
            session_generation: 5,
            action: Some(action),
            ..Default::default()
        })
    }

    fn inspect(backend: &mut WindowsBackend, query: Query) -> Result<InspectResult, BackendError> {
        backend
            .inspected(InspectRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                req: Some(replies::request(query)),
            })
            .map(replies::result)
    }

    fn pointer(kind: &str, x: f64, y: f64) -> ComputerAction {
        samples::action(kind, samples::at(x, y))
    }

    /// Reports whether a session sent no input: it holds nothing, and it did not move the pointer.
    fn sent_nothing(backend: &WindowsBackend, tab_id: &str) -> bool {
        let held = backend.sessions[tab_id].pressed.held.lock();
        held.is_empty() && held.cursor == (0.0, 0.0)
    }

    fn secure_desktop() -> WindowsAuthoritySnapshot {
        WindowsAuthoritySnapshot {
            input_desktop_accessible: false,
            input_desktop_name: "Winlogon".into(),
            ..Default::default()
        }
    }

    fn authority_events(
        events: &[BackendEvent],
    ) -> Vec<&crate::proto::leapmux::computer_ipc::v1::SessionAuthorityEvent> {
        events
            .iter()
            .filter_map(|event| match event {
                BackendEvent::SessionAuthority(event) => Some(event),
                _ => None,
            })
            .collect()
    }

    fn release_log(backend: &WindowsBackend) -> Vec<(String, String)> {
        backend.native_release_log.lock().unwrap().clone()
    }

    fn released(kind: &str, name: &str) -> (String, String) {
        (kind.into(), name.into())
    }

    const VAULT: u32 = 41;
    const EDITOR: u32 = 42;

    /// A password manager covers the left half of an editor. One of the two has the focus.
    fn vault_and_editor(focused: u32) -> Vec<ComputerWindow> {
        let window = |pid, exe_name: &str, title: &str, width| {
            let window = accessibility::RawWindow {
                handle: pid as usize,
                pid,
                exe_name: Some(exe_name.into()),
                title: title.into(),
                bounds: ComputerRect {
                    x: 0.0,
                    y: 0.0,
                    width,
                    height: 100.0,
                },
                focused: pid == focused,
            };
            accessibility::computer_window(window, "win-1")
        };
        vec![
            window(VAULT, "1Password.exe", "Bitwarden Web Vault", 100.0),
            window(EDITOR, "notepad.exe", "Notes", 200.0),
        ]
    }

    fn node(name: &str) -> accessibility::UiaNode {
        accessibility::UiaNode {
            pid: 40,
            exe_name: Some("firefox.exe".into()),
            control_type: "Text".into(),
            name: name.into(),
            value: "hunter2".into(),
            bounds: ComputerRect {
                x: 10.0,
                y: 10.0,
                width: 20.0,
                height: 10.0,
            },
            ..Default::default()
        }
    }

    /// Returns the messages of the interruption events. No other event may be there.
    fn interruptions(events: &[BackendEvent]) -> Vec<&str> {
        events
            .iter()
            .map(|event| match event {
                BackendEvent::Interruption(event) => {
                    assert_eq!(event.tab_id, TAB);
                    event.message.as_str()
                }
                other => panic!("{other:?}"),
            })
            .collect()
    }

    fn start_recording(backend: &mut WindowsBackend) -> Result<(), BackendError> {
        backend.start_recording_encoder(StartRecordingEncoderRequest {
            tab_id: TAB.into(),
            recording_id: "rec".into(),
            session_generation: 5,
            ..Default::default()
        })
    }

    #[test]
    fn the_separate_desktop_of_windows_interrupts_a_session_and_ends_nothing() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Control")).unwrap();
        let right =
            samples::with_button(pointer("mouse_down", 5.0, 6.0), ComputerMouseButton::Right);
        act(&mut backend, right).unwrap();
        start_recording(&mut backend).unwrap();
        let session = backend.sessions.get_mut(TAB).unwrap();
        session.core.configure(&viewer(1280, 720));
        session.core.flow.take_keyframe_request();
        session.rec_keyframes.sent(Instant::now());
        // Desktop Duplication loses the desktop a moment before LeapMux sees the other one.
        let lost = CaptureLoss::Desktop("DXGI_ERROR_ACCESS_LOST".into());
        assert_eq!(session.apply_capture_loss(lost, Instant::now()), Ok(()));
        assert!(session.capture_retry.is_failing());

        backend.set_authority(secure_desktop());
        let events = backend.poll(true);
        assert_eq!(interruptions(&events), [session::SEPARATE_DESKTOP_MESSAGE]);
        // SendInput reports success here, although Windows drops the input.
        assert_eq!(release_log(&backend), []);
        let core = &mut backend.sessions.get_mut(TAB).unwrap().core;
        assert!(core.visible_flow(false).is_none());
        // The displays can change until the desktop comes back, and nobody can see that now.
        backend.test_desktop.displays[0].physical_width = 640;
        assert!(backend.poll(true).is_empty());
        backend.test_desktop.displays = vec![test_display()];

        // Each action and each read fails at once. Nothing else does.
        for error in [
            act(&mut backend, key("press", "a")).unwrap_err(),
            act(&mut backend, key("key_up", "Control")).unwrap_err(),
            inspect(&mut backend, query("displays", "", false)).unwrap_err(),
            pick_at(&mut backend, 1.0, 1.0).unwrap_err(),
            backend
                .capture_for_request(TAB, CapturePermit::for_test())
                .unwrap_err(),
        ] {
            assert_eq!(error.reason, RpcErrorReason::ComputerInterrupted);
            assert_eq!(error.message, session::SEPARATE_DESKTOP_MESSAGE);
        }
        // Even with a cached picture, capture_for_request refuses on a separate desktop before
        // returning pixels or touching capture.
        backend.test_desktop.picture = Some(RgbaFrame {
            width: 2,
            height: 2,
            rgba: vec![0; 16],
        });
        let cached_err = backend
            .capture_for_request(TAB, CapturePermit::for_test())
            .unwrap_err();
        assert_eq!(cached_err.reason, RpcErrorReason::ComputerInterrupted);
        assert_eq!(cached_err.message, session::SEPARATE_DESKTOP_MESSAGE);
        backend.test_desktop.picture = None;

        backend
            .apply_media_feedback(MediaFeedbackPush {
                tab_id: TAB.into(),
                session_generation: 5,
                ..Default::default()
            })
            .unwrap();
        assert!(backend.drain_events().is_empty());

        backend.set_authority(WindowsAuthoritySnapshot::default());
        let events = backend.poll(true);
        assert_eq!(interruptions(&events), [""]);
        assert_eq!(
            release_log(&backend),
            [
                released("key_up", "Control"),
                released("button_up", "Right")
            ]
        );
        assert!(backend.poll(true).is_empty(), "each input is released once");
        let session = backend.sessions.get_mut(TAB).unwrap();
        assert_eq!(session.core.check(5), Ok(()));
        assert!(!session.capture_retry.is_failing());
        assert!(session.core.flow.take_keyframe_request() && session.rec_keyframes.is_first());
        assert!(session.recording_active && session.recording_id == "rec");
        act(&mut backend, key("press", "a")).unwrap();
    }

    #[test]
    fn a_request_finds_the_separate_desktop_before_the_next_poll() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Shift")).unwrap();
        backend.set_authority(secure_desktop());
        let error = act(&mut backend, pointer("click", 1.0, 1.0)).unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerInterrupted);
        // A release works as a request, and it tells that Windows still holds the key down.
        let reply = backend.release_held_inputs(TAB, 5).unwrap();
        assert!(!reply.held_inputs_released);
        assert_eq!(
            backend.sessions[TAB].pressed.held.lock().key_names(),
            ["Shift"]
        );
        // A recording can start, and it gets its first picture later.
        start_recording(&mut backend).unwrap();
        assert_eq!(interruptions(&backend.drain_events()).len(), 1);

        backend.set_authority(WindowsAuthoritySnapshot::default());
        act(&mut backend, pointer("click", 1.0, 1.0)).unwrap();
        assert_eq!(interruptions(&backend.drain_events()), [""]);
    }

    #[test]
    fn a_session_that_starts_during_the_separate_desktop_begins_with_an_interruption() {
        let mut backend = WindowsBackend::new_isolated_for_test(secure_desktop());
        backend.start_session(start_request(5)).unwrap();
        // The event follows the reply, and not only the next poll.
        assert_eq!(
            interruptions(&backend.drain_events()),
            [session::SEPARATE_DESKTOP_MESSAGE]
        );
        // Also the next generation of the same tab.
        backend.start_session(start_request(6)).unwrap();
        let events = backend.drain_events();
        assert!(
            matches!(events.as_slice(), [BackendEvent::Interruption(event)]
                if event.session_generation == 6 && !event.message.is_empty()),
            "{events:?}"
        );
        backend.set_authority(WindowsAuthoritySnapshot::default());
        assert_eq!(interruptions(&backend.poll(true)), [""]);
    }

    #[test]
    fn each_request_that_finds_the_authority_lost_pauses_the_session() {
        type Request = fn(&mut WindowsBackend) -> Result<(), BackendError>;
        let requests: [(&str, Request); 4] = [
            ("action", |backend| {
                act(backend, pointer("click", 1.0, 1.0)).map(|_| ())
            }),
            ("read", |backend| {
                inspect(backend, query("displays", "", false)).map(|_| ())
            }),
            ("pick", |backend| pick_at(backend, 1.0, 1.0).map(|_| ())),
            ("recording", start_recording),
        ];
        for (name, request) in requests {
            let mut backend = started();
            request(&mut backend).unwrap();
            act(&mut backend, key("key_down", "Shift")).unwrap();
            // Another user got the screen.
            backend.set_authority(WindowsAuthoritySnapshot {
                wts_disconnected: true,
                ..Default::default()
            });
            for _ in 0..2 {
                let refused = request(&mut backend).unwrap_err();
                assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
            }
            assert_eq!(release_log(&backend), [released("key_up", "Shift")]);
            let events = backend.drain_events();
            assert!(
                matches!(authority_events(&events)[..], [event] if !event.authority_available),
                "{name}: {events:?}"
            );
            assert!(backend.poll(true).is_empty(), "{name}: it was reported");
        }
    }

    #[test]
    fn a_paused_session_refuses_a_configuration_and_a_feedback() {
        let configure = |backend: &mut WindowsBackend| {
            backend.update_stream_config(UpdateStreamConfigRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                stream_config: Some(viewer(1280, 720)),
                ..Default::default()
            })
        };
        let give_feedback = |backend: &mut WindowsBackend| {
            backend.apply_media_feedback(MediaFeedbackPush {
                tab_id: TAB.into(),
                session_generation: 5,
                feedback: Some(crate::proto::leapmux::v1::MediaFeedback::default()),
                ..Default::default()
            })
        };
        let mut backend = started();
        configure(&mut backend).unwrap();
        backend.set_authority(WindowsAuthoritySnapshot {
            wts_disconnected: true,
            ..Default::default()
        });
        backend.test_desktop.displays.clear();
        // A viewer sends one for each picture, so only the poll reads the desktop.
        give_feedback(&mut backend).unwrap();
        assert_eq!(authority_events(&backend.poll(true)).len(), 1);
        for refused in [
            configure(&mut backend).unwrap_err(),
            give_feedback(&mut backend).unwrap_err(),
        ] {
            assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
        }
    }

    #[test]
    fn private_entry_starts_the_primary_video_again() {
        let mut backend = started();
        let core = |backend: &mut WindowsBackend| {
            let session = backend.sessions.get_mut(TAB).unwrap();
            session.core.configure(&viewer(1280, 720));
            let flow = session.core.visible_flow(false).unwrap();
            let is_requested = flow.take_keyframe_request();
            flow.commit_encoded_frame();
            (is_requested, flow.register_cursor_shape(1, 1, &[1; 4]).1)
        };
        assert_eq!(core(&mut backend), (true, true));
        assert_eq!(core(&mut backend), (false, false));
        for (private_entry, starts) in [(true, true), (true, false), (false, false)] {
            backend
                .update_overlay(UpdateOverlayRequest {
                    tab_id: TAB.into(),
                    session_generation: 5,
                    private_entry,
                    ..Default::default()
                })
                .unwrap();
            assert_eq!(core(&mut backend), (starts, starts), "{private_entry}");
        }
    }

    #[test]
    fn a_pause_wins_over_the_separate_desktop() {
        let disconnected = WindowsAuthoritySnapshot {
            wts_disconnected: true,
            ..secure_desktop()
        };
        for is_stop_shortcut in [false, true] {
            let mut backend = started();
            act(&mut backend, key("key_down", "Shift")).unwrap();
            backend.set_authority(secure_desktop());
            assert_eq!(interruptions(&backend.poll(true)).len(), 1);
            if is_stop_shortcut {
                backend.stop.press();
            } else {
                // Another user got the screen.
                backend.set_authority(disconnected.clone());
            }
            let events = backend.poll(true);
            let lost = authority_events(&events);
            assert!(events.len() == 1 && !lost[0].authority_available);
            assert!(!backend.sessions[TAB].pressed.held.lock().is_empty());
            let reason = act(&mut backend, key("press", "a")).unwrap_err().reason;
            assert_ne!(reason, RpcErrorReason::ComputerInterrupted);

            // Nobody gets the control while the key is down, so the handback waits for the ordinary
            // desktop.
            backend.set_authority(secure_desktop());
            assert!(backend.poll(true).is_empty());
            backend.set_authority(WindowsAuthoritySnapshot::default());
            let events = backend.poll(true);
            let back = authority_events(&events);
            assert!(events.len() == 1 && back[0].authority_available);
            assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
            assert!(backend.poll(true).is_empty());
        }

        // Without a pressed key, the user can hand control back at once.
        let mut backend = started();
        backend.set_authority(secure_desktop());
        backend.stop.press();
        let events = backend.poll(true);
        assert!(events.len() == 2 && authority_events(&events)[1].authority_available);
    }

    #[test]
    fn the_stop_shortcut_of_the_local_user_pauses_the_session_and_releases_its_input() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Shift")).unwrap();
        assert!(backend.poll(true).is_empty());

        backend.stop.press();
        let events = backend.poll(true);
        let lost = authority_events(&events);
        // The user can hand control back at once.
        assert_eq!(lost.len(), 2);
        assert!(!lost[0].authority_available && lost[1].authority_available);
        assert_eq!(
            (lost[0].reason, lost[0].message.as_str()),
            (
                ComputerBlockedReason::LocalKillSwitch as i32,
                STOP_SHORTCUT_PRESSED
            )
        );
        assert_eq!(release_log(&backend), [released("key_up", "Shift")]);
        assert!(act(&mut backend, key("press", "a")).is_err());

        // The hook and the hot key can report the same press one after the other.
        backend.stop.press();
        assert!(backend.poll(true).is_empty());
    }

    /// Each call to an application can hang, so the release does not wait for the backend thread.
    #[test]
    fn the_stop_shortcut_releases_the_held_inputs_without_a_poll() {
        crate::test_limit::run_with_limit(|| {
            let mut backend = started();
            act(&mut backend, key("key_down", "Shift")).unwrap();
            act(&mut backend, pointer("mouse_down", 10.0, 20.0)).unwrap();
            assert_eq!(release_log(&backend), []);
            backend.stop.press();
            let held = backend.sessions[TAB].pressed.held.clone();
            while !held.lock().is_empty() {
                std::thread::yield_now();
            }
            let expected = [released("key_up", "Shift"), released("button_up", "Left")];
            assert_eq!(release_log(&backend), expected);
        });
    }

    #[test]
    fn nobody_presses_the_stop_shortcut_remotely() {
        let refused = |backend: &mut WindowsBackend, kind, name, generation| {
            let error = backend
                .executed(ExecuteActionRequest {
                    tab_id: TAB.into(),
                    session_generation: generation,
                    action: Some(chord(kind, name)),
                    ..Default::default()
                })
                .unwrap_err();
            assert_eq!(error.code, 3, "{}", error.message);
            assert!(error.message.contains("stop shortcut"), "{}", error.message);
        };
        let mut backend = started();
        refused(&mut backend, "press", "Ctrl+Alt+Escape", 5);
        for modifier in ["Control", "Alt"] {
            act(&mut backend, key("press", "Escape")).unwrap();
            act(&mut backend, key("key_down", modifier)).unwrap();
        }
        for kind in ["press", "key_down"] {
            refused(&mut backend, kind, "Escape", 5);
        }
        assert_eq!(
            backend.sessions[TAB].pressed.held.lock().key_names(),
            ["Alt", "Control"],
            "no event was sent"
        );
        act(&mut backend, key("press", "a")).unwrap();

        // The modifiers of an ended session are still down, because Windows refused their release.
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        backend.test_desktop.elevated_pids = vec![EDITOR as i32];
        backend.start_session(start_request(6)).unwrap();
        backend.test_desktop.elevated_pids.clear();
        refused(&mut backend, "press", "Escape", 6);
        backend.poll(true);
        assert!(backend.unreleased.is_empty());
        refused(&mut backend, "press", "Ctrl+Alt+Escape", 6);

        // The configured shortcut counts also.
        backend.update_policy(PanicHotkey::ControlShift);
        refused(&mut backend, "press", "Ctrl+Shift+Escape", 6);
    }

    #[test]
    fn the_input_of_an_ended_session_is_released_when_the_ordinary_desktop_is_back() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Shift")).unwrap();
        backend.set_authority(secure_desktop());
        backend
            .stop_session(StopSessionRequest {
                tab_id: TAB.into(),
                session_generation: 5,
            })
            .unwrap();
        assert!(backend.sessions.is_empty());
        assert_eq!(release_log(&backend), []);
        assert!(backend.poll(true).is_empty());
        assert_eq!(release_log(&backend), []);

        backend.set_authority(WindowsAuthoritySnapshot::default());
        backend.poll(true);
        assert_eq!(release_log(&backend), [released("key_up", "Shift")]);
        backend.poll(true);
        assert_eq!(release_log(&backend).len(), 1);
    }

    #[test]
    fn a_newer_session_releases_the_input_of_the_one_that_it_replaces() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Shift")).unwrap();
        backend.start_session(start_request(6)).unwrap();
        assert_eq!(release_log(&backend), [released("key_up", "Shift")]);
        assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
    }

    #[test]
    fn a_release_that_a_secure_desktop_prevents_is_no_success() {
        let pressed = || PressedInput::new(VirtualDesktopBounds::from_displays(&[]));
        let mut backend = started();
        let run = |backend: &WindowsBackend, pressed: &PressedInput| {
            let permit = InputPermit::for_test();
            let mut input = pressed.input(&permit, backend.host_input());
            input.with_modifiers(vec![Modifier::Control], |input| {
                input.key_action(KeyPhase::Down, "a", vec![])
                    && input.pointer_action(
                        PointerKind::Down,
                        (3.0, 4.0),
                        None,
                        Button::Left,
                        vec![],
                    )
            })
        };
        let ordinary = pressed();
        assert!(run(&backend, &ordinary));
        assert_eq!(
            ordinary.held.lock().key_names(),
            ["a"],
            "Control is up again"
        );

        // The desktop changes while the keys are down.
        backend.set_authority(secure_desktop());
        let protected = pressed();
        assert!(!run(&backend, &protected));
        assert_eq!(protected.held.lock().key_names(), ["Control", "a"]);
        assert!(protected.held.lock().buttons().eq([Button::Left]));
        assert_eq!(protected.held.lock().cursor, (3.0, 4.0));

        backend.set_authority(WindowsAuthoritySnapshot::default());
        backend.retire_input(protected);
        assert!(backend.unreleased.is_empty());
        assert_eq!(release_log(&backend).len(), 3);
    }

    #[test]
    fn a_modifier_that_is_already_down_stays_down() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Shift")).unwrap();
        act(&mut backend, chord("press", "Shift+a")).unwrap();
        let held = backend.sessions[TAB].pressed.held.clone();
        assert_eq!(held.lock().key_names(), ["Shift"]);
        act(&mut backend, key("key_up", "Shift")).unwrap();
        assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
    }

    #[test]
    fn a_session_starts_only_when_both_stop_monitors_work() {
        for index in [0, 1] {
            let mut backend =
                WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
            monitor(index, |state| state.is_refused = true);
            let error = backend.start_session(start_request(5)).unwrap_err();
            assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable);
            let detail = format!("refused monitor {index}");
            assert!(error.message.contains(&detail), "{}", error.message);
            assert!(backend.sessions.is_empty());

            // Windows accepts the monitors later, such as after the start of its services.
            monitor(index, |state| state.is_refused = false);
            backend.start_session(start_request(5)).unwrap();
        }
    }

    #[test]
    fn a_stop_monitor_that_ends_pauses_the_session_until_it_runs_again() {
        for index in [0, 1] {
            MONITORS.set(<[MonitorState; 2]>::default());
            let mut backend = started();
            assert!(backend.poll(true).is_empty());
            monitor(index, |state| {
                state.has_ended = true;
                state.is_refused = true;
            });
            let events = backend.poll(true);
            let events = authority_events(&events);
            assert!(!events[0].authority_available);
            assert_eq!(
                events[0].reason,
                ComputerBlockedReason::SessionAuthorityLost as i32
            );
            // The next session starts the monitors again, so the user can hand control back.
            assert!(events[1].authority_available);
            assert!(act(&mut backend, key("press", "a")).is_err());
            assert!(backend.start_session(start_request(6)).is_err());

            monitor(index, |state| state.is_refused = false);
            backend.start_session(start_request(6)).unwrap();
            assert!(backend.poll(true).is_empty());
            // The other monitor still runs, so it needs no second start.
            let starts = [0, 1].map(|index| monitor(index, |state| state.starts));
            assert_eq!(starts, if index == 0 { [2, 1] } else { [1, 2] });
        }
    }

    #[test]
    fn only_a_physical_session_starts() {
        for mode in [
            ComputerSessionMode::Virtual as i32,
            ComputerSessionMode::Unspecified as i32,
            99,
            -1,
        ] {
            let mut backend =
                WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
            let error = backend
                .start_session(StartSessionRequest {
                    mode,
                    ..start_request(5)
                })
                .unwrap_err();
            assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable, "{mode}");
            assert!(backend.sessions.is_empty());
        }
    }

    #[test]
    fn generation_zero_is_never_the_current_one() {
        let mut backend = started();
        let stale = |result: Result<(), BackendError>| {
            assert_eq!(
                result.unwrap_err().reason,
                RpcErrorReason::ComputerGenerationStale
            );
        };
        let query = || {
            Some(InspectComputerRequest {
                query: Some(Query::Displays(())),
                expected_session_generation: 5,
                ..Default::default()
            })
        };
        stale(
            backend
                .inspected(InspectRequest {
                    tab_id: TAB.into(),
                    session_generation: 0,
                    req: query(),
                })
                .map(|_| ()),
        );
        stale(
            backend
                .hit_test(HitTestRequest {
                    tab_id: TAB.into(),
                    session_generation: 0,
                    req: Some(HitTestComputerElementRequest {
                        expected_session_generation: 5,
                        ..Default::default()
                    }),
                })
                .map(|_| ()),
        );
        stale(
            backend
                .executed(ExecuteActionRequest {
                    tab_id: TAB.into(),
                    action: Some(key("press", "a")),
                    ..Default::default()
                })
                .map(|_| ()),
        );
        stale(backend.update_stream_config(UpdateStreamConfigRequest {
            tab_id: TAB.into(),
            ..Default::default()
        }));
        stale(backend.apply_media_feedback(MediaFeedbackPush {
            tab_id: TAB.into(),
            ..Default::default()
        }));
        stale(
            backend
                .start_session(StartSessionRequest {
                    tab_id: "other".into(),
                    session_generation: 0,
                    ..start_request(0)
                })
                .map(|_| ()),
        );
    }

    /// The actions that reach the window at a point, and the ones for the focused window.
    fn actions_at(x: f64, y: f64) -> Vec<ComputerAction> {
        let pointers = ["move", "click", "mouse_down", "mouse_up", "scroll"];
        let keys = ["key_down", "key_up", "press"];
        pointers
            .iter()
            .map(|kind| pointer(kind, x, y))
            .chain(keys.iter().map(|kind| key(kind, "a")))
            .chain([text("hunter2")])
            .collect()
    }

    #[test]
    fn a_password_manager_and_a_prompt_of_windows_are_ordinary_applications() {
        for exe_name in ["1Password.exe", "CredentialUIBroker.exe", "consent.exe"] {
            let mut backend = started();
            let mut windows = vault_and_editor(VAULT);
            windows[0].app_id = exe_name.into();
            backend.test_desktop.windows = windows;
            backend.test_desktop.nodes.nodes = vec![node("Item")];
            for action in actions_at(50.0, 50.0) {
                act(&mut backend, action).unwrap();
            }
            let mut read = |kind: &str| {
                let reply = inspect(&mut backend, query(kind, "", false));
                format!("{:?}", reply.unwrap())
            };
            let windows = read("windows");
            assert!(windows.contains("Bitwarden Web Vault") && windows.contains(exe_name));
            assert!(read("apps").contains(exe_name));
            let snapshot = read("snapshot");
            assert!(snapshot.contains("Item") && snapshot.contains("hunter2"));
            assert!(backend.poll(true).is_empty(), "nothing pauses the session");
        }
    }

    #[test]
    fn a_password_field_takes_a_fill_and_gives_no_value() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(VAULT);
        let mut password = node("Master password");
        password.is_password = true;
        backend.test_desktop.nodes.nodes = vec![password];
        backend.test_desktop.focus = Some(0);
        let snapshot = inspect(&mut backend, query("snapshot", "", false)).unwrap();
        let pick = pick_at(&mut backend, 15.0, 15.0).unwrap();
        assert_eq!(pick.name, "Master password");

        let of_pick = || by_ref(&pick.ref_id);
        let replies = [
            samples::fill(samples::at(15.0, 15.0), "correct horse"),
            samples::fill(of_pick(), "battery staple"),
            samples::fill(of_pick(), ""),
            samples::action("click", of_pick()),
            text("tr0ub4dor"),
        ]
        .map(|action| act(&mut backend, action).unwrap());
        assert_eq!(backend.test_desktop.actions, [(0, None)]);
        assert_eq!(
            backend.test_desktop.typed,
            ["correct horse", "battery staple", ""]
        );

        let replies = format!("{snapshot:?} {pick:?} {replies:?}");
        assert!(replies.contains("Master password"));
        for secret in ["hunter2", "correct horse", "battery staple", "tr0ub4dor"] {
            assert!(!replies.contains(secret), "{replies}");
        }
    }

    #[test]
    fn a_release_passes_also_for_another_application() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        act(&mut backend, key("key_down", "Control")).unwrap();
        act(&mut backend, pointer("mouse_down", 150.0, 50.0)).unwrap();
        // The focus changes. A refusal would leave the key and the button down.
        backend.test_desktop.windows = vault_and_editor(VAULT);
        let expecting = |action| samples::expecting(action, "notepad", "");
        assert!(act(&mut backend, expecting(key("press", "c"))).is_err());
        act(&mut backend, expecting(key("key_up", "Control"))).unwrap();
        act(&mut backend, expecting(pointer("mouse_up", 50.0, 50.0))).unwrap();
        assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
    }

    #[test]
    fn input_for_a_program_with_higher_rights_is_refused_with_a_reason() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        act(&mut backend, key("press", "a")).unwrap();
        act(&mut backend, key("key_down", "Shift")).unwrap();

        backend.test_desktop.elevated_pids = vec![EDITOR as i32];
        let drag = samples::drag(samples::at(500.0, 50.0), samples::at(150.0, 50.0));
        for action in [
            key("press", "a"),
            key("key_down", "a"),
            text("hello"),
            pointer("click", 150.0, 50.0),
            pointer("scroll", 150.0, 50.0),
            pointer("fill", 150.0, 50.0),
            drag,
        ] {
            let error = act(&mut backend, action.clone()).unwrap_err();
            assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable);
            assert!(error.message.contains("higher rights"), "{action:?}");
        }
        // The pointer still reaches the other windows, and nothing pauses the session.
        act(&mut backend, pointer("click", 50.0, 50.0)).unwrap();
        act(&mut backend, pointer("click", 500.0, 50.0)).unwrap();
        assert!(backend.poll(true).is_empty());

        // Windows discards the release of the key, so the key stays recorded.
        assert!(act(&mut backend, key("key_up", "Shift")).is_err());
        let reply = backend.release_held_inputs(TAB, 5).unwrap();
        assert!(!reply.held_inputs_released);
        assert_eq!(release_log(&backend), []);
        backend.test_desktop.elevated_pids.clear();
        let reply = backend.release_held_inputs(TAB, 5).unwrap();
        assert!(reply.held_inputs_released);
        assert_eq!(release_log(&backend), [released("key_up", "Shift")]);
    }

    /// The editor has the focus, and its program has higher rights than the companion.
    fn focus_program_with_higher_rights(backend: &mut WindowsBackend) {
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        backend.test_desktop.elevated_pids = vec![EDITOR as i32];
    }

    #[test]
    fn a_poll_repeats_a_refused_release_of_an_active_session() {
        for is_takeover in [false, true] {
            let mut backend = started();
            act(&mut backend, key("key_down", "Control")).unwrap();
            focus_program_with_higher_rights(&mut backend);
            if is_takeover {
                let reply = backend.release_held_inputs(TAB, 5).unwrap();
                assert!(!reply.held_inputs_released);
            } else {
                act(&mut backend, key("key_up", "Control")).unwrap_err();
            }
            assert!(backend.poll(true).is_empty());
            assert_eq!(release_log(&backend), []);

            // The focus returns to an ordinary program.
            backend.test_desktop.elevated_pids.clear();
            assert!(backend.poll(true).is_empty());
            assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
            assert_eq!(release_log(&backend), [released("key_up", "Control")]);
        }
        // Nobody released this key, so it stays down.
        let mut backend = started();
        act(&mut backend, key("key_down", "Control")).unwrap();
        backend.poll(true);
        assert_eq!(release_log(&backend), []);
    }

    #[test]
    fn a_key_of_an_ended_session_is_still_down_for_the_next_one() {
        let mut backend = started();
        act(&mut backend, key("key_down", "Shift")).unwrap();
        focus_program_with_higher_rights(&mut backend);
        backend.start_session(start_request(6)).unwrap();
        let is_released = |backend: &mut WindowsBackend, tab_id| {
            let reply = backend.release_held_inputs(tab_id, 6).unwrap();
            let holds_nothing = |tab: &WindowsSession| tab.pressed.held.lock().is_empty();
            assert!(backend.sessions.values().all(holds_nothing));
            reply.held_inputs_released
        };
        assert!(!is_released(&mut backend, TAB));
        assert!(!is_released(&mut backend, "unknown"));
        backend.test_desktop.elevated_pids.clear();
        assert!(is_released(&mut backend, TAB));
        assert!(is_released(&mut backend, "unknown"));
        assert_eq!(release_log(&backend), [released("key_up", "Shift")]);
    }

    #[test]
    fn only_a_scroll_without_a_target_reaches_the_window_under_the_pointer() {
        let origin = (0.0, 0.0);
        let located = |action| {
            let shots = crate::shots::ShotRing::default();
            Action::parse(action)
                .and_then(|action| action.locate(&shots, &test_display()))
                .map(|action| action.operation)
        };
        let reached = |action, pointer| {
            located(action).and_then(|operation| reached_points(&operation, || pointer))
        };
        let pointer_at = Some((50.0, 60.0));
        let scroll = |target| samples::scroll(target, (0.0, 40.0));
        assert_eq!(reached(scroll(None), pointer_at), Ok(vec![(50.0, 60.0)]));
        let at = samples::at;
        assert_eq!(
            reached(scroll(at(3.0, 4.0)), pointer_at),
            Ok(vec![(3.0, 4.0)])
        );
        // The origin of the desktop is an ordinary target.
        for target in [at(0.0, 0.0), samples::normalized(0.0, 0.0)] {
            assert_eq!(reached(scroll(target), pointer_at), Ok(vec![origin]));
        }
        for kind in ["click", "fill"] {
            let action = pointer(kind, 0.0, 0.0);
            assert_eq!(reached(action, None), Ok(vec![origin]), "{kind}");
        }
        let drag = samples::drag(at(0.0, 0.0), at(7.0, 8.0));
        assert_eq!(reached(drag, None), Ok(vec![origin, (7.0, 8.0)]));
        assert_eq!(reached(key("press", "a"), None), Ok(vec![]));

        assert_eq!(
            reached(scroll(None), None).unwrap_err().reason,
            RpcErrorReason::ComputerUnavailable
        );
    }

    #[test]
    fn a_scroll_without_a_point_checks_the_window_under_the_pointer() {
        let mut backend = started();
        let scroll = || samples::scroll(None, (0.0, 40.0));
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        act(&mut backend, pointer("move", 50.0, 50.0)).unwrap();
        act(&mut backend, scroll()).unwrap();

        // Windows would discard the scroll and report a success.
        backend.test_desktop.elevated_pids = vec![VAULT as i32];
        let error = act(&mut backend, scroll()).unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable);
        assert!(error.message.contains("higher rights"), "{}", error.message);
        backend.test_desktop.elevated_pids = vec![EDITOR as i32];
        act(&mut backend, scroll()).unwrap();
    }

    #[test]
    fn a_scroll_checks_the_focused_window_when_windows_sends_the_wheel_to_it() {
        let mut backend = started();
        // A program with higher rights has the focus, and the pointer is over the editor.
        backend.test_desktop.windows = vault_and_editor(VAULT);
        backend.test_desktop.elevated_pids = vec![VAULT as i32];
        let scroll_at = |target| samples::scroll(target, (0.0, 40.0));
        let scroll = |x, y| scroll_at(samples::at(x, y));
        act(&mut backend, pointer("move", 150.0, 50.0)).unwrap();
        for target in [samples::at(150.0, 50.0), None] {
            backend.test_desktop.wheel_reaches_focus = false;
            act(&mut backend, scroll_at(target.clone())).unwrap();
            backend.test_desktop.wheel_reaches_focus = true;
            let error = act(&mut backend, scroll_at(target)).unwrap_err();
            assert!(error.message.contains("higher rights"), "{}", error.message);
        }
        // Each other pointer action reaches only the window at its point.
        act(&mut backend, pointer("click", 150.0, 50.0)).unwrap();

        // The window under the pointer still receives the motion of a scroll with a point.
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        act(&mut backend, scroll(150.0, 50.0)).unwrap();
        assert!(act(&mut backend, scroll(50.0, 50.0)).is_err());

        // A desktop without a window has no receiver to check.
        backend.test_desktop.windows.clear();
        act(&mut backend, scroll(150.0, 50.0)).unwrap();
    }

    #[test]
    fn a_scroll_for_a_focused_program_with_higher_rights_is_refused() {
        let mut backend = started();
        focus_program_with_higher_rights(&mut backend);
        backend.test_desktop.wheel_reaches_focus = true;
        // Nothing is at this point, and the editor has the focus.
        let error = act(&mut backend, pointer("scroll", 500.0, 50.0)).unwrap_err();
        assert!(error.message.contains("higher rights"), "{}", error.message);
        backend.test_desktop.wheel_reaches_focus = false;
        act(&mut backend, pointer("scroll", 500.0, 50.0)).unwrap();
    }

    #[test]
    fn a_key_goes_up_at_the_position_where_it_went_down() {
        let mut backend = started();
        for name in ["Home", "F5", " ", "/", "?", "Ctrl+Space", "Ctrl+,"] {
            act(&mut backend, chord("press", name)).unwrap();
            assert!(
                backend.sessions[TAB].pressed.held.lock().is_empty(),
                "{name}"
            );
        }
        assert_eq!(act(&mut backend, key("press", "Fn")).unwrap_err().code, 3);

        // The keyboard layout can change while the key is down. The name then has another scan
        // code, and the release of that one would leave the key down.
        act(&mut backend, key("key_down", "/")).unwrap();
        let pressed = &backend.sessions[TAB].pressed;
        let slash = input::key_stroke("/").unwrap().scan_code;
        assert_eq!(pressed.held.lock().code_of("/"), Some(&slash));
        act(&mut backend, key("key_up", "/")).unwrap();
        let pressed = &backend.sessions[TAB].pressed;
        assert!(pressed.held.lock().is_empty());

        // The present layout does not have the key that is down.
        let pressed = &backend.sessions[TAB].pressed;
        pressed.held.lock().key_down("Fn", 0x63);
        act(&mut backend, key("key_up", "Fn")).unwrap();
        assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
        assert_eq!(act(&mut backend, key("key_up", "Fn")).unwrap_err().code, 3);
    }

    #[test]
    fn only_a_click_without_a_modifier_uses_the_direct_action() {
        let mut held = HeldInputs::default();
        let left = PointerKind::Click(1);
        let button = Button::Left;
        assert!(is_plain_click(left, button, &[], &held));
        assert!(!is_plain_click(PointerKind::Click(2), button, &[], &held));
        assert!(!is_plain_click(PointerKind::Down, button, &[], &held));
        assert!(!is_plain_click(left, Button::Right, &[], &held));
        assert!(!is_plain_click(left, button, &[Modifier::Shift], &held));
        held.key_down("Shift", 0x2A);
        assert!(!is_plain_click(left, button, &[], &held));
    }

    #[test]
    fn only_a_new_display_pauses_the_capture() {
        let mut backend = started();
        let now = Instant::now();
        // A failed device, and a desktop that changed its mode, get a new source.
        for loss in [CaptureLoss::Device, CaptureLoss::Desktop] {
            let session = backend.sessions.get_mut(TAB).unwrap();
            session.capture_retry.succeeded();
            let loss = loss("CreateTexture2D failed: 0x887A0005".into());
            assert_eq!(session.apply_capture_loss(loss, now), Ok(()));
            assert!(session.core.is_active() && session.capture_retry.is_failing());
            #[cfg(not(target_os = "windows"))]
            {
                // The message gives the next step, and the diagnostics give the technical reason.
                let permit = CapturePermit::for_test();
                let error = backend.capture_for_request(TAB, permit).unwrap_err();
                assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable);
                assert!(error.message.contains("leapmux doctor"));
                assert!(!error.message.contains("0x887A0005"));
                assert!(diagnostics::lines()
                    .iter()
                    .any(|line| line.contains("0x887A0005")));
                assert!(backend.sessions[TAB].core.is_active());
            }
        }

        let session = backend.sessions.get_mut(TAB).unwrap();
        let stop = session
            .apply_capture_loss(CaptureLoss::Pause("the display changed".into()), now)
            .unwrap_err();
        assert_eq!(
            stop,
            (
                ComputerBlockedReason::SessionAuthorityLost,
                "the display changed".into()
            )
        );
        let error = backend.pause_for_request(TAB, stop);
        assert_eq!(error.reason, RpcErrorReason::ComputerAwaitingHandback);
        let core = &backend.sessions[TAB].core;
        assert!(core.authorize_media().is_none());
        assert_eq!(core.authorize_read(5).unwrap_err(), error);
        let events = backend.drain_events();
        assert!(!authority_events(&events)[0].authority_available);
    }

    #[test]
    fn a_picture_of_another_size_belongs_to_another_display_layout() {
        let display = ComputerDisplay {
            physical_width: 1920,
            physical_height: 1080,
            ..Default::default()
        };
        assert_eq!(permit_picture((1920, 1080), &display), Ok(()));
        // The second one is rotated.
        for size in [(2560, 1440), (1080, 1920), (0, 0), (u32::MAX, 1080)] {
            assert_eq!(
                permit_picture(size, &display),
                Err(CaptureLoss::Pause(capture::DISPLAY_CHANGED_MESSAGE.into()))
            );
        }
    }

    type LayoutChange = Box<dyn Fn(&mut Vec<ComputerDisplay>)>;

    #[test]
    fn a_new_layout_of_the_displays_pauses_the_session() {
        let moved = |display: &mut ComputerDisplay| display.origin_x = -1920;
        let second = || ComputerDisplay {
            display_id: "win-2".into(),
            name: "Second".into(),
            origin_x: 1920,
            ..test_display()
        };
        let changes: [LayoutChange; 5] = [
            // The user moves the selected display, or only the other one.
            Box::new(move |displays| moved(&mut displays[0])),
            Box::new(move |displays| moved(&mut displays[1])),
            Box::new(|displays| displays[0].physical_height = 1200),
            Box::new(|displays| displays.truncate(1)),
            Box::new(Vec::clear),
        ];
        for change in &changes {
            for is_request in [false, true] {
                let mut backend =
                    WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
                backend.test_desktop.displays.push(second());
                backend.start_session(start_request(5)).unwrap();
                act(&mut backend, key("key_down", "Shift")).unwrap();
                // The same displays in another order, with another scale, are no new layout.
                backend.test_desktop.displays.reverse();
                backend.test_desktop.displays[0].scale_factor = 2.0;
                assert!(backend.poll(true).is_empty());
                backend.test_desktop.displays.reverse();

                change(&mut backend.test_desktop.displays);
                let events = if is_request {
                    let error = act(&mut backend, pointer("click", 1.0, 1.0)).unwrap_err();
                    assert_eq!(error.reason, RpcErrorReason::ComputerAwaitingHandback);
                    backend.drain_events()
                } else {
                    backend.poll(false)
                };
                let lost = authority_events(&events);
                assert_eq!(lost.len(), 1);
                assert!(!lost[0].authority_available);
                assert!(backend.sessions[TAB].pressed.held.lock().is_empty());
                assert_eq!(
                    (lost[0].reason, lost[0].message.as_str()),
                    (
                        ComputerBlockedReason::SessionAuthorityLost as i32,
                        capture::DISPLAY_CHANGED_MESSAGE
                    )
                );
                // The next session uses the present displays.
                assert!(authority_events(&backend.poll(true))[0].authority_available);
                if !backend.test_desktop.displays.is_empty() {
                    backend.start_session(start_request(6)).unwrap();
                    assert!(backend.poll(true).is_empty());
                }
            }
        }
    }

    #[test]
    fn a_text_is_recognized_on_a_display_with_a_scale_to_the_left() {
        // Windows gives the size of this display in pixels, and its text has twice the pixels.
        let (width, height) = (600, 200);
        let (left, top) = (200, 80);
        let mut picture = RgbaFrame::solid(width, height, [255; 4]);
        for (row, pixels) in crate::fake::LABEL.iter().enumerate() {
            for (column, _) in pixels.match_indices('#') {
                for (x, y) in [(0, 0), (1, 0), (0, 1), (1, 1)] {
                    let (x, y) = (left + 2 * column + x, top + 2 * row + y);
                    let pixel = (y * width as usize + x) * 4;
                    picture.rgba[pixel..pixel + 3].fill(0);
                }
            }
        }
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
        backend.test_desktop.displays = vec![ComputerDisplay {
            origin_x: -600,
            origin_y: 50,
            logical_width: f64::from(width),
            logical_height: f64::from(height),
            physical_width: width as i32,
            physical_height: height as i32,
            scale_factor: 2.0,
            ..test_display()
        }];
        backend.test_desktop.picture = Some(picture);
        backend.start_session(start_request(5)).unwrap();
        let reply = inspect(&mut backend, Query::Ocr(ComputerTextQuery::default()));
        let Ok(InspectResult::Ocr(text)) = reply else {
            panic!("the reply is a recognized text");
        };
        let [line] = text.blocks.as_slice() else {
            panic!("{text:?}");
        };
        assert_eq!(line.text, "Run Tests");
        let pointer = act(
            &mut backend,
            samples::action("click", samples::by_ref(&line.ref_id)),
        );
        let pointer = pointer.unwrap().pointer.unwrap();
        // The label begins at 200,80 of the picture and has 138x22 pixels.
        assert!((pointer.x - -331.0).abs() < 6.0, "{pointer:?}");
        assert!((pointer.y - 141.0).abs() < 6.0, "{pointer:?}");
    }

    #[test]
    fn a_picture_shows_only_the_selected_display() {
        let mut backend = started();
        let second = ComputerDisplay {
            display_id: "win-2".into(),
            origin_x: 1920,
            ..test_display()
        };
        backend.test_desktop.displays.push(second.clone());
        backend.sessions.get_mut(TAB).unwrap().displays.push(second);
        let screenshot = Query::Screenshot(ComputerScreenshotQuery {
            display_id: "win-2".into(),
            ..Default::default()
        });
        let text = Query::Ocr(ComputerTextQuery {
            display_id: "win-2".into(),
            ..Default::default()
        });
        for query in [screenshot, text] {
            let refused = inspect(&mut backend, query).unwrap_err();
            assert_eq!(
                (refused.code, refused.message.as_str()),
                (
                    3,
                    "Select the requested Windows display before capturing it"
                )
            );
        }
        // The elements of a window need no picture.
        let snapshot = Query::Snapshot(ComputerRefsQuery {
            display_id: "win-2".into(),
            ..Default::default()
        });
        inspect(&mut backend, snapshot).unwrap();
    }

    #[cfg(target_os = "windows")]
    #[test]
    fn losing_the_indicator_restores_it_and_keeps_the_session_active() {
        crate::test_limit::run_with_limit(|| {
            let mut backend = started();
            backend.hud.ensure_native().unwrap();
            backend
                .update_overlay(UpdateOverlayRequest {
                    tab_id: TAB.into(),
                    session_generation: 5,
                    active_control: true,
                    ..Default::default()
                })
                .unwrap();
            assert!(backend.hud.visible_for_test());
            backend.hud.hide_native_for_test();
            assert!(!backend.hud.visible_for_test());
            while !backend.hud.visible_for_test() {
                let events = backend.poll(false);
                assert_eq!(authority_events(&events).len(), 0);
                assert!(backend.sessions[TAB].core.is_active());
                std::thread::sleep(Duration::from_millis(10));
            }
            act(&mut backend, key("press", "a")).unwrap();
        });
    }

    #[test]
    fn the_indicator_follows_the_display_that_the_session_controls() {
        let mut backend = started();
        let second = ComputerDisplay {
            display_id: "win-2".into(),
            origin_x: 1920,
            physical_width: 3840,
            physical_height: 2160,
            scale_factor: 2.0,
            ..Default::default()
        };
        let session = backend.sessions.get_mut(TAB).unwrap();
        session.displays.push(second.clone());
        backend.test_desktop.displays.push(second.clone());
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                active_control: true,
                ..Default::default()
            })
            .unwrap();
        let place = |backend: &WindowsBackend| backend.hud.display.as_ref().unwrap().origin_x;
        assert_eq!(place(&backend), 0);
        backend
            .update_stream_config(UpdateStreamConfigRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                display_id: "win-2".into(),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(place(&backend), 1920);
        assert_eq!(backend.hud.display, Some(second));
    }

    #[test]
    fn a_recording_uses_the_requested_keyframe_interval() {
        let mut backend = started();
        backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: TAB.into(),
                recording_id: "r1".into(),
                session_generation: 5,
                keyframe_interval_ms: 2_000,
            })
            .unwrap();
        let schedule = &mut backend.sessions.get_mut(TAB).unwrap().rec_keyframes;
        let start = Instant::now();
        assert!(schedule.is_first() && schedule.is_due(start));
        schedule.sent(start);
        let after = |milliseconds| start + std::time::Duration::from_millis(milliseconds);
        assert!(!schedule.is_due(after(1_999)) && schedule.is_due(after(2_000)));
    }

    #[test]
    fn an_expectation_refuses_an_action_for_another_application() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        let expecting = |window| samples::expecting(key("press", "a"), "NOTEPAD", window);
        act(&mut backend, expecting("notes")).unwrap();
        assert_eq!(
            act(&mut backend, expecting("Settings")).unwrap_err().reason,
            RpcErrorReason::ComputerExpectationMismatch
        );
    }

    #[test]
    fn an_action_reports_its_point_and_compares_nothing_without_a_request() {
        let mut backend = started();
        let reply = act(&mut backend, pointer("click", 12.0, 34.0)).unwrap();
        let point = reply.pointer.unwrap();
        assert_eq!((point.x, point.y), (12.0, 34.0));
        assert_eq!(
            reply.effect.unwrap().status,
            ComputerActionEffectStatus::Unverified as i32
        );
        let drag = samples::drag(samples::at(1.0, 2.0), samples::at(7.0, 8.0));
        let point = act(&mut backend, drag).unwrap().pointer.unwrap();
        assert_eq!((point.x, point.y), (7.0, 8.0));
        let reply = act(&mut backend, key("press", "a")).unwrap();
        assert_eq!(reply.pointer, None);
    }

    #[test]
    fn a_larger_picture_gets_more_data() {
        let mut backend = started();
        let display = &mut backend.sessions.get_mut(TAB).unwrap().displays[0];
        (display.physical_width, display.physical_height) = (3840, 2160);
        // A view of 960x540 points, and one of the complete display.
        for (max_width, max_height, expected) in [(961, 540, 3_600), (1920, 1080, 7_200)] {
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: TAB.into(),
                    session_generation: 5,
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
            assert_eq!(backend.sessions[TAB].target_bitrate_kbps, expected);
        }
    }

    #[test]
    fn a_clipboard_write_needs_no_picture() {
        use ComputerActionEffectStatus::{Confirmed, None as NoEffect};

        let mut backend = started();
        let display = &backend.sessions[TAB].displays[0];
        let size = [display.physical_width, display.physical_height].map(|size| size as u32);
        backend.test_desktop.picture = Some(RgbaFrame::solid(size[0], size[1], [9; 4]));
        let mut effect = |takes_clipboard, action| {
            backend.test_desktop.takes_clipboard = takes_clipboard;
            let reply = backend.executed(ExecuteActionRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                action: Some(action),
                verify_effect: true,
            });
            let captures = std::mem::take(&mut backend.test_desktop.action_captures);
            (reply.map(|reply| reply.effect.unwrap().status()), captures)
        };
        let write = || samples::clipboard_write("text");
        let (refused, captures) = effect(false, write());
        assert_eq!(refused.unwrap_err().message, action::unavailable().message);
        assert_eq!(captures, 0);
        assert_eq!(effect(true, write()), (Ok(Confirmed), 0));
        assert_eq!(effect(true, pointer("click", 1.0, 1.0)), (Ok(NoEffect), 2));
    }

    /// The button "Save" and the field "Title" in the window of the editor, and their refs.
    fn editor_with_elements() -> (WindowsBackend, [String; 2]) {
        let mut backend = started();
        // Another window covers the left half of the editor.
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        let element = |control_type: &str, name: &str, y| accessibility::UiaNode {
            pid: EDITOR,
            exe_name: Some("notepad.exe".into()),
            control_type: control_type.into(),
            has_value: true,
            bounds: ComputerRect {
                x: 150.0,
                y,
                width: 20.0,
                height: 10.0,
            },
            ..node(name)
        };
        backend.test_desktop.nodes.nodes = vec![
            element("Button", "Save", 10.0),
            element("Edit", "Title", 30.0),
        ];
        let reply = inspect(&mut backend, query("snapshot", "", false)).unwrap();
        let elements = refs(&reply).try_into().unwrap();
        (backend, elements)
    }

    #[test]
    fn a_single_click_selects_a_row_without_invoking_its_default_action() {
        for role in ["ListItem", "TreeItem", "DataItem"] {
            let (mut backend, _) = editor_with_elements();
            let row = &mut backend.test_desktop.nodes.nodes[0];
            row.control_type = role.into();
            row.is_in_row = true;
            let snapshot = inspect(&mut backend, query("snapshot", "", false)).unwrap();
            let item = by_ref(&refs(&snapshot)[0]);
            act(&mut backend, samples::action("click", item)).unwrap();
            assert_eq!(backend.test_desktop.actions, [], "{role}");
            assert_eq!(
                backend.sessions[TAB].pressed.held.lock().cursor,
                (160.0, 15.0)
            );
        }
    }

    #[test]
    fn another_window_of_the_same_process_still_covers_a_row() {
        let (mut backend, _) = editor_with_elements();
        let desktop = &mut backend.test_desktop;
        desktop.nodes.nodes[0].window = Some(desktop.windows[1].clone());
        let mut front = desktop.windows[1].clone();
        front.window_id = "hwnd-900".into();
        front.title = "Second window".into();
        let row = &mut desktop.nodes.nodes[0];
        row.control_type = "ListItem".into();
        row.is_in_row = true;
        let snapshot = inspect(&mut backend, query("snapshot", "", false)).unwrap();
        let item = by_ref(&refs(&snapshot)[0]);
        backend.test_desktop.windows[1].focused = false;
        backend.test_desktop.windows.insert(0, front);
        let refusal = act(&mut backend, samples::action("click", item)).unwrap_err();
        assert!(refusal.message.contains("Second window"), "{refusal:?}");
        assert_eq!(backend.test_desktop.actions, []);
        backend.test_desktop.windows.remove(0);
        act(
            &mut backend,
            samples::action("click", by_ref(&refs(&snapshot)[0])),
        )
        .unwrap();
        assert_eq!(
            backend.sessions[TAB].pressed.held.lock().cursor,
            (160.0, 15.0)
        );
    }

    /// Clicks a ref twice, which needs the pointer, and returns where it arrives.
    fn double_click(
        backend: &mut WindowsBackend,
        ref_id: &str,
    ) -> Result<(f64, f64), BackendError> {
        let reply = act(backend, samples::action("dblclick", by_ref(ref_id)))?;
        let point = reply.pointer.unwrap();
        assert_eq!(
            backend.sessions[TAB].pressed.held.lock().cursor,
            (point.x, point.y)
        );
        Ok((point.x, point.y))
    }

    #[test]
    fn an_action_by_ref_follows_its_element_and_ignores_the_layers_above_it() {
        let (mut backend, [button, _]) = editor_with_elements();
        let layer = accessibility::UiaNode {
            control_type: "Pane".into(),
            name: String::new(),
            ..backend.test_desktop.nodes.nodes[0].clone()
        };
        backend.test_desktop.nodes.nodes.push(layer);
        act(&mut backend, samples::action("click", by_ref(&button))).unwrap();
        assert_eq!(
            backend.test_desktop.actions,
            [(0, None)],
            "without the pointer"
        );
        assert_eq!(double_click(&mut backend, &button).unwrap(), (160.0, 15.0));

        backend.test_desktop.nodes.nodes[0].bounds.y = 50.0;
        assert_eq!(double_click(&mut backend, &button).unwrap(), (160.0, 55.0));
        let to_button = samples::drag(samples::at(150.0, 50.0), by_ref(&button));
        let end = act(&mut backend, to_button).unwrap().pointer.unwrap();
        assert_eq!((end.x, end.y), (160.0, 55.0));

        // An application that does not answer gets the click at the last place.
        backend.test_desktop.is_hung = true;
        assert_eq!(double_click(&mut backend, &button).unwrap(), (160.0, 15.0));
        backend.test_desktop.is_hung = false;

        // It moves below the other window.
        backend.test_desktop.nodes.nodes[0].bounds.x = 10.0;
        let covered = double_click(&mut backend, &button).unwrap_err().message;
        let cover = "the window \"Bitwarden Web Vault\" of 1Password covers element";
        assert!(covered.starts_with(cover), "{covered}");
        let fill = samples::action("fill", by_ref(&button));
        assert!(act(&mut backend, fill).is_err());

        backend.test_desktop.nodes.nodes[0].name = "Discard".into();
        let renamed = double_click(&mut backend, &button).unwrap_err().message;
        assert!(renamed.contains("is \"Discard\" now"), "{renamed}");
        backend.test_desktop.gone = vec![0];
        let to_button = samples::drag(samples::at(150.0, 50.0), by_ref(&button));
        for action in [samples::action("click", by_ref(&button)), to_button] {
            let refused = act(&mut backend, action).unwrap_err();
            let gone = format!("element {button} is gone. Take a new snapshot");
            assert_eq!((refused.code, refused.message), (5, gone));
        }
        assert_eq!(backend.test_desktop.actions.len(), 1);
    }

    /// `ApplicationFrameHost.exe` owns the window of each application from the Store.
    #[test]
    fn a_ref_finds_its_new_element_in_the_window_of_another_process() {
        const FRAME: i32 = 900;
        for is_picked in [false, true] {
            let (mut backend, _) = editor_with_elements();
            let desktop = &mut backend.test_desktop;
            desktop.frame_pid = Some(FRAME);
            for (window, title) in desktop.windows.iter_mut().zip(["Settings", "Calculator"]) {
                window.pid = FRAME;
                window.app_id = "ApplicationFrameHost.exe".into();
                window.title = title.into();
            }
            // The window with the focus shows the elements, and it is the one behind.
            desktop.windows.swap(0, 1);
            let button = if is_picked {
                pick_at(&mut backend, 160.0, 15.0).unwrap().ref_id
            } else {
                let reply = inspect(&mut backend, query("snapshot", "", false)).unwrap();
                refs(&reply)[0].clone()
            };
            // The application draws its button again, in another place.
            let desktop = &mut backend.test_desktop;
            let mut redrawn = desktop.nodes.nodes[0].clone();
            redrawn.bounds.y = 50.0;
            desktop.nodes.nodes.push(redrawn);
            desktop.gone = vec![0];
            assert_eq!(double_click(&mut backend, &button).unwrap(), (160.0, 55.0));
            // Another window of the same process gets the focus.
            for window in &mut backend.test_desktop.windows {
                window.focused = !window.focused;
            }
            assert_eq!(double_click(&mut backend, &button).unwrap(), (160.0, 55.0));
            // An application that does not answer is in the window of the snapshot.
            backend.test_desktop.is_hung = true;
            assert_eq!(double_click(&mut backend, &button).unwrap(), (160.0, 15.0));
        }
    }

    #[test]
    fn the_display_stays_on_from_the_begin_to_the_end_of_a_view() {
        const NOTHING: [bool; 0] = [];
        let mut backend = started();
        let poll = |backend: &mut WindowsBackend| {
            backend.poll(true);
            std::mem::take(&mut *backend.test_desktop.display_requests.lock().unwrap())
        };
        let watch = |backend: &mut WindowsBackend, primary: bool, low: bool| {
            let config = |is_watched: bool| {
                if is_watched {
                    viewer(640, 480)
                } else {
                    MediaStreamConfig::default()
                }
            };
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: TAB.into(),
                    session_generation: 5,
                    stream_config: Some(config(primary)),
                    low_tier_config: low.then(|| config(true)),
                    ..Default::default()
                })
                .unwrap();
        };
        assert_eq!(poll(&mut backend), NOTHING, "nobody watches");
        for (primary, low) in [(true, false), (false, true)] {
            watch(&mut backend, primary, low);
            assert_eq!(poll(&mut backend), [true]);
            // Each poll states it again.
            assert_eq!(poll(&mut backend), NOTHING);
            watch(&mut backend, false, false);
            assert_eq!(poll(&mut backend), [false]);
        }

        let recording = StartRecordingEncoderRequest {
            tab_id: TAB.into(),
            recording_id: "rec".into(),
            session_generation: 5,
            ..Default::default()
        };
        backend.start_recording_encoder(recording).unwrap();
        assert_eq!(poll(&mut backend), [true]);
        // An interruption ends by itself, and then the view continues.
        backend.set_authority(secure_desktop());
        assert_eq!(poll(&mut backend), NOTHING);
        backend.set_authority(WindowsAuthoritySnapshot::default());
        assert_eq!(poll(&mut backend), NOTHING);
        // A pause needs a handback.
        backend.stop.press();
        assert_eq!(poll(&mut backend), [false]);

        // The viewer stays connected during a pause.
        let mut backend = started();
        watch(&mut backend, true, false);
        assert_eq!(poll(&mut backend), [true]);
        backend.stop.press();
        assert_eq!(poll(&mut backend), [false]);

        let mut backend = started();
        watch(&mut backend, true, false);
        assert_eq!(poll(&mut backend), [true]);
        backend.shutdown();
        let requests = backend.test_desktop.display_requests.lock().unwrap();
        assert_eq!(*requests, [false], "the end of the companion");
    }

    #[test]
    fn nothing_changes_after_a_stop_while_the_application_answers() {
        for (call, kind, position) in [
            (Call::Read, "click", 0),
            (Call::Read, "dblclick", 0),
            (Call::Read, "fill", 1),
            (Call::Act, "fill", 1),
            // A `fill` at a point asks the application for the field there.
            (Call::Hit, "fill", 1),
        ] {
            let (mut backend, refs) = editor_with_elements();
            let action = if call == Call::Hit {
                pointer(kind, 160.0, 35.0)
            } else {
                samples::action(kind, by_ref(&refs[position]))
            };
            let stop = backend.stop.clone();
            let desktop = &mut backend.test_desktop;
            desktop.refuses_values = call == Call::Act;
            desktop.cannot_take_keys = call == Call::Act;
            desktop.focus = Some(position);
            desktop.stop_during = Some((call, stop));
            let refused = act(&mut backend, action).unwrap_err();
            assert!(refused.message.contains("stop shortcut"), "{refused:?}");
            let desktop = &backend.test_desktop;
            assert_eq!(desktop.actions, [], "{call:?} {kind}");
            assert_eq!(desktop.typed, [""; 0], "{call:?} {kind}");
            assert!(sent_nothing(&backend, TAB), "{call:?} {kind}");
        }
        // The press of a button that the application received has happened.
        let (mut backend, [button, _]) = editor_with_elements();
        backend.test_desktop.stop_during = Some((Call::Act, backend.stop.clone()));
        act(&mut backend, samples::action("click", by_ref(&button))).unwrap();
        assert_eq!(backend.test_desktop.actions, [(0, None)]);
    }

    #[test]
    fn an_open_list_takes_a_click_and_closes_with_the_focus_of_a_field() {
        let (mut backend, [button, field]) = editor_with_elements();
        let mut popup = backend.test_desktop.windows[1].clone();
        popup.window_id = "hwnd-9".into();
        popup.focused = false;
        popup.title = String::new();
        backend.test_desktop.windows.insert(0, popup);
        let mut list = backend.test_desktop.nodes.nodes[0].clone();
        list.control_type = "List".into();
        list.bounds.height = 40.0;
        backend.test_desktop.nodes.nodes.push(list);
        let refused = double_click(&mut backend, &button).unwrap_err();
        assert!(refused.message.contains("open list or menu covers"));
        backend.test_desktop.focus = Some(1);
        act(&mut backend, samples::action("fill", by_ref(&field))).unwrap();
        assert_eq!(backend.test_desktop.typed, ["new text"]);
        assert_eq!(backend.test_desktop.actions, []);
        // A tooltip lets the click through.
        backend.test_desktop.nodes.nodes[2].control_type = "ToolTip".into();
        double_click(&mut backend, &button).unwrap();
    }

    #[test]
    fn a_short_fill_uses_keys_even_when_the_field_accepts_a_value() {
        let (mut backend, [_, field]) = editor_with_elements();
        backend.test_desktop.focus = Some(1);
        for value in ["Violet174", "", &"a".repeat(200)] {
            act(&mut backend, samples::fill(by_ref(&field), value)).unwrap();
        }
        assert_eq!(backend.test_desktop.actions, []);
        assert_eq!(
            backend.test_desktop.typed,
            ["Violet174", "", &"a".repeat(200)]
        );
    }

    #[test]
    fn a_value_pattern_echo_cannot_confirm_a_fill() {
        let (mut backend, [_, field]) = editor_with_elements();
        let value = "x".repeat(512);
        backend.test_desktop.nodes.nodes[1].value.clone_from(&value);
        let reply = backend
            .executed(ExecuteActionRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                action: Some(samples::fill(by_ref(&field), &value)),
                verify_effect: true,
            })
            .unwrap();
        assert_eq!(backend.test_desktop.actions, [(1, Some(value))]);
        assert_eq!(
            reply.effect.unwrap().status(),
            ComputerActionEffectStatus::Unverified
        );
    }

    #[test]
    fn a_nonfocusable_field_can_still_receive_an_unverified_value() {
        let (mut backend, [_, field]) = editor_with_elements();
        backend.test_desktop.cannot_take_keys = true;
        backend.test_desktop.nodes.nodes[1].value = "June".into();
        let reply = backend
            .executed(ExecuteActionRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                action: Some(samples::fill(by_ref(&field), "June")),
                verify_effect: true,
            })
            .unwrap();
        assert_eq!(backend.test_desktop.actions, [(1, Some("June".into()))]);
        assert_eq!(backend.test_desktop.typed, [""; 0]);
        assert_eq!(
            reply.effect.unwrap().status(),
            ComputerActionEffectStatus::Unverified
        );
    }

    #[test]
    fn a_field_that_accepts_no_value_gets_the_keys() {
        let (mut backend, [button, field]) = editor_with_elements();
        backend.test_desktop.refuses_values = true;
        let fill = |ref_id: &str, text: &str| samples::fill(by_ref(ref_id), text);
        let refused = act(&mut backend, fill(&button, "text")).unwrap_err();
        assert!(refused.message.contains("takes no text"), "{refused:?}");
        let refused = act(&mut backend, fill(&field, "text")).unwrap_err();
        assert!(refused.message.contains("did not take the focus"));
        assert_eq!(
            backend.sessions[TAB].pressed.held.lock().cursor,
            (160.0, 35.0),
            "a click"
        );

        backend
            .sessions
            .get_mut(TAB)
            .unwrap()
            .pressed
            .held
            .lock()
            .cursor = (0.0, 0.0);
        backend.test_desktop.focus = Some(1);
        act(&mut backend, fill(&field, "one\r\ntwo")).unwrap();
        act(&mut backend, fill(&field, "")).unwrap();
        assert_eq!(backend.test_desktop.typed, ["onetwo", ""]);
        assert_eq!(
            backend.sessions[TAB].pressed.held.lock().cursor,
            (0.0, 0.0),
            "no click"
        );

        // The value of the field stays, and the effect says so.
        let reply = backend.executed(ExecuteActionRequest {
            tab_id: TAB.into(),
            session_generation: 5,
            action: Some(fill(&field, "text")),
            verify_effect: true,
        });
        let effect = reply.unwrap().effect.unwrap();
        assert!(effect.error_message.contains("another text"), "{effect:?}");

        // An editor of a web page accepts a value and ignores it.
        backend.test_desktop.refuses_values = false;
        let web_editor = &mut backend.test_desktop.nodes.nodes[1];
        (web_editor.is_web, web_editor.has_several_lines) = (true, true);
        act(&mut backend, fill(&field, "one\ntwo")).unwrap();
        assert_eq!(backend.test_desktop.typed.last().unwrap(), "one\ntwo");
        assert_eq!(backend.test_desktop.actions, []);
    }

    #[test]
    fn a_ref_of_a_snapshot_reads_its_element_and_a_wait_keeps_the_refs() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        backend.test_desktop.nodes = accessibility::UiaNodes {
            nodes: vec![node("Save"), node("Open")],
            is_truncated: true,
            is_unanswered: false,
        };
        let mut snapshot = |preserve_refs| {
            let reply = inspect(&mut backend, query("snapshot", "", preserve_refs)).unwrap();
            replies::snapshot(&reply).clone()
        };
        let first = snapshot(false);
        assert!(first.truncated);
        assert_eq!(first.elements[0].value, "hunter2");
        assert_eq!(first.elements[0].app_name, "firefox");
        assert_eq!(snapshot(true).elements[0].ref_id, "");

        let ref_id = &first.elements[1].ref_id;
        let element = |ref_id: &str| query("element", ref_id, false);
        let Ok(InspectResult::Element(read)) = inspect(&mut backend, element(ref_id)) else {
            panic!("the reply is an element");
        };
        assert_eq!((&read.name[..], &read.ref_id), ("Open", ref_id));
        assert_eq!(inspect(&mut backend, element("e0")).unwrap_err().code, 5);

        // A pick keeps its own ref, and the refs of the snapshot stay valid.
        let mut hit = || pick_at(&mut backend, 15.0, 15.0).unwrap();
        let pick = hit();
        assert!(pick.pick_id.is_empty() && !pick.region_pick);
        assert_ne!(pick.ref_id, *ref_id);
        assert_eq!(hit().ref_id, pick.ref_id);
        inspect(&mut backend, element(ref_id)).unwrap();
        inspect(&mut backend, element(&pick.ref_id)).unwrap();
    }

    #[test]
    fn a_reply_says_why_elements_are_missing() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        for (is_unanswered, expected) in [
            (false, String::new()),
            (true, inspect::unanswered("notepad")),
        ] {
            backend.test_desktop.nodes.is_truncated = true;
            backend.test_desktop.nodes.is_unanswered = is_unanswered;
            for query in [query("snapshot", "", false), query("find", "Send", false)] {
                let reply = inspect(&mut backend, query).unwrap();
                let snapshot = replies::snapshot(&reply);
                assert!(snapshot.truncated && snapshot.text.contains("incomplete"));
                assert_eq!(snapshot.notice, expected);
            }
        }
    }

    #[test]
    fn a_search_returns_only_the_elements_that_match() {
        let mut backend = started();
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        let button = |name| accessibility::UiaNode {
            control_type: "Button".into(),
            ..node(name)
        };
        let mut password = button("Password");
        password.is_password = true;
        backend.test_desktop.nodes.nodes =
            vec![node("Save"), button("Save"), button("Save as"), password];
        let mut find = |text: &str, role: &str, limit| {
            let query = Query::Find(ComputerFindQuery {
                text: text.into(),
                role: role.into(),
                limit,
                ..Default::default()
            });
            let found = inspect(&mut backend, query).unwrap();
            let snapshot = replies::snapshot(&found);
            let names = snapshot.elements.iter().map(|element| element.name.clone());
            (names.collect::<Vec<_>>(), snapshot.truncated, refs(&found))
        };
        let (names, truncated, _) = find("save", "", 0);
        assert_eq!(names, ["Save", "Save", "Save as"]);
        assert!(!truncated);
        assert_eq!(find("save", "AXButton", 0).0, ["Save", "Save as"]);
        // Each other element has this value.
        assert_eq!(find("hunter2", "button", 0).0, ["Save", "Save as"]);
        let (names, truncated, refs) = find("save", "button", 1);
        assert_eq!((names.len(), truncated), (1, true));
        act(&mut backend, samples::action("move", by_ref(&refs[0]))).unwrap();
    }

    #[test]
    fn the_viewers_get_the_image_of_an_old_shape_again_after_a_reset() {
        let display = ComputerDisplay {
            origin_x: 100,
            ..test_display()
        };
        let (mut shape, mut flow) = (None, FlowController::new());
        let mut update = |flow: &mut FlowController, cursor| {
            let sent = resolve_cursor(&mut shape, flow, &display, cursor);
            assert_eq!((sent.width, sent.hotspot_x), (1, 2));
            (sent.x, sent.cursor_id, sent.rgba)
        };
        let with_shape = || MediaCursorUpdate {
            x: 5.0,
            width: 1,
            height: 1,
            hotspot_x: 2,
            rgba: vec![9; 4],
            ..Default::default()
        };
        let moved = || MediaCursorUpdate {
            x: 6.0,
            ..Default::default()
        };
        let (x, id, rgba) = update(&mut flow, with_shape());
        assert_eq!((x, rgba), (107.0, vec![9; 4]));
        assert_ne!(id, "");
        // The viewers keep the image by its ID.
        assert_eq!(update(&mut flow, moved()), (108.0, id.clone(), vec![]));
        assert_eq!(update(&mut flow, with_shape()), (107.0, id.clone(), vec![]));

        // Private Entry begins. Windows gives the image only with another shape.
        flow.reset();
        assert_eq!(update(&mut flow, moved()), (108.0, id.clone(), vec![9; 4]));
        assert_eq!(update(&mut flow, moved()), (108.0, id, vec![]));
    }

    #[test]
    fn an_input_of_the_pointer_delays_the_sharp_picture() {
        let long_ago = Instant::now().checked_sub(Duration::from_secs(5)).unwrap();
        for (action, is_due) in [
            (key("press", "a"), true),
            (pointer("move", 10.0, 10.0), false),
            (samples::scroll(None, (0.0, 40.0)), false),
        ] {
            let mut backend = started();
            let core = &mut backend.sessions.get_mut(TAB).unwrap().core;
            core.configure(&MediaStreamConfig {
                enable_still_patches: true,
                ..viewer(1280, 720)
            });
            core.flow.note_damage(long_ago);
            core.flow.commit_encoded_frame();
            let now = Instant::now();
            act(&mut backend, action).unwrap();
            let core = &mut backend.sessions.get_mut(TAB).unwrap().core;
            assert_eq!(core.still_patch_is_due(false, now), is_due);
        }
    }

    /// A search takes up to two seconds, and a poll in the middle of it finds the change.
    #[test]
    fn a_change_of_the_desktop_in_the_middle_of_a_search_gives_no_elements() {
        for kind in ["snapshot", "find"] {
            let mut backend = started();
            backend.test_desktop.windows = vault_and_editor(EDITOR);
            backend.test_desktop.authority_during_wait = Some(WindowsAuthoritySnapshot {
                wts_disconnected: true,
                ..Default::default()
            });
            let request = InspectRequest {
                tab_id: TAB.into(),
                session_generation: 5,
                req: Some(replies::request(query(kind, "Send", false))),
            };
            let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
                backend.inspect(request, meanwhile)
            });
            let refused = reply.err().unwrap();
            assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
            let lost = authority_events(&events);
            assert!(lost.len() == 1 && !lost[0].authority_available, "{lost:?}");
        }
    }

    #[test]
    fn a_change_of_the_desktop_before_a_field_has_the_focus_types_nothing() {
        let (mut backend, [_, field]) = editor_with_elements();
        backend.test_desktop.refuses_values = true;
        backend.test_desktop.authority_during_wait = Some(WindowsAuthoritySnapshot {
            wts_disconnected: true,
            ..Default::default()
        });
        let request = ExecuteActionRequest {
            tab_id: TAB.into(),
            session_generation: 5,
            action: Some(samples::fill(by_ref(&field), "text")),
            ..Default::default()
        };
        let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
            backend.execute_action(request, meanwhile)
        });
        let refused = reply.err().unwrap();
        assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
        assert_eq!(authority_events(&events).len(), 1);
        assert_eq!(backend.test_desktop.typed, [""; 0]);
    }

    #[test]
    fn a_waiting_search_keeps_waiting_when_the_app_has_not_answered() {
        let mut backend = started();
        backend.test_desktop.is_hung = true;
        backend.test_desktop.windows = vault_and_editor(EDITOR);
        let request = Query::Find(ComputerFindQuery {
            text: "Save".into(),
            waiting: true,
            ..Default::default()
        });
        let found = inspect(&mut backend, request).unwrap();
        assert!(replies::snapshot(&found).truncated);
        assert_eq!(replies::snapshot(&found).elements.len(), 0);
    }

    #[test]
    fn a_snapshot_of_an_application_that_does_not_answer_is_an_error() {
        let mut backend = started();
        let snapshot = || query("snapshot", "", false);
        backend.test_desktop.is_hung = true;
        // Without a focused window, no application has to answer.
        inspect(&mut backend, snapshot()).unwrap();

        backend.test_desktop.windows = vault_and_editor(EDITOR);
        let error = inspect(&mut backend, snapshot()).unwrap_err();
        assert_eq!(error.reason, RpcErrorReason::ComputerUnavailable);
        assert!(error.message.contains("did not answer"));
        assert!(backend.sessions[TAB].core.is_active());
    }

    #[test]
    fn a_point_without_an_element_is_a_region_without_a_ref() {
        let mut backend = started();
        let pick = pick_at(&mut backend, 3.0, 4.0).unwrap();
        assert!(pick.region_pick && pick.ref_id.is_empty() && pick.pick_id.is_empty());
        assert_eq!(pick.display_id, "win-1");
    }

    #[test]
    fn a_low_tier_after_private_entry_continues_its_sequence() {
        let mut backend = started();
        let configure = |backend: &mut WindowsBackend| {
            backend
                .update_stream_config(UpdateStreamConfigRequest {
                    tab_id: TAB.into(),
                    session_generation: 5,
                    stream_config: Some(viewer(1280, 720)),
                    low_tier_config: Some(viewer(640, 360)),
                    ..Default::default()
                })
                .unwrap();
        };
        let next_low_seq = |backend: &mut WindowsBackend| {
            let session = backend.sessions.get_mut(TAB).unwrap();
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
                    tab_id: TAB.into(),
                    session_generation: 5,
                    private_entry,
                    ..Default::default()
                })
                .unwrap();
            assert!(backend.sessions[TAB].low_stream.is_none());
        }
        configure(&mut backend);
        assert_eq!(next_low_seq(&mut backend), 3);
    }

    #[test]
    fn windows_private_entry_primary_video_stops_on_authority_loss() {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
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
                stream_config: Some(viewer(128, 96)),
                ..Default::default()
            })
            .unwrap();
        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "private-video".into(),
                session_generation: 1,
                private_entry: true,
                ..Default::default()
            })
            .unwrap();
        let video = |backend: &mut WindowsBackend| {
            let session = backend.sessions.get_mut("private-video").unwrap();
            session.core.visible_flow(false).is_some()
        };
        assert!(video(&mut backend));
        backend.set_authority(WindowsAuthoritySnapshot {
            wts_disconnected: true,
            ..Default::default()
        });
        let action = backend.executed(ExecuteActionRequest {
            tab_id: "private-video".into(),
            session_generation: 1,
            action: Some(pointer("move", 5.0, 6.0)),
            ..Default::default()
        });
        assert_eq!(
            action.unwrap_err().reason,
            RpcErrorReason::ComputerAwaitingHandback
        );
        assert!(sent_nothing(&backend, "private-video"));
        assert!(!video(&mut backend));
        assert!(backend.drain_events().iter().any(|event| matches!(
            event, BackendEvent::SessionAuthority(ev)
                if !ev.authority_available && ev.reason == ComputerBlockedReason::SessionAuthorityLost as i32
        )));
    }

    #[test]
    fn an_absent_action_and_the_start_of_a_program_send_no_input() {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "dispatch".into(),
                mode: crate::proto::leapmux::v1::ComputerSessionMode::Physical as i32,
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
        assert!(sent_nothing(&backend, "dispatch"));
    }

    #[test]
    fn native_regression_a_disconnected_session_prevents_any_input_dispatch() {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "lost".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 8,
                ..Default::default()
            })
            .unwrap();
        backend.set_authority(WindowsAuthoritySnapshot {
            wts_disconnected: true,
            ..Default::default()
        });
        let result = backend.executed(ExecuteActionRequest {
            tab_id: "lost".into(),
            session_generation: 8,
            action: Some(pointer("mouse_down", 5.0, 6.0)),
            ..Default::default()
        });
        assert_eq!(
            result.unwrap_err().reason,
            RpcErrorReason::ComputerAwaitingHandback
        );
        assert!(sent_nothing(&backend, "lost"));
        assert!(backend.drain_events().into_iter().any(|event| matches!(event, BackendEvent::SessionAuthority(event) if !event.authority_available)));
    }

    #[test]
    fn native_regression_stale_overlay_cannot_change_session_or_policy() {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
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
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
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
        assert!(backend.sessions["test-tab"].recording_active);
        assert_eq!(backend.sessions["test-tab"].recording_id, "new-recording");
    }

    #[test]
    fn native_regression_feedback_rejects_stale_generation() {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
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
    fn windows_recording_failure_paths_and_controlled_shutdown_release() {
        let mut backend =
            WindowsBackend::new_isolated_for_test(WindowsAuthoritySnapshot::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "w-rec".into(),
                mode: ComputerSessionMode::Physical as i32,
                display_id: String::new(),
                session_generation: 2,
            })
            .unwrap();

        let stale = backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "w-rec".into(),
                recording_id: "r1".into(),
                session_generation: 1,
                keyframe_interval_ms: 10_000,
            })
            .unwrap_err();
        assert_eq!(stale.reason, RpcErrorReason::ComputerGenerationStale);

        backend
            .update_overlay(UpdateOverlayRequest {
                tab_id: "w-rec".into(),
                session_generation: 2,
                active_control: true,
                controller_label: "User".into(),
                private_entry: true,
            })
            .unwrap();
        let pe = backend
            .start_recording_encoder(StartRecordingEncoderRequest {
                tab_id: "w-rec".into(),
                recording_id: "r1".into(),
                session_generation: 2,
                keyframe_interval_ms: 10_000,
            })
            .unwrap_err();
        assert_eq!(pe.reason, RpcErrorReason::ComputerHostPaused);

        backend
            .executed(ExecuteActionRequest {
                tab_id: "w-rec".into(),
                session_generation: 2,
                action: Some(key("key_down", "Shift")),
                ..Default::default()
            })
            .unwrap();
        backend.shutdown();
        assert!(backend.sessions.is_empty());
        assert!(release_log(&backend).contains(&released("key_up", "Shift")));
    }

    #[test]
    fn no_sound_from_before_or_during_private_entry_reaches_the_viewer() {
        let mut backend = started();
        let session = backend.sessions.get_mut(TAB).unwrap();
        session.audio_enabled = true;
        session.wasapi = Some(capture::NativeWasapiLoopback::without_device());
        // Each call gives the sound that the thread captured at `epoch`, and returns what waits for
        // the viewer.
        let sound = |backend: &WindowsBackend, epoch: Option<u64>| {
            let sound = backend.sessions[TAB].wasapi.as_ref().unwrap();
            let epoch = epoch.unwrap_or_else(|| sound.epoch());
            sound.capture_for_test(vec![MediaAudioPacket::default()], epoch);
            sound
                .drain_packets(&crate::session::SoundPermit::for_test())
                .len()
        };
        let set_private_entry = |backend: &mut WindowsBackend, private_entry| {
            backend
                .update_overlay(UpdateOverlayRequest {
                    tab_id: TAB.into(),
                    session_generation: 5,
                    private_entry,
                    ..Default::default()
                })
                .unwrap();
        };
        assert_eq!(sound(&backend, None), 1);

        let capture = backend.sessions[TAB].wasapi.as_ref().unwrap();
        let before = capture.epoch();
        capture.capture_for_test(vec![MediaAudioPacket::default()], before);
        set_private_entry(&mut backend, true);
        let capture = backend.sessions[TAB].wasapi.as_ref().unwrap();
        assert!(
            capture
                .drain_packets(&crate::session::SoundPermit::for_test())
                .is_empty(),
            "it waited for the viewer"
        );
        let during = capture.epoch();
        assert_eq!(sound(&backend, None), 0, "the capture is off");

        set_private_entry(&mut backend, false);
        for late in [before, during] {
            assert_eq!(sound(&backend, Some(late)), 0);
        }
        assert_eq!(sound(&backend, None), 1);
    }

    #[test]
    fn a_loss_of_authority_ends_the_sound_and_refuses_each_capture() {
        let mut backend = started();
        let session = backend.sessions.get_mut(TAB).unwrap();
        session.audio_enabled = true;
        session.wasapi = Some(capture::NativeWasapiLoopback::without_device());
        assert!(session.core.authorize_media().is_some());

        // The separate desktop takes the picture away, and not the sound.
        backend.set_authority(secure_desktop());
        backend.poll(true);
        let session = &backend.sessions[TAB];
        assert!(session.core.authorize_media().is_none());
        assert!(session.core.authorize_sound().is_some());
        let sound = session.wasapi.as_ref().unwrap();
        sound.capture_for_test(vec![MediaAudioPacket::default()], sound.epoch());
        assert_eq!(
            sound
                .drain_packets(&crate::session::SoundPermit::for_test())
                .len(),
            1
        );

        backend.set_authority(WindowsAuthoritySnapshot {
            wts_disconnected: true,
            ..Default::default()
        });
        backend.poll(true);
        let session = &backend.sessions[TAB];
        assert!(session.wasapi.is_none() && !session.audio_enabled);
        assert!(session.core.authorize_media().is_none());
        assert!(session.core.authorize_sound().is_none());
    }
}
