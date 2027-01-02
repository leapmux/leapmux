//! Tests of the text input with the text fields of real toolkits.
//!
//! A program that reads the keyboard layout at once hides the loss of a character. A real toolkit
//! reads it when it handles the key.

use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use super::desktop_tests::{
    act, action, press, session, sway_fixture, wait_until, x11_fixture, Client, TAB,
};
use super::test_bus::TestBus;
use super::test_requirements::{program, python_module};
use super::tests::XvfbBackendFixture;
use super::x11_keyboard::KeyboardLayout;
use super::x11_live::X11SessionState;
use super::LinuxBackend;
use crate::backend::{BackendError, PlatformBackend as _};
use crate::held_inputs::SharedInput;
use crate::platform::action::samples;
use crate::proto::leapmux::computer_ipc::v1::StopSessionRequest;
use crate::proto::leapmux::v1::{ComputerAction, ComputerActionEffectStatus, ComputerSessionMode};
use crate::session::InputPermit;

/// A text field that fills its window, without a blinking cursor. The one of GTK works for three
/// seconds after the signal `SIGUSR1`. The arguments are the toolkit, the file for its text, and
/// the longest time in milliseconds for which its main loop stands still, again and again.
const TEXT_FIELD: &str = r#"
import os, random, signal, sys, time
toolkit, path, stall = sys.argv[1], sys.argv[2], int(sys.argv[3]) / 1000
def save(text):
    with open(path + ".new", "w", encoding="utf-8", newline="") as file:
        file.write(text)
    os.replace(path + ".new", path)
def stand_still():
    time.sleep(random.uniform(0, stall))
    return True
if toolkit == "gtk":
    import gi
    gi.require_version("Gtk", "3.0")
    from gi.repository import GLib, Gtk
    GLib.set_prgname("textfield")
    window, field = Gtk.Window(), Gtk.TextView()
    window.set_default_size(640, 480)
    window.get_settings().props.gtk_cursor_blink = False
    window.add(field)
    text = field.get_buffer()
    text.connect("changed", lambda _: save(text.props.text))
    window.show_all()
    GLib.timeout_add(7, stand_still)
    def work():
        end = time.monotonic() + 3
        while time.monotonic() < end: pass
        return True
    GLib.unix_signal_add(GLib.PRIORITY_DEFAULT, signal.SIGUSR1, work)
    GLib.idle_add(lambda: save(""))
    Gtk.main()
else:
    from PyQt6.QtCore import QTimer
    from PyQt6.QtWidgets import QApplication, QPlainTextEdit
    application, field, timer = QApplication(["textfield"]), QPlainTextEdit(), QTimer()
    field.resize(640, 480)
    application.setCursorFlashTime(0)
    field.textChanged.connect(lambda: save(field.toPlainText()))
    field.show()
    timer.timeout.connect(stand_still)
    timer.start(7)
    QTimer.singleShot(0, lambda: save(""))
    application.exec()
"#;

const TOOLKITS: [(&str, &str); 2] = [("gtk", "gi"), ("qt", "PyQt6.QtWidgets")];

struct TextField {
    program: Child,
    file: PathBuf,
    _directory: tempfile::TempDir,
}

impl TextField {
    /// Opens the window and gives it the input focus. Returns `None` on a host without the toolkit.
    fn open(
        fixture: &XvfbBackendFixture,
        client: &Client,
        toolkit: (&str, &str),
        stall: u32,
    ) -> Option<Self> {
        Self::open_with(fixture, client, toolkit, stall, &[])
    }

    /// As `open`, with more variables in the environment.
    fn open_with(
        fixture: &XvfbBackendFixture,
        client: &Client,
        toolkit: (&str, &str),
        stall: u32,
        environment: &[(&str, String)],
    ) -> Option<Self> {
        let (field, window) =
            Self::open_without_focus(fixture, client, toolkit, stall, environment)?;
        client.focus(window);
        // The field shows its cursor after the window has the focus.
        std::thread::sleep(Duration::from_millis(200));
        Some(field)
    }

    /// Opens the window as an agent does, and returns it also. The desktop has no window manager that
    /// gives it the input focus.
    fn open_without_focus(
        fixture: &XvfbBackendFixture,
        client: &Client,
        (toolkit, module): (&str, &str),
        stall: u32,
        environment: &[(&str, String)],
    ) -> Option<(Self, u32)> {
        let python = python_module(module)?;
        let directory = tempfile::tempdir().unwrap();
        let file = directory.path().join("text");
        let isolated = fixture.0.sessions[TAB].isolated.as_ref().unwrap();
        let mut program = Command::new(python);
        program
            .env("DISPLAY", &fixture.0.sessions[TAB].active_display_id)
            .env("XAUTHORITY", isolated.x11_server().unwrap().authority_file)
            .envs(environment.iter().cloned());
        let field = Self::start(program, toolkit, stall, (directory, file));
        let window = client.find("textfield").unwrap();
        Some((field, window))
    }

    /// Opens the window on a Sway desktop, which gives it the focus.
    fn open_on_sway(
        fixture: &XvfbBackendFixture,
        (toolkit, module): (&str, &str),
        stall: u32,
    ) -> Option<Self> {
        let python = python_module(module)?;
        program("Xwayland")?;
        let directory = tempfile::tempdir().unwrap();
        let file = directory.path().join("text");
        let isolated = fixture.0.sessions[TAB].isolated.as_ref().unwrap();
        let program = isolated.program(python).unwrap();
        let field = Self::start(program, toolkit, stall, (directory, file));
        std::thread::sleep(Duration::from_millis(300));
        Some(field)
    }

    /// Starts the Python `program` as an X11 application, and waits for its window.
    fn start(
        mut program: Command,
        toolkit: &str,
        stall: u32,
        (directory, file): (tempfile::TempDir, PathBuf),
    ) -> Self {
        let program = program
            .args(["-c", TEXT_FIELD, toolkit])
            .arg(&file)
            .arg(stall.to_string())
            .env("QT_QPA_PLATFORM", "xcb")
            .env("GDK_BACKEND", "x11")
            .env("NO_AT_BRIDGE", "1")
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .unwrap();
        let field = Self {
            program,
            file,
            _directory: directory,
        };
        let deadline = Instant::now() + Duration::from_secs(20);
        while field.text().is_none() {
            assert!(Instant::now() < deadline, "{toolkit} did not start");
            std::thread::sleep(Duration::from_millis(20));
        }
        field
    }

    fn text(&self) -> Option<String> {
        std::fs::read_to_string(&self.file).ok()
    }

    /// Waits until the field holds `expected`.
    fn expect(&self, expected: &str, context: &str) {
        let deadline = Instant::now() + Duration::from_secs(20);
        loop {
            let text = self.text().unwrap_or_default();
            if text == expected {
                return;
            }
            assert!(
                Instant::now() < deadline,
                "{context}: {} of {} characters, {text:?}",
                text.chars().count(),
                expected.chars().count()
            );
            std::thread::sleep(Duration::from_millis(10));
        }
    }

    fn signal(&self, signal: libc::c_int) {
        let program = self.program.id() as libc::pid_t;
        // SAFETY: The call has no memory argument, and nobody collected the program yet.
        assert_eq!(unsafe { libc::kill(program, signal) }, 0);
    }
}

impl Drop for TextField {
    fn drop(&mut self) {
        let _ = self.program.kill();
        let _ = self.program.wait();
    }
}

fn type_text(backend: &mut LinuxBackend, text: &str) -> Result<(), BackendError> {
    act(backend, false, samples::text(text)).map(|_| ())
}

/// Runs `check` with the text field of each toolkit.
fn with_each_toolkit(stall: u32, check: impl Fn(&mut LinuxBackend, &Client, &TextField, &str)) {
    for toolkit in TOOLKITS {
        let Some((mut fixture, client)) = x11_fixture(None) else {
            return;
        };
        if let Some(field) = TextField::open(&fixture, &client, toolkit, stall) {
            check(&mut fixture.0, &client, &field, toolkit.0);
        }
    }
}

#[test]
fn each_character_and_each_line_break_reaches_a_busy_application() {
    const TEXT: &str =
        "line one\nline two\n\n\tline Grüße, straße, naïve, Привет, 日本語, €\nÜ É 😀 {}~^`|\\\n";
    with_each_toolkit(100, |backend, _, field, toolkit| {
        type_text(backend, TEXT).unwrap();
        field.expect(TEXT, toolkit);
        // Another text needs other keys, while the application possibly reads the first one.
        let more = "αβγδε ČŠŽ漢字仮名\n";
        type_text(backend, more).unwrap();
        type_text(backend, "Å\r\nend").unwrap();
        field.expect(&format!("{TEXT}{more}Å\nend"), toolkit);
    });
}

#[test]
fn a_text_with_more_characters_than_free_keys_arrives_completely() {
    // 300 characters without a key, and each one comes two times.
    let text: String = (0x4e00..0x4e96)
        .filter_map(char::from_u32)
        .flat_map(|character| [character, character])
        .chain((0x4e00..0x4e96).rev().filter_map(char::from_u32))
        .collect();
    with_each_toolkit(30, |backend, _, field, toolkit| {
        type_text(backend, &text).unwrap();
        field.expect(&text, toolkit);
    });
}

/// IBus with a session bus of its own, as on a desktop of Ubuntu.
struct InputMethod {
    daemon: Child,
    environment: Vec<(&'static str, String)>,
    _bus: TestBus,
    _home: tempfile::TempDir,
}

impl InputMethod {
    /// Returns `None` on a host without IBus.
    fn start(fixture: &XvfbBackendFixture) -> Option<Self> {
        let (daemon, ibus) = (program("ibus-daemon")?, program("ibus")?);
        let bus = TestBus::start()?;
        let home = tempfile::tempdir().unwrap();
        let directory = home.path().display().to_string();
        let environment = vec![
            ("DISPLAY", fixture.0.sessions[TAB].active_display_id.clone()),
            (
                "XAUTHORITY",
                authority_file(&fixture.0).display().to_string(),
            ),
            ("DBUS_SESSION_BUS_ADDRESS", bus.address.clone()),
            ("HOME", directory.clone()),
            ("XDG_CONFIG_HOME", directory.clone()),
            ("XDG_CACHE_HOME", directory.clone()),
            ("XDG_RUNTIME_DIR", directory),
            ("GTK_IM_MODULE", "ibus".into()),
            ("GSETTINGS_BACKEND", "memory".into()),
        ];
        let quiet = |command: &mut Command| {
            command
                .envs(environment.iter().cloned())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()
                .unwrap()
        };
        let daemon = quiet(Command::new(daemon).args(["--panel", "disable"]));
        let method = Self {
            daemon,
            environment,
            _bus: bus,
            _home: home,
        };
        let deadline = Instant::now() + Duration::from_secs(20);
        loop {
            let mut selection = Command::new(&ibus);
            selection
                .args(["engine", "xkb:us::eng"])
                .envs(method.environment.iter().cloned())
                .stdout(Stdio::null())
                .stderr(Stdio::null());
            if selection.status().unwrap().success() {
                return Some(method);
            }
            assert!(Instant::now() < deadline, "IBus did not start");
            std::thread::sleep(Duration::from_millis(100));
        }
    }
}

impl Drop for InputMethod {
    fn drop(&mut self) {
        // The daemon ends its engines itself.
        // SAFETY: The call has no memory argument, and nobody collected the daemon yet.
        unsafe { libc::kill(self.daemon.id() as libc::pid_t, libc::SIGTERM) };
        let _ = self.daemon.wait();
    }
}

/// GTK never takes the input focus itself, and the X server then gives the keys to the window below the
/// pointer.
#[test]
fn a_text_arrives_completely_in_an_application_without_the_input_focus() {
    // More symbols than the free keys of the keyboard.
    let text: String = ('а'..='я').chain('α'..='ω').chain('ぁ'..='ん').collect();
    for toolkit in TOOLKITS {
        let Some((mut fixture, client)) = x11_fixture(None) else {
            return;
        };
        let field = TextField::open_without_focus(&fixture, &client, toolkit, 30, &[]);
        let Some((field, _)) = field else {
            continue;
        };
        act(&mut fixture.0, false, action("click", 100.0, 100.0)).unwrap();
        type_text(&mut fixture.0, &text).unwrap();
        field.expect(&text, toolkit.0);
    }
}

/// IBus inserts a character outside of ASCII itself, and GTK puts each other one back at the end of
/// its event queue.
#[test]
fn a_text_behind_an_input_method_keeps_its_order() {
    let text = "Grüße, naïve, Привет, 日本語, € 123 end. aäböcüdßeéfñgçhå\n".repeat(3);
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let Some(ibus) = InputMethod::start(&fixture) else {
        return;
    };
    let environment = &ibus.environment;
    let Some(field) = TextField::open_with(&fixture, &client, TOOLKITS[0], 0, environment) else {
        return;
    };
    let backend = &mut fixture.0;
    type_text(backend, &text).unwrap();
    field.expect(&text, "IBus");
    let x11 = session(backend).x11.as_mut().unwrap();
    assert!(!x11.take_unconfirmed_order(), "LeapMux has a proof");
}

/// An application can work for longer than the limit of one that hangs.
#[test]
fn a_text_waits_for_an_application_that_works() {
    let text: String = (0x4e00..0x4e80).filter_map(char::from_u32).collect();
    let Some((mut fixture, client)) = x11_fixture(None) else {
        return;
    };
    let Some(field) = TextField::open(&fixture, &client, TOOLKITS[0], 0) else {
        return;
    };
    field.signal(libc::SIGUSR1);
    let started = Instant::now();
    type_text(&mut fixture.0, &text).unwrap();
    assert!(started.elapsed() > Duration::from_secs(2));
    field.expect(&text, "a busy application");
}

#[test]
fn a_single_press_of_a_missing_symbol_reaches_a_busy_application() {
    with_each_toolkit(100, |backend, _, field, toolkit| {
        for key in ["é", "Ü", "я", "я", "€"] {
            act(backend, false, press(key)).unwrap();
        }
        field.expect("éÜяя€", toolkit);
    });
}

/// Nothing may report a success for a text that the application cannot receive.
#[test]
fn a_text_for_an_application_that_stands_still_ends_with_an_error() {
    let text: String = (0x4e00..0x4e80).filter_map(char::from_u32).collect();
    with_each_toolkit(0, |backend, _, field, toolkit| {
        field.signal(libc::SIGSTOP);
        let started = Instant::now();
        let error = type_text(backend, &text).unwrap_err();
        assert!(started.elapsed() < Duration::from_secs(5));
        assert!(error.message.contains("does not read"), "{}", error.message);
        let typed = error.typed_characters as usize;
        assert!(typed > 0 && typed < 128, "{typed}");
        field.signal(libc::SIGCONT);
        // The characters that the error counts arrive.
        let arrived: String = text.chars().take(typed).collect();
        field.expect(&arrived, toolkit);
    });
}

/// An agent repeats an action without an effect. So only an application that answers can show that
/// an action had none.
#[test]
fn an_application_that_stands_still_gives_no_proof_that_an_action_had_no_effect() {
    with_each_toolkit(0, |backend, _, field, toolkit| {
        let mut status = |input: ComputerAction| {
            let started = Instant::now();
            let reply = act(backend, true, input).unwrap();
            // One limit for the complete time, with room for the pictures of a slow host.
            assert!(started.elapsed() < Duration::from_secs(1), "{toolkit}");
            reply.effect.unwrap().status
        };
        let none = ComputerActionEffectStatus::None as i32;
        let unverified = ComputerActionEffectStatus::Unverified as i32;
        // The first motion can change the cursor of the text field.
        status(action("move", 300.0, 300.0));
        assert_eq!(status(press("Control")), none, "{toolkit}");
        assert_eq!(status(action("move", 320.0, 320.0)), none, "{toolkit}");
        field.signal(libc::SIGSTOP);
        assert_eq!(status(press("Control")), unverified, "{toolkit}");
        assert_eq!(
            status(action("move", 300.0, 300.0)),
            unverified,
            "{toolkit}"
        );
        field.signal(libc::SIGCONT);
    });
}

#[test]
fn caps_lock_a_second_layout_and_held_keys_do_not_change_a_text() {
    const TEXT: &str = "Hello, World 1! Grüße";
    let Some(setxkbmap) = program("setxkbmap") else {
        return;
    };
    with_each_toolkit(0, |backend, client, field, toolkit| {
        let layout = Command::new(&setxkbmap)
            .args(["-layout", "us,ru"])
            .env("DISPLAY", &backend.sessions[TAB].active_display_id)
            .env("XAUTHORITY", authority_file(backend))
            .status();
        assert!(layout.unwrap().success());
        let keyboard = super::x11_extensions::X11KeyboardLocks::open(&client.connection).unwrap();
        let locks = super::x11_extensions::KeyboardLocks {
            caps_lock: true,
            layout: 1,
        };
        assert!(keyboard.set(&client.connection, locks));
        let hold = |kind: &str| samples::key(kind, "Shift");
        act(backend, false, hold("key_down")).unwrap();
        type_text(backend, TEXT).unwrap();
        field.expect(TEXT, toolkit);
        // A single character needs the same layout. Shift is still down, and it applies here.
        for key in ["a", "1", "ü"] {
            act(backend, false, press(key)).unwrap();
        }
        field.expect(&format!("{TEXT}A!ü"), toolkit);
        // The user finds the keyboard as before.
        assert_eq!(client.keys_down(), 1);
        assert_eq!(keyboard.clear(&client.connection), Some(locks));
        act(backend, false, hold("key_up")).unwrap();
    });
}

fn authority_file(backend: &LinuxBackend) -> PathBuf {
    let isolated = backend.sessions[TAB].isolated.as_ref().unwrap();
    isolated.x11_server().unwrap().authority_file
}

#[test]
fn the_end_of_a_session_gives_the_keys_back_after_the_application_read_them() {
    with_each_toolkit(100, |backend, client, field, toolkit| {
        let before = client.connection.keyboard_layout().unwrap();
        let text = "Привет, 日本語";
        type_text(backend, text).unwrap();
        assert_ne!(client.connection.keyboard_layout().unwrap(), before);
        // The X server of the user stays after the session.
        let _server = session(backend).isolated.take();
        session(backend).mode = ComputerSessionMode::Physical;
        backend
            .stop_session(StopSessionRequest {
                tab_id: TAB.into(),
                session_generation: 1,
            })
            .unwrap();
        let after = client.connection.keyboard_layout().unwrap();
        assert_eq!(symbols(&after), symbols(&before), "{toolkit}");
        field.expect(text, toolkit);
    });
}

/// The symbols of each key. The server can report more columns after a change, and each of them is
/// empty.
fn symbols(layout: &KeyboardLayout) -> Vec<Vec<u32>> {
    let keys = layout.symbols.chunks_exact(layout.columns);
    keys.map(|key| {
        let end = key.iter().rposition(|symbol| *symbol != 0);
        key[..end.map_or(0, |end| end + 1)].to_vec()
    })
    .collect()
}

/// Connects another companion to the desktop.
fn open_companion(backend: &mut LinuxBackend) -> X11SessionState {
    let session = session(backend);
    let server = session.isolated.as_ref().unwrap().x11_server();
    X11SessionState::open(&session.active_display_id, server.as_ref()).unwrap()
}

/// The numbers of the record of the added keys: an owner window, a key, and two symbols for each key.
fn recorded_keys(client: &Client) -> Vec<[u32; 4]> {
    let record = client.connection.atom("_LEAPMUX_ADDED_KEYS").value();
    let root = client.connection.root();
    let numbers = client.connection.property(root, record, 4 * 256).wait();
    numbers.unwrap().values().as_chunks().0.to_vec()
}

/// Ends the connection of a companion as a crash does: its keys stay.
fn crash(client: &Client, companion: X11SessionState) {
    let owner = recorded_keys(client).last().unwrap()[0];
    drop(companion);
    // The server can read the questions of the next companion before this end.
    let deadline = Instant::now() + Duration::from_secs(10);
    while client.connection.attributes(owner).wait().is_some() {
        assert!(Instant::now() < deadline, "the server keeps the window");
        std::thread::sleep(Duration::from_millis(1));
    }
}

#[test]
fn the_keys_of_a_companion_that_crashed_serve_the_next_session() {
    with_each_toolkit(0, |backend, client, field, toolkit| {
        let before = client.connection.keyboard_layout().unwrap();
        // More symbols than the free keys can hold, so no key stays free.
        let mut text: String = ('а'..='я').chain('α'..='ω').collect();
        type_text(backend, &text).unwrap();
        field.expect(&text, toolkit);

        // A companion that connects after the crash can get the same number for its window.
        for (more, connects_before) in [("éü€", false), ("ăşţ", true)] {
            let next = connects_before.then(|| open_companion(backend));
            crash(client, session(backend).x11.take().unwrap());
            let next = next.unwrap_or_else(|| open_companion(backend));
            session(backend).x11 = Some(next);
            type_text(backend, more).unwrap();
            text.push_str(more);
            field.expect(&text, toolkit);
        }

        // Another program can also get that number.
        crash(client, session(backend).x11.take().unwrap());
        let window = client.connection.create_hidden_window();
        let mut keys = recorded_keys(client);
        for key in &mut keys {
            key[0] = window;
        }
        // The user took this key for something else since then.
        keys.push([window, client.code("Return").into(), 0x6e9, 0x6e9]);
        let record = client.connection.atom("_LEAPMUX_ADDED_KEYS").value();
        let root = client.connection.root();
        client
            .connection
            .set_numbers(root, record, keys.as_flattened());
        client.sync();
        // The end of a session also takes back the keys of the ones before it.
        open_companion(backend).remove_added_keys();
        let after = client.connection.keyboard_layout().unwrap();
        assert_eq!(symbols(&after), symbols(&before), "{toolkit}");
        // The server can answer this client before it reads the last request of the companion.
        wait_until("the record is empty", || recorded_keys(client).is_empty());
    });
}

/// A user can run two Workers on one desktop.
#[test]
fn two_companions_on_one_desktop_keep_the_keys_of_each_other() {
    with_each_toolkit(0, |backend, client, field, toolkit| {
        let before = client.connection.keyboard_layout().unwrap();
        let mut other = open_companion(backend);
        let mut text = "Привет, éü日本語".to_owned();
        // The application reads the keys after the end of the other companion.
        field.signal(libc::SIGSTOP);
        type_text(backend, &text).unwrap();
        other.remove_added_keys();
        field.signal(libc::SIGCONT);
        field.expect(&text, toolkit);
        let first = recorded_keys(client);
        assert_ne!(first, [] as [[u32; 4]; 0]);

        // Each one has a key of its own for a symbol, and no end of the other one takes it.
        let mut other = open_companion(backend);
        let held = SharedInput::default();
        let typed = other.type_part(&InputPermit::for_test(), &held, "éж");
        assert_eq!(typed, Ok("éж".len()));
        text.push_str("éж");
        field.expect(&text, toolkit);
        let both = recorded_keys(client);
        assert!(both.len() > first.len() && first.iter().all(|key| both.contains(key)));
        session(backend).x11.as_mut().unwrap().remove_added_keys();
        let layout = client.connection.keyboard_layout().unwrap();
        assert!(['é', 'ж'].into_iter().all(|character| {
            let symbol = super::keys::character_symbol(character).unwrap();
            layout.find(symbol).is_some()
        }));
        wait_until("the record has only the keys of the other one", || {
            recorded_keys(client).len() == both.len() - first.len()
        });

        // The first one takes the keys of the other one only after a crash.
        session(backend).x11.as_mut().unwrap().remove_added_keys();
        assert_ne!(symbols(&layout), symbols(&before));
        assert_eq!(client.connection.keyboard_layout().unwrap(), layout);
        crash(client, other);
        session(backend).x11.as_mut().unwrap().remove_added_keys();
        let after = client.connection.keyboard_layout().unwrap();
        assert_eq!(symbols(&after), symbols(&before), "{toolkit}");
    });
}

#[test]
fn an_x11_application_on_sway_that_stands_still_gets_each_character() {
    // More symbols than the keys that the keyboard can add at once.
    let text: String = ('а'..='я').chain('α'..='ω').chain('ぁ'..='ん').collect();
    for toolkit in TOOLKITS {
        let Some((mut fixture, _directory)) = sway_fixture(None) else {
            return;
        };
        let Some(field) = TextField::open_on_sway(&fixture, toolkit, 30) else {
            continue;
        };
        type_text(&mut fixture.0, &text).unwrap();
        field.expect(&text, toolkit.0);
        // An application that reads nothing gets no key with another symbol.
        field.signal(libc::SIGSTOP);
        let error = type_text(&mut fixture.0, &text).unwrap_err();
        assert!(
            error.message.contains("does not read its input"),
            "{}",
            error.message
        );
        field.signal(libc::SIGCONT);
    }
}

/// The error tells the agent to type the text again.
#[test]
fn a_text_is_right_after_an_application_on_sway_refused_it() {
    // The second text needs the keys of the first one at once.
    let first: String = ('а'..='я').collect();
    let second: String = ('α'..='ω').chain('ぁ'..='お').collect();
    for toolkit in TOOLKITS {
        let Some((mut fixture, _directory)) = sway_fixture(None) else {
            return;
        };
        let Some(field) = TextField::open_on_sway(&fixture, toolkit, 0) else {
            continue;
        };
        let backend = &mut fixture.0;
        type_text(backend, &first).unwrap();
        field.expect(&first, toolkit.0);
        field.signal(libc::SIGSTOP);
        assert_eq!(type_text(backend, &second).unwrap_err().typed_characters, 0);
        field.signal(libc::SIGCONT);
        type_text(backend, &second).unwrap();
        field.expect(&format!("{first}{second}"), toolkit.0);
    }
}
