//! The keys of an application that uses an input method.
//!
//! The application sends each key to IBus or Fcitx over D-Bus, and it does not wait for the answer.
//! The input method returns most keys, and the application puts a returned key back at the end of
//! its event queue. Keys that follow each other too fast then go wrong in two cases:
//! - **The order.** IBus returns an ASCII character, and it inserts each other character itself, at
//!   once. So another character can pass an ASCII character before it: see `no_sequence_matches` in
//!   <https://github.com/ibus/ibus/blob/1.5.29/src/ibusenginesimple.c>, and
//!   `_process_key_event_done` in
//!   <https://github.com/ibus/ibus/blob/1.5.29/client/gtk2/ibusimcontext.c>.
//! - **The same key again.** Firefox finds a returned key by its code and its time, and it loses a
//!   second press of a key whose first press did not return yet: see `GdkEventKeyQueue` in
//!   <https://github.com/mozilla-firefox/firefox/blob/main/widget/gtk/IMContextWrapper.h>.
//!
//! So the text input waits in these cases until the application handled each returned key.

#[cfg(target_os = "linux")]
use std::path::{Path, PathBuf};
#[cfg(target_os = "linux")]
use std::time::{Duration, Instant};

/// Reports whether an input method can insert the character of a symbol itself. It returns each other
/// key to the application.
pub(super) fn inserts_itself(symbol: u32) -> bool {
    /// The symbols of the characters that have no older symbol of X11 start here.
    const UNICODE: u32 = 0x0100_0000;
    (0xa0..=0xff).contains(&symbol) || symbol >= UNICODE
}

/// What the kernel tells about a task, which is a process or one of its threads.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct TaskStatus {
    /// The letter of its state, such as `R` for a task that runs or can run.
    state: char,
    /// The number of times at which the task stopped to run.
    switches: u64,
}

impl TaskStatus {
    /// Reports whether the task waits for an event. `I` is a part of the kernel without work.
    fn is_asleep(self) -> bool {
        matches!(self.state, 'S' | 'I')
    }

    /// Reports whether the task runs or waits for a disk, or whether it ran since `earlier`. A task
    /// that somebody stopped does not work.
    pub(super) fn works_since(self, earlier: Option<Self>) -> bool {
        matches!(self.state, 'R' | 'D') || earlier.is_some_and(|earlier| earlier != self)
    }
}

/// Reads the file `status` of a task.
fn parse_status(text: &str) -> Option<TaskStatus> {
    let field = |name: &str| {
        let line = text.lines().find_map(|line| line.strip_prefix(name))?;
        line.strip_prefix(':').map(str::trim)
    };
    let count = |name| field(name)?.parse::<u64>().ok();
    Some(TaskStatus {
        state: field("State")?.chars().next()?,
        switches: count("voluntary_ctxt_switches")? + count("nonvoluntary_ctxt_switches")?,
    })
}

/// The keys that the application possibly did not handle yet.
#[derive(Debug, Default)]
pub(super) struct UnansweredKeys {
    codes: Vec<u8>,
    /// The input method returns one of the keys.
    has_returned_key: bool,
}

impl UnansweredKeys {
    /// Adds a key that somebody pressed alone.
    pub(super) fn add(&mut self, code: u8, symbol: u32) {
        if !self.codes.contains(&code) {
            self.codes.push(code);
        }
        self.has_returned_key |= !inserts_itself(symbol);
    }

    /// Reports whether this key could pass a key before it.
    pub(super) fn can_be_passed_by(&self, symbol: u32) -> bool {
        self.has_returned_key && inserts_itself(symbol)
    }

    /// Adds the keys from the start of `keys` that may follow at once, and returns their number. Each
    /// key has its code and its symbol. The result is 0 when the first one must wait.
    pub(super) fn add_next(&mut self, keys: impl IntoIterator<Item = (u8, u32)>) -> usize {
        keys.into_iter()
            .take_while(|(code, symbol)| {
                let may_follow = !self.codes.contains(code) && !self.can_be_passed_by(*symbol);
                if may_follow {
                    self.add(*code, *symbol);
                }
                may_follow
            })
            .count()
    }
}

/// The tasks that pass a key on between an application and an input method.
///
/// Each of them wakes the next one before it sleeps. So when all of them sleep, and none of them
/// ran in between, the input method answered each key.
#[cfg(target_os = "linux")]
pub(super) struct KeyPath {
    /// The file `status` of each task of the input method.
    input_method: Vec<PathBuf>,
    /// The same for the threads of the application.
    application: Vec<PathBuf>,
}

/// The state of each task, or `None` for a task that ended.
#[cfg(target_os = "linux")]
type States = Vec<Option<TaskStatus>>;

#[cfg(target_os = "linux")]
impl KeyPath {
    /// The daemons and the engines. The kernel cuts a name after 15 characters.
    const INPUT_METHODS: [&str; 3] = ["ibus-daemon", "ibus-engine", "fcitx"];
    /// The daemons of the session bus, which passes the messages of Fcitx on. IBus has its own bus.
    const MESSAGE_BUSES: [&str; 2] = ["dbus-daemon", "dbus-broker"];
    /// The threads of GLib and of Qt that read and write the messages of D-Bus.
    const MESSAGE_THREADS: [&str; 2] = ["gdbus", "QDBusConnection"];

    /// Finds the tasks of the input method. Returns `None` when this user runs none.
    pub(super) fn find() -> Option<Self> {
        let mut input_method = Vec::new();
        let mut buses = Vec::new();
        for process in std::fs::read_dir("/proc").ok()?.flatten() {
            let process = process.path();
            let Some(name) = name_of(&process) else {
                continue;
            };
            let is_one_of = |known: &[&str]| known.iter().any(|known| name.starts_with(known));
            let tasks = if is_one_of(&Self::INPUT_METHODS) {
                &mut input_method
            } else if is_one_of(&Self::MESSAGE_BUSES) {
                &mut buses
            } else {
                continue;
            };
            if belongs_to_user(&process) {
                tasks.extend(tasks_of(&process).map(|task| task.join("status")));
            }
        }
        if input_method.is_empty() {
            return None;
        }
        input_method.extend(buses);
        Some(Self {
            input_method,
            application: Vec::new(),
        })
    }

    /// Selects the threads of an application that exchange messages with the input method. The other
    /// threads put no key back. They can be busy for the complete time, so they do not count.
    ///
    /// Returns false when these tasks prove nothing: the process is not one of this user, as for an
    /// application in a container, or it uses the old protocol XIM, which loses characters.
    pub(super) fn select_application(&mut self, process: u32) -> bool {
        let process = Path::new("/proc").join(process.to_string());
        if !belongs_to_user(&process) || uses_xim(&process) {
            return false;
        }
        let threads = tasks_of(&process).filter(|task| {
            name_of(task).is_some_and(|name| Self::MESSAGE_THREADS.contains(&name.as_str()))
        });
        self.application = threads.map(|task| task.join("status")).collect();
        true
    }

    /// Waits until no task has work. `synchronize` waits for the X server, which can pass a message
    /// on also. Returns false after `limit`.
    pub(super) fn wait_until_idle(&self, limit: Duration, synchronize: impl Fn()) -> bool {
        const INTERVAL: Duration = Duration::from_micros(200);
        let deadline = Instant::now() + limit;
        loop {
            let before = self.sleeping_tasks();
            synchronize();
            if before.is_some() && before == self.sleeping_tasks() {
                return true;
            }
            if Instant::now() >= deadline {
                return false;
            }
            std::thread::sleep(INTERVAL);
        }
    }

    /// Returns the state of each task, or `None` when one of them has work.
    fn sleeping_tasks(&self) -> Option<States> {
        let tasks = self.input_method.iter().chain(&self.application);
        tasks
            .map(|task| {
                let status = std::fs::read_to_string(task);
                let status = status.ok().and_then(|text| parse_status(&text));
                status.is_none_or(TaskStatus::is_asleep).then_some(status)
            })
            .collect()
    }
}

/// Reads the status of the main thread of a process.
#[cfg(target_os = "linux")]
pub(super) fn status_of(process: u32) -> Option<TaskStatus> {
    parse_status(&std::fs::read_to_string(format!("/proc/{process}/status")).ok()?)
}

/// Reports whether GTK in a process uses XIM in place of its module for the input method.
#[cfg(target_os = "linux")]
fn uses_xim(process: &Path) -> bool {
    std::fs::read(process.join("environ")).is_ok_and(|environment| {
        let mut variables = environment.split(|byte| *byte == 0);
        variables.any(|variable| variable == b"GTK_IM_MODULE=xim")
    })
}

#[cfg(target_os = "linux")]
fn tasks_of(process: &Path) -> impl Iterator<Item = PathBuf> + use<> {
    let tasks = std::fs::read_dir(process.join("task"))
        .into_iter()
        .flatten();
    tasks.flatten().map(|task| task.path())
}

#[cfg(target_os = "linux")]
fn name_of(task: &Path) -> Option<String> {
    let name = std::fs::read_to_string(task.join("comm")).ok()?;
    Some(name.trim_end().into())
}

#[cfg(target_os = "linux")]
fn belongs_to_user(process: &Path) -> bool {
    use std::os::unix::fs::MetadataExt;
    // SAFETY: The call has no precondition and cannot fail.
    let user = unsafe { libc::getuid() };
    std::fs::metadata(process).is_ok_and(|process| process.uid() == user)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_key_waits_only_where_an_input_method_can_damage_the_text() {
        // Each character has a key of its own.
        let groups = |text: &str| -> Vec<String> {
            let mut unanswered = UnansweredKeys::default();
            let mut groups = Vec::new();
            let mut rest: Vec<char> = text.chars().collect();
            while !rest.is_empty() {
                let keys = rest.iter().map(|c| (u32::from(*c) as u8, u32::from(*c)));
                let count = unanswered.add_next(keys);
                if count == 0 {
                    unanswered = UnansweredKeys::default();
                } else {
                    groups.push(rest.drain(..count).collect());
                }
            }
            groups
        };
        // The first `ü` must not pass `Gr`, and the second `e` is the same key again.
        assert_eq!(groups("Grüße den"), ["Gr", "üße d", "en"]);
        assert_eq!(groups("äöü"), ["äöü"]);
        assert_eq!(groups("äa"), ["äa"]);
        assert_eq!(groups("aa"), ["a", "a"]);
        assert_eq!(groups("only"), ["only"]);

        // A single press before the text counts also.
        let mut unanswered = UnansweredKeys::default();
        unanswered.add(38, 0x61);
        assert!(unanswered.can_be_passed_by(0xe4) && !unanswered.can_be_passed_by(0x62));
        assert_eq!(unanswered.add_next([(39, 0x62), (40, 0xe4)]), 1);
        assert_eq!(unanswered.add_next([(38, 0x61)]), 0);
    }

    #[test]
    fn an_input_method_inserts_only_the_characters_outside_of_ascii_itself() {
        for symbol in [0xe4, 0xff, 0xa0, 0x0100_0431, 0x0101_f600] {
            assert!(inserts_itself(symbol), "{symbol:#x}");
        }
        // Return and Tab are keys without a character.
        for symbol in [0x20, 0x41, 0x7e, 0xff0d, 0xff09, 0xffe1] {
            assert!(!inserts_itself(symbol), "{symbol:#x}");
        }
    }

    #[test]
    fn a_task_has_work_until_it_waits_for_an_event() {
        let status = |state: &str| {
            format!(
                "Name:\tgdbus\nState:\t{state}\nTgid:\t7\n\
                 voluntary_ctxt_switches:\t40\nnonvoluntary_ctxt_switches:\t2\n"
            )
        };
        let parsed = |state| parse_status(&status(state)).unwrap();
        let asleep = parsed("S (sleeping)");
        assert_eq!((asleep.state, asleep.switches), ('S', 42));
        for (state, is_asleep, works) in [
            ("S (sleeping)", true, false),
            ("I (idle)", true, false),
            ("R (running)", false, true),
            ("D (disk sleep)", false, true),
            // It continues later, so it is not without work, and it does nothing now.
            ("T (stopped)", false, false),
        ] {
            let status = parsed(state);
            assert_eq!(status.is_asleep(), is_asleep, "{state}");
            assert_eq!(status.works_since(None), works, "{state}");
            assert_eq!(status.works_since(Some(status)), works, "{state}");
        }
        let earlier = TaskStatus {
            switches: 41,
            ..asleep
        };
        assert!(asleep.works_since(Some(earlier)));
        assert_eq!(parse_status("Name:\tgdbus\n"), None);
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn only_a_task_without_work_is_idle() {
        use std::process::{Command, Stdio};

        let path_of = |process: u32| KeyPath {
            input_method: vec![format!("/proc/{process}/status").into()],
            application: Vec::new(),
        };
        let limit = Duration::from_millis(100);
        let mut busy = Command::new("/bin/sh")
            .args(["-c", "while :; do :; done"])
            .spawn()
            .unwrap();
        let mut idle = Command::new("/bin/cat")
            .stdin(Stdio::piped())
            .spawn()
            .unwrap();
        assert!(!path_of(busy.id()).wait_until_idle(limit, || ()));
        busy.kill().unwrap();
        busy.wait().unwrap();
        // A process that ended does nothing any more.
        assert!(path_of(busy.id()).wait_until_idle(limit, || ()));
        let mut waiting = path_of(idle.id());
        assert!(waiting.wait_until_idle(Duration::from_secs(5), || ()));
        // A task that runs for a moment between the two looks is not idle.
        let stdin = idle.stdin.take().unwrap();
        let write = || {
            use std::io::Write;
            (&stdin).write_all(b"x").unwrap();
            std::thread::sleep(Duration::from_millis(5));
        };
        assert!(!waiting.wait_until_idle(limit, write));
        drop(stdin);
        idle.wait().unwrap();

        assert!(waiting.select_application(std::process::id()));
        assert!(!waiting.select_application(u32::MAX), "no such process");
        for (module, is_provable) in [("ibus", true), ("xim", false)] {
            let mut application = Command::new("/bin/sleep")
                .arg("30")
                .env("GTK_IM_MODULE", module)
                .spawn()
                .unwrap();
            // The process has the environment of this test until the program starts.
            let deadline = Instant::now() + Duration::from_secs(5);
            let variable = format!("GTK_IM_MODULE={module}");
            let environment = format!("/proc/{}/environ", application.id());
            while !std::fs::read_to_string(&environment).is_ok_and(|text| text.contains(&variable))
            {
                assert!(Instant::now() < deadline);
            }
            let is_selected = waiting.select_application(application.id());
            application.kill().unwrap();
            application.wait().unwrap();
            assert_eq!(is_selected, is_provable, "{module}");
        }
    }
}
