package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"go.yaml.in/yaml/v4"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/repopaths"
)

func newWorkspaceExportCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:              "export [workspace]",
		Short:            "Export a workspace's layout, floating windows, and tab definitions as a declarative YAML/JSON template",
		QuietUnsupported: true,
		Long: `Export a workspace's main tile tree, floating windows, and live tab definitions
(agents with role/provider/model/options/working_dir, terminals, and file viewers)
into a declarative YAML or JSON template that "workspace apply" can reproduce.

A Scratch tab exports the intent to create a fresh folder. The private
Scratch ID, path and files stay on the Worker. Templates omit pinned
checkouts, location order and local drafts. The tabs follow the manual order
across tiles, with pinned tabs first. Each device applies its own sort choices.`,
		Examples: []cli.Example{
			{Command: "leapmux workspace export self > workspace.yaml"},
			{Command: "leapmux workspace export 9f3kQ2aB --output team-dev.yaml"},
			{Command: "leapmux workspace export 9f3kQ2aB --style json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.StringP("output", "o", "", "write the exported template to this file instead of stdout")
			fs.String("style", "yaml", "text serialization format when --json is not set")
			cli.SetEnum(fs, "style", "yaml", "json")
		},
		Complete: completeTargets,
		Run:      runWorkspaceExport,
	})
}

func newWorkspaceApplyCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "apply <file>",
		Short:   "Create or update a workspace from a declarative YAML/JSON template",
		Mutates: true,
		Long: `Apply a declarative workspace template produced by "workspace export" (or
written by hand). Reads YAML or JSON from <file> ("-" reads stdin).

Creates a new workspace unless --workspace targets an existing one, applies the
main tile layout and any floating windows, and opens each declared agent,
terminal, and file tab in its mapped tile.

For an agent or a terminal tab, choose scratch or working_dir. Each
application of scratch creates a different retained folder. An agent tab
also accepts an ordered additional_dirs list, which requires working_dir.
Use distinct, nonblank paths on the selected Worker. A Worker override
changes where the paths must exist. A later launch failure can leave the
workspace and earlier tabs in place. Inspect the partial result before
applying the template again.

An agent tab takes the choices of "agent open":
  - role: the name of a role, its id, or a unique prefix of its id. "none"
    means no role. The role fills each choice that the tab leaves out.
  - provider, model, effort, permission_mode, and options. options holds every
    other option by its id.
  - permissions: smart or bypass
  - working_dir and additional_dirs, or scratch
  - One of worktree and new_branch with the name of a new branch, checkout with
    an existing branch, or use_worktree with a path, path:<path>, or
    branch:<branch>. base_branch is the start of the new branch.
  - workspace_memory: false starts the agent without the instructions and the
    entries of the workspace.
  - initial_message

A terminal tab takes working_dir or scratch, the same Git keys, shell, and
initial_command. A file tab takes path, working_dir, display_mode, view_mode,
and diff_base.

Every tab also takes tile_ref, title, worker_id, and pinned. A tab with
pinned: true gets its pin after all tabs are open.

The file holds one document. An unknown key, a key that a tab of this type
does not use, or a choice that contradicts another one stops the command
before it changes something, and the message gives the line.`,
		Examples: []cli.Example{
			{Command: "leapmux workspace apply workspace.yaml"},
			{Command: `leapmux workspace apply workspace.yaml --title "Feature Sprint" --worker name:build-box`},
			{Command: "leapmux workspace apply workspace.yaml --dry-run"},
			{Comment: "Apply a YAML template with a new Scratch folder.", Command: `printf '%s\n' 'tabs: [{type: agent, scratch: true}]' | leapmux workspace apply -`},
			{Comment: "Open a reviewer on a new worktree.", Command: `printf '%s\n' 'tabs: [{type: agent, role: reviewer, working_dir: /src/api, worktree: review/api, base_branch: main}]' | leapmux workspace apply -`},
			{Comment: "Apply a JSON template with two working folders.", Command: `printf '%s\n' '{"tabs":[{"type":"agent","provider":"claude","working_dir":"/src/api","additional_dirs":["/src/ui"]}]}' | leapmux workspace apply -`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("workspace", "", "apply the template onto this existing workspace instead of creating a new one")
			fs.String("title", "", "override the workspace title from the template")
			addWorkerFlag(fs)
			fs.Bool("dry-run", false, "validate the template and print the planned layout and tabs without mutating anything")
		},
		Run: runWorkspaceApply,
	}), commandSshPolicy{ambientWorker: true})
}

type workspaceTemplate struct {
	Version         int                      `json:"version" yaml:"version"`
	Title           string                   `json:"title" yaml:"title"`
	Tree            *templateLayoutNode      `json:"tree" yaml:"tree"`
	FloatingWindows []templateFloatingWindow `json:"floating_windows,omitempty" yaml:"floating_windows,omitempty"`
	Tabs            []templateTab            `json:"tabs,omitempty" yaml:"tabs,omitempty"`

	// style selects RenderText serialization ("yaml" or "json"); omitted from wire output.
	style      string
	parsedTree *layoutNode
}

type templateLayoutNode struct {
	TileRef   string                `json:"tile_ref,omitempty" yaml:"tile_ref,omitempty"`
	Kind      string                `json:"kind" yaml:"kind"`
	Direction string                `json:"direction,omitempty" yaml:"direction,omitempty"`
	Ratios    []float64             `json:"ratios,omitempty" yaml:"ratios,omitempty"`
	Rows      uint32                `json:"rows,omitempty" yaml:"rows,omitempty"`
	Cols      uint32                `json:"cols,omitempty" yaml:"cols,omitempty"`
	RowRatios []float64             `json:"row_ratios,omitempty" yaml:"row_ratios,omitempty"`
	ColRatios []float64             `json:"col_ratios,omitempty" yaml:"col_ratios,omitempty"`
	Children  []*templateLayoutNode `json:"children,omitempty" yaml:"children,omitempty"`
}

type templateFloatingWindow struct {
	X       float64             `json:"x" yaml:"x"`
	Y       float64             `json:"y" yaml:"y"`
	Width   float64             `json:"width" yaml:"width"`
	Height  float64             `json:"height" yaml:"height"`
	Opacity *float64            `json:"opacity,omitempty" yaml:"opacity,omitempty"`
	Tree    *templateLayoutNode `json:"tree" yaml:"tree"`

	parsedTree *layoutNode
}

func (fw templateFloatingWindow) effectiveOpacity() float64 {
	if fw.Opacity == nil {
		return 1.0
	}
	return *fw.Opacity
}

type templateTab struct {
	TileRef  string `json:"tile_ref,omitempty" yaml:"tile_ref,omitempty"`
	Type     string `json:"type" yaml:"type"`
	Title    string `json:"title,omitempty" yaml:"title,omitempty"`
	Pinned   bool   `json:"pinned,omitempty" yaml:"pinned,omitempty"`
	WorkerID string `json:"worker_id,omitempty" yaml:"worker_id,omitempty"`
	// A terminal tab has only the folder and Git of the Spec, and a file tab only the folder.
	launchspec.Spec `yaml:",inline"`
	InitialMessage  string `json:"initial_message,omitempty" yaml:"initial_message,omitempty"`
	Shell           string `json:"shell,omitempty" yaml:"shell,omitempty"`
	InitialCommand  string `json:"initial_command,omitempty" yaml:"initial_command,omitempty"`
	Path            string `json:"path,omitempty" yaml:"path,omitempty"`
	DisplayMode     string `json:"display_mode,omitempty" yaml:"display_mode,omitempty"`
	ViewMode        string `json:"view_mode,omitempty" yaml:"view_mode,omitempty"`
	DiffBase        string `json:"diff_base,omitempty" yaml:"diff_base,omitempty"`

	presentation *leapmuxv1.TabPresentation
	// launch is the Spec as a launch. preflightTemplateTabs adds the role to it, and the program that an
	// additional folder needs when the role does not supply one.
	launch            *leapmuxv1.AgentLaunch
	rolePicksProvider bool
}

func (t workspaceTemplate) marshalStyled() ([]byte, error) {
	if strings.EqualFold(t.style, "json") {
		raw, err := json.MarshalIndent(t, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(raw, '\n'), nil
	}
	return yaml.Marshal(t)
}

func (t workspaceTemplate) RenderText(w io.Writer) error {
	raw, err := t.marshalStyled()
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

type workspaceExportFileResult struct {
	WorkspaceID string `json:"workspace_id"`
	Title       string `json:"title"`
	Output      string `json:"output"`
	Style       string `json:"style"`
	Tabs        int    `json:"tabs"`
}

func runWorkspaceExport(inv *cli.Invocation) (any, error) {
	style := strings.ToLower(strings.TrimSpace(stringFlag(inv, "style")))
	if style != "yaml" && style != "json" {
		return nil, cli.Usagef("--style must be yaml or json; got %q", style)
	}
	outPath := strings.TrimSpace(stringFlag(inv, "output"))
	if inv.Changed("output") && outPath == "" {
		return nil, cli.Usagef("--output is empty")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	wsInput := inv.Arg("workspace")
	wsID := resolve.ExplicitID(resolve.KindWorkspace, wsInput)
	if wsID == "" {
		wsTarget, err := s.resolveWorkspaceOrDefault(wsInput)
		if err != nil {
			return nil, err
		}
		wsID = wsTarget.ID
	}
	var (
		wsResp leapmuxv1.GetWorkspaceResponse
		lc     *layoutCall
	)
	g, gctx := errgroup.WithContext(s.ctx)
	g.Go(func() error {
		return hubCallUnary(gctx, s.c, leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: wsID}, &wsResp)
	})
	g.Go(func() error {
		gs := *s
		gs.ctx = gctx
		var cerr error
		lc, cerr = gs.openLayout(wsID)
		return cerr
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	lt := buildLayoutTreeForWorkspace(lc.bs.State, wsID)

	// Assign stable human-readable tile_ref labels ("t1", "t2", ...) in traversal order.
	tileRefByID := map[string]string{}

	leafSeq := 0
	var convertNode func(n *layoutNode) *templateLayoutNode
	convertNode = func(n *layoutNode) *templateLayoutNode {
		if n == nil {
			return nil
		}
		out := &templateLayoutNode{
			Kind:      n.Kind,
			Direction: n.Direction,
			Ratios:    n.Ratios,
			Rows:      n.Rows,
			Cols:      n.Cols,
			RowRatios: n.RowRatios,
			ColRatios: n.ColRatios,
		}
		if n.Kind == "leaf" && n.NodeID != "" {
			leafSeq++
			ref := fmt.Sprintf("t%d", leafSeq)
			tileRefByID[n.NodeID] = ref
			out.TileRef = ref
		}
		for _, ch := range n.Children {
			out.Children = append(out.Children, convertNode(ch))
		}
		return out
	}

	tmpl := workspaceTemplate{
		Version: 1,
		// A template without a title is valid, so a title that no machine gives stays out.
		Title: s.workspaceTitles(s.ctx).ByID[wsID],
		Tree:  convertNode(lt.Tree),
		style: style,
	}

	for _, fw := range lt.FloatingWindows {
		rec := lc.bs.State.FloatingWindows[fw.ID]
		v := rec.GetOpacity()
		opacity := &v
		tmpl.FloatingWindows = append(tmpl.FloatingWindows, templateFloatingWindow{
			X:       rec.GetX(),
			Y:       rec.GetY(),
			Width:   rec.GetWidth(),
			Height:  rec.GetHeight(),
			Opacity: opacity,
			Tree:    convertNode(fw.Tree),
		})
	}

	// Hydrate each Worker once, then export in the manual order across tiles.
	var wsTabs []*leapmuxv1.WorkspaceTab
	for _, t := range lc.bs.State.Tabs {
		if t == nil {
			continue
		}
		tileID := t.GetTileId()
		if tileID == "" || tileRefByID[tileID] == "" {
			continue
		}
		wsTabs = append(wsTabs, &leapmuxv1.WorkspaceTab{
			Tab:         t.GetTab(),
			WorkspaceId: wsID,
			TileId:      tileID,
			WorkerId:    t.GetWorkerId(),
		})
	}
	slices.SortFunc(wsTabs, func(a, b *leapmuxv1.WorkspaceTab) int {
		return compareLayoutTabs(lc.bs.State.Tabs[a.Tab.TabId], lc.bs.State.Tabs[b.Tab.TabId])
	})
	details := fetchTabDetails(s.ctx, s.c, wsTabs)

	roleNames := map[string]map[string]string{} // By the Worker of the agent, because another machine can lack a new role.

	for _, row := range wsTabs {
		rec := lc.bs.State.Tabs[row.Tab.TabId]
		workerID := row.WorkerId
		det := details[row.Tab.TabId]
		tabDef := templateTab{
			TileRef:  tileRefByID[row.TileId],
			Type:     resolve.TabTypeWireName(row.Tab.TabType),
			Title:    det.Title,
			Pinned:   rec.Pinned,
			WorkerID: workerID,
		}
		switch tabDef.Type {
		case "agent":
			if det.Agent == nil {
				return nil, cli.Newf(cli.CodeUnavailable, "agent tab %s could not be read from its Worker; cannot export a valid template", cli.ShortID(row.Tab.TabId))
			}
			if _, read := roleNames[workerID]; !read && det.Agent.GetRoleId() != "" {
				roleNames[workerID] = s.roleNames(workerID)
			}
			tabDef.Spec = specOfAgent(det.Agent, roleNames[workerID])
		case "terminal":
			launch := &leapmuxv1.AgentLaunch{Scratch: det.Terminal.GetScratchId() != ""}
			if !launch.Scratch {
				launch.WorkingDir = det.Terminal.GetWorkingDir()
			}
			tabDef.Spec = launchspec.FromLaunch(launch, nil)
		case "file":
			if det.Payload != nil {
				tabDef.Spec = launchspec.FromLaunch(&leapmuxv1.AgentLaunch{WorkingDir: det.Payload.GetWorkingDir()}, nil)
				tabDef.Path = det.Payload.GetFile().GetFilePath()
			}
			if tabDef.Path == "" {
				return nil, cli.Newf(cli.CodeUnavailable, "file tab %s has no readable path on its Worker; cannot export a valid template", cli.ShortID(row.Tab.TabId))
			}
			if rec != nil {
				if dm := rec.GetDisplayMode(); dm != leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_UNSPECIFIED {
					tabDef.DisplayMode = enumToken(dm)
				}
				if vm := rec.GetFileViewMode(); vm != leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNSPECIFIED {
					tabDef.ViewMode = enumToken(vm)
				}
				if db := rec.GetFileDiffBase(); db != leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_UNSPECIFIED {
					tabDef.DiffBase = enumToken(db)
				}
			}
		default:
			// Skip image tabs that refer to transient message seqs.
			continue
		}
		tmpl.Tabs = append(tmpl.Tabs, tabDef)
	}

	if outPath != "" {
		raw, err := tmpl.marshalStyled()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return nil, cli.Wrap(cli.CodeInternal, err, "create directory for exported workspace template")
		}
		_ = repopaths.EnsureExcludedIfInside(outPath)
		if err := atomicfile.WriteFile(outPath, raw, 0o600); err != nil {
			return nil, cli.Wrap(cli.CodeInternal, err, "write exported workspace template")
		}
		return workspaceExportFileResult{
			WorkspaceID: wsID,
			Title:       tmpl.Title,
			Output:      outPath,
			Style:       style,
			Tabs:        len(tmpl.Tabs),
		}, nil
	}
	return tmpl, nil
}

// specOfAgent returns what a template states about an agent. roleNames has the name of each role, or it is nil when no
// Worker gave them.
func specOfAgent(agent *leapmuxv1.AgentInfo, roleNames map[string]string) launchspec.Spec {
	launch := &leapmuxv1.AgentLaunch{
		AgentProvider: agent.GetAgentProvider(),
		Options:       clonedAgentOptions(agent.GetOptionGroups()),
		Scratch:       agent.GetScratchId() != "",
	}
	if !launch.Scratch {
		launch.WorkingDir, launch.AdditionalDirs = agent.GetWorkingDir(), agent.GetAdditionalDirs()
	}
	// No agent can start with a role that somebody deleted, so the template leaves it out. A role from a
	// repository always stays, and launchspec writes it as "id:repository:<name>".
	if id := agent.GetRoleId(); id != "" && (memory.RepositoryRoleName(id) != "" || roleNames == nil || roleNames[id] != "") {
		launch.RoleId = &id
	}
	if agent.GetWithoutWorkspaceMemory() {
		launch.WithoutWorkspaceMemory = new(true)
	}
	return launchspec.FromLaunch(launch, func(id string) string { return roleNames[id] })
}

type workspaceApplyResult struct {
	WorkspaceID     string              `json:"workspace_id,omitempty"`
	Title           string              `json:"title"`
	Created         bool                `json:"created,omitempty"`
	DryRun          bool                `json:"dry_run,omitempty"`
	FloatingWindows int                 `json:"floating_windows,omitempty"`
	Tabs            []openedTab         `json:"tabs,omitempty"`
	PlannedTabs     int                 `json:"planned_tabs,omitempty"`
	PlannedTree     *templateLayoutNode `json:"planned_tree,omitempty"`
	PlannedTabDefs  []templateTab       `json:"planned_tab_defs,omitempty"`
}

func (r workspaceApplyResult) QuietLines() []string {
	if r.WorkspaceID == "" {
		return nil
	}
	return []string{r.WorkspaceID}
}

func collectTemplateTileRefs(n *templateLayoutNode, seen map[string]bool) error {
	if n == nil {
		return nil
	}
	if n.TileRef != "" {
		if !(&layoutNode{Kind: n.Kind}).isLeaf() {
			return fmt.Errorf("tile_ref %q is only allowed on leaf nodes, not %q", n.TileRef, n.Kind)
		}
		if seen[n.TileRef] {
			return fmt.Errorf("duplicate tile_ref %q", n.TileRef)
		}
		seen[n.TileRef] = true
	}
	for _, ch := range n.Children {
		if err := collectTemplateTileRefs(ch, seen); err != nil {
			return err
		}
	}
	return nil
}

func validateFiniteFloat(v float64, field string) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return cli.Usagef("%s must be a finite number", field)
	}
	return nil
}

func (n *templateLayoutNode) toLayoutNode() *layoutNode {
	if n == nil {
		return nil
	}
	out := &layoutNode{
		TileRef:   n.TileRef,
		Kind:      n.Kind,
		Direction: n.Direction,
		Ratios:    n.Ratios,
		Rows:      n.Rows,
		Cols:      n.Cols,
		RowRatios: n.RowRatios,
		ColRatios: n.ColRatios,
	}
	for _, ch := range n.Children {
		out.Children = append(out.Children, ch.toLayoutNode())
	}
	return out
}

// readWorkspaceTemplate takes the keys of a workspace file.
func readWorkspaceTemplate(file *yamlfile.Object) workspaceTemplate {
	file.Is("a workspace file")
	tmpl := workspaceTemplate{
		Version: yamlfile.Take[int](file, "version").V,
		Title:   yamlfile.Take[string](file, "title").V,
		Tree:    readTemplateNode(file.Object("tree")),
	}
	for _, window := range file.Objects("floating_windows") {
		fw := templateFloatingWindow{
			X:      yamlfile.Take[float64](window, "x").V,
			Y:      yamlfile.Take[float64](window, "y").V,
			Width:  yamlfile.Take[float64](window, "width").V,
			Height: yamlfile.Take[float64](window, "height").V,
			Tree:   readTemplateNode(window.Object("tree")),
		}
		if opacity := yamlfile.Take[float64](window, "opacity"); opacity.Set {
			fw.Opacity = &opacity.V
		}
		tmpl.FloatingWindows = append(tmpl.FloatingWindows, fw)
	}
	for _, tab := range file.Objects("tabs") {
		tmpl.Tabs = append(tmpl.Tabs, readTemplateTab(tab))
	}
	return tmpl
}

func readTemplateNode(node *yamlfile.Object) *templateLayoutNode {
	if node == nil {
		return nil
	}
	n := &templateLayoutNode{
		TileRef:   yamlfile.Take[string](node, "tile_ref").V,
		Kind:      yamlfile.Take[string](node, "kind").V,
		Direction: yamlfile.Take[string](node, "direction").V,
		Ratios:    yamlfile.Take[[]float64](node, "ratios").V,
		Rows:      yamlfile.Take[uint32](node, "rows").V,
		Cols:      yamlfile.Take[uint32](node, "cols").V,
		RowRatios: yamlfile.Take[[]float64](node, "row_ratios").V,
		ColRatios: yamlfile.Take[[]float64](node, "col_ratios").V,
	}
	for _, child := range node.Objects("children") {
		n.Children = append(n.Children, readTemplateNode(child))
	}
	return n
}

// readTemplateTab takes only the keys that a tab of its type uses. So the key of another type is an unknown one.
func readTemplateTab(o *yamlfile.Object) templateTab {
	text := func(key string) string { return yamlfile.Take[string](o, key).V }
	kind := yamlfile.Take[string](o, "type")
	tab := templateTab{
		TileRef:  text("tile_ref"),
		Type:     strings.ToLower(strings.TrimSpace(kind.V)),
		Title:    text("title"),
		Pinned:   yamlfile.Take[bool](o, "pinned").V,
		WorkerID: text("worker_id"),
	}
	switch tab.Type {
	case "agent":
		o.Is("an agent tab")
		tab.Spec = launchspec.Read(o)
		message := yamlfile.Take[string](o, "initial_message")
		tab.InitialMessage = message.V
		if message.Set && strings.TrimSpace(message.V) == "" {
			o.Fail(yamlfile.Errorf(message.Line, "initial_message is empty"))
		}
		if size := len(message.V); size > contracts.MaxAgentInputItemBytes {
			o.Fail(yamlfile.Errorf(message.Line, "initial_message holds %d bytes; one message holds at most %d bytes", size, contracts.MaxAgentInputItemBytes))
		}
	case "terminal":
		o.Is("a terminal tab")
		tab.WorkingDir = yamlfile.TakePath(o, "working_dir")
		tab.Scratch = yamlfile.Take[bool](o, "scratch")
		tab.Git = launchspec.ReadGit(o)
		tab.Shell, tab.InitialCommand = text("shell"), text("initial_command")
	case "file":
		o.Is("a file tab")
		tab.WorkingDir = yamlfile.TakePath(o, "working_dir")
		tab.Path = text("path")
		tab.DisplayMode, tab.ViewMode, tab.DiffBase = text("display_mode"), text("view_mode"), text("diff_base")
	default:
		o.Fail(yamlfile.Errorf(cmp.Or(kind.Line, o.Line), "unsupported tab type %q (want agent, terminal, or file)", kind.V))
	}
	return tab
}

func parseWorkspaceTemplate(data []byte) (*workspaceTemplate, error) {
	var tmpl workspaceTemplate
	err := yamlfile.Read(data, func(file *yamlfile.Object) { tmpl = readWorkspaceTemplate(file) })
	if errors.Is(err, yamlfile.ErrEmpty) {
		return nil, cli.Usagef("template input is empty")
	}
	if err != nil {
		return nil, specError(err)
	}
	if tmpl.Version != 0 && tmpl.Version != 1 {
		return nil, cli.Usagef("unsupported workspace template version %d (supported: 1)", tmpl.Version)
	}
	if tmpl.Tree == nil {
		tmpl.Tree = &templateLayoutNode{Kind: "leaf", TileRef: "t1"}
	}
	mainTree := tmpl.Tree.toLayoutNode()
	if err := validateAndNormalizeTree(mainTree, "tree"); err != nil {
		return nil, cli.Usagef("%v", err)
	}
	tmpl.parsedTree = mainTree
	tileRefs := map[string]bool{}
	if err := collectTemplateTileRefs(tmpl.Tree, tileRefs); err != nil {
		return nil, cli.Usagef("%v", err)
	}
	for i := range tmpl.FloatingWindows {
		fw := &tmpl.FloatingWindows[i]
		if err := validateFiniteFloat(fw.X, fmt.Sprintf("floating_windows[%d].x", i)); err != nil {
			return nil, err
		}
		if err := validateFiniteFloat(fw.Y, fmt.Sprintf("floating_windows[%d].y", i)); err != nil {
			return nil, err
		}
		if err := validateFiniteFloat(fw.Width, fmt.Sprintf("floating_windows[%d].width", i)); err != nil {
			return nil, err
		}
		if err := validateFiniteFloat(fw.Height, fmt.Sprintf("floating_windows[%d].height", i)); err != nil {
			return nil, err
		}
		if fw.Width <= 0 || fw.Height <= 0 {
			return nil, cli.Usagef("floating_windows[%d]: width and height must be > 0", i)
		}
		if fw.Opacity != nil {
			if err := validateFiniteFloat(*fw.Opacity, fmt.Sprintf("floating_windows[%d].opacity", i)); err != nil {
				return nil, err
			}
			if *fw.Opacity < 0 || *fw.Opacity > 1 {
				return nil, cli.Usagef("floating_windows[%d]: opacity must be between 0.0 and 1.0; got %v", i, *fw.Opacity)
			}
		}
		if fw.Tree == nil {
			fw.Tree = &templateLayoutNode{Kind: "leaf"}
		}
		fwTree := fw.Tree.toLayoutNode()
		if err := validateAndNormalizeTree(fwTree, fmt.Sprintf("floating_windows[%d].tree", i)); err != nil {
			return nil, cli.Usagef("%v", err)
		}
		fw.parsedTree = fwTree
		if err := collectTemplateTileRefs(fw.Tree, tileRefs); err != nil {
			return nil, cli.Usagef("floating_windows[%d]: %v", i, err)
		}
	}
	for i := range tmpl.Tabs {
		tab := &tmpl.Tabs[i]
		if tab.TileRef != "" && !tileRefs[tab.TileRef] {
			return nil, cli.Usagef("tabs[%d]: unknown tile_ref %q (not declared in tree or floating_windows)", i, tab.TileRef)
		}
		launch, err := tab.BuildWithoutRole(nil)
		if err != nil {
			return nil, specError(err)
		}
		tab.launch = launch
		if tab.Type == "file" {
			if strings.TrimSpace(tab.Path) == "" {
				return nil, cli.Usagef("tabs[%d]: file tab requires path", i)
			}
			pres, err := parseTabPresentation(tab.DisplayMode, tab.ViewMode, tab.DiffBase)
			if err != nil {
				return nil, cli.Usagef("tabs[%d]: %s", i, cli.FromError(err).Message)
			}
			tab.presentation = pres
		}
	}
	return &tmpl, nil
}

// workspaceApplyPartialError wraps a failure after the layout was committed.
// failure says which step failed. The error keeps the cause's CLI code, hints,
// candidates, retry receipt, and custom exit code.
func workspaceApplyPartialError(wsID string, openedCount, totalTabs int, failure string, cause error) error {
	base := cli.FromError(cause)
	prefix := fmt.Sprintf("workspace %s applied layout and opened %d/%d tab(s), but %s", wsID, openedCount, totalTabs, failure)
	out := cli.Wrap(base.Code, cause, prefix)
	if base.Message != "" {
		out.Message = prefix + ": " + base.Message
	}
	out.Hints = append([]string(nil), base.Hints...)
	out.Candidates = append([]cli.Candidate(nil), base.Candidates...)
	out.Receipt = base.Receipt
	if code := base.ExitCode(); code != cli.ExitCode(base.Code) {
		out = out.WithExitCode(code)
	}
	return out.WithHint(`inspect workspace with "leapmux tab list --workspace %s"`, wsID)
}

// canonicalPathDedupKey folds case for Windows paths (drive-letter or UNC)
// so case-only duplicates are caught without collapsing distinct POSIX paths.
func canonicalPathDedupKey(path string) string {
	isWinDrive := len(path) >= 3 &&
		((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) &&
		path[1] == ':' && (path[2] == '\\' || path[2] == '/')
	if isWinDrive || strings.HasPrefix(path, `\\`) {
		return strings.ToLower(path)
	}
	return path
}

type templateRolesResult struct {
	roles []*leapmuxv1.MemoryRoleView
	file  *leapmuxv1.RoleFile
	err   error
}

// templateWorker is a Worker that gets tabs of a template. It reads providers once, and reads roles
// once per working directory so tabs in different repositories see their own .leapmux/conf/roles.yaml.
type templateWorker struct {
	id                    string
	s                     *session
	channel               *persistentWorkerChannel
	providers             func() ([]*leapmuxv1.AvailableAgentProvider, error)
	cachedStore           *leapmuxv1.GetAccountStoreResponse
	defaultProviderLoaded bool
	defaultProvider       leapmuxv1.AgentProvider
	rolesByDir            map[string]templateRolesResult
	// canonical has the real path of each folder that the Worker checked.
	canonical map[string]string
}

func newTemplateWorker(s *session, id string) *templateWorker {
	channel := newPersistentWorkerChannel(s.c, id)
	return &templateWorker{
		id: id, s: s, channel: channel, canonical: map[string]string{}, rolesByDir: map[string]templateRolesResult{},
		providers: sync.OnceValues(func() ([]*leapmuxv1.AvailableAgentProvider, error) {
			return listAvailableProviders(s.ctx, channel.Call)
		}),
	}
}

func (w *templateWorker) rolesFor(dir string) ([]*leapmuxv1.MemoryRoleView, *leapmuxv1.RoleFile, error) {
	if cached, ok := w.rolesByDir[dir]; ok {
		return cached.roles, cached.file, cached.err
	}
	roles, file, store, err := w.s.rolesOnWorker(func(method string, in, out proto.Message) error {
		return w.channel.Call(w.s.ctx, method, in, out)
	}, dir)
	if store != nil {
		w.cachedStore = store
	}
	w.rolesByDir[dir] = templateRolesResult{roles: roles, file: file, err: err}
	return roles, file, err
}

// preflightTemplateTabs finds the role of each agent and checks each additional folder on the Worker that gets the tab,
// before workspace apply changes the layout. It returns the prepared workers (channels + cached providers/store) so
// runWorkspaceApply can reuse them without repeating RPCs.
func preflightTemplateTabs(s *session, tabs []templateTab, workerIDs []string) (map[string]*templateWorker, error) {
	workers := map[string]*templateWorker{}
	for i := range tabs {
		tab := &tabs[i]
		if len(tab.AdditionalDirs) == 0 && !tab.Role.Set {
			continue
		}
		worker, ok := workers[workerIDs[i]]
		if !ok {
			worker = newTemplateWorker(s, workerIDs[i])
			workers[worker.id] = worker
		}
		dir := roleDirForLaunch("", tab.launch)
		launch, roleView, err := launchWithRole(&tab.Spec, nil, func(handle string) (*leapmuxv1.MemoryRoleView, error) {
			roles, file, err := worker.rolesFor(dir)
			if err != nil {
				return nil, err
			}
			return findMemoryRole(roles, file, handle)
		})
		rolePicksProvider := roleHasProvider(roleView.GetRole())
		if err == nil && len(tab.AdditionalDirs) > 0 {
			err = worker.checkFolders(s.ctx, i, launch, rolePicksProvider)
		}
		if err != nil {
			for _, tw := range workers {
				tw.channel.Close()
			}
			return nil, err
		}
		tab.launch = launch
		tab.rolePicksProvider = rolePicksProvider
	}
	return workers, nil
}

// checkFolders chooses a program that takes additional folders (when the role leaves no program open),
// and checks each folder of the agent in tabs[index].
func (w *templateWorker) checkFolders(ctx context.Context, index int, launch *leapmuxv1.AgentLaunch, rolePicksProvider bool) error {
	if launch.GetAgentProvider() != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || !rolePicksProvider {
		providers, err := w.providers()
		if err != nil {
			return err
		}
		if launch.GetAgentProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			if !w.defaultProviderLoaded {
				w.defaultProvider = resolveLaunchDefaultProvider(ctx, w.channel.Call, isAgentTab(), providers, w.cachedStore)
				w.defaultProviderLoaded = true
			}
			launch.AgentProvider = w.defaultProvider
		}
		launch.AgentProvider, err = directoryProvider(providers, launch.GetAgentProvider(), false, false)
		if err != nil {
			return cli.Usagef("tabs[%d]: %s", index, cli.FromError(err).Message)
		}
	}
	seen := make(map[string]bool, 1+len(launch.GetAdditionalDirs()))
	for directoryIndex, path := range slices.Concat([]string{launch.GetWorkingDir()}, launch.GetAdditionalDirs()) {
		if path != strings.TrimLeftFunc(path, unicode.IsSpace) || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return cli.Usagef("tabs[%d]: directory %q contains an invalid character", index, path)
		}
		if directoryIndex != 0 && (path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`)) {
			return cli.Usagef("tabs[%d]: additional directory %q requires an absolute path", index, path)
		}
		canonical, cached := w.canonical[path]
		if !cached {
			var stat leapmuxv1.StatFileResponse
			if err := w.channel.Call(ctx, leapmuxv1connect.WorkerFileServiceStatFileProcedure,
				&leapmuxv1.StatFileRequest{Path: path}, &stat); err != nil {
				return cli.Wrap(cli.FromError(err).Code, err, fmt.Sprintf("tabs[%d]: verify directory %q on Worker %s", index, path, w.id))
			}
			if !stat.GetInfo().GetIsDir() {
				return cli.Usagef("tabs[%d]: %q is not a directory", index, path)
			}
			canonical = stat.GetCanonicalPath()
			if canonical == "" {
				return cli.Newf(cli.CodeInternal, "Worker %s did not return a canonical path for %q", w.id, path)
			}
			w.canonical[path] = canonical
		}
		dedupKey := canonicalPathDedupKey(canonical)
		if seen[dedupKey] {
			return cli.Usagef("tabs[%d]: choose each directory only once (%q)", index, path)
		}
		seen[dedupKey] = true
	}
	return nil
}

func runWorkspaceApply(inv *cli.Invocation) (any, error) {
	data, err := readFileOrStdin(inv.Stdin, inv.Arg("file"), "template file")
	if err != nil {
		return nil, err
	}
	tmpl, err := parseWorkspaceTemplate(data)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(tmpl.Title)
	if inv.Changed("title") {
		title = strings.TrimSpace(stringFlag(inv, "title"))
		if title == "" {
			return nil, cli.Usagef("--title must not be empty")
		}
	}
	if title == "" {
		title = "Workspace"
	}

	if boolFlag(inv, "dry-run") {
		return workspaceApplyResult{
			Title:           title,
			DryRun:          true,
			FloatingWindows: len(tmpl.FloatingWindows),
			PlannedTabs:     len(tmpl.Tabs),
			PlannedTree:     tmpl.Tree,
			PlannedTabDefs:  tmpl.Tabs,
		}, nil
	}

	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	// Resolve default worker override (or fallback when tabs omit worker_id).
	defaultWorkerID := ""
	explicitWorkerOverride := s.hasActiveWorkerFilter()
	if explicitWorkerOverride {
		defaultWorkerID, err = s.workerScope()
		if err != nil {
			return nil, err
		}
	} else if wid, werr := s.workerScope(); werr == nil {
		defaultWorkerID = wid
	}

	// Validate all tab worker assignments up front before mutating any workspace.
	resolvedTabWorkers := make([]string, len(tmpl.Tabs))
	for i, tab := range tmpl.Tabs {
		wid := tab.WorkerID
		if explicitWorkerOverride || wid == "" {
			wid = defaultWorkerID
		}
		if wid == "" {
			return nil, cli.Usagef("tabs[%d]: no worker_id specified in template and no default Worker selected", i).
				WithHint("pass --worker <worker>")
		}
		resolvedTabWorkers[i] = wid
	}

	// Verify that each target Worker exists on the Hub before creating or
	// mutating workspace state (online reachability is checked when channels open).
	preflighted := map[string]bool{}
	for _, wid := range resolvedTabWorkers {
		if preflighted[wid] {
			continue
		}
		preflighted[wid] = true
		if err := maybePreflightWorker(s.ctx, s.c, wid); err != nil {
			return nil, err
		}
	}

	preflightWorkers, err := preflightTemplateTabs(s, tmpl.Tabs, resolvedTabWorkers)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, tw := range preflightWorkers {
			tw.channel.Close()
		}
	}()
	titleWorkerID := defaultWorkerID
	if titleWorkerID == "" && len(resolvedTabWorkers) > 0 {
		titleWorkerID = resolvedTabWorkers[0]
	}
	var wsID string
	created := false
	if inv.Changed("workspace") {
		target, err := s.resolveOne(resolve.KindWorkspace, stringFlag(inv, "workspace"))
		if err != nil {
			return nil, err
		}
		wsID = target.ID
		if inv.Changed("title") && title != "" {
			if title, err = s.renameWorkspace(wsID, title, titleWorkerID); err != nil {
				return nil, err
			}
		}
	} else {
		workspace, err := s.createWorkspace(title, "", titleWorkerID)
		if err != nil {
			return nil, err
		}
		reportMissingTitle(inv.Printer, workspace)
		wsID, title = workspace.id, workspace.shownTitle()
		created = true
	}

	lc, err := s.openLayout(wsID)
	if err != nil {
		return nil, err
	}

	tileMap, firstLeaf, err := submitLayoutRewriteWithRetry(lc, wsID, tmpl.parsedTree, tmpl.FloatingWindows)
	if err != nil {
		return nil, err
	}

	// Group tab indices by Worker so each Worker opens ONE E2EE channel, run
	// distinct Workers concurrently, and preserve template tab ordering in the
	// result slice.
	opened := make([]openedTab, len(tmpl.Tabs))
	type indexedTab struct {
		index int
		tab   templateTab
	}
	var workerOrder []string
	tabsByWorker := map[string][]indexedTab{}
	for i, tab := range tmpl.Tabs {
		wid := resolvedTabWorkers[i]
		if _, seen := tabsByWorker[wid]; !seen {
			workerOrder = append(workerOrder, wid)
		}
		tabsByWorker[wid] = append(tabsByWorker[wid], indexedTab{index: i, tab: tab})
	}

	type workerFailure struct {
		tabIdx int
		err    error
	}
	failures := make([]workerFailure, len(workerOrder))
	var openedCount atomic.Int64
	g, gctx := errgroup.WithContext(s.ctx)
	g.SetLimit(detailFanoutLimit)
	for wi, workerID := range workerOrder {
		items := tabsByWorker[workerID]
		tw := preflightWorkers[workerID]
		g.Go(func() error {
			failedIdx := items[0].index
			var (
				defaultProviderLoaded bool
				defaultProvider       leapmuxv1.AgentProvider
			)
			runOnChannel := func(w workerCall) error {
				for _, item := range items {
					tab := item.tab
					tileID := firstLeaf
					if tab.TileRef != "" {
						tileID = tileMap[tab.TileRef]
					}
					launch := tab.launch
					switch tab.Type {
					case "agent":
						if launch.GetAgentProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED && !tab.rolePicksProvider {
							if !defaultProviderLoaded {
								var (
									providers   []*leapmuxv1.AvailableAgentProvider
									perr        error
									cachedStore *leapmuxv1.GetAccountStoreResponse
								)
								if tw != nil {
									providers, perr = tw.providers()
									cachedStore = tw.cachedStore
								} else {
									providers, perr = listAvailableProviders(gctx, w.Call)
								}
								if perr != nil {
									failedIdx = item.index
									return perr
								}
								if tw != nil && tw.defaultProviderLoaded {
									defaultProvider = tw.defaultProvider
								} else {
									defaultProvider = resolveLaunchDefaultProvider(gctx, w.Call, isAgentTab(), providers, cachedStore)
								}
								if defaultProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
									defaultProvider, perr = chooseDefaultProvider(providers)
									if perr != nil {
										failedIdx = item.index
										return perr
									}
								}
								defaultProviderLoaded = true
							}
							launch.AgentProvider = defaultProvider
						}
						var initMsg *string
						if tab.InitialMessage != "" {
							m := tab.InitialMessage
							initMsg = &m
						}
						res, perr := openAgentAndAddTab(gctx, s.c, w, openAgentArgs{
							WorkspaceID:    wsID,
							WorkerID:       workerID,
							TileID:         tileID,
							Title:          tab.Title,
							Launch:         launch,
							InitialMessage: initMsg,
							Position:       positionSpec{kind: positionLast},
						})
						if perr == nil && len(tab.AdditionalDirs) > 0 {
							perr = awaitAgentDirectoryStartup(gctx, w, res.Agent.GetId())
						}
						if perr != nil {
							failedIdx = item.index
							return perr
						}
						opened[item.index] = openedTab{
							ID:            res.Agent.GetId(),
							Type:          "agent",
							Title:         res.Agent.GetTitle(),
							WorkspaceID:   wsID,
							WorkerID:      workerID,
							TileID:        res.TileID,
							Position:      res.Position,
							AttentionMode: formatTabAttentionMode(res.AttentionMode),
						}
						openedCount.Add(1)
					case "terminal":
						res, terr := openTerminalAndAddTab(gctx, s.c, w, openTerminalArgs{
							WorkspaceID:    wsID,
							WorkerID:       workerID,
							TileID:         tileID,
							WorkingDir:     launch.GetWorkingDir(),
							Scratch:        launch.GetScratch(),
							Shell:          tab.Shell,
							Title:          tab.Title,
							GitSetup:       launch.GetGitSetup(),
							InitialCommand: tab.InitialCommand,
							Position:       positionSpec{kind: positionLast},
						})
						if terr != nil {
							failedIdx = item.index
							return terr
						}
						opened[item.index] = openedTab{
							ID:            res.TerminalID,
							Type:          "terminal",
							Title:         res.Title,
							WorkspaceID:   wsID,
							WorkerID:      workerID,
							TileID:        res.TileID,
							Position:      res.Position,
							AttentionMode: formatTabAttentionMode(res.AttentionMode),
						}
						openedCount.Add(1)
					case "file":
						creation, cerr := resolveTabCreation(gctx, s.c, id.Generate(), wsID, tileID, "", leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, positionSpec{kind: positionLast})
						if cerr != nil {
							failedIdx = item.index
							return cerr
						}
						creation.Presentation = tab.presentation
						regResp, ferr := registerTabPayload(gctx, w, leapmuxv1.TabType_TAB_TYPE_FILE, creation, &leapmuxv1.TabPayload{
							WorkingDir: launch.GetWorkingDir(),
							Kind: &leapmuxv1.TabPayload_File{
								File: &leapmuxv1.FileTabPayload{FilePath: tab.Path},
							},
						}, false)
						if ferr != nil {
							failedIdx = item.index
							return ferr
						}
						pub := regResp.GetPublication()
						opened[item.index] = openedTab{
							ID:            creation.GetTabId(),
							Type:          "file",
							WorkspaceID:   wsID,
							WorkerID:      workerID,
							TileID:        pub.GetTileId(),
							Position:      pub.GetPosition(),
							Path:          tab.Path,
							AttentionMode: formatTabAttentionMode(pub.GetAttentionMode()),
						}
						openedCount.Add(1)
					}
				}
				return nil
			}
			var err error
			if tw != nil {
				var w workerCall
				w, err = tw.channel.open(gctx)
				if err == nil {
					err = runOnChannel(w)
				}
			} else {
				err = withWorkerChannel(gctx, s.c, workerID, runOnChannel)
			}
			if err != nil {
				failures[wi] = workerFailure{tabIdx: failedIdx, err: err}
				return err
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		failedIdx := 0
		for _, f := range failures {
			if f.err == err { //nolint:errorlint // Finds the tab of this very error. Another tab can wrap the same cause.
				failedIdx = f.tabIdx
				break
			}
		}
		return nil, workspaceApplyPartialError(wsID, int(openedCount.Load()), len(tmpl.Tabs), fmt.Sprintf("tabs[%d] failed", failedIdx), err)
	}
	if step, err := finalizeTemplateTabs(lc, wsID, tmpl.Tabs, opened); err != nil {
		return nil, workspaceApplyPartialError(wsID, len(opened), len(tmpl.Tabs), step, err)
	}

	return workspaceApplyResult{
		WorkspaceID:     wsID,
		Title:           title,
		Created:         created,
		FloatingWindows: len(tmpl.FloatingWindows),
		Tabs:            opened,
	}, nil
}

// The Workers publish concurrently. Restore template order within each
// partition only after all Workers finish, then check every opened tab.
func finalizeTemplateTabs(lc *layoutCall, wsID string, tabs []templateTab, opened []openedTab) (string, error) {
	if len(opened) == 0 {
		return "", nil
	}
	multiple := slices.ContainsFunc(opened, func(row openedTab) bool { return row.WorkerID != opened[0].WorkerID })
	hasPins := false
	var commands []*leapmuxv1.LayoutCommand
	for i, row := range opened {
		kind, ok := resolve.ParseTabType(row.Type)
		if !ok {
			return "the placement step failed", fmt.Errorf("unknown tab type %q", row.Type)
		}
		if tabs[i].Pinned {
			hasPins = true
			pin := cmdSetTabPinned(kind, row.ID, true)
			pin.GetSetTabPinned().ExpectedWorkspaceId = &wsID
			commands = append(commands, pin)
		} else if multiple {
			commands = append(commands, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{
				Tab:               &leapmuxv1.TabIdent{TabId: row.ID, TabType: kind},
				SourceWorkspaceId: wsID, SourceTileId: row.TileID, TargetWorkspaceId: wsID, TargetTileId: row.TileID,
				Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			}}})
		}
	}
	if len(commands) > 0 {
		step := "the reorder step failed"
		if hasPins {
			step = "the pin step failed"
		}
		results, err := lc.placementReceipts(commands)
		if err != nil {
			return step, err
		}
		for _, result := range results {
			if err := layoutCommandError(result); err != nil {
				return step, cli.Wrap(cli.CodeConflict, err, "")
			}
		}
	}
	final, err := layoutBootstrap(lc.ctx, lc.c, []string{wsID})
	if err != nil {
		return "the final layout check failed", err
	}
	last := make(map[bool]*leapmuxv1.LayoutTabRecord)
	for i, row := range opened {
		rec := final.State.Tabs[row.ID]
		if rec == nil || rec.WorkspaceId != wsID || rec.TileId != row.TileID || rec.WorkerId != row.WorkerID ||
			resolve.TabTypeWireName(rec.GetTab().GetTabType()) != row.Type || rec.Pinned != tabs[i].Pinned || !lexorank.Valid(rec.Position) ||
			final.State.Nodes[rec.TileId].GetKind() != leapmuxv1.NodeKind_NODE_KIND_LEAF || nodeWorkspaceFromState(final.State, rec.TileId) != wsID {
			return "the final placement check failed", cli.Newf(cli.CodeConflict, "tab %s is missing or its placement changed", row.ID)
		}
		if prev := last[rec.Pinned]; prev != nil && compareLayoutTabs(prev, rec) >= 0 {
			return "the final order check failed", cli.Newf(cli.CodeConflict, "tab %s is out of template order", row.ID)
		}
		last[rec.Pinned] = rec
		opened[i].Position, opened[i].Pinned = rec.Position, rec.Pinned
	}
	return "", nil
}
