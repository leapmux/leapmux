//! Linux: observe systemd-logind sleep (`PrepareForSleep`) and desktop
//! screensaver lock (`ActiveChanged`) over D-Bus via `gtk::gio`. Uses
//! non-blocking `gio::bus_get` on the GLib main loop so Tauri `.setup()` never
//! blocks on D-Bus startup, and degrades cleanly to a no-op when D-Bus is
//! unavailable.

use std::sync::{Arc, Mutex, OnceLock};

use gtk::gio;
use gtk::gio::prelude::CancellableExt;
use gtk::glib;

use crate::DesktopShell;

static OBSERVER: OnceLock<SubscriptionGuard> = OnceLock::new();

#[derive(Default)]
struct ObserverState {
    closed: bool,
    subscriptions: Vec<(gio::DBusConnection, Vec<gio::SignalSubscriptionId>)>,
}

struct ObserverInner {
    cancellable: gio::Cancellable,
    state: Mutex<ObserverState>,
}

impl ObserverInner {
    fn new() -> Arc<Self> {
        Arc::new(Self {
            cancellable: gio::Cancellable::new(),
            state: Mutex::new(ObserverState::default()),
        })
    }

    fn is_closed(&self) -> bool {
        self.state
            .lock()
            .unwrap_or_else(|err| err.into_inner())
            .closed
    }

    fn record_or_unsubscribe(
        &self,
        conn: gio::DBusConnection,
        ids: Vec<gio::SignalSubscriptionId>,
    ) {
        let mut state = self.state.lock().unwrap_or_else(|err| err.into_inner());
        if state.closed {
            drop(state);
            for id in ids {
                conn.signal_unsubscribe(id);
            }
            return;
        }
        state.subscriptions.push((conn, ids));
    }

    fn close(&self) {
        let drained = {
            let mut state = self.state.lock().unwrap_or_else(|err| err.into_inner());
            state.closed = true;
            std::mem::take(&mut state.subscriptions)
        };
        self.cancellable.cancel();
        for (conn, ids) in drained {
            for id in ids {
                conn.signal_unsubscribe(id);
            }
        }
    }

    /// Starts asynchronous `gio::bus_get` registrations on the calling thread's
    /// default `glib::MainContext`.
    fn start<F>(self: &Arc<Self>, on_event: F)
    where
        F: Fn(&'static str) + Send + Sync + 'static,
    {
        if self.is_closed() {
            return;
        }
        let on_event = Arc::new(on_event);

        {
            let inner = Arc::clone(self);
            let cb = Arc::clone(&on_event);
            gio::bus_get(
                gio::BusType::System,
                Some(&self.cancellable),
                move |res| match res {
                    Ok(system_bus) => {
                        if inner.is_closed() {
                            return;
                        }
                        let sub = system_bus.signal_subscribe(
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
                        inner.record_or_unsubscribe(system_bus, vec![sub]);
                    }
                    Err(err) if !inner.cancellable.is_cancelled() => {
                        crate::shell_log!("system D-Bus unavailable for sleep observation: {err}");
                    }
                    Err(_) => {}
                },
            );
        }

        {
            let inner = Arc::clone(self);
            let cb = Arc::clone(&on_event);
            gio::bus_get(
                gio::BusType::Session,
                Some(&self.cancellable),
                move |res| match res {
                    Ok(session_bus) => {
                        if inner.is_closed() {
                            return;
                        }
                        let mut subs = Vec::with_capacity(2);
                        for interface in ["org.freedesktop.ScreenSaver", "org.gnome.ScreenSaver"] {
                            let cb = Arc::clone(&cb);
                            subs.push(session_bus.signal_subscribe(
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
                            ));
                        }
                        inner.record_or_unsubscribe(session_bus, subs);
                    }
                    Err(err) if !inner.cancellable.is_cancelled() => {
                        crate::shell_log!(
                            "session D-Bus unavailable for screen-lock observation: {err}"
                        );
                    }
                    Err(_) => {}
                },
            );
        }
    }
}

/// Owns the async D-Bus registrations and cancels/unsubscribes them on drop.
struct SubscriptionGuard {
    inner: Arc<ObserverInner>,
}

impl SubscriptionGuard {
    fn new() -> Self {
        Self {
            inner: ObserverInner::new(),
        }
    }
}

impl Drop for SubscriptionGuard {
    fn drop(&mut self) {
        self.inner.close();
    }
}

pub(crate) fn install(shell: Arc<DesktopShell>) {
    let guard = SubscriptionGuard::new();
    let inner = Arc::clone(&guard.inner);
    if OBSERVER.set(guard).is_err() {
        return;
    }
    glib::MainContext::default().invoke(move || {
        inner.start(move |reason| {
            super::spawn_notify_os_session_locked(shell.clone(), reason);
        });
    });
}

fn is_signal_active_true(parameters: &glib::Variant) -> bool {
    parameters
        .try_child_value(0)
        .and_then(|value| value.get::<bool>())
        == Some(true)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn subscribe_all_degrades_cleanly_without_dbus() {
        // Must never block or panic even in headless containers or CI
        // environments without a system or session D-Bus daemon.
        let ctx = glib::MainContext::new();
        ctx.with_thread_default(|| {
            let guard = SubscriptionGuard::new();
            guard.inner.start(|_| {});
            while ctx.iteration(false) {}
            drop(guard);
        })
        .expect("acquire private GLib main context");
    }

    #[test]
    fn teardown_before_async_bus_get_completes_leaves_no_subscriptions() {
        let ctx = glib::MainContext::new();
        ctx.with_thread_default(|| {
            let guard = SubscriptionGuard::new();
            let inner = Arc::clone(&guard.inner);
            inner.start(|_| {});
            // Drop before iterating the main context so teardown fires while
            // async bus_get callbacks are still pending.
            drop(guard);
            assert!(inner.cancellable.is_cancelled());
            while ctx.iteration(false) {}
            let state = inner.state.lock().unwrap_or_else(|err| err.into_inner());
            assert!(state.closed);
            assert!(state.subscriptions.is_empty());
        })
        .expect("acquire private GLib main context");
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
