//! A private D-Bus daemon for the tests, with the services of a login session.

use std::io::{BufRead, BufReader};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering::SeqCst};
use std::sync::{Arc, Mutex};

use zbus::blocking::{connection::Builder, Connection};
use zbus::zvariant::{ObjectPath, OwnedObjectPath};

pub(super) struct TestBus {
    pub(super) address: String,
    daemon: Child,
    _directory: tempfile::TempDir,
}

impl TestBus {
    /// Returns `None` on a host without `dbus-daemon`.
    pub(super) fn start() -> Option<Self> {
        let dbus_daemon = super::test_requirements::program("dbus-daemon")?;
        let directory = tempfile::tempdir().unwrap();
        let address = format!("unix:path={}/test-bus", directory.path().display());
        let mut daemon = Command::new(dbus_daemon)
            .args([
                "--session",
                "--nofork",
                "--print-address=1",
                "--address",
                &address,
            ])
            .stdout(Stdio::piped())
            .spawn()
            .unwrap();
        let report = daemon.stdout.take().unwrap();
        let bus = Self {
            address,
            daemon,
            _directory: directory,
        };
        let ready = BufReader::new(report).lines().next().unwrap().unwrap();
        assert!(ready.starts_with(&bus.address));
        Some(bus)
    }

    pub(super) fn builder(&self) -> Builder<'static> {
        Builder::address(self.address.as_str()).unwrap()
    }

    /// The number of open connections, without the one that this call uses.
    pub(super) fn connections(&self) -> usize {
        let connection = self.builder().build().unwrap();
        let names: Vec<String> = connection
            .call_method(
                Some("org.freedesktop.DBus"),
                "/org/freedesktop/DBus",
                Some("org.freedesktop.DBus"),
                "ListNames",
                &(),
            )
            .unwrap()
            .body()
            .deserialize()
            .unwrap();
        names.iter().filter(|name| name.starts_with(':')).count() - 1
    }
}

impl Drop for TestBus {
    fn drop(&mut self) {
        let _ = self.daemon.kill();
        let _ = self.daemon.wait();
    }
}

/// The state of a login session that a test controls.
#[derive(Default)]
pub(super) struct FakeLogin {
    pub(super) is_locked: AtomicBool,
    /// Another session has the screen.
    pub(super) is_inactive: AtomicBool,
    /// The class of that session. Empty while no session has the screen.
    class_on_screen: Mutex<&'static str>,
    /// The login ended, and the same user logged in again on the same display. A program of the
    /// old login still runs.
    pub(super) is_replaced: AtomicBool,
    /// The number of calls that asked for all sessions.
    pub(super) lists: AtomicU32,
}

struct Manager(Arc<FakeLogin>);

#[zbus::interface(name = "org.freedesktop.login1.Manager")]
impl Manager {
    fn list_sessions(&self) -> Vec<(String, u32, String, String, OwnedObjectPath)> {
        self.0.lists.fetch_add(1, SeqCst);
        // SAFETY: The call has no precondition.
        let user = unsafe { libc::getuid() };
        [
            ("other", user + 1),
            ("ssh", user),
            ("desktop", user),
            ("next", user),
        ]
        .into_iter()
        .filter(|(id, _)| *id != "next" || self.0.is_replaced.load(SeqCst))
        .map(|(id, user)| {
            let path = ObjectPath::try_from(format!("/session/{id}")).unwrap();
            (id.into(), user, String::new(), "seat0".into(), path.into())
        })
        .collect()
    }
}

struct Seat(Arc<FakeLogin>);

fn object(id: &str, path: &str) -> (String, OwnedObjectPath) {
    (id.into(), ObjectPath::try_from(path).unwrap().into())
}

#[zbus::interface(name = "org.freedesktop.login1.Seat")]
impl Seat {
    #[zbus(property)]
    fn active_session(&self) -> (String, OwnedObjectPath) {
        if !self.0.is_inactive.load(SeqCst) {
            object("desktop", "/session/desktop")
        } else if self.0.class_on_screen.lock().unwrap().is_empty() {
            object("", "/")
        } else {
            object("other", "/session/on_screen")
        }
    }
}

/// The session that has the screen in place of the login.
struct OnScreen(Arc<FakeLogin>);

#[zbus::interface(name = "org.freedesktop.login1.Session")]
impl OnScreen {
    #[zbus(property)]
    fn class(&self) -> &'static str {
        *self.0.class_on_screen.lock().unwrap()
    }
}

struct Login {
    state: Arc<FakeLogin>,
    /// The X11 display. An SSH session has none.
    display: String,
    /// The login after the first one on the display.
    is_next: bool,
}

impl Login {
    /// Reports whether this is the old login after a new one.
    fn is_replaced(&self) -> bool {
        !self.is_next && self.state.is_replaced.load(SeqCst)
    }
}

#[zbus::interface(name = "org.freedesktop.login1.Session")]
impl Login {
    #[zbus(property, name = "Type")]
    fn kind(&self) -> &str {
        if self.display.is_empty() {
            "tty"
        } else {
            "x11"
        }
    }

    #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
    #[zbus(property)]
    fn class(&self) -> &'static str {
        "user"
    }

    #[zbus(property)]
    fn display(&self) -> &str {
        &self.display
    }

    #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
    #[zbus(property)]
    fn seat(&self) -> (String, OwnedObjectPath) {
        object("seat0", "/seat/seat0")
    }

    #[expect(clippy::unused_self, reason = "zbus requires an instance receiver")]
    #[zbus(property, name = "VTNr")]
    fn virtual_terminal(&self) -> u32 {
        0
    }

    #[zbus(property)]
    fn remote(&self) -> bool {
        self.display.is_empty()
    }

    #[zbus(property)]
    fn active(&self) -> bool {
        !self.display.is_empty() && !self.is_replaced() && !self.state.is_inactive.load(SeqCst)
    }

    #[zbus(property)]
    fn state(&self) -> &str {
        if self.is_replaced() {
            "closing"
        } else if self.active() {
            "active"
        } else {
            "online"
        }
    }

    #[zbus(property)]
    fn locked_hint(&self) -> bool {
        self.state.is_locked.load(SeqCst)
    }
}

impl FakeLogin {
    /// Gives the screen to a session of this class, or to no session for an empty one.
    pub(super) fn show_session(&self, class: &'static str) {
        *self.class_on_screen.lock().unwrap() = class;
        self.is_inactive.store(true, SeqCst);
    }

    /// Serves logind with an SSH session and a session on `display`, until the connection
    /// closes.
    pub(super) fn serve_logind(self: &Arc<Self>, bus: &TestBus, display: &str) -> Connection {
        let login = |display: &str, is_next| Login {
            state: self.clone(),
            display: display.into(),
            is_next,
        };
        bus.builder()
            .name("org.freedesktop.login1")
            .unwrap()
            .serve_at("/org/freedesktop/login1", Manager(self.clone()))
            .unwrap()
            .serve_at("/seat/seat0", Seat(self.clone()))
            .unwrap()
            .serve_at("/session/on_screen", OnScreen(self.clone()))
            .unwrap()
            .serve_at("/session/ssh", login("", false))
            .unwrap()
            .serve_at("/session/desktop", login(display, false))
            .unwrap()
            .serve_at("/session/next", login(display, true))
            .unwrap()
            .build()
            .unwrap()
    }
}
