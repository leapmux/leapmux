//! The log file of LeapMux Desktop.
//!
//! Each start of the app has one log file. The shell chooses its path and gives
//! it to the sidecar in `ENV_DESKTOP_LOG_FILE`. The sidecar writes most of the
//! file: its own records and, in solo mode, those of the Hub and the Worker. It
//! also rotates the file and removes the files of old starts, with the code that
//! the `leapmux daemon` services use (backend/lifecycle/diagnostics.go).
//!
//! The shell appends only its own lines, because only the shell can log these
//! events:
//!
//! - A sidecar that does not start, or that ends
//! - A panic in the shell
//! - The text that a dying sidecar writes to standard error
//!
//! The shell does not rotate. It opens the file for each line, so a line after a
//! rotation reaches the new segment, and `MAX_SHELL_BYTES` limits what the shell
//! adds. Each line is one JSON object, as the sidecar writes it.

use std::ffi::OsString;
use std::fmt;
use std::fs::{self, OpenOptions};
use std::io::{self, Write};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::OnceLock;
use std::time::{SystemTime, UNIX_EPOCH};

use serde::Serialize;
use time::format_description::well_known::Rfc3339;
use time::OffsetDateTime;

use crate::user_only;

/// The most that one start of the shell adds to the log file. A normal start
/// writes a few lines, so only a loop of errors reaches the limit.
const MAX_SHELL_BYTES: u64 = 1 << 20;

/// The severity of a line, in the words of the sidecar (Go `slog`).
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "UPPERCASE")]
pub(crate) enum Level {
    Info,
    Warn,
    Error,
}

/// The program that wrote the text of a line.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
enum Component {
    #[serde(rename = "desktop-shell")]
    Shell,
    #[serde(rename = "desktop-sidecar")]
    Sidecar,
}

#[derive(Serialize)]
struct Record<'a> {
    time: String,
    level: Level,
    msg: &'a str,
    component: Component,
}

struct DesktopLog {
    path: PathBuf,
    /// Counts every byte that the shell wanted to write, also past the limit.
    requested: AtomicU64,
}

/// Unset until `init`, so a unit test never writes to the state directory of the
/// user.
static LOG: OnceLock<DesktopLog> = OnceLock::new();

/// Chooses the log file of this start of the app, and logs each panic from now
/// on.
///
/// It creates no file. The single-instance plugin ends the process of a second
/// launch, and that process has nothing to log.
pub(crate) fn init() {
    let Some(root) = state_root(|name| std::env::var_os(name), dirs::home_dir()) else {
        return;
    };
    let since_epoch = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default();
    let file_name = log_file_name(since_epoch.as_nanos() as u64, std::process::id());
    init_at(root.join("desktop").join("logs").join(file_name));
}

fn init_at(path: PathBuf) {
    if LOG.set(DesktopLog::new(path)).is_err() {
        return;
    }
    let previous = std::panic::take_hook();
    std::panic::set_hook(Box::new(move |info| {
        // `info` states the location and the message: "panicked at ...".
        append(Level::Error, Component::Shell, &format!("the shell {info}"));
        previous(info);
    }));
}

/// The path of the log file, or `None` when the home directory is unknown.
pub(crate) fn path() -> Option<&'static Path> {
    LOG.get().map(|log| log.path.as_path())
}

/// Writes one line of the shell to the log file and to standard error.
pub(crate) fn shell_line(level: Level, message: fmt::Arguments<'_>) {
    let message = message.to_string();
    append(level, Component::Shell, &message);
    write_stderr(format_args!("leapmux-desktop: {message}"));
}

/// Forwards one line that the sidecar wrote to its standard error.
///
/// The sidecar already copied its log records to the file, so only the other
/// lines go there: the report of a fatal runtime error, or of a loader that
/// could not start the program.
pub(crate) fn sidecar_stderr_line(line: &str) {
    if !line.trim().is_empty() && !is_log_record(line) {
        append(Level::Error, Component::Sidecar, line);
    }
    write_stderr(format_args!("desktop-sidecar: {line}"));
}

/// Whether the sidecar wrote `line` with its logger. A Go `slog` JSON record
/// starts with its time.
fn is_log_record(line: &str) -> bool {
    line.starts_with(r#"{"time":"#)
}

/// `eprintln!` panics when standard error is gone, and this code also runs in
/// the panic hook.
fn write_stderr(line: fmt::Arguments<'_>) {
    let _ = writeln!(io::stderr(), "{line}");
}

/// A log file that cannot be written must not stop the app, and standard error
/// already shows the line. The failure therefore has no further report.
fn append(level: Level, component: Component, message: &str) {
    if let Some(log) = LOG.get() {
        let _ = log.append(level, component, message);
    }
}

impl DesktopLog {
    fn new(path: PathBuf) -> Self {
        Self {
            path,
            requested: AtomicU64::new(0),
        }
    }

    fn append(&self, level: Level, component: Component, message: &str) -> io::Result<()> {
        let mut line = encode(level, component, message)?;
        let before = self
            .requested
            .fetch_add(line.len() as u64, Ordering::Relaxed);
        if before >= MAX_SHELL_BYTES {
            return Ok(());
        }
        if before + line.len() as u64 > MAX_SHELL_BYTES {
            line = encode(
                Level::Warn,
                Component::Shell,
                "the shell reached its limit for this log file; it omits its further lines",
            )?;
        }
        self.open()?.write_all(&line)
    }

    /// Opens the newest segment, and creates it when the sidecar did not.
    fn open(&self) -> io::Result<fs::File> {
        let open = || OpenOptions::new().append(true).open(&self.path);
        match open() {
            Err(err) if err.kind() == io::ErrorKind::NotFound => {}
            result => return result,
        }
        if let Some(directory) = self.path.parent() {
            user_only::create_missing_dirs(directory)?;
        }
        match user_only::create_new_file(&self.path) {
            // The sidecar created the file between the two calls.
            Err(err) if err.kind() == io::ErrorKind::AlreadyExists => {}
            result => result?,
        }
        open()
    }
}

/// One line of the file, with its line break.
fn encode(level: Level, component: Component, message: &str) -> io::Result<Vec<u8>> {
    let time = OffsetDateTime::now_utc()
        .format(&Rfc3339)
        .map_err(io::Error::other)?;
    let mut line = serde_json::to_vec(&Record {
        time,
        level,
        msg: message,
        component,
    })?;
    line.push(b'\n');
    Ok(line)
}

/// The name of the log file of one start. The Go code accepts an attempt log
/// only when its name is 32 hexadecimal digits. The time comes first, so a file
/// manager that sorts by name shows the newest file last.
fn log_file_name(nanos_since_epoch: u64, process_id: u32) -> String {
    format!("{nanos_since_epoch:016x}{process_id:016x}.log")
}

/// The state root of LeapMux. It must equal `StateRoot` in
/// backend/util/accountpaths/accountpaths.go, which the other modes use.
///
/// The shell cannot ask the sidecar for this directory, because it must also log
/// a sidecar that does not start.
fn state_root(getenv: impl Fn(&str) -> Option<OsString>, home: Option<PathBuf>) -> Option<PathBuf> {
    // As the XDG specification requires, a relative value counts as unset.
    let absolute = |name: &str| {
        getenv(name)
            .map(PathBuf::from)
            .filter(|path| path.is_absolute())
    };
    if let Some(base) = absolute("XDG_STATE_HOME") {
        return Some(base.join("leapmux"));
    }
    if cfg!(windows) {
        if let Some(base) = absolute("LOCALAPPDATA") {
            return Some(base.join("leapmux").join("state"));
        }
    }
    home.filter(|path| path.is_absolute())
        .map(|home| home.join(".local").join("state").join("leapmux"))
}

/// The path of the log file for the About dialog and the start screen, or `None`
/// when nothing could write the file.
#[tauri::command]
pub(crate) async fn get_desktop_log_file() -> Option<String> {
    existing_file(path()?)
}

fn existing_file(path: &Path) -> Option<String> {
    path.is_file().then(|| path.display().to_string())
}

/// Opens the folder of the log files in the file manager.
#[tauri::command]
pub(crate) async fn open_desktop_log_folder(app_handle: tauri::AppHandle) -> Result<(), String> {
    use tauri_plugin_opener::OpenerExt;

    let folder = path()
        .and_then(Path::parent)
        .and_then(Path::to_str)
        .ok_or_else(|| "LeapMux Desktop has no log folder".to_string())?;
    app_handle
        .opener()
        .open_path(folder, None::<&str>)
        .map_err(|err| format!("open the log folder: {err}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A directory that this test alone uses. It goes away when the test ends.
    struct TestDirectory(PathBuf);

    impl TestDirectory {
        fn new(name: &str) -> Self {
            let nanos = SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .unwrap()
                .as_nanos();
            let path =
                std::env::temp_dir().join(format!("lmx-log-{name}-{}-{nanos}", std::process::id()));
            fs::create_dir(&path).expect("create the test directory");
            Self(path)
        }

        /// A log path below directories that do not exist yet.
        fn log(&self) -> DesktopLog {
            DesktopLog::new(self.0.join("state").join("logs").join("start.log"))
        }
    }

    impl Drop for TestDirectory {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn records(path: &Path) -> Vec<serde_json::Value> {
        fs::read_to_string(path)
            .expect("read the log file")
            .lines()
            .map(|line| serde_json::from_str(line).expect("each line is one JSON object"))
            .collect()
    }

    #[test]
    fn a_line_creates_a_private_file_and_holds_one_json_object() {
        let directory = TestDirectory::new("line");
        let log = directory.log();

        log.append(Level::Error, Component::Shell, "first\nsecond \"quoted\"")
            .expect("write a line");
        log.append(Level::Info, Component::Sidecar, "third")
            .expect("write another line");

        let records = records(&log.path);
        assert_eq!(records.len(), 2);
        assert_eq!(records[0]["level"], "ERROR");
        assert_eq!(records[0]["msg"], "first\nsecond \"quoted\"");
        assert_eq!(records[0]["component"], "desktop-shell");
        assert_eq!(records[1]["level"], "INFO");
        assert_eq!(records[1]["component"], "desktop-sidecar");
        let time = records[0]["time"].as_str().expect("the time is text");
        let written = OffsetDateTime::parse(time, &Rfc3339).expect("the time is RFC 3339");
        assert!(written.offset().is_utc());
        assert!((OffsetDateTime::now_utc() - written).whole_minutes().abs() < 1);
        // The sidecar writes the same key first, and is_log_record reads it.
        let text = fs::read_to_string(&log.path).unwrap();
        assert!(is_log_record(&text));

        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = |path: &Path| fs::metadata(path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode(&log.path), 0o600);
            assert_eq!(mode(log.path.parent().unwrap()), 0o700);
            assert_eq!(mode(&directory.0.join("state")), 0o700);
        }
    }

    // The sidecar renames the full segment and opens a new one. A shell that kept
    // the file open would write to the old segment.
    #[test]
    fn a_line_after_a_rotation_reaches_the_new_segment() {
        let directory = TestDirectory::new("rotation");
        let log = directory.log();
        log.append(Level::Warn, Component::Shell, "old segment")
            .expect("write to the old segment");
        let rotated = log.path.with_extension("log.1");
        fs::rename(&log.path, &rotated).expect("rotate as the sidecar does");

        log.append(Level::Warn, Component::Shell, "new segment")
            .expect("write to the new segment");

        assert_eq!(records(&rotated)[0]["msg"], "old segment");
        assert_eq!(records(&log.path)[0]["msg"], "new segment");
    }

    #[test]
    fn a_loop_of_errors_stops_at_the_limit() {
        let directory = TestDirectory::new("limit");
        let log = directory.log();
        let message = "x".repeat(64 * 1024);

        for _ in 0..64 {
            log.append(Level::Error, Component::Shell, &message)
                .expect("a line past the limit is no error");
        }

        let size = fs::metadata(&log.path).unwrap().len();
        assert!(
            size <= MAX_SHELL_BYTES + 1024,
            "the file holds {size} bytes"
        );
        let records = records(&log.path);
        let omitted = records
            .iter()
            .filter(|record| {
                record["msg"]
                    .as_str()
                    .unwrap()
                    .contains("reached its limit")
            })
            .count();
        assert_eq!(omitted, 1, "the file states once that lines are missing");
        assert!(records.last().unwrap()["msg"]
            .as_str()
            .unwrap()
            .contains("reached its limit"));
    }

    #[test]
    fn one_message_above_the_limit_is_omitted() {
        let directory = TestDirectory::new("huge");
        let log = directory.log();

        log.append(
            Level::Error,
            Component::Sidecar,
            &"x".repeat(MAX_SHELL_BYTES as usize + 1),
        )
        .expect("omit the line");

        let records = records(&log.path);
        assert_eq!(records.len(), 1);
        assert!(records[0]["msg"]
            .as_str()
            .unwrap()
            .contains("reached its limit"));
    }

    #[test]
    fn a_directory_that_cannot_exist_is_an_error_and_not_a_panic() {
        let directory = TestDirectory::new("unwritable");
        let file = directory.0.join("file");
        fs::write(&file, "not a directory").unwrap();
        let log = DesktopLog::new(file.join("logs").join("start.log"));

        assert!(log
            .append(Level::Error, Component::Shell, "lost line")
            .is_err());
        assert_eq!(existing_file(&log.path), None, "the app shows no path");
    }

    #[test]
    fn the_app_shows_the_path_only_when_the_file_exists() {
        let directory = TestDirectory::new("path");
        let log = directory.log();
        assert_eq!(existing_file(&log.path), None);

        log.append(Level::Info, Component::Shell, "started")
            .unwrap();

        assert_eq!(
            existing_file(&log.path),
            Some(log.path.display().to_string())
        );
    }

    #[test]
    fn only_text_that_the_sidecar_did_not_log_counts_as_output() {
        assert!(is_log_record(
            r#"{"time":"2026-12-22T08:00:00Z","level":"INFO","msg":"connected"}"#
        ));
        for line in [
            "panic: runtime error: index out of range [3] with length 3",
            "dyld[4711]: Library not loaded",
            r#"{"other":"object"}"#,
            "",
        ] {
            assert!(!is_log_record(line), "{line:?} is no log record");
        }
    }

    // backend/lifecycle/diagnostics.go accepts only 32 hexadecimal digits.
    #[test]
    fn the_file_name_is_an_attempt_id_that_sorts_by_time() {
        let earlier = log_file_name(1_766_390_400_000_000_000, u32::MAX);
        let later = log_file_name(1_766_390_400_000_000_001, 1);
        for name in [
            &earlier,
            &later,
            &log_file_name(0, 0),
            &log_file_name(u64::MAX, u32::MAX),
        ] {
            let id = name.strip_suffix(".log").expect("the name ends with .log");
            assert_eq!(id.len(), 32);
            assert!(id.bytes().all(|byte| byte.is_ascii_hexdigit()));
        }
        assert!(earlier < later);
    }

    fn state_root_with(variables: &[(&str, &str)], home: Option<&str>) -> Option<PathBuf> {
        state_root(
            |name| {
                variables
                    .iter()
                    .find(|(key, _)| *key == name)
                    .map(|(_, value)| OsString::from(value))
            },
            home.map(PathBuf::from),
        )
    }

    // The cases of TestRootsFollowTheXDGBaseDirectories in
    // backend/util/accountpaths/accountpaths_test.go.
    #[cfg(unix)]
    #[test]
    fn the_state_root_equals_the_one_of_the_go_code() {
        let default = Some(PathBuf::from("/home/me/.local/state/leapmux"));
        assert_eq!(state_root_with(&[], Some("/home/me")), default);
        assert_eq!(
            state_root_with(&[("XDG_STATE_HOME", "/xdg/state")], Some("/home/me")),
            Some(PathBuf::from("/xdg/state/leapmux"))
        );
        assert_eq!(
            state_root_with(&[("XDG_STATE_HOME", "/xdg/state")], None),
            Some(PathBuf::from("/xdg/state/leapmux")),
            "an absolute variable needs no home directory"
        );
        for ignored in ["", "relative/state", "~/state"] {
            assert_eq!(
                state_root_with(&[("XDG_STATE_HOME", ignored)], Some("/home/me")),
                default,
                "{ignored:?} is no absolute path"
            );
        }
        assert_eq!(
            state_root_with(&[("LOCALAPPDATA", "/local")], Some("/home/me")),
            default,
            "only Windows reads LOCALAPPDATA"
        );
        assert_eq!(state_root_with(&[], None), None);
        assert_eq!(state_root_with(&[], Some("relative")), None);
    }

    // The cases of TestWindowsFallbacksAndXDGOverrides in
    // backend/util/accountpaths/accountpaths_test.go.
    #[cfg(windows)]
    #[test]
    fn the_state_root_equals_the_one_of_the_go_code() {
        let local = ("LOCALAPPDATA", r"C:\Users\me\AppData\Local");
        assert_eq!(
            state_root_with(&[local], Some(r"C:\Users\me")),
            Some(PathBuf::from(r"C:\Users\me\AppData\Local\leapmux\state"))
        );
        assert_eq!(
            state_root_with(&[local, ("XDG_STATE_HOME", r"D:\state")], None),
            Some(PathBuf::from(r"D:\state\leapmux"))
        );
        assert_eq!(
            state_root_with(&[], Some(r"C:\Users\me")),
            Some(PathBuf::from(r"C:\Users\me\.local\state\leapmux"))
        );
    }

    /// Makes `a_panic_reaches_the_log_file` run this test binary again.
    const PANIC_LOG_ENV: &str = "LEAPMUX_TEST_PANIC_LOG";

    // `set_hook` changes the whole process, so the panic runs in a child process
    // and not beside the other tests.
    #[test]
    fn a_panic_reaches_the_log_file() {
        if let Some(path) = std::env::var_os(PANIC_LOG_ENV) {
            init_at(PathBuf::from(path));
            shell_line(Level::Info, format_args!("before the panic"));
            sidecar_stderr_line(r#"{"time":"2026-12-22T08:00:00Z","msg":"a logged record"}"#);
            sidecar_stderr_line("");
            sidecar_stderr_line("fatal error: all goroutines are asleep");
            panic!("the shell lost its window");
        }

        let directory = TestDirectory::new("panic");
        let log = directory.log();
        let output = std::process::Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "desktop_log::tests::a_panic_reaches_the_log_file",
                "--nocapture",
            ])
            .env(PANIC_LOG_ENV, &log.path)
            .output()
            .expect("run the child test");

        let stderr = String::from_utf8_lossy(&output.stderr);
        assert!(!output.status.success(), "the child must panic: {stderr}");
        let records = records(&log.path);
        let messages: Vec<&str> = records
            .iter()
            .map(|record| record["msg"].as_str().unwrap())
            .collect();
        assert_eq!(messages.len(), 3, "{messages:?}");
        assert_eq!(messages[0], "before the panic");
        assert_eq!(messages[1], "fatal error: all goroutines are asleep");
        assert_eq!(records[1]["component"], "desktop-sidecar");
        assert!(messages[2].starts_with("the shell panicked at "));
        assert!(messages[2].contains("desktop_log.rs"));
        assert!(messages[2].ends_with("the shell lost its window"));
        assert_eq!(records[2]["level"], "ERROR");
        // Standard error keeps every line, with the prefix of its program.
        assert!(stderr.contains("leapmux-desktop: before the panic"));
        assert!(stderr.contains(r#"desktop-sidecar: {"time":"#));
        assert!(stderr.contains("desktop-sidecar: fatal error"));
        assert!(stderr.contains("the shell lost its window"), "{stderr}");
    }
}
