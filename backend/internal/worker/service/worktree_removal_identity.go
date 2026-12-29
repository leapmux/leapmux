package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/util/id"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// Git removes its per-worktree administrative directory with the worktree.
// Its path and .git link can be reused, so a saved random marker distinguishes
// the original registration from a replacement at the same filesystem path.
type worktreeRemovalIdentity struct {
	GitDir     string
	MarkerName string
	Token      string
	// Selection ties the marker to the originally selected checkout even if
	// an external Git operation replaces it while the marker is written.
	Selection *selectedWorktreeIdentity `json:",omitempty"`
}

func openRemovalWorktree(ctx context.Context, wt db.Worktree) (*gitPathInfo, *markerDirectory, error) {
	info, err := queryGitPathInfo(ctx, wt.WorktreePath)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsWorktree || wt.WorktreePath != info.TopLevel || wt.RepoGitDir != info.CommonDir {
		return nil, nil, errors.New("the removal target is no longer the tracked linked worktree")
	}
	paths := checkoutPaths{Path: info.TopLevel, CommonDir: info.CommonDir, GitDir: info.GitDir}
	admin, err := paths.openAdmin()
	if err != nil {
		return nil, nil, errors.Join(errSelectedWorktreeChanged, err)
	}
	return info, admin, nil
}

const removalMarkerPrefix = "removal-"

func newRemovalMarkerName(wt db.Worktree, key ownedTabKey) string {
	digest := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s\x00%s", wt.ID, key.tabType, key.tabID, key.userID))
	return removalMarkerPrefix + hex.EncodeToString(digest[:]) + "-" + id.Generate()
}

func validateRemovalIdentity(identity *worktreeRemovalIdentity) error {
	if identity == nil || !validAbsolutePath(identity.GitDir) || filepath.Base(filepath.Dir(identity.GitDir)) != "worktrees" || !markerComponent(filepath.Base(identity.GitDir)) || !id.IsGenerated(identity.Token) {
		return errInvalidMarker
	}
	rest, ok := strings.CutPrefix(identity.MarkerName, removalMarkerPrefix)
	digest, suffix, split := strings.Cut(rest, "-")
	if !ok || !split || len(digest) != sha256.Size*2 || strings.ToLower(digest) != digest || !id.IsGenerated(suffix) {
		return errInvalidMarker
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return errInvalidMarker
	}
	if s := identity.Selection; s != nil && (!s.paths().valid() || s.GitDir != identity.GitDir || !id.IsGenerated(s.RegistrationToken) || s.RegistrationToken == identity.Token) {
		return errInvalidMarker
	}
	return nil
}

// The caller holds the repository index lock.
func (svc *Service) captureWorktreeRemovalIdentityLocked(ctx context.Context, wt db.Worktree, key ownedTabKey, selection *selectedWorktreeIdentity) (*worktreeRemovalIdentity, error) {
	if selection != nil && (selection.Path != wt.WorktreePath || selection.CommonDir != wt.RepoGitDir) {
		return nil, errSelectedWorktreeChanged
	}
	info, admin, err := openRemovalWorktree(ctx, wt)
	if err != nil {
		return nil, err
	}
	defer admin.close()
	if selection != nil {
		if err := selection.verify(info, true); err != nil {
			return nil, err
		}
	}
	identity := &worktreeRemovalIdentity{GitDir: info.GitDir, MarkerName: newRemovalMarkerName(wt, key), Token: id.Generate(), Selection: selection}
	if _, err := publishWorktreeMarker(admin, identity.MarkerName, identity.Token, false); err != nil {
		return nil, err
	}
	if _, err := readVerifiedRemovalWorktree(ctx, wt, identity); err != nil {
		return nil, errors.Join(err, releaseWorktreeRemovalIdentity(identity))
	}
	return identity, nil
}

// A saved operation can outlive its checkout. Cleanup requires only the
// administrative path and the exact operation marker.
func releaseWorktreeRemovalIdentity(identity *worktreeRemovalIdentity) error {
	return releaseRemovalIdentity(identity, (*markerDirectory).sync)
}

func releaseRemovalIdentity(identity *worktreeRemovalIdentity, syncDirectory func(*markerDirectory) error) error {
	if identity == nil {
		return nil
	}
	if err := validateRemovalIdentity(identity); err != nil {
		return err
	}
	admin, err := openWorktreeAdmin(filepath.Dir(filepath.Dir(identity.GitDir)), identity.GitDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer admin.close()
	markers, err := openWorktreeMarkers(admin)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer markers.close()
	err = markers.removeMarker(identity.MarkerName, identity.Token)
	if errors.Is(err, errInvalidMarker) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A prior unlink may have succeeded without completing its barrier.
	return syncDirectory(markers)
}

func releaseRemovalIdentityBestEffort(identity *worktreeRemovalIdentity) {
	if err := releaseWorktreeRemovalIdentity(identity); err != nil {
		slog.Warn("release the worktree removal marker failed", "error", err)
	}
}

func readVerifiedRemovalWorktree(ctx context.Context, wt db.Worktree, identity *worktreeRemovalIdentity) (*gitPathInfo, error) {
	return readVerifiedRemovalWorktreeWithMarkers(ctx, wt, identity, openWorktreeMarkers)
}

func readVerifiedRemovalWorktreeWithMarkers(ctx context.Context, wt db.Worktree, identity *worktreeRemovalIdentity, openMarkers func(*markerDirectory) (*markerDirectory, error)) (*gitPathInfo, error) {
	if err := validateRemovalIdentity(identity); err != nil {
		return nil, err
	}
	info, admin, err := openRemovalWorktree(ctx, wt)
	if err != nil {
		return nil, err
	}
	defer admin.close()
	paths := checkoutPaths{Path: info.TopLevel, CommonDir: info.CommonDir, GitDir: info.GitDir}
	if identity.Selection != nil && identity.Selection.paths() != paths {
		return nil, errSelectedWorktreeChanged
	}
	if info.GitDir != identity.GitDir {
		return nil, errors.New("the worktree administrative directory changed before removal")
	}
	markers, err := openMarkers(admin)
	if err != nil {
		return nil, err
	}
	defer markers.close()
	if selection := identity.Selection; selection != nil {
		registration, err := readDirectoryMarker(markers, worktreeRegistrationMarker)
		if err := checkRegistrationToken(selection.RegistrationToken, registration, err); err != nil {
			return nil, err
		}
	}
	token, err := readDirectoryMarker(markers, identity.MarkerName)
	if err != nil {
		return nil, fmt.Errorf("validate the original worktree removal marker: %w", err)
	}
	if token != identity.Token {
		return nil, errors.New("the worktree removal marker changed")
	}
	if err := markers.verify(); err != nil {
		return nil, errors.Join(errSelectedWorktreeChanged, err)
	}
	return info, nil
}
