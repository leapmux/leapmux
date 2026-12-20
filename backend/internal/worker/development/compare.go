package development

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fsnotify/fsnotify"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"google.golang.org/protobuf/proto"
)

type mergeInput struct {
	checkout *pb.CheckoutChanges
	tip      string
}

type comparison struct {
	gitSpace
	result *pb.CompareWorktreesResponse
	inputs []mergeInput
}

func selectEntries(entries []gitutil.WorktreeEntry, selectors []string) ([]gitutil.WorktreeEntry, error) {
	if len(selectors) == 0 {
		return slices.DeleteFunc(entries, func(e gitutil.WorktreeEntry) bool { return e.Bare }), nil
	}
	var out []gitutil.WorktreeEntry
	seen := map[string]bool{}
	for _, selector := range selectors {
		name, branch := strings.CutPrefix(selector, "branch:")
		if !branch {
			name = strings.TrimPrefix(name, "path:")
			if !filepath.IsAbs(name) {
				return nil, fmt.Errorf("expected an absolute checkout path or branch selector, got %q", selector)
			}
			name = pathutil.Canonicalize(name)
		}
		var found []gitutil.WorktreeEntry
		for _, e := range entries {
			if !e.Bare && name != "" && ((branch && e.Branch == name) || (!branch && pathutil.SamePath(e.Path, name))) {
				found = append(found, e)
			}
		}
		if len(found) != 1 {
			return nil, fmt.Errorf("selector %q matched %d worktrees, select one checkout by absolute path", selector, len(found))
		}
		if seen[found[0].Path] {
			return nil, errors.New("duplicate checkout")
		}
		seen[found[0].Path] = true
		out = append(out, found[0])
	}
	return out, nil
}

type expectedWorktreeBranchesKey struct{}

// WithExpectedWorktreeBranches carries the branch identities validated during
// Worker selection alongside their exact paths for capture and revalidation.
func WithExpectedWorktreeBranches(ctx context.Context, branches map[string]string) context.Context {
	return context.WithValue(ctx, expectedWorktreeBranchesKey{}, branches)
}

func inspect(ctx context.Context, tmp string, in *pb.WorktreeInputs, pin string, strict bool) (*comparison, error) {
	if in == nil || !filepath.IsAbs(in.Dir) {
		return nil, errors.New("an absolute repository directory is required")
	}
	common, err := gitutil.QueryCommonGitDir(ctx, in.Dir)
	if err != nil {
		return nil, err
	}
	if strings.ContainsRune(common, os.PathListSeparator) {
		return nil, errors.New("unsupported object store path")
	}
	entries, err := (gitutil.Repository{GitDir: common}).Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	entries, err = selectEntries(entries, in.Selectors)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("no matching worktrees")
	}
	g := gitSpace{dir: tmp, normalizeText: !in.Working}
	format, err := g.git(ctx, nil, "--git-dir="+common, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	g.format = format
	g.objects = filepath.Join(common, "objects")
	if err = g.init(ctx); err != nil {
		return nil, err
	}
	ref, rev := in.Base, in.Base
	if ref == "" {
		ref, rev = "origin/HEAD", "refs/remotes/origin/HEAD"
	}
	observed, err := g.git(ctx, nil, "-C", in.Dir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		if pin == "" {
			locals, listErr := g.git(ctx, nil, "--git-dir="+common, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags")
			if listErr != nil {
				return nil, listErr
			}
			if locals == "" {
				return nil, fmt.Errorf("cannot resolve %q, specify --base with a commit ID", ref)
			}
			choices := strings.ReplaceAll(strings.ToValidUTF8(locals, "�"), "\n", ", ")
			return nil, fmt.Errorf("cannot resolve %q, specify --base. Local refs: %s", ref, choices)
		}
		observed = ""
	}
	if pin == "" {
		pin = observed
	}
	if _, err = hex.DecodeString(pin); err != nil || len(pin) != 40 && len(pin) != 64 {
		return nil, errors.New("invalid pinned commit")
	}
	result := &pb.CompareWorktreesResponse{Base: pin, BaseRef: ref, ObservedBase: observed}
	cmp := &comparison{gitSpace: g, result: result}
	include := map[string]int{}
	for _, p := range in.IncludeUntracked {
		if !filepath.IsLocal(p) || strings.ContainsAny(p, "*?[") {
			return nil, fmt.Errorf("expected a literal repository path, got %q", p)
		}
		include[p] = 0
	}
	expectedBranches, _ := ctx.Value(expectedWorktreeBranchesKey{}).(map[string]string)
	captures := make([]capturedCheckout, len(entries))
	failures := make([]error, len(entries))
	for i, entry := range entries {
		if !utf8.ValidString(entry.Path) || !utf8.ValidString(entry.Branch) {
			failures[i] = errors.New("worktree path or branch is not UTF-8")
			continue
		}
		if len(expectedBranches) > 0 {
			if branch, ok := expectedBranches[pathutil.Canonicalize(entry.Path)]; ok && entry.Branch != branch {
				failures[i] = errors.New("checkout branch changed after selection")
				continue
			}
		}
		captures[i], failures[i] = g.capture(ctx, entry, common, include, in.Committed)
	}
	for i, entry := range entries {
		var row *pb.CheckoutChanges
		err := failures[i]
		if err == nil {
			current, captureErr := g.capture(ctx, entry, common, include, in.Committed)
			switch {
			case captureErr != nil:
				err = fmt.Errorf("checkout changed during capture: %w", captureErr)
			case !captures[i].equal(current):
				err = errors.New("checkout changed during capture")
			default:
				row, err = g.checkoutChanges(ctx, entry, pin, captures[i], include)
			}
		}
		if err != nil {
			if strict || ctx.Err() != nil {
				return nil, fmt.Errorf("inspect %q: %w", entry.Path, err)
			}
			row = &pb.CheckoutChanges{
				Path: strings.ToValidUTF8(entry.Path, "�"), Branch: strings.ToValidUTF8(entry.Branch, "�"),
				Error: strings.ToValidUTF8(err.Error(), "�"),
			}
		}

		tip := row.Head
		if !in.Committed && row.Error == "" && (len(row.Staged)+len(row.Unstaged)+len(include) > 0) {
			tip, err = g.commit(ctx, row.Tree, row.Head)
			if err != nil {
				return nil, err
			}
		}
		cmp.inputs = append(cmp.inputs, mergeInput{row, tip})
	}
	for _, input := range cmp.inputs {
		result.Checkouts = append(result.Checkouts, input.checkout)
	}
	for p, count := range include {
		if count != 1 {
			return nil, fmt.Errorf("%q matches %d untracked files, expected exactly one", p, count)
		}
	}
	return cmp, nil
}

func (c *comparison) policyRevision(ctx context.Context, dir string) (string, error) {
	policy, err := c.readMergePolicy(ctx, dir)
	if err != nil {
		return "", err
	}
	c.mergePolicy = policy
	hash := fnv.New64a()
	_, _ = fmt.Fprintf(hash, "%q %q %q %q %t", c.sourceAttributes, policy.options, policy.defaultDriver, policy.externalDrivers, policy.renormalize)
	return fmt.Sprintf("%x", hash.Sum64()), nil
}

func (c *comparison) pairs(ctx context.Context) error {
	for i, input := range c.inputs {
		a := input.tip
		first := ""
		if a != "" {
			var verdict *pb.MergeCheck
			var err error
			first, verdict, err = c.merge(ctx, c.result.Base, a)
			if err != nil {
				return err
			}
			if first == "" || len(c.inputs) == 1 {
				verdict.Sources = []string{input.checkout.Path}
				c.result.Merges = append(c.result.Merges, verdict)
			}
		}
		for j := i + 1; j < len(c.inputs); j++ {
			verdict := &pb.MergeCheck{State: "unknown"}
			if first != "" && c.inputs[j].tip != "" {
				var err error
				_, verdict, err = c.merge(ctx, first, c.inputs[j].tip)
				if err != nil {
					return err
				}
			}
			verdict.Sources = []string{input.checkout.Path, c.inputs[j].checkout.Path}
			c.result.Merges = append(c.result.Merges, verdict)
		}
	}
	return nil
}

func (m *Manager) CompareWorktrees(ctx context.Context, _ channel.Caller, r *pb.CompareWorktreesRequest, budget int64) (*pb.CompareWorktreesResponse, error) {
	deadline := m.clock.Now().Add(12 * time.Second)
	for {
		dir, err := os.MkdirTemp("", "leapmux-compare-*")
		if err != nil {
			return nil, err
		}
		heartbeat := !m.clock.Now().Before(deadline)
		res, err := compare(ctx, dir, r, budget, heartbeat)
		if removeErr := os.RemoveAll(dir); err != nil || removeErr != nil {
			return nil, errors.Join(err, removeErr)
		}
		if res.Revision != r.Previous || heartbeat {
			return res, nil
		}
		if err := m.waitForCheckoutChanges(ctx, res, deadline); err != nil {
			return nil, err
		}
	}
}

// Directory events wake an idle observer early. Always recapture at the
// heartbeat because nested paths and Git metadata may not emit a root event.
func (m *Manager) waitForCheckoutChanges(ctx context.Context, res *pb.CompareWorktreesResponse, deadline time.Time) error {
	var changes <-chan fsnotify.Event
	var failures <-chan error
	delay := deadline.Sub(m.clock.Now())
	watcher, err := fsnotify.NewWatcher()
	if err == nil {
		defer func() { _ = watcher.Close() }()
		for _, row := range res.Checkouts {
			if row.Error != "" {
				continue
			}
			if err = watcher.Add(row.Path); err != nil {
				break
			}
		}
		changes, failures = watcher.Events, watcher.Errors
	}
	if err != nil {
		delay = min(delay, 2*time.Second)
	}
	timer := m.clock.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return context.Canceled
	case <-timer.C:
	case err := <-failures:
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		// A watch overflow requires a fresh comparison, just like a change.
	case <-changes:
	}
	return nil
}

// Revisions describe the captured inputs before the merge. A changed live
// view returns pending once, then the next call computes its new verdict.
func compare(ctx context.Context, dir string, r *pb.CompareWorktreesRequest, budget int64, heartbeat bool) (*pb.CompareWorktreesResponse, error) {
	cmp, err := inspect(ctx, dir, r.Inputs, r.PinnedBase, false)
	if err != nil {
		return nil, err
	}
	res := cmp.result
	if len(r.Paths) == 0 && int64(proto.Size(res))+64 > budget {
		return nil, fmt.Errorf("%w: comparison exceeds channel budget, select fewer checkouts", ErrRefused)
	}
	b, err := proto.Marshal(res)
	if err != nil {
		return nil, err
	}
	hash := fnv.New64a()
	_, _ = hash.Write(b)
	if r.CheckMerge {
		revision, err := cmp.policyRevision(ctx, r.Inputs.Dir)
		if err != nil {
			return nil, err
		}
		_, _ = hash.Write([]byte(revision))
	}
	res.Revision = fmt.Sprintf("%x", hash.Sum64())
	pending := "pending:" + res.Revision
	if r.CheckMerge {
		switch {
		case r.Previous == "" || r.Previous == pending || r.Previous == res.Revision && heartbeat:
			if err := cmp.pairs(ctx); err != nil {
				return nil, err
			}
		case r.Previous != res.Revision:
			res.Revision = pending
			res.Merges = []*pb.MergeCheck{{State: "pending"}}
		}
	}
	if len(r.Paths) == 0 && int64(proto.Size(res))+64 > budget {
		return nil, fmt.Errorf("%w: comparison exceeds channel budget, select fewer checkouts", ErrRefused)
	}
	return res, nil
}
