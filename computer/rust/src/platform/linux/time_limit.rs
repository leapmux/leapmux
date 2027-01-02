//! A time limit for a call that has none of its own.

use std::io;
use std::sync::mpsc;
use std::time::Duration;

/// Runs `call` in a thread, and waits for its result for at most `limit`.
///
/// Nothing can end the thread after the limit. It stays until the call returns, and then it drops
/// the result. A caller that repeats a call must not do so at once.
///
/// # Errors
/// Returns `TimedOut` after the limit.
pub(super) fn call_within<T: Send + 'static>(
    limit: Duration,
    call: impl FnOnce() -> T + Send + 'static,
) -> io::Result<T> {
    let (sender, receiver) = mpsc::channel();
    std::thread::spawn(move || {
        // The receiver is absent after the limit.
        let _ = sender.send(call());
    });
    receiver
        .recv_timeout(limit)
        .map_err(|_| io::ErrorKind::TimedOut.into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_call_that_does_not_return_does_not_hold_the_caller() {
        let (release, wait) = mpsc::channel::<()>();
        let error = call_within(Duration::from_millis(20), move || wait.recv()).unwrap_err();
        assert_eq!(error.kind(), io::ErrorKind::TimedOut);
        drop(release);
        assert_eq!(call_within(Duration::from_secs(5), || 7).unwrap(), 7);
    }
}
