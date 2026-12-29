package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// TabPayloadStore keeps the private display data for FILE, IMAGE, and ARTIFACT
// tabs under (user_id, tab_id). Clients receive the payload through
// WatchWorkerPrivateEvents or GetTabPayload on the Worker E2EE channel.
//
// FILE payloads derive a worktree directory. IMAGE and ARTIFACT use the same
// payload storage without pinning any directory or worktree; ARTIFACT keeps
// its saved revision through a separate reference.
type TabPayloadStore struct {
	q         *db.Queries
	events    *PrivateEventsBus
	lifecycle *WorktreeLifecycle
}

// NewTabPayloadStore returns a store bound to the worker's DB queries and the
// bus where snapshot/live events get published.
func NewTabPayloadStore(q *db.Queries, events *PrivateEventsBus, lifecycle *WorktreeLifecycle) *TabPayloadStore {
	if lifecycle == nil {
		panic("NewTabPayloadStore requires a shared worktree lifecycle")
	}
	return &TabPayloadStore{q: q, events: events, lifecycle: lifecycle}
}

// Register persists a (user_id, tab_id, tab_type, payload, working_dir) row and
// broadcasts TabPayloadRegistered on the owner's private-event stream.
//
// Every error a bad request produces wraps ErrInvalidTabPayload; a marshal or a
// database failure does not. The two are separate answers on the wire, and only
// the second is worth a retry.
func (s *TabPayloadStore) Register(ctx context.Context, p RegisterTabPayloadParams) error {
	owner, ok := userid.New(p.UserID)
	if !ok || p.TabID == "" || p.Payload == nil {
		return fmt.Errorf("register tab payload: required field empty: %w", ErrInvalidTabPayload)
	}
	tabType, err := tabPayloadType(p.Payload)
	if err != nil {
		return fmt.Errorf("register tab payload: %w: %w", ErrInvalidTabPayload, err)
	}
	if tabcreation.IsArtifactViewerTabType(tabType) {
		return fmt.Errorf("artifact viewers require transactional creation: %w", ErrInvalidTabPayload)
	}
	stored := proto.Clone(p.Payload).(*leapmuxv1.TabPayload)
	if browserPayload := stored.GetBrowser(); browserPayload != nil {
		browserPayload.Revision = 1
	}
	workingDir, err := resolveTabPayloadWorkingDir(stored)
	if err != nil {
		return fmt.Errorf("register tab payload: %w: %w", ErrInvalidTabPayload, err)
	}
	stored.WorkingDir = workingDir
	sqlWorkingDir := workingDir
	if !tabcreation.TabTypeParticipatesInGit(tabType) {
		sqlWorkingDir = ""
	} else {
		release, err := s.lifecycle.admit(workingDir, tabPayloadLinkDir(stored))
		if err != nil {
			return fmt.Errorf("register tab payload: %w", err)
		}
		defer release()
	}
	blob, err := proto.Marshal(stored)
	if err != nil {
		return fmt.Errorf("marshal tab payload: %w", err)
	}
	if s.events != nil {
		unlock := s.events.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, p.TabID)
		defer unlock()
	}
	if err := s.q.UpsertWorkerTabPayload(ctx, db.UpsertWorkerTabPayloadParams{
		UserID:               owner.String(),
		TabID:                p.TabID,
		TabType:              int64(tabType),
		Payload:              blob,
		WorkingDir:           sqlWorkingDir,
		ArtifactTabType:      int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT),
		ArtifactGroupTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
	}); err != nil {
		return fmt.Errorf("upsert worker_tab_payload: %w", err)
	}
	actual, err := s.TabTypeOf(ctx, owner.String(), p.TabID)
	if err != nil {
		return err
	}
	if tabcreation.IsArtifactViewerTabType(actual) {
		return fmt.Errorf("the tab ID belongs to an artifact viewer: %w", ErrInvalidTabPayload)
	}
	// Link the tab to its worktree (if any) BEFORE publishing the
	// TabPayloadRegistered event: consumers that react to the event
	// (orphan reconciler, sibling close paths calling CountWorktreeTabs)
	// would otherwise race the link insert and observe a temporarily-
	// unlinked tab. CountWorktreeTabs underreports by one, the last-tab
	// close path decides "no siblings remain", and `git worktree remove`
	// runs while this tab is still open — the editor then ENOENTs on a dir
	// that was just rm-rf'd. Mirror the agent/terminal worktree-linkage
	// path: probe the directory once via `git rev-parse`, then exact-match
	// the canonical top-level against the tracked worktrees. Best-effort: a
	// dir outside any tracked worktree leaves the tab unbound, matching
	// today's behavior for non-worktree files.
	if tabcreation.TabTypeParticipatesInGit(tabType) {
		s.linkTabToWorktree(ctx, owner.String(), tabPayloadLinkDir(stored), tabType, p.TabID)
	}
	s.publishRegistered(owner, p.TabID, stored)
	return nil
}

// publishRegistered uses the store's configured bus after persistence commits.
//
// A failure to read the details of an artifact viewer does not hold back the
// event, because a client opens the tab from the payload alone. The next
// bootstrap reads the details again.
func (s *TabPayloadStore) publishRegistered(owner userid.UserID, tabID string, payload *leapmuxv1.TabPayload) {
	if s.events == nil {
		return
	}
	details, err := s.viewerDetails(bgCtx(), owner, payload)
	if err != nil {
		slog.Warn("tab payload: read the artifact details of an event", "tab_id", tabID, "error", err)
	}
	s.events.PublishTabPayloadRegistered(owner, tabID, payload, details.artifact(payload), details.group(payload))
}

// tabViewerDetails labels the artifact viewer tabs among some payloads.
type tabViewerDetails struct {
	artifacts map[string]*leapmuxv1.ArtifactTabDetails
	groups    map[string]*leapmuxv1.ArtifactGroupTabDetails
}

// artifact returns the details of an ARTIFACT payload, and nil for every other one.
func (d tabViewerDetails) artifact(payload *leapmuxv1.TabPayload) *leapmuxv1.ArtifactTabDetails {
	return d.artifacts[artifactRevisionID(payload)]
}

// group returns the details of an ARTIFACT_GROUP payload, and nil for every other
// one.
func (d tabViewerDetails) group(payload *leapmuxv1.TabPayload) *leapmuxv1.ArtifactGroupTabDetails {
	return d.groups[payload.GetArtifactGroup().GetRef().GetGroupId()]
}

func (s *TabPayloadStore) viewerDetails(ctx context.Context, owner userid.UserID, payloads ...*leapmuxv1.TabPayload) (tabViewerDetails, error) {
	artifacts, artifactErr := s.artifactDetails(ctx, owner, payloads...)
	groups, groupErr := s.artifactGroupDetails(ctx, owner, payloads...)
	return tabViewerDetails{artifacts: artifacts, groups: groups}, errors.Join(artifactErr, groupErr)
}

// artifactGroupDetails reads what labels the ARTIFACT_GROUP tabs among payloads,
// keyed by group ID. It sends no query when none of them is such a payload.
func (s *TabPayloadStore) artifactGroupDetails(ctx context.Context, owner userid.UserID, payloads ...*leapmuxv1.TabPayload) (map[string]*leapmuxv1.ArtifactGroupTabDetails, error) {
	groupIDs := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		groupIDs = append(groupIDs, payload.GetArtifactGroup().GetRef().GetGroupId())
	}
	groupIDs = deduplicateNonEmpty(groupIDs)
	if len(groupIDs) == 0 {
		return nil, nil
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	rows, err := s.q.ListArtifactGroupLabels(ctx, db.ListArtifactGroupLabelsParams{OwnerUserID: ownerID, GroupIds: groupIDs})
	if err != nil {
		return nil, fmt.Errorf("list the labels of artifact groups: %w", err)
	}
	origins, err := batchArtifactGroupOrigins(ctx, s.q, owner, groupIDs, "", true)
	if err != nil {
		return nil, fmt.Errorf("list the origins of artifact groups: %w", err)
	}
	details := make(map[string]*leapmuxv1.ArtifactGroupTabDetails, len(rows))
	for _, row := range rows {
		details[row.ID] = &leapmuxv1.ArtifactGroupTabDetails{
			Title: row.Title, ItemCount: uint32(row.ItemCount), SubgroupCount: uint32(row.SubgroupCount),
			OriginAgentId: origins[row.ID].GetAgentId(),
		}
	}
	return details, nil
}

// artifactRevisionID is the revision that an ARTIFACT payload shows, and "" for
// every other payload.
func artifactRevisionID(payload *leapmuxv1.TabPayload) string {
	return payload.GetArtifact().GetRef().GetRevisionId()
}

// artifactDetails reads what labels the ARTIFACT tabs among payloads, keyed by
// revision id. It sends no query when none of them is an ARTIFACT payload.
func (s *TabPayloadStore) artifactDetails(ctx context.Context, owner userid.UserID, payloads ...*leapmuxv1.TabPayload) (map[string]*leapmuxv1.ArtifactTabDetails, error) {
	var revisionIDs []string
	for _, payload := range payloads {
		if revisionID := artifactRevisionID(payload); revisionID != "" {
			revisionIDs = append(revisionIDs, revisionID)
		}
	}
	if len(revisionIDs) == 0 {
		return nil, nil
	}
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	rows, err := s.q.ListArtifactRevisionLabels(ctx, db.ListArtifactRevisionLabelsParams{
		OwnerUserID: ownerID, RevisionIds: revisionIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("list the labels of artifact revisions: %w", err)
	}
	origins, err := batchArtifactOrigins(ctx, s.q, owner, revisionIDs, nil, true)
	if err != nil {
		return nil, fmt.Errorf("list the origins of artifact revisions: %w", err)
	}
	details := make(map[string]*leapmuxv1.ArtifactTabDetails, len(rows))
	for _, row := range rows {
		details[row.ID] = &leapmuxv1.ArtifactTabDetails{
			Title: row.Title, Ordinal: uint64(row.Ordinal), OriginAgentId: origins[row.ID].GetAgentId(),
		}
	}
	return details, nil
}

// tabPayloadType maps a payload's oneof case to the TabType it belongs to, and
// validates that case's own required fields.
//
// The type is stored in its own column rather than re-derived per read: SQL
// needs it (tab_locations projects it), and a row whose payload a future binary
// cannot parse still reports which kind of tab it is.
func tabPayloadType(payload *leapmuxv1.TabPayload) (leapmuxv1.TabType, error) {
	switch kind := payload.GetKind().(type) {
	case *leapmuxv1.TabPayload_File:
		path := kind.File.GetFilePath()
		if path == "" {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, errors.New("file_path must not be empty")
		}
		// Absolute, and refused here rather than normalized: a relative path
		// has no meaningful base on this side. The worker's own CWD is the only
		// one available and it is never the client's, so `filepath.Dir("a.txt")`
		// would store "." and hand every reader below -- linkTabToWorktree,
		// getTabWorkingDir, the branch-sibling scan -- a `git -C .` that answers
		// for whatever repo the worker process happens to sit in. Both callers
		// already promise absolute (`leapmux control tab open --path` documents
		// it, and the UI sends a tree path), so this refuses a caller that broke
		// its contract instead of silently binding the tab to the wrong
		// repository.
		if !filepath.IsAbs(path) {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, fmt.Errorf("file_path must be absolute, got %q", path)
		}
		return leapmuxv1.TabType_TAB_TYPE_FILE, nil
	case *leapmuxv1.TabPayload_Image:
		// agent_id scopes the GetAgentMessages call the client will make; without it
		// the tab can never resolve, so a row that cannot resolve is refused at
		// the door rather than stored and puzzled over later.
		if kind.Image.GetAgentId() == "" {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, errors.New("image agent_id must not be empty")
		}
		// Message sequences are 1-based. No persisted worker message uses zero.
		if kind.Image.GetSeq() <= 0 {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, fmt.Errorf("image seq must be positive, got %d", kind.Image.GetSeq())
		}
		if kind.Image.GetImageIndex() < 0 {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, fmt.Errorf("image index must not be negative, got %d", kind.Image.GetImageIndex())
		}
		return leapmuxv1.TabType_TAB_TYPE_IMAGE, nil
	case *leapmuxv1.TabPayload_Artifact:
		ref := kind.Artifact.GetRef()
		source := kind.Artifact.GetSource()
		if ref.GetArtifactId() == "" || ref.GetRevisionId() == "" ||
			(source.GetMessageId() == "" && source.GetTabId() == "" && !source.GetLibrary() &&
				source.GetGroupTabId() == "" && source.GetGroupMessageId() == "") {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, errors.New("artifact viewer requires a revision and an authorized source")
		}
		return leapmuxv1.TabType_TAB_TYPE_ARTIFACT, nil
	case *leapmuxv1.TabPayload_ArtifactGroup:
		source := kind.ArtifactGroup.GetSource()
		if kind.ArtifactGroup.GetRef().GetGroupId() == "" ||
			(source.GetMessageId() == "" && source.GetTabId() == "" && !source.GetLibrary()) {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, errors.New("artifact group viewer requires a group and an authorized source")
		}
		return leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, nil
	case *leapmuxv1.TabPayload_ArtifactLibrary:
		return leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, nil
	case *leapmuxv1.TabPayload_Usage:
		return leapmuxv1.TabType_TAB_TYPE_USAGE, nil
	case *leapmuxv1.TabPayload_Browser:
		// Only the RPC entry checks caller rights, creator, and binding.
		// Stored payloads and events have no caller.
		if kind.Browser.GetInitialDocument() != nil {
			if kind.Browser.GetUrl() != "" {
				return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, errors.New("url must be empty when initial_document is set")
			}
			return leapmuxv1.TabType_TAB_TYPE_BROWSER, nil
		}
		if raw := kind.Browser.GetUrl(); raw != "" {
			if err := browser.URLAllowedForMode(raw, kind.Browser.GetOffline()); err != nil {
				return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, err
			}
		}
		return leapmuxv1.TabType_TAB_TYPE_BROWSER, nil
	default:
		return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, errors.New("payload specifies no tab kind")
	}
}

// isPayloadTabType reports whether t is backed by a worker_tab_payloads row.
// Exhaustive with no default so adding a TabType forces updating this switch.
func isPayloadTabType(t leapmuxv1.TabType) bool {
	switch t {
	case leapmuxv1.TabType_TAB_TYPE_FILE,
		leapmuxv1.TabType_TAB_TYPE_IMAGE,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
		leapmuxv1.TabType_TAB_TYPE_ARTIFACTS,
		leapmuxv1.TabType_TAB_TYPE_BROWSER,
		leapmuxv1.TabType_TAB_TYPE_USAGE:
		return true
	case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED,
		leapmuxv1.TabType_TAB_TYPE_AGENT,
		leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return false
	}
	return false
}

// tabPayloadLinkDir is the directory whose worktree this tab ref-counts.
//
// FILE tabs pin the file's own directory so `git worktree remove` cannot delete
// an open file's checkout. BROWSER tabs participate in Git and pin their
// resolved working directory. IMAGE and ARTIFACT tabs read SQLite/saved rows
// and never pin a worktree.
func tabPayloadLinkDir(payload *leapmuxv1.TabPayload) string {
	tabType, err := tabPayloadType(payload)
	if err != nil || !tabcreation.TabTypeParticipatesInGit(tabType) {
		return ""
	}
	if file := payload.GetFile(); file != nil {
		return filepath.Dir(file.GetFilePath())
	}
	if payload.GetBrowser() != nil {
		return payload.GetWorkingDir()
	}
	return ""
}

// resolveTabPayloadWorkingDir picks the working dir a tab is stored with.
// IMAGE and ARTIFACT tabs have no working directory or worktree association,
// so they always store "". FILE tabs normalize the caller's working dir with
// the file's own directory as fallback.
func resolveTabPayloadWorkingDir(payload *leapmuxv1.TabPayload) (string, error) {
	if payload.GetArtifact() != nil || payload.GetArtifactGroup() != nil || payload.GetImage() != nil || payload.GetUsage() != nil {
		return "", nil
	}
	raw := payload.GetWorkingDir()
	fallback := ""
	if file := payload.GetFile(); file != nil {
		fallback = filepath.Dir(file.GetFilePath())
	}
	if strings.TrimSpace(raw) == "" && fallback == "" {
		return "", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return normalizeWorkingDir(raw, fallback, home)
}

// linkTabToWorktree associates a payload-backed tab with the worktree the
// directory it is given sits in, if one is tracked. Failure here is non-fatal —
// the tab is still registered, it just won't count toward sibling-tab checks in
// the last-tab close path.
//
// See tabPayloadLinkDir for which directory each kind passes and why it is not
// always the tab's working_dir. working_dir is the tab's git IDENTITY: which
// branch group it renders in, which branch a push targets — inherited from the
// tab it was opened from, because that is the context the user opened it in. For
// a FILE tab the link answers a different question, and keying it on working_dir
// instead silently unlinks every file opened from one checkout into another — an
// agent in the main repo opening a file inside a linked worktree — and
// CountWorktreeTabs then underreports, which is exactly the "editor ENOENTs on a
// dir that was just rm-rf'd" hazard Register's comment above says this linkage
// exists to prevent.
//
// userID is stamped onto the worktree_tabs row so worktree_tab_liveness can
// scope its payload-tab join by user: a FILE or IMAGE tab id is only unique
// within a user (worker_tab_payloads is keyed by (user_id, tab_id)), so without
// it a multi-user worker could match a different user's live tab and mark a
// strand live.
func (s *TabPayloadStore) linkTabToWorktree(ctx context.Context, userID, linkDir string, tabType leapmuxv1.TabType, tabID string) {
	s.linkTabToWorktreeUsing(ctx, s.q, userID, linkDir, tabType, tabID)
}

func (s *TabPayloadStore) linkTabToWorktreeUsing(ctx context.Context, q *db.Queries, userID, linkDir string, tabType leapmuxv1.TabType, tabID string) {
	if linkDir == "" {
		return
	}
	info, err := queryGitPathInfo(ctx, linkDir)
	if err != nil || info == nil || !info.IsWorktree {
		return
	}
	wt, err := q.GetWorktreeByPath(ctx, pathutil.Canonicalize(info.TopLevel))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("link tab to worktree: lookup failed",
				"tab_id", tabID, "worktree_path", info.TopLevel, "error", err)
		}
		return
	}
	wt, err = verifyTrackedWorktree(ctx, q, wt, info.TopLevel, info.CommonDir, info.BranchName)
	if err != nil {
		slog.Warn("link tab to worktree: checkout association could not be verified",
			"tab_id", tabID, "worktree_path", info.TopLevel, "error", err)
		return
	}
	if err := q.AddWorktreeTab(ctx, db.AddWorktreeTabParams{
		WorktreeID: wt.ID,
		TabType:    tabType,
		TabID:      tabID,
		UserID:     userID,
	}); err != nil {
		slog.Warn("link tab to worktree: insert failed",
			"tab_id", tabID, "worktree_id", wt.ID, "error", err)
	}
}

// Get returns the stored payload for a tab, or ErrTabPayloadNotFound if absent.
//
// The whole payload comes back at once rather than through a path-only read plus
// a second working-dir read: it is one fact about one tab, and the two callers
// (the GetTabPayload handler answering a client, getTabWorkingDir answering the
// git paths) would otherwise be able to observe halves of it from different rows
// across a concurrent re-register.
//
// A blank userID is refused rather than bound: worker_tab_payloads is keyed by
// (user_id, tab_id), so the owner is half the identity of the row being read.
// Register never writes a blank owner, so no legitimate row can be reached with
// one -- but binding it would turn a caller that lost track of the tenant into a
// silent lookup against whatever rows a future blank-owner write left behind.
// Mirrors Register's own required-field guard.
//
// The refusal goes through userid.New rather than a hand-written `== ""` so it
// is the SAME guard the hub dialects bind their owner columns through -- the
// repo-wide store-bind rule in internal/audit recognises a minted-or-refused id
// and nothing else. Callers hold the owner as a plain string here (the handler
// projects its userid.UserID, the reconciler reads a column), so New is the
// spelling of that guard on this side; owner.String() is the unwrap.
//
// The tabID check folds into the same disjunct: the audit rule walks `||`
// operands, so one refusal reads as one statement. (It did not always -- the
// rule once matched a bare `!ok` only, and this guard was split in two purely
// to stay visible to it.)
func (s *TabPayloadStore) Get(ctx context.Context, userID, tabID string) (*leapmuxv1.TabPayload, error) {
	owner, ok := userid.New(userID)
	if !ok || tabID == "" {
		return nil, fmt.Errorf("get tab payload: required field empty")
	}
	row, err := s.q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner.String(), TabID: tabID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTabPayloadNotFound
		}
		return nil, err
	}
	return decodeTabPayload(row.Payload)
}

// TabTypeOf reports which kind of tab a stored payload belongs to, without
// decoding the payload itself. The read still fetches the blob, because
// GetWorkerTabPayload is a `SELECT *`; what the column saves is the
// proto.Unmarshal, and the ability to answer for a row this binary cannot
// parse.
//
// Returns ErrTabPayloadNotFound when no row exists, so a caller can tell "this
// tab is an IMAGE tab" from "this tab is already closed".
func (s *TabPayloadStore) TabTypeOf(ctx context.Context, userID, tabID string) (leapmuxv1.TabType, error) {
	owner, ok := userid.New(userID)
	if !ok || tabID == "" {
		return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, fmt.Errorf("tab type of: required field empty")
	}
	row, err := s.q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner.String(), TabID: tabID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, ErrTabPayloadNotFound
		}
		return leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, err
	}
	return leapmuxv1.TabType(row.TabType), nil
}

// decodeTabPayload unmarshals a stored blob. A row that fails to parse is a
// corrupt row, not an absent one, so it surfaces as an error rather than
// ErrTabPayloadNotFound: a client told "no such tab" would drop the tab, while
// an error leaves it in place for the next read.
func decodeTabPayload(blob []byte) (*leapmuxv1.TabPayload, error) {
	payload := &leapmuxv1.TabPayload{}
	if err := proto.Unmarshal(blob, payload); err != nil {
		return nil, fmt.Errorf("unmarshal tab payload: %w", err)
	}
	return payload, nil
}

// RevokeRow deletes the worker_tab_payloads row and broadcasts
// TabPayloadRevoked. It is the payload-backed analog of the per-type DB close
// performed by Queries.CloseAgent / Queries.CloseTerminal — the
// worktree-association drop is intentionally NOT done here so the
// CloseTab handler can drive the unified closeTabCommon flow that
// handles the worktree-tab link (and optional `git worktree remove`)
// consistently across AGENT, TERMINAL, FILE and IMAGE.
//
// Returns ErrTabPayloadNotFound when no row exists. A blank userID is refused
// for the same reason as Get -- and here the stakes are higher, since the bound
// predicate drives a DELETE.
func (s *TabPayloadStore) RevokeRow(ctx context.Context, userID, tabID string) error {
	if s.events != nil {
		unlock := s.events.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, tabID)
		defer unlock()
	}
	kind, err := revokeTabPayloadRow(ctx, s.q, userID, tabID, false)
	if err != nil {
		return err
	}
	if kind == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
		return ErrTabPayloadNotFound
	}
	s.publishRevoked(userID, tabID, kind)
	return nil
}

// publishRevoked runs only after the deletion commits through this store.
func (s *TabPayloadStore) publishRevoked(userID, tabID string, kind leapmuxv1.TabType) {
	if s.events != nil {
		if owner, ok := userid.New(userID); ok {
			s.events.PublishTabPayloadRevoked(owner, tabID, kind)
		}
	}
}

// SnapshotForOwner returns the TabPayloadRegistered events the private-event
// subscribe path replays before going live, so a late-joining client always sees
// the current payload set.
//
// The owner is the whole predicate, and it is bound in SQL rather than filtered
// in Go: every sibling (Get / RevokeRow, the worktree_tabs deletes, and
// OrphanReconciler.reconcileTabPayloads) binds it, because the
// (user_id, tab_id) key makes a payload tab ID unique within one user.
func (s *TabPayloadStore) SnapshotForOwner(ctx context.Context, owner userid.UserID) ([]*leapmuxv1.WorkerStateUpdate, error) {
	result, err := s.readPayloadSnapshot(ctx, owner, "", nil)
	return result.updates, err
}

type payloadSnapshot struct {
	updates         []*leapmuxv1.WorkerStateUpdate
	incomplete      bool
	priorityPresent bool
}

// Raw membership distinguishes an unreadable priority row from a removed one.
func (s *TabPayloadStore) readPayloadSnapshot(ctx context.Context, owner userid.UserID, priorityID string, allowed func(leapmuxv1.TabType) bool) (payloadSnapshot, error) {
	var result payloadSnapshot
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		// An unminted owner reaches no row. Answer an empty snapshot rather
		// than a whole-table read the caller would then have to filter.
		return result, nil
	}
	rows, err := s.q.ListWorkerTabPayloadsByUser(ctx, ownerID)
	if err != nil {
		return result, err
	}
	tabIDs := make([]string, 0, len(rows))
	payloads := make([]*leapmuxv1.TabPayload, 0, len(rows))
	for _, r := range rows {
		if r.TabID == priorityID {
			result.priorityPresent = true
		}
		payload, err := decodeTabPayload(r.Payload)
		var kind leapmuxv1.TabType
		if err == nil {
			kind, err = tabPayloadType(payload)
		}
		if err != nil || int64(kind) != r.TabType {
			if allowed == nil || allowed(leapmuxv1.TabType(r.TabType)) {
				result.incomplete = true
			}
			continue
		}
		if allowed != nil && !allowed(kind) {
			continue
		}
		tabIDs = append(tabIDs, r.TabID)
		payloads = append(payloads, payload)
	}
	details, err := s.viewerDetails(ctx, owner, payloads...)
	if err != nil {
		return result, err
	}
	out := make([]*leapmuxv1.WorkerStateUpdate, len(payloads))
	for i, payload := range payloads {
		out[i] = tabPayloadRegisteredUpdate(tabIDs[i], payload, details.artifact(payload), details.group(payload))
	}
	result.updates = out
	return result, nil
}

// RegisterTabPayloadParams is the input shape for Register. Payload.WorkingDir
// is optional; see resolveTabPayloadWorkingDir for what an empty one resolves
// to.
type RegisterTabPayloadParams struct {
	UserID  string
	TabID   string
	Payload *leapmuxv1.TabPayload
}

// ErrTabPayloadNotFound is returned when the requested tab has no row in
// worker_tab_payloads.
var ErrTabPayloadNotFound = errors.New("tab_payload: not found")

// ErrInvalidTabPayload marks a Register refusal the CALLER caused: a missing
// required field, a payload whose oneof states no kind, or a working directory
// that is not absolute. Every other Register failure is a worker-side fault --
// a marshal error or a failed upsert -- and the handler must not report those
// as a bad request, because the caller has nothing to correct and a retry is
// exactly what it should do.
var ErrInvalidTabPayload = errors.New("tab_payload: invalid")
