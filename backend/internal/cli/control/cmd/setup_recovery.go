package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const setupRecoveryRoutingHelp = "Select the destination shown by setup history. Use --all-destinations only when a saved dispatch identifies one of the selected destinations."

func newSetupRecovery(verb string) *cobra.Command {
	use := verb
	if verb == "result" || verb == "resume" || verb == "retire" {
		use += " <operation-id>"
	}
	example := "leapmux setup " + strings.ReplaceAll(use, "<operation-id>", "e51319ed-31b0-44ae-9475-314c39b02c47")
	if verb == "retire" || verb == "resume" {
		example += " --yes"
	}
	if verb == "verify" {
		example += " --resource \"$resource_id\""
	}
	short := map[string]string{"history": "List outgoing dispatches and admitted setup operations", "result": "Read the receipt for one destination operation", "resume": "Continue an interrupted, approved operation", "retire": "Recover the receipt or prevent an unstarted operation from running", "verify": "Verify the selected shell or manual command step"}[verb]
	long := short + ".\n\n" + setupRecoveryRoutingHelp
	policy := temporarySshDryRun
	switch verb {
	case "history":
		long = ""
		policy = temporarySshAllow
	case "result":
		policy = temporarySshAllow
	}
	return withSshPolicy(cli.NewLeaf(cli.Leaf{Use: use, Long: long, Examples: []cli.Example{{Command: example}}, Short: short, QuietUnsupported: true, Mutates: verb == "resume" || verb == "retire" || verb == "verify", Flags: func(f *pflag.FlagSet) {
		addDestinationFlags(f)
		if verb == "resume" || verb == "retire" {
			f.Bool("yes", false, "confirm this recovery operation")
		}
		if verb == "verify" {
			f.String("resource", "", "resource ID from setup status or an operation receipt")
			f.String("operation", "", "parent operation ID from the receipt")
		}
	}, Run: func(inv *cli.Invocation) (any, error) { return runSetupRecovery(inv, verb) }}), commandSshPolicy{temporary: policy})
}

func newSetupProfile() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{Use: "resolve-profile", Examples: []cli.Example{{Command: "leapmux setup resolve-profile --shell powershell --profile-path $PROFILE.CurrentUserAllHosts"}}, Short: "Confirm a shell profile path in this OS account", Mutates: true, QuietUnsupported: true, Flags: func(f *pflag.FlagSet) {
		f.String("shell", "", "shell family")
		f.String("profile-path", "", "absolute path reported by the interactive shell")
		f.String("profile-id", "", "profile ID from setup status for the selected executable and scope")
		f.Bool("yes", false, "confirm the reported profile binding")
	}, Run: func(inv *cli.Invocation) (any, error) {
		family, err := parseSetupShell(stringFlag(inv, "shell"))
		if err != nil {
			return nil, err
		}
		path := stringFlag(inv, "profile-path")
		if path == "" {
			return nil, cli.Usagef("provide --profile-path from the intended interactive shell")
		}
		h := cli.LocalSetupHost(inv.Context)
		review, err := h.ReviewProfile(inv.Context, family, stringFlag(inv, "profile-id"), path)
		if err != nil {
			return nil, err
		}
		if !boolFlag(inv, "yes") && cli.SetupInteractive(inv) {
			if _, err = fmt.Fprintf(inv.Printer.Err, "Account %s\nExecutable %s\nScope %s\nProfile %s\n", termsanitize.SingleLine(review.Account), termsanitize.SingleLine(review.Executable), termsanitize.SingleLine(review.Scope), termsanitize.SingleLine(review.Path)); err != nil {
				return nil, err
			}
		}
		ok, err := confirmSetup(inv, "Save this profile binding?")
		if err != nil || !ok {
			return nil, err
		}
		if err = h.ConfirmProfile(inv.Context, review); err != nil {
			return nil, err
		}
		return review, nil
	}})
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", "via-worker")
	cli.MarkLocalOnly(cmd)
	return cmd
}
func newSetupReconcile() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{Use: "reconcile-local", Examples: []cli.Example{{Command: "leapmux setup reconcile-local"}}, Short: "Review and reconcile an orphaned skill operation for this OS account", Mutates: true, QuietUnsupported: true, Flags: func(f *pflag.FlagSet) {
		f.String("unit", "", "local unit ID to review")
		f.String("revision", "", "exact local review revision to confirm")
		f.Bool("yes", false, "confirm keep-current reconciliation")
	}, Run: func(inv *cli.Invocation) (any, error) {
		unit, rev, yes := stringFlag(inv, "unit"), stringFlag(inv, "revision"), boolFlag(inv, "yes")
		if (yes || rev != "") && (unit == "" || rev == "" || !yes) {
			return nil, cli.Usagef("confirmation requires --unit, --revision, and --yes")
		}
		h := cli.LocalSetupHost(inv.Context)
		units, err := h.ListLocalUnits(inv.Context)
		if err != nil {
			return nil, err
		}
		if unit == "" {
			return struct {
				Units []developertools.LocalUnitReview `json:"units"`
			}{units}, nil
		}
		for _, u := range units {
			if u.ID == unit {
				if !yes {
					return u, nil
				}
				if u.Revision != rev {
					return nil, developertools.ErrReviewChanged
				}
				receipt, e := h.ReconcileLocal(inv.Context, unit, rev)
				if e != nil {
					return nil, e
				}
				return finishSetup(inv, setupReport{Destinations: []*setupDestinationResult{{Receipt: receipt, DestinationID: receipt.DestinationId}}})
			}
		}
		return nil, developertools.ErrResultUnavailable
	}})
	cli.DisallowInheritedFlags(cmd, "hub", "ssh", "via-worker")
	cli.MarkLocalOnly(cmd)
	return cmd
}
func validSetupOperation(op string) bool {
	id, e := uuid.Parse(op)
	return e == nil && id != uuid.Nil && id.String() == op
}

type outgoingMember struct {
	developertools.OutgoingDestination
	batchID string
}

func outgoingFor(batches []developertools.OutgoingBatch, op string) (outgoingMember, bool) {
	var found outgoingMember
	for _, b := range batches {
		for _, d := range b.Destinations {
			if d.OperationID != op {
				continue
			}
			member := outgoingMember{OutgoingDestination: d, batchID: b.BatchID}
			if d.Admission == "unknown" {
				return member, true
			}
			if found.OperationID == "" {
				found = member
			}
		}
	}
	return found, found.OperationID != ""
}
func selectedHistory(batches []developertools.OutgoingBatch, r *setupRoutes) []developertools.OutgoingBatch {
	var out []developertools.OutgoingBatch
	for _, b := range batches {
		var members []developertools.OutgoingDestination
		for _, d := range b.Destinations {
			if slices.ContainsFunc(r.destinations, func(route setupDestination) bool { return route.worker == d.WorkerID }) {
				members = append(members, d)
			}
		}
		if len(members) > 0 {
			b.Destinations = members
			out = append(out, b)
		}
	}
	return out
}

// Resolve an existing dispatch using the authenticated account and its saved
// destination. Without a saved dispatch, keep the explicitly selected route.
func resolveSetupRecoveryRoute(inv *cli.Invocation, r *setupRoutes, op string, readOnly bool) ([]developertools.OutgoingBatch, outgoingMember, bool, error) {
	var member outgoingMember
	batches, err := r.host.ListOutgoing(inv.Context, r.authority)
	if err != nil {
		return nil, member, false, err
	}
	member, found := outgoingFor(batches, op)
	if len(r.destinations) == 0 {
		// An explicit Hub and operation UUID select only that account's saved dispatch.
		if !found {
			return nil, member, false, developertools.ErrResultUnavailable
		}
		if member.Route == "local" && member.WorkerID == "" {
			r.destinations = []setupDestination{{host: r.host}}
		} else if member.Route == r.origin && member.WorkerID != "" {
			r.destinations = []setupDestination{{session: r.sessions[0], worker: member.WorkerID}}
		} else {
			return nil, member, false, developertools.ErrResultUnavailable
		}
	}
	if op != "" && !found && r.authority == "local" && !inv.Changed("this-computer") {
		// Try the active authenticated Hub solely to recover an existing dispatch.
		// Never connect to a Hub identified only by the contents of a saved record.
		if candidate, e := openSessionForIntent(inv, workerTargetIntent{}, context.WithCancel, readOnly); e == nil {
			r.sessions = append(r.sessions, candidate)
			origin, user, e := setupPeerIdentity(candidate.ctx, candidate.c)
			if e == nil {
				authority := setupAuthority(origin, user)
				remote, e := r.host.ListOutgoing(inv.Context, authority)
				if e != nil {
					return nil, member, false, e
				}
				if saved, ok := outgoingFor(remote, op); ok && (saved.Route == origin || saved.Route == "local") {
					member, found, batches = saved, true, remote
					r.authority, r.origin = authority, origin
					if member.WorkerID != "" {
						r.destinations = []setupDestination{{session: candidate, worker: member.WorkerID}}
					}
				}
			}
		}
	}
	if found {
		selected := slices.IndexFunc(r.destinations, func(d setupDestination) bool { return d.worker == member.WorkerID })
		if selected < 0 {
			return nil, member, false, developertools.ErrResultUnavailable
		}
		r.destinations = []setupDestination{r.destinations[selected]}
	}
	return batches, member, found, nil
}

func runSetupRecovery(inv *cli.Invocation, verb string) (any, error) {
	op := ""
	switch verb {
	case "result", "retire", "resume":
		op = inv.Arg("operation-id")
		if !validSetupOperation(op) {
			return nil, cli.Usagef("provide a canonical operation UUID")
		}
	case "verify":
		op = stringFlag(inv, "operation")
		if op != "" && !validSetupOperation(op) {
			return nil, cli.Usagef("provide a canonical parent operation UUID")
		}
		if strings.TrimSpace(stringFlag(inv, "resource")) == "" {
			return nil, cli.Usagef("verification requires a resource ID")
		}
	}
	if verb == "resume" || verb == "retire" {
		ok, e := confirmSetup(inv, verb+" operation "+op+"?")
		if e != nil || !ok {
			return nil, e
		}
	}
	r, err := openSetupRoutes(inv, verb != "result" && verb != "history", op)
	if err != nil {
		return nil, err
	}
	defer r.close()
	batches, member, found, err := resolveSetupRecoveryRoute(inv, r, op, false)
	if err != nil {
		return nil, err
	}
	if verb != "history" && len(r.destinations) != 1 {
		return nil, cli.Usagef("select exactly one destination for this operation")
	}
	var report setupReport
	if found && verb != "verify" {
		report.Destinations = []*setupDestinationResult{{WorkerID: member.WorkerID, DestinationID: member.DestinationID, recoveryScopeID: member.RecoveryScopeID, outgoingBatchID: member.batchID}}
	} else {
		report = inspectDestinations(inv.Context, r)
	}
	if verb == "history" {
		report.Outgoing = selectedHistory(batches, r)
	}
	for idx, d := range r.destinations {
		row := report.Destinations[idx]
		if row.Error != "" || row.Skipped != "" {
			continue
		}
		id := row.DestinationID
		if found && member.DestinationID != id {
			return nil, developertools.ErrResultUnavailable
		}
		if found && member.RecoveryScopeID != "" {
			row.recoveryScopeID = member.RecoveryScopeID
		}
		var receipt *pb.SetupReceipt
		switch verb {
		case "history":
			row.History, err = d.history(inv.Context, id, row.recoveryScopeID)
		case "result":
			var reply *pb.GetSetupResultResponse
			reply, err = d.result(inv.Context, id, op, row.recoveryScopeID)
			receipt = reply.GetReceipt()
		case "resume":
			row.OperationID = op
			var reply *pb.ResumeSetupResponse
			reply, err = setupCall(inv.Context, d, rpc.WorkerSystemServiceResumeSetupProcedure, &pb.ResumeSetupRequest{DestinationId: id, OperationId: op, RecoveryScopeId: row.recoveryScopeID}, new(pb.ResumeSetupResponse), (*developertools.Host).Resume)
			receipt, err = reconcileSetupReply(inv.Context, r, d, row, reply.GetReceipt(), err)
		case "retire":
			if !found {
				return nil, developertools.ErrResultUnavailable
			}
			var reply *pb.RetireSetupResponse
			reply, err = setupCall(inv.Context, d, rpc.WorkerSystemServiceRetireSetupProcedure, &pb.RetireSetupRequest{DestinationId: id, OperationId: op, RecoveryScopeId: row.recoveryScopeID}, new(pb.RetireSetupResponse), (*developertools.Host).Retire)
			receipt = reply.GetReceipt()
		case "verify":
			receipt, err = verifySetup(inv, r, d, row, op)
			var usage *cli.Error
			if errors.As(err, &usage) && usage.Code == cli.CodeUsage {
				return nil, err
			}
		}
		if err == nil && verb != "history" && verb != "verify" {
			row.OperationID = op
			if found {
				err = recordSetupReceipt(inv.Context, r, row, receipt)
			} else if !setupReceiptMatches(op, id, row.recoveryScopeID, receipt) {
				err = developertools.ErrResultUnavailable
			} else {
				row.Receipt = receipt
			}
		}
		if err != nil {
			row.Error = err.Error()
		}
	}
	return finishSetup(inv, report)
}
func verifySetup(inv *cli.Invocation, r *setupRoutes, d setupDestination, row *setupDestinationResult, parent string) (*pb.SetupReceipt, error) {
	resource := stringFlag(inv, "resource")
	revision := ""
	if parent != "" {
		resp, e := d.result(inv.Context, row.DestinationID, parent, row.recoveryScopeID)
		if e != nil {
			return nil, e
		}
		parentReceipt := resp.GetReceipt()
		if !setupReceiptMatches(parent, row.DestinationID, row.recoveryScopeID, parentReceipt) {
			return nil, developertools.ErrResultUnavailable
		}
		row.recoveryScopeID = parentReceipt.RecoveryScopeId
		for _, i := range parentReceipt.Items {
			if i.ResourceId == resource && (i.NextAction == pb.SetupRecovery_SETUP_RECOVERY_VERIFY || i.NextAction == pb.SetupRecovery_SETUP_RECOVERY_MANUAL_LINK) {
				revision = i.ExpectedRevision
				break
			}
		}
	} else {
		for _, i := range row.Status.Resources {
			if i.Id == resource && i.Key.GetStartupProfileId() == resource &&
				(i.State == pb.SetupState_SETUP_STATE_UNVERIFIED || i.State == pb.SetupState_SETUP_STATE_VERIFIED) {
				revision = i.Revision
				break
			}
		}
	}
	if revision == "" {
		return nil, cli.Usagef("select a Verify resource from setup status or the requested operation receipt")
	}
	op := uuid.NewString()
	route := "local"
	if d.worker != "" {
		route = r.origin
	}
	batch := developertools.OutgoingBatch{BatchID: uuid.NewString(), AuthorityID: r.authority, Destinations: []developertools.OutgoingDestination{{DestinationID: row.DestinationID, WorkerID: d.worker, OperationID: op, Route: route, Admission: "unknown",
		RecoveryScopeID: row.recoveryScopeID}}}
	if err := r.host.SaveOutgoing(inv.Context, batch); err != nil {
		return nil, err
	}
	row.OperationID, row.outgoingBatchID = op, batch.BatchID
	reply, err := setupCall(inv.Context, d, rpc.WorkerSystemServiceVerifySetupProcedure, &pb.VerifySetupRequest{DestinationId: row.DestinationID, OperationId: op, ResourceId: resource, ResourceRevision: revision, ParentOperationId: parent, RecoveryScopeId: row.recoveryScopeID}, new(pb.VerifySetupResponse), (*developertools.Host).Verify)
	if err == nil && reply.GetPreAdmissionRejection() != "" {
		if reply.GetReceipt() != nil {
			return nil, errors.New("the Worker returned both a verification rejection and a receipt")
		}
		err = errors.Join(developertools.ErrVerificationNotAdmitted, errors.New(reply.GetPreAdmissionRejection()))
	}
	if errors.Is(err, developertools.ErrVerificationNotAdmitted) {
		return nil, errors.Join(err, r.host.ConfirmOutgoing(context.WithoutCancel(inv.Context), r.authority, batch.BatchID, op, "rejected"))
	}
	if err != nil {
		return nil, err
	}
	return reply.GetReceipt(), recordSetupReceipt(inv.Context, r, row, reply.GetReceipt())
}
