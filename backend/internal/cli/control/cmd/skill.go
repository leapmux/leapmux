package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const skillStandalonePreviewHelp = "On standalone SSH, use --dry-run to preview. To write on a remote machine, select a persistently registered Worker."

const skillTargetUsage = "skill root ID, auto to discover installed roots, or dir:<path> locally (repeat for multiple roots)"

func newSkillCommand() *cobra.Command {
	showCmd := cli.NewLeaf(cli.Leaf{
		Use:   "show <skill>",
		Short: "Print SKILL.md or companion reference documents for a bundled skill",
		Args:  map[string]string{"skill": "bundled skill name (see `leapmux skill list`)"},
		Examples: []cli.Example{
			{Command: "leapmux skill show leapmux"},
			{Command: "leapmux skill show leapmux-review"},
			{Comment: "List companion reference documents for a skill.", Command: "leapmux skill show leapmux-review --references"},
			{Comment: "Print one companion reference document.", Command: "leapmux skill show leapmux-review --reference review-schemas"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("references", false, "list companion reference names bundled with this skill")
			fs.String("reference", "", "print one companion reference document instead of SKILL.md")
		},
		Complete: completeSkillNames,
		Run:      runSkillShow,
	})
	cli.DisallowInheritedFlags(showCmd, "hub", "ssh", "via-worker")
	cli.MarkLocalOnly(showCmd)

	diffCmd := cli.NewLeaf(cli.Leaf{
		Use:   "diff [skill]...",
		Short: "Show unified diffs between installed skills and the bundled catalog",
		Args:  map[string]string{"skill": "bundled skill names to diff (omit to diff installed skills)"},
		Examples: []cli.Example{
			{Comment: "Show local edits or outdated files for installed skills.", Command: "leapmux skill diff"},
			{Comment: "Diff one bundled skill across auto-detected targets.", Command: "leapmux skill diff leapmux"},
			{Comment: "Diff every bundled skill in the current repository.", Command: "leapmux skill diff --all --scope project"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addSkillScopeFlags(fs, skillTargetUsage)
			fs.Bool("all", false, "include every bundled skill, including uninstalled skills")
		},
		Complete: completeSkillNames,
		Run:      runSkillDiff,
	})

	skillRemotePolicy := commandSshPolicy{temporary: temporarySshAllow}
	skillPreviewPolicy := commandSshPolicy{temporary: temporarySshDryRun}
	targets := []string{"auto"}
	for _, target := range skills.StandardTargets() {
		targets = append(targets, string(target))
	}
	targets = append(targets, "dir:<path>")
	cmd := cli.SetAliases(cli.Group("skill", "Inspect and install LeapMux agent skills locally or on a Worker",
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   "List bundled LeapMux agent skills and their install state",
			Examples: []cli.Example{
				{Command: "leapmux skill list"},
				{Comment: "Check installed skill state on a remote Worker.", Command: "leapmux skill list --worker name:build-box"},
				{Comment: "Inspect project-scoped skills in the current repository.", Command: "leapmux skill list --scope project"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addSkillScopeFlags(fs, skillTargetUsage)
			},
			Run: runSkillList,
		}), skillRemotePolicy),
		showCmd,
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:   "status",
			Short: "Show installed vs. bundled skill state and Worker auto-sync status",
			Examples: []cli.Example{
				{Command: "leapmux skill status"},
				{Command: "leapmux skill status --worker name:build-box --json"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addSkillScopeFlags(fs, skillTargetUsage)
			},
			Run: runSkillStatus,
		}), skillRemotePolicy),
		withSshPolicy(diffCmd, skillRemotePolicy),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:     "install [skill]...",
			Aliases: []string{"add"},
			Short:   "Install or refresh LeapMux agent skills locally or on a Worker",
			Mutates: true,
			Long: `Install bundled LeapMux SKILL.md playbooks (plus companion references and
Codex metadata) into standard coding-agent skill directories so agents (Claude
Code, Codex, OpenCode, Gemini CLI, Antigravity, Cursor, and others) can invoke
them directly.

For a user install, --target auto always includes ~/.agents/skills. It detects
Claude's configuration directory (an absolute CLAUDE_CONFIG_DIR or ~/.claude) and installs
under its skills subdirectory. It also detects existing Codex, Cursor, Gemini
and Antigravity skill directories. Antigravity uses ~/.gemini/config/skills.
Pass --target
` + strings.Join(targets, "|") + ` or --scope project to target
another location. A custom dir:<path> applies only to local installation. Pass
--worker <worker> to enable and sync skills on a remote Worker over E2EE (with
optional --auto-sync to keep them updated on Worker startup).

` + skillStandalonePreviewHelp + `

Installing via the leapmux CLI always matches the installed binary offline;
installing via "npx skills add leapmux/leapmux" tracks the main branch.

Locally edited or unmanaged skill files are never overwritten unless --force
is passed.`,
			Args: map[string]string{"skill": "bundled skill names to install (or pass --all)"},
			Examples: []cli.Example{
				{Comment: "Install all bundled skills into auto-detected targets.", Command: "leapmux skill install --all"},
				{Comment: "Install specific skills into the current repo.", Command: "leapmux skill install leapmux leapmux-review --scope project"},
				{Comment: "Enable and auto-sync all skills on a remote Worker.", Command: "leapmux skill install --all --worker name:build-box --auto-sync"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addSkillScopeFlags(fs, skillTargetUsage)
				fs.Bool("all", false, "select every bundled skill")
				fs.Bool("dry-run", false, "preview changes without writing any files or settings")
				fs.Bool("force", false, "overwrite locally modified or unmanaged skill files")
				fs.Bool("auto-sync", false, "with --worker, keep enabled skills refreshed automatically on Worker startup")
				fs.Bool("no-auto-sync", false, "with --worker, disable automatic skill refresh on Worker startup")
			},
			Complete: completeSkillNames,
			Run:      runSkillInstall,
		}), skillPreviewPolicy),
		withSshPolicy(cli.NewLeaf(cli.Leaf{
			Use:         "uninstall [skill]...",
			Aliases:     []string{"rm", "remove"},
			Short:       "Remove LeapMux-managed agent skills locally or from a Worker",
			Mutates:     true,
			Long:        "Remove LeapMux-managed agent skills locally or from a Worker.\n\nOn a Worker, specify skill names or --all to remove skills from its selected targets. To remove a target from startup updates and uninstall its enabled skill copies, specify --target alone. Other targets keep their selection.\n\n" + skillStandalonePreviewHelp,
			Destructive: true,
			Args:        map[string]string{"skill": "bundled skill names to remove (or pass --all)"},
			Examples: []cli.Example{
				{Command: "leapmux skill uninstall leapmux-council"},
				{Command: "leapmux skill uninstall --all --worker name:build-box"},
				{Comment: "Stop updating the Claude target and remove its enabled skill copies.", Command: "leapmux skill uninstall --worker name:build-box --target claude"},
			},
			Flags: func(fs *pflag.FlagSet) {
				addSkillScopeFlags(fs, skillTargetUsage)
				fs.Bool("all", false, "select every bundled skill")
				fs.Bool("dry-run", false, "preview changes without writing any files or settings")
				fs.Bool("force", false, "also remove locally modified or unmanaged skill files")
				fs.Bool("no-auto-sync", false, "with --worker, disable automatic skill refresh on Worker startup")
			},
			Complete: completeSkillNames,
			Run:      runSkillUninstall,
		}), skillPreviewPolicy),
	), "skills")
	cli.MarkLocalUnlessFlags(cmd, workerFlag, "ssh")
	return cmd
}

func addLocalSkillScopeFlags(fs *pflag.FlagSet, targetUsage string) {
	fs.StringArray("target", nil, targetUsage)
	fs.String("scope", "user", "local install scope: user (home directory) or project (current working directory)")
	cli.SetEnum(fs, "scope", "user", "project")
	cli.SetFlagGroup(fs, "scope", "Destination")
	cli.SetFlagGroup(fs, "target", "Destination")
}

func addSkillScopeFlags(fs *pflag.FlagSet, targetUsage string) {
	addLocalSkillScopeFlags(fs, targetUsage)
	// Register --worker without an environment default so commands inside a
	// LeapMux tab default to the local machine unless the caller passes --worker or --ssh.
	fs.String(workerFlag, "", `the Worker to inspect or manage skills on: an id, a unique id prefix, "name:<name>", "ssh:<target>", or "self"; omit for local machine`)
}

func skillRemoteMode(inv *cli.Invocation) (bool, error) {
	intent, err := extractWorkerTargetIntent(inv)
	if err != nil {
		return false, err
	}
	return intent.isExplicit(), nil
}

func completeSkillNames(_ *cobra.Command, _ cli.ArgSpec, prefix string) ([]string, cobra.ShellCompDirective) {
	var out []string
	for _, s := range skills.Catalog() {
		if strings.HasPrefix(s.Name, prefix) {
			out = append(out, s.Name+"\t"+s.Description)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

type skillTargetStatusRow struct {
	Target           string `json:"target"`
	State            string `json:"state"`
	InstalledVersion string `json:"installed_version,omitempty"`
	Path             string `json:"path,omitempty"`
}

type skillTargetStatusRows []skillTargetStatusRow

func (rows skillTargetStatusRows) TextValue() string {
	if len(rows) == 0 {
		return ""
	}
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, termsanitize.SingleLine(row.Target)+":"+termsanitize.SingleLine(row.State))
	}
	return strings.Join(parts, ", ")
}

type skillRow struct {
	Name             string                `json:"name" table:"SKILL"`
	State            string                `json:"state" table:"STATE,state"`
	Targets          skillTargetStatusRows `json:"targets,omitempty" table:"TARGETS"`
	Enabled          *bool                 `json:"enabled,omitempty" table:"ENABLED"`
	InstalledVersion string                `json:"installed_version,omitempty" table:"INSTALLED"`
	BundledVersion   string                `json:"bundled_version" table:"BUNDLED"`
	Description      string                `json:"description" table:"DESCRIPTION"`
	Path             string                `json:"path,omitempty"`
	References       []string              `json:"references,omitempty"`
}

type skillRows []skillRow

func (rows skillRows) DefaultHiddenColumns() []string {
	hasTargets := false
	hasEnabled := false
	hasInstalled := false
	for _, row := range rows {
		if len(row.Targets) > 1 {
			hasTargets = true
		}
		if row.Enabled != nil {
			hasEnabled = true
		}
		if row.InstalledVersion != "" {
			hasInstalled = true
		}
	}
	var hidden []string
	if !hasTargets {
		hidden = append(hidden, "targets")
	}
	if !hasEnabled {
		hidden = append(hidden, "enabled")
	}
	if !hasInstalled {
		hidden = append(hidden, "installed_version")
	}
	return hidden
}

type skillWorkerPolicyStatus struct {
	ConfiguredTargets    *[]string `json:"configured_targets,omitempty"`
	StartupUpdatesActive *bool     `json:"startup_updates_active,omitempty"`
	StartupUpdatesReason string    `json:"startup_updates_reason,omitempty"`
}

func workerPolicyStatus(response *leapmuxv1.GetWorkerSkillsResponse) skillWorkerPolicyStatus {
	if response == nil {
		return skillWorkerPolicyStatus{}
	}
	return skillWorkerPolicyStatus{
		ConfiguredTargets:    ptrconv.Ptr(ptrconv.NonNil(response.GetConfiguredTargets())),
		StartupUpdatesActive: ptrconv.Ptr(response.GetStartupUpdatesActive()),
		StartupUpdatesReason: response.GetStartupUpdatesReason(),
	}
}

func (p skillWorkerPolicyStatus) renderText(w io.Writer, inspectedTargets []string) error {
	if p.ConfiguredTargets != nil && !slices.Equal(*p.ConfiguredTargets, inspectedTargets) {
		clean := make([]string, 0, len(*p.ConfiguredTargets))
		for _, target := range *p.ConfiguredTargets {
			clean = append(clean, termsanitize.SingleLine(target))
		}
		label := "none"
		if len(clean) != 0 {
			label = strings.Join(clean, ", ")
		}
		if _, err := fmt.Fprintf(w, "Configured targets: %s\n", label); err != nil {
			return err
		}
	}
	if p.StartupUpdatesReason != "" {
		_, err := fmt.Fprintf(w, "Startup updates inactive: %s\n", termsanitize.SingleLine(p.StartupUpdatesReason))
		return err
	}
	return nil
}

type skillListResult struct {
	skillWorkerPolicyStatus
	Scope            string     `json:"scope"`
	WorkerID         string     `json:"worker_id,omitempty"`
	AutoSync         *bool      `json:"auto_sync,omitempty"`
	Targets          []string   `json:"targets,omitempty"`
	PrimarySkillsDir string     `json:"primary_skills_dir,omitempty"`
	Skills           []skillRow `json:"skills"`
}

func (r skillListResult) DefaultHiddenColumns() []string {
	return skillRows(r.Skills).DefaultHiddenColumns()
}

func (r skillListResult) RenderTextWithOptions(w io.Writer, opts cli.TableOptions) error {
	return cli.WriteTableWithOptions(w, skillRows(r.Skills), opts)
}

func (r skillListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Skills))
	for _, s := range r.Skills {
		out = append(out, s.Name)
	}
	return out
}

type skillStatusResult struct {
	skillListResult
}

func (r skillStatusResult) RenderTextWithOptions(w io.Writer, opts cli.TableOptions) error {
	if err := writeSkillSummary(w, r.Scope, r.WorkerID, r.AutoSync, r.Targets, r.PrimarySkillsDir); err != nil {
		return err
	}
	if err := r.renderText(w, r.Targets); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	return cli.WriteTableWithOptions(w, skillRows(r.Skills), opts)
}

func writeSkillSummary(w io.Writer, scope, workerID string, autoSync *bool, targets []string, primaryDir string) error {
	if scope != "" {
		if _, err := fmt.Fprintf(w, "Scope: %s\n", termsanitize.SingleLine(scope)); err != nil {
			return err
		}
	}
	if workerID != "" {
		if _, err := fmt.Fprintf(w, "Worker: %s\n", termsanitize.SingleLine(workerID)); err != nil {
			return err
		}
	}
	if autoSync != nil {
		state := "disabled"
		if *autoSync {
			state = "enabled"
		}
		if _, err := fmt.Fprintf(w, "Auto-sync: %s\n", state); err != nil {
			return err
		}
	}
	if len(targets) > 0 {
		clean := make([]string, len(targets))
		for i, t := range targets {
			clean[i] = termsanitize.SingleLine(t)
		}
		if _, err := fmt.Fprintf(w, "Targets: %s\n", strings.Join(clean, ", ")); err != nil {
			return err
		}
	}
	if primaryDir != "" {
		if _, err := fmt.Fprintf(w, "Primary dir: %s\n", termsanitize.SingleLine(primaryDir)); err != nil {
			return err
		}
	}
	return nil
}

type skillShowResult struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Reference   string   `json:"reference,omitempty"`
	References  []string `json:"references,omitempty"`
	Content     string   `json:"content"`
}

func (r skillShowResult) RenderText(w io.Writer) error {
	_, err := io.WriteString(w, r.Content)
	return err
}

func (r skillShowResult) QuietLines() []string {
	if r.Reference != "" {
		return []string{r.Reference}
	}
	return []string{r.Name}
}

type skillReferencesResult struct {
	Name       string   `json:"name"`
	References []string `json:"references"`
}

func (r skillReferencesResult) RenderText(w io.Writer) error {
	for _, ref := range r.References {
		if _, err := io.WriteString(w, ref+"\n"); err != nil {
			return err
		}
	}
	return nil
}

func (r skillReferencesResult) QuietLines() []string { return r.References }

type skillMutationStep struct {
	Paths      []string `json:"paths"`
	Outcome    string   `json:"outcome"`
	Detail     string   `json:"detail,omitempty"`
	BackupPath string   `json:"backup_path,omitempty"`
}

func skillMutationSteps(items []*leapmuxv1.SetupResultItem) []skillMutationStep {
	var steps []skillMutationStep
	for _, item := range items {
		steps = append(steps, skillMutationStep{
			Paths: item.GetPaths(), Outcome: strings.ToLower(strings.TrimPrefix(item.GetOutcome().String(), "SETUP_OUTCOME_")),
			Detail: item.GetDetail(), BackupPath: item.GetBackupPath(),
		})
	}
	return steps
}

type skillMutationRow struct {
	BackupPath string              `json:"backup_path,omitempty" table:"BACKUP"`
	Name       string              `json:"name" table:"SKILL"`
	Target     string              `json:"target,omitempty" table:"TARGET"`
	Action     string              `json:"action" table:"ACTION"`
	Path       string              `json:"path,omitempty" table:"PATH"`
	Steps      []skillMutationStep `json:"steps,omitempty"`
}

type skillMutationRows []skillMutationRow

func (rows skillMutationRows) DefaultHiddenColumns() []string {
	seenTarget := ""
	multiTarget := false
	for _, row := range rows {
		if row.Target == "" {
			continue
		}
		if seenTarget == "" {
			seenTarget = row.Target
		} else if row.Target != seenTarget {
			multiTarget = true
			break
		}
	}
	if !multiTarget {
		return []string{"target"}
	}
	return nil
}

type skillMutationResult struct {
	skillWorkerPolicyStatus
	Scope    string                  `json:"scope"`
	WorkerID string                  `json:"worker_id,omitempty"`
	AutoSync *bool                   `json:"auto_sync,omitempty"`
	Targets  []string                `json:"targets,omitempty"`
	Results  []skillMutationRow      `json:"results"`
	Failure  string                  `json:"failure,omitempty"`
	Receipt  *leapmuxv1.SetupReceipt `json:"-"`
}

func (r skillMutationResult) MarshalJSON() ([]byte, error) {
	type fields skillMutationResult
	out := struct {
		fields
		Receipt json.RawMessage `json:"receipt,omitempty"`
	}{fields: fields(r)}
	if r.Receipt != nil {
		raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(r.Receipt)
		if err != nil {
			return nil, err
		}
		out.Receipt = raw
	}
	return json.Marshal(out)
}

func (r skillMutationResult) DefaultHiddenColumns() []string {
	return skillMutationRows(r.Results).DefaultHiddenColumns()
}

func (r skillMutationResult) RenderTextWithOptions(w io.Writer, opts cli.TableOptions) error {
	if len(r.Results) == 0 {
		if err := writeSkillSummary(w, r.Scope, r.WorkerID, r.AutoSync, r.Targets, ""); err != nil {
			return err
		}
	} else if err := cli.WriteTableWithOptions(w, skillMutationRows(r.Results), opts); err != nil {
		return err
	}
	if err := r.renderText(w, r.Targets); err != nil {
		return err
	}
	receipt := r.Receipt
	if receipt != nil && (r.Failure != "" || slices.ContainsFunc(receipt.Items, func(item *leapmuxv1.SetupResultItem) bool {
		return item.GetNextAction() != leapmuxv1.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED
	})) {
		if _, err := fmt.Fprintf(w, "Setup operation %s on %s.\n", termsanitize.SingleLine(receipt.OperationId), termsanitize.SingleLine(receipt.DestinationId)); err != nil {
			return err
		}
		shown := make(map[string]bool)
		for _, item := range receipt.Items {
			if item.NextAction == leapmuxv1.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED || item.UnitId == "" {
				continue
			}
			action := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(item.NextAction.String(), "SETUP_RECOVERY_"), "_", " "))
			unit := termsanitize.SingleLine(item.UnitId)
			line := "  " + unit + " · " + action
			if !shown[line] {
				if _, err := fmt.Fprintln(w, line); err != nil {
					return err
				}
				shown[line] = true
			}
		}
	}
	if r.Failure == "" {
		return nil
	}
	if _, err := fmt.Fprintln(w, termsanitize.SingleLine(r.Failure)); err != nil {
		return err
	}
	for _, row := range r.Results {
		for _, step := range row.Steps {
			if step.BackupPath != "" {
				paths := make([]string, len(step.Paths))
				for i, path := range step.Paths {
					paths[i] = termsanitize.SingleLine(path)
				}
				if _, err := fmt.Fprintf(w, "%s was backed up to %s\n", strings.Join(paths, ", "), termsanitize.SingleLine(step.BackupPath)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r skillMutationResult) QuietLines() []string {
	out := make([]string, 0, len(r.Results))
	for _, row := range r.Results {
		if !slices.Contains(out, row.Name) {
			out = append(out, row.Name)
		}
	}
	return out
}

type skillDiffResult struct {
	Scope        string             `json:"scope"`
	Targets      []string           `json:"targets"`
	Diffs        []skills.SkillDiff `json:"diffs"`
	hasInstalled bool
	explicit     bool
}

func (r skillDiffResult) RenderText(w io.Writer) error {
	printed := 0
	for _, d := range r.Diffs {
		if d.State == skills.StateUpToDate && len(d.Files) == 0 {
			continue
		}
		if printed > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		printed++
		target := d.Target
		if target == "" && len(r.Targets) > 0 {
			target = r.Targets[0]
		}
		if _, err := fmt.Fprintf(w, "=== %s (%s, %s) ===\n",
			termsanitize.SingleLine(d.Name),
			termsanitize.SingleLine(target),
			termsanitize.SingleLine(string(d.State)),
		); err != nil {
			return err
		}
		if d.State == skills.StateNotInstalled {
			if _, err := fmt.Fprintf(w, "not installed (%s)\n", termsanitize.SingleLine(d.Path)); err != nil {
				return err
			}
			continue
		}
		if len(d.Files) == 0 {
			if _, err := fmt.Fprintf(w, "status: %s\n", termsanitize.SingleLine(string(d.State))); err != nil {
				return err
			}
			continue
		}
		for _, f := range d.Files {
			if f.Diff != "" {
				clean := termsanitize.Text(f.Diff)
				if _, err := io.WriteString(w, clean); err != nil {
					return err
				}
				if !strings.HasSuffix(clean, "\n") {
					if _, err := fmt.Fprintln(w); err != nil {
						return err
					}
				}
				continue
			}
			if _, err := fmt.Fprintf(w, "%s: %s\n", termsanitize.SingleLine(f.Status), termsanitize.SingleLine(f.RelPath)); err != nil {
				return err
			}
		}
	}
	if printed == 0 {
		if !r.explicit && !r.hasInstalled {
			_, err := fmt.Fprintln(w, `No LeapMux skills are installed in the selected targets (run "leapmux skill install --all" to install).`)
			return err
		}
		_, err := fmt.Fprintln(w, "All installed skills match the bundled catalog.")
		return err
	}
	return nil
}

func (r skillDiffResult) QuietLines() []string {
	out := make([]string, 0, len(r.Diffs))
	for _, d := range r.Diffs {
		if d.State == skills.StateUpToDate && len(d.Files) == 0 {
			continue
		}
		if !slices.Contains(out, d.Name) {
			out = append(out, d.Name)
		}
	}
	return out
}

func resolveLocalSkillBaseDir(scope string) (baseDir string, normScope string, err error) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "", "user":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", cli.Wrap(cli.CodeInternal, err, "resolve home directory")
		}
		return home, "user", nil
	case "project":
		cwd, err := os.Getwd()
		if err != nil {
			return "", "", cli.Wrap(cli.CodeInternal, err, "resolve working directory")
		}
		return cwd, "project", nil
	default:
		return "", "", cli.Usagef("unknown --scope %q (use user or project)", scope)
	}
}

func resolveLocalSkillTargets(inv *cli.Invocation, targets []string, forceVerb string) (scope string, dirs []string, labels []string, err error) {
	if len(targets) == 0 {
		targets = []string{string(skills.TargetAuto)}
	}
	hasCustom := false
	hasStandard := false
	for _, t := range targets {
		if skills.IsCustomTarget(t) {
			hasCustom = true
		} else {
			hasStandard = true
		}
	}
	if inv.Changed("scope") && hasCustom {
		return "", nil, nil, cli.Usagef("--scope cannot be combined with dir:<path> targets")
	}

	var baseDir string
	if hasStandard {
		baseDir, scope, err = resolveLocalSkillBaseDir(stringFlag(inv, "scope"))
		if err != nil {
			return "", nil, nil, err
		}
	} else {
		scope = "custom"
	}

	if scope == "project" {
		dirs, labels, err = skills.ResolveProjectTargetDirs(baseDir, targets)
	} else {
		dirs, labels, err = skills.ResolveLocalTargetDirs(baseDir, targets)
	}
	if err != nil {
		return "", nil, nil, mapSkillDiskError(err, forceVerb)
	}
	return scope, dirs, labels, nil
}

func mapSkillDiskError(err error, forceVerb string) error {
	switch {
	case errors.Is(err, skills.ErrSkillModified), errors.Is(err, skills.ErrSkillUnmanaged):
		cErr := cli.Newf(cli.CodeConflict, "%v", err)
		if forceVerb != "" {
			cErr = cErr.WithHint("pass --force to %s", forceVerb)
		}
		return cErr
	case errors.Is(err, skills.ErrUnsafeSymlink):
		return cli.Newf(cli.CodeConflict, "%v", err)
	case errors.Is(err, skills.ErrInvalidTarget):
		return cli.Usagef("%v", err)
	case errors.Is(err, skills.ErrUnknownSkill):
		return cli.Newf(cli.CodeNotFound, "%v", err)
	default:
		return cli.Wrap(cli.CodeInternal, err, "manage local skills")
	}
}

func mapWorkerSkillRPCError(err error, forceVerb string) error {
	var cErr *connect.Error
	if errors.As(err, &cErr) && cErr.Code() == connect.CodeAborted {
		msg := cErr.Message()
		if msg == "" {
			msg = err.Error()
		}
		cliErr := cli.Newf(cli.CodeConflict, "%s", msg).WithCause(err)
		if forceVerb != "" && !strings.Contains(strings.ToLower(msg), "symlink") {
			cliErr = cliErr.WithHint("pass --force to %s", forceVerb)
		}
		return cliErr
	}
	return err
}

func runSkillShow(inv *cli.Invocation) (any, error) {
	listRefs := boolFlag(inv, "references")
	refChanged := inv.Changed("reference")
	refName := strings.TrimSpace(stringFlag(inv, "reference"))
	if listRefs && refChanged {
		return nil, cli.Usagef("--references and --reference exclude each other")
	}
	if refChanged && refName == "" {
		return nil, cli.Usagef("--reference must not be empty")
	}
	name := strings.TrimSpace(inv.Arg("skill"))
	s, ok := skills.Lookup(name)
	if !ok {
		return nil, cli.Newf(cli.CodeNotFound, "unknown skill %q", name).
			WithHint("run `leapmux skill list` to see bundled skills")
	}
	if listRefs {
		return skillReferencesResult{Name: s.Name, References: ptrconv.NonNil(s.References)}, nil
	}
	if refChanged {
		ref, found := s.Reference(refName)
		if !found {
			hint := "this skill bundles no companion references"
			if len(s.References) > 0 {
				hint = "available references: " + strings.Join(s.References, ", ")
			}
			return nil, cli.Newf(cli.CodeNotFound, "unknown reference %q for skill %q", refName, s.Name).
				WithHint("%s", hint)
		}
		return skillShowResult{
			Name:        s.Name,
			Description: s.Description,
			Reference:   ref.RelPath,
			References:  s.References,
			Content:     ref.Content,
		}, nil
	}
	return skillShowResult{
		Name:        s.Name,
		Description: s.Description,
		References:  s.References,
		Content:     s.Content(),
	}, nil
}

func fetchSkillList(inv *cli.Invocation) (skillListResult, error) {
	workerMode, err := skillRemoteMode(inv)
	if err != nil {
		return skillListResult{}, err
	}
	if workerMode {
		if inv.Changed("scope") {
			return skillListResult{}, cli.Usagef("--scope applies only to local skill inspection (omit it with --worker or --ssh)")
		}
		targets, err := normalizeRemoteSkillTargets(inv)
		if err != nil {
			return skillListResult{}, err
		}
		s, err := openSession(inv)
		if err != nil {
			return skillListResult{}, err
		}
		defer s.Close()
		workerID, err := s.workerScope()
		if err != nil {
			return skillListResult{}, err
		}
		if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
			return skillListResult{}, err
		}
		var resp leapmuxv1.GetWorkerSkillsResponse
		if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerSystemServiceGetWorkerSkillsProcedure, &leapmuxv1.GetWorkerSkillsRequest{Targets: targets}, &resp); err != nil {
			return skillListResult{}, err
		}
		return skillListResultFromProto(workerID, &resp), nil
	}
	if inv.Changed("hub") {
		return skillListResult{}, cli.Usagef("--hub requires --worker or --ssh")
	}
	if inv.Changed(viaWorkerFlag) {
		return skillListResult{}, cli.Usagef("--via-worker requires --worker or --ssh")
	}
	targets := inv.StringArray("target")
	scope, dirs, normTargets, err := resolveLocalSkillTargets(inv, targets, "")
	if err != nil {
		return skillListResult{}, err
	}
	byTarget := make([][]skills.SkillStatus, len(dirs))
	for i, dir := range dirs {
		byTarget[i] = skills.InspectAll(dir)
	}
	primary := byTarget[0]
	rows := make([]skillRow, 0, len(primary))
	for i, st := range primary {
		states := make([]skills.State, len(dirs))
		targetRows := make(skillTargetStatusRows, len(dirs))
		for tIdx := range dirs {
			ts := byTarget[tIdx][i]
			states[tIdx] = ts.State
			targetRows[tIdx] = skillTargetStatusRow{
				Target:           normTargets[tIdx],
				State:            string(ts.State),
				InstalledVersion: ts.InstalledVersion,
				Path:             ts.Path,
			}
		}
		installedVer := st.InstalledVersion
		if installedVer == "" {
			for _, tr := range targetRows {
				if tr.InstalledVersion != "" {
					installedVer = tr.InstalledVersion
					break
				}
			}
		}
		rows = append(rows, skillRow{
			Name:             st.Name,
			State:            string(skills.AggregateState(states)),
			InstalledVersion: installedVer,
			BundledVersion:   st.BundledVersion,
			Description:      st.Description,
			Path:             st.Path,
			References:       st.References,
			Targets:          targetRows,
		})
	}
	return skillListResult{
		Scope:            scope,
		Targets:          normTargets,
		PrimarySkillsDir: dirs[0],
		Skills:           rows,
	}, nil
}

func runSkillList(inv *cli.Invocation) (any, error) {
	return fetchSkillList(inv)
}

func runSkillStatus(inv *cli.Invocation) (any, error) {
	res, err := fetchSkillList(inv)
	if err != nil {
		return nil, err
	}
	return skillStatusResult{skillListResult: res}, nil
}

func runSkillDiff(inv *cli.Invocation) (any, error) {
	remote, err := skillRemoteMode(inv)
	if err != nil {
		return nil, err
	}
	if remote {
		return remoteSkillDiff(inv)
	}
	if inv.Changed("hub") || inv.Changed(viaWorkerFlag) {
		return nil, cli.Usagef("--hub and --via-worker require --worker or --ssh")
	}
	all := boolFlag(inv, "all")
	args := inv.Variadic("skill")
	if all && len(args) > 0 {
		return nil, cli.Usagef("pass skill names or --all, not both")
	}
	explicit := all || len(args) > 0
	var names []string
	if len(args) > 0 {
		var err error
		names, err = resolveCanonicalSkillNames(args)
		if err != nil {
			return nil, err
		}
	}
	targets := inv.StringArray("target")
	scope, dirs, normTargets, err := resolveLocalSkillTargets(inv, targets, "")
	if err != nil {
		return nil, err
	}
	diffs := make([]skills.SkillDiff, 0)
	hasInstalled := false
	for i, dir := range dirs {
		dirDiffs, err := skills.DiffAll(dir, names, skills.DiffOptions{
			SkipNotInstalled: !explicit,
		})
		if err != nil {
			return nil, mapSkillDiskError(err, "")
		}
		for _, d := range dirDiffs {
			if d.State != skills.StateNotInstalled {
				hasInstalled = true
			}
			d.Target = normTargets[i]
			if !explicit && (d.State == skills.StateNotInstalled || (d.State == skills.StateUpToDate && len(d.Files) == 0)) {
				continue
			}
			diffs = append(diffs, d)
		}
	}
	return skillDiffResult{
		Scope:        scope,
		Targets:      normTargets,
		Diffs:        diffs,
		hasInstalled: hasInstalled,
		explicit:     explicit,
	}, nil
}

func skillListResultFromProto(workerID string, resp *leapmuxv1.GetWorkerSkillsResponse) skillListResult {
	rows := make([]skillRow, 0, len(resp.GetSkills()))
	for _, s := range resp.GetSkills() {
		var targetRows []skillTargetStatusRow
		if protoTargets := s.GetTargets(); len(protoTargets) > 0 {
			targetRows = make([]skillTargetStatusRow, 0, len(protoTargets))
			for _, t := range protoTargets {
				targetRows = append(targetRows, skillTargetStatusRow{
					Target:           t.GetTarget(),
					State:            t.GetState(),
					InstalledVersion: t.GetInstalledVersion(),
					Path:             t.GetPath(),
				})
			}
		}
		rows = append(rows, skillRow{
			Name:             s.GetName(),
			State:            s.GetState(),
			Enabled:          ptrconv.Ptr(s.GetEnabled()),
			InstalledVersion: s.GetInstalledVersion(),
			BundledVersion:   s.GetBundledVersion(),
			Description:      s.GetDescription(),
			Path:             s.GetPath(),
			References:       slices.Clone(s.GetReferences()),
			Targets:          targetRows,
		})
	}
	return skillListResult{
		skillWorkerPolicyStatus: workerPolicyStatus(resp),
		Scope:                   "worker",
		WorkerID:                workerID,
		AutoSync:                ptrconv.Ptr(resp.GetAutoSync()),
		Targets:                 resp.GetTargets(),
		PrimarySkillsDir:        resp.GetPrimarySkillsDir(),
		Skills:                  rows,
	}
}

func skillMutationResultFromProto(workerID string, resp *leapmuxv1.UpdateWorkerSkillsResponse) skillMutationResult {
	outcomes := resp.GetOutcomes()
	rows := make([]skillMutationRow, 0, len(outcomes))
	for _, o := range outcomes {
		rows = append(rows, skillMutationRow{
			Name:   o.GetName(),
			Target: o.GetTarget(),
			Action: o.GetAction(), BackupPath: o.GetBackupPath(),
			Path: o.GetPath(), Steps: skillMutationSteps(o.GetSteps()),
		})
	}
	var autoSync *bool
	var targets []string
	if st := resp.GetState(); st != nil {
		autoSync = ptrconv.Ptr(st.GetAutoSync())
		targets = st.GetTargets()
	}
	return skillMutationResult{
		skillWorkerPolicyStatus: workerPolicyStatus(resp.GetState()),
		Scope:                   "worker",
		WorkerID:                workerID,
		AutoSync:                autoSync,
		Targets:                 targets,
		Results:                 rows,
		Failure:                 resp.GetFailure(),
		Receipt:                 resp.GetReceipt(),
	}
}

func resolveCanonicalSkillNames(args []string) ([]string, error) {
	canonical := make([]string, 0, len(args))
	for _, name := range args {
		s, ok := skills.Lookup(name)
		if !ok {
			return nil, cli.Newf(cli.CodeNotFound, "unknown skill %q", name).
				WithHint("available skills: %s", strings.Join(skills.Names(), ", "))
		}
		if !slices.Contains(canonical, s.Name) {
			canonical = append(canonical, s.Name)
		}
	}
	return canonical, nil
}

func selectedSkillNames(inv *cli.Invocation) ([]string, error) {
	all := boolFlag(inv, "all")
	args := inv.Variadic("skill")
	if all && len(args) > 0 {
		return nil, cli.Usagef("pass skill names or --all, not both")
	}
	if all {
		return skills.Names(), nil
	}
	if len(args) == 0 {
		return nil, cli.Usagef("specify one or more skill names, or pass --all").
			WithHint("run `leapmux skill list` to see bundled skills")
	}
	return resolveCanonicalSkillNames(args)
}

func parseRemoteSkillNames(inv *cli.Invocation) (all bool, names []string, err error) {
	all = boolFlag(inv, "all")
	args := inv.Variadic("skill")
	if all && len(args) > 0 {
		return false, nil, cli.Usagef("pass skill names or --all, not both")
	}
	if all || len(args) == 0 {
		return all, nil, nil
	}
	names = make([]string, 0, len(args))
	for _, raw := range args {
		name := strings.TrimSpace(raw)
		if name == "" {
			return false, nil, cli.Usagef("skill name must not be empty")
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return false, names, nil
}

func runLocalSkillMutation(
	inv *cli.Invocation,
	names []string,
	targets []string,
	force bool,
	forceVerb string,
	remove bool,
) (skillMutationResult, error) {
	scope, dirs, labels, err := resolveLocalSkillTargets(inv, targets, forceVerb)
	if err != nil {
		return skillMutationResult{}, err
	}
	mutation, err := cli.LocalSetupHost(inv.Context).LocalSkillOutcomes(inv.Context, dirs, labels, names, remove, force, boolFlag(inv, "dry-run"))
	if err != nil && mutation.Outcomes == nil && mutation.Receipt == nil {
		return skillMutationResult{}, mapSkillDiskError(err, forceVerb)
	}
	rows := make([]skillMutationRow, 0, len(mutation.Outcomes))
	for _, o := range mutation.Outcomes {
		rows = append(rows, skillMutationRow{Name: o.Name, Target: string(o.Target), Action: string(o.Action), Path: o.Path, BackupPath: o.BackupPath, Steps: skillMutationSteps(o.Steps)})
	}
	result := skillMutationResult{Scope: scope, Targets: labels, Results: rows, Receipt: mutation.Receipt}
	if err != nil {
		result.Failure = err.Error()
	}
	return result, nil
}

func finishSkillMutation(inv *cli.Invocation, result skillMutationResult, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	if result.Failure == "" {
		return result, nil
	}
	if err := inv.Printer.Result(result); err != nil {
		return nil, err
	}
	if inv.Printer.Format == cli.FormatQuiet {
		if err := inv.Printer.Notice("%s", termsanitize.SingleLine(result.Failure)); err != nil {
			return nil, err
		}
	}
	return nil, &cli.ExitStatus{Code: cli.ExitFailure}
}

func mutateWorkerSkills(
	inv *cli.Invocation,
	req *leapmuxv1.UpdateWorkerSkillsRequest,
	forceVerb string,
) (skillMutationResult, error) {
	intent, err := extractWorkerTargetIntent(inv)
	if err != nil {
		return skillMutationResult{}, err
	}
	allowStandalone, _ := commandAllowsTemporarySsh(inv)
	s, err := openSessionForIntent(inv, intent, rpcDeadline, allowStandalone)
	if err != nil {
		return skillMutationResult{}, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return skillMutationResult{}, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return skillMutationResult{}, err
	}
	var resp leapmuxv1.UpdateWorkerSkillsResponse
	if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, req, &resp); err != nil {
		return skillMutationResult{}, mapWorkerSkillRPCError(err, forceVerb)
	}
	return skillMutationResultFromProto(workerID, &resp), nil
}

func normalizeRemoteSkillTargets(inv *cli.Invocation) ([]string, error) {
	if !inv.Changed("target") {
		return nil, nil
	}
	var out []string
	for _, raw := range inv.StringArray("target") {
		target := strings.ToLower(strings.TrimSpace(raw))
		if target != string(skills.TargetAuto) {
			t, err := skills.NormalizeTarget(target)
			if err != nil {
				return nil, cli.Usagef("%v", err)
			}
			target = string(t)
		}
		if !slices.Contains(out, target) {
			out = append(out, target)
		}
	}
	return out, nil
}

func runSkillInstall(inv *cli.Invocation) (any, error) {
	autoChanged := inv.Changed("auto-sync")
	noAutoChanged := inv.Changed("no-auto-sync")
	if autoChanged && noAutoChanged {
		return nil, cli.Usagef("--auto-sync and --no-auto-sync exclude each other")
	}
	workerMode, err := skillRemoteMode(inv)
	if err != nil {
		return nil, err
	}
	if (autoChanged || noAutoChanged) && !workerMode {
		return nil, cli.Usagef("--auto-sync and --no-auto-sync require --worker or --ssh")
	}
	if !workerMode && inv.Changed("hub") {
		return nil, cli.Usagef("--hub requires --worker or --ssh")
	}
	if !workerMode && inv.Changed(viaWorkerFlag) {
		return nil, cli.Usagef("--via-worker requires --worker or --ssh")
	}

	var autoSyncPtr *bool
	if autoChanged {
		autoSyncPtr = ptrconv.Ptr(boolFlag(inv, "auto-sync"))
	} else if noAutoChanged {
		autoSyncPtr = ptrconv.Ptr(!boolFlag(inv, "no-auto-sync"))
	}
	force := boolFlag(inv, "force")

	if workerMode {
		if inv.Changed("scope") {
			return nil, cli.Usagef("--scope applies only to local installation (omit it with --worker or --ssh)")
		}
		all, rawNames, err := parseRemoteSkillNames(inv)
		if err != nil {
			return nil, err
		}
		addTargets, err := normalizeRemoteSkillTargets(inv)
		if err != nil {
			return nil, err
		}
		if !all && len(rawNames) == 0 && autoSyncPtr == nil && len(addTargets) == 0 {
			return nil, cli.Usagef("specify one or more skill names, or pass --all").
				WithHint("run `leapmux skill list` to see bundled skills")
		}

		req := &leapmuxv1.UpdateWorkerSkillsRequest{
			AutoSync:        autoSyncPtr,
			AddAllSkills:    all,
			AddTargets:      addTargets,
			SyncNow:         all || len(rawNames) > 0 || len(addTargets) > 0,
			Force:           force,
			StrictConflicts: !force, DryRun: boolFlag(inv, "dry-run"),
		}
		if !all {
			req.AddSkills = rawNames
		}
		result, err := mutateWorkerSkills(inv, req, "overwrite")
		return finishSkillMutation(inv, result, err)
	}

	names, err := selectedSkillNames(inv)
	if err != nil {
		return nil, err
	}
	result, err := runLocalSkillMutation(inv, names, inv.StringArray("target"), force, "overwrite", false)
	return finishSkillMutation(inv, result, err)
}

func runSkillUninstall(inv *cli.Invocation) (any, error) {
	workerMode, err := skillRemoteMode(inv)
	if err != nil {
		return nil, err
	}
	noAutoChanged := inv.Changed("no-auto-sync")
	if noAutoChanged && !workerMode {
		return nil, cli.Usagef("--no-auto-sync requires --worker or --ssh")
	}
	if !workerMode && inv.Changed("hub") {
		return nil, cli.Usagef("--hub requires --worker or --ssh")
	}
	if !workerMode && inv.Changed(viaWorkerFlag) {
		return nil, cli.Usagef("--via-worker requires --worker or --ssh")
	}
	var autoSyncPtr *bool
	if noAutoChanged {
		autoSyncPtr = ptrconv.Ptr(!boolFlag(inv, "no-auto-sync"))
	}
	force := boolFlag(inv, "force")

	if workerMode {
		if inv.Changed("scope") {
			return nil, cli.Usagef("--scope applies only to local uninstallation (omit it with --worker or --ssh)")
		}
		all, rawNames, err := parseRemoteSkillNames(inv)
		if err != nil {
			return nil, err
		}
		removeTargets, err := normalizeRemoteSkillTargets(inv)
		if err != nil {
			return nil, err
		}
		if len(removeTargets) > 0 && (all || len(rawNames) > 0) {
			return nil, cli.Usagef("cannot combine skill names or --all with --target on a Worker").
				WithHint("omit --target to uninstall skills from all configured targets, or use --target alone to stop updates there and remove its enabled skill copies")
		}
		if !all && len(rawNames) == 0 && len(removeTargets) == 0 && autoSyncPtr == nil {
			return nil, cli.Usagef("specify one or more skill names, --all, --target, or --no-auto-sync").
				WithHint("run `leapmux skill list` to see bundled skills")
		}
		req := &leapmuxv1.UpdateWorkerSkillsRequest{
			RemoveAllSkills: all,
			RemoveTargets:   removeTargets,
			AutoSync:        autoSyncPtr,
			Force:           force,
			StrictConflicts: !force, DryRun: boolFlag(inv, "dry-run"),
		}
		if !all {
			req.RemoveSkills = rawNames
		}
		result, err := mutateWorkerSkills(inv, req, "remove")
		return finishSkillMutation(inv, result, err)
	}

	names, err := selectedSkillNames(inv)
	if err != nil {
		return nil, err
	}
	result, err := runLocalSkillMutation(inv, names, inv.StringArray("target"), force, "remove", true)
	return finishSkillMutation(inv, result, err)
}

type workerSkillDiff struct {
	WorkerID string                      `json:"worker_id"`
	Results  []*leapmuxv1.SetupSkillDiff `json:"results"`
}

func hasWorkerSkillDifference(row *leapmuxv1.SetupSkillDiff) bool {
	return row.GetState() != string(skills.StateUpToDate) || len(row.GetFiles()) != 0
}

func (r workerSkillDiff) RenderText(w io.Writer) error {
	if !slices.ContainsFunc(r.Results, hasWorkerSkillDifference) {
		_, err := fmt.Fprintln(w, "No differences on the selected Worker.")
		return err
	}
	for _, row := range r.Results {
		if !hasWorkerSkillDifference(row) {
			continue
		}
		if _, err := fmt.Fprintf(w, "%s · %s · %s (%s)\n", termsanitize.SingleLine(row.Target), termsanitize.SingleLine(row.Name), termsanitize.SingleLine(row.Path), termsanitize.SingleLine(row.State)); err != nil {
			return err
		}
		for _, file := range row.Files {
			if _, err := fmt.Fprintln(w, termsanitize.Text(file.UnifiedDiff)); err != nil {
				return err
			}
			if file.Truncated {
				if _, err := fmt.Fprintln(w, "The Worker truncated this diff."); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r workerSkillDiff) QuietLines() []string {
	var out []string
	for _, row := range r.Results {
		if hasWorkerSkillDifference(row) && !slices.Contains(out, row.Name) {
			out = append(out, row.Name)
		}
	}
	return out
}

func remoteSkillDiff(inv *cli.Invocation) (any, error) {
	if inv.Changed("scope") {
		return nil, cli.Usagef("--scope applies only to local skills")
	}
	all, names, err := parseRemoteSkillNames(inv)
	if err != nil {
		return nil, err
	}
	targets, err := normalizeRemoteSkillTargets(inv)
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	worker, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	var reply leapmuxv1.DiffWorkerSkillsResponse
	if err = callInnerRPC(s.ctx, s.c, worker, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, &leapmuxv1.DiffWorkerSkillsRequest{SkillNames: names, Targets: targets, IncludeMissing: all || len(names) > 0}, &reply); err != nil {
		return nil, err
	}
	return workerSkillDiff{worker, ptrconv.NonNil(reply.Results)}, nil
}
