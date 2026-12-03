//! OS sleep and screen-lock observers that notify the Go sidecar so it can
//! lock SSH session credentials when the user enabled lock-on-sleep.

use std::sync::Arc;

use crate::{check_response, proto, DesktopShell, SidecarSession};

#[cfg(target_os = "macos")]
#[path = "session_lock_macos.rs"]
mod platform;

#[cfg(target_os = "windows")]
#[path = "session_lock_windows.rs"]
mod platform;

#[cfg(target_os = "linux")]
#[path = "session_lock_linux.rs"]
mod platform;

/// Installs OS sleep and screen-lock notifications for the lifetime of the
/// desktop shell. Failures are logged and never fatal: the Go vault also checks
/// monotonic-vs-wall clock skew inline on every credential lookup.
pub(crate) fn install(shell: Arc<DesktopShell>) {
    platform::install(shell);
}

/// Sends a single `NotifyOsSessionLockedRequest` over `session`.
pub(crate) async fn notify_os_session_locked(
    session: &SidecarSession,
    reason: &str,
) -> Result<(), String> {
    check_response(
        session
            .send_request_async(proto::request::Method::NotifyOsSessionLocked(
                proto::NotifyOsSessionLockedRequest {
                    reason: reason.to_string(),
                },
            ))
            .await?,
    )?;
    Ok(())
}

/// Dispatches an OS sleep or screen-lock notification asynchronously from a
/// platform callback thread without blocking AppKit, Win32, or GLib.
pub(crate) fn spawn_notify_os_session_locked(shell: Arc<DesktopShell>, reason: &'static str) {
    tauri::async_runtime::spawn(async move {
        if let Err(err) = notify_os_session_locked(&shell.session, reason).await {
            crate::shell_log!("notify sidecar of OS {reason}: {err}");
        }
    });
}

#[cfg(test)]
mod tests {
    use std::future::Future;

    use super::*;
    use crate::tests::{distributed_sidecar_session, resolve_test_request};

    #[test]
    fn notify_os_session_locked_delivers_sleep_and_screen_lock_requests() {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .build()
            .expect("current-thread runtime");

        runtime.block_on(async {
            for reason in ["sleep", "screen_lock"] {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let fut = notify_os_session_locked(&session, reason);
                tokio::pin!(fut);

                let polled = std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                });
                polled.await;

                let req = resolve_test_request(
                    &session,
                    &mut writer_rx,
                    proto::Response {
                        id: 0,
                        error: String::new(),
                        result: None,
                    },
                );
                assert_eq!(
                    req.method,
                    Some(proto::request::Method::NotifyOsSessionLocked(
                        proto::NotifyOsSessionLockedRequest {
                            reason: reason.to_string(),
                        }
                    ))
                );

                fut.await.expect("notify_os_session_locked succeeds");
            }
        });
    }
}
