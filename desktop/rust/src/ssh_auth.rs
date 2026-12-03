//! Desktop interactive SSH authentication commands, sidecar RPC methods,
//! contract-backed wire tokens, event translation, and `~/.ssh/config` opening.

use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::Arc;

use serde::{Deserialize, Serialize};
use tauri::{AppHandle, State};

use crate::{check_response, contracts_generated, proto, DesktopShell, SidecarSession};

// --- Interactive SSH authentication payloads ---

/// Implements `as_str`, `from_str`, `serde::Serialize`, and `serde::Deserialize`
/// directly against `contracts_generated::*` string constants so wire tokens are
/// never duplicated in `#[serde(rename = "...")]` literals.
macro_rules! impl_contract_enum {
    (
        $name:ident {
            $( $variant:ident => $token:path ),+ $(,)?
        }
    ) => {
        impl $name {
            const EXPECTED_TOKENS: &'static [&'static str] = &[ $( $token ),+ ];

            const fn as_str(&self) -> &'static str {
                match self {
                    $( Self::$variant => $token, )+
                }
            }

            fn from_str(raw: &str) -> Option<Self> {
                match raw {
                    $( $token => Some(Self::$variant), )+
                    _ => None,
                }
            }
        }

        impl Serialize for $name {
            fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
                serializer.serialize_str(self.as_str())
            }
        }

        impl<'de> Deserialize<'de> for $name {
            fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
                let raw = String::deserialize(deserializer)?;
                Self::from_str(&raw)
                    .ok_or_else(|| serde::de::Error::unknown_variant(&raw, Self::EXPECTED_TOKENS))
            }
        }
    };
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshSignInActionToken {
    Connect,
    Test,
    AdoptTest,
}

impl_contract_enum!(SshSignInActionToken {
    Connect => contracts_generated::SSH_SIGN_IN_ACTION_CONNECT,
    Test => contracts_generated::SSH_SIGN_IN_ACTION_TEST,
    AdoptTest => contracts_generated::SSH_SIGN_IN_ACTION_ADOPT_TEST,
});

impl SshSignInActionToken {
    fn to_proto(self) -> proto::SshSignInAction {
        match self {
            Self::Connect => proto::SshSignInAction::Connect,
            Self::Test => proto::SshSignInAction::Test,
            Self::AdoptTest => proto::SshSignInAction::AdoptTest,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshAuthPromptKindToken {
    KeyPassphrase,
    ServerPassword,
    KeyboardInteractive,
    SecurityKeyTouch,
    HardwarePin,
}

impl_contract_enum!(SshAuthPromptKindToken {
    KeyPassphrase => contracts_generated::SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE,
    ServerPassword => contracts_generated::SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
    KeyboardInteractive => contracts_generated::SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE,
    SecurityKeyTouch => contracts_generated::SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH,
    HardwarePin => contracts_generated::SSH_AUTH_PROMPT_KIND_HARDWARE_PIN,
});

impl SshAuthPromptKindToken {
    fn from_proto(kind: proto::SshAuthPromptKind) -> Option<Self> {
        match kind {
            proto::SshAuthPromptKind::KeyPassphrase => Some(Self::KeyPassphrase),
            proto::SshAuthPromptKind::ServerPassword => Some(Self::ServerPassword),
            proto::SshAuthPromptKind::KeyboardInteractive => Some(Self::KeyboardInteractive),
            proto::SshAuthPromptKind::SecurityKeyTouch => Some(Self::SecurityKeyTouch),
            proto::SshAuthPromptKind::HardwarePin => Some(Self::HardwarePin),
            proto::SshAuthPromptKind::Unspecified => None,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshAuthPromptCloseReasonToken {
    Cancelled,
    Expired,
    Completed,
    Superseded,
}

impl_contract_enum!(SshAuthPromptCloseReasonToken {
    Cancelled => contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED,
    Expired => contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED,
    Completed => contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED,
    Superseded => contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED,
});

impl SshAuthPromptCloseReasonToken {
    fn from_proto(reason: proto::SshAuthPromptCloseReason) -> Option<Self> {
        match reason {
            proto::SshAuthPromptCloseReason::Cancelled => Some(Self::Cancelled),
            proto::SshAuthPromptCloseReason::Expired => Some(Self::Expired),
            proto::SshAuthPromptCloseReason::Completed => Some(Self::Completed),
            proto::SshAuthPromptCloseReason::Superseded => Some(Self::Superseded),
            proto::SshAuthPromptCloseReason::Unspecified => None,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshCredentialPersistenceToken {
    Once,
    Session,
    OsKeyring,
}

impl_contract_enum!(SshCredentialPersistenceToken {
    Once => contracts_generated::SSH_CREDENTIAL_PERSISTENCE_ONCE,
    Session => contracts_generated::SSH_CREDENTIAL_PERSISTENCE_SESSION,
    OsKeyring => contracts_generated::SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
});

impl SshCredentialPersistenceToken {
    fn from_proto(persistence: proto::SshCredentialPersistence) -> Self {
        match persistence {
            proto::SshCredentialPersistence::Session => Self::Session,
            proto::SshCredentialPersistence::OsKeyring => Self::OsKeyring,
            proto::SshCredentialPersistence::Once
            | proto::SshCredentialPersistence::Unspecified => Self::Once,
        }
    }

    fn to_proto(self) -> proto::SshCredentialPersistence {
        match self {
            Self::Once => proto::SshCredentialPersistence::Once,
            Self::Session => proto::SshCredentialPersistence::Session,
            Self::OsKeyring => proto::SshCredentialPersistence::OsKeyring,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshKeyIdleTimeoutToken {
    M15,
    H1,
    H4,
    UntilQuit,
}

impl_contract_enum!(SshKeyIdleTimeoutToken {
    M15 => contracts_generated::SSH_KEY_IDLE_TIMEOUT_15M,
    H1 => contracts_generated::SSH_KEY_IDLE_TIMEOUT_1H,
    H4 => contracts_generated::SSH_KEY_IDLE_TIMEOUT_4H,
    UntilQuit => contracts_generated::SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT,
});

impl SshKeyIdleTimeoutToken {
    fn from_proto(timeout: proto::SshKeyIdleTimeout) -> Self {
        match timeout {
            proto::SshKeyIdleTimeout::SshKeyIdleTimeout15m => Self::M15,
            proto::SshKeyIdleTimeout::SshKeyIdleTimeout1h => Self::H1,
            proto::SshKeyIdleTimeout::UntilQuit => Self::UntilQuit,
            proto::SshKeyIdleTimeout::SshKeyIdleTimeout4h
            | proto::SshKeyIdleTimeout::Unspecified => Self::H4,
        }
    }

    fn to_proto(self) -> proto::SshKeyIdleTimeout {
        match self {
            Self::M15 => proto::SshKeyIdleTimeout::SshKeyIdleTimeout15m,
            Self::H1 => proto::SshKeyIdleTimeout::SshKeyIdleTimeout1h,
            Self::H4 => proto::SshKeyIdleTimeout::SshKeyIdleTimeout4h,
            Self::UntilQuit => proto::SshKeyIdleTimeout::UntilQuit,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshKeyMaxLifetimeToken {
    H4,
    H8,
    H12,
    UntilQuit,
}

impl_contract_enum!(SshKeyMaxLifetimeToken {
    H4 => contracts_generated::SSH_KEY_MAX_LIFETIME_4H,
    H8 => contracts_generated::SSH_KEY_MAX_LIFETIME_8H,
    H12 => contracts_generated::SSH_KEY_MAX_LIFETIME_12H,
    UntilQuit => contracts_generated::SSH_KEY_MAX_LIFETIME_UNTIL_QUIT,
});

impl SshKeyMaxLifetimeToken {
    fn from_proto(lifetime: proto::SshKeyMaxLifetime) -> Self {
        match lifetime {
            proto::SshKeyMaxLifetime::SshKeyMaxLifetime4h => Self::H4,
            proto::SshKeyMaxLifetime::SshKeyMaxLifetime8h => Self::H8,
            proto::SshKeyMaxLifetime::UntilQuit => Self::UntilQuit,
            proto::SshKeyMaxLifetime::SshKeyMaxLifetime12h
            | proto::SshKeyMaxLifetime::Unspecified => Self::H12,
        }
    }

    fn to_proto(self) -> proto::SshKeyMaxLifetime {
        match self {
            Self::H4 => proto::SshKeyMaxLifetime::SshKeyMaxLifetime4h,
            Self::H8 => proto::SshKeyMaxLifetime::SshKeyMaxLifetime8h,
            Self::H12 => proto::SshKeyMaxLifetime::SshKeyMaxLifetime12h,
            Self::UntilQuit => proto::SshKeyMaxLifetime::UntilQuit,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SshAgentSourceToken {
    None,
    SshConfig,
    LoginShell,
    ProcessEnv,
    OsDefault,
}

impl_contract_enum!(SshAgentSourceToken {
    None => contracts_generated::SSH_AGENT_SOURCE_NONE,
    SshConfig => contracts_generated::SSH_AGENT_SOURCE_SSH_CONFIG,
    LoginShell => contracts_generated::SSH_AGENT_SOURCE_LOGIN_SHELL,
    ProcessEnv => contracts_generated::SSH_AGENT_SOURCE_PROCESS_ENV,
    OsDefault => contracts_generated::SSH_AGENT_SOURCE_OS_DEFAULT,
});

impl SshAgentSourceToken {
    fn from_proto(source: proto::SshAgentSource) -> Self {
        match source {
            proto::SshAgentSource::SshConfig => Self::SshConfig,
            proto::SshAgentSource::LoginShell => Self::LoginShell,
            proto::SshAgentSource::ProcessEnv => Self::ProcessEnv,
            proto::SshAgentSource::OsDefault => Self::OsDefault,
            proto::SshAgentSource::None | proto::SshAgentSource::Unspecified => Self::None,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct BeginSshSignInInput {
    gateway_worker_id: String,
    #[serde(default)]
    host_id: String,
    target: String,
    action: SshSignInActionToken,
    #[serde(default)]
    linked_test_grant_id: String,
    #[serde(default)]
    user: String,
    #[serde(default)]
    port: i32,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct BeginSshSignInPayload {
    grant_id: String,
    expires_at_ms: i64,
}

#[derive(Clone, Debug, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct RespondSshAuthPromptInput {
    prompt_id: String,
    cancelled: bool,
    #[serde(default)]
    secret: String,
    #[serde(default)]
    persistence: Option<SshCredentialPersistenceToken>,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshAuthSettingsPayload {
    interactive_auth_enabled: bool,
    idle_timeout: SshKeyIdleTimeoutToken,
    max_lifetime: SshKeyMaxLifetimeToken,
    lock_on_sleep_or_screen_lock: bool,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshAuthDiagnosticsPayload {
    ssh_available: bool,
    ssh_version: String,
    interactive_supported: bool,
    agent_source: SshAgentSourceToken,
    agent_detail: String,
    keyring_available: bool,
    keyring_label: String,
    keyring_unavailable_reason: String,
    unlocked_key_count: i32,
    session_password_count: i32,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshAuthSettingsStatePayload {
    settings: SshAuthSettingsPayload,
    diagnostics: SshAuthDiagnosticsPayload,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
struct SshAuthPromptPayload {
    prompt_id: String,
    grant_id: String,
    host_label: String,
    hop_label: String,
    kind: SshAuthPromptKindToken,
    prompt_text: String,
    remote_notice: String,
    key_path: String,
    key_fingerprint: String,
    default_persistence: SshCredentialPersistenceToken,
    allow_session_persistence: bool,
    allow_keyring_persistence: bool,
    keyring_label: String,
    inline_error: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
struct SshAuthPromptClosedPayload {
    prompt_id: String,
    reason: SshAuthPromptCloseReasonToken,
}

// --- SidecarSession RPC methods ---

impl SidecarSession {
    async fn begin_ssh_sign_in(
        &self,
        input: BeginSshSignInInput,
    ) -> Result<BeginSshSignInPayload, String> {
        let resp = check_response(
            self.send_request_async(proto::request::Method::BeginSshSignIn(
                proto::BeginSshSignInRequest {
                    gateway_worker_id: input.gateway_worker_id,
                    host_id: input.host_id,
                    target: input.target,
                    action: input.action.to_proto() as i32,
                    linked_test_grant_id: input.linked_test_grant_id,
                    user: input.user,
                    port: input.port,
                },
            ))
            .await?,
        )?;
        match resp.result {
            Some(proto::response::Result::BeginSshSignIn(r)) => Ok(BeginSshSignInPayload {
                grant_id: r.grant_id,
                expires_at_ms: r.expires_at_ms,
            }),
            _ => Err("unexpected response for begin_ssh_sign_in".to_string()),
        }
    }

    async fn cancel_ssh_sign_in(
        &self,
        grant_id: String,
        close_parked_test: bool,
    ) -> Result<(), String> {
        check_response(
            self.send_request_async(proto::request::Method::CancelSshSignIn(
                proto::CancelSshSignInRequest {
                    grant_id,
                    close_parked_test,
                },
            ))
            .await?,
        )?;
        Ok(())
    }

    async fn respond_ssh_auth_prompt(
        &self,
        input: RespondSshAuthPromptInput,
    ) -> Result<(), String> {
        let persistence = input
            .persistence
            .map(SshCredentialPersistenceToken::to_proto)
            .unwrap_or(proto::SshCredentialPersistence::Unspecified)
            as i32;
        check_response(
            self.send_request_async(proto::request::Method::RespondSshAuthPrompt(
                proto::RespondSshAuthPromptRequest {
                    prompt_id: input.prompt_id,
                    cancelled: input.cancelled,
                    secret: input.secret,
                    persistence,
                },
            ))
            .await?,
        )?;
        Ok(())
    }

    async fn get_ssh_auth_settings(
        &self,
        refresh_diagnostics: bool,
    ) -> Result<SshAuthSettingsStatePayload, String> {
        let resp = check_response(
            self.send_request_async(proto::request::Method::GetSshAuthSettings(
                proto::GetSshAuthSettingsRequest {
                    refresh_diagnostics,
                },
            ))
            .await?,
        )?;
        match resp.result {
            Some(proto::response::Result::GetSshAuthSettings(r)) => {
                Ok(SshAuthSettingsStatePayload {
                    settings: ssh_auth_settings_from_proto(r.settings.unwrap_or_default()),
                    diagnostics: ssh_auth_diagnostics_from_proto(
                        &r.diagnostics.unwrap_or_default(),
                    ),
                })
            }
            _ => Err("unexpected response for get_ssh_auth_settings".to_string()),
        }
    }

    async fn update_ssh_auth_settings(
        &self,
        settings: SshAuthSettingsPayload,
    ) -> Result<SshAuthSettingsStatePayload, String> {
        let resp = check_response(
            self.send_request_async(proto::request::Method::UpdateSshAuthSettings(
                proto::UpdateSshAuthSettingsRequest {
                    settings: Some(ssh_auth_settings_to_proto(&settings)),
                },
            ))
            .await?,
        )?;
        match resp.result {
            Some(proto::response::Result::UpdateSshAuthSettings(r)) => {
                Ok(SshAuthSettingsStatePayload {
                    settings: ssh_auth_settings_from_proto(r.settings.unwrap_or_default()),
                    diagnostics: ssh_auth_diagnostics_from_proto(
                        &r.diagnostics.unwrap_or_default(),
                    ),
                })
            }
            _ => Err("unexpected response for update_ssh_auth_settings".to_string()),
        }
    }

    async fn lock_ssh_credentials(&self) -> Result<SshAuthDiagnosticsPayload, String> {
        let resp = check_response(
            self.send_request_async(proto::request::Method::LockSshCredentials(
                proto::LockSshCredentialsRequest {},
            ))
            .await?,
        )?;
        match resp.result {
            Some(proto::response::Result::LockSshCredentials(r)) => Ok(
                ssh_auth_diagnostics_from_proto(&r.diagnostics.unwrap_or_default()),
            ),
            _ => Err("unexpected response for lock_ssh_credentials".to_string()),
        }
    }

    async fn forget_ssh_host_credentials(
        &self,
        host_id: String,
    ) -> Result<SshAuthDiagnosticsPayload, String> {
        let resp = check_response(
            self.send_request_async(proto::request::Method::ForgetSshHostCredentials(
                proto::ForgetSshHostCredentialsRequest { host_id },
            ))
            .await?,
        )?;
        match resp.result {
            Some(proto::response::Result::ForgetSshHostCredentials(r)) => Ok(
                ssh_auth_diagnostics_from_proto(&r.diagnostics.unwrap_or_default()),
            ),
            _ => Err("unexpected response for forget_ssh_host_credentials".to_string()),
        }
    }
}

// --- Proto conversion and event translation ---

fn ssh_auth_settings_from_proto(settings: proto::SshAuthSettings) -> SshAuthSettingsPayload {
    SshAuthSettingsPayload {
        interactive_auth_enabled: settings.interactive_auth_enabled,
        idle_timeout: SshKeyIdleTimeoutToken::from_proto(settings.idle_timeout()),
        max_lifetime: SshKeyMaxLifetimeToken::from_proto(settings.max_lifetime()),
        lock_on_sleep_or_screen_lock: settings.lock_on_sleep_or_screen_lock,
    }
}

fn ssh_auth_settings_to_proto(settings: &SshAuthSettingsPayload) -> proto::SshAuthSettings {
    proto::SshAuthSettings {
        interactive_auth_enabled: settings.interactive_auth_enabled,
        idle_timeout: settings.idle_timeout.to_proto() as i32,
        max_lifetime: settings.max_lifetime.to_proto() as i32,
        lock_on_sleep_or_screen_lock: settings.lock_on_sleep_or_screen_lock,
    }
}

fn ssh_auth_diagnostics_from_proto(
    diagnostics: &proto::SshAuthDiagnostics,
) -> SshAuthDiagnosticsPayload {
    SshAuthDiagnosticsPayload {
        ssh_available: diagnostics.ssh_available,
        ssh_version: diagnostics.ssh_version.clone(),
        interactive_supported: diagnostics.interactive_supported,
        agent_source: SshAgentSourceToken::from_proto(diagnostics.agent_source()),
        agent_detail: diagnostics.agent_detail.clone(),
        keyring_available: diagnostics.keyring_available,
        keyring_label: diagnostics.keyring_label.clone(),
        keyring_unavailable_reason: diagnostics.keyring_unavailable_reason.clone(),
        unlocked_key_count: diagnostics.unlocked_key_count,
        session_password_count: diagnostics.session_password_count,
    }
}

fn ssh_auth_prompt_from_proto(evt: &proto::SshAuthPromptEvent) -> Option<SshAuthPromptPayload> {
    let kind = SshAuthPromptKindToken::from_proto(evt.kind())?;
    Some(SshAuthPromptPayload {
        prompt_id: evt.prompt_id.clone(),
        grant_id: evt.grant_id.clone(),
        host_label: evt.host_label.clone(),
        hop_label: evt.hop_label.clone(),
        kind,
        prompt_text: evt.prompt_text.clone(),
        remote_notice: evt.remote_notice.clone(),
        key_path: evt.key_path.clone(),
        key_fingerprint: evt.key_fingerprint.clone(),
        default_persistence: SshCredentialPersistenceToken::from_proto(evt.default_persistence()),
        allow_session_persistence: evt.allow_session_persistence,
        allow_keyring_persistence: evt.allow_keyring_persistence,
        keyring_label: evt.keyring_label.clone(),
        inline_error: evt.inline_error.clone(),
    })
}

pub(crate) fn ssh_auth_event_for_main_window(
    payload: &proto::event::Payload,
) -> Option<(&'static str, serde_json::Value)> {
    match payload {
        proto::event::Payload::SshAuthPrompt(evt) => {
            let prompt = ssh_auth_prompt_from_proto(evt)?;
            Some((
                contracts_generated::EVENT_SSH_AUTH_PROMPT,
                serde_json::to_value(prompt).ok()?,
            ))
        }
        proto::event::Payload::SshAuthPromptClosed(evt) => {
            let reason = SshAuthPromptCloseReasonToken::from_proto(evt.reason())?;
            Some((
                contracts_generated::EVENT_SSH_AUTH_PROMPT_CLOSED,
                serde_json::to_value(SshAuthPromptClosedPayload {
                    prompt_id: evt.prompt_id.clone(),
                    reason,
                })
                .ok()?,
            ))
        }
        proto::event::Payload::SshAuthStateChanged(evt) => {
            let diagnostics = evt.diagnostics.as_ref()?;
            Some((
                contracts_generated::EVENT_SSH_AUTH_STATE_CHANGED,
                serde_json::to_value(ssh_auth_diagnostics_from_proto(diagnostics)).ok()?,
            ))
        }
        _ => None,
    }
}

// --- Interactive SSH authentication commands ---

#[tauri::command]
pub(crate) async fn begin_ssh_sign_in(
    shell: State<'_, Arc<DesktopShell>>,
    request: BeginSshSignInInput,
) -> Result<BeginSshSignInPayload, String> {
    shell.session.begin_ssh_sign_in(request).await
}

#[tauri::command]
pub(crate) async fn cancel_ssh_sign_in(
    shell: State<'_, Arc<DesktopShell>>,
    grant_id: String,
    close_parked_test: bool,
) -> Result<(), String> {
    shell
        .session
        .cancel_ssh_sign_in(grant_id, close_parked_test)
        .await
}

#[tauri::command]
pub(crate) async fn respond_ssh_auth_prompt(
    shell: State<'_, Arc<DesktopShell>>,
    request: RespondSshAuthPromptInput,
) -> Result<(), String> {
    shell.session.respond_ssh_auth_prompt(request).await
}

#[tauri::command]
pub(crate) async fn get_ssh_auth_settings(
    shell: State<'_, Arc<DesktopShell>>,
    refresh_diagnostics: Option<bool>,
) -> Result<SshAuthSettingsStatePayload, String> {
    shell
        .session
        .get_ssh_auth_settings(refresh_diagnostics.unwrap_or(false))
        .await
}

#[tauri::command]
pub(crate) async fn update_ssh_auth_settings(
    shell: State<'_, Arc<DesktopShell>>,
    settings: SshAuthSettingsPayload,
) -> Result<SshAuthSettingsStatePayload, String> {
    shell.session.update_ssh_auth_settings(settings).await
}

#[tauri::command]
pub(crate) async fn lock_ssh_credentials(
    shell: State<'_, Arc<DesktopShell>>,
) -> Result<SshAuthDiagnosticsPayload, String> {
    shell.session.lock_ssh_credentials().await
}

#[tauri::command]
pub(crate) async fn forget_ssh_host_credentials(
    shell: State<'_, Arc<DesktopShell>>,
    host_id: String,
) -> Result<SshAuthDiagnosticsPayload, String> {
    shell.session.forget_ssh_host_credentials(host_id).await
}

/// Formats the user-only Windows SDDL string matching Go's
/// `backend/util/useronly/useronly_windows.go` and `private_windows.go`.
#[cfg(any(windows, test))]
fn format_windows_user_only_sddl(user_sid: &str, directory: bool) -> String {
    let inheritance = if directory { "OICI" } else { "" };
    format!("O:{user_sid}G:{user_sid}D:P(A;{inheritance};FA;;;{user_sid})")
}

#[cfg(windows)]
mod ssh_config_windows {
    use std::ffi::OsStr;
    use std::io;
    use std::os::windows::ffi::OsStrExt;
    use std::path::Path;
    use std::ptr;

    use windows_sys::Win32::Foundation::{
        CloseHandle, GetLastError, LocalFree, ERROR_INSUFFICIENT_BUFFER, GENERIC_WRITE, HANDLE,
        INVALID_HANDLE_VALUE,
    };
    use windows_sys::Win32::Security::Authorization::{
        ConvertSidToStringSidW, ConvertStringSecurityDescriptorToSecurityDescriptorW,
        SDDL_REVISION_1,
    };
    use windows_sys::Win32::Security::{
        GetLengthSid, GetTokenInformation, TokenUser, PSECURITY_DESCRIPTOR, SECURITY_ATTRIBUTES,
        SECURITY_MAX_SID_SIZE, TOKEN_QUERY, TOKEN_USER,
    };
    use windows_sys::Win32::Storage::FileSystem::{
        CreateDirectoryW, CreateFileW, CREATE_NEW, FILE_ATTRIBUTE_NORMAL, FILE_SHARE_DELETE,
        FILE_SHARE_READ, FILE_SHARE_WRITE,
    };
    use windows_sys::Win32::System::Threading::{GetCurrentProcess, OpenProcessToken};

    use super::format_windows_user_only_sddl;

    struct LocalSecurityDescriptor(PSECURITY_DESCRIPTOR);

    impl Drop for LocalSecurityDescriptor {
        fn drop(&mut self) {
            if !self.0.is_null() {
                unsafe {
                    LocalFree(self.0);
                }
            }
        }
    }

    fn encode_wide_null(raw: &OsStr) -> Vec<u16> {
        raw.encode_wide().chain(std::iter::once(0)).collect()
    }

    fn current_user_sid_string() -> Result<String, String> {
        let mut token: HANDLE = ptr::null_mut();
        if unsafe { OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut token) } == 0 {
            return Err(format!("open process token: error {}", unsafe {
                GetLastError()
            }));
        }

        let result = (|| -> Result<String, String> {
            let mut needed: u32 = 0;
            if unsafe { GetTokenInformation(token, TokenUser, ptr::null_mut(), 0, &mut needed) }
                == 0
            {
                let probe_err = unsafe { GetLastError() };
                if probe_err != ERROR_INSUFFICIENT_BUFFER {
                    return Err(format!("probe token user info size: error {probe_err}"));
                }
            }

            if (needed as usize) < std::mem::size_of::<TOKEN_USER>() {
                return Err(format!("token user info size too small: {needed}"));
            }

            let mut buffer = vec![0u8; needed as usize];
            if unsafe {
                GetTokenInformation(
                    token,
                    TokenUser,
                    buffer.as_mut_ptr().cast(),
                    needed,
                    &mut needed,
                )
            } == 0
            {
                return Err(format!("get token user info: error {}", unsafe {
                    GetLastError()
                }));
            }

            let user_info = unsafe { ptr::read_unaligned(buffer.as_ptr().cast::<TOKEN_USER>()) };
            let sid_ptr = user_info.User.Sid;
            let len = unsafe { GetLengthSid(sid_ptr) } as usize;
            const MAX_SID_BYTES: usize = SECURITY_MAX_SID_SIZE as usize * 4;
            if len == 0 || len > MAX_SID_BYTES {
                return Err(format!("unexpected token user sid length: {len}"));
            }

            let mut sid_string_ptr: *mut u16 = ptr::null_mut();
            if unsafe { ConvertSidToStringSidW(sid_ptr, &mut sid_string_ptr) } == 0
                || sid_string_ptr.is_null()
            {
                return Err(format!("convert sid to string: error {}", unsafe {
                    GetLastError()
                }));
            }
            let mut wide_len = 0usize;
            while unsafe { *sid_string_ptr.add(wide_len) } != 0 {
                wide_len += 1;
            }
            let slice = unsafe { std::slice::from_raw_parts(sid_string_ptr, wide_len) };
            let sid = String::from_utf16_lossy(slice);
            unsafe {
                LocalFree(sid_string_ptr.cast());
            }
            Ok(sid)
        })();

        unsafe {
            CloseHandle(token);
        }
        result
    }

    fn user_only_security_descriptor(directory: bool) -> Result<LocalSecurityDescriptor, String> {
        let sid = current_user_sid_string()?;
        let sddl = format_windows_user_only_sddl(&sid, directory);
        let wide = encode_wide_null(OsStr::new(&sddl));
        let mut sd: PSECURITY_DESCRIPTOR = ptr::null_mut();
        if unsafe {
            ConvertStringSecurityDescriptorToSecurityDescriptorW(
                wide.as_ptr(),
                SDDL_REVISION_1,
                &mut sd,
                ptr::null_mut(),
            )
        } == 0
        {
            return Err(format!(
                "parse user-only security descriptor: error {}",
                unsafe { GetLastError() }
            ));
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
        if unsafe { CreateDirectoryW(wide.as_ptr(), &attrs) } == 0 {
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
        let handle = unsafe {
            CreateFileW(
                wide.as_ptr(),
                GENERIC_WRITE,
                FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                &attrs,
                CREATE_NEW,
                FILE_ATTRIBUTE_NORMAL,
                ptr::null_mut(),
            )
        };
        if handle == INVALID_HANDLE_VALUE {
            return Err(io::Error::last_os_error());
        }
        unsafe {
            CloseHandle(handle);
        }
        Ok(())
    }
}

/// Creates missing parent directories with private (`0700` on Unix, user-only
/// protected DACL on Windows) permissions without modifying permissions of any
/// directory that already exists.
fn create_missing_dirs_private(dir: &Path) -> Result<(), String> {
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
        let created = ssh_config_windows::create_private_dir(path);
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
            Err(err) => {
                return Err(format!(
                    "create SSH config directory {}: {err}",
                    path.display()
                ));
            }
        }
    }
    Ok(())
}

/// Resolves the SSH config file path (`LEAPMUX_SSH_CONFIG` or `~/.ssh/config`),
/// creates missing parent directories (`0700` on Unix, user-only protected DACL
/// on Windows) and file (`0600` on Unix, user-only protected DACL on Windows)
/// safely without touching existing parent permissions, and verifies the
/// resolved target is a regular file (allowing symlinks to regular files,
/// rejecting directories, device nodes such as `/dev/null`, FIFOs, sockets, and
/// dangling symlinks).
fn prepare_ssh_config_path(
    env_override: Option<&str>,
    home_dir: Option<PathBuf>,
) -> Result<PathBuf, String> {
    let path = match env_override.map(str::trim).filter(|raw| !raw.is_empty()) {
        Some(raw) => {
            if raw.eq_ignore_ascii_case("none")
                || raw.eq_ignore_ascii_case("nul")
                || raw.eq_ignore_ascii_case(r"\\.\nul")
            {
                return Err(format!("SSH config path {raw:?} is disabled"));
            }
            PathBuf::from(raw)
        }
        None => {
            let home = home_dir
                .filter(|dir| !dir.as_os_str().is_empty())
                .ok_or_else(|| {
                    "cannot resolve user home directory for ~/.ssh/config".to_string()
                })?;
            home.join(".ssh").join("config")
        }
    };

    if let Some(parent) = path.parent() {
        if !parent.as_os_str().is_empty() {
            create_missing_dirs_private(parent)?;
        }
    }

    #[cfg(windows)]
    let created = ssh_config_windows::create_private_file_new(&path);
    #[cfg(not(windows))]
    let created = {
        let mut opts = fs::OpenOptions::new();
        opts.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600);
        }
        opts.open(&path).map(|_| ())
    };
    match created {
        Ok(()) => {}
        Err(err) if err.kind() == io::ErrorKind::AlreadyExists => {}
        Err(err) => return Err(format!("create SSH config {}: {err}", path.display())),
    }

    let meta = fs::metadata(&path)
        .map_err(|err| format!("inspect SSH config {}: {err}", path.display()))?;
    if !meta.is_file() {
        return Err(format!(
            "SSH config path {} is not a regular file",
            path.display()
        ));
    }
    Ok(path)
}

#[tauri::command]
pub(crate) async fn open_ssh_config(app_handle: AppHandle) -> Result<(), String> {
    use tauri_plugin_opener::OpenerExt;

    let env_override = std::env::var(contracts_generated::ENV_SSH_CONFIG).ok();
    let path = prepare_ssh_config_path(env_override.as_deref(), dirs::home_dir())?;
    let path_str = path
        .to_str()
        .ok_or_else(|| "SSH config path is not valid UTF-8".to_string())?;
    app_handle
        .opener()
        .open_path(path_str, None::<&str>)
        .map_err(|err| format!("open SSH config: {err}"))
}

#[cfg(test)]
mod tests {
    use std::future::Future;

    use serde_json::json;

    use super::*;
    use crate::tests::{distributed_sidecar_session, resolve_test_request};

    #[test]
    fn ssh_auth_rpc_methods_translate_all_seven_requests_and_responses() {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .build()
            .expect("current-thread runtime");

        let sample_settings_proto = proto::SshAuthSettings {
            interactive_auth_enabled: true,
            idle_timeout: proto::SshKeyIdleTimeout::SshKeyIdleTimeout1h as i32,
            max_lifetime: proto::SshKeyMaxLifetime::SshKeyMaxLifetime8h as i32,
            lock_on_sleep_or_screen_lock: true,
        };
        let sample_diag_proto = proto::SshAuthDiagnostics {
            ssh_available: true,
            ssh_version: "OpenSSH_9.9p1".to_string(),
            interactive_supported: true,
            agent_source: proto::SshAgentSource::LoginShell as i32,
            agent_detail: "/tmp/agent.sock".to_string(),
            keyring_available: true,
            keyring_label: "macOS Keychain".to_string(),
            keyring_unavailable_reason: String::new(),
            unlocked_key_count: 2,
            session_password_count: 1,
        };

        runtime.block_on(async {
            // 1. begin_ssh_sign_in
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let input: BeginSshSignInInput = serde_json::from_value(json!({
                    "gatewayWorkerId": "wrk-local",
                    "hostId": "host-1",
                    "target": "prod.example",
                    "action": "adopt_test",
                    "linkedTestGrantId": "grant-test-1",
                    "user": "alice",
                    "port": 2222
                }))
                .expect("deserialize BeginSshSignInInput");
                let fut = session.begin_ssh_sign_in(input);
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
                let req = resolve_test_request(
                    &session,
                    &mut writer_rx,
                    proto::Response {
                        id: 0,
                        error: String::new(),
                        result: Some(proto::response::Result::BeginSshSignIn(
                            proto::BeginSshSignInResponse {
                                grant_id: "grant-adopt-1".to_string(),
                                expires_at_ms: 1700000030000,
                            },
                        )),
                    },
                );
                assert_eq!(
                    req.method,
                    Some(proto::request::Method::BeginSshSignIn(
                        proto::BeginSshSignInRequest {
                            gateway_worker_id: "wrk-local".to_string(),
                            host_id: "host-1".to_string(),
                            target: "prod.example".to_string(),
                            action: proto::SshSignInAction::AdoptTest as i32,
                            linked_test_grant_id: "grant-test-1".to_string(),
                            user: "alice".to_string(),
                            port: 2222,
                        }
                    ))
                );
                let out = fut.await.expect("begin_ssh_sign_in succeeds");
                assert_eq!(out.grant_id, "grant-adopt-1");
                assert_eq!(out.expires_at_ms, 1700000030000);
            }

            // 2. cancel_ssh_sign_in
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let fut = session.cancel_ssh_sign_in("grant-1".to_string(), true);
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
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
                    Some(proto::request::Method::CancelSshSignIn(
                        proto::CancelSshSignInRequest {
                            grant_id: "grant-1".to_string(),
                            close_parked_test: true,
                        }
                    ))
                );
                fut.await.expect("cancel_ssh_sign_in succeeds");
            }

            // 3. respond_ssh_auth_prompt
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let input: RespondSshAuthPromptInput = serde_json::from_value(json!({
                    "promptId": "prompt-7",
                    "cancelled": false,
                    "secret": "top-secret",
                    "persistence": "os_keyring"
                }))
                .expect("deserialize RespondSshAuthPromptInput");
                let fut = session.respond_ssh_auth_prompt(input);
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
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
                    Some(proto::request::Method::RespondSshAuthPrompt(
                        proto::RespondSshAuthPromptRequest {
                            prompt_id: "prompt-7".to_string(),
                            cancelled: false,
                            secret: "top-secret".to_string(),
                            persistence: proto::SshCredentialPersistence::OsKeyring as i32,
                        }
                    ))
                );
                fut.await.expect("respond_ssh_auth_prompt succeeds");
            }

            // 4. get_ssh_auth_settings
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let fut = session.get_ssh_auth_settings(true);
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
                let req = resolve_test_request(
                    &session,
                    &mut writer_rx,
                    proto::Response {
                        id: 0,
                        error: String::new(),
                        result: Some(proto::response::Result::GetSshAuthSettings(
                            proto::GetSshAuthSettingsResponse {
                                settings: Some(sample_settings_proto),
                                diagnostics: Some(sample_diag_proto.clone()),
                            },
                        )),
                    },
                );
                assert_eq!(
                    req.method,
                    Some(proto::request::Method::GetSshAuthSettings(
                        proto::GetSshAuthSettingsRequest {
                            refresh_diagnostics: true,
                        }
                    ))
                );
                let out = fut.await.expect("get_ssh_auth_settings succeeds");
                let val = serde_json::to_value(out).expect("serialize settings state");
                assert_eq!(val["settings"]["idleTimeout"], json!("1h"));
                assert_eq!(val["settings"]["maxLifetime"], json!("8h"));
                assert_eq!(val["diagnostics"]["agentSource"], json!("login_shell"));
                assert_eq!(val["diagnostics"]["unlockedKeyCount"], json!(2));
            }

            // 5. update_ssh_auth_settings
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let next_settings: SshAuthSettingsPayload = serde_json::from_value(json!({
                    "interactiveAuthEnabled": false,
                    "idleTimeout": "until-quit",
                    "maxLifetime": "until-quit",
                    "lockOnSleepOrScreenLock": false
                }))
                .expect("deserialize SshAuthSettingsPayload");
                let fut = session.update_ssh_auth_settings(next_settings);
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
                let req = resolve_test_request(
                    &session,
                    &mut writer_rx,
                    proto::Response {
                        id: 0,
                        error: String::new(),
                        result: Some(proto::response::Result::UpdateSshAuthSettings(
                            proto::UpdateSshAuthSettingsResponse {
                                settings: Some(proto::SshAuthSettings {
                                    interactive_auth_enabled: false,
                                    idle_timeout: proto::SshKeyIdleTimeout::UntilQuit as i32,
                                    max_lifetime: proto::SshKeyMaxLifetime::UntilQuit as i32,
                                    lock_on_sleep_or_screen_lock: false,
                                }),
                                diagnostics: Some(sample_diag_proto.clone()),
                            },
                        )),
                    },
                );
                assert_eq!(
                    req.method,
                    Some(proto::request::Method::UpdateSshAuthSettings(
                        proto::UpdateSshAuthSettingsRequest {
                            settings: Some(proto::SshAuthSettings {
                                interactive_auth_enabled: false,
                                idle_timeout: proto::SshKeyIdleTimeout::UntilQuit as i32,
                                max_lifetime: proto::SshKeyMaxLifetime::UntilQuit as i32,
                                lock_on_sleep_or_screen_lock: false,
                            }),
                        }
                    ))
                );
                let out = fut.await.expect("update_ssh_auth_settings succeeds");
                assert!(!out.settings.interactive_auth_enabled);
                assert_eq!(out.settings.idle_timeout, SshKeyIdleTimeoutToken::UntilQuit);
                assert_eq!(out.settings.max_lifetime, SshKeyMaxLifetimeToken::UntilQuit);
            }

            // 6. lock_ssh_credentials
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let fut = session.lock_ssh_credentials();
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
                let req = resolve_test_request(
                    &session,
                    &mut writer_rx,
                    proto::Response {
                        id: 0,
                        error: String::new(),
                        result: Some(proto::response::Result::LockSshCredentials(
                            proto::LockSshCredentialsResponse {
                                diagnostics: Some(proto::SshAuthDiagnostics {
                                    unlocked_key_count: 0,
                                    session_password_count: 0,
                                    ..sample_diag_proto.clone()
                                }),
                            },
                        )),
                    },
                );
                assert_eq!(
                    req.method,
                    Some(proto::request::Method::LockSshCredentials(
                        proto::LockSshCredentialsRequest {}
                    ))
                );
                let diag = fut.await.expect("lock_ssh_credentials succeeds");
                assert_eq!(diag.unlocked_key_count, 0);
                assert_eq!(diag.session_password_count, 0);
            }

            // 7. forget_ssh_host_credentials
            {
                let (session, mut writer_rx) = distributed_sidecar_session(true, "wrk-local");
                let fut = session.forget_ssh_host_credentials("host-99".to_string());
                tokio::pin!(fut);
                std::future::poll_fn(|cx| {
                    let _ = fut.as_mut().poll(cx);
                    std::task::Poll::Ready(())
                })
                .await;
                let req = resolve_test_request(
                    &session,
                    &mut writer_rx,
                    proto::Response {
                        id: 0,
                        error: String::new(),
                        result: Some(proto::response::Result::ForgetSshHostCredentials(
                            proto::ForgetSshHostCredentialsResponse {
                                diagnostics: Some(sample_diag_proto.clone()),
                            },
                        )),
                    },
                );
                assert_eq!(
                    req.method,
                    Some(proto::request::Method::ForgetSshHostCredentials(
                        proto::ForgetSshHostCredentialsRequest {
                            host_id: "host-99".to_string(),
                        }
                    ))
                );
                let diag = fut.await.expect("forget_ssh_host_credentials succeeds");
                assert_eq!(diag.keyring_label, "macOS Keychain");
            }
        });
    }

    #[test]
    fn ssh_auth_event_for_main_window_formats_all_three_events() {
        let prompt = proto::event::Payload::SshAuthPrompt(proto::SshAuthPromptEvent {
            prompt_id: "p-1".to_string(),
            grant_id: "g-1".to_string(),
            host_label: "prod-api".to_string(),
            hop_label: "alice@10.0.0.42".to_string(),
            kind: proto::SshAuthPromptKind::KeyboardInteractive as i32,
            prompt_text: "Password: ".to_string(),
            remote_notice: "Enter Duo code".to_string(),
            key_path: String::new(),
            key_fingerprint: String::new(),
            default_persistence: proto::SshCredentialPersistence::Once as i32,
            allow_session_persistence: true,
            allow_keyring_persistence: true,
            keyring_label: "macOS Keychain".to_string(),
            inline_error: String::new(),
        });
        let (name, payload) =
            ssh_auth_event_for_main_window(&prompt).expect("prompt event translates");
        assert_eq!(name, contracts_generated::EVENT_SSH_AUTH_PROMPT);
        assert_eq!(payload["promptId"], json!("p-1"));
        assert_eq!(payload["kind"], json!("keyboard_interactive"));
        assert_eq!(payload["defaultPersistence"], json!("once"));
        assert_eq!(payload["remoteNotice"], json!("Enter Duo code"));

        for (proto_reason, expected_token) in [
            (
                proto::SshAuthPromptCloseReason::Cancelled,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED,
            ),
            (
                proto::SshAuthPromptCloseReason::Expired,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED,
            ),
            (
                proto::SshAuthPromptCloseReason::Completed,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED,
            ),
            (
                proto::SshAuthPromptCloseReason::Superseded,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED,
            ),
        ] {
            let closed =
                proto::event::Payload::SshAuthPromptClosed(proto::SshAuthPromptClosedEvent {
                    prompt_id: "p-1".to_string(),
                    reason: proto_reason as i32,
                });
            let (name, payload) =
                ssh_auth_event_for_main_window(&closed).expect("prompt closed event translates");
            assert_eq!(name, contracts_generated::EVENT_SSH_AUTH_PROMPT_CLOSED);
            assert_eq!(payload["promptId"], json!("p-1"));
            assert_eq!(payload["reason"], json!(expected_token));
        }

        let state_changed =
            proto::event::Payload::SshAuthStateChanged(proto::SshAuthStateChangedEvent {
                diagnostics: Some(proto::SshAuthDiagnostics {
                    ssh_available: true,
                    ssh_version: "OpenSSH_9.9p1".to_string(),
                    interactive_supported: true,
                    agent_source: proto::SshAgentSource::SshConfig as i32,
                    agent_detail: "~/.1password/agent.sock".to_string(),
                    keyring_available: true,
                    keyring_label: "macOS Keychain".to_string(),
                    keyring_unavailable_reason: String::new(),
                    unlocked_key_count: 1,
                    session_password_count: 2,
                }),
            });
        let (name, payload) =
            ssh_auth_event_for_main_window(&state_changed).expect("state changed event translates");
        assert_eq!(name, contracts_generated::EVENT_SSH_AUTH_STATE_CHANGED);
        assert_eq!(payload["agentSource"], json!("ssh_config"));
        assert_eq!(payload["unlockedKeyCount"], json!(1));
        assert_eq!(payload["sessionPasswordCount"], json!(2));

        // Unspecified prompt kind, unspecified close reason, or missing diagnostics are dropped safely.
        assert!(
            ssh_auth_event_for_main_window(&proto::event::Payload::SshAuthPrompt(
                proto::SshAuthPromptEvent::default(),
            ))
            .is_none()
        );
        assert!(
            ssh_auth_event_for_main_window(&proto::event::Payload::SshAuthPromptClosed(
                proto::SshAuthPromptClosedEvent {
                    prompt_id: "p-1".to_string(),
                    reason: proto::SshAuthPromptCloseReason::Unspecified as i32,
                },
            ))
            .is_none()
        );
        assert!(
            ssh_auth_event_for_main_window(&proto::event::Payload::SshAuthStateChanged(
                proto::SshAuthStateChangedEvent { diagnostics: None },
            ))
            .is_none()
        );
    }

    #[test]
    fn prepare_ssh_config_path_enforces_security_and_permissions() {
        let base = std::env::temp_dir().join(format!(
            "lmx-open-ssh-cfg-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        fs::create_dir_all(&base).expect("create temp test root");

        // 1. Unresolvable home with unset or blank override fails.
        assert!(prepare_ssh_config_path(None, None).is_err());
        assert!(prepare_ssh_config_path(Some("   "), None).is_err());

        // 2. Disabled sentinels rejected case-insensitively.
        for disabled in ["none", "NONE", "nul", "NUL", r"\\.\nul", r"\\.\NUL"] {
            assert!(
                prepare_ssh_config_path(Some(disabled), Some(base.clone())).is_err(),
                "{disabled} must be rejected"
            );
        }

        // 3. Unset and blank LEAPMUX_SSH_CONFIG fall back to <home>/.ssh/config,
        // creating missing parent dir with 0700 and file with 0600 on Unix.
        let home1 = base.join("home1");
        fs::create_dir_all(&home1).expect("create home1");
        let resolved = prepare_ssh_config_path(None, Some(home1.clone()))
            .expect("unset override creates ~/.ssh/config");
        assert_eq!(resolved, home1.join(".ssh").join("config"));
        assert!(fs::metadata(&resolved).unwrap().is_file());
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let dir_mode = fs::metadata(home1.join(".ssh"))
                .unwrap()
                .permissions()
                .mode()
                & 0o777;
            let file_mode = fs::metadata(&resolved).unwrap().permissions().mode() & 0o777;
            assert_eq!(dir_mode, 0o700);
            assert_eq!(file_mode, 0o600);
        }

        let home2 = base.join("home2");
        fs::create_dir_all(&home2).expect("create home2");
        let resolved_blank = prepare_ssh_config_path(Some("  \t "), Some(home2.clone()))
            .expect("blank override falls back to ~/.ssh/config");
        assert_eq!(resolved_blank, home2.join(".ssh").join("config"));

        // 4. Existing parent directory permissions are NOT modified.
        let existing_parent = base.join("existing-parent");
        fs::create_dir_all(&existing_parent).expect("create existing parent");
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            fs::set_permissions(&existing_parent, fs::Permissions::from_mode(0o755))
                .expect("set 0755 on existing parent");
        }
        let nested_cfg = existing_parent.join("custom_config");
        let resolved_existing =
            prepare_ssh_config_path(nested_cfg.to_str(), Some(base.clone())).expect("create file");
        assert_eq!(resolved_existing, nested_cfg);
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let parent_mode = fs::metadata(&existing_parent).unwrap().permissions().mode() & 0o777;
            let file_mode = fs::metadata(&nested_cfg).unwrap().permissions().mode() & 0o777;
            assert_eq!(
                parent_mode, 0o755,
                "existing parent dir must not be chmodded"
            );
            assert_eq!(file_mode, 0o600);
        }

        // 5. Reject a directory path.
        let dir_target = base.join("dir-target");
        fs::create_dir_all(&dir_target).expect("create dir target");
        assert!(prepare_ssh_config_path(dir_target.to_str(), Some(base.clone())).is_err());

        // 6. Unix-specific checks: reject /dev/null and dangling symlink; accept symlink to regular file.
        #[cfg(unix)]
        {
            use std::os::unix::fs::symlink;

            assert!(prepare_ssh_config_path(Some("/dev/null"), Some(base.clone())).is_err());

            let dangling = base.join("dangling-link");
            symlink(base.join("does-not-exist"), &dangling).expect("create dangling symlink");
            assert!(prepare_ssh_config_path(dangling.to_str(), Some(base.clone())).is_err());

            let real_target = base.join("real-ssh-config");
            fs::write(&real_target, "Host test\n").expect("write real target");
            let valid_link = base.join("valid-link");
            symlink(&real_target, &valid_link).expect("create valid symlink");
            let linked = prepare_ssh_config_path(valid_link.to_str(), Some(base.clone()))
                .expect("symlink to regular file must be accepted");
            assert_eq!(linked, valid_link);
            assert_eq!(fs::read_to_string(&real_target).unwrap(), "Host test\n");
        }

        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn ssh_auth_contract_enums_round_trip_every_variant_and_reject_unknown() {
        fn assert_enum_round_trip<T>(cases: &[(T, &str)])
        where
            T: Copy + std::fmt::Debug + PartialEq + Serialize + for<'de> Deserialize<'de>,
        {
            for &(variant, token) in cases {
                let encoded = serde_json::to_value(variant).expect("serialize contract enum");
                assert_eq!(encoded, json!(token));
                let decoded: T =
                    serde_json::from_value(json!(token)).expect("deserialize contract enum");
                assert_eq!(decoded, variant);
            }
            assert!(
                serde_json::from_value::<T>(json!("__unknown_token__")).is_err(),
                "unknown token must fail deserialization"
            );
        }

        assert_enum_round_trip(&[
            (
                SshSignInActionToken::Connect,
                contracts_generated::SSH_SIGN_IN_ACTION_CONNECT,
            ),
            (
                SshSignInActionToken::Test,
                contracts_generated::SSH_SIGN_IN_ACTION_TEST,
            ),
            (
                SshSignInActionToken::AdoptTest,
                contracts_generated::SSH_SIGN_IN_ACTION_ADOPT_TEST,
            ),
        ]);
        assert_enum_round_trip(&[
            (
                SshAuthPromptKindToken::KeyPassphrase,
                contracts_generated::SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE,
            ),
            (
                SshAuthPromptKindToken::ServerPassword,
                contracts_generated::SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
            ),
            (
                SshAuthPromptKindToken::KeyboardInteractive,
                contracts_generated::SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE,
            ),
            (
                SshAuthPromptKindToken::SecurityKeyTouch,
                contracts_generated::SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH,
            ),
            (
                SshAuthPromptKindToken::HardwarePin,
                contracts_generated::SSH_AUTH_PROMPT_KIND_HARDWARE_PIN,
            ),
        ]);
        assert_enum_round_trip(&[
            (
                SshAuthPromptCloseReasonToken::Cancelled,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED,
            ),
            (
                SshAuthPromptCloseReasonToken::Expired,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED,
            ),
            (
                SshAuthPromptCloseReasonToken::Completed,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED,
            ),
            (
                SshAuthPromptCloseReasonToken::Superseded,
                contracts_generated::SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED,
            ),
        ]);
        assert_enum_round_trip(&[
            (
                SshCredentialPersistenceToken::Once,
                contracts_generated::SSH_CREDENTIAL_PERSISTENCE_ONCE,
            ),
            (
                SshCredentialPersistenceToken::Session,
                contracts_generated::SSH_CREDENTIAL_PERSISTENCE_SESSION,
            ),
            (
                SshCredentialPersistenceToken::OsKeyring,
                contracts_generated::SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
            ),
        ]);
        assert_enum_round_trip(&[
            (
                SshKeyIdleTimeoutToken::M15,
                contracts_generated::SSH_KEY_IDLE_TIMEOUT_15M,
            ),
            (
                SshKeyIdleTimeoutToken::H1,
                contracts_generated::SSH_KEY_IDLE_TIMEOUT_1H,
            ),
            (
                SshKeyIdleTimeoutToken::H4,
                contracts_generated::SSH_KEY_IDLE_TIMEOUT_4H,
            ),
            (
                SshKeyIdleTimeoutToken::UntilQuit,
                contracts_generated::SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT,
            ),
        ]);
        assert_enum_round_trip(&[
            (
                SshKeyMaxLifetimeToken::H4,
                contracts_generated::SSH_KEY_MAX_LIFETIME_4H,
            ),
            (
                SshKeyMaxLifetimeToken::H8,
                contracts_generated::SSH_KEY_MAX_LIFETIME_8H,
            ),
            (
                SshKeyMaxLifetimeToken::H12,
                contracts_generated::SSH_KEY_MAX_LIFETIME_12H,
            ),
            (
                SshKeyMaxLifetimeToken::UntilQuit,
                contracts_generated::SSH_KEY_MAX_LIFETIME_UNTIL_QUIT,
            ),
        ]);
        assert_enum_round_trip(&[
            (
                SshAgentSourceToken::None,
                contracts_generated::SSH_AGENT_SOURCE_NONE,
            ),
            (
                SshAgentSourceToken::SshConfig,
                contracts_generated::SSH_AGENT_SOURCE_SSH_CONFIG,
            ),
            (
                SshAgentSourceToken::LoginShell,
                contracts_generated::SSH_AGENT_SOURCE_LOGIN_SHELL,
            ),
            (
                SshAgentSourceToken::ProcessEnv,
                contracts_generated::SSH_AGENT_SOURCE_PROCESS_ENV,
            ),
            (
                SshAgentSourceToken::OsDefault,
                contracts_generated::SSH_AGENT_SOURCE_OS_DEFAULT,
            ),
        ]);
    }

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
