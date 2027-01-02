//! Tests of the start of programs on each kind of desktop.

use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use super::desktop_tests::{
    act, change_displays, check_pause_meanwhile, session, sway_fixture, wait_until, x11_fixture,
    PhysicalFixture, TAB,
};
use super::program_scope::tests::FakeManager;
use super::test_requirements::{program, python_module};
use super::tests::add_virtual_desktop;
use super::LinuxBackend;
use crate::backend::{BackendError, PlatformBackend};
use crate::inspect::samples as replies;
use crate::platform::action::samples;
use crate::proto::leapmux::computer_ipc::v1::InspectRequest;
use crate::proto::leapmux::v1::{
    computer_action::Action as Kind, ComputerActionEffectStatus, ComputerCommand,
    ComputerSessionMode, RpcErrorReason,
};
use crate::runner::samples::{polled_each, without_polls};
use crate::session::InputPermit;
use crate::stop::StopSignal;

/// Writes its environment into the file of its first argument, and opens a window.
const WINDOW: &str = r#"
import os, sys
import gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk
path = sys.argv[1]
with open(path + ".new", "w") as file:
    file.write("\n".join(f"{name}={value}" for name, value in os.environ.items()))
os.replace(path + ".new", path)
window = Gtk.Window(title="Started")
window.show_all()
Gtk.main()
"#;

fn run(backend: &mut LinuxBackend, args: &[&str]) -> Result<(), BackendError> {
    let args = args.iter().map(|arg| (*arg).to_owned()).collect();
    let run = samples::of(Kind::AppRun(ComputerCommand { args }));
    act(backend, false, run).map(|_| ())
}

fn open(backend: &mut LinuxBackend, app: &str) -> Result<(), BackendError> {
    act(backend, false, samples::of(Kind::AppOpen(app.into()))).map(|_| ())
}

fn titles(backend: &mut LinuxBackend) -> Vec<String> {
    let windows = session(backend).windows().unwrap();
    windows
        .into_iter()
        .map(|window| window.info.title)
        .collect()
}

/// Waits for a file, and returns its text.
fn read(file: &Path) -> String {
    let deadline = Instant::now() + Duration::from_secs(20);
    loop {
        if let Ok(text) = std::fs::read_to_string(file) {
            return text;
        }
        assert!(Instant::now() < deadline, "{} is missing", file.display());
        std::thread::sleep(Duration::from_millis(20));
    }
}

fn variable<'a>(environment: &'a str, name: &str) -> Option<&'a str> {
    let mut lines = environment.lines();
    lines.find_map(|line| line.strip_prefix(name)?.strip_prefix('='))
}

/// A process can run for a moment after the end of its desktop, because the kernel takes its environment
/// first. So a test waits for the end.
fn is_running(pid: &str) -> bool {
    let stat = std::fs::read_to_string(format!("/proc/{pid}/stat"));
    stat.is_ok_and(|stat| !stat.contains(") Z "))
}

/// Writes a desktop entry into a directory of applications that only this desktop uses.
fn install(backend: &mut LinuxBackend, directory: &Path, command: &str) {
    let applications = directory.join("data/applications");
    std::fs::create_dir_all(&applications).unwrap();
    let entry = format!("[Desktop Entry]\nType=Application\nName=Notes\nExec={command}\n");
    std::fs::write(applications.join("leapmux-notes.desktop"), entry).unwrap();
    let isolated = session(backend).isolated.as_mut().unwrap();
    let data = directory.join("data").display().to_string();
    isolated.plan.env.insert("XDG_DATA_HOME".into(), data);
}

fn check_virtual_desktop(
    backend: &mut LinuxBackend,
    directory: &Path,
    python: &Path,
    is_sway: bool,
) {
    let script = directory.join("window.py");
    std::fs::write(&script, WINDOW).unwrap();
    let report = directory.join("environment");
    let command = format!(
        "{} {} {}",
        python.display(),
        script.display(),
        report.display()
    );
    install(backend, directory, &command);

    open(backend, "leapmux-notes").unwrap();
    // The action returns when the window is there.
    assert!(titles(backend).contains(&"Started".to_owned()));
    let environment = read(&report);
    let value = |name| variable(&environment, name);
    assert_eq!(value("GNOME_ACCESSIBILITY"), Some("1"));
    let desktop = if is_sway { Some("sway") } else { None };
    assert_eq!(value("XDG_CURRENT_DESKTOP"), desktop);
    assert_eq!(value("WAYLAND_DISPLAY").is_some(), is_sway);
    assert!(value("DISPLAY").is_some_and(|display| display.starts_with(':')));
    assert_eq!(value("SESSION_MANAGER"), None);
    // The settings of the program are not the ones of the user, and not in memory.
    let settings = PathBuf::from(value("XDG_CONFIG_HOME").unwrap());
    let settings = settings.parent().unwrap().to_owned();
    assert!(settings.is_dir());
    let runtime = PathBuf::from(value("XDG_RUNTIME_DIR").unwrap());
    assert!(!settings.starts_with(&runtime));

    let error = open(backend, "leapmux-no-such-app").unwrap_err();
    assert!(
        error.message.contains("no installed application"),
        "{}",
        error.message
    );

    // A program that left its process group, and one that ignores the first signal.
    let pids = directory.join("pids");
    let script = format!(
        "setsid sh -c 'trap \"\" TERM; echo $$ > {0}.new; mv {0}.new {0}; while :; do sleep 1; done' &",
        pids.display()
    );
    run(backend, &["sh", "-c", &script]).unwrap();
    let pid = read(&pids).trim().to_owned();
    assert!(is_running(&pid));
    backend.shutdown();
    wait_until("the program ends with its desktop", || !is_running(&pid));
    assert!(!settings.exists() && !runtime.exists());
}

#[test]
fn an_installed_application_opens_on_a_virtual_desktop_and_ends_with_it() {
    let Some(python) = python_module("gi") else {
        return;
    };
    if program("gtk-launch").is_none() {
        return;
    }
    if let Some((mut fixture, _client)) = x11_fixture(None) {
        let directory = tempfile::tempdir().unwrap();
        check_virtual_desktop(&mut fixture.0, directory.path(), &python, false);
    }
    if let Some((mut fixture, directory)) = sway_fixture(None) {
        check_virtual_desktop(&mut fixture.0, directory.path(), &python, true);
    }
}

#[test]
fn a_pause_in_the_middle_of_a_search_gives_no_elements() {
    let (Some(python), Some((mut fixture, _client))) = (python_module("gi"), x11_fixture(None))
    else {
        return;
    };
    let backend = &mut fixture.0;
    let directory = tempfile::tempdir().unwrap();
    let report = directory.path().join("environment");
    let python = python.display().to_string();
    run(backend, &[&python, "-c", WINDOW, report.to_str().unwrap()]).unwrap();
    assert!(titles(backend).contains(&"Started".to_owned()));
    change_displays(backend);
    let request = InspectRequest {
        tab_id: TAB.into(),
        session_generation: 1,
        req: Some(replies::request(replies::query("snapshot", "", false))),
    };
    let (reply, events) = polled_each(Duration::ZERO, |meanwhile| {
        backend.inspect(request, meanwhile)
    });
    check_pause_meanwhile(&reply.err().unwrap(), &events);
}

#[test]
fn a_program_that_d_bus_starts_knows_the_display() {
    let Some((mut fixture, directory)) = sway_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let isolated = session(backend).isolated.as_ref().unwrap();
    let report = directory.path().join("report");
    let services = Path::new(&isolated.plan.env["XDG_RUNTIME_DIR"]).join("dbus-1/services");
    std::fs::create_dir_all(&services).unwrap();
    let service = format!(
        "[D-BUS Service]\nName=org.leapmux.Test\nExec=/bin/sh -c 'env > {0}.new; mv {0}.new {0}'\n",
        report.display()
    );
    std::fs::write(services.join("org.leapmux.Test.service"), service).unwrap();
    let address = isolated.plan.dbus_address.clone();
    run(backend, &["true"]).unwrap();
    let bus = zbus::blocking::connection::Builder::address(&*address)
        .unwrap()
        .method_timeout(Duration::from_secs(1))
        .build()
        .unwrap();
    let reload = bus.call_method(
        Some("org.freedesktop.DBus"),
        "/org/freedesktop/DBus",
        Some("org.freedesktop.DBus"),
        "ReloadConfig",
        &(),
    );
    reload.unwrap();
    // The program never takes its name, so the call itself fails.
    let _ = bus.call_method(
        Some("org.freedesktop.DBus"),
        "/org/freedesktop/DBus",
        Some("org.freedesktop.DBus"),
        "StartServiceByName",
        &("org.leapmux.Test", 0_u32),
    );
    let environment = read(&report);
    for name in [
        "DISPLAY",
        "WAYLAND_DISPLAY",
        "XDG_CONFIG_HOME",
        "GNOME_ACCESSIBILITY",
    ] {
        assert!(
            variable(&environment, name).is_some(),
            "{name}: {environment}"
        );
    }
}

#[test]
fn a_program_on_the_desktop_of_the_user_stays_after_the_session() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let directory = tempfile::tempdir().unwrap();
    let report = directory.path().join("report");
    let script = format!(
        "{{ echo PID=$$; env; }} > {0}.new; mv {0}.new {0}; exec sleep 60",
        report.display()
    );
    let backend = &mut fixture.x11.0;
    let display = session(backend).active_display_id.clone();
    run(backend, &["sh", "-c", &script]).unwrap();
    let environment = read(&report);
    let value = |name| variable(&environment, name);
    assert_eq!(value("DISPLAY"), Some(&*display));
    assert_eq!(value("GNOME_ACCESSIBILITY"), Some("1"));
    // The program has the directories of the user.
    for name in [
        "XDG_CONFIG_HOME",
        "XDG_RUNTIME_DIR",
        "DBUS_SESSION_BUS_ADDRESS",
    ] {
        assert_eq!(value(name), std::env::var(name).ok().as_deref(), "{name}");
    }
    let pid = value("PID").unwrap();
    backend.shutdown();
    assert!(is_running(pid), "the program belongs to the user");
    // SAFETY: The call has no memory argument, and the program is a child of this test.
    unsafe { libc::kill(pid.parse().unwrap(), libc::SIGKILL) };
}

/// systemd ends each process in the control group of LeapMux when the service stops.
#[test]
fn a_program_on_the_desktop_of_the_user_gets_a_scope_and_one_of_a_virtual_desktop_none() {
    let Some(mut fixture) = PhysicalFixture::start() else {
        return;
    };
    let directory = tempfile::tempdir().unwrap();
    let report = directory.path().join("report");
    let fake = FakeManager::start(&report, Duration::ZERO).unwrap();
    let backend = &mut fixture.x11.0;
    backend.service_manager = fake.manager.clone();
    let script = format!("echo $$ > {0}.new; mv {0}.new {0}", report.display());
    run(backend, &["sh", "-c", &script]).unwrap();
    let process: u32 = read(&report).trim().parse().unwrap();
    let scopes = || fake.scopes.lock().unwrap().clone();
    let [(name, moved, false)] = &scopes()[..] else {
        panic!("{:?}", scopes());
    };
    assert_eq!(*moved, process);
    assert!(name.starts_with("app-leapmux-sh-"), "{name}");

    // A program that continues needs the one that reads its messages, also after LeapMux.
    run(backend, &["sleep", "30"]).unwrap();
    let programs: Vec<_> = scopes()[1..]
        .iter()
        .map(|(_, process, _)| {
            let name = std::fs::read_to_string(format!("/proc/{process}/comm")).unwrap();
            (name.trim().to_owned(), *process)
        })
        .collect();
    let names: Vec<_> = programs.iter().map(|(name, _)| name.as_str()).collect();
    assert_eq!(names, ["sleep", "cat"]);
    // SAFETY: The call has no memory argument, and the program is a child of this test.
    unsafe { libc::kill(programs[0].1 as libc::pid_t, libc::SIGKILL) };

    session(backend).mode = ComputerSessionMode::Virtual;
    run(backend, &["true"]).unwrap();
    assert_eq!(scopes().len(), 3);
}

/// The companion has 2.5 s for its complete end.
#[test]
fn several_virtual_desktops_end_at_the_same_time() {
    const DESKTOPS: u32 = 6;
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let directory = tempfile::tempdir().unwrap();
    for number in 1..DESKTOPS {
        add_virtual_desktop(backend, &format!("desktop {number}"));
    }
    let tabs: Vec<_> = backend.sessions.keys().cloned().collect();
    let mut pids = Vec::new();
    for tab in &tabs {
        // Each desktop needs 0.25 s for a program that ignores the first signal.
        let report = directory.path().join(tab);
        let isolated = backend.sessions[tab].isolated.as_ref().unwrap();
        let mut program = isolated.program("/bin/sh").unwrap();
        let script =
            "trap '' TERM; echo $$ > \"$0.new\"; mv \"$0.new\" \"$0\"; while :; do sleep 1; done";
        program.args(["-c", script]).arg(&report);
        let mut program = program.spawn().unwrap();
        pids.push(read(&report).trim().to_owned());
        std::thread::spawn(move || program.wait());
    }
    let started = Instant::now();
    backend.shutdown();
    let needed = started.elapsed();
    wait_until("each program ends with its desktop", || {
        pids.iter().all(|pid| !is_running(pid))
    });
    assert!(
        needed < Duration::from_millis(250) * (DESKTOPS - 1),
        "{needed:?}"
    );
}

/// The program of a desktop entry can fail after `gtk-launch` ended without an error, as a snap does on
/// a virtual desktop.
#[test]
fn an_application_that_ends_without_a_window_tells_its_last_message() {
    if program("gtk-launch").is_none() {
        return;
    }
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let directory = tempfile::tempdir().unwrap();
    let script = directory.path().join("snap.sh");
    std::fs::write(
        &script,
        "echo 'cannot track application process' >&2\nexit 46\n",
    )
    .unwrap();
    let backend = &mut fixture.0;
    install(
        backend,
        directory.path(),
        &format!("sh {}", script.display()),
    );
    let open = samples::of(Kind::AppOpen("leapmux-notes".into()));
    let effect = act(backend, true, open).unwrap().effect.unwrap();
    assert_eq!(effect.status(), ComputerActionEffectStatus::Unverified);
    assert_eq!(
        effect.error_message,
        "The program ended without a new window. Its last message: cannot track application process"
    );
}

/// A message is no reason to think that the program ended.
#[test]
fn a_program_that_runs_without_a_window_gives_no_last_message() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let script = "echo 'the cache is old' >&2; exec sleep 30";
    let args = ["sh", "-c", script].map(str::to_owned).to_vec();
    let run = samples::of(Kind::AppRun(ComputerCommand { args }));
    let effect = act(&mut fixture.0, true, run).unwrap().effect.unwrap();
    assert!(
        !effect.error_message.contains("cache"),
        "{}",
        effect.error_message
    );
}

/// Opens a window with two menus. Without a window manager, the one below the pointer is active.
const MENUS: &str = r#"
import gi
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk
bar = Gtk.MenuBar()
for title, entries in (("File", ("New",)), ("Edit", ("Undo", "Copy"))):
    menu = Gtk.Menu()
    for entry in entries:
        menu.append(Gtk.MenuItem(label=entry))
    top = Gtk.MenuItem(label=title)
    top.set_submenu(menu)
    bar.append(top)
window = Gtk.Window(title="Menus")
window.set_default_size(640, 480)
window.add(bar)
window.show_all()
Gtk.main()
"#;

#[test]
fn a_missing_menu_entry_is_an_error_with_the_entries_of_its_menu() {
    let Some(python) = python_module("gi") else {
        return;
    };
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    run(backend, &[&python.display().to_string(), "-c", MENUS]).unwrap();
    let mut select = |path: [&str; 2]| act(backend, false, samples::menu(&path)).map(|_| ());
    // The application tells its elements a moment after its window opened.
    let deadline = Instant::now() + Duration::from_secs(20);
    while let Err(error) = select(["File", "New"]) {
        assert!(Instant::now() < deadline, "{}", error.message);
        std::thread::sleep(Duration::from_millis(50));
    }
    assert_eq!(
        select(["Edit", "Select All"]).unwrap_err().message,
        r#"the menu "Edit" has no entry "Select All". It has: "Undo", "Copy""#
    );
}

#[test]
fn a_program_never_starts_after_the_stop_shortcut() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let stop = StopSignal::new();
    let ended = InputPermit::until_stop(stop.permit());
    stop.press();
    let directory = tempfile::tempdir().unwrap();
    let report = directory.path().join("report");
    let args = ["touch".to_owned(), report.display().to_string()];
    let backend = &mut fixture.0;
    let refused = without_polls(|meanwhile| backend.run_program(TAB, &ended, &args, meanwhile));
    assert_eq!(refused.unwrap_err().reason, BackendError::stopped().reason);
    assert!(!report.exists());
}

#[test]
fn a_program_can_write_messages_after_the_stop_shortcut() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let directory = tempfile::tempdir().unwrap();
    let report = directory.path().join("report");
    let stop = StopSignal::new();
    let permit = InputPermit::until_stop(stop.permit());
    // The message is far larger than a pipe.
    let script = "sleep 0.6; head -c 1000000 /dev/zero >&2 && touch \"$0\"";
    let args = ["sh", "-c", script, &report.display().to_string()].map(str::to_owned);
    let backend = &mut fixture.0;
    let (result, _) = std::thread::scope(|scope| {
        scope.spawn(|| {
            std::thread::sleep(Duration::from_millis(200));
            stop.press();
        });
        polled_each(Duration::from_millis(10), |meanwhile| {
            backend.run_program(TAB, &permit, &args, meanwhile)
        })
    });
    assert_eq!(result.unwrap_err().reason, BackendError::stopped().reason);
    assert!(!report.exists());
    read(&report);
}

#[test]
fn an_error_about_a_program_holds_none_of_its_arguments() {
    let Some((mut fixture, _client)) = x11_fixture(None) else {
        return;
    };
    let backend = &mut fixture.0;
    let error = run(backend, &["/opt/leapmux-missing", "--token=secret"]).unwrap_err();
    assert_eq!(error.message, "the program leapmux-missing was not found");
    let error = run(backend, &["/bin/sh", "-c", "exit 7", "secret"]).unwrap_err();
    assert!(error.message.contains("sh ended at once") && error.message.contains('7'));
    assert!(!error.message.contains("secret"), "{}", error.message);
    assert_eq!(error.reason, RpcErrorReason::Unspecified);
    for args in [&[][..], &[""]] {
        assert!(run(backend, args).is_err());
    }
}
