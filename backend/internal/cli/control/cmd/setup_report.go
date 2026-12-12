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
	WorkerID string                  `json:"worker_id,omitempty"`
	Offline  bool                    `json:"offline,omitempty"`
	Error    string                  `json:"error,omitempty"`
	Status   *pb.GetDevtoolsResponse `json:"-"`
	Result   *pb.SetDevtoolsResponse `json:"-"`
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

func (r *setupDestinationResult) effectiveStatus() *pb.DevtoolsStatus {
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

func allSetupNotes(st *pb.DevtoolsStatus) []*pb.SetupNote {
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

func formatCapabilitySummary(st *pb.DevtoolsStatus, capKind pb.SetupCapability) string {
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
	noteCount := 0
	for _, note := range capSt.Notes {
		if note.Severity == pb.SetupNoteSeverity_SETUP_NOTE_SEVERITY_WARNING || note.Severity == pb.SetupNoteSeverity_SETUP_NOTE_SEVERITY_ERROR {
			noteCount++
		}
	}
	switch capSt.GetState() {
	case pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON:
		if capKind == pb.SetupCapability_SETUP_CAPABILITY_TERMINAL {
			if noteCount > 0 {
				return fmt.Sprintf("on (%s)", pluralize(noteCount, "issue", "issues"))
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
		health := capSt.GetSkillHealth()
		total := health.GetCurrent() + health.GetOutdated() + health.GetMissing() + health.GetModified() + health.GetUnmanaged() + health.GetNeedsReview()
		copies := fmt.Sprintf("%d/%d copies current", health.GetCurrent(), total)
		if noteCount > 0 {
			copies += ", " + pluralize(noteCount, "issue", "issues")
		}
		return "on (" + copies + ")"
	case pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_UNAVAILABLE:
		if reason := capSt.GetUnavailableReason(); reason != "" {
			return "unavailable (" + reason + ")"
		}
		return "unavailable"
	default:
		if noteCount > 0 {
			return fmt.Sprintf("off (%s)", pluralize(noteCount, "issue", "issues"))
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
			st := d.effectiveStatus()
			if st == nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "\nDetails for %s\n", termsanitize.SingleLine(d.label())); err != nil {
				return err
			}
			for _, command := range st.GetTerminal().GetCliCommands() {
				state := strings.ToLower(strings.TrimPrefix(command.State.String(), "SETUP_CLI_COMMAND_STATE_"))
				if _, err := fmt.Fprintf(w, "  %s · %s · %s\n", termsanitize.SingleLine(command.Command), state, termsanitize.SingleLine(command.Path)); err != nil {
					return err
				}
			}
			if st.BackupDirectory != "" {
				if _, err := fmt.Fprintf(w, "  Backups: %s\n", termsanitize.SingleLine(st.BackupDirectory)); err != nil {
					return err
				}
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
		} else {
			backups := 0
			for _, change := range d.Result.GetChanges() {
				if change.BackupPath != "" {
					backups++
				}
			}
			summary := destLabel + " · " + pluralize(len(d.Result.GetChanges()), "change", "changes")
			if backups > 0 {
				summary += " · " + pluralize(backups, "backup", "backups")
			}
			if _, err := fmt.Fprintln(w, summary); err != nil {
				return err
			}
			if d.Result.GetTerminalConfigured() && d.Result.GetApplyError() == "" {
				if _, err := fmt.Fprintln(w, "Open a new terminal to use lmx."); err != nil {
					return err
				}
			}
			for _, note := range allSetupNotes(d.effectiveStatus()) {
				if note.Severity == pb.SetupNoteSeverity_SETUP_NOTE_SEVERITY_INFO {
					continue
				}
				if err := writeSetupNote(w, "  - ", note, true); err != nil {
					return err
				}
			}
		}
		for _, warning := range d.Result.GetWarnings() {
			if _, err := fmt.Fprintln(w, "  Warning:", termsanitize.SingleLine(warning)); err != nil {
				return err
			}
		}
		if message := d.Result.GetApplyError(); message != "" {
			if _, err := fmt.Fprintln(w, "  Error:", termsanitize.SingleLine(message)); err != nil {
				return err
			}
		}
		for _, failure := range d.Result.GetRestoreFailures() {
			for _, line := range []string{failure.Instruction, failure.SourcePath, failure.DestinationPath} {
				if line != "" {
					if _, err := fmt.Fprintln(w, "  ", termsanitize.SingleLine(line)); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func finishSetup(inv *cli.Invocation, report setupReport) (any, error) {
	failed := false
	for _, d := range report.Destinations {
		if d.Error != "" || d.Result.GetApplyError() != "" {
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
