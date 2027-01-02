//! Linux `AT-SPI2` accessibility via `zbus`.
//!
//! GTK 4 reports `(0, 0)` screen offsets on both X11 and Wayland; always resolve
//! element screen coordinates as `window_origin + atspi_local_offset`.
//! In `VIRTUAL` mode, routes all D-Bus/AT-SPI2 traffic to the isolated tab's private
//! `DBUS_SESSION_BUS_ADDRESS`. Never reads the value of an `ATSPI_ROLE_PASSWORD_TEXT` element.

use std::collections::HashSet;
use std::sync::{Arc, Mutex};
#[cfg(target_os = "linux")]
use std::time::{Duration, Instant};

#[cfg(not(target_os = "linux"))]
use super::desktop_window::DesktopWindow;
#[cfg(target_os = "linux")]
use super::tool::find_tool;
#[cfg(not(target_os = "linux"))]
use crate::inspect::ElementSearch;
#[cfg(not(target_os = "linux"))]
use crate::platform::menu::MenuMiss;
#[cfg(not(target_os = "linux"))]
use crate::proto::leapmux::v1::ComputerRect;
#[cfg(not(target_os = "linux"))]
use crate::session::InputPermit;
use crate::shots::Element;

/// Time limit of one question to an application. It is shorter than the limit of a search, so
/// that an application that does not answer does not hide the elements of the others.
#[cfg(target_os = "linux")]
const CALL_LIMIT: Duration = Duration::from_millis(500);

#[cfg(target_os = "linux")]
mod actions;
#[cfg(target_os = "linux")]
mod connection;
#[cfg(target_os = "linux")]
mod placement;
#[cfg(target_os = "linux")]
mod state;
#[cfg(target_os = "linux")]
mod tree;

#[cfg(target_os = "linux")]
pub(super) use actions::AccessibleNode;
#[cfg(target_os = "linux")]
pub(super) use state::{is_of_application, AtspiElement};

/// The roles that LeapMux distinguishes, by their numbers in `AtspiRole`. The name of a role
/// depends on the toolkit, and the number does not.
#[cfg(target_os = "linux")]
mod role {
    pub(super) const CHECK_MENU_ITEM: u32 = 8;
    pub(super) const FILLER: u32 = 20;
    pub(super) const FRAME: u32 = 23;
    pub(super) const INTERNAL_FRAME: u32 = 28;
    pub(super) const LABEL: u32 = 29;
    pub(super) const MENU: u32 = 33;
    pub(super) const MENU_BAR: u32 = 34;
    pub(super) const MENU_ITEM: u32 = 35;
    pub(super) const PANEL: u32 = 39;
    pub(super) const PASSWORD_TEXT: u32 = 40;
    pub(super) const POPUP_MENU: u32 = 41;
    pub(super) const RADIO_MENU_ITEM: u32 = 45;
    pub(super) const TEXT: u32 = 61;
    pub(super) const WINDOW: u32 = 69;
    pub(super) const PARAGRAPH: u32 = 73;
    pub(super) const ENTRY: u32 = 79;
    pub(super) const APPLICATION: u32 = 75;
    pub(super) const SECTION: u32 = 85;
    pub(super) const DOCUMENT_WEB: u32 = 95;
    pub(super) const STATIC: u32 = 116;
}

/// The result of a search.
#[derive(Debug, Default, PartialEq)]
pub(super) struct Found {
    /// The elements in the order of the document.
    pub(super) elements: Vec<(Element, AccessibleNode)>,
    /// The window holds more matching elements than the limit, or the search did not see each
    /// element.
    pub(super) is_truncated: bool,
    /// Why the elements of the window are missing, and what helps.
    pub(super) notice: Option<String>,
}

/// The Chromium windows of a session that got the call which opens their elements.
///
/// The name of an application on the bus never repeats, so a new application is never in the set.
pub(super) type OpenedWindows = Arc<Mutex<HashSet<AccessibleNode>>>;

/// A connection to the accessibility bus of a desktop.
#[cfg(target_os = "linux")]
pub(super) struct AccessibilityBus {
    connection: connection::BusConnection,
    opened: OpenedWindows,
}

#[cfg(target_os = "linux")]
impl AccessibilityBus {
    /// Connects to the bus of a private desktop, whose session bus has the address
    /// `private_bus`, or to the bus of the user. `opened` belongs to the session.
    ///
    /// # Errors
    /// Returns the reason for the user, with the program that is missing.
    pub(super) fn connect(
        private_bus: Option<&str>,
        opened: OpenedWindows,
    ) -> Result<Self, String> {
        use super::dbus::{connect, connect_with_call_limit};
        use zbus::blocking::{connection::Builder, Proxy};

        let address = private_bus.map(str::to_owned);
        let session = connect(move || match address {
            Some(address) => Builder::address(address.as_str()),
            None => Builder::session(),
        })
        .map_err(|error| {
            find_tool("dbus-daemon").err().map_or_else(
                || format!("the D-Bus daemon of the desktop does not answer: {error}"),
                |missing| missing.to_string(),
            )
        })?;
        let address = Proxy::new(&session, "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Bus")
            .and_then(|bus| bus.call::<_, _, String>("GetAddress", &()))
            .and_then(|address| zbus::Address::try_from(address.as_str()))
            .map_err(|error| {
                format!(
                    "the desktop has no accessibility bus. Install at-spi2-core, which contains \
                     at-spi-bus-launcher ({error})"
                )
            })?;
        if private_bus.is_some_and(|private_bus| !is_private(&address, private_bus)) {
            return Err("the accessibility bus is outside the private desktop".into());
        }
        connect_with_call_limit(CALL_LIMIT, move || Builder::address(address))
            .map(|connection| Self {
                connection: connection::BusConnection::new(connection),
                opened,
            })
            .map_err(|error| format!("the accessibility bus does not answer: {error}"))
    }
}

/// Starts the accessibility service of a private desktop, without a wait for it.
///
/// A Qt application waits for the service and never starts it, so its elements would be absent
/// from the first snapshot. A failure needs no report here, because a snapshot reports it.
#[cfg(target_os = "linux")]
pub(super) fn start_private_service(private_bus: String) {
    std::thread::spawn(move || {
        // The D-Bus daemon started a moment ago, and its socket can still be absent.
        let started = Instant::now();
        while AccessibilityBus::connect(Some(&private_bus), OpenedWindows::default()).is_err()
            && started.elapsed() < Duration::from_secs(2)
        {
            std::thread::sleep(Duration::from_millis(100));
        }
    });
}

/// Reports whether a bus has its socket in the directory of the private session bus. A host
/// socket, an abstract one, and a link to the outside do not.
#[cfg(target_os = "linux")]
fn is_private(address: &zbus::Address, private_bus: &str) -> bool {
    use std::path::Path;
    use zbus::address::{transport::UnixSocket, Transport};

    let private_directory = private_bus
        .strip_prefix("unix:path=")
        .and_then(|socket| Path::new(socket).parent()?.canonicalize().ok());
    let socket = match address.transport() {
        Transport::Unix(transport) => match transport.path() {
            UnixSocket::File(socket) => socket.canonicalize().ok(),
            _ => None,
        },
        _ => None,
    };
    private_directory
        .zip(socket)
        .is_some_and(|(directory, socket)| socket.starts_with(directory))
}

/// Only Linux has this bus. The other systems compile its callers for the tests.
#[cfg(not(target_os = "linux"))]
pub(super) struct AccessibilityBus;

#[cfg(not(target_os = "linux"))]
#[derive(Debug, PartialEq, Eq, Hash)]
pub(super) struct AccessibleNode;

#[cfg(not(target_os = "linux"))]
impl AccessibilityBus {
    pub(super) fn is_inside(&self, node: &AccessibleNode, root: &AccessibleNode) -> bool {
        let _ = self;
        node == root
    }

    pub(super) fn connect(
        _private_bus: Option<&str>,
        _opened: OpenedWindows,
    ) -> Result<Self, String> {
        Err("only Linux has this accessibility bus".into())
    }

    #[expect(
        clippy::unnecessary_wraps,
        clippy::unused_self,
        reason = "the same signature as on Linux"
    )]
    pub(super) fn search(
        &self,
        _windows: &[DesktopWindow],
        _display: &ComputerRect,
        _search: &ElementSearch,
        _poll: &mut dyn FnMut(),
    ) -> Result<Found, String> {
        Ok(Found::default())
    }

    #[expect(clippy::unused_self, reason = "the same signature as on Linux")]
    pub(super) fn select_menu_item(
        &self,
        _: &InputPermit,
        _: (&[DesktopWindow], &DesktopWindow),
        _path: &[String],
        _poll: &mut dyn FnMut(),
    ) -> Result<(), MenuMiss> {
        Err(MenuMiss::NoMenuBar)
    }

    #[expect(clippy::unused_self, reason = "the same signature as on Linux")]
    pub(super) fn element_at(
        &self,
        _windows: &[DesktopWindow],
        _display: &ComputerRect,
        _point: (f64, f64),
    ) -> Option<(Element, AccessibleNode)> {
        None
    }
}

#[cfg(all(test, target_os = "linux"))]
mod tests {
    use super::*;

    #[test]
    fn a_missing_accessibility_bus_is_an_error_with_its_program() {
        let absent =
            AccessibilityBus::connect(Some("unix:path=/nonexistent/bus"), OpenedWindows::default());
        let error = absent.err().unwrap();
        assert!(
            error.contains("D-Bus daemon") || error.contains("dbus-daemon"),
            "{error}"
        );
        let Some(bus) = crate::platform::linux::test_bus::TestBus::start() else {
            return;
        };
        // The service is absent, or it starts outside the directory of this bus.
        let error = AccessibilityBus::connect(Some(&bus.address), OpenedWindows::default())
            .err()
            .unwrap();
        assert!(
            error.contains("at-spi2-core") || error.contains("outside"),
            "{error}"
        );
    }
}
