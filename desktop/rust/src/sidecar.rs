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
use std::io::{BufRead, BufReader, BufWriter, Read, Write};
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::thread;
use std::time::{Duration, Instant};

use sha2::{Digest, Sha256};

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
    SidecarMetadata, DEV_SIDECAR_CONNECT_TIMEOUT, ENV_AGENT_HELPER, ENV_BINARY_HASH,
    ENV_DEV_ENDPOINT, ENV_DEV_FRONTEND, ENV_SSH_ASKPASS_HELPER, SIDECAR_PROTOCOL_VERSION,
};
// `get_sidecar_info_request` / `check_response` / `sidecar_info_from_response`
// back the unix `fetch_sidecar_info` handshake; the Windows twin lives in
// `windows_impl`, so these are unix-only here.
#[cfg(unix)]
use crate::{check_response, frame::get_sidecar_info_request, sidecar_info_from_response};
// The Windows handshake twin (overlapped-I/O named pipe, raced against a timeout)
// lives in `windows_impl`; `main.rs` re-exports it at the crate root for every
// caller including this module.
#[cfg(windows)]
use crate::connect_and_handshake_dev_sidecar;

/// The freshly-spawned (or reused) sidecar a `DesktopShell` installs: the child
/// process (owned, when we spawned it) plus the reader/writer halves of the
/// transport the reader/writer threads will own.
pub(crate) struct SidecarBootstrap {
    pub(crate) child: Option<Child>,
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

// bootstrap_dev_sidecar tries to reuse a live dev sidecar at the well-known
// endpoint (unix socket on Unix, named pipe on Windows) and falls back to
// spawning a fresh one when the endpoint is stale, incompatible, or missing.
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
        &binary_hash,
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
                    child: Some(child),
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
    binary_hash: &str,
    probe: FProbe,
    shutdown: FShutdown,
) -> String
where
    FProbe: FnOnce(&str) -> Result<Option<DevSidecarConnection>, String>,
    FShutdown: FnOnce(&str) -> bool,
{
    match probe(&endpoint) {
        Ok(Some((reader, writer, info)))
            if info.protocol_version == SIDECAR_PROTOCOL_VERSION
                && info.binary_hash == binary_hash =>
        {
            // Do not reuse: a live process from before LEAPMUX_HUB_DEV_FRONTEND
            // (or started without it) would keep TCP extras on the embedded SPA.
            // Drop the streams and ask it to exit so the spawn below sets the env.
            drop((reader, writer));
            if !shutdown(&endpoint) {
                return private_endpoint;
            }
        }
        // Ours, but a stale build or protocol. Drop the probe streams before
        // asking it to shut down so it does not hold the connection open while
        // the shutdown request arrives.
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
    // The sidecar starts with no argument, which is exactly how an agent's CLI
    // starts the worker's executable as a provider helper. An inherited
    // LEAPMUX_AGENT_HELPER -- a shell of an Amp agent that launched this app --
    // or LEAPMUX_SSH_ASKPASS_HELPER would turn the sidecar into that helper, so
    // it never reaches the sidecar.
    command.env_remove(ENV_AGENT_HELPER);
    command.env_remove(ENV_SSH_ASKPASS_HELPER);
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
    // See dev_sidecar_command: an inherited helper variable would turn the
    // sidecar into a provider or SSH askpass helper.
    command.env_remove(ENV_AGENT_HELPER);
    command.env_remove(ENV_SSH_ASKPASS_HELPER);
    command
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    command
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
    start_sidecar_stderr_thread(stderr);
    Ok(SidecarBootstrap {
        child: Some(child),
        reader: Box::new(stdout),
        writer: Box::new(BufWriter::new(stdin)),
    })
}

fn start_sidecar_stderr_thread(stderr: impl Read + Send + 'static) {
    thread::spawn(move || {
        let reader = BufReader::new(stderr);
        for line in reader.lines().map_while(Result::ok) {
            // The one `eprintln!` that `shell_log!` must not replace. This
            // forwards what the SIDECAR wrote, so the prefix marks another
            // program's output and reading it as a shell line would misattribute
            // every sidecar error.
            eprintln!("desktop-sidecar: {line}");
        }
    });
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
    let frame = proto::Frame {
        message: Some(proto::frame::Message::Request(proto::Request {
            id: 1,
            method: Some(get_sidecar_info_request()),
        })),
    };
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

    // The sidecar starts with no argument, which is how an agent's CLI starts
    // the worker's executable as a provider helper. Each spawn must remove an
    // inherited LEAPMUX_AGENT_HELPER, or a shell of an Amp agent that launches
    // the app runs the sidecar as that agent's helper.
    #[test]
    fn every_sidecar_spawn_removes_the_agent_helper_variable() {
        let path = Path::new("leapmux-desktop-sidecar");
        assert!(removes_env(&stdio_sidecar_command(path), ENV_AGENT_HELPER));
        #[cfg(any(unix, windows))]
        assert!(removes_env(
            &dev_sidecar_command(path, "endpoint", "hash"),
            ENV_AGENT_HELPER
        ));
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
            "current-binary-hash",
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
