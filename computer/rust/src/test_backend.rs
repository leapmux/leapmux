//! The fake backend with replaced parts, for the tests of the threads and of the transport.

use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{mpsc, Arc, Mutex};
use std::time::{Duration, Instant};

use crate::backend::{
    BackendError, BackendEvent, Execution, Inspection, Job, PanicHotkey, PlatformBackend,
    StartedAction,
};
use crate::fake::FakeBackend;
use crate::held_inputs::SharedInput;
use crate::platform::action::{AppVerb, Operation};
use crate::proto::leapmux::computer_ipc::v1::{
    DecodeRecordingFramesRequest, DecodeRecordingFramesResponse, ExecuteActionRequest,
    ExecuteActionResponse, HitTestRequest, HitTestResponse, InspectRequest, InspectResponse,
    MediaFeedbackPush, MediaPacketEvent, ReleaseHeldInputsResponse, StartRecordingEncoderRequest,
    StartSessionRequest, StartSessionResponse, StopRecordingEncoderRequest, StopSessionRequest,
    TranscodeFrameRequest, TranscodeFrameResponse, UpdateOverlayRequest, UpdateStreamConfigRequest,
};
use crate::proto::leapmux::v1::{
    computer_action, inspect_computer_request::Query, inspect_computer_response::Result as Reply,
    media_packet, ComputerAvailability, ComputerBlockedReason, ComputerDisplay, ComputerScreenshot,
    MediaPacket, MediaStillPatch, MediaVideoFrame,
};
use crate::recognition::Recognition;
use crate::runner::Meanwhile;
use crate::session::SessionCore;
use crate::stop::StopSignal;

/// A native call that hangs until the test answers it.
#[derive(Clone)]
pub struct HangingCall {
    entered: mpsc::Sender<()>,
    answer: Arc<Mutex<mpsc::Receiver<()>>>,
}

/// The side of the test.
pub struct Application {
    entered: mpsc::Receiver<()>,
    answer: mpsc::Sender<()>,
}

impl HangingCall {
    pub fn new() -> (Self, Application) {
        let (entered, is_entered) = mpsc::channel();
        let (answer, answered) = mpsc::channel();
        let call = Self {
            entered,
            answer: Arc::new(Mutex::new(answered)),
        };
        let application = Application {
            entered: is_entered,
            answer,
        };
        (call, application)
    }

    /// Returns also when the test ended.
    pub fn wait(&self) {
        let _ = self.entered.send(());
        let _ = self.answer.lock().unwrap().recv();
    }
}

impl Application {
    /// Waits until the call began.
    pub fn expect_call(&self) {
        let entered = self.entered.recv_timeout(Duration::from_secs(10));
        entered.expect("the call begins");
    }

    pub fn answer(&self) {
        self.answer.send(()).unwrap();
    }
}

/// Replaces parts of `FakeBackend`.
#[derive(Clone, Default)]
pub struct Overrides {
    pub missing_screen_recording: bool,
    /// How long each poll takes.
    pub poll_time: Duration,
    /// Each poll after the first one.
    pub hanging_poll: Option<HangingCall>,
    /// Each inspection except `snapshot`, `find` and `ocr`.
    pub hanging_inspection: Option<HangingCall>,
    /// Each text recognition.
    pub hanging_recognition: Option<HangingCall>,
    /// Each start of an application.
    pub hanging_start: Option<HangingCall>,
    /// Each `snapshot` waits for its application, and polls meanwhile, until the test answers.
    pub long_search: Option<Arc<AtomicBool>>,
    /// Each inspection except `ocr` panics.
    pub panics: bool,
    /// The image size of each inspection reply. 0 forwards the request.
    pub inspect_bytes: usize,
    /// The desktop goes away during each start, also of a recording. The next poll finds it.
    pub loses_desktop_during_requests: bool,
    /// The image size of one still patch that the first poll emits.
    pub first_poll_patch_bytes: usize,
    /// Each poll emits one picture of the tab `tab-cadence`, while the Worker takes media.
    pub emits_pictures: bool,
    /// Answers the start of a recording with an error.
    pub refuses_recording: bool,
    /// The desktop changes after the start of a recording. The next poll takes the picture.
    pub changes_after_recording_start: bool,
    pub calls: Arc<Calls>,
}

/// What a backend did.
#[derive(Default)]
pub struct Calls {
    pub screen_recording_requests: AtomicUsize,
    pub polls: AtomicUsize,
    /// The acknowledgements of the viewers.
    pub feedbacks: AtomicUsize,
    /// The backend had to wait with new media.
    pub was_paused: AtomicBool,
    /// The stops of a session and of a recording.
    pub stops: AtomicUsize,
    pub shutdowns: AtomicUsize,
    /// A session or a held input stayed after the shutdown.
    pub left_a_session: AtomicBool,
    pub ended_transcodes: Mutex<Vec<String>>,
    /// The held inputs of each session that started.
    held: Mutex<Vec<SharedInput<String>>>,
}

impl Calls {
    /// Reports whether no session holds an input down.
    pub fn input_is_up(&self) -> bool {
        let held = self.held.lock().unwrap();
        held.iter().all(|held| held.lock().is_empty())
    }
}

pub struct TestBackend {
    pub inner: FakeBackend,
    overrides: Overrides,
    /// The session that the next poll finds without its desktop.
    lost_tab: Option<String>,
    picture_seq: u64,
}

impl TestBackend {
    pub fn new(stop: StopSignal, overrides: Overrides) -> Self {
        Self {
            inner: FakeBackend::new(stop),
            overrides,
            lost_tab: None,
            picture_seq: 0,
        }
    }

    fn lose_desktop_during_request(&mut self, tab_id: &str) {
        if self.overrides.loses_desktop_during_requests {
            self.lost_tab = Some(tab_id.into());
        }
    }
}

/// The reply of a screenshot.
pub fn screenshot_reply(image: Vec<u8>) -> InspectResponse {
    let screenshot = ComputerScreenshot {
        image,
        ..Default::default()
    };
    crate::inspect::reply(1, Reply::Screenshot(screenshot))
}

pub fn still_patch_of_size(bytes: usize) -> BackendEvent {
    let patch = MediaStillPatch {
        image: vec![0xAB; bytes],
        ..Default::default()
    };
    BackendEvent::MediaPacket(MediaPacketEvent {
        tab_id: "tab-large".into(),
        session_generation: 1,
        packet: Some(MediaPacket {
            packet: Some(media_packet::Packet::StillPatch(patch)),
        }),
        ..Default::default()
    })
}

impl PlatformBackend for TestBackend {
    fn availability(&self) -> ComputerAvailability {
        let mut result = self.inner.availability();
        result.screen_recording_granted = !self.overrides.missing_screen_recording;
        result
    }

    fn request_screen_recording(&self) {
        self.overrides
            .calls
            .screen_recording_requests
            .fetch_add(1, Ordering::Relaxed);
    }

    fn configure(&mut self, panic_hotkey: PanicHotkey, wayland_restore_token: String) {
        self.inner.configure(panic_hotkey, wayland_restore_token);
    }

    fn session_core(&mut self, tab_id: &str) -> Result<&mut SessionCore, BackendError> {
        self.inner.session_core(tab_id)
    }

    fn pause_stopped(&mut self) {
        self.inner.pause_stopped();
    }

    fn update_policy(&mut self, panic_hotkey: PanicHotkey) {
        self.inner.update_policy(panic_hotkey);
    }

    fn start_session(
        &mut self,
        req: StartSessionRequest,
    ) -> Result<StartSessionResponse, BackendError> {
        self.lose_desktop_during_request(&req.tab_id);
        let tab_id = req.tab_id.clone();
        let started = self.inner.start_session(req)?;
        let held = self.inner.held_inputs(&tab_id);
        self.overrides.calls.held.lock().unwrap().push(held);
        Ok(started)
    }

    fn stop_session(&mut self, req: StopSessionRequest) -> Result<(), BackendError> {
        self.overrides.calls.stops.fetch_add(1, Ordering::SeqCst);
        self.inner.stop_session(req)
    }

    fn update_stream_config(&mut self, req: UpdateStreamConfigRequest) -> Result<(), BackendError> {
        self.inner.update_stream_config(req)
    }

    fn apply_media_feedback(&mut self, req: MediaFeedbackPush) -> Result<(), BackendError> {
        self.overrides
            .calls
            .feedbacks
            .fetch_add(1, Ordering::SeqCst);
        self.inner.apply_media_feedback(req)
    }

    fn start_recording_encoder(
        &mut self,
        req: StartRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        if self.overrides.refuses_recording {
            return Err(BackendError::invalid_argument("the encoder cannot start"));
        }
        self.lose_desktop_during_request(&req.tab_id);
        let tab_id = req.tab_id.clone();
        self.inner.start_recording_encoder(req)?;
        if self.overrides.changes_after_recording_start {
            self.inner.queue_action_media(&tab_id, true);
        }
        Ok(())
    }

    fn stop_recording_encoder(
        &mut self,
        req: StopRecordingEncoderRequest,
    ) -> Result<(), BackendError> {
        self.overrides.calls.stops.fetch_add(1, Ordering::SeqCst);
        self.inner.stop_recording_encoder(req)
    }

    fn transcode_frame(
        &mut self,
        req: TranscodeFrameRequest,
    ) -> Result<TranscodeFrameResponse, BackendError> {
        self.inner.transcode_frame(req)
    }

    fn end_transcode_stream(&mut self, stream_id: &str) {
        let mut ended = self.overrides.calls.ended_transcodes.lock().unwrap();
        ended.push(stream_id.into());
        self.inner.end_transcode_stream(stream_id);
    }

    fn inspect(
        &mut self,
        req: InspectRequest,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Inspection, BackendError> {
        let query = req.req.as_ref().and_then(|request| request.query.as_ref());
        if matches!(query, Some(Query::Ocr(_))) {
            let Inspection::Recognize(request, job) = self.inner.inspect(req, meanwhile)? else {
                panic!("the fake recognizes the text in a job");
            };
            let call = self.overrides.hanging_recognition.clone();
            return Ok(Inspection::Recognize(
                request,
                Box::new(move |deadline| -> Result<Recognition, _> {
                    if let Some(call) = call {
                        call.wait();
                    }
                    job(deadline)
                }),
            ));
        }
        if matches!(query, Some(Query::Snapshot(_))) {
            if let Some(is_answered) = self.overrides.long_search.clone() {
                while !is_answered.load(Ordering::SeqCst) {
                    std::thread::sleep(Duration::from_millis(1));
                    meanwhile.poll(self);
                }
            }
        }
        if self.overrides.inspect_bytes > 0 {
            let image = vec![0xAB; self.overrides.inspect_bytes];
            return Ok(Inspection::Reply(screenshot_reply(image)));
        }
        assert!(!self.overrides.panics, "the test asked for this panic");
        // A refused request reaches no application, so it does not hang.
        let inspection = self.inner.inspect(req, meanwhile)?;
        if let Some(call) = &self.overrides.hanging_inspection {
            call.wait();
        }
        Ok(inspection)
    }

    fn hit_test(&mut self, req: HitTestRequest) -> Result<HitTestResponse, BackendError> {
        self.inner.hit_test(req)
    }

    fn execute_action(
        &mut self,
        req: ExecuteActionRequest,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Execution, BackendError> {
        self.lose_desktop_during_request(&req.tab_id);
        let app = match req
            .action
            .as_ref()
            .and_then(|action| action.action.as_ref())
        {
            Some(computer_action::Action::AppOpen(app)) => app.clone(),
            _ => return self.inner.execute_action(req, meanwhile),
        };
        let Some(call) = self.overrides.hanging_start.clone() else {
            return self.inner.execute_action(req, meanwhile);
        };
        let action = StartedAction {
            tab_id: req.tab_id,
            session_generation: req.session_generation,
            operation: Operation::App {
                verb: AppVerb::Open,
                app,
            },
            display: ComputerDisplay::default(),
            is_compared: false,
            before: None,
        };
        let job: Job<()> = Box::new(move |_| {
            call.wait();
            Ok(())
        });
        Ok(Execution::Start(Box::new(action), job))
    }

    fn finish_action(
        &mut self,
        action: StartedAction,
        result: Result<(), BackendError>,
    ) -> Result<ExecuteActionResponse, BackendError> {
        result?;
        self.session_core(&action.tab_id)?
            .check(action.session_generation)?;
        Ok(ExecuteActionResponse::default())
    }

    fn release_held_inputs(
        &mut self,
        tab_id: &str,
        session_generation: u64,
    ) -> Result<ReleaseHeldInputsResponse, BackendError> {
        self.inner.release_held_inputs(tab_id, session_generation)
    }

    fn update_overlay(&mut self, req: UpdateOverlayRequest) -> Result<(), BackendError> {
        self.inner.update_overlay(req)
    }

    fn decode_recording_frames(
        &self,
        req: DecodeRecordingFramesRequest,
    ) -> Result<Job<DecodeRecordingFramesResponse>, BackendError> {
        self.inner.decode_recording_frames(req)
    }

    fn drain_events(&mut self) -> Vec<BackendEvent> {
        self.inner.drain_events()
    }

    fn poll(&mut self, media_ready: bool) -> Vec<BackendEvent> {
        let calls = &self.overrides.calls;
        if let (Some(call), 1..) = (
            &self.overrides.hanging_poll,
            calls.polls.load(Ordering::SeqCst),
        ) {
            call.wait();
        }
        // macOS can end a sleep much later.
        let started = Instant::now();
        while started.elapsed() < self.overrides.poll_time {
            std::hint::spin_loop();
        }
        calls.polls.fetch_add(1, Ordering::SeqCst);
        calls.was_paused.fetch_or(!media_ready, Ordering::SeqCst);
        if let Some(tab_id) = self.lost_tab.take() {
            let reason = ComputerBlockedReason::SessionAuthorityLost;
            self.inner.inject_protected_state(&tab_id, reason, "lost");
        }
        let mut events = self.inner.poll(media_ready);
        let patch_bytes = std::mem::take(&mut self.overrides.first_poll_patch_bytes);
        if patch_bytes > 0 {
            events.push(still_patch_of_size(patch_bytes));
        }
        if media_ready && self.overrides.emits_pictures {
            self.picture_seq += 1;
            let picture = MediaVideoFrame {
                seq: self.picture_seq,
                data: vec![0xAB; 64],
                ..Default::default()
            };
            events.push(BackendEvent::MediaPacket(MediaPacketEvent {
                low_tier: false,
                tab_id: "tab-cadence".into(),
                session_generation: 1,
                packet: Some(MediaPacket {
                    packet: Some(media_packet::Packet::Video(picture)),
                }),
            }));
        }
        events
    }

    fn shutdown(&mut self) {
        let calls = &self.overrides.calls;
        self.inner.shutdown();
        calls
            .left_a_session
            .fetch_or(self.inner.has_sessions(), Ordering::SeqCst);
        calls.shutdowns.fetch_add(1, Ordering::SeqCst);
    }
}
