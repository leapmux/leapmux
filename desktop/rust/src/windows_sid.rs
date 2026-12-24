//! The SID of the user that runs a process.
//!
//! `sidecar_ipc` compares these SIDs before it trusts the server of a pipe, and
//! `user_only` puts one into the access list of a private file. Keep one copy: the
//! two callers had a copy each, and each copy lacked a check that the other one had.

use std::io;
use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
use std::ptr;
use std::sync::OnceLock;

use windows_sys::Win32::{
    Foundation::{LocalFree, ERROR_INSUFFICIENT_BUFFER, HANDLE},
    Security::{
        Authorization::ConvertSidToStringSidW, GetLengthSid, GetTokenInformation, TokenUser,
        SECURITY_MAX_SID_SIZE, TOKEN_QUERY, TOKEN_USER,
    },
    System::Threading::{
        GetCurrentProcess, OpenProcess, OpenProcessToken, PROCESS_QUERY_LIMITED_INFORMATION,
    },
};

/// The limit for the length of a SID that the kernel reports. No valid SID exceeds
/// `SECURITY_MAX_SID_SIZE` (68 bytes), so four times that is far above a real SID and
/// far below a dangerous allocation. The peer of a pipe reaches this code, so a
/// wrong length must fail and must not allocate gigabytes.
const MAX_SID_BYTES: usize = SECURITY_MAX_SID_SIZE as usize * 4;

/// The user SID of this process. It never changes, so the first read is final. The
/// connect path of the dev sidecar asks for it every 100ms while it waits.
pub(crate) fn current_user_sid() -> Result<Vec<u8>, String> {
    static CACHED: OnceLock<Result<Vec<u8>, String>> = OnceLock::new();
    CACHED
        .get_or_init(|| {
            // SAFETY: The call has no argument. It returns a pseudo handle, which is
            // always valid and which nobody closes.
            let process = unsafe { GetCurrentProcess() };
            process_user_sid(process)
        })
        .clone()
}

/// The user SID of the process `pid`.
///
/// `PROCESS_QUERY_LIMITED_INFORMATION` is the smallest access right that permits the
/// read. A process of the same user grants it, and each failure is a refusal.
pub(crate) fn user_sid_of_process(pid: u32) -> Result<Vec<u8>, String> {
    // SAFETY: The call takes no pointer.
    let process = unsafe { OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid) };
    if process.is_null() {
        let err = io::Error::last_os_error();
        return Err(format!("open process {pid}: {err}"));
    }
    // SAFETY: `process` is an open handle, and nothing else owns it.
    let process = unsafe { OwnedHandle::from_raw_handle(process) };
    process_user_sid(process.as_raw_handle())
}

fn process_user_sid(process: HANDLE) -> Result<Vec<u8>, String> {
    let mut token: HANDLE = ptr::null_mut();
    // SAFETY: The caller holds `process` open, and `token` is live for the call.
    if unsafe { OpenProcessToken(process, TOKEN_QUERY, &raw mut token) } == 0 {
        let err = io::Error::last_os_error();
        return Err(format!("open process token: {err}"));
    }
    // SAFETY: The successful call opened `token`, and nothing else owns it.
    let token = unsafe { OwnedHandle::from_raw_handle(token) };
    token_user_sid(token.as_raw_handle())
}

/// Reads the user of `token`, and copies its SID out of the reply of the kernel.
fn token_user_sid(token: HANDLE) -> Result<Vec<u8>, String> {
    let mut needed: u32 = 0;
    // The first call asks for the size only, so ERROR_INSUFFICIENT_BUFFER is its expected
    // result. Report another failure here: the second call would hide its cause.
    // SAFETY: A null buffer of length 0 is valid for this question, and `needed` is live.
    if unsafe { GetTokenInformation(token, TokenUser, ptr::null_mut(), 0, &raw mut needed) } == 0 {
        let err = io::Error::last_os_error();
        if err.raw_os_error() != Some(ERROR_INSUFFICIENT_BUFFER as i32) {
            return Err(format!("probe token user info size: {err}"));
        }
    }

    let mut buffer = vec![0u8; needed as usize];
    // SAFETY: `buffer` holds `needed` writable bytes, and `needed` is live.
    if unsafe {
        GetTokenInformation(
            token,
            TokenUser,
            buffer.as_mut_ptr().cast(),
            needed,
            &raw mut needed,
        )
    } == 0
    {
        let err = io::Error::last_os_error();
        return Err(format!("get token user info: {err}"));
    }

    let sid = read_token_user(&buffer)?.User.Sid;
    // SAFETY: The kernel wrote a valid SID into `buffer`, which is alive until the return.
    let len = unsafe { GetLengthSid(sid) } as usize;
    if len == 0 || len > MAX_SID_BYTES {
        return Err(format!(
            "token user sid: unexpected length {len} (max {MAX_SID_BYTES})"
        ));
    }
    // SAFETY: A valid SID holds the `len` readable bytes that `GetLengthSid` reports.
    Ok(unsafe { std::slice::from_raw_parts(sid.cast::<u8>(), len) }.to_vec())
}

/// Reads the `TOKEN_USER` at the start of `buffer`.
fn read_token_user(buffer: &[u8]) -> Result<TOKEN_USER, String> {
    if buffer.len() < size_of::<TOKEN_USER>() {
        return Err(format!("token user info too small: {} bytes", buffer.len()));
    }
    // A byte buffer guarantees no alignment, so a reference to the structure inside it
    // would be undefined behavior.
    // SAFETY: `buffer` holds a whole `TOKEN_USER`, a pointer and a number, for which every
    // bit pattern is valid.
    Ok(unsafe { ptr::read_unaligned(buffer.as_ptr().cast::<TOKEN_USER>()) })
}

/// Whether `bytes` holds exactly one SID: a revision, a count, an authority of six bytes,
/// and four bytes for each counted sub-authority.
fn is_sid(bytes: &[u8]) -> bool {
    bytes.len() >= 8 && bytes.len() == 8 + 4 * usize::from(bytes[1])
}

/// The `S-1-5-...` form of `sid`.
pub(crate) fn sid_to_string(sid: &[u8]) -> Result<String, String> {
    // Windows reads as many bytes as the count in the SID says, not as many as the slice has.
    if !is_sid(sid) {
        return Err(format!(
            "convert sid to string: {} bytes are no SID",
            sid.len()
        ));
    }
    let mut text: *mut u16 = ptr::null_mut();
    // SAFETY: `sid` holds a whole SID. The call only reads it, although its type is a mutable
    // pointer. `text` is live for the call.
    if unsafe { ConvertSidToStringSidW(sid.as_ptr().cast_mut().cast(), &raw mut text) } == 0
        || text.is_null()
    {
        let err = io::Error::last_os_error();
        return Err(format!("convert sid to string: {err}"));
    }
    let mut len = 0;
    // SAFETY: The successful call wrote a string that ends with a zero, and the loop stops there.
    while unsafe { *text.add(len) } != 0 {
        len += 1;
    }
    // SAFETY: The loop above read the `len` units before the zero.
    let result = String::from_utf16_lossy(unsafe { std::slice::from_raw_parts(text, len) });
    // SAFETY: `ConvertSidToStringSidW` allocated `text` for `LocalFree`, and nothing uses it below.
    unsafe { LocalFree(text.cast()) };
    Ok(result)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// `S-1-1-0`, the group Everyone.
    const EVERYONE: [u8; 12] = [1, 1, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0];

    // A reference to the structure would panic here in a debug build, because the slice
    // starts at an odd address.
    #[test]
    fn read_token_user_accepts_a_buffer_without_alignment() {
        const SIZE: usize = size_of::<TOKEN_USER>();
        let mut expected = TOKEN_USER::default();
        expected.User.Attributes = 0x1234_5678;
        expected.User.Sid = ptr::without_provenance_mut(0x9abc);
        let mut storage = vec![0u8; SIZE + align_of::<TOKEN_USER>()];
        let aligned = storage.as_ptr().align_offset(align_of::<TOKEN_USER>());
        let buffer = &mut storage[(aligned + 1) % align_of::<TOKEN_USER>()..][..SIZE];
        assert_ne!(buffer.as_ptr().align_offset(align_of::<TOKEN_USER>()), 0);
        // SAFETY: `buffer` holds SIZE writable bytes, and the write needs no alignment.
        unsafe { ptr::write_unaligned(buffer.as_mut_ptr().cast(), expected) };

        let user = read_token_user(buffer).expect("a whole structure");
        assert_eq!(user.User.Attributes, 0x1234_5678);
        assert_eq!(user.User.Sid.addr(), 0x9abc);
    }

    #[test]
    fn read_token_user_refuses_a_short_buffer() {
        for len in [0, size_of::<TOKEN_USER>() - 1] {
            let err = read_token_user(&vec![0u8; len])
                .err()
                .expect("a part of the structure");
            assert!(err.contains(&format!("{len} bytes")), "{err}");
        }
    }

    #[test]
    fn this_process_runs_as_the_current_user() {
        let ours = current_user_sid().expect("our own SID");
        assert_eq!(user_sid_of_process(std::process::id()), Ok(ours.clone()));
        let text = sid_to_string(&ours).expect("our own SID as text");
        assert!(text.starts_with("S-1-"), "{text}");
    }

    #[test]
    fn a_process_that_does_not_exist_reports_the_cause() {
        // Process 0 is the idle process, which nobody can open.
        let err = user_sid_of_process(0).expect_err("process 0 cannot be opened");
        assert!(err.starts_with("open process 0: "), "{err}");
        assert!(err.contains("os error"), "{err}");
    }

    #[test]
    fn sid_to_string_formats_a_known_sid() {
        assert_eq!(sid_to_string(&EVERYONE), Ok("S-1-1-0".to_string()));
    }

    #[test]
    fn sid_to_string_refuses_bytes_that_are_no_sid() {
        let mut count_too_large = EVERYONE;
        count_too_large[1] = 15;
        for bytes in [&[][..], &EVERYONE[..7], &EVERYONE[..11], &count_too_large] {
            let err = sid_to_string(bytes).expect_err("no SID");
            assert!(err.contains("no SID"), "{err}");
        }
    }
}
