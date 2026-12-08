package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"google.golang.org/protobuf/encoding/protojson"
)

type setupDestinationResult struct {
	WorkerID string                        `json:"worker_id,omitempty"`
	Offline  bool                          `json:"offline,omitempty"`
	Error    string                        `json:"error,omitempty"`
	Status   *pb.GetDeveloperToolsResponse `json:"-"`
	Result   *pb.SetDeveloperToolsResponse `json:"-"`
}

func (r setupDestinationResult) MarshalJSON() ([]byte, error) {
	type fields setupDestinationResult
	out := struct {
		fields
		Status json.RawMessage `json:"status,omitempty"`
		Result json.RawMessage `json:"result,omitempty"`
	}{fields: fields(r)}
	opts := protojson.MarshalOptions{UseProtoNames: true}
	if r.Status != nil {
		raw, err := opts.Marshal(r.Status)
		if err != nil {
			return nil, err
		}
		out.Status = raw
	}
	if r.Result != nil {
		raw, err := opts.Marshal(r.Result)
		if err != nil {
			return nil, err
		}
		out.Result = raw
	}
	return json.Marshal(out)
}

func (r *setupDestinationResult) effectiveStatus() *pb.DeveloperToolsStatus {
	if r.Result != nil && r.Result.GetStatus() != nil {
		return r.Result.GetStatus()
	}
	if r.Status != nil {
		return r.Status.GetStatus()
	}
	return nil
}

func (r *setupDestinationResult) label() string {
	st := r.effectiveStatus()
	if st != nil {
		acct := strings.TrimSpace(st.GetAccount())
		host := strings.TrimSpace(st.GetHostname())
		if acct != "" && host != "" {
			if r.WorkerID != "" {
				return fmt.Sprintf("%s (%s@%s)", r.WorkerID, acct, host)
			}
			return fmt.Sprintf("%s@%s", acct, host)
		}
		if host != "" {
			return host
		}
		if acct != "" {
			return acct
		}
	}
	if r.WorkerID != "" {
		return r.WorkerID
	}
	return "This computer"
}

type setupReport struct {
	Destinations []*setupDestinationResult `json:"destinations"`
	DryRun       bool                      `json:"dry_run,omitempty"`
	showStatus   bool
	turningOff   bool
}

type setupStatusTableRow struct {
	Destination string `table:"DESTINATION"`
	Terminal    string `table:"TERMINAL"`
	Agents      string `table:"CODING AGENTS"`
}

func setupShellName(s *pb.SetupShellStatus) string {
	if s.GetLabel() != "" {
		return s.GetLabel()
	}
	return strings.ToLower(strings.TrimPrefix(s.GetShell().String(), "SETUP_SHELL_"))
}

func allSetupNotes(st *pb.DeveloperToolsStatus) []*pb.SetupNote {
	if st == nil {
		return nil
	}
	termNotes := st.GetTerminal().GetNotes()
	agNotes := st.GetAgents().GetNotes()
	if len(termNotes) == 0 && len(agNotes) == 0 {
		return nil
	}
	out := make([]*pb.SetupNote, 0, len(termNotes)+len(agNotes))
	out = append(out, termNotes...)
	out = append(out, agNotes...)
	return out
}

func formatCapabilitySummary(st *pb.DeveloperToolsStatus, capKind pb.SetupCapability) string {
	if st == nil {
		return "unknown"
	}
	var capSt *pb.SetupCapabilityStatus
	if capKind == pb.SetupCapability_SETUP_CAPABILITY_TERMINAL {
		capSt = st.GetTerminal()
	} else {
		capSt = st.GetAgents()
	}
	if capSt == nil {
		return "off"
	}
	noteCount := len(capSt.GetNotes())
	switch capSt.GetState() {
	case pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON:
		if capKind == pb.SetupCapability_SETUP_CAPABILITY_TERMINAL {
			if noteCount > 0 {
				return fmt.Sprintf("on (%s)", pluralize(noteCount, "note", "notes"))
			}
			var shells []string
			for _, s := range capSt.GetShells() {
				if s.GetConfigured() {
					shells = append(shells, setupShellName(s))
				}
			}
			if len(shells) > 0 {
				return fmt.Sprintf("on (%s)", strings.Join(shells, ", "))
			}
			return "on"
		}
		if noteCount > 0 {
			return fmt.Sprintf("on (%d/%d skills, %s)", capSt.GetInstalledSkills(), capSt.GetTotalSkills(), pluralize(noteCount, "note", "notes"))
		}
		return fmt.Sprintf("on (%d/%d skills)", capSt.GetInstalledSkills(), capSt.GetTotalSkills())
	case pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE:
		if reason := capSt.GetUnavailableReason(); reason != "" {
			return "unavailable (" + reason + ")"
		}
		return "unavailable"
	default:
		if noteCount > 0 {
			return fmt.Sprintf("off (%s)", pluralize(noteCount, "note", "notes"))
		}
		return "off"
	}
}

func formatNoteText(n *pb.SetupNote) string {
	if n.GetTitle() != "" && n.GetMessage() != "" {
		return n.GetTitle() + ": " + n.GetMessage()
	}
	if n.GetMessage() != "" {
		return n.GetMessage()
	}
	return n.GetTitle()
}

func writeSetupNote(w io.Writer, prefix string, n *pb.SetupNote, includePath bool) error {
	text := formatNoteText(n)
	if _, err := fmt.Fprintf(w, "%s%s", prefix, termsanitize.SingleLine(text)); err != nil {
		return err
	}
	if includePath && n.GetPath() != "" && !strings.Contains(text, n.GetPath()) {
		if _, err := fmt.Fprintf(w, " (%s)", termsanitize.SingleLine(n.GetPath())); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	if manual := strings.TrimSpace(n.GetManualLine()); manual != "" {
		if _, err := fmt.Fprintf(w, "    %s\n", termsanitize.SingleLine(manual)); err != nil {
			return err
		}
	}
	return nil
}

func (r setupReport) RenderText(w io.Writer) error {
	if len(r.Destinations) == 0 {
		_, err := fmt.Fprintln(w, "No Workers owned by this account.")
		return err
	}
	if r.showStatus {
		rows := make([]setupStatusTableRow, 0, len(r.Destinations))
		for _, d := range r.Destinations {
			destLabel := termsanitize.SingleLine(d.label())
			switch {
			case d.Offline:
				rows = append(rows, setupStatusTableRow{Destination: destLabel, Terminal: "offline", Agents: "offline"})
			case d.Error != "":
				msg := "error: " + termsanitize.SingleLine(d.Error)
				rows = append(rows, setupStatusTableRow{Destination: destLabel, Terminal: msg, Agents: ""})
			default:
				rows = append(rows, setupStatusTableRow{
					Destination: destLabel,
					Terminal:    termsanitize.SingleLine(formatCapabilitySummary(d.effectiveStatus(), pb.SetupCapability_SETUP_CAPABILITY_TERMINAL)),
					Agents:      termsanitize.SingleLine(formatCapabilitySummary(d.effectiveStatus(), pb.SetupCapability_SETUP_CAPABILITY_AGENTS)),
				})
			}
		}
		if err := cli.WriteTableWithOptions(w, rows, cli.TableOptions{}); err != nil {
			return err
		}
		for _, d := range r.Destinations {
			notes := allSetupNotes(d.effectiveStatus())
			if len(notes) == 0 {
				continue
			}
			if _, err := fmt.Fprintf(w, "\nNotes for %s:\n", termsanitize.SingleLine(d.label())); err != nil {
				return err
			}
			for _, n := range notes {
				if err := writeSetupNote(w, "  - ", n, true); err != nil {
					return err
				}
			}
		}
		return nil
	}

	for i, d := range r.Destinations {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		destLabel := termsanitize.SingleLine(d.label())
		if d.Offline {
			if _, err := fmt.Fprintf(w, "%s: offline (skipped)\n", destLabel); err != nil {
				return err
			}
			continue
		}
		if d.Error != "" {
			if _, err := fmt.Fprintf(w, "%s: error: %s\n", destLabel, termsanitize.SingleLine(d.Error)); err != nil {
				return err
			}
			continue
		}
		if r.DryRun {
			if _, err := fmt.Fprintf(w, "Preview for %s (dry run):\n", destLabel); err != nil {
				return err
			}
			changes := d.Result.GetChanges()
			if len(changes) == 0 {
				if _, err := fmt.Fprintln(w, "  No changes needed."); err != nil {
					return err
				}
			}
			for _, ch := range changes {
				paths := strings.Join(ch.GetPaths(), ", ")
				if paths != "" {
					if _, err := fmt.Fprintf(w, "  %s (%s)\n",
						termsanitize.SingleLine(ch.GetSummary()),
						termsanitize.SingleLine(paths),
					); err != nil {
						return err
					}
				} else {
					if _, err := fmt.Fprintf(w, "  %s\n", termsanitize.SingleLine(ch.GetSummary())); err != nil {
						return err
					}
				}
			}
			for _, warn := range d.Result.GetWarnings() {
				if _, err := fmt.Fprintf(w, "  Warning: %s\n", termsanitize.SingleLine(warn)); err != nil {
					return err
				}
			}
			continue
		}

		st := d.effectiveStatus()
		if len(r.Destinations) == 1 && !r.turningOff && st != nil && st.GetTerminal().GetState() == pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON {
			if _, err := fmt.Fprintln(w, "Done. Open a new terminal to use lmx."); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintf(w, "%s: done (terminal: %s; coding agents: %s)\n",
				destLabel,
				termsanitize.SingleLine(formatCapabilitySummary(st, pb.SetupCapability_SETUP_CAPABILITY_TERMINAL)),
				termsanitize.SingleLine(formatCapabilitySummary(st, pb.SetupCapability_SETUP_CAPABILITY_AGENTS)),
			); err != nil {
				return err
			}
		}
		for _, warn := range d.Result.GetWarnings() {
			if _, err := fmt.Fprintf(w, "  Warning: %s\n", termsanitize.SingleLine(warn)); err != nil {
				return err
			}
		}
		for _, n := range allSetupNotes(st) {
			if err := writeSetupNote(w, "  Note: ", n, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func finishSetup(inv *cli.Invocation, report setupReport) (any, error) {
	failed := false
	for _, d := range report.Destinations {
		if d.Error != "" {
			failed = true
			break
		}
	}
	if !failed {
		return report, nil
	}
	if err := inv.Printer.Result(report); err != nil {
		return nil, err
	}
	return nil, &cli.ExitStatus{Code: cli.ExitFailure}
}
