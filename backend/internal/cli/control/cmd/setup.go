package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"
)

func newSetupCommand() *cobra.Command {
	root := cli.NewLeaf(cli.Leaf{Use: "setup", Examples: []cli.Example{{Command: "leapmux setup"}, {Command: "leapmux setup --worker name:build-box --path --dry-run --json"}}, Short: "Select, review, and install developer tools on this computer or Workers", Mutates: true, QuietUnsupported: true, Flags: addSetupFlags, Run: func(inv *cli.Invocation) (any, error) { return runSetup(inv, false) }})
	status := withSshPolicy(cli.NewLeaf(cli.Leaf{Use: "status", Examples: []cli.Example{{Command: "leapmux setup status"}}, Short: "Inspect installed tools and outstanding recovery actions", Flags: addDestinationFlags, Run: func(inv *cli.Invocation) (any, error) { return setupStatus(inv, false) }}), commandSshPolicy{temporary: temporarySshAllow})
	root.AddCommand(status, newSetupRepair(), newSetupRecovery("history"), newSetupRecovery("result"), newSetupRecovery("resume"), newSetupRecovery("retire"), newSetupRecovery("verify"), newSetupProfile(), newSetupReconcile())
	cli.MarkLocalUnlessFlags(root, "worker", "ssh", "all-destinations")
	return withSshPolicy(root, commandSshPolicy{temporary: temporarySshDryRun})
}

// AddCompletionManagement registers installed-file management under the raw
// generator. Only the generator itself rejects remote routes.
func AddCompletionManagement(root *cobra.Command) {
	for _, verb := range []string{"status", "install", "uninstall"} {
		leaf := cli.NewLeaf(cli.Leaf{Use: verb + " [shell]", Examples: []cli.Example{{Command: "leapmux completion " + verb + " zsh"}}, Short: map[string]string{"status": "Inspect completion scripts and startup files", "install": "Review and install shell completion", "uninstall": "Review and remove owned completion files"}[verb], Mutates: verb != "status", QuietUnsupported: true,
			Args: map[string]string{"shell": "shell family; defaults to the installed default shell"},
			Flags: func(f *pflag.FlagSet) {
				addDestinationFlags(f)
				f.StringArray("shell", nil, "select a shell family; repeat for multiple shells")
				f.Bool("all-shells", false, "select every detected shell")
				if verb != "status" {
					addApplyFlags(f)
					f.StringArray("startup-file", nil, "enable startup edits for a shell")
					f.StringArray("no-startup-file", nil, "omit startup edits for a shell")
				}
			},
			Run: func(inv *cli.Invocation) (any, error) {
				if verb == "status" {
					return setupStatus(inv, true)
				}
				return runSetup(inv, true)
			},
		})
		cli.MarkLocalUnlessFlags(leaf, "worker", "ssh", "all-destinations")
		policy := temporarySshDryRun
		if verb == "status" {
			policy = temporarySshAllow
		}
		root.AddCommand(withSshPolicy(leaf, commandSshPolicy{temporary: policy}))
	}
}

// A recovery uses one operation and one unit. A repeated scalar would
// silently replace part of the requested scope.
type repairArgument struct {
	flag, value string
	supplied    bool
}

func (v *repairArgument) Set(s string) error {
	if v.supplied {
		return fmt.Errorf("--%s can be supplied only once", v.flag)
	}
	v.value, v.supplied = s, true
	return nil
}
func (v *repairArgument) String() string { return v.value }
func (*repairArgument) Type() string     { return "string" }
func newSetupRepair() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{Use: "repair", Examples: []cli.Example{
		{Command: "leapmux setup repair --resource \"$resource_id\" --revision \"$revision\" --keep --dry-run"},
		{Command: "leapmux setup repair --operation \"$operation_id\" --unit \"$unit_id\" --dry-run"},
	}, Short: "Review a protected resource or replace an interrupted setup unit", Long: "Review a protected resource or replace an interrupted setup unit.\n\n" + setupRecoveryRoutingHelp, Mutates: true, QuietUnsupported: true,
		Flags: func(f *pflag.FlagSet) {
			addDestinationFlags(f)
			addApplyFlags(f)
			f.StringArray("resource", nil, "resource ID from setup status; repeat for one interrupted skill unit")
			f.StringArray("revision", nil, "exact inspected revision for the corresponding --resource")
			f.StringArray("decision", nil, "keep or backup-and-replace for the corresponding --resource")
			f.Var(&repairArgument{flag: "operation"}, "operation", "previous operation ID from setup history")
			f.Var(&repairArgument{flag: "unit"}, "unit", "unit ID from the receipt when several units need a fresh review")
			f.Bool("keep", false, "keep this version of the edited file")
			f.Bool("force", false, "back up and replace this version")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			op, unit := stringFlag(inv, "operation"), stringFlag(inv, "unit")
			if inv.Changed("operation") && !validSetupOperation(op) {
				return nil, cli.Usagef("provide a canonical operation UUID")
			}
			if inv.Changed("unit") && (op == "" || strings.TrimSpace(unit) == "") {
				return nil, cli.Usagef("--unit requires a unit ID and --operation")
			}
			repairs, err := parseSetupRepairs(inv, op)
			if err != nil {
				return nil, err
			}
			selection := setupSelection{mode: pb.SetupMode_SETUP_MODE_CONFIGURE, reviewOperation: op, reviewUnit: unit, repairs: repairs}
			return runReviewedSetup(inv, selection, false)
		}})
}

func parseSetupRepairs(inv *cli.Invocation, operation string) ([]*pb.SetupRepair, error) {
	resources, revisions, decisions := inv.StringArray("resource"), inv.StringArray("revision"), inv.StringArray("decision")
	keep, force := boolFlag(inv, "keep"), boolFlag(inv, "force")
	if len(resources) == 0 && len(revisions) == 0 && len(decisions) == 0 && !keep && !force && operation != "" {
		return nil, nil
	}
	if len(resources) == 0 || len(resources) != len(revisions) {
		return nil, cli.Usagef("supply one --revision for each --resource")
	}
	if operation == "" && len(resources) != 1 {
		return nil, cli.Usagef("multiple resources require one interrupted skill unit and --operation")
	}
	if len(decisions) == 0 {
		if len(resources) != 1 || keep == force {
			return nil, cli.Usagef("use --decision for each resource, or --keep or --force for one resource")
		}
		decision := "keep"
		if force {
			decision = "backup-and-replace"
		}
		decisions = []string{decision}
	} else if keep || force || len(decisions) != len(resources) {
		return nil, cli.Usagef("supply one --decision for each --resource without --keep or --force")
	}
	repairs := make([]*pb.SetupRepair, 0, len(resources))
	seen := make(map[string]bool, len(resources))
	for i, resource := range resources {
		if strings.TrimSpace(resource) == "" || strings.TrimSpace(revisions[i]) == "" || seen[resource] {
			return nil, cli.Usagef("each repair requires a distinct resource ID and an exact revision")
		}
		seen[resource] = true
		var decision pb.SetupEditDecision
		switch decisions[i] {
		case "keep":
			decision = pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP
		case "backup-and-replace":
			decision = pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE
		default:
			return nil, cli.Usagef("unknown repair decision %q", decisions[i])
		}
		repairs = append(repairs, &pb.SetupRepair{ResourceId: resource, Revision: revisions[i], Decision: decision})
	}
	return repairs, nil
}

func runSetup(inv *cli.Invocation, completion bool) (any, error) {
	sel, err := parseSelection(inv, completion)
	if err != nil {
		return nil, err
	}
	choose := !sel.allTools && len(sel.tools) == 0 && len(sel.choices) == 0 && len(sel.repairs) == 0
	if choose && !cli.SetupInteractive(inv) {
		return nil, cli.Usagef("select tools explicitly with --all, --path, --completion, or --skills")
	}
	if choose && !inv.Changed("worker") && !inv.Changed("ssh") && !inv.Changed("this-computer") && !inv.Changed("all-destinations") {
		if hub, workerCount := setupHubWorkersProbe(inv); workerCount > 0 {
			answer, err := setupAnswer(inv, formatSetupHubWorkersPrompt(hub, workerCount))
			if err != nil {
				return nil, err
			}
			switch strings.ToLower(answer) {
			case "yes", "y":
				if err = inv.Command.Flags().Set("all-destinations", "true"); err != nil {
					return nil, err
				}
			case "", "n", "no":
			default:
				return nil, cli.Usagef("enter yes or no")
			}
		}
	}
	return runReviewedSetup(inv, sel, choose)
}

var setupHubWorkersProbe = probeSetupHubWorkers

// probeSetupHubWorkers checks whether the current Hub session is reachable and
// owns any registered Workers so bare `leapmux setup` skips the remote-Workers
// question when no Hub or Workers exist.
func probeSetupHubWorkers(inv *cli.Invocation) (string, int) {
	peer, err := control.NewClientFromEnv(explicitHub(inv.Command))
	if err != nil {
		return "", 0
	}
	probeCtx, cancel := context.WithTimeout(inv.Context, 2*time.Second)
	defer cancel()
	origin, user, err := setupPeerIdentity(probeCtx, peer)
	if err != nil {
		return "", 0
	}
	rows, err := listAllWorkers(probeCtx, peer)
	if err != nil {
		return "", 0
	}
	count := 0
	for _, w := range rows {
		if w.RegisteredBy == user {
			count++
		}
	}
	return origin, count
}

func formatSetupHubWorkersPrompt(hub string, count int) string {
	noun := "Workers"
	if count == 1 {
		noun = "Worker"
	}
	return fmt.Sprintf("Also configure %d %s connected to %s? [y/N] ", count, noun, termsanitize.SingleLine(hub))
}

func parallelDestinations(routes *setupRoutes, run func(int, setupDestination)) {
	var group errgroup.Group
	group.SetLimit(4)
	for i, d := range routes.destinations {
		group.Go(func() error { run(i, d); return nil })
	}
	_ = group.Wait()
}
func inspectDestinations(ctx context.Context, r *setupRoutes) setupReport {
	report := setupReport{Destinations: make([]*setupDestinationResult, len(r.destinations))}
	parallelDestinations(r, func(i int, d setupDestination) {
		row := &setupDestinationResult{WorkerID: d.worker}
		report.Destinations[i] = row
		if d.offline {
			row.Skipped = "Worker offline"
			return
		}
		reply, err := d.inspect(ctx)
		if err != nil {
			row.Error = err.Error()
			return
		}
		if reply.DestinationId == "" || reply.WorkerId != d.worker {
			row.Error = "The inspected destination identity differs from the selected route."
			return
		}
		row.Status, row.DestinationID = reply, reply.DestinationId
		row.recoveryScopeID = reply.RecoveryScopeId
	})
	return report
}
func runReviewedSetup(inv *cli.Invocation, sel setupSelection, choose bool) (any, error) {
	dry := boolFlag(inv, "dry-run")
	if !dry && !boolFlag(inv, "yes") && !cli.SetupInteractive(inv) {
		return nil, cli.Usagef("pass --yes outside an interactive terminal, or use --dry-run")
	}
	r, err := openSetupRoutes(inv, !dry, sel.reviewOperation)
	if err != nil {
		return nil, err
	}
	defer r.close()
	var member outgoingMember
	var found bool
	if sel.reviewOperation != "" {
		_, member, found, err = resolveSetupRecoveryRoute(inv, r, sel.reviewOperation, dry)
		if err != nil {
			return nil, err
		}
	}
	if (len(sel.repairs) != 0 || sel.reviewOperation != "") && len(r.destinations) != 1 {
		return nil, cli.Usagef("select exactly one destination for this repair")
	}
	if choose {
		if err = chooseDestinations(inv, r); err != nil {
			return nil, err
		}
	}
	report := inspectDestinations(inv.Context, r)
	if choose {
		if err = chooseSetupOptions(inv, report.Destinations, &sel); err != nil {
			return nil, err
		}
	}
	if err = sel.validateOptions(report.Destinations); err != nil {
		return nil, err
	}
	if found && report.Destinations[0].DestinationID != member.DestinationID {
		return nil, developertools.ErrResultUnavailable
	}
	pending, err := r.host.UncertainOutgoing(inv.Context, r.authority)
	if err != nil {
		return nil, err
	}
	for _, d := range pending {
		for _, row := range report.Destinations {
			if row.WorkerID == d.WorkerID && row.DestinationID == d.DestinationID {
				row.Error = fmt.Sprintf("Dispatch %s has uncertain admission. Run leapmux setup retire %s --yes with the original destination selectors before reviewing another change.", d.OperationID, d.OperationID)
			}
		}
	}
	seen := map[string]int{}
	for i, row := range report.Destinations {
		if row.Status == nil {
			continue
		}
		if prev, ok := seen[row.DestinationID]; ok {
			reason := "The selected routes reach the same OS account. Select one route for this operation."
			report.Destinations[prev].Error = reason
			row.Error = reason
		}
		seen[row.DestinationID] = i
	}
	parallelDestinations(r, func(i int, d setupDestination) {
		row := report.Destinations[i]
		if row.Status == nil || row.Error != "" {
			return
		}
		row.Blocked = sel.blockedReasons(row.Status)
		row.intent = sel.intent(row.Status)
		if sel.reviewOperation != "" {
			scope := member.RecoveryScopeID
			if scope == "" {
				scope = row.recoveryScopeID
			}
			if e := reviewSetupUnit(inv.Context, d, row.intent, row.Status, sel.reviewOperation, sel.reviewUnit, scope); e != nil {
				row.Error = e.Error()
				return
			}
		}
		review, e := d.preview(inv.Context, row.intent)
		if e != nil {
			row.Error = e.Error()
			return
		}
		if review.DestinationId != row.DestinationID || review.RecoveryScopeId != row.recoveryScopeID {
			row.Error = "The review belongs to another destination."
			return
		}
		row.Review = review
		for _, c := range review.Changes {
			if c.Actionable {
				row.approved = append(row.approved, &pb.SetupApproval{ChangeId: c.Id, Precondition: c.Precondition, UnitId: c.UnitId})
			}
		}
	})
	if dry {
		return finishSetup(inv, report)
	}
	batch := developertools.OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: r.authority}
	var localRequest *pb.ApplySetupRequest
	for i, row := range report.Destinations {
		if len(row.approved) == 0 {
			continue
		}
		row.OperationID, row.outgoingBatchID = uuid.NewString(), batch.BatchID
		route := r.origin
		if r.destinations[i].host != nil {
			route = "local"
			localRequest = row.applyRequest()
		}
		batch.Destinations = append(batch.Destinations, developertools.OutgoingDestination{OperationID: row.OperationID, DestinationID: row.DestinationID, WorkerID: row.WorkerID, Route: route, Admission: "unknown",
			RecoveryScopeID: row.recoveryScopeID})
	}
	if len(batch.Destinations) == 0 {
		return finishSetup(inv, report)
	}
	if !boolFlag(inv, "yes") {
		if err = report.RenderText(inv.Printer.Err); err != nil {
			return nil, err
		}
		question := "Save the reviewed manual step?"
		for _, row := range report.Destinations {
			if slices.ContainsFunc(row.Review.GetChanges(), func(c *pb.SetupChange) bool {
				return c.Actionable && c.Action != pb.SetupAction_SETUP_ACTION_MANUAL_STEP
			}) {
				question = "Apply the reviewed changes?"
				break
			}
		}
		confirmed, e := confirmSetup(inv, question)
		if e != nil {
			return nil, e
		}
		if !confirmed {
			return nil, nil
		}
	}
	var applyLocal func(context.Context) (*pb.ApplySetupResponse, error)
	if localRequest == nil {
		err = r.host.SaveOutgoing(inv.Context, batch)
	} else {
		applyLocal, err = r.host.SaveOutgoingForLocalApply(inv.Context, batch, localRequest)
	}
	if err != nil {
		return nil, fmt.Errorf("save outgoing setup batch: %w", err)
	}
	report.BatchID = batch.BatchID
	parallelDestinations(r, func(i int, d setupDestination) {
		row := report.Destinations[i]
		if row.OperationID == "" {
			return
		}
		var res *pb.ApplySetupResponse
		var e error
		if d.host != nil {
			res, e = applyLocal(inv.Context)
		} else {
			res, e = d.applyOnWorker(inv.Context, row.applyRequest())
		}
		receipt, e := reconcileSetupReply(inv.Context, r, d, row, res.GetReceipt(), e)
		if e != nil {
			row.Error = e.Error()
			return
		}
		if e = recordSetupReceipt(inv.Context, r, row, receipt); e != nil {
			row.Error = e.Error()
		}
	})
	return finishSetup(inv, report)
}

func (row *setupDestinationResult) applyRequest() *pb.ApplySetupRequest {
	return &pb.ApplySetupRequest{
		Intent: row.intent, OperationId: row.OperationID, ReviewDigest: row.Review.ReviewDigest,
		Approved: row.approved, RecoveryScopeId: row.recoveryScopeID,
	}
}

func recordSetupReceipt(ctx context.Context, r *setupRoutes, row *setupDestinationResult, receipt *pb.SetupReceipt) error {
	if !setupReceiptMatches(row.OperationID, row.DestinationID, row.recoveryScopeID, receipt) {
		return fmt.Errorf("the receipt does not identify the reviewed operation")
	}
	row.Receipt = receipt
	admission := "admitted"
	if receipt.State == pb.SetupRunState_SETUP_RUN_STATE_RETIRED {
		admission = "retired"
	}
	return r.host.ConfirmOutgoing(ctx, r.authority, row.outgoingBatchID, row.OperationID, admission)
}
func setupReceiptMatches(operation, destination, scope string, receipt *pb.SetupReceipt) bool {
	return receipt != nil && receipt.OperationId == operation && receipt.DestinationId == destination &&
		(scope == "" || receipt.RecoveryScopeId == scope)
}

func setupStatus(inv *cli.Invocation, completion bool) (any, error) {
	var shells []pb.SetupShell
	if completion {
		raw := inv.StringArray("shell")
		if arg := inv.Arg("shell"); arg != "" {
			raw = append(raw, arg)
		}
		if len(raw) > 0 && boolFlag(inv, "all-shells") {
			return nil, cli.Usagef("--all-shells excludes explicit shell families")
		}
		for _, v := range raw {
			f, e := parseSetupShell(v)
			if e != nil {
				return nil, e
			}
			shells = append(shells, f)
		}
	}
	r, err := openSetupRoutes(inv, false, "")
	if err != nil {
		return nil, err
	}
	defer r.close()
	report := inspectDestinations(inv.Context, r)
	report.showStatus = true
	parallelDestinations(r, func(i int, d setupDestination) {
		row := report.Destinations[i]
		if row.Status == nil {
			return
		}
		var matchesCompletion func(*pb.SetupKey) bool
		completionResources := map[string]bool{}
		if completion {
			matchesCompletion = filterCompletionStatus(row.Status, shells, boolFlag(inv, "all-shells"))
			for _, resource := range row.Status.Resources {
				completionResources[resource.Id] = true
			}
		}
		hs, e := d.history(inv.Context, row.DestinationID, row.recoveryScopeID)
		if e != nil {
			row.Error = e.Error()
			return
		}
		for _, h := range hs {
			if h.OutstandingItems == 0 {
				continue
			}
			scope := h.RecoveryScopeId
			if scope == "" {
				scope = row.recoveryScopeID
			}
			resp, e := d.result(inv.Context, row.DestinationID, h.OperationId, scope)
			if e != nil {
				row.Error = e.Error()
				return
			}
			before := len(row.Outstanding)
			for _, item := range resp.GetReceipt().GetItems() {
				if item.NextAction == 0 {
					continue
				}
				if matchesCompletion != nil && !matchesCompletion(item.Key) && !completionResources[item.ResourceId] {
					continue
				}
				row.Outstanding = append(row.Outstanding, setupOutstandingItem{OperationID: h.OperationId, ResourceID: item.ResourceId, Revision: item.ExpectedRevision, NextAction: item.NextAction.String(), Detail: item.Detail, Paths: item.Paths, BackupPath: item.BackupPath, ManualCommand: item.ManualCommand})
			}
			if count := len(row.Outstanding) - before; count > 0 {
				h.OutstandingItems = uint32(count)
				row.History = append(row.History, h)
			}
		}
	})
	return finishSetup(inv, report)
}
func filterCompletionStatus(s *pb.InspectSetupResponse, families []pb.SetupShell, all bool) func(*pb.SetupKey) bool {
	families = slices.Clone(families)
	if !all && len(families) == 0 {
		for _, p := range s.InstalledShells {
			if p.IsDefault {
				families = append(families, p.Shell)
			}
		}
	}
	s.InstalledShells = slices.DeleteFunc(s.InstalledShells, func(p *pb.SetupShellInstallation) bool { return !all && !slices.Contains(families, p.Shell) })
	matches := func(k *pb.SetupKey) bool {
		family := k.GetCompletion()
		return family != 0 && (all || slices.Contains(families, family)) || k.GetStartupProfileId() != "" && slices.ContainsFunc(s.InstalledShells, func(p *pb.SetupShellInstallation) bool { return p.ProfileId == k.GetStartupProfileId() })
	}
	s.Options = slices.DeleteFunc(s.Options, func(o *pb.SetupOption) bool { return !matches(o.Key) })
	s.Resources = slices.DeleteFunc(s.Resources, func(r *pb.SetupResource) bool {
		return !matches(r.Key) && !slices.ContainsFunc(r.Qualifiers, matches)
	})
	return matches
}
