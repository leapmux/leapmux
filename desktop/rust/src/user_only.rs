//! Files and directories that only the current user can open.
//!
//! The Rust twin of the Go package `backend/util/useronly`. The sidecar refuses
//! a private file or directory that grants access to somebody else, so both
//! programs must create them with the same access: mode `0700` and `0600` on
//! Unix, and a protected access list with one entry on Windows.

use std::fs;
use std::io;
use std::path::Path;

/// Formats the user-only Windows SDDL string matching Go's
/// `backend/util/useronly/useronly_windows.go` and `private_windows.go`.
#[cfg(any(windows, test))]
fn format_windows_user_only_sddl(user_sid: &str, directory: bool) -> String {
    let inheritance = if directory { "OICI" } else { "" };
    format!("O:{user_sid}G:{user_sid}D:P(A;{inheritance};FA;;;{user_sid})")
}

#[cfg(windows)]
mod user_only_windows {
    use std::ffi::OsStr;
    use std::io;
    use std::os::windows::ffi::OsStrExt;
    use std::path::Path;
    use std::ptr;

    use windows_sys::Win32::Foundation::{
        CloseHandle, LocalFree, GENERIC_WRITE, INVALID_HANDLE_VALUE,
    };
    use windows_sys::Win32::Security::Authorization::{
        ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
    };
    use windows_sys::Win32::Security::{PSECURITY_DESCRIPTOR, SECURITY_ATTRIBUTES};
    use windows_sys::Win32::Storage::FileSystem::{
        CreateDirectoryW, CreateFileW, CREATE_NEW, FILE_ATTRIBUTE_NORMAL, FILE_SHARE_DELETE,
        FILE_SHARE_READ, FILE_SHARE_WRITE,
    };

    use super::format_windows_user_only_sddl;
    use crate::windows_sid::{current_user_sid, sid_to_string};

    struct LocalSecurityDescriptor(PSECURITY_DESCRIPTOR);

    impl Drop for LocalSecurityDescriptor {
        fn drop(&mut self) {
            if !self.0.is_null() {
                // SAFETY: Windows allocated the descriptor for `LocalFree`, and this owns it.
                unsafe {
                    LocalFree(self.0);
                }
            }
        }
    }

    fn encode_wide_null(raw: &OsStr) -> Vec<u16> {
        raw.encode_wide().chain(std::iter::once(0)).collect()
    }

    fn user_only_security_descriptor(directory: bool) -> Result<LocalSecurityDescriptor, String> {
        let sid = sid_to_string(&current_user_sid()?)?;
        let sddl = format_windows_user_only_sddl(&sid, directory);
        let wide = encode_wide_null(OsStr::new(&sddl));
        let mut sd: PSECURITY_DESCRIPTOR = ptr::null_mut();
        // SAFETY: `wide` ends with a zero, and `sd` is live for the call.
        if unsafe {
            ConvertStringSecurityDescriptorToSecurityDescriptorW(
                wide.as_ptr(),
                SDDL_REVISION_1,
                &raw mut sd,
                ptr::null_mut(),
            )
        } == 0
        {
            let err = io::Error::last_os_error();
            return Err(format!("parse user-only security descriptor: {err}"));
        }
        Ok(LocalSecurityDescriptor(sd))
    }

    pub(super) fn create_private_dir(path: &Path) -> io::Result<()> {
        let sd = user_only_security_descriptor(true).map_err(io::Error::other)?;
        let attrs = SECURITY_ATTRIBUTES {
            nLength: std::mem::size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: sd.0,
            bInheritHandle: 0,
        };
        let wide = encode_wide_null(path.as_os_str());
        // SAFETY: `wide` ends with a zero, and `sd` keeps the descriptor in `attrs` alive.
        if unsafe { CreateDirectoryW(wide.as_ptr(), &raw const attrs) } == 0 {
            return Err(io::Error::last_os_error());
        }
        Ok(())
    }

    pub(super) fn create_private_file_new(path: &Path) -> io::Result<()> {
        let sd = user_only_security_descriptor(false).map_err(io::Error::other)?;
        let attrs = SECURITY_ATTRIBUTES {
            nLength: std::mem::size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: sd.0,
            bInheritHandle: 0,
        };
        let wide = encode_wide_null(path.as_os_str());
        // SAFETY: `wide` ends with a zero, and `sd` keeps the descriptor in `attrs` alive.
        let handle = unsafe {
            CreateFileW(
                wide.as_ptr(),
                GENERIC_WRITE,
                FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                &raw const attrs,
                CREATE_NEW,
                FILE_ATTRIBUTE_NORMAL,
                ptr::null_mut(),
            )
        };
        if handle == INVALID_HANDLE_VALUE {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: The successful call opened `handle`, and nothing else owns it.
        unsafe {
            CloseHandle(handle);
        }
        Ok(())
    }
}

/// Creates `dir` and its missing parents with private (`0700` on Unix, user-only
/// protected DACL on Windows) permissions without modifying permissions of any
/// directory that already exists.
pub(crate) fn create_missing_dirs(dir: &Path) -> io::Result<()> {
    let mut missing: Vec<&Path> = Vec::new();
    let mut cursor = Some(dir);
    while let Some(path) = cursor {
        if path.as_os_str().is_empty() || fs::symlink_metadata(path).is_ok() {
            break;
        }
        missing.push(path);
        cursor = path.parent();
    }

    for path in missing.into_iter().rev() {
        #[cfg(windows)]
        let created = user_only_windows::create_private_dir(path);
        #[cfg(not(windows))]
        let created = {
            let mut builder = fs::DirBuilder::new();
            #[cfg(unix)]
            {
                use std::os::unix::fs::DirBuilderExt;
                builder.mode(0o700);
            }
            builder.create(path)
        };
        match created {
            Ok(()) => {}
            Err(err) if err.kind() == io::ErrorKind::AlreadyExists => {}
            Err(err) => return Err(err),
        }
    }
    Ok(())
}

/// Creates the private file `path`: `0600` on Unix, user-only protected DACL on
/// Windows. It fails with `AlreadyExists` when `path` exists, and leaves that
/// file unchanged.
pub(crate) fn create_new_file(path: &Path) -> io::Result<()> {
    #[cfg(windows)]
    {
        user_only_windows::create_private_file_new(path)
    }
    #[cfg(not(windows))]
    {
        let mut opts = fs::OpenOptions::new();
        opts.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600);
        }
        opts.open(path).map(|_| ())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn windows_user_only_sddl_matches_go_useronly_package() {
        let sid = "S-1-5-21-100-200-300-1001";
        assert_eq!(
            format_windows_user_only_sddl(sid, true),
            "O:S-1-5-21-100-200-300-1001G:S-1-5-21-100-200-300-1001D:P(A;OICI;FA;;;S-1-5-21-100-200-300-1001)"
        );
        assert_eq!(
            format_windows_user_only_sddl(sid, false),
            "O:S-1-5-21-100-200-300-1001G:S-1-5-21-100-200-300-1001D:P(A;;FA;;;S-1-5-21-100-200-300-1001)"
        );
    }
}
