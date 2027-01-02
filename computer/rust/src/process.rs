//! Runs another program with a time limit.
//!
//! The thread that waits for the result can hold each session. So a program that hangs must never hold
//! that thread.

use std::io::{self, Read, Write};
use std::process::{Child, Command, ExitStatus, Stdio};
use std::sync::mpsc::{self, Receiver, RecvTimeoutError};
use std::time::{Duration, Instant};

/// Maximum size of each output stream of a program.
const MAX_OUTPUT_BYTES: usize = 64 * 1024 * 1024;

/// Pause between two checks of a running program.
const CHECK_INTERVAL: Duration = Duration::from_millis(2);

/// Maximum time for the rest of the output, after this process ended the program.
const REST_LIMIT: Duration = Duration::from_millis(500);

/// How a program ended, and what it wrote until then.
pub struct Ended {
    /// - `TimedOut` at the deadline, and `Interrupted` when nobody needs the program any more. The
    ///   program has then ended.
    /// - `InvalidData` for an output stream above 64 MiB
    pub status: io::Result<ExitStatus>,
    pub stdout: Vec<u8>,
    #[cfg_attr(
        not(any(target_os = "linux", test)),
        expect(dead_code, reason = "only `run_with_limit` returns it")
    )]
    pub stderr: Vec<u8>,
}

/// Runs `command` until it ends, for at most `limit`, and returns its status and output.
///
/// `input` becomes the standard input, and the program gets an empty one without it.
///
/// For the output, see `run`.
///
/// # Errors
/// As `run`, and the errors of `Ended`.
#[cfg(any(target_os = "linux", test))]
pub fn run_with_limit(
    command: &mut Command,
    input: Option<Vec<u8>>,
    limit: Duration,
) -> io::Result<std::process::Output> {
    let input = input.map(|input| Input {
        parts: vec![input],
        stays_open: false,
    });
    let ended = run(command, input, Instant::now() + limit, || true)?;
    Ok(std::process::Output {
        status: ended.status?,
        stdout: ended.stdout,
        stderr: ended.stderr,
    })
}

/// What a program gets as its standard input.
pub struct Input {
    /// The program gets one part after the other.
    pub parts: Vec<Vec<u8>>,
    /// The program reaches the end of its input only after the end of this process, or never. So a
    /// program that waits for it does not stay behind, also after a crash of this process.
    pub stays_open: bool,
}

/// Runs `command` until it ends. It ends the program at `deadline`, and as soon as `is_needed` returns
/// false.
///
/// This function collects each output stream that is `Stdio::piped()` in `command`. For a program
/// that leaves a process behind, such as one that serves the clipboard, use `Stdio::null()` for
/// both streams. Otherwise the process keeps them open, and the call fails at the limit.
///
/// # Errors
/// `NotFound` and the other errors of a start, when the program does not start
pub fn run(
    command: &mut Command,
    input: Option<Input>,
    deadline: Instant,
    is_needed: impl Fn() -> bool,
) -> io::Result<Ended> {
    let mut child = command
        .stdin(if input.is_some() {
            Stdio::piped()
        } else {
            Stdio::null()
        })
        .spawn()?;
    // The pipes have a limited size, so a thread serves each one while the program runs.
    let _open_input = child
        .stdin
        .take()
        .zip(input)
        .and_then(|(mut stdin, input)| {
            let writer = std::thread::spawn(move || {
                for part in input.parts {
                    // A program can end without reading its complete input. Its status tells the result.
                    if stdin.write_all(&part).is_err() {
                        break;
                    }
                }
                stdin
            });
            // The input closes after its last part without this handle, and otherwise with this handle.
            input.stays_open.then_some(writer)
        });
    let stdout_parts = child.stdout.take().map(collect);
    let stderr_parts = child.stderr.take().map(collect);
    let status = wait(&mut child, deadline, is_needed);
    let limit = if status.is_ok() {
        deadline
    } else {
        // Both calls do nothing to a program that `wait` has already collected.
        let _ = child.kill();
        let _ = child.wait();
        Instant::now() + REST_LIMIT
    };
    let (mut stdout, mut stderr) = (Vec::new(), Vec::new());
    let received = receive(stdout_parts, limit, &mut stdout)
        .and_then(|()| receive(stderr_parts, limit, &mut stderr));
    Ok(Ended {
        status: status.and_then(|status| received.map(|()| status)),
        stdout,
        stderr,
    })
}

fn wait(
    child: &mut Child,
    deadline: Instant,
    is_needed: impl Fn() -> bool,
) -> io::Result<ExitStatus> {
    loop {
        if let Some(status) = child.try_wait()? {
            return Ok(status);
        }
        if Instant::now() >= deadline {
            return Err(timed_out());
        }
        if !is_needed() {
            return Err(io::Error::new(
                io::ErrorKind::Interrupted,
                "nobody needs the result of the program any more",
            ));
        }
        std::thread::sleep(CHECK_INTERVAL);
    }
}

/// Reads `stream` in parts. The receiver ends with the stream.
fn collect(stream: impl Read + Send + 'static) -> Receiver<io::Result<Vec<u8>>> {
    let (sender, receiver) = mpsc::channel();
    // Nobody takes the parts while the program runs, so they need a limit here.
    let mut stream = stream.take(MAX_OUTPUT_BYTES as u64 + 1);
    std::thread::spawn(move || {
        let mut buffer = vec![0; 64 * 1024];
        loop {
            let part = match stream.read(&mut buffer) {
                Ok(0) => break,
                Ok(size) => Ok(buffer[..size].to_vec()),
                Err(error) if error.kind() == io::ErrorKind::Interrupted => continue,
                Err(error) => Err(error),
            };
            let is_last = part.is_err();
            // The receiver is absent after an error of the other stream.
            if sender.send(part).is_err() || is_last {
                break;
            }
        }
    });
    receiver
}

/// Adds the parts of a stream to `output` until the stream ends. After an error, `output` has what
/// arrived before.
fn receive(
    parts: Option<Receiver<io::Result<Vec<u8>>>>,
    deadline: Instant,
    output: &mut Vec<u8>,
) -> io::Result<()> {
    let Some(parts) = parts else {
        return Ok(());
    };
    loop {
        let time_left = deadline.saturating_duration_since(Instant::now());
        match parts.recv_timeout(time_left) {
            Ok(part) => output.append(&mut part?),
            Err(RecvTimeoutError::Disconnected) => return Ok(()),
            Err(RecvTimeoutError::Timeout) => return Err(timed_out()),
        }
        if output.len() > MAX_OUTPUT_BYTES {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "the output of the program is too large",
            ));
        }
    }
}

fn timed_out() -> io::Error {
    io::Error::new(
        io::ErrorKind::TimedOut,
        "the program did not end within its time limit",
    )
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    const LONG: Duration = Duration::from_secs(20);

    fn shell(script: &str) -> Command {
        let mut command = Command::new("/bin/sh");
        command
            .args(["-c", script])
            .stdout(Stdio::piped())
            .stderr(Stdio::piped());
        command
    }

    fn is_running(pid: libc::pid_t) -> bool {
        // SAFETY: Signal 0 only tests whether the process exists.
        unsafe { libc::kill(pid, 0) == 0 }
    }

    #[test]
    fn a_program_that_hangs_ends_at_the_limit() {
        let started = Instant::now();
        let mut command = shell("echo $$ >&2; exec /bin/sleep 30");
        let pid_file = tempfile::NamedTempFile::new().unwrap();
        command.stderr(pid_file.reopen().unwrap());
        let error = run_with_limit(&mut command, None, Duration::from_millis(300)).unwrap_err();
        assert_eq!(error.kind(), io::ErrorKind::TimedOut);
        assert!(started.elapsed() < Duration::from_secs(5));
        let pid = std::fs::read_to_string(pid_file.path()).unwrap();
        assert!(!is_running(pid.trim().parse().unwrap()));
    }

    #[test]
    fn a_program_that_nobody_needs_ends_while_its_input_stays_open() {
        let run = |stays_open, is_needed: &dyn Fn() -> bool| {
            let input = Input {
                parts: vec![b"one ".to_vec(), b"two".to_vec()],
                stays_open,
            };
            // It ends with its input.
            let deadline = Instant::now() + LONG;
            run(&mut shell("exec cat"), Some(input), deadline, is_needed).unwrap()
        };
        let complete = run(false, &|| true);
        assert!(complete.status.unwrap().success());
        assert_eq!(complete.stdout, b"one two");
        let started = Instant::now();
        let stopped = run(true, &|| started.elapsed() < Duration::from_millis(300));
        assert_eq!(
            stopped.status.unwrap_err().kind(),
            io::ErrorKind::Interrupted
        );
        assert!((Duration::from_millis(300)..Duration::from_secs(5)).contains(&started.elapsed()));
    }

    #[test]
    fn a_program_that_ends_at_the_limit_keeps_what_it_wrote() {
        let mut command = shell("echo one; echo two >&2; exec /bin/sleep 30");
        let ended = run(
            &mut command,
            None,
            Instant::now() + Duration::from_secs(1),
            || true,
        )
        .unwrap();
        assert_eq!(ended.status.unwrap_err().kind(), io::ErrorKind::TimedOut);
        assert_eq!(
            (ended.stdout, ended.stderr),
            (b"one\n".into(), b"two\n".into())
        );
    }

    #[test]
    fn the_input_and_both_outputs_can_exceed_the_size_of_a_pipe() {
        let input = vec![b'x'; 1024 * 1024];
        let output = run_with_limit(
            &mut shell("tee /dev/stderr; exit 3"),
            Some(input.clone()),
            LONG,
        )
        .unwrap();
        assert_eq!(output.status.code(), Some(3));
        assert!(output.stdout == input && output.stderr == input);
    }

    #[test]
    fn a_program_can_end_before_it_reads_its_input() {
        let output =
            run_with_limit(&mut shell("exit 0"), Some(vec![0; 1024 * 1024]), LONG).unwrap();
        assert!(output.status.success());
    }

    #[test]
    fn a_missing_program_is_not_found() {
        let error =
            run_with_limit(&mut Command::new("/nonexistent/program"), None, LONG).unwrap_err();
        assert_eq!(error.kind(), io::ErrorKind::NotFound);
    }

    #[test]
    fn a_process_that_keeps_the_output_open_ends_the_call_at_the_limit() {
        let left_behind = "/bin/sleep 2 & echo done";
        let error =
            run_with_limit(&mut shell(left_behind), None, Duration::from_millis(300)).unwrap_err();
        assert_eq!(error.kind(), io::ErrorKind::TimedOut);
        let mut redirected = shell(left_behind);
        redirected.stdout(Stdio::null()).stderr(Stdio::null());
        let output = run_with_limit(&mut redirected, None, LONG).unwrap();
        assert!(output.status.success());
    }
}
