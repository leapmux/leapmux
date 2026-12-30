package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
)

// layoutTabRef identifies one tab by type and ID inside CLI layout operations.
type layoutTabRef struct {
	TabType leapmuxv1.TabType
	TabID   string
}

var (
	cliClientIDOnce sync.Once
	cliClientID     string
)

// layoutClientID returns the per-process CLI lane client ID ("<cliID>:layout").
func layoutClientID() string {
	cliClientIDOnce.Do(func() {
		cliClientID = id.Generate() + ":layout"
	})
	return cliClientID
}

// layoutSnapshot indexes a Hub LayoutStateSnapshot for O(1) lookup by ID and
// display-order child traversal. All rows in a LayoutStateSnapshot are live.
type layoutSnapshot struct {
	Raw             *leapmuxv1.LayoutStateSnapshot
	Workspaces      map[string]*leapmuxv1.WorkspaceLayoutSummary
	Nodes           map[string]*leapmuxv1.LayoutNodeRecord
	FloatingWindows map[string]*leapmuxv1.LayoutFloatingWindowRecord
	Tabs            map[string]*leapmuxv1.LayoutTabRecord
	// TabsByTile holds the tabs of each tile in manual order.
	TabsByTile map[string][]*leapmuxv1.LayoutTabRecord
	Children   map[string][]string
}

// compareTrueFirst orders true before false.
func compareTrueFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	default:
		return 1
	}
}

// compareLayoutTabs orders tabs by manual workspace rank, with pinned tabs
// first, then by position. The tab ID breaks a tie.
func compareLayoutTabs(a, b *leapmuxv1.LayoutTabRecord) int {
	return cmp.Or(
		compareTrueFirst(a.GetPinned(), b.GetPinned()),
		cmp.Compare(a.GetPosition(), b.GetPosition()),
		cmp.Compare(a.GetTab().GetTabId(), b.GetTab().GetTabId()),
	)
}

// indexLayoutSnapshot builds an indexed layoutSnapshot from a proto snapshot.
func indexLayoutSnapshot(raw *leapmuxv1.LayoutStateSnapshot) *layoutSnapshot {
	snap := &layoutSnapshot{
		Raw:             raw,
		Workspaces:      make(map[string]*leapmuxv1.WorkspaceLayoutSummary, len(raw.GetWorkspaces())),
		Nodes:           make(map[string]*leapmuxv1.LayoutNodeRecord, len(raw.GetNodes())),
		FloatingWindows: make(map[string]*leapmuxv1.LayoutFloatingWindowRecord, len(raw.GetFloatingWindows())),
		Tabs:            make(map[string]*leapmuxv1.LayoutTabRecord, len(raw.GetTabs())),
		TabsByTile:      make(map[string][]*leapmuxv1.LayoutTabRecord),
		Children:        make(map[string][]string),
	}
	if raw == nil {
		return snap
	}
	for _, ws := range raw.GetWorkspaces() {
		if ws != nil && ws.GetWorkspaceId() != "" {
			snap.Workspaces[ws.GetWorkspaceId()] = ws
		}
	}
	for _, node := range raw.GetNodes() {
		if node != nil && node.GetNodeId() != "" {
			snap.Nodes[node.GetNodeId()] = node
		}
	}
	for _, fw := range raw.GetFloatingWindows() {
		if fw != nil && fw.GetWindowId() != "" {
			snap.FloatingWindows[fw.GetWindowId()] = fw
		}
	}
	for _, tab := range raw.GetTabs() {
		if tab != nil && tab.GetTab().GetTabId() != "" {
			snap.Tabs[tab.GetTab().GetTabId()] = tab
		}
	}
	for _, tab := range snap.Tabs {
		if tileID := tab.GetTileId(); tileID != "" {
			snap.TabsByTile[tileID] = append(snap.TabsByTile[tileID], tab)
		}
	}
	for _, tabs := range snap.TabsByTile {
		slices.SortFunc(tabs, compareLayoutTabs)
	}
	for _, node := range raw.GetNodes() {
		if node == nil || node.GetParentId() == "" {
			continue
		}
		snap.Children[node.GetParentId()] = append(snap.Children[node.GetParentId()], node.GetNodeId())
	}
	for parentID, ids := range snap.Children {
		parent := snap.Nodes[parentID]
		isGrid := parent != nil && parent.GetKind() == leapmuxv1.NodeKind_NODE_KIND_GRID
		slices.SortFunc(ids, func(a, b string) int {
			na, nb := snap.Nodes[a], snap.Nodes[b]
			pa, pb := na.GetPosition(), nb.GetPosition()
			if isGrid {
				ra, ca, oka := parseGridPos(pa)
				rb, cb, okb := parseGridPos(pb)
				if order := cmp.Or(compareTrueFirst(oka, okb), cmp.Compare(ra, rb), cmp.Compare(ca, cb)); order != 0 {
					return order
				}
			}
			return cmp.Or(cmp.Compare(pa, pb), cmp.Compare(a, b))
		})
		snap.Children[parentID] = ids
	}
	return snap
}

func parseGridPos(pos string) (row, col int, ok bool) {
	rStr, cStr, found := strings.Cut(pos, ",")
	if !found {
		return 0, 0, false
	}
	r, errR := strconv.Atoi(rStr)
	c, errC := strconv.Atoi(cStr)
	if errR != nil || errC != nil || r < 0 || c < 0 {
		return 0, 0, false
	}
	return r, c, true
}

// LayoutBootstrap is the snapshot returned by one unary GetLayoutSnapshot call.
type LayoutBootstrap struct {
	State    *layoutSnapshot
	Rev      uint64
	ClientID string
}

// layoutBootstrap fetches LayoutStateSnapshot with a single unary
// LayoutService.GetLayoutSnapshot call.
func layoutBootstrap(ctx context.Context, c control.Peer, workspaceIDs []string) (*LayoutBootstrap, error) {
	raw, err := fetchLayoutSnapshot(ctx, c, workspaceIDs)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, errors.New("layout bootstrap: the Hub returned no snapshot")
	}
	return &LayoutBootstrap{
		State:    indexLayoutSnapshot(raw),
		Rev:      raw.GetRev(),
		ClientID: layoutClientID(),
	}, nil
}

// fetchLayoutSnapshot reads the snapshot through unary LayoutService.GetLayoutSnapshot.
func fetchLayoutSnapshot(ctx context.Context, c control.Peer, workspaceIDs []string) (*leapmuxv1.LayoutStateSnapshot, error) {
	req := &leapmuxv1.GetLayoutSnapshotRequest{WorkspaceIds: workspaceIDs}
	var resp leapmuxv1.GetLayoutSnapshotResponse
	if err := hubCallUnary(ctx, c, leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure, req, &resp); err != nil {
		return nil, err
	}
	return resp.GetSnapshot(), nil
}

// streamWatchUserLocal opens a StreamInner of the hub's user-event stream
// (hubrpc.WatchUserStream) against the agent's local-IPC peer and drives
// `onEvent` for every decoded `WatchUserEvent`.
func streamWatchUserLocal(
	ctx context.Context,
	c *control.WorkerIPCClient,
	opts channelwire.UserEventsOptions,
	onEvent func(*leapmuxv1.WatchUserEvent) (stop bool, err error),
) error {
	req := &leapmuxv1.WatchUserRequest{
		WorkspaceIds:      opts.WorkspaceIDs,
		Topics:            opts.Topics,
		LayoutWorkspaceId: opts.LayoutWorkspaceID,
		LayoutAfterCursor: opts.LayoutAfterCursor,
		ClientId:          opts.ClientID,
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal watchuser: %w", err)
	}
	streamReq := &leapmuxv1.StreamInnerRequest{
		Method:          "hub." + hubrpc.WatchUserStream,
		Payload:         payload,
		ClientRequestId: id.Generate(),
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ipcStream, err := c.ControlIPCStreamService()
	if err != nil {
		return err
	}
	stream, err := ipcStream.StreamInner(streamCtx, streamReq)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	var streamErr error
	for {
		msg, err2 := stream.Receive()
		if err2 != nil {
			streamErr = err2
			break
		}
		env := msg
		if err := channelwire.ErrorOf(env.GetError()); err != nil {
			return inBandError(err)
		}
		if len(env.GetPayload()) == 0 {
			continue
		}
		var evt leapmuxv1.WatchUserEvent
		if err := proto.Unmarshal(env.GetPayload(), &evt); err != nil {
			return fmt.Errorf("decode WatchUser event: %w", err)
		}
		stop, err := onEvent(&evt)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
	if errors.Is(streamErr, io.EOF) {
		streamErr = nil
	}
	return streamErr
}

// layoutCall bundles context, peer, bootstrap snapshot, and monotonic command
// sequencing for a layout-mutating subcommand.
type layoutCall struct {
	ctx context.Context
	c   control.Peer
	bs  *LayoutBootstrap
	seq atomic.Uint64
}

// openLayout bootstraps the layout snapshot for a mutation. Pass workspace IDs
// to scope the snapshot, or pass none to bootstrap every readable workspace.
//
// GetLayoutSnapshot resolves through auth.WorkspacesReadableByUser and silently
// omits unknown/unreadable IDs; callers that must reject an unknown workspace
// check existence via WorkspaceService.GetWorkspace (see resolve/resolver.go).
func (s *session) openLayout(workspaceIDs ...string) (*layoutCall, error) {
	var deduped []string
	for _, wsID := range workspaceIDs {
		if wsID != "" && !slices.Contains(deduped, wsID) {
			deduped = append(deduped, wsID)
		}
	}
	bs, err := layoutBootstrap(s.ctx, s.c, deduped)
	if err != nil {
		return nil, err
	}
	return &layoutCall{ctx: s.ctx, c: s.c, bs: bs}, nil
}

func (lc *layoutCall) wrapCommands(cmds []*leapmuxv1.LayoutCommand) []*leapmuxv1.LayoutCommandEnvelope {
	envelopes := make([]*leapmuxv1.LayoutCommandEnvelope, 0, len(cmds))
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		envelopes = append(envelopes, &leapmuxv1.LayoutCommandEnvelope{
			ClientSeq:      lc.seq.Add(1),
			IdempotencyKey: id.Generate(),
			Command:        cmd,
		})
	}
	return envelopes
}

func (lc *layoutCall) executeEnvelopes(envelopes []*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	if lc.bs == nil {
		return nil, errors.New("layout submit: bootstrap is nil")
	}
	req := &leapmuxv1.ExecuteLayoutCommandsRequest{
		ClientId: lc.bs.ClientID,
		Commands: envelopes,
	}
	var resp leapmuxv1.ExecuteLayoutCommandsResponse
	if err := hubCallUnary(lc.ctx, lc.c, leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure, req, &resp); err != nil {
		return nil, err
	}
	if len(resp.GetResults()) != len(envelopes) {
		return nil, fmt.Errorf("execute layout commands: expected %d results, got %d", len(envelopes), len(resp.GetResults()))
	}
	return &resp, nil
}

// A placement may have committed even if its reply is incomplete. Keep a
// missing confirmation separate from an explicit rejection.
func (lc *layoutCall) placementReceipts(commands []*leapmuxv1.LayoutCommand) ([]*leapmuxv1.LayoutCommandResult, error) {
	envelopes := lc.wrapCommands(commands)
	response, err := lc.executeEnvelopes(envelopes)
	if err != nil {
		return nil, err
	}
	for i, env := range envelopes {
		result := response.Results[i]
		if result.GetClientSeq() != env.ClientSeq || result.GetIdempotencyKey() != env.IdempotencyKey {
			return nil, errors.New("the Hub returned a result for another command")
		}
		if result.GetRejected() != nil {
			continue
		}
		committed := result.GetCommitted()
		if committed == nil || env.Command.GetMoveTab() != nil && !lexorank.Valid(committed.GetMovedTabPosition()) {
			return nil, errors.New("the Hub returned an incomplete placement")
		}
	}
	return response.Results, nil
}

// submitCommands executes cmds and returns nil when every command commits, or a
// cli.CodeConflict error on the first rejection.
func (lc *layoutCall) submitCommands(cmds ...*leapmuxv1.LayoutCommand) error {
	_, _, err := lc.trySubmitCommands(cmds...)
	return err
}

// trySubmitCommands executes cmds and reports (committed, rejectionReason, err).
func (lc *layoutCall) trySubmitCommands(cmds ...*leapmuxv1.LayoutCommand) (bool, leapmuxv1.LayoutCommandRejectionReason, error) {
	envelopes := lc.wrapCommands(cmds)
	if len(envelopes) == 0 {
		return true, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED, nil
	}
	resp, err := lc.executeEnvelopes(envelopes)
	if err != nil {
		return false, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED, err
	}
	for _, res := range resp.GetResults() {
		if cmdErr := layoutCommandError(res); cmdErr != nil {
			return false, res.GetRejected().GetReason(), cli.Wrap(cli.CodeConflict, cmdErr, "")
		}
		if res.GetCommitted() == nil {
			return false, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED,
				cli.Newf(cli.CodeConflict, "layout command returned neither committed nor rejected")
		}
	}
	return true, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNSPECIFIED, nil
}

// submitCloseCommand retries only the original idempotency key once on a
// transient failure and returns after the matching Hub result.
func (lc *layoutCall) submitCloseCommand(cmd *leapmuxv1.LayoutCommand, closedTabs []layoutTabRef) error {
	envelopes := lc.wrapCommands([]*leapmuxv1.LayoutCommand{cmd})
	if len(envelopes) != 1 {
		return errors.New("layout close: command is nil")
	}
	expectedKey := envelopes[0].GetIdempotencyKey()
	submit := func() (*leapmuxv1.LayoutCommandResult, error) {
		resp, err := lc.executeEnvelopes(envelopes)
		if err != nil {
			return nil, err
		}
		res := resp.GetResults()[0]
		if res.GetIdempotencyKey() != expectedKey {
			return nil, errors.New("the Hub did not acknowledge the submitted command key")
		}
		return res, nil
	}
	result, err := submit()
	if err != nil && lc.ctx.Err() == nil {
		result, err = submit()
	}
	if err != nil {
		return lc.unknownCloseOutcome(closedTabs, err)
	}
	if err := layoutCommandError(result); err != nil {
		msg := ""
		switch result.GetRejected().GetReason() {
		case leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED,
			leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_NOT_FOUND:
			msg = "the tabs changed before the close committed; review the tabs again"
		default:
			// Each other reason has its own cause, and err states it.
		}
		return cli.Wrap(cli.CodeConflict, err, msg)
	}
	if result.GetCommitted() == nil {
		return lc.unknownCloseOutcome(closedTabs, errors.New("the Hub did not confirm the layout close"))
	}
	return nil
}

func (lc *layoutCall) unknownCloseOutcome(closedTabs []layoutTabRef, cause error) *cli.Error {
	failure := cli.Wrap(cli.CodeConflict, cause, "the layout close outcome is unknown. Check current tab ownership before trying again")
	if lc.ctx.Err() != nil {
		return failure
	}
	raw, err := fetchLayoutSnapshot(lc.ctx, lc.c, nil)
	if err != nil || raw == nil {
		return failure
	}
	current := indexLayoutSnapshot(raw)
	for _, tab := range closedTabs {
		row := current.Tabs[tab.TabID]
		if row == nil || row.GetTab().GetTabType() != tab.TabType {
			failure = failure.WithHint("Tab %s is absent from the current layout.", tab.TabID)
			continue
		}
		workspace := row.GetWorkspaceId()
		if workspace == "" {
			workspace = nodeWorkspaceFromState(current, row.GetTileId())
		}
		if workspace == "" {
			failure = failure.WithHint("Tab %s is still open.", tab.TabID)
		} else {
			failure = failure.WithHint("Tab %s is still open in workspace %s.", tab.TabID, workspace)
		}
	}
	return failure
}

// layoutCommandError unwraps a LayoutCommandResult, returning nil when committed.
func layoutCommandError(res *leapmuxv1.LayoutCommandResult) error {
	if res == nil {
		return errors.New("nil command result")
	}
	rej := res.GetRejected()
	if rej == nil {
		return nil
	}
	switch msg := rej.GetMessage(); {
	case msg == "":
		return fmt.Errorf("layout command rejected: %s", rej.GetReason().String())
	case rej.GetReason() == leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PINNED:
		return errors.New(msg)
	default:
		return fmt.Errorf("layout command rejected: %s (%s)", rej.GetReason().String(), msg)
	}
}
