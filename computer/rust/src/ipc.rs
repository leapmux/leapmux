//! Authenticated local IPC transport connecting `leapmux-computer-use` outbound to the Go Worker.
//!
//! - Framing: 4-byte big-endian length prefix followed by protobuf-encoded `IpcEnvelope`.
//! - Unix: connects to the Worker's mode-`0600` Unix domain socket and verifies the
//!   kernel-reported peer UID (`SO_PEERCRED` on Linux, `getpeereid` on macOS/BSD)
//!   matches `getuid()` before exchanging any bytes.
//! - Windows: connects to the Worker's SDDL-protected Named Pipe and verifies the
//!   server process token owner SID matches the current user SID before sending `CompanionHello`.
//! - Cancel safety: persistent `FrameReader` and `FrameWriter` preserve partial buffers
//!   across `tokio::select!` branches, guaranteeing zero dropped bytes.
//! - The transport makes no native call, because the backend has a thread of its own: see
//!   `runner.rs`. So nothing of the desktop delays the connection, and the transport reports the
//!   stop shortcut itself: see `Transport::stop`.

use std::collections::{BTreeMap, VecDeque};
use std::io;
use std::io::Write as _;
use std::time::Duration;

use prost::Message;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::time::{self, Instant};

use crate::backend::{BackendError, BackendEvent, STOP_SHORTCUT_PRESSED};
use crate::proto::leapmux::computer_ipc::v1::{
    ipc_envelope::Body, CompanionHello, IpcEnvelope, PersistWaylandRestoreTokenRequest,
    SessionAuthorityEvent,
};
use crate::proto::leapmux::v1::{
    inspect_computer_response::Result as InspectResult, ComputerBlockedReason, ComputerSessionMode,
};
use crate::runner::{envelope, error_body, Output, Outputs, Runner, WaitingReply};
use crate::session::loss_event;
use crate::stop::{StopPermit, StopSignal};

/// Maximum size of an encoded `IpcEnvelope` in each direction. `maxIPCFrameBytes` in
/// `backend/internal/worker/computer/manager.go` has the same value.
pub const MAX_IPC_FRAME_BYTES: usize = 32 * 1024 * 1024;

/// Maximum duration an active IPC write may stall before tearing down the connection.
pub const DEFAULT_WRITE_STALL_TIMEOUT: Duration = Duration::from_secs(5);

/// Pause new media once this many serialized frames await the Worker.
const OUTBOUND_PAUSE_THRESHOLD: usize = 32;

/// The version of LeapMux that this binary belongs to. `task build-computer` supplies it, and a
/// binary of plain `cargo` has the version of the crate.
pub const COMPANION_VERSION: &str = match option_env!("LEAPMUX_VERSION") {
    Some(version) => version,
    None => env!("CARGO_PKG_VERSION"),
};

/// An envelope above `MAX_IPC_FRAME_BYTES`, which the Worker would refuse.
#[derive(Debug)]
struct FrameTooLarge {
    bytes: usize,
}

impl std::fmt::Display for FrameTooLarge {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            f,
            "it has {} bytes, and an IPC message can have {MAX_IPC_FRAME_BYTES} bytes",
            self.bytes
        )
    }
}

/// Encodes one `IpcEnvelope` into its wire frame (`4-byte BE length || protobuf`).
fn encode_frame(env: &IpcEnvelope) -> Result<Vec<u8>, FrameTooLarge> {
    let bytes = env.encoded_len();
    if bytes > MAX_IPC_FRAME_BYTES {
        return Err(FrameTooLarge { bytes });
    }
    let mut frame = Vec::with_capacity(4 + bytes);
    frame.extend_from_slice(&(bytes as u32).to_be_bytes());
    env.encode(&mut frame)
        .expect("a Vec grows to the size of the envelope");
    Ok(frame)
}

/// Persistent cancel-safe frame reader that preserves partial header and payload bytes
/// across `tokio::select!` iterations.
struct FrameReader<R> {
    reader: R,
    buf: Vec<u8>,
}

impl<R: AsyncRead + Unpin> FrameReader<R> {
    fn new(reader: R) -> Self {
        Self {
            reader,
            buf: Vec::with_capacity(4096),
        }
    }

    fn try_decode_buffered(&mut self) -> io::Result<Option<IpcEnvelope>> {
        if self.buf.len() < 4 {
            return Ok(None);
        }
        let len = u32::from_be_bytes([self.buf[0], self.buf[1], self.buf[2], self.buf[3]]) as usize;
        if len == 0 || len > MAX_IPC_FRAME_BYTES {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                format!("invalid IPC frame length {len}"),
            ));
        }
        if self.buf.len() < 4 + len {
            return Ok(None);
        }
        let env = IpcEnvelope::decode(&self.buf[4..4 + len])
            .map_err(|err| io::Error::new(io::ErrorKind::InvalidData, err))?;
        self.buf.drain(..4 + len);
        Ok(Some(env))
    }

    /// Reads the next complete `IpcEnvelope` without losing buffered bytes if cancelled.
    /// Returns `Ok(None)` strictly on clean EOF with zero partial bytes buffered.
    async fn read_next(&mut self) -> io::Result<Option<IpcEnvelope>> {
        let mut scratch = [0_u8; 4096];
        loop {
            if let Some(env) = self.try_decode_buffered()? {
                return Ok(Some(env));
            }
            let n = self.reader.read(&mut scratch).await?;
            if n == 0 {
                if self.buf.is_empty() {
                    return Ok(None);
                }
                return Err(io::Error::new(
                    io::ErrorKind::UnexpectedEof,
                    format!(
                        "truncated IPC frame before EOF ({} trailing bytes)",
                        self.buf.len()
                    ),
                ));
            }
            self.buf.extend_from_slice(&scratch[..n]);
        }
    }
}

#[derive(Debug, PartialEq, Eq)]
enum FrameKind {
    Handshake,
    Authority,
    SessionPayload { tab_id: String, generation: u64 },
    Other,
}

impl FrameKind {
    /// Reports whether a loss of the authority of this session makes the frame wrong.
    fn belongs_to(&self, tab: &str, gen: u64) -> bool {
        matches!(self, Self::SessionPayload { tab_id, generation }
            if (tab.is_empty() || tab_id == tab) && (*generation == 0 || *generation == gen))
    }
}

struct QueuedFrame {
    bytes: Vec<u8>,
    kind: FrameKind,
    request_id: u64,
    /// Counts a reply until the Worker received it.
    _waiting: Option<WaitingReply>,
}

/// Persistent cancel-safe frame writer that advances partial writes in `tokio::select!`.
struct FrameWriter<W> {
    writer: W,
    active: Option<(QueuedFrame, usize)>,
    queue: VecDeque<QueuedFrame>,
    needs_flush: bool,
    stalled_since: Option<Instant>,
}

impl<W: AsyncWrite + Unpin> FrameWriter<W> {
    fn new(writer: W) -> Self {
        Self {
            writer,
            active: None,
            queue: VecDeque::new(),
            needs_flush: false,
            stalled_since: None,
        }
    }

    fn has_pending(&self) -> bool {
        self.active.is_some() || !self.queue.is_empty() || self.needs_flush
    }

    fn can_produce_media(&self) -> bool {
        self.queue.len() < OUTBOUND_PAUSE_THRESHOLD
    }

    fn enqueue(&mut self, env: &IpcEnvelope, kind: FrameKind) -> Result<(), FrameTooLarge> {
        self.enqueue_waiting(env, kind, None)
    }

    fn enqueue_waiting(
        &mut self,
        env: &IpcEnvelope,
        kind: FrameKind,
        waiting: Option<WaitingReply>,
    ) -> Result<(), FrameTooLarge> {
        let frame = QueuedFrame {
            bytes: encode_frame(env)?,
            kind,
            request_id: env.request_id,
            _waiting: waiting,
        };
        if frame.kind == FrameKind::Authority {
            if self.active.as_ref().is_some_and(|(active, offset)| {
                *offset == 0 && !matches!(active.kind, FrameKind::Handshake | FrameKind::Authority)
            }) {
                if let Some((active, _)) = self.active.take() {
                    self.queue.push_front(active);
                }
            }
            let prefix = self
                .queue
                .iter()
                .take_while(|queued| {
                    matches!(queued.kind, FrameKind::Handshake | FrameKind::Authority)
                })
                .count();
            self.queue.insert(prefix, frame);
        } else {
            self.queue.push_back(frame);
        }
        if self.stalled_since.is_none() {
            self.stalled_since = Some(Instant::now());
        }
        Ok(())
    }

    /// Queues a reply. One that is too large becomes an error for the same request, so that
    /// the connection and every other session continue.
    fn enqueue_reply(
        &mut self,
        reply: &IpcEnvelope,
        scope: FrameKind,
        waiting: Option<WaitingReply>,
    ) {
        let kind = if matches!(reply.body, Some(Body::ErrorResp(_))) {
            FrameKind::Other
        } else {
            scope
        };
        let Err(too_large) = self.enqueue_waiting(reply, kind, waiting) else {
            return;
        };
        let result = match &reply.body {
            Some(Body::InspectResp(reply)) => {
                reply.resp.as_ref().and_then(|reply| reply.result.as_ref())
            }
            _ => None,
        };
        let message = if matches!(result, Some(InspectResult::Screenshot(_))) {
            format!("The screenshot is too large: {too_large}. Use --jpeg for a smaller file")
        } else {
            format!("The reply is too large: {too_large}")
        };
        let error = error_body(BackendError::resource_exhausted(message));
        let error = envelope(reply.request_id, error);
        self.enqueue(&error, FrameKind::Other)
            .expect("an error reply is small");
    }

    /// Drops the waiting frames of a session that lost its authority, and returns the IDs of
    /// their requests.
    ///
    /// A frame that is partly on the wire stays, because its rest must follow. It shows the
    /// desktop from before the loss, and the event of the loss comes directly after it.
    fn invalidate(&mut self, tab_id: &str, generation: u64) -> Vec<u64> {
        let mut cancelled = Vec::new();
        let waiting = self
            .active
            .take_if(|(active, offset)| *offset == 0 && active.kind.belongs_to(tab_id, generation));
        if let Some((frame, _)) = waiting {
            if frame.request_id != 0 {
                cancelled.push(frame.request_id);
            }
        }
        self.queue.retain(|queued| {
            if !queued.kind.belongs_to(tab_id, generation) {
                return true;
            }
            if queued.request_id != 0 {
                cancelled.push(queued.request_id);
            }
            false
        });
        cancelled
    }

    /// Drives one cancel-safe partial write or flush step against the underlying `AsyncWrite`.
    async fn write_step(&mut self) -> io::Result<()> {
        if self.active.is_none() {
            if let Some(next) = self.queue.pop_front() {
                self.active = Some((next, 0));
            } else if self.needs_flush {
                self.writer.flush().await?;
                self.needs_flush = false;
                self.stalled_since = None;
                return Ok(());
            } else {
                self.stalled_since = None;
                return Ok(());
            }
        }
        if let Some((frame, offset)) = &mut self.active {
            let n = self.writer.write(&frame.bytes[*offset..]).await?;
            if n == 0 {
                return Err(io::Error::new(
                    io::ErrorKind::WriteZero,
                    "IPC write returned zero bytes",
                ));
            }
            *offset += n;
            self.stalled_since = Some(Instant::now());
            if *offset >= frame.bytes.len() {
                self.active = None;
                self.needs_flush = true;
            }
        }
        Ok(())
    }
}

#[cfg(unix)]
pub(crate) fn require_peer_uid(peer_uid: u32, our_uid: u32, endpoint: &str) -> io::Result<()> {
    if peer_uid != our_uid {
        return Err(io::Error::new(
            io::ErrorKind::PermissionDenied,
            format!(
                "refusing Worker socket at {endpoint}: answered by uid {peer_uid}, expected {our_uid}"
            ),
        ));
    }
    Ok(())
}

/// Verifies that a Windows Named Pipe server owner SID matches the current process user SID.
#[cfg(any(windows, test))]
pub(crate) fn require_peer_sid(peer_sid: &[u8], our_sid: &[u8], endpoint: &str) -> io::Result<()> {
    if peer_sid.is_empty() || our_sid.is_empty() || peer_sid != our_sid {
        return Err(io::Error::new(
            io::ErrorKind::PermissionDenied,
            format!(
                "refusing Worker Named Pipe at {endpoint}: server SID does not match current user"
            ),
        ));
    }
    Ok(())
}

#[cfg(all(unix, target_os = "linux"))]
fn socket_peer_uid(stream: &tokio::net::UnixStream) -> io::Result<u32> {
    use std::os::fd::AsRawFd;

    let mut cred = libc::ucred {
        pid: 0,
        uid: 0,
        gid: 0,
    };
    let mut len = std::mem::size_of::<libc::ucred>() as libc::socklen_t;
    // SAFETY: `cred` and `len` are live, correctly sized, and only written by the kernel.
    let rc = unsafe {
        libc::getsockopt(
            stream.as_raw_fd(),
            libc::SOL_SOCKET,
            libc::SO_PEERCRED,
            std::ptr::from_mut(&mut cred).cast::<libc::c_void>(),
            &raw mut len,
        )
    };
    if rc != 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(cred.uid)
}

#[cfg(all(unix, not(target_os = "linux")))]
fn socket_peer_uid(stream: &tokio::net::UnixStream) -> io::Result<u32> {
    use std::os::fd::AsRawFd;

    let mut uid: libc::uid_t = 0;
    let mut gid: libc::gid_t = 0;
    // SAFETY: `uid` and `gid` are valid stack pointers for `getpeereid`.
    let rc = unsafe { libc::getpeereid(stream.as_raw_fd(), &raw mut uid, &raw mut gid) };
    if rc != 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(uid)
}

/// Connects outbound to the Worker's local IPC endpoint, verifies peer identity,
/// and serves requests until EOF or shutdown.
///
/// # Errors
/// Returns an `io::Error` if connecting, peer verification, or IPC I/O fails.
#[cfg(unix)]
pub async fn connect_and_serve(endpoint: &str, runner: Runner) -> io::Result<()> {
    let stream = tokio::net::UnixStream::connect(endpoint).await?;
    let peer_uid = socket_peer_uid(&stream)?;
    // SAFETY: `getuid` takes no arguments and always succeeds.
    let our_uid = unsafe { libc::getuid() };
    require_peer_uid(peer_uid, our_uid, endpoint)?;
    serve_stream(stream, runner, ServeConfig::default()).await
}

#[cfg(windows)]
fn read_process_user_sid(
    process_handle: windows_sys::Win32::Foundation::HANDLE,
) -> io::Result<Vec<u8>> {
    use windows_sys::Win32::Foundation::{CloseHandle, HANDLE};
    use windows_sys::Win32::Security::{
        GetLengthSid, GetTokenInformation, TokenUser, TOKEN_QUERY, TOKEN_USER,
    };
    use windows_sys::Win32::System::Threading::OpenProcessToken;

    let mut token: HANDLE = std::ptr::null_mut();
    // SAFETY: `process_handle` is a valid process handle and `token` is a valid out-pointer.
    let ok = unsafe { OpenProcessToken(process_handle, TOKEN_QUERY, &raw mut token) };
    if ok == 0 {
        return Err(io::Error::last_os_error());
    }
    let mut needed = 0_u32;
    // SAFETY: First call queries required buffer size for `TokenUser`.
    let _ =
        unsafe { GetTokenInformation(token, TokenUser, std::ptr::null_mut(), 0, &raw mut needed) };
    if needed == 0 {
        // SAFETY: `token` was opened by `OpenProcessToken`.
        unsafe { CloseHandle(token) };
        return Err(io::Error::last_os_error());
    }
    let mut buf = vec![0_u8; needed as usize];
    // SAFETY: `buf` is sized to `needed` bytes as returned by `GetTokenInformation`.
    let ok = unsafe {
        GetTokenInformation(
            token,
            TokenUser,
            buf.as_mut_ptr().cast::<std::ffi::c_void>(),
            needed,
            &raw mut needed,
        )
    };
    // SAFETY: `token` is owned by this function.
    unsafe { CloseHandle(token) };
    if ok == 0 {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: `GetTokenInformation(TokenUser)` initializes a `TOKEN_USER` header at offset 0 of `buf`.
    let user = unsafe { std::ptr::read_unaligned(buf.as_ptr().cast::<TOKEN_USER>()) };
    let sid_ptr = user.User.Sid;
    if sid_ptr.is_null() {
        return Err(io::Error::new(
            io::ErrorKind::PermissionDenied,
            "missing token user SID",
        ));
    }
    // SAFETY: `sid_ptr` is a valid SID pointer inside `buf`.
    let sid_len = unsafe { GetLengthSid(sid_ptr) } as usize;
    // SAFETY: `sid_ptr` points to `sid_len` readable bytes inside `buf`.
    let sid_slice = unsafe { std::slice::from_raw_parts(sid_ptr.cast::<u8>(), sid_len) };
    Ok(sid_slice.to_vec())
}

#[cfg(windows)]
fn verify_named_pipe_server_owner(
    client: &tokio::net::windows::named_pipe::NamedPipeClient,
    endpoint: &str,
) -> io::Result<()> {
    use std::os::windows::io::AsRawHandle;
    use windows_sys::Win32::Foundation::CloseHandle;
    use windows_sys::Win32::System::Pipes::GetNamedPipeServerProcessId;
    use windows_sys::Win32::System::Threading::{
        GetCurrentProcess, OpenProcess, PROCESS_QUERY_LIMITED_INFORMATION,
    };

    let mut server_pid = 0_u32;
    // SAFETY: `client.as_raw_handle()` is an open Named Pipe handle; `server_pid` is a valid out-pointer.
    let ok = unsafe { GetNamedPipeServerProcessId(client.as_raw_handle(), &raw mut server_pid) };
    if ok == 0 || server_pid == 0 {
        return Err(io::Error::new(
            io::ErrorKind::PermissionDenied,
            format!("refusing Worker Named Pipe at {endpoint}: failed to query server PID"),
        ));
    }
    // SAFETY: Opens server process with minimal read-only query privilege.
    let server_proc = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, server_pid) };
    if server_proc.is_null() {
        return Err(io::Error::new(
            io::ErrorKind::PermissionDenied,
            format!("refusing Worker Named Pipe at {endpoint}: unable to inspect server process {server_pid}"),
        ));
    }
    let peer_sid = read_process_user_sid(server_proc);
    // SAFETY: `server_proc` was returned by `OpenProcess`.
    unsafe { CloseHandle(server_proc) };
    let peer_sid = peer_sid?;
    // SAFETY: `GetCurrentProcess` returns a pseudo-handle that must not be closed.
    let our_sid = read_process_user_sid(unsafe { GetCurrentProcess() })?;
    require_peer_sid(&peer_sid, &our_sid, endpoint)
}

/// Connects outbound to the Worker's SDDL-protected Windows Named Pipe, verifies the server
/// process owner SID matches the current user before sending `CompanionHello`, and serves requests.
///
/// # Errors
/// Returns an `io::Error` if opening the pipe, peer SID verification, or IPC I/O fails.
#[cfg(windows)]
pub async fn connect_and_serve(endpoint: &str, runner: Runner) -> io::Result<()> {
    let client = tokio::net::windows::named_pipe::ClientOptions::new().open(endpoint)?;
    verify_named_pipe_server_owner(&client, endpoint)?;
    serve_stream(client, runner, ServeConfig::default()).await
}

/// The time limits of the transport.
#[derive(Clone, Copy, Debug)]
pub struct ServeConfig {
    pub write_stall_timeout: Duration,
}

impl Default for ServeConfig {
    fn default() -> Self {
        Self {
            write_stall_timeout: DEFAULT_WRITE_STALL_TIMEOUT,
        }
    }
}

/// Runs the IPC handshake and bidirectional request/event loop over any `AsyncRead + AsyncWrite`.
///
/// # Errors
/// Returns an `io::Error` if reading, writing, or framing fails, if writes stall past timeout, or if
/// the backend thread ends.
pub async fn serve_stream<S>(stream: S, mut runner: Runner, config: ServeConfig) -> io::Result<()>
where
    S: AsyncRead + AsyncWrite + Unpin,
{
    let (read_half, write_half) = tokio::io::split(stream);
    let mut reader = FrameReader::new(read_half);
    let mut transport = Transport::new(write_half, runner.stop.clone());
    let hello = CompanionHello {
        version: COMPANION_VERSION.into(),
        availability: Some(runner.availability.clone()),
    };
    transport
        .writer
        .enqueue(
            &envelope(0, Body::CompanionHello(hello)),
            FrameKind::Handshake,
        )
        .expect("the handshake is small");
    let mut presses = runner.stop.subscribe();

    loop {
        let writer = &mut transport.writer;
        runner.permit_media(writer.can_produce_media());
        let stall_deadline = writer
            .stalled_since
            .map(|since| since + config.write_stall_timeout);
        tokio::select! {
            biased;
            _ = presses.changed() => transport.stop(),
            outputs = runner.outputs.recv() => {
                let Some(outputs) = outputs else {
                    return Err(io::Error::other("the backend thread ended"));
                };
                transport.send(outputs);
            }
            write_res = writer.write_step(), if writer.has_pending() => {
                write_res?;
            }
            () = time::sleep_until(stall_deadline.unwrap_or_else(Instant::now)),
                if stall_deadline.is_some() => {
                return Err(io::Error::new(
                    io::ErrorKind::TimedOut,
                    "IPC outbound write stalled past timeout",
                ));
            }
            // Always read. A stop, a release of held inputs or a start of Private Entry must
            // not wait for a Worker that takes the queued media slowly.
            incoming = reader.read_next() => {
                let Some(env) = incoming? else {
                    return Ok(());
                };
                if transport.accept_request(&env) {
                    runner.request(env);
                }
            }
        }
    }
}

/// The queue to the Worker, and what the transport knows about the work of the backend thread.
struct Transport<W> {
    writer: FrameWriter<W>,
    stop: StopSignal,
    /// Each request without a reply. A reply whose request is not here never leaves.
    requests: BTreeMap<u64, PendingRequest>,
    /// The sessions on the desktop of the user, which the stop shortcut ends.
    physical: BTreeMap<String, PhysicalSession>,
    /// The generation of each session whose loss `stop` reported, until the backend reports it also.
    /// Everything that the backend captured before that comes too late.
    reported: BTreeMap<String, u64>,
    companion_request_id: u64,
}

struct PendingRequest {
    scope: FrameKind,
    /// The tab of a start, and whether the session controls the desktop of the user.
    start: Option<(String, bool)>,
}

struct PhysicalSession {
    generation: u64,
    permit: StopPermit,
}

impl<W: AsyncWrite + Unpin> Transport<W> {
    fn new(writer: W, stop: StopSignal) -> Self {
        Self {
            writer: FrameWriter::new(writer),
            stop,
            requests: BTreeMap::new(),
            physical: BTreeMap::new(),
            reported: BTreeMap::new(),
            companion_request_id: 0,
        }
    }

    /// Notes a request for the backend thread. Returns false for one that `stop` answers: the session
    /// ended, and the backend thread can still wait for an application that hangs.
    fn accept_request(&mut self, request: &IpcEnvelope) -> bool {
        let start = match &request.body {
            Some(Body::StartSession(start)) => {
                let is_physical = start.mode == ComputerSessionMode::Physical as i32;
                Some((start.tab_id.clone(), is_physical))
            }
            Some(Body::StopSession(stop)) => {
                // Its end needs no report.
                self.physical.remove(&stop.tab_id);
                None
            }
            _ => None,
        };
        if request.request_id == 0 {
            return true;
        }
        let scope = request_payload_scope(request.body.as_ref());
        if let FrameKind::SessionPayload { tab_id, generation } = &scope {
            if self.reported.get(tab_id) == Some(generation) {
                let reply = envelope(request.request_id, error_body(BackendError::stopped()));
                self.writer.enqueue_reply(&reply, FrameKind::Other, None);
                return false;
            }
        }
        let pending = PendingRequest { scope, start };
        self.requests.insert(request.request_id, pending);
        true
    }

    /// Reports the pause of each session that the stop shortcut ended, before the backend thread does.
    /// That thread can wait for an application that hangs.
    fn stop(&mut self) {
        let physical = &mut self.physical;
        let stopped: Vec<_> = physical
            .extract_if(.., |_, session| session.permit.is_stopped())
            .collect();
        for (tab_id, session) in stopped {
            let reason = ComputerBlockedReason::LocalKillSwitch;
            let loss = loss_event(&tab_id, session.generation, reason, STOP_SHORTCUT_PRESSED);
            self.cancel_payload(&loss);
            self.send_event(BackendEvent::SessionAuthority(loss), FrameKind::Authority);
            self.reported.insert(tab_id, session.generation);
        }
    }

    /// Queues what the backend thread gave.
    fn send(&mut self, outputs: Outputs) {
        for output in outputs {
            match output {
                Output::Reply(reply, waiting) => self.send_reply(&reply, waiting),
                Output::Events(events) => self.send_events(events),
            }
        }
    }

    fn send_reply(&mut self, reply: &IpcEnvelope, waiting: WaitingReply) {
        // A loss of the authority answered the request already.
        let Some(request) = self.requests.remove(&reply.request_id) else {
            return;
        };
        if let (Some((tab_id, is_physical)), Some(Body::StartSessionResp(started))) =
            (request.start, &reply.body)
        {
            self.reported.remove(&tab_id);
            self.physical.remove(&tab_id);
            if is_physical {
                // The permit of the backend is older. So when a press came between the two, only the
                // backend reports the pause.
                let session = PhysicalSession {
                    generation: started.session_generation,
                    permit: self.stop.permit(),
                };
                self.physical.insert(tab_id, session);
            }
        }
        self.writer
            .enqueue_reply(reply, request.scope, Some(waiting));
    }

    fn send_events(&mut self, events: Vec<BackendEvent>) {
        let mut lost = Vec::new();
        for event in &events {
            if let BackendEvent::SessionAuthority(event) = event {
                if !event.authority_available {
                    self.cancel_payload(event);
                    lost.push((event.tab_id.clone(), event.session_generation));
                }
            }
        }
        for event in events {
            let kind = if let Some((tab_id, generation)) = event.ends_with_authority_of() {
                if self.reported.get(tab_id) == Some(&generation)
                    || lost
                        .iter()
                        .any(|(tab, gen)| (tab.is_empty() || tab == tab_id) && *gen == generation)
                {
                    continue;
                }
                FrameKind::SessionPayload {
                    tab_id: tab_id.into(),
                    generation,
                }
            } else if let BackendEvent::SessionAuthority(event) = &event {
                let is_loss = !event.authority_available;
                if is_loss && self.reported.get(&event.tab_id) == Some(&event.session_generation) {
                    // `stop` reported it already. The next loss of this session follows the return of
                    // its desktop, and it is news.
                    self.reported.remove(&event.tab_id);
                    continue;
                }
                if is_loss {
                    self.physical.remove(&event.tab_id);
                }
                FrameKind::Authority
            } else {
                FrameKind::Other
            };
            self.send_event(event, kind);
        }
    }

    fn send_event(&mut self, event: BackendEvent, kind: FrameKind) {
        let mut envelope = event_to_envelope(event);
        if matches!(envelope.body, Some(Body::PersistWaylandRestoreToken(_))) {
            self.companion_request_id += 1;
            envelope.request_id = self.companion_request_id;
        }
        if let Err(too_large) = self.writer.enqueue(&envelope, kind) {
            // The Worker ends the connection of every session for such a message.
            let _ = writeln!(
                io::stderr(),
                "leapmux-computer-use: dropped a media message: {too_large}"
            );
        }
    }

    /// Drops each frame that shows the desktop of a session that lost its authority. Each of its
    /// requests gets the reason at once, also one that the backend thread still serves.
    fn cancel_payload(&mut self, loss: &SessionAuthorityEvent) {
        let (tab_id, generation) = (&loss.tab_id, loss.session_generation);
        let mut cancelled = self.writer.invalidate(tab_id, generation);
        let served = self.requests.extract_if(.., |_, request| {
            request.scope.belongs_to(tab_id, generation)
        });
        cancelled.extend(served.map(|(request_id, _)| request_id));
        for request_id in cancelled {
            let error = BackendError::protected_state(loss.reason(), loss.message.clone());
            let reply = envelope(request_id, error_body(error));
            self.writer.enqueue_reply(&reply, FrameKind::Other, None);
        }
    }
}

/// Returns the scope of the reply to a request. A loss of authority replaces a reply of
/// `SessionPayload` with an error.
///
/// Only a reply that shows the desktop belongs to the session. A start and an action had their
/// effect, so the Worker must learn it, also after the event of the loss.
fn request_payload_scope(body: Option<&Body>) -> FrameKind {
    let (tab_id, generation) = match body {
        Some(Body::Inspect(req)) => (&req.tab_id, req.session_generation),
        Some(Body::HitTest(req)) => (&req.tab_id, req.session_generation),
        _ => return FrameKind::Other,
    };
    FrameKind::SessionPayload {
        tab_id: tab_id.clone(),
        generation,
    }
}

fn event_to_envelope(event: BackendEvent) -> IpcEnvelope {
    let body = match event {
        BackendEvent::MediaPacket(ev) => Body::MediaPacket(ev),
        BackendEvent::RecordingChunk(ev) => Body::RecordingMediaChunk(ev),
        BackendEvent::SessionAuthority(ev) => Body::SessionAuthorityEvent(ev),
        BackendEvent::Interruption(ev) => Body::SessionInterruptionEvent(ev),
        BackendEvent::PersistWaylandRestoreToken(token) => {
            Body::PersistWaylandRestoreToken(PersistWaylandRestoreTokenRequest {
                restore_token: token,
            })
        }
    };
    envelope(0, body)
}

#[cfg(test)]
mod tests {
    use std::pin::Pin;
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::Arc;
    use std::task::{Context, Poll};

    use super::*;
    use crate::inspect::samples as queries;
    use crate::platform::action::samples::{self, at};
    use crate::proto::leapmux::computer_ipc::v1::{
        DecodeRecordingFramesRequest, ExecuteActionRequest, GetAvailabilityRequest, InspectRequest,
        InspectResponse, MediaFeedbackPush, MediaPacketEvent, StartRecordingEncoderRequest,
        StartSessionRequest, StopRecordingEncoderRequest, StopSessionRequest, UpdateOverlayRequest,
        UpdateStreamConfigRequest, WorkerHelloAck,
    };
    use crate::proto::leapmux::v1::{
        computer_action, ComputerAction, ComputerBlockedReason, MediaStreamConfig, RpcErrorReason,
    };
    use crate::runner::{RunnerConfig, MAX_WAITING_REPLY_BYTES};
    use crate::test_backend::{
        screenshot_reply, still_patch_of_size, Calls, HangingCall, Overrides, TestBackend,
    };

    /// Writes one envelope as the Worker does.
    async fn write_envelope<W: AsyncWrite + Unpin>(
        writer: &mut W,
        env: &IpcEnvelope,
    ) -> io::Result<()> {
        let frame = encode_frame(env).expect("the envelope of a test is small");
        writer.write_all(&frame).await?;
        writer.flush().await
    }

    /// Reads one envelope as the Worker does. `None` is the end at a frame boundary.
    async fn read_envelope<R: AsyncRead + Unpin>(
        reader: &mut R,
    ) -> io::Result<Option<IpcEnvelope>> {
        let mut len_buf = [0_u8; 4];
        if reader.read(&mut len_buf[..1]).await? == 0 {
            return Ok(None);
        }
        reader.read_exact(&mut len_buf[1..]).await?;
        let mut payload = vec![0_u8; u32::from_be_bytes(len_buf) as usize];
        reader.read_exact(&mut payload).await?;
        let env = IpcEnvelope::decode(payload.as_slice())
            .map_err(|err| io::Error::new(io::ErrorKind::InvalidData, err))?;
        Ok(Some(env))
    }

    fn request(request_id: u64, body: Body) -> IpcEnvelope {
        IpcEnvelope {
            request_id,
            body: Some(body),
        }
    }

    fn inspection(tab_id: &str, session_generation: u64, query: &str) -> Body {
        Body::Inspect(InspectRequest {
            tab_id: tab_id.into(),
            session_generation,
            req: Some(queries::request(queries::query(query, "", false))),
        })
    }

    fn screenshot_request(request_id: u64) -> IpcEnvelope {
        request(request_id, inspection("tab-large", 1, "screenshot"))
    }

    fn start_of(tab_id: &str, session_generation: u64) -> StartSessionRequest {
        StartSessionRequest {
            tab_id: tab_id.into(),
            session_generation,
            mode: ComputerSessionMode::Physical as i32,
            ..Default::default()
        }
    }

    fn action_of(tab_id: &str, session_generation: u64, action: ComputerAction) -> Body {
        Body::ExecuteAction(ExecuteActionRequest {
            tab_id: tab_id.into(),
            session_generation,
            action: Some(action),
            ..Default::default()
        })
    }

    /// Reads envelopes until the reply to `request_id` arrives.
    async fn read_reply<R: AsyncRead + Unpin>(reader: &mut R, request_id: u64) -> Body {
        loop {
            let envelope = read_envelope(reader)
                .await
                .expect("the connection stays open")
                .expect("the companion replies");
            if envelope.request_id == request_id {
                return envelope.body.expect("the reply has a body");
            }
        }
    }

    /// Runs a test of the serve loop.
    ///
    /// A defect of the loop can keep a thread for ever, and no timer of the same runtime then ends the
    /// test.
    fn run_serve_test(test: impl std::future::Future<Output = ()> + Send + 'static) {
        crate::test_limit::run_with_limit(|| {
            tokio::runtime::Builder::new_multi_thread()
                .worker_threads(2)
                .enable_all()
                .build()
                .unwrap()
                .block_on(test);
        });
    }

    #[test]
    fn only_a_reply_that_shows_the_desktop_belongs_to_the_session() {
        let hit_test = request(
            1,
            Body::HitTest(crate::proto::leapmux::computer_ipc::v1::HitTestRequest {
                tab_id: "tab-large".into(),
                session_generation: 1,
                ..Default::default()
            }),
        );
        for shows_desktop in [screenshot_request(1), hit_test] {
            let scope = request_payload_scope(shows_desktop.body.as_ref());
            assert!(
                matches!(&scope, FrameKind::SessionPayload { tab_id, generation: 1 }
                    if tab_id == "tab-large"),
                "{shows_desktop:?}"
            );
        }
        for body in [
            Body::StartSession(StartSessionRequest::default()),
            Body::ExecuteAction(ExecuteActionRequest::default()),
        ] {
            assert_eq!(request_payload_scope(Some(&body)), FrameKind::Other);
        }
    }

    #[tokio::test]
    async fn only_the_error_for_a_large_screenshot_offers_a_smaller_image() {
        let (tx, mut rx) = tokio::io::duplex(4096);
        let mut writer = FrameWriter::new(tx);
        let clipboard = InspectResult::Clipboard("x".repeat(MAX_IPC_FRAME_BYTES + 1));
        let text = crate::inspect::reply(1, clipboard);
        let image = screenshot_reply(vec![0xAB; MAX_IPC_FRAME_BYTES + 1]);
        for (reply, offers_jpeg) in [(text, false), (image, true)] {
            let reply = request(9, Body::InspectResp(reply));
            writer.enqueue_reply(&reply, FrameKind::Other, None);
            writer.write_step().await.unwrap();
            let error = read_envelope(&mut rx).await.unwrap().unwrap();
            assert_eq!(error.request_id, 9);
            let Some(Body::ErrorResp(error)) = error.body else {
                panic!("expected an error for the oversized reply");
            };
            assert_eq!(error.code, 8);
            assert_eq!(
                error.message.contains("--jpeg"),
                offers_jpeg,
                "{}",
                error.message
            );
        }
    }

    #[tokio::test]
    async fn an_oversized_event_is_dropped_and_the_connection_stays_open() {
        let mut transport = Transport::new(tokio::io::sink(), StopSignal::new());
        transport.send_events(vec![
            still_patch_of_size(MAX_IPC_FRAME_BYTES),
            still_patch_of_size(1),
        ]);
        assert_eq!(transport.writer.queue.len(), 1);
    }

    struct FailingWriteStream;

    impl AsyncRead for FailingWriteStream {
        fn poll_read(
            self: Pin<&mut Self>,
            _cx: &mut Context<'_>,
            _buf: &mut tokio::io::ReadBuf<'_>,
        ) -> Poll<io::Result<()>> {
            Poll::Pending
        }
    }

    impl AsyncWrite for FailingWriteStream {
        fn poll_write(
            self: Pin<&mut Self>,
            _cx: &mut Context<'_>,
            _buf: &[u8],
        ) -> Poll<io::Result<usize>> {
            Poll::Ready(Err(io::Error::new(
                io::ErrorKind::BrokenPipe,
                "injected write failure",
            )))
        }
        fn poll_flush(self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<io::Result<()>> {
            Poll::Ready(Ok(()))
        }
        fn poll_shutdown(self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<io::Result<()>> {
            Poll::Ready(Ok(()))
        }
    }

    #[tokio::test]
    async fn restore_token_event_is_a_companion_request() {
        let (tx, mut rx) = tokio::io::duplex(4096);
        let mut transport = Transport::new(tx, StopSignal::new());
        transport.send_events(vec![
            BackendEvent::PersistWaylandRestoreToken(String::new()),
            BackendEvent::PersistWaylandRestoreToken("rotated".into()),
        ]);
        transport.writer.write_step().await.unwrap();
        transport.writer.write_step().await.unwrap();
        let clear = read_envelope(&mut rx).await.unwrap().unwrap();
        let rotate = read_envelope(&mut rx).await.unwrap().unwrap();
        assert_ne!(clear.request_id, 0);
        assert_ne!(rotate.request_id, 0);
        assert_ne!(clear.request_id, rotate.request_id);
        assert!(
            matches!(clear.body, Some(Body::PersistWaylandRestoreToken(req)) if req.restore_token.is_empty())
        );
        assert!(
            matches!(rotate.body, Some(Body::PersistWaylandRestoreToken(req)) if req.restore_token == "rotated")
        );
    }

    #[tokio::test]
    async fn encoded_media_queue_preserves_dependencies() {
        let mut writer = FrameWriter::new(tokio::io::sink());
        for seq in 1..=OUTBOUND_PAUSE_THRESHOLD + 1 {
            writer
                .enqueue(
                    &IpcEnvelope {
                        request_id: seq as u64,
                        body: Some(Body::MediaPacket(MediaPacketEvent::default())),
                    },
                    FrameKind::Other,
                )
                .unwrap();
        }
        assert!(!writer.can_produce_media());
        assert_eq!(writer.queue.len(), OUTBOUND_PAUSE_THRESHOLD + 1);
        assert_eq!(writer.queue.front().unwrap().request_id, 1);
    }

    /// A media event of a session with the generation 9.
    fn media(tab_id: &str) -> BackendEvent {
        BackendEvent::MediaPacket(MediaPacketEvent {
            tab_id: tab_id.into(),
            session_generation: 9,
            ..Default::default()
        })
    }

    /// The loss of the authority of the same session.
    fn loss_of(tab_id: &str) -> BackendEvent {
        BackendEvent::SessionAuthority(
            crate::proto::leapmux::computer_ipc::v1::SessionAuthorityEvent {
                tab_id: tab_id.into(),
                session_generation: 9,
                ..Default::default()
            },
        )
    }

    #[tokio::test]
    async fn authority_loss_discards_queued_payloads_and_precedes_other_events() {
        let (tx, mut rx) = tokio::io::duplex(4096);
        let mut transport = Transport::new(tx, StopSignal::new());
        let session_payload = FrameKind::SessionPayload {
            tab_id: "locked".into(),
            generation: 9,
        };
        transport
            .writer
            .enqueue(
                &IpcEnvelope {
                    request_id: 12,
                    body: Some(Body::InspectResp(InspectResponse::default())),
                },
                session_payload,
            )
            .unwrap();
        transport.send_events(vec![media("locked"), media("other")]);
        transport.send_events(vec![media("locked"), loss_of("locked")]);
        for _ in 0..3 {
            transport.writer.write_step().await.unwrap();
        }
        assert!(transport.writer.queue.is_empty());
        let first = read_envelope(&mut rx).await.unwrap().unwrap();
        assert!(
            matches!(first.body, Some(Body::SessionAuthorityEvent(ev)) if ev.tab_id == "locked")
        );
        let second = read_envelope(&mut rx).await.unwrap().unwrap();
        assert!(matches!(second.body, Some(Body::MediaPacket(ev)) if ev.tab_id == "other"));
        let third = read_envelope(&mut rx).await.unwrap().unwrap();
        assert_eq!(third.request_id, 12);
        assert!(matches!(third.body, Some(Body::ErrorResp(_))));
    }

    /// An interruption of a session with the generation 9. An empty message ends it.
    fn interruption_of(tab_id: &str, message: &str) -> BackendEvent {
        BackendEvent::Interruption(
            crate::proto::leapmux::computer_ipc::v1::SessionInterruptionEvent {
                tab_id: tab_id.into(),
                session_generation: 9,
                message: message.into(),
            },
        )
    }

    #[test]
    fn an_interruption_keeps_its_place_and_drops_nothing() {
        let mut transport = Transport::new(tokio::io::sink(), StopSignal::new());
        let scope = FrameKind::SessionPayload {
            tab_id: "tab".into(),
            generation: 9,
        };
        let reply = request(12, Body::InspectResp(InspectResponse::default()));
        transport.writer.enqueue_reply(&reply, scope, None);
        let events = vec![
            media("tab"),
            interruption_of("tab", "sleeps"),
            interruption_of("tab", ""),
            media("tab"),
        ];
        transport.send_events(events);
        let sent: Vec<_> = transport
            .writer
            .queue
            .iter()
            .map(
                |frame| match IpcEnvelope::decode(&frame.bytes[4..]).unwrap().body {
                    Some(Body::InspectResp(_)) => "reply".into(),
                    Some(Body::MediaPacket(_)) => "media".into(),
                    Some(Body::SessionInterruptionEvent(event)) => {
                        assert_eq!(
                            (event.tab_id.as_str(), event.session_generation),
                            ("tab", 9)
                        );
                        format!("interruption {:?}", event.message)
                    }
                    other => panic!("{other:?}"),
                },
            )
            .collect();
        assert_eq!(
            sent,
            [
                "reply",
                "media",
                r#"interruption "sleeps""#,
                r#"interruption """#,
                "media"
            ]
        );
    }

    /// The Worker ends an interruption when the session pauses, so a begin that arrives after the
    /// loss would stay for ever.
    #[test]
    fn a_loss_of_authority_replaces_an_interruption_that_waits() {
        let mut transport = Transport::new(tokio::io::sink(), StopSignal::new());
        let waiting = vec![
            interruption_of("locked", "a"),
            interruption_of("other", "b"),
        ];
        transport.send_events(waiting);
        let same_batch = vec![interruption_of("locked", "c"), loss_of("locked")];
        transport.send_events(same_batch);
        let sent: Vec<_> = transport
            .writer
            .queue
            .iter()
            .map(
                |frame| match IpcEnvelope::decode(&frame.bytes[4..]).unwrap().body {
                    Some(Body::SessionAuthorityEvent(event)) => format!("loss {}", event.tab_id),
                    Some(Body::SessionInterruptionEvent(event)) => event.message,
                    other => panic!("{other:?}"),
                },
            )
            .collect();
        assert_eq!(sent, ["loss locked", "b"]);
    }

    #[tokio::test]
    async fn a_loss_of_authority_follows_the_frame_that_is_partly_on_the_wire() {
        /// Sends each waiting frame through a pipe of 3 bytes, and returns the envelopes.
        async fn deliver(
            mut transport: Transport<tokio::io::DuplexStream>,
            mut rx: tokio::io::DuplexStream,
        ) -> Vec<IpcEnvelope> {
            let write = async {
                while transport.writer.has_pending() {
                    transport
                        .writer
                        .write_step()
                        .await
                        .expect("the connection stays open");
                }
                drop(transport);
            };
            let read = async {
                let mut envelopes = Vec::new();
                while let Some(envelope) = read_envelope(&mut rx).await.unwrap() {
                    envelopes.push(envelope);
                }
                envelopes
            };
            tokio::join!(write, read).1
        }
        let tab_of = |envelope: &IpcEnvelope| match &envelope.body {
            Some(Body::MediaPacket(event)) => format!("media {}", event.tab_id),
            Some(Body::SessionAuthorityEvent(event)) => format!("loss {}", event.tab_id),
            Some(Body::InspectResp(_)) => format!("reply {}", envelope.request_id),
            other => panic!("{other:?}"),
        };

        let (tx, rx) = tokio::io::duplex(3);
        let mut transport = Transport::new(tx, StopSignal::new());
        let waiting = vec![media("locked"), media("locked"), media("other")];
        transport.send_events(waiting);
        transport.writer.write_step().await.unwrap();
        transport.send_events(vec![loss_of("locked")]);
        let delivered: Vec<_> = deliver(transport, rx).await.iter().map(tab_of).collect();
        assert_eq!(delivered, ["media locked", "loss locked", "media other"]);

        // The rest of a reply follows also, and its request gets no second reply.
        let (tx, rx) = tokio::io::duplex(3);
        let mut transport = Transport::new(tx, StopSignal::new());
        let scope = || FrameKind::SessionPayload {
            tab_id: "locked".into(),
            generation: 9,
        };
        let reply = |request_id| request(request_id, Body::InspectResp(InspectResponse::default()));
        transport.writer.enqueue_reply(&reply(12), scope(), None);
        transport.writer.write_step().await.unwrap();
        transport.writer.enqueue_reply(&reply(13), scope(), None);
        transport.send_events(vec![loss_of("locked")]);
        let delivered = deliver(transport, rx).await;
        assert_eq!(tab_of(&delivered[0]), "reply 12");
        assert_eq!(tab_of(&delivered[1]), "loss locked");
        assert!(
            matches!(
                &delivered[2..],
                [IpcEnvelope {
                    request_id: 13,
                    body: Some(Body::ErrorResp(_))
                }]
            ),
            "{delivered:?}"
        );
    }

    #[cfg(unix)]
    #[test]
    fn peer_uid_rejects_mismatched_user() {
        assert!(require_peer_uid(1000, 1000, "/tmp/test.sock").is_ok());
        let err = require_peer_uid(0, 1000, "/tmp/test.sock").unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::PermissionDenied);
    }

    #[test]
    fn peer_sid_rejects_mismatched_or_empty_sid() {
        let sid_a = [1, 5, 0, 0, 0, 0, 0, 5, 21, 0, 0, 0];
        let sid_b = [1, 5, 0, 0, 0, 0, 0, 5, 22, 0, 0, 0];
        assert!(require_peer_sid(&sid_a, &sid_a, r"\\.\pipe\leapmux").is_ok());
        assert_eq!(
            require_peer_sid(&sid_b, &sid_a, r"\\.\pipe\leapmux")
                .unwrap_err()
                .kind(),
            io::ErrorKind::PermissionDenied
        );
        assert_eq!(
            require_peer_sid(&[], &sid_a, r"\\.\pipe\leapmux")
                .unwrap_err()
                .kind(),
            io::ErrorKind::PermissionDenied
        );
    }

    #[tokio::test]
    async fn partial_header_eof_returns_error_not_clean_eof() {
        let (mut writer, reader) = tokio::io::duplex(64);
        writer.write_all(&[0x00, 0x02]).await.unwrap();
        drop(writer);
        let err = FrameReader::new(reader).read_next().await.unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::UnexpectedEof);

        let (writer, reader) = tokio::io::duplex(64);
        drop(writer);
        assert!(FrameReader::new(reader)
            .read_next()
            .await
            .unwrap()
            .is_none());
    }

    /// The companion of a test, which is its Worker.
    struct Companion {
        worker: tokio::io::DuplexStream,
        server: tokio::task::JoinHandle<io::Result<()>>,
        stop: StopSignal,
        calls: Arc<Calls>,
    }

    /// The limits and the size of the pipe of a companion.
    struct Setup {
        pipe_bytes: usize,
        runner: RunnerConfig,
        serve: ServeConfig,
    }

    impl Default for Setup {
        fn default() -> Self {
            Self {
                pipe_bytes: 64 * 1024,
                runner: RunnerConfig::default(),
                serve: ServeConfig::default(),
            }
        }
    }

    impl Companion {
        /// Starts a companion whose backend has the sessions `started`, and reads its first message.
        async fn with_sessions(
            setup: Setup,
            overrides: Overrides,
            started: Vec<StartSessionRequest>,
        ) -> Self {
            let mut companion = Self::start(setup, overrides, started).await;
            let hello = companion.receive().await;
            assert!(matches!(hello.body, Some(Body::CompanionHello(_))));
            companion
        }

        async fn with(overrides: Overrides) -> Self {
            Self::with_sessions(Setup::default(), overrides, Vec::new()).await
        }

        async fn start(
            setup: Setup,
            overrides: Overrides,
            started: Vec<StartSessionRequest>,
        ) -> Self {
            let calls = Arc::clone(&overrides.calls);
            let (worker, stream) = tokio::io::duplex(setup.pipe_bytes);
            let runner = runner_of(setup.runner, overrides, started).await;
            let stop = runner.stop.clone();
            let server = tokio::spawn(serve_stream(stream, runner, setup.serve));
            Self {
                worker,
                server,
                stop,
                calls,
            }
        }

        async fn send(&mut self, request_id: u64, body: Body) {
            write_envelope(&mut self.worker, &request(request_id, body))
                .await
                .expect("the companion reads");
        }

        async fn receive(&mut self) -> IpcEnvelope {
            read_envelope(&mut self.worker)
                .await
                .expect("the connection stays open")
                .expect("the companion sends")
        }

        async fn reply(&mut self, request_id: u64) -> Body {
            read_reply(&mut self.worker, request_id).await
        }

        /// Returns the reply to each request, in whatever order they arrive.
        async fn replies<const N: usize>(&mut self, request_ids: [u64; N]) -> [Body; N] {
            let mut replies = BTreeMap::new();
            while replies.len() < N {
                let envelope = self.receive().await;
                if request_ids.contains(&envelope.request_id) {
                    replies.insert(envelope.request_id, envelope.body.unwrap());
                }
            }
            request_ids.map(|request_id| replies.remove(&request_id).unwrap())
        }

        /// Serves a request, and returns its reply.
        async fn ask(&mut self, request_id: u64, body: Body) -> Body {
            self.send(request_id, body).await;
            self.reply(request_id).await
        }

        /// Starts a session with a viewer.
        async fn open(&mut self, request_id: u64, tab_id: &str, session_generation: u64) {
            let started = self
                .ask(
                    request_id,
                    Body::StartSession(start_of(tab_id, session_generation)),
                )
                .await;
            assert!(matches!(started, Body::StartSessionResp(_)), "{started:?}");
            self.send(0, viewer_of(tab_id, session_generation)).await;
        }

        /// Reads until the loss of a session arrives.
        async fn loss(&mut self, tab_id: &str) -> SessionAuthorityEvent {
            loop {
                if let Some(Body::SessionAuthorityEvent(event)) = self.receive().await.body {
                    assert_eq!(event.tab_id, tab_id);
                    assert!(!event.authority_available);
                    return event;
                }
            }
        }

        /// Ends the connection, and returns the result of the companion.
        async fn end(self) -> io::Result<()> {
            drop(self.worker);
            self.server.await.unwrap()
        }
    }

    async fn runner_of(
        config: RunnerConfig,
        overrides: Overrides,
        started: Vec<StartSessionRequest>,
    ) -> Runner {
        let create = move |stop| -> Box<dyn crate::backend::PlatformBackend> {
            let mut backend = TestBackend::new(stop, overrides);
            for request in started {
                use crate::backend::PlatformBackend as _;
                backend.inner.start_session(request).unwrap();
            }
            Box::new(backend)
        };
        Runner::start(create, config).await.unwrap()
    }

    fn viewer_of(tab_id: &str, session_generation: u64) -> Body {
        Body::UpdateStreamConfig(UpdateStreamConfigRequest {
            tab_id: tab_id.into(),
            session_generation,
            stream_config: Some(MediaStreamConfig {
                max_width: 640,
                max_height: 480,
                ..Default::default()
            }),
            ..Default::default()
        })
    }

    fn poll_each(poll_interval: Duration) -> Setup {
        Setup {
            runner: RunnerConfig {
                poll_interval,
                ..Default::default()
            },
            ..Default::default()
        }
    }

    const AVAILABILITY: Body = Body::GetAvailability(GetAvailabilityRequest {
        request_screen_recording: false,
    });

    fn is_stopped(body: &Body) -> bool {
        matches!(body, Body::ErrorResp(error)
            if error.reason() == RpcErrorReason::ComputerHostPaused
                && error.message == STOP_SHORTCUT_PRESSED)
    }

    #[test]
    fn a_panic_of_the_backend_ends_its_sessions_and_the_connection() {
        run_serve_test(async {
            let start = start_of("tab-large", 1);
            let overrides = Overrides {
                panics: true,
                ..Default::default()
            };
            let mut companion =
                Companion::with_sessions(Setup::default(), overrides, vec![start]).await;
            let read = inspection("tab-large", 1, "windows");
            companion.send(1, read).await;
            let ended = companion.server.await.unwrap().unwrap_err();
            assert_eq!(ended.to_string(), "the backend thread ended");
            assert_eq!(companion.calls.shutdowns.load(Ordering::SeqCst), 1);
            assert!(!companion.calls.left_a_session.load(Ordering::SeqCst));
        });
    }

    #[test]
    fn a_poll_that_hangs_delays_no_part_of_a_large_frame() {
        run_serve_test(async {
            const FRAME_BYTES: usize = 2 * 1024 * 1024;
            let (hanging_poll, system) = HangingCall::new();
            let setup = Setup {
                pipe_bytes: 8 * 1024,
                ..Default::default()
            };
            let overrides = Overrides {
                hanging_poll: Some(hanging_poll),
                first_poll_patch_bytes: FRAME_BYTES,
                ..Default::default()
            };
            let mut companion = Companion::with_sessions(setup, overrides, Vec::new()).await;
            system.expect_call();
            let packet = companion.receive().await;
            assert!(packet.encoded_len() > FRAME_BYTES);
            assert_eq!(companion.calls.polls.load(Ordering::SeqCst), 1);
            system.answer();
            drop(system);
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_backend_call_that_is_longer_than_the_write_limit_is_no_stall() {
        run_serve_test(async {
            const LIMIT: Duration = Duration::from_millis(50);
            let (hanging_inspection, application) = HangingCall::new();
            let setup = Setup {
                serve: ServeConfig {
                    write_stall_timeout: LIMIT,
                },
                ..Default::default()
            };
            let overrides = Overrides {
                hanging_inspection: Some(hanging_inspection),
                ..Default::default()
            };
            let start = start_of("tab-large", 1);
            let mut companion = Companion::with_sessions(setup, overrides, vec![start]).await;
            companion
                .send(1, inspection("tab-large", 1, "screenshot"))
                .await;
            application.expect_call();
            // The time alone must have no effect, so a slow host cannot fail this test.
            time::sleep(LIMIT * 3).await;
            application.answer();
            assert!(matches!(companion.reply(1).await, Body::InspectResp(_)));
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_stop_request_is_read_while_the_outgoing_queue_is_full() {
        run_serve_test(async {
            let setup = Setup {
                pipe_bytes: 4096,
                ..poll_each(Duration::from_millis(1))
            };
            let overrides = Overrides {
                emits_pictures: true,
                ..Default::default()
            };
            let mut companion = Companion::start(setup, overrides, Vec::new()).await;
            // The Worker reads nothing, so each picture stays in the queue.
            while !companion.calls.was_paused.load(Ordering::SeqCst) {
                time::sleep(Duration::from_millis(1)).await;
            }
            let stop = StopSessionRequest {
                tab_id: "tab-cadence".into(),
                session_generation: 1,
            };
            companion.send(7, Body::StopSession(stop)).await;
            while companion.calls.stops.load(Ordering::SeqCst) == 0 {
                time::sleep(Duration::from_millis(1)).await;
            }
            companion.server.abort();
        });
    }

    /// Each poll of a picture that is due gives one, and the Worker gets each of them in its order.
    #[test]
    fn each_picture_of_each_poll_reaches_a_worker_that_reads() {
        run_serve_test(async {
            let overrides = Overrides {
                emits_pictures: true,
                ..Default::default()
            };
            let mut companion = Companion::with(overrides).await;
            for expected in 1..=60 {
                let Some(Body::MediaPacket(event)) = companion.receive().await.body else {
                    panic!("each poll gives a picture and nothing else");
                };
                let Some(crate::proto::leapmux::v1::media_packet::Packet::Video(picture)) =
                    event.packet.and_then(|packet| packet.packet)
                else {
                    panic!("the packet holds a picture");
                };
                assert_eq!(picture.seq, expected);
            }
            assert!(!companion.calls.was_paused.load(Ordering::SeqCst));
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn an_oversized_reply_fails_only_its_own_request() {
        run_serve_test(async {
            let mut companion = Companion::with(Overrides {
                inspect_bytes: MAX_IPC_FRAME_BYTES + 1,
                ..Default::default()
            })
            .await;
            let Body::ErrorResp(error) = companion
                .ask(1, inspection("tab-large", 1, "screenshot"))
                .await
            else {
                panic!("expected an error for the oversized screenshot");
            };
            assert!(error.message.contains("--jpeg"), "{}", error.message);
            let stop = Body::StopSession(StopSessionRequest::default());
            assert!(matches!(
                companion.ask(2, stop).await,
                Body::StopSessionResp(_)
            ));
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_loss_of_authority_keeps_the_reply_of_a_start_and_of_an_action() {
        run_serve_test(async {
            let action = action_of("tab-lost", 1, samples::key("press", "Enter"));
            for (is_start, body) in [
                (true, Body::StartSession(start_of("tab-lost", 1))),
                (false, action),
            ] {
                let overrides = Overrides {
                    loses_desktop_during_requests: true,
                    ..Default::default()
                };
                let started = (!is_start).then(|| start_of("tab-lost", 1));
                let started = started.into_iter().collect();
                let mut companion =
                    Companion::with_sessions(Setup::default(), overrides, started).await;
                companion.send(1, body).await;
                let (mut reply, mut lost) = (None, None);
                while reply.is_none() || lost.is_none() {
                    let envelope = companion.receive().await;
                    match envelope.body.unwrap() {
                        Body::SessionAuthorityEvent(event) => lost = Some(event),
                        body if envelope.request_id == 1 => reply = Some(body),
                        other => panic!("{other:?}"),
                    }
                }
                let lost = lost.unwrap();
                assert!(!lost.authority_available);
                assert_eq!(
                    (lost.tab_id.as_str(), lost.session_generation),
                    ("tab-lost", 1)
                );
                match reply.unwrap() {
                    Body::StartSessionResp(reply) if is_start => {
                        assert_eq!(reply.session_generation, 1);
                    }
                    Body::ExecuteActionResp(_) if !is_start => {}
                    reply => panic!("{reply:?}"),
                }
                companion.end().await.unwrap();
            }
        });
    }

    #[test]
    fn a_recording_gets_its_last_pictures_before_the_reply_to_its_stop() {
        /// Starts a recording whose desktop changes once more, and returns what the Worker
        /// receives after the start, up to the reply to the stop.
        async fn stop_after_change(locks: bool, waiting_replies: u64) -> Vec<&'static str> {
            let overrides = Overrides {
                changes_after_recording_start: true,
                loses_desktop_during_requests: locks,
                ..Default::default()
            };
            // No poll runs after the first one, so only the stop itself can take the picture.
            let setup = Setup {
                pipe_bytes: 1024,
                ..poll_each(Duration::from_secs(3600))
            };
            let started = vec![start_of("tab-rec", 1)];
            let mut companion = Companion::with_sessions(setup, overrides, started).await;
            while companion.calls.polls.load(Ordering::SeqCst) == 0 {
                time::sleep(Duration::from_millis(1)).await;
            }
            let start = StartRecordingEncoderRequest {
                tab_id: "tab-rec".into(),
                recording_id: "rec".into(),
                session_generation: 1,
                ..Default::default()
            };
            companion.ask(1, Body::StartRecordingEncoder(start)).await;
            let first = companion.receive().await;
            assert!(matches!(first.body, Some(Body::RecordingMediaChunk(_))));

            for id in 0..waiting_replies {
                companion.send(100 + id, AVAILABILITY).await;
            }
            let stop = Body::StopRecordingEncoder(StopRecordingEncoderRequest {
                tab_id: "tab-rec".into(),
                recording_id: "rec".into(),
            });
            companion.send(2, stop).await;
            // The replies wait in the queue until the stop ran.
            while companion.calls.stops.load(Ordering::SeqCst) == 0 {
                time::sleep(Duration::from_millis(1)).await;
            }
            let mut received = Vec::new();
            while received.last() != Some(&"reply") {
                let envelope = companion.receive().await;
                received.push(match envelope.body {
                    Some(Body::GetAvailabilityResp(_)) => continue,
                    Some(Body::RecordingMediaChunk(chunk)) if chunk.recording_id == "rec" => {
                        "picture"
                    }
                    Some(Body::SessionAuthorityEvent(_)) => "loss",
                    Some(Body::StopRecordingEncoderResp(_)) if envelope.request_id == 2 => "reply",
                    other => panic!("{other:?}"),
                });
            }
            companion.end().await.unwrap();
            received
        }

        run_serve_test(async {
            // The picture of the change, and the one that the encoder holds until the stop.
            let complete = ["picture", "picture", "reply"];
            assert_eq!(stop_after_change(false, 0).await, complete);
            let many = OUTBOUND_PAUSE_THRESHOLD as u64 * 2;
            assert_eq!(stop_after_change(false, many).await, complete);
            // The desktop went away before the stop, so no later picture leaves.
            assert_eq!(stop_after_change(true, 0).await, ["loss", "reply"]);
        });
    }

    #[test]
    fn waiting_replies_refuse_only_requests_with_a_large_reply() {
        run_serve_test(async {
            let setup = Setup {
                pipe_bytes: 4096,
                ..Default::default()
            };
            let overrides = Overrides {
                inspect_bytes: MAX_WAITING_REPLY_BYTES / 2 + 1,
                ..Default::default()
            };
            let mut companion = Companion::with_sessions(setup, overrides, Vec::new()).await;
            // The Worker does not read, so both screenshots wait in the queue.
            for request_id in 1..=3 {
                companion
                    .send(request_id, inspection("tab-large", 1, "screenshot"))
                    .await;
            }
            let stop = Body::StopSession(StopSessionRequest::default());
            companion.send(4, stop).await;
            while companion.calls.stops.load(Ordering::SeqCst) == 0 {
                time::sleep(Duration::from_millis(1)).await;
            }
            for request_id in 1..=2 {
                assert!(matches!(
                    companion.reply(request_id).await,
                    Body::InspectResp(_)
                ));
            }
            assert!(matches!(
                companion.reply(3).await,
                Body::ErrorResp(error) if error.code == 8
            ));
            assert!(matches!(companion.reply(4).await, Body::StopSessionResp(_)));
            // The Worker has both of them now, so there is room again.
            let again = companion
                .ask(5, inspection("tab-large", 1, "screenshot"))
                .await;
            assert!(matches!(again, Body::InspectResp(_)));
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn duplex_ipc_completes_hello_and_session_roundtrip() {
        run_serve_test(async {
            let setup = Setup::default();
            let mut companion = Companion::start(setup, Overrides::default(), Vec::new()).await;
            let Some(Body::CompanionHello(hello)) = companion.receive().await.body else {
                panic!("expected CompanionHello");
            };
            assert_eq!(hello.version, COMPANION_VERSION);
            assert!(hello.availability.is_some());
            let ack = WorkerHelloAck {
                panic_hotkey: "Ctrl+Alt+Escape".into(),
                ..Default::default()
            };
            companion.send(0, Body::WorkerHelloAck(ack)).await;
            let start = Body::StartSession(start_of("tab-c1", 5));
            companion.send(42, start).await;
            let reply = companion.receive().await;
            assert_eq!(reply.request_id, 42);
            let Some(Body::StartSessionResp(started)) = reply.body else {
                panic!("expected StartSessionResp");
            };
            assert_eq!(started.session_generation, 5);
            assert_eq!(started.displays.len(), 2);
            companion.send(0, viewer_of("tab-c1", 5)).await;
            let packet = companion.receive().await;
            assert_eq!(packet.request_id, 0);
            assert!(matches!(packet.body, Some(Body::MediaPacket(_))));
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_frame_in_parts_keeps_the_framing() {
        run_serve_test(async {
            let overrides = Overrides::default();
            let calls = Arc::clone(&overrides.calls);
            let mut companion = Companion::with(overrides).await;
            let frame =
                encode_frame(&request(77, Body::StartSession(start_of("tab-frag", 2)))).unwrap();
            for part in [
                &frame[..2],
                &frame[2..4],
                &frame[4..frame.len() / 2],
                &frame[frame.len() / 2..],
            ] {
                companion.worker.write_all(part).await.unwrap();
                companion.worker.flush().await.unwrap();
                // The loop of the transport runs between two parts.
                let polls = calls.polls.load(Ordering::SeqCst);
                while calls.polls.load(Ordering::SeqCst) < polls + 2 {
                    time::sleep(Duration::from_millis(1)).await;
                }
            }
            assert!(matches!(
                companion.reply(77).await,
                Body::StartSessionResp(_)
            ));
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn shutdown_runs_on_read_error_write_error_and_cancellation() {
        run_serve_test(async {
            // 1. Read error (invalid 0-length frame) runs backend.shutdown().
            let mut companion = Companion::with(Overrides::default()).await;
            let calls = Arc::clone(&companion.calls);
            companion.worker.write_all(&[0, 0, 0, 0]).await.unwrap();
            assert!(companion.server.await.unwrap().is_err());
            assert_eq!(calls.shutdowns.load(Ordering::SeqCst), 1);

            // 2. Write error runs backend.shutdown().
            let overrides = Overrides::default();
            let calls = Arc::clone(&overrides.calls);
            let runner = runner_of(RunnerConfig::default(), overrides, Vec::new()).await;
            let result = serve_stream(FailingWriteStream, runner, ServeConfig::default()).await;
            assert_eq!(result.unwrap_err().kind(), io::ErrorKind::BrokenPipe);
            assert_eq!(calls.shutdowns.load(Ordering::SeqCst), 1);

            // 3. Future cancellation runs backend.shutdown().
            let companion = Companion::with(Overrides::default()).await;
            companion.server.abort();
            let _ = companion.server.await;
            assert_eq!(companion.calls.shutdowns.load(Ordering::SeqCst), 1);
        });
    }

    #[test]
    fn a_shutdown_signal_ends_the_sessions_and_their_held_inputs() {
        run_serve_test(async {
            let overrides = Overrides::default();
            let calls = Arc::clone(&overrides.calls);
            let (worker, stream) = tokio::io::duplex(64 * 1024);
            let runner = runner_of(RunnerConfig::default(), overrides, Vec::new()).await;
            let stop = runner.stop.clone();
            let (signal, signalled) = tokio::sync::oneshot::channel::<()>();
            let server = tokio::spawn(crate::serve_until(
                serve_stream(stream, runner, ServeConfig::default()),
                async { signalled.await.expect("the test sends the signal") },
            ));
            let mut companion = Companion {
                worker,
                server,
                stop,
                calls,
            };
            companion.open(1, "held", 1).await;
            let hold = action_of("held", 1, samples::key("key_down", "Shift"));
            let reply = companion.ask(2, hold).await;
            assert!(matches!(reply, Body::ExecuteActionResp(_)), "{reply:?}");
            signal.send(()).unwrap();
            companion.server.await.unwrap().unwrap();
            assert_eq!(companion.calls.shutdowns.load(Ordering::SeqCst), 1);
            assert!(!companion.calls.left_a_session.load(Ordering::SeqCst));
        });
    }

    #[test]
    fn a_blocked_write_ends_the_connection_and_not_the_polls() {
        run_serve_test(async {
            // The pipe is smaller than the first message, and the Worker never reads.
            let setup = |write_stall_timeout| Setup {
                pipe_bytes: 32,
                serve: ServeConfig {
                    write_stall_timeout,
                },
                ..Default::default()
            };
            let patient = setup(Duration::from_secs(3600));
            let companion = Companion::start(patient, Overrides::default(), Vec::new()).await;
            while companion.calls.polls.load(Ordering::SeqCst) < 10 {
                time::sleep(Duration::from_millis(1)).await;
            }
            companion.server.abort();

            let hasty = setup(Duration::from_millis(50));
            let companion = Companion::start(hasty, Overrides::default(), Vec::new()).await;
            let result = companion.server.await.unwrap();
            assert_eq!(result.unwrap_err().kind(), io::ErrorKind::TimedOut);
            assert_eq!(companion.calls.shutdowns.load(Ordering::SeqCst), 1);
        });
    }

    /// The backend thread waits for the read, so only the transport can report the stop.
    #[test]
    fn a_stop_overtakes_a_read_of_an_application_that_hangs() {
        run_serve_test(async {
            let (hanging_inspection, application) = HangingCall::new();
            let mut companion = Companion::with(Overrides {
                hanging_inspection: Some(hanging_inspection),
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "windows")).await;
            application.expect_call();
            // This request waits behind the read, and it gets the same answer.
            companion.send(3, inspection("tab", 1, "apps")).await;
            companion.stop.press();
            let lost = companion.loss("tab").await;
            assert_eq!(lost.reason(), ComputerBlockedReason::LocalKillSwitch);
            assert_eq!(lost.message, STOP_SHORTCUT_PRESSED);
            for request_id in [2, 3] {
                let reply = companion.reply(request_id).await;
                assert!(is_stopped(&reply), "{reply:?}");
            }
            application.answer();
            // Neither the late reply nor the pause of the backend itself reaches the Worker.
            companion.send(4, AVAILABILITY).await;
            let next = companion.receive().await;
            assert_eq!(next.request_id, 4, "{next:?}");
            companion.end().await.unwrap();
        });
    }

    /// The application hangs during a drag of a viewer.
    #[test]
    fn a_stop_releases_a_held_button_while_the_backend_waits() {
        run_serve_test(async {
            let (hanging_inspection, application) = HangingCall::new();
            let overrides = Overrides {
                hanging_inspection: Some(hanging_inspection),
                ..Default::default()
            };
            let mut companion = Companion::with(overrides).await;
            companion.open(1, "tab", 1).await;
            let press = action_of("tab", 1, samples::action("mouse_down", at(10.0, 10.0)));
            assert!(matches!(
                companion.ask(2, press).await,
                Body::ExecuteActionResp(_)
            ));
            companion.send(3, inspection("tab", 1, "windows")).await;
            application.expect_call();
            assert!(!companion.calls.input_is_up());
            companion.stop.press();
            while !companion.calls.input_is_up() {
                time::sleep(Duration::from_millis(1)).await;
            }
            application.answer();
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_recognition_stops_neither_the_video_nor_a_request_nor_the_stop() {
        run_serve_test(async {
            let (hanging_recognition, engine) = HangingCall::new();
            let mut companion = Companion::with(Overrides {
                hanging_recognition: Some(hanging_recognition),
                emits_pictures: true,
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "ocr")).await;
            engine.expect_call();
            for request_id in 3..6 {
                // Each of them waits also for some pictures of the other tab.
                companion.send(request_id, AVAILABILITY).await;
                let (mut pictures, mut is_answered) = (0, false);
                while pictures < 3 || !is_answered {
                    let next = companion.receive().await;
                    assert_ne!(next.request_id, 2, "the engine did not answer");
                    is_answered |= next.request_id == request_id;
                    if matches!(next.body, Some(Body::MediaPacket(event)) if event.tab_id == "tab-cadence")
                    {
                        pictures += 1;
                    }
                }
            }
            companion.stop.press();
            companion.loss("tab").await;
            let reply = companion.reply(2).await;
            assert!(is_stopped(&reply), "{reply:?}");
            engine.answer();
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_recognition_gives_its_text_only_to_the_same_session() {
        run_serve_test(async {
            let (hanging_recognition, engine) = HangingCall::new();
            let mut companion = Companion::with(Overrides {
                hanging_recognition: Some(hanging_recognition),
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "ocr")).await;
            engine.expect_call();
            engine.answer();
            let Body::InspectResp(reply) = companion.reply(2).await else {
                panic!("the text arrives without a change of the session");
            };
            assert!(format!("{reply:?}").contains("Run Tests"));

            // Private Entry begins meanwhile.
            companion.send(3, inspection("tab", 1, "ocr")).await;
            engine.expect_call();
            let private = UpdateOverlayRequest {
                tab_id: "tab".into(),
                session_generation: 1,
                private_entry: true,
                ..Default::default()
            };
            companion.send(0, Body::UpdateOverlay(private)).await;
            companion.ask(4, AVAILABILITY).await;
            engine.answer();
            let Body::ErrorResp(refused) = companion.reply(3).await else {
                panic!("no text of Private Entry leaves");
            };
            assert!(refused.message.contains("Private Entry"), "{refused:?}");

            // A new generation begins meanwhile.
            companion.open(5, "tab", 2).await;
            companion.send(6, inspection("tab", 2, "ocr")).await;
            engine.expect_call();
            companion.open(7, "tab", 3).await;
            engine.answer();
            let Body::ErrorResp(refused) = companion.reply(6).await else {
                panic!("the text belongs to an ended session");
            };
            assert_eq!(refused.reason(), RpcErrorReason::ComputerGenerationStale);
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_search_gives_the_time_back_to_the_video_and_to_the_stop() {
        run_serve_test(async {
            let is_answered = Arc::new(AtomicBool::new(false));
            let mut companion = Companion::with(Overrides {
                long_search: Some(Arc::clone(&is_answered)),
                emits_pictures: true,
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "snapshot")).await;
            companion.send(3, AVAILABILITY).await;
            for _ in 0..10 {
                let next = companion.receive().await;
                assert_eq!(next.request_id, 0, "the requests keep their order");
            }
            companion.stop.press();
            companion.loss("tab").await;
            assert!(is_stopped(&companion.reply(2).await));
            is_answered.store(true, Ordering::SeqCst);
            companion.reply(3).await;
            companion.end().await.unwrap();
        });
    }

    /// macOS delays some kinds of a wait by up to 128 ms in a process that the user does not look at. The
    /// video would then have 20 pictures in a second.
    #[test]
    fn the_backend_thread_polls_as_often_as_the_timer_of_the_transport() {
        run_serve_test(async {
            let interval = Duration::from_millis(16);
            let setup = poll_each(interval);
            let companion = Companion::with_sessions(setup, Overrides::default(), Vec::new()).await;
            let polls = || companion.calls.polls.load(Ordering::SeqCst);
            let before = polls();
            let started = Instant::now();
            // A loaded host delays both threads.
            for _ in 0..50 {
                time::sleep(interval).await;
            }
            let (polls, ticks) = (polls() - before, 50);
            let time = started.elapsed();
            assert!(
                polls * 2 >= ticks,
                "{polls} polls and {ticks} ticks in {time:?}"
            );
            companion.end().await.unwrap();
        });
    }

    /// The flow control permits only some pictures without an acknowledgement.
    #[test]
    fn a_viewer_acknowledges_the_pictures_of_a_long_search() {
        run_serve_test(async {
            let is_answered = Arc::new(AtomicBool::new(false));
            let mut companion = Companion::with(Overrides {
                long_search: Some(Arc::clone(&is_answered)),
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "snapshot")).await;
            for _ in 0..3 {
                let feedback = MediaFeedbackPush {
                    tab_id: "tab".into(),
                    session_generation: 1,
                    ..Default::default()
                };
                companion.send(0, Body::MediaFeedback(feedback)).await;
            }
            while companion.calls.feedbacks.load(Ordering::SeqCst) < 3 {
                time::sleep(Duration::from_millis(1)).await;
            }
            is_answered.store(true, Ordering::SeqCst);
            let reply = companion.reply(2).await;
            assert!(matches!(reply, Body::InspectResp(_)), "{reply:?}");
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn the_start_of_an_application_runs_beside_a_recognition() {
        run_serve_test(async {
            let (hanging_recognition, engine) = HangingCall::new();
            let (hanging_start, application) = HangingCall::new();
            let mut companion = Companion::with(Overrides {
                hanging_recognition: Some(hanging_recognition),
                hanging_start: Some(hanging_start),
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "ocr")).await;
            engine.expect_call();
            let open = ComputerAction {
                action: Some(computer_action::Action::AppOpen("notes".into())),
                ..Default::default()
            };
            companion.send(3, action_of("tab", 1, open.clone())).await;
            application.expect_call();
            // Another request continues.
            companion.ask(4, AVAILABILITY).await;
            application.answer();
            let reply = companion.reply(3).await;
            assert!(matches!(reply, Body::ExecuteActionResp(_)), "{reply:?}");
            // The stop keeps the reply of an action, and the backend checks the session again.
            companion.send(5, action_of("tab", 1, open)).await;
            application.expect_call();
            companion.stop.press();
            companion.loss("tab").await;
            application.answer();
            let reply = companion.reply(5).await;
            assert!(is_stopped(&reply), "{reply:?}");
            engine.answer();
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn a_recognition_that_hangs_ends_with_an_error_and_holds_no_other_job() {
        run_serve_test(async {
            let (hanging_recognition, engine) = HangingCall::new();
            let setup = Setup {
                runner: RunnerConfig {
                    job_limit: Duration::from_millis(300),
                    job_grace: Duration::from_millis(100),
                    ..Default::default()
                },
                ..Default::default()
            };
            let overrides = Overrides {
                hanging_recognition: Some(hanging_recognition),
                ..Default::default()
            };
            let mut companion = Companion::with_sessions(setup, overrides, Vec::new()).await;
            companion.open(1, "tab", 1).await;
            companion.send(2, inspection("tab", 1, "ocr")).await;
            engine.expect_call();
            companion.send(3, inspection("tab", 1, "ocr")).await;
            let [hangs, late] = companion.replies([2, 3]).await;
            let Body::ErrorResp(late) = late else {
                panic!("the second recognition had no time");
            };
            assert_eq!(late.code, 8);
            let Body::ErrorResp(hangs) = hangs else {
                panic!("the first recognition did not end");
            };
            assert!(hangs.message.contains("did not end in time"), "{hangs:?}");
            // The engine still hangs, and a page of a recording is decoded on another thread.
            let page = DecodeRecordingFramesRequest {
                mp4_path: "recording.mp4".into(),
                max_frames: 1,
                ..Default::default()
            };
            let decoded = companion.ask(4, Body::DecodeRecordingFrames(page)).await;
            assert!(
                matches!(decoded, Body::DecodeRecordingFramesResp(_)),
                "{decoded:?}"
            );
            engine.answer();
            companion.ask(5, AVAILABILITY).await;
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn only_some_jobs_can_wait() {
        run_serve_test(async {
            let (hanging_recognition, engine) = HangingCall::new();
            let mut companion = Companion::with(Overrides {
                hanging_recognition: Some(hanging_recognition),
                ..Default::default()
            })
            .await;
            companion.open(1, "tab", 1).await;
            // One runs, and four wait for it.
            for request_id in 2..=7 {
                companion
                    .send(request_id, inspection("tab", 1, "ocr"))
                    .await;
                if request_id == 2 {
                    engine.expect_call();
                }
            }
            let Body::ErrorResp(refused) = companion.reply(7).await else {
                panic!("the queue is full");
            };
            assert_eq!(refused.code, 8);
            for request_id in 2..=6 {
                engine.answer();
                let reply = companion.reply(request_id).await;
                assert!(matches!(reply, Body::InspectResp(_)), "{reply:?}");
            }
            companion.end().await.unwrap();
        });
    }

    #[test]
    fn the_end_waits_for_a_call_only_up_to_its_limit_and_for_no_job() {
        run_serve_test(async {
            for hangs in [false, true] {
                let (call, system) = HangingCall::new();
                let setup = Setup {
                    runner: RunnerConfig {
                        end_limit: if hangs {
                            Duration::from_millis(50)
                        } else {
                            Duration::from_secs(3600)
                        },
                        ..Default::default()
                    },
                    ..Default::default()
                };
                let overrides = Overrides {
                    hanging_inspection: hangs.then(|| call.clone()),
                    hanging_recognition: (!hangs).then_some(call),
                    ..Default::default()
                };
                let mut companion = Companion::with_sessions(setup, overrides, Vec::new()).await;
                companion.open(1, "tab", 1).await;
                let hold = action_of("tab", 1, samples::key("key_down", "Shift"));
                companion.ask(2, hold).await;
                let query = if hangs { "windows" } else { "ocr" };
                companion.send(3, inspection("tab", 1, query)).await;
                system.expect_call();
                assert!(!companion.calls.input_is_up());
                let calls = Arc::clone(&companion.calls);
                companion.end().await.unwrap();
                let shutdowns = calls.shutdowns.load(Ordering::SeqCst);
                assert_eq!(shutdowns, usize::from(!hangs));
                // The held inputs go up also when the backend does not end.
                while !calls.input_is_up() {
                    time::sleep(Duration::from_millis(1)).await;
                }
            }
        });
    }

    #[tokio::test]
    async fn only_the_backend_reports_a_press_that_came_during_the_start() {
        let stop = StopSignal::new();
        let mut transport = Transport::new(tokio::io::sink(), stop.clone());
        let start = request(1, Body::StartSession(start_of("tab", 2)));
        assert!(transport.accept_request(&start));
        stop.press();
        transport.stop();
        assert!(transport.writer.queue.is_empty(), "no session started yet");
        let loss = loss_event("tab", 2, ComputerBlockedReason::LocalKillSwitch, "stop");
        transport.send(vec![
            started_reply(1, 2),
            Output::Events(vec![BackendEvent::SessionAuthority(loss)]),
        ]);
        // The Worker learns the pause before the reply, so nobody gets the control meanwhile.
        assert_eq!(queued(&transport), ["loss tab 2", "reply 1"]);
        transport.stop();
        assert_eq!(transport.writer.queue.len(), 2, "the loss is reported once");
    }

    #[tokio::test]
    async fn a_reported_loss_drops_each_later_event_until_the_backend_reports_it() {
        let stop = StopSignal::new();
        let mut transport = Transport::new(tokio::io::sink(), stop.clone());
        for (request_id, tab_id) in [(1, "a"), (2, "b")] {
            let start = Body::StartSession(start_of(tab_id, 9));
            assert!(transport.accept_request(&request(request_id, start)));
            transport.send(vec![started_reply(request_id, 9)]);
        }
        // The viewer closed this tab, so its end needs no report.
        let end = StopSessionRequest {
            tab_id: "b".into(),
            session_generation: 9,
        };
        assert!(transport.accept_request(&request(3, Body::StopSession(end))));
        transport.writer.queue.clear();

        stop.press();
        transport.stop();
        assert_eq!(queued(&transport), ["loss a 9"]);
        // The Worker sent this one before it knew the loss.
        let late = request(4, inspection("a", 9, "windows"));
        assert!(!transport.accept_request(&late));
        assert_eq!(queued(&transport), ["loss a 9", "error 4"]);
        transport.writer.queue.clear();
        let available = || {
            BackendEvent::SessionAuthority(SessionAuthorityEvent {
                tab_id: "a".into(),
                session_generation: 9,
                authority_available: true,
                ..Default::default()
            })
        };
        // The backend captured these before it knew the stop.
        transport.send_events(vec![media("a"), interruption_of("a", "sleeps")]);
        assert_eq!(queued(&transport), [""; 0]);
        transport.send_events(vec![media("a"), loss_of("a"), available()]);
        assert_eq!(queued(&transport), ["available a 9"]);
        transport.writer.queue.clear();
        // The backend answers a request after its own report.
        assert!(transport.accept_request(&late));
        // The desktop goes away again while the session waits for a handback.
        transport.send_events(vec![loss_of("a")]);
        assert_eq!(queued(&transport), ["loss a 9", "error 4"]);
    }

    /// The Worker offers the handback only once, so a second loss would take it away.
    #[tokio::test]
    async fn a_press_after_a_loss_of_the_backend_reports_nothing() {
        let stop = StopSignal::new();
        let mut transport = Transport::new(tokio::io::sink(), stop.clone());
        let start = Body::StartSession(start_of("a", 9));
        assert!(transport.accept_request(&request(1, start)));
        transport.send(vec![started_reply(1, 9)]);
        transport.send_events(vec![loss_of("a")]);
        transport.writer.queue.clear();
        stop.press();
        transport.stop();
        assert_eq!(queued(&transport), [""; 0]);
    }

    #[tokio::test]
    async fn the_stop_shortcut_ends_no_virtual_session() {
        let stop = StopSignal::new();
        let mut transport = Transport::new(tokio::io::sink(), stop.clone());
        let start = StartSessionRequest {
            mode: ComputerSessionMode::Virtual as i32,
            ..start_of("tab", 9)
        };
        assert!(transport.accept_request(&request(1, Body::StartSession(start))));
        transport.send(vec![started_reply(1, 9)]);
        stop.press();
        transport.stop();
        assert_eq!(queued(&transport), ["reply 1"]);
    }

    #[tokio::test]
    async fn a_reply_after_the_answer_of_a_loss_never_leaves() {
        let mut transport = Transport::new(tokio::io::sink(), StopSignal::new());
        assert!(transport.accept_request(&request(1, inspection("tab", 9, "windows"))));
        assert!(transport.accept_request(&request(2, inspection("other", 9, "windows"))));
        assert!(
            transport.accept_request(&request(3, action_of("tab", 9, ComputerAction::default())))
        );
        transport.send_events(vec![loss_of("tab")]);
        assert_eq!(queued(&transport), ["loss tab 9", "error 1"]);
        transport.writer.queue.clear();
        let reply = |request_id| {
            let reply = request(request_id, Body::InspectResp(InspectResponse::default()));
            Output::Reply(Box::new(reply), WaitingReply::for_test())
        };
        transport.send(vec![reply(1), reply(2), reply(3), reply(4)]);
        assert_eq!(queued(&transport), ["reply 2", "reply 3"]);
    }

    fn started_reply(request_id: u64, session_generation: u64) -> Output {
        let started = crate::proto::leapmux::computer_ipc::v1::StartSessionResponse {
            session_generation,
            ..Default::default()
        };
        let reply = request(request_id, Body::StartSessionResp(started));
        Output::Reply(Box::new(reply), WaitingReply::for_test())
    }

    /// Each waiting frame as a short text.
    fn queued<W>(transport: &Transport<W>) -> Vec<String> {
        let envelope = |frame: &QueuedFrame| IpcEnvelope::decode(&frame.bytes[4..]).unwrap();
        let name = |envelope: IpcEnvelope| match envelope.body.unwrap() {
            Body::SessionAuthorityEvent(event) => {
                let kind = if event.authority_available {
                    "available"
                } else {
                    "loss"
                };
                format!("{kind} {} {}", event.tab_id, event.session_generation)
            }
            Body::ErrorResp(_) => format!("error {}", envelope.request_id),
            _ => format!("reply {}", envelope.request_id),
        };
        let queue = transport.writer.queue.iter();
        queue.map(envelope).map(name).collect()
    }
}
