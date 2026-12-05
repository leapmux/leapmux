package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type setupOutstandingItem struct {
	OperationID   string   `json:"operation_id"`
	ResourceID    string   `json:"resource_id"`
	Revision      string   `json:"revision,omitempty"`
	NextAction    string   `json:"next_action"`
	Detail        string   `json:"detail,omitempty"`
	Paths         []string `json:"paths,omitempty"`
	BackupPath    string   `json:"backup_path,omitempty"`
	ManualCommand string   `json:"manual_command,omitempty"`
}
type setupDestinationResult struct {
	recoveryScopeID string
	outgoingBatchID string
	Blocked         []string                 `json:"blocked,omitempty"`
	Outstanding     []setupOutstandingItem   `json:"outstanding,omitempty"`
	WorkerID        string                   `json:"worker_id,omitempty"`
	DestinationID   string                   `json:"destination_id,omitempty"`
	OperationID     string                   `json:"operation_id,omitempty"`
	Error           string                   `json:"error,omitempty"`
	Skipped         string                   `json:"skipped,omitempty"`
	Status          *pb.InspectSetupResponse `json:"-"`
	Review          *pb.PreviewSetupResponse `json:"-"`
	Receipt         *pb.SetupReceipt         `json:"-"`
	History         []*pb.SetupResultSummary `json:"history,omitempty"`
	intent          *pb.SetupIntent
	approved        []*pb.SetupApproval
}

func (r setupDestinationResult) MarshalJSON() ([]byte, error) {
	type fields setupDestinationResult
	// Protobuf JSON preserves the option oneof and the symbolic enum values.
	out := struct {
		fields
		Status  json.RawMessage `json:"status,omitempty"`
		Review  json.RawMessage `json:"review,omitempty"`
		Receipt json.RawMessage `json:"receipt,omitempty"`
	}{fields: fields(r)}
	for _, entry := range []struct {
		msg proto.Message
		dst *json.RawMessage
	}{{r.Status, &out.Status}, {r.Review, &out.Review}, {r.Receipt, &out.Receipt}} {
		if entry.msg.ProtoReflect().IsValid() {
			raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(entry.msg)
			if err != nil {
				return nil, err
			}
			*entry.dst = raw
		}
	}
	return json.Marshal(out)
}

type setupReport struct {
	BatchID      string                         `json:"batch_id,omitempty"`
	Destinations []*setupDestinationResult      `json:"destinations"`
	Outgoing     []developertools.OutgoingBatch `json:"outgoing,omitempty"`
	showStatus   bool
}

func (r *setupDestinationResult) label() string {
	if r.Status != nil {
		label := fmt.Sprintf("%s@%s (%s)", r.Status.Account, r.Status.Hostname, r.DestinationID)
		if r.WorkerID != "" {
			label += " · Worker " + r.WorkerID
		}
		return label
	}
	if r.WorkerID != "" {
		return r.WorkerID
	}
	return "This computer"
}
func (r setupReport) RenderText(w io.Writer) error {
	for _, row := range r.Destinations {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(row.label())); err != nil {
			return err
		}
		for _, reason := range row.Blocked {
			if _, err := fmt.Fprintln(w, "  "+termsanitize.SingleLine(reason)); err != nil {
				return err
			}
		}
		if row.Skipped != "" || row.Error != "" {
			if _, err := fmt.Fprintln(w, "  "+termsanitize.SingleLine(row.Skipped+row.Error)); err != nil {
				return err
			}
		}
		if row.OperationID != "" {
			if _, err := fmt.Fprintln(w, "  Operation "+row.OperationID); err != nil {
				return err
			}
		}
		if r.showStatus && row.Status != nil {
			for _, s := range row.Status.InstalledShells {
				if _, err := fmt.Fprintf(w, "  %s  %s  %s  %s\n", shellName(s.Shell), termsanitize.SingleLine(s.Executable), termsanitize.SingleLine(s.ProfileId), termsanitize.SingleLine(s.InteractiveProfile)); err != nil {
					return err
				}
			}
			for _, shell := range row.Status.OtherDetectedShells {
				if _, err := fmt.Fprintln(w, "  Other detected shell: "+termsanitize.SingleLine(shell)); err != nil {
					return err
				}
			}
			for _, o := range row.Status.Options {
				if _, err := fmt.Fprintf(w, "  %s  selected=%t  %s\n", termsanitize.SingleLine(setupKeyName(o.Key)), optionValue(o), termsanitize.SingleLine(o.Reason)); err != nil {
					return err
				}
			}
			for _, v := range row.Status.Resources {
				if _, err := fmt.Fprintf(w, "  %s  %s  %s  %s  id=%s revision=%s\n", termsanitize.SingleLine(v.Name), strings.TrimPrefix(v.State.String(), "SETUP_STATE_"), termsanitize.SingleLine(v.Path), termsanitize.SingleLine(v.Reason), termsanitize.SingleLine(v.Id), termsanitize.SingleLine(v.Revision)); err != nil {
					return err
				}
				if v.Key.GetCliDirectory() == pb.SetupDirectory_SETUP_DIRECTORY_USER {
					command := termsanitize.SingleLine(v.Name)
					var line string
					if v.PathWinner != "" {
						line = "First " + command + " on the inspected PATH: " + termsanitize.SingleLine(v.PathWinner)
					} else if v.ResolvedPath != "" {
						line = "Discovered " + command + " candidate: " + termsanitize.SingleLine(v.ResolvedPath)
					}
					if line != "" {
						if _, err := fmt.Fprintln(w, "    "+line); err != nil {
							return err
						}
					}
				}
			}
		}
		if row.Review != nil && row.Receipt == nil {
			if err := printReview(w, row.Review); err != nil {
				return err
			}
		}
		if receipt := row.Receipt; receipt != nil {
			if _, err := fmt.Fprintf(w, "  %s  %s\n", termsanitize.SingleLine(receipt.OperationId), strings.TrimPrefix(receipt.State.String(), "SETUP_RUN_STATE_")); err != nil {
				return err
			}
			for _, v := range receipt.Items {
				if _, err := fmt.Fprintf(w, "  %s  %s\n", strings.TrimPrefix(v.Outcome.String(), "SETUP_OUTCOME_"), termsanitize.SingleLine(v.Detail)); err != nil {
					return err
				}
				for _, path := range v.Paths {
					if _, err := fmt.Fprintln(w, "    "+termsanitize.SingleLine(path)); err != nil {
						return err
					}
				}
				if v.BackupPath != "" {
					if _, err := fmt.Fprintln(w, "    Backup: "+termsanitize.SingleLine(v.BackupPath)); err != nil {
						return err
					}
				}
				if v.SuccessorOperationId != "" {
					if _, err := fmt.Fprintln(w, "    Successor operation: "+termsanitize.SingleLine(v.SuccessorOperationId)); err != nil {
						return err
					}
				}
				if v.SuccessorUnitId != "" {
					if _, err := fmt.Fprintln(w, "    Successor unit: "+termsanitize.SingleLine(v.SuccessorUnitId)); err != nil {
						return err
					}
				}
				if v.CanSupersede {
					if _, err := fmt.Fprintln(w, "    Review unit: "+termsanitize.SingleLine(v.UnitId)); err != nil {
						return err
					}
				}
				if v.NextAction != 0 {
					if _, err := fmt.Fprintf(w, "    %s  %s\n", strings.TrimPrefix(v.NextAction.String(), "SETUP_RECOVERY_"), termsanitize.SingleLine(v.ResourceId)); err != nil {
						return err
					}
				}
				if v.ManualCommand != "" {
					if _, err := fmt.Fprintln(w, "    "+termsanitize.SingleLine(v.ManualCommand)); err != nil {
						return err
					}
				}
			}
		}
		for _, v := range row.Outstanding {
			if _, err := fmt.Fprintf(w, "  %s  resource=%s  operation=%s  %s\n", strings.TrimPrefix(v.NextAction, "SETUP_RECOVERY_"), termsanitize.SingleLine(v.ResourceID), termsanitize.SingleLine(v.OperationID), termsanitize.SingleLine(v.Detail)); err != nil {
				return err
			}
		}
		for _, h := range row.History {
			if _, err := fmt.Fprintf(w, "  %s  %s  %d outstanding\n", termsanitize.SingleLine(h.OperationId), h.State, h.OutstandingItems); err != nil {
				return err
			}
		}
	}
	for _, batch := range r.Outgoing {
		for _, d := range batch.Destinations {
			if _, err := fmt.Fprintf(w, "Dispatch %s  %s  %s  %s\n", batch.BatchID, d.OperationID, termsanitize.SingleLine(d.DestinationID), d.Admission); err != nil {
				return err
			}
		}
	}
	return nil
}
func blockedSetupOutcome(o pb.SetupOutcome) bool {
	switch o {
	case pb.SetupOutcome_SETUP_OUTCOME_APPLIED, pb.SetupOutcome_SETUP_OUTCOME_UNCHANGED, pb.SetupOutcome_SETUP_OUTCOME_SKIPPED, pb.SetupOutcome_SETUP_OUTCOME_KEPT:
		return false
	default:
		return true
	}
}
func finishSetup(inv *cli.Invocation, r setupReport) (any, error) {
	failed := false
	for _, d := range r.Destinations {
		failed = failed || d.Error != "" || len(d.Blocked) > 0
		if receipt := d.Receipt; receipt != nil {
			failed = failed || receipt.State == pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED || receipt.State == pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS
			for _, it := range receipt.Items {
				failed = failed || blockedSetupOutcome(it.Outcome)
			}
		} else if d.Review != nil {
			for _, it := range d.Review.Changes {
				failed = failed || !it.Actionable && blockedSetupOutcome(it.Outcome)
			}
		}
	}
	if !failed {
		return r, nil
	}
	if err := inv.Printer.Result(r); err != nil {
		return nil, err
	}
	return nil, &cli.ExitStatus{Code: cli.ExitFailure}
}
