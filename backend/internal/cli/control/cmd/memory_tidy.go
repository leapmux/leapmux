package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/automation"
)

func newMemoryTidyLeaf(workerFlag func(*pflag.FlagSet)) *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:     "tidy",
		Short:   "Create an Automation that tidies up the shared memory regularly",
		Mutates: true,
		Long: `Create an Automation that tidies up the shared memory on a schedule.

Its agent can change the entries of every level except the workspaces, when the run
looks at them. It can read the committed files of your repositories on this machine.

With --dry-run, nothing is created and the YAML file is printed instead.`,
		Examples: []cli.Example{
			{Command: "leapmux memory tidy"},
			{Command: `leapmux memory tidy --time "sun 08:00" --provider claude`},
			{Command: "leapmux memory tidy --dry-run"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("time", "", `schedule for the tidying run (default: "mon 09:00" in the machine's time zone)`)
			fs.String("provider", "", "provider of the agent (default: claude)")
			fs.Bool("dry-run", false, "print the Automation file and present numbers without creating it")
			workerFlag(fs)
		},
		Run: runMemoryTidy,
	})
}

func newMemoryTidyNextLeaf(workerFlag func(*pflag.FlagSet)) *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "tidy-next",
		Short: "Print the next page of entries for an active memory tidying run",
		Long: `Print the next page of changed entries during an active memory tidying run. Only the
agent of an active tidying run can call this command. Pass --done <page> after finishing
the previous page to record what the run saw and advance to the next page.`,
		Examples: []cli.Example{
			{Command: "leapmux memory tidy-next"},
			{Command: "leapmux memory tidy-next --done 1"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Uint32("done", 0, "the page number that you just finished (0 to read the current page)")
			workerFlag(fs)
		},
		Run: runMemoryTidyNext,
	})
}

func newMemoryCheckLeaf(workerFlag func(*pflag.FlagSet)) *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "check <entry>",
		Short: "Read or search committed code for a shared memory entry",
		Long: `Read a committed file or search committed code in the repository version that belongs to
a shared memory entry. Only the user or the agent of an active tidying run for a printed
entry can call this command.`,
		Args: map[string]string{"entry": memoryEntryHelp},
		Examples: []cli.Example{
			{Command: "leapmux memory check 8f2k --path night.conf"},
			{Command: `leapmux memory check 8f2k --search "retryDelay"`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("path", "", "path of the committed file inside the repository")
			fs.String("search", "", "search committed files for this text")
			workerFlag(fs)
		},
		Complete: completeMemoryEntries,
		Run:      runMemoryCheck,
	})
}

type memoryTidyResult struct {
	ID                     string `json:"id,omitempty"`
	Name                   string `json:"name,omitempty"`
	WorkerID               string `json:"worker_id,omitempty"`
	DryRun                 bool   `json:"dry_run,omitempty"`
	Next                   string `json:"next,omitempty"`
	ChangedEntries         uint32 `json:"changed_entries"`
	ChangedLevels          uint32 `json:"changed_levels"`
	Runs                   uint32 `json:"runs"`
	Repositories           uint32 `json:"repositories"`
	RepositoriesWithFolder uint32 `json:"repositories_with_folder"`
	MinChanges             uint32 `json:"min_changes"`
	File                   string `json:"file,omitempty"`
}

func (r memoryTidyResult) QuietLines() []string {
	if r.ID == "" {
		return nil
	}
	return []string{r.ID}
}

func (r memoryTidyResult) RenderText(w io.Writer) error {
	if r.DryRun {
		_, err := io.WriteString(w, r.File)
		return err
	}
	p := &textPage{}
	p.line(0, "Created %s (%s).", r.Name, cli.ShortID(r.ID))
	p.line(0, "%s", memory.TidyRightsSentence1)
	p.line(0, "%s", memory.TidyRightsSentence2)
	if r.Next != "" {
		p.key(0, "next", r.Next)
	}
	p.key(0, "now", fmt.Sprintf("%s in %s",
		pluralize(int(r.ChangedEntries), "changed entry", "changed entries"),
		pluralize(int(r.ChangedLevels), "level", "levels")))
	p.line(0, "Delete it with: leapmux automation delete %s", cli.ShortID(r.ID))
	return p.writeTo(w)
}

func runMemoryTidy(inv *cli.Invocation) (any, error) {
	schedule := strings.TrimSpace(stringFlag(inv, "time"))
	providerText := strings.TrimSpace(stringFlag(inv, "provider"))
	dryRun := boolFlag(inv, "dry-run")

	if schedule != "" {
		if _, err := automation.ParseSchedule(schedule, "UTC"); err != nil {
			return nil, cli.Usagef("invalid --time %q: %s", schedule, err)
		}
	}

	var provider leapmuxv1.AgentProvider
	if providerText != "" {
		var ok bool
		provider, ok = agentlabels.ParseProvider(providerText)
		if !ok {
			return nil, cli.Usagef("unknown --provider %q", providerText)
		}
	}

	var out memoryTidyResult
	err := withMemory(inv, func(m *memoryCall) error {
		stateResp := &leapmuxv1.GetMemoryStateResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, &leapmuxv1.GetMemoryStateRequest{}, stateResp); err != nil {
			return err
		}
		if !stateResp.GetState().GetEnabled() {
			return cli.Newf(cli.CodeConflict, "The shared memory is off. Turn it on first.")
		}

		statusResp := &leapmuxv1.GetMemoryTidyStatusResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure, &leapmuxv1.GetMemoryTidyStatusRequest{}, statusResp); err != nil {
			return err
		}
		spec := statusResp.GetSpec()
		if spec == nil {
			return cli.Newf(cli.CodeInternal, "the Worker returned no tidying Automation specification")
		}
		if schedule != "" && len(spec.GetEvents()) > 0 && spec.GetEvents()[0].GetTime() != nil {
			spec.GetEvents()[0].GetTime().Expression = schedule
		}
		if provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			if spec.Launch == nil {
				spec.Launch = &leapmuxv1.AgentLaunch{Scratch: true}
			}
			spec.Launch.AgentProvider = provider
		}

		out = memoryTidyResult{
			Name:                   spec.GetName(),
			WorkerID:               m.machine.channel.workerID,
			DryRun:                 dryRun,
			ChangedEntries:         statusResp.GetChangedEntries(),
			ChangedLevels:          statusResp.GetChangedLevels(),
			Runs:                   statusResp.GetRuns(),
			Repositories:           statusResp.GetRepositories(),
			RepositoriesWithFolder: statusResp.GetRepositoriesWithFolder(),
			MinChanges:             statusResp.GetMinChanges(),
		}

		if dryRun {
			yamlText, err := automationfile.Write(spec, "", nil)
			if err != nil {
				return err
			}
			out.File = yamlText
			_ = inv.Printer.Notice("Now: %s in %s (%s). A run starts with %d.",
				pluralize(int(out.ChangedEntries), "changed entry", "changed entries"),
				pluralize(int(out.ChangedLevels), "level", "levels"),
				pluralize(int(out.Runs), "run", "runs"), out.MinChanges)
			return nil
		}

		listResp := &leapmuxv1.ListAutomationsResponse{}
		if err := m.call(leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, &leapmuxv1.ListAutomationsRequest{}, listResp); err != nil {
			return err
		}
		for _, existing := range listResp.GetAutomations() {
			if existing.GetName() == spec.GetName() && !isDeletedAutomation(existing) {
				return cli.Newf(cli.CodeConflict, "%s already has an Automation with the name %q (%s).",
					m.ownName(), spec.GetName(), cli.ShortID(existing.GetAutomationId())).
					WithHint("See it with: leapmux automation get %s", cli.ShortID(existing.GetAutomationId()))
			}
		}

		saveResp := &leapmuxv1.SaveAutomationResponse{}
		if err := m.call(leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure, &leapmuxv1.SaveAutomationRequest{
			AutomationId: newChangeID(),
			Spec:         spec,
		}, saveResp); err != nil {
			return err
		}
		if faults := saveResp.GetFaults(); len(faults) > 0 {
			lines := make([]string, len(faults))
			for i, f := range faults {
				lines[i] = faultLine(0, f.GetField(), f.GetText())
			}
			return faultsError(lines)
		}
		saved := saveResp.GetAutomation()
		out.ID = saved.GetAutomationId()
		out.Name = saved.GetName()
		if starts, _ := startsOf(saved); len(starts) > 0 {
			out.Next = starts[0].Title + ", " + starts[0].At.TextValue()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type memoryTidyNextResult struct {
	Text        string `json:"text"`
	Finished    bool   `json:"finished"`
	ChangesLeft uint32 `json:"changes_left"`
}

func (r memoryTidyNextResult) RenderText(w io.Writer) error {
	text := r.Text
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, err := io.WriteString(w, text)
	return err
}

func runMemoryTidyNext(inv *cli.Invocation) (any, error) {
	done, _ := inv.Command.Flags().GetUint32("done")
	var out memoryTidyNextResult
	err := withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.NextMemoryTidyPageResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure, &leapmuxv1.NextMemoryTidyPageRequest{DonePage: done}, resp); err != nil {
			return err
		}
		out = memoryTidyNextResult{
			Text:        resp.GetText(),
			Finished:    resp.GetFinished(),
			ChangesLeft: resp.GetChangesLeft(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type memoryCheckResult struct {
	Branch     string `json:"branch,omitempty"`
	KnownSince string `json:"known_since,omitempty"`
	Text       string `json:"text"`
	Truncated  bool   `json:"truncated,omitempty"`
}

func (r memoryCheckResult) RenderText(w io.Writer) error {
	var b strings.Builder
	if r.Branch != "" {
		if r.KnownSince != "" {
			fmt.Fprintf(&b, "Branch: %s (as this machine knows it since %s)\n", r.Branch, r.KnownSince)
		} else {
			fmt.Fprintf(&b, "Branch: %s\n", r.Branch)
		}
	}
	b.WriteString(r.Text)
	if !strings.HasSuffix(r.Text, "\n") {
		b.WriteByte('\n')
	}
	if r.Truncated {
		b.WriteString("[Output truncated at 10 KB.]\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func runMemoryCheck(inv *cli.Invocation) (any, error) {
	if len(inv.Args) < 1 {
		return nil, cli.Usagef("give the entry ID to check")
	}
	entryID := strings.TrimSpace(inv.Args[0])
	filePath := strings.TrimSpace(stringFlag(inv, "path"))
	search := strings.TrimSpace(stringFlag(inv, "search"))
	switch {
	case filePath != "" && search != "":
		return nil, cli.Usagef("--path and --search exclude each other; pass only one")
	case filePath == "" && search == "":
		return nil, cli.Usagef("pass --path <file> or --search <word>")
	}

	req := &leapmuxv1.CheckMemoryEntryRequest{EntryId: entryID}
	if filePath != "" {
		req.Look = &leapmuxv1.CheckMemoryEntryRequest_Path{Path: filePath}
	} else {
		req.Look = &leapmuxv1.CheckMemoryEntryRequest_Search{Search: search}
	}

	var out memoryCheckResult
	err := withMemory(inv, func(m *memoryCall) error {
		resp := &leapmuxv1.CheckMemoryEntryResponse{}
		if err := m.call(leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure, req, resp); err != nil {
			return err
		}
		since := ""
		if ts := resp.GetKnownSince(); ts != nil && !ts.AsTime().IsZero() {
			since = ts.AsTime().UTC().Format("2006-01-02")
		}
		out = memoryCheckResult{
			Branch:     resp.GetBranch(),
			KnownSince: since,
			Text:       resp.GetText(),
			Truncated:  resp.GetTruncated(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
