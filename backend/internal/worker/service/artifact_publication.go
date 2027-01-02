package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

type artifactPublicationEnvelope struct {
	Publication artifactPublicationPayload `json:"artifactPublication"`
}

type artifactPublicationProvenance struct {
	Kind             string `json:"kind"`
	CaptureKind      string `json:"captureKind"`
	TabID            string `json:"tabId,omitempty"`
	PageID           string `json:"pageId,omitempty"`
	SanitizedURL     string `json:"sanitizedUrl,omitempty"`
	PageTitle        string `json:"pageTitle,omitempty"`
	DisplayID        string `json:"displayId,omitempty"`
	AppName          string `json:"appName,omitempty"`
	WindowTitle      string `json:"windowTitle,omitempty"`
	ViewportWidth    int32  `json:"viewportWidth,omitempty"`
	ViewportHeight   int32  `json:"viewportHeight,omitempty"`
	ElementLabel     string `json:"elementLabel,omitempty"`
	CapturedAtUnixMs int64  `json:"capturedAtUnixMs,omitempty"`
	ImageWidth       int32  `json:"imageWidth,omitempty"`
	ImageHeight      int32  `json:"imageHeight,omitempty"`
}

type artifactPublicationPayload struct {
	ArtifactID string                         `json:"artifactId"`
	RevisionID string                         `json:"revisionId"`
	Ordinal    int64                          `json:"ordinal"`
	Kind       string                         `json:"kind"`
	Title      string                         `json:"title"`
	Summary    string                         `json:"summary"`
	Inline     bool                           `json:"inline"`
	MediaType  string                         `json:"mediaType"`
	FileName   string                         `json:"fileName"`
	SourceSize int                            `json:"sourceSize"`
	Provenance *artifactPublicationProvenance `json:"provenance,omitempty"`
}

type preparedArtifactPublication struct {
	envelope    artifactPublicationPayload
	document    artifact.Document
	snapshot    artifact.Snapshot
	kind        leapmuxv1.ArtifactKind
	requestID   string
	digest      []byte
	base        *leapmuxv1.ArtifactAddress
	sourcePath  string
	workingDir  string
	callerScope string
	provenance  *leapmuxv1.ArtifactProvenance
	write       messageWrite
	fork        bool
	// parentGroupID and groupRelativePath place a new artifact into a group. Both
	// stay empty for a standalone artifact and for a revision in place.
	parentGroupID     string
	groupRelativePath string
	suppressCard      bool
}

// publishedArtifact is the result of one publication. rootGroupID specifies the
// tree that holds the artifact and is empty for a standalone artifact. committed
// is false when the request repeats an earlier one.
type publishedArtifact struct {
	view        *leapmuxv1.ArtifactRevisionView
	rootGroupID string
	committed   bool
}

// shouldForkRevision decides between a new family and the next revision of the
// family of base. The prepared chat card and the committed rows both ask it, so
// that they always specify the same artifact.
func shouldForkRevision(base *leapmuxv1.ArtifactAddress, fork bool) bool {
	return base == nil || fork
}

// validatePublicationPlacement refuses contradictory options before the Worker
// reads a source or drives a browser.
func validatePublicationPlacement(req *leapmuxv1.PublishArtifactRequest) error {
	switch {
	case req.GetFork() && req.GetBase() == nil:
		return artifactInvalid("a fork requires a base artifact revision")
	case req.GetParentGroupId() != "" && !shouldForkRevision(req.GetBase(), req.GetFork()):
		return artifactInvalid("a revision in place stays in its group; fork the artifact to publish it into another group")
	case req.GetGroupRelativePath() != "" && req.GetParentGroupId() == "":
		return artifactInvalid("a group path requires a parent artifact group")
	case req.GetGroupRelativePath() != "":
		return artifact.ValidateGroupSegment(req.GetGroupRelativePath())
	default:
		return nil
	}
}

// writePublicationPlacementDigest covers the options that decide where a
// publication goes, for a plain source and for a browser capture.
func writePublicationPlacementDigest(h hash.Hash, req *leapmuxv1.PublishArtifactRequest) {
	for _, part := range [][]byte{
		strconv.AppendBool(nil, req.GetFork()),
		[]byte(req.GetParentGroupId()),
		[]byte(req.GetGroupRelativePath()),
		strconv.AppendBool(nil, req.GetSuppressCard()),
	} {
		writeArtifactDigestPart(h, part)
	}
}

func artifactPublicationDigest(
	req *leapmuxv1.PublishArtifactRequest,
	kind leapmuxv1.ArtifactKind,
	fileName, canonicalSourcePath, canonicalWorkingDir string,
	resolvedSource []byte,
) ([]byte, error) {
	base, err := proto.MarshalOptions{Deterministic: true}.Marshal(req.GetBase())
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	writePublicationPlacementDigest(h, req)
	for _, part := range [][]byte{
		binary.BigEndian.AppendUint32(nil, uint32(kind)), []byte(req.GetMediaType()),
		[]byte(fileName), []byte(req.GetTitle()), []byte(req.GetSummary()),
		[]byte(canonicalSourcePath), []byte(canonicalWorkingDir), resolvedSource, base,
	} {
		writeArtifactDigestPart(h, part)
	}
	if prov := req.GetBrowserProvenance(); prov != nil {
		rawProv, err := proto.MarshalOptions{Deterministic: true}.Marshal(prov)
		if err != nil {
			return nil, err
		}
		writeArtifactDigestPart(h, []byte("browser_provenance:v1"))
		writeArtifactDigestPart(h, rawProv)
	}
	if prov := req.GetComputerProvenance(); prov != nil {
		rawProv, err := proto.MarshalOptions{Deterministic: true}.Marshal(prov)
		if err != nil {
			return nil, err
		}
		writeArtifactDigestPart(h, []byte("computer_provenance:v1"))
		writeArtifactDigestPart(h, rawProv)
	}
	return h.Sum(nil), nil
}

func validateArtifactRequestID(requestID string) error {
	if len(requestID) == 0 || utf8.RuneCountInString(requestID) > 80 || strings.ContainsRune(requestID, 0) {
		return artifactInvalid("publication requires a request ID of at most 80 characters")
	}
	return nil
}

func (svc *Service) canonicalizeOptionalArtifactPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	return svc.canonicalizeArtifactPath(raw, "artifact path must be a valid absolute path")
}

func (svc *Service) readArtifactSourceFile(rawPath string) ([]byte, string, error) {
	sanitized, err := validate.SanitizePath(rawPath, svc.HomeDir)
	if err != nil {
		return nil, "", artifactInvalid("artifact source path must be a valid absolute path")
	}
	canonical := pathutil.Canonicalize(sanitized)
	data, err := regularfile.Read(canonical, contracts.MaxArtifactSourceBytes)
	switch {
	case errors.Is(err, regularfile.ErrNotRegular):
		return nil, "", artifactInvalid("artifact source path must be a regular file")
	case errors.Is(err, regularfile.ErrTooLarge):
		return nil, "", artifactInvalid(fmt.Sprintf("artifact source exceeds the size limit of %d bytes", contracts.MaxArtifactSourceBytes))
	case err != nil:
		return nil, "", mapArtifactPathError(err)
	case len(data) == 0:
		return nil, "", artifactInvalid("artifact source is empty")
	}
	return data, canonical, nil
}

func mapArtifactPathError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errArtifactNotFound
	case errors.Is(err, os.ErrPermission):
		return errArtifactAccess
	default:
		return artifactInvalid("artifact source path could not be read")
	}
}

type artifactPublicationInput struct {
	source              []byte
	kind                leapmuxv1.ArtifactKind
	mediaType           string
	fileName            string
	title               string
	summary             string
	canonicalSourcePath string
	canonicalWorkingDir string
	browserWorkingDir   string
	callerScope         string
	digest              []byte
	provenance          *leapmuxv1.ArtifactProvenance
	validatedKind       leapmuxv1.ArtifactKind
	validatedDoc        *artifact.Document
}

// artifactPublicationPrincipal describes the principal-specific hooks for one
// artifact publication caller class (direct user, terminal, or active agent
// turn) driven by runArtifactPublication.
type artifactPublicationPrincipal struct {
	readInput     func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error)
	preflight     func(caller channel.Caller) error
	readyForWrite func() error
	prepare       func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, in artifactPublicationInput) (preparedArtifactPublication, error)
	commit        func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (publishedArtifact, error)
	afterCommit   func(caller channel.Caller)
}

type artifactPersistMode struct {
	launch            artifactLaunch
	authorAgentID     string
	authorTerminalID  string
	retainedInLibrary int64
	emitAgentMessage  bool
}

// A tab publishes on its own Worker. Only that Worker can commit the
// publication with the turn and the chat message that it belongs to.
func (svc *Service) authorizeArtifactPublisher(caller channel.Caller) (artifactLaunch, error) {
	if !caller.UserID.MatchesUser(svc.RegisteredBy()) || !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) {
		return artifactLaunch{}, errArtifactAccess
	}
	launch := svc.artifactLaunch(caller)
	if !launch.valid() && !isDirectArtifactCaller(caller) {
		return artifactLaunch{}, errArtifactAccess
	}
	return launch, nil
}

func (svc *Service) publishArtifactRevision(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactRevisionView, error) {
	launch, err := svc.authorizeArtifactPublisher(caller)
	if err != nil {
		return nil, err
	}
	if err := validatePublicationPlacement(req); err != nil {
		return nil, err
	}
	if !launch.valid() {
		return svc.runArtifactPublication(ctx, caller, req, svc.directArtifactPrincipal())
	}
	principal := svc.agentArtifactPrincipal(launch)
	if launch.terminalID != "" {
		principal = svc.terminalArtifactPrincipal(launch)
	}
	view, err := svc.runArtifactPublication(ctx, caller, req, principal)
	if err == nil && shouldForkRevision(req.GetBase(), req.GetFork()) && req.GetParentGroupId() == "" {
		view.UngroupedArtifactIds = svc.recentUngroupedArtifacts(ctx, caller, launch, view.GetRevision().GetRef().GetArtifactId())
	}
	return view, err
}

const (
	// ungroupedArtifactWindow is how long two artifacts of one tab count as one piece of work.
	ungroupedArtifactWindow = 30 * time.Minute
	// maxUngroupedArtifacts keeps the command that the CLI suggests readable.
	maxUngroupedArtifacts = 20
)

// recentUngroupedArtifacts returns what the tab published outside a group a short time ago,
// without the artifact exceptID and with the oldest first. The publication is complete at this
// point, so a failed read only leaves the suggestion out.
func (svc *Service) recentUngroupedArtifacts(ctx context.Context, caller channel.Caller, launch artifactLaunch, exceptID string) []string {
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil
	}
	ids, err := svc.Queries.ListUngroupedArtifactsOfTab(ctx, db.ListUngroupedArtifactsOfTabParams{
		OwnerUserID: ownerID, Since: sqltime.NewSQLiteTime(svc.Clock.Now().Add(-ungroupedArtifactWindow)),
		ExceptID: exceptID, AgentID: launch.agentID, TerminalID: launch.terminalID, RowLimit: maxUngroupedArtifacts,
	})
	if err != nil {
		slog.Warn("could not read the recent artifacts of a tab", "tab_id", launch.tabID(), "error", err)
		return nil
	}
	slices.Reverse(ids)
	return ids
}

func (svc *Service) runArtifactPublication(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.PublishArtifactRequest,
	principal artifactPublicationPrincipal,
) (*leapmuxv1.ArtifactRevisionView, error) {
	in, err := principal.readInput(ctx, caller, req)
	if err != nil {
		return nil, err
	}
	if principal.preflight != nil {
		if err := principal.preflight(caller); err != nil {
			return nil, err
		}
	}
	receipt, err := loadArtifactPublication(ctx, svc.Queries, caller.UserID, isDirectArtifactCaller(caller), in.callerScope, req.GetRequestId(), in.digest)
	if err != nil || receipt != nil {
		return receipt, err
	}
	if principal.readyForWrite != nil {
		if err := principal.readyForWrite(); err != nil {
			return nil, err
		}
	}
	if stated := in.provenance.GetComputer(); stated != nil {
		if err := svc.checkStatedComputerProvenance(ctx, caller, stated); err != nil {
			return nil, err
		}
	}
	if req.GetBrowserCapture() != nil {
		in, err = svc.resolveBrowserCapture(ctx, caller, req, in)
		if err != nil {
			return nil, err
		}
	}
	var capture *computerCapture
	if req.GetComputerCapture() != nil {
		in, capture, err = svc.resolveComputerCapture(ctx, caller, req, in)
		if err != nil {
			return nil, err
		}
		defer capture.call.release()
	}
	prepared, err := principal.prepare(ctx, caller, req, in)
	if err != nil {
		return nil, err
	}
	if capture != nil {
		if err := capture.check(); err != nil {
			return nil, err
		}
	}
	result, err := principal.commit(ctx, caller, prepared)
	if result.committed {
		svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, result.rootGroupID, result.view.GetRevision().GetRef().GetArtifactId())
		if principal.afterCommit != nil {
			principal.afterCommit(caller)
		}
	}
	return result.view, err
}

// readCapturePublicationInput reads a request whose content the Worker captures itself.
// captures is false for a request that gives its content, and its other results are then empty.
func (svc *Service) readCapturePublicationInput(caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, callerScope string) (in artifactPublicationInput, captures bool, err error) {
	refuse := func(err error) (artifactPublicationInput, bool, error) { return artifactPublicationInput{}, true, err }
	var (
		capture proto.Message
		field   string
		check   func(channel.Caller, *leapmuxv1.PublishArtifactRequest) error
	)
	switch browser, computer := req.GetBrowserCapture(), req.GetComputerCapture(); {
	case browser != nil && computer != nil:
		return refuse(artifactInvalid("browser_capture and computer_capture are mutually exclusive"))
	case browser != nil:
		capture, field, check = browser, "browser_capture", checkBrowserCaptureRequest
	case computer != nil:
		capture, field, check = computer, "computer_capture", checkComputerCaptureRequest
	default:
		return artifactPublicationInput{}, false, nil
	}
	if err := validateArtifactRequestID(req.GetRequestId()); err != nil {
		return refuse(err)
	}
	if len(req.GetSource()) > 0 || req.GetSourcePath() != "" {
		return refuse(artifactInvalid(field + " cannot be combined with source or source_path"))
	}
	if req.GetBrowserProvenance() != nil || req.GetComputerProvenance() != nil {
		return refuse(artifactInvalid(field + " cannot be combined with browser_provenance or computer_provenance"))
	}
	if err := check(caller, req); err != nil {
		return refuse(err)
	}
	canonicalWorkingDir, err := svc.canonicalizeOptionalArtifactPath(req.GetWorkingDir())
	if err != nil {
		return refuse(err)
	}
	digest, err := artifactCaptureDigest(req, canonicalWorkingDir, field+":v1", capture)
	if err != nil {
		return refuse(err)
	}
	return artifactPublicationInput{
		kind:                req.GetKind(),
		mediaType:           req.GetMediaType(),
		fileName:            req.GetFileName(),
		title:               req.GetTitle(),
		summary:             req.GetSummary(),
		canonicalWorkingDir: canonicalWorkingDir,
		callerScope:         callerScope,
		digest:              digest,
	}, true, nil
}

func (svc *Service) readInlinePublicationInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, callerScope string) (artifactPublicationInput, error) {
	if in, captures, err := svc.readCapturePublicationInput(caller, req, callerScope); captures || err != nil {
		return in, err
	}
	if err := validateArtifactRequestID(req.GetRequestId()); err != nil {
		return artifactPublicationInput{}, err
	}
	// Local-control callers must supply source bytes inline; never read source_path from disk.
	if len(req.GetSource()) == 0 || len(req.GetSource()) > contracts.MaxArtifactSourceBytes {
		return artifactPublicationInput{}, artifactInvalid("publication requires a request ID of at most 80 characters and source within the artifact size limit")
	}
	canonicalSourcePath, err := svc.canonicalizeOptionalArtifactPath(req.GetSourcePath())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	return svc.buildPublicationInput(ctx, caller, req, callerScope, req.GetSource(), canonicalSourcePath)
}

func (svc *Service) readDirectPublicationInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
	callerScope := "user:" + caller.UserID.String()
	if in, captures, err := svc.readCapturePublicationInput(caller, req, callerScope); captures || err != nil {
		return in, err
	}
	if err := validateArtifactRequestID(req.GetRequestId()); err != nil {
		return artifactPublicationInput{}, err
	}
	source := req.GetSource()
	canonicalSourcePath := ""
	var err error
	if len(source) == 0 && req.GetSourcePath() != "" {
		// Enforce SCOPE_FILE_READ before any path validation or disk touch.
		if !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
			return artifactPublicationInput{}, errArtifactAccess
		}
		source, canonicalSourcePath, err = svc.readArtifactSourceFile(req.GetSourcePath())
		if err != nil {
			return artifactPublicationInput{}, err
		}
	} else {
		if len(source) == 0 || len(source) > contracts.MaxArtifactSourceBytes {
			return artifactPublicationInput{}, artifactInvalid("publication requires a request ID of at most 80 characters and source within the artifact size limit")
		}
		canonicalSourcePath, err = svc.canonicalizeOptionalArtifactPath(req.GetSourcePath())
		if err != nil {
			return artifactPublicationInput{}, err
		}
	}
	return svc.buildPublicationInput(ctx, caller, req, callerScope, source, canonicalSourcePath)
}

// buildPublicationInput resolves the omitted kind and file name before it
// computes the digest, for every class of caller. A retry then replays when it
// omits a value that the first request stated, and also in the other direction.
func (svc *Service) buildPublicationInput(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.PublishArtifactRequest,
	callerScope string,
	source []byte,
	canonicalSourcePath string,
) (artifactPublicationInput, error) {
	fileName := req.GetFileName()
	kind := req.GetKind()
	if fileName == "" && canonicalSourcePath != "" {
		fileName = filepath.Base(canonicalSourcePath)
	}
	canonicalWorkingDir, err := svc.canonicalizeOptionalArtifactPath(req.GetWorkingDir())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	if req.GetBrowserProvenance() != nil && req.GetComputerProvenance() != nil {
		return artifactPublicationInput{}, artifactInvalid("browser_provenance and computer_provenance are mutually exclusive")
	}
	provenance, err := svc.parseOptionalBrowserProvenance(caller, req.GetBrowserProvenance())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	if provenance == nil && req.GetComputerProvenance() != nil {
		provenance, err = svc.parseOptionalComputerProvenance(caller, req.GetComputerProvenance())
		if err != nil {
			return artifactPublicationInput{}, err
		}
	}
	// Resolve the effective kind for digest computation before checking the
	// idempotency receipt without requiring a still-open base TabId so an
	// idempotent retry replays even if the original viewer tab was closed.
	if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
		if base := req.GetBase(); base != nil {
			if row, rowErr := loadArtifactRevisionMetadata(ctx, svc.Queries, caller.UserID, base.GetRef()); rowErr == nil {
				kind = row.Kind
			}
		} else if canonicalSourcePath != "" {
			if inferred, ok := artifact.InferKindFromPath(canonicalSourcePath); ok {
				kind = inferred
			} else {
				kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY
			}
		}
	}
	digest, err := artifactPublicationDigest(req, kind, fileName, canonicalSourcePath, canonicalWorkingDir, source)
	if err != nil {
		return artifactPublicationInput{}, err
	}
	return artifactPublicationInput{
		source:              source,
		kind:                kind,
		mediaType:           req.GetMediaType(),
		fileName:            fileName,
		title:               req.GetTitle(),
		summary:             req.GetSummary(),
		canonicalSourcePath: canonicalSourcePath,
		canonicalWorkingDir: canonicalWorkingDir,
		callerScope:         callerScope,
		digest:              digest,
		provenance:          provenance,
	}, nil
}

func (svc *Service) parseOptionalBrowserProvenance(caller channel.Caller, prov *leapmuxv1.ArtifactBrowserProvenance) (*leapmuxv1.ArtifactProvenance, error) {
	if prov == nil {
		return nil, nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ) {
		return nil, browserRefusal(codes.PermissionDenied, "attaching browser provenance needs the browser:read permission")
	}
	kind := prov.GetCaptureKind()
	if captureKindToken(kind) == "" {
		return nil, artifactInvalid("browser_provenance requires a valid capture_kind")
	}
	capturedAt := prov.GetCapturedAtUnixMs()
	if capturedAt <= 0 {
		capturedAt = max(int64(0), svc.Clock.Now().UnixMilli())
	}
	return buildBrowserProvenance(browserProvenanceSpec{
		captureKind:      kind,
		tabID:            stripNUL(prov.GetTabId()),
		pageID:           stripNUL(prov.GetPageId()),
		sanitizedURL:     browser.SanitizeProvenanceURL(prov.GetSanitizedUrl()),
		pageTitle:        prov.GetPageTitle(),
		viewportWidth:    prov.GetViewportWidth(),
		viewportHeight:   prov.GetViewportHeight(),
		elementLabel:     prov.GetElementLabel(),
		capturedAtUnixMs: capturedAt,
		imageWidth:       prov.GetImageWidth(),
		imageHeight:      prov.GetImageHeight(),
	}), nil
}

type browserCaptureSpec struct {
	requiredScope leapmuxv1.Scope
	expectedKind  leapmuxv1.ArtifactKind
	label         string
}

func browserCaptureSpecFor(capture *leapmuxv1.ArtifactBrowserCapture) (browserCaptureSpec, error) {
	switch source := capture.GetCapture().(type) {
	case *leapmuxv1.ArtifactBrowserCapture_Screenshot:
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
			label:         "browser screenshot capture",
		}, nil
	case *leapmuxv1.ArtifactBrowserCapture_DownloadId:
		if source.DownloadId == "" {
			return browserCaptureSpec{}, artifactInvalid("browser download capture requires download_id")
		}
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			label:         "browser download capture",
		}, nil
	case *leapmuxv1.ArtifactBrowserCapture_PickId:
		if source.PickId == "" {
			return browserCaptureSpec{}, artifactInvalid("browser pick crop capture requires pick_id")
		}
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
			label:         "browser pick crop capture",
		}, nil
	case *leapmuxv1.ArtifactBrowserCapture_RecordingFrame:
		if source.RecordingFrame.GetRecordingId() == "" {
			return browserCaptureSpec{}, artifactInvalid("browser recording frame capture requires recording_id")
		}
		if source.RecordingFrame.GetFrame() == nil {
			return browserCaptureSpec{}, artifactInvalid("browser recording frame capture requires still_index or offset_ms")
		}
		if source.RecordingFrame.GetOffsetMs() < 0 {
			return browserCaptureSpec{}, artifactInvalid("browser recording frame offset_ms must not be negative")
		}
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
			label:         "browser recording frame capture",
		}, nil
	case *leapmuxv1.ArtifactBrowserCapture_RecordingClip:
		if source.RecordingClip.GetRecordingId() == "" {
			return browserCaptureSpec{}, artifactInvalid("browser recording clip capture requires recording_id")
		}
		if source.RecordingClip.GetStartOffsetMs() < 0 || source.RecordingClip.GetEndOffsetMs() < source.RecordingClip.GetStartOffsetMs() {
			return browserCaptureSpec{}, artifactInvalid("browser recording clip requires valid non-negative start_offset_ms <= end_offset_ms")
		}
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
			label:         "browser recording clip capture",
		}, nil
	case *leapmuxv1.ArtifactBrowserCapture_DiagnosticReport:
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			label:         "browser diagnostic report capture",
		}, nil
	case *leapmuxv1.ArtifactBrowserCapture_ViewportMatrix:
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			label:         "browser viewport matrix capture",
		}, nil
	default:
		return browserCaptureSpec{}, artifactInvalid("browser_capture must specify a capture source")
	}
}

// checkBrowserCaptureRequest checks what only a browser_capture has: its permissions, its
// source and the kind of the artifact.
func checkBrowserCaptureRequest(caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) error {
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ) {
		return browserRefusal(codes.PermissionDenied, "publishing a browser capture needs the browser:read permission")
	}
	spec, err := browserCaptureSpecFor(req.GetBrowserCapture())
	if err != nil {
		return err
	}
	if !caller.Allows(spec.requiredScope) {
		token, _ := authscope.Token(spec.requiredScope)
		return browserRefusal(codes.PermissionDenied, "capturing a %s needs the %s permission", spec.label, token)
	}
	if spec.expectedKind != leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
		return requireCaptureKind(req.GetKind(), spec.expectedKind, spec.label)
	}
	if _, ok := leapmuxv1.ArtifactKind_name[int32(req.GetKind())]; !ok {
		return artifactInvalid("artifact kind is invalid")
	}
	return nil
}

// artifactCaptureDigest covers a request whose content the Worker captures itself. tag
// separates the two kinds of capture, because their encoded messages can be equal.
func artifactCaptureDigest(req *leapmuxv1.PublishArtifactRequest, canonicalWorkingDir, tag string, capture proto.Message) ([]byte, error) {
	base, err := proto.MarshalOptions{Deterministic: true}.Marshal(req.GetBase())
	if err != nil {
		return nil, err
	}
	rawCapture, err := proto.MarshalOptions{Deterministic: true}.Marshal(capture)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	writePublicationPlacementDigest(h, req)
	for _, part := range [][]byte{
		[]byte(tag),
		binary.BigEndian.AppendUint32(nil, uint32(req.GetKind())),
		[]byte(req.GetMediaType()),
		[]byte(req.GetFileName()),
		[]byte(req.GetTitle()),
		[]byte(req.GetSummary()),
		[]byte(canonicalWorkingDir),
		base,
		rawCapture,
	} {
		writeArtifactDigestPart(h, part)
	}
	return h.Sum(nil), nil
}

func (svc *Service) resolveBrowserCapture(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.PublishArtifactRequest,
	in artifactPublicationInput,
) (artifactPublicationInput, error) {
	capture := req.GetBrowserCapture()
	spec, err := browserCaptureSpecFor(capture)
	if err != nil {
		return in, err
	}
	call, browserWorkingDir, err := svc.resolveBrowserTabForArtifactCapture(ctx, caller, capture.GetTarget().GetTabId(), spec.requiredScope)
	if err != nil {
		return in, err
	}
	defer call.release()
	if cause := context.Cause(call.ctx); cause != nil {
		return in, cause
	}
	// Pre-validate base authorization, kind match, and head currency after
	// resolving the browser tab (preserving browser-tab error precedence) and
	// before launching or driving Chromium across all six capture types.
	if base := req.GetBase(); base != nil {
		expectedKind := spec.expectedKind
		if expectedKind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
			expectedKind = req.GetKind()
		}
		if _, baseErr := svc.validateBaseHead(ctx, svc.Queries, caller, expectedKind, base, svc.artifactLaunch(caller)); baseErr != nil {
			return in, baseErr
		}
	}
	if browserWorkingDir != "" {
		in.browserWorkingDir = pathutil.CanonicalizeAbsent(browserWorkingDir)
	}
	nowMs := max(int64(0), svc.Clock.Now().UnixMilli())
	pageID := capture.GetTarget().GetPageId()

	switch source := capture.GetCapture().(type) {
	case *leapmuxv1.ArtifactBrowserCapture_Screenshot:
		releaseHold := svc.Browsers.Hold(call.tabID)
		defer releaseHold()
		q := artifact.ClampBrowserScreenshotQuery(source.Screenshot)
		res, target, capErr := call.session.Screenshot(call.ctx, pageID, q, call.actor)
		if err := browserCaptureError(call.ctx, capErr); err != nil {
			return in, err
		}
		sanitizedURL := stripNUL(browser.SanitizeProvenanceURL(target.GetUrl()))
		pageTitle := stripNUL(target.GetTitle())
		in.source = res.GetImage()
		in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE
		if in.mediaType == "" {
			in.mediaType = res.GetMimeType()
		}
		if in.fileName == "" {
			if res.GetMimeType() == "image/jpeg" {
				in.fileName = "screenshot.jpg"
			} else {
				in.fileName = "screenshot.png"
			}
		}
		if in.title == "" {
			in.title = defaultBrowserArtifactTitle(pageTitle, sanitizedURL, "Browser screenshot")
		}
		if in.summary == "" {
			in.summary = artifact.DefaultScreenshotSummary(sanitizedURL, res.GetWidth(), res.GetHeight())
		}
		vw, vh := res.GetWidth(), res.GetHeight()
		if vp := call.session.State().GetViewport(); vp != nil && vp.GetWidth() > 0 && vp.GetHeight() > 0 {
			vw, vh = vp.GetWidth(), vp.GetHeight()
		}
		in.provenance = buildBrowserProvenance(browserProvenanceSpec{
			captureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT,
			tabID:            call.tabID,
			pageID:           target.GetPageId(),
			sanitizedURL:     sanitizedURL,
			pageTitle:        pageTitle,
			viewportWidth:    vw,
			viewportHeight:   vh,
			capturedAtUnixMs: nowMs,
			imageWidth:       res.GetWidth(),
			imageHeight:      res.GetHeight(),
		})

	case *leapmuxv1.ArtifactBrowserCapture_DownloadId:
		data, dl, capErr := call.session.ReadDownloadAll(source.DownloadId, contracts.MaxArtifactSourceBytes)
		if err := browserCaptureError(call.ctx, capErr); err != nil {
			return in, err
		}
		in.source = data
		if in.fileName == "" {
			in.fileName = dl.GetFileName()
		}
		if in.title == "" {
			in.title = defaultBrowserArtifactTitle(dl.GetFileName(), "", "Downloaded file")
		}
		switch {
		case req.GetKind() != leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED:
			in.kind = req.GetKind()
		case req.GetBase() != nil:
			// Leave UNSPECIFIED so loadAuthorizedBaseRevision inherits base's kind without BINARY fallback.
			in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED
		default:
			// Probe the bytes with an empty claimed media type so an invalid or
			// mismatched caller media_type is rejected instead of triggering a
			// silent downgrade to ARTIFACT_KIND_BINARY.
			kind, validatedDoc := artifact.InferValidatedKind(dl.GetFileName(), data, in.fileName)
			in.kind = kind
			if validatedDoc != nil && in.mediaType == "" {
				in.validatedKind = kind
				in.validatedDoc = validatedDoc
			}
		}
		in.provenance = buildBrowserProvenance(browserProvenanceSpec{
			captureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DOWNLOAD,
			tabID:            call.tabID,
			sanitizedURL:     stripNUL(browser.SanitizeProvenanceURL(dl.GetUrl())),
			capturedAtUnixMs: nowMs,
		})

	case *leapmuxv1.ArtifactBrowserCapture_PickId:
		pick, capErr := call.session.PickByID(source.PickId)
		if err := browserCaptureError(call.ctx, capErr); err != nil {
			return in, err
		}
		if len(pick.GetCropPng()) == 0 {
			return in, &browser.NotFoundError{Message: fmt.Sprintf("pick %q has no image crop", source.PickId)}
		}
		sanitizedURL := stripNUL(browser.SanitizeProvenanceURL(pick.GetUrl()))
		elementLabel := formatPickElementLabel(pick)
		in.source = pick.GetCropPng()
		in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE
		if in.mediaType == "" {
			in.mediaType = "image/png"
		}
		if in.fileName == "" {
			in.fileName = fmt.Sprintf("pick-%s.png", pick.GetPickId())
		}
		if in.title == "" {
			in.title = defaultBrowserArtifactTitle(elementLabel, sanitizedURL, "Picked element")
		}
		capturedAt := pick.GetTimeUnixMs()
		if capturedAt <= 0 {
			capturedAt = nowMs
		}
		imgW, imgH := decodeImageDimensions(pick.GetCropPng())
		in.provenance = buildBrowserProvenance(browserProvenanceSpec{
			captureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_PICK_CROP,
			tabID:            call.tabID,
			pageID:           pick.GetPageId(),
			sanitizedURL:     sanitizedURL,
			elementLabel:     elementLabel,
			capturedAtUnixMs: capturedAt,
			imageWidth:       imgW,
			imageHeight:      imgH,
		})

	case *leapmuxv1.ArtifactBrowserCapture_RecordingFrame:
		frame, capErr := call.session.ReadRecordingFrame(call.ctx, source.RecordingFrame)
		if err := browserCaptureError(call.ctx, capErr); err != nil {
			return in, err
		}
		in.source = frame.GetImage()
		in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE
		mediaType := frame.GetMediaType()
		if in.mediaType == "" {
			in.mediaType = mediaType
		}
		ext := ".jpg"
		if mediaType == "image/png" {
			ext = ".png"
		}
		if in.fileName == "" {
			in.fileName = fmt.Sprintf("recording-frame-%d%s", frame.GetIndex(), ext)
		}
		if in.title == "" {
			in.title = fmt.Sprintf("Recording frame %d", frame.GetIndex()+1)
		}
		capturedAt := frame.GetTimeUnixMs()
		if capturedAt <= 0 {
			capturedAt = nowMs
		}
		imgW, imgH := decodeImageDimensions(frame.GetImage())
		in.provenance = buildBrowserProvenance(browserProvenanceSpec{
			captureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_FRAME,
			tabID:            call.tabID,
			capturedAtUnixMs: capturedAt,
			imageWidth:       imgW,
			imageHeight:      imgH,
		})

	case *leapmuxv1.ArtifactBrowserCapture_RecordingClip:
		clip, recordingStart, capErr := call.session.ExtractRecordingClip(
			source.RecordingClip.GetRecordingId(),
			source.RecordingClip.GetStartOffsetMs(),
			source.RecordingClip.GetEndOffsetMs(),
			contracts.MaxArtifactSourceBytes,
		)
		if err := browserCaptureError(call.ctx, capErr); err != nil {
			return in, err
		}
		in.source = clip
		in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY
		if in.mediaType == "" {
			in.mediaType = "video/mp4"
		}
		if in.fileName == "" {
			in.fileName = fmt.Sprintf("recording-clip-%s.mp4", source.RecordingClip.GetRecordingId())
		}
		if in.title == "" {
			in.title = "Recording clip"
		}
		in.provenance = buildBrowserProvenance(browserProvenanceSpec{
			captureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_CLIP,
			tabID:            call.tabID,
			capturedAtUnixMs: recordingStart + source.RecordingClip.GetStartOffsetMs(),
		})

	case *leapmuxv1.ArtifactBrowserCapture_DiagnosticReport:
		return svc.resolveBrowserReportCapture(
			in, call, nowMs,
			leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT,
			"diagnostic-report.md", "Browser diagnostic report",
			func() (artifact.BrowserMarkdownReport, *leapmuxv1.BrowserTargetInfo, error) {
				return captureBrowserDiagnosticReport(call.ctx, call.session, pageID, call.actor, source.DiagnosticReport)
			},
		)

	case *leapmuxv1.ArtifactBrowserCapture_ViewportMatrix:
		return svc.resolveBrowserReportCapture(
			in, call, nowMs,
			leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_VIEWPORT_MATRIX,
			"viewport-matrix.md", "Responsive views",
			func() (artifact.BrowserMarkdownReport, *leapmuxv1.BrowserTargetInfo, error) {
				return captureBrowserViewportMatrixReport(call.ctx, call.session, pageID, call.actor, source.ViewportMatrix)
			},
		)
	default:
		return in, artifactInvalid("browser_capture must specify a capture source")
	}
	return in, nil
}

func requireCaptureKind(reqKind, expected leapmuxv1.ArtifactKind, label string) error {
	if reqKind != leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED && reqKind != expected {
		return artifactInvalid(fmt.Sprintf("%s requires %s", label, expected.String()))
	}
	return nil
}

func browserCaptureError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

func (svc *Service) resolveBrowserReportCapture(
	in artifactPublicationInput,
	call *browserCall,
	nowMs int64,
	captureKind leapmuxv1.ArtifactBrowserCaptureKind,
	defaultFileName, fallbackTitle string,
	capture func() (artifact.BrowserMarkdownReport, *leapmuxv1.BrowserTargetInfo, error),
) (artifactPublicationInput, error) {
	releaseHold := svc.Browsers.Hold(call.tabID)
	defer releaseHold()
	report, target, capErr := capture()
	if err := browserCaptureError(call.ctx, capErr); err != nil {
		return in, err
	}
	sanitizedURL := stripNUL(browser.SanitizeProvenanceURL(target.GetUrl()))
	pageTitle := stripNUL(target.GetTitle())
	in.source = report.Markdown
	in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
	if in.mediaType == "" {
		in.mediaType = "text/markdown"
	}
	if in.fileName == "" {
		in.fileName = defaultFileName
	}
	if in.title == "" {
		in.title = defaultBrowserArtifactTitle(pageTitle, sanitizedURL, fallbackTitle)
	}
	if in.summary == "" {
		in.summary = report.Summary
	}
	var vw, vh int32
	if vp := call.session.State().GetViewport(); vp != nil {
		vw, vh = vp.GetWidth(), vp.GetHeight()
	}
	in.provenance = buildBrowserProvenance(browserProvenanceSpec{
		captureKind:      captureKind,
		tabID:            call.tabID,
		pageID:           target.GetPageId(),
		sanitizedURL:     sanitizedURL,
		pageTitle:        pageTitle,
		viewportWidth:    vw,
		viewportHeight:   vh,
		capturedAtUnixMs: nowMs,
	})
	return in, nil
}

type browserProvenanceSpec struct {
	captureKind      leapmuxv1.ArtifactBrowserCaptureKind
	tabID            string
	pageID           string
	sanitizedURL     string
	pageTitle        string
	viewportWidth    int32
	viewportHeight   int32
	elementLabel     string
	capturedAtUnixMs int64
	imageWidth       int32
	imageHeight      int32
}

func decodeImageDimensions(data []byte) (int32, int32) {
	if len(data) == 0 {
		return 0, 0
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	return int32(cfg.Width), int32(cfg.Height)
}

func buildBrowserProvenance(spec browserProvenanceSpec) *leapmuxv1.ArtifactProvenance {
	return &leapmuxv1.ArtifactProvenance{
		Source: &leapmuxv1.ArtifactProvenance_Browser{
			Browser: &leapmuxv1.ArtifactBrowserProvenance{
				CaptureKind:      spec.captureKind,
				TabId:            truncateUTF8Runes(spec.tabID, contracts.MaxArtifactProvenanceTabIdChars),
				PageId:           truncateUTF8Runes(spec.pageID, contracts.MaxArtifactProvenancePageIdChars),
				SanitizedUrl:     truncateUTF8Runes(stripNUL(spec.sanitizedURL), contracts.MaxArtifactProvenanceUrlChars),
				PageTitle:        truncateUTF8Runes(stripNUL(spec.pageTitle), contracts.MaxArtifactProvenancePageTitleChars),
				ViewportWidth:    max(int32(0), spec.viewportWidth),
				ViewportHeight:   max(int32(0), spec.viewportHeight),
				ElementLabel:     truncateUTF8Runes(stripNUL(spec.elementLabel), contracts.MaxArtifactProvenanceElementLabelChars),
				CapturedAtUnixMs: max(int64(0), spec.capturedAtUnixMs),
				ImageWidth:       max(int32(0), spec.imageWidth),
				ImageHeight:      max(int32(0), spec.imageHeight),
			},
		},
	}
}

func artifactPublicationProvenanceFromProto(prov *leapmuxv1.ArtifactProvenance) *artifactPublicationProvenance {
	if b := prov.GetBrowser(); b != nil {
		token := captureKindToken(b.GetCaptureKind())
		if token == "" {
			return nil
		}
		return &artifactPublicationProvenance{
			Kind:             "browser",
			CaptureKind:      token,
			TabID:            b.GetTabId(),
			PageID:           b.GetPageId(),
			SanitizedURL:     b.GetSanitizedUrl(),
			PageTitle:        b.GetPageTitle(),
			ViewportWidth:    b.GetViewportWidth(),
			ViewportHeight:   b.GetViewportHeight(),
			ElementLabel:     b.GetElementLabel(),
			CapturedAtUnixMs: b.GetCapturedAtUnixMs(),
			ImageWidth:       b.GetImageWidth(),
			ImageHeight:      b.GetImageHeight(),
		}
	}
	if c := prov.GetComputer(); c != nil {
		token := captureKindToken(c.GetCaptureKind())
		if token == "" {
			return nil
		}
		return &artifactPublicationProvenance{
			Kind:             "computer",
			CaptureKind:      token,
			TabID:            c.GetTabId(),
			DisplayID:        c.GetDisplayId(),
			AppName:          c.GetAppName(),
			WindowTitle:      c.GetWindowTitle(),
			ElementLabel:     c.GetElementLabel(),
			CapturedAtUnixMs: c.GetCapturedAtUnixMs(),
			ImageWidth:       c.GetImageWidth(),
			ImageHeight:      c.GetImageHeight(),
		}
	}
	return nil
}

// captureKindToken returns the name of a capture kind in a chat card, such as "pick_crop".
// A kind that the protocol does not define has the empty name.
func captureKindToken(kind protoreflect.Enum) string {
	values := kind.Descriptor().Values()
	value := values.ByNumber(kind.Number())
	if value == nil || value.Number() == 0 {
		return ""
	}
	prefix := strings.TrimSuffix(string(values.ByNumber(0).Name()), "UNSPECIFIED")
	return strings.ToLower(strings.TrimPrefix(string(value.Name()), prefix))
}

func stripNUL(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

func defaultBrowserArtifactTitle(primary, sanitizedURL, fallback string) string {
	primary = strings.TrimSpace(stripNUL(primary))
	if primary != "" {
		return truncateUTF8Runes(primary, contracts.MaxArtifactTitleChars)
	}
	if u, err := url.Parse(stripNUL(sanitizedURL)); err == nil && u.Host != "" {
		return truncateUTF8Runes(u.Host, contracts.MaxArtifactTitleChars)
	}
	return fallback
}

func formatPickElementLabel(pick *leapmuxv1.BrowserPick) string {
	role := strings.TrimSpace(stripNUL(pick.GetRole()))
	name := strings.TrimSpace(stripNUL(pick.GetName()))
	switch {
	case role != "" && name != "":
		return fmt.Sprintf("%s %q", role, name)
	case name != "":
		return name
	case role != "":
		return role
	default:
		return strings.TrimSpace(stripNUL(pick.GetRef()))
	}
}

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}

func (svc *Service) loadAuthorizedBaseRevision(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	kind leapmuxv1.ArtifactKind,
	base *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
) (db.GetArtifactRevisionMetadataRow, leapmuxv1.ArtifactKind, error) {
	if err := svc.authorizeArtifactAddressFor(ctx, q, caller, base, launch); err != nil {
		return db.GetArtifactRevisionMetadataRow{}, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, err
	}
	row, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID, base.GetRef())
	if err != nil {
		return db.GetArtifactRevisionMetadataRow{}, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, err
	}
	if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
		kind = row.Kind
	}
	if kind != row.Kind {
		return db.GetArtifactRevisionMetadataRow{}, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, artifactInvalid("a revision must preserve the artifact kind")
	}
	return row, kind, nil
}

func (svc *Service) validateBaseHead(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	kind leapmuxv1.ArtifactKind,
	base *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
) (db.GetArtifactRevisionMetadataRow, error) {
	row, _, err := svc.loadAuthorizedBaseRevision(ctx, q, caller, kind, base, launch)
	if err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	head, err := q.GetArtifactHead(ctx, row.ArtifactFamily.ID)
	if err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	if head.ID != row.ArtifactRevision.ID {
		return db.GetArtifactRevisionMetadataRow{}, &rpcStatusError{code: codes.Aborted, message: "artifact base revision is no longer current"}
	}
	return row, nil
}

func writeArtifactSnapshotAndRevision(
	ctx context.Context,
	q *db.Queries,
	prepared preparedArtifactPublication,
	artifactID string,
	mode artifactPersistMode,
	now sqltime.SQLiteTime,
) (db.ArtifactRevision, error) {
	snapshotID := id.Generate()
	if err := createArtifactSnapshot(ctx, q, snapshotID, prepared.kind, prepared.document, prepared.snapshot); err != nil {
		return db.ArtifactRevision{}, err
	}
	if prov := prepared.provenance.GetBrowser(); prov != nil {
		if err := q.CreateArtifactSnapshotProvenance(ctx, db.CreateArtifactSnapshotProvenanceParams{
			SnapshotID:       snapshotID,
			CaptureKind:      int64(prov.GetCaptureKind()),
			BrowserTabID:     prov.GetTabId(),
			PageID:           prov.GetPageId(),
			SanitizedUrl:     prov.GetSanitizedUrl(),
			PageTitle:        prov.GetPageTitle(),
			ViewportWidth:    int64(prov.GetViewportWidth()),
			ViewportHeight:   int64(prov.GetViewportHeight()),
			ElementLabel:     prov.GetElementLabel(),
			CapturedAtUnixMs: prov.GetCapturedAtUnixMs(),
			ImageWidth:       int64(prov.GetImageWidth()),
			ImageHeight:      int64(prov.GetImageHeight()),
		}); err != nil {
			return db.ArtifactRevision{}, err
		}
	}
	if prov := prepared.provenance.GetComputer(); prov != nil {
		if err := q.CreateArtifactSnapshotComputerProvenance(ctx, db.CreateArtifactSnapshotComputerProvenanceParams{
			SnapshotID:       snapshotID,
			CaptureKind:      int64(prov.GetCaptureKind()),
			ComputerTabID:    prov.GetTabId(),
			DisplayID:        prov.GetDisplayId(),
			AppName:          prov.GetAppName(),
			WindowTitle:      prov.GetWindowTitle(),
			ElementLabel:     prov.GetElementLabel(),
			CapturedAtUnixMs: prov.GetCapturedAtUnixMs(),
			ImageWidth:       int64(prov.GetImageWidth()),
			ImageHeight:      int64(prov.GetImageHeight()),
		}); err != nil {
			return db.ArtifactRevision{}, err
		}
	}
	return q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: prepared.envelope.RevisionID, ArtifactID: artifactID, SnapshotID: snapshotID,
		Title: prepared.envelope.Title, Summary: prepared.envelope.Summary,
		AuthorAgentID: mode.authorAgentID, AuthorTerminalID: mode.authorTerminalID,
		WorkingDir: prepared.workingDir, SourcePath: prepared.sourcePath, CreatedAt: now,
	})
}

func recordArtifactPublicationReceiptAndLoad(
	ctx context.Context,
	q *db.Queries,
	owner userid.UserID,
	prepared preparedArtifactPublication,
	revisionID string,
	agentID, messageID sql.NullString,
) (db.GetArtifactRevisionMetadataRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.GetArtifactRevisionMetadataRow{}, errArtifactAccess
	}
	if err := q.CreateArtifactPublicationReceipt(ctx, db.CreateArtifactPublicationReceiptParams{
		CallerScope:   prepared.callerScope,
		RequestID:     prepared.requestID,
		AgentID:       agentID,
		RequestSha256: prepared.digest,
		RevisionID:    revisionID,
		MessageID:     messageID,
	}); err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	return q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: revisionID})
}

func (svc *Service) commitArtifactPublicationTx(
	ctx context.Context,
	caller channel.Caller,
	prepared preparedArtifactPublication,
	verifyInTx func(ctx context.Context, q *db.Queries) error,
	mode artifactPersistMode,
) (publishedArtifact, error) {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return publishedArtifact{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	receipt, err := loadArtifactPublication(ctx, q, caller.UserID, isDirectArtifactCaller(caller), prepared.callerScope, prepared.requestID, prepared.digest)
	if err != nil || receipt != nil {
		return publishedArtifact{view: receipt}, err
	}
	if verifyInTx != nil {
		if err := verifyInTx(ctx, q); err != nil {
			return publishedArtifact{}, err
		}
	}
	result, err := svc.persistArtifactPublication(ctx, q, caller, prepared, mode)
	if err != nil {
		return publishedArtifact{}, err
	}
	if err := tx.Commit(); err != nil {
		return publishedArtifact{}, err
	}
	result.committed = true
	return result, nil
}

func (svc *Service) directArtifactPrincipal() artifactPublicationPrincipal {
	return artifactPublicationPrincipal{
		readInput: svc.readDirectPublicationInput,
		prepare: func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, in artifactPublicationInput) (preparedArtifactPublication, error) {
			kind, err := svc.resolvePublicationKind(ctx, caller, in.kind, req.GetBase(), artifactLaunch{})
			if err != nil {
				return preparedArtifactPublication{}, err
			}
			workingDir := in.canonicalWorkingDir
			if workingDir == "" {
				workingDir = in.browserWorkingDir
			}
			return buildArtifactPublicationPayload(in, kind, workingDir, req)
		},
		commit: func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (publishedArtifact, error) {
			if !isDirectArtifactCaller(caller) || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
				return publishedArtifact{}, errArtifactAccess
			}
			return svc.commitArtifactPublicationTx(ctx, caller, prepared, nil, artifactPersistMode{
				retainedInLibrary: 1,
			})
		},
	}
}

func (svc *Service) terminalArtifactPrincipal(launch artifactLaunch) artifactPublicationPrincipal {
	callerScope := "terminal:" + launch.terminalID
	return artifactPublicationPrincipal{
		readInput: func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
			return svc.readInlinePublicationInput(ctx, caller, req, callerScope)
		},
		preflight: func(caller channel.Caller) error {
			if svc.artifactLaunch(caller).terminalID == "" {
				return errArtifactAccess
			}
			return nil
		},
		prepare: func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, in artifactPublicationInput) (preparedArtifactPublication, error) {
			termRow, err := openArtifactTerminal(ctx, svc.Queries, launch.terminalID)
			if err != nil {
				return preparedArtifactPublication{}, err
			}
			workingDir := in.canonicalWorkingDir
			if workingDir == "" && termRow.WorkingDir != "" {
				workingDir = pathutil.CanonicalizeAbsent(termRow.WorkingDir)
			}
			if workingDir == "" {
				workingDir = in.browserWorkingDir
			}
			kind, err := svc.resolvePublicationKind(ctx, caller, in.kind, req.GetBase(), launch)
			if err != nil {
				return preparedArtifactPublication{}, err
			}
			return buildArtifactPublicationPayload(in, kind, workingDir, req)
		},
		commit: func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (publishedArtifact, error) {
			var result publishedArtifact
			err := svc.runTerminalPublication(caller, launch.terminalID, func(currentLaunch artifactLaunch) error {
				var err error
				result, err = svc.commitArtifactPublicationTx(
					ctx, caller, prepared,
					func(ctx context.Context, q *db.Queries) error {
						_, err := openArtifactTerminal(ctx, q, currentLaunch.terminalID)
						return err
					},
					terminalArtifactPersistMode(currentLaunch),
				)
				return err
			})
			return result, err
		},
	}
}

func terminalArtifactPersistMode(launch artifactLaunch) artifactPersistMode {
	return artifactPersistMode{launch: launch, authorTerminalID: launch.terminalID, retainedInLibrary: 1}
}

func (svc *Service) agentArtifactPrincipal(launch artifactLaunch) artifactPublicationPrincipal {
	callerScope := "agent:" + launch.agentID
	var turn *providerTurnAdmission
	return artifactPublicationPrincipal{
		readInput: func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
			return svc.readInlinePublicationInput(ctx, caller, req, callerScope)
		},
		preflight: func(caller channel.Caller) error {
			turn = svc.Output.captureArtifactTurn(caller.SourceTabID)
			if svc.artifactLaunch(caller).agentID == "" {
				return errArtifactAccess
			}
			return nil
		},
		readyForWrite: func() error {
			if turn == nil {
				return artifactTurnEnded()
			}
			return nil
		},
		prepare: func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, in artifactPublicationInput) (preparedArtifactPublication, error) {
			return svc.prepareAgentArtifactPublication(ctx, caller, req, in, turn)
		},
		commit: func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (publishedArtifact, error) {
			return svc.commitAgentArtifactPublication(ctx, caller, turn, prepared)
		},
		afterCommit: func(caller channel.Caller) {
			svc.Watchers.DrainAgentEvents(caller.SourceTabID)
		},
	}
}

// resolvePublicationKind authorizes the base and takes its kind. Without a base,
// buildPublicationInput or the browser capture already resolved the kind.
func (svc *Service) resolvePublicationKind(
	ctx context.Context,
	caller channel.Caller,
	kind leapmuxv1.ArtifactKind,
	base *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
) (leapmuxv1.ArtifactKind, error) {
	if base == nil {
		return kind, nil
	}
	_, resolvedKind, err := svc.loadAuthorizedBaseRevision(ctx, svc.Queries, caller, kind, base, launch)
	return resolvedKind, err
}

func buildArtifactPublicationPayload(
	in artifactPublicationInput,
	kind leapmuxv1.ArtifactKind,
	canonicalWorkingDir string,
	req *leapmuxv1.PublishArtifactRequest,
) (preparedArtifactPublication, error) {
	var (
		doc artifact.Document
		err error
	)
	if in.validatedDoc != nil && in.validatedKind == kind {
		doc = *in.validatedDoc
	} else {
		doc, err = artifact.ValidateSource(kind, in.source, in.mediaType, in.fileName)
		if err != nil {
			return preparedArtifactPublication{}, err
		}
	}
	title := in.title
	if title == "" {
		title = doc.Title
		if title == "" {
			title = doc.FileName
		}
	}
	summary := in.summary
	if summary == "" {
		summary = doc.Summary
	}
	if err := artifact.ValidateMetadata(title, summary); err != nil {
		return preparedArtifactPublication{}, err
	}
	snapshot, err := artifact.EncodeSnapshot(in.source)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	envelope := artifactPublicationPayload{
		ArtifactID: id.Generate(), RevisionID: id.Generate(), Ordinal: 1,
		Kind: artifact.KindToken(kind), Title: title, Summary: summary, Inline: doc.Inline,
		MediaType: doc.MediaType, FileName: doc.FileName, SourceSize: len(in.source),
		Provenance: artifactPublicationProvenanceFromProto(in.provenance),
	}
	return preparedArtifactPublication{
		envelope: envelope, document: doc, snapshot: snapshot, kind: kind,
		requestID: req.GetRequestId(), digest: in.digest, base: req.GetBase(),
		sourcePath: in.canonicalSourcePath, workingDir: canonicalWorkingDir, callerScope: in.callerScope,
		provenance: in.provenance, fork: req.GetFork(), parentGroupID: req.GetParentGroupId(),
		groupRelativePath: req.GetGroupRelativePath(), suppressCard: req.GetSuppressCard(),
	}, nil
}

func (h *OutputHandler) captureArtifactTurn(agentID string) *providerTurnAdmission {
	mutation := h.transcriptMutationMutex(agentID)
	mutation.RLock()
	defer mutation.RUnlock()
	sink := h.sinkForAgent(agentID)
	value, exists := h.activity.Load(agentID)
	if !exists || sink == nil || sink.rootAgentID != agentID {
		return nil
	}
	activity := value.(*agentActivity)
	activity.mu.Lock()
	defer activity.mu.Unlock()
	admission := &providerTurnAdmission{
		sink: sink, activity: activity, scope: activity.scope, publisher: sink.turnPublisherSink(),
		session: sink.currentMessageSessionFact(), sequence: activity.turnSeq,
		state: agent.TurnState{Active: activity.turnActive, Steerable: activity.turnSteerable},
	}
	if !admission.state.Active || !admission.currentLocked(true) {
		return nil
	}
	return admission
}

func artifactTurnEnded() error {
	return &rpcStatusError{code: codes.FailedPrecondition, message: "publication requires the same active agent turn"}
}

func (svc *Service) prepareAgentArtifactPublication(
	ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest,
	in artifactPublicationInput, turn *providerTurnAdmission,
) (preparedArtifactPublication, error) {
	kind := in.kind
	agentRow, err := openArtifactAgent(ctx, svc.Queries, caller.SourceTabID)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	workingDir := in.canonicalWorkingDir
	if workingDir == "" && agentRow.WorkingDir != "" {
		workingDir = pathutil.CanonicalizeAbsent(agentRow.WorkingDir)
	}
	if workingDir == "" {
		workingDir = in.browserWorkingDir
	}
	artifactID := id.Generate()
	ordinal := int64(1)
	if base := req.GetBase(); base != nil {
		row, resolvedKind, err := svc.loadAuthorizedBaseRevision(ctx, svc.Queries, caller, kind, base, svc.artifactLaunch(caller))
		if err != nil {
			return preparedArtifactPublication{}, err
		}
		kind = resolvedKind
		if !shouldForkRevision(base, req.GetFork()) {
			artifactID = row.ArtifactFamily.ID
			ordinal = row.ArtifactRevision.Ordinal + 1
		}
	}
	prepared, err := buildArtifactPublicationPayload(in, kind, workingDir, req)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	prepared.envelope.ArtifactID = artifactID
	prepared.envelope.Ordinal = ordinal
	if prepared.suppressCard {
		return prepared, nil
	}
	content, err := json.Marshal(artifactPublicationEnvelope{Publication: prepared.envelope})
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	prepared.write = svc.Output.prepareMessageWithSpanLines(agentRow.ID, agentRow.AgentProvider,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX,
		agent.MessageContent{Original: content, AgentSessionID: turn.session.id},
		agent.SpanInfo{}, 0, 0, "[]")
	return prepared, nil
}

func openArtifactAgent(ctx context.Context, q *db.Queries, agentID string) (db.Agent, error) {
	row, err := q.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.ClosedAt.Valid || row.WorkspaceArchived || row.ParentAgentID.Valid)) {
		return db.Agent{}, artifactTurnEnded()
	}
	return row, err
}

func openArtifactTerminal(ctx context.Context, q *db.Queries, terminalID string) (db.Terminal, error) {
	row, err := q.GetTerminal(ctx, terminalID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.ClosedAt.Valid || row.WorkspaceArchived)) {
		return db.Terminal{}, errArtifactAccess
	}
	return row, err
}

// runAgentPublication prevents a turn change and IPC retirement from slipping
// between admission and commit. publish starts after the commit, with the root
// mutation lease still holding transcript order.
func (svc *Service) runAgentPublication(caller channel.Caller, turn *providerTurnAdmission, commit func(artifactLaunch) error, publish func()) error {
	mutation := svc.Output.transcriptMutationMutex(caller.SourceTabID)
	mutation.RLock()
	defer mutation.RUnlock()
	err := func() error {
		turn.activity.mu.Lock()
		defer turn.activity.mu.Unlock()
		unlock := svc.agentCleanups.lockTab(caller.SourceTabID)
		defer unlock()
		svc.agentCleanups.mu.Lock()
		launch := svc.agentCleanups.artifactLaunchLocked(caller)
		svc.agentCleanups.mu.Unlock()
		if launch.agentID == "" || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
			return errArtifactAccess
		}
		return commit(launch)
	}()
	if err != nil {
		return err
	}
	publish()
	return nil
}

// verifyAgentPublication checks inside the transaction that the captured turn still
// runs and that its agent accepts a publication.
func verifyAgentPublication(ctx context.Context, q *db.Queries, caller channel.Caller, turn *providerTurnAdmission) error {
	if !turn.currentLocked(true) {
		return artifactTurnEnded()
	}
	_, err := openArtifactAgent(ctx, q, caller.SourceTabID)
	return err
}

// runTerminalPublication keeps the launch of a terminal fixed during the commit.
func (svc *Service) runTerminalPublication(caller channel.Caller, terminalID string, commit func(artifactLaunch) error) error {
	unlock := svc.terminalCleanups.lockTab(terminalID)
	defer unlock()
	svc.terminalCleanups.mu.Lock()
	launch := svc.terminalCleanups.artifactLaunchLocked(caller)
	svc.terminalCleanups.mu.Unlock()
	if launch.terminalID == "" || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return errArtifactAccess
	}
	return commit(launch)
}

func (svc *Service) commitAgentArtifactPublication(ctx context.Context, caller channel.Caller, turn *providerTurnAdmission, prepared preparedArtifactPublication) (publishedArtifact, error) {
	var result publishedArtifact
	err := svc.runAgentPublication(caller, turn, func(launch artifactLaunch) error {
		var err error
		result, err = svc.commitArtifactPublicationTx(
			ctx, caller, prepared,
			func(ctx context.Context, q *db.Queries) error { return verifyAgentPublication(ctx, q, caller, turn) },
			agentArtifactPersistMode(launch, prepared.suppressCard),
		)
		return err
	}, func() {
		if result.committed && !prepared.suppressCard {
			svc.Output.publishMessageWrite(prepared.write, result.view.GetOrigin().GetMessageSeq())
		}
	})
	return result, err
}

// agentArtifactPersistMode keeps an artifact without a chat card in the library,
// because no message refers to it and the retention sweep would delete it.
func agentArtifactPersistMode(launch artifactLaunch, suppressCard bool) artifactPersistMode {
	mode := artifactPersistMode{launch: launch, authorAgentID: launch.agentID, emitAgentMessage: !suppressCard}
	if suppressCard {
		mode.retainedInLibrary = 1
	}
	return mode
}

func (svc *Service) persistArtifactPublication(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	prepared preparedArtifactPublication,
	mode artifactPersistMode,
) (publishedArtifact, error) {
	envelope := prepared.envelope
	now := sqltime.NewSQLiteTime(svc.Clock.Now())
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return publishedArtifact{}, errArtifactAccess
	}
	derivedFrom := ""
	appendExisting := false
	var placement artifactGroupPlacement
	if base := prepared.base; base != nil {
		row, err := svc.validateBaseHead(ctx, q, caller, prepared.kind, base, mode.launch)
		if err != nil {
			return publishedArtifact{}, err
		}
		if shouldForkRevision(base, prepared.fork) {
			derivedFrom = row.ArtifactRevision.ID
		} else {
			appendExisting = true
			envelope.ArtifactID = row.ArtifactFamily.ID
			placement.rootGroupID = row.ArtifactFamily.RootGroupID
			if row.ArtifactFamily.ParentGroupID.Valid {
				if err := prepareGroupedRevision(ctx, q, caller.UserID, row.ArtifactFamily,
					row.UncompressedSize, int64(prepared.snapshot.UncompressedSize)); err != nil {
					return publishedArtifact{}, err
				}
			}
		}
	}
	if !appendExisting {
		if prepared.parentGroupID != "" {
			var err error
			placement, err = svc.placeArtifactInGroup(ctx, q, caller, prepared)
			if err != nil {
				return publishedArtifact{}, err
			}
		}
		retained := mode.retainedInLibrary
		if placement.rootGroupID != "" {
			// The root group owns the retention of the whole tree.
			retained = 0
		}
		if err := q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: envelope.ArtifactID, OwnerUserID: ownerID,
			AuthorAgentID: mode.authorAgentID, AuthorTerminalID: mode.authorTerminalID,
			SourcePath: prepared.sourcePath, WorkingDir: prepared.workingDir,
			RetainedInLibrary: retained, DerivedFromRevisionID: derivedFrom, CreatedAt: now,
			ParentGroupID: placement.parentGroupID, RootGroupID: placement.rootGroupID,
			GroupRelativePath: placement.relativePath, GroupSortOrder: placement.sortOrder,
		}); err != nil {
			return publishedArtifact{}, err
		}
	} else {
		if mode.retainedInLibrary == 1 {
			if err := q.MarkArtifactFamilyRetainedInLibrary(ctx, db.MarkArtifactFamilyRetainedInLibraryParams{
				OwnerUserID: ownerID, ID: envelope.ArtifactID,
				SourcePath: prepared.sourcePath, WorkingDir: prepared.workingDir,
			}); err != nil {
				return publishedArtifact{}, err
			}
		}
		if _, err := q.UnhideArtifactFamily(ctx, db.UnhideArtifactFamilyParams{
			OwnerUserID: ownerID, ID: envelope.ArtifactID,
		}); err != nil {
			return publishedArtifact{}, err
		}
	}
	if placement.rootGroupID != "" && mode.retainedInLibrary == 1 {
		if err := q.MarkArtifactGroupRetainedInLibrary(ctx, db.MarkArtifactGroupRetainedInLibraryParams{
			OwnerUserID: ownerID, RootGroupID: placement.rootGroupID,
		}); err != nil {
			return publishedArtifact{}, err
		}
	}
	revision, err := writeArtifactSnapshotAndRevision(ctx, q, prepared, envelope.ArtifactID, mode, now)
	if err != nil {
		return publishedArtifact{}, err
	}
	// A receipt of an agent goes with the agent, also when the turn shows no card.
	receiptAgent := sql.NullString{String: mode.authorAgentID, Valid: mode.authorAgentID != ""}
	if mode.emitAgentMessage {
		if revision.Ordinal != envelope.Ordinal || envelope.ArtifactID != prepared.envelope.ArtifactID {
			return publishedArtifact{}, errors.New("publication became inconsistent with the artifact revision")
		}
		seq, err := createMessageRow(ctx, q, prepared.write.params)
		if err != nil {
			return publishedArtifact{}, err
		}
		messageID := prepared.write.params.ID
		if err := q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
			MessageID: messageID, BlockLocator: "published", RevisionID: revision.ID,
		}); err != nil {
			return publishedArtifact{}, err
		}
		row, err := recordArtifactPublicationReceiptAndLoad(
			ctx, q, caller.UserID, prepared, revision.ID,
			receiptAgent, sql.NullString{String: messageID, Valid: true},
		)
		if err != nil {
			return publishedArtifact{}, err
		}
		return publishedArtifact{
			view:        artifactMessageView(row, isDirectArtifactCaller(caller), caller.SourceTabID, messageID, seq),
			rootGroupID: placement.rootGroupID,
		}, nil
	}
	row, err := recordArtifactPublicationReceiptAndLoad(
		ctx, q, caller.UserID, prepared, revision.ID, receiptAgent, sql.NullString{},
	)
	if err != nil {
		return publishedArtifact{}, err
	}
	return publishedArtifact{view: artifactLibraryView(row, isDirectArtifactCaller(caller)), rootGroupID: placement.rootGroupID}, nil
}

// loadArtifactPublication returns the result of an earlier publication with the same
// request ID, or nil when there is none. direct tells that the caller is the owner.
func loadArtifactPublication(ctx context.Context, q *db.Queries, owner userid.UserID, direct bool, callerScope, requestID string, digest []byte) (*leapmuxv1.ArtifactRevisionView, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	receipt, err := q.GetArtifactPublicationReceipt(ctx, db.GetArtifactPublicationReceiptParams{
		CallerScope: callerScope, RequestID: requestID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(receipt.RequestSha256, digest) {
		return nil, &rpcStatusError{code: codes.AlreadyExists, message: "the request ID already identifies a different publication"}
	}
	row, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: receipt.RevisionID})
	if err != nil {
		return nil, err
	}
	if receipt.MessageID.Valid && receipt.AgentID.Valid {
		message, err := q.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{AgentID: receipt.AgentID.String, ID: receipt.MessageID.String})
		if err != nil {
			return nil, err
		}
		return artifactMessageView(row, direct, message.AgentID, message.ID, message.Seq), nil
	}
	return artifactLibraryView(row, direct), nil
}
