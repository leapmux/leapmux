//! Core `PlatformBackend` trait and generation-fenced error types shared across real OS backends and
//! `FakeBackend`.

#[cfg(any(target_os = "linux", target_os = "windows", test))]
use std::sync::atomic::{AtomicU32, Ordering};
use std::time::Instant;

use crate::diff::RgbaFrame;
use crate::platform::action::{self, Operation, Place};
use crate::proto::leapmux::computer_ipc::v1::{
    DecodeRecordingFramesRequest, DecodeRecordingFramesResponse, ExecuteActionRequest,
    ExecuteActionResponse, HitTestRequest, HitTestResponse, InspectRequest, InspectResponse,
    MediaFeedbackPush, MediaPacketEvent, RecordingMediaChunkEvent, ReleaseHeldInputsResponse,
    SessionAuthorityEvent, SessionInterruptionEvent, StartRecordingEncoderRequest,
    StartSessionRequest, StartSessionResponse, StopRecordingEncoderRequest, StopSessionRequest,
    TranscodeFrameRequest, TranscodeFrameResponse, UpdateOverlayRequest, UpdateStreamConfigRequest,
};
use crate::proto::leapmux::v1::{
    ComputerAvailability, ComputerBlockedReason, ComputerDisplay, RpcErrorReason,
};
use crate::recognition::Recognition;
use crate::runner::Meanwhile;
use crate::session::SessionCore;

/// The name of this operating system in the messages to the Worker, which are the names of Go.
pub const HOST_OS: &str = if cfg!(target_os = "macos") {
    "darwin"
} else {
    std::env::consts::OS
};

/// Why a session paused after the user pressed the stop shortcut.
pub const STOP_SHORTCUT_PRESSED: &str =
    "Someone pressed the stop shortcut on the computer. Hand control back to continue";

/// Structured error returned by `PlatformBackend` methods and serialized onto `IpcErrorResponse`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct BackendError {
    /// Connect/gRPC status code integer (e.g., 3=InvalidArgument, 5=NotFound, 7=PermissionDenied, 8=ResourceExhausted, 9=FailedPrecondition, 14=Unavailable).
    pub code: i32,
    pub reason: RpcErrorReason,
    pub message: String,
    /// For a text that stopped: the number of its characters (Unicode code points) that arrived.
    pub typed_characters: u32,
}

impl BackendError {
    #[must_use]
    pub fn invalid_argument(msg: impl Into<String>) -> Self {
        Self {
            code: 3,
            reason: RpcErrorReason::Unspecified,
            message: msg.into(),
            typed_characters: 0,
        }
    }

    #[must_use]
    pub fn not_found(msg: impl Into<String>) -> Self {
        Self {
            code: 5,
            reason: RpcErrorReason::Unspecified,
            message: msg.into(),
            typed_characters: 0,
        }
    }

    #[must_use]
    pub fn failed_precondition(reason: RpcErrorReason, msg: impl Into<String>) -> Self {
        Self {
            code: 9,
            reason,
            message: msg.into(),
            typed_characters: 0,
        }
    }

    /// Adds the number of the characters of a stopped text that arrived.
    #[must_use]
    pub fn with_typed_characters(self, typed_characters: u32) -> Self {
        Self {
            typed_characters,
            ..self
        }
    }

    /// For a desktop that cannot capture or act now.
    #[must_use]
    pub fn unavailable(msg: impl Into<String>) -> Self {
        Self::failed_precondition(RpcErrorReason::ComputerUnavailable, msg)
    }

    /// For a session that is paused or private, and for a private content of the clipboard.
    #[must_use]
    pub fn host_paused(msg: impl Into<String>) -> Self {
        Self::failed_precondition(RpcErrorReason::ComputerHostPaused, msg)
    }

    /// For an action or a read while the system gives no picture or takes no input for a time.
    /// The same call can succeed later.
    #[must_use]
    pub fn interrupted(msg: impl Into<String>) -> Self {
        Self::failed_precondition(RpcErrorReason::ComputerInterrupted, msg)
    }

    /// For a reply that is too large, or a request that must wait for the transport.
    #[must_use]
    pub fn resource_exhausted(msg: impl Into<String>) -> Self {
        Self {
            code: 8,
            reason: RpcErrorReason::Unspecified,
            message: msg.into(),
            typed_characters: 0,
        }
    }

    #[must_use]
    pub fn stale_generation(expected: u64, current: u64) -> Self {
        Self::failed_precondition(
            RpcErrorReason::ComputerGenerationStale,
            format!("stale session_generation {expected}; current generation is {current}"),
        )
    }

    #[must_use]
    pub fn protected_state(reason: ComputerBlockedReason, msg: impl Into<String>) -> Self {
        let rpc_reason = match reason {
            ComputerBlockedReason::SessionAuthorityLost => RpcErrorReason::ComputerAwaitingHandback,
            ComputerBlockedReason::PolicyDisabled => RpcErrorReason::ComputerPolicyDisabled,
            _ => RpcErrorReason::ComputerHostPaused,
        };
        Self::failed_precondition(rpc_reason, msg)
    }

    /// For an action that the stop shortcut ended. Each later request of the session gets the same
    /// error from the pause.
    #[must_use]
    pub fn stopped() -> Self {
        Self::protected_state(
            ComputerBlockedReason::LocalKillSwitch,
            STOP_SHORTCUT_PRESSED,
        )
    }
}

/// Wall-clock timestamp for a capture event which has no native sample timestamp.
#[must_use]
pub fn unix_time_us() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |duration| duration.as_micros() as i64)
}

/// The configured stop shortcut. `Ctrl+Alt+Escape` always works also.
#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
#[repr(u32)]
#[expect(
    clippy::enum_variant_names,
    reason = "each shortcut holds the Control key"
)]
pub enum PanicHotkey {
    #[default]
    ControlAlt = 0,
    ControlShift = 1,
    ControlAltShift = 2,
}

impl PanicHotkey {
    /// # Errors
    /// Returns an error for a shortcut that the input monitors do not support.
    pub fn parse(chord: &str) -> Result<Self, BackendError> {
        match chord {
            "" | "Ctrl+Alt+Escape" => Ok(Self::ControlAlt),
            "Ctrl+Shift+Escape" => Ok(Self::ControlShift),
            "Ctrl+Alt+Shift+Escape" => Ok(Self::ControlAltShift),
            _ => Err(BackendError::invalid_argument("unsupported stop shortcut")),
        }
    }

    /// The shortcut, with the name of each key on the keyboards of this system.
    #[must_use]
    pub const fn key_names(self) -> &'static str {
        const IS_MACOS: bool = cfg!(target_os = "macos");
        match self {
            Self::ControlAlt if IS_MACOS => "⌃⌥Esc",
            Self::ControlAlt => "Ctrl+Alt+Esc",
            Self::ControlShift if IS_MACOS => "⌃⇧Esc",
            Self::ControlShift => "Ctrl+Shift+Esc",
            Self::ControlAltShift if IS_MACOS => "⌃⌥⇧Esc",
            Self::ControlAltShift => "Ctrl+Alt+Shift+Esc",
        }
    }

    /// Reports whether Escape with these modifiers is a stop shortcut. On macOS, the bridge
    /// compares the keys of the local user, and it also requires that Command is up.
    #[must_use]
    pub const fn matches(self, ctrl: bool, alt: bool, shift: bool) -> bool {
        ctrl && ((alt && !shift)
            || (shift
                && match self {
                    Self::ControlAlt => false,
                    Self::ControlShift => !alt,
                    Self::ControlAltShift => alt,
                }))
    }
}

/// The configured stop shortcut, which the backend gives to the thread that watches the keyboard.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[derive(Debug)]
pub struct SharedHotkey(AtomicU32);

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl Default for SharedHotkey {
    fn default() -> Self {
        Self::new()
    }
}

#[cfg(any(target_os = "linux", target_os = "windows", test))]
impl SharedHotkey {
    #[must_use]
    pub const fn new() -> Self {
        Self(AtomicU32::new(PanicHotkey::ControlAlt as u32))
    }

    pub fn set(&self, chord: PanicHotkey) {
        self.0.store(chord as u32, Ordering::Relaxed);
    }

    #[must_use]
    pub fn get(&self) -> PanicHotkey {
        let number = self.0.load(Ordering::Relaxed);
        let configured = [PanicHotkey::ControlShift, PanicHotkey::ControlAltShift];
        configured
            .into_iter()
            .find(|chord| *chord as u32 == number)
            .unwrap_or_default()
    }
}

/// Unsolicited companion-to-worker events emitted by a `PlatformBackend`.
#[derive(Clone, Debug)]
pub enum BackendEvent {
    MediaPacket(MediaPacketEvent),
    RecordingChunk(RecordingMediaChunkEvent),
    SessionAuthority(SessionAuthorityEvent),
    /// The begin or the end of an interruption.
    Interruption(SessionInterruptionEvent),
    #[cfg_attr(
        not(any(target_os = "linux", test)),
        expect(dead_code, reason = "only the portal code of Linux constructs it")
    )]
    PersistWaylandRestoreToken(String),
}

impl BackendEvent {
    /// Returns the session generation of data that must be discarded on authority loss.
    #[must_use]
    pub fn session_payload(&self) -> Option<(&str, u64)> {
        match self {
            Self::MediaPacket(ev) => Some((&ev.tab_id, ev.session_generation)),
            Self::RecordingChunk(ev) => Some((&ev.tab_id, ev.session_generation)),
            _ => None,
        }
    }

    /// Returns the session and the generation of an event that a loss of authority makes wrong:
    /// the payload, and an interruption, because a pause replaces it.
    #[must_use]
    pub fn ends_with_authority_of(&self) -> Option<(&str, u64)> {
        match self {
            Self::Interruption(ev) => Some((&ev.tab_id, ev.session_generation)),
            _ => self.session_payload(),
        }
    }
}

/// A long computation. It owns its input and knows no session, so it can run beside the backend.
///
/// The argument is the time at which the computation must end. The caller then answers the request
/// itself, and it drops a later result.
pub type Job<T> = Box<dyn FnOnce(Instant) -> Result<T, BackendError> + Send>;

/// A text recognition that waits for its text. The runner completes it after the job, and then checks the
/// session again.
#[derive(Debug)]
pub struct RecognitionRequest {
    pub tab_id: String,
    pub session_generation: u64,
    pub preserve_refs: bool,
    /// The reply holds only the lines with this text. Empty selects each line.
    pub text: String,
}

/// What `inspect` gives.
pub enum Inspection {
    Reply(InspectResponse),
    /// The text recognition of a picture.
    Recognize(RecognitionRequest, Job<Recognition>),
}

/// What `execute_action` gives.
pub enum Execution {
    Reply(ExecuteActionResponse),
    /// The start of an application by a call without a time limit. `finish_action` completes the reply.
    #[cfg_attr(
        not(any(target_os = "windows", test)),
        expect(dead_code, reason = "the calls of the other systems have a limit")
    )]
    Start(Box<StartedAction>, Job<()>),
}

/// An action whose effect comes after the end of its job.
#[cfg_attr(
    not(any(target_os = "windows", test)),
    expect(dead_code, reason = "only Windows starts an application in a job")
)]
pub struct StartedAction {
    pub tab_id: String,
    pub session_generation: u64,
    pub operation: Operation<Place>,
    pub display: ComputerDisplay,
    /// The reply states the effect on the desktop.
    pub is_compared: bool,
    /// The picture from before the action. It can be absent, because the system gave none.
    pub before: Option<RgbaFrame>,
}

/// Cross-platform contract implemented by the macOS, Linux, Windows, and Fake backends.
///
/// One thread creates the backend and makes each call: see `runner`. So the backend needs no lock, and
/// it can use an API that belongs to one thread.
///
/// A wait that can take longer than about 3 seconds is a `Job`, which runs beside the backend. Each
/// shorter wait for an application stays in its function and calls `Meanwhile::poll` again and again. So
/// the video and the checks of the desktop continue, and only the other requests wait.
///
/// There are exceptions:
/// - A text on Linux takes up to 10 seconds on this thread. It polls between its parts.
/// - `start_session` gets no `Meanwhile`, so the video stops during a start. On Linux, the start of a
///   virtual desktop has two waits of up to 5 seconds each.
/// - Nothing polls during one native call, so the video stops then. The start of an application on macOS
///   takes up to 5 seconds, and a question to an application that hangs up to 2 seconds.
///
/// Every method validates `session_generation` before inspecting, capturing, or
/// injecting input, and never logs the text of an action or the clipboard.
pub trait PlatformBackend {
    /// Reports OS availability, permissions, virtual backend, and hardware encoders.
    fn availability(&self) -> ComputerAvailability;

    /// The user enabled Computer Use locally. Only macOS has this permission prompt.
    fn request_screen_recording(&self) {}

    /// Takes the stop shortcut and the stored token of the portal from `WorkerHelloAck`.
    fn configure(&mut self, panic_hotkey: PanicHotkey, wayland_restore_token: String);

    /// Returns the state of a session.
    ///
    /// # Errors
    /// Returns an error for a tab without a session.
    fn session_core(&mut self, tab_id: &str) -> Result<&mut SessionCore, BackendError>;

    /// Pauses each session whose permit the stop shortcut ended. The runner calls it before each
    /// request, and `poll` calls it itself.
    fn pause_stopped(&mut self);

    /// Applies the present stop shortcut to each session.
    fn update_policy(&mut self, panic_hotkey: PanicHotkey);

    /// Receives the local Worker's verified Linux software encoder path.
    ///
    /// # Errors
    /// Returns an error if the backend cannot use the supplied path.
    fn set_openh264_path(&mut self, _path: std::path::PathBuf) -> Result<(), BackendError> {
        Err(BackendError::invalid_argument(
            "Only Linux supports the OpenH264 download",
        ))
    }

    /// Starts a physical or virtual capture/control session at `req.session_generation`.
    ///
    /// # Errors
    /// Returns `BackendError` if session setup fails or the platform backend is unavailable.
    fn start_session(
        &mut self,
        req: StartSessionRequest,
    ) -> Result<StartSessionResponse, BackendError>;

    /// Stops an active session, releasing held inputs and stopping capture/audio/recording.
    ///
    /// # Errors
    /// Returns `BackendError` if teardown fails.
    fn stop_session(&mut self, req: StopSessionRequest) -> Result<(), BackendError>;

    /// Updates live display selection or stream configuration.
    ///
    /// # Errors
    /// Returns `BackendError` if the session is missing, stale, or the configuration is invalid.
    fn update_stream_config(&mut self, req: UpdateStreamConfigRequest) -> Result<(), BackendError>;

    /// Applies client `MediaFeedback` (RTT, ack seq, queue depth, keyframe request).
    ///
    /// # Errors
    /// Returns `BackendError` if feedback cannot be applied.
    fn apply_media_feedback(&mut self, req: MediaFeedbackPush) -> Result<(), BackendError>;

    /// Starts a separate recording encoder emitting fMP4 samples + indexed stills.
    ///
    /// # Errors
    /// Returns `BackendError` if the session is missing, stale, or the encoder cannot start.
    fn start_recording_encoder(
        &mut self,
        req: StartRecordingEncoderRequest,
    ) -> Result<(), BackendError>;

    /// Stops a separate recording encoder cleanly.
    ///
    /// An unknown recording has no effect. `drain_events` then returns each remaining picture of
    /// the recording: the ones that the encoder still holds, and a change that waits for the
    /// frame rate of the recording.
    ///
    /// # Errors
    /// Returns `BackendError` if the recording encoder cannot stop cleanly.
    fn stop_recording_encoder(
        &mut self,
        req: StopRecordingEncoderRequest,
    ) -> Result<(), BackendError>;

    /// Optionally transcodes a Browser tab CDP JPEG frame into H.264/HEVC/JPEG.
    ///
    /// # Errors
    /// Returns `BackendError` if transcoding fails or the input payload is invalid.
    fn transcode_frame(
        &mut self,
        req: TranscodeFrameRequest,
    ) -> Result<TranscodeFrameResponse, BackendError>;

    /// Releases the encoder of a transcode stream. An unknown ID has no effect.
    ///
    /// The default is for a backend that keeps no encoder between two frames.
    fn end_transcode_stream(&mut self, _stream_id: &str) {}

    /// Runs a read-only inspection query (displays, windows, apps, snapshot, ocr, screenshot).
    ///
    /// # Errors
    /// Returns `BackendError` on stale generation, Private Entry, protected state, or invalid query.
    fn inspect(
        &mut self,
        req: InspectRequest,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Inspection, BackendError>;

    /// Hit-tests the element at `(x, y)` for Point & Ask, without the value of a password field.
    ///
    /// # Errors
    /// Returns `BackendError` on stale generation, Private Entry, or protected state.
    fn hit_test(&mut self, req: HitTestRequest) -> Result<HitTestResponse, BackendError>;

    /// Executes an authorized control action. With `verify_effect`, compares the screen before
    /// and after it.
    ///
    /// # Errors
    /// Returns `BackendError` on stale generation, protected state, invalid target, or OS input failure.
    fn execute_action(
        &mut self,
        req: ExecuteActionRequest,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Execution, BackendError>;

    /// Completes an action after the end of its job, whose `result` can be an error. A backend without
    /// `Execution::Start` needs no implementation.
    ///
    /// # Errors
    /// As `execute_action`.
    fn finish_action(
        &mut self,
        _action: StartedAction,
        result: Result<(), BackendError>,
    ) -> Result<ExecuteActionResponse, BackendError> {
        result.and_then(|()| Err(action::unavailable()))
    }

    /// Releases all tracked held keys and mouse buttons for `tab_id`.
    ///
    /// The system can refuse a release. `held_inputs_released` of the reply is then false, and
    /// `poll` repeats the release. The flag is true for a tab without a held input, also for an
    /// unknown tab.
    ///
    /// # Errors
    /// Returns `BackendError` on stale generation.
    fn release_held_inputs(
        &mut self,
        tab_id: &str,
        session_generation: u64,
    ) -> Result<ReleaseHeldInputsResponse, BackendError>;

    /// Updates the host HUD overlay and the Private Entry mode.
    ///
    /// # Errors
    /// Returns `BackendError` if the overlay update cannot be applied.
    fn update_overlay(&mut self, req: UpdateOverlayRequest) -> Result<(), BackendError>;

    /// Returns the job that decodes exact frames or paced fallback frames from an fMP4 recording file.
    /// The job fails when the recording cannot be read or decoded.
    ///
    /// # Errors
    /// Returns `BackendError` for an invalid request.
    fn decode_recording_frames(
        &self,
        req: DecodeRecordingFramesRequest,
    ) -> Result<Job<DecodeRecordingFramesResponse>, BackendError>;

    /// Drains any pending unsolicited events (media packets, recording chunks, authority events).
    fn drain_events(&mut self) -> Vec<BackendEvent>;

    /// Polls continuous session authority and protected-state monitors on every call.
    /// Waits for transport capacity before encoding new media. Repeats each release of a held
    /// input that failed.
    fn poll(&mut self, media_ready: bool) -> Vec<BackendEvent>;

    /// Releases every held input across all active sessions on companion shutdown.
    fn shutdown(&mut self);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn another_thread_reads_the_configured_stop_shortcut() {
        let shared = SharedHotkey::new();
        assert_eq!(shared.get(), PanicHotkey::ControlAlt);
        for chord in [
            PanicHotkey::ControlShift,
            PanicHotkey::ControlAltShift,
            PanicHotkey::ControlAlt,
        ] {
            shared.set(chord);
            assert_eq!(shared.get(), chord);
        }
    }

    #[test]
    fn the_stop_shortcut_has_the_key_names_of_the_system() {
        let names = [
            PanicHotkey::ControlAlt,
            PanicHotkey::ControlShift,
            PanicHotkey::ControlAltShift,
        ]
        .map(PanicHotkey::key_names);
        let expected = if cfg!(target_os = "macos") {
            ["⌃⌥Esc", "⌃⇧Esc", "⌃⌥⇧Esc"]
        } else {
            ["Ctrl+Alt+Esc", "Ctrl+Shift+Esc", "Ctrl+Alt+Shift+Esc"]
        };
        assert_eq!(names, expected);
    }
}
