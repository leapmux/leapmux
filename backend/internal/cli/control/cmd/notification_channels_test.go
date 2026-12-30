package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestNotificationChannelParsePlatformAndAllowedUsers(t *testing.T) {
	t.Parallel()
	kind, err := parseMessagingPlatform("SLACK")
	require.NoError(t, err)
	assert.Equal(t, v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK, kind)

	kind, err = parseMessagingPlatform("discord")
	require.NoError(t, err)
	assert.Equal(t, v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_DISCORD, kind)

	kind, err = parseMessagingPlatform("Telegram")
	require.NoError(t, err)
	assert.Equal(t, v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM, kind)

	_, err = parseMessagingPlatform("irc")
	require.Error(t, err)

	assert.Equal(t, []string{"U01", "U02", "U03"}, parseAllowedUserFlags([]string{"U01, U02", " ", "U03"}))
}

func TestNotificationChannelResolveRef(t *testing.T) {
	t.Parallel()
	slack := &v1.MessagingChannel{Id: "chan-slack-1111", DisplayName: "#agent-alerts"}
	tg := &v1.MessagingChannel{Id: "chan-tg-2222", DisplayName: "Ops Bot"}
	channels := []*v1.MessagingChannel{slack, tg}

	got, err := resolveChannelRef(channels, "chan-slack-1111")
	require.NoError(t, err)
	assert.Same(t, slack, got)

	got, err = resolveChannelRef(channels, "#agent-alerts")
	require.NoError(t, err)
	assert.Same(t, slack, got)

	got, err = resolveChannelRef(channels, "chan-tg")
	require.NoError(t, err)
	assert.Same(t, tg, got)

	_, err = resolveChannelRef(channels, "chan-")
	require.Error(t, err)

	_, err = resolveChannelRef(channels, "missing")
	require.Error(t, err)

	_, err = resolveChannelRef(channels, "")
	require.Error(t, err)
}

func TestNotificationCommandExposesPushAndChannelSubgroups(t *testing.T) {
	t.Parallel()
	root := newNotificationCommand()
	push, _, err := root.Find([]string{"push"})
	require.NoError(t, err)
	require.Equal(t, "push", push.Name())
	for _, leaf := range []string{"list", "test", "remove"} {
		cmd, _, findErr := push.Find([]string{leaf})
		require.NoError(t, findErr)
		assert.Equal(t, leaf, cmd.Name())
	}

	ch, _, err := root.Find([]string{"channel"})
	require.NoError(t, err)
	require.Equal(t, "channel", ch.Name())
	for _, leaf := range []string{"list", "create", "update", "test", "delete"} {
		cmd, _, findErr := ch.Find([]string{leaf})
		require.NoError(t, findErr)
		assert.Equal(t, leaf, cmd.Name())
	}
}
