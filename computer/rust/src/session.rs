//! The state of a session that is the same on every system: whether the session is active,
//! interrupted or paused, its Private Entry, and what may leave it.
//!
//! A backend keeps its streams, its encoders and its held inputs beside a `SessionCore`. Each new
//! generation of a session gets a new `SessionCore`, so nothing of an old one can stay.

use std::sync::{Arc, OnceLock};
use std::time::Instant;

use crate::backend::{BackendError, BackendEvent};
use crate::flow::FlowController;
use crate::platform::pictures::describe;
use crate::proto::leapmux::computer_ipc::v1::{
    MediaFeedbackPush, MediaPacketEvent, RecordingMediaChunkEvent, SessionAuthorityEvent,
    SessionInterruptionEvent,
};
use crate::proto::leapmux::v1::{
    media_packet, ComputerBlockedReason, ComputerDisplay, MediaPacket, MediaStillPatch,
    MediaStreamConfig, MediaVideoFrame, StillImageFormat,
};
use crate::shots::ShotRing;
use crate::stop::StopPermit;

/// Maximum size of a still patch. A larger one occupies the connection for so long that
/// it delays the replies and the live video.
const MAX_STILL_PATCH_BYTES: usize = 8 * 1024 * 1024;

/// The quality of a still patch that is too large as PNG. `encode_rgba_to_jpeg` keeps the complete
/// resolution of the colors from 90 on, and a colored text needs it.
const STILL_JPEG_QUALITY: u8 = 92;

/// Permits one capture of the pictures, or one read of the desktop. Only `SessionCore` creates it.
///
/// A capture takes it by value, because the capture takes time and the next one needs a new check.
/// A function that reads one part of a capture borrows it.
///
/// The macOS setup probe returns a Boolean and never exposes a picture to a session.
/// A session capture without this check does not compile, and no test in this crate can state that. A
/// normal test cannot hold code that does not compile. Cargo compiles the examples of the
/// documentation only for a library, and the companion is a program.
#[must_use]
#[derive(Debug)]
pub struct CapturePermit(());

/// Permits the sound of one poll, also while the system gives no picture. Only `SessionCore` creates
/// it, and `CapturePermit` tells why no test states that.
#[must_use]
#[derive(Debug)]
pub struct SoundPermit(());

/// Permits the input of one action. Only `SessionCore` creates it. A function that changes the
/// desktop borrows it, except the release of an input, which every state permits.
///
/// It can end in the middle of the action: the local user presses the stop shortcut, or a poll during a
/// wait pauses or interrupts the session. So ask it before each event, and after each wait.
///
/// As for `CapturePermit`, no test in this crate can state that an input without it does not compile.
#[must_use]
#[derive(Debug)]
pub struct InputPermit(ActiveTime);

impl InputPermit {
    /// Reports whether the session permits no further input of this action.
    pub fn is_ended(&self) -> bool {
        self.0.is_ended()
    }

    /// # Errors
    /// Returns why the session permits no further input.
    pub fn check(&self) -> Result<(), BackendError> {
        self.0.check()
    }
}

/// One active time of a session. It ends at the stop shortcut, at a pause or an interruption, and with the
/// session. Work that runs beside the backend asks it, and it permits nothing.
#[derive(Clone, Debug)]
pub struct ActiveTime {
    stop: Option<StopPermit>,
    end: InputEnd,
}

/// Why the active time of a session ended. Each `ActiveTime` of the same time shares it.
type InputEnd = Arc<OnceLock<BackendError>>;

impl ActiveTime {
    #[must_use]
    pub fn is_ended(&self) -> bool {
        self.end.get().is_some() || self.stop.as_ref().is_some_and(StopPermit::is_stopped)
    }

    /// # Errors
    /// Returns why it ended.
    pub fn check(&self) -> Result<(), BackendError> {
        match self.end.get() {
            Some(reason) => Err(reason.clone()),
            None if self.is_ended() => Err(BackendError::stopped()),
            None => Ok(()),
        }
    }
}

#[cfg(test)]
impl CapturePermit {
    /// For the test of a function that captures, without a session.
    pub fn for_test() -> Self {
        Self(())
    }
}

#[cfg(test)]
impl SoundPermit {
    /// For the test of a function that reads the sound, without a session.
    pub fn for_test() -> Self {
        Self(())
    }
}

#[cfg(test)]
impl InputPermit {
    /// For the test of a function that sends input, without a session.
    pub fn for_test() -> Self {
        Self(ActiveTime {
            stop: None,
            end: Arc::default(),
        })
    }

    /// As `for_test`, for a desktop that the stop shortcut protects.
    pub fn until_stop(permit: StopPermit) -> Self {
        Self(ActiveTime {
            stop: Some(permit),
            end: Arc::default(),
        })
    }
}

/// What may leave a session now.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum MediaMode {
    /// Nothing, because the session is paused, or because an interruption takes the only video of
    /// Private Entry away.
    Stopped,
    /// An interruption takes the picture or the input away, and not the sound.
    SoundOnly,
    /// Only the primary video, whose viewer is the person in Private Entry.
    PrivateVideo,
    Full,
}

/// What a backend must do after a change of the interruption.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum InterruptionChange {
    /// Release each held input.
    Begin,
    /// Another cause replaced the first one. Nothing else changes.
    NewMessage,
    /// Start the capture again, with a keyframe for the recording.
    End,
}

/// What the viewers of one tier need now.
#[cfg(any(target_os = "linux", target_os = "windows", test))]
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct TierNeed {
    /// A frame, and whether it must be a keyframe. The backend sends it, or calls
    /// `FlowController::encode_failed`.
    pub frame: Option<bool>,
    /// The sharp picture of a still desktop.
    pub still_patch: bool,
}

/// A picture of a recording.
#[derive(Debug, Default)]
pub struct RecordedPicture {
    pub captured_unix_us: i64,
    /// `None` without an encoder.
    pub video: Option<MediaVideoFrame>,
    /// Empty for a frame that needs no still picture.
    pub still_jpeg: Vec<u8>,
}

#[derive(Debug)]
enum Phase {
    Active {
        /// Why the system gives no picture or takes no input now. It holds the message for the user.
        /// The session continues without a handback.
        interruption: Option<String>,
        private_entry: bool,
    },
    /// The session waits for an explicit handback, which starts a new generation.
    Paused {
        reason: ComputerBlockedReason,
        message: String,
        /// The Worker knows that a handback is possible.
        desktop_returned: bool,
    },
}

/// The state of one generation of a session.
#[derive(Debug)]
pub struct SessionCore {
    tab_id: String,
    generation: u64,
    phase: Phase,
    /// `None` for a virtual desktop, which has no local user.
    stop: Option<StopPermit>,
    /// Ends the present `ActiveTime`, and each `InputPermit` with it.
    input_end: InputEnd,
    /// Somebody looks at the primary video.
    viewer_has_size: bool,
    /// The flow control of the primary video.
    pub flow: FlowController,
    /// `None` without a viewer of the low tier.
    low_flow: Option<FlowController>,
    /// The number of the last packet of the previous low tier.
    last_low_seq: u64,
    pub shots: ShotRing,
}

/// The report that a session waits for a handback.
#[must_use]
pub fn loss_event(
    tab_id: &str,
    session_generation: u64,
    reason: ComputerBlockedReason,
    message: &str,
) -> SessionAuthorityEvent {
    SessionAuthorityEvent {
        tab_id: tab_id.into(),
        session_generation,
        authority_available: false,
        reason: reason as i32,
        message: message.into(),
    }
}

/// Reports whether the viewer of this configuration has an area for the picture.
#[must_use]
pub fn viewer_has_size(config: &MediaStreamConfig) -> bool {
    config.max_width > 0 && config.max_height > 0
}

/// An action can outlive its session only in a job. Its input then ends also.
impl Drop for SessionCore {
    fn drop(&mut self) {
        let _ = self
            .input_end
            .set(BackendError::not_found("the computer session ended"));
    }
}

impl SessionCore {
    /// `stop` is the permit that the backend took at the begin of the start. Pass `None` only for a
    /// virtual desktop, which has no local user.
    #[must_use]
    pub fn new(tab_id: &str, generation: u64, stop: Option<StopPermit>) -> Self {
        Self {
            tab_id: tab_id.into(),
            generation,
            stop,
            input_end: Arc::default(),
            phase: Phase::Active {
                interruption: None,
                private_entry: false,
            },
            viewer_has_size: false,
            flow: FlowController::new(),
            low_flow: None,
            last_low_seq: 0,
            shots: ShotRing::default(),
        }
    }

    #[must_use]
    pub const fn generation(&self) -> u64 {
        self.generation
    }

    /// Lets a press since `arrival` stop the session also. The backend took its own permit when it
    /// served the start, and the request of the start can wait behind another one before that.
    pub fn stop_since(&mut self, arrival: StopPermit) {
        if let Some(stop) = &mut self.stop {
            *stop = arrival;
        }
    }

    /// Reports whether the stop shortcut ended this session, and nobody paused it yet.
    #[must_use]
    pub fn is_stopped(&self) -> bool {
        self.is_active() && self.stop.as_ref().is_some_and(StopPermit::is_stopped)
    }

    /// Reports whether the session has the control, also during an interruption.
    #[must_use]
    pub const fn is_active(&self) -> bool {
        matches!(self.phase, Phase::Active { .. })
    }

    #[cfg(any(target_os = "macos", target_os = "windows", test))]
    #[must_use]
    pub const fn is_interrupted(&self) -> bool {
        matches!(
            self.phase,
            Phase::Active {
                interruption: Some(_),
                ..
            }
        )
    }

    #[must_use]
    pub const fn is_private(&self) -> bool {
        matches!(
            self.phase,
            Phase::Active {
                private_entry: true,
                ..
            }
        )
    }

    #[must_use]
    pub const fn viewer_has_size(&self) -> bool {
        self.viewer_has_size
    }

    const fn media_mode(&self) -> MediaMode {
        match &self.phase {
            Phase::Active {
                interruption,
                private_entry,
            } => match (interruption.is_some(), *private_entry) {
                (false, false) => MediaMode::Full,
                (false, true) => MediaMode::PrivateVideo,
                (true, false) => MediaMode::SoundOnly,
                (true, true) => MediaMode::Stopped,
            },
            Phase::Paused { .. } => MediaMode::Stopped,
        }
    }

    /// Checks that a session of `generation` can take the place of `present`, the session of the
    /// same tab.
    ///
    /// # Errors
    /// Returns `ComputerGenerationStale` when the new generation is not a later one.
    pub fn check_start(present: Option<&Self>, generation: u64) -> Result<(), BackendError> {
        let present = present.map_or(0, Self::generation);
        if generation > present {
            Ok(())
        } else {
            Err(BackendError::stale_generation(generation, present))
        }
    }

    /// Checks that the desktop of this session can be used again: the session is active, or its
    /// desktop returned.
    ///
    /// # Errors
    /// Returns the reason of the pause.
    pub fn check_desktop_returned(&self) -> Result<(), BackendError> {
        match &self.phase {
            Phase::Paused {
                reason,
                message,
                desktop_returned: false,
            } => Err(BackendError::protected_state(*reason, message.as_str())),
            Phase::Active { .. } | Phase::Paused { .. } => Ok(()),
        }
    }

    /// For the end of a session and the release of its inputs, which a pause permits.
    ///
    /// # Errors
    /// Returns `ComputerGenerationStale` when a request is for an older or a later session.
    pub fn check_generation(&self, generation: u64) -> Result<(), BackendError> {
        if generation == self.generation {
            Ok(())
        } else {
            Err(BackendError::stale_generation(generation, self.generation))
        }
    }

    /// For a request that changes the session, and that needs no picture and no input.
    ///
    /// # Errors
    /// Returns `ComputerGenerationStale`, or the reason of the pause.
    pub fn check(&self, generation: u64) -> Result<(), BackendError> {
        self.check_generation(generation)?;
        match &self.phase {
            Phase::Active { .. } => Ok(()),
            Phase::Paused {
                reason, message, ..
            } => Err(BackendError::protected_state(*reason, message.as_str())),
        }
    }

    /// For the start of a recording, which an interruption permits.
    ///
    /// # Errors
    /// As `check`, and `ComputerHostPaused` during Private Entry.
    pub fn check_recording(&self, generation: u64) -> Result<(), BackendError> {
        self.check(generation)?;
        self.check_not_private("a recording")
    }

    /// For one action.
    ///
    /// # Errors
    /// As `check`, and `ComputerInterrupted` during an interruption.
    pub fn authorize_input(&self, generation: u64) -> Result<InputPermit, BackendError> {
        self.check(generation)?;
        self.check_not_interrupted()?;
        Ok(InputPermit(self.active_time()))
    }

    /// The present active time. After a pause or an interruption, another one begins.
    #[must_use]
    pub fn active_time(&self) -> ActiveTime {
        ActiveTime {
            stop: self.stop.clone(),
            end: Arc::clone(&self.input_end),
        }
    }

    /// For one read, whose reply shows the desktop.
    ///
    /// # Errors
    /// As `authorize_input`, and `ComputerHostPaused` during Private Entry.
    pub fn authorize_read(&self, generation: u64) -> Result<CapturePermit, BackendError> {
        self.check(generation)?;
        self.check_not_interrupted()?;
        self.check_not_private("an inspection")?;
        Ok(CapturePermit(()))
    }

    /// For the pictures of one poll. `emit` decides which of them leave.
    pub fn authorize_media(&self) -> Option<CapturePermit> {
        matches!(self.media_mode(), MediaMode::PrivateVideo | MediaMode::Full)
            .then_some(CapturePermit(()))
    }

    /// For the sound of one poll.
    pub fn authorize_sound(&self) -> Option<SoundPermit> {
        matches!(self.media_mode(), MediaMode::SoundOnly | MediaMode::Full)
            .then_some(SoundPermit(()))
    }

    fn check_not_interrupted(&self) -> Result<(), BackendError> {
        match &self.phase {
            Phase::Active {
                interruption: Some(message),
                ..
            } => Err(BackendError::interrupted(message.as_str())),
            Phase::Active { .. } | Phase::Paused { .. } => Ok(()),
        }
    }

    fn check_not_private(&self, what: &str) -> Result<(), BackendError> {
        if self.is_private() {
            return Err(BackendError::host_paused(format!(
                "{what} is not available during Private Entry"
            )));
        }
        Ok(())
    }

    /// Reports whether `pause` has an effect. It has none while the session already waits for its
    /// desktop.
    #[must_use]
    pub const fn can_pause(&self) -> bool {
        !matches!(
            self.phase,
            Phase::Paused {
                desktop_returned: false,
                ..
            }
        )
    }

    /// Pauses the session, and reports the loss to the Worker. Returns false without an effect.
    ///
    /// The backend first releases its held inputs, and ends its streams and its encoders. Nothing of
    /// them may follow the event.
    pub fn pause(
        &mut self,
        events: &mut Vec<BackendEvent>,
        reason: ComputerBlockedReason,
        message: &str,
    ) -> bool {
        if !self.can_pause() {
            return false;
        }
        self.end_media(events);
        let _ = self
            .input_end
            .set(BackendError::protected_state(reason, message));
        self.phase = Phase::Paused {
            reason,
            message: message.into(),
            desktop_returned: false,
        };
        let loss = loss_event(&self.tab_id, self.generation, reason, message);
        events.push(BackendEvent::SessionAuthority(loss));
        true
    }

    /// Reports once that a handback is possible, because the desktop of a paused session returned.
    ///
    /// The backend first releases each input that is still down, because an input that the system
    /// kept down can go up only now.
    pub fn desktop_returned(&mut self, events: &mut Vec<BackendEvent>) {
        let Phase::Paused {
            desktop_returned: desktop_returned @ false,
            ..
        } = &mut self.phase
        else {
            return;
        };
        *desktop_returned = true;
        events.push(BackendEvent::SessionAuthority(SessionAuthorityEvent {
            tab_id: self.tab_id.clone(),
            session_generation: self.generation,
            authority_available: true,
            reason: ComputerBlockedReason::Unspecified as i32,
            message: "authorized desktop session available for explicit handback".into(),
        }));
    }

    /// Follows the present cause of an interruption, and reports each change once. `cause` holds the
    /// message for the user, or `None` while nothing interrupts the desktop.
    ///
    /// The cause has no effect on a paused session. One that lasts longer interrupts the next
    /// generation.
    pub fn interrupt(
        &mut self,
        events: &mut Vec<BackendEvent>,
        cause: Option<&str>,
    ) -> Option<InterruptionChange> {
        let Phase::Active { interruption, .. } = &mut self.phase else {
            return None;
        };
        if interruption.as_deref() == cause {
            return None;
        }
        let change = match (&interruption, cause) {
            (None, _) => InterruptionChange::Begin,
            (Some(_), Some(_)) => InterruptionChange::NewMessage,
            (Some(_), None) => InterruptionChange::End,
        };
        *interruption = cause.map(Into::into);
        if let Some(cause) = cause {
            let _ = self.input_end.set(BackendError::interrupted(cause));
        } else {
            self.input_end = Arc::default();
        }
        if change == InterruptionChange::End {
            self.flow.request_keyframe();
            if let Some(flow) = &mut self.low_flow {
                flow.request_keyframe();
            }
        }
        events.push(BackendEvent::Interruption(SessionInterruptionEvent {
            tab_id: self.tab_id.clone(),
            session_generation: self.generation,
            message: cause.unwrap_or_default().into(),
        }));
        Some(change)
    }

    /// Begins or ends Private Entry. Returns true at its begin, and the backend then ends its low
    /// tier, its recording and its sound.
    pub fn set_private_entry(&mut self, events: &mut Vec<BackendEvent>, is_on: bool) -> bool {
        let Phase::Active { private_entry, .. } = &mut self.phase else {
            return false;
        };
        let begins = is_on && !*private_entry;
        *private_entry = is_on;
        if begins {
            self.end_media(events);
        }
        begins
    }

    /// Forgets what somebody saw until now: the media that wait in `events`, the screenshots and
    /// the refs, the low tier, and the state of the primary video.
    fn end_media(&mut self, events: &mut Vec<BackendEvent>) {
        self.discard_media(events);
        self.shots.clear();
        self.end_low_tier();
        self.flow.reset();
    }

    /// Removes the pictures, the sound and the recording of this session from `events`, such as at
    /// the end of the session. The reports to the Worker stay.
    pub fn discard_media(&self, events: &mut Vec<BackendEvent>) {
        events.retain(|event| {
            event
                .session_payload()
                .is_none_or(|(tab_id, _)| tab_id != self.tab_id)
        });
    }

    /// Applies the configuration of the viewers of the primary video.
    pub fn configure(&mut self, config: &MediaStreamConfig) {
        self.viewer_has_size = viewer_has_size(config);
        self.flow.apply_config(config);
    }

    /// Applies the configuration of the viewers of the low tier, and ends the tier without one that
    /// has a size. Returns whether the session has a low tier now.
    pub fn configure_low_tier(&mut self, config: Option<&MediaStreamConfig>) -> bool {
        let Some(config) = config.filter(|config| viewer_has_size(config)) else {
            self.end_low_tier();
            return false;
        };
        self.low_flow
            .get_or_insert_with(|| FlowController::after_sequence(self.last_low_seq))
            .apply_config(config);
        true
    }

    /// Ends the low tier. A later one continues its sequence, because the viewers and the Worker
    /// drop a packet with an old number.
    pub fn end_low_tier(&mut self) {
        if let Some(flow) = self.low_flow.take() {
            self.last_low_seq = flow.last_packet_seq();
        }
    }

    /// Makes the next still patch of each tier wait until the pointer rests.
    pub fn note_pointer(&mut self, now: Instant) {
        self.flow.note_pointer(now);
        if let Some(flow) = &mut self.low_flow {
            flow.note_pointer(now);
        }
    }

    /// The flow control of one tier, or `None` without that tier.
    pub const fn flow_of(&mut self, low_tier: bool) -> Option<&mut FlowController> {
        if low_tier {
            self.low_flow.as_mut()
        } else {
            Some(&mut self.flow)
        }
    }

    /// As `flow_of`, but `None` also for a tier whose video nobody can see now. Encode only for a
    /// tier that this function returns.
    pub fn visible_flow(&mut self, low_tier: bool) -> Option<&mut FlowController> {
        match (self.media_mode(), low_tier) {
            (MediaMode::Stopped | MediaMode::SoundOnly, _) | (MediaMode::PrivateVideo, true) => {
                None
            }
            (MediaMode::PrivateVideo | MediaMode::Full, false) => {
                self.viewer_has_size.then_some(&mut self.flow)
            }
            (MediaMode::Full, true) => self.low_flow.as_mut(),
        }
    }

    /// Reports whether the viewers of a tier need the sharp picture of a still desktop now.
    pub fn still_patch_is_due(&mut self, low_tier: bool, now: Instant) -> bool {
        self.media_mode() == MediaMode::Full
            && self
                .visible_flow(low_tier)
                .is_some_and(|flow| flow.should_emit_still_patch(now))
    }

    /// Decides what the viewers of a tier need from the next picture. `is_changed` states that they
    /// did not get the present desktop yet.
    #[cfg(any(target_os = "linux", target_os = "windows", test))]
    pub fn tier_need(&mut self, low_tier: bool, is_changed: bool, now: Instant) -> TierNeed {
        let Some(flow) = self.visible_flow(low_tier) else {
            return TierNeed::default();
        };
        if is_changed || flow.should_resubmit_settled_frame() {
            return TierNeed {
                frame: flow.paced_encode(now),
                still_patch: false,
            };
        }
        TierNeed {
            frame: None,
            still_patch: self.still_patch_is_due(low_tier, now),
        }
    }

    /// Applies the feedback of a viewer. It reads nothing from the desktop, because a viewer sends
    /// one for each picture, and each poll checks the desktop.
    ///
    /// # Errors
    /// As `check`.
    pub fn apply_feedback(&mut self, request: &MediaFeedbackPush) -> Result<(), BackendError> {
        self.check(request.session_generation)?;
        if let Some((flow, feedback)) = self
            .flow_of(request.low_tier)
            .zip(request.feedback.as_ref())
        {
            flow.apply_feedback(feedback);
        }
        Ok(())
    }

    /// Sends a live packet of this session, or drops it. Every live packet leaves here, so the
    /// complete `match` decides for each new kind of packet.
    pub fn emit(
        &self,
        events: &mut Vec<BackendEvent>,
        low_tier: bool,
        mut packet: media_packet::Packet,
    ) {
        use media_packet::Packet;

        let may_leave = match (self.media_mode(), &packet) {
            (
                MediaMode::Full,
                Packet::Video(_) | Packet::StillPatch(_) | Packet::Cursor(_) | Packet::Audio(_),
            )
            | (MediaMode::SoundOnly, Packet::Audio(_)) => true,
            (MediaMode::PrivateVideo, Packet::Video(_)) => !low_tier,
            (
                MediaMode::PrivateVideo,
                Packet::StillPatch(_) | Packet::Cursor(_) | Packet::Audio(_),
            )
            | (
                MediaMode::SoundOnly,
                Packet::Video(_) | Packet::StillPatch(_) | Packet::Cursor(_),
            )
            | (MediaMode::Stopped, _) => false,
        };
        if !may_leave {
            return;
        }
        let generation = match &mut packet {
            Packet::Video(video) => &mut video.session_generation,
            Packet::StillPatch(patch) => &mut patch.session_generation,
            Packet::Cursor(cursor) => &mut cursor.session_generation,
            Packet::Audio(audio) => &mut audio.session_generation,
        };
        *generation = self.generation;
        events.push(BackendEvent::MediaPacket(MediaPacketEvent {
            tab_id: self.tab_id.clone(),
            session_generation: self.generation,
            packet: Some(MediaPacket {
                packet: Some(packet),
            }),
            low_tier,
        }));
    }

    /// Gives an encoded picture of `display` its number in the live video of a tier, and sends it.
    /// Without somebody who can see the tier, it drops the picture.
    pub fn emit_video(
        &mut self,
        events: &mut Vec<BackendEvent>,
        low_tier: bool,
        display: &ComputerDisplay,
        frame: MediaVideoFrame,
    ) {
        if let Some(flow) = self.visible_flow(low_tier) {
            let frame = describe(display, frame, flow.commit_encoded_frame());
            self.emit(events, low_tier, media_packet::Packet::Video(frame));
        }
    }

    /// Sends the still patch that covers the complete settled picture of a tier.
    ///
    /// `encode` gives the picture with its width and its height: as PNG, or as JPEG with the given
    /// quality. It gives `None` without a picture. A PNG has no loss, but a photo on a large display
    /// reaches `MAX_STILL_PATCH_BYTES` with it. Only then, a JPEG follows.
    ///
    /// A missing picture, and a JPEG that is too large, send nothing and mark the settled picture as
    /// handled, so that the next poll does not encode it again. `now` is the time at which the still
    /// patch was due.
    pub fn emit_still_patch(
        &mut self,
        events: &mut Vec<BackendEvent>,
        low_tier: bool,
        now: Instant,
        mut encode: impl FnMut(Option<u8>) -> Option<(Vec<u8>, i32, i32)>,
    ) {
        let Some(flow) = self.flow_of(low_tier) else {
            return;
        };
        let fits = |still: &(Vec<u8>, i32, i32)| still.0.len() < MAX_STILL_PATCH_BYTES;
        let still = match encode(None) {
            Some(png) if !fits(&png) => encode(Some(STILL_JPEG_QUALITY))
                .filter(fits)
                .map(|jpeg| (StillImageFormat::Jpeg, jpeg)),
            png => png.map(|png| (StillImageFormat::Png, png)),
        };
        let Some((format, (image, width, height))) = still else {
            flow.skip_still_patch(now);
            return;
        };
        let patch = MediaStillPatch {
            base_video_seq: flow.last_encoded_seq(),
            seq: flow.commit_still_patch(now),
            format: format as i32,
            width,
            height,
            frame_width: width,
            frame_height: height,
            image,
            ..Default::default()
        };
        self.emit(events, low_tier, media_packet::Packet::StillPatch(patch));
    }

    /// Sends a picture of a recording, or drops it. Every picture of a recording leaves here.
    pub fn emit_recording(
        &self,
        events: &mut Vec<BackendEvent>,
        recording_id: &str,
        picture: RecordedPicture,
    ) {
        if self.media_mode() != MediaMode::Full {
            return;
        }
        let still_media_type = if picture.still_jpeg.is_empty() {
            ""
        } else {
            "image/jpeg"
        };
        events.push(BackendEvent::RecordingChunk(RecordingMediaChunkEvent {
            tab_id: self.tab_id.clone(),
            recording_id: recording_id.into(),
            session_generation: self.generation,
            packet: picture.video.map(|video| MediaPacket {
                packet: Some(media_packet::Packet::Video(MediaVideoFrame {
                    session_generation: self.generation,
                    ..video
                })),
            }),
            still_image: picture.still_jpeg,
            still_media_type: still_media_type.into(),
            captured_unix_us: picture.captured_unix_us,
        }));
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use super::*;
    use crate::proto::leapmux::v1::{
        ComputerDisplay, MediaAudioPacket, MediaCursorUpdate, MediaFeedback, RpcErrorReason,
    };
    use crate::shots::{Element, RefSource};
    use crate::stop::StopSignal;
    use media_packet::Packet;

    const GENERATION: u64 = 7;
    const STOP: ComputerBlockedReason = ComputerBlockedReason::LocalKillSwitch;
    const LOST: ComputerBlockedReason = ComputerBlockedReason::SessionAuthorityLost;
    const SLEEP: Option<&str> = Some("The display sleeps");
    const LOCK: Option<&str> = Some("The screen is locked");

    fn size(max_width: i32, max_height: i32) -> MediaStreamConfig {
        MediaStreamConfig {
            max_width,
            max_height,
            enable_still_patches: true,
            ..Default::default()
        }
    }

    /// A session with both tiers, a screenshot and a ref.
    fn watched() -> SessionCore {
        let mut core = SessionCore::new("tab", GENERATION, None);
        core.configure(&size(1920, 1080));
        assert!(core.configure_low_tier(Some(&size(640, 360))));
        core.shots
            .record_shot(&ComputerDisplay::default(), GENERATION, 64, 48);
        core.shots
            .register(RefSource::Snapshot, vec![Element::default()]);
        core
    }

    /// Something that can happen to a session.
    #[derive(Clone, Copy, Debug)]
    enum Change {
        Pause,
        DesktopReturned,
        Interrupt(Option<&'static str>),
        PrivateEntry(bool),
    }

    impl Change {
        const ALL: [Self; 7] = [
            Self::Pause,
            Self::DesktopReturned,
            Self::Interrupt(SLEEP),
            Self::Interrupt(LOCK),
            Self::Interrupt(None),
            Self::PrivateEntry(true),
            Self::PrivateEntry(false),
        ];

        fn apply(self, core: &mut SessionCore, events: &mut Vec<BackendEvent>) {
            match self {
                Self::Pause => {
                    let can_pause = core.can_pause();
                    assert_eq!(core.pause(events, LOST, "lost"), can_pause);
                }
                Self::DesktopReturned => core.desktop_returned(events),
                Self::Interrupt(cause) => {
                    core.interrupt(events, cause);
                }
                Self::PrivateEntry(is_on) => {
                    core.set_private_entry(events, is_on);
                }
            }
        }
    }

    /// The state of a session, as its callers can see it.
    fn state(core: &SessionCore) -> &'static str {
        match (core.is_active(), core.is_interrupted(), core.is_private()) {
            (true, false, false) => "active",
            (true, true, false) => "interrupted",
            (true, false, true) => "private",
            (true, true, true) => "private and interrupted",
            (false, false, false) if core.can_pause() => "returned",
            (false, false, false) => "paused",
            (false, ..) => panic!("a pause ends both"),
        }
    }

    /// Each event as the text that the Worker gets.
    fn texts(events: &[BackendEvent]) -> Vec<&str> {
        let is_of_session = |tab_id: &str, generation| (tab_id, generation) == ("tab", GENERATION);
        events
            .iter()
            .map(|event| match event {
                BackendEvent::SessionAuthority(event) => {
                    assert!(is_of_session(&event.tab_id, event.session_generation));
                    if event.authority_available {
                        assert_eq!(event.reason(), ComputerBlockedReason::Unspecified);
                        "available"
                    } else {
                        assert_eq!(event.reason(), LOST);
                        &event.message
                    }
                }
                BackendEvent::Interruption(event) => {
                    assert!(is_of_session(&event.tab_id, event.session_generation));
                    &event.message
                }
                other => panic!("{other:?}"),
            })
            .collect()
    }

    /// The next state and the report of each change, in the order of `Change::ALL`.
    type NextStates<'a> = [(&'a str, &'a [&'a str]); 7];

    #[test]
    fn each_change_leads_each_state_to_its_next_one_and_is_reported_once() {
        let [sleeps, locked] = [SLEEP, LOCK].map(Option::unwrap);
        // Each state, and how to reach it.
        let table: [(&str, &[Change], NextStates); 6] = [
            (
                "active",
                &[],
                [
                    ("paused", &["lost"]),
                    ("active", &[]),
                    ("interrupted", &[sleeps]),
                    ("interrupted", &[locked]),
                    ("active", &[]),
                    ("private", &[]),
                    ("active", &[]),
                ],
            ),
            (
                "interrupted",
                &[Change::Interrupt(SLEEP)],
                [
                    ("paused", &["lost"]),
                    ("interrupted", &[]),
                    ("interrupted", &[]),
                    ("interrupted", &[locked]),
                    ("active", &[""]),
                    ("private and interrupted", &[]),
                    ("interrupted", &[]),
                ],
            ),
            (
                "private",
                &[Change::PrivateEntry(true)],
                [
                    ("paused", &["lost"]),
                    ("private", &[]),
                    ("private and interrupted", &[sleeps]),
                    ("private and interrupted", &[locked]),
                    ("private", &[]),
                    ("private", &[]),
                    ("active", &[]),
                ],
            ),
            (
                "private and interrupted",
                &[Change::PrivateEntry(true), Change::Interrupt(SLEEP)],
                [
                    ("paused", &["lost"]),
                    ("private and interrupted", &[]),
                    ("private and interrupted", &[]),
                    ("private and interrupted", &[locked]),
                    ("private", &[""]),
                    ("private and interrupted", &[]),
                    ("interrupted", &[]),
                ],
            ),
            (
                "paused",
                &[Change::Pause],
                [
                    ("paused", &[]),
                    ("returned", &["available"]),
                    ("paused", &[]),
                    ("paused", &[]),
                    ("paused", &[]),
                    ("paused", &[]),
                    ("paused", &[]),
                ],
            ),
            (
                "returned",
                &[Change::Pause, Change::DesktopReturned],
                [
                    ("paused", &["lost"]),
                    ("returned", &[]),
                    ("returned", &[]),
                    ("returned", &[]),
                    ("returned", &[]),
                    ("returned", &[]),
                    ("returned", &[]),
                ],
            ),
        ];
        for (from, path, next) in table {
            for (change, (to, report)) in Change::ALL.into_iter().zip(next) {
                let mut core = SessionCore::new("tab", GENERATION, None);
                for step in path {
                    step.apply(&mut core, &mut Vec::new());
                }
                assert_eq!(state(&core), from);
                let mut events = Vec::new();
                change.apply(&mut core, &mut events);
                assert_eq!(state(&core), to, "{from}, {change:?}");
                assert_eq!(texts(&events), report, "{from}, {change:?}");
                // The same change again changes and reports nothing.
                events.clear();
                change.apply(&mut core, &mut events);
                assert_eq!(state(&core), to, "{from}, {change:?} twice");
                assert!(events.is_empty(), "{from}, {change:?} twice: {events:?}");
            }
        }
    }

    #[test]
    fn a_backend_learns_what_an_interruption_requires() {
        use InterruptionChange::{Begin, End, NewMessage};

        let mut core = SessionCore::new("tab", GENERATION, None);
        let mut interrupt = |cause| core.interrupt(&mut Vec::new(), cause);
        for (cause, change) in [
            (None, None),
            (SLEEP, Some(Begin)),
            (SLEEP, None),
            (LOCK, Some(NewMessage)),
            (None, Some(End)),
            (None, None),
            (LOCK, Some(Begin)),
        ] {
            assert_eq!(interrupt(cause), change, "{cause:?}");
        }
        core.pause(&mut Vec::new(), STOP, "stop");
        for cause in [None, SLEEP] {
            assert_eq!(core.interrupt(&mut Vec::new(), cause), None, "{cause:?}");
        }
    }

    #[test]
    fn only_the_begin_of_private_entry_ends_the_other_media() {
        let mut core = SessionCore::new("tab", GENERATION, None);
        let mut set = |is_on| core.set_private_entry(&mut Vec::new(), is_on);
        assert_eq!(
            [false, true, true, false, true].map(&mut set),
            [false, true, false, false, true]
        );
        core.pause(&mut Vec::new(), STOP, "stop");
        assert!(!core.set_private_entry(&mut Vec::new(), true));
    }

    #[test]
    fn each_state_permits_only_its_own_requests() {
        use RpcErrorReason::{
            ComputerAwaitingHandback as Awaiting, ComputerGenerationStale as Stale,
            ComputerHostPaused as Private, ComputerInterrupted as Interrupted,
        };
        let pause = Change::Pause;
        let sleep = Change::Interrupt(SLEEP);
        let private = Change::PrivateEntry(true);
        // The reason why each of these is refused: a change of the session, a recording, an input
        // and a read. The last two values permit the pictures and the sound of a poll.
        for (path, expected, media) in [
            (&[][..], [None, None, None, None], (true, true)),
            (
                &[sleep],
                [None, None, Some(Interrupted), Some(Interrupted)],
                (false, true),
            ),
            (
                &[private],
                [None, Some(Private), None, Some(Private)],
                (true, false),
            ),
            (
                &[private, sleep],
                [None, Some(Private), Some(Interrupted), Some(Interrupted)],
                (false, false),
            ),
            (&[pause], [Some(Awaiting); 4], (false, false)),
            (&[sleep, pause], [Some(Awaiting); 4], (false, false)),
            (&[private, pause], [Some(Awaiting); 4], (false, false)),
            (
                &[pause, Change::DesktopReturned],
                [Some(Awaiting); 4],
                (false, false),
            ),
        ] {
            let mut core = SessionCore::new("tab", GENERATION, None);
            for step in path {
                step.apply(&mut core, &mut Vec::new());
            }
            let refusals = |generation| {
                [
                    core.check(generation).err(),
                    core.check_recording(generation).err(),
                    core.authorize_input(generation).err(),
                    core.authorize_read(generation).err(),
                ]
                .map(|error| error.map(|error| error.reason))
            };
            assert_eq!(refusals(GENERATION), expected, "{path:?}");
            let permitted = (
                core.authorize_media().is_some(),
                core.authorize_sound().is_some(),
            );
            assert_eq!(permitted, media, "{path:?}");
            // Zero is no wildcard.
            for other in [0, GENERATION - 1, GENERATION + 1] {
                assert_eq!(refusals(other), [Some(Stale); 4], "{path:?} {other}");
                assert!(core.check_generation(other).is_err());
            }
            // The end of a session and the release of its inputs are possible in each state.
            assert_eq!(core.check_generation(GENERATION), Ok(()));
        }
    }

    #[test]
    fn the_permit_of_an_action_ends_with_the_control_and_never_returns() {
        let signal = StopSignal::new();
        let core = || SessionCore::new("tab", GENERATION, Some(signal.permit()));
        let permit_of = |core: &SessionCore| core.authorize_input(GENERATION).unwrap();
        let reason_of = |permit: &InputPermit| {
            assert!(permit.is_ended());
            permit.check().unwrap_err()
        };

        let mut paused = core();
        let permit = permit_of(&paused);
        assert!(!permit.is_ended() && permit.check().is_ok());
        paused.set_private_entry(&mut Vec::new(), true);
        assert!(
            !permit.is_ended(),
            "the person in Private Entry has the input"
        );
        paused.pause(&mut Vec::new(), LOST, "lost");
        let refusal = paused.authorize_input(GENERATION).unwrap_err();
        assert_eq!(reason_of(&permit), refusal);
        paused.desktop_returned(&mut Vec::new());
        assert_eq!(reason_of(&permit), refusal);

        let mut interrupted = core();
        let permit = permit_of(&interrupted);
        interrupted.interrupt(&mut Vec::new(), SLEEP);
        let refusal = interrupted.authorize_input(GENERATION).unwrap_err();
        assert_eq!(reason_of(&permit), refusal);
        // The release of the held inputs came with the begin, so the action cannot continue.
        interrupted.interrupt(&mut Vec::new(), None);
        assert_eq!(reason_of(&permit), refusal);
        assert!(!permit_of(&interrupted).is_ended());

        let ended = core();
        let permit = permit_of(&ended);
        drop(ended);
        assert!(reason_of(&permit).message.contains("ended"));

        let stopped = core();
        let permit = permit_of(&stopped);
        signal.press();
        assert_eq!(reason_of(&permit), BackendError::stopped());
        // A virtual desktop has no local user.
        let virtual_desktop = SessionCore::new("tab", GENERATION, None);
        let permit = permit_of(&virtual_desktop);
        signal.press();
        assert!(!permit.is_ended());
    }

    #[test]
    fn a_refusal_states_its_reason() {
        let mut core = SessionCore::new("tab", GENERATION, None);
        let read = |core: &SessionCore| core.authorize_read(GENERATION).unwrap_err().message;
        core.set_private_entry(&mut Vec::new(), true);
        assert_eq!(
            read(&core),
            "an inspection is not available during Private Entry"
        );
        assert_eq!(
            core.check_recording(GENERATION).unwrap_err().message,
            "a recording is not available during Private Entry"
        );
        core.interrupt(&mut Vec::new(), SLEEP);
        assert_eq!(Some(read(&core).as_str()), SLEEP);
        core.pause(&mut Vec::new(), STOP, "stop");
        assert_eq!(read(&core), "stop");
        assert_eq!(
            core.check(GENERATION).unwrap_err().reason,
            RpcErrorReason::ComputerHostPaused
        );
        // The reason of a later pause replaces the first one only after the desktop returned.
        core.pause(&mut Vec::new(), LOST, "lost");
        assert_eq!(read(&core), "stop");
        core.desktop_returned(&mut Vec::new());
        assert_eq!(read(&core), "stop");
        core.pause(&mut Vec::new(), LOST, "lost");
        assert_eq!(read(&core), "lost");
    }

    #[test]
    fn only_a_later_generation_starts() {
        let present = SessionCore::new("tab", GENERATION, None);
        let check = |present, generation| {
            SessionCore::check_start(present, generation).map_err(|error| error.reason)
        };
        let stale = Err(RpcErrorReason::ComputerGenerationStale);
        assert_eq!(check(None, 0), stale);
        assert_eq!(check(None, 1), Ok(()));
        for generation in [0, GENERATION - 1, GENERATION] {
            assert_eq!(check(Some(&present), generation), stale);
        }
        assert_eq!(check(Some(&present), GENERATION + 1), Ok(()));
    }

    #[test]
    fn a_handback_waits_for_the_desktop() {
        let mut core = SessionCore::new("tab", GENERATION, None);
        assert_eq!(core.check_desktop_returned(), Ok(()));
        core.pause(&mut Vec::new(), LOST, "lost");
        let refused = core.check_desktop_returned().unwrap_err();
        assert_eq!(refused.reason, RpcErrorReason::ComputerAwaitingHandback);
        assert_eq!(refused.message, "lost");
        core.desktop_returned(&mut Vec::new());
        assert_eq!(core.check_desktop_returned(), Ok(()));
    }

    /// Each packet that a backend can have, with its name and its tier.
    fn packets() -> Vec<(&'static str, bool, Packet)> {
        let video = || Packet::Video(MediaVideoFrame::default());
        let still = || Packet::StillPatch(MediaStillPatch::default());
        vec![
            ("video", false, video()),
            ("low video", true, video()),
            ("still", false, still()),
            ("low still", true, still()),
            (
                "pointer",
                false,
                Packet::Cursor(MediaCursorUpdate::default()),
            ),
            ("sound", false, Packet::Audio(MediaAudioPacket::default())),
        ]
    }

    /// Sends each packet and a picture of a recording, and returns the names of those that leave.
    fn leaving(core: &SessionCore) -> Vec<&'static str> {
        let mut names = Vec::new();
        for (name, low_tier, packet) in packets() {
            let mut events = Vec::new();
            core.emit(&mut events, low_tier, packet);
            match events.as_slice() {
                [] => {}
                [BackendEvent::MediaPacket(event)] => {
                    assert_eq!((event.tab_id.as_str(), event.low_tier), ("tab", low_tier));
                    let inner = event.packet.as_ref().and_then(|packet| {
                        Some(match packet.packet.as_ref()? {
                            Packet::Video(video) => video.session_generation,
                            Packet::StillPatch(patch) => patch.session_generation,
                            Packet::Cursor(cursor) => cursor.session_generation,
                            Packet::Audio(audio) => audio.session_generation,
                        })
                    });
                    assert_eq!(event.session_generation, GENERATION);
                    assert_eq!(inner, Some(GENERATION), "{name}");
                    names.push(name);
                }
                other => panic!("{other:?}"),
            }
        }
        let mut events = Vec::new();
        core.emit_recording(&mut events, "rec", RecordedPicture::default());
        if !events.is_empty() {
            names.push("recording");
        }
        names
    }

    #[test]
    fn each_state_sends_only_its_own_packets() {
        let all = [
            "video",
            "low video",
            "still",
            "low still",
            "pointer",
            "sound",
            "recording",
        ];
        let sleep = Change::Interrupt(SLEEP);
        let private = Change::PrivateEntry(true);
        for (path, expected) in [
            (&[][..], &all[..]),
            (&[private], &["video"]),
            (&[private, Change::PrivateEntry(false)], &all),
            (&[sleep], &["sound"]),
            (&[sleep, Change::Interrupt(None)], &all),
            (&[private, sleep], &[]),
            (&[private, sleep, Change::Interrupt(None)], &["video"]),
            (&[Change::Pause], &[]),
            (&[private, Change::Pause], &[]),
            (&[Change::Pause, Change::DesktopReturned], &[]),
        ] {
            let mut core = SessionCore::new("tab", GENERATION, None);
            for step in path {
                step.apply(&mut core, &mut Vec::new());
            }
            assert_eq!(leaving(&core), expected, "{path:?}");
        }
    }

    #[test]
    fn a_picture_of_a_recording_holds_its_frame_and_its_still() {
        let core = SessionCore::new("tab", GENERATION, None);
        for (video, still_jpeg, media_type) in [
            (Some(MediaVideoFrame::default()), Vec::new(), ""),
            (Some(MediaVideoFrame::default()), vec![1], "image/jpeg"),
            (None, vec![1], "image/jpeg"),
        ] {
            let mut events = Vec::new();
            let picture = RecordedPicture {
                captured_unix_us: 5,
                video: video.clone(),
                still_jpeg: still_jpeg.clone(),
            };
            core.emit_recording(&mut events, "rec", picture);
            let [BackendEvent::RecordingChunk(chunk)] = events.as_slice() else {
                panic!("{events:?}");
            };
            assert_eq!(
                (chunk.tab_id.as_str(), chunk.recording_id.as_str()),
                ("tab", "rec")
            );
            assert_eq!(
                (chunk.session_generation, chunk.captured_unix_us),
                (GENERATION, 5)
            );
            assert_eq!(chunk.still_image, still_jpeg);
            assert_eq!(chunk.still_media_type, media_type);
            let recorded = chunk.packet.as_ref().map(|packet| match &packet.packet {
                Some(Packet::Video(video)) => video.session_generation,
                other => panic!("{other:?}"),
            });
            assert_eq!(recorded, video.map(|_| GENERATION));
        }
    }

    /// Lets each tier send a picture and remember a pointer.
    fn show_pictures(core: &mut SessionCore, now: Instant) {
        for low_tier in [false, true] {
            let flow = core.flow_of(low_tier).unwrap();
            assert!(flow.take_keyframe_request());
            flow.note_damage(now);
            flow.commit_encoded_frame();
            assert!(flow.register_cursor_shape(1, 1, &[1; 4]).1);
        }
    }

    #[test]
    fn a_pause_and_private_entry_forget_what_somebody_saw() {
        let now = Instant::now();
        let later = now + Duration::from_secs(1);
        for change in [Change::Pause, Change::PrivateEntry(true)] {
            let mut core = watched();
            show_pictures(&mut core, now);
            let mut events = Vec::new();
            for (_, low_tier, packet) in packets() {
                core.emit(&mut events, low_tier, packet);
            }
            core.emit_recording(&mut events, "rec", RecordedPicture::default());
            SessionCore::new("other", 1, None).emit_recording(
                &mut events,
                "rec",
                RecordedPicture::default(),
            );
            core.interrupt(&mut events, SLEEP);

            change.apply(&mut core, &mut events);
            let payload: Vec<_> = events
                .iter()
                .filter_map(BackendEvent::session_payload)
                .collect();
            assert_eq!(payload, [("other", 1)], "{change:?}");
            let has_interruption =
                |event: &BackendEvent| matches!(event, BackendEvent::Interruption(_));
            assert!(events.iter().any(has_interruption), "the reports stay");

            assert!(core.shots.is_empty(), "{change:?}");
            assert!(core.flow_of(true).is_none(), "{change:?}");
            let flow = core.flow_of(false).unwrap();
            assert!(!flow.should_emit_still_patch(later), "{change:?}");
            assert_eq!(flow.last_encoded_seq(), 0, "{change:?}");
            assert!(flow.register_cursor_shape(1, 1, &[1; 4]).1, "{change:?}");
            assert!(flow.take_keyframe_request(), "{change:?}");
            // A viewer drops a packet with an old number.
            assert_eq!(flow.commit_encoded_frame(), 2, "{change:?}");
        }
    }

    #[test]
    fn nothing_else_forgets_what_somebody_saw() {
        for change in [
            Change::DesktopReturned,
            Change::Interrupt(SLEEP),
            Change::Interrupt(None),
            Change::PrivateEntry(false),
        ] {
            let mut core = watched();
            show_pictures(&mut core, Instant::now());
            let mut events = Vec::new();
            core.emit(&mut events, false, packets().remove(0).2);
            change.apply(&mut core, &mut events);
            assert!(events[0].session_payload().is_some(), "{change:?}");
            assert!(!core.shots.is_empty());
            for low_tier in [false, true] {
                let flow = core.flow_of(low_tier).unwrap();
                assert_eq!(flow.last_encoded_seq(), 1, "{change:?}");
                assert!(!flow.register_cursor_shape(1, 1, &[1; 4]).1);
            }
        }
    }

    #[test]
    fn the_end_of_an_interruption_gives_each_tier_a_keyframe() {
        let mut core = watched();
        show_pictures(&mut core, Instant::now());
        for (cause, is_requested) in [(SLEEP, false), (LOCK, false), (None, true), (None, false)] {
            core.interrupt(&mut Vec::new(), cause);
            for low_tier in [false, true] {
                let flow = core.flow_of(low_tier).unwrap();
                assert_eq!(flow.take_keyframe_request(), is_requested, "{cause:?}");
            }
        }
    }

    #[test]
    fn a_tier_needs_a_frame_for_a_change_and_a_still_patch_after_it() {
        let start = Instant::now();
        let later = |seconds| start + Duration::from_secs(seconds);
        let frame = |keyframe| TierNeed {
            frame: Some(keyframe),
            still_patch: false,
        };
        let still = TierNeed {
            frame: None,
            still_patch: true,
        };
        for low_tier in [false, true] {
            let mut core = watched();
            // The first viewer needs a keyframe also without a change.
            assert_eq!(core.tier_need(low_tier, false, start), frame(true));
            core.flow_of(low_tier).unwrap().commit_encoded_frame();
            // The next change comes too early for the frame rate, and it waits.
            assert_eq!(
                core.tier_need(low_tier, true, start),
                TierNeed::default(),
                "{low_tier}"
            );
            assert_eq!(core.tier_need(low_tier, false, later(1)), frame(false));
            core.flow_of(low_tier).unwrap().commit_encoded_frame();
            // The viewer can take no more frames, and its picture stays as it is.
            assert_eq!(core.tier_need(low_tier, false, later(2)), still);

            core.set_private_entry(&mut Vec::new(), true);
            core.configure_low_tier(Some(&size(640, 360)));
            let private = core.tier_need(low_tier, true, later(3));
            assert_eq!(private.frame.is_some(), !low_tier);
            assert!(!core.tier_need(low_tier, false, later(5)).still_patch);
            core.interrupt(&mut Vec::new(), SLEEP);
            let interrupted = core.tier_need(low_tier, true, later(6));
            assert_eq!(interrupted, TierNeed::default());
        }
    }

    #[test]
    fn a_later_low_tier_continues_the_numbers_of_the_first_one() {
        let mut core = SessionCore::new("tab", GENERATION, None);
        assert!(!core.configure_low_tier(None));
        assert!(core.flow_of(true).is_none());
        let low = size(640, 360);
        assert!(core.configure_low_tier(Some(&low)));
        let next = |core: &mut SessionCore| core.flow_of(true).unwrap().commit_encoded_frame();
        assert_eq!(next(&mut core), 1);
        // The same viewer again keeps the tier.
        assert!(core.configure_low_tier(Some(&low)));
        assert_eq!(next(&mut core), 2);
        for without_viewer in [None, Some(size(0, 360)), Some(size(640, 0))] {
            let before = next(&mut core);
            assert!(!core.configure_low_tier(without_viewer.as_ref()));
            assert!(core.flow_of(true).is_none());
            // The end of a tier that is gone changes nothing.
            core.end_low_tier();
            assert!(core.configure_low_tier(Some(&low)));
            assert_eq!(next(&mut core), before + 1, "{without_viewer:?}");
        }
        core.set_private_entry(&mut Vec::new(), true);
        assert!(core.configure_low_tier(Some(&low)));
        assert_eq!(next(&mut core), 9);
    }

    #[test]
    fn a_viewer_without_an_area_sees_no_primary_video() {
        let mut core = SessionCore::new("tab", GENERATION, None);
        assert!(!core.viewer_has_size());
        for (width, height, has_size) in [(64, 48, true), (64, 0, false), (0, 48, false)] {
            core.configure(&size(width, height));
            assert_eq!(core.viewer_has_size(), has_size, "{width} x {height}");
        }
    }

    #[test]
    fn a_feedback_reaches_only_its_own_tier_of_an_active_session() {
        let request = |session_generation, low_tier, decode_queue_depth| MediaFeedbackPush {
            tab_id: "tab".into(),
            session_generation,
            low_tier,
            feedback: Some(MediaFeedback {
                decode_queue_depth,
                ..Default::default()
            }),
        };
        let mut core = watched();
        core.apply_feedback(&request(GENERATION, true, 9)).unwrap();
        let has_credit =
            |core: &mut SessionCore, low_tier| core.flow_of(low_tier).unwrap().has_credit();
        assert!(has_credit(&mut core, false) && !has_credit(&mut core, true));
        core.apply_feedback(&request(GENERATION, true, 0)).unwrap();
        core.apply_feedback(&request(GENERATION, false, 9)).unwrap();
        assert!(!has_credit(&mut core, false) && has_credit(&mut core, true));
        core.configure_low_tier(None);
        core.apply_feedback(&request(GENERATION, true, 9)).unwrap();

        core.apply_feedback(&request(GENERATION + 1, false, 0))
            .unwrap_err();
        core.pause(&mut Vec::new(), STOP, "stop");
        core.apply_feedback(&request(GENERATION, false, 0))
            .unwrap_err();
    }

    fn video_of(events: &[BackendEvent]) -> Vec<(bool, u64)> {
        events
            .iter()
            .map(|event| match event {
                BackendEvent::MediaPacket(event) => {
                    match event
                        .packet
                        .as_ref()
                        .and_then(|packet| packet.packet.as_ref())
                    {
                        Some(Packet::Video(video)) => (event.low_tier, video.seq),
                        other => panic!("{other:?}"),
                    }
                }
                other => panic!("{other:?}"),
            })
            .collect()
    }

    #[test]
    fn each_tier_numbers_its_own_video() {
        let display = ComputerDisplay::default();
        let mut core = watched();
        let mut events = Vec::new();
        for low_tier in [false, true, false] {
            core.emit_video(&mut events, low_tier, &display, MediaVideoFrame::default());
        }
        core.configure_low_tier(None);
        core.emit_video(&mut events, true, &display, MediaVideoFrame::default());
        assert_eq!(video_of(&events), [(false, 1), (true, 1), (false, 2)]);
    }

    #[test]
    fn a_still_patch_is_a_jpeg_only_when_its_png_is_too_large() {
        const LIMIT: usize = MAX_STILL_PATCH_BYTES;
        let (png, jpeg) = (StillImageFormat::Png, StillImageFormat::Jpeg);
        for (png_bytes, jpeg_bytes, sent, encoded) in [
            (Some(LIMIT - 1), 1, Some((png, LIMIT - 1)), 1),
            (Some(LIMIT), LIMIT - 1, Some((jpeg, LIMIT - 1)), 2),
            (Some(LIMIT), LIMIT, None, 2),
            // Without a picture, a JPEG cannot help.
            (None, 1, None, 1),
        ] {
            let mut core = watched();
            core.flow.commit_encoded_frame();
            let mut events = Vec::new();
            let mut calls = Vec::new();
            core.emit_still_patch(&mut events, false, Instant::now(), |quality| {
                calls.push(quality);
                let bytes = quality.map_or(png_bytes, |_| Some(jpeg_bytes))?;
                Some((vec![0; bytes], 64, 48))
            });
            assert_eq!(calls, [None, Some(STILL_JPEG_QUALITY)][..encoded]);
            let found = events.iter().find_map(|event| match event {
                BackendEvent::MediaPacket(event) => match event.packet.as_ref()?.packet.as_ref()? {
                    Packet::StillPatch(patch) => Some((patch.format(), patch.image.len())),
                    _ => None,
                },
                _ => None,
            });
            assert_eq!(found, sent, "{png_bytes:?}, {jpeg_bytes}");
        }
    }

    #[test]
    fn a_refused_still_patch_is_not_encoded_again() {
        // The encoder gives nothing, or both pictures are too large.
        for refused in [None, Some((vec![0; MAX_STILL_PATCH_BYTES], 64, 48))] {
            for low_tier in [false, true] {
                let start = Instant::now();
                let due = start + Duration::from_secs(1);
                let mut core = watched();
                let flow = core.flow_of(low_tier).unwrap();
                flow.note_damage(start);
                let video = flow.commit_encoded_frame();
                assert!(flow.should_emit_still_patch(due));
                let mut events = Vec::new();
                core.emit_still_patch(&mut events, low_tier, due, |_| refused.clone());
                assert!(events.is_empty());
                let flow = core.flow_of(low_tier).unwrap();
                assert!(!flow.should_emit_still_patch(due));
                assert_eq!(flow.last_packet_seq(), video, "a refusal takes no number");

                let next = flow.commit_encoded_frame();
                core.emit_still_patch(&mut events, low_tier, due, |_| Some((vec![1], 64, 48)));
                let [BackendEvent::MediaPacket(event)] = events.as_slice() else {
                    panic!("{events:?}");
                };
                assert_eq!(event.low_tier, low_tier);
                assert!(matches!(
                    event.packet.as_ref().and_then(|packet| packet.packet.as_ref()),
                    Some(Packet::StillPatch(patch))
                        if patch.base_video_seq == next && patch.seq == next + 1
                            && (patch.frame_width, patch.frame_height) == (64, 48)
                ));
            }
        }
    }

    #[test]
    fn a_pointer_input_delays_the_still_patch_of_each_tier() {
        let start = Instant::now();
        let at = |ms| start + Duration::from_millis(ms);
        let mut core = watched();
        show_pictures(&mut core, start);
        core.note_pointer(at(100));
        for low_tier in [false, true] {
            assert!(!core.still_patch_is_due(low_tier, at(599)), "{low_tier}");
            assert!(core.still_patch_is_due(low_tier, at(600)), "{low_tier}");
        }
    }

    #[test]
    fn the_end_of_a_session_removes_only_its_own_media() {
        let core = watched();
        let other = SessionCore::new("other", 1, None);
        let mut events = Vec::new();
        core.emit_recording(&mut events, "rec", RecordedPicture::default());
        other.emit_recording(&mut events, "rec", RecordedPicture::default());
        core.emit(&mut events, false, packets().remove(0).2);
        events.push(BackendEvent::SessionAuthority(SessionAuthorityEvent {
            tab_id: "tab".into(),
            ..Default::default()
        }));
        core.discard_media(&mut events);
        assert!(matches!(
            events.as_slice(),
            [BackendEvent::RecordingChunk(chunk), BackendEvent::SessionAuthority(_)]
                if chunk.tab_id == "other"
        ));
    }
}
