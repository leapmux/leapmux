//! Requests to the control socket of a private Sway desktop.
//!
//! `swaymsg` sends the same messages, but the stream reads the window list for each picture,
//! and a new process for each request would cost more than the capture.

use std::io::{self, Read, Write};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
use std::os::unix::ffi::OsStrExt;
use std::os::unix::net::UnixStream;
use std::path::Path;
use std::time::Duration;

const MAGIC: &[u8; 6] = b"i3-ipc";
const HEADER_BYTES: usize = 14;

/// Largest reply. The tree of a desktop with thousands of windows is smaller.
const MAX_REPLY_BYTES: u32 = 64 * 1024 * 1024;

/// Time limit of each read and write. The companion waits for the reply.
const LIMIT: Duration = Duration::from_secs(2);

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
#[repr(u32)]
pub(super) enum Request {
    RunCommand = 0,
    GetTree = 4,
}

/// Connects to a socket of Sway. A full queue of waiting connections is an error.
///
/// `UnixStream::connect` is not usable here. It waits without a limit for room in the queue, and a
/// Sway that hangs accepts no connection.
pub(super) fn connect(socket: &Path) -> io::Result<UnixStream> {
    // SAFETY: Each field of the structure is an integer, so zeros are a valid value.
    let mut address: libc::sockaddr_un = unsafe { std::mem::zeroed() };
    address.sun_family = libc::AF_UNIX as libc::sa_family_t;
    let path = socket.as_os_str().as_bytes();
    // The path needs a zero byte after it.
    if path.contains(&0) || path.len() >= address.sun_path.len() {
        return Err(io::ErrorKind::InvalidInput.into());
    }
    for (target, byte) in address.sun_path.iter_mut().zip(path) {
        *target = *byte as libc::c_char;
    }
    let kind = libc::SOCK_STREAM | libc::SOCK_CLOEXEC | libc::SOCK_NONBLOCK;
    // SAFETY: The call takes only numbers and returns a new descriptor.
    let stream = unsafe { libc::socket(libc::AF_UNIX, kind, 0) };
    if stream < 0 {
        return Err(io::Error::last_os_error());
    }
    // SAFETY: `socket` returned a descriptor that nothing else owns.
    let stream = unsafe { OwnedFd::from_raw_fd(stream) };
    // SAFETY: The descriptor is open, and the address is complete with this size.
    let connected = unsafe {
        libc::connect(
            stream.as_raw_fd(),
            (&raw const address).cast(),
            size_of_val(&address) as libc::socklen_t,
        )
    };
    if connected != 0 {
        return Err(io::Error::last_os_error());
    }
    let stream = UnixStream::from(stream);
    stream.set_nonblocking(false)?;
    Ok(stream)
}

/// Sends one request and returns the JSON text of the reply.
pub(super) fn request(socket: &Path, request: Request, payload: &str) -> io::Result<Vec<u8>> {
    let mut stream = connect(socket)?;
    stream.set_read_timeout(Some(LIMIT))?;
    stream.set_write_timeout(Some(LIMIT))?;
    let length = u32::try_from(payload.len()).map_err(io::Error::other)?;
    let mut message = Vec::with_capacity(HEADER_BYTES + payload.len());
    message.extend_from_slice(MAGIC);
    message.extend_from_slice(&length.to_ne_bytes());
    message.extend_from_slice(&(request as u32).to_ne_bytes());
    message.extend_from_slice(payload.as_bytes());
    stream.write_all(&message)?;

    let mut magic = [0; MAGIC.len()];
    let mut length = [0; 4];
    let mut kind = [0; 4];
    stream.read_exact(&mut magic)?;
    stream.read_exact(&mut length)?;
    stream.read_exact(&mut kind)?;
    let length = u32::from_ne_bytes(length);
    if &magic != MAGIC || u32::from_ne_bytes(kind) != request as u32 || length > MAX_REPLY_BYTES {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "Sway sent an invalid reply",
        ));
    }
    let mut reply = vec![0; length as usize];
    stream.read_exact(&mut reply)?;
    Ok(reply)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::net::UnixListener;

    fn answer(reply: Vec<u8>) -> (io::Result<Vec<u8>>, Vec<u8>) {
        let directory = tempfile::tempdir().unwrap();
        let socket = directory.path().join("sway.sock");
        let listener = UnixListener::bind(&socket).unwrap();
        let server = std::thread::spawn(move || {
            let (mut stream, _) = listener.accept().unwrap();
            let mut received = vec![0; HEADER_BYTES + 5];
            stream.read_exact(&mut received).unwrap();
            stream.write_all(&reply).unwrap();
            received
        });
        let result = request(&socket, Request::RunCommand, "focus");
        (result, server.join().unwrap())
    }

    fn message(magic: &[u8], length: u32, kind: u32, payload: &[u8]) -> Vec<u8> {
        [
            magic,
            &length.to_ne_bytes()[..],
            &kind.to_ne_bytes()[..],
            payload,
        ]
        .concat()
    }

    #[test]
    fn a_request_and_its_reply_have_the_header_of_the_protocol() {
        let (reply, received) = answer(message(MAGIC, 2, 0, b"[]"));
        assert_eq!(reply.unwrap(), b"[]");
        assert_eq!(received, message(MAGIC, 5, 0, b"focus"));
    }

    #[test]
    fn a_full_queue_of_connections_does_not_hold_the_caller() {
        let directory = tempfile::tempdir().unwrap();
        let socket = directory.path().join("sway.sock");
        let listener = UnixListener::bind(&socket).unwrap();
        // SAFETY: The descriptor is open. The call only changes the length of its queue.
        assert_eq!(unsafe { libc::listen(listener.as_raw_fd(), 1) }, 0);
        let mut waiting = Vec::new();
        let result = super::super::time_limit::call_within(Duration::from_secs(15), move || loop {
            match connect(&socket) {
                Ok(stream) if waiting.len() < 10 => waiting.push(stream),
                result => break (waiting.len(), result.map(drop)),
            }
        });
        let (accepted, refused) = result.expect("the call must not wait for room in the queue");
        assert!((1..10).contains(&accepted), "{accepted}");
        assert_eq!(refused.unwrap_err().kind(), io::ErrorKind::WouldBlock);
        assert!(connect(Path::new("/nonexistent/sway.sock")).is_err());
        assert!(connect(Path::new(&"a".repeat(200))).is_err());
    }

    #[test]
    fn an_invalid_reply_is_an_error() {
        for reply in [
            message(b"i3-xxx", 2, 0, b"[]"),
            message(MAGIC, 2, 4, b"[]"),
            message(MAGIC, MAX_REPLY_BYTES + 1, 0, b""),
            message(MAGIC, 9, 0, b"[]"),
            Vec::new(),
        ] {
            assert!(answer(reply).0.is_err());
        }
    }
}
