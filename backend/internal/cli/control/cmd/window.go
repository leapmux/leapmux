package cmd

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
)

const (
	// Fractional defaults matching frontend/src/stores/floatingWindow.store.ts.
	defaultFloatingWindowX       = 0.2
	defaultFloatingWindowY       = 0.15
	defaultFloatingWindowWidth   = 0.4
	defaultFloatingWindowHeight  = 0.5
	defaultFloatingWindowOpacity = 1.0
	minFloatingWindowDimension   = 0.05
)

// validateWindowCoord checks a fractional floating-window position (x or y).
// Positions are fractions of the parent workspace width or height in [0.0, 1.0).
func validateWindowCoord(v float64, label string) error {
	if err := validateFiniteFloat(v, label); err != nil {
		return err
	}
	if v < 0 || v >= 1 {
		return cli.Usagef("%s must be a fraction of the parent size >= 0.0 and < 1.0 (got %g)", label, v)
	}
	return nil
}

// validateWindowDimension checks a fractional floating-window size (width or height).
// Dimensions match the browser minimum (0.05) and cap at the full parent workspace (1.0).
func validateWindowDimension(v float64, label string) error {
	if err := validateFiniteFloat(v, label); err != nil {
		return err
	}
	if v < minFloatingWindowDimension || v > 1 {
		return cli.Usagef("%s must be a fraction of the parent size from %.2f to 1.0 (got %g)", label, minFloatingWindowDimension, v)
	}
	return nil
}

// validateWindowOpacity checks a floating-window opacity in [0.0, 1.0].
func validateWindowOpacity(v float64, label string) error {
	if err := validateFiniteFloat(v, label); err != nil {
		return err
	}
	if v < 0 || v > 1 {
		return cli.Usagef("%s must be between 0.0 and 1.0 (got %g)", label, v)
	}
	return nil
}

func newWindowCommand() *cobra.Command {
	return cli.SetAliases(cli.Group("window", "List, create, position, resize, and close floating windows",
		cli.NewLeaf(cli.Leaf{
			Use:     "list [workspace]",
			Aliases: []string{"ls"},
			Short:   "List live floating windows (default: all workspaces)",
			Long:    "List live floating windows (default: all workspaces). Positions (x, y) and sizes (width, height) are fractions of the parent workspace area.",
			Examples: []cli.Example{
				{Command: "leapmux window list"},
				{Command: "leapmux window list self"},
			},
			Complete: completeTargets,
			Run:      runWindowList,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "create <workspace>",
			Aliases: []string{"new"},
			Short:   "Create a floating window in a workspace",
			Mutates: true,
			Next: []string{
				"leapmux agent open --tile <root_node_id>",
				"leapmux terminal open --tile <root_node_id>",
			},
			Examples: []cli.Example{
				{Command: "leapmux window create self"},
				{Command: "leapmux window create self --x 0.1 --y 0.1 --width 0.5 --height 0.6"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Float64("x", defaultFloatingWindowX, "horizontal position as a fraction of the parent width (0.0 <= x < 1.0)")
				fs.Float64("y", defaultFloatingWindowY, "vertical position as a fraction of the parent height (0.0 <= y < 1.0)")
				fs.Float64("width", defaultFloatingWindowWidth, "width as a fraction of the parent width (0.05 to 1.0)")
				fs.Float64("height", defaultFloatingWindowHeight, "height as a fraction of the parent height (0.05 to 1.0)")
				fs.Float64("opacity", defaultFloatingWindowOpacity, "window opacity from 0.0 to 1.0")
			},
			Complete: completeTargets,
			Run:      runWindowCreate,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "move <window>",
			Aliases: []string{"mv"},
			Short:   "Move a floating window to new coordinates or another workspace",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux window move 7aB1c2d3 --x 0.25 --y 0.2"},
				{Command: `leapmux window move 7aB1c2d3 --workspace "Release 1.4"`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Float64("x", 0, "new horizontal position as a fraction of the parent width (0.0 <= x < 1.0)")
				fs.Float64("y", 0, "new vertical position as a fraction of the parent height (0.0 <= y < 1.0)")
				fs.String("workspace", "", "move the window to this workspace")
			},
			Complete: completeWindows,
			Run:      runWindowMove,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "resize <window>",
			Short:   "Resize a floating window",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux window resize 7aB1c2d3 --width 0.6 --height 0.7"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Float64("width", 0, "new width as a fraction of the parent width (0.05 to 1.0)")
				fs.Float64("height", 0, "new height as a fraction of the parent height (0.05 to 1.0)")
			},
			Complete: completeWindows,
			Run:      runWindowResize,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:     "set-opacity <window> <opacity>",
			Short:   "Set the opacity of a floating window (0.0 to 1.0)",
			Mutates: true,
			Examples: []cli.Example{
				{Command: "leapmux window set-opacity 7aB1c2d3 0.85"},
			},
			Complete: completeWindows,
			Run:      runWindowSetOpacity,
		}),
		cli.NewLeaf(cli.Leaf{
			Use:         "close <window>",
			Aliases:     []string{"rm"},
			Short:       "Close a floating window and its inner tiles",
			Mutates:     true,
			Destructive: true,
			Examples: []cli.Example{
				{Command: "leapmux window close 7aB1c2d3"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("allow-busy", false, allowBusyFlagHelp)
				fs.Bool(allowSelfFlag, false, "close the window even when this tab lives in it")
			},
			Complete: completeWindows,
			Run:      runWindowClose,
		}),
	), "win")
}

type windowRow struct {
	ID          string  `json:"id" table:"ID,short"`
	WorkspaceID string  `json:"workspace_id" table:"WORKSPACE,short"`
	RootNodeID  string  `json:"root_node_id" table:"TILE,short"`
	X           float64 `json:"x" table:"X"`
	Y           float64 `json:"y" table:"Y"`
	Width       float64 `json:"width" table:"WIDTH"`
	Height      float64 `json:"height" table:"HEIGHT"`
	Opacity     float64 `json:"opacity" table:"OPACITY"`
	Tabs        int     `json:"tabs" table:"TABS"`
}

type windowListResult struct {
	Windows []windowRow `json:"windows"`
}

func (r windowListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Windows))
	for _, w := range r.Windows {
		out = append(out, w.ID)
	}
	return out
}

func windowRowOf(fw *leapmuxv1.LayoutFloatingWindowRecord, tabCount int) windowRow {
	return windowRow{
		ID:          fw.GetWindowId(),
		WorkspaceID: fw.GetWorkspaceId(),
		RootNodeID:  fw.GetRootNodeId(),
		X:           fw.GetX(),
		Y:           fw.GetY(),
		Width:       fw.GetWidth(),
		Height:      fw.GetHeight(),
		Opacity:     fw.GetOpacity(),
		Tabs:        tabCount,
	}
}

func resolveFloatingWindow(state *layoutSnapshot, raw string) (*leapmuxv1.LayoutFloatingWindowRecord, error) {
	handle, err := normalizeIDHandle(raw, "window id")
	if err != nil {
		return nil, err
	}
	live := make([]*leapmuxv1.LayoutFloatingWindowRecord, 0, len(state.FloatingWindows))
	for _, fw := range state.FloatingWindows {
		if fw != nil {
			live = append(live, fw)
		}
	}
	slices.SortFunc(live, func(a, b *leapmuxv1.LayoutFloatingWindowRecord) int {
		return strings.Compare(a.GetWindowId(), b.GetWindowId())
	})
	if matched, ambiguous, ok := lookupByIDPrefixMin(live, handle, resolve.MinPrefixLength, (*leapmuxv1.LayoutFloatingWindowRecord).GetWindowId); ok {
		return matched, nil
	} else if len(ambiguous) > 0 {
		cands := make([]cli.Candidate, 0, len(ambiguous))
		for _, m := range ambiguous {
			cands = append(cands, cli.Candidate{ID: m.GetWindowId(), Kind: "window"})
		}
		err := cli.Newf(cli.CodeAmbiguousTarget, "%d floating windows match %q", len(ambiguous), handle)
		err.Candidates = cands
		return nil, err
	}
	return nil, cli.Newf(cli.CodeNotFound, "no floating window matches %q", raw).
		WithHint(`list floating windows with "leapmux window list"`)
}

func openFloatingWindow(inv *cli.Invocation) (*session, *layoutCall, *leapmuxv1.LayoutFloatingWindowRecord, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, nil, nil, err
	}
	lc, err := s.openLayout()
	if err != nil {
		s.Close()
		return nil, nil, nil, err
	}
	fw, err := resolveFloatingWindow(lc.bs.State, inv.Arg("window"))
	if err != nil {
		s.Close()
		return nil, nil, nil, err
	}
	return s, lc, fw, nil
}

func runWindowList(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var wsIDs []string
	var filterWS string
	if inv.HasArg("workspace") {
		ws, err := s.resolveExistingWorkspace(inv.Arg("workspace"))
		if err != nil {
			return nil, err
		}
		wsIDs = []string{ws.ID}
		filterWS = ws.ID
	}
	lc, err := s.openLayout(wsIDs...)
	if err != nil {
		return nil, err
	}
	rows := make([]windowRow, 0, len(lc.bs.State.FloatingWindows))
	for _, fw := range lc.bs.State.FloatingWindows {
		if fw == nil {
			continue
		}
		if filterWS != "" && fw.GetWorkspaceId() != filterWS {
			continue
		}
		tabs := len(tabsInSubtree(lc.bs.State, fw.GetRootNodeId()))
		rows = append(rows, windowRowOf(fw, tabs))
	}
	slices.SortFunc(rows, func(a, b windowRow) int {
		if a.WorkspaceID != b.WorkspaceID {
			return strings.Compare(a.WorkspaceID, b.WorkspaceID)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return windowListResult{Windows: rows}, nil
}

func runWindowCreate(inv *cli.Invocation) (any, error) {
	x, err := floatFlag(inv, "x")
	if err != nil {
		return nil, err
	}
	if err := validateWindowCoord(x, "--x"); err != nil {
		return nil, err
	}
	y, err := floatFlag(inv, "y")
	if err != nil {
		return nil, err
	}
	if err := validateWindowCoord(y, "--y"); err != nil {
		return nil, err
	}
	width, err := floatFlag(inv, "width")
	if err != nil {
		return nil, err
	}
	if err := validateWindowDimension(width, "--width"); err != nil {
		return nil, err
	}
	height, err := floatFlag(inv, "height")
	if err != nil {
		return nil, err
	}
	if err := validateWindowDimension(height, "--height"); err != nil {
		return nil, err
	}
	opacity, err := floatFlag(inv, "opacity")
	if err != nil {
		return nil, err
	}
	if err := validateWindowOpacity(opacity, "--opacity"); err != nil {
		return nil, err
	}

	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	ws, err := s.resolveExistingWorkspace(inv.Arg("workspace"))
	if err != nil {
		return nil, err
	}
	wsID := ws.ID
	lc, err := s.openLayout(wsID)
	if err != nil {
		return nil, err
	}
	windowID := id.Generate()
	rootNodeID := id.Generate()
	if err := lc.submitCommands(&leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_AddFloatingWindow{
			AddFloatingWindow: &leapmuxv1.AddFloatingWindowCommand{
				WindowId:    windowID,
				WorkspaceId: wsID,
				RootNodeId:  rootNodeID,
				X:           x,
				Y:           y,
				Width:       width,
				Height:      height,
				Opacity:     opacity,
			},
		},
	}); err != nil {
		return nil, err
	}
	return windowRow{
		ID:          windowID,
		WorkspaceID: wsID,
		RootNodeID:  rootNodeID,
		X:           x,
		Y:           y,
		Width:       width,
		Height:      height,
		Opacity:     opacity,
	}, nil
}

func runWindowMove(inv *cli.Invocation) (any, error) {
	if !inv.Changed("x") && !inv.Changed("y") && !inv.Changed("workspace") {
		return nil, cli.Usagef("give at least one of --x, --y, or --workspace")
	}
	var x, y float64
	var err error
	if inv.Changed("x") {
		if x, err = floatFlag(inv, "x"); err != nil {
			return nil, err
		}
		if err := validateWindowCoord(x, "--x"); err != nil {
			return nil, err
		}
	}
	if inv.Changed("y") {
		if y, err = floatFlag(inv, "y"); err != nil {
			return nil, err
		}
		if err := validateWindowCoord(y, "--y"); err != nil {
			return nil, err
		}
	}
	s, lc, fw, err := openFloatingWindow(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var destWS string
	if inv.Changed("workspace") {
		ws, err := s.resolveExistingWorkspace(stringFlag(inv, "workspace"))
		if err != nil {
			return nil, err
		}
		destWS = ws.ID
	}
	tabCount := len(tabsInSubtree(lc.bs.State, fw.GetRootNodeId()))
	row := windowRowOf(fw, tabCount)
	upd := &leapmuxv1.UpdateFloatingWindowCommand{WindowId: fw.GetWindowId()}
	if inv.Changed("x") {
		upd.X = &x
		row.X = x
	}
	if inv.Changed("y") {
		upd.Y = &y
		row.Y = y
	}
	if destWS != "" {
		upd.WorkspaceId = &destWS
		row.WorkspaceID = destWS
	}
	if err := lc.submitCommands(cmdUpdateFloatingWindow(upd)); err != nil {
		return nil, err
	}
	return row, nil
}

func runWindowResize(inv *cli.Invocation) (any, error) {
	if !inv.Changed("width") && !inv.Changed("height") {
		return nil, cli.Usagef("give --width, --height, or both")
	}
	var width, height float64
	var err error
	if inv.Changed("width") {
		if width, err = floatFlag(inv, "width"); err != nil {
			return nil, err
		}
		if err := validateWindowDimension(width, "--width"); err != nil {
			return nil, err
		}
	}
	if inv.Changed("height") {
		if height, err = floatFlag(inv, "height"); err != nil {
			return nil, err
		}
		if err := validateWindowDimension(height, "--height"); err != nil {
			return nil, err
		}
	}
	s, lc, fw, err := openFloatingWindow(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tabCount := len(tabsInSubtree(lc.bs.State, fw.GetRootNodeId()))
	row := windowRowOf(fw, tabCount)
	upd := &leapmuxv1.UpdateFloatingWindowCommand{WindowId: fw.GetWindowId()}
	if inv.Changed("width") {
		upd.Width = &width
		row.Width = width
	}
	if inv.Changed("height") {
		upd.Height = &height
		row.Height = height
	}
	if err := lc.submitCommands(cmdUpdateFloatingWindow(upd)); err != nil {
		return nil, err
	}
	return row, nil
}

func runWindowSetOpacity(inv *cli.Invocation) (any, error) {
	opacity, err := strconv.ParseFloat(strings.TrimSpace(inv.Arg("opacity")), 64)
	if err != nil || math.IsNaN(opacity) || math.IsInf(opacity, 0) || opacity < 0 || opacity > 1 {
		return nil, cli.Usagef("<opacity> must be a number from 0.0 to 1.0; got %q", inv.Arg("opacity"))
	}
	s, lc, fw, err := openFloatingWindow(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if err := lc.submitCommands(cmdUpdateFloatingWindow(&leapmuxv1.UpdateFloatingWindowCommand{
		WindowId: fw.GetWindowId(),
		Opacity:  &opacity,
	})); err != nil {
		return nil, err
	}
	tabCount := len(tabsInSubtree(lc.bs.State, fw.GetRootNodeId()))
	row := windowRowOf(fw, tabCount)
	row.Opacity = opacity
	return row, nil
}

func runWindowClose(inv *cli.Invocation) (any, error) {
	s, lc, fw, err := openFloatingWindow(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	tabs := tabsInSubtree(lc.bs.State, fw.GetRootNodeId())
	slices.SortFunc(tabs, func(a, b layoutTabRef) int {
		return strings.Compare(a.TabID, b.TabID)
	})
	topology, review, err := reviewStructuralClose(inv, lc, "floating window "+fw.GetWindowId(), tabs, "")
	if err != nil {
		return nil, err
	}
	cmd := &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseFloatingWindow{
			CloseFloatingWindow: &leapmuxv1.CloseFloatingWindowCommand{
				WindowId: fw.GetWindowId(),
				Mode: &leapmuxv1.CloseFloatingWindowCommand_CloseTabs{
					CloseTabs: &leapmuxv1.CloseFloatingWindowTabs{
						TabGuards:                   topology.guards,
						ExpectedPhysicalTabs:        tabIdentities(tabs),
						EnforceExpectedPhysicalTabs: true,
						AdditionalCloseTabs:         topology.additionalCloseIdents(tabs),
					},
				},
			},
		},
	}
	cleanup, err := submitStructuralTabClose(lc, topology, cmd, review.BusyOverride)
	if err != nil {
		return nil, err
	}
	return struct {
		bulkTabCloseReview
		ID            string            `json:"id"`
		Closed        bool              `json:"closed"`
		TabsClosed    int               `json:"tabs_closed"`
		WorkerCleanup []*tabCloseResult `json:"worker_cleanup,omitempty"`
	}{bulkTabCloseReview: review, ID: fw.GetWindowId(), Closed: true, TabsClosed: len(topology.all()), WorkerCleanup: cleanup}, nil
}
