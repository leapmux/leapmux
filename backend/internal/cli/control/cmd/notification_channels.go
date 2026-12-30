package cmd

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

func newNotificationPushCommand() *cobra.Command {
	return cli.Group("push", "List, test, and remove Web Push subscriptions on a Worker",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List Web Push subscriptions registered on a Worker",
			Examples: []cli.Example{
				{Command: "leapmux notification push list --worker name:mac-studio"},
			},
			Flags: addWorkerFlag,
			Run:   runNotificationPushList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "test <subscription>",
			Short:   "Send a test Web Push alert to a registered subscription",
			Mutates: true,
			Args: map[string]string{
				"subscription": "The Web Push subscription ID, or a unique prefix of at least 4 characters.",
			},
			Examples: []cli.Example{
				{Command: "leapmux notification push test sub-1234 --worker name:mac-studio"},
			},
			Flags: addWorkerFlag,
			Run:   runNotificationPushTest,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "remove <subscription>",
			Aliases:     []string{"rm", "delete"},
			Short:       "Remove a Web Push subscription from a Worker",
			Mutates:     true,
			Destructive: true,
			Args: map[string]string{
				"subscription": "The Web Push subscription ID, or a unique prefix of at least 4 characters.",
			},
			Examples: []cli.Example{
				{Command: "leapmux notification push remove sub-1234 --worker name:mac-studio"},
			},
			Flags: addWorkerFlag,
			Run:   runNotificationPushRemove,
		}),
	)
}

func newNotificationChannelCommand() *cobra.Command {
	return cli.Group("channel", "Manage account-wide Slack, Discord, and Telegram notification channels",
		cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List account-wide messaging notification channels",
			Examples: []cli.Example{
				{Command: "leapmux notification channel list"},
			},
			Flags: addWorkerFlag,
			Run:   runNotificationChannelList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create",
			Aliases: []string{"new"},
			Short:   "Create an account-wide Slack, Discord, or Telegram notification channel",
			Mutates: true,
			Examples: []cli.Example{
				{Comment: "Create a Telegram channel.", Command: `leapmux notification channel create --platform telegram --name "Ops Bot" --target 84729103 --bot-token "$TELEGRAM_BOT_TOKEN" --allowed-user 42`},
				{Comment: "Create a Slack Socket Mode channel.", Command: `leapmux notification channel create --platform slack --name "#agent-alerts" --target C08AGENT --bot-token "$SLACK_BOT_TOKEN" --app-token "$SLACK_APP_TOKEN" --allowed-user U01TRUSTIN`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("platform", "", "messaging platform: slack, discord, or telegram (required)")
				fs.String("name", "", "display name for this channel (required)")
				fs.String("target", "", "the Slack channel ID, Discord channel ID, or Telegram chat ID (required)")
				fs.String("bot-token", "", `bot token ("-" reads from standard input; required)`)
				fs.String("app-token", "", `the Slack app-level token xapp-... ("-" reads from standard input; required for Slack)`)
				fs.StringArray("allowed-user", nil, "external user ID allowed to answer prompts (repeatable or comma-separated)")
				fs.String("preferred-worker", "", "preferred online Worker to hold the inbound listener (default: automatic)")
				fs.Bool("enabled", true, "enable this channel immediately")
				fs.Bool("prompts", true, "send alerts for agent prompts and questions")
				fs.Bool("automation-failures", true, "send alerts for Automation failures")
				fs.Bool("notify", true, "send alerts for leapmux notify commands")
				fs.Bool("turn-errors", true, "send alerts for agent turn errors")
				fs.Bool("command-preview", false, "include command previews in prompt alerts")
				addWorkerFlag(fs)
				for _, name := range []string{"platform", "name", "target", "enabled", "preferred-worker"} {
					cli.SetFlagGroup(fs, name, "Channel")
				}
				for _, name := range []string{"bot-token", "app-token", "allowed-user"} {
					cli.SetFlagGroup(fs, name, "Credentials & Access")
				}
				for _, name := range []string{"prompts", "automation-failures", "notify", "turn-errors", "command-preview"} {
					cli.SetFlagGroup(fs, name, "Routing")
				}
			},
			Run: runNotificationChannelCreate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "update <channel>",
			Short:   "Update an account-wide messaging notification channel",
			Mutates: true,
			Args: map[string]string{
				"channel": "The channel ID, unique prefix, or display name.",
			},
			Examples: []cli.Example{
				{Command: `leapmux notification channel update "#agent-alerts" --preferred-worker name:mac-studio`},
				{Command: `leapmux notification channel update "Ops Bot" --enabled=false`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("name", "", "new display name")
				fs.String("target", "", "new target channel or chat ID")
				fs.String("bot-token", "", `new bot token ("-" reads from standard input; omit to keep existing)`)
				fs.String("app-token", "", `new Slack app-level token ("-" reads from standard input; omit to keep existing)`)
				fs.StringArray("allowed-user", nil, "replace allowed external user IDs (repeatable or comma-separated)")
				fs.Bool("clear-allowed-users", false, "remove all allowed external user IDs (disables action buttons)")
				fs.String("preferred-worker", "", `preferred online Worker ("auto" or "" clears preference)`)
				fs.Bool("enabled", true, "enable or disable this channel")
				fs.Bool("prompts", true, "send alerts for agent prompts and questions")
				fs.Bool("automation-failures", true, "send alerts for Automation failures")
				fs.Bool("notify", true, "send alerts for leapmux notify commands")
				fs.Bool("turn-errors", true, "send alerts for agent turn errors")
				fs.Bool("command-preview", false, "include command previews in prompt alerts")
				addWorkerFlag(fs)
				for _, name := range []string{"name", "target", "enabled", "preferred-worker"} {
					cli.SetFlagGroup(fs, name, "Channel")
				}
				for _, name := range []string{"bot-token", "app-token", "allowed-user", "clear-allowed-users"} {
					cli.SetFlagGroup(fs, name, "Credentials & Access")
				}
				for _, name := range []string{"prompts", "automation-failures", "notify", "turn-errors", "command-preview"} {
					cli.SetFlagGroup(fs, name, "Routing")
				}
			},
			Run: runNotificationChannelUpdate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "test <channel>",
			Short:   "Send a test message to a messaging notification channel",
			Mutates: true,
			Args: map[string]string{
				"channel": "The channel ID, unique prefix, or display name.",
			},
			Examples: []cli.Example{
				{Command: `leapmux notification channel test "#agent-alerts"`},
			},
			Flags: addWorkerFlag,
			Run:   runNotificationChannelTest,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "delete <channel>",
			Aliases:     []string{"rm"},
			Short:       "Delete an account-wide messaging notification channel",
			Mutates:     true,
			Destructive: true,
			Args: map[string]string{
				"channel": "The channel ID, unique prefix, or display name.",
			},
			Examples: []cli.Example{
				{Command: `leapmux notification channel delete "#agent-alerts"`},
			},
			Flags: addWorkerFlag,
			Run:   runNotificationChannelDelete,
		}),
	)
}

type webPushSubscriptionRow struct {
	ID        string `json:"id" table:"ID,short"`
	Label     string `json:"label" table:"LABEL"`
	UserAgent string `json:"user_agent,omitempty"`
	LastSent  string `json:"last_sent_at,omitempty" table:"LAST SENT"`
	LastError string `json:"last_error,omitempty" table:"LAST ERROR"`
}

func webPushSubscriptionRowOf(sub *v1.WebPushSubscription) webPushSubscriptionRow {
	row := webPushSubscriptionRow{
		ID:        sub.GetId(),
		Label:     sub.GetLabel(),
		UserAgent: sub.GetUserAgent(),
		LastError: sub.GetLastError(),
	}
	if ts := sub.GetLastSentAt(); ts != nil && ts.IsValid() {
		row.LastSent = ts.AsTime().UTC().Format(time.RFC3339)
	}
	return row
}

type webPushSubscriptionListResult struct {
	WorkerID      string                   `json:"worker_id"`
	Subscriptions []webPushSubscriptionRow `json:"subscriptions"`
}

func (r webPushSubscriptionListResult) QuietLines() []string {
	ids := make([]string, 0, len(r.Subscriptions))
	for _, s := range r.Subscriptions {
		ids = append(ids, s.ID)
	}
	return ids
}

type webPushSubscriptionActionResult struct {
	ID       string `json:"id"`
	WorkerID string `json:"worker_id"`
	Status   string `json:"status"`
}

func (r webPushSubscriptionActionResult) QuietLines() []string { return []string{r.ID} }

func resolveWebPushSubscriptionID(ctx context.Context, w workerCall, raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return "", cli.Usagef("give a Web Push subscription ID")
	}
	if resolve.IsGeneratedID(ref) {
		return ref, nil
	}
	var listed v1.ListWebPushSubscriptionsResponse
	if err := w.Call(ctx, leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, &v1.ListWebPushSubscriptionsRequest{}, &listed); err != nil {
		return "", err
	}
	matched, ambiguous, ok := lookupByIDPrefixMin(listed.GetSubscriptions(), ref, resolve.MinPrefixLength, (*v1.WebPushSubscription).GetId)
	if ok {
		return matched.GetId(), nil
	}
	if len(ambiguous) == 0 {
		return "", cli.Newf(cli.CodeNotFound, "no Web Push subscription matches %q", raw)
	}
	return "", cli.Newf(cli.CodeAmbiguousTarget, "%d Web Push subscriptions match %q", len(ambiguous), ref)
}

func runNotificationPushList(inv *cli.Invocation) (any, error) {
	var resp v1.ListWebPushSubscriptionsResponse
	workerID, err := callOnWorkerWithID(inv, leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, &v1.ListWebPushSubscriptionsRequest{}, &resp)
	if err != nil {
		return nil, err
	}
	rows := make([]webPushSubscriptionRow, 0, len(resp.GetSubscriptions()))
	for _, sub := range resp.GetSubscriptions() {
		rows = append(rows, webPushSubscriptionRowOf(sub))
	}
	return webPushSubscriptionListResult{WorkerID: workerID, Subscriptions: rows}, nil
}

func runNotificationPushTest(inv *cli.Invocation) (any, error) {
	s, workerID, err := openWorkerSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var subID string
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var err error
		subID, err = resolveWebPushSubscriptionID(s.ctx, w, inv.Arg("subscription"))
		if err != nil {
			return err
		}
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure,
			&v1.TestWebPushSubscriptionRequest{SubscriptionId: subID}, &v1.TestWebPushSubscriptionResponse{})
	})
	if err != nil {
		return nil, err
	}
	return webPushSubscriptionActionResult{ID: subID, WorkerID: workerID, Status: "sent"}, nil
}

func runNotificationPushRemove(inv *cli.Invocation) (any, error) {
	s, workerID, err := openWorkerSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var subID string
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var err error
		subID, err = resolveWebPushSubscriptionID(s.ctx, w, inv.Arg("subscription"))
		if err != nil {
			return err
		}
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure,
			&v1.DeleteWebPushSubscriptionRequest{SubscriptionId: subID}, &v1.DeleteWebPushSubscriptionResponse{})
	})
	if err != nil {
		return nil, err
	}
	return webPushSubscriptionActionResult{ID: subID, WorkerID: workerID, Status: "removed"}, nil
}

type messagingChannelRow struct {
	ID                     string   `json:"id" table:"ID,short"`
	Platform               string   `json:"platform" table:"PLATFORM"`
	Name                   string   `json:"name" table:"NAME"`
	Enabled                bool     `json:"enabled"`
	Status                 string   `json:"status" table:"STATUS"`
	Target                 string   `json:"target_channel_id" table:"TARGET"`
	ActiveListenerWorkerID string   `json:"active_listener_worker_id,omitempty" table:"LISTENER,short"`
	PreferredWorkerID      string   `json:"preferred_worker_id,omitempty"`
	AllowedUserIDs         []string `json:"allowed_user_ids,omitempty"`
	HasBotToken            bool     `json:"has_bot_token"`
	HasAppToken            bool     `json:"has_app_token,omitempty"`
	LastError              string   `json:"last_error,omitempty"`
	ConfigChangeID         string   `json:"config_change_id,omitempty"`
}

func (r messagingChannelRow) QuietLines() []string { return []string{r.ID} }

type messagingChannelListResult struct {
	Channels []messagingChannelRow `json:"channels"`
}

func (r messagingChannelListResult) QuietLines() []string {
	ids := make([]string, 0, len(r.Channels))
	for _, ch := range r.Channels {
		ids = append(ids, ch.ID)
	}
	return ids
}

type messagingChannelActionResult struct {
	ID       string `json:"id"`
	Platform string `json:"platform,omitempty"`
	Name     string `json:"name,omitempty"`
	Status   string `json:"status"`
}

func (r messagingChannelActionResult) QuietLines() []string { return []string{r.ID} }

func messagingPlatformName(kind v1.MessagingChannelKind) string {
	switch kind {
	case v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK:
		return "slack"
	case v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_DISCORD:
		return "discord"
	case v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM:
		return "telegram"
	default:
		return "unknown"
	}
}

func parseMessagingPlatform(raw string) (v1.MessagingChannelKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "slack":
		return v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK, nil
	case "discord":
		return v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_DISCORD, nil
	case "telegram":
		return v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM, nil
	default:
		return v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_UNSPECIFIED, cli.Usagef(`--platform must be "slack", "discord", or "telegram"`)
	}
}

func messagingStatusName(status v1.MessagingChannelStatus) string {
	switch status {
	case v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_DISABLED:
		return "disabled"
	case v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_STANDBY:
		return "standby"
	case v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTING:
		return "connecting"
	case v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_CONNECTED:
		return "connected"
	case v1.MessagingChannelStatus_MESSAGING_CHANNEL_STATUS_ERROR:
		return "error"
	default:
		return "unknown"
	}
}

func messagingChannelRowOf(ch *v1.MessagingChannel) messagingChannelRow {
	return messagingChannelRow{
		ID:                     ch.GetId(),
		Platform:               messagingPlatformName(ch.GetKind()),
		Name:                   ch.GetDisplayName(),
		Enabled:                ch.GetEnabled(),
		Status:                 messagingStatusName(ch.GetStatus()),
		Target:                 ch.GetTargetChannelId(),
		ActiveListenerWorkerID: ch.GetActiveListenerWorkerId(),
		PreferredWorkerID:      ch.GetPreferredWorkerId(),
		AllowedUserIDs:         ch.GetAllowedUserIds(),
		HasBotToken:            ch.GetHasBotToken(),
		HasAppToken:            ch.GetHasAppToken(),
		LastError:              ch.GetLastError(),
		ConfigChangeID:         ch.GetConfigChangeId(),
	}
}

func openNotificationChannelSession(inv *cli.Invocation) (*session, string, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, "", err
	}
	if s.hasActiveWorkerFilter() {
		workerID, err := s.workerScope()
		if err != nil {
			s.Close()
			return nil, "", err
		}
		return s, workerID, nil
	}
	workers, err := listAllWorkers(s.ctx, s.c)
	if err != nil {
		s.Close()
		return nil, "", err
	}
	var online []string
	for _, w := range workers {
		if w.GetOnline() {
			online = append(online, w.GetId())
		}
	}
	if len(online) == 0 {
		s.Close()
		return nil, "", cli.Newf(cli.CodeUnavailable, "no online Worker is available to manage notification channels")
	}
	slices.Sort(online)
	return s, online[0], nil
}

func resolveChannelRef(channels []*v1.MessagingChannel, raw string) (*v1.MessagingChannel, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" {
		return nil, cli.Usagef("give a messaging channel ID or display name")
	}
	for _, ch := range channels {
		if ch.GetId() == ref {
			return ch, nil
		}
	}
	var byName []*v1.MessagingChannel
	for _, ch := range channels {
		if ch.GetDisplayName() == ref {
			byName = append(byName, ch)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		return nil, cli.Newf(cli.CodeAmbiguousTarget, "%d messaging channels are named %q; pass the channel ID", len(byName), ref)
	}
	matched, ambiguous, ok := lookupByIDPrefixMin(channels, ref, resolve.MinPrefixLength, (*v1.MessagingChannel).GetId)
	if ok {
		return matched, nil
	}
	if len(ambiguous) > 0 {
		slices.SortFunc(ambiguous, func(a, b *v1.MessagingChannel) int { return cmp.Compare(a.GetId(), b.GetId()) })
		return nil, cli.Newf(cli.CodeAmbiguousTarget, "%d messaging channels match %q", len(ambiguous), ref)
	}
	return nil, cli.Newf(cli.CodeNotFound, "no messaging channel matches %q", raw)
}

func readTokenFlagValue(inv *cli.Invocation, name string, stdinUsed *bool) (string, error) {
	if !inv.Changed(name) {
		return "", nil
	}
	value := stringFlag(inv, name)
	if value != "-" {
		return strings.TrimSpace(value), nil
	}
	if *stdinUsed {
		return "", cli.Usagef("only one token flag may read from standard input")
	}
	*stdinUsed = true
	data, err := io.ReadAll(io.LimitReader(inv.Stdin, 4096))
	if err != nil {
		return "", cli.Newf(cli.CodeInternal, "read %s from standard input: %v", name, err)
	}
	return strings.TrimSpace(string(data)), nil
}

func parseAllowedUserFlags(values []string) []string {
	var out []string
	for _, raw := range values {
		for part := range strings.SplitSeq(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func resolvePreferredWorkerFlag(s *session, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") || strings.EqualFold(trimmed, "automatic") {
		return "", nil
	}
	worker, err := s.resolveOne(resolve.KindWorker, trimmed)
	if err != nil {
		return "", err
	}
	return worker.ID, nil
}

func runNotificationChannelList(inv *cli.Invocation) (any, error) {
	s, workerID, err := openNotificationChannelSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var resp v1.ListMessagingChannelsResponse
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &v1.ListMessagingChannelsRequest{}, &resp)
	})
	if err != nil {
		return nil, err
	}
	rows := make([]messagingChannelRow, 0, len(resp.GetChannels()))
	for _, ch := range resp.GetChannels() {
		rows = append(rows, messagingChannelRowOf(ch))
	}
	return messagingChannelListResult{Channels: rows}, nil
}

func runNotificationChannelCreate(inv *cli.Invocation) (any, error) {
	kind, err := parseMessagingPlatform(stringFlag(inv, "platform"))
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(stringFlag(inv, "name"))
	if name == "" {
		return nil, cli.Usagef("--name is required")
	}
	target := strings.TrimSpace(stringFlag(inv, "target"))
	if target == "" {
		return nil, cli.Usagef("--target is required")
	}
	var stdinUsed bool
	botToken, err := readTokenFlagValue(inv, "bot-token", &stdinUsed)
	if err != nil {
		return nil, err
	}
	if botToken == "" {
		return nil, cli.Usagef("--bot-token is required")
	}
	appToken, err := readTokenFlagValue(inv, "app-token", &stdinUsed)
	if err != nil {
		return nil, err
	}
	if kind == v1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_SLACK && appToken == "" {
		return nil, cli.Usagef("Slack channels require --app-token")
	}

	s, workerID, err := openNotificationChannelSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	preferredWorkerID := ""
	if inv.Changed("preferred-worker") {
		preferredWorkerID, err = resolvePreferredWorkerFlag(s, stringFlag(inv, "preferred-worker"))
		if err != nil {
			return nil, err
		}
	}

	req := &v1.CreateMessagingChannelRequest{
		Kind: kind,
		Settings: &v1.MessagingChannelSettings{
			DisplayName:       name,
			Enabled:           boolFlag(inv, "enabled"),
			TargetChannelId:   target,
			AllowedUserIds:    parseAllowedUserFlags(inv.StringArray("allowed-user")),
			PreferredWorkerId: preferredWorkerID,
			BotToken:          botToken,
			AppToken:          appToken,
			Routing: &v1.MessagingChannelRouting{
				AgentPrompts:          boolFlag(inv, "prompts"),
				AutomationFailures:    boolFlag(inv, "automation-failures"),
				NotifyCommands:        boolFlag(inv, "notify"),
				TurnErrors:            boolFlag(inv, "turn-errors"),
				IncludeCommandPreview: boolFlag(inv, "command-preview"),
			},
		},
	}
	var resp v1.CreateMessagingChannelResponse
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, req, &resp)
	})
	if err != nil {
		return nil, err
	}
	return messagingChannelRowOf(resp.GetChannel()), nil
}

func runNotificationChannelUpdate(inv *cli.Invocation) (any, error) {
	if inv.Changed("allowed-user") && boolFlag(inv, "clear-allowed-users") {
		return nil, cli.Usagef("pass either --allowed-user or --clear-allowed-users, not both")
	}
	var stdinUsed bool
	botToken, err := readTokenFlagValue(inv, "bot-token", &stdinUsed)
	if err != nil {
		return nil, err
	}
	appToken, err := readTokenFlagValue(inv, "app-token", &stdinUsed)
	if err != nil {
		return nil, err
	}

	s, workerID, err := openNotificationChannelSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	var preferredWorkerOverride string
	if inv.Changed("preferred-worker") {
		preferredWorkerOverride, err = resolvePreferredWorkerFlag(s, stringFlag(inv, "preferred-worker"))
		if err != nil {
			return nil, err
		}
	}

	var resp v1.UpdateMessagingChannelResponse
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var listed v1.ListMessagingChannelsResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &v1.ListMessagingChannelsRequest{}, &listed); err != nil {
			return err
		}
		existing, err := resolveChannelRef(listed.GetChannels(), inv.Arg("channel"))
		if err != nil {
			return err
		}
		routing := &v1.MessagingChannelRouting{
			AgentPrompts:          existing.GetRouting().GetAgentPrompts(),
			AutomationFailures:    existing.GetRouting().GetAutomationFailures(),
			NotifyCommands:        existing.GetRouting().GetNotifyCommands(),
			TurnErrors:            existing.GetRouting().GetTurnErrors(),
			IncludeCommandPreview: existing.GetRouting().GetIncludeCommandPreview(),
		}
		if inv.Changed("prompts") {
			routing.AgentPrompts = boolFlag(inv, "prompts")
		}
		if inv.Changed("automation-failures") {
			routing.AutomationFailures = boolFlag(inv, "automation-failures")
		}
		if inv.Changed("notify") {
			routing.NotifyCommands = boolFlag(inv, "notify")
		}
		if inv.Changed("turn-errors") {
			routing.TurnErrors = boolFlag(inv, "turn-errors")
		}
		if inv.Changed("command-preview") {
			routing.IncludeCommandPreview = boolFlag(inv, "command-preview")
		}

		settings := &v1.MessagingChannelSettings{
			DisplayName:       existing.GetDisplayName(),
			Enabled:           existing.GetEnabled(),
			TargetChannelId:   existing.GetTargetChannelId(),
			AllowedUserIds:    existing.GetAllowedUserIds(),
			PreferredWorkerId: existing.GetPreferredWorkerId(),
			Routing:           routing,
			BotToken:          botToken,
			AppToken:          appToken,
		}
		if inv.Changed("name") {
			settings.DisplayName = strings.TrimSpace(stringFlag(inv, "name"))
		}
		if inv.Changed("enabled") {
			settings.Enabled = boolFlag(inv, "enabled")
		}
		if inv.Changed("target") {
			settings.TargetChannelId = strings.TrimSpace(stringFlag(inv, "target"))
		}
		if inv.Changed("allowed-user") {
			settings.AllowedUserIds = parseAllowedUserFlags(inv.StringArray("allowed-user"))
		} else if boolFlag(inv, "clear-allowed-users") {
			settings.AllowedUserIds = nil
		}
		if inv.Changed("preferred-worker") {
			settings.PreferredWorkerId = preferredWorkerOverride
		}
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, &v1.UpdateMessagingChannelRequest{
			ChannelId:        existing.GetId(),
			ExpectedChangeId: existing.GetConfigChangeId(),
			Settings:         settings,
		}, &resp)
	})
	if err != nil {
		return nil, err
	}
	return messagingChannelRowOf(resp.GetChannel()), nil
}

func runNotificationChannelTest(inv *cli.Invocation) (any, error) {
	s, workerID, err := openNotificationChannelSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var target *v1.MessagingChannel
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var listed v1.ListMessagingChannelsResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &v1.ListMessagingChannelsRequest{}, &listed); err != nil {
			return err
		}
		var err error
		target, err = resolveChannelRef(listed.GetChannels(), inv.Arg("channel"))
		if err != nil {
			return err
		}
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure,
			&v1.TestMessagingChannelRequest{ChannelId: target.GetId()}, &v1.TestMessagingChannelResponse{})
	})
	if err != nil {
		return nil, err
	}
	return messagingChannelActionResult{
		ID:       target.GetId(),
		Platform: messagingPlatformName(target.GetKind()),
		Name:     target.GetDisplayName(),
		Status:   "sent",
	}, nil
}

func runNotificationChannelDelete(inv *cli.Invocation) (any, error) {
	s, workerID, err := openNotificationChannelSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var target *v1.MessagingChannel
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var listed v1.ListMessagingChannelsResponse
		if err := w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, &v1.ListMessagingChannelsRequest{}, &listed); err != nil {
			return err
		}
		var err error
		target, err = resolveChannelRef(listed.GetChannels(), inv.Arg("channel"))
		if err != nil {
			return err
		}
		return w.Call(s.ctx, leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure,
			&v1.DeleteMessagingChannelRequest{ChannelId: target.GetId(), ExpectedChangeId: target.GetConfigChangeId()}, &v1.DeleteMessagingChannelResponse{})
	})
	if err != nil {
		return nil, err
	}
	return messagingChannelActionResult{
		ID:       target.GetId(),
		Platform: messagingPlatformName(target.GetKind()),
		Name:     target.GetDisplayName(),
		Status:   "deleted",
	}, nil
}
