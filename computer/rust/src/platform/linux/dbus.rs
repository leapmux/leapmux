//! D-Bus connections that never hold the companion.

use std::time::Duration;

use zbus::blocking::connection::Builder;
use zbus::blocking::Connection;

use super::time_limit::call_within;

/// Time limit of a connection and of each call on it.
const LIMIT: Duration = Duration::from_secs(2);

/// Connects to a bus. The limit also covers the start of the connection, which has none in
/// `zbus`, and it applies to each call of the connection.
///
/// # Errors
/// Returns the error of `zbus`, or `TimedOut`.
pub(super) fn connect(
    builder: impl FnOnce() -> zbus::Result<Builder<'static>> + Send + 'static,
) -> zbus::Result<Connection> {
    connect_with_call_limit(LIMIT, builder)
}

/// As `connect`, with another limit for each call of the connection.
///
/// # Errors
/// Returns the errors of `connect`.
pub(super) fn connect_with_call_limit(
    call_limit: Duration,
    builder: impl FnOnce() -> zbus::Result<Builder<'static>> + Send + 'static,
) -> zbus::Result<Connection> {
    call_within(LIMIT, move || {
        builder().and_then(|builder| builder.method_timeout(call_limit).build())
    })
    .map_err(|_| silent_daemon())?
}

/// The error of a daemon that does not answer within the limit.
pub(super) fn silent_daemon() -> zbus::Error {
    std::io::Error::new(
        std::io::ErrorKind::TimedOut,
        "the D-Bus daemon did not answer",
    )
    .into()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_bus_that_never_answers_does_not_hold_the_caller() {
        let directory = tempfile::tempdir().unwrap();
        let socket = directory.path().join("bus");
        let _listener = std::os::unix::net::UnixListener::bind(&socket).unwrap();
        let address = format!("unix:path={}", socket.display());
        let started = std::time::Instant::now();
        assert!(connect(move || Builder::address(address.as_str())).is_err());
        assert!(started.elapsed() < LIMIT * 3);
    }
}
