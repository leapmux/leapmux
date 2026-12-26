package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/termsanitize"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"
)

type snapshotReport struct {
	*pb.PreviewIntegrationResponse
	Worker    string              `json:"worker"`
	Freshness string              `json:"freshness,omitempty"`
	Files     []*pb.CandidateFile `json:"files,omitempty"`
	wide      bool
	route     commandRoute
}

func (r snapshotReport) QuietLines() []string {
	if r.Id == "" {
		return nil
	}
	return []string{r.Id}
}
func (r snapshotReport) RenderText(w io.Writer) error {
	var b strings.Builder
	inputs := r.GetInputs()
	fmt.Fprintf(&b, "%s · %s@%s · %s · %s\n", verificationDisplayID(r.Worker, r.wide), inputs.GetBase(), verificationDisplayID(r.Base, r.wide), captureMode(inputs), r.Freshness)
	if r.Id != "" {
		fmt.Fprintf(&b, "Snapshot %s\n", verificationDisplayID(r.Id, r.wide))
	}
	for i, row := range r.Checkouts {
		state := "not checked"
		if i < len(r.Steps) {
			v := r.Steps[i]
			state = strings.TrimSpace(v.State + " " + strings.Join(v.Paths, ", ") + " " + v.Detail)
		}
		fmt.Fprintf(&b, "%d/%d  %s  %s  %s\n", i+1, len(r.Checkouts), row.Path, verificationDisplayID(row.Head, r.wide), state)
		for _, file := range row.Untracked {
			label := "excluded"
			if slices.Contains(inputs.GetIncludeUntracked(), file) {
				label = "included"
			}
			fmt.Fprintf(&b, "   %s  %s\n", label, file)
		}
		if row.Error != "" {
			fmt.Fprintf(&b, "   %s\n", row.Error)
		}
		if inputs.GetCommitted() && len(row.Staged)+len(row.Unstaged) > 0 {
			b.WriteString("   Local edits excluded.\n")
		}
		if inputs.GetWorking() && len(row.Staged) != 0 && len(row.Unstaged) != 0 {
			staged := make(map[string]bool, len(row.Staged))
			for _, file := range row.Staged {
				staged[file] = true
			}
			for _, file := range row.Unstaged {
				if staged[file] {
					fmt.Fprintf(&b, "   Unstaged edits supersede staged content in %s\n", file)
				}
			}
		}
	}
	if r.Refusal != "" {
		fmt.Fprintln(&b, r.Refusal)
	}
	if r.Id != "" {
		fmt.Fprintf(&b, "Candidate %s · %d bytes · tests not run · expires %s\n", verificationDisplayID(r.Candidate, r.wide), r.Size, time.Unix(r.Expires, 0).UTC().Format(time.RFC3339))
		for _, file := range r.Files {
			fmt.Fprintf(&b, "%d  %s  %s\n", file.Size, file.Reason, file.Path)
		}
		fmt.Fprintf(&b, "Next  %s -- <program> [args...]\n", r.route.routeCommand(verificationCommand("verify", r.Worker, "--snapshot", r.Id)))
	} else {
		b.WriteString("No candidate created. No checkouts changed.\n")
		if !inputs.GetCommitted() && len(inputs.GetIncludeUntracked()) == 0 && slices.ContainsFunc(r.Steps, func(step *pb.MergeCheck) bool { return step.GetState() == "conflict" }) {
			args := []string{"--base", inputs.GetBase(), "--dir", inputs.GetDir(), "--check-merge", "--"}
			fmt.Fprintf(&b, "Inspect the tracked overlap  %s\n", r.route.routeCommand(verificationCommand("overlap", r.Worker, append(args, inputs.GetSelectors()...)...)))
		}
	}
	_, err := io.WriteString(w, termsanitize.Text(b.String()))
	return err
}

func captureMode(inputs *pb.WorktreeInputs) string {
	switch {
	case inputs.GetWorking():
		return "working copies"
	case inputs.GetCommitted():
		return "committed tips"
	default:
		return "clean checkouts"
	}
}

func verificationDisplayID(value string, wide bool) string {
	if wide {
		return value
	}
	return cli.ShortID(value)
}

func verificationCommand(verb, source string, args ...string) string {
	return shellquote.ForOS(runtime.GOOS).Command("leapmux", append([]string{"worktree", verb, "--worker", "id:" + source}, args...)...)
}

type integrations struct {
	s        *session
	source   string
	channels *sync.Map
}

func integrationSession(inv *cli.Invocation) (integrations, error) {
	s, err := openStreamSession(inv)
	if err != nil {
		return integrations{}, err
	}
	if s.ephemeral {
		s.Close()
		return integrations{}, cli.Usagef("integration needs a persistent Worker")
	}
	source, err := s.workerScope()
	if err != nil {
		s.Close()
		return integrations{}, err
	}
	return integrations{s: s, source: source, channels: new(sync.Map)}, nil
}
func (i integrations) close() {
	i.channels.Range(func(_, v any) bool { v.(*persistentWorkerChannel).Close(); return true })
	i.s.Close()
}

func (i integrations) call(ctx context.Context, worker, method string, in, out proto.Message) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	entry, _ := i.channels.LoadOrStore(worker, newPersistentWorkerChannel(i.s.c, worker))
	ch := entry.(*persistentWorkerChannel)
	call, err := ch.open(ctx)
	if err != nil {
		return integrationFailure(err)
	}
	untimedIPCLane(&call)
	err = call.Call(ctx, method, in, out)
	if call.ch != nil && isChannelTransportError(err) {
		ch.reset(call.ch)
	}
	return integrationFailure(err)
}
func integrationFailure(err error) error {
	var refusal *channelwire.RPCError
	if errors.As(err, &refusal) && refusal.Reason == pb.RpcErrorReason_RPC_ERROR_REASON_INTEGRATION_REFUSED {
		return cli.FromError(err).WithExitCode(cli.ExitRefused)
	}
	return err
}

func (i integrations) command(verb string, args ...string) string {
	return sessionRoute(i.s).routeCommand(verificationCommand(verb, i.source, args...))
}

func (i integrations) inspect(req *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, error) {
	res := &pb.InspectIntegrationResponse{}
	err := i.call(i.s.ctx, i.source, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, req, res)
	return res, err
}
func (i integrations) action(ctx context.Context, worker string, req *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, error) {
	res := &pb.VerifyIntegrationResponse{}
	err := i.call(ctx, worker, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, req, res)
	return res, err
}

func captureInputs(inv *cli.Invocation, selectors []string) (*pb.WorktreeInputs, error) {
	in := &pb.WorktreeInputs{Base: stringFlag(inv, "base"), Selectors: selectors, Committed: boolFlag(inv, "committed"), Working: boolFlag(inv, "working"), IncludeUntracked: inv.StringArray("include-untracked")}
	if strings.TrimSpace(in.Base) == "" || len(selectors) == 0 {
		return nil, cli.Usagef("provide --base and at least one checkout")
	}
	if in.Working && in.Committed || !in.Working && len(in.IncludeUntracked) > 0 {
		return nil, cli.Usagef("choose either --committed or --working and include new files only with --working")
	}
	if err := checkGitDirInput(inv); err != nil {
		return nil, err
	}
	return in, nil
}
func (i integrations) preview(in *pb.WorktreeInputs) (snapshotReport, error) {
	res := &pb.PreviewIntegrationResponse{}
	err := i.call(i.s.ctx, i.source, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, &pb.PreviewIntegrationRequest{Inputs: in}, res)
	if err != nil {
		return snapshotReport{}, selectionFailure(err)
	}
	report := snapshotReport{PreviewIntegrationResponse: res, Worker: i.source, Freshness: "current", wide: i.s.inv.Printer.Wide, route: sessionRoute(i.s)}
	if res.Id == "" {
		code := cli.ExitFailure
		if res.Refusal != "" {
			code = cli.ExitRefused
		}
		if i.s.inv.Printer.Format == cli.FormatQuiet {
			_ = i.s.inv.Printer.Notice("No snapshot created. %s Run preview without -q for details.", res.Refusal)
		} else if err = i.s.inv.Printer.Record(report); err != nil {
			return snapshotReport{}, err
		}
		return snapshotReport{}, &cli.ExitStatus{Code: code}
	}
	return report, nil
}

func runPreview(inv *cli.Invocation) (any, error) {
	in, err := captureInputs(inv, inv.Args)
	if err != nil {
		return nil, err
	}
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.close()
	in.Dir, err = i.s.resolveGitDir(i.source)
	if err != nil {
		return nil, err
	}
	return i.preview(in)
}

type targetObservation struct {
	result                                     *pb.TargetResult
	reachable                                  bool
	cancellation, logs, availability, logError string
}

// Project a complete Worker observation into the CLI's independent output columns.
func (r *verificationReport) addObservation(worker string, observation targetObservation) {
	r.Results[worker] = observation.result
	put := func(column *map[string]string, value string) {
		if value == "" {
			return
		}
		if *column == nil {
			*column = make(map[string]string)
		}
		(*column)[worker] = value
	}
	put(&r.Cancellation, observation.cancellation)
	put(&r.Logs, observation.logs)
	put(&r.LogErrors, observation.logError)
	put(&r.LogAvailability, observation.availability)
}

type verificationReport struct {
	RequestID         string                      `json:"request_id,omitempty"`
	ID                string                      `json:"run_id,omitempty"`
	Snapshot          string                      `json:"snapshot_id"`
	Candidate         string                      `json:"candidate"`
	Source            string                      `json:"source"`
	Targets           []string                    `json:"targets"`
	Results           map[string]*pb.TargetResult `json:"results,omitempty"`
	Logs              map[string]string           `json:"logs,omitempty"`
	LogAvailability   map[string]string           `json:"log_availability,omitempty"`
	LogErrors         map[string]string           `json:"log_errors,omitempty"`
	Cancellation      map[string]string           `json:"cancellation,omitempty"`
	Coverage          string                      `json:"coverage"`
	Freshness         string                      `json:"freshness"`
	FreshnessError    string                      `json:"freshness_error,omitempty"`
	Outcome           string                      `json:"outcome"`
	Size              int64                       `json:"size"`
	ManifestCommand   string                      `json:"manifest_command,omitempty"`
	InputMode         string                      `json:"input_mode,omitempty"`
	IncludedUntracked []string                    `json:"included_untracked,omitempty"`
	wide              bool
	route             commandRoute
	logTarget         string
}

func (v verificationReport) QuietLines() []string { return []string{v.ID} }
func (v verificationReport) RenderText(w io.Writer) error {
	var b strings.Builder
	display := func(id string) string { return verificationDisplayID(id, v.wide) }
	if v.ID != "" {
		fmt.Fprintf(&b, "Run %s · ", display(v.ID))
	}
	fmt.Fprintf(&b, "%s · %s coverage · sources %s\n", v.Outcome, v.Coverage, v.Freshness)
	fmt.Fprintf(&b, "Snapshot %s · candidate %s · %d bytes\n", display(v.Snapshot), display(v.Candidate), v.Size)
	fmt.Fprintf(&b, "Source %s\n", display(v.Source))
	if v.FreshnessError != "" {
		fmt.Fprintf(&b, "Source inspection failed: %s\n", v.FreshnessError)
	}
	if v.ManifestCommand != "" {
		fmt.Fprintf(&b, "Captured %s\n", v.InputMode)
		for _, path := range v.IncludedUntracked {
			fmt.Fprintf(&b, "Included untracked  %s\n", path)
		}
		fmt.Fprintf(&b, "Manifest  %s\n", v.ManifestCommand)
	}
	for _, target := range v.Targets {
		row := v.Results[target]
		fmt.Fprintf(&b, "%s  %s  %s", display(target), row.GetPlatform(), row.GetState())
		if row != nil && row.ExitCode != nil {
			fmt.Fprintf(&b, "  exit %d", row.GetExitCode())
		}
		if row.GetCleanup() != "" {
			fmt.Fprintf(&b, "  cleanup %s", row.GetCleanup())
		}
		if cancellation := v.Cancellation[target]; cancellation != "" {
			fmt.Fprintf(&b, "  cancel %s", strings.ReplaceAll(cancellation, "_", " "))
		}
		if row.GetDetail() != "" {
			fmt.Fprintf(&b, "  %s", row.GetDetail())
		}
		b.WriteByte('\n')
		if row.GetDirectory() != "" {
			fmt.Fprintf(&b, "  Directory  %s\n", row.GetDirectory())
		}
		if output := v.Logs[target]; output != "" {
			fmt.Fprintf(&b, "  Logs for %s\n%s\n", display(target), output)
		}
		if availability := v.LogAvailability[target]; availability != "" && availability != "available" {
			fmt.Fprintf(&b, "  Logs %s", availability)
			if detail := v.LogErrors[target]; detail != "" {
				fmt.Fprintf(&b, " · %s", detail)
			}
			b.WriteByte('\n')
		}
	}
	if v.ID != "" {
		target := v.logTarget
		if target == "" {
			for _, worker := range v.Targets {
				if v.Results[worker].GetState() == "failed" {
					target = worker
					break
				}
			}
		}
		if target != "" && v.Results[target].GetState() == "failed" {
			fmt.Fprintf(&b, "Logs  %s\n", v.route.routeCommand(verificationCommand("status", v.Source, v.ID, "--on", "id:"+target, "--logs")))
		}
		if target == "" || v.Results[target].GetState() != "failed" || v.Coverage == "partial" {
			fmt.Fprintf(&b, "Resume  %s\n", v.route.routeCommand(verificationCommand("status", v.Source, v.ID, "--follow")))
		}
	}
	_, err := io.WriteString(w, termsanitize.Text(b.String()))
	return err
}

func (i integrations) verificationReport(run *pb.VerificationRun) verificationReport {
	return verificationReport{
		ID: run.Id, Snapshot: run.SnapshotId, Candidate: run.Candidate, Source: i.source, Size: run.Size,
		Targets: run.Targets, Results: map[string]*pb.TargetResult{}, Coverage: "complete", Freshness: "unknown",
		wide: i.s.inv.Printer.Wide, route: sessionRoute(i.s),
	}
}

// verificationNotice sends progress to stderr and keeps the result on stdout.
func (i integrations) verificationNotice(data any, render func() error) error {
	printer := *i.s.inv.Printer
	if printer.Err == nil || printer.Format == cli.FormatQuiet {
		return nil
	}
	if printer.Format == cli.FormatJSON || printer.Format == cli.FormatNDJSON {
		printer.Out, printer.Fields = printer.Err, nil
		return printer.Record(data)
	}
	return render()
}

type verificationInput struct {
	argv          []string
	snapshot, id  string
	capture       *pb.WorktreeInputs
	explicit, dry bool
}

func parseVerificationInput(inv *cli.Invocation) (verificationInput, error) {
	selectors, argv, err := splitCommand(inv)
	if err != nil {
		return verificationInput{}, err
	}
	snapshot := stringFlag(inv, "snapshot")
	var in *pb.WorktreeInputs
	if inv.Changed("snapshot") {
		if snapshot == "" || len(selectors) > 0 || inv.Changed("base") || inv.Changed("committed") || inv.Changed("working") || inv.Changed("include-untracked") || inv.Changed("dir") {
			return verificationInput{}, cli.Usagef("use a saved snapshot or provide new inputs")
		}
	} else {
		if inv.Changed("on") || inv.Changed("dry-run") {
			return verificationInput{}, cli.Usagef("preview first and supply --snapshot with --on or --dry-run")
		}
		in, err = captureInputs(inv, selectors)
		if err != nil {
			return verificationInput{}, err
		}
	}
	id, explicit, err := ensureRequestID(inv)
	if err != nil {
		return verificationInput{}, err
	}
	dry := boolFlag(inv, "dry-run")
	if dry && (boolFlag(inv, "detach") || inv.Printer.Format == cli.FormatQuiet) {
		return verificationInput{}, cli.Usagef("dry runs have no run ID")
	}
	return verificationInput{argv: argv, snapshot: snapshot, id: id, capture: in, explicit: explicit, dry: dry}, nil
}

func (i integrations) preflight(run *pb.VerificationRun, consent, dry bool, receipt retryReceipt) (verificationReport, error) {
	var snap *pb.PreviewIntegrationResponse
	freshness := "current"
	if in := run.CaptureInputs; in != nil {
		preview, err := i.preview(in)
		if err != nil {
			return verificationReport{}, err
		}
		snap = preview.PreviewIntegrationResponse
	} else {
		info, err := i.inspect(&pb.InspectIntegrationRequest{Id: run.SnapshotSelector})
		if err != nil {
			return verificationReport{}, err
		}
		if info.Snapshot == nil {
			return verificationReport{}, cli.Usagef("expected a snapshot ID")
		}
		snap = info.Snapshot
		freshness = info.Freshness
	}
	run.SnapshotId, run.Candidate, run.Size = snap.Id, snap.Candidate, snap.Size
	for _, selector := range run.TargetSelectors {
		if strings.TrimSpace(selector) == "" {
			return verificationReport{}, cli.Usagef("--on is empty")
		}
		worker, err := i.s.resolveOptionalWorker(selector)
		if err != nil {
			return verificationReport{}, err
		}
		if slices.Contains(run.Targets, worker) {
			return verificationReport{}, cli.Usagef("duplicate execution Worker")
		}
		if worker != i.source && !consent && !dry {
			return verificationReport{}, cli.Newf(cli.CodeConflict, "sending snapshot %s to %s requires --allow-transfer", snap.Id, worker).WithExitCode(cli.ExitRefused)
		}
		run.Targets = append(run.Targets, worker)
	}
	if len(run.Targets) == 0 {
		run.Targets = []string{i.source}
	}
	if run.RequireCurrent && freshness != "current" {
		return verificationReport{}, i.refuseStaleSnapshot(snap.Id, freshness)
	}
	preflight := i.verificationReport(run)
	preflight.Outcome, preflight.Freshness = "preflight", freshness
	preflight.ManifestCommand = i.command("status", snap.Id, "--files")
	preflight.InputMode = captureMode(snap.Inputs)
	preflight.IncludedUntracked = snap.GetInputs().GetIncludeUntracked()
	descriptor := targetLaunch(run)
	descriptor.Id, descriptor.ObjectFormat, descriptor.Expires = "r_abcdefghijklmnopqrstuvwxyz", snap.ObjectFormat, time.Now().Add(15*time.Minute).Unix()
	for _, worker := range run.Targets {
		res, err := i.action(i.s.ctx, worker, &pb.VerifyIntegrationRequest{Action: "preflight", LaunchBytes: int64(proto.Size(descriptor))})
		if err != nil {
			return verificationReport{}, wrapRetryReceipt(err, retryStageBeforeSend, receipt)
		}
		preflight.Results[worker] = targetResult(res)
	}
	return preflight, nil
}

func runVerify(inv *cli.Invocation) (_ any, returnedErr error) {
	input, err := parseVerificationInput(inv)
	if err != nil {
		return nil, err
	}
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.close()
	if in := input.capture; in != nil {
		in.Dir, err = i.s.resolveGitDir(i.source)
		if err != nil {
			return nil, err
		}
	}
	run := &pb.VerificationRun{
		Source: i.source, Command: &pb.VerifyCommand{Argv: input.argv, TimeoutMs: inv.Duration("timeout").Milliseconds()},
		RequestId: input.id, RequireCurrent: boolFlag(inv, "require-current"),
		CaptureInputs: input.capture, SnapshotSelector: input.snapshot, TargetSelectors: inv.StringArray("on"),
	}
	consent := boolFlag(inv, "allow-transfer")
	detach := boolFlag(inv, "detach")
	route := sessionRoute(i.s)
	receipt := retryReceipt{RequestID: input.id, Explicit: input.explicit, RetryCommand: route.routeCommand(verificationRetryCommand(inv, run, consent, detach))}
	if input.explicit && !input.dry {
		lookup, err := i.action(i.s.ctx, i.source, &pb.VerifyIntegrationRequest{Action: "lookup", Run: run})
		if err != nil {
			return nil, wrapRetryReceipt(err, retryStageDuringSend, receipt)
		}
		switch lookup.State {
		case "existing":
			if lookup.GetRun().GetId() == "" {
				return nil, errors.New("source returned no saved verification run")
			}
			run = lookup.Run
			defer func() { returnedErr = i.verificationWaitError(run.Id, returnedErr) }()
			return i.viewVerification(run, detach, "unknown")
		case "missing":
		default:
			return nil, errors.New("source returned an invalid request lookup result")
		}
	}

	preflight, err := i.preflight(run, consent, input.dry, receipt)
	if err != nil {
		return nil, err
	}
	freshness := preflight.Freshness
	if input.dry {
		preflight.Outcome = "dry_run"
		return preflight, nil
	}
	if err := i.verificationNotice(preflight, func() error { return preflight.RenderText(inv.Printer.Err) }); err != nil {
		return nil, err
	}

	reserved, err := i.action(i.s.ctx, i.source, &pb.VerifyIntegrationRequest{Action: "reserve", Run: run, AllowTransfer: consent})
	if err != nil {
		return nil, wrapRetryReceipt(err, retryStageDuringSend, receipt)
	}
	if reserved.GetRun().GetId() == "" {
		return nil, wrapRetryReceipt(errors.New("source returned no reserved verification run"), retryStageDuringSend, receipt)
	}
	run = reserved.Run
	defer func() { returnedErr = i.verificationWaitError(run.Id, returnedErr) }()
	if reserved.State != "existing" {
		receipt.QueryCommand = i.command("status", run.Id)
		accepted := i.verificationReport(run)
		accepted.Outcome, accepted.Freshness, accepted.RequestID = "accepted", freshness, run.RequestId
		if err := i.verificationNotice(accepted, func() error {
			return i.s.inv.Printer.Notice("Run %s · resume with %s", verificationDisplayID(run.Id, accepted.wide), i.command("status", run.Id, "--follow"))
		}); err != nil {
			return nil, wrapRetryReceipt(err, retryStageDuringWait, receipt)
		}
		if startedDispatch, err := i.submit(run, consent); err != nil {
			if startedDispatch {
				partial := i.verificationReport(run)
				partial.Outcome, partial.Coverage, partial.Freshness = "unknown", "partial", freshness
				partial.RequestID, partial.Results = run.RequestId, run.Dispatch
				if noticeErr := i.verificationNotice(partial, func() error { return partial.RenderText(inv.Printer.Err) }); noticeErr != nil {
					err = errors.Join(err, noticeErr)
				}
			}
			return nil, wrapRetryReceipt(err, retryStageDuringWait, receipt)
		}
	}
	return i.viewVerification(run, detach, freshness)
}

func verificationRetryCommand(inv *cli.Invocation, run *pb.VerificationRun, consent, detach bool) string {
	args := []string{"--request-id", run.RequestId}
	if in := run.CaptureInputs; in != nil {
		args = append(args, "--dir", in.Dir, "--base", in.Base)
		if in.Working {
			args = append(args, "--working")
		}
		if in.Committed {
			args = append(args, "--committed")
		}
		for _, file := range in.IncludeUntracked {
			args = append(args, "--include-untracked="+file)
		}
		args = append(args, in.Selectors...)
	} else {
		args = append(args, "--snapshot", run.SnapshotSelector)
	}
	for _, target := range run.TargetSelectors {
		args = append(args, "--on="+target)
	}
	if run.RequireCurrent {
		args = append(args, "--require-current")
	}
	if consent {
		args = append(args, "--allow-transfer")
	}
	if detach {
		args = append(args, "--detach")
	}
	if inv.Changed("timeout") {
		args = append(args, "--timeout", inv.Duration("timeout").String())
	}
	args = append(args, "--")
	args = append(args, run.Command.Argv...)
	return verificationCommand("verify", run.Source, args...)
}

func (i integrations) viewVerification(run *pb.VerificationRun, detach bool, freshness string) (any, error) {
	if detach {
		report := i.verificationReport(run)
		report.Outcome, report.Freshness = "submitted", freshness
		pending := 0
		for _, worker := range run.Targets {
			switch run.Dispatch[worker].GetState() {
			case "pending", "preparing", "ready":
				pending++
			case "running", "passed", "failed", "timed_out":
			default:
				report.Outcome, report.Coverage = "unknown", "partial"
			}
		}
		if pending == len(run.Targets) {
			report.Outcome = "reserved"
		} else if pending > 0 {
			report.Outcome, report.Coverage = "unknown", "partial"
		}
		report.Results = run.Dispatch
		return report, nil
	}
	return i.observe(run, true, "", false)
}

func (i integrations) record(run *pb.VerificationRun, target string, row *pb.TargetResult) (*pb.TargetResult, error) {
	canonical, err := i.recordObservation(i.s.ctx, run.Id, target, row)
	if err == nil {
		if run.Dispatch == nil {
			run.Dispatch = make(map[string]*pb.TargetResult)
		}
		run.Dispatch[target] = canonical
	}
	return canonical, err
}

func (i integrations) recordObservation(ctx context.Context, runID, target string, row *pb.TargetResult) (*pb.TargetResult, error) {
	req := &pb.VerifyIntegrationRequest{Action: "record", Id: runID, Target: target, Observation: row}
	// The source and execution targets negotiate independent budgets. Even
	// the smallest legal source channel must be able to receive the verdict.
	if proto.Size(req) > contracts.MaxPlaintextPerChunk/2 {
		req.Observation = proto.CloneOf(row)
		req.Observation.Detail = "Diagnostic exceeds the portable message limit."
		if proto.Size(req) > contracts.MaxPlaintextPerChunk/2 {
			req.Observation.Directory = ""
			req.Observation.Platform = ""
		}
	}
	res, err := i.action(ctx, i.source, req)
	if err != nil {
		return nil, err
	}
	canonical := res.GetRun().GetDispatch()[target]
	if canonical == nil {
		return nil, errors.New("source returned no recorded result for " + target)
	}
	return canonical, nil
}

func (i integrations) refuseStaleSnapshot(id, freshness string) error {
	return cli.Newf(cli.CodeConflict, "snapshot is %s", freshness).
		WithExitCode(cli.ExitRefused).
		WithHint("inspect the snapshot with %s", i.command("status", id, "--files"))
}

func (i integrations) checkLaunchFreshness(snapshot string) error {
	info, err := i.inspect(&pb.InspectIntegrationRequest{Id: snapshot})
	if err != nil && i.s.ctx.Err() != nil {
		return err
	}
	if err != nil || info.GetSnapshot().GetId() != snapshot || info.GetFreshness() == "" {
		return i.refuseStaleSnapshot(snapshot, "unverifiable")
	}
	if info.Freshness != "current" {
		return i.refuseStaleSnapshot(snapshot, info.Freshness)
	}
	return nil
}

// Only the source persists dispatch observations. Sending earlier replies
// to another Worker would disclose them and could overflow its channel.
func targetLaunch(run *pb.VerificationRun) *pb.VerificationRun {
	return &pb.VerificationRun{
		Id: run.Id, Source: run.Source, Command: run.Command,
		Candidate: run.Candidate, ObjectFormat: run.ObjectFormat, Size: run.Size, Expires: run.Expires,
	}
}

type submissionPhase uint8

const (
	untouched submissionPhase = iota
	preparing
	starting
	acceptedStart
)

func (i integrations) submit(run *pb.VerificationRun, consent bool) (startedDispatch bool, err error) {
	if run.Dispatch == nil {
		run.Dispatch = make(map[string]*pb.TargetResult)
	}
	phases := make([]submissionPhase, len(run.Targets))
	defer func() {
		if err != nil {
			i.abortSubmission(run, phases)
		}
	}()
	var group errgroup.Group
	group.SetLimit(defaultWorkerProbeLimit)
	for index, target := range run.Targets {
		group.Go(func() error {
			if err := i.s.ctx.Err(); err != nil {
				return err
			}
			phases[index] = preparing
			return i.prepareTarget(run, target, consent)
		})
	}
	if err := group.Wait(); err != nil {
		return false, integrationFailure(err)
	}
	for index, target := range run.Targets {
		if _, err := i.record(run, target, &pb.TargetResult{State: "submitting"}); err != nil {
			return true, err
		}
		if run.RequireCurrent {
			if err := i.checkLaunchFreshness(run.SnapshotId); err != nil {
				return index > 0, err
			}
		}
		// A Worker may own the command as soon as it receives the start.
		phases[index] = starting
		res, err := i.action(i.s.ctx, target, &pb.VerifyIntegrationRequest{Action: "start", Id: run.Id, Run: targetLaunch(run)})
		if err != nil {

			return true, err
		}
		phases[index] = acceptedStart
		row := targetResult(res)
		run.Dispatch[target] = row
		if _, err := i.record(run, target, row); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (i integrations) abortSubmission(run *pb.VerificationRun, phases []submissionPhase) {
	ctx, stop := context.WithTimeout(context.WithoutCancel(i.s.ctx), 3*time.Second)
	defer stop()
	observations := make([]*pb.TargetResult, len(run.Targets))
	cancelRun := targetLaunch(run)

	var cleanup sync.WaitGroup
	for index, worker := range run.Targets {

		cleanup.Go(func() {
			row := &pb.TargetResult{State: "unknown"}
			switch phases[index] {
			case acceptedStart:
				return
			case starting: // A missing reply leaves command ownership unknown.
			case untouched:
				row.State, row.Cleanup = "skipped", "complete"
			case preparing:
				res, err := i.action(ctx, worker, &pb.VerifyIntegrationRequest{Action: "cancel", Id: run.Id, Run: cancelRun})
				if err == nil {
					row = targetResult(res)
				} else {
					row.Detail = "Could not confirm staging cleanup: " + err.Error()
				}
			}
			if recorded, err := i.recordObservation(ctx, run.Id, worker, row); err == nil {
				row = recorded
			}
			observations[index] = row
		})
	}
	cleanup.Wait()
	for index, row := range observations {
		if row != nil {
			run.Dispatch[run.Targets[index]] = row
		}
	}
}

type verificationPackReader struct {
	source workerCall
	run    *pb.VerificationRun
	offset int64
}

func (r *verificationPackReader) next(ctx context.Context) (*pb.InspectIntegrationResponse, error) {
	data := &pb.InspectIntegrationResponse{}
	if err := r.source.Call(ctx, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, &pb.InspectIntegrationRequest{Id: r.run.SnapshotId, ExportPack: true, Offset: r.offset}, data); err != nil {
		return nil, err
	}
	n := int64(len(data.Chunk))
	remaining := r.run.Size - r.offset
	if n > remaining {
		return nil, errors.New("source returned bytes beyond the candidate size")
	}
	if n == 0 || data.Eof != (n == remaining) {
		return nil, io.ErrUnexpectedEOF
	}
	r.offset += n
	return data, nil
}

func (i integrations) prepareTarget(run *pb.VerificationRun, target string, consent bool) error {
	return withWorkerChannel(i.s.ctx, i.s.c, target, func(w workerCall) error {
		const method = rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure
		var opened pb.VerifyIntegrationResponse
		if err := w.Call(i.s.ctx, method, &pb.VerifyIntegrationRequest{Action: "prepare", Run: targetLaunch(run), Id: run.Id, AllowTransfer: consent}, &opened); err != nil {
			return err
		}
		if opened.ChunkLimit <= 0 {
			return errors.New("target returned no upload budget")
		}
		err := withWorkerChannel(i.s.ctx, i.s.c, i.source, func(source workerCall) error {
			reader := verificationPackReader{source: source, run: run}
			for reader.offset < run.Size {
				pos := reader.offset
				data, err := reader.next(i.s.ctx)
				if err != nil {
					return err
				}
				for len(data.Chunk) > 0 {
					n := min(int(opened.ChunkLimit), len(data.Chunk))
					if err := w.Call(i.s.ctx, method, &pb.VerifyIntegrationRequest{Action: "append", Id: run.Id, Chunk: data.Chunk[:n], Offset: pos}, &pb.VerifyIntegrationResponse{}); err != nil {
						return err
					}
					pos += int64(n)
					data.Chunk = data.Chunk[n:]
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		var ready pb.VerifyIntegrationResponse
		if err = w.Call(i.s.ctx, method, &pb.VerifyIntegrationRequest{Action: "ready", Id: run.Id}, &ready); err != nil {
			return err
		}
		if ready.State != "ready" {
			return errors.New("target did not confirm preparation")
		}
		return nil
	})
}

func targetResult(v *pb.VerifyIntegrationResponse) *pb.TargetResult {
	return &pb.TargetResult{State: v.State, Detail: v.Detail, ExitCode: v.ExitCode, Cleanup: v.Cleanup, Platform: v.Platform, Directory: v.Directory}
}

var errVerificationWaitDeadline = errors.New("verification viewer wait expired")

// Serial IPC tests advance the viewer clock while a Worker request is pending.
var verificationWaitClock quartz.Clock

func (i integrations) verificationWaitError(id string, err error) error {
	if err == nil {
		return nil
	}
	ctx := i.s.ctx
	if cli.Interrupted(ctx) {
		_ = i.s.inv.Printer.Notice("Resume  %s\nCancel  %s", i.command("status", id, "--follow"), i.command("cancel", id))
		return &cli.ExitStatus{Code: cli.ExitInterrupted}
	}
	var verdict *cli.ExitStatus
	if errors.Is(context.Cause(ctx), errVerificationWaitDeadline) && !errors.As(err, &verdict) {
		return cli.Newf(cli.CodeTimeout, "stopped waiting for run %s", id).
			WithHint("resume with %s", i.command("status", id, "--follow"))
	}
	return err
}

func runIntegrationStatus(inv *cli.Invocation) (_ any, returnedErr error) {
	following := boolFlag(inv, "follow")
	var timeout time.Duration
	if inv.Changed("timeout") {
		timeout = inv.Duration("timeout")
	}
	if inv.Changed("timeout") && (!following || timeout < 0) {
		return nil, cli.Usagef("use a non-negative --timeout with --follow")
	}
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.close()
	id := inv.Arg("id")
	if timeout > 0 {
		ctx, cancel := withClockTimeoutCause(i.s.ctx, verificationWaitClock, timeout, "verification.wait", errVerificationWaitDeadline)
		defer cancel()
		i.s.ctx = ctx
	}
	if following {
		defer func() { returnedErr = i.verificationWaitError(id, returnedErr) }()
	}
	info, err := i.inspect(&pb.InspectIntegrationRequest{Id: id})
	if i.s.ctx.Err() != nil {
		return nil, i.s.ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if info.Snapshot != nil && info.Run == nil {
		if following || inv.Changed("on") || inv.Changed("logs") {
			return nil, cli.Usagef("this option needs a verification run")
		}
		report := snapshotReport{PreviewIntegrationResponse: info.Snapshot, Worker: i.source, Freshness: info.Freshness, wide: inv.Printer.Wide, route: sessionRoute(i.s)}
		if boolFlag(inv, "files") {
			for {
				part, err := i.inspect(&pb.InspectIntegrationRequest{Id: report.Id, Files: true, Offset: int64(len(report.Files))})
				if err != nil {
					return nil, err
				}
				report.Files = append(report.Files, part.Files...)
				if part.Eof {
					break
				}
				if len(part.Files) == 0 {
					return nil, io.ErrUnexpectedEOF
				}
			}
		}
		return report, nil
	}
	run := info.Run
	if run == nil {
		return nil, errors.New("source returned no snapshot or verification run")
	}
	id = run.Id
	if boolFlag(inv, "files") {
		return nil, cli.Usagef("--files needs a snapshot ID")
	}
	on := ""
	if inv.Changed("on") {
		if strings.TrimSpace(stringFlag(inv, "on")) == "" {
			return nil, cli.Usagef("--on is empty")
		}
		on, err = i.s.resolveOptionalWorker(stringFlag(inv, "on"))
		if err != nil {
			return nil, err
		}
		if !slices.Contains(run.Targets, on) {
			return nil, cli.Usagef("Worker is not a run target")
		}
	}
	return i.observe(run, following, on, boolFlag(inv, "logs"))
}

func runIntegrationCancel(inv *cli.Invocation) (any, error) {
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.close()
	info, err := i.inspect(&pb.InspectIntegrationRequest{Id: inv.Arg("id")})
	if err != nil {
		return nil, err
	}
	if info.Run == nil {
		return nil, cli.Usagef("cancel needs a verification run")
	}
	return i.cancelVerification(info.Run, info.Freshness)
}

func runIntegrationForget(inv *cli.Invocation) (any, error) {
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.close()
	id := inv.Arg("id")
	if !strings.HasPrefix(id, "s_") {
		info, err := i.inspect(&pb.InspectIntegrationRequest{Id: id})
		if err != nil {
			return nil, err
		}
		if info.Run == nil {
			return nil, cli.Usagef("expected a snapshot or run ID")
		}
		id = info.Run.Id
		if err = i.forgetTargets(info.Run); err != nil {
			return nil, err
		}
	}
	if _, err = i.inspect(&pb.InspectIntegrationRequest{Id: id, Forget: true}); err != nil {
		return nil, err
	}
	return map[string]string{"forgotten": id}, nil
}

func (i integrations) forgetTargets(run *pb.VerificationRun) error {
	for _, worker := range run.Targets {
		res, err := i.action(i.s.ctx, worker, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id, Offset: -1})
		if err != nil {
			if cli.FromError(err).Code == cli.CodeNotFound && isCompletedCheck(run.Dispatch[worker].GetState()) && run.Dispatch[worker].GetCleanup() != "unconfirmed" {
				continue
			}
			return err
		}
		if !isCompletedCheck(res.State) || res.Cleanup == "unconfirmed" {
			return cli.Newf(cli.CodeConflict, "run %s is %s on Worker %s", run.Id, res.State, worker).
				WithExitCode(cli.ExitRefused).
				WithHint("inspect the run with %s", i.command("status", run.Id))
		}
		row, err := i.record(run, worker, targetResult(res))
		if err != nil {
			return err
		}
		if !isCompletedCheck(row.State) || row.Cleanup == "unconfirmed" {
			return cli.Newf(cli.CodeConflict, "source could not confirm inactivity of run %s on Worker %s", run.Id, worker).
				WithExitCode(cli.ExitRefused)
		}
	}
	for _, worker := range run.Targets {
		_, err := i.action(i.s.ctx, worker, &pb.VerifyIntegrationRequest{Action: "forget", Id: run.Id})
		if err != nil && cli.FromError(err).Code != cli.CodeNotFound {
			return err
		}
	}
	return nil
}

func (i integrations) cancelVerification(run *pb.VerificationRun, freshness string) (any, error) {
	report := i.verificationReport(run)
	report.Freshness = freshness
	report.Outcome = "cancellation_acknowledged"
	for _, worker := range run.Targets {
		observation := i.cancelTarget(run, worker)
		report.addObservation(worker, observation)
		if observation.cancellation == "unconfirmed" || !observation.reachable {
			report.Coverage = "partial"
		}
	}
	code := cli.ExitOK
	if report.Coverage == "partial" {
		report.Outcome = "cancellation_partial"
		code = cli.ExitUnavailable
	}
	return i.printVerification(report, code)
}

func (i integrations) cancelTarget(run *pb.VerificationRun, worker string) targetObservation {
	res, err := i.action(i.s.ctx, worker, &pb.VerifyIntegrationRequest{Action: "cancel", Id: run.Id, Run: targetLaunch(run)})
	if err != nil {
		row := &pb.TargetResult{State: "unknown"}
		if saved := run.Dispatch[worker]; isCompletedCheck(saved.GetState()) {
			row = proto.CloneOf(saved)
		}
		row.Detail = strings.TrimSpace(row.Detail + " Could not confirm cancellation: " + err.Error())
		return targetObservation{result: row, cancellation: "unconfirmed"}
	}
	row := targetResult(res)
	recorded, err := i.record(run, worker, row)
	if err == nil {
		row = recorded
	} else {
		row.Detail = strings.TrimSpace(row.Detail + " Could not record the acknowledgement: " + err.Error())
	}
	observation := targetObservation{result: row, reachable: err == nil, cancellation: "unconfirmed"}
	switch row.State {
	case "running":
		observation.cancellation = "requested"
	case "cancelled":
		observation.cancellation = "confirmed"
	case "passed", "failed", "timed_out", "skipped":
		observation.cancellation = "already_finished"
	}
	return observation
}

func (i integrations) observe(run *pb.VerificationRun, follow bool, on string, logs bool) (any, error) {
	if run.Dispatch == nil {
		run.Dispatch = make(map[string]*pb.TargetResult)
	}
	var previous map[string]*pb.TargetResult
	for {
		report := i.verificationReport(run)

		active, failed, timedOut, skipped := false, false, false, false
		rows := make([]targetObservation, len(run.Targets))
		var observations errgroup.Group
		observations.SetLimit(defaultWorkerProbeLimit)
		for index, worker := range run.Targets {
			observations.Go(func() error {
				rows[index].result, rows[index].reachable = i.observeTarget(run, worker)
				return i.s.ctx.Err()
			})
		}
		if err := observations.Wait(); err != nil {
			return nil, err
		}
		for index, worker := range run.Targets {
			row, live := rows[index].result, rows[index].reachable
			if live && row.State != "unknown" {
				run.Dispatch[worker] = row
			}
			if err := i.s.ctx.Err(); err != nil {
				return nil, err
			}
			report.Results[worker] = row
			switch row.State {
			case "passed":
			case "skipped":
				skipped = true
			case "failed", "cancelled":
				failed = true
			case "timed_out":
				timedOut = true
			case "running", "ready", "preparing":
				active = true
			default:
				report.Coverage = "partial"
			}
		}
		if !active || !follow || report.Coverage == "partial" {
			report.logTarget = on
			info, err := i.inspect(&pb.InspectIntegrationRequest{Id: run.Id})
			if err != nil && run.RequireCurrent && i.s.ctx.Err() != nil {
				return nil, i.s.ctx.Err()
			}
			if err == nil && info.Freshness != "" {
				report.Freshness = info.Freshness
			} else if err != nil {
				report.FreshnessError = err.Error()
			}
			for index, worker := range run.Targets {
				observation := rows[index]
				if (on == "" || on == worker) && (logs || observation.result.State == "failed") {
					i.readVerificationLogs(&observation, report.ID, worker, logs)
					report.addObservation(worker, observation)
				}
			}
			if err := i.s.ctx.Err(); err != nil && !errors.Is(context.Cause(i.s.ctx), errVerificationWaitDeadline) {
				return nil, err
			}
			code := cli.ExitOK
			switch {
			case report.Coverage == "partial":
				report.Outcome = "unknown"
				code = cli.ExitUnavailable
			case active:
				report.Outcome = "running"
			case timedOut:
				report.Outcome = "timed_out"
				code = cli.ExitWaitEnded
			case failed:
				report.Outcome = "failed"
				code = cli.ExitFailure
			case skipped:
				report.Outcome = "skipped"
				code = cli.ExitFailure
			case run.RequireCurrent && report.Freshness != "current":
				report.Outcome = "unverifiable"
				if report.Freshness == "stale" {
					report.Outcome = "stale"
				}
				code = cli.ExitRefused
			default:
				report.Outcome = "passed"
			}
			if !follow {
				code = cli.ExitOK
			}
			return i.printVerification(report, code)
		}
		for _, worker := range run.Targets {
			row := report.Results[worker]
			last := previous[worker]
			if last.GetState() == row.State && last.GetCleanup() == row.Cleanup {
				continue
			}
			event := struct {
				Kind   string           `json:"kind"`
				RunID  string           `json:"run_id"`
				Worker string           `json:"worker"`
				Result *pb.TargetResult `json:"result"`
			}{Kind: "verification.progress", RunID: run.Id, Worker: worker, Result: row}
			if err := i.verificationNotice(event, func() error {
				return i.s.inv.Printer.Notice("%s  %s", verificationDisplayID(worker, report.wide), row.State)
			}); err != nil {
				return nil, err
			}
		}
		previous = report.Results
		select {
		case <-i.s.ctx.Done():
			return nil, i.s.ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (i integrations) observeTarget(run *pb.VerificationRun, worker string) (*pb.TargetResult, bool) {
	saved := run.Dispatch[worker]
	res, err := i.action(i.s.ctx, worker, &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id, Offset: -1})
	live := err == nil
	if live {
		row := targetResult(res)
		if proto.Equal(row, saved) {
			return saved, true
		}
		recorded, err := i.recordObservation(i.s.ctx, run.Id, worker, row)
		if err == nil {
			return recorded, true
		}
		if isCompletedCheck(saved.GetState()) {
			return saved, true
		}
		return &pb.TargetResult{State: "unknown", Detail: err.Error()}, true
	}
	if isCompletedCheck(saved.GetState()) {
		return saved, false
	}
	return &pb.TargetResult{State: "unknown", Detail: err.Error()}, false
}

func (i integrations) readVerificationLogs(row *targetObservation, id, worker string, full bool) {
	if !row.reachable || i.s.ctx.Err() != nil {
		row.availability = "unavailable"
		return
	}
	req := &pb.VerifyIntegrationRequest{Action: "status", Id: id, LogTail: !full}
	var b strings.Builder
	for {
		req.Offset = int64(b.Len())
		page, err := i.action(i.s.ctx, worker, req)
		if err == nil {
			if page.LogsUnavailable {
				row.availability = "unavailable"
				break
			}
			b.Write(page.Logs)
			if page.Eof {
				row.availability = "available"
				if page.Truncated {
					row.availability = "truncated"
				}
				break
			}
			if len(page.Logs) > 0 {
				continue
			}
			err = io.ErrUnexpectedEOF
		}
		if b.Len() == 0 {
			row.availability = "unavailable"
		} else {
			row.availability = "partial"
		}
		row.logError = err.Error()
		break
	}
	output := b.String()
	if !full && len(output) > 2048 {
		output = output[len(output)-2048:]
	}
	row.logs = output
}

func (i integrations) printVerification(report verificationReport, code int) (any, error) {
	if err := i.s.inv.Printer.Record(report); err != nil {
		return nil, err
	}
	if code != cli.ExitOK {
		return nil, &cli.ExitStatus{Code: code}
	}
	return nil, nil
}

func isCompletedCheck(state string) bool {
	switch state {
	case "passed", "failed", "cancelled", "timed_out", "skipped":
		return true
	default:
		return false
	}
}
