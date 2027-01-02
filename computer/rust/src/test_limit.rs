//! A time limit for a test that can wait without an end.

use std::panic::resume_unwind;
use std::sync::mpsc::{channel, RecvTimeoutError};
use std::time::Duration;

/// Runs `test` in a new thread, and fails when it does not end in time.
///
/// A test cannot stop its own thread, and a test without an end holds the complete suite. After a
/// failure, the thread continues until the process ends.
pub fn run_with_limit<T: Send + 'static>(test: impl FnOnce() -> T + Send + 'static) -> T {
    const LIMIT: Duration = Duration::from_secs(20);
    let (sender, result) = channel();
    let thread = std::thread::spawn(move || {
        let _ = sender.send(test());
    });
    match result.recv_timeout(LIMIT) {
        Ok(result) => result,
        Err(RecvTimeoutError::Timeout) => panic!("the test did not end within {LIMIT:?}"),
        // A failed test drops the sender.
        Err(RecvTimeoutError::Disconnected) => match thread.join() {
            Ok(()) => unreachable!("the thread sends its result"),
            Err(failure) => resume_unwind(failure),
        },
    }
}
