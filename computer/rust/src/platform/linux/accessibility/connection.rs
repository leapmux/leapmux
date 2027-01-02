//! The connection to the accessibility bus.

use std::io::ErrorKind;
use std::ops::Deref;
use std::sync::atomic::{AtomicBool, Ordering::Relaxed};

use zbus::blocking::Connection;

/// A connection that remembers whether an application left a question without an answer.
///
/// The caller gets nothing then, as for an element that is gone. Without this record, a reply would
/// look complete although elements are missing.
pub(super) struct BusConnection {
    connection: Connection,
    has_silence: AtomicBool,
}

impl Deref for BusConnection {
    type Target = Connection;

    fn deref(&self) -> &Connection {
        &self.connection
    }
}

impl BusConnection {
    pub(super) const fn new(connection: Connection) -> Self {
        Self {
            connection,
            has_silence: AtomicBool::new(false),
        }
    }

    /// Returns the answer of an application, or `None` after an error.
    pub(super) fn answer<T>(&self, answer: zbus::Result<T>) -> Option<T> {
        if let Err(zbus::Error::InputOutput(error)) = &answer {
            self.has_silence
                .fetch_or(error.kind() == ErrorKind::TimedOut, Relaxed);
        }
        answer.ok()
    }

    /// Forgets the questions without an answer, before a part that asks everything again.
    pub(super) fn forget_silence(&self) {
        self.has_silence.store(false, Relaxed);
    }

    /// Reports whether an application did not answer a question in time.
    pub(super) fn has_silence(&self) -> bool {
        self.has_silence.load(Relaxed)
    }
}
