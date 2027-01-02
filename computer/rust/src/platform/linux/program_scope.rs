//! A systemd scope for each program on the desktop of the user.
//!
//! When a service stops, systemd ends each process in its control group, also one in a session of its
//! own. LeapMux can run as a service. Without a scope, its stop or its upgrade would end the programs
//! of the user, with their unsaved work. GNOME and KDE also start each application in a scope.

use std::io::{self, PipeReader, PipeWriter, Read, Write};
use std::os::fd::AsRawFd;
use std::process::{Child, Command};
use std::time::{Duration, Instant, SystemTime};

use zbus::blocking::connection::Builder;
use zbus::zvariant::Value;

use super::dbus::connect;
use super::time_limit::call_within;

/// How long a program waits for its scope before it starts without one. A system without systemd
/// answers at once.
const LIMIT: Duration = Duration::from_secs(1);

/// The service manager of the user.
#[derive(Clone, Default)]
pub(super) struct ServiceManager {
    /// The address of the bus in a test. `None` is the bus of the user.
    pub(super) address: Option<String>,
}

impl ServiceManager {
    /// Starts a program in a scope of its own. `name` is the one of the application.
    ///
    /// The process waits for the scope before it runs the program, because a process that the program
    /// creates before that would stay with LeapMux.
    ///
    /// # Errors
    /// Returns the error of the start. When `may_run` returns false after the wait, the program does
    /// not start, and the error is `ECANCELED`.
    pub(super) fn start(
        &self,
        command: &mut Command,
        name: &str,
        may_run: impl Fn() -> bool + Send,
    ) -> io::Result<Child> {
        let (mut process, tell_process) = io::pipe()?;
        let (answer, mut tell_answer) = io::pipe()?;
        wait_before_program(command, &tell_process, &answer, &tell_answer);
        std::thread::scope(|scope| {
            scope.spawn(move || {
                let mut id = [0; 4];
                // Nobody writes when the system cannot create the process.
                if process.read_exact(&mut id).is_ok() {
                    self.create_scope(u32::from_ne_bytes(id), name);
                    let _ = tell_answer.write_all(&[u8::from(!may_run())]);
                }
            });
            // This call returns after the process runs the program.
            let program = command.spawn();
            drop(tell_process);
            program
        })
    }

    /// Moves a process into a new scope. Without systemd, it stays where it is.
    fn create_scope(&self, process: u32, name: &str) {
        let address = self.address.clone();
        let unit = unit_name(name, process);
        let deadline = Instant::now() + LIMIT;
        let _ = call_within(LIMIT, move || {
            let before = control_group(process);
            request_scope(address, &unit, process)?;
            // The manager moves the process a moment after its answer.
            while control_group(process) == before && Instant::now() < deadline {
                std::thread::sleep(Duration::from_millis(1));
            }
            zbus::Result::Ok(())
        });
    }
}

fn request_scope(address: Option<String>, unit: &str, process: u32) -> zbus::Result<()> {
    type Properties<'a> = Vec<(&'a str, Value<'a>)>;
    let bus = connect(move || match address {
        Some(address) => Builder::address(address.as_str()),
        None => Builder::session(),
    })?;
    let properties: Properties<'_> = vec![
        ("PIDs", vec![process].into()),
        ("Slice", "app.slice".into()),
        // Also a scope whose program failed goes away.
        ("CollectMode", "inactive-or-failed".into()),
    ];
    let other_units: Vec<(&str, Properties<'_>)> = Vec::new();
    bus.call_method(
        Some("org.freedesktop.systemd1"),
        "/org/freedesktop/systemd1",
        Some("org.freedesktop.systemd1.Manager"),
        "StartTransientUnit",
        &(unit, "fail", properties, other_units),
    )
    .map(drop)
}

fn control_group(process: u32) -> Option<String> {
    std::fs::read_to_string(format!("/proc/{process}/cgroup")).ok()
}

/// The name of a scope, in the form that desktops use: the program that started it, the application,
/// and a part that no other scope has.
fn unit_name(name: &str, process: u32) -> String {
    use std::fmt::Write as _;
    /// A unit name has at most 255 characters.
    const MAX_BYTES: usize = 50;
    let mut escaped = String::new();
    for byte in name.bytes().take(MAX_BYTES) {
        if byte.is_ascii_alphanumeric() || matches!(byte, b'_' | b'.') {
            escaped.push(byte.into());
        } else {
            let _ = write!(escaped, "\\x{byte:02x}");
        }
    }
    let time = SystemTime::now().duration_since(SystemTime::UNIX_EPOCH);
    let time = time.unwrap_or_default().as_nanos();
    format!("app-leapmux-{escaped}-{process}_{time}.scope")
}

/// Lets the new process write its number, and wait for the answer before it runs the program.
fn wait_before_program(
    command: &mut Command,
    tell_process: &PipeWriter,
    answer: &PipeReader,
    tell_answer: &PipeWriter,
) {
    use std::os::unix::process::CommandExt;
    let (tell_process, answer) = (tell_process.as_raw_fd(), answer.as_raw_fd());
    let tell_answer = tell_answer.as_raw_fd();
    // SAFETY: After `fork`, the closure runs only system calls, which are safe in a copy of a process
    // with several threads. It allocates nothing. The caller keeps the three pipes open until the
    // process runs the program, and each pointer is valid for the given size.
    unsafe {
        command.pre_exec(move || {
            // With this copy, the pipe would stay open after the end of LeapMux.
            libc::close(tell_answer);
            let process = libc::getpid().to_ne_bytes();
            libc::write(tell_process, process.as_ptr().cast(), process.len());
            let mut is_refused = 0_u8;
            while libc::read(answer, (&raw mut is_refused).cast(), 1) == -1
                && io::Error::last_os_error().kind() == io::ErrorKind::Interrupted
            {}
            if is_refused == 0 {
                Ok(())
            } else {
                Err(io::Error::from_raw_os_error(libc::ECANCELED))
            }
        });
    }
}

#[cfg(test)]
pub(super) mod tests {
    use std::path::{Path, PathBuf};
    use std::process::Stdio;
    use std::sync::{Arc, Mutex};

    use zbus::zvariant::{OwnedObjectPath, OwnedValue};

    use super::*;
    use crate::platform::linux::test_bus::TestBus;
    use crate::session::InputPermit;
    use crate::stop::StopSignal;

    /// A scope that a program got: its name, its process, and whether the program had run already.
    pub(in crate::platform::linux) type Scope = (String, u32, bool);

    /// A service manager that keeps its requests.
    pub(in crate::platform::linux) struct FakeManager {
        pub(in crate::platform::linux) scopes: Arc<Mutex<Vec<Scope>>>,
        pub(in crate::platform::linux) manager: ServiceManager,
        _service: zbus::blocking::Connection,
        _bus: TestBus,
    }

    struct Manager {
        scopes: Arc<Mutex<Vec<Scope>>>,
        /// The file that the program writes.
        report: PathBuf,
        answer_delay: Duration,
    }

    #[zbus::interface(name = "org.freedesktop.systemd1.Manager")]
    impl Manager {
        fn start_transient_unit(
            &self,
            name: String,
            mode: &str,
            properties: Vec<(String, OwnedValue)>,
            other_units: Vec<(String, Vec<(String, OwnedValue)>)>,
        ) -> OwnedObjectPath {
            assert!(mode == "fail" && other_units.is_empty());
            let mut properties = properties.into_iter();
            let processes = properties.find(|(name, _)| name == "PIDs").unwrap().1;
            let processes: Vec<u32> = processes.try_into().unwrap();
            let has_run = self.report.exists();
            self.scopes
                .lock()
                .unwrap()
                .push((name, processes[0], has_run));
            std::thread::sleep(self.answer_delay);
            OwnedObjectPath::try_from("/org/freedesktop/systemd1/job/1").unwrap()
        }
    }

    impl FakeManager {
        /// Returns `None` on a host without `dbus-daemon`.
        pub(in crate::platform::linux) fn start(
            report: &Path,
            answer_delay: Duration,
        ) -> Option<Self> {
            let bus = TestBus::start()?;
            let scopes = Arc::default();
            let manager = Manager {
                scopes: Arc::clone(&scopes),
                report: report.into(),
                answer_delay,
            };
            let service = bus.builder().name("org.freedesktop.systemd1").unwrap();
            let service = service
                .serve_at("/org/freedesktop/systemd1", manager)
                .unwrap()
                .build()
                .unwrap();
            Some(Self {
                scopes,
                manager: ServiceManager {
                    address: Some(bus.address.clone()),
                },
                _service: service,
                _bus: bus,
            })
        }
    }

    /// Runs a program that writes its process into `report`.
    fn run(
        manager: &ServiceManager,
        report: &Path,
        permit: &InputPermit,
    ) -> io::Result<Option<String>> {
        let mut command = Command::new("/bin/sh");
        command
            .args(["-c", r#"echo "$$" > "$REPORT""#])
            .env("REPORT", report)
            .stdin(Stdio::null());
        let mut program = manager.start(&mut command, "text-editor", || !permit.is_ended())?;
        assert!(program.wait().unwrap().success());
        Ok(std::fs::read_to_string(report).ok())
    }

    #[test]
    fn a_program_is_in_its_scope_before_it_runs() {
        let directory = tempfile::tempdir().unwrap();
        let report = directory.path().join("report");
        let Some(fake) = FakeManager::start(&report, Duration::ZERO) else {
            return;
        };
        let process = run(&fake.manager, &report, &InputPermit::for_test());
        let process: u32 = process.unwrap().unwrap().trim().parse().unwrap();
        let scopes = fake.scopes.lock().unwrap();
        let [(name, moved, had_run)] = &scopes[..] else {
            panic!("{scopes:?}");
        };
        assert_eq!((*moved, *had_run), (process, false));
        let (start, end) = (format!("app-leapmux-text\\x2deditor-{process}_"), ".scope");
        assert!(name.starts_with(&start) && name.ends_with(end), "{name}");
    }

    #[test]
    fn a_program_starts_also_without_a_scope() {
        let directory = tempfile::tempdir().unwrap();
        let report = |name: &str| directory.path().join(name);
        let Some(bus) = TestBus::start() else {
            return;
        };
        // No service manager is on the first bus, and the second one answers too late.
        let absent = ServiceManager {
            address: Some(bus.address.clone()),
        };
        let started = Instant::now();
        assert!(run(&absent, &report("absent"), &InputPermit::for_test())
            .unwrap()
            .is_some());
        assert!(started.elapsed() < LIMIT);
        let silent = FakeManager::start(&report("silent"), LIMIT * 3).unwrap();
        assert!(
            run(&silent.manager, &report("silent"), &InputPermit::for_test())
                .unwrap()
                .is_some()
        );
    }

    #[test]
    fn a_program_never_runs_when_the_stop_shortcut_comes_during_the_wait_for_its_scope() {
        let directory = tempfile::tempdir().unwrap();
        let report = directory.path().join("report");
        let Some(fake) = FakeManager::start(&report, LIMIT / 2) else {
            return;
        };
        let stop = StopSignal::new();
        let permit = InputPermit::until_stop(stop.permit());
        let scopes = fake.scopes.clone();
        let user = std::thread::spawn(move || {
            while scopes.lock().unwrap().is_empty() {
                std::thread::sleep(Duration::from_millis(1));
            }
            stop.press();
        });
        let error = run(&fake.manager, &report, &permit).unwrap_err();
        assert_eq!(error.raw_os_error(), Some(libc::ECANCELED));
        assert!(!report.exists());
        user.join().unwrap();
    }

    #[test]
    fn a_program_that_does_not_exist_is_still_an_error() {
        let manager = ServiceManager::default();
        let mut command = Command::new("leapmux-no-such-program");
        let error = manager.start(&mut command, "x", || true);
        assert_eq!(error.unwrap_err().kind(), io::ErrorKind::NotFound);
    }
}
