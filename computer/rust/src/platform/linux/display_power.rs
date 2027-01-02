//! Keeps the display of the physical desktop on while somebody watches it from remote.
//!
//! GNOME and KDE turn the display off and lock the desktop after some minutes without an input at the
//! computer. A person who only watches sends none.
//!
//! The Worker keeps the computer itself awake (`wakelock_linux.go`). Its lock at logind has no effect on
//! the idle timer of GNOME.

use std::io::{self, Write};
use std::sync::mpsc;
use std::thread;

use zbus::blocking::connection::Builder;
use zbus::blocking::Connection;

use super::dbus::connect;

/// The service of GNOME and of KDE. Its interface has the same name.
///
/// GNOME sends the request to `org.gnome.SessionManager`, so one call is right for both desktops. Each
/// one takes the request back when the connection closes, so a crash leaves nothing behind.
const SERVICE: &str = "org.freedesktop.ScreenSaver";
const PATH: &str = "/org/freedesktop/ScreenSaver";

/// What LeapMux asked the desktop for.
#[derive(Default)]
pub(super) struct DisplayPower {
    /// The address in a test. `None` is the bus of the user.
    address: Option<String>,
    /// The end of the view ends the thread that holds the request.
    view: Option<mpsc::Sender<()>>,
}

impl DisplayPower {
    /// Keeps the display on while somebody watches it. A desktop that does not answer holds only a
    /// thread, and not the caller, which serves each session.
    pub(super) fn set_watched(&mut self, is_watched: bool) {
        if is_watched == self.view.is_some() {
            return;
        }
        self.view = is_watched.then(|| {
            let (view, end) = mpsc::channel();
            let address = self.address.clone();
            let holder = thread::Builder::new().name("display-power".into());
            let started = holder.spawn(move || {
                if let Err(error) = keep_on(address, &end) {
                    report_refusal(&error);
                }
            });
            if let Err(error) = started {
                report_refusal(&error);
            }
            view
        });
    }
}

fn report_refusal(error: &dyn std::fmt::Display) {
    let _ = writeln!(
        io::stderr(),
        "leapmux-computer-use: this desktop does not let LeapMux keep the display on, so it can lock \
         while somebody watches: {error}"
    );
}

/// Keeps the display on until `end` closes.
fn keep_on(address: Option<String>, end: &mpsc::Receiver<()>) -> zbus::Result<()> {
    let connection = connect(move || match address {
        Some(address) => Builder::address(address.as_str()),
        None => Builder::session(),
    })?;
    let cookie: u32 = call(
        &connection,
        "Inhibit",
        &("LeapMux Computer Use", "Somebody watches this desktop"),
    )?
    .body()
    .deserialize()?;
    let _ = end.recv();
    call(&connection, "UnInhibit", &cookie).map(drop)
}

fn call<B>(connection: &Connection, method: &str, body: &B) -> zbus::Result<zbus::Message>
where
    B: serde::ser::Serialize + zbus::zvariant::DynamicType,
{
    connection.call_method(Some(SERVICE), PATH, Some(SERVICE), method, body)
}

#[cfg(test)]
mod tests {
    use std::sync::{Arc, Mutex};
    use std::time::{Duration, Instant};

    use super::super::test_bus::TestBus;
    use super::super::tests::xvfb_backend_for_test;
    use super::*;
    use crate::backend::PlatformBackend;
    use crate::proto::leapmux::v1::{ComputerSessionMode, MediaStreamConfig};

    /// The calls that the desktop received.
    #[derive(Clone, Default)]
    struct Desktop(Arc<Mutex<Vec<String>>>);

    #[zbus::interface(name = "org.freedesktop.ScreenSaver")]
    impl Desktop {
        fn inhibit(&self, application: &str, reason: &str) -> u32 {
            let mut calls = self.0.lock().unwrap();
            assert!(!application.is_empty() && !reason.is_empty());
            calls.push("inhibit".into());
            40 + u32::try_from(calls.len()).unwrap()
        }

        fn un_inhibit(&self, cookie: u32) {
            self.0.lock().unwrap().push(format!("release {cookie}"));
        }
    }

    impl Desktop {
        fn serve(&self, bus: &TestBus) -> Connection {
            let service = bus.builder().name(SERVICE).unwrap();
            service
                .serve_at(PATH, self.clone())
                .unwrap()
                .build()
                .unwrap()
        }

        fn await_calls(&self, expected: &[&str]) {
            let limit = Instant::now() + Duration::from_secs(5);
            while *self.0.lock().unwrap() != expected {
                assert!(Instant::now() < limit, "{:?}", self.0.lock().unwrap());
                thread::sleep(Duration::from_millis(5));
            }
        }
    }

    #[test]
    fn the_desktop_stays_unlocked_from_the_begin_to_the_end_of_a_view() {
        let Some(bus) = TestBus::start() else {
            return;
        };
        let desktop = Desktop::default();
        let _service = desktop.serve(&bus);
        let mut power = DisplayPower {
            address: Some(bus.address.clone()),
            view: None,
        };
        let without_view = bus.connections();
        power.set_watched(false);
        power.set_watched(true);
        // Each poll states it again.
        power.set_watched(true);
        desktop.await_calls(&["inhibit"]);
        power.set_watched(false);
        desktop.await_calls(&["inhibit", "release 41"]);
        power.set_watched(true);
        desktop.await_calls(&["inhibit", "release 41", "inhibit"]);
        // The end of the companion.
        drop(power);
        desktop.await_calls(&["inhibit", "release 41", "inhibit", "release 43"]);
        let limit = Instant::now() + Duration::from_secs(5);
        while bus.connections() > without_view {
            assert!(Instant::now() < limit, "a connection stays open");
        }
    }

    #[test]
    fn only_a_view_of_the_physical_desktop_keeps_the_display_on() {
        let viewer = MediaStreamConfig {
            max_width: 128,
            max_height: 96,
            ..Default::default()
        };
        let (Some(bus), Some(mut fixture)) =
            (TestBus::start(), xvfb_backend_for_test(Some(viewer)))
        else {
            return;
        };
        let desktop = Desktop::default();
        let _service = desktop.serve(&bus);
        let backend = &mut fixture.0;
        backend.display_power.address = Some(bus.address.clone());
        backend.poll(true);
        assert!(backend.display_power.view.is_none(), "a virtual desktop");
        let session = backend.sessions.get_mut("isolated").unwrap();
        session.mode = ComputerSessionMode::Physical;
        backend.poll(true);
        desktop.await_calls(&["inhibit"]);
        backend.shutdown();
        desktop.await_calls(&["inhibit", "release 41"]);
    }

    #[test]
    fn a_desktop_without_the_service_does_not_hold_the_companion() {
        let Some(bus) = TestBus::start() else {
            return;
        };
        let error = keep_on(Some(bus.address.clone()), &mpsc::channel().1).unwrap_err();
        assert!(matches!(error, zbus::Error::MethodError(..)), "{error:?}");
    }
}
