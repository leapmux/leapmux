//! The threads that do the work of the companion.
//!
//! - **The backend thread** creates the backend and makes each call of it, so it also makes each native
//!   call. It serves one request after the other, and it polls between them.
//! - **The computation thread** runs one long job at a time, such as a text recognition. The backend
//!   thread continues meanwhile, and it completes the reply after the job.
//!
//! The transport in `ipc.rs` runs on neither of them. So it takes a request and reports the stop
//! shortcut also while a native call hangs. Only channels without a limit connect the threads, and no
//! thread waits for another one. The end of the companion is the exception: see `Runner::drop`.

use std::collections::{BTreeMap, VecDeque};
use std::io;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{mpsc, Arc};
use std::time::{Duration, Instant};

use prost::Message;
use tokio::runtime;
use tokio::sync::mpsc as channel;

use crate::backend::{
    BackendError, BackendEvent, Execution, Inspection, Job, PanicHotkey, PlatformBackend,
};
use crate::inspect;
use crate::proto::leapmux::computer_ipc::v1::{
    ipc_envelope::Body, DecodeRecordingFramesResponse, GetAvailabilityResponse, HitTestResponse,
    IpcEnvelope, IpcErrorResponse, MediaFeedbackPush, StartRecordingEncoderResponse,
    StopRecordingEncoderResponse, StopSessionResponse, UpdatePolicyRequest, UpdatePolicyResponse,
    UpdateStreamConfigResponse,
};
use crate::proto::leapmux::v1::{
    ComputerAvailability, ComputerDisplay, ComputerPick, ComputerRegionPick,
};
use crate::stop::{StopPermit, StopSignal};

/// Refuse new requests with a large reply once the waiting replies exceed this size.
pub const MAX_WAITING_REPLY_BYTES: usize = crate::ipc::MAX_IPC_FRAME_BYTES;

/// The number of the jobs that can wait for the computation thread. Each one of them can hold a
/// picture, and a 4K picture has 33 MB.
const MAX_WAITING_JOBS: usize = 4;

/// The time limits of the threads.
#[derive(Clone, Copy, Debug)]
pub struct RunnerConfig {
    /// The default of 16 ms permits the delivery of 60 pictures in a second. Each poll also checks the
    /// authority over the desktop.
    pub poll_interval: Duration,
    /// The time for a long job, from the arrival of its request. The Worker waits 15 s for a reply, and
    /// a later one has no effect.
    pub job_limit: Duration,
    /// How long a job can end late with an error of its own, before its request gets a general one.
    pub job_grace: Duration,
    /// How long the end of the companion waits for the backend thread. The Worker kills the companion
    /// after 3 s.
    pub end_limit: Duration,
}

impl Default for RunnerConfig {
    fn default() -> Self {
        Self {
            poll_interval: Duration::from_millis(16),
            job_limit: Duration::from_secs(10),
            job_grace: Duration::from_secs(1),
            end_limit: Duration::from_millis(2500),
        }
    }
}

/// What the backend thread gives to the transport. One message holds what must leave together.
pub type Outputs = Vec<Output>;

#[derive(Debug)]
pub enum Output {
    Reply(Box<IpcEnvelope>, WaitingReply),
    Events(Vec<BackendEvent>),
}

/// What the transport and the backend thread tell each other without a message.
#[derive(Debug, Default)]
struct Shared {
    /// Too much media wait for the Worker.
    media_is_paused: AtomicBool,
    /// The size of the replies that wait for the Worker.
    waiting_reply_bytes: AtomicUsize,
    /// The backend thread serves no further request.
    is_ending: AtomicBool,
}

/// Counts a reply from its creation until the Worker received it. The drop ends the count.
#[derive(Debug)]
pub struct WaitingReply {
    bytes: usize,
    shared: Arc<Shared>,
}

impl WaitingReply {
    fn new(shared: &Arc<Shared>, reply: &IpcEnvelope) -> Self {
        let bytes = reply.encoded_len();
        shared
            .waiting_reply_bytes
            .fetch_add(bytes, Ordering::Relaxed);
        Self {
            bytes,
            shared: Arc::clone(shared),
        }
    }
}

#[cfg(test)]
impl WaitingReply {
    pub fn for_test() -> Self {
        Self {
            bytes: 0,
            shared: Arc::default(),
        }
    }
}

impl Drop for WaitingReply {
    fn drop(&mut self) {
        let waiting = &self.shared.waiting_reply_bytes;
        waiting.fetch_sub(self.bytes, Ordering::Relaxed);
    }
}

enum Command {
    Request {
        envelope: Box<IpcEnvelope>,
        arrival: Arrival,
    },
    /// The result of the job of a request.
    Computed(u64, Result<Completion, BackendError>),
    /// Only ends the wait for a command. `Shared::is_ending` has the state.
    End,
}

/// The moment at which the transport got a request. The request can wait behind another one.
struct Arrival {
    time: Instant,
    /// Ends at the next press of the stop shortcut.
    permit: StopPermit,
}

/// The access of the transport to the backend thread. Its drop ends the thread.
pub struct Runner {
    commands: channel::UnboundedSender<Command>,
    feedback: mpsc::Sender<MediaFeedbackPush>,
    pub outputs: channel::UnboundedReceiver<Outputs>,
    /// The state of the host when the backend thread started.
    pub availability: ComputerAvailability,
    pub stop: StopSignal,
    shared: Arc<Shared>,
    /// Has no message. The backend thread closes it at its end, also after a panic.
    ended: mpsc::Receiver<()>,
    end_limit: Duration,
}

impl Runner {
    /// Starts the backend thread, which calls `create` first. Returns when the backend is ready.
    ///
    /// The backend gets the stop signal, for its permits and for the thread that watches the keyboard.
    ///
    /// # Errors
    /// Returns an error when the thread or its timer does not start, or when `create` panics.
    pub async fn start(
        create: impl FnOnce(StopSignal) -> Box<dyn PlatformBackend> + Send + 'static,
        config: RunnerConfig,
    ) -> io::Result<Self> {
        let (commands, received) = channel::unbounded_channel();
        let (feedback, acknowledged) = mpsc::channel();
        let (sender, outputs) = channel::unbounded_channel();
        let (ready, is_ready) = tokio::sync::oneshot::channel();
        let (end, ended) = mpsc::channel();
        let stop = StopSignal::new();
        let shared = Arc::<Shared>::default();
        let (signal, state, done) = (stop.clone(), Arc::clone(&shared), commands.clone());
        // A program of a virtual desktop on Linux ends with the thread that started it. So this thread
        // must live until the end of the companion, and no pool of threads may replace it.
        std::thread::Builder::new()
            .name("lmx-backend".into())
            .spawn(move || {
                let _end: mpsc::Sender<()> = end;
                let timer = match Timer::new() {
                    Ok(timer) => timer,
                    Err(error) => {
                        let _ = ready.send(Err(error));
                        return;
                    }
                };
                let backend = ShutdownGuard(create(signal));
                if ready.send(Ok(backend.0.availability())).is_err() {
                    return;
                }
                let thread = BackendThread {
                    backend,
                    polls: Polls {
                        outputs: sender,
                        feedback: acknowledged,
                        shared: state,
                        timer,
                        interval: config.poll_interval,
                        next: Instant::now(),
                    },
                    jobs: Jobs {
                        running: BTreeMap::new(),
                        waiting: VecDeque::new(),
                        done,
                        grace: config.job_grace,
                    },
                    job_limit: config.job_limit,
                };
                thread.run(received);
            })?;
        let availability = is_ready
            .await
            .map_err(|_| io::Error::other("the backend thread ended at its start"))??;
        Ok(Self {
            commands,
            feedback,
            outputs,
            availability,
            stop,
            shared,
            ended,
            end_limit: config.end_limit,
        })
    }

    /// Gives a request to the backend thread, which serves the requests in this order.
    ///
    /// The feedback of a viewer goes to the next poll, also during a request. Without it, the flow
    /// control stops the video after some pictures.
    pub fn request(&self, envelope: IpcEnvelope) {
        if let Some(Body::MediaFeedback(feedback)) = envelope.body {
            let _ = self.feedback.send(feedback);
            return;
        }
        // The transport learns the end of the thread from `outputs`.
        let _ = self.commands.send(Command::Request {
            envelope: Box::new(envelope),
            arrival: Arrival {
                time: Instant::now(),
                permit: self.stop.permit(),
            },
        });
    }

    /// Lets the backend produce media, or lets it wait for the Worker.
    pub fn permit_media(&self, is_permitted: bool) {
        let is_paused = !is_permitted;
        self.shared
            .media_is_paused
            .store(is_paused, Ordering::Relaxed);
    }
}

/// Ends the backend thread on each way out of the transport: the end of the connection, an error, a
/// signal, and a panic.
impl Drop for Runner {
    fn drop(&mut self) {
        self.shared.is_ending.store(true, Ordering::Relaxed);
        // An action in the middle of a text ends now. The held inputs of the user go up now, also when
        // the backend thread waits for a native call and does not end in time.
        self.stop.press();
        let _ = self.commands.send(Command::End);
        // A call that hangs longer ends with the process. A job ends with it always.
        let _ = self.ended.recv_timeout(self.end_limit);
    }
}

/// Calls `PlatformBackend::shutdown` at the end of the backend thread, also after a panic.
struct ShutdownGuard(Box<dyn PlatformBackend>);

impl Drop for ShutdownGuard {
    fn drop(&mut self) {
        self.0.shutdown();
    }
}

struct BackendThread {
    backend: ShutdownGuard,
    polls: Polls,
    jobs: Jobs,
    job_limit: Duration,
}

/// The timed waits of the backend thread, through the I/O driver of `tokio`.
///
/// The standard library cannot do this. In a process that the user does not look at, macOS ends its timed
/// waits and its sleep up to 128 ms too late, and the video then has 20 pictures in a second. macOS does
/// not delay `kevent`, which the I/O driver uses.
struct Timer(runtime::Runtime);

impl Timer {
    fn new() -> io::Result<Self> {
        // With the time alone, `tokio` waits as the standard library does.
        let runtime = runtime::Builder::new_current_thread().enable_all().build();
        runtime.map(Self)
    }

    /// Returns the next command, or `None` at the time `until`.
    fn receive(
        &self,
        commands: &mut channel::UnboundedReceiver<Command>,
        until: Instant,
    ) -> Option<Command> {
        let wait = async { tokio::time::timeout_at(until.into(), commands.recv()).await };
        self.0.block_on(wait).ok().flatten()
    }

    fn sleep(&self, time: Duration) {
        self.0.block_on(async { tokio::time::sleep(time).await });
    }
}

/// The time of the polls, and the way of their events to the transport.
struct Polls {
    outputs: channel::UnboundedSender<Outputs>,
    feedback: mpsc::Receiver<MediaFeedbackPush>,
    shared: Arc<Shared>,
    timer: Timer,
    interval: Duration,
    next: Instant,
}

/// Lets the video and the checks of the desktop continue while a request waits for an application.
///
/// A poll can pause or interrupt the session of the request, and it can open its capture again. It ends
/// no session and starts none, because only a request does so.
/// - The backend cannot hold a borrowed part of a session across the call, because `poll` borrows the
///   complete backend.
/// - Ask the `InputPermit` after the call, and take a new `CapturePermit`.
///
/// **No poll runs inside another one.** Only the runner can create this type, and it gives it only to
/// the functions that serve a request. `PlatformBackend::poll` gets none, so nothing that it calls can
/// poll.
pub struct Meanwhile<'a> {
    polls: &'a mut Polls,
    /// No poll runs before this time. It is a part of the request, so it ends with it.
    rests_until: Instant,
}

impl<'a> Meanwhile<'a> {
    fn new(polls: &'a mut Polls) -> Self {
        Self {
            polls,
            rests_until: Instant::now(),
        }
    }

    /// Polls when it is time to do so, and then sleeps. Use it in place of `std::thread::sleep`, for at
    /// most 20 ms: see `Timer`.
    pub fn sleep(&mut self, backend: &mut dyn PlatformBackend, time: Duration) {
        self.poll(backend);
        self.polls.timer.sleep(time);
    }

    /// Polls when it is time to do so. Call it again and again during a wait, at least each 20 ms.
    pub fn poll(&mut self, backend: &mut dyn PlatformBackend) {
        let started = Instant::now();
        if started >= self.rests_until && self.polls.run_if_due(backend) {
            // Most waits have a time limit. So the polls get at most a fifth of the time.
            let ended = Instant::now();
            self.rests_until = ended + (ended - started) * 4;
        }
    }
}

impl Polls {
    /// Polls when it is time to do so, and reports whether it did.
    fn run_if_due(&mut self, backend: &mut dyn PlatformBackend) -> bool {
        let due = self.next;
        if Instant::now() < due {
            return false;
        }
        for feedback in self.feedback.try_iter() {
            // A feedback for an old session has no effect.
            let _ = backend.apply_media_feedback(feedback);
        }
        let media_ready = !self.shared.media_is_paused.load(Ordering::Relaxed);
        let events = backend.poll(media_ready);
        self.send(vec![Output::Events(events)]);
        self.next = next_poll(due, self.interval, Instant::now());
        true
    }

    fn send(&self, mut outputs: Outputs) {
        outputs.retain(|output| !matches!(output, Output::Events(events) if events.is_empty()));
        if !outputs.is_empty() {
            // Without its receiver, the companion ends.
            let _ = self.outputs.send(outputs);
        }
    }
}

impl BackendThread {
    fn run(mut self, mut commands: channel::UnboundedReceiver<Command>) {
        loop {
            let command = self.polls.timer.receive(&mut commands, self.polls.next);
            if self.polls.shared.is_ending.load(Ordering::Relaxed) {
                return;
            }
            match command {
                Some(Command::Request { envelope, arrival }) => self.serve(*envelope, arrival),
                Some(Command::Computed(request_id, result)) => {
                    self.complete_job(request_id, result);
                }
                Some(Command::End) | None => {}
            }
            for (request_id, error) in self.jobs.advance(Instant::now()) {
                self.reply(request_id, Err(error));
            }
            // A poll that is due comes before the next request, so that no request can delay it twice.
            self.polls.run_if_due(&mut *self.backend.0);
        }
    }

    fn serve(&mut self, envelope: IpcEnvelope, arrival: Arrival) {
        let request_id = envelope.request_id;
        let Some(body) = envelope.body else { return };
        let backend = &mut *self.backend.0;
        backend.pause_stopped();
        // The Worker closes the file after the reply to this request, so each picture of the recording
        // goes first.
        let ends_recording = request_id != 0 && matches!(body, Body::StopRecordingEncoder(_));
        let started_tab = match &body {
            Body::StartSession(start) => Some(start.tab_id.clone()),
            _ => None,
        };
        if ends_recording {
            // The last poll can be older than the effect of the last request, so this one takes its
            // picture. It does so also for a Worker that reads slowly, because no later poll can.
            self.polls.send(vec![Output::Events(backend.poll(true))]);
        }
        let shared = &self.polls.shared;
        let waiting = shared.waiting_reply_bytes.load(Ordering::Relaxed);
        let work = if waiting > MAX_WAITING_REPLY_BYTES && has_large_reply(&body) {
            Err(BackendError::resource_exhausted(
                "The companion still sends earlier replies. Try again later",
            ))
        } else {
            work(backend, body, &mut Meanwhile::new(&mut self.polls))
        };
        if let Some(tab_id) = started_tab.filter(|_| work.is_ok()) {
            if let Ok(core) = backend.session_core(&tab_id) {
                core.stop_since(arrival.permit);
            }
            // The loss of a session that a press stopped already leaves with the reply to its start.
            backend.pause_stopped();
        }
        let deadline = arrival.time + self.job_limit;
        // `complete_job` sends the reply of a job.
        let result = match work {
            Ok(Work::Done(body)) => Ok(body.map(|body| *body)),
            // Nobody waits for the result of a job without a request ID.
            Ok(Work::Compute(_) | Work::Wait(_)) if request_id == 0 => Ok(None),
            Ok(Work::Compute(job)) => self.jobs.add(request_id, deadline, job).map(|()| None),
            Ok(Work::Wait(job)) => self.jobs.start(request_id, deadline, job).map(|()| None),
            Err(error) => Err(error),
        };
        if ends_recording {
            let events = self.backend.0.drain_events();
            self.polls.send(vec![Output::Events(events)]);
        }
        match result {
            Ok(None) => {
                let events = self.backend.0.drain_events();
                self.polls.send(vec![Output::Events(events)]);
            }
            Ok(Some(body)) => self.reply(request_id, Ok(body)),
            Err(error) => self.reply(request_id, Err(error)),
        }
    }

    fn complete_job(&mut self, request_id: u64, result: Result<Completion, BackendError>) {
        if !self.jobs.ended(request_id) {
            // The request got its answer already.
            return;
        }
        self.backend.0.pause_stopped();
        let result = result.and_then(|complete| complete(&mut *self.backend.0));
        self.reply(request_id, result);
    }

    /// Sends the reply, and with it the events that the request caused.
    ///
    /// The reply goes first, because a loss of the authority cancels the replies that wait. A message
    /// without a request ID is one-way and gets no reply.
    fn reply(&mut self, request_id: u64, result: Result<Body, BackendError>) {
        let mut outputs = Vec::new();
        if request_id != 0 {
            let reply = envelope(request_id, result.unwrap_or_else(error_body));
            let waiting = WaitingReply::new(&self.polls.shared, &reply);
            outputs.push(Output::Reply(Box::new(reply), waiting));
        }
        outputs.push(Output::Events(self.backend.0.drain_events()));
        self.polls.send(outputs);
    }
}

/// Returns the time of the next poll after one that was `due` and ended at `now`. A poll that takes a
/// part of its interval does not delay the next one.
fn next_poll(due: Instant, interval: Duration, now: Instant) -> Instant {
    (due + interval).max(now)
}

/// What a request needs from the backend thread.
enum Work {
    /// `None` for a request without a reply.
    Done(Option<Box<Body>>),
    /// A computation. One runs at a time, because it needs a processor and the memory of a picture.
    Compute(Job<Completion>),
    /// A call that only waits for the system, so it runs beside a computation.
    Wait(Job<Completion>),
}

/// Completes the reply on the backend thread, after the job.
type Completion = Box<dyn FnOnce(&mut dyn PlatformBackend) -> Result<Body, BackendError> + Send>;

/// Completes the result of a job without a further look at the backend.
fn with_body<T: 'static>(job: Job<T>, body: fn(T) -> Body) -> Job<Completion> {
    Box::new(move |deadline| {
        let body = body(job(deadline)?);
        Ok(Box::new(move |_: &mut dyn PlatformBackend| Ok(body)) as Completion)
    })
}

/// Recognize the exact crop that the viewer saw. A region has no reference
/// and does not change any reference that the agent already has.
fn recognize_region(
    region: ComputerRegionPick,
    display_id: String,
    deadline: Instant,
    active: &crate::session::ActiveTime,
) -> Result<ComputerPick, BackendError> {
    active.check()?;
    let area = region
        .bounds
        .filter(|area| {
            area.x.is_finite()
                && area.y.is_finite()
                && area.width.is_finite()
                && area.height.is_finite()
                && area.width > 0.0
                && area.height > 0.0
        })
        .ok_or_else(|| {
            BackendError::invalid_argument("The selected region needs a position and a size")
        })?;
    let (rgba, width, height) = crate::platform::pictures::decode_png_to_rgba(&region.png)
        .map_err(BackendError::invalid_argument)?;
    let frame = crate::diff::RgbaFrame {
        width,
        height,
        rgba,
    };
    let display = ComputerDisplay {
        logical_width: area.width,
        logical_height: area.height,
        ..Default::default()
    };
    let result = crate::recognition::recognize(frame, None, &display, deadline, active)?;
    if result.truncated {
        return Err(BackendError::unavailable(
            "Text recognition did not finish. Select a smaller region",
        ));
    }
    Ok(ComputerPick {
        display_id,
        bounds: Some(area),
        region_pick: true,
        ocr_text: result
            .lines
            .into_iter()
            .map(|line| line.text)
            .collect::<Vec<_>>()
            .join("\n"),
        ..Default::default()
    })
}

/// Serves a request, or returns the work that it needs.
fn work(
    backend: &mut dyn PlatformBackend,
    body: Body,
    meanwhile: &mut Meanwhile<'_>,
) -> Result<Work, BackendError> {
    let reply = match body {
        Body::WorkerHelloAck(ack) => {
            backend.configure(
                PanicHotkey::parse(&ack.panic_hotkey).unwrap_or_default(),
                ack.wayland_restore_token,
            );
            return Ok(Work::Done(None));
        }
        Body::GetAvailability(req) => {
            let availability = backend.availability();
            if req.request_screen_recording && !availability.screen_recording_granted {
                backend.request_screen_recording();
            }
            Body::GetAvailabilityResp(GetAvailabilityResponse {
                availability: Some(availability),
            })
        }
        Body::StartSession(req) => Body::StartSessionResp(backend.start_session(req)?),
        Body::StopSession(req) => {
            backend.stop_session(req)?;
            Body::StopSessionResp(StopSessionResponse {})
        }
        Body::UpdateStreamConfig(req) => {
            backend.update_stream_config(req)?;
            Body::UpdateStreamConfigResp(UpdateStreamConfigResponse {})
        }
        Body::StartRecordingEncoder(req) => {
            backend.start_recording_encoder(req)?;
            Body::StartRecordingEncoderResp(StartRecordingEncoderResponse {})
        }
        Body::StopRecordingEncoder(req) => {
            backend.stop_recording_encoder(req)?;
            Body::StopRecordingEncoderResp(StopRecordingEncoderResponse {})
        }
        Body::TranscodeFrame(req) => Body::TranscodeFrameResp(backend.transcode_frame(req)?),
        Body::EndTranscodeStream(req) => {
            backend.end_transcode_stream(&req.stream_id);
            return Ok(Work::Done(None));
        }
        Body::Inspect(req) => match backend.inspect(req, meanwhile)? {
            Inspection::Reply(reply) => Body::InspectResp(reply),
            Inspection::Recognize(request, job) => {
                return Ok(Work::Compute(Box::new(move |deadline| {
                    let recognition = job(deadline);
                    Ok(Box::new(move |backend: &mut dyn PlatformBackend| {
                        let core = backend.session_core(&request.tab_id)?;
                        let reply = inspect::recognition_reply(core, &request, recognition)?;
                        Ok(Body::InspectResp(reply))
                    }) as Completion)
                })));
            }
        },
        Body::HitTest(mut req) => {
            if let Some((display_id, region)) = req.req.as_mut().and_then(|pick| {
                pick.region
                    .take()
                    .map(|region| (std::mem::take(&mut pick.display_id), region))
            }) {
                let core = backend.session_core(&req.tab_id)?;
                let _ = core.authorize_read(req.session_generation)?;
                let active = core.active_time();
                return Ok(Work::Compute(Box::new(move |deadline| {
                    let pick = recognize_region(region, display_id, deadline, &active)?;
                    Ok(Box::new(move |backend: &mut dyn PlatformBackend| {
                        let core = backend.session_core(&req.tab_id)?;
                        let _ = core.authorize_read(req.session_generation)?;
                        Ok(Body::HitTestResp(HitTestResponse { pick: Some(pick) }))
                    }) as Completion)
                })));
            }
            Body::HitTestResp(backend.hit_test(req)?)
        }
        Body::ExecuteAction(req) => match backend.execute_action(req, meanwhile)? {
            Execution::Reply(reply) => Body::ExecuteActionResp(reply),
            Execution::Start(action, job) => {
                return Ok(Work::Wait(Box::new(move |deadline| {
                    let result = job(deadline);
                    Ok(Box::new(move |backend: &mut dyn PlatformBackend| {
                        let reply = backend.finish_action(*action, result)?;
                        Ok(Body::ExecuteActionResp(reply))
                    }) as Completion)
                })));
            }
        },
        Body::ReleaseHeldInputs(req) => Body::ReleaseHeldInputsResp(
            backend.release_held_inputs(&req.tab_id, req.session_generation)?,
        ),
        Body::UpdatePolicy(req) => {
            update_policy(backend, req)?;
            Body::UpdatePolicyResp(UpdatePolicyResponse {})
        }
        Body::UpdateOverlay(req) => {
            backend.update_overlay(req)?;
            return Ok(Work::Done(None));
        }
        Body::DecodeRecordingFrames(req) => {
            let job = backend.decode_recording_frames(req)?;
            return Ok(Work::Compute(with_body(job, |page| {
                Body::DecodeRecordingFramesResp(limit_decoded_page(page))
            })));
        }
        _ => return Ok(Work::Done(None)),
    };
    Ok(Work::Done(Some(Box::new(reply))))
}

/// The requests whose reply holds pixels, text of the desktop or video. Every other request
/// must run also when the Worker takes the replies slowly.
const fn has_large_reply(body: &Body) -> bool {
    matches!(
        body,
        Body::Inspect(_)
            | Body::HitTest(_)
            | Body::TranscodeFrame(_)
            | Body::DecodeRecordingFrames(_)
    )
}

pub fn envelope(request_id: u64, body: Body) -> IpcEnvelope {
    IpcEnvelope {
        request_id,
        body: Some(body),
    }
}

pub fn error_body(err: BackendError) -> Body {
    Body::ErrorResp(IpcErrorResponse {
        code: err.code,
        reason: err.reason as i32,
        message: err.message,
        typed_characters: err.typed_characters,
    })
}

fn update_policy(
    backend: &mut dyn PlatformBackend,
    req: UpdatePolicyRequest,
) -> Result<(), BackendError> {
    let chord = PanicHotkey::parse(&req.panic_hotkey)?;
    if !req.openh264_path.is_empty() {
        backend.set_openh264_path(req.openh264_path.into())?;
    }
    backend.update_policy(chord);
    Ok(())
}

/// Shortens a page of decoded frames to half of an envelope. The caller asks for the rest
/// from the last frame of the page.
fn limit_decoded_page(mut page: DecodeRecordingFramesResponse) -> DecodeRecordingFramesResponse {
    let mut bytes = 0;
    let fitting = page
        .frames
        .iter()
        .take_while(|frame| {
            bytes += frame.encoded_len();
            bytes <= crate::ipc::MAX_IPC_FRAME_BYTES / 2
        })
        .count()
        .max(1);
    page.frames.truncate(fitting);
    page
}

/// The long jobs. Each one runs on a thread of its own.
struct Jobs {
    /// The jobs that run, by their requests.
    running: BTreeMap<u64, RunningJob>,
    /// The computations that wait for the one that runs.
    waiting: VecDeque<(u64, Instant, Job<Completion>)>,
    done: channel::UnboundedSender<Command>,
    grace: Duration,
}

struct RunningJob {
    deadline: Instant,
    is_computation: bool,
}

impl Jobs {
    /// Lets a computation run after the ones before it. `advance` starts it.
    fn add(
        &mut self,
        request_id: u64,
        deadline: Instant,
        job: Job<Completion>,
    ) -> Result<(), BackendError> {
        if self.waiting.len() >= MAX_WAITING_JOBS {
            return Err(BackendError::resource_exhausted(
                "The companion has too much other work. Try again later",
            ));
        }
        self.waiting.push_back((request_id, deadline, job));
        Ok(())
    }

    /// Starts a job that only waits.
    fn start(
        &mut self,
        request_id: u64,
        deadline: Instant,
        job: Job<Completion>,
    ) -> Result<(), BackendError> {
        self.spawn("lmx-wait", request_id, deadline, job)?;
        let is_computation = false;
        self.running.insert(
            request_id,
            RunningJob {
                deadline,
                is_computation,
            },
        );
        Ok(())
    }

    fn spawn(
        &self,
        name: &str,
        request_id: u64,
        deadline: Instant,
        job: Job<Completion>,
    ) -> Result<(), BackendError> {
        let done = self.done.clone();
        std::thread::Builder::new()
            .name(name.into())
            .spawn(move || {
                // Without a result, a panic would hold the place of the job until its time limit. The
                // job owns everything that it uses, so nothing stays half changed.
                let result =
                    catch_unwind(AssertUnwindSafe(|| job(deadline))).unwrap_or_else(|_| {
                        Err(BackendError::unavailable("The work failed. Try again"))
                    });
                let _ = done.send(Command::Computed(request_id, result));
            })
            .map(|_| ())
            .map_err(|error| {
                BackendError::unavailable(format!("The system starts no thread: {error}"))
            })
    }

    /// Forgets the job of a request after its end. Returns false for a late result.
    fn ended(&mut self, request_id: u64) -> bool {
        self.running.remove(&request_id).is_some()
    }

    /// Starts the next computation, and returns the error for each request whose time is over.
    ///
    /// A native call without a limit can keep the thread of a job for ever. The next job then gets
    /// another thread, and the late result of the old one has no effect.
    fn advance(&mut self, now: Instant) -> Vec<(u64, BackendError)> {
        let grace = self.grace;
        let late = self
            .running
            .extract_if(.., |_, job| now > job.deadline + grace);
        let mut failed: Vec<_> = late
            .map(|(request_id, _)| {
                let message = "The work did not end in time. Try again";
                (request_id, BackendError::unavailable(message))
            })
            .collect();
        self.waiting.retain(|(request_id, deadline, _)| {
            let is_late = now >= *deadline;
            if is_late {
                let message = "The companion had other work for too long. Try again later";
                failed.push((*request_id, BackendError::resource_exhausted(message)));
            }
            !is_late
        });
        if self.running.values().any(|job| job.is_computation) {
            return failed;
        }
        if let Some((request_id, deadline, job)) = self.waiting.pop_front() {
            match self.spawn("lmx-computation", request_id, deadline, job) {
                Ok(()) => {
                    let is_computation = true;
                    self.running.insert(
                        request_id,
                        RunningJob {
                            deadline,
                            is_computation,
                        },
                    );
                }
                Err(error) => failed.push((request_id, error)),
            }
        }
        failed
    }
}

#[cfg(test)]
mod tests {
    use super::samples::{polled_each, serve};
    use super::*;
    use crate::backend::STOP_SHORTCUT_PRESSED;
    use crate::fake::FakeBackend;
    use crate::inspect::samples as queries;
    use crate::proto::leapmux::computer_ipc::v1::{
        EndTranscodeStreamRequest, GetAvailabilityRequest, InspectRequest,
        StartRecordingEncoderRequest, StartSessionRequest, StopRecordingEncoderRequest,
        UpdateStreamConfigRequest,
    };
    use crate::proto::leapmux::v1::{ComputerSessionMode, MediaRecordedStill};
    use crate::test_backend::{HangingCall, Overrides, TestBackend};

    #[test]
    fn only_an_explicit_enable_requests_a_missing_permission() {
        for missing in [false, true] {
            let overrides = Overrides {
                missing_screen_recording: missing,
                ..Default::default()
            };
            let calls = overrides.calls.clone();
            let mut backend = TestBackend::new(StopSignal::new(), overrides);
            for (ask, count) in [(false, 0), (true, 1), (false, 1), (true, 2)] {
                let request = Body::GetAvailability(GetAvailabilityRequest {
                    request_screen_recording: ask,
                });
                let reply = serve(&mut backend, request).unwrap();
                assert!(matches!(reply, Some(Body::GetAvailabilityResp(_))));
                let expected = if missing { count } else { 0 };
                assert_eq!(
                    calls.screen_recording_requests.load(Ordering::Relaxed),
                    expected
                );
            }
        }
    }

    /// A late poll is not made up for, and an early one does not change the rate.
    #[test]
    fn a_poll_keeps_the_rate_of_sixty_pictures_in_a_second() {
        let interval = RunnerConfig::default().poll_interval;
        assert!(interval <= Duration::from_secs(1) / 60);
        let due = Instant::now();
        let after = |milliseconds| {
            let next = next_poll(due, interval, due + Duration::from_millis(milliseconds));
            next - due
        };
        // A poll that takes a part of its interval does not delay the next one.
        assert_eq!(after(0), interval);
        assert_eq!(after(15), interval);
        // One that takes longer is followed by the next one at once, and by no other one.
        assert_eq!(after(40), Duration::from_millis(40));
    }

    #[test]
    fn the_limits_end_before_the_worker_stops_waiting() {
        const WORKER_REPLY: Duration = Duration::from_secs(15);
        const WORKER_END: Duration = Duration::from_secs(3);
        let config = RunnerConfig::default();
        assert!(config.job_limit + config.job_grace < WORKER_REPLY);
        assert!(config.end_limit < WORKER_END);
    }

    /// The search of an application has a time limit, which counts the time of the polls also.
    #[test]
    fn the_polls_during_a_wait_take_at_most_a_fifth_of_its_time() {
        const POLL_TIME: Duration = Duration::from_millis(5);
        let overrides = Overrides {
            poll_time: POLL_TIME,
            ..Default::default()
        };
        let calls = Arc::clone(&overrides.calls);
        let mut backend = TestBackend::new(StopSignal::new(), overrides);
        let started = Instant::now();
        polled_each(Duration::from_millis(1), |meanwhile| {
            while started.elapsed() < POLL_TIME * 40 {
                meanwhile.poll(&mut backend);
            }
        });
        let polls = calls.polls.load(Ordering::SeqCst) as u128;
        let most = started.elapsed().as_millis() / (POLL_TIME * 5).as_millis() + 1;
        assert!(
            (1..=most).contains(&polls),
            "{polls} polls, and {most} at most"
        );
    }

    /// The backend thread without its loop, and what it sends. Its limits never end.
    fn backend_thread(
        backend: TestBackend,
    ) -> (BackendThread, channel::UnboundedReceiver<Outputs>) {
        let (outputs, sent) = channel::unbounded_channel();
        let hour = Duration::from_secs(3600);
        let thread = BackendThread {
            backend: ShutdownGuard(Box::new(backend)),
            polls: Polls {
                outputs,
                feedback: mpsc::channel().1,
                shared: Arc::default(),
                timer: Timer::new().unwrap(),
                interval: hour,
                next: Instant::now() + hour,
            },
            jobs: Jobs {
                running: BTreeMap::new(),
                waiting: VecDeque::new(),
                done: channel::unbounded_channel().0,
                grace: hour,
            },
            job_limit: hour,
        };
        (thread, sent)
    }

    fn text_recognition(tab_id: &str) -> Body {
        Body::Inspect(InspectRequest {
            tab_id: tab_id.into(),
            session_generation: 1,
            req: Some(queries::request(queries::query("ocr", "", false))),
        })
    }

    fn start_of(tab_id: &str, mode: ComputerSessionMode) -> Body {
        Body::StartSession(StartSessionRequest {
            tab_id: tab_id.into(),
            mode: mode as i32,
            session_generation: 1,
            ..Default::default()
        })
    }

    /// The viewer sees the effect of an action with the first poll after it.
    #[test]
    fn the_limit_for_the_polls_of_a_wait_ends_with_the_request() {
        let overrides = Overrides {
            poll_time: Duration::from_millis(50),
            ..Default::default()
        };
        let backend = TestBackend::new(StopSignal::new(), overrides);
        let (mut thread, _sent) = backend_thread(backend);
        thread.polls.interval = Duration::ZERO;
        thread.polls.next = Instant::now();
        let backend = &mut *thread.backend.0;
        // The next poll of the same wait would rest for 200 ms.
        Meanwhile::new(&mut thread.polls).poll(backend);
        assert!(thread.polls.run_if_due(backend), "the request ended");
    }

    #[test]
    fn a_poll_that_is_due_runs_between_two_waiting_requests() {
        let overrides = Overrides::default();
        let calls = Arc::clone(&overrides.calls);
        let stop = StopSignal::new();
        let (mut thread, _sent) = backend_thread(TestBackend::new(stop.clone(), overrides));
        thread.polls.interval = Duration::ZERO;
        thread.polls.next = Instant::now();
        let (commands, received) = channel::unbounded_channel();
        for request_id in 1..=20 {
            let body = Body::GetAvailability(GetAvailabilityRequest {
                request_screen_recording: false,
            });
            let request = Command::Request {
                envelope: Box::new(envelope(request_id, body)),
                arrival: Arrival {
                    time: Instant::now(),
                    permit: stop.permit(),
                },
            };
            assert!(commands.send(request).is_ok());
        }
        // The last command ends the thread.
        let job = RunningJob {
            deadline: Instant::now() + Duration::from_secs(3600),
            is_computation: true,
        };
        thread.jobs.running.insert(99, job);
        let shared = Arc::clone(&thread.polls.shared);
        let last: Completion = Box::new(move |_| {
            shared.is_ending.store(true, Ordering::Relaxed);
            Err(BackendError::not_found("gone"))
        });
        assert!(commands.send(Command::Computed(99, Ok(last))).is_ok());
        thread.run(received);
        assert_eq!(calls.polls.load(Ordering::SeqCst), 21);
    }

    /// The Worker waits for the reply since the arrival, and the request can wait behind another one.
    #[test]
    fn the_time_of_a_job_counts_from_the_arrival_of_its_request() {
        let stop = StopSignal::new();
        let mut backend = TestBackend::new(stop.clone(), Overrides::default());
        serve(&mut backend, start_of("tab", ComputerSessionMode::Physical)).unwrap();
        let (mut thread, _sent) = backend_thread(backend);
        // A time in the past can be before the start of the computer.
        let time = Instant::now() + Duration::from_secs(60);
        let permit = stop.permit();
        thread.serve(
            envelope(1, text_recognition("tab")),
            Arrival { time, permit },
        );
        let (request_id, deadline, _) = &thread.jobs.waiting[0];
        assert_eq!((*request_id, *deadline), (1, time + thread.job_limit));
    }

    /// The start waits behind an application that answers slowly.
    #[test]
    fn a_press_while_a_start_waits_pauses_the_new_session() {
        crate::test_limit::run_with_limit(|| {
            let (hanging_inspection, application) = HangingCall::new();
            let create = move |stop| -> Box<dyn PlatformBackend> {
                let overrides = Overrides {
                    hanging_inspection: Some(hanging_inspection),
                    ..Default::default()
                };
                Box::new(TestBackend::new(stop, overrides))
            };
            let runtime = tokio::runtime::Runtime::new().unwrap();
            let start = Runner::start(create, RunnerConfig::default());
            let mut runner = runtime.block_on(start).unwrap();
            let read = Body::Inspect(InspectRequest {
                tab_id: "virtual".into(),
                session_generation: 1,
                req: Some(queries::request(queries::query("windows", "", false))),
            });
            runner.request(envelope(
                1,
                start_of("virtual", ComputerSessionMode::Virtual),
            ));
            runner.request(envelope(2, read));
            application.expect_call();
            runner.request(envelope(3, start_of("tab", ComputerSessionMode::Physical)));
            runner.stop.press();
            application.answer();
            // What leaves with the reply to the start.
            let sent = loop {
                let sent = runner.outputs.blocking_recv().unwrap();
                if matches!(&sent[0], Output::Reply(reply, _) if reply.request_id == 3) {
                    break sent;
                }
            };
            let [Output::Reply(reply, _), Output::Events(events)] = &*sent else {
                panic!("{sent:?}");
            };
            assert!(
                matches!(reply.body, Some(Body::StartSessionResp(_))),
                "{reply:?}"
            );
            let [BackendEvent::SessionAuthority(loss)] = &**events else {
                panic!("{events:?}");
            };
            assert_eq!((&*loss.tab_id, loss.authority_available), ("tab", false));
            assert_eq!(loss.message, STOP_SHORTCUT_PRESSED);
        });
    }

    /// Its refs would replace the present ones of the session.
    #[test]
    fn the_late_result_of_a_job_changes_nothing() {
        let backend = TestBackend::new(StopSignal::new(), Overrides::default());
        let (mut thread, mut sent) = backend_thread(backend);
        let completion: Completion = Box::new(|_| panic!("the request got its answer before"));
        thread.complete_job(7, Ok(completion));
        assert!(sent.try_recv().is_err());
    }

    /// The backend thread can find the press only after the request, when a long request came before.
    #[test]
    fn a_request_after_the_stop_shortcut_reads_nothing_of_the_desktop() {
        let stop = StopSignal::new();
        let mut backend = TestBackend::new(stop.clone(), Overrides::default());
        backend
            .start_session(StartSessionRequest {
                tab_id: "tab".into(),
                mode: ComputerSessionMode::Physical as i32,
                session_generation: 1,
                ..Default::default()
            })
            .unwrap();
        let (mut thread, mut sent) = backend_thread(backend);
        stop.press();
        let body = Body::Inspect(InspectRequest {
            tab_id: "tab".into(),
            session_generation: 1,
            req: Some(queries::request(queries::query("screenshot", "", false))),
        });
        let arrival = Arrival {
            time: Instant::now(),
            permit: stop.permit(),
        };
        thread.serve(envelope(1, body), arrival);
        let sent = sent.try_recv().unwrap();
        let [Output::Reply(reply, _), Output::Events(events)] = &*sent else {
            panic!("{sent:?}");
        };
        let Some(Body::ErrorResp(refused)) = &reply.body else {
            panic!("{reply:?}");
        };
        assert_eq!(refused.message, STOP_SHORTCUT_PRESSED);
        assert!(
            matches!(&**events, [BackendEvent::SessionAuthority(event)] if !event.authority_available),
            "{events:?}"
        );
    }

    #[test]
    fn a_job_that_only_waits_runs_beside_a_computation() {
        let (done, mut results) = channel::unbounded_channel();
        let mut jobs = Jobs {
            running: BTreeMap::new(),
            waiting: VecDeque::new(),
            done,
            grace: Duration::from_secs(1),
        };
        let now = Instant::now();
        let deadline = now + Duration::from_secs(10);
        let refused = || Err(BackendError::not_found("gone"));
        let (hanging, system) = HangingCall::new();
        let waits = move |_| {
            hanging.wait();
            refused()
        };
        jobs.start(1, deadline, Box::new(waits)).unwrap();
        system.expect_call();
        let computes = move |_| refused();
        jobs.add(2, deadline, Box::new(computes)).unwrap();
        assert_eq!(jobs.advance(now), []);
        let result = Timer::new().unwrap().receive(&mut results, deadline);
        assert!(matches!(result, Some(Command::Computed(2, _))));
        system.answer();
    }

    /// Starts what can start at `now`, and returns each request that failed, with its code.
    fn advance(jobs: &mut Jobs, now: Instant) -> Vec<(u64, i32)> {
        let failed = jobs.advance(now).into_iter();
        failed
            .map(|(request_id, error)| (request_id, error.code))
            .collect()
    }

    #[test]
    fn a_job_that_only_waits_has_a_time_limit_also() {
        let grace = Duration::from_secs(1);
        let mut jobs = Jobs {
            running: BTreeMap::new(),
            waiting: VecDeque::new(),
            done: channel::unbounded_channel().0,
            grace,
        };
        let (hanging, system) = HangingCall::new();
        let hangs = move |_| {
            hanging.wait();
            Err(BackendError::not_found("gone"))
        };
        let deadline = Instant::now() + Duration::from_secs(10);
        jobs.start(1, deadline, Box::new(hangs)).unwrap();
        system.expect_call();
        assert_eq!(advance(&mut jobs, deadline + grace), []);
        let end = deadline + grace + Duration::from_millis(1);
        let unavailable = BackendError::unavailable("").code;
        assert_eq!(advance(&mut jobs, end), [(1, unavailable)]);
        system.answer();
    }

    #[test]
    fn a_job_that_panics_fails_at_once_and_holds_no_other_job() {
        let (done, mut results) = channel::unbounded_channel();
        let mut jobs = Jobs {
            running: BTreeMap::new(),
            waiting: VecDeque::new(),
            done,
            grace: Duration::from_secs(1),
        };
        let now = Instant::now();
        let deadline = now + Duration::from_secs(10);
        let panics = |_| panic!("the test asked for this panic");
        jobs.add(1, deadline, Box::new(panics)).unwrap();
        jobs.add(2, deadline, Box::new(panics)).unwrap();
        let timer = Timer::new().unwrap();
        for request_id in [1, 2] {
            assert_eq!(advance(&mut jobs, now), []);
            let result = timer.receive(&mut results, deadline);
            let Some(Command::Computed(ended, Err(error))) = result else {
                panic!("the job of request {request_id} sent no error");
            };
            assert_eq!(ended, request_id);
            assert_eq!(error.code, BackendError::unavailable("").code);
            assert!(jobs.ended(request_id));
        }
    }

    #[test]
    fn a_job_that_waited_too_long_does_not_start_and_one_that_hangs_loses_its_thread() {
        let (done, mut results) = channel::unbounded_channel();
        let grace = Duration::from_secs(1);
        let mut jobs = Jobs {
            running: BTreeMap::new(),
            waiting: VecDeque::new(),
            done,
            grace,
        };
        let timer = Timer::new().unwrap();
        let limit = Duration::from_secs(10);
        let mut next_result = || match timer.receive(&mut results, Instant::now() + limit).unwrap()
        {
            Command::Computed(request_id, result) => (request_id, result.is_ok()),
            _ => panic!("the jobs send only their results"),
        };
        let completion = || {
            let body = Body::StopSessionResp(StopSessionResponse {});
            Ok(Box::new(|_: &mut dyn PlatformBackend| Ok(body)) as Completion)
        };
        let (hanging, engine) = HangingCall::new();
        let hangs = move |_| {
            hanging.wait();
            completion()
        };
        let now = Instant::now();
        let deadline = now + Duration::from_secs(10);
        jobs.add(1, deadline, Box::new(hangs)).unwrap();
        assert_eq!(advance(&mut jobs, now), []);
        engine.expect_call();
        let never = |_| panic!("the time of this job was over before its start");
        jobs.add(2, deadline, Box::new(never)).unwrap();

        assert_eq!(advance(&mut jobs, now + Duration::from_secs(9)), []);
        let exhausted = BackendError::resource_exhausted("").code;
        assert_eq!(advance(&mut jobs, deadline), [(2, exhausted)]);
        assert_eq!(advance(&mut jobs, deadline + grace), []);
        let unavailable = BackendError::unavailable("").code;
        let end = deadline + grace + Duration::from_millis(1);
        assert_eq!(advance(&mut jobs, end), [(1, unavailable)]);

        // The engine still hangs, and the next job has a thread of its own.
        let later = end + Duration::from_secs(10);
        jobs.add(3, later, Box::new(move |_| completion())).unwrap();
        assert_eq!(advance(&mut jobs, end), []);
        assert_eq!(next_result(), (3, true));
        assert!(jobs.ended(3));
        engine.answer();
        assert_eq!(next_result(), (1, true));
        assert!(!jobs.ended(1), "the request got its answer before");
    }

    fn update_policy_to(chord: &str) -> Body {
        Body::UpdatePolicy(UpdatePolicyRequest {
            panic_hotkey: chord.into(),
            ..Default::default()
        })
    }

    #[test]
    fn a_policy_with_an_unknown_stop_shortcut_is_refused() {
        let mut fake = FakeBackend::default();
        for (chord, is_valid) in [
            ("Ctrl+Alt+Escape", true),
            ("Ctrl+Shift+Escape", true),
            ("Ctrl+Alt+Shift+Escape", true),
            ("Escape", false),
        ] {
            match serve(&mut fake, update_policy_to(chord)) {
                Ok(Some(Body::UpdatePolicyResp(_))) => assert!(is_valid, "{chord}"),
                Err(error) => assert!(!is_valid && error.code == 3, "{chord}: {error:?}"),
                other => panic!("{other:?}"),
            }
        }
    }

    #[test]
    fn a_request_has_a_reply_and_a_one_way_message_has_none() {
        let start = |tab_id: &str| StartSessionRequest {
            tab_id: tab_id.into(),
            session_generation: 1,
            ..Default::default()
        };
        let overrides = Overrides::default();
        let calls = Arc::clone(&overrides.calls);
        let mut backend = TestBackend::new(StopSignal::new(), overrides);
        backend.start_session(start("tab-reply")).unwrap();
        let config = UpdateStreamConfigRequest {
            tab_id: "tab-reply".into(),
            session_generation: 1,
            ..Default::default()
        };
        let recording = || {
            Body::StartRecordingEncoder(StartRecordingEncoderRequest {
                tab_id: "tab-reply".into(),
                recording_id: "rec".into(),
                session_generation: 1,
                ..Default::default()
            })
        };
        let stop = || {
            Body::StopRecordingEncoder(StopRecordingEncoderRequest {
                tab_id: "tab-reply".into(),
                recording_id: "rec".into(),
            })
        };
        let mut reply = |body| serve(&mut backend, body).unwrap();
        assert!(matches!(
            reply(Body::UpdateStreamConfig(config)),
            Some(Body::UpdateStreamConfigResp(_))
        ));
        assert!(matches!(
            reply(recording()),
            Some(Body::StartRecordingEncoderResp(_))
        ));
        // The second stop finds no recording, and it succeeds also.
        for _ in 0..2 {
            assert!(matches!(
                reply(stop()),
                Some(Body::StopRecordingEncoderResp(_))
            ));
        }
        assert!(matches!(
            reply(Body::GetAvailability(GetAvailabilityRequest { request_screen_recording: false })),
            Some(Body::GetAvailabilityResp(reply)) if reply.availability.is_some()
        ));
        let end = EndTranscodeStreamRequest {
            stream_id: "browser-rec-1".into(),
        };
        assert!(reply(Body::EndTranscodeStream(end)).is_none());
        assert_eq!(*calls.ended_transcodes.lock().unwrap(), ["browser-rec-1"]);

        let refuses_recording = true;
        let mut backend = TestBackend::new(
            StopSignal::new(),
            Overrides {
                refuses_recording,
                ..Default::default()
            },
        );
        backend.start_session(start("tab-reply")).unwrap();
        assert!(serve(&mut backend, recording()).is_err());
    }

    #[test]
    fn a_page_of_decoded_frames_fits_an_envelope() {
        use crate::ipc::MAX_IPC_FRAME_BYTES;

        let page = |count: usize, bytes: usize| DecodeRecordingFramesResponse {
            frames: (0..count)
                .map(|index| MediaRecordedStill {
                    index: index as i32,
                    image: vec![0xAB; bytes],
                    ..Default::default()
                })
                .collect(),
        };
        let large = limit_decoded_page(page(30, 3 * 1024 * 1024));
        assert_eq!(large.frames.len(), 5);
        let small = limit_decoded_page(page(30, 1024));
        assert_eq!(small.frames.len(), 30);
        let one = limit_decoded_page(page(2, MAX_IPC_FRAME_BYTES));
        assert_eq!(one.frames.len(), 1, "a page makes progress");
        assert_eq!(limit_decoded_page(page(0, 0)), page(0, 0));
    }

    #[test]
    fn an_error_states_how_many_characters_arrived() {
        let stopped = BackendError::stopped().with_typed_characters(7);
        for (error, characters) in [(stopped, 7), (BackendError::not_found("gone"), 0)] {
            let Body::ErrorResp(reply) = error_body(error.clone()) else {
                panic!("the body is an error");
            };
            assert_eq!(reply.typed_characters, characters);
            assert_eq!(reply.message, error.message);
        }
    }
}

/// Serves a request completely on the thread of a test, for the tests of each backend.
#[cfg(test)]
pub(crate) mod samples {
    use super::*;
    use crate::proto::leapmux::computer_ipc::v1::{
        DecodeRecordingFramesRequest, ExecuteActionRequest, ExecuteActionResponse, InspectRequest,
        InspectResponse,
    };

    /// Returns the reply, or `None` for a one-way message.
    pub(crate) fn serve(
        backend: &mut dyn PlatformBackend,
        body: Body,
    ) -> Result<Option<Body>, BackendError> {
        let work = without_polls(|meanwhile| work(backend, body, meanwhile))?;
        match work {
            Work::Done(body) => Ok(body.map(|body| *body)),
            Work::Compute(job) | Work::Wait(job) => {
                let complete = job(Instant::now() + Duration::from_secs(60))?;
                complete(backend).map(Some)
            }
        }
    }

    /// Calls a function that waits, without a poll meanwhile.
    pub(crate) fn without_polls<R>(run: impl FnOnce(&mut Meanwhile<'_>) -> R) -> R {
        polled_each(Duration::from_secs(3600), run).0
    }

    /// Calls a function that waits, with a poll each time that `interval` passed. Returns also the
    /// events of the polls.
    pub(crate) fn polled_each<R>(
        interval: Duration,
        run: impl FnOnce(&mut Meanwhile<'_>) -> R,
    ) -> (R, Vec<BackendEvent>) {
        let (outputs, mut received) = channel::unbounded_channel();
        let mut polls = Polls {
            outputs,
            feedback: mpsc::channel().1,
            timer: Timer::new().unwrap(),
            shared: Arc::default(),
            interval,
            next: Instant::now() + interval,
        };
        let result = run(&mut Meanwhile::new(&mut polls));
        drop(polls);
        let mut events = Vec::new();
        while let Ok(outputs) = received.try_recv() {
            for output in outputs {
                match output {
                    Output::Events(more) => events.extend(more),
                    Output::Reply(..) => panic!("a poll gives no reply"),
                }
            }
        }
        (result, events)
    }

    /// The requests whose reply can wait for a job.
    pub(crate) trait Served {
        fn inspected(&mut self, request: InspectRequest) -> Result<InspectResponse, BackendError>;
        fn executed(
            &mut self,
            request: ExecuteActionRequest,
        ) -> Result<ExecuteActionResponse, BackendError>;
        fn decoded(
            &mut self,
            request: DecodeRecordingFramesRequest,
        ) -> Result<DecodeRecordingFramesResponse, BackendError>;
    }

    impl<B: PlatformBackend> Served for B {
        fn inspected(&mut self, request: InspectRequest) -> Result<InspectResponse, BackendError> {
            match serve(self, Body::Inspect(request))? {
                Some(Body::InspectResp(reply)) => Ok(reply),
                other => panic!("{other:?}"),
            }
        }

        fn executed(
            &mut self,
            request: ExecuteActionRequest,
        ) -> Result<ExecuteActionResponse, BackendError> {
            match serve(self, Body::ExecuteAction(request))? {
                Some(Body::ExecuteActionResp(reply)) => Ok(reply),
                other => panic!("{other:?}"),
            }
        }

        fn decoded(
            &mut self,
            request: DecodeRecordingFramesRequest,
        ) -> Result<DecodeRecordingFramesResponse, BackendError> {
            match serve(self, Body::DecodeRecordingFrames(request))? {
                Some(Body::DecodeRecordingFramesResp(page)) => Ok(page),
                other => panic!("{other:?}"),
            }
        }
    }
}
