//! `leapmux-computer-use` — LeapMux Computer Use companion binary.
//!
//! Runs in the user's authorized desktop session and connects outbound to the
//! Go Worker over an authenticated local IPC socket or SDDL Named Pipe.
//! Never requests elevated privileges or bypasses OS protection boundaries.

mod backend;
mod diff;
mod fake;
mod fake_scene;
mod flow;
mod held_inputs;
mod inspect;
mod ipc;
#[cfg_attr(
    not(target_os = "macos"),
    allow(
        dead_code,
        reason = "another system needs only the help of the fake backend"
    )
)]
mod macos_permissions;
mod platform;
mod process;
mod proto;
mod recognition;
mod runner;
mod session;
mod shots;
mod stop;
#[cfg(test)]
mod test_backend;
#[cfg(test)]
mod test_limit;
mod text_match;

use std::ffi::OsString;
use std::future::Future;
use std::io::Write;
use std::process::ExitCode;

use crate::backend::PlatformBackend;
use crate::fake::FakeBackend;
use crate::fake_scene::Scene;
use crate::runner::{Runner, RunnerConfig};
use crate::stop::StopSignal;

#[derive(Debug, Default)]
struct CliArgs {
    socket: Option<String>,
    openh264: Option<String>,
    fake_control_file: Option<String>,
    fake_scene: Option<String>,
    fake: bool,
    show_version: bool,
    show_diagnostics: bool,
    show_permissions: bool,
    pid_file: Option<String>,
    request_screen_recording: bool,
    check_direct_access: bool,
    recognize_text: bool,
}

fn parse_args(args: impl IntoIterator<Item = OsString>) -> Result<CliArgs, String> {
    let mut parsed = CliArgs::default();
    let mut args = args.into_iter().skip(1).map(|arg| {
        arg.into_string()
            .map_err(|arg| format!("an argument is not valid Unicode: {}", arg.display()))
    });
    while let Some(arg) = args.next().transpose()? {
        let (flag, inline) = match arg.split_once('=') {
            Some((flag, value)) => (flag, Some(value.to_string())),
            None => (arg.as_str(), None),
        };
        let mut value = |what: &str| {
            let value = match &inline {
                Some(value) => value.clone(),
                None => args.next().transpose()?.unwrap_or_default(),
            };
            if value.is_empty() {
                return Err(format!("{flag} requires {what}"));
            }
            Ok(Some(value))
        };
        match flag {
            "--socket" => parsed.socket = value("an endpoint path")?,
            "--openh264" => parsed.openh264 = value("a shared library path")?,
            "--fake-control-file" => parsed.fake_control_file = value("a file path")?,
            "--fake-scene" => parsed.fake_scene = value("a folder")?,
            "--pid-file" => parsed.pid_file = value("a file path")?,
            "--fake" if inline.is_none() => parsed.fake = true,
            recognition::process::ARGUMENT if inline.is_none() => parsed.recognize_text = true,
            "--version" | "-V" if inline.is_none() => parsed.show_version = true,
            "--check-direct-access" if inline.is_none() => parsed.check_direct_access = true,
            "--request-screen-recording" if inline.is_none() => {
                parsed.request_screen_recording = true;
            }
            "--permissions" if inline.is_none() => parsed.show_permissions = true,
            "--diagnostics" if inline.is_none() => parsed.show_diagnostics = true,
            _ => return Err(format!("unknown argument: {arg}")),
        }
    }
    if parsed.fake_control_file.is_some() && !parsed.fake {
        return Err("--fake-control-file requires --fake".to_string());
    }
    if parsed.fake_scene.is_some() && !parsed.fake {
        return Err("--fake-scene requires --fake".to_string());
    }
    if parsed.show_permissions && parsed.show_diagnostics {
        return Err("--permissions and --diagnostics cannot be combined".to_string());
    }
    if parsed.show_permissions && parsed.socket.is_some() {
        return Err("--permissions cannot be combined with --socket".to_string());
    }
    let report_mode = parsed.show_diagnostics || parsed.show_permissions;
    if parsed.check_direct_access
        && (!report_mode || parsed.request_screen_recording || parsed.socket.is_some())
    {
        return Err("--check-direct-access requires a separate diagnostic invocation".to_string());
    }
    if parsed.request_screen_recording && !report_mode {
        return Err(
            "--request-screen-recording requires --permissions or --diagnostics".to_string(),
        );
    }
    Ok(parsed)
}

/// Normalizes a Worker `locallisten` URL or raw OS socket/pipe path into the
/// native endpoint string expected by `ipc::connect_and_serve`.
fn normalize_socket_endpoint(raw: &str) -> String {
    let trimmed = raw.trim();
    if let Some(rest) = trimmed.strip_prefix("unix:") {
        return rest.to_string();
    }
    if let Some(rest) = trimmed.strip_prefix("npipe:") {
        if rest.starts_with(r"\\.\pipe\") {
            return rest.to_string();
        }
        return format!(r"\\.\pipe\{rest}");
    }
    trimmed.to_string()
}

fn write_line(mut sink: impl Write, msg: &str) {
    let _ = writeln!(sink, "{msg}");
}

/// What the fake backend gets from the command line.
struct FakeOptions {
    control_file: Option<std::path::PathBuf>,
    scene: Option<Scene>,
}

/// Serves the Worker with the fake backend when `fake` is given.
fn run_ipc_runtime(
    endpoint: String,
    fake: Option<FakeOptions>,
    openh264: Option<std::path::PathBuf>,
) -> std::io::Result<()> {
    let rt = tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()?;
    rt.block_on(async move {
        let shutdown = shutdown_signal()?;
        let create = move |stop| -> Box<dyn PlatformBackend> {
            if let Some(options) = fake {
                let mut backend = FakeBackend::new(stop);
                if let Some(path) = options.control_file {
                    backend = backend.with_control_file(path);
                }
                if let Some(scene) = options.scene {
                    backend = backend.with_scene(scene);
                }
                return Box::new(backend);
            }
            let config = platform::BackendLaunchConfig {
                openh264_path: openh264,
            };
            platform::create_native_backend_with_config(config, stop)
        };
        let serve = async move {
            // The Worker gives a new connection 5 s, so the backend is ready before.
            let runner = Runner::start(create, RunnerConfig::default()).await?;
            ipc::connect_and_serve(&endpoint, runner).await
        };
        serve_until(serve, shutdown).await
    })
}

/// Serves the Worker until the connection ends or `shutdown` completes.
///
/// `serve` is dropped at a shutdown, and with it its `Runner`, which releases the held inputs.
async fn serve_until(
    serve: impl Future<Output = std::io::Result<()>>,
    shutdown: impl Future<Output = ()>,
) -> std::io::Result<()> {
    tokio::select! {
        result = serve => result,
        () = shutdown => Ok(()),
    }
}

/// Completes when the system or the user asks the process to end. The handlers replace the
/// default action, which ends the process while a session can still hold a key down.
#[cfg(unix)]
fn shutdown_signal() -> std::io::Result<impl Future<Output = ()>> {
    use tokio::signal::unix::{signal, SignalKind};

    let mut interrupt = signal(SignalKind::interrupt())?;
    let mut terminate = signal(SignalKind::terminate())?;
    let mut hangup = signal(SignalKind::hangup())?;
    Ok(async move {
        tokio::select! {
            _ = interrupt.recv() => {}
            _ = terminate.recv() => {}
            _ = hangup.recv() => {}
        }
    })
}

/// Completes when the system or the user asks the process to end. The handlers replace the
/// default action, which ends the process while a session can still hold a key down.
#[cfg(windows)]
fn shutdown_signal() -> std::io::Result<impl Future<Output = ()>> {
    use tokio::signal::windows::{ctrl_break, ctrl_c, ctrl_close, ctrl_logoff, ctrl_shutdown};

    let mut interrupt = ctrl_c()?;
    let mut break_key = ctrl_break()?;
    let mut close = ctrl_close()?;
    let mut logoff = ctrl_logoff()?;
    let mut shutdown = ctrl_shutdown()?;
    Ok(async move {
        tokio::select! {
            _ = interrupt.recv() => {}
            _ = break_key.recv() => {}
            _ = close.recv() => {}
            _ = logoff.recv() => {}
            _ = shutdown.recv() => {}
        }
    })
}

/// Runs `work`, and then `exit` also when `work` panics.
#[cfg(any(target_os = "macos", test))]
fn run_then<T>(work: impl FnOnce() -> T, exit: impl FnOnce()) -> T {
    struct OnDrop<F: FnOnce()>(Option<F>);

    impl<F: FnOnce()> Drop for OnDrop<F> {
        fn drop(&mut self) {
            if let Some(exit) = self.0.take() {
                exit();
            }
        }
    }

    let _exit = OnDrop(Some(exit));
    work()
}

fn main() -> ExitCode {
    let args = match parse_args(std::env::args_os()) {
        Ok(parsed) => parsed,
        Err(err) => {
            write_line(std::io::stderr(), &format!("leapmux-computer-use: {err}"));
            return ExitCode::from(2);
        }
    };

    if args.recognize_text {
        return match recognition::process::serve() {
            Ok(()) => ExitCode::SUCCESS,
            Err(err) => {
                write_line(std::io::stderr(), &format!("leapmux-computer-use: {err}"));
                ExitCode::FAILURE
            }
        };
    }

    if let Some(pid_path) = &args.pid_file {
        let _ = std::fs::write(pid_path, format!("{}\n", std::process::id()));
    }

    if args.show_version {
        write_line(
            std::io::stdout(),
            &format!("leapmux-computer-use {}", ipc::COMPANION_VERSION),
        );
        return ExitCode::SUCCESS;
    }

    if args.show_permissions {
        let (screen_recording_granted, accessibility_granted, direct_access) = if args.fake {
            let availability = FakeBackend::new(StopSignal::new()).availability();
            (
                availability.screen_recording_granted,
                availability.accessibility_granted,
                false,
            )
        } else {
            #[cfg(target_os = "macos")]
            {
                // Read only macOS TCC grants (and request or direct access when asked) with
                // no VideoToolbox, capture, or other system probes.
                // SAFETY: `lmx_macos_screen_recording_granted` takes no inputs and calls `CGPreflightScreenCaptureAccess`.
                let screen =
                    unsafe { platform::macos::bridge::lmx_macos_screen_recording_granted() };
                // SAFETY: `lmx_macos_ax_is_trusted` takes no inputs and checks macOS Accessibility trust.
                let access = unsafe { platform::macos::bridge::lmx_macos_ax_is_trusted() };
                if args.request_screen_recording && !screen {
                    // SAFETY: Runs on the main thread and calls `CGRequestScreenCaptureAccess`.
                    unsafe { platform::macos::bridge::lmx_macos_request_screen_recording() };
                }
                let direct = args.check_direct_access
                    && screen
                    // SAFETY: The bridge takes no input and frees its own image.
                    && unsafe { platform::macos::bridge::lmx_macos_check_direct_access() };
                (screen, access, direct)
            }
            #[cfg(not(target_os = "macos"))]
            {
                (true, true, false)
            }
        };
        let summary = serde_json::json!({
            "screen_recording_granted": screen_recording_granted,
            "accessibility_granted": accessibility_granted,
            "direct_access": direct_access,
        });
        write_line(std::io::stdout(), &summary.to_string());
        return ExitCode::SUCCESS;
    }

    let openh264_path = args
        .openh264
        .map(std::path::PathBuf::from)
        .or_else(|| std::env::var_os("LEAPMUX_OPENH264_PATH").map(std::path::PathBuf::from));

    if args.show_diagnostics {
        let stop = StopSignal::new();
        let availability = if args.fake {
            FakeBackend::new(stop).availability()
        } else {
            let config = platform::BackendLaunchConfig { openh264_path };
            let backend = platform::create_native_backend_with_config(config, stop);
            let availability = backend.availability();
            if args.request_screen_recording && !availability.screen_recording_granted {
                backend.request_screen_recording();
            }
            availability
        };
        #[cfg(target_os = "macos")]
        let direct_access = args.check_direct_access && !args.fake && availability.screen_recording_granted
            // SAFETY: The bridge takes no input and frees its own image.
            && unsafe { platform::macos::bridge::lmx_macos_check_direct_access() };
        #[cfg(not(target_os = "macos"))]
        let direct_access = false;
        let summary = serde_json::json!({
            "direct_access": direct_access,
            "os": availability.os,
            "companion_installed": availability.companion_installed,
            "screen_recording_granted": availability.screen_recording_granted,
            "accessibility_granted": availability.accessibility_granted,
            "virtual_mode_available": availability.virtual_mode_available,
            "virtual_backend": availability.virtual_backend,
            "hw_encoders": availability.hw_encoders,
            "openh264_available": availability.openh264_available,
            "diagnostics": availability.diagnostics,
            "screen_recording_help": availability.screen_recording_help,
            "accessibility_help": availability.accessibility_help,
            "linux_keyboard_unreadable": availability.linux_input_setup.is_some(),
        });
        write_line(std::io::stdout(), &summary.to_string());
        return ExitCode::SUCCESS;
    }

    let Some(raw_endpoint) = args
        .socket
        .or_else(|| std::env::var("LEAPMUX_COMPUTER_IPC").ok())
    else {
        write_line(
            std::io::stderr(),
            "leapmux-computer-use: missing --socket <path> or LEAPMUX_COMPUTER_IPC",
        );
        return ExitCode::from(2);
    };
    let endpoint = normalize_socket_endpoint(&raw_endpoint);

    let scene = args
        .fake_scene
        .map(|folder| Scene::load(std::path::Path::new(&folder)))
        .transpose();
    let scene = match scene {
        Ok(scene) => scene,
        Err(error) => {
            let message = format!("leapmux-computer-use: LeapMux cannot read the scene: {error}");
            write_line(std::io::stderr(), &message);
            return ExitCode::from(2);
        }
    };
    let fake = args.fake.then(|| FakeOptions {
        control_file: args.fake_control_file.map(std::path::PathBuf::from),
        scene,
    });

    #[cfg(target_os = "macos")]
    let result = if fake.is_some() {
        run_ipc_runtime(endpoint, fake, openh264_path)
    } else {
        // On macOS native mode, run AppKit on the main thread so the NSWindowSharingNone HUD
        // has a live Cocoa event loop while Tokio serves IPC on a dedicated worker thread.
        let ipc_thread = std::thread::spawn(move || {
            run_then(
                || run_ipc_runtime(endpoint, None, openh264_path),
                // SAFETY: Stops the Cocoa main loop when IPC ends. Without the call, a panic of
                // this thread leaves a process that serves nothing and never exits.
                || unsafe { platform::macos::bridge::lmx_macos_appkit_stop_main_loop() },
            )
        });
        // SAFETY: Runs NSApplication accessory runloop on the main thread until IPC exits.
        unsafe { platform::macos::bridge::lmx_macos_appkit_run_main_loop() };
        match ipc_thread.join() {
            Ok(res) => res,
            Err(_) => Err(std::io::Error::other("IPC runtime thread panicked")),
        }
    };

    #[cfg(not(target_os = "macos"))]
    let result = run_ipc_runtime(endpoint, fake, openh264_path);

    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(err) => {
            write_line(
                std::io::stderr(),
                &format!("leapmux-computer-use: IPC exited with error: {err}"),
            );
            ExitCode::FAILURE
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cli_parses_socket_and_fake_flags() {
        let parsed = parse_args([
            "leapmux-computer-use".into(),
            "--fake".into(),
            "--socket".into(),
            "/tmp/test.sock".into(),
            "--openh264".into(),
            "/cache/libopenh264.so".into(),
            "--fake-control-file".into(),
            "/tmp/fake.ctl".into(),
        ])
        .unwrap();
        assert!(parsed.fake);
        assert_eq!(parsed.socket.as_deref(), Some("/tmp/test.sock"));
        assert_eq!(parsed.openh264.as_deref(), Some("/cache/libopenh264.so"));
        assert_eq!(parsed.fake_control_file.as_deref(), Some("/tmp/fake.ctl"));
    }

    #[test]
    fn a_value_follows_its_flag_or_an_equals_sign_and_is_never_empty() {
        let parse = |args: &[&str]| {
            parse_args(
                ["leapmux-computer-use"]
                    .iter()
                    .chain(args)
                    .map(OsString::from),
            )
        };
        let parsed = parse(&["--socket=unix:/tmp/a=b.sock", "--openh264=/cache/lib.so"]).unwrap();
        assert_eq!(parsed.socket.as_deref(), Some("unix:/tmp/a=b.sock"));
        assert_eq!(parsed.openh264.as_deref(), Some("/cache/lib.so"));
        for flag in [
            "--socket",
            "--openh264",
            "--fake-control-file",
            "--fake-scene",
        ] {
            for args in [&[flag][..], &[flag, ""], &[&format!("{flag}=")]] {
                let error = parse(args).unwrap_err();
                assert!(error.starts_with(&format!("{flag} requires ")), "{error}");
            }
        }
        assert!(parse(&["--fake=1"]).is_err());
        assert!(parse(&["--check-direct-access"]).is_err());
        assert!(parse(&[
            "--diagnostics",
            "--request-screen-recording",
            "--check-direct-access"
        ])
        .is_err());
        assert!(
            parse(&["--diagnostics", "--check-direct-access"])
                .unwrap()
                .check_direct_access
        );
        assert!(!parse(&["--diagnostics"]).unwrap().check_direct_access);
        assert!(parse(&["--request-screen-recording"]).is_err());
        let request = parse(&["--diagnostics", "--request-screen-recording"]).unwrap();
        assert!(request.request_screen_recording);
        assert!(!parse(&["--diagnostics"]).unwrap().request_screen_recording);
        let perms = parse(&["--permissions", "--pid-file", "/tmp/helper.pid"]).unwrap();
        assert!(perms.show_permissions);
        assert_eq!(perms.pid_file.as_deref(), Some("/tmp/helper.pid"));
        assert!(
            parse(&["--permissions", "--request-screen-recording"])
                .unwrap()
                .request_screen_recording
        );
        assert!(
            parse(&["--permissions", "--check-direct-access"])
                .unwrap()
                .check_direct_access
        );
        assert!(parse(&["--permissions", "--diagnostics"]).is_err());
        assert!(parse(&["--permissions", "--socket", "/tmp/c.sock"]).is_err());
    }

    #[cfg(unix)]
    #[test]
    fn an_argument_that_is_not_unicode_is_refused() {
        use std::os::unix::ffi::OsStringExt;

        let invalid = OsString::from_vec(b"/tmp/\xFF.sock".to_vec());
        let error = parse_args(["leapmux-computer-use".into(), "--socket".into(), invalid]);
        assert!(error.unwrap_err().contains("not valid Unicode"));
    }

    #[test]
    fn normalize_socket_endpoint_strips_locallisten_schemes() {
        assert_eq!(
            normalize_socket_endpoint("unix:/run/user/1000/computer.sock"),
            "/run/user/1000/computer.sock"
        );
        assert_eq!(
            normalize_socket_endpoint("npipe:leapmux-computer-abcd"),
            r"\\.\pipe\leapmux-computer-abcd"
        );
        assert_eq!(normalize_socket_endpoint("/tmp/raw.sock"), "/tmp/raw.sock");
    }

    #[test]
    fn cli_rejects_unknown_argument() {
        assert!(parse_args(["leapmux-computer-use".into(), "--bogus".into()]).is_err());
    }

    #[test]
    fn cli_rejects_the_options_of_the_fake_backend_in_native_mode() {
        for flag in ["--fake-control-file", "--fake-scene"] {
            let args = [
                "leapmux-computer-use",
                "--socket",
                "/tmp/test.sock",
                flag,
                "/tmp/fake",
            ];
            let error = parse_args(args.map(OsString::from)).unwrap_err();
            assert_eq!(error, format!("{flag} requires --fake"));
        }
    }

    #[test]
    fn a_panic_of_the_ipc_thread_still_runs_its_exit_action() {
        let exits = std::sync::atomic::AtomicUsize::new(0);
        let count = || {
            exits.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        };
        assert_eq!(run_then(|| 7, count), 7);
        assert_eq!(exits.load(std::sync::atomic::Ordering::SeqCst), 1);
        let panicked = std::thread::scope(|scope| {
            scope
                .spawn(|| run_then(|| panic!("a panic of the test"), count))
                .join()
        });
        assert!(panicked.is_err());
        assert_eq!(exits.load(std::sync::atomic::Ordering::SeqCst), 2);
    }

    #[cfg(unix)]
    #[tokio::test]
    async fn each_signal_that_ends_a_process_completes_the_shutdown() {
        for signal in [libc::SIGINT, libc::SIGTERM, libc::SIGHUP] {
            let shutdown = shutdown_signal().unwrap();
            // SAFETY: `shutdown_signal` installed a handler for the signal, so the process
            // does not end.
            assert_eq!(unsafe { libc::raise(signal) }, 0);
            tokio::time::timeout(std::time::Duration::from_secs(5), shutdown)
                .await
                .expect("the signal completes the shutdown");
        }
    }
}
