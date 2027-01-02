//! The state of the login session that shows the controlled display: whether it still exists, and
//! whether it has the screen now. A lock screen on this display is an ordinary window, so nothing
//! looks for it. One on another console takes the screen away.
//!
//! The backend reads this state again before each action and in each poll.

use std::time::Duration;

use crate::proto::leapmux::v1::ComputerBlockedReason;

/// Who has the screen of the computer now.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum ScreenOwner {
    /// The login session that LeapMux controls.
    #[default]
    ThisLogin,
    /// A sign-in screen on another console. A display manager such as LightDM locks a login this
    /// way.
    SignInScreen,
    /// The login of another person, or an owner that LeapMux does not know.
    AnotherLogin,
}

/// How long the screen can be without a session before it counts as the one of another person. A
/// display manager can show the console of its sign-in screen a moment before the session of that
/// screen exists. Later, only a person who uses a console without a session explains it.
const LONGEST_EMPTY_SCREEN: Duration = Duration::from_secs(5);

/// What logind tells about the session that has the screen in place of this login.
#[derive(Clone, Debug, PartialEq, Eq)]
enum SessionOnScreen {
    /// The class of the session.
    Class(String),
    /// No session has the screen, for this time.
    Absent(Duration),
    /// logind did not answer.
    Unknown,
}

impl ScreenOwner {
    /// Only a class that logind gives to a sign-in screen counts as one, so no other person passes
    /// for it.
    fn in_place_of_this_login(session: &SessionOnScreen) -> Self {
        let is_sign_in_screen = match session {
            SessionOnScreen::Class(class) => matches!(class.as_str(), "greeter" | "lock-screen"),
            SessionOnScreen::Absent(time) => *time < LONGEST_EMPTY_SCREEN,
            SessionOnScreen::Unknown => false,
        };
        if is_sign_in_screen {
            Self::SignInScreen
        } else {
            Self::AnotherLogin
        }
    }
}

/// Sampled Linux session-authority state from logind, the portal and the keyboards.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LinuxAuthoritySnapshot {
    pub screen_owner: ScreenOwner,
    pub portal_closed: bool,
    /// A keyboard is readable, so that the stop shortcut works.
    pub stop_monitor_available: bool,
    /// Why a part of the state is unknown. An unknown state is no authority.
    pub failure: Option<String>,
}

impl Default for LinuxAuthoritySnapshot {
    fn default() -> Self {
        Self {
            screen_owner: ScreenOwner::ThisLogin,
            portal_closed: false,
            stop_monitor_available: true,
            failure: None,
        }
    }
}

/// Evaluation result for Linux session authority.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum LinuxAuthorityState {
    Authorized,
    /// The desktop is not on the screen now, and it returns without a handback. Holds the message
    /// for the user.
    Interrupted(String),
    Blocked {
        reason: ComputerBlockedReason,
        message: String,
    },
}

/// The screen that a login session must show.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ControlledScreen {
    /// The value of `DISPLAY`.
    pub display: String,
    /// The number of the Linux console of the X server.
    pub virtual_terminal: Option<u32>,
}

/// A login session as logind describes it.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct LoginSession {
    /// The type of the session, such as `x11`, `wayland` or `tty`.
    pub kind: String,
    /// `user` for a login of a person.
    pub class: String,
    pub display: String,
    pub virtual_terminal: u32,
    pub remote: bool,
    /// The user logged out, and a program of the login still runs. logind keeps the display of
    /// such a session, also after the next login.
    pub closing: bool,
}

/// Returns the number of an X11 display: `1` for `:1`, `:1.0` and `unix:1`.
fn display_number(display: &str) -> Option<&str> {
    let (host, number) = display.rsplit_once(':')?;
    let number = number.split('.').next()?;
    (matches!(host, "" | "unix") && !number.is_empty()).then_some(number)
}

/// Finds the login session that shows `screen`.
///
/// A display manager tells logind the display. A session that `startx` opens has the type
/// `tty` and no display, and only the console identifies it.
#[must_use]
pub fn select_login_session<'a>(
    sessions: impl IntoIterator<Item = &'a LoginSession>,
    screen: &ControlledScreen,
) -> Option<usize> {
    let candidates: Vec<_> = sessions
        .into_iter()
        .enumerate()
        .filter(|(_, session)| {
            !session.remote
                && !session.closing
                && session.class.starts_with("user")
                && session.kind != "wayland"
        })
        .collect();
    let number = display_number(&screen.display)?;
    let shows_display = |session: &LoginSession| display_number(&session.display) == Some(number);
    let shows_console = |session: &LoginSession| {
        session.display.is_empty()
            && screen
                .virtual_terminal
                .is_some_and(|console| console > 0 && console == session.virtual_terminal)
    };
    let find = |matches: &dyn Fn(&LoginSession) -> bool| {
        candidates
            .iter()
            .find(|(_, session)| matches(session))
            .map(|(index, _)| *index)
    };
    find(&shows_display).or_else(|| find(&shows_console))
}

#[cfg(target_os = "linux")]
pub(super) use monitor::LoginMonitor;

#[cfg(target_os = "linux")]
mod monitor {
    use std::collections::HashMap;
    use std::time::{Duration, Instant};

    use zbus::blocking::connection::Builder;
    use zbus::blocking::Connection;
    use zbus::zvariant::{DynamicDeserialize, DynamicType, OwnedObjectPath, OwnedValue};

    use super::{
        select_login_session, ControlledScreen, LinuxAuthoritySnapshot, LoginSession, ScreenOwner,
        SessionOnScreen,
    };
    use crate::platform::linux::dbus::{connect, silent_daemon};

    const LOGIN1: &str = "org.freedesktop.login1";

    type Properties = HashMap<String, OwnedValue>;
    type SessionEntry = (String, u32, String, String, OwnedObjectPath);

    /// The connection to a D-Bus daemon.
    #[derive(Default)]
    struct Bus {
        /// The address in a test. `None` is the bus of the system.
        address: Option<String>,
        connection: Option<Connection>,
        /// The daemon did not answer. No other connection starts before this time.
        retry_at: Option<Instant>,
    }

    impl Bus {
        /// The time between two connections to a daemon that does not answer. Each one leaves a
        /// thread and a descriptor until the daemon answers.
        const RETRY_INTERVAL: Duration = Duration::from_secs(30);

        #[cfg(test)]
        fn at(address: &str) -> Self {
            Self {
                address: Some(address.into()),
                ..Default::default()
            }
        }

        /// Returns the open connection, or connects to the bus.
        fn connect(&mut self) -> zbus::Result<Connection> {
            if let Some(connection) = &self.connection {
                return Ok(connection.clone());
            }
            if self
                .retry_at
                .is_some_and(|retry_at| Instant::now() < retry_at)
            {
                return Err(silent_daemon());
            }
            self.retry_at = None;
            let address = self.address.clone();
            let connection = connect(move || match address {
                Some(address) => Builder::address(address.as_str()),
                None => Builder::system(),
            });
            match connection {
                Ok(connection) => Ok(self.connection.insert(connection).clone()),
                Err(error) => {
                    if is_silent(&error) {
                        self.retry_at = Some(Instant::now() + Self::RETRY_INTERVAL);
                    }
                    Err(error)
                }
            }
        }

        /// Closes the connection after an error, unless the service itself answered with it.
        fn drop_after(&mut self, error: &zbus::Error) {
            if !matches!(error, zbus::Error::MethodError(..)) {
                self.connection = None;
            }
        }
    }

    /// Reports whether the daemon did not answer, in contrast to a daemon that does not run.
    fn is_silent(error: &zbus::Error) -> bool {
        matches!(error, zbus::Error::InputOutput(error)
            if error.kind() == std::io::ErrorKind::TimedOut)
    }

    /// Reads the state of the login session. It keeps its D-Bus connection, because the backend
    /// asks 60 times each second.
    #[derive(Default)]
    pub(in crate::platform::linux) struct LoginMonitor {
        system: Bus,
        /// The login session that shows the screen.
        session: Option<(ControlledScreen, OwnedObjectPath)>,
        /// Since when no session at all has the screen.
        pub(super) empty_since: Option<Instant>,
    }

    fn call<R: for<'d> DynamicDeserialize<'d>>(
        connection: &Connection,
        destination: &str,
        path: &str,
        interface: &str,
        method: &str,
        body: &(impl serde::Serialize + DynamicType),
    ) -> zbus::Result<R> {
        connection
            .call_method(Some(destination), path, Some(interface), method, body)?
            .body()
            .deserialize()
    }

    fn property<T: TryFrom<OwnedValue>>(properties: &Properties, name: &str) -> Result<T, String> {
        properties
            .get(name)
            .and_then(|value| value.try_clone().ok())
            .and_then(|value| T::try_from(value).ok())
            .ok_or_else(|| format!("logind does not report {name}"))
    }

    fn session_properties(system: &Connection, path: &OwnedObjectPath) -> zbus::Result<Properties> {
        call(
            system,
            LOGIN1,
            path.as_str(),
            "org.freedesktop.DBus.Properties",
            "GetAll",
            &"org.freedesktop.login1.Session",
        )
    }

    impl LoginMonitor {
        #[cfg(test)]
        pub(in crate::platform::linux) fn on_bus(system: &str) -> Self {
            Self {
                system: Bus::at(system),
                ..Default::default()
            }
        }

        /// Reads the present state into `snapshot`.
        pub(in crate::platform::linux) fn sample(
            &mut self,
            screen: &ControlledScreen,
            snapshot: &mut LinuxAuthoritySnapshot,
        ) {
            snapshot.screen_owner = ScreenOwner::AnotherLogin;
            match self.login_session_state(screen) {
                Ok(Some(properties)) => match property(&properties, "Active") {
                    Ok(true) => {
                        self.empty_since = None;
                        snapshot.screen_owner = ScreenOwner::ThisLogin;
                    }
                    Ok(false) => {
                        let session = self.session_on_screen(&properties);
                        snapshot.screen_owner = ScreenOwner::in_place_of_this_login(&session);
                    }
                    Err(message) => snapshot.failure = Some(message),
                },
                Ok(None) => {
                    snapshot.failure = Some(format!(
                        "No local X11 login session shows the display {}",
                        screen.display
                    ));
                }
                Err(error) => {
                    self.session = None;
                    self.system.drop_after(&error);
                    snapshot.failure = Some(format!("logind is not available: {error}"));
                }
            }
        }

        /// Finds the session that has the screen of this login now.
        fn session_on_screen(&mut self, login: &Properties) -> SessionOnScreen {
            let class = self.class_on_screen(login);
            if class.as_deref() != Some("") {
                self.empty_since = None;
            }
            match class {
                Some(class) if class.is_empty() => {
                    let since = self.empty_since.get_or_insert_with(Instant::now);
                    SessionOnScreen::Absent(since.elapsed())
                }
                Some(class) => SessionOnScreen::Class(class),
                None => SessionOnScreen::Unknown,
            }
        }

        /// Reads the class of the session that has the screen. It is empty without such a session,
        /// and `None` when logind does not tell it.
        fn class_on_screen(&mut self, login: &Properties) -> Option<String> {
            let system = self.system.connect().ok()?;
            let (_, seat): (String, OwnedObjectPath) = property(login, "Seat").ok()?;
            let active: OwnedValue = call(
                &system,
                LOGIN1,
                seat.as_str(),
                "org.freedesktop.DBus.Properties",
                "Get",
                &("org.freedesktop.login1.Seat", "ActiveSession"),
            )
            .ok()?;
            let (session, path) = <(String, OwnedObjectPath)>::try_from(active).ok()?;
            if session.is_empty() {
                return Some(String::new());
            }
            property(&session_properties(&system, &path).ok()?, "Class")
                .ok()
                .filter(|class: &String| !class.is_empty())
        }

        /// Reads the properties of the login session that shows `screen`. `Ok(None)` means that
        /// no session shows it.
        fn login_session_state(
            &mut self,
            screen: &ControlledScreen,
        ) -> zbus::Result<Option<Properties>> {
            let system = self.system.connect()?;
            if let Some((_, path)) = self.session.as_ref().filter(|(known, _)| known == screen) {
                let properties = session_properties(&system, path)?;
                if !is_closing(&properties) {
                    return Ok(Some(properties));
                }
            }
            self.session = None;
            let Some(path) = find_session(&system, screen)? else {
                return Ok(None);
            };
            let properties = session_properties(&system, &path)?;
            self.session = Some((screen.clone(), path));
            Ok(Some(properties))
        }
    }

    /// Reports whether the login of a session ended. logind keeps the session as long as one of
    /// its programs runs.
    fn is_closing(properties: &Properties) -> bool {
        property::<String>(properties, "State").is_ok_and(|state| state == "closing")
    }

    fn find_session(
        system: &Connection,
        screen: &ControlledScreen,
    ) -> zbus::Result<Option<OwnedObjectPath>> {
        // SAFETY: The call has no precondition and cannot fail.
        let user = unsafe { libc::getuid() };
        let entries: Vec<SessionEntry> = call(
            system,
            LOGIN1,
            "/org/freedesktop/login1",
            "org.freedesktop.login1.Manager",
            "ListSessions",
            &(),
        )?;
        let mut paths = Vec::new();
        let mut sessions = Vec::new();
        for (_, owner, _, _, path) in entries {
            if owner != user {
                continue;
            }
            // A session can close after the list was read.
            let Ok(properties) = session_properties(system, &path) else {
                continue;
            };
            let text = |name| property::<String>(&properties, name).unwrap_or_default();
            sessions.push(LoginSession {
                kind: text("Type"),
                class: text("Class"),
                display: text("Display"),
                virtual_terminal: property(&properties, "VTNr").unwrap_or(0),
                remote: property(&properties, "Remote").unwrap_or(true),
                closing: is_closing(&properties),
            });
            paths.push(path);
        }
        Ok(select_login_session(&sessions, screen).map(|index| paths.swap_remove(index)))
    }
}

/// The message of an interruption while the sign-in screen is visible.
const SIGN_IN_SCREEN: &str = "The computer shows its sign-in screen, and LeapMux has no picture of it. LeapMux continues when this login has the screen again";

/// Evaluates `snapshot` into `Authorized`, an interruption, or a concrete `Blocked` reason for
/// atomic teardown. A block is more important than an interruption.
#[must_use]
pub fn evaluate_linux_authority(snapshot: &LinuxAuthoritySnapshot) -> LinuxAuthorityState {
    if let Some(failure) = &snapshot.failure {
        return LinuxAuthorityState::Blocked {
            reason: ComputerBlockedReason::SessionAuthorityLost,
            message: failure.clone(),
        };
    }
    if !snapshot.stop_monitor_available {
        return LinuxAuthorityState::Blocked {
            reason: ComputerBlockedReason::SessionAuthorityLost,
            message: super::NO_STOP_SHORTCUT.into(),
        };
    }
    if snapshot.screen_owner == ScreenOwner::AnotherLogin || snapshot.portal_closed {
        return LinuxAuthorityState::Blocked {
            reason: ComputerBlockedReason::SessionAuthorityLost,
            message: "Linux session or xdg-desktop-portal authority ended; hand off to local user"
                .into(),
        };
    }
    if snapshot.screen_owner == ScreenOwner::SignInScreen {
        return LinuxAuthorityState::Interrupted(SIGN_IN_SCREEN.into());
    }
    LinuxAuthorityState::Authorized
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_a_sign_in_screen_interrupts_a_session_without_a_handback() {
        use ScreenOwner::{AnotherLogin, SignInScreen};
        let class = |name: &str| SessionOnScreen::Class(name.into());
        for (session, expected) in [
            (class("greeter"), SignInScreen),
            (class("lock-screen"), SignInScreen),
            (class("user"), AnotherLogin),
            (class("user-early"), AnotherLogin),
            (class("user-incomplete"), AnotherLogin),
            (class("manager"), AnotherLogin),
            (class("background"), AnotherLogin),
            // A class of a later logind, and a name that only looks like the one of a greeter.
            (class("Greeter"), AnotherLogin),
            (class("greeter-user"), AnotherLogin),
            (class(""), AnotherLogin),
            (SessionOnScreen::Absent(Duration::ZERO), SignInScreen),
            (
                SessionOnScreen::Absent(LONGEST_EMPTY_SCREEN.mul_f32(0.9)),
                SignInScreen,
            ),
            (SessionOnScreen::Absent(LONGEST_EMPTY_SCREEN), AnotherLogin),
            (SessionOnScreen::Absent(Duration::MAX), AnotherLogin),
            (SessionOnScreen::Unknown, AnotherLogin),
        ] {
            assert_eq!(
                ScreenOwner::in_place_of_this_login(&session),
                expected,
                "{session:?}"
            );
        }
        let interrupted = LinuxAuthoritySnapshot {
            screen_owner: SignInScreen,
            ..Default::default()
        };
        let LinuxAuthorityState::Interrupted(message) = evaluate_linux_authority(&interrupted)
        else {
            panic!("the sign-in screen is no interruption")
        };
        assert!(message.contains("sign-in screen"), "{message}");
        // The stop shortcut must work also then.
        let without_keyboard = LinuxAuthoritySnapshot {
            stop_monitor_available: false,
            ..interrupted
        };
        assert!(matches!(
            evaluate_linux_authority(&without_keyboard),
            LinuxAuthorityState::Blocked { .. }
        ));
    }

    #[test]
    fn each_lost_source_of_authority_blocks_the_session_with_its_message() {
        let ok = LinuxAuthoritySnapshot::default();
        assert_eq!(
            evaluate_linux_authority(&ok),
            LinuxAuthorityState::Authorized
        );
        for (snapshot, expected) in [
            (
                LinuxAuthoritySnapshot {
                    screen_owner: ScreenOwner::AnotherLogin,
                    ..ok.clone()
                },
                "authority ended",
            ),
            (
                LinuxAuthoritySnapshot {
                    portal_closed: true,
                    ..ok.clone()
                },
                "authority ended",
            ),
            (
                LinuxAuthoritySnapshot {
                    stop_monitor_available: false,
                    ..ok.clone()
                },
                "stop shortcut",
            ),
            // An unknown state is no authority, and its message explains the rest.
            (
                LinuxAuthoritySnapshot {
                    screen_owner: ScreenOwner::AnotherLogin,
                    failure: Some("The bus is closed".into()),
                    ..ok
                },
                "The bus is closed",
            ),
        ] {
            let LinuxAuthorityState::Blocked { reason, message } =
                evaluate_linux_authority(&snapshot)
            else {
                panic!("{snapshot:?}")
            };
            assert_eq!(reason, ComputerBlockedReason::SessionAuthorityLost);
            assert!(message.contains(expected), "{message}");
        }
    }

    fn login(kind: &str, display: &str, virtual_terminal: u32) -> LoginSession {
        LoginSession {
            kind: kind.into(),
            class: "user".into(),
            display: display.into(),
            virtual_terminal,
            remote: false,
            closing: false,
        }
    }

    fn screen(display: &str, virtual_terminal: Option<u32>) -> ControlledScreen {
        ControlledScreen {
            display: display.into(),
            virtual_terminal,
        }
    }

    #[test]
    fn the_login_session_is_the_one_that_shows_the_display() {
        let ssh = LoginSession {
            remote: true,
            ..login("tty", ":10", 0)
        };
        let graphical = login("x11", ":1", 2);
        let other = login("x11", ":2", 3);
        let sessions = [ssh.clone(), other, graphical];
        assert_eq!(
            select_login_session(&sessions, &screen(":1", None)),
            Some(2)
        );
        assert_eq!(
            select_login_session(&sessions, &screen(":1.0", None)),
            Some(2)
        );
        assert_eq!(
            select_login_session(&sessions, &screen("unix:1", None)),
            Some(2)
        );
        assert_eq!(select_login_session(&sessions, &screen(":11", None)), None);
        // An SSH connection forwards the display of another machine.
        assert_eq!(select_login_session(&[ssh], &screen(":10", None)), None);
        assert_eq!(
            select_login_session(&sessions, &screen("host:1", None)),
            None
        );
    }

    #[test]
    fn a_closed_login_does_not_hide_the_present_one() {
        let closed = LoginSession {
            closing: true,
            ..login("x11", ":0", 2)
        };
        let present = login("x11", ":0", 2);
        let on_display = screen(":0", Some(2));
        assert_eq!(
            select_login_session(&[closed.clone(), present], &on_display),
            Some(1)
        );
        assert_eq!(select_login_session(&[closed], &on_display), None);
    }

    #[test]
    fn a_startx_session_is_known_by_its_console() {
        let sessions = [login("tty", "", 1), login("tty", "", 3)];
        assert_eq!(
            select_login_session(&sessions, &screen(":0", Some(3))),
            Some(1)
        );
        assert_eq!(
            select_login_session(&sessions, &screen(":0", Some(2))),
            None
        );
        assert_eq!(select_login_session(&sessions, &screen(":0", None)), None);
        let without_console = [login("tty", "", 0)];
        assert_eq!(
            select_login_session(&without_console, &screen(":0", Some(0))),
            None
        );
    }

    #[test]
    fn a_wayland_session_and_a_greeter_never_show_the_display() {
        let greeter = LoginSession {
            class: "greeter".into(),
            ..login("x11", ":0", 1)
        };
        let sessions = [login("wayland", ":0", 1), greeter, login("wayland", "", 1)];
        assert_eq!(
            select_login_session(&sessions, &screen(":0", Some(1))),
            None
        );
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_silent_bus_gets_one_connection_at_a_time() {
        use std::os::unix::net::UnixListener;

        let directory = tempfile::tempdir().unwrap();
        let socket = directory.path().join("system");
        let listener = UnixListener::bind(&socket).unwrap();
        listener.set_nonblocking(true).unwrap();
        let mut monitor = LoginMonitor::on_bus(&format!("unix:path={}", socket.display()));
        let started = std::time::Instant::now();
        for _ in 0..50 {
            let mut snapshot = LinuxAuthoritySnapshot::default();
            monitor.sample(&screen(":7", None), &mut snapshot);
            let failure = snapshot.failure.expect("an unknown state is no authority");
            assert!(failure.contains("did not answer"), "{failure}");
            assert!(started.elapsed() < std::time::Duration::from_secs(10));
        }
        let connections = std::iter::from_fn(|| listener.accept().ok()).count();
        assert_eq!(connections, 1);
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_screen_that_stays_without_a_session_belongs_to_another_person() {
        use crate::platform::linux::test_bus::{FakeLogin, TestBus};
        use std::sync::Arc;

        let Some(bus) = TestBus::start() else {
            return;
        };
        let login = Arc::new(FakeLogin::default());
        let _logind = login.serve_logind(&bus, ":7");
        let mut monitor = LoginMonitor::on_bus(&bus.address);
        let sample = |monitor: &mut LoginMonitor| {
            let mut snapshot = LinuxAuthoritySnapshot::default();
            monitor.sample(&screen(":7", None), &mut snapshot);
            snapshot.screen_owner
        };
        login.show_session("");
        assert_eq!(sample(&mut monitor), ScreenOwner::SignInScreen);
        let long_ago = std::time::Instant::now().checked_sub(LONGEST_EMPTY_SCREEN);
        monitor.empty_since = long_ago;
        assert_eq!(sample(&mut monitor), ScreenOwner::AnotherLogin);
        // The time starts again after each session.
        login.show_session("greeter");
        assert_eq!(sample(&mut monitor), ScreenOwner::SignInScreen);
        login.show_session("");
        assert_eq!(sample(&mut monitor), ScreenOwner::SignInScreen);
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn the_monitor_follows_logind_on_one_connection() {
        use crate::platform::linux::test_bus::{FakeLogin, TestBus};
        use std::sync::atomic::Ordering::SeqCst;
        use std::sync::Arc;

        let Some(bus) = TestBus::start() else {
            return;
        };
        let login = Arc::new(FakeLogin::default());
        let logind = login.serve_logind(&bus, ":7");
        let mut monitor = LoginMonitor::on_bus(&bus.address);
        let mut sample = |display: &str| {
            let mut snapshot = LinuxAuthoritySnapshot::default();
            monitor.sample(&screen(display, None), &mut snapshot);
            (evaluate_linux_authority(&snapshot), snapshot)
        };

        for _ in 0..100 {
            assert_eq!(sample(":7").0, LinuxAuthorityState::Authorized);
        }
        assert_eq!(login.lists.load(SeqCst), 1);
        assert_eq!(bus.connections(), 1 + 1, "logind and the monitor");

        // A lock takes nothing away.
        login.is_locked.store(true, SeqCst);
        assert_eq!(sample(":7").0, LinuxAuthorityState::Authorized);
        login.is_inactive.store(true, SeqCst);
        for (class, expected) in [
            ("user", ScreenOwner::AnotherLogin),
            ("greeter", ScreenOwner::SignInScreen),
            ("", ScreenOwner::SignInScreen),
            ("unknown to LeapMux", ScreenOwner::AnotherLogin),
        ] {
            login.show_session(class);
            assert_eq!(sample(":7").1.screen_owner, expected, "{class:?}");
        }
        login.is_inactive.store(false, SeqCst);
        assert_eq!(sample(":7").1.screen_owner, ScreenOwner::ThisLogin);

        // The monitor knows the path of the login that ended.
        login.is_replaced.store(true, SeqCst);
        assert_eq!(sample(":7").0, LinuxAuthorityState::Authorized);
        assert_eq!(login.lists.load(SeqCst), 2);
        assert_eq!(sample(":7").0, LinuxAuthorityState::Authorized);
        assert_eq!(login.lists.load(SeqCst), 2);

        let (state, snapshot) = sample(":8");
        assert!(matches!(state, LinuxAuthorityState::Blocked { .. }));
        assert!(snapshot.failure.unwrap().contains(":8"));

        drop(logind);
        assert!(sample(":7").1.failure.unwrap().contains("logind"));
    }
}
