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
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/id"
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
	info, err := os.Stat(canonical)
	if err != nil {
		return nil, "", mapArtifactPathError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", artifactInvalid("artifact source path must be a regular file")
	}
	if info.Size() > int64(contracts.MaxArtifactSourceBytes) {
		return nil, "", artifactInvalid("artifact source exceeds the artifact size limit")
	}
	file, err := os.Open(canonical)
	if err != nil {
		return nil, "", mapArtifactPathError(err)
	}
	defer func() { _ = file.Close() }()
	fInfo, err := file.Stat()
	if err != nil {
		return nil, "", mapArtifactPathError(err)
	}
	if !fInfo.Mode().IsRegular() {
		return nil, "", artifactInvalid("artifact source path must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, contracts.MaxArtifactSourceBytes+1))
	if err != nil {
		return nil, "", mapArtifactPathError(err)
	}
	if len(data) == 0 || len(data) > contracts.MaxArtifactSourceBytes {
		return nil, "", artifactInvalid("artifact source must have between 1 and the artifact size limit bytes")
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
	commit        func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactRevisionView, bool, error)
	afterCommit   func(caller channel.Caller, result *leapmuxv1.ArtifactRevisionView)
}

type artifactPersistMode struct {
	launch            artifactLaunch
	direct            bool
	authorAgentID     string
	authorTerminalID  string
	retainedInLibrary int64
	emitAgentMessage  bool
}

func (svc *Service) publishArtifactRevision(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactRevisionView, error) {
	if caller.UserID.IsZero() || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return nil, errArtifactAccess
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) {
		return nil, errArtifactAccess
	}
	if isDirectArtifactCaller(caller) {
		return svc.runArtifactPublication(ctx, caller, req, svc.directArtifactPrincipal())
	}
	launch := svc.artifactLaunch(caller)
	if !launch.valid() {
		return nil, errArtifactAccess
	}
	if launch.terminalID != "" {
		return svc.runArtifactPublication(ctx, caller, req, svc.terminalArtifactPrincipal(launch))
	}
	return svc.runArtifactPublication(ctx, caller, req, svc.agentArtifactPrincipal(launch))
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
	receipt, err := loadArtifactPublication(ctx, svc.Queries, caller.UserID, in.callerScope, req.GetRequestId(), in.digest)
	if err != nil || receipt != nil {
		return receipt, err
	}
	if principal.readyForWrite != nil {
		if err := principal.readyForWrite(); err != nil {
			return nil, err
		}
	}
	if req.GetBrowserCapture() != nil {
		in, err = svc.resolveBrowserCapture(ctx, caller, req, in)
		if err != nil {
			return nil, err
		}
	}
	prepared, err := principal.prepare(ctx, caller, req, in)
	if err != nil {
		return nil, err
	}
	result, committed, err := principal.commit(ctx, caller, prepared)
	if committed {
		svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, result.GetRevision().GetRef().GetArtifactId())
		if principal.afterCommit != nil {
			principal.afterCommit(caller, result)
		}
	}
	return result, err
}

func (svc *Service) canonicalizePublicationPaths(rawSourcePath, rawWorkingDir string) (string, string, error) {
	canonicalSourcePath, err := svc.canonicalizeOptionalArtifactPath(rawSourcePath)
	if err != nil {
		return "", "", err
	}
	canonicalWorkingDir, err := svc.canonicalizeOptionalArtifactPath(rawWorkingDir)
	if err != nil {
		return "", "", err
	}
	return canonicalSourcePath, canonicalWorkingDir, nil
}

func (svc *Service) readInlinePublicationInput(caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, callerScope string) (artifactPublicationInput, error) {
	if req.GetBrowserCapture() != nil {
		return svc.readBrowserCapturePublicationInput(caller, req, callerScope)
	}
	if err := validateArtifactRequestID(req.GetRequestId()); err != nil {
		return artifactPublicationInput{}, err
	}
	// Local-control callers must supply source bytes inline; never read source_path from disk.
	if len(req.GetSource()) == 0 || len(req.GetSource()) > contracts.MaxArtifactSourceBytes {
		return artifactPublicationInput{}, artifactInvalid("publication requires a request ID of at most 80 characters and source within the artifact size limit")
	}
	canonicalSourcePath, canonicalWorkingDir, err := svc.canonicalizePublicationPaths(req.GetSourcePath(), req.GetWorkingDir())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	provenance, err := svc.parseOptionalBrowserProvenance(caller, req)
	if err != nil {
		return artifactPublicationInput{}, err
	}
	digest, err := artifactPublicationDigest(req, req.GetKind(), req.GetFileName(), canonicalSourcePath, canonicalWorkingDir, req.GetSource())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	return artifactPublicationInput{
		source:              req.GetSource(),
		kind:                req.GetKind(),
		mediaType:           req.GetMediaType(),
		fileName:            req.GetFileName(),
		title:               req.GetTitle(),
		summary:             req.GetSummary(),
		canonicalSourcePath: canonicalSourcePath,
		canonicalWorkingDir: canonicalWorkingDir,
		callerScope:         callerScope,
		digest:              digest,
		provenance:          provenance,
	}, nil
}

func (svc *Service) readDirectPublicationInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
	callerScope := "user:" + caller.UserID.String()
	if req.GetBrowserCapture() != nil {
		return svc.readBrowserCapturePublicationInput(caller, req, callerScope)
	}
	if err := validateArtifactRequestID(req.GetRequestId()); err != nil {
		return artifactPublicationInput{}, err
	}
	source := req.GetSource()
	canonicalSourcePath := ""
	fileName := req.GetFileName()
	kind := req.GetKind()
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
	if fileName == "" && canonicalSourcePath != "" {
		fileName = filepath.Base(canonicalSourcePath)
	}
	canonicalWorkingDir, err := svc.canonicalizeOptionalArtifactPath(req.GetWorkingDir())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	provenance, err := svc.parseOptionalBrowserProvenance(caller, req)
	if err != nil {
		return artifactPublicationInput{}, err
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

func (svc *Service) parseOptionalBrowserProvenance(caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (*leapmuxv1.ArtifactProvenance, error) {
	prov := req.GetBrowserProvenance()
	if prov == nil {
		return nil, nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ) {
		return nil, browserRefusal(codes.PermissionDenied, "attaching browser provenance needs the browser:read permission")
	}
	kind := prov.GetCaptureKind()
	if browserCaptureKindToken(kind) == "" {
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
		return browserCaptureSpec{
			requiredScope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			expectedKind:  leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
			label:         "browser recording frame capture",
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

func (svc *Service) readBrowserCapturePublicationInput(caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, callerScope string) (artifactPublicationInput, error) {
	if err := validateArtifactRequestID(req.GetRequestId()); err != nil {
		return artifactPublicationInput{}, err
	}
	if len(req.GetSource()) > 0 || req.GetSourcePath() != "" {
		return artifactPublicationInput{}, artifactInvalid("browser_capture cannot be combined with source or source_path")
	}
	if req.GetBrowserProvenance() != nil {
		return artifactPublicationInput{}, artifactInvalid("browser_capture cannot be combined with browser_provenance")
	}
	capture := req.GetBrowserCapture()
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_READ) {
		return artifactPublicationInput{}, browserRefusal(codes.PermissionDenied, "publishing a browser capture needs the browser:read permission")
	}
	spec, err := browserCaptureSpecFor(capture)
	if err != nil {
		return artifactPublicationInput{}, err
	}
	if !caller.Allows(spec.requiredScope) {
		token, _ := authscope.Token(spec.requiredScope)
		return artifactPublicationInput{}, browserRefusal(codes.PermissionDenied, "capturing a %s needs the %s permission", spec.label, token)
	}
	reqKind := req.GetKind()
	if spec.expectedKind != leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
		if err := requireCaptureKind(reqKind, spec.expectedKind, spec.label); err != nil {
			return artifactPublicationInput{}, err
		}
	} else if reqKind != leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
		if _, ok := leapmuxv1.ArtifactKind_name[int32(reqKind)]; !ok {
			return artifactPublicationInput{}, artifactInvalid("artifact kind is invalid")
		}
	}
	canonicalWorkingDir, err := svc.canonicalizeOptionalArtifactPath(req.GetWorkingDir())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	digest, err := artifactBrowserCaptureDigest(req, canonicalWorkingDir)
	if err != nil {
		return artifactPublicationInput{}, err
	}
	return artifactPublicationInput{
		kind:                reqKind,
		mediaType:           req.GetMediaType(),
		fileName:            req.GetFileName(),
		title:               req.GetTitle(),
		summary:             req.GetSummary(),
		canonicalWorkingDir: canonicalWorkingDir,
		callerScope:         callerScope,
		digest:              digest,
	}, nil
}

func artifactBrowserCaptureDigest(req *leapmuxv1.PublishArtifactRequest, canonicalWorkingDir string) ([]byte, error) {
	base, err := proto.MarshalOptions{Deterministic: true}.Marshal(req.GetBase())
	if err != nil {
		return nil, err
	}
	capture, err := proto.MarshalOptions{Deterministic: true}.Marshal(req.GetBrowserCapture())
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	for _, part := range [][]byte{
		[]byte("browser_capture:v1"),
		binary.BigEndian.AppendUint32(nil, uint32(req.GetKind())),
		[]byte(req.GetMediaType()),
		[]byte(req.GetFileName()),
		[]byte(req.GetTitle()),
		[]byte(req.GetSummary()),
		[]byte(canonicalWorkingDir),
		base,
		capture,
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
		frame, capErr := call.session.ReadRecordingFrame(call.ctx, source.RecordingFrame.GetRecordingId(), source.RecordingFrame.GetFrameIndex())
		if err := browserCaptureError(call.ctx, capErr); err != nil {
			return in, err
		}
		in.source = frame.GetJpeg()
		in.kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE
		if in.mediaType == "" {
			in.mediaType = "image/jpeg"
		}
		if in.fileName == "" {
			in.fileName = fmt.Sprintf("recording-frame-%d.jpg", frame.GetIndex())
		}
		if in.title == "" {
			in.title = fmt.Sprintf("Recording frame %d", frame.GetIndex()+1)
		}
		capturedAt := frame.GetTimeUnixMs()
		if capturedAt <= 0 {
			capturedAt = nowMs
		}
		imgW, imgH := decodeImageDimensions(frame.GetJpeg())
		in.provenance = buildBrowserProvenance(browserProvenanceSpec{
			captureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_FRAME,
			tabID:            call.tabID,
			capturedAtUnixMs: capturedAt,
			imageWidth:       imgW,
			imageHeight:      imgH,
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
	b := prov.GetBrowser()
	if b == nil {
		return nil
	}
	token := browserCaptureKindToken(b.GetCaptureKind())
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

func browserCaptureKindToken(kind leapmuxv1.ArtifactBrowserCaptureKind) string {
	if kind == leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_UNSPECIFIED {
		return ""
	}
	name, ok := leapmuxv1.ArtifactBrowserCaptureKind_name[int32(kind)]
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(name, "ARTIFACT_BROWSER_CAPTURE_KIND_"))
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

func (svc *Service) loadVerifiedBaseHeadForCommit(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	launch artifactLaunch,
	prepared preparedArtifactPublication,
) (db.GetArtifactRevisionMetadataRow, error) {
	return svc.validateBaseHead(ctx, q, caller, prepared.kind, prepared.base, launch)
}

func writeArtifactSnapshotAndRevision(
	ctx context.Context,
	q *db.Queries,
	prepared preparedArtifactPublication,
	artifactID string,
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
	return q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: prepared.envelope.RevisionID, ArtifactID: artifactID, SnapshotID: snapshotID,
		Title: prepared.envelope.Title, Summary: prepared.envelope.Summary, CreatedAt: now,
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
) (*leapmuxv1.ArtifactRevisionView, bool, error) {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	receipt, err := loadArtifactPublication(ctx, q, caller.UserID, prepared.callerScope, prepared.requestID, prepared.digest)
	if err != nil || receipt != nil {
		return receipt, false, err
	}
	if verifyInTx != nil {
		if err := verifyInTx(ctx, q); err != nil {
			return nil, false, err
		}
	}
	view, err := svc.persistArtifactPublication(ctx, q, caller, prepared, mode)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return view, true, nil
}

func (svc *Service) directArtifactPrincipal() artifactPublicationPrincipal {
	return artifactPublicationPrincipal{
		readInput: svc.readDirectPublicationInput,
		prepare: func(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, in artifactPublicationInput) (preparedArtifactPublication, error) {
			kind := in.kind
			if req.GetBase() != nil {
				var err error
				kind, err = svc.resolvePublicationKind(ctx, caller, kind, req.GetBase(), artifactLaunch{}, in.canonicalSourcePath)
				if err != nil {
					return preparedArtifactPublication{}, err
				}
			}
			workingDir := in.canonicalWorkingDir
			if workingDir == "" {
				workingDir = in.browserWorkingDir
			}
			return buildArtifactPublicationPayload(in, kind, workingDir, req)
		},
		commit: func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactRevisionView, bool, error) {
			if !isDirectArtifactCaller(caller) || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
				return nil, false, errArtifactAccess
			}
			return svc.commitArtifactPublicationTx(ctx, caller, prepared, nil, artifactPersistMode{
				direct:            true,
				retainedInLibrary: 1,
			})
		},
	}
}

func (svc *Service) terminalArtifactPrincipal(launch artifactLaunch) artifactPublicationPrincipal {
	callerScope := "terminal:" + launch.terminalID
	return artifactPublicationPrincipal{
		readInput: func(_ context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
			return svc.readInlinePublicationInput(caller, req, callerScope)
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
			kind, err := svc.resolvePublicationKind(ctx, caller, in.kind, req.GetBase(), launch, "")
			if err != nil {
				return preparedArtifactPublication{}, err
			}
			return buildArtifactPublicationPayload(in, kind, workingDir, req)
		},
		commit: func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactRevisionView, bool, error) {
			unlock := svc.terminalCleanups.lockTab(launch.terminalID)
			defer unlock()
			svc.terminalCleanups.mu.Lock()
			currentLaunch := svc.terminalCleanups.artifactLaunchLocked(caller)
			svc.terminalCleanups.mu.Unlock()
			if currentLaunch.terminalID == "" || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
				return nil, false, errArtifactAccess
			}
			return svc.commitArtifactPublicationTx(
				ctx, caller, prepared,
				func(ctx context.Context, q *db.Queries) error {
					_, err := openArtifactTerminal(ctx, q, currentLaunch.terminalID)
					return err
				},
				artifactPersistMode{
					launch:            currentLaunch,
					authorTerminalID:  currentLaunch.terminalID,
					retainedInLibrary: 1,
				},
			)
		},
	}
}

func (svc *Service) agentArtifactPrincipal(launch artifactLaunch) artifactPublicationPrincipal {
	callerScope := "agent:" + launch.agentID
	var turn *providerTurnAdmission
	return artifactPublicationPrincipal{
		readInput: func(_ context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
			return svc.readInlinePublicationInput(caller, req, callerScope)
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
		commit: func(ctx context.Context, caller channel.Caller, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactRevisionView, bool, error) {
			return svc.commitAgentArtifactPublication(ctx, caller, turn, prepared)
		},
		afterCommit: func(caller channel.Caller, _ *leapmuxv1.ArtifactRevisionView) {
			svc.Watchers.DrainAgentEvents(caller.SourceTabID)
		},
	}
}

func (svc *Service) resolvePublicationKind(
	ctx context.Context,
	caller channel.Caller,
	kind leapmuxv1.ArtifactKind,
	base *leapmuxv1.ArtifactAddress,
	launch artifactLaunch,
	canonicalSourcePath string,
) (leapmuxv1.ArtifactKind, error) {
	if base != nil {
		_, resolvedKind, err := svc.loadAuthorizedBaseRevision(ctx, svc.Queries, caller, kind, base, launch)
		return resolvedKind, err
	}
	if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED && canonicalSourcePath != "" {
		if inferred, ok := artifact.InferKindFromPath(canonicalSourcePath); ok {
			return inferred, nil
		}
		return leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, nil
	}
	return kind, nil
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
		provenance: in.provenance,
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
		if row.ArtifactFamily.AuthorAgentID == agentRow.ID {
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

// commitAgentArtifactPublication prevents a turn change and IPC retirement from
// slipping between admission and commit. Event delivery starts after commit,
// with the root mutation lease still holding transcript order.
func (svc *Service) commitAgentArtifactPublication(ctx context.Context, caller channel.Caller, turn *providerTurnAdmission, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactRevisionView, bool, error) {
	mutation := svc.Output.transcriptMutationMutex(caller.SourceTabID)
	mutation.RLock()
	defer mutation.RUnlock()
	result, committed, err := func() (*leapmuxv1.ArtifactRevisionView, bool, error) {
		turn.activity.mu.Lock()
		defer turn.activity.mu.Unlock()
		unlock := svc.agentCleanups.lockTab(caller.SourceTabID)
		defer unlock()
		svc.agentCleanups.mu.Lock()
		launch := svc.agentCleanups.artifactLaunchLocked(caller)
		svc.agentCleanups.mu.Unlock()
		if launch.agentID == "" || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
			return nil, false, errArtifactAccess
		}
		return svc.commitArtifactPublicationTx(
			ctx, caller, prepared,
			func(ctx context.Context, q *db.Queries) error {
				if !turn.currentLocked(true) {
					return artifactTurnEnded()
				}
				_, err := openArtifactAgent(ctx, q, caller.SourceTabID)
				return err
			},
			artifactPersistMode{
				launch:           launch,
				authorAgentID:    caller.SourceTabID,
				emitAgentMessage: true,
			},
		)
	}()
	if committed {
		svc.Output.publishMessageWrite(prepared.write, result.GetOrigin().GetMessageSeq())
	}
	return result, committed, err
}

func (svc *Service) persistArtifactPublication(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	prepared preparedArtifactPublication,
	mode artifactPersistMode,
) (*leapmuxv1.ArtifactRevisionView, error) {
	envelope := prepared.envelope
	now := sqltime.NewSQLiteTime(svc.Clock.Now())
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, errArtifactAccess
	}
	derivedFrom := ""
	appendExisting := false
	if base := prepared.base; base != nil {
		row, err := svc.loadVerifiedBaseHeadForCommit(ctx, q, caller, mode.launch, prepared)
		if err != nil {
			return nil, err
		}
		switch {
		case mode.emitAgentMessage:
			appendExisting = row.ArtifactFamily.ID == envelope.ArtifactID
		case mode.direct, mode.authorTerminalID != "" && row.ArtifactFamily.AuthorTerminalID == mode.authorTerminalID:
			// Direct owners can revise any owned family in place; terminal callers
			// revise in place only on families they authored and otherwise derive.
			envelope.ArtifactID = row.ArtifactFamily.ID
			appendExisting = true
		}
		if !appendExisting {
			derivedFrom = row.ArtifactRevision.ID
		}
	}
	if !appendExisting {
		if err := q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: envelope.ArtifactID, OwnerUserID: ownerID,
			AuthorAgentID: mode.authorAgentID, AuthorTerminalID: mode.authorTerminalID,
			SourcePath: prepared.sourcePath, WorkingDir: prepared.workingDir,
			RetainedInLibrary: mode.retainedInLibrary, DerivedFromRevisionID: derivedFrom, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
	} else {
		if mode.retainedInLibrary == 1 {
			if err := q.MarkArtifactFamilyRetainedInLibrary(ctx, db.MarkArtifactFamilyRetainedInLibraryParams{
				OwnerUserID: ownerID, ID: envelope.ArtifactID,
				SourcePath: prepared.sourcePath, WorkingDir: prepared.workingDir,
			}); err != nil {
				return nil, err
			}
		}
		if _, err := q.UnhideArtifactFamily(ctx, db.UnhideArtifactFamilyParams{
			OwnerUserID: ownerID, ID: envelope.ArtifactID,
		}); err != nil {
			return nil, err
		}
	}
	revision, err := writeArtifactSnapshotAndRevision(ctx, q, prepared, envelope.ArtifactID, now)
	if err != nil {
		return nil, err
	}
	if mode.emitAgentMessage {
		if revision.Ordinal != envelope.Ordinal {
			return nil, errors.New("publication became inconsistent with the artifact revision ordinal")
		}
		seq, err := createMessageRow(ctx, q, prepared.write.params)
		if err != nil {
			return nil, err
		}
		messageID := prepared.write.params.ID
		if err := q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
			MessageID: messageID, BlockLocator: "published", RevisionID: revision.ID,
		}); err != nil {
			return nil, err
		}
		row, err := recordArtifactPublicationReceiptAndLoad(
			ctx, q, caller.UserID, prepared, revision.ID,
			sql.NullString{String: caller.SourceTabID, Valid: true},
			sql.NullString{String: messageID, Valid: true},
		)
		if err != nil {
			return nil, err
		}
		return artifactMessageView(row, caller.SourceTabID, messageID, seq), nil
	}
	row, err := recordArtifactPublicationReceiptAndLoad(
		ctx, q, caller.UserID, prepared, revision.ID,
		sql.NullString{}, sql.NullString{},
	)
	if err != nil {
		return nil, err
	}
	return artifactLibraryView(row), nil
}

func loadArtifactPublication(ctx context.Context, q *db.Queries, owner userid.UserID, callerScope, requestID string, digest []byte) (*leapmuxv1.ArtifactRevisionView, error) {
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
		return artifactMessageView(row, message.AgentID, message.ID, message.Seq), nil
	}
	return artifactLibraryView(row), nil
}
