//! The stop shortcut of the local user, as one number that only grows.
//!
//! Nobody resets the number, so no press is lost. A flag would lose a press that comes while the next
//! session clears it.

use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{mpsc, Arc};

use tokio::sync::watch;

/// Counts the presses of the stop shortcut. The thread that watches the keyboard calls `press`.
#[derive(Clone)]
pub struct StopSignal {
    presses: Arc<watch::Sender<u64>>,
    /// The messages to the release thread, which ends with the last clone of this sender.
    messages: mpsc::Sender<Message>,
}

/// The right of one session to send input to the desktop of the user, until the next press.
#[derive(Clone, Debug)]
pub struct StopPermit {
    presses: Arc<watch::Sender<u64>>,
    at_start: u64,
}

/// Keeps the release of a session known to the release thread. The drop ends it.
pub struct ReleaseAtStop {
    id: u64,
    messages: mpsc::Sender<Message>,
}

enum Message {
    Watch(WatchedInput),
    Forget(u64),
    Pressed,
}

struct WatchedInput {
    id: u64,
    permit: StopPermit,
    release: Box<dyn FnMut() + Send>,
}

impl StopSignal {
    /// Also starts the release thread: see `release_at_stop`.
    #[must_use]
    pub fn new() -> Self {
        let (messages, received) = mpsc::channel();
        std::thread::Builder::new()
            .name("lmx-release".into())
            .spawn(move || release_at_each_press(received))
            .expect("the system starts a thread");
        Self {
            presses: Arc::new(watch::Sender::new(0)),
            messages,
        }
    }

    /// Ends each present permit. Any thread can call it, also an input hook, because it waits for no
    /// other thread and releases nothing itself.
    pub fn press(&self) {
        self.presses.send_modify(|presses| *presses += 1);
        // The permits of a signal without its release thread end also.
        let _ = self.messages.send(Message::Pressed);
    }

    /// A press from before has no effect on the new permit. Take it at the begin of the start of a
    /// session, so that a press during the start ends the session.
    #[must_use]
    pub fn permit(&self) -> StopPermit {
        StopPermit {
            at_start: *self.presses.borrow(),
            presses: self.presses.clone(),
        }
    }

    /// Reports each later press to the transport.
    #[must_use]
    pub fn subscribe(&self) -> watch::Receiver<u64> {
        self.presses.subscribe()
    }

    /// Calls `release` on the release thread after the press that ends `permit`, also while the
    /// backend thread waits for an application that hangs.
    ///
    /// An input hook cannot do this work itself. Windows and macOS turn a hook off that answers late.
    #[must_use]
    pub fn release_at_stop(
        &self,
        permit: StopPermit,
        release: impl FnMut() + Send + 'static,
    ) -> ReleaseAtStop {
        static NEXT_ID: AtomicU64 = AtomicU64::new(0);
        let id = NEXT_ID.fetch_add(1, Ordering::Relaxed);
        // The press of the shortcut comes after this message, or `permit` has ended already.
        let _ = self.messages.send(Message::Watch(WatchedInput {
            id,
            permit,
            release: Box::new(release),
        }));
        ReleaseAtStop {
            id,
            messages: self.messages.clone(),
        }
    }
}

impl StopPermit {
    /// Ask before each event of an input.
    #[must_use]
    pub fn is_stopped(&self) -> bool {
        *self.presses.borrow() != self.at_start
    }
}

impl Drop for ReleaseAtStop {
    fn drop(&mut self) {
        let _ = self.messages.send(Message::Forget(self.id));
    }
}

/// The release thread.
fn release_at_each_press(messages: mpsc::Receiver<Message>) {
    let mut watched = Vec::new();
    for message in messages {
        match message {
            Message::Watch(input) => watched.push(input),
            Message::Forget(id) => watched.retain(|input: &WatchedInput| input.id != id),
            Message::Pressed => {
                for input in watched.iter_mut().filter(|input| input.permit.is_stopped()) {
                    (input.release)();
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use super::*;

    const LIMIT: Duration = Duration::from_secs(5);

    #[test]
    fn a_press_ends_each_present_permit_and_no_later_one() {
        let signal = StopSignal::new();
        signal.press();
        let first = signal.permit();
        assert!(!first.is_stopped());
        signal.press();
        let second = signal.permit();
        assert!(first.is_stopped() && !second.is_stopped());
        signal.press();
        assert!(first.is_stopped() && second.is_stopped());
    }

    #[test]
    fn a_press_releases_the_input_of_each_stopped_session_on_another_thread() {
        let signal = StopSignal::new();
        let (sender, released) = mpsc::channel();
        let watch = |name: &'static str| {
            let sender = sender.clone();
            signal.release_at_stop(signal.permit(), move || {
                let is_own_thread = std::thread::current().name() == Some("lmx-release");
                sender.send((name, is_own_thread)).unwrap();
            })
        };
        let first = watch("first");
        let ended = watch("ended");
        drop(ended);
        signal.press();
        assert_eq!(released.recv_timeout(LIMIT), Ok(("first", true)));
        let _second = watch("second");
        drop(first);
        signal.press();
        // Nothing of the two sessions that ended comes before it.
        assert_eq!(released.recv_timeout(LIMIT), Ok(("second", true)));
        assert!(released.try_recv().is_err());
    }

    #[test]
    fn a_session_that_starts_after_the_press_keeps_its_input() {
        let signal = StopSignal::new();
        let (sender, released) = mpsc::channel();
        let old = signal.permit();
        let send = |name: &'static str| {
            let sender = sender.clone();
            move || sender.send(name).unwrap()
        };
        let other = signal.permit();
        signal.press();
        // The release of a session that starts during the press is known only after it.
        let _stopped = signal.release_at_stop(old, send("stopped"));
        let _present = signal.release_at_stop(signal.permit(), send("present"));
        let _other = signal.release_at_stop(other, send("other"));
        signal.messages.send(Message::Pressed).unwrap();
        assert_eq!(released.recv_timeout(LIMIT), Ok("stopped"));
        assert_eq!(released.recv_timeout(LIMIT), Ok("other"));
    }

    #[test]
    fn the_release_thread_ends_with_its_signal() {
        struct OnDrop(mpsc::Sender<()>);
        impl Drop for OnDrop {
            fn drop(&mut self) {
                let _ = self.0.send(());
            }
        }
        let signal = StopSignal::new();
        let permit = signal.permit();
        let (sender, ended) = mpsc::channel();
        let end = OnDrop(sender);
        let watched = signal.release_at_stop(permit.clone(), move || {
            let _ = &end;
        });
        drop(signal);
        assert!(ended.try_recv().is_err());
        drop(watched);
        assert_eq!(ended.recv_timeout(LIMIT), Ok(()));
        assert!(!permit.is_stopped());
    }
}
