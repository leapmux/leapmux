package sshconfig

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestPayloadRoundTripAndCloneIsolation(t *testing.T) {
	t.Parallel()

	src := &leapmuxv1.SshHostConfig{
		Target:          "devbox",
		DisplayName:     "Dev Box",
		User:            "alice",
		Port:            2222,
		IdentityFile:    "~/.ssh/id_ed25519",
		ProxyJump:       "bastion",
		RemoteDataDir:   "/var/lib/leapmux",
		BinarySource:    leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD,
		TransportMode:   leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		AutoConnect:     true,
		ForwardAgent:    true,
		ExtraSshOptions: []string{"ServerAliveInterval=30", "Compression=yes"},
	}

	payload := FromProto(src)
	src.ExtraSshOptions[0] = "Mutated=1"
	assert.Equal(t, []string{"ServerAliveInterval=30", "Compression=yes"}, payload.ExtraSshOptions)

	raw, err := json.Marshal(payload)
	require.NoError(t, err)

	var decoded Payload
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, payload, decoded)

	out := decoded.ToProto(
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		true,
	)
	decoded.ExtraSshOptions[1] = "Mutated=2"
	assert.Equal(t, "devbox", out.GetTarget())
	assert.Equal(t, "Dev Box", out.GetDisplayName())
	assert.Equal(t, "alice", out.GetUser())
	assert.Equal(t, int32(2222), out.GetPort())
	assert.Equal(t, "~/.ssh/id_ed25519", out.GetIdentityFile())
	assert.Equal(t, "bastion", out.GetProxyJump())
	assert.Equal(t, "/var/lib/leapmux", out.GetRemoteDataDir())
	assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD, out.GetBinarySource())
	assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE, out.GetTransportMode())
	assert.True(t, out.GetAutoConnect())
	assert.True(t, out.GetForwardAgent())
	assert.Equal(t, []string{"ServerAliveInterval=30", "Compression=yes"}, out.GetExtraSshOptions())
}

func TestPayloadToProtoDefaultsUnspecifiedEnumsAndHandlesNil(t *testing.T) {
	t.Parallel()

	p := FromProto(nil)
	assert.Equal(t, Payload{}, p)

	out := p.ToProto(
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED,
		false,
	)
	assert.Equal(t, leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO, out.GetBinarySource())
	assert.Equal(t, leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO, out.GetTransportMode())
	assert.False(t, out.GetAutoConnect())
}

func TestPayloadNonInteractiveOnlyRoundTrip(t *testing.T) {
	t.Parallel()

	cfg := &leapmuxv1.SshHostConfig{
		Target:             "batchbox",
		NonInteractiveOnly: true,
	}
	payload := FromProto(cfg)
	assert.True(t, payload.NonInteractiveOnly)

	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"non_interactive_only":true`)

	var decoded Payload
	require.NoError(t, json.Unmarshal(raw, &decoded))
	out := decoded.ToProto(
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		false,
	)
	assert.True(t, out.GetNonInteractiveOnly())

	// Legacy JSON without non_interactive_only decodes cleanly as false.
	var legacy Payload
	require.NoError(t, json.Unmarshal([]byte(`{"target":"legacybox"}`), &legacy))
	assert.False(t, legacy.NonInteractiveOnly)
	assert.False(t, legacy.ToProto(0, 0, false).GetNonInteractiveOnly())
}
