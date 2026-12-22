//! Sidecar process bootstrap, connect, handshake, and shutdown.
//!
//! Distinct from `sidecar_ipc` (the kernel transport: unix socket / named pipe)
//! and from `frame` (the wire codec): this module is the layer ABOVE both -- it
//! spawns the sidecar process (or reuses a live dev one), drives the
//! GetSidecarInfo handshake over the transport, writes the dev-sidecar metadata
//! record, and asks a stale peer to shut down. The live runtime handle
//! (`SidecarProcess` + reader/writer threads) lives in `main.rs`'s `DesktopShell`;
//! this module only produces the `SidecarBootstrap` (child + reader/writer halves)
//! the shell installs.
//!
//! Extracted from `main.rs`.

use std::fs;
use std::io::{self, BufRead, BufReader, BufWriter, Read, Write};
use std::path::Path;
use std::process::{Child, Command, ExitStatus, Stdio};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use sha2::{Digest, Sha256};

use crate::desktop_log;
use crate::frame::{read_frame, write_frame};
use crate::proto;
use crate::shutdown::SIDECAR_SHUTDOWN_TIMEOUT;
use crate::sidecar_ipc::{
    cleanup_dev_sidecar_artifacts, connect_sidecar_endpoint, dev_sidecar_endpoint,
    dev_sidecar_metadata_path, endpoint_holder_pid, is_sidecar_gone, private_dev_sidecar_endpoint,
    restrict_dir_permissions, restrict_file_permissions,
};
#[cfg(unix)]
use crate::sidecar_ipc::{finalize_sidecar_streams, SidecarReader, SidecarWriter};
use crate::{
    SidecarMetadata, DEV_SIDECAR_CONNECT_TIMEOUT, ENV_BINARY_HASH, ENV_DESKTOP_LOG_FILE,
    ENV_DEV_ENDPOINT, ENV_DEV_FRONTEND, ENV_SSH_ASKPASS_HELPER, SIDECAR_PROTOCOL_VERSION,
};
// `sidecar_info_frame` / `check_response` / `sidecar_info_from_response`
// back the unix `fetch_sidecar_info` handshake; the Windows twin lives in
// `windows_impl`, so these are unix-only here.
#[cfg(unix)]
use crate::{check_response, frame::sidecar_info_frame, sidecar_info_from_response};
// The Windows handshake twin (overlapped-I/O named pipe, raced against a timeout)
// lives in `windows_impl`; `main.rs` re-exports it at the crate root for every
// caller including this module.
#[cfg(windows)]
use crate::connect_and_handshake_dev_sidecar;

/// The freshly-spawned (or reused) sidecar a `DesktopShell` installs: the child
/// process (owned, when we spawned it) plus the reader/writer halves of the
/// transport the reader/writer threads will own.
pub(crate) struct SidecarBootstrap {
    pub(crate) child: Child,
    /// Copies the standard error of the packaged sidecar. A dev sidecar inherits
    /// that of the shell, and has no such thread.
    pub(crate) stderr_thread: Option<JoinHandle<()>>,
    pub(crate) reader: Box<dyn Read + Send>,
    pub(crate) writer: Box<dyn Write + Send>,
}

/// Spawn (dev) or spawn-via-stdio (release) the sidecar, returning its bootstrap.
pub(crate) fn bootstrap_sidecar(sidecar_path: &Path) -> Result<SidecarBootstrap, String> {
    #[cfg(any(unix, windows))]
    if cfg!(debug_assertions) {
        return bootstrap_dev_sidecar(sidecar_path);
    }
    spawn_stdio_sidecar(sidecar_path)
}

// bootstrap_dev_sidecar reclaims the well-known dev endpoint (asking any live
// peer to shut down, or falling back to a private endpoint when it cannot be
// reclaimed) and spawns a fresh dev sidecar with LEAPMUX_HUB_DEV_FRONTEND set.
#[cfg(any(unix, windows))]
fn bootstrap_dev_sidecar(sidecar_path: &Path) -> Result<SidecarBootstrap, String> {
    #[cfg(unix)]
    let (endpoint, private_endpoint) = (dev_sidecar_endpoint(), private_dev_sidecar_endpoint());
    #[cfg(windows)]
    let (endpoint, private_endpoint) = (dev_sidecar_endpoint()?, private_dev_sidecar_endpoint()?);
    let metadata_path = dev_sidecar_metadata_path();
    let binary_hash = hash_sidecar_binary(sidecar_path)?;

    // Whatever is already on the endpoint decides how we proceed. The one thing we
    // never do is kill it: on this path the peer is by definition NOT our child, so
    // the only PID available would be the one it reports about itself -- the
    // arbitrary-process-kill primitive `force_kill_sidecar` used to be. When we cannot
    // reclaim the endpoint we move to a private one instead, so a stale or foreign
    // holder is routed around rather than blocking the launch.
    let endpoint = reclaim_dev_sidecar_endpoint(
        endpoint,
        private_endpoint,
        try_connect_dev_sidecar,
        request_sidecar_shutdown,
    );
    cleanup_dev_sidecar_artifacts(&endpoint, &metadata_path);

    let child = dev_sidecar_command(sidecar_path, &endpoint, &binary_hash)
        .spawn()
        .map_err(|err| format!("spawn desktop sidecar: {err}"))?;

    let start = Instant::now();
    loop {
        match try_connect_dev_sidecar(&endpoint) {
            Ok(Some((reader, writer, info))) => {
                if info.protocol_version != *SIDECAR_PROTOCOL_VERSION {
                    return Err(format!(
                        "unexpected sidecar protocol version: {}",
                        info.protocol_version,
                    ));
                }
                if info.binary_hash != binary_hash {
                    return Err("spawned sidecar reported an unexpected binary hash".to_string());
                }
                write_sidecar_metadata(&metadata_path, &endpoint, &binary_hash)?;
                return Ok(SidecarBootstrap {
                    child,
                    stderr_thread: None,
                    reader,
                    writer,
                });
            }
            Ok(None) => {}
            Err(err) => return Err(err),
        }

        if start.elapsed() > DEV_SIDECAR_CONNECT_TIMEOUT {
            return Err("timed out waiting for desktop sidecar endpoint".to_string());
        }
        thread::sleep(Duration::from_millis(100));
    }
}

#[cfg(any(unix, windows))]
fn reclaim_dev_sidecar_endpoint<FProbe, FShutdown>(
    endpoint: String,
    private_endpoint: String,
    probe: FProbe,
    shutdown: FShutdown,
) -> String
where
    FProbe: FnOnce(&str) -> Result<Option<DevSidecarConnection>, String>,
    FShutdown: FnOnce(&str) -> bool,
{
    match probe(&endpoint) {
        // Do not reuse any live dev sidecar (matching or stale): a prior process
        // might lack LEAPMUX_HUB_DEV_FRONTEND or run an older build/protocol.
        // Drop the probe streams before asking it to shut down so it does not
        // hold the connection open while the shutdown request arrives.
        Ok(Some((reader, writer, _))) => {
            drop((reader, writer));
            if !shutdown(&endpoint) {
                return private_endpoint;
            }
        }
        // Nothing is listening: the endpoint is ours to take.
        Ok(None) => {}
        // Unreachable or answered by another user (see require_same_user_peer). Their
        // socket is not ours to unlink -- /tmp is sticky -- so binding here would just
        // fail. Take a private endpoint.
        Err(err) => {
            crate::shell_log!("cannot use dev sidecar endpoint {endpoint}: {err}");
            return private_endpoint;
        }
    }
    endpoint
}

/// The command that starts the dev sidecar at `endpoint`.
#[cfg(any(unix, windows))]
fn dev_sidecar_command(sidecar_path: &Path, endpoint: &str, binary_hash: &str) -> Command {
    let mut command = Command::new(sidecar_path);
    // An inherited SSH askpass marker would start the sidecar as a helper.
    command.env_remove(ENV_SSH_ASKPASS_HELPER);
    assign_log_file(&mut command, desktop_log::path());
    // Same URL as tauri.conf.json build.devUrl and contracts.devFrontendUrl
    // (crate::DEV_FRONTEND_URL). Without it, TCP extra listen addresses serve
    // the embedded SPA from the sidecar binary instead of the Vite/Bun server.
    command
        .env(ENV_DEV_ENDPOINT, endpoint)
        .env(ENV_BINARY_HASH, binary_hash)
        .env(ENV_DEV_FRONTEND, crate::DEV_FRONTEND_URL)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::inherit());
    command
}

/// The command that starts the packaged sidecar over stdio.
fn stdio_sidecar_command(sidecar_path: &Path) -> Command {
    let mut command = Command::new(sidecar_path);
    // Packaged/release must not inherit a leaked LEAPMUX_HUB_DEV_FRONTEND from
    // the parent environment — that would enable DevProxy onto a URL that is
    // not running. Debug spawn sets the env explicitly in dev_sidecar_command.
    command.env_remove(ENV_DEV_FRONTEND);
    command.env_remove(ENV_SSH_ASKPASS_HELPER);
    assign_log_file(&mut command, desktop_log::path());
    command
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    command
}

/// Tells the sidecar which log file belongs to this start of the app. Without a
/// file, it removes the variable, so a shell that somebody starts from a
/// terminal never hands on a value that the terminal inherited.
fn assign_log_file(command: &mut Command, log_file: Option<&Path>) {
    match log_file {
        Some(path) => command.env(ENV_DESKTOP_LOG_FILE, path),
        None => command.env_remove(ENV_DESKTOP_LOG_FILE),
    };
}

fn spawn_stdio_sidecar(sidecar_path: &Path) -> Result<SidecarBootstrap, String> {
    let mut child = stdio_sidecar_command(sidecar_path)
        .spawn()
        .map_err(|err| format!("spawn desktop sidecar: {err}"))?;
    let stdin = child
        .stdin
        .take()
        .ok_or_else(|| "desktop sidecar stdin unavailable".to_string())?;
    let stdout = child
        .stdout
        .take()
        .ok_or_else(|| "desktop sidecar stdout unavailable".to_string())?;
    let stderr = child
        .stderr
        .take()
        .ok_or_else(|| "desktop sidecar stderr unavailable".to_string())?;
    Ok(SidecarBootstrap {
        child,
        stderr_thread: Some(start_sidecar_stderr_thread(stderr)),
        reader: Box::new(stdout),
        writer: Box::new(BufWriter::new(stdin)),
    })
}

fn start_sidecar_stderr_thread(stderr: impl Read + Send + 'static) -> JoinHandle<()> {
    thread::spawn(move || {
        let reader = BufReader::new(stderr);
        for line in reader.lines().map_while(Result::ok) {
            desktop_log::sidecar_stderr_line(&line);
        }
    })
}

/// What the shell knows about a sidecar that closed its output.
pub(crate) enum SidecarEnd {
    Exited(ExitStatus),
    /// It still runs: a sidecar that lost its shell first stops the Hub and the
    /// Worker.
    Running(Child),
    Unknown(io::Error),
}

impl SidecarEnd {
    /// Waits for at most `grace` until `child` has an exit status, and until the
    /// log holds the last text that an ended child wrote to standard error.
    pub(crate) fn observe(
        mut child: Child,
        stderr_thread: Option<JoinHandle<()>>,
        grace: Duration,
    ) -> Self {
        const POLL_INTERVAL: Duration = Duration::from_millis(20);
        let deadline = Instant::now() + grace;
        let status = loop {
            match child.try_wait() {
                Ok(Some(status)) => break status,
                Err(err) => return Self::Unknown(err),
                Ok(None) if Instant::now() >= deadline => return Self::Running(child),
                Ok(None) => thread::sleep(POLL_INTERVAL),
            }
        };
        // Not a join: a process that the sidecar left behind can hold its
        // standard error open for longer than the shell may wait.
        while stderr_thread
            .as_ref()
            .is_some_and(|copying| !copying.is_finished())
            && Instant::now() < deadline
        {
            thread::sleep(POLL_INTERVAL);
        }
        Self::Exited(status)
    }

    /// The line that states the end, and its severity.
    fn describe(&self) -> (desktop_log::Level, String) {
        match self {
            Self::Exited(status) => {
                let level = if status.success() {
                    desktop_log::Level::Info
                } else {
                    desktop_log::Level::Error
                };
                (level, format!("the sidecar ended: {status}"))
            }
            Self::Running(_) => (
                desktop_log::Level::Warn,
                "the sidecar closed its connection and still runs".to_string(),
            ),
            Self::Unknown(err) => (
                desktop_log::Level::Warn,
                format!("the sidecar closed its connection, and its exit status is unknown: {err}"),
            ),
        }
    }

    pub(crate) fn log(&self) {
        let (level, line) = self.describe();
        desktop_log::shell_line(level, format_args!("{line}"));
    }

    /// Logs the exit status of a sidecar that `log` reported as still running.
    pub(crate) fn wait_and_log(self) {
        if let Self::Running(mut child) = self {
            child.wait().map_or_else(Self::Unknown, Self::Exited).log();
        }
    }
}

type DevSidecarConnection = (
    Box<dyn Read + Send>,
    Box<dyn Write + Send>,
    proto::SidecarInfo,
);

fn try_connect_dev_sidecar(endpoint: &str) -> Result<Option<DevSidecarConnection>, String> {
    match connect_and_handshake_dev_sidecar(endpoint)? {
        Some((reader, writer, info)) => Ok(Some((
            Box::new(reader),
            Box::new(BufWriter::new(writer)),
            info,
        ))),
        None => Ok(None),
    }
}

// The unix handshake runs the GetSidecarInfo exchange synchronously over the
// connected socket. The Windows twin (overlapped-I/O named pipe, raced against
// a handshake timeout) lives in `windows_impl` and is re-exported into the
// crate root for this module to call.
#[cfg(unix)]
pub(crate) fn connect_and_handshake_dev_sidecar(
    endpoint: &str,
) -> Result<Option<(SidecarReader, SidecarWriter, proto::SidecarInfo)>, String> {
    let (mut reader, mut writer) = match connect_sidecar_endpoint(endpoint)? {
        Some(pair) => pair,
        None => return Ok(None),
    };
    let info = fetch_sidecar_info(&mut reader, &mut writer)?;
    finalize_sidecar_streams(&reader, &writer)?;
    Ok(Some((reader, writer, info)))
}

/// Asks whatever is listening on `endpoint` to shut down, and reports whether it
/// actually went away.
///
/// It deliberately does NOT force-kill. This runs on the path where the peer
/// reported a protocol/binary mismatch, which means it is emphatically *not* this
/// shell's child -- so the only PID available is the one the peer reported over the
/// socket about itself. Trusting that made this an arbitrary-process-kill
/// primitive running at the developer's uid: anything able to answer on the
/// endpoint (the dev socket lives at a predictable path) could name any PID it
/// liked and have the shell SIGTERM then SIGKILL it. A stale sidecar that ignores
/// a cooperative shutdown is a dev-box annoyance; killing an arbitrary process is
/// not an acceptable way to resolve it.
fn request_sidecar_shutdown(endpoint: &str) -> bool {
    if let Ok(Some((mut reader, mut writer))) = connect_sidecar_endpoint(endpoint) {
        let frame = proto::Frame {
            message: Some(proto::frame::Message::Request(proto::Request {
                id: 1,
                expected_session_binding: String::new(),
                request_id: String::new(),
                method: Some(proto::request::Method::Shutdown(proto::ShutdownRequest {})),
            })),
        };
        let _ = write_frame(&mut writer, &frame);
        let _ = read_frame(&mut reader);
    }

    let deadline = Instant::now() + SIDECAR_SHUTDOWN_TIMEOUT;
    while Instant::now() < deadline {
        if is_sidecar_gone(endpoint) {
            return true;
        }
        thread::sleep(Duration::from_millis(100));
    }

    // Name the KERNEL-verified holder pid so the developer can stop it by hand.
    // We deliberately do NOT kill it: adopting/killing on a self-reported
    // identity is the arbitrary-process-kill primitive this shell gave up (see
    // above). The kernel pid is trustworthy (unlike a wire-reported one) but is
    // used only to make this message actionable.
    let holder = match endpoint_holder_pid(endpoint) {
        Some(pid) => format!("process {pid}"),
        None => "an unidentified process".to_string(),
    };
    crate::shell_log!(
        "a sidecar ({holder}) is holding {endpoint} and did not shut down \
         when asked; starting on a private endpoint instead. Stop it manually if it \
         should not be running -- in SOLO mode it also holds the shared DB's runtime \
         lease, so ConnectSolo will keep failing until it is gone (a launcher-mode \
         orphan only costs the sidecar-reuse optimisation)."
    );
    false
}

#[cfg(unix)]
fn fetch_sidecar_info(
    reader: &mut impl Read,
    writer: &mut impl Write,
) -> Result<proto::SidecarInfo, String> {
    let frame = sidecar_info_frame(1);
    write_frame(writer, &frame).map_err(|err| format!("request sidecar info: {err}"))?;
    let frame = read_frame(reader).map_err(|err| format!("read sidecar info: {err}"))?;
    let resp = match frame.message {
        Some(proto::frame::Message::Response(resp)) => resp,
        _ => return Err("unexpected frame while reading sidecar info".to_string()),
    };
    sidecar_info_from_response(check_response(resp)?, "get_sidecar_info")
}

pub(crate) fn write_sidecar_metadata(
    metadata_path: &Path,
    endpoint: &str,
    binary_hash: &str,
) -> Result<(), String> {
    let metadata = SidecarMetadata {
        endpoint: endpoint.to_string(),
        binary_hash: binary_hash.to_string(),
        protocol_version: SIDECAR_PROTOCOL_VERSION.to_string(),
    };
    if let Some(parent) = metadata_path.parent() {
        fs::create_dir_all(parent).map_err(|err| format!("create sidecar metadata dir: {err}"))?;
        restrict_dir_permissions(parent)?;
    }
    let data = serde_json::to_vec_pretty(&metadata)
        .map_err(|err| format!("serialize sidecar metadata: {err}"))?;
    fs::write(metadata_path, data).map_err(|err| format!("write sidecar metadata: {err}"))?;
    restrict_file_permissions(metadata_path)?;
    Ok(())
}

fn hash_sidecar_binary(sidecar_path: &Path) -> Result<String, String> {
    let file = fs::File::open(sidecar_path)
        .map_err(|err| format!("read desktop sidecar binary: {err}"))?;
    let mut reader = BufReader::new(file);
    let mut hasher = Sha256::new();
    let mut buf = [0u8; 64 * 1024];
    loop {
        let n = reader
            .read(&mut buf)
            .map_err(|err| format!("read desktop sidecar binary: {err}"))?;
        if n == 0 {
            break;
        }
        hasher.update(&buf[..n]);
    }
    let digest = hasher.finalize();
    Ok(digest.iter().map(|b| format!("{:02x}", b)).collect())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::ffi::OsStr;

    /// Whether `command` removes `key` from the environment that it hands on.
    fn removes_env(command: &Command, key: &str) -> bool {
        command
            .get_envs()
            .any(|(name, value)| name == OsStr::new(key) && value.is_none())
    }

    #[test]
    fn every_sidecar_spawn_removes_the_ssh_askpass_helper_variable() {
        let path = Path::new("leapmux-desktop-sidecar");
        assert!(removes_env(
            &stdio_sidecar_command(path),
            ENV_SSH_ASKPASS_HELPER
        ));
        #[cfg(any(unix, windows))]
        assert!(removes_env(
            &dev_sidecar_command(path, "endpoint", "hash"),
            ENV_SSH_ASKPASS_HELPER
        ));
    }

    #[test]
    fn the_sidecar_gets_the_log_file_of_this_start_alone() {
        let mut command = Command::new("leapmux-desktop-sidecar");
        assign_log_file(
            &mut command,
            Some(Path::new("/state/desktop/logs/start.log")),
        );
        assert_eq!(
            env_value(&command, ENV_DESKTOP_LOG_FILE),
            Some(OsStr::new("/state/desktop/logs/start.log"))
        );

        // A shell without a log file must not hand on an inherited value. A unit
        // test never calls `desktop_log::init`, so both spawns have no file.
        let path = Path::new("leapmux-desktop-sidecar");
        assert!(removes_env(
            &stdio_sidecar_command(path),
            ENV_DESKTOP_LOG_FILE
        ));
        #[cfg(any(unix, windows))]
        assert!(removes_env(
            &dev_sidecar_command(path, "endpoint", "hash"),
            ENV_DESKTOP_LOG_FILE
        ));
    }

    /// Runs a shell script as the stand-in for a sidecar.
    #[cfg(unix)]
    fn child_that_runs(script: &str) -> Child {
        Command::new("/bin/sh")
            .args(["-c", script])
            .stdin(Stdio::piped())
            .spawn()
            .expect("start the stand-in sidecar")
    }

    #[cfg(unix)]
    #[test]
    fn the_end_of_the_sidecar_states_its_exit_status() {
        for (script, level, line) in [
            (
                "exit 0",
                desktop_log::Level::Info,
                "the sidecar ended: exit status: 0",
            ),
            (
                "exit 3",
                desktop_log::Level::Error,
                "the sidecar ended: exit status: 3",
            ),
            (
                "kill -9 $$",
                desktop_log::Level::Error,
                "the sidecar ended: signal: 9 (SIGKILL)",
            ),
        ] {
            let end = SidecarEnd::observe(child_that_runs(script), None, Duration::from_secs(30));
            assert_eq!(end.describe(), (level, line.to_string()), "{script}");
        }
    }

    // A failed first handshake ends the shell right after this wait. The log must
    // then hold the reason that the sidecar wrote before it ended.
    #[cfg(unix)]
    #[test]
    fn the_end_waits_for_the_last_text_of_the_sidecar() {
        let (release, gate) = std::sync::mpsc::channel::<()>();
        let copying = thread::spawn(move || {
            let _ = gate.recv_timeout(Duration::from_millis(200));
        });
        let copied = Instant::now();

        let end = SidecarEnd::observe(
            child_that_runs("exit 1"),
            Some(copying),
            Duration::from_secs(30),
        );

        assert!(matches!(end, SidecarEnd::Exited(_)));
        assert!(copied.elapsed() >= Duration::from_millis(200));
        drop(release);

        // A process that the sidecar left behind keeps the copy open. The limit
        // ends the wait.
        let (release, gate) = std::sync::mpsc::channel::<()>();
        let stuck = thread::spawn(move || {
            let _ = gate.recv();
        });
        let end = SidecarEnd::observe(
            child_that_runs("exit 1"),
            Some(stuck),
            Duration::from_millis(300),
        );
        assert!(!matches!(end, SidecarEnd::Unknown(_)));
        drop(release);
    }

    // The pending requests fail right after this wait, so a sidecar that still
    // stops the Hub must not hold them.
    #[cfg(unix)]
    #[test]
    fn a_sidecar_that_still_runs_does_not_hold_the_shell() {
        let mut child = child_that_runs("read line");
        let release = child.stdin.take();

        let end = SidecarEnd::observe(child, None, Duration::ZERO);

        assert_eq!(
            end.describe(),
            (
                desktop_log::Level::Warn,
                "the sidecar closed its connection and still runs".to_string()
            )
        );
        drop(release);
        end.wait_and_log();
    }

    #[cfg(unix)]
    #[test]
    fn reclaim_dev_sidecar_endpoint_drops_probe_stream_before_shutdown() {
        use std::os::unix::net::UnixListener;
        use std::sync::mpsc;

        let sock_path = std::env::temp_dir().join(format!(
            "lmx-reclaim-{}-{}.sock",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        let _ = fs::remove_file(&sock_path);
        let listener = UnixListener::bind(&sock_path).expect("bind temp unix socket");
        let endpoint = sock_path.to_string_lossy().into_owned();

        let (eof_tx, eof_rx) = mpsc::sync_channel::<bool>(1);
        let server = thread::spawn(move || {
            let (mut conn, _) = listener.accept().expect("accept probe connection");
            let req_frame = read_frame(&mut conn).expect("read GetSidecarInfo request");
            let req_id = match req_frame.message {
                Some(proto::frame::Message::Request(req)) => req.id,
                other => panic!("expected request frame, got {other:?}"),
            };
            let resp = proto::Frame {
                message: Some(proto::frame::Message::Response(proto::Response {
                    id: req_id,
                    error: String::new(),
                    result: Some(proto::response::Result::SidecarInfo(proto::SidecarInfo {
                        protocol_version: SIDECAR_PROTOCOL_VERSION.to_string(),
                        binary_hash: "stale-binary-hash".to_string(),
                        ..Default::default()
                    })),
                })),
            };
            write_frame(&mut conn, &resp).expect("write mismatched SidecarInfo");

            // Wait briefly for the client to drop the probe stream before shutdown.
            conn.set_read_timeout(Some(Duration::from_millis(300)))
                .expect("set read timeout");
            let mut buf = [0u8; 16];
            let saw_eof = matches!(conn.read(&mut buf), Ok(0));
            let _ = eof_tx.send(saw_eof);
        });

        let selected = reclaim_dev_sidecar_endpoint(
            endpoint.clone(),
            "/tmp/private-fallback.sock".to_string(),
            try_connect_dev_sidecar,
            |_ep| {
                let saw_eof = eof_rx
                    .recv_timeout(Duration::from_secs(5))
                    .expect("server reported probe stream state");
                assert!(
                    saw_eof,
                    "probe stream must see EOF before request_sidecar_shutdown runs"
                );
                true
            },
        );

        server.join().expect("server thread finished");
        let _ = fs::remove_file(&sock_path);
        assert_eq!(selected, endpoint);
    }

    #[test]
    fn the_packaged_sidecar_spawn_removes_the_dev_frontend_variable() {
        assert!(removes_env(
            &stdio_sidecar_command(Path::new("leapmux-desktop-sidecar")),
            ENV_DEV_FRONTEND
        ));
    }

    /// The value that `command` sets for `key`, or None when it sets none.
    fn env_value<'a>(command: &'a Command, key: &str) -> Option<&'a OsStr> {
        command
            .get_envs()
            .find(|(name, _)| *name == OsStr::new(key))
            .and_then(|(_, value)| value)
    }

    // The dev sidecar learns its endpoint, the hash of its binary and the dev
    // frontend from its environment, and it starts with no argument. Without the
    // dev frontend, the TCP extra listen addresses serve the embedded SPA and not
    // the Vite/Bun server.
    #[cfg(any(unix, windows))]
    #[test]
    fn the_dev_sidecar_spawn_states_its_endpoint_hash_and_dev_frontend() {
        let command = dev_sidecar_command(
            Path::new("leapmux-desktop-sidecar"),
            "the-endpoint",
            "the-hash",
        );
        assert_eq!(
            env_value(&command, ENV_DEV_ENDPOINT),
            Some(OsStr::new("the-endpoint"))
        );
        assert_eq!(
            env_value(&command, ENV_BINARY_HASH),
            Some(OsStr::new("the-hash"))
        );
        assert_eq!(
            env_value(&command, ENV_DEV_FRONTEND),
            Some(OsStr::new(crate::DEV_FRONTEND_URL))
        );
        assert_eq!(command.get_args().count(), 0);
    }

    // The packaged sidecar starts with no argument too, and it takes no dev
    // endpoint: it talks over its own stdio.
    #[test]
    fn the_packaged_sidecar_spawn_sets_no_endpoint() {
        let command = stdio_sidecar_command(Path::new("leapmux-desktop-sidecar"));
        assert_eq!(env_value(&command, ENV_DEV_ENDPOINT), None);
        assert_eq!(command.get_args().count(), 0);
    }
}
