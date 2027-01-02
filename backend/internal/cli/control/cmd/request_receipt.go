package cmd

import (
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/inputwait"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// retryStage identifies where in a mutating command's lifecycle a failure
// happened, so the CLI can classify whether the server may have applied it.
type retryStage int

const (
	retryStageBeforeSend retryStage = iota
	retryStageDuringSend
	retryStageDuringWait
)

const (
	dispositionNotSent        = "not_sent"
	dispositionInProgress     = "in_progress"
	dispositionOutcomeUnknown = "outcome_unknown"
)

type retryReceipt struct {
	RequestID      string
	Explicit       bool
	CreatedAgentID string
	QueryCommand   string
	RetryCommand   string
	// DisableUnchangedRetry marks a call whose original arguments may target
	// a different object after it reaches the server.
	DisableUnchangedRetry bool
}

// ensureRequestID returns the caller's trimmed --request-id when provided, or
// generates a fresh ID when omitted so every retryable command carries a
// durable receipt. An explicit flag with no non-whitespace text fails, because
// an unset variable in a script would otherwise turn retry protection off. The
// second return value reports whether the caller passed --request-id explicitly.
func ensureRequestID(inv *cli.Invocation) (requestID string, explicit bool, err error) {
	if !inv.Changed(requestIDFlag) {
		return id.Generate(), false, nil
	}
	value := strings.TrimSpace(stringFlag(inv, requestIDFlag))
	if value == "" {
		return "", true, cli.Usagef("--%s is empty", requestIDFlag)
	}
	return value, true, nil
}

// classifyRetryDisposition maps (error, stage) to one of Orca-style recovery
// dispositions: not_sent, in_progress, or outcome_unknown.
func classifyRetryDisposition(err error, stage retryStage) string {
	if _, ok := errors.AsType[*unknownInputDeliveryError](err); ok {
		return dispositionOutcomeUnknown
	}
	return classifyRetryDispositionForCode(cli.FromError(err).Code, stage)
}

func classifyRetryDispositionForCode(code cli.Code, stage retryStage) string {
	switch stage {
	case retryStageBeforeSend:
		return dispositionNotSent
	case retryStageDuringWait:
		return dispositionInProgress
	case retryStageDuringSend:
		switch code {
		case cli.CodeUsage, cli.CodeInvalidArgument, cli.CodeNotLoggedIn, cli.CodePermissionDenied,
			cli.CodeNotFound, cli.CodeAmbiguousTarget, cli.CodeSelfTargetRefused, cli.CodeTabBusyRefused,
			cli.CodeAgentWaiting, cli.CodeVersionMismatch:
			return dispositionNotSent
		default:
			return dispositionOutcomeUnknown
		}
	default:
		return dispositionOutcomeUnknown
	}
}

// retryReceiptError describes how a failed mutation can be retried.
// It preserves the underlying Connect error and attaches each hint once.
type retryReceiptError struct {
	err                   error
	receipt               *cli.RetryReceipt
	hints                 []string
	disableUnchangedRetry bool
}

var (
	_ cli.Classifier   = (*retryReceiptError)(nil)
	_ cli.HintProvider = (*retryReceiptError)(nil)
)

func (e *retryReceiptError) Error() string      { return e.err.Error() }
func (e *retryReceiptError) Unwrap() error      { return e.err }
func (e *retryReceiptError) CLIHints() []string { return e.hints }

func (e *retryReceiptError) CLIError() *cli.Error {
	base := cli.FromError(e.err)
	// cli.FromError(e.err) already ran attachProvidedHints on e.err, and the
	// outer cli.FromError(e) call runs attachProvidedHints on e (which unwraps
	// to e.err) right after CLIError returns. Strip the trailing HintProvider
	// hints that cli.FromError(e.err) appended so each hint prints once.
	innerHints := collectProvidedHints(e.err)
	clone := *base
	if n := len(innerHints); n > 0 && len(base.Hints) >= n && slices.Equal(base.Hints[len(base.Hints)-n:], innerHints) {
		clone.Hints = append([]string(nil), base.Hints[:len(base.Hints)-n]...)
	} else {
		clone.Hints = append([]string(nil), base.Hints...)
	}
	if e.receipt != nil {
		clone.Receipt = e.receipt
	}
	if e.disableUnchangedRetry {
		return clone.WithRetryDisabled()
	}
	return &clone
}

func collectProvidedHints(err error) []string {
	if err == nil {
		return nil
	}
	var out []string
	if hp, ok := err.(cli.HintProvider); ok {
		out = append(out, hp.CLIHints()...)
	}
	switch u := err.(type) { //nolint:errorlint // Walks the tree one level at a time: errors.As would skip the levels between.
	case interface{ Unwrap() error }:
		out = append(out, collectProvidedHints(u.Unwrap())...)
	case interface{ Unwrap() []error }:
		for _, child := range u.Unwrap() {
			out = append(out, collectProvidedHints(child)...)
		}
	}
	return out
}

// wrapRetryReceipt attaches a structured cli.RetryReceipt and actionable hints
// to err when requestID is present. Conflict errors during send keep their
// dedicated request-id conflict hint; ExitStatus values pass through unwrapped.
func wrapRetryReceipt(err error, stage retryStage, r retryReceipt) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*cli.ExitStatus](err); ok {
		return err
	}
	if r.RequestID == "" {
		if r.DisableUnchangedRetry && classifyRetryDisposition(err, stage) != dispositionNotSent {
			return &retryReceiptError{err: err, disableUnchangedRetry: true}
		}
		return err
	}
	failure := cli.FromError(err)
	code := failure.Code
	if stage == retryStageDuringSend && failure.Message == inputwait.RunEndedText {
		// The Worker queued nothing, and no retry and no other request ID helps.
		return err
	}
	if code == cli.CodeConflict && stage == retryStageDuringSend {
		if r.Explicit {
			return withRequestIDHint(err, r.RequestID)
		}
		if r.CreatedAgentID == "" {
			return err
		}
	}
	disp := classifyRetryDisposition(err, stage)
	if r.CreatedAgentID != "" && disp == dispositionNotSent {
		// An earlier step already created the agent tab, so the overall command
		// has server-side effects even when the follow-up input was not sent.
		disp = dispositionInProgress
	}
	rec := &cli.RetryReceipt{
		RequestID:    r.RequestID,
		Disposition:  disp,
		QueryCommand: r.QueryCommand,
		RetryCommand: r.RetryCommand,
	}
	hints := []string{fmt.Sprintf("disposition: %s (request_id: %s)", disp, r.RequestID)}
	if r.CreatedAgentID != "" {
		hints = append(hints, fmt.Sprintf("agent %s was already created", r.CreatedAgentID))
	}
	if r.QueryCommand != "" {
		hints = append(hints, fmt.Sprintf("check status: %s", r.QueryCommand))
	}
	if r.RetryCommand != "" && disp != dispositionNotSent {
		hints = append(hints, fmt.Sprintf("safe retry: %s", r.RetryCommand))
	}
	return &retryReceiptError{
		err:                   err,
		receipt:               rec,
		hints:                 hints,
		disableUnchangedRetry: r.DisableUnchangedRetry && disp != dispositionNotSent,
	}
}

func buildAgentRequestStatusCmd(agentID, requestID string) string {
	return fmt.Sprintf("leapmux agent request-status %s %s", shellquote.ForOS(runtime.GOOS).Arg(agentID), shellquote.ForOS(runtime.GOOS).Arg(requestID))
}

func buildAgentSendRetryCmd(inv *cli.Invocation, agentID, text string, wait bool, requestID string) string {
	parts := []string{"leapmux", "agent", "send", shellquote.ForOS(runtime.GOOS).Arg(agentID)}
	if inv != nil {
		for _, path := range inv.StringArray("attach") {
			parts = append(parts, "--attach", shellquote.ForOS(runtime.GOOS).Arg(path))
		}
		if inv.Changed("at") {
			parts = append(parts, "--at", shellquote.ForOS(runtime.GOOS).Arg(stringFlag(inv, "at")))
		}
		if boolFlag(inv, "queue") {
			parts = append(parts, "--queue")
		}
		if boolFlag(inv, "steer") {
			parts = append(parts, "--steer")
		}
		if boolFlag(inv, "preempt") {
			parts = append(parts, "--preempt")
		}
		if boolFlag(inv, "all") {
			parts = append(parts, "--all")
		}
		parts = appendWaitRetryFlags(inv, parts, true)
	}
	if wait {
		parts = append(parts, "--wait")
	}
	parts = append(parts, "--"+sendExactAttemptFlag, "--request-id", shellquote.ForOS(runtime.GOOS).Arg(requestID))
	if text != "" {
		if strings.HasPrefix(text, "-") {
			parts = append(parts, "--")
		}
		parts = append(parts, shellquote.ForOS(runtime.GOOS).Arg(text))
	}
	return strings.Join(parts, " ")
}

const launchReplayHashFlag = "replay-request-hash"

func addLaunchReplayHashFlag(fs *pflag.FlagSet) {
	fs.String(launchReplayHashFlag, "", "verify the original launch request before replay")
	_ = fs.MarkHidden(launchReplayHashFlag)
}

type launchReplayPlacement struct {
	scratch        bool
	additionalDirs []string
	placement      placement
	sourceID       string
	dir            string
	provider       string
	hash           string
	roleID         string
}

type agentLaunchReceipt struct {
	// attemptID is the tab id of the launch attempt. It stays empty until the
	// CLI checks the request that it sends.
	attemptID string
	// workerID is the Worker that receives the attempt.
	workerID     string
	retryCommand string
	commandRoute
}

type commandRoute struct {
	hubURL    string
	socketURL string
	// ephemeral is true when the session started a temporary Hub that closes
	// when the command exits.
	ephemeral bool
}

// launchRouteEnded explains a receipt that gives no recovery command.
const launchRouteEnded = "this command started a temporary Hub and closes it when it exits, so no later command can check or replay this launch"

// newAgentLaunchReceipt returns the receipt of a launch that session s owns.
// The session states the transport that a recovery command must use, and
// whether that transport survives the command.
func newAgentLaunchReceipt(s *session) agentLaunchReceipt {
	return agentLaunchReceipt{commandRoute: sessionRoute(s)}
}

func sessionRoute(s *session) commandRoute {
	r := commandRoute{ephemeral: s.ephemeral}
	switch c := s.c.(type) {
	case *control.HubClient:
		r.hubURL = c.HubURL
	case *control.WorkerIPCClient:
		r.socketURL = c.SocketURL
	}
	return r
}

// routeCommand renders command so that it reaches the attempt again through
// the transport that sent the launch. An IPC command needs the original tab's
// token in its environment. Never copy the token into a receipt. The result is
// empty when the route does not survive the command, because the temporary Hub
// of an ephemeral session closes when the command exits.
func (r commandRoute) routeCommand(command string) string {
	if r.ephemeral {
		return ""
	}
	if r.hubURL != "" {
		return "leapmux --hub " + shellquote.ForOS(runtime.GOOS).Arg(r.hubURL) + " " + strings.TrimPrefix(command, "leapmux ")
	}
	if strings.HasPrefix(r.socketURL, "npipe:") {
		// A token belongs to the original IPC session. Stop before the
		// command can fall back to a different pipe or stored Hub.
		return "if ($env:" + controlenv.SocketVariable + " -cne " + shellquote.PowerShell.Quote(r.socketURL) + ") { throw 'Run this command in the original LeapMux tab' }; " + command
	}
	if r.socketURL != "" {
		return controlenv.SocketVariable + "=" + shellquote.ForOS(runtime.GOOS).Arg(r.socketURL) + " " + command
	}
	return command
}

// withStatusHint adds to err the command that checks the status of the attempt
// attemptID. An ephemeral session has no surviving route to that attempt, so
// the error says why it gives no command.
func (r agentLaunchReceipt) withStatusHint(err *cli.Error, attemptID string) *cli.Error {
	if command := r.routeCommand(buildAgentLaunchStatusCmd(attemptID, r.workerID)); command != "" {
		return err.WithHint("check status: %s", command)
	}
	return err.WithHint("%s", launchRouteEnded)
}

// finishLaunchError returns err with the receipt of a launch that failed. A
// launch whose Worker confirmed the agent reports that agent. A launch that
// sent its request without a confirmation reports the attempt. The Worker
// confirms the agent under the attempted tab id, so one id identifies both.
func (r agentLaunchReceipt) finishLaunchError(err error, stage retryStage, opened bool, flags *agentLaunchFlags) error {
	failure := retryReceipt{
		RequestID:    flags.requestID,
		Explicit:     flags.explicitRequestID,
		RetryCommand: r.retryCommand,
	}
	switch {
	case opened:
		failure.CreatedAgentID = r.attemptID
		failure.QueryCommand = r.routeCommand(buildAgentRequestStatusCmd(r.attemptID, flags.requestID))
	case stage == retryStageDuringSend:
		failure.QueryCommand = r.routeCommand(buildAgentLaunchStatusCmd(r.attemptID, r.workerID))
	}
	return r.finishError(wrapRetryReceipt(err, stage, failure), opened)
}

// finishError returns err for a launch that failed in a session whose
// temporary Hub closes when the command exits. No later command reaches that
// Hub, so the receipt gives no recovery command. When the receipt's
// disposition calls for one, the error says why there is none. Until the
// Worker confirms the agent, an uncertain outcome also gives the attempted
// agent ID, which the omitted status command would have carried. confirmed
// reports whether the Worker confirmed the agent. Every other session, and a
// launch that did not reach the Worker, returns err as it is.
func (r agentLaunchReceipt) finishError(err error, confirmed bool) error {
	var failed *retryReceiptError
	if !r.ephemeral || !errors.As(err, &failed) || failed.receipt.Disposition == dispositionNotSent {
		return err
	}
	explained := *failed
	explained.hints = slices.Clone(failed.hints)
	if !confirmed && r.attemptID != "" {
		explained.hints = append(explained.hints, "the attempted agent ID was "+r.attemptID)
	}
	explained.hints = append(explained.hints, launchRouteEnded)
	return &explained
}

// freeze checks a rendered replay before the Worker sees any
// creation RPC. The hash covers the fully resolved launch, including the
// inherited settings of a fork and the relative anchor's resolved tile.
func (r *agentLaunchReceipt) freeze(inv *cli.Invocation, request *leapmuxv1.OpenAgentRequest, p placement, flags *agentLaunchFlags, sourceID string) error {
	creation := request.GetCreation()
	r.workerID = p.WorkerID
	replay := inv.Changed(launchReplayHashFlag)
	recoverable := agentLaunchCanReplay(inv)
	if replay && !recoverable {
		return r.withStatusHint(cli.Usagef("a launch replay requires the original inline inputs"), creation.GetTabId())
	}
	// The retry command is the only reader of the hash. An ephemeral session
	// renders no retry command, so it calculates the hash only when the caller
	// supplies the hash of the original attempt and the launch must verify it.
	if recoverable && (replay || !r.ephemeral) {
		hash, err := tabcreation.Fingerprint(request)
		if err != nil {
			return err
		}
		encodedHash := hex.EncodeToString(hash)
		if flags.postOpenMsg {
			inputID := requestScopedID(flags.requestID, requestScopeAgentSend, creation.GetTabId())
			inputHash, err := tabcreation.Fingerprint(flags.msg.request(creation.GetTabId(), inputID))
			if err != nil {
				return err
			}
			encodedHash += "." + hex.EncodeToString(inputHash)
		}
		if replay && encodedHash != stringFlag(inv, launchReplayHashFlag) {
			return r.withStatusHint(cli.Newf(cli.CodeConflict, "the launch inputs differ from the original attempt"), creation.GetTabId())
		}
		p.TileID = creation.GetPlacement().GetTileId()
		launch := request.GetLaunch()
		frozen := &launchReplayPlacement{
			placement: p, sourceID: sourceID, dir: launch.GetWorkingDir(),
			scratch: launch.GetScratch(), additionalDirs: slices.Clone(launch.GetAdditionalDirs()),
			provider: agentlabels.CLIAlias(launch.GetAgentProvider()), hash: encodedHash, roleID: launch.GetRoleId(),
		}
		if sourceID == "" {
			r.retryCommand = r.routeCommand(formatAgentOpenRetryCmd(inv, flags.requestID, frozen))
		} else {
			r.retryCommand = r.routeCommand(formatAgentForkRetryCmd(inv, flags.requestID, frozen))
		}
	}
	r.attemptID = creation.GetTabId()
	return nil
}

func agentLaunchCanReplay(inv *cli.Invocation) bool {
	return inv.Arg("prompt") != "-" && stringFlag(inv, "message") != "-" &&
		!inv.Changed("file") && len(inv.StringArray("attach")) == 0 && !inv.Changed(outputSchemaFlag)
}

func appendWaitRetryFlags(inv *cli.Invocation, parts []string, includeOutputSchema bool) []string {
	if inv.Changed("timeout") {
		parts = append(parts, "--timeout", shellquote.ForOS(runtime.GOOS).Arg(inv.Command.Flags().Lookup("timeout").Value.String()))
	}
	if includeOutputSchema && inv.Changed(outputSchemaFlag) {
		parts = append(parts, "--"+outputSchemaFlag, shellquote.ForOS(runtime.GOOS).Arg(stringFlag(inv, outputSchemaFlag)))
	}
	if inv.Changed(schemaRetriesFlag) {
		parts = append(parts, "--"+schemaRetriesFlag, shellquote.ForOS(runtime.GOOS).Arg(inv.Command.Flags().Lookup(schemaRetriesFlag).Value.String()))
	}
	return parts
}

func appendSharedOpenRetryFlags(inv *cli.Invocation, parts []string, stringFlags []string, frozen *launchReplayPlacement) []string {
	if inv == nil {
		return parts
	}
	for _, flagName := range stringFlags {
		if inv.Changed(flagName) {
			parts = append(parts, "--"+flagName, shellquote.ForOS(runtime.GOOS).Arg(stringFlag(inv, flagName)))
		}
	}
	p := frozen.placement
	parts = append(parts, "--worker", shellquote.ForOS(runtime.GOOS).Arg("id:"+p.WorkerID), "--workspace", shellquote.ForOS(runtime.GOOS).Arg("id:"+p.WorkspaceID))
	if p.TileID != "" {
		parts = append(parts, "--tile", shellquote.ForOS(runtime.GOOS).Arg("id:"+p.TileID))
	}
	if p.ParentTabID == "" {
		parts = append(parts, "--top-level")
	} else {
		parts = append(parts, "--parent", shellquote.ForOS(runtime.GOOS).Arg("id:"+p.ParentTabID))
	}
	if p.AttentionMode != leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_UNSPECIFIED {
		parts = append(parts, "--attention", shellquote.ForOS(runtime.GOOS).Arg(formatTabAttentionMode(p.AttentionMode)))
	}
	if p.Position.refID != "" {
		parts = append(parts, flagLabelForPositionKind(p.Position.kind), shellquote.ForOS(runtime.GOOS).Arg("id:"+p.Position.refID))
	}
	if frozen.scratch {
		parts = append(parts, "--scratch")
	} else if frozen.dir != "" {
		parts = append(parts, "--dir", shellquote.ForOS(runtime.GOOS).Arg(frozen.dir))
		for _, dir := range frozen.additionalDirs {
			parts = append(parts, "--add-dir", shellquote.ForOS(runtime.GOOS).Arg(dir))
		}
	} else {
		parts = append(parts, "--dir=")
	}
	parts = append(parts, "--"+launchReplayHashFlag, frozen.hash)
	if inv.Changed(roleFlag) {
		role := noRole
		if frozen.roleID != "" {
			role = "id:" + frozen.roleID
		}
		parts = append(parts, "--"+roleFlag, shellquote.ForOS(runtime.GOOS).Arg(role))
	}
	for _, opt := range inv.StringArray("option") {
		parts = append(parts, "--option", shellquote.ForOS(runtime.GOOS).Arg(opt))
	}
	for _, boolName := range []string{"first", "last", "focus", "no-focus", "wait", "all", noWorkspaceMemoryFlag} {
		if inv.Changed(boolName) && boolFlag(inv, boolName) {
			parts = append(parts, "--"+boolName)
		}
	}
	if inv.Changed(noWorkspaceMemoryFlag) && !boolFlag(inv, noWorkspaceMemoryFlag) {
		parts = append(parts, "--"+noWorkspaceMemoryFlag+"=false") // Only this flag has a default that is not false.
	}
	return appendWaitRetryFlags(inv, parts, false)
}

func appendRetryPositionalPrompt(inv *cli.Invocation, parts []string) []string {
	if inv == nil || !inv.HasArg("prompt") {
		return parts
	}
	prompt := inv.Arg("prompt")
	if strings.HasPrefix(prompt, "-") {
		parts = append(parts, "--")
	}
	return append(parts, shellquote.ForOS(runtime.GOOS).Arg(prompt))
}

func formatAgentOpenRetryCmd(inv *cli.Invocation, requestID string, frozen *launchReplayPlacement) string {
	parts := []string{"leapmux", "agent", "open"}
	if frozen != nil && frozen.provider != "" && (inv == nil || !inv.Changed(roleAgentFlag)) {
		parts = append(parts, "--provider", shellquote.ForOS(runtime.GOOS).Arg(frozen.provider))
	}
	parts = appendSharedOpenRetryFlags(inv, parts, []string{
		"model", "effort", "permission-mode", permissionsFlag, roleAgentFlag, "title",
		"message", "resume", "worktree", "use-worktree",
		"checkout", "new-branch", "base",
	}, frozen)
	parts = append(parts, "--request-id", shellquote.ForOS(runtime.GOOS).Arg(requestID))
	parts = appendRetryPositionalPrompt(inv, parts)
	return strings.Join(parts, " ")
}

func formatAgentForkRetryCmd(inv *cli.Invocation, requestID string, frozen *launchReplayPlacement) string {
	parts := []string{"leapmux", "agent", "fork"}
	if inv != nil {
		parts = append(parts, shellquote.ForOS(runtime.GOOS).Arg("id:"+frozen.sourceID))
		parts = appendSharedOpenRetryFlags(inv, parts, []string{
			"model", "effort", "permission-mode", "permissions", "title",
			"message", "worktree", "use-worktree",
			"checkout", "new-branch", "base",
		}, frozen)
		if inv.Changed("fresh") && boolFlag(inv, "fresh") {
			parts = append(parts, "--fresh")
		}
	}
	parts = append(parts, "--request-id", shellquote.ForOS(runtime.GOOS).Arg(requestID))
	parts = appendRetryPositionalPrompt(inv, parts)
	return strings.Join(parts, " ")
}

func buildTerminalRunRetryCmd(inv *cli.Invocation, terminalID, command string, wait bool, requestID string) string {
	parts := []string{"leapmux", "terminal", "run", shellquote.ForOS(runtime.GOOS).Arg(terminalID)}
	if wait {
		parts = append(parts, "--wait")
	}
	if inv != nil {
		if boolFlag(inv, "exit") {
			parts = append(parts, "--exit")
		}
		if inv.Changed("text") {
			parts = append(parts, "--text", shellquote.ForOS(runtime.GOOS).Arg(stringFlag(inv, "text")))
		}
		if inv.Changed("regex") {
			parts = append(parts, "--regex", shellquote.ForOS(runtime.GOOS).Arg(stringFlag(inv, "regex")))
		}
		if boolFlag(inv, "change") {
			parts = append(parts, "--change")
		}
		if inv.Changed("after-offset") {
			parts = append(parts, "--after-offset", shellquote.ForOS(runtime.GOOS).Arg(inv.Command.Flags().Lookup("after-offset").Value.String()))
		}
		if inv.Changed("timeout") {
			parts = append(parts, "--timeout", shellquote.ForOS(runtime.GOOS).Arg(inv.Command.Flags().Lookup("timeout").Value.String()))
		}
		if inv.Changed("workspace") {
			parts = append(parts, "--workspace", shellquote.ForOS(runtime.GOOS).Arg(stringFlag(inv, "workspace")))
		}
	}
	parts = append(parts, "--request-id", shellquote.ForOS(runtime.GOOS).Arg(requestID))
	if strings.HasPrefix(command, "-") {
		parts = append(parts, "--")
	}
	parts = append(parts, shellquote.ForOS(runtime.GOOS).Arg(command))
	return strings.Join(parts, " ")
}
