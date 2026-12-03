package sshconfig

import (
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Payload holds the JSON-persisted SSH host configuration fields shared across
// Worker SQLite storage (ssh_hosts.config_payload) and CLI local storage.
type Payload struct {
	Target             string   `json:"target"`
	DisplayName        string   `json:"display_name,omitempty"`
	User               string   `json:"user,omitempty"`
	Port               int32    `json:"port,omitempty"`
	IdentityFile       string   `json:"identity_file,omitempty"`
	ProxyJump          string   `json:"proxy_jump,omitempty"`
	RemoteDataDir      string   `json:"remote_data_dir,omitempty"`
	ForwardAgent       bool     `json:"forward_agent,omitempty"`
	ExtraSshOptions    []string `json:"extra_ssh_options,omitempty"`
	NonInteractiveOnly bool     `json:"non_interactive_only,omitempty"`
}

// FromProto converts a protobuf SshHostConfig into its persisted Payload.
func FromProto(cfg *leapmuxv1.SshHostConfig) Payload {
	return Payload{
		Target:             cfg.GetTarget(),
		DisplayName:        cfg.GetDisplayName(),
		User:               cfg.GetUser(),
		Port:               cfg.GetPort(),
		IdentityFile:       cfg.GetIdentityFile(),
		ProxyJump:          cfg.GetProxyJump(),
		RemoteDataDir:      cfg.GetRemoteDataDir(),
		ForwardAgent:       cfg.GetForwardAgent(),
		ExtraSshOptions:    slices.Clone(cfg.GetExtraSshOptions()),
		NonInteractiveOnly: cfg.GetNonInteractiveOnly(),
	}
}

// ToProto combines the persisted Payload with the separately stored enum and
// auto-connect fields to build a protobuf SshHostConfig. Unspecified enum
// values default to AUTO.
func (p Payload) ToProto(binarySource leapmuxv1.SshBinarySource, transportMode leapmuxv1.SshTransportMode, autoConnect bool) *leapmuxv1.SshHostConfig {
	if binarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		binarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	}
	if transportMode == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED {
		transportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO
	}
	return &leapmuxv1.SshHostConfig{
		Target:             p.Target,
		DisplayName:        p.DisplayName,
		User:               p.User,
		Port:               p.Port,
		IdentityFile:       p.IdentityFile,
		ProxyJump:          p.ProxyJump,
		RemoteDataDir:      p.RemoteDataDir,
		BinarySource:       binarySource,
		TransportMode:      transportMode,
		AutoConnect:        autoConnect,
		ForwardAgent:       p.ForwardAgent,
		ExtraSshOptions:    slices.Clone(p.ExtraSshOptions),
		NonInteractiveOnly: p.NonInteractiveOnly,
	}
}
