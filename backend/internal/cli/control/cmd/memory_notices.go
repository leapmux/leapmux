package cmd

import (
	"fmt"
	"io"
	"strings"

	googleemptypb "google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// ---------------------------------------------------------------------------
// Post-change memory notices (`memory notices`, `memory dismiss`, `memory revert`)
// ---------------------------------------------------------------------------

type memoryNoticeRow struct {
	ID                   string       `json:"id" table:"ID,short"`
	Kind                 string       `json:"kind" table:"KIND"`
	Target               string       `json:"target" table:"TARGET"`
	Summary              string       `json:"summary"`
	By                   *changeActor `json:"by,omitempty" table:"BY"`
	Versions             uint32       `json:"versions" table:"VERSIONS"`
	ChangedAt            string       `json:"changed_at,omitempty" table:"CHANGED,dim"`
	SnoozedUntil         string       `json:"snoozed_until,omitempty"`
	BaselineExpired      bool         `json:"baseline_expired,omitempty"`
	DeletedEntries       uint32       `json:"deleted_entries,omitempty"`
	HasPermissionWarning bool         `json:"has_permission_warning,omitempty"`
	PermissionWarning    string       `json:"permission_warning,omitempty"`
	ChangeID             string       `json:"change_id"`
}

func (memoryNoticeRow) MapText(text string) string { return visibleText(text) }

type memoryNoticeList struct {
	Notices []memoryNoticeRow `json:"notices"`
}

func (memoryNoticeList) MapText(text string) string { return visibleText(text) }

type memoryNoticeDiff struct {
	Label     string `json:"label"`
	Before    string `json:"before,omitempty"`
	After     string `json:"after,omitempty"`
	IsWarning bool   `json:"is_warning,omitempty"`
}

type memoryNoticeEarlierVersion struct {
	Number          uint32             `json:"number"`
	RestoreChangeID string             `json:"restore_change_id,omitempty"`
	ReplacedAt      string             `json:"replaced_at,omitempty"`
	ReplacedBy      *changeActor       `json:"replaced_by,omitempty"`
	Differences     []memoryNoticeDiff `json:"differences,omitempty"`
}

type memoryNoticeDetail struct {
	memoryNoticeRow
	TotalDifferences []memoryNoticeDiff           `json:"total_differences,omitempty"`
	EarlierVersions  []memoryNoticeEarlierVersion `json:"earlier_versions,omitempty"`
}

func writeNoticeDiffs(b *strings.Builder, indent string, diffs []memoryNoticeDiff) {
	for _, diff := range diffs {
		fmt.Fprintf(b, "%s%s\n", indent, termsanitize.SingleLine(visibleText(diff.Label)))
		if diff.Before != "" {
			fmt.Fprintf(b, "%s  before: %s\n", indent, termsanitize.Text(visibleText(diff.Before)))
		}
		if diff.After != "" {
			fmt.Fprintf(b, "%s  after: %s\n", indent, termsanitize.Text(visibleText(diff.After)))
		}
	}
}

func skippedEntriesSentence(skipped uint32) string {
	if skipped == 0 {
		return ""
	}
	verb := "were"
	if skipped == 1 {
		verb = "was"
	}
	return fmt.Sprintf(" %s already restored or moved elsewhere %s left untouched.", pluralize(int(skipped), "entry", "entries"), verb)
}

func (d memoryNoticeDetail) RenderText(w io.Writer) error {
	var b strings.Builder
	line := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%s: %s\n", key, termsanitize.SingleLine(visibleText(value)))
		}
	}
	fmt.Fprintf(&b, "%s\n", termsanitize.SingleLine(visibleText(d.Summary)))
	line("id", d.ID)
	line("kind", d.Kind)
	line("target", d.Target)
	if d.By != nil {
		line("by", d.By.name)
	}
	line("changed", d.ChangedAt)
	if d.SnoozedUntil != "" {
		line("snoozed until", d.SnoozedUntil)
	}
	if d.DeletedEntries > 0 {
		line("deleted entries", fmt.Sprintf("%d (restored together with this role)", d.DeletedEntries))
	}
	if d.HasPermissionWarning && d.PermissionWarning != "" {
		line("warning", d.PermissionWarning)
	}
	if d.BaselineExpired {
		b.WriteString("\nThe earlier version is older than 30 days and can no longer be restored.\n")
	}
	if len(d.TotalDifferences) > 0 {
		b.WriteString("\nChanges since version 1\n")
		writeNoticeDiffs(&b, "  ", d.TotalDifferences)
	}
	if len(d.EarlierVersions) > 0 {
		fmt.Fprintf(&b, "\nEarlier versions. Bring one back with: leapmux memory revert %s --version <number>\n", cli.ShortID(d.ID))
		for i, v := range d.EarlierVersions {
			if i > 0 && d.EarlierVersions[i-1].Number > v.Number+1 {
				fmt.Fprintf(&b, "  %s between them\n", pluralize(int(d.EarlierVersions[i-1].Number-v.Number-1), "version"))
			}
			who := "someone"
			if v.ReplacedBy != nil && v.ReplacedBy.name != "" {
				who = v.ReplacedBy.name
			}
			fmt.Fprintf(&b, "  Version %d, until %s. %s changed:\n", v.Number, termsanitize.SingleLine(v.ReplacedAt), termsanitize.SingleLine(visibleText(who)))
			writeNoticeDiffs(&b, "    ", v.Differences)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func noticeTargetLabel(m *memoryCall, view *leapmuxv1.MemoryNoticeView) string {
	n := view.GetNotice()
	switch t := n.GetTarget().GetTarget().(type) {
	case *leapmuxv1.MemoryNoticeTarget_RoleId:
		if r := view.GetPresentRole().GetRole().GetName(); r != "" {
			return "Role: " + r
		}
		if lbl := n.GetTargetLabel(); lbl != "" {
			return "Role: " + lbl
		}
		return "Role: " + t.RoleId
	case *leapmuxv1.MemoryNoticeTarget_EntryId:
		if e := view.GetPresentEntry().GetEntry().GetTitle(); e != "" {
			return e
		}
		if lbl := n.GetTargetLabel(); lbl != "" {
			return lbl
		}
		return cli.ShortID(t.EntryId)
	case *leapmuxv1.MemoryNoticeTarget_InstructionsLevel:
		return "Instructions: " + m.levelRef(t.InstructionsLevel).shown
	case *leapmuxv1.MemoryNoticeTarget_Settings:
		return "Memory settings"
	case *leapmuxv1.MemoryNoticeTarget_LaunchDefaults:
		return "Launch defaults"
	default:
		return view.GetSummary()
	}
}

func (m *memoryCall) noticeRow(view *leapmuxv1.MemoryNoticeView) memoryNoticeRow {
	n := view.GetNotice()
	return memoryNoticeRow{
		ID:                   view.GetNoticeId(),
		Kind:                 enumToken(n.GetKind()),
		Target:               noticeTargetLabel(m, view),
		Summary:              view.GetSummary(),
		By:                   changeActorOf(n.GetChangedBy()),
		Versions:             view.GetEarlierVersions(),
		ChangedAt:            formatTime(n.GetChangedAt()),
		SnoozedUntil:         formatTime(n.GetSnoozedUntil()),
		BaselineExpired:      view.GetBaselineExpired(),
		DeletedEntries:       view.GetDeletedEntries(),
		HasPermissionWarning: view.GetHasPermissionWarning(),
		PermissionWarning:    view.GetPermissionWarning(),
		ChangeID:             view.GetChangeId(),
	}
}

func noticeDiffsOf(diffs []*leapmuxv1.MemoryNoticeDifference) []memoryNoticeDiff {
	out := make([]memoryNoticeDiff, 0, len(diffs))
	for _, d := range diffs {
		out = append(out, memoryNoticeDiff{
			Label:     d.GetLabel(),
			Before:    d.GetOldValue(),
			After:     d.GetNewValue(),
			IsWarning: d.GetIsWarning(),
		})
	}
	return out
}

func (m *memoryCall) notices() ([]*leapmuxv1.MemoryNoticeView, error) {
	resp := &leapmuxv1.ListMemoryNoticesResponse{}
	err := m.call(leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, &leapmuxv1.ListMemoryNoticesRequest{}, resp)
	return resp.GetNotices(), err
}

func (m *memoryCall) findNotice(raw string) (*leapmuxv1.MemoryNoticeView, error) {
	handle, err := normalizeIDHandle(raw, "notice id")
	if err != nil {
		return nil, err
	}
	handle = memory.NormalizeNoticeID(handle)
	if handle == "" {
		return nil, cli.Usagef("notice id is empty")
	}
	notices, err := m.notices()
	if err != nil {
		return nil, err
	}
	notice, matches, ok := lookupByIDPrefixMin(notices, handle, minMemoryPrefix, (*leapmuxv1.MemoryNoticeView).GetNoticeId)
	if ok {
		return notice, nil
	}
	if len(matches) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "there is no active notice %s", handle).WithHint(`list active notices with "leapmux memory notices"`)
	}
	e := cli.Newf(cli.CodeAmbiguousTarget, "%q matches %d notices", handle, len(matches)).WithHint("give more characters of the id")
	for _, match := range matches {
		e.Candidates = append(e.Candidates, cli.Candidate{ID: match.GetNoticeId(), Kind: "notice", Title: match.GetSummary()})
	}
	return nil, e
}

func runMemoryNotices(inv *cli.Invocation) (any, error) {
	if inv.HasArg("notice") {
		var result memoryNoticeDetail
		err := withMemory(inv, func(m *memoryCall) error {
			found, err := m.findNotice(inv.Arg("notice"))
			if err != nil {
				return err
			}
			resp := &leapmuxv1.GetMemoryNoticeResponse{}
			if err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, &leapmuxv1.GetMemoryNoticeRequest{
				NoticeId: found.GetNoticeId(),
			}, resp); err != nil {
				return err
			}
			result = memoryNoticeDetail{
				memoryNoticeRow:  m.noticeRow(resp.GetNotice()),
				TotalDifferences: noticeDiffsOf(resp.GetTotalDifferences()),
			}
			for _, ev := range resp.GetEarlierVersions() {
				result.EarlierVersions = append(result.EarlierVersions, memoryNoticeEarlierVersion{
					Number:          ev.GetNumber(),
					RestoreChangeID: ev.GetRestoreChangeId(),
					ReplacedAt:      formatTime(ev.GetReplacedAt()),
					ReplacedBy:      changeActorOf(ev.GetReplacedBy()),
					Differences:     noticeDiffsOf(ev.GetDifferences()),
				})
			}
			m.noteOldCopy()
			return nil
		})
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	result := memoryNoticeList{Notices: []memoryNoticeRow{}}
	err := withMemory(inv, func(m *memoryCall) error {
		notices, err := m.notices()
		if err != nil {
			return err
		}
		for _, view := range notices {
			result.Notices = append(result.Notices, m.noticeRow(view))
		}
		m.noteOldCopy()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type memoryNoticeDismissed struct {
	ID      string `json:"id"`
	Summary string `json:"summary,omitempty"`
}

func (d memoryNoticeDismissed) RenderText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "Dismissed notice %s.\n", cli.ShortID(d.ID))
	return err
}

func (d memoryNoticeDismissed) QuietLines() []string { return []string{d.ID} }

func runMemoryDismiss(inv *cli.Invocation) (any, error) {
	var result memoryNoticeDismissed
	err := withMemory(inv, func(m *memoryCall) error {
		found, err := m.findNotice(inv.Arg("notice"))
		if err != nil {
			return err
		}
		if err := m.decide(leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, &leapmuxv1.SetMemoryNoticeRequest{
			NoticeId:         found.GetNoticeId(),
			ExpectedChangeId: found.GetChangeId(),
			Action:           &leapmuxv1.SetMemoryNoticeRequest_Dismiss{Dismiss: &googleemptypb.Empty{}},
			ChangeId:         newChangeID(),
		}, &leapmuxv1.SetMemoryNoticeResponse{}); err != nil {
			return err
		}
		result = memoryNoticeDismissed{ID: found.GetNoticeId(), Summary: found.GetSummary()}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type memoryNoticeReverted struct {
	ID              string `json:"id"`
	Target          string `json:"target"`
	Version         uint32 `json:"version"`
	RestoredEntries uint32 `json:"restored_entries,omitempty"`
	SkippedEntries  uint32 `json:"skipped_entries,omitempty"`
}

func (r memoryNoticeReverted) RenderText(w io.Writer) error {
	line := fmt.Sprintf("Restored %s to version %d.", termsanitize.SingleLine(visibleText(r.Target)), r.Version)
	if r.RestoredEntries > 0 {
		line = fmt.Sprintf("Restored %s and %s to version %d.", termsanitize.SingleLine(visibleText(r.Target)), pluralize(int(r.RestoredEntries), "entry", "entries"), r.Version)
	}
	line += skippedEntriesSentence(r.SkippedEntries)
	_, err := fmt.Fprintln(w, line)
	return err
}

func (r memoryNoticeReverted) QuietLines() []string { return []string{r.ID} }

func runMemoryRevert(inv *cli.Invocation) (any, error) {
	version, err := inv.Command.Flags().GetUint32("version")
	if err != nil {
		return nil, err
	}
	if inv.Changed("version") && version == 0 {
		return nil, cli.Usagef("--version must be 1 or more")
	}
	var result memoryNoticeReverted
	err = withMemory(inv, func(m *memoryCall) error {
		found, err := m.findNotice(inv.Arg("notice"))
		if err != nil {
			return err
		}
		resp := &leapmuxv1.RestoreMemoryNoticeTargetResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, &leapmuxv1.RestoreMemoryNoticeTargetRequest{
			NoticeId:         found.GetNoticeId(),
			ExpectedChangeId: found.GetChangeId(),
			Version:          version,
			ChangeId:         newChangeID(),
		}, resp); err != nil {
			return err
		}
		effectiveVersion := max(version, 1)
		result = memoryNoticeReverted{
			ID:              found.GetNoticeId(),
			Target:          noticeTargetLabel(m, found),
			Version:         effectiveVersion,
			RestoredEntries: resp.GetRestoredEntries(),
			SkippedEntries:  resp.GetSkippedEntries(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
