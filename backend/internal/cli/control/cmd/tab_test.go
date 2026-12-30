package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// TestFilterTabsByType_DropsNonMatchingRows pins the central guarantee
// of `tab list --tab-type X`: only rows whose tab_type matches the
// flag survive. Without this, the user runs `tab list --tab-type agent`
// inside a terminal spawn and sees every tab in the workspace -- the
// bug that motivated the filter in the first place.
func TestFilterTabsByType_DropsNonMatchingRows(t *testing.T) {
	in := []*leapmuxv1.WorkspaceTab{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a1"}},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "t1"}},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a2"}},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "f1"}},
	}
	got := filterTabsByType(in, leapmuxv1.TabType_TAB_TYPE_AGENT)
	ids := make([]string, 0, len(got))
	for _, t := range got {
		ids = append(ids, t.GetTab().GetTabId())
	}
	assert.Equal(t, []string{"a1", "a2"}, ids)
}

// TestFilterTabsByType_UnspecifiedReturnsAll documents the "no filter"
// behaviour. A bare `tab list` invocation parses --tab-type to
// TAB_TYPE_UNSPECIFIED, which means "no filter" -- the entire response
// passes through. This is the contract callers rely on to avoid a
// nil/empty special case at the call site.
func TestFilterTabsByType_UnspecifiedReturnsAll(t *testing.T) {
	in := []*leapmuxv1.WorkspaceTab{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a1"}},
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "t1"}},
	}
	got := filterTabsByType(in, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED)
	assert.Len(t, got, 2)
	assert.Equal(t, "a1", got[0].GetTab().GetTabId())
	assert.Equal(t, "t1", got[1].GetTab().GetTabId())
}

// TestFilterTabsByType_NoMatchesYieldsEmpty pins that a filter with no
// matching rows returns a length-zero slice, not a nil-shaped surprise.
func TestFilterTabsByType_NoMatchesYieldsEmpty(t *testing.T) {
	in := []*leapmuxv1.WorkspaceTab{
		{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "t1"}},
	}
	got := filterTabsByType(in, leapmuxv1.TabType_TAB_TYPE_AGENT)
	assert.Empty(t, got)
}

// `terminal read` prints the retained bytes as they are, escape sequences
// included, and --json carries them as a string, not as base64.
func TestRawScreen_KeepsTheBytes(t *testing.T) {
	screen := rawScreen{ID: "term-1", Cols: 80, Rows: 25, ScreenEndOffset: 17, Screen: "hello\x1b[31mworld\x1b[m\n"}
	var text strings.Builder
	require.NoError(t, screen.RenderText(&text))
	assert.Equal(t, "hello\x1b[31mworld\x1b[m\n", text.String())

	encoded, err := json.Marshal(screen)
	require.NoError(t, err)
	// encoding/json escapes the ESC byte (0x1b) as the six-character
	// sequence backslash-u-0-0-1-b; the "hello" / "world" tokens stay
	// ASCII. The base64 form (aGVsbG8b...) must not appear in the
	// payload -- that would mean a regression back to the default
	// []byte JSON encoding.
	assert.Contains(t, string(encoded), `"screen":"hello\u001b[31mworld\u001b[m\n"`)
	assert.NotContains(t, string(encoded), "aGVsbG8")
}

// `terminal send` refuses an empty input, so a script cannot ship a
// zero-byte write to the PTY by accident.
func TestTerminalSend_RequiresTheText(t *testing.T) {
	clearRemoteEnv(t)
	for name, args := range map[string][]string{
		"no text":    {"terminal", "send", fullTestID("term-1")},
		"empty file": {"terminal", "send", fullTestID("term-1"), "--file", "/dev/null"},
	} {
		t.Run(name, func(t *testing.T) {
			o := runControl(t, append(args, "--hub", "https://stub.invalid")...)
			o.requireFailure(t, "usage")
		})
	}
}

// `terminal send` keeps whitespace: a lone newline is the Enter key, not an
// empty message.
func TestTerminalSend_KeepsWhitespace(t *testing.T) {
	id := fullTestID("term-1")
	disp := &sendInputDispatcher{}
	startSpawnIPC(t, &recordingHub{locateTab: &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: id},
		TileId:      "root-1",
		WorkerId:    "worker-A",
		WorkspaceId: "ws-1",
	}}, disp)

	data := runControl(t, "terminal", "send", id, "\n").Data(t)

	assert.EqualValues(t, 1, data["text_bytes"])
	require.Len(t, disp.inputs, 1)
	assert.Equal(t, []byte("\n"), disp.inputs[0].GetData())
	assert.Equal(t, id, disp.inputs[0].GetTerminalId())
}

// sendInputDispatcher records the SendInput requests that reach the worker.
type sendInputDispatcher struct {
	inputs []*leapmuxv1.SendInputRequest
}

func (d *sendInputDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	var in leapmuxv1.SendInputRequest
	if req.GetMethod() != leapmuxv1connect.WorkerTerminalServiceSendInputProcedure || proto.Unmarshal(req.GetPayload(), &in) != nil {
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	d.inputs = append(d.inputs, &in)
	writeProtoResponse(w, &leapmuxv1.SendInputResponse{})
}

// TestFirstLiveLeaf_RootIsLeafReturnsRoot pins the simplest happy
// path: a workspace whose root_node_id is itself a leaf resolves to
// that node. `tab move --target-workspace-id` relies on this for the
// common case of freshly-seeded workspaces.
func TestFirstLiveLeaf_RootIsLeafReturnsRoot(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "").
		indexed()
	assert.Equal(t, "root-1", firstLiveLeaf(state, "root-1"))
}

// TestFirstLiveLeaf_PrefersLowerPosition pins the ordering contract:
// children are visited in (position, node_id) order, so the leaf with
// the smallest LexoRank wins even when its node_id sorts later.
func TestFirstLiveLeaf_PrefersLowerPosition(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		splitNode("root-1", "", "").
		leafNode("leaf-z", "root-1", "0|aaaaaa:"). // smaller position
		leafNode("leaf-a", "root-1", "0|bbbbbb:"). // node-id sorts earlier but position is later
		indexed()
	assert.Equal(t, "leaf-z", firstLiveLeaf(state, "root-1"))
}

// TestFirstLiveLeaf_DescendsIntoSplits pins that non-leaf nodes don't
// satisfy the leaf-only contract — the walk recurses into the first
// SPLIT child until it finds a real leaf.
func TestFirstLiveLeaf_DescendsIntoSplits(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		splitNode("root-1", "", "").
		splitNode("split-a", "root-1", "0|aaaaaa:").
		leafNode("leaf-a1", "split-a", "0|aaaaaa:").
		leafNode("leaf-a2", "split-a", "0|bbbbbb:").
		leafNode("leaf-b", "root-1", "0|bbbbbb:").
		indexed()
	assert.Equal(t, "leaf-a1", firstLiveLeaf(state, "root-1"))
}

// TestFirstLiveLeaf_SkipsEmptySplitSubtree pins that a split branch with no
// leaves is skipped in DFS order so the first reachable leaf wins.
func TestFirstLiveLeaf_SkipsEmptySplitSubtree(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		splitNode("root-1", "", "").
		splitNode("split-empty", "root-1", "0|aaaaaa:").
		leafNode("leaf-alive", "root-1", "0|bbbbbb:").
		indexed()
	assert.Equal(t, "leaf-alive", firstLiveLeaf(state, "root-1"))
}

// TestFirstLiveLeaf_NoLiveLeafReturnsEmpty covers the degenerate case
// where the root subtree holds no leaf nodes. `tab move` surfaces
// this as `not_found` so a typo on --target-workspace-id (resolving
// to an empty-tree workspace) doesn't silently misroute the tab.
func TestFirstLiveLeaf_NoLiveLeafReturnsEmpty(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		splitNode("root-1", "", "").
		indexed()
	assert.Empty(t, firstLiveLeaf(state, "root-1"))
}

// TestFirstLiveLeaf_EmptyRootReturnsEmpty covers the caller-side
// guard: an empty rootNodeID (workspace not yet seeded with a root)
// resolves to "" rather than panicking on the nil node lookup.
func TestFirstLiveLeaf_EmptyRootReturnsEmpty(t *testing.T) {
	state := newStateBuilder().indexed()
	assert.Empty(t, firstLiveLeaf(state, ""))
}

// A new tab defaults to the last position. A move handles omission separately.
func TestParsePositionSpec_DefaultIsLast(t *testing.T) {
	spec, err := parsePositionSpec(false, false, "", "")
	require.NoError(t, err)
	assert.Equal(t, positionLast, spec.kind)
	assert.Empty(t, spec.refID)
}

// TestParsePositionSpec_AcceptsEachKind pins that each flag selects
// the matching kind, and that --before / --after carry their refID
// through to the spec.
func TestParsePositionSpec_AcceptsEachKind(t *testing.T) {
	cases := []struct {
		name      string
		first     bool
		last      bool
		beforeRef string
		afterRef  string
		want      positionSpec
	}{
		{"first", true, false, "", "", positionSpec{kind: positionFirst}},
		{"last", false, true, "", "", positionSpec{kind: positionLast}},
		{"before", false, false, "ref-a", "", positionSpec{kind: positionBefore, refID: "ref-a"}},
		{"after", false, false, "", "ref-b", positionSpec{kind: positionAfter, refID: "ref-b"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec, err := parsePositionSpec(c.first, c.last, c.beforeRef, c.afterRef)
			require.NoError(t, err)
			assert.Equal(t, c.want, spec)
		})
	}
}

// TestParsePositionSpec_RejectsMutualExclusion covers every pairwise
// combination of placement flags. The user instruction was explicit:
// fail if more than one flag is set.
func TestParsePositionSpec_RejectsMutualExclusion(t *testing.T) {
	cases := []struct {
		name      string
		first     bool
		last      bool
		beforeRef string
		afterRef  string
	}{
		{"first+last", true, true, "", ""},
		{"first+before", true, false, "ref-a", ""},
		{"first+after", true, false, "", "ref-b"},
		{"last+before", false, true, "ref-a", ""},
		{"last+after", false, true, "", "ref-b"},
		{"before+after", false, false, "ref-a", "ref-b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parsePositionSpec(c.first, c.last, c.beforeRef, c.afterRef)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "mutually exclusive")
		})
	}
}

func movedResult(position string, links uint32) *leapmuxv1.LayoutCommandResult {
	return &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: 1, MovedTabPosition: position, DetachedLinkCount: links}}}
}

func TestResolvePositionSpec(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().workspace("ws", "root").splitNode("root", "", "").leafNode("left", "root", "a").leafNode("right", "root", "b").
		workspace("other", "foreign").leafNode("foreign", "", "").tabAt("ref", "right", "n", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabAt("moving", "left", "g", leapmuxv1.TabType_TAB_TYPE_FILE).tabAt("unplaced", "", "n", leapmuxv1.TabType_TAB_TYPE_AGENT).indexed()
	for _, kind := range []positionKind{positionFirst, positionLast} {
		tile, err := resolvePositionSpec(state, "foreign", "moving", positionSpec{kind: kind})
		require.NoError(t, err)
		assert.Equal(t, "foreign", tile)
		_, err = resolvePositionSpec(state, "", "", positionSpec{kind: kind})
		require.Error(t, err)
	}
	for _, kind := range []positionKind{positionBefore, positionAfter} {
		spec := positionSpec{kind: kind, refID: "ref"}
		tile, err := resolvePositionSpec(state, "", "", spec)
		require.NoError(t, err)
		assert.Equal(t, "right", tile)
		for _, dest := range []string{"", "left"} {
			tile, err = resolvePositionSpec(state, dest, "moving", spec)
			require.NoError(t, err)
			assert.Equal(t, "left", tile)
		}
		_, err = resolvePositionSpec(state, "foreign", "moving", spec)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		for _, ref := range []string{"missing", "unplaced", "moving", ""} {
			_, err = resolvePositionSpec(state, "left", "moving", positionSpec{kind: kind, refID: ref})
			require.Error(t, err)
			if ref == "missing" || ref == "unplaced" {
				assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)
			} else {
				assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
			}
		}
	}
}

// TestParseTabCloseWorktree_KnownValues pins keep / push / discard as the
// accepted --worktree values for `tab close`, and what the close tells the
// Worker for each one.
func TestParseTabCloseWorktree_KnownValues(t *testing.T) {
	for _, c := range []struct {
		in     string
		want   tabCloseWorktree
		answer leapmuxv1.WorktreeAction
	}{
		{"", closeWorktreeUnspecified, leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED},
		{"keep", closeWorktreeKeep, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP},
		{"push", closeWorktreePush, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP},
		{"discard", closeWorktreeDiscard, leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED},
	} {
		got, err := parseTabCloseWorktree(c.in)
		require.NoErrorf(t, err, "parseTabCloseWorktree(%q)", c.in)
		assert.Equalf(t, c.want, got, "parseTabCloseWorktree(%q)", c.in)
		assert.Equalf(t, c.answer, got.answer(), "what the Worker hears for %q", c.in)
	}
}

// TestParseTabCloseWorktree_RejectsUnknown ensures typos / unsupported
// values surface as invalid_request rather than silently falling to
// the unspecified default — silent defaulting would defeat the
// forced-choice gate at the last-tab decision point.
func TestParseTabCloseWorktree_RejectsUnknown(t *testing.T) {
	for _, in := range []string{"force", "delete", "remove", "yes", "KEEP"} {
		_, err := parseTabCloseWorktree(in)
		require.Errorf(t, err, "parseTabCloseWorktree(%q) should error", in)
	}
}

// TestLastTabPromptMessage_WorktreeWithDirty surfaces the worktree
// path and diff stats so the user can decide whether to push or
// discard without re-running inspect manually.
func TestLastTabPromptMessage_WorktreeWithDirty(t *testing.T) {
	env := failureOf(t, lastTabPromptError(&leapmuxv1.InspectLastTabCloseResponse{
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreePath: "/repo/wt-foo",
		GitState: &leapmuxv1.BranchGitState{
			HasUncommittedChanges: true,
			DiffAdded:             3,
			DiffDeleted:           1,
			DiffUntracked:         2,
			Comparison:            fixtureCommitComparison(upstreamComparison, proto.Int32(2)),
			UpstreamExists:        true,
		},
	}))
	msg := env.Error["message"]
	assert.Equal(t, "usage", env.Error["code"])
	assert.Contains(t, msg, "/repo/wt-foo")
	assert.Contains(t, msg, "3 added / 1 deleted / 2 untracked")
	assert.Contains(t, msg, "2 unpushed commits")
	assert.Contains(t, env.Error["hints"], "--worktree=keep|push|discard")
}

// TestLastTabPromptMessage_BranchUnpushedSingular pluralizes commit
// count correctly. Mirrors the frontend dialog's `pluralize` call.
func TestLastTabPromptMessage_BranchUnpushedSingular(t *testing.T) {
	env := failureOf(t, lastTabPromptError(&leapmuxv1.InspectLastTabCloseResponse{
		Target:     leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH,
		BranchName: "feat-x",
		GitState:   &leapmuxv1.BranchGitState{Comparison: fixtureCommitComparison(upstreamComparison, proto.Int32(1)), UpstreamExists: true},
	}))
	msg := env.Error["message"]
	assert.Contains(t, msg, "feat-x")
	assert.Contains(t, msg, "1 unpushed commit")
	assert.NotContains(t, msg, "1 unpushed commits")
	assert.Contains(t, env.Error["hints"], "--worktree=keep|push ")
	assert.NotContains(t, env.Error["hints"], "discard", "a branch has no worktree to discard")
}

// TestLastTabPromptMessage_CleanWorktree pins the clean-worktree
// message: no diff / unpushed details, but the user still has to
// pass --worktree because the dialog (and now the CLI) forces an
// explicit keep / discard choice when target=WORKTREE.
func TestLastTabPromptMessage_CleanWorktree(t *testing.T) {
	env := failureOf(t, lastTabPromptError(&leapmuxv1.InspectLastTabCloseResponse{
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreePath: "/repo/wt-clean",
	}))
	msg := env.Error["message"]
	assert.Contains(t, msg, "/repo/wt-clean")
	assert.Contains(t, env.Error["hints"], "--worktree=keep|push|discard")
	assert.NotContains(t, msg, "added")
	assert.NotContains(t, msg, "unpushed")
}

// TestDiscardRefusalMessage_BlocksOnlyDiscard pins the disposition gate: the
// worker's reason describes the REMOVAL, so it must refuse `discard` and leave
// `keep` / `push` alone -- both of those leave the worktree in place, and a
// locked worktree is no reason to stop them.
func TestDiscardRefusalMessage_BlocksOnlyDiscard(t *testing.T) {
	resp := &leapmuxv1.InspectLastTabCloseResponse{
		ShouldPrompt: true,
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
			State: &leapmuxv1.WorktreeRemovalVerdict_BlockedReason{
				BlockedReason: "This worktree is locked (held for review). Unlock it with `git worktree unlock` first.",
			},
		},
	}

	msg := discardRefusalMessage(closeWorktreeDiscard, resp)
	assert.Contains(t, msg, "cannot discard: ")
	assert.Contains(t, msg, "held for review",
		"the worker's reason is the actionable half; the CLI only frames it")

	for _, wt := range []tabCloseWorktree{closeWorktreeKeep, closeWorktreePush, closeWorktreeUnspecified} {
		assert.Emptyf(t, discardRefusalMessage(wt, resp),
			"--worktree=%q keeps the worktree, so a removal refusal must not block it", string(wt))
	}
}

// The mirror case: an empty reason must let the discard through. The preflight
// reports only the refusals it can state, so "no known refusal" has to read as
// "proceed" -- otherwise every discard would be refused.
func TestDiscardRefusalMessage_EmptyReasonAllowsDiscard(t *testing.T) {
	assert.Empty(t, discardRefusalMessage(closeWorktreeDiscard, &leapmuxv1.InspectLastTabCloseResponse{
		ShouldPrompt: true,
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
	}))
	// An absent Worker response cannot authorize a discard.
	assert.NotEmpty(t, discardRefusalMessage(closeWorktreeDiscard, nil))
}

func TestLastTabPromptAndBulkGuardIncludeForceReasons(t *testing.T) {
	t.Run("lastTabPromptError includes force reasons and --force hint", func(t *testing.T) {
		env := failureOf(t, lastTabPromptError(&leapmuxv1.InspectLastTabCloseResponse{
			Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
			WorktreePath: "/repo/wt-sub",
			GitState:     &leapmuxv1.BranchGitState{HasUncommittedChanges: true, DiffAdded: 1},
			WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
				State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
					ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
						Reasons: []string{
							"The worktree has uncommitted or untracked changes",
							`Initialized submodule "vendor/lib" (its contents were not inspected)`,
						},
					},
				},
			},
		}))
		assert.Contains(t, env.Error["message"], `Initialized submodule "vendor/lib"`)
		assert.NotContains(t, env.Error["message"], "The worktree has uncommitted or untracked changes",
			"diff stats already report uncommitted changes")
		assert.Contains(t, env.Error["hints"], "add --force with --worktree discard")
	})

	t.Run("discardRefusalError refuses non-forced discard and allows forced discard", func(t *testing.T) {
		resp := &leapmuxv1.InspectLastTabCloseResponse{
			ShouldPrompt: true,
			Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
			WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
				State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
					ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
						Reasons: []string{`Initialized submodule "vendor/lib" (its contents were not inspected)`},
					},
				},
			},
		}
		env := failureOf(t, discardRefusalError(closeWorktreeDiscard, false, resp))
		assert.Contains(t, env.Error["message"], `Initialized submodule "vendor/lib"`)
		assert.Contains(t, env.Error["hints"], "--force")
		assert.NoError(t, discardRefusalError(closeWorktreeDiscard, true, resp))
	})

	t.Run("dirtyCloseReasonsFromReview flags force-required clean worktrees", func(t *testing.T) {
		review := &leapmuxv1.InspectTabsCloseResponse{
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				Tabs:         []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "a1"}},
				BranchName:   "feat-sub",
				CheckoutPath: "/repo/wt-sub",
				Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				Disposition:  leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
				WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
					State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
						ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
							Reasons: []string{
								`Initialized submodule "vendor/lib" (its contents were not inspected)`,
							},
						},
					},
				},
			}},
		}
		dirty, err := dirtyCloseReasonsFromReview(review)
		require.NoError(t, err)
		require.Len(t, dirty, 1)
		assert.Contains(t, dirty[0].detail, `Initialized submodule "vendor/lib"`)
	})

	t.Run("singleCloseCheckout surfaces unverified checkout detail on discard", func(t *testing.T) {
		review := &leapmuxv1.InspectTabsCloseResponse{
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				CheckoutPath: "/repo/unverified",
				Disposition:  leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED,
				ErrorHint:    "The checkout defines local Git filters",
			}},
		}
		_, err := singleCloseCheckout(review, closeWorktreeDiscard)
		env := failureOf(t, err)
		assert.Contains(t, env.Error["message"], "The checkout defines local Git filters")
	})
}

// closeDispatcher answers the worker-local inner RPCs `tab close` issues, and
// records each method it receives. The same checkout supplies the batch
// review and the legacy decision for the working directory.
type closeDispatcher struct {
	inspect *leapmuxv1.InspectLastTabCloseResponse
	// agents and terminals specify the rows returned by the busy probes.
	agents    []*leapmuxv1.AgentInfo
	terminals []*leapmuxv1.TerminalProcesses
	busyError *connect.Error
	// closeTab, when non-nil, is the outcome that CloseTab reports, for a test
	// that needs the whole close to succeed. Otherwise CloseTab fails as any
	// other method does.
	closeTab *leapmuxv1.TabCloseOutcome
	// feed streams the outcome of each CloseTab, as the Worker's private
	// events do.
	feed closeOutcomeFeed

	mu      sync.Mutex
	methods []string
}

func (d *closeDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.mu.Lock()
	d.methods = append(d.methods, req.GetMethod())
	d.mu.Unlock()
	if req.GetMethod() == leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure {
		d.feed.serve(ctx, w)
		return
	}
	if d.busyError != nil && (req.GetMethod() == leapmuxv1connect.WorkerAgentServiceListAgentsProcedure ||
		req.GetMethod() == leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure) {
		_ = w.SendError(int32(d.busyError.Code()), d.busyError.Message())
		return
	}
	var reply proto.Message
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var input leapmuxv1.InspectTabsCloseRequest
		if err := proto.Unmarshal(req.GetPayload(), &input); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		reply = singleCheckoutInspectionFixture(d.inspect, input.GetTabs(), input.GetPrepareCheckoutActions())
	case leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure:
		reply = &leapmuxv1.RemoveReviewedWorktreeResponse{Outcome: leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED}
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var input leapmuxv1.ListAgentsRequest
		if err := proto.Unmarshal(req.GetPayload(), &input); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		response := &leapmuxv1.ListAgentsResponse{Agents: d.agents}
		known := map[string]bool{}
		for _, agent := range d.agents {
			known[agent.GetId()] = true
		}
		for _, id := range input.GetTabIds() {
			if !known[id] {
				response.Verdicts = append(response.Verdicts, &leapmuxv1.TabHydrationVerdict{
					TabId: id, Status: leapmuxv1.TabHydrationStatus_TAB_HYDRATION_STATUS_ABSENT,
				})
			}
		}
		reply = response
	case leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure:
		reply = &leapmuxv1.InspectTerminalProcessesResponse{Terminals: d.terminals}
	case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
		if d.closeTab == nil {
			_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
			return
		}
		d.feed.answer(w, req.GetPayload(), d.closeTab)
		return
	default:
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	payload, err := proto.Marshal(reply)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
}

func (d *closeDispatcher) called() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.methods...)
}

// TestRunTabClose_BlockedDiscardRefusesBeforeTheTombstone drives the whole
// command against a worker that reports the removal blocked. The unit tests
// above cover discardRefusalMessage as a function; this covers the thing that
// makes it worth anything, which is WHERE the command calls it.
//
// The removal runs after the tab is gone, so a refusal that arrives afterwards
// reaches a command that already reported success and a tab that is already
// destroyed. Only the ORDER prevents that, and only an end-to-end run can see
// it: the layout close (ExecuteLayoutCommands) and the worker teardown (CloseTab) must
// both be absent from what the command issued.
func TestRunTabClose_BlockedDiscardRefusesBeforeTheTombstone(t *testing.T) {
	disp := &closeDispatcher{inspect: &leapmuxv1.InspectLastTabCloseResponse{
		ShouldPrompt: true,
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreePath: "/tmp/wt",
		WorkingDir:   "/tmp/wt",
		WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
			State: &leapmuxv1.WorktreeRemovalVerdict_BlockedReason{
				BlockedReason: "This worktree is locked (held for review). Unlock it with `git worktree unlock` first.",
			},
		},
	}}
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout: newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tab("agent-2", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st,
	}
	startSpawnIPC(t, hub, disp)

	// agent-2, not the caller's own agent-1: guardTabClose refuses a
	// self-close without --allow-self, which would mask the refusal under test.
	env := runControl(t, "tab", "close", "agent-2", "--worktree", "discard").envelope(t)
	require.NotNil(t, env.Error, "a blocked discard must fail the command")
	assert.Equal(t, "usage", env.Error["code"])
	assert.Contains(t, env.Error["message"], "cannot discard: ")
	assert.Contains(t, env.Error["message"], "held for review",
		"the worker's reason is the actionable half; the CLI only frames it")

	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure,
		"the refusal must land BEFORE the CRDT tombstone, or the tab is destroyed and the refusal has nowhere to go")
	assert.Equal(t, []string{leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure}, disp.called(),
		"the command must stop after the inspect: no CloseTab, no worktree teardown")
}

// The mirror case over the same end-to-end path: an empty reason must let the
// discard through. A gate that refused every discard would pass the test above
// and break the feature.
func TestRunTabClose_UnblockedDiscardProceedsToTheTombstone(t *testing.T) {
	disp := &closeDispatcher{inspect: &leapmuxv1.InspectLastTabCloseResponse{
		ShouldPrompt: true,
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreePath: "/tmp/wt",
		WorkingDir:   "/tmp/wt",
	}}
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout: newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tab("agent-2", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st,
	}
	startSpawnIPC(t, hub, disp)

	// The hub stub denies ExecuteLayoutCommands, so the command fails AFTER the gate.
	// What this pins is that it got that far at all.
	_ = runControl(t, "tab", "close", "agent-2", "--worktree", "discard")

	assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure,
		"an empty reason is not a refusal; the close must reach the tombstone")
}

// tabCloseHub builds the hub for a `tab close` of agent-2. It commits the
// tombstone, which a hub-transport test needs to reach the end of the command.
func tabCloseHub() *recordingHub {
	return &recordingHub{
		workers: workerRows("worker-A"),
		layout: newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tab("agent-2", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st,
		onExecuteCommands: func(context.Context) ([]byte, error) {
			return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{{}}})
		},
	}
}

// tabCloseArgs returns the arguments of that `tab close` for a hub client.
func tabCloseArgs(hubURL string) []string {
	return []string{"tab", "close", "agent-2", "--hub", hubURL}
}

// A hub client runs the whole close over the channel that it hoists: the
// inspect, the busy probe and the teardown. The channel closes when the body of
// withBestEffortWorkerChannel returns, so a call that runs after the body
// fails with "channel closed". The command then reported inspect_failed and left
// the tab open on every online worker. Only the hub transport has a channel, so
// no test over local IPC can see this.
func TestRunTabClose_HubClientRunsTheCloseOverOneChannel(t *testing.T) {
	disp := &closeDispatcher{
		inspect:  &leapmuxv1.InspectLastTabCloseResponse{},
		closeTab: &leapmuxv1.TabCloseOutcome{},
	}
	hub := tabCloseHub()
	harness := startHubChannelHarness(t, hub, disp)

	o := runControl(t, tabCloseArgs(harness.url)...)
	require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
	data := o.Data(t)
	assert.Equal(t, true, data["tombstoned"])
	assert.NotContains(t, data, "worker_close_error", "the teardown ran on the same live channel")

	assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	called := disp.called()
	require.Len(t, called, 4)
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure,
		leapmuxv1connect.WorkerAgentServiceListAgentsProcedure,
	}, called[:2])
	// The close subscribes to the Worker's private events for its outcome
	// before it sends CloseTab; the two can reach the Worker in either order.
	assert.ElementsMatch(t, []string{
		leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
		leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
	}, called[2:])
	assert.Equal(t, 1, harness.channelOpens(), "the close pays for one handshake")
}

// A refusal from an online worker is not an unreachable worker. It reaches the
// operator with the worker's code, and the tab stays open.
func TestRunTabClose_HubClientKeepsTheTabWhenTheWorkerRefusesTheInspect(t *testing.T) {
	hub := tabCloseHub()
	harness := startHubChannelHarness(t, hub, inBandErrorDispatcher{code: codes.Internal, message: "git failed"})

	o := runControl(t, tabCloseArgs(harness.url)...)
	require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
	f := o.requireFailure(t, "internal")
	assert.Equal(t, "git failed", f.Message)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
}

// A tab whose worker is gone must still close. The shared channel fails to
// open, so each call opens its own and reports channel_open_failed, which
// allows the close through the CRDT alone.
func TestRunTabClose_HubClientTombstonesTheTabOfAnUnreachableWorker(t *testing.T) {
	disp := &closeDispatcher{inspect: &leapmuxv1.InspectLastTabCloseResponse{}, closeTab: &leapmuxv1.TabCloseOutcome{}}
	hub := tabCloseHub()
	hub.refuseChannelOpen = connect.NewError(connect.CodeUnavailable, "worker is offline")
	harness := startHubChannelHarness(t, hub, disp)

	o := runControl(t, append(tabCloseArgs(harness.url), "--allow-busy")...)
	require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
	data := o.Data(t)
	assert.Equal(t, true, data["tombstoned"])
	assert.Contains(t, data["worker_close_error"], "worker is offline", "the operator learns that the teardown did not run")

	assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	assert.Empty(t, disp.called(), "no call reached the worker")
	assert.Zero(t, harness.channelOpens())
}

// The layout batch carries every native view of a closed ordinary tab, also
// when the Worker is unreachable and no teardown can run.
func TestRunTabClose_HubClientTombstonesNativeCompanionsOfAnUnreachableWorker(t *testing.T) {
	const root = "agent-2"
	native := fullTestID("open-native-view")
	hub := tabCloseHub()
	hub.layout = newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(root, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		nativeTabOnWorker(native, root, "root-1", "worker-A").st
	var submitted []*leapmuxv1.LayoutCommand
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		submitted = append(submitted, env.GetCommand())
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	hub.refuseChannelOpen = connect.NewError(connect.CodeUnavailable, "worker is offline")
	harness := startHubChannelHarness(t, hub, &closeDispatcher{})

	data := runControl(t, append(tabCloseArgs(harness.url), "--worktree", "keep", "--allow-busy")...).Data(t)

	// The layout close succeeded and the teardown did not run.
	assert.Equal(t, "partial_failure", data["status"])
	assert.Equal(t, true, data["tombstoned"])
	assert.Equal(t, "pending", data["worker_teardown"])
	assert.Equal(t, []any{native}, data["closed_subagent_ids"])
	require.Len(t, submitted, 1)
	var closed []string
	for _, ident := range submitted[0].GetCloseTabs().GetTabs() {
		if id := ident.GetTabId(); id != "" {
			closed = append(closed, id)
		}
	}
	assert.ElementsMatch(t, []string{root, native}, closed)
	assert.Zero(t, harness.channelOpens())
}

func TestRunTabClose_RequiresAnOverrideWhenTheWorkerIsUnreachable(t *testing.T) {
	hub := tabCloseHub()
	hub.refuseChannelOpen = connect.NewError(connect.CodeUnavailable, "worker is offline")
	harness := startHubChannelHarness(t, hub, &closeDispatcher{})
	out := runControl(t, tabCloseArgs(harness.url)...)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	failure := out.requireFailure(t, cli.CodeWorkerOffline)
	assert.Contains(t, strings.Join(failure.Hints, "\n"), "--allow-busy")
}

// recordedWorkerCall is one inner-RPC dispatchWorkerClose issued.
type recordedWorkerCall struct {
	method string
	in     proto.Message
}

// The subagent tabs an agent close retires come from the WORKER: an agent id is
// also its tab id, and the CRDT's TabRecord carries no parent link, so the CLI
// cannot derive the subtree itself. Dropping the response on the floor is what
// left `leapmux control tab close <root>` retiring the root and leaving every
// subagent tab behind.
func TestDispatchWorkerClose_AgentReturnsTheSubagentTabsToRetire(t *testing.T) {
	var calls []recordedWorkerCall
	feed := &closeOutcomeFeed{}
	closeResp, err := dispatchWorkerClose(
		t.Context(),
		answeringWorkerCaller(&calls, feed, &leapmuxv1.TabCloseOutcome{
			DescendantAgentIds: []string{"grandchild-1", "child-1"},
		}),
		closeWatchOf(t, feed),
		"w1", "root-1",
		leapmuxv1.TabType_TAB_TYPE_AGENT,
		leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	)
	require.NoError(t, err)
	require.Len(t, calls, 1)
	assert.Equal(t, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, calls[0].method)
	assert.Equal(t, []string{"grandchild-1", "child-1"}, closeResp.GetDescendantAgentIds(),
		"the worker's list rides back out, deepest first, for the caller to tombstone")
}

// Every other tab type owns no subagents, and neither does a tab whose worker
// is unknown -- a non-empty answer there would tombstone something at random.
func TestDispatchWorkerClose_ReportsNoSubagentsForOtherTabs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tabType  leapmuxv1.TabType
		workerID string
	}{
		{"terminal", leapmuxv1.TabType_TAB_TYPE_TERMINAL, "w1"},
		{"file", leapmuxv1.TabType_TAB_TYPE_FILE, "w1"},
		{"agent with no worker", leapmuxv1.TabType_TAB_TYPE_AGENT, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedWorkerCall
			feed := &closeOutcomeFeed{}
			closeResp, err := dispatchWorkerClose(
				t.Context(),
				answeringWorkerCaller(&calls, feed, &leapmuxv1.TabCloseOutcome{}),
				closeWatchOf(t, feed),
				tc.workerID, "t-1",
				tc.tabType,
				leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
			)
			require.NoError(t, err)
			assert.Empty(t, closeResp.GetDescendantAgentIds())
		})
	}
}

// A failed agent close reports no subagents. The command tombstones whatever
// this returns, and the ids in a half-filled response describe a close that did
// not happen.
func TestDispatchWorkerClose_AgentReportsNoSubagentsWhenTheCloseFails(t *testing.T) {
	closeResp, err := dispatchWorkerClose(
		t.Context(),
		func(string, proto.Message, proto.Message) error {
			return errors.New("worker unreachable")
		},
		closeWatchOf(t, &closeOutcomeFeed{}),
		"w1", "root-1",
		leapmuxv1.TabType_TAB_TYPE_AGENT,
		leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
	)
	require.Error(t, err)
	assert.Nil(t, closeResp)
}

// A FILE tab's teardown is an RPC, not a no-op. `worker_tab_payloads` and the
// worktree_tabs link are worker-side rows that the CRDT tombstone does not
// touch, and CloseTab is what drives the shared closeTabCommon flow
// -- so a `--worktree=discard` on a file tab has to reach the worker or the
// worktree the user asked to remove simply stays.
func TestDispatchWorkerClose_FileTabRevokesPathWithAction(t *testing.T) {
	var calls []recordedWorkerCall
	feed := &closeOutcomeFeed{}
	_, err := dispatchWorkerClose(
		t.Context(),
		answeringWorkerCaller(&calls, feed, &leapmuxv1.TabCloseOutcome{}),
		closeWatchOf(t, feed),
		"w1", "file-1",
		leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
	)
	require.NoError(t, err)
	require.Len(t, calls, 1, "a file tab close must dispatch worker-side teardown")
	assert.Equal(t, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, calls[0].method)
	req, ok := calls[0].in.(*leapmuxv1.CloseTabRequest)
	require.True(t, ok, "unexpected request type %T", calls[0].in)
	assert.Equal(t, "file-1", req.GetTab().GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_FILE, req.GetTab().GetTabType())
	assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, req.GetWorktreeAction(),
		"the user's --worktree choice must ride along, or discard silently keeps the worktree")
}

// Every type goes through the one CloseTab RPC with its own type, and a tab
// whose worker is unknown dispatches nothing at all -- there is nowhere to send
// it, and the CRDT tombstone still removed the tab.
func TestDispatchWorkerClose_SendsEveryTabTypeThroughCloseTab(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tabType  leapmuxv1.TabType
		workerID string
		method   string
	}{
		{"agent", leapmuxv1.TabType_TAB_TYPE_AGENT, "w1", leapmuxv1connect.WorkerTabServiceCloseTabProcedure},
		{"terminal", leapmuxv1.TabType_TAB_TYPE_TERMINAL, "w1", leapmuxv1connect.WorkerTabServiceCloseTabProcedure},
		{"file", leapmuxv1.TabType_TAB_TYPE_FILE, "w1", leapmuxv1connect.WorkerTabServiceCloseTabProcedure},
		{"image", leapmuxv1.TabType_TAB_TYPE_IMAGE, "w1", leapmuxv1connect.WorkerTabServiceCloseTabProcedure},
		{"no worker", leapmuxv1.TabType_TAB_TYPE_FILE, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedWorkerCall
			feed := &closeOutcomeFeed{}
			_, err := dispatchWorkerClose(
				t.Context(),
				answeringWorkerCaller(&calls, feed, &leapmuxv1.TabCloseOutcome{}),
				closeWatchOf(t, feed),
				tc.workerID, "t-1",
				tc.tabType,
				leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
			)
			require.NoError(t, err)
			if tc.method == "" {
				assert.Empty(t, calls)
				return
			}
			require.Len(t, calls, 1)
			assert.Equal(t, tc.method, calls[0].method)
			req, ok := calls[0].in.(*leapmuxv1.CloseTabRequest)
			require.True(t, ok, "unexpected request type %T", calls[0].in)
			assert.Equal(t, tc.tabType, req.GetTab().GetTabType())
			assert.Equal(t, "t-1", req.GetTab().GetTabId())
		})
	}
}

// Closing a root agent tab retires both the root tab and every open native
// subagent view rooted on it in one CloseTabsCommand, without touching
// unrelated tabs or unopened subagents absent from the layout snapshot.
func TestCloseTabsCommand_RetiresRootAndNativeSubagentViewsTogether(t *testing.T) {
	t.Parallel()
	b := newStateBuilder().
		workspace("ws-1", "tile-1").
		leafNode("tile-1", "", "m").
		tabOnWorker("root-1", "tile-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		nativeTabOnWorker("child-1", "root-1", "tile-1", "worker-A").
		nativeTabOnWorker("grandchild-1", "root-1", "tile-1", "worker-A").
		tabOnWorker("unrelated-1", "tile-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)

	topology := freezeTabClose(b.indexed(), []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "root-1"}})
	cmd := topology.closeTabsCommand()
	closeTabs := cmd.GetCloseTabs()
	require.NotNil(t, closeTabs)

	ids := make([]string, 0, len(closeTabs.GetTabs()))
	for _, ident := range closeTabs.GetTabs() {
		assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, ident.GetTabType())
		ids = append(ids, ident.GetTabId())
	}
	assert.ElementsMatch(t, []string{"root-1", "child-1", "grandchild-1"}, ids)

	next := validateCommandsAgainstSnapshot(t, b.st, []*leapmuxv1.LayoutCommand{cmd})
	assert.NotContains(t, next.Tabs, "root-1")
	assert.NotContains(t, next.Tabs, "child-1")
	assert.NotContains(t, next.Tabs, "grandchild-1")
	assert.Contains(t, next.Tabs, "unrelated-1")
}

// A tab with no subagents closes with just that single tab, keeping its own
// TabType (e.g. TERMINAL).
func TestCloseTabsCommand_PreservesTabTypeWhenNoSubagents(t *testing.T) {
	t.Parallel()
	b := newStateBuilder().
		workspace("ws-1", "tile-1").
		leafNode("tile-1", "", "m").
		tabOnWorker("t-1", "tile-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL)

	topology := freezeTabClose(b.indexed(), []layoutTabRef{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: "t-1"}})
	cmd := topology.closeTabsCommand()
	closeTabs := cmd.GetCloseTabs()
	require.NotNil(t, closeTabs)
	require.Len(t, closeTabs.GetTabs(), 1)
	assert.Equal(t, "t-1", closeTabs.GetTabs()[0].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, closeTabs.GetTabs()[0].GetTabType())

	next := validateCommandsAgainstSnapshot(t, b.st, []*leapmuxv1.LayoutCommand{cmd})
	assert.NotContains(t, next.Tabs, "t-1")
}

// An empty selection produces an empty topology and an empty CloseTabsCommand.
func TestFreezeTabClose_EmptySelectionProducesEmptyCommand(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().workspace("ws-1", "tile-1").leafNode("tile-1", "", "m").indexed()
	topology := freezeTabClose(state, nil)
	assert.Empty(t, topology.all())
	assert.Empty(t, topology.closeTabsCommand().GetCloseTabs().GetTabs())
}

// TestTerminalOpenRequest_CarriesTheTitle pins the field the CLI dropped.
//
// `OpenTerminalRequest` gained a `title`, and `--title` was registered for
// `--type=agent` alone, so `leapmux control tab open --type=terminal --title X`
// accepted the flag and silently discarded it: the tab came up with a pooled
// name and the user's title was gone with no report.
func TestTerminalOpenRequest_CarriesTheTitle(t *testing.T) {
	req := terminalOpenRequest(openTerminalArgs{
		WorkerID:      "w-1",
		WorkingDir:    "/src/app",
		Shell:         "/bin/zsh",
		ShellStartDir: "/src/app/sub",
		Title:         "Deploy log",
	}, &leapmuxv1.TabCreation{TabId: "terminal-creation"})

	assert.Equal(t, "Deploy log", req.GetTitle())
	assert.Equal(t, "/src/app", req.GetWorkingDir())
	// The CLI opens a terminal in the directory as it is.
	assert.Nil(t, req.GetGitSetup())
	assert.Equal(t, "/bin/zsh", req.GetShell())
	assert.Equal(t, "/src/app/sub", req.GetShellStartDir())
	// Zero so the worker applies its own 80x25 default; the frontend resizes
	// the PTY as soon as the user attaches.
	assert.Zero(t, req.GetCols())
	assert.Zero(t, req.GetRows())
}

// An omitted --title stays empty on the wire, which is what the field's own
// contract calls "you pick one": the worker then takes a pooled
// `Terminal <Name>`, the same answer the quick-open buttons get.
func TestTerminalOpenRequest_EmptyTitleMeansTheWorkerPicks(t *testing.T) {
	req := terminalOpenRequest(openTerminalArgs{WorkerID: "w-1", WorkingDir: "/src"}, &leapmuxv1.TabCreation{TabId: "terminal-creation"})
	assert.Empty(t, req.GetTitle())
}

// rollbackDispatcher stands in for the worker during a spawn that unwinds.
// It opens a terminal as term-9 and an agent as agent-9, accepts CloseTab,
// and records each method with the CloseTab request it decoded.
type rollbackDispatcher struct {
	// refuseClose makes CloseTab fail after it records the request.
	refuseClose bool
	// holdOpenAgent, when non-nil, delays the answer to OpenAgent until the
	// channel closes, for a test that needs the bootstrap to go first.
	holdOpenAgent <-chan struct{}
	// refuseOpenAgent makes OpenAgent fail in-band with NotFound.
	refuseOpenAgent bool

	mu      sync.Mutex
	methods []string
	closes  []*leapmuxv1.CloseTabRequest
}

func (d *rollbackDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.mu.Lock()
	d.methods = append(d.methods, req.GetMethod())
	d.mu.Unlock()
	var reply proto.Message
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:
		reply = &leapmuxv1.OpenTerminalResponse{TerminalId: "term-9"}
	case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
		if d.holdOpenAgent != nil {
			select {
			case <-d.holdOpenAgent:
			case <-ctx.Done():
			}
		}
		if d.refuseOpenAgent {
			_ = w.SendError(int32(codes.NotFound), "no such working directory")
			return
		}
		reply = &leapmuxv1.OpenAgentResponse{Agent: &leapmuxv1.AgentInfo{Id: "agent-9"}}
	case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
		var in leapmuxv1.CloseTabRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.closes = append(d.closes, &in)
		d.mu.Unlock()
		if d.refuseClose {
			_ = w.SendError(int32(codes.Internal), "the worker could not stop the process")
			return
		}
		reply = &leapmuxv1.CloseTabResponse{}
	default:
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
		return
	}
	payload, err := proto.Marshal(reply)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
}

func (d *rollbackDispatcher) recorded() ([]string, []*leapmuxv1.CloseTabRequest) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.methods...), append([]*leapmuxv1.CloseTabRequest(nil), d.closes...)
}

// tabOpenTransports lists the two transports that carry the worker calls of
// `tab open`. Each start function starts the hub and the worker, and returns the
// --hub value that selects the transport.
var tabOpenTransports = []struct {
	name  string
	start func(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher) string
}{
	{"local IPC", func(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher) string {
		startSpawnIPC(t, hub, disp)
		return ""
	}},
	{"hub channel", func(t *testing.T, hub *recordingHub, disp controlipc.LocalDispatcher) string {
		return startHubChannelHarness(t, hub, disp).url
	}},
}

func TestRunTabClose_NestedDiscardRefusesBeforeTombstone(t *testing.T) {
	for _, discard := range []bool{false, true} {
		t.Run(fmt.Sprint(discard), func(t *testing.T) {
			disp := &closeDispatcher{inspect: &leapmuxv1.InspectLastTabCloseResponse{}}
			hub := &recordingHub{
				workers: workerRows("worker-A"),
				layout:  newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").tab("agent-2", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).st,
			}
			startSpawnIPC(t, hub, disp)
			args := []string{"tab", "close", "agent-2"}
			if discard {
				args = append(args, "--worktree", "discard")
			}
			_ = runControl(t, args...)
			if discard {
				assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
				assert.Equal(t, []string{leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure}, disp.called())
			} else {
				assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
			}
		})
	}
}

// tabGetOutcome runs `tab get` with args against hub and returns the one
// envelope it printed.
func tabGetOutcome(t *testing.T, args ...string) (data, errEnvelope map[string]any) {
	t.Helper()
	o := runControl(t, append([]string{"tab", "get"}, args...)...)
	require.Len(t, o.lines(), 1, "exactly one envelope: %s", o.Stdout)
	env := o.envelope(t)
	return env.Data, env.Error
}

// countOf counts the occurrences of method in called.
func countOf(called []string, method string) int {
	n := 0
	for _, m := range called {
		if m == method {
			n++
		}
	}
	return n
}

// An ambient tab id that the hub cannot place (a quake terminal has no CRDT
// tab) is tolerated by the resolver, which then hands back no row. `tab get`
// has nothing to print and answers not_found.
func TestRunTabGet_AnswersNotFoundForATabTheHubCannotPlace(t *testing.T) {
	hub := &recordingHub{
		layout:         newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
		unlocatableTab: true,
	}
	startSpawnIPC(t, hub, nil)
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", "quake-1")

	data, errEnvelope := tabGetOutcome(t)

	require.NotNil(t, errEnvelope)
	assert.Equal(t, "not_found", errEnvelope["code"])
	assert.Equal(t, "the Hub has no tab quake-1", errEnvelope["message"])
	assert.Nil(t, data)
	assert.Equal(t, 1, countOf(hub.called(), leapmuxv1connect.WorkspaceServiceLocateTabProcedure))
}

// `tab get` prints the row the resolver located, and makes ONE LocateTab call.
// It used to call LocateTab again after the resolver, which cost a second hub
// round trip, and refused a tab that moved between the two calls as not_found
// although the caller gave no workspace that it could be outside of. The stub
// answers any second lookup with the moved row, so a second call would show.
func TestRunTabGet_PrintsTheResolversRowFromOneLookup(t *testing.T) {
	hub := &recordingHub{
		layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
		relocatedTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-2"},
			TileId:      "elsewhere",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-other",
		},
	}
	startSpawnIPC(t, hub, nil)

	data, errEnvelope := tabGetOutcome(t, fullTestID("agent-2"))

	require.Nil(t, errEnvelope)
	assert.Equal(t, 1, countOf(hub.called(), leapmuxv1connect.WorkspaceServiceLocateTabProcedure), "tab get must ask the hub once")
	assert.Equal(t, "ws-1", data["workspace_id"], "the printed row is the one the resolver located")
	assert.Equal(t, "root-1", data["tile_id"])
}

// The happy path prints the located row, with the tab identity flattened into
// the JSON fields every `tab` verb prints. The worker that the stub has no
// dispatcher for answers nothing, so the title and the state stay empty.
func TestRunTabGet_PrintsTheLocatedTab(t *testing.T) {
	hub := &recordingHub{
		layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").st,
	}
	startSpawnIPC(t, hub, nil)

	id := fullTestID("agent-2")
	data, errEnvelope := tabGetOutcome(t, id)

	require.Nil(t, errEnvelope)
	assert.Equal(t, "agent-2", data["id"], "the row is the one that LocateTab answered")
	assert.Equal(t, "agent", data["type"])
	assert.Equal(t, "ws-1", data["workspace_id"])
	assert.Equal(t, "worker-A", data["worker_id"])
	assert.Equal(t, []string{leapmuxv1connect.WorkspaceServiceLocateTabProcedure}, hub.called(),
		"a full id costs one lookup and no list call")
}

// SCAN-17: findWorkerForWorkspaceInState picks a deterministic worker across
// map iteration orders by sorting tab IDs lexicographically.
func TestFindWorkerForWorkspaceInState_DeterministicOrder(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		workspace("ws-2", "root-2").
		leafNode("root-2", "", "m").
		tabOnWorker("tab-z", "root-1", "worker-Z", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("tab-a", "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("tab-m", "root-1", "worker-M", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("tab-0", "root-2", "worker-OTHER", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab("tab-00", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		indexed()

	for range 20 {
		assert.Equal(t, "worker-A", findWorkerForWorkspaceInState(state, "ws-1"))
	}
	assert.Equal(t, "worker-OTHER", findWorkerForWorkspaceInState(state, "ws-2"))
	assert.Empty(t, findWorkerForWorkspaceInState(state, "ws-missing"))
}

// REMOVALS-7: `tab list --json` on an empty workspace must encode `"tabs": []`
// rather than JSON null.
func TestRunTabList_EmptyWorkspaceEncodesEmptyJSONArray(t *testing.T) {
	hub := &recordingHub{
		tabs: []*leapmuxv1.WorkspaceTab{},
	}
	startSpawnIPC(t, hub, nil)

	o := runControl(t, "tab", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Contains(t, o.Stdout, `"tabs":[]`)
	assert.NotContains(t, o.Stdout, `"tabs":null`)
	data := o.Data(t)
	tabs, ok := data["tabs"].([]any)
	require.True(t, ok, "tabs must decode as a JSON array, not null")
	assert.Empty(t, tabs)
}

func TestTabSetParent_AttachesAndDetachesTheSameTab(t *testing.T) {
	child, parent := fullTestID("reparent-file"), fullTestID("reparent-terminal")
	b := newStateBuilder().workspace("ws-1", "root-1").splitNode("root-1", "", "m").
		leafNode("left", "root-1", "a").leafNode("right", "root-1", "b").
		tabOnWorker(child, "left", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).
		tabOnWorker(parent, "right", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}
	var mu sync.Mutex
	var parents []string
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		mu.Lock()
		defer mu.Unlock()
		cmd := env.GetCommand().GetSetTabParent()
		if !assert.NotNil(t, cmd) {
			return nil, assert.AnError
		}
		assert.Equal(t, child, cmd.GetTab().GetTabId())
		assert.Equal(t, b.tabRecord(child).WorkspaceId, cmd.GetExpectedParent().GetWorkspaceId())
		assert.Equal(t, b.tabRecord(child).ParentRev, cmd.GetExpectedParent().GetParentRev())
		assert.Equal(t, b.tabRecord(child).ParentTabId, cmd.GetExpectedParent().GetParentTabId())
		b.tabRecord(child).ParentRev++
		parents = append(parents, cmd.GetParentTabId())
		b.tabRecord(child).ParentTabId = cmd.GetParentTabId()
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	startSpawnIPC(t, hub, nil)
	runControl(t, "tab", "set-parent", "id:"+child).requireFailure(t, cli.CodeUsage)
	attached := runControl(t, "tab", "set-parent", "id:"+child, "id:"+parent).Data(t)
	assert.Equal(t, child, attached["id"])
	assert.Equal(t, parent, attached["parent_tab_id"])
	assert.Equal(t, "normal", attached["attention_mode"])
	detached := runControl(t, "tab", "set-parent", "id:"+child, "--top-level").Data(t)
	assert.Equal(t, child, detached["id"])
	assert.Equal(t, "", detached["parent_tab_id"])
	assert.Equal(t, "normal", detached["attention_mode"])
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{parent, ""}, parents)
	assert.Equal(t, "left", b.tabRecord(child).GetTileId())
}

func TestTabSetParentDetachResetsDelegated(t *testing.T) {
	parent := fullTestID("parent-agent")
	delegatedChild := fullTestID("delegated-child")
	mutedChild := fullTestID("muted-child")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(parent, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(delegatedChild, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(mutedChild, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	b.tabRecord(delegatedChild).ParentTabId = parent
	b.tabRecord(delegatedChild).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED
	b.tabRecord(mutedChild).ParentTabId = parent
	b.tabRecord(mutedChild).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED

	hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		cmd := env.GetCommand().GetSetTabParent()
		require.NotNil(t, cmd)
		rec := b.tabRecord(cmd.GetTab().GetTabId())
		rec.ParentTabId = cmd.GetParentTabId()
		if cmd.GetParentTabId() == "" && rec.AttentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED {
			rec.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
		}
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	startSpawnIPC(t, hub, nil)

	resDelegated := runControl(t, "tab", "set-parent", "id:"+delegatedChild, "--top-level").Data(t)
	assert.Equal(t, "", resDelegated["parent_tab_id"])
	assert.Equal(t, "normal", resDelegated["attention_mode"])

	resMuted := runControl(t, "tab", "set-parent", "id:"+mutedChild, "--top-level").Data(t)
	assert.Equal(t, "", resMuted["parent_tab_id"])
	assert.Equal(t, "muted", resMuted["attention_mode"])
}

type ackRecordingWorker struct {
	mu    sync.Mutex
	acked []*leapmuxv1.AckTabAttentionRequest
}

func (w *ackRecordingWorker) DispatchWith(_ context.Context, _ channel.Caller, r *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	if r.GetMethod() != leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure {
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+r.GetMethod())
		return
	}
	var req leapmuxv1.AckTabAttentionRequest
	if err := proto.Unmarshal(r.GetPayload(), &req); err != nil {
		_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
		return
	}
	w.mu.Lock()
	w.acked = append(w.acked, &req)
	w.mu.Unlock()
	writeProtoResponse(rw, &leapmuxv1.AckTabAttentionResponse{})
}

func TestTabSetParentReadsCommittedAttentionModeAndAcksOnDelegatedDetach(t *testing.T) {
	parent := fullTestID("sp-parent")
	child := fullTestID("sp-child")
	stale := fullTestID("sp-stale")
	concurrentChild := fullTestID("sp-conc")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(parent, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(child, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(stale, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(concurrentChild, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	b.tabRecord(stale).ParentTabId = parent
	b.tabRecord(stale).ParentRev = 7
	b.tabRecord(stale).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED
	b.tabRecord(child).ParentTabId = parent
	b.tabRecord(child).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED
	b.tabRecord(concurrentChild).ParentTabId = parent
	b.tabRecord(concurrentChild).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL

	hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		cmd := env.GetCommand().GetSetTabParent()
		require.NotNil(t, cmd)
		rec := b.tabRecord(cmd.GetTab().GetTabId())
		if cmd.GetTab().GetTabId() == stale {
			assert.True(t, proto.Equal(&leapmuxv1.ExpectedTabParent{WorkspaceId: "ws-1", ParentTabId: parent, ParentRev: 7}, cmd.ExpectedParent))
			rec.ParentTabId = ""
			rec.ParentRev++
			return &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{
				Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED, Message: "parent changed",
			}}}, nil
		}
		rec.ParentTabId = cmd.GetParentTabId()
		if cmd.GetTab().GetTabId() == concurrentChild {
			// Simulate another client muting the tab concurrently before SetTabParent committed.
			rec.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED
		} else if cmd.GetParentTabId() == "" && rec.AttentionMode == leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED {
			rec.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
		}
		return &leapmuxv1.LayoutCommandResult{}, nil
	}

	worker := &ackRecordingWorker{}
	startSpawnIPC(t, hub, worker)

	runControl(t, "tab", "set-parent", "id:"+stale, "--top-level").requireFailure(t, cli.CodeConflict)
	detached := runControl(t, "tab", "set-parent", "id:"+child, "--top-level").Data(t)
	assert.Equal(t, "normal", detached["attention_mode"])

	concurrent := runControl(t, "tab", "set-parent", "id:"+concurrentChild, "--top-level").Data(t)
	assert.Equal(t, "muted", concurrent["attention_mode"], "CLI must report Hub-committed attention_mode, not stale pre-commit snapshot")

	worker.mu.Lock()
	defer worker.mu.Unlock()
	require.Len(t, worker.acked, 1, "only the delegated->normal detach should ack Worker attention")
	assert.Equal(t, child, worker.acked[0].GetTab().GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, worker.acked[0].GetTab().GetTabType())
}

func TestTabSetAttentionAndMoveAckWorkerAttentionOnPromotion(t *testing.T) {
	parent := fullTestID("ack-parent")
	child := fullTestID("ack-child")
	movedChild := fullTestID("ack-moved")
	b := newStateBuilder().
		workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		workspace("ws-2", "root-2").leafNode("root-2", "", "m").
		tabOnWorker(parent, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(child, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabOnWorker(movedChild, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	b.tabRecord(child).ParentTabId = parent
	b.tabRecord(child).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED
	b.tabRecord(movedChild).ParentTabId = parent
	b.tabRecord(movedChild).AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED

	hub := &recordingHub{
		layout:             b.st,
		canonicalPlacement: true,
		workers:            workerRows("worker-A"),
		workspaces:         []*leapmuxv1.Workspace{{Id: "ws-1"}, {Id: "ws-2"}},
	}
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		switch cmd := env.GetCommand().GetKind().(type) {
		case *leapmuxv1.LayoutCommand_SetTabAttentionMode:
			b.tabRecord(cmd.SetTabAttentionMode.GetTab().GetTabId()).AttentionMode = cmd.SetTabAttentionMode.GetAttentionMode()
		case *leapmuxv1.LayoutCommand_MoveTab:
			rec := b.tabRecord(cmd.MoveTab.GetTab().GetTabId())
			rec.TileId = cmd.MoveTab.GetTargetTileId()
			rec.ParentTabId = ""
			rec.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL
			assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_UNSPECIFIED, cmd.MoveTab.Insertion)
			return movedResult("n", 0), nil
		}
		return &leapmuxv1.LayoutCommandResult{}, nil
	}

	worker := &ackRecordingWorker{}
	startSpawnIPC(t, hub, worker)

	// Switching NORMAL -> MUTED does not ack.
	runControl(t, "tab", "set-attention", "id:"+parent, "muted").Data(t)
	// Switching MUTED -> NORMAL acks Worker attention.
	runControl(t, "tab", "set-attention", "id:"+child, "normal").Data(t)
	// Moving a DELEGATED child across workspaces acks Worker attention.
	runControl(t, "tab", "move", "id:"+movedChild, "--workspace", "id:ws-2").Data(t)

	worker.mu.Lock()
	defer worker.mu.Unlock()
	var ackedIDs []string
	for _, req := range worker.acked {
		ackedIDs = append(ackedIDs, req.GetTab().GetTabId())
	}
	assert.Equal(t, []string{child, movedChild}, ackedIDs)
}

func TestTabSetAttention(t *testing.T) {
	parent := fullTestID("attn-parent")
	child := fullTestID("attn-child")
	nativeSub := fullTestID("attn-native")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(parent, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(child, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabOnWorker(nativeSub, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	b.tabRecord(child).ParentTabId = parent
	b.tabRecord(nativeSub).NativeRootAgentId = parent

	hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}
	var mu sync.Mutex
	var recorded []*leapmuxv1.SetTabAttentionModeCommand
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		mu.Lock()
		defer mu.Unlock()
		cmd := env.GetCommand().GetSetTabAttentionMode()
		require.NotNil(t, cmd)
		recorded = append(recorded, cmd)
		b.tabRecord(cmd.GetTab().GetTabId()).AttentionMode = cmd.GetAttentionMode()
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	startSpawnIPC(t, hub, nil)

	t.Run("rejects unknown mode before dialing", func(t *testing.T) {
		res := runControl(t, "tab", "set-attention", "id:"+parent, "loud")
		res.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, res.Stderr, "normal, delegated, muted")
	})

	t.Run("rejects missing and extra positional arguments before dialing", func(t *testing.T) {
		before := len(hub.called())
		resMissing := runControl(t, "tab", "set-attention", "id:"+parent)
		resMissing.requireFailure(t, cli.CodeUsage)

		resExtra := runControl(t, "tab", "set-attention", "id:"+parent, "muted", "extra")
		resExtra.requireFailure(t, cli.CodeUsage)

		assert.Len(t, hub.called(), before)
	})

	t.Run("sets muted on top-level tab and delegated on ordinary child tab", func(t *testing.T) {
		muted := runControl(t, "tab", "set-attention", "id:"+parent, "muted").Data(t)
		assert.Equal(t, parent, muted["id"])
		assert.Equal(t, "muted", muted["attention_mode"])

		delegated := runControl(t, "tab", "set-attention", "id:"+child, "delegated").Data(t)
		assert.Equal(t, child, delegated["id"])
		assert.Equal(t, "delegated", delegated["attention_mode"])

		normal := runControl(t, "tab", "set-attention", "id:"+child, "normal").Data(t)
		assert.Equal(t, child, normal["id"])
		assert.Equal(t, "normal", normal["attention_mode"])

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, recorded, 3)
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, recorded[0].GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, recorded[1].GetAttentionMode())
		assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL, recorded[2].GetAttentionMode())
	})

	t.Run("rejects delegated on top-level tab and native subagent", func(t *testing.T) {
		resTop := runControl(t, "tab", "set-attention", "id:"+parent, "delegated")
		resTop.requireFailure(t, cli.CodeConflict)
		assert.Contains(t, resTop.Stderr, "ordinary child tab with a parent")

		resNative := runControl(t, "tab", "set-attention", "id:"+nativeSub, "delegated")
		resNative.requireFailure(t, cli.CodeConflict)
	})

	t.Run("shell completion suggests mode tokens for second arg", func(t *testing.T) {
		tokens, dir := completeTabSetAttentionArgs(nil, cli.ArgSpec{Name: "mode"}, "")
		assert.Equal(t, []string{"normal", "delegated", "muted"}, tokens)
		assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
	})
}

func TestTabSetParentRejectsViewerParents(t *testing.T) {
	child := fullTestID("term-child")
	fileParent := fullTestID("file-parent")
	imageParent := fullTestID("img-parent")
	artifactParent := fullTestID("art-parent")

	state := newStateBuilder().
		workspace("ws-1", "root").
		leafNode("root", "", "n").
		tabOnWorker(child, "root", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabOnWorker(fileParent, "root", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).
		tabOnWorker(imageParent, "root", "worker-A", leapmuxv1.TabType_TAB_TYPE_IMAGE).
		tabOnWorker(artifactParent, "root", "worker-A", leapmuxv1.TabType_TAB_TYPE_ARTIFACT).
		st
	hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A")}
	startSpawnIPC(t, hub, nil)

	for _, viewerID := range []string{fileParent, imageParent, artifactParent} {
		res := runControl(t, "tab", "set-parent", "id:"+child, "id:"+viewerID)
		res.requireFailure(t, cli.CodeConflict)
		assert.Contains(t, res.Stderr, "only agent and terminal tabs can be parents")
	}
}

func TestTabListAttentionRejectsStateConflict(t *testing.T) {
	res := runControl(t, "tab", "list", "--attention", "--state", "idle")
	res.requireFailure(t, cli.CodeUsage)
	assert.Contains(t, res.Stderr, "--attention conflicts with --state")
}

func TestTabAttentionReasonAndTierOrdering(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "request", tabAttentionReason(tabDetail{State: "working"}, []string{"req-1"}, nil))
	assert.Equal(t, "request", tabAttentionReason(tabDetail{
		State: "waiting_for_user",
		Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER},
	}, nil, nil))
	assert.Equal(t, "request", tabAttentionReason(tabDetail{
		State: "idle",
		Agent: &leapmuxv1.AgentInfo{
			ActivityState:          leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
			PendingControlRequests: 1,
		},
	}, nil, nil), "child or post-turn pending control requests must surface even when activity_state is IDLE")
	assert.Equal(t, "error", tabAttentionReason(tabDetail{
		State: "idle",
		Agent: &leapmuxv1.AgentInfo{Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED},
	}, nil, nil))
	assert.Equal(t, "error", tabAttentionReason(tabDetail{
		State:    "startup_failed",
		Terminal: &leapmuxv1.TerminalInfo{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED},
	}, nil, nil))
	assert.Equal(t, "exited", tabAttentionReason(tabDetail{
		State:    "exited",
		Terminal: &leapmuxv1.TerminalInfo{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
	}, nil, nil))
	assert.Equal(t, "", tabAttentionReason(tabDetail{
		State: "idle",
		Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
	}, nil, nil))
	assert.Equal(t, "", tabAttentionReason(tabDetail{
		State: "working",
		Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
	}, nil, nil))

	// Persisted TabAttentionState kinds when unacked (attention_seq > ack_seq).
	assert.Equal(t, "error", tabAttentionReason(tabDetail{State: "idle"}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR,
	}))
	assert.Equal(t, "exited", tabAttentionReason(tabDetail{State: "exited"}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT,
	}))
	assert.Equal(t, "completed", tabAttentionReason(tabDetail{State: "idle"}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED,
	}))
	assert.Equal(t, "activity", tabAttentionReason(tabDetail{State: "ready"}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY,
	}))
	assert.Equal(t, "", tabAttentionReason(tabDetail{State: "idle"}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_UNSPECIFIED,
	}))
	inputAttention := &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT,
	}
	assert.Equal(t, "request", tabAttentionReason(tabDetail{State: "idle"}, []string{"req-1"}, inputAttention))
	assert.Equal(t, "", tabAttentionReason(tabDetail{State: "idle"}, nil, inputAttention), "an answered request needs no attention")

	assert.Equal(t, "", tabAttentionReason(tabDetail{State: "idle"}, []string{"req-1"}, &leapmuxv1.TabAttentionState{
		AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, SnoozedUntilMs: new(int64(1)),
	}), "a snoozed tab does not need the user, also when it waits for an answer")

	// Acked persisted state (attention_seq <= ack_seq) suppresses exited and
	// startup-failed fallback reasons, while live pending requests still win.
	assert.Equal(t, "", tabAttentionReason(tabDetail{
		State:    "exited",
		Terminal: &leapmuxv1.TerminalInfo{Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
	}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 3, AckSeq: 3, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT,
	}), "acked persisted attention must suppress exited terminal fallback")
	assert.Equal(t, "", tabAttentionReason(tabDetail{
		State: "idle",
		Agent: &leapmuxv1.AgentInfo{Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED},
	}, nil, &leapmuxv1.TabAttentionState{
		AttentionSeq: 3, AckSeq: 3, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR,
	}), "acked persisted attention must suppress startup-failed fallback")
	assert.Equal(t, "request", tabAttentionReason(tabDetail{
		State: "waiting_for_user",
		Agent: &leapmuxv1.AgentInfo{ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER},
	}, []string{"req-1"}, &leapmuxv1.TabAttentionState{
		AttentionSeq: 3, AckSeq: 3, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED,
	}), "live pending requests must override acked attention")

	assert.Less(t, attentionTier("request"), attentionTier("error"))
	assert.Less(t, attentionTier("error"), attentionTier("exited"))
	assert.Less(t, attentionTier("exited"), attentionTier("completed"))
	assert.Less(t, attentionTier("completed"), attentionTier("activity"))
	assert.Less(t, attentionTier("activity"), attentionTier(""))
}

type tabAttentionTestWorker struct {
	workerName       string
	agents           []*leapmuxv1.AgentInfo
	terminals        []*leapmuxv1.TerminalInfo
	controlRequests  map[string][]*leapmuxv1.AgentControlRequest
	attentionItems   []*leapmuxv1.TabAttentionState
	listAttentionErr codes.Code

	mu              sync.Mutex
	attentionReqIDs [][]string
}

func (w *tabAttentionTestWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		writeProtoResponse(rw, &leapmuxv1.GetWorkerSystemInfoResponse{Name: w.workerName})
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{Agents: w.agents})
	case leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure:
		var in leapmuxv1.ListControlRequestsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListControlRequestsResponse{Requests: w.controlRequests[in.GetAgentId()]})
	case leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListTerminalsResponse{Terminals: w.terminals})
	case leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure:
		var in leapmuxv1.ListTabAttentionRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		w.attentionReqIDs = append(w.attentionReqIDs, append([]string(nil), in.GetTabIds()...))
		w.mu.Unlock()
		if w.listAttentionErr != codes.OK {
			_ = rw.SendError(int32(w.listAttentionErr), "list tab attention failed")
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListTabAttentionResponse{Items: w.attentionItems})
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func TestTabListAttention_PersistedAttentionAckedSuppressionAndBestEffortDegradation(t *testing.T) {
	t.Run("persisted attention, priority ordering, and acked suppression", func(t *testing.T) {
		agReq := fullTestID("ag-req")
		agDelegatedReq := fullTestID("ag-del-req")
		agMutedReq := fullTestID("ag-mut-req")
		agErr := fullTestID("ag-err")
		agDelegatedErr := fullTestID("ag-del-err")
		agMutedErr := fullTestID("ag-mut-err")
		agComp := fullTestID("ag-comp")
		tmExitUnacked := fullTestID("tm-exit-new")
		tmExitAcked := fullTestID("tm-exit-ack")
		tmActivity := fullTestID("tm-act")

		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmActivity, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agComp, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmExitAcked, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmExitUnacked, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", ParentTabId: agComp, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, Tab: &leapmuxv1.TabIdent{TabId: agDelegatedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, Tab: &leapmuxv1.TabIdent{TabId: agMutedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", ParentTabId: agComp, AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED, Tab: &leapmuxv1.TabIdent{TabId: agDelegatedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, Tab: &leapmuxv1.TabIdent{TabId: agMutedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			},
		}
		worker := &tabAttentionTestWorker{
			workerName: "devbox",
			agents: []*leapmuxv1.AgentInfo{
				{Id: agReq, Title: "Needs Approval", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1},
				{Id: agDelegatedReq, Title: "Delegated Approval", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1},
				{Id: agMutedReq, Title: "Muted Approval", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, PendingControlRequests: 1},
				{Id: agErr, Title: "Errored Agent", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: agDelegatedErr, Title: "Delegated Errored", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: agMutedErr, Title: "Muted Errored", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: agComp, Title: "Finished Turn", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			},
			terminals: []*leapmuxv1.TerminalInfo{
				{TerminalId: tmActivity, Title: "Bell Term", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY},
				{TerminalId: tmExitAcked, Title: "Acked Exit", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
				{TerminalId: tmExitUnacked, Title: "Fresh Exit", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
			},
			controlRequests: map[string][]*leapmuxv1.AgentControlRequest{
				agReq:          {{RequestId: "r-1", ClaimToken: "claim-12345678"}},
				agDelegatedReq: {{RequestId: "r-del", ClaimToken: "claim-del12345"}},
				agMutedReq:     {{RequestId: "r-mut", ClaimToken: "claim-mut12345"}},
			},
			attentionItems: []*leapmuxv1.TabAttentionState{
				// Acked row on agReq must not hide its live pending control request.
				{Tab: &leapmuxv1.TabIdent{TabId: agReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 1, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
				{Tab: &leapmuxv1.TabIdent{TabId: agDelegatedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 1, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT},
				{Tab: &leapmuxv1.TabIdent{TabId: agMutedReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 1, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT},
				{Tab: &leapmuxv1.TabIdent{TabId: agErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 2, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR},
				{Tab: &leapmuxv1.TabIdent{TabId: agDelegatedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 2, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR},
				{Tab: &leapmuxv1.TabIdent{TabId: agMutedErr, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 2, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR},
				{Tab: &leapmuxv1.TabIdent{TabId: agComp, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}, AttentionSeq: 3, AckSeq: 1, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED},
				{Tab: &leapmuxv1.TabIdent{TabId: tmExitUnacked, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, AttentionSeq: 4, AckSeq: 3, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT},
				{Tab: &leapmuxv1.TabIdent{TabId: tmExitAcked, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, AttentionSeq: 5, AckSeq: 5, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT},
				{Tab: &leapmuxv1.TabIdent{TabId: tmActivity, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}, AttentionSeq: 2, AckSeq: 0, Kind: leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY},
			},
		}
		startSpawnIPC(t, hub, worker)

		data := runControl(t, "tab", "list", "--attention").Data(t)
		rawTabs, ok := data["tabs"].([]any)
		require.True(t, ok)
		require.Len(t, rawTabs, 9, "acked exited terminal must be suppressed while delegated and muted tabs remain visible")

		var gotOrder [][3]string
		for _, item := range rawTabs {
			row := item.(map[string]any)
			gotOrder = append(gotOrder, [3]string{row["id"].(string), row["attention_reason"].(string), row["attention_mode"].(string)})
		}
		assert.Equal(t, [][3]string{
			{agReq, "request", "normal"},
			{agDelegatedReq, "request", "delegated"},
			{agMutedReq, "request", "muted"},
			{agErr, "error", "normal"},
			{agDelegatedErr, "error", "delegated"},
			{agMutedErr, "error", "muted"},
			{tmExitUnacked, "exited", "normal"},
			{agComp, "completed", "normal"},
			{tmActivity, "activity", "normal"},
		}, gotOrder)
		assert.Equal(t, []any{cli.ShortID("claim-12345678")}, rawTabs[0].(map[string]any)["pending_requests"])
		assert.Equal(t, []any{cli.ShortID("claim-del12345")}, rawTabs[1].(map[string]any)["pending_requests"])
		assert.Equal(t, []any{cli.ShortID("claim-mut12345")}, rawTabs[2].(map[string]any)["pending_requests"])

		worker.mu.Lock()
		require.Len(t, worker.attentionReqIDs, 1)
		assert.ElementsMatch(t, []string{agReq, agDelegatedReq, agMutedReq, agErr, agDelegatedErr, agMutedErr, agComp, tmActivity, tmExitAcked, tmExitUnacked}, worker.attentionReqIDs[0])
		worker.mu.Unlock()
	})

	t.Run("best-effort degradation when ListTabAttention fails", func(t *testing.T) {
		agReq := fullTestID("ag-req-deg")
		agFailed := fullTestID("ag-fail-deg")
		agIdle := fullTestID("ag-idle-deg")
		tmExited := fullTestID("tm-exit-deg")

		hub := &recordingHub{
			tabs: []*leapmuxv1.WorkspaceTab{
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: tmExited, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agIdle, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agFailed, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
				{WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A", Tab: &leapmuxv1.TabIdent{TabId: agReq, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}},
			},
		}
		worker := &tabAttentionTestWorker{
			workerName:       "devbox",
			listAttentionErr: codes.Unavailable,
			agents: []*leapmuxv1.AgentInfo{
				{Id: agReq, Title: "Waiting", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER},
				{Id: agFailed, Title: "Broken", Status: leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED},
				{Id: agIdle, Title: "Quiet", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			},
			terminals: []*leapmuxv1.TerminalInfo{
				{TerminalId: tmExited, Title: "Exited", Status: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED},
			},
		}
		startSpawnIPC(t, hub, worker)

		data := runControl(t, "tab", "list", "--attention").Data(t)
		rawTabs, ok := data["tabs"].([]any)
		require.True(t, ok)
		require.Len(t, rawTabs, 3)

		var gotOrder [][2]string
		for _, item := range rawTabs {
			row := item.(map[string]any)
			gotOrder = append(gotOrder, [2]string{row["id"].(string), row["attention_reason"].(string)})
		}
		assert.Equal(t, [][2]string{
			{agReq, "request"},
			{agFailed, "error"},
			{tmExited, "exited"},
		}, gotOrder)
	})
}

func TestTabPinUnpin(t *testing.T) {
	tabID := fullTestID("pin-tab")
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "n").
		tabAt(tabID, "root-1", "a", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	hub := &cmdCaptureHub{
		recordingHub: &recordingHub{
			locateTab: &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
				WorkspaceId: "ws-1",
				TileId:      "root-1",
				WorkerId:    "worker-A",
			},
			layout: state,
		},
	}
	startCustomSpawnIPC(t, hub, nil)

	// Human output for pin.
	out := runControlText(t, "tab", "pin", tabID)
	require.Empty(t, out.Stderr)
	assert.Equal(t, "id:     "+tabID+"\npinned: true\n", out.Stdout)
	require.Len(t, hub.submitted, 1)
	require.Len(t, hub.submitted[0], 1)
	pinCmd := hub.submitted[0][0].GetSetTabPinned()
	require.NotNil(t, pinCmd)
	assert.Equal(t, tabID, pinCmd.GetTab().GetTabId())
	assert.True(t, pinCmd.GetPinned())

	// JSON output for pin.
	pinData := runControl(t, "tab", "pin", tabID).Data(t)
	assert.Equal(t, tabID, pinData["id"])
	assert.Equal(t, true, pinData["pinned"])

	// JSON output for unpin.
	unpinData := runControl(t, "tab", "unpin", tabID).Data(t)
	assert.Equal(t, tabID, unpinData["id"])
	assert.Equal(t, false, unpinData["pinned"])
	require.Len(t, hub.submitted, 3)
	unpinCmd := hub.submitted[2][0].GetSetTabPinned()
	require.NotNil(t, unpinCmd)
	assert.Equal(t, tabID, unpinCmd.GetTab().GetTabId())
	assert.False(t, unpinCmd.GetPinned())

	// Human output for unpin.
	unpinText := runControlText(t, "tab", "unpin", tabID)
	require.Empty(t, unpinText.Stderr)
	assert.Equal(t, "id:     "+tabID+"\npinned: false\n", unpinText.Stdout)

	quiet := runControlText(t, "tab", "pin", tabID, "-q")
	assert.Equal(t, tabID+"\n", quiet.Stdout)

	// The Hub finds a tab that another client closes before the CLI reads the layout.
	submitted := len(hub.submitted)
	state.Tabs = nil
	failure := runControl(t, "tab", "pin", "id:"+tabID).requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "no such tab: "+tabID, failure.Message)
	assert.Len(t, hub.submitted, submitted)
}

// The Hub orders the tabs: pinned first on each tile, then by position. The CLI
// must keep that order, which neither the position nor the ID gives alone.
func TestTabListKeepsTheHubOrder(t *testing.T) {
	unpinnedID := fullTestID("ord-unpin")
	pinnedID := fullTestID("ord-pin")
	hub := &recordingHub{
		tabs: []*leapmuxv1.WorkspaceTab{
			{
				WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A",
				Position: "z", Pinned: true,
				Tab: &leapmuxv1.TabIdent{TabId: pinnedID, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
			{
				WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A",
				Position: "a", Pinned: false,
				Tab: &leapmuxv1.TabIdent{TabId: unpinnedID, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			},
		},
		locateTab: &leapmuxv1.WorkspaceTab{
			WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: "worker-A",
			Position: "z", Pinned: true,
			Tab: &leapmuxv1.TabIdent{TabId: pinnedID, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		},
	}
	startSpawnIPC(t, hub, nil)

	listData := runControl(t, "tab", "list").Data(t)
	rawTabs, ok := listData["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, rawTabs, 2)
	first := rawTabs[0].(map[string]any)
	second := rawTabs[1].(map[string]any)
	assert.Equal(t, pinnedID, first["id"])
	assert.Equal(t, true, first["pinned"])
	assert.Equal(t, unpinnedID, second["id"])
	assert.Equal(t, false, second["pinned"])

	getData := runControl(t, "tab", "get", pinnedID).Data(t)
	assert.Equal(t, pinnedID, getData["id"])
	assert.Equal(t, true, getData["pinned"])
}

func TestTabMove_MixedPinBorders(t *testing.T) {
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	p1, p2 := fullTestID("pinned-first"), fullTestID("pinned-last")
	u1, u2 := fullTestID("ordinary-first"), fullTestID("ordinary-last")
	for _, tc := range []struct {
		source, flag, anchor string
		accept               bool
	}{
		{p1, "--before", u1, true},
		{p1, "--before", u2, false},
		{p1, "--after", u1, false},
		{p1, "--after", u2, false},
		{u2, "--after", p2, true},
		{u2, "--after", p1, false},
		{u2, "--before", p2, false},
		{u2, "--before", p1, false},
	} {
		t.Run(strings.TrimRight(tc.source, "0")+tc.flag+"-"+strings.TrimRight(tc.anchor, "0"), func(t *testing.T) {
			f := newTabCloseLayoutFixture(t)
			worker := storetest.SeedWorker(t, f.store, f.owner.String()).ID
			for _, tabID := range []string{p1, p2, u1, u2} {
				f.publish(t, tabID, worker, "", agent)
			}
			f.commit(t, cmdSetTabPinned(agent, p1, true), cmdSetTabPinned(agent, p2, true),
				cmdSplitTile(f.rootNodeID, leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, "left", "right", nil),
				&leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{
					Tab:               &leapmuxv1.TabIdent{TabId: tc.anchor, TabType: agent},
					SourceWorkspaceId: f.workspaceID, SourceTileId: "left",
					TargetWorkspaceId: f.workspaceID, TargetTileId: "right",
				}}},
			)
			before := indexLayoutSnapshot(f.snapshot(t)).Tabs
			require.Equal(t, "right", before[tc.anchor].TileId)
			require.Equal(t, "left", before[tc.source].TileId)
			hub, submitted := f.engineHub(t, worker)
			startSpawnIPC(t, hub, &ackRecordingWorker{})
			out := runControl(t, "tab", "move", "id:"+tc.source, tc.flag, "id:"+tc.anchor)
			require.Len(t, *submitted, 1)
			after := indexLayoutSnapshot(f.snapshot(t)).Tabs
			if !tc.accept {
				out.requireFailure(t, cli.CodeConflict)
				for id, tab := range before {
					assert.True(t, proto.Equal(tab, after[id]), id)
				}
				return
			}
			data := out.Data(t)
			moved := after[tc.source]
			assert.Equal(t, "left", moved.TileId)
			assert.Equal(t, before[tc.source].Pinned, moved.Pinned)
			assert.Equal(t, moved.Position, data["position"])
			if moved.Pinned {
				assert.Greater(t, moved.Position, after[p2].Position)
			} else {
				assert.Less(t, moved.Position, after[u1].Position)
			}
		})
	}
}

func TestTabMove_RefusesMalformedRank(t *testing.T) {
	tab := fullTestID("malformed-rank")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tab, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}
	hub.onExecuteCommand = func(*leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		return movedResult("invalid!", 0), nil
	}
	startSpawnIPC(t, hub, &ackRecordingWorker{})
	output := runControl(t, "tab", "move", "id:"+tab, "--last")
	assert.NotContains(t, output.Stdout, "invalid!")
	output.requireFailure(t, cli.CodeConflict)
}

func TestTabMove_ReplayedPlacement(t *testing.T) {
	f := newTabCloseLayoutFixture(t)
	worker := storetest.SeedWorker(t, f.store, f.owner.String()).ID
	parent, child := fullTestID("parent"), fullTestID("child")
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	f.publish(t, parent, worker, "", agent)
	f.publish(t, child, worker, parent, agent)
	target := f.addWorkspace(t, "other")
	hub, _ := f.engineHub(t, worker)
	client, requests := newLayoutSubmitTestClientWithResponder(t, func(req *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
		result, err := hub.onExecuteCommand(req.Commands[0])
		return &leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{result}}, err
	})
	call := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{ClientID: "test-cli:layout"}}
	move := &leapmuxv1.MoveTabCommand{
		Tab:               &leapmuxv1.TabIdent{TabType: agent, TabId: child},
		SourceWorkspaceId: f.workspaceID, SourceTileId: f.rootNodeID,
		TargetWorkspaceId: target, TargetTileId: "other", ClearSeparatedParents: true,
	}
	results, err := call.placementReceipts([]*leapmuxv1.LayoutCommand{{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: move}}})
	require.NoError(t, err)
	first := results[0].GetCommitted()
	require.NotNil(t, first)
	assert.Equal(t, uint32(1), first.DetachedLinkCount)
	require.NotEmpty(t, first.MovedTabPosition)

	// The second move changes the rank and the workspace. Replaying the
	// original key must return the original placement without moving again.
	back := proto.CloneOf(move)
	back.SourceWorkspaceId, back.SourceTileId = target, "other"
	back.TargetWorkspaceId, back.TargetTileId = f.workspaceID, f.rootNodeID
	f.commit(t, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: back}})
	before := f.snapshot(t)
	require.NotEqual(t, first.MovedTabPosition, indexLayoutSnapshot(before).Tabs[child].Position)
	replay, err := call.executeEnvelopes((<-requests).Commands)
	require.NoError(t, err)
	assert.True(t, proto.Equal(results[0], replay.Results[0]))
	assert.True(t, proto.Equal(before, f.snapshot(t)))
}

func TestTabMove_Receipt(t *testing.T) {
	for _, scenario := range []string{"missing", "no outcome", "empty rank", "wrong key", "wrong sequence", "rejected", "committed"} {
		t.Run(scenario, func(t *testing.T) {
			client, requests := newLayoutSubmitTestClientWithResponder(t, func(req *leapmuxv1.ExecuteLayoutCommandsRequest) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
				env := req.Commands[0]
				result := movedResult("s", 3)
				result.ClientSeq, result.IdempotencyKey = env.ClientSeq, env.IdempotencyKey
				switch scenario {
				case "missing":
					return &leapmuxv1.ExecuteLayoutCommandsResponse{}, nil
				case "no outcome":
					result.Outcome = nil
				case "empty rank":
					result.GetCommitted().MovedTabPosition = ""
				case "wrong key":
					result.IdempotencyKey = "wrong"
				case "wrong sequence":
					result.ClientSeq++
				case "rejected":
					result.Outcome = &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{Message: "refused"}}
				}
				return &leapmuxv1.ExecuteLayoutCommandsResponse{Rev: 3, Results: []*leapmuxv1.LayoutCommandResult{result}}, nil
			})
			call := &layoutCall{ctx: t.Context(), c: client, bs: &LayoutBootstrap{ClientID: "test:layout"}}
			results, err := call.placementReceipts([]*leapmuxv1.LayoutCommand{{Kind: &leapmuxv1.LayoutCommand_MoveTab{MoveTab: &leapmuxv1.MoveTabCommand{TargetTileId: "target"}}}})
			require.Len(t, requests, 1)
			switch scenario {
			case "committed":
				require.NoError(t, err)
				assert.Equal(t, "s", results[0].GetCommitted().MovedTabPosition)
				assert.Equal(t, uint32(3), results[0].GetCommitted().DetachedLinkCount)
			case "rejected":
				require.NoError(t, err)
				assert.ErrorContains(t, layoutCommandError(results[0]), "refused")
			default:
				require.Error(t, err)
				assert.Empty(t, results)
			}
		})
	}
}
