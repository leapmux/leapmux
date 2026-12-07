package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

type artifactPublicationEnvelope struct {
	Publication artifactPublicationPayload `json:"artifactPublication"`
}

type artifactPublicationPayload struct {
	ArtifactID string `json:"artifactId"`
	RevisionID string `json:"revisionId"`
	Ordinal    int64  `json:"ordinal"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Summary    string `json:"summary"`
	Inline     bool   `json:"inline"`
	MediaType  string `json:"mediaType"`
	FileName   string `json:"fileName"`
	SourceSize int    `json:"sourceSize"`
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
	fileName            string
	canonicalSourcePath string
	canonicalWorkingDir string
	callerScope         string
	digest              []byte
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

func (svc *Service) readInlinePublicationInput(req *leapmuxv1.PublishArtifactRequest, callerScope string) (artifactPublicationInput, error) {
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
	digest, err := artifactPublicationDigest(req, req.GetKind(), req.GetFileName(), canonicalSourcePath, canonicalWorkingDir, req.GetSource())
	if err != nil {
		return artifactPublicationInput{}, err
	}
	return artifactPublicationInput{
		source:              req.GetSource(),
		kind:                req.GetKind(),
		fileName:            req.GetFileName(),
		canonicalSourcePath: canonicalSourcePath,
		canonicalWorkingDir: canonicalWorkingDir,
		callerScope:         callerScope,
		digest:              digest,
	}, nil
}

func (svc *Service) readDirectPublicationInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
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
	callerScope := "user:" + caller.UserID.String()
	digest, err := artifactPublicationDigest(req, kind, fileName, canonicalSourcePath, canonicalWorkingDir, source)
	if err != nil {
		return artifactPublicationInput{}, err
	}
	return artifactPublicationInput{
		source:              source,
		kind:                kind,
		fileName:            fileName,
		canonicalSourcePath: canonicalSourcePath,
		canonicalWorkingDir: canonicalWorkingDir,
		callerScope:         callerScope,
		digest:              digest,
	}, nil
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

func (svc *Service) loadVerifiedBaseHeadForCommit(
	ctx context.Context,
	q *db.Queries,
	caller channel.Caller,
	launch artifactLaunch,
	prepared preparedArtifactPublication,
) (db.GetArtifactRevisionMetadataRow, error) {
	row, _, err := svc.loadAuthorizedBaseRevision(ctx, q, caller, prepared.kind, prepared.base, launch)
	if err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	head, err := q.GetArtifactHead(ctx, row.ArtifactFamily.ID)
	if err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	if head.ID != row.ArtifactRevision.ID {
		return db.GetArtifactRevisionMetadataRow{}, &artifactRequestError{code: codes.Aborted, message: "artifact base revision is no longer current"}
	}
	return row, nil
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
			return buildArtifactPublicationPayload(kind, in.source, req.GetMediaType(), in.fileName, req.GetTitle(), req.GetSummary(), in.canonicalSourcePath, in.canonicalWorkingDir, in.callerScope, req.GetRequestId(), in.digest, req.GetBase())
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
		readInput: func(_ context.Context, _ channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
			return svc.readInlinePublicationInput(req, callerScope)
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
			kind, err := svc.resolvePublicationKind(ctx, caller, in.kind, req.GetBase(), launch, "")
			if err != nil {
				return preparedArtifactPublication{}, err
			}
			return buildArtifactPublicationPayload(kind, in.source, req.GetMediaType(), in.fileName, req.GetTitle(), req.GetSummary(), in.canonicalSourcePath, workingDir, in.callerScope, req.GetRequestId(), in.digest, req.GetBase())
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
		readInput: func(_ context.Context, _ channel.Caller, req *leapmuxv1.PublishArtifactRequest) (artifactPublicationInput, error) {
			return svc.readInlinePublicationInput(req, callerScope)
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
			return svc.prepareAgentArtifactPublication(ctx, caller, req, in.canonicalSourcePath, in.canonicalWorkingDir, in.callerScope, in.digest, turn)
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
	kind leapmuxv1.ArtifactKind,
	source []byte,
	mediaType, fileName, title, summary string,
	canonicalSourcePath, canonicalWorkingDir, callerScope, requestID string,
	digest []byte,
	base *leapmuxv1.ArtifactAddress,
) (preparedArtifactPublication, error) {
	doc, err := artifact.ValidateSource(kind, source, mediaType, fileName)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	if title == "" {
		title = doc.Title
		if title == "" {
			title = doc.FileName
		}
	}
	if summary == "" {
		summary = doc.Summary
	}
	if err := artifact.ValidateMetadata(title, summary); err != nil {
		return preparedArtifactPublication{}, err
	}
	snapshot, err := artifact.EncodeSnapshot(source)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	envelope := artifactPublicationPayload{
		ArtifactID: id.Generate(), RevisionID: id.Generate(), Ordinal: 1,
		Kind: artifact.KindToken(kind), Title: title, Summary: summary, Inline: doc.Inline,
		MediaType: doc.MediaType, FileName: doc.FileName, SourceSize: len(source),
	}
	return preparedArtifactPublication{
		envelope: envelope, document: doc, snapshot: snapshot, kind: kind,
		requestID: requestID, digest: digest, base: base,
		sourcePath: canonicalSourcePath, workingDir: canonicalWorkingDir, callerScope: callerScope,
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
	return &artifactRequestError{code: codes.FailedPrecondition, message: "publication requires the same active agent turn"}
}

func (svc *Service) prepareAgentArtifactPublication(
	ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest,
	canonicalSourcePath, canonicalWorkingDir, callerScope string,
	digest []byte, turn *providerTurnAdmission,
) (preparedArtifactPublication, error) {
	kind := req.GetKind()
	agentRow, err := openArtifactAgent(ctx, svc.Queries, caller.SourceTabID)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	workingDir := canonicalWorkingDir
	if workingDir == "" && agentRow.WorkingDir != "" {
		workingDir = pathutil.CanonicalizeAbsent(agentRow.WorkingDir)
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
	prepared, err := buildArtifactPublicationPayload(kind, req.GetSource(), req.GetMediaType(), req.GetFileName(), req.GetTitle(), req.GetSummary(), canonicalSourcePath, workingDir, callerScope, req.GetRequestId(), digest, req.GetBase())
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
		return nil, &artifactRequestError{code: codes.AlreadyExists, message: "the request ID already identifies a different publication"}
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
