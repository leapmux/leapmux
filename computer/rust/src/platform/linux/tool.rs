//! The external programs that the Linux backend starts.

use std::io;
use std::path::PathBuf;
use std::process::{Command, Output, Stdio};
use std::time::Duration;

use crate::process::run_with_limit;

/// Time limit of a program that only asks the local desktop. The backend thread waits for it, so no
/// session gets a picture meanwhile.
pub const TOOL_LIMIT: Duration = Duration::from_secs(2);

/// Resolves an executable in `PATH` without spawning a shell.
#[must_use]
pub fn find_in_path(binary: &str) -> Option<PathBuf> {
    let path_var = std::env::var_os("PATH")?;
    for dir in std::env::split_paths(&path_var) {
        let candidate = dir.join(binary);
        if candidate.is_file() {
            return Some(candidate);
        }
    }
    None
}

/// Finds a program, or returns an error that identifies it.
///
/// # Errors
/// Returns `NotFound` when `PATH` does not hold the program.
pub fn find_tool(binary: &str) -> io::Result<PathBuf> {
    find_in_path(binary).ok_or_else(|| {
        io::Error::new(
            io::ErrorKind::NotFound,
            format!("the program {binary} is not installed"),
        )
    })
}

/// Runs a program for its output, within `TOOL_LIMIT`.
///
/// # Errors
/// Returns the errors of `run_with_limit`. A program that ends with a failure is no error.
pub fn read_from(command: &mut Command) -> io::Result<Output> {
    command.stdout(Stdio::piped()).stderr(Stdio::null());
    run_with_limit(command, None, TOOL_LIMIT)
}

/// Runs a program for its effect, within `TOOL_LIMIT`, and returns whether it succeeded.
///
/// The program can leave a process behind, such as the one that serves the clipboard.
pub fn succeeds(command: &mut Command, input: Option<Vec<u8>>) -> bool {
    command.stdout(Stdio::null()).stderr(Stdio::null());
    run_with_limit(command, input, TOOL_LIMIT).is_ok_and(|output| output.status.success())
}

/// As `succeeds`, for a program without an input.
pub fn run(command: &mut Command) -> bool {
    succeeds(command, None)
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;
    use std::time::Instant;

    #[test]
    fn a_missing_program_is_identified() {
        let error = find_tool("leapmux-no-such-program").unwrap_err();
        assert_eq!(error.kind(), io::ErrorKind::NotFound);
        assert!(error.to_string().contains("leapmux-no-such-program"));
    }

    #[test]
    fn a_program_that_hangs_does_not_hold_the_caller() {
        let started = Instant::now();
        let error = read_from(Command::new("/bin/sleep").arg("30")).unwrap_err();
        assert_eq!(error.kind(), io::ErrorKind::TimedOut);
        assert!(!run(Command::new("/bin/sleep").arg("30")));
        assert!(started.elapsed() < Duration::from_secs(15));
    }
}
