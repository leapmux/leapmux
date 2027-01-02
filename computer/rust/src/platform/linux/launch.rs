//! The start of a program on a desktop.

use std::io::{self, Write as _};
use std::path::Path;
use std::process::{Command, ExitStatus, Stdio};
use std::sync::mpsc::{self, RecvTimeoutError};
use std::time::{Duration, Instant};

use super::desktop_window::applications;
use super::error_output::ErrorOutput;
use super::isolated::ACCESSIBILITY_VARIABLES;
use super::program_scope::ServiceManager;
use super::tool::find_tool;
use super::{LinuxBackend, LinuxSession};
use crate::backend::BackendError;
use crate::platform::action;
use crate::proto::leapmux::v1::{ComputerSessionMode, RpcErrorReason};
use crate::runner::Meanwhile;
use crate::session::InputPermit;

/// How long the start of a program waits for its first window.
const START_LIMIT: Duration = Duration::from_secs(2);

/// Why a program does not run.
#[derive(Debug)]
pub(super) enum StartError {
    NotStarted(io::Error),
    /// The program failed. The text is its last message.
    Ended(ExitStatus, Option<String>),
}

/// The place of a program that must stay when systemd stops LeapMux.
#[derive(Clone)]
struct Scope {
    manager: ServiceManager,
    /// The name of the application.
    name: String,
}

/// A program that started, until its first window.
struct StartedProgram {
    /// Gets the result of the program.
    exit: mpsc::Receiver<io::Result<ExitStatus>>,
    /// `None` after the end of the wait.
    errors: Option<ErrorOutput>,
    scope: Option<Scope>,
    next_check: Instant,
    deadline: Instant,
}

/// Starts a program.
///
/// The program lives on its own: it is in a session of its own, so it ends neither with LeapMux nor
/// with the process that it started from. Without `scope`, systemd ends it together with LeapMux.
/// LeapMux keeps the end of its standard error until the first window, and no other output.
///
/// # Errors
/// Returns an error when the program does not start.
fn start(
    command: &mut Command,
    scope: Option<Scope>,
    permit: &InputPermit,
) -> Result<StartedProgram, StartError> {
    let (errors, error_output) = ErrorOutput::new().map_err(StartError::NotStarted)?;
    command
        .envs(ACCESSIBILITY_VARIABLES)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(error_output);
    let exit = start_process(command, scope.as_ref(), || !permit.is_ended());
    // The output ends with the program, and not with the command.
    command.stderr(Stdio::null());
    let now = Instant::now();
    Ok(StartedProgram {
        exit: exit.map_err(StartError::NotStarted)?,
        errors: Some(errors),
        scope,
        next_check: now,
        deadline: now + START_LIMIT,
    })
}

/// Starts a process in a session of its own, and returns what gets its result. See also
/// `ServiceManager::start`.
fn start_process(
    command: &mut Command,
    scope: Option<&Scope>,
    may_run: impl Fn() -> bool + Send,
) -> io::Result<mpsc::Receiver<io::Result<ExitStatus>>> {
    use_own_session(command);
    let mut process = match scope {
        Some(Scope { manager, name }) => manager.start(command, name, may_run),
        None => command.spawn(),
    }?;
    let (sender, exit) = mpsc::channel();
    // Nobody else collects the process when it ends, also long after this call.
    std::thread::spawn(move || sender.send(process.wait()));
    Ok(exit)
}

impl StartedProgram {
    /// Waits for a moment, and returns whether the wait for the first window is over: `has_opened`
    /// reports the window, or the time limit is over.
    ///
    /// A program without a window is no error, and neither is one that starts another program and ends.
    ///
    /// # Errors
    /// Returns an error when the program failed before it opened a window.
    fn has_settled(&mut self, has_opened: impl FnOnce() -> bool) -> Result<bool, StartError> {
        /// A list of the windows costs some questions to the desktop.
        const CHECK_INTERVAL: Duration = Duration::from_millis(50);
        const MOMENT: Duration = Duration::from_millis(10);
        let exit = self.exit.recv_timeout(MOMENT);
        if let Some(errors) = &mut self.errors {
            errors.take();
        }
        match exit {
            Ok(Ok(status)) if !status.success() => {
                let errors = self.errors.as_ref();
                let last_line = errors.and_then(ErrorOutput::last_line);
                return Err(StartError::Ended(status, last_line));
            }
            Ok(_) | Err(RecvTimeoutError::Timeout) => {}
            Err(RecvTimeoutError::Disconnected) => std::thread::sleep(MOMENT),
        }
        let now = Instant::now();
        if now < self.next_check {
            return Ok(false);
        }
        self.next_check = now + CHECK_INTERVAL;
        Ok(has_opened() || now >= self.deadline)
    }

    /// The last message of a program whose processes all ended.
    fn final_message(&self) -> Option<String> {
        let errors = self.errors.as_ref().filter(|errors| errors.is_closed())?;
        errors.last_line()
    }
}

impl Drop for StartedProgram {
    /// The program continues, also when the stop shortcut ended the wait for its window.
    fn drop(&mut self) {
        let Some(errors) = self.errors.take() else {
            return;
        };
        let scope = self.scope.as_ref();
        let left = errors.leave(|reader| start_process(reader, scope, || true).map(drop));
        if let Err(error) = left {
            let _ = writeln!(
                io::stderr(),
                "leapmux-computer-use: a program can end at its next message, because nobody reads it: \
                 {error}"
            );
        }
    }
}

impl LinuxBackend {
    /// Opens an installed application by the ID of its desktop entry. Returns the same as
    /// `start_program`.
    ///
    /// # Errors
    /// Returns an error when no application has the ID, or when the desktop cannot start one. See also
    /// `start_program`.
    pub(super) fn open_application(
        &mut self,
        tab_id: &str,
        permit: &InputPermit,
        id: &str,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Option<String>, BackendError> {
        /// The exit code of `gtk-launch` for an ID without an installed application.
        const NO_APPLICATION: i32 = 2;
        let gtk_launch = find_tool("gtk-launch").map_err(|error| {
            BackendError::unavailable(format!("The application cannot be opened: {error}"))
        })?;
        let mut command = self.session_mut(tab_id)?.program(&gtk_launch)?;
        command.args(["--", id]);
        let explain = |error| match error {
            StartError::Ended(status, _) if status.code() == Some(NO_APPLICATION) => {
                BackendError::not_found(format!(
                    "no installed application has the ID {id}. The ID is the name of its desktop \
                     entry, such as google-chrome for google-chrome.desktop"
                ))
            }
            error => error.explain("gtk-launch"),
        };
        self.start_program((tab_id, permit), (&mut command, id), explain, meanwhile)
    }

    /// Runs a program with its arguments in the home directory of the user. Returns the same as
    /// `start_program`.
    ///
    /// # Errors
    /// Returns an error when the program does not start, or when it fails at once. See also
    /// `start_program`.
    pub(super) fn run_program(
        &mut self,
        tab_id: &str,
        permit: &InputPermit,
        args: &[String],
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Option<String>, BackendError> {
        let (program, args) = args
            .split_first()
            .filter(|(program, _)| !program.is_empty())
            .ok_or_else(|| BackendError::invalid_argument("give the program to run"))?;
        let mut command = self.session_mut(tab_id)?.program(Path::new(program))?;
        command.args(args);
        // Without the arguments, because they can hold a secret.
        let name = Path::new(program).file_name().unwrap_or(program.as_ref());
        let name = name.to_string_lossy();
        let explain = |error: StartError| error.explain(&name);
        self.start_program((tab_id, permit), (&mut command, &name), explain, meanwhile)
    }

    /// Starts a program, and waits for a short time until the desktop has a new window. The command has
    /// the name of its application. Returns the last message of a program that ended without a window,
    /// and without a failure: `gtk-launch` itself succeeds when the application fails later.
    ///
    /// # Errors
    /// Returns an error when the program does not start, or when it fails before it opens a window. When
    /// the permit ends during the wait, such as after the stop shortcut, it returns that reason at once,
    /// and the program continues.
    fn start_program(
        &mut self,
        (tab_id, permit): (&str, &InputPermit),
        (command, name): (&mut Command, &str),
        explain: impl FnOnce(StartError) -> BackendError,
        meanwhile: &mut Meanwhile<'_>,
    ) -> Result<Option<String>, BackendError> {
        let manager = self.service_manager.clone();
        let name = name.to_owned();
        let session = self.session_mut(tab_id)?;
        let before = session.window_ids();
        // The programs of a virtual desktop end with it.
        let is_physical = session.mode == ComputerSessionMode::Physical;
        let scope = is_physical.then_some(Scope { manager, name });
        permit.check()?;
        let started = start(command, scope, permit);
        let mut program = match started {
            Ok(program) => program,
            Err(error) => {
                permit.check()?;
                return Err(explain(error));
            }
        };
        loop {
            let session = self.session_mut(tab_id)?;
            let mut has_window = false;
            let has_opened = || {
                has_window = session.window_ids().iter().any(|id| !before.contains(id));
                has_window
            };
            match program.has_settled(has_opened) {
                Ok(false) => {}
                Ok(true) => return Ok(program.final_message().filter(|_| !has_window)),
                Err(error) => return Err(explain(error)),
            }
            meanwhile.poll(self);
            permit.check()?;
        }
    }
}

impl LinuxSession {
    /// Prepares a program for the desktop of the session. On a physical desktop, it has the
    /// environment of the user.
    fn program(&self, binary: &Path) -> Result<Command, BackendError> {
        let mut command = match (self.mode, &self.isolated, &self.x11) {
            (ComputerSessionMode::Virtual, Some(isolated), _) => {
                isolated.program(binary).map_err(|error| {
                    BackendError::unavailable(format!("The program cannot start: {error}"))
                })?
            }
            (ComputerSessionMode::Physical, _, Some(x11)) => x11.program(binary),
            _ => return Err(action::unavailable()),
        };
        let home = std::env::var_os("HOME").filter(|home| Path::new(home).is_dir());
        if let Some(home) = home {
            command.current_dir(home);
        }
        Ok(command)
    }

    fn window_ids(&self) -> Vec<String> {
        let windows = self.windows().unwrap_or_default();
        let ids = applications(&windows).map(|window| window.info.window_id.clone());
        ids.collect()
    }
}

impl StartError {
    fn explain(self, name: &str) -> BackendError {
        match self {
            Self::NotStarted(error) if error.kind() == io::ErrorKind::NotFound => {
                BackendError::not_found(format!("the program {name} was not found"))
            }
            Self::NotStarted(error) => {
                BackendError::unavailable(format!("the program {name} did not start: {error}"))
            }
            Self::Ended(status, last_line) => {
                let last_line =
                    last_line.map_or_default(|line| format!(". Its last message: {line}"));
                BackendError::failed_precondition(
                    RpcErrorReason::Unspecified,
                    format!("the program {name} ended at once ({status}){last_line}"),
                )
            }
        }
    }
}

/// Makes the program the leader of a new session, so that a signal for the process group of its
/// parent does not reach it.
fn use_own_session(command: &mut Command) {
    use std::os::unix::process::CommandExt;
    // SAFETY: After `fork`, the closure runs only one system call, which is safe in a copy of a
    // process with several threads. It allocates nothing.
    unsafe {
        command.pre_exec(|| {
            if libc::setsid() == -1 {
                return Err(io::Error::last_os_error());
            }
            Ok(())
        });
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Starts a program, and waits as `start_program` does.
    fn start(
        command: &mut Command,
        mut has_opened: impl FnMut() -> bool,
    ) -> Result<(), StartError> {
        let mut program = super::start(command, None, &InputPermit::for_test())?;
        while !program.has_settled(&mut has_opened)? {}
        Ok(())
    }

    fn shell(script: &str, report: &Path) -> Command {
        let mut command = Command::new("/bin/sh");
        command.args(["-c", script]).env("REPORT", report);
        command
    }

    /// Waits for the complete line that a program writes.
    fn read_line(report: &Path) -> String {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            let text = std::fs::read_to_string(report).unwrap_or_default();
            if let Some(line) = text.strip_suffix('\n') {
                return line.into();
            }
            assert!(Instant::now() < deadline, "the program wrote nothing");
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    fn is_absent(pid: &str) -> bool {
        !Path::new("/proc").join(pid).exists()
    }

    #[test]
    fn a_program_runs_in_its_own_session_and_shows_its_elements() {
        let directory = tempfile::tempdir().unwrap();
        let report = directory.path().join("report");
        let script = r#"echo "$$ $(ps -o sid= -p $$ | tr -d ' ') $GNOME_ACCESSIBILITY $QT_LINUX_ACCESSIBILITY_ALWAYS_ON" > "$REPORT""#;
        start(&mut shell(script, &report), || report.exists()).unwrap();
        let line = read_line(&report);
        let fields: Vec<_> = line.split(' ').collect();
        assert_eq!(fields[0], fields[1], "{line}");
        assert_eq!(fields[2..], ["1", "1"]);
        // The ended program is no zombie.
        let deadline = Instant::now() + Duration::from_secs(10);
        while !is_absent(fields[0]) {
            assert!(Instant::now() < deadline);
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    #[test]
    fn a_variable_of_the_caller_wins() {
        let directory = tempfile::tempdir().unwrap();
        let report = directory.path().join("report");
        let mut command = Command::new("env");
        command
            .args(["GNOME_ACCESSIBILITY=0", "/bin/sh", "-c"])
            .arg(r#"echo "$GNOME_ACCESSIBILITY" > "$REPORT""#)
            .env("REPORT", &report);
        start(&mut command, || report.exists()).unwrap();
        assert_eq!(read_line(&report), "0");
    }

    #[test]
    fn a_program_that_fails_at_once_is_an_error() {
        let nowhere = Path::new("");
        let error = start(&mut shell("exit 3", nowhere), || false).unwrap_err();
        assert!(matches!(error, StartError::Ended(status, None) if status.code() == Some(3)));
        let error = start(&mut Command::new("leapmux-no-such-program"), || false).unwrap_err();
        assert!(
            matches!(&error, StartError::NotStarted(error) if error.kind() == io::ErrorKind::NotFound),
            "{error:?}"
        );
    }

    #[test]
    fn a_program_that_fails_at_once_tells_its_last_message() {
        let nowhere = Path::new("");
        let script = "echo starting >&2; echo 'cannot track application process' >&2; exit 46";
        let error = start(&mut shell(script, nowhere), || false).unwrap_err();
        let message = error.explain("firefox").message;
        assert_eq!(
            message,
            "the program firefox ended at once (exit status: 46). Its last message: cannot track \
             application process"
        );
    }

    /// The system ends a program that writes to a closed pipe, and stops it at a full one.
    #[test]
    fn a_program_that_continues_can_write_messages_without_a_limit() {
        let directory = tempfile::tempdir().unwrap();
        let report = directory.path().join("report");
        // Each message is far larger than a pipe.
        let script = r#"sleep 0.3
            for i in 1 2 3; do head -c 1000000 /dev/zero >&2 || exit 9; done
            echo "$$" > "$REPORT""#;
        start(&mut shell(script, &report), || true).unwrap();
        let process = read_line(&report);
        // The program that reads the messages ends with it.
        let is_reader = |entry: std::io::Result<std::fs::DirEntry>| {
            let stat = std::fs::read_to_string(entry.unwrap().path().join("stat"));
            stat.is_ok_and(|stat| {
                let fields: Vec<_> = stat.rsplit(") ").next().unwrap().split(' ').collect();
                let parent = std::process::id().to_string();
                stat.contains("(cat)") && fields[1] == parent && fields[0] != "Z"
            })
        };
        let deadline = Instant::now() + Duration::from_secs(10);
        while !is_absent(&process) || std::fs::read_dir("/proc").unwrap().any(is_reader) {
            assert!(Instant::now() < deadline);
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    #[test]
    fn a_program_that_starts_another_one_and_ends_waits_for_its_window() {
        let directory = tempfile::tempdir().unwrap();
        let report = directory.path().join("report");
        let script =
            r#"(sleep 0.3; echo "$(exec sh -c 'echo $PPID')" > "$REPORT"; sleep 30) & exit 0"#;
        let started = Instant::now();
        start(&mut shell(script, &report), || report.exists()).unwrap();
        assert!(report.exists() && started.elapsed() < START_LIMIT);
        let pid: libc::pid_t = read_line(&report).parse().unwrap();
        // SAFETY: The call has no memory argument.
        let is_running = unsafe { libc::kill(pid, libc::SIGKILL) } == 0;
        assert!(is_running, "the second program continues");
    }

    #[test]
    fn a_program_without_a_window_holds_the_caller_only_up_to_the_limit() {
        let started = Instant::now();
        start(&mut shell("exec sleep 5", Path::new("")), || false).unwrap();
        assert!(started.elapsed() < START_LIMIT * 2);
    }
}
