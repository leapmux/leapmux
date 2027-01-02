//! The private directories of an isolated desktop: one for its sockets and its files, and one for
//! the settings of its programs.

use std::fs::{self, File, Permissions};
use std::io;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use super::sway_ipc;

const PREFIX: &str = "leapmux-computer-";

/// The control socket of Sway in its directory.
pub(super) const SWAY_SOCKET: &str = "sway.sock";

/// Returns the directory that holds the private ones: the runtime directory of the user, or the
/// temporary directory, which all users share.
pub(super) fn parent() -> PathBuf {
    std::env::var_os("XDG_RUNTIME_DIR")
        .map(PathBuf::from)
        .filter(|directory| directory.is_dir())
        .unwrap_or_else(std::env::temp_dir)
}

/// Returns the directory that holds the settings and the caches of the programs, which can be
/// large. `parent` is in memory on most systems.
pub(super) fn settings_parent() -> PathBuf {
    let directory = |name: &str| std::env::var_os(name).map(PathBuf::from);
    directory("XDG_CACHE_HOME")
        .or_else(|| directory("HOME").map(|home| home.join(".cache")))
        .filter(|directory| directory.is_absolute() && fs::create_dir_all(directory).is_ok())
        .unwrap_or_else(parent)
}

/// A directory that only the user can read. A lock shows that its desktop is in use, and the
/// kernel releases the lock when the companion ends for any reason.
pub(super) struct RuntimeDirectory {
    directory: tempfile::TempDir,
    _lock: File,
}

impl RuntimeDirectory {
    /// Creates a directory with a random name in `parent`.
    pub(super) fn create_in(parent: &Path) -> io::Result<Self> {
        loop {
            let directory = tempfile::Builder::new()
                .prefix(PREFIX)
                .permissions(Permissions::from_mode(0o700))
                .tempdir_in(parent)?;
            let lock = match File::open(directory.path()) {
                Ok(lock) => lock,
                // Another companion can remove the directory before it has a lock.
                Err(error) if error.kind() == io::ErrorKind::NotFound => continue,
                Err(error) => return Err(error),
            };
            lock.lock()?;
            if directory.path().exists() {
                return Ok(Self {
                    directory,
                    _lock: lock,
                });
            }
        }
    }

    pub(super) fn path(&self) -> &Path {
        self.directory.path()
    }
}

/// Ends each program of an isolated desktop, also one that left its process group.
///
/// Each one has the private directory in its environment, as `XDG_RUNTIME_DIR`. `is_desktop` tells
/// whether a process belongs to the desktop itself, which ends after its programs.
pub(super) fn end_programs(directory: &Path, is_desktop: impl Fn(libc::pid_t) -> bool) {
    const LIMIT: Duration = Duration::from_millis(250);
    for signal in [libc::SIGTERM, libc::SIGKILL] {
        for program in programs(directory).filter(|program| !is_desktop(*program)) {
            // SAFETY: The call has no memory argument. A process that ended in the meantime only
            // gives an error.
            let _ = unsafe { libc::kill(program, signal) };
        }
        let deadline = Instant::now() + LIMIT;
        while programs(directory).any(|program| !is_desktop(program)) {
            if Instant::now() >= deadline {
                break;
            }
            std::thread::sleep(Duration::from_millis(10));
        }
    }
}

/// The processes of the user whose environment has `directory` as its `XDG_RUNTIME_DIR`. Nobody can
/// read the environment of an ended process, so a zombie is not among them.
fn programs(directory: &Path) -> impl Iterator<Item = libc::pid_t> {
    use std::os::unix::ffi::OsStrExt;

    let variable = [b"XDG_RUNTIME_DIR=", directory.as_os_str().as_bytes()].concat();
    fs::read_dir("/proc")
        .into_iter()
        .flatten()
        .flatten()
        .filter_map(move |entry| {
            let process = entry.file_name().to_str()?.parse().ok()?;
            let environment = fs::read(entry.path().join("environ")).ok()?;
            let is_program = environment.split(|byte| *byte == 0).any(|v| v == variable);
            is_program.then_some(process)
        })
}

/// Removes the directories of companions that ended without a cleanup, such as after `SIGKILL`.
///
/// It also ends a Sway that still runs there, and the programs of the desktop. The kernel sends no
/// signal for the end of the companion to a program with file capabilities, and Fedora installs Sway
/// with one.
pub(super) fn remove_abandoned(parent: &Path) {
    // SAFETY: The call has no precondition and cannot fail.
    let user = unsafe { libc::getuid() };
    let Ok(entries) = fs::read_dir(parent) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        let is_own = entry.file_name().to_string_lossy().starts_with(PREFIX)
            && entry
                .metadata()
                .is_ok_and(|metadata| metadata.is_dir() && metadata.uid() == user);
        if !is_own {
            continue;
        }
        let Ok(lock) = File::open(&path) else {
            continue;
        };
        if lock.try_lock().is_err() {
            continue;
        }
        let socket = path.join(SWAY_SOCKET);
        if socket.exists() {
            // Sway closes the connection before it answers.
            let _ = sway_ipc::request(&socket, sway_ipc::Request::RunCommand, "exit");
        }
        end_programs(&path, |_| false);
        let _ = fs::remove_dir_all(&path);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Read;
    use std::os::unix::net::UnixListener;

    #[test]
    fn a_directory_is_private_also_beside_one_of_another_user() {
        let parent = tempfile::tempdir().unwrap();
        // The name that all users shared before.
        fs::create_dir(parent.path().join("leapmux-computer")).unwrap();
        let first = RuntimeDirectory::create_in(parent.path()).unwrap();
        let second = RuntimeDirectory::create_in(parent.path()).unwrap();
        assert_ne!(first.path(), second.path());
        let mode = fs::metadata(first.path()).unwrap().permissions().mode();
        assert_eq!(mode & 0o777, 0o700);
        let path = first.path().to_owned();
        drop(first);
        assert!(!path.exists() && second.path().exists());
        assert!(RuntimeDirectory::create_in(&path).is_err());
    }

    /// Runs the test of this name again in a process of its own, because the limit of the open
    /// files applies to the complete process.
    #[test]
    fn a_process_without_a_free_descriptor_gets_an_error() {
        const IN_CHILD: &str = "LEAPMUX_TEST_WITHOUT_DESCRIPTOR";
        if let Some(parent) = std::env::var_os(IN_CHILD) {
            let limit = libc::rlimit {
                rlim_cur: 3,
                rlim_max: 3,
            };
            // SAFETY: `limit` is a complete structure.
            let limited = unsafe { libc::setrlimit(libc::RLIMIT_NOFILE, &raw const limit) };
            assert_eq!(limited, 0);
            let error = RuntimeDirectory::create_in(Path::new(&parent))
                .err()
                .unwrap();
            assert_eq!(error.raw_os_error(), Some(libc::EMFILE));
            return;
        }
        let parent = tempfile::tempdir().unwrap();
        let mut test = std::process::Command::new(std::env::current_exe().unwrap());
        test.args(["--exact", "--test-threads=1", "--nocapture"])
            .arg(concat!(
                "platform::linux::runtime_dir::tests::",
                "a_process_without_a_free_descriptor_gets_an_error"
            ))
            .env(IN_CHILD, parent.path())
            .stdout(std::process::Stdio::piped())
            .stderr(std::process::Stdio::null());
        let limit = std::time::Duration::from_secs(10);
        let output = crate::process::run_with_limit(&mut test, None, limit)
            .expect("the call must not repeat without an end");
        let output = (output.status, String::from_utf8_lossy(&output.stdout));
        assert!(
            output.0.success() && output.1.contains("1 passed"),
            "{output:?}"
        );
    }

    /// A program with a window ends with its compositor. Another one would stay until the next login.
    #[test]
    fn the_programs_of_a_companion_that_crashed_end() {
        let parent = tempfile::tempdir().unwrap();
        let used = RuntimeDirectory::create_in(parent.path()).unwrap();
        let abandoned = parent.path().join(format!("{PREFIX}abandoned"));
        fs::create_dir(&abandoned).unwrap();
        let program = |directory: &Path| {
            let report = directory.join("ready");
            let mut program = std::process::Command::new("/bin/sh")
                .args(["-c", "trap '' TERM; : > \"$0\"; while :; do sleep 1; done"])
                .arg(&report)
                .env("XDG_RUNTIME_DIR", directory)
                .spawn()
                .unwrap();
            while !report.exists() {
                assert!(program.try_wait().unwrap().is_none());
                std::thread::sleep(Duration::from_millis(1));
            }
            program
        };
        let mut of_used = program(used.path());
        let mut of_abandoned = program(&abandoned);

        remove_abandoned(parent.path());
        // The kernel takes the environment of a process a moment before the process ends.
        let deadline = Instant::now() + Duration::from_secs(5);
        while of_abandoned.try_wait().unwrap().is_none() && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(1));
        }
        let ended = [&mut of_used, &mut of_abandoned].map(|program| {
            let ended = program.try_wait().unwrap().is_some();
            let _ = program.kill();
            program.wait().unwrap();
            ended
        });
        assert_eq!(ended, [false, true]);
        assert!(!abandoned.exists());
    }

    #[test]
    fn only_a_directory_without_a_companion_is_removed() {
        let parent = tempfile::tempdir().unwrap();
        let used = RuntimeDirectory::create_in(parent.path()).unwrap();
        let abandoned = parent.path().join(format!("{PREFIX}abandoned"));
        fs::create_dir(&abandoned).unwrap();
        fs::write(abandoned.join("sway.conf"), "xwayland enable").unwrap();
        let other = parent.path().join("other-program");
        fs::create_dir(&other).unwrap();
        let listener = UnixListener::bind(abandoned.join(SWAY_SOCKET)).unwrap();
        let sway = std::thread::spawn(move || {
            let mut request = [0; 18];
            listener
                .accept()
                .unwrap()
                .0
                .read_exact(&mut request)
                .unwrap();
            request
        });

        remove_abandoned(parent.path());
        assert!(used.path().exists() && other.exists());
        assert!(!abandoned.exists());
        assert!(sway.join().unwrap().ends_with(b"exit"));
        remove_abandoned(&parent.path().join("missing"));
    }
}
