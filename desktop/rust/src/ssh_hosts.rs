use std::sync::Arc;

use prost::Message;
use tauri::State;

use crate::leapmux::v1 as ssh_proto;
use crate::{check_response, proto, raw_response, DesktopShell, ShellMode};

// Webview-facing SSH host IPC commands carry NO cookie fields and exchange
// generated protobuf payloads directly (`SshHostConfig` bytes in, desktop
// response protobuf bytes out via `tauri::ipc::Response`). In Distributed
// Desktop mode, the Go sidecar authenticates Worker management RPCs directly
// through its in-process HubProxy session cookie jar (never from the webview
// cookie jar, because the Tauri webview never navigates to a remote Hub origin
// and HubProxy strips Set-Cookie before responses reach the webview).

fn decode_ssh_host_config(bytes: &[u8]) -> Result<ssh_proto::SshHostConfig, String> {
    ssh_proto::SshHostConfig::decode(bytes)
        .map_err(|err| format!("decode SshHostConfig protobuf: {err}"))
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
) -> Result<tauri::ipc::Response, String> {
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
        Some(proto::response::Result::ListSshHosts(r)) => Ok(raw_response(r.encode_to_vec())),
        _ => Err("unexpected response for list_ssh_hosts".to_string()),
    }
}

#[tauri::command]
#[allow(clippy::too_many_arguments)]
pub(crate) async fn create_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    config: Vec<u8>,
    connect_now: bool,
    trust_host_key: bool,
    expected_host_key_fingerprint: String,
) -> Result<tauri::ipc::Response, String> {
    ensure_distributed_connected(&shell)?;
    let decoded_config = decode_ssh_host_config(&config)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::CreateSshHost(
                proto::CreateSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    config: Some(decoded_config),
                    connect_now,
                    trust_host_key,
                    expected_host_key_fingerprint,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::CreateSshHost(r)) => {
            if r.host.is_none() {
                return Err("missing host in create_ssh_host response".to_string());
            }
            Ok(raw_response(r.encode_to_vec()))
        }
        _ => Err("unexpected response for create_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn update_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    id: String,
    config: Vec<u8>,
) -> Result<tauri::ipc::Response, String> {
    ensure_distributed_connected(&shell)?;
    let decoded_config = decode_ssh_host_config(&config)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::UpdateSshHost(
                proto::UpdateSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    id,
                    config: Some(decoded_config),
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::UpdateSshHost(r)) => {
            if r.host.is_none() {
                return Err("missing host in update_ssh_host response".to_string());
            }
            Ok(raw_response(r.encode_to_vec()))
        }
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
) -> Result<tauri::ipc::Response, String> {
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
        Some(proto::response::Result::ConnectSshHost(r)) => {
            if r.host.is_none() {
                return Err("missing host in connect_ssh_host response".to_string());
            }
            Ok(raw_response(r.encode_to_vec()))
        }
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
) -> Result<tauri::ipc::Response, String> {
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
        Some(proto::response::Result::DisconnectSshHost(r)) => {
            if r.host.is_none() {
                return Err("missing host in disconnect_ssh_host response".to_string());
            }
            Ok(raw_response(r.encode_to_vec()))
        }
        _ => Err("unexpected response for disconnect_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn test_ssh_host(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
    config: Vec<u8>,
    trust_host_key: bool,
    expected_host_key_fingerprint: String,
) -> Result<tauri::ipc::Response, String> {
    let decoded_config = decode_ssh_host_config(&config)?;
    let resp = check_response(
        shell
            .send_request_async(proto::request::Method::TestSshHost(
                proto::TestSshHostDesktopRequest {
                    auth: Some(build_auth_context(expected_user_id, reset_epoch)),
                    config: Some(decoded_config),
                    trust_host_key,
                    expected_host_key_fingerprint,
                },
            ))
            .await?,
    )?;
    match resp.result {
        Some(proto::response::Result::TestSshHost(r)) => {
            if r.result.is_none() {
                return Err("missing result in test_ssh_host response".to_string());
            }
            Ok(raw_response(r.encode_to_vec()))
        }
        _ => Err("unexpected response for test_ssh_host".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn discover_ssh_config_hosts(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
) -> Result<tauri::ipc::Response, String> {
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
            Ok(raw_response(r.encode_to_vec()))
        }
        _ => Err("unexpected response for discover_ssh_config_hosts".to_string()),
    }
}

#[tauri::command]
pub(crate) async fn reset_ssh_hosts(
    shell: State<'_, Arc<DesktopShell>>,
    expected_user_id: String,
    reset_epoch: u64,
) -> Result<tauri::ipc::Response, String> {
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
        Some(proto::response::Result::ResetSshHosts(r)) => Ok(raw_response(r.encode_to_vec())),
        _ => Err("unexpected response for reset_ssh_hosts".to_string()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tauri::ipc::IpcResponse;

    #[test]
    fn decode_ssh_host_config_roundtrips_all_fields_and_rejects_corrupt_bytes() {
        let original = ssh_proto::SshHostConfig {
            target: "gpu-box".to_string(),
            display_name: "GPU Box".to_string(),
            user: "alice".to_string(),
            port: 2222,
            identity_file: "~/.ssh/id_ed25519".to_string(),
            proxy_jump: "bastion".to_string(),
            remote_data_dir: "/opt/lmx".to_string(),
            binary_source: ssh_proto::SshBinarySource::Upload as i32,
            transport_mode: ssh_proto::SshTransportMode::Bridge as i32,
            auto_connect: true,
            forward_agent: false,
            extra_ssh_options: vec!["ConnectTimeout=15".to_string()],
        };
        let encoded = original.encode_to_vec();
        // Verify JSON number-array framing matching TS `Array.from(toBinary(...))`.
        let json_bytes = serde_json::to_string(&encoded).expect("serialize Vec<u8> as JSON array");
        let via_ipc: Vec<u8> =
            serde_json::from_str(&json_bytes).expect("deserialize JSON array to Vec<u8>");
        let decoded = decode_ssh_host_config(&via_ipc).expect("decode valid SshHostConfig");
        assert_eq!(decoded, original);

        let err = decode_ssh_host_config(&[0xff, 0xff, 0xff]).unwrap_err();
        assert!(err.contains("decode SshHostConfig protobuf"));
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
    fn raw_protobuf_list_response_preserves_stage_enum_and_i64_timestamps() {
        let resp = proto::ListSshHostsDesktopResponse {
            hosts: vec![ssh_proto::SshHost {
                id: "host-1".to_string(),
                config: Some(Box::new(ssh_proto::SshHostConfig {
                    target: "devbox".to_string(),
                    display_name: "Dev Box".to_string(),
                    user: "bob".to_string(),
                    port: 2200,
                    identity_file: "~/.ssh/dev".to_string(),
                    proxy_jump: "jump".to_string(),
                    remote_data_dir: "/data".to_string(),
                    binary_source: ssh_proto::SshBinarySource::Auto as i32,
                    transport_mode: ssh_proto::SshTransportMode::Bridge as i32,
                    auto_connect: true,
                    forward_agent: true,
                    extra_ssh_options: vec!["ServerAliveInterval=30".to_string()],
                })),
                worker_id: "wrk-9".to_string(),
                status: Some(Box::new(ssh_proto::SshHostStatus {
                    state: ssh_proto::SshHostState::Connected as i32,
                    stage: ssh_proto::SshHostStage::Ready as i32,
                    stage_detail: "connected".to_string(),
                    progress_percent: 100,
                    error_code: ssh_proto::SshErrorCode::Unspecified as i32,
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
                created_at_ms: 1_700_000_000_123,
                updated_at_ms: 1_700_000_001_456,
                last_connected_at_ms: 1_700_000_002_789,
            }],
            reset_epoch: 7,
        };
        let encoded = resp.encode_to_vec();
        let raw = raw_response(encoded.clone());
        match raw.body().expect("raw response body") {
            tauri::ipc::InvokeResponseBody::Raw(bytes) => {
                let decoded = proto::ListSshHostsDesktopResponse::decode(bytes.as_slice())
                    .expect("decode raw ListSshHostsDesktopResponse");
                assert_eq!(decoded, resp);
                assert_eq!(decoded.reset_epoch, 7);
                let host = &decoded.hosts[0];
                assert_eq!(
                    host.status.as_ref().unwrap().stage,
                    ssh_proto::SshHostStage::Ready as i32
                );
                assert_eq!(host.last_connected_at_ms, 1_700_000_002_789);
            }
            tauri::ipc::InvokeResponseBody::Json(_) => panic!("expected raw protobuf body"),
        }
    }
}
