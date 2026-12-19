package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"google.golang.org/protobuf/proto"
)

type snapshotReport struct {
	*pb.PreviewIntegrationResponse
	Worker    string              `json:"worker"`
	Freshness string              `json:"freshness,omitempty"`
	Files     []*pb.CandidateFile `json:"files,omitempty"`
}

func (r snapshotReport) QuietLines() []string {
	if r.Id == "" {
		return nil
	}
	return []string{r.Id}
}
func (r snapshotReport) RenderText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s@%s  %s\n", r.Id, r.Worker, r.Inputs.Base, cli.ShortID(r.Base), r.Freshness)
	for i, row := range r.Checkouts {
		state := "not checked"
		if i < len(r.Steps) {
			v := r.Steps[i]
			state = v.State + " " + strings.Join(v.Paths, ", ") + " " + v.Detail
		}
		fmt.Fprintf(&b, "%d  %s  %s  %s\n", i+1, row.Path, cli.ShortID(row.Head), state)
		for _, file := range row.Untracked {
			label := "excluded"
			if slices.Contains(r.Inputs.IncludeUntracked, file) {
				label = "included"
			}
			fmt.Fprintf(&b, "   %s  %s\n", label, file)
		}
		if r.Inputs.Committed && len(row.Staged)+len(row.Unstaged) > 0 {
			b.WriteString("   Local edits excluded.\n")
		}
	}
	if r.Refusal != "" {
		b.WriteString(r.Refusal + "\n")
	}
	if r.Id != "" {
		fmt.Fprintf(&b, "Candidate %s · %d bytes · expires %s\n", r.Candidate, r.Size, time.Unix(r.Expires, 0).UTC().Format(time.RFC3339))
		for _, file := range r.Files {
			fmt.Fprintf(&b, "%d  %s  %s\n", file.Size, file.Reason, file.Path)
		}
		fmt.Fprintf(&b, "Next  leapmux worktree verify --worker id:%s --snapshot %s -- <program> [args...]\n", r.Worker, r.Id)
	}
	_, err := io.WriteString(w, termsanitize.Text(b.String()))
	return err
}

type integrations struct {
	s      *session
	source string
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
	return integrations{s, source}, nil
}
func (i integrations) call(worker, method string, in, out proto.Message) error {
	ctx, cancel := context.WithTimeout(i.s.ctx, 5*time.Minute)
	defer cancel()
	return callInnerRPC(ctx, i.s.c, worker, method, in, out, untimedIPCLane)
}
func (i integrations) inspect(req *pb.InspectIntegrationRequest) (*pb.InspectIntegrationResponse, error) {
	res := &pb.InspectIntegrationResponse{}
	err := i.call(i.source, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, req, res)
	return res, err
}
func (i integrations) action(worker string, req *pb.VerifyIntegrationRequest) (*pb.VerifyIntegrationResponse, error) {
	res := &pb.VerifyIntegrationResponse{}
	err := i.call(worker, rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure, req, res)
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
	dir, err := i.s.resolveGitDir(i.source)
	if err != nil {
		return snapshotReport{}, err
	}
	in.Dir = dir
	res := &pb.PreviewIntegrationResponse{}
	err = i.call(i.source, rpc.WorkerDevelopmentServicePreviewIntegrationProcedure, &pb.PreviewIntegrationRequest{Inputs: in}, res)
	if err != nil {
		return snapshotReport{}, err
	}
	report := snapshotReport{PreviewIntegrationResponse: res, Worker: i.source, Freshness: "current"}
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
	defer i.s.Close()
	return i.preview(in)
}

type verificationReport struct {
	ID        string                      `json:"run_id,omitempty"`
	Snapshot  string                      `json:"snapshot_id"`
	Candidate string                      `json:"candidate"`
	Source    string                      `json:"source"`
	Targets   []string                    `json:"targets"`
	Results   map[string]*pb.TargetResult `json:"results,omitempty"`
	Logs      map[string]string           `json:"logs,omitempty"`
	Coverage  string                      `json:"coverage"`
	Freshness string                      `json:"freshness"`
	Outcome   string                      `json:"outcome"`
	Size      int64                       `json:"size"`
}

func (v verificationReport) QuietLines() []string { return []string{v.ID} }
func (v verificationReport) RenderText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s · %s · %s · %s · %s\n", v.ID, v.Outcome, v.Snapshot, v.Candidate, v.Coverage, v.Freshness)
	fmt.Fprintf(&b, "Source %s · candidate %d bytes\n", v.Source, v.Size)
	for _, target := range v.Targets {
		row := v.Results[target]
		fmt.Fprintf(&b, "%s  %s  %s", target, row.GetPlatform(), row.GetState())
		if row != nil && row.ExitCode != nil {
			fmt.Fprintf(&b, "  exit %d", row.GetExitCode())
		}
		fmt.Fprintf(&b, "  cleanup %s  %s\n", row.GetCleanup(), row.GetDetail())
		if output := v.Logs[target]; output != "" {
			b.WriteString(output + "\n")
		}
	}
	if v.ID != "" {
		fmt.Fprintf(&b, "Resume  leapmux worktree status %s --worker id:%s --follow\n", v.ID, v.Source)
	}
	_, err := io.WriteString(w, termsanitize.Text(b.String()))
	return err
}

func runVerify(inv *cli.Invocation) (any, error) {
	selectors, argv, err := splitCommand(inv)
	if err != nil {
		return nil, err
	}
	snapshot := stringFlag(inv, "snapshot")
	var in *pb.WorktreeInputs
	if inv.Changed("snapshot") {
		if snapshot == "" || len(selectors) > 0 || inv.Changed("base") || inv.Changed("committed") || inv.Changed("working") || inv.Changed("include-untracked") || inv.Changed("dir") {
			return nil, cli.Usagef("use a saved snapshot or provide new inputs")
		}
	} else {
		if inv.Changed("on") || inv.Changed("dry-run") {
			return nil, cli.Usagef("preview first and supply --snapshot with --on or --dry-run")
		}
		in, err = captureInputs(inv, selectors)
		if err != nil {
			return nil, err
		}
	}
	id, _, err := ensureRequestID(inv)
	if err != nil {
		return nil, err
	}
	dry := boolFlag(inv, "dry-run")
	if dry && (boolFlag(inv, "detach") || inv.Printer.Format == cli.FormatQuiet) {
		return nil, cli.Usagef("dry runs have no run ID")
	}
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.s.Close()
	var snap *pb.PreviewIntegrationResponse
	freshness := "current"
	if in != nil {
		preview, err := i.preview(in)
		if err != nil {
			return nil, err
		}
		snap = preview.PreviewIntegrationResponse
	} else {
		info, err := i.inspect(&pb.InspectIntegrationRequest{Id: snapshot})
		if err != nil {
			return nil, err
		}
		if info.Snapshot == nil {
			return nil, cli.Usagef("expected a snapshot ID")
		}
		snap = info.Snapshot
		freshness = info.Freshness
	}
	run := &pb.VerificationRun{SnapshotId: snap.Id, Source: i.source, Command: &pb.ProcessSpec{Argv: argv, TimeoutMs: inv.Duration("timeout").Milliseconds()}, RequestId: id, RequireCurrent: boolFlag(inv, "require-current"), Candidate: snap.Candidate, Size: snap.Size}
	consent := boolFlag(inv, "allow-transfer")
	for _, target := range inv.StringArray("on") {
		if strings.TrimSpace(target) == "" {
			return nil, cli.Usagef("--on is empty")
		}
		worker, err := i.s.resolveOptionalWorker(target)
		if err != nil {
			return nil, err
		}
		if slices.Contains(run.Targets, worker) {
			return nil, cli.Usagef("duplicate execution Worker")
		}
		if worker != i.source && !consent && !dry {
			return nil, cli.Newf(cli.CodeConflict, "sending snapshot %s to %s requires --allow-transfer", snap.Id, worker).WithExitCode(cli.ExitRefused)
		}
		run.Targets = append(run.Targets, worker)
	}
	if len(run.Targets) == 0 {
		run.Targets = []string{i.source}
	}
	if run.RequireCurrent && freshness != "current" {
		return nil, cli.Newf(cli.CodeConflict, "snapshot is %s", freshness).WithExitCode(cli.ExitRefused)
	}
	for _, worker := range run.Targets {
		if _, err = i.action(worker, &pb.VerifyIntegrationRequest{Action: "preflight"}); err != nil {
			return nil, err
		}
	}
	if dry {
		return verificationReport{Snapshot: snap.Id, Source: i.source, Targets: run.Targets, Size: snap.Size, Candidate: snap.Candidate, Outcome: "dry_run", Coverage: "complete", Freshness: freshness}, nil
	}
	if inv.Printer.Format == cli.FormatText {
		if err = inv.Printer.Notice("Snapshot %s · %d bytes · %s → %s", snap.Id, snap.Size, i.source, strings.Join(run.Targets, ", ")); err != nil {
			return nil, err
		}
	}
	reserved, err := i.action(i.source, &pb.VerifyIntegrationRequest{Action: "reserve", Run: run, AllowTransfer: consent})
	if err != nil {
		return nil, cli.FromError(err).WithHint("Check request %s using the same snapshot %s and --request-id before retrying", id, snap.Id)
	}
	run = reserved.Run
	if inv.Printer.Format == cli.FormatText {
		if err = inv.Printer.Notice("Run %s · resume with leapmux worktree status %s --worker id:%s --follow", run.Id, run.Id, i.source); err != nil {
			return nil, err
		}
	}
	if reserved.State != "existing" {
		if err = i.submit(run, consent); err != nil {
			return nil, cli.FromError(err).WithHint("Check leapmux worktree status %s --worker id:%s before retrying", run.Id, i.source)
		}
	}
	if boolFlag(inv, "detach") {
		return verificationReport{ID: run.Id, Snapshot: run.SnapshotId, Source: i.source, Targets: run.Targets, Candidate: run.Candidate, Size: run.Size, Outcome: "submitted", Coverage: "complete", Freshness: freshness}, nil
	}
	return i.observe(run, true, "", false)
}

func (i integrations) record(run *pb.VerificationRun, target string, row *pb.TargetResult) error {
	_, err := i.action(i.source, &pb.VerifyIntegrationRequest{Action: "record", Id: run.Id, Target: target, Observation: row})
	return err
}

func (i integrations) submit(run *pb.VerificationRun, consent bool) error {
	for _, target := range run.Targets {
		if err := i.prepareTarget(run, target, consent); err != nil {
			for _, worker := range run.Targets {
				if result, e := i.action(worker, &pb.VerifyIntegrationRequest{Action: "cancel", Id: run.Id, Run: run}); e == nil {
					_ = i.record(run, worker, targetResult(result))
				}
			}
			return err
		}
	}
	for _, target := range run.Targets {
		if err := i.record(run, target, &pb.TargetResult{State: "submitting"}); err != nil {
			return err
		}
		res, err := i.action(target, &pb.VerifyIntegrationRequest{Action: "start", Id: run.Id, Run: run})
		if err != nil {
			_ = i.record(run, target, &pb.TargetResult{State: "unknown"})
			return err
		}
		if err = i.record(run, target, targetResult(res)); err != nil {
			return err
		}
	}
	return nil
}

func (i integrations) prepareTarget(run *pb.VerificationRun, target string, consent bool) error {
	return withWorkerChannel(i.s.ctx, i.s.c, target, func(w workerCall) error {
		const method = rpc.WorkerDevelopmentServiceVerifyIntegrationProcedure
		var opened pb.VerifyIntegrationResponse
		if err := w.Call(i.s.ctx, method, &pb.VerifyIntegrationRequest{Action: "prepare", Run: run, Id: run.Id, AllowTransfer: consent}, &opened); err != nil {
			return err
		}
		if opened.ChunkLimit <= 0 {
			return errors.New("target returned no upload budget")
		}
		err := withWorkerChannel(i.s.ctx, i.s.c, i.source, func(source workerCall) error {
			for pos := int64(0); pos < run.Size; {
				var data pb.InspectIntegrationResponse
				if err := source.Call(i.s.ctx, rpc.WorkerDevelopmentServiceInspectIntegrationProcedure, &pb.InspectIntegrationRequest{Id: run.SnapshotId, ExportPack: true, Offset: pos}, &data); err != nil {
					return err
				}
				if len(data.Chunk) == 0 {
					return io.ErrUnexpectedEOF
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
	return &pb.TargetResult{State: v.State, Detail: v.Detail, ExitCode: v.ExitCode, Cleanup: v.Cleanup, Platform: v.Platform}
}

func runIntegrationStatus(inv *cli.Invocation) (any, error) {
	i, err := integrationSession(inv)
	if err != nil {
		return nil, err
	}
	defer i.s.Close()
	id := inv.Arg("id")
	info, err := i.inspect(&pb.InspectIntegrationRequest{Id: id})
	if err != nil {
		return nil, err
	}
	verb := inv.Command.Name()
	if verb == "forget" {
		if info.Run != nil {
			for _, t := range info.Run.Targets {
				if _, err = i.action(t, &pb.VerifyIntegrationRequest{Action: "forget", Id: info.Run.Id}); err != nil && cli.FromError(err).Code != cli.CodeNotFound {
					return nil, err
				}
			}
		}
		if _, err = i.inspect(&pb.InspectIntegrationRequest{Id: id, Forget: true}); err != nil {
			return nil, err
		}
		return map[string]string{"forgotten": id}, nil
	}
	if info.Snapshot != nil {
		if verb != "status" || boolFlag(inv, "follow") || inv.Changed("on") || inv.Changed("logs") {
			return nil, cli.Usagef("this option needs a verification run")
		}
		report := snapshotReport{PreviewIntegrationResponse: info.Snapshot, Worker: i.source, Freshness: info.Freshness}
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
	if verb == "cancel" {
		var failures []error
		for _, worker := range run.Targets {
			v, err := i.action(worker, &pb.VerifyIntegrationRequest{Action: "cancel", Id: run.Id, Run: run})
			if err == nil {
				err = i.record(run, worker, targetResult(v))
			}
			if err != nil {
				failures = append(failures, err)
			}
		}
		if len(failures) > 0 {
			return nil, errors.Join(failures...)
		}
		return i.observe(run, false, "", false)
	}
	if boolFlag(inv, "files") {
		return nil, cli.Usagef("--files needs a snapshot ID")
	}
	on := ""
	if inv.Changed("on") {
		on, err = i.s.resolveOptionalWorker(stringFlag(inv, "on"))
		if err != nil {
			return nil, err
		}
		if !slices.Contains(run.Targets, on) {
			return nil, cli.Usagef("Worker is not a run target")
		}
	}
	if timeout := inv.Duration("timeout"); timeout > 0 {
		var cancel context.CancelFunc
		i.s.ctx, cancel = context.WithTimeout(i.s.ctx, timeout)
		defer cancel()
	}
	return i.observe(run, boolFlag(inv, "follow"), on, boolFlag(inv, "logs"))
}

func (i integrations) observe(run *pb.VerificationRun, follow bool, on string, logs bool) (any, error) {
	report := verificationReport{ID: run.Id, Snapshot: run.SnapshotId, Candidate: run.Candidate, Source: i.source, Size: run.Size, Targets: run.Targets, Results: map[string]*pb.TargetResult{}, Logs: map[string]string{}}
	for {
		active, failed, timeout := false, false, false
		report.Coverage = "complete"
		for _, worker := range run.Targets {
			req := &pb.VerifyIntegrationRequest{Action: "status", Id: run.Id, Offset: -1}
			res, err := i.action(worker, req)
			if err != nil {
				if i.s.ctx.Err() != nil {
					return nil, i.s.ctx.Err()
				}
				saved := run.Dispatch[worker]
				if saved != nil && isCompletedCheck(saved.State) {
					report.Results[worker] = saved
					if saved.State != "passed" {
						failed = true
					}
					if logs {
						report.Logs[worker] = "Retained logs unavailable."
					}
					continue
				}
				report.Coverage = "partial"
				report.Results[worker] = &pb.TargetResult{State: "unknown", Detail: err.Error()}
				continue
			}
			row := targetResult(res)
			if last := report.Results[worker]; !proto.Equal(row, last) {
				if err = i.record(run, worker, row); err != nil {
					return nil, err
				}
				report.Results[worker] = row
				run.Dispatch[worker] = row
			}
			switch row.State {
			case "passed":
			case "timed_out":
				timeout = true
			case "running":
				active = true
			case "preparing", "ready", "interrupted":
				report.Coverage = "partial"
			default:
				failed = true
			}
			if (logs || row.State == "failed") && (on == "" || on == worker) && row.State != "running" {
				var b strings.Builder
				for {
					req.Offset = int64(b.Len())
					page, err := i.action(worker, req)
					if err != nil {
						return nil, err
					}
					b.Write(page.Logs)
					if page.Eof {
						if page.Truncated {
							b.WriteString("\n[log truncated]")
						}
						break
					}
					if len(page.Logs) == 0 {
						return nil, io.ErrUnexpectedEOF
					}
				}
				output := b.String()
				if !logs && len(output) > 2048 {
					output = output[len(output)-2048:]
				}
				report.Logs[worker] = output
			}
		}
		if !active || !follow || report.Coverage == "partial" {
			info, err := i.inspect(&pb.InspectIntegrationRequest{Id: run.Id})
			if err != nil {
				return nil, err
			}
			report.Freshness = info.Freshness
			code := 0
			switch {
			case report.Coverage == "partial":
				report.Outcome = "unknown"
				code = cli.ExitUnavailable
			case active:
				report.Outcome = "running"
			case timeout:
				report.Outcome = "timed_out"
				code = cli.ExitWaitEnded
			case failed:
				report.Outcome = "failed"
				code = cli.ExitFailure
			case run.RequireCurrent && info.Freshness != "current":
				report.Outcome = "stale"
				code = cli.ExitRefused
			default:
				report.Outcome = "passed"
			}
			if err = i.s.inv.Printer.Record(report); err != nil {
				return nil, err
			}
			if follow && code != 0 {
				return nil, &cli.ExitStatus{Code: code}
			}
			return nil, nil
		}
		select {
		case <-i.s.ctx.Done():
			return nil, cli.Newf(cli.CodeTimeout, "wait ended, inspect run %s", run.Id)
		case <-time.After(time.Second):
		}
	}
}
func isCompletedCheck(state string) bool {
	return state == "passed" || state == "failed" || state == "cancelled" || state == "timed_out"
}
