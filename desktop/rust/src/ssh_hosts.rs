use std::sync::Arc;

use serde::{Deserialize, Serialize};
use tauri::State;

use crate::leapmux::v1 as ssh_proto;
use crate::{check_response, proto, DesktopShell, ShellMode};

// Webview-facing SSH host input structs deliberately carry NO cookie fields.
// In Distributed Desktop mode, the Go sidecar authenticates Worker management
// RPCs directly through its in-process HubProxy session cookie jar (never from
// the webview cookie jar, because the Tauri webview never navigates to a remote
// Hub origin and HubProxy strips Set-Cookie before responses reach the webview).

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshHostConfig {
    pub target: String,
    #[serde(default)]
    pub display_name: String,
    #[serde(default)]
    pub user: String,
    #[serde(default)]
    pub port: i32,
    #[serde(default)]
    pub identity_file: String,
    #[serde(default)]
    pub proxy_jump: String,
    #[serde(default)]
    pub remote_data_dir: String,
    #[serde(default)]
    pub binary_source: i32,
    #[serde(default)]
    pub transport_mode: i32,
    #[serde(default)]
    pub auto_connect: bool,
    #[serde(default)]
    pub forward_agent: bool,
    #[serde(default)]
    pub extra_ssh_options: Vec<String>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshHostStatusResponse {
    pub state: i32,
    pub stage: String,
    pub stage_detail: String,
    pub progress_percent: i32,
    pub error_code: i32,
    pub error_message: String,
    pub host_key_type: String,
    pub host_key_fingerprint: String,
    pub host_key_known_hosts_entry: String,
    pub remote_os: String,
    pub remote_arch: String,
    pub remote_hostname: String,
    pub remote_worker_version: String,
    pub reconnect_attempt: i32,
    pub next_retry_at_ms: i64,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshHostResponse {
    pub id: String,
    pub config: SshHostConfig,
    pub worker_id: String,
    pub status: SshHostStatusResponse,
    pub created_at_ms: i64,
    pub updated_at_ms: i64,
    pub last_connected_at_ms: i64,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshConfigHostResponse {
    pub alias: String,
    pub hostname: String,
    pub user: String,
    pub port: i32,
    pub proxy_jump: String,
    pub identity_file: String,
    pub already_saved: bool,
    pub saved_host_id: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct SshTestResultResponse {
    pub reachable: bool,
    pub error_code: i32,
    pub error_message: String,
    pub host_key_type: String,
    pub host_key_fingerprint: String,
    pub host_key_known_hosts_entry: String,
    pub remote_os: String,
    pub remote_arch: String,
    pub remote_hostname: String,
    pub existing_worker_version: String,
    pub existing_worker_path: String,
    pub detected_agents: Vec<String>,
    pub latency_ms: i64,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct ListSshHostsResult {
    pub hosts: Vec<SshHostResponse>,
    pub reset_epoch: u64,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct DiscoverSshConfigHostsResult {
    pub hosts: Vec<SshConfigHostResponse>,
    pub ssh_available: bool,
    pub ssh_version: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct ResetSshHostsResult {
    pub reset_epoch: u64,
}

impl From<SshHostConfig> for ssh_proto::SshHostConfig {
    fn from(input: SshHostConfig) -> Self {
        Self {
            target: input.target,
            display_name: input.display_name,
            user: input.user,
            port: input.port,
            identity_file: input.identity_file,
            proxy_jump: input.proxy_jump,
            remote_data_dir: input.remote_data_dir,
            binary_source: input.binary_source,
            transport_mode: input.transport_mode,
            auto_connect: input.auto_connect,
            forward_agent: input.forward_agent,
            extra_ssh_options: input.extra_ssh_options,
        }
    }
}

impl From<ssh_proto::SshHostConfig> for SshHostConfig {
    fn from(cfg: ssh_proto::SshHostConfig) -> Self {
        Self {
            target: cfg.target,
            display_name: cfg.display_name,
            user: cfg.user,
            port: cfg.port,
            identity_file: cfg.identity_file,
            proxy_jump: cfg.proxy_jump,
            remote_data_dir: cfg.remote_data_dir,
            binary_source: cfg.binary_source,
            transport_mode: cfg.transport_mode,
            auto_connect: cfg.auto_connect,
            forward_agent: cfg.forward_agent,
            extra_ssh_options: cfg.extra_ssh_options,
        }
    }
}

fn proto_to_host_response(host: ssh_proto::SshHost) -> SshHostResponse {
    let status = host.status.map(|s| *s).unwrap_or_default();
    SshHostResponse {
        id: host.id,
        config: host.config.map(|c| *c).unwrap_or_default().into(),
        worker_id: host.worker_id,
        status: SshHostStatusResponse {
            state: status.state,
            stage: status.stage,
            stage_detail: status.stage_detail,
            progress_percent: status.progress_percent,
            error_code: status.error_code,
            error_message: status.error_message,
            host_key_type: status.host_key_type,
            host_key_fingerprint: status.host_key_fingerprint,
            host_key_known_hosts_entry: status.host_key_known_hosts_entry,
            remote_os: status.remote_os,
            remote_arch: status.remote_arch,
            remote_hostname: status.remote_hostname,
            remote_worker_version: status.remote_worker_version,
            reconnect_attempt: status.reconnect_attempt,
            next_retry_at_ms: status.next_retry_at_ms,
        },
        created_at_ms: host.created_at_ms,
        updated_at_ms: host.updated_at_ms,
        last_connected_at_ms: host.last_connected_at_ms,
    }
}

fn build_auth_context(expected_user_id: String, reset_epoch: u64) -> proto::DesktopSshAuthContext {
    proto::DesktopSshAuthContext {
        expected_user_id,
        hub_cookie_header: String::new(),
        hub_cookie_origin: String::new(),
        reset_epoch,
    }
}

fn ensure_distributed_connected(shell: &DesktopShell) -> Result<(), String> {
    let runtime = shell.runtime_state();
    if runtime.shell_mode != ShellMode::Distributed {
        return Err("desktop SSH hosts are only available in Distributed mode".to_string());
    }
    if !runtime.connected {
        return Err("the distributed desktop is not connected".to_string());
    }
    Ok(())
}

#[tauri::command]
pub(crate) async fn list_ssh_hosts(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
) -> Result<ListSshHostsResult, String> {
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::ListSshHosts(
                proto::ListSshHostsDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, 0)),
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::ListSshHosts(r)) => Ok(ListSshHostsResult {
            hosts: r.hosts.into_iter().map(proto_to_host_response).collect(),
            reset_epoch: r.reset_epoch,
        }),
        _ => Err("unexpected response for list_ssh_hosts".to_string()),
    }
}

#[tauri::command]
#[allow(clippy::too_many_arguments)]
pub(crate) async fn create_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    config: SshHostConfig,
    connect_now: bool,
    trust_host_key: bool,
    expected_host_key_fingerprint: String,
) -> Result<SshHostResponse, String> {
    ensure_distributed_connected(&shell)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::CreateSshHost(
                proto::CreateSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    config: Some(config.into()),
                    connect_now,
                    trust_host_key,
                    expected_host_key_fingerprint,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::CreateSshHost(r)) => r
            .host
            .map(proto_to_host_response)
            .ok_or_else(|| "missing host in create_ssh_host response".to_string()),
        _ => Err("unexpected response for create_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn update_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    id: String,
    config: SshHostConfig,
) -> Result<SshHostResponse, String> {
    ensure_distributed_connected(&shell)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::UpdateSshHost(
                proto::UpdateSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    id,
                    config: Some(config.into()),
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::UpdateSshHost(r)) => r
            .host
            .map(proto_to_host_response)
            .ok_or_else(|| "missing host in update_ssh_host response".to_string()),
        _ => Err("unexpected response for update_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn delete_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    id: String,
    deregister_worker: bool,
    stop_remote_worker: bool,
) -> Result<(), String> {
    ensure_distributed_connected(&shell)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::DeleteSshHost(
                proto::DeleteSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    id,
                    deregister_worker,
                    stop_remote_worker,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::DeleteSshHost(_)) => Ok(()),
        _ => Err("unexpected response for delete_ssh_host".to_string()),
    }
}

#[tauri::command]
#[allow(clippy::too_many_arguments)]
pub(crate) async fn connect_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    id: String,
    trust_host_key: bool,
    wait_online: bool,
    expected_host_key_fingerprint: String,
) -> Result<SshHostResponse, String> {
    ensure_distributed_connected(&shell)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::ConnectSshHost(
                proto::ConnectSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    id,
                    trust_host_key,
                    wait_online,
                    expected_host_key_fingerprint,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::ConnectSshHost(r)) => r
            .host
            .map(proto_to_host_response)
            .ok_or_else(|| "missing host in connect_ssh_host response".to_string()),
        _ => Err("unexpected response for connect_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn disconnect_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    id: String,
    stop_remote_worker: bool,
) -> Result<SshHostResponse, String> {
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::DisconnectSshHost(
                proto::DisconnectSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    id,
                    stop_remote_worker,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::DisconnectSshHost(r)) => r
            .host
            .map(proto_to_host_response)
            .ok_or_else(|| "missing host in disconnect_ssh_host response".to_string()),
        _ => Err("unexpected response for disconnect_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn test_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    config: SshHostConfig,
    trust_host_key: bool,
    expected_host_key_fingerprint: String,
) -> Result<SshTestResultResponse, String> {
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::TestSshHost(
                proto::TestSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    config: Some(config.into()),
                    trust_host_key,
                    expected_host_key_fingerprint,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::TestSshHost(r)) => r
            .result
            .map(|res| SshTestResultResponse {
                reachable: res.reachable,
                error_code: res.error_code,
                error_message: res.error_message,
                host_key_type: res.host_key_type,
                host_key_fingerprint: res.host_key_fingerprint,
                host_key_known_hosts_entry: res.host_key_known_hosts_entry,
                remote_os: res.remote_os,
                remote_arch: res.remote_arch,
                remote_hostname: res.remote_hostname,
                existing_worker_version: res.existing_worker_version,
                existing_worker_path: res.existing_worker_path,
                detected_agents: res.detected_agents,
                latency_ms: res.latency_ms,
            })
            .ok_or_else(|| "missing result in test_ssh_host response".to_string()),
        _ => Err("unexpected response for test_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn discover_ssh_config_hosts(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
) -> Result<DiscoverSshConfigHostsResult, String> {
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::DiscoverSshConfigHosts(
                proto::DiscoverSshConfigHostsDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::DiscoverSshConfigHosts(r)) => {
            Ok(DiscoverSshConfigHostsResult {
                hosts: r
                    .hosts
                    .into_iter()
                    .map(|host| SshConfigHostResponse {
                        alias: host.alias,
                        hostname: host.hostname,
                        user: host.user,
                        port: host.port,
                        proxy_jump: host.proxy_jump,
                        identity_file: host.identity_file,
                        already_saved: host.already_saved,
                        saved_host_id: host.saved_host_id,
                    })
                    .collect(),
                ssh_available: r.ssh_available,
                ssh_version: r.ssh_version,
            })
        }
        _ => Err("unexpected response for discover_ssh_config_hosts".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn reset_ssh_hosts(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
) -> Result<ResetSshHostsResult, String> {
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::ResetSshHosts(
                proto::ResetSshHostsDesktopRequest {
                    expected_user_id,
                    reset_epoch,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::ResetSshHosts(r)) => Ok(ResetSshHostsResult {
            reset_epoch: r.reset_epoch,
        }),
        _ => Err("unexpected response for reset_ssh_hosts".to_string()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn config_input_carries_no_cookie_fields_and_deserializes_camel_case() {
        let json = serde_json::json!({
            "target": "gpu-box",
            "displayName": "GPU Box",
            "user": "alice",
            "port": 2222,
            "identityFile": "~/.ssh/id_ed25519",
            "proxyJump": "bastion",
            "remoteDataDir": "/opt/lmx",
            "binarySource": 2,
            "transportMode": 2,
            "autoConnect": true,
            "forwardAgent": false,
            "extraSshOptions": ["ConnectTimeout=15"],
            "hubCookieHeader": "should-be-ignored",
            "hubCookieOrigin": "https://evil.example"
        });
        let input: SshHostConfig = serde_json::from_value(json).expect("deserialize input");
        assert_eq!(input.target, "gpu-box");
        assert_eq!(input.display_name, "GPU Box");
        assert_eq!(input.port, 2222);
        assert_eq!(input.binary_source, 2);
        assert_eq!(input.transport_mode, 2);
        assert!(input.auto_connect);
        assert_eq!(input.extra_ssh_options, vec!["ConnectTimeout=15"]);
    }

    #[test]
    fn build_auth_context_leaves_cookie_fields_empty() {
        let auth = build_auth_context("user-1".to_string(), 3);
        assert_eq!(auth.expected_user_id, "user-1");
        assert_eq!(auth.reset_epoch, 3);
        assert!(auth.hub_cookie_header.is_empty());
        assert!(auth.hub_cookie_origin.is_empty());
    }

    #[test]
    fn proto_to_host_response_preserves_all_fields() {
        let host = ssh_proto::SshHost {
            id: "host-1".to_string(),
            config: Some(Box::new(ssh_proto::SshHostConfig {
                target: "devbox".to_string(),
                display_name: "Dev Box".to_string(),
                user: "bob".to_string(),
                port: 2200,
                identity_file: "~/.ssh/dev".to_string(),
                proxy_jump: "jump".to_string(),
                remote_data_dir: "/data".to_string(),
                binary_source: 1,
                transport_mode: 2,
                auto_connect: true,
                forward_agent: true,
                extra_ssh_options: vec!["ServerAliveInterval=30".to_string()],
            })),
            worker_id: "wrk-9".to_string(),
            status: Some(Box::new(ssh_proto::SshHostStatus {
                state: 3,
                stage: "ready".to_string(),
                stage_detail: "connected".to_string(),
                progress_percent: 100,
                error_code: 0,
                error_message: String::new(),
                host_key_type: "ssh-ed25519".to_string(),
                host_key_fingerprint: "SHA256:abc".to_string(),
                host_key_known_hosts_entry: "[10.0.0.42]:2200".to_string(),
                remote_os: "linux".to_string(),
                remote_arch: "amd64".to_string(),
                remote_hostname: "devbox.internal".to_string(),
                remote_worker_version: "0.4.0".to_string(),
                reconnect_attempt: 0,
                next_retry_at_ms: 0,
            })),
            created_at_ms: 1000,
            updated_at_ms: 2000,
            last_connected_at_ms: 3000,
        };
        let out = proto_to_host_response(host);
        let serialized = serde_json::to_value(&out).expect("serialize SshHostResponse");
        assert_eq!(serialized["id"], "host-1");
        assert_eq!(serialized["workerId"], "wrk-9");
        assert_eq!(serialized["config"]["displayName"], "Dev Box");
        assert_eq!(serialized["status"]["remoteOs"], "linux");
        assert_eq!(serialized["status"]["hostKeyFingerprint"], "SHA256:abc");
        assert_eq!(
            serialized["status"]["hostKeyKnownHostsEntry"],
            "[10.0.0.42]:2200"
        );
        assert_eq!(serialized["lastConnectedAtMs"], 3000);
    }
}
