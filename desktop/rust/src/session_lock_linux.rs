//! Linux: observe systemd-logind sleep (`PrepareForSleep`) and desktop
//! screensaver lock (`ActiveChanged`) over D-Bus via `gtk::gio`. Degrades
//! cleanly to a no-op when D-Bus is unavailable.

use std::sync::{Arc, OnceLock};

use gtk::gio;
use gtk::glib;

use crate::DesktopShell;

static CONNECTIONS: OnceLock<Vec<gio::DBusConnection>> = OnceLock::new();

pub(crate) fn install(shell: Arc<DesktopShell>) {
    let conns = subscribe_all(move |reason| {
        super::spawn_notify_os_session_locked(shell.clone(), reason);
    });
    let _ = CONNECTIONS.set(conns);
}

fn is_signal_active_true(parameters: &glib::Variant) -> bool {
    parameters
        .try_child_value(0)
        .and_then(|value| value.get::<bool>())
        == Some(true)
}

fn subscribe_all<F>(on_event: F) -> Vec<gio::DBusConnection>
where
    F: Fn(&'static str) + Send + Sync + 'static,
{
    let on_event = Arc::new(on_event);
    let mut conns = Vec::new();

    match gio::bus_get_sync(gio::BusType::System, gio::Cancellable::NONE) {
        Ok(system_bus) => {
            let cb = on_event.clone();
            system_bus.signal_subscribe(
                None,
                Some("org.freedesktop.login1.Manager"),
                Some("PrepareForSleep"),
                Some("/org/freedesktop/login1"),
                None,
                gio::DBusSignalFlags::NONE,
                move |_, _, _, _, _, params| {
                    if is_signal_active_true(params) {
                        cb("sleep");
                    }
                },
            );
            conns.push(system_bus);
        }
        Err(err) => {
            crate::shell_log!("system D-Bus unavailable for sleep observation: {err}");
        }
    }

    match gio::bus_get_sync(gio::BusType::Session, gio::Cancellable::NONE) {
        Ok(session_bus) => {
            for interface in ["org.freedesktop.ScreenSaver", "org.gnome.ScreenSaver"] {
                let cb = on_event.clone();
                session_bus.signal_subscribe(
                    None,
                    Some(interface),
                    Some("ActiveChanged"),
                    None,
                    None,
                    gio::DBusSignalFlags::NONE,
                    move |_, _, _, _, _, params| {
                        if is_signal_active_true(params) {
                            cb("screen_lock");
                        }
                    },
                );
            }
            conns.push(session_bus);
        }
        Err(err) => {
            crate::shell_log!("session D-Bus unavailable for screen-lock observation: {err}");
        }
    }

    conns
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn subscribe_all_degrades_cleanly_without_dbus() {
        // Must never panic even in headless containers or CI environments
        // without a system or session D-Bus daemon.
        let _conns = subscribe_all(|_| {});
    }

    #[test]
    fn signal_active_true_parses_single_bool_tuples() {
        let t = glib::Variant::tuple_from_iter([glib::Variant::from(true)]);
        let f = glib::Variant::tuple_from_iter([glib::Variant::from(false)]);
        let empty = glib::Variant::tuple_from_iter(std::iter::empty::<glib::Variant>());
        assert!(is_signal_active_true(&t));
        assert!(!is_signal_active_true(&f));
        assert!(!is_signal_active_true(&empty));
    }
}
