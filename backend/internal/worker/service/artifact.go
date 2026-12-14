package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
)

func registerArtifactHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, dispatchPlain, svc.getArtifact)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, dispatchPlain, svc.listArtifactRevisions)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, dispatchTracked, svc.publishArtifactRevision)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure, dispatchTracked, svc.discoverArtifacts)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure, dispatchPlain, svc.stageArtifactDiscovery)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, dispatchTracked, svc.linkArtifactRevision)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceListMessageArtifactsProcedure, dispatchPlain, svc.listMessageArtifacts)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, dispatchPlain, svc.listArtifacts)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure, dispatchTracked, svc.hideArtifact)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure, dispatchTracked, svc.unhideArtifact)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure, dispatchTracked, svc.updateArtifactTabRevision)
}

func registerArtifactHandler[T any, PT decodedRequest[T], R proto.Message](
	d ownerOnlyRegistrar, procedure string, mode dispatchMode,
	fn func(context.Context, channel.Caller, PT, channel.ResponseWriter) (R, error),
) {
	registerOwnerGuarded(d, procedure, mode, func(ctx context.Context, caller channel.Caller, req PT, sender channel.ResponseWriter) {
		out, err := fn(ctx, caller, req, sender)
		if err != nil {
			sendArtifactError(sender, err)
			return
		}
		sendProtoResponse(sender, out)
	})
}

type rpcStatusError struct {
	code    codes.Code
	message string
	domain  leapmuxv1.RpcErrorDomain
	reason  leapmuxv1.RpcErrorReason
}

func (e *rpcStatusError) Error() string { return e.message }

func artifactInvalid(message string) error {
	return &rpcStatusError{
		code:    codes.InvalidArgument,
		message: message,
		domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT,
	}
}

type rpcErrorFallback struct {
	canceled string
	timedOut string
	internal string
}

func sendArtifactError(sender channel.ResponseWriter, err error) {
	sendArtifactOrBrowserError(sender, err, rpcErrorFallback{
		canceled: "artifact request cancelled",
		timedOut: "artifact request timed out",
		internal: "artifact storage is unavailable",
	})
}

func sendArtifactOrBrowserError(sender channel.ResponseWriter, err error, fallback rpcErrorFallback) {
	var status *rpcStatusError
	var input *artifact.InputError
	switch {
	case errors.Is(err, errArtifactAccess):
		_ = sender.SendErrorWithDetails(int32(codes.PermissionDenied), errArtifactAccess.Error(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	case errors.Is(err, errArtifactNotFound):
		_ = sender.SendErrorWithDetails(int32(codes.NotFound), errArtifactNotFound.Error(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	case errors.Is(err, errArtifactPrecondition):
		_ = sender.SendErrorWithDetails(int32(codes.FailedPrecondition), errArtifactPrecondition.Error(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	case errors.As(err, &status):
		domain := status.domain
		if domain == leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED {
			domain = leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT
		}
		_ = sender.SendErrorWithDetails(int32(status.code), status.message, domain, status.reason)
	case errors.As(err, &input):
		_ = sender.SendErrorWithDetails(int32(codes.InvalidArgument), input.Error(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	default:
		// Check typed/sentinel browser errors BEFORE context errors so wrapped
		// *browser.startError or *browser.RouteError timeouts keep codes.Unavailable.
		if code := browserErrorCode(err); code != codes.Internal && code != codes.Canceled && code != codes.DeadlineExceeded {
			_ = sender.SendErrorWithDetails(int32(code), err.Error(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
			return
		}
		switch {
		case errors.Is(err, context.Canceled):
			_ = sender.SendError(int32(codes.Canceled), fallback.canceled)
		case errors.Is(err, context.DeadlineExceeded):
			_ = sender.SendError(int32(codes.DeadlineExceeded), fallback.timedOut)
		default:
			sendInternalError(sender, fallback.internal)
		}
	}
}

func artifactLibrarySource() *leapmuxv1.ArtifactSource {
	return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}}
}

type artifactProvenanceColumns struct {
	captureKind      sql.NullInt64
	browserTabID     sql.NullString
	pageID           sql.NullString
	sanitizedURL     sql.NullString
	pageTitle        sql.NullString
	viewportWidth    sql.NullInt64
	viewportHeight   sql.NullInt64
	elementLabel     sql.NullString
	capturedAtUnixMs sql.NullInt64
	imageWidth       sql.NullInt64
	imageHeight      sql.NullInt64
}

func artifactProvenanceFromColumns(cols artifactProvenanceColumns) *leapmuxv1.ArtifactProvenance {
	if !cols.captureKind.Valid {
		return nil
	}
	return &leapmuxv1.ArtifactProvenance{
		Source: &leapmuxv1.ArtifactProvenance_Browser{
			Browser: &leapmuxv1.ArtifactBrowserProvenance{
				CaptureKind:      leapmuxv1.ArtifactBrowserCaptureKind(cols.captureKind.Int64),
				TabId:            cols.browserTabID.String,
				PageId:           cols.pageID.String,
				SanitizedUrl:     cols.sanitizedURL.String,
				PageTitle:        cols.pageTitle.String,
				ViewportWidth:    int32(cols.viewportWidth.Int64),
				ViewportHeight:   int32(cols.viewportHeight.Int64),
				ElementLabel:     cols.elementLabel.String,
				CapturedAtUnixMs: cols.capturedAtUnixMs.Int64,
				ImageWidth:       int32(cols.imageWidth.Int64),
				ImageHeight:      int32(cols.imageHeight.Int64),
			},
		},
	}
}

func artifactMessageView(row db.GetArtifactRevisionMetadataRow, agentID, messageID string, seq int64) *leapmuxv1.ArtifactRevisionView {
	prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:      row.CaptureKind,
		browserTabID:     row.BrowserTabID,
		pageID:           row.PageID,
		sanitizedURL:     row.SanitizedUrl,
		pageTitle:        row.PageTitle,
		viewportWidth:    row.ViewportWidth,
		viewportHeight:   row.ViewportHeight,
		elementLabel:     row.ElementLabel,
		capturedAtUnixMs: row.CapturedAtUnixMs,
		imageWidth:       row.ImageWidth,
		imageHeight:      row.ImageHeight,
	})
	return &leapmuxv1.ArtifactRevisionView{
		Revision: revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID, prov),
		Source: artifactMessageSource(messageID),
		Origin: &leapmuxv1.ArtifactOrigin{AgentId: agentID, MessageId: messageID, MessageSeq: seq},
	}
}

func artifactLibraryView(row db.GetArtifactRevisionMetadataRow) *leapmuxv1.ArtifactRevisionView {
	prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:      row.CaptureKind,
		browserTabID:     row.BrowserTabID,
		pageID:           row.PageID,
		sanitizedURL:     row.SanitizedUrl,
		pageTitle:        row.PageTitle,
		viewportWidth:    row.ViewportWidth,
		viewportHeight:   row.ViewportHeight,
		elementLabel:     row.ElementLabel,
		capturedAtUnixMs: row.CapturedAtUnixMs,
		imageWidth:       row.ImageWidth,
		imageHeight:      row.ImageHeight,
	})
	return &leapmuxv1.ArtifactRevisionView{
		Revision: revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID, prov),
		Source: artifactLibrarySource(),
	}
}

func revisionMeta(row db.ArtifactRevision, kind leapmuxv1.ArtifactKind,
	schemaVersion int64, mediaType, fileName string, size int64, derivedFrom string,
	provenance *leapmuxv1.ArtifactProvenance,
) *leapmuxv1.ArtifactRevision {
	return &leapmuxv1.ArtifactRevision{
		Ref:     &leapmuxv1.ArtifactRef{ArtifactId: row.ArtifactID, RevisionId: row.ID},
		Ordinal: uint64(row.Ordinal), Kind: kind, SchemaVersion: uint32(schemaVersion),
		Title: row.Title, Summary: row.Summary, CreatedAt: timefmt.Format(row.CreatedAt.Time),
		MediaType: mediaType, FileName: fileName, SourceSize: uint64(size),
		DerivedFromRevisionId: derivedFrom,
		Provenance:            provenance,
	}
}

func batchArtifactOrigins(
	ctx context.Context,
	q *db.Queries,
	owner userid.UserID,
	revisionIDs []string,
	source *leapmuxv1.ArtifactSource,
) (map[string]*leapmuxv1.ArtifactOrigin, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	if len(revisionIDs) == 0 {
		return nil, nil
	}
	rows, err := q.ListArtifactRevisionOrigins(ctx, db.ListArtifactRevisionOriginsParams{
		OwnerUserID: ownerID,
		RevisionIds: revisionIDs,
	})
	if err != nil {
		return nil, err
	}
	preferredMessageID := source.GetMessageId()
	origins := make(map[string]*leapmuxv1.ArtifactOrigin, len(revisionIDs))
	preferredMatched := make(map[string]struct{}, len(revisionIDs))
	for _, row := range rows {
		origin := &leapmuxv1.ArtifactOrigin{AgentId: row.AgentID, MessageId: row.MessageID, MessageSeq: row.Seq}
		if preferredMessageID != "" && row.MessageID == preferredMessageID {
			if _, ok := preferredMatched[row.RevisionID]; !ok {
				origins[row.RevisionID] = origin
				preferredMatched[row.RevisionID] = struct{}{}
			}
			continue
		}
		if _, exists := origins[row.RevisionID]; !exists {
			origins[row.RevisionID] = origin
		}
	}
	return origins, nil
}

func isASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func matchesArtifactQuery(row db.ListArtifactFamiliesRow, queryLower string) bool {
	return strings.Contains(strings.ToLower(row.ArtifactRevision.Title), queryLower) ||
		strings.Contains(strings.ToLower(row.ArtifactRevision.Summary), queryLower) ||
		strings.Contains(strings.ToLower(row.FileName), queryLower) ||
		strings.Contains(strings.ToLower(row.ArtifactFamily.SourcePath), queryLower)
}

func findArtifactOrigin(ctx context.Context, q *db.Queries, owner userid.UserID, ref *leapmuxv1.ArtifactRef, source *leapmuxv1.ArtifactSource) (*leapmuxv1.ArtifactOrigin, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	preferredMessageID := source.GetMessageId()
	if preferredMessageID != "" {
		row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
			OwnerUserID: ownerID, ArtifactID: ref.GetArtifactId(),
			MessageID:  preferredMessageID,
			RevisionID: ref.GetRevisionId(),
		})
		if err == nil {
			return &leapmuxv1.ArtifactOrigin{AgentId: row.AgentID, MessageId: row.ID, MessageSeq: row.Seq}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	row, err := q.FindArtifactRevisionOrigin(ctx, db.FindArtifactRevisionOriginParams{
		OwnerUserID: ownerID, RevisionID: ref.GetRevisionId(),
	})
	if err == nil {
		return &leapmuxv1.ArtifactOrigin{AgentId: row.AgentID, MessageId: row.ID, MessageSeq: row.Seq}, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return nil, err
}

func (svc *Service) getArtifact(ctx context.Context, caller channel.Caller, req *leapmuxv1.GetArtifactRequest, sender channel.ResponseWriter) (*leapmuxv1.GetArtifactResponse, error) {
	launch := svc.artifactLaunch(caller)
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	address := req.GetAddress()
	if err := svc.authorizeArtifactAddressFor(ctx, q, caller, address, launch); err != nil {
		return nil, err
	}
	row, err := loadArtifactRevision(ctx, q, caller.UserID, address.GetRef())
	if err != nil {
		return nil, err
	}
	origin, err := findArtifactOrigin(ctx, q, caller.UserID, address.GetRef(), address.GetSource())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	body, err := artifactRepresentation(row.ArtifactSnapshot, req.GetRepresentation())
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot := row.ArtifactSnapshot
	prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:      row.CaptureKind,
		browserTabID:     row.BrowserTabID,
		pageID:           row.PageID,
		sanitizedURL:     row.SanitizedUrl,
		pageTitle:        row.PageTitle,
		viewportWidth:    row.ViewportWidth,
		viewportHeight:   row.ViewportHeight,
		elementLabel:     row.ElementLabel,
		capturedAtUnixMs: row.CapturedAtUnixMs,
		imageWidth:       row.ImageWidth,
		imageHeight:      row.ImageHeight,
	})
	meta := revisionMeta(row.ArtifactRevision, snapshot.Kind, snapshot.SchemaVersion,
		snapshot.MediaType, snapshot.FileName, snapshot.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID, prov)
	response := &leapmuxv1.GetArtifactResponse{
		View: &leapmuxv1.ArtifactRevisionView{Revision: meta, Source: address.GetSource(), Origin: origin},
	}
	return artifactChunk(response, body, req.GetOffset(), req.GetLimit(), svc.payloadBudget(sender))
}

type artifactReadBody struct {
	data           []byte
	representation leapmuxv1.ArtifactRepresentation
}

func artifactRepresentation(row db.ArtifactSnapshot, representation leapmuxv1.ArtifactRepresentation) (artifactReadBody, error) {
	if row.UncompressedSize < 1 || row.UncompressedSize > contracts.MaxArtifactSourceBytes {
		return artifactReadBody{}, errors.New("invalid stored snapshot metadata")
	}
	delimited := row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV || row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV
	switch representation {
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE:
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW:
		if len(row.MarkdownPreview) > 0 {
			if row.MarkdownPreviewSize < 1 || row.MarkdownPreviewSize > contracts.MaxArtifactMarkupBytes {
				return artifactReadBody{}, errors.New("invalid stored Markdown preview metadata")
			}
			preview, err := artifact.DecodeSnapshot(artifact.Snapshot{
				Source: row.MarkdownPreview, Compression: row.MarkdownPreviewCompression,
				UncompressedSize: int(row.MarkdownPreviewSize),
			})
			return artifactReadBody{data: preview, representation: representation}, err
		}
		representation = leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE
		if delimited {
			representation = leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE
		}
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE:
		if !delimited {
			return artifactReadBody{}, artifactInvalid("this artifact has no delimited table representation")
		}
	default:
		return artifactReadBody{}, artifactInvalid("select a supported artifact representation")
	}
	data, err := artifact.DecodeSnapshot(artifact.Snapshot{
		Source: row.Source, Compression: row.ContentCompression,
		UncompressedSize: int(row.UncompressedSize),
	})
	if err != nil {
		return artifactReadBody{}, err
	}
	if representation == leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE {
		table, err := artifact.ParseDelimitedTable(row.Kind, data)
		if err != nil {
			return artifactReadBody{}, err
		}
		data, err = proto.MarshalOptions{Deterministic: true}.Marshal(table)
		return artifactReadBody{data: data, representation: representation}, err
	}
	return artifactReadBody{data: data, representation: representation}, nil
}

func artifactChunk(response *leapmuxv1.GetArtifactResponse, body artifactReadBody, offset uint64, limit uint32, budget int64) (*leapmuxv1.GetArtifactResponse, error) {
	total := uint64(len(body.data))
	if offset > total {
		return nil, artifactInvalid("artifact read offset exceeds representation length")
	}
	response.TotalSize, response.Representation = total, body.representation
	space := budget - int64(proto.Size(response))
	remaining := total - offset
	if remaining == 0 && space >= 0 {
		return response, nil
	}

	count := remaining
	if limit > 0 {
		count = min(count, uint64(limit))
	}
	if space > 0 {
		count = min(count, uint64(space))
		for count > 0 {
			overhead := protowire.SizeTag(4) + protowire.SizeVarint(count)
			if int64(count)+int64(overhead) <= space {
				response.Chunk = body.data[offset : offset+count]
				return response, nil
			}
			count--
		}
	}
	return nil, &rpcStatusError{code: codes.ResourceExhausted, message: "channel has insufficient space for an artifact range"}
}

func (svc *Service) listArtifactRevisions(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListArtifactRevisionsRequest, sender channel.ResponseWriter) (*leapmuxv1.ListArtifactRevisionsResponse, error) {
	launch := svc.artifactLaunch(caller)
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	address := req.GetAddress()
	ref, source := address.GetRef(), address.GetSource()
	requireRevision := ref.GetRevisionId() != ""
	if err := svc.authorizeArtifactAddressWithOptions(ctx, q, caller, address, launch, requireRevision, false); err != nil {
		return nil, err
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, errArtifactAccess
	}
	if requireRevision {
		if _, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID, ref); err != nil {
			return nil, err
		}
	}
	limit := min(req.GetLimit(), 100)
	if limit == 0 {
		limit = 25
	}
	before := req.GetBeforeOrdinal()
	if before > math.MaxInt64 {
		before = 0
	}
	rows, err := q.ListAccessibleArtifactRevisions(ctx, db.ListAccessibleArtifactRevisionsParams{
		OwnerUserID: ownerID, ArtifactID: ref.GetArtifactId(), BeforeOrdinal: int64(before),
		RevisionID: "", PageSize: int64(limit) + 1,
	})
	if err != nil {
		return nil, err
	}
	pageRows := rows[:min(len(rows), int(limit))]
	revIDs := make([]string, len(pageRows))
	for i, row := range pageRows {
		revIDs[i] = row.ArtifactRevision.ID
	}
	origins, err := batchArtifactOrigins(ctx, q, caller.UserID, revIDs, source)
	if err != nil {
		return nil, err
	}
	response := &leapmuxv1.ListArtifactRevisionsResponse{}
	budget := svc.payloadBudget(sender)
	// Keep space for a cursor even when the last planned revision fits only
	// after accounting for the actual size of the response entries.
	const cursorOverhead = 1 + 10
	var used int64
	for _, row := range pageRows {
		prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
			captureKind:      row.CaptureKind,
			browserTabID:     row.BrowserTabID,
			pageID:           row.PageID,
			sanitizedURL:     row.SanitizedUrl,
			pageTitle:        row.PageTitle,
			viewportWidth:    row.ViewportWidth,
			viewportHeight:   row.ViewportHeight,
			elementLabel:     row.ElementLabel,
			capturedAtUnixMs: row.CapturedAtUnixMs,
			imageWidth:       row.ImageWidth,
			imageHeight:      row.ImageHeight,
		})
		meta := revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.DerivedFromRevisionID, prov)
		origin := origins[row.ArtifactRevision.ID]
		view := &leapmuxv1.ArtifactRevisionView{Revision: meta, Source: source, Origin: origin}
		size := int64(protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(view)))
		if used+size+cursorOverhead > budget {
			break
		}
		response.Revisions = append(response.Revisions, view)
		used += size
	}
	if len(response.Revisions) < len(rows) {
		if len(response.Revisions) == 0 {
			return nil, &rpcStatusError{code: codes.ResourceExhausted, message: "channel has insufficient space for artifact history"}
		}
		response.NextBeforeOrdinal = response.Revisions[len(response.Revisions)-1].GetRevision().GetOrdinal()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return response, nil
}

type artifactListCursor struct {
	CreatedAt  string `json:"t"`
	ArtifactID string `json:"id"`
}

func encodeArtifactListCursor(createdAt time.Time, artifactID string) string {
	raw, err := json.Marshal(artifactListCursor{
		CreatedAt:  timefmt.Format(createdAt),
		ArtifactID: artifactID,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeArtifactListCursor(cursor string) (sqltime.SQLiteTime, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sqltime.SQLiteTime{}, "", artifactInvalid("invalid artifact list cursor")
	}
	var parsed artifactListCursor
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.CreatedAt == "" || parsed.ArtifactID == "" {
		return sqltime.SQLiteTime{}, "", artifactInvalid("invalid artifact list cursor")
	}
	ts, err := time.Parse(time.RFC3339Nano, parsed.CreatedAt)
	if err != nil {
		return sqltime.SQLiteTime{}, "", artifactInvalid("invalid artifact list cursor")
	}
	return sqltime.NewSQLiteTime(ts), parsed.ArtifactID, nil
}

func (svc *Service) canonicalizeArtifactPath(raw, errMsg string) (string, error) {
	sanitized, err := validate.SanitizePath(raw, svc.HomeDir)
	if err != nil {
		return "", artifactInvalid(errMsg)
	}
	return pathutil.CanonicalizeAbsent(sanitized), nil
}

type artifactFilterRequest interface {
	GetKinds() []leapmuxv1.ArtifactKind
	GetQuery() string
	GetAgentIds() []string
	GetWorkingDirs() []string
	GetSourcePath() string
	GetIncludeHidden() bool
	GetScope() leapmuxv1.ArtifactListScope
	GetArtifactIds() []string
}

type parsedArtifactFilter struct {
	sourcePath        string
	kindsJSON         string
	agentIDsJSON      string
	workingDirsJSON   string
	artifactIDsJSON   string
	queryLower        string
	sqlQueryLower     string
	unicodeFilterInGo bool
	includeHidden     int64
	filterKinds       int64
	enforceScope      int64
	filterAgents      int64
	filterWorkingDirs int64
	filterArtifactIDs int64
	excludeArchived   int64
}

func (svc *Service) parseArtifactFilter(req artifactFilterRequest, direct bool) (parsedArtifactFilter, error) {
	var out parsedArtifactFilter
	if raw := req.GetSourcePath(); raw != "" {
		var err error
		out.sourcePath, err = svc.canonicalizeArtifactPath(raw, "invalid artifact path filter")
		if err != nil {
			return out, err
		}
	}

	kinds := make([]int32, 0, len(req.GetKinds()))
	seenKind := make(map[leapmuxv1.ArtifactKind]struct{}, len(req.GetKinds()))
	for _, k := range req.GetKinds() {
		if k == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
			return out, artifactInvalid("artifact kind filter must specify a valid kind")
		}
		if _, known := leapmuxv1.ArtifactKind_name[int32(k)]; !known {
			return out, artifactInvalid("artifact kind filter specifies an unknown kind")
		}
		if _, dup := seenKind[k]; dup {
			continue
		}
		seenKind[k] = struct{}{}
		kinds = append(kinds, int32(k))
	}
	kindsBytes, err := json.Marshal(kinds)
	if err != nil {
		return out, err
	}
	out.kindsJSON = string(kindsBytes)

	out.agentIDsJSON, out.filterAgents, err = marshalNonEmptyFilter(req.GetAgentIds(), 0, "")
	if err != nil {
		return out, err
	}

	workingDirs := make([]string, 0, len(req.GetWorkingDirs()))
	seenDir := make(map[string]struct{}, len(req.GetWorkingDirs()))
	for _, rawDir := range req.GetWorkingDirs() {
		if rawDir == "" {
			continue
		}
		dir, err := svc.canonicalizeArtifactPath(rawDir, "invalid artifact path filter")
		if err != nil {
			return out, err
		}
		if _, dup := seenDir[dir]; dup {
			continue
		}
		seenDir[dir] = struct{}{}
		workingDirs = append(workingDirs, dir)
	}
	workingDirsBytes, err := json.Marshal(workingDirs)
	if err != nil {
		return out, err
	}
	out.workingDirsJSON = string(workingDirsBytes)

	out.artifactIDsJSON, out.filterArtifactIDs, err = marshalNonEmptyFilter(req.GetArtifactIds(), contracts.MaxArtifactBatch, "too many artifact IDs in list filter")
	if err != nil {
		return out, err
	}

	switch req.GetScope() {
	case leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_UNSPECIFIED,
		leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_ALL:
		out.enforceScope = 0
	case leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED:
		out.enforceScope = 1
	default:
		return out, artifactInvalid("artifact list scope specifies an unknown scope")
	}

	if req.GetIncludeHidden() {
		out.includeHidden = 1
	}
	if len(kinds) > 0 {
		out.filterKinds = 1
	}
	if len(workingDirs) > 0 {
		out.filterWorkingDirs = 1
	}
	if !direct {
		out.excludeArchived = 1
	}

	out.queryLower = strings.ToLower(strings.TrimSpace(req.GetQuery()))
	out.sqlQueryLower = out.queryLower
	out.unicodeFilterInGo = out.queryLower != "" && !isASCIIString(out.queryLower)
	if out.unicodeFilterInGo {
		// SQLite built-in LOWER() only folds ASCII; filter Unicode queries in Go
		// across paginated SQL batches so non-ASCII case folding stays accurate.
		out.sqlQueryLower = ""
	}
	return out, nil
}

func (f parsedArtifactFilter) listParams(owner string, hasCursor int64, cursorTime sqltime.SQLiteTime, cursorID string, pageSize int64) db.ListArtifactFamiliesParams {
	return db.ListArtifactFamiliesParams{
		OwnerUserID:       owner,
		IncludeHidden:     f.includeHidden,
		SourcePath:        f.sourcePath,
		FilterKinds:       f.filterKinds,
		KindsJson:         f.kindsJSON,
		QueryLower:        f.sqlQueryLower,
		EnforceScope:      f.enforceScope,
		FilterAgents:      f.filterAgents,
		FilterWorkingDirs: f.filterWorkingDirs,
		FilterArtifactIds: f.filterArtifactIDs,
		AgentIdsJson:      f.agentIDsJSON,
		WorkingDirsJson:   f.workingDirsJSON,
		ArtifactIdsJson:   f.artifactIDsJSON,
		ExcludeArchived:   f.excludeArchived,
		HasCursor:         hasCursor,
		CursorCreatedAt:   cursorTime,
		CursorArtifactID:  cursorID,
		PageSize:          pageSize,
	}
}

func (svc *Service) listArtifacts(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListArtifactsRequest, sender channel.ResponseWriter) (*leapmuxv1.ListArtifactsResponse, error) {
	launch := svc.artifactLaunch(caller)
	direct, err := svc.authorizeArtifactCallerIdentity(caller, launch)
	if err != nil {
		return nil, err
	}
	limit := min(req.GetLimit(), 100)
	if limit == 0 {
		limit = 50
	}
	var hasCursor int64
	var cursorTime sqltime.SQLiteTime
	var cursorID string
	if raw := req.GetCursor(); raw != "" {
		cursorTime, cursorID, err = decodeArtifactListCursor(raw)
		if err != nil {
			return nil, err
		}
		hasCursor = 1
	}

	filter, err := svc.parseArtifactFilter(req, direct)
	if err != nil {
		return nil, err
	}

	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if !direct {
		if err := verifyLocalArtifactCallerNotArchived(ctx, q, launch); err != nil {
			return nil, err
		}
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, errArtifactAccess
	}
	var rows []db.ListArtifactFamiliesRow
	needRows := int(limit) + 1
	baseParams := filter.listParams(ownerID, hasCursor, cursorTime, cursorID, int64(needRows))
	if !filter.unicodeFilterInGo {
		rows, err = q.ListArtifactFamilies(ctx, baseParams)
		if err != nil {
			return nil, err
		}
	} else {
		scanParams := baseParams
		const scanBatch = int64(200)
		scanParams.PageSize = scanBatch
		for len(rows) < needRows {
			batch, batchErr := q.ListArtifactFamilies(ctx, scanParams)
			if batchErr != nil {
				return nil, batchErr
			}
			for _, candidate := range batch {
				if matchesArtifactQuery(candidate, filter.queryLower) {
					rows = append(rows, candidate)
					if len(rows) >= needRows {
						break
					}
				}
			}
			if int64(len(batch)) < scanBatch {
				break
			}
			last := batch[len(batch)-1]
			scanParams.HasCursor = 1
			scanParams.CursorCreatedAt = last.ArtifactFamily.LatestRevisionCreatedAt
			scanParams.CursorArtifactID = last.ArtifactFamily.ID
		}
	}

	response := &leapmuxv1.ListArtifactsResponse{}
	budget := svc.payloadBudget(sender)
	// Reserve room for next_cursor so trimming never overflows the frame budget.
	const cursorReserve = 256
	var used int64
	var lastEmitted *db.ListArtifactFamiliesRow
	pageRows := rows[:min(len(rows), int(limit))]
	revIDs := make([]string, len(pageRows))
	for i := range pageRows {
		revIDs[i] = pageRows[i].ArtifactRevision.ID
	}
	origins, err := batchArtifactOrigins(ctx, q, caller.UserID, revIDs, artifactLibrarySource())
	if err != nil {
		return nil, err
	}
	for i := range pageRows {
		row := pageRows[i]
		prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
			captureKind:      row.CaptureKind,
			browserTabID:     row.BrowserTabID,
			pageID:           row.PageID,
			sanitizedURL:     row.SanitizedUrl,
			pageTitle:        row.PageTitle,
			viewportWidth:    row.ViewportWidth,
			viewportHeight:   row.ViewportHeight,
			elementLabel:     row.ElementLabel,
			capturedAtUnixMs: row.CapturedAtUnixMs,
			imageWidth:       row.ImageWidth,
			imageHeight:      row.ImageHeight,
		})
		meta := revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID, prov)
		origin := origins[row.ArtifactRevision.ID]
		summary := &leapmuxv1.ArtifactSummary{
			Latest: &leapmuxv1.ArtifactRevisionView{
				Revision: meta,
				Source:   artifactLibrarySource(),
				Origin:   origin,
			},
			RevisionCount:    uint64(row.ArtifactFamily.RevisionCount),
			AuthorAgentId:    row.ArtifactFamily.AuthorAgentID,
			AuthorTerminalId: row.ArtifactFamily.AuthorTerminalID,
			SourcePath:       row.ArtifactFamily.SourcePath,
			WorkingDir:       row.ArtifactFamily.WorkingDir,
			Hidden:           row.ArtifactFamily.HiddenFromLibraryAt.Valid,
		}
		size := int64(protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(summary)))
		if used+size+cursorReserve > budget {
			break
		}
		response.Artifacts = append(response.Artifacts, summary)
		used += size
		lastEmitted = &pageRows[i]
	}
	if len(response.Artifacts) < len(rows) {
		if len(response.Artifacts) == 0 {
			return nil, &rpcStatusError{code: codes.ResourceExhausted, message: "channel has insufficient space for artifact listing"}
		}
		response.NextCursor = encodeArtifactListCursor(lastEmitted.ArtifactFamily.LatestRevisionCreatedAt.Time, lastEmitted.ArtifactFamily.ID)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return response, nil
}

func (svc *Service) setArtifactLibraryHidden(ctx context.Context, caller channel.Caller, artifactID string, hidden bool) error {
	if !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) {
		return errArtifactAccess
	}
	launch := svc.artifactLaunch(caller)
	direct, err := svc.authorizeArtifactCallerIdentity(caller, launch)
	if err != nil {
		return err
	}
	if strings.TrimSpace(artifactID) == "" {
		return artifactInvalid("artifact ID is required")
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if !direct {
		if err := verifyLocalArtifactCallerNotArchived(ctx, q, launch); err != nil {
			return err
		}
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	family, err := q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{
		OwnerUserID: ownerID, ID: artifactID,
	})
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	if !direct {
		if err := verifyArtifactFamilyNotArchived(ctx, q, family); err != nil {
			return err
		}
	}
	if hidden {
		now := svc.Clock.Now()
		if _, err := q.HideArtifactFamily(ctx, db.HideArtifactFamilyParams{
			HiddenFromLibraryAt: sqltime.NewSQLiteNullTime(&now),
			OwnerUserID:         ownerID,
			ID:                  family.ID,
		}); err != nil {
			return err
		}
	} else {
		if _, err := q.UnhideArtifactFamily(ctx, db.UnhideArtifactFamilyParams{
			OwnerUserID: ownerID,
			ID:          family.ID,
		}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, family.ID)
	return nil
}

func (svc *Service) hideArtifact(ctx context.Context, caller channel.Caller, req *leapmuxv1.HideArtifactRequest, _ channel.ResponseWriter) (*leapmuxv1.HideArtifactResponse, error) {
	if err := svc.setArtifactLibraryHidden(ctx, caller, req.GetArtifactId(), true); err != nil {
		return nil, err
	}
	return &leapmuxv1.HideArtifactResponse{}, nil
}

func (svc *Service) unhideArtifact(ctx context.Context, caller channel.Caller, req *leapmuxv1.UnhideArtifactRequest, _ channel.ResponseWriter) (*leapmuxv1.UnhideArtifactResponse, error) {
	if err := svc.setArtifactLibraryHidden(ctx, caller, req.GetArtifactId(), false); err != nil {
		return nil, err
	}
	return &leapmuxv1.UnhideArtifactResponse{}, nil
}

func (svc *Service) updateArtifactTabRevision(
	ctx context.Context,
	caller channel.Caller,
	req *leapmuxv1.UpdateArtifactTabRevisionRequest,
	_ channel.ResponseWriter,
) (*leapmuxv1.UpdateArtifactTabRevisionResponse, error) {
	tabID := strings.TrimSpace(req.GetTabId())
	address := req.GetAddress()
	if tabID == "" || address.GetRef().GetArtifactId() == "" || address.GetRef().GetRevisionId() == "" {
		return nil, artifactInvalid("tab ID and artifact revision are required")
	}
	if !canWriteArtifactViewer(caller) {
		return nil, errArtifactAccess
	}
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, errArtifactAccess
	}

	unlock := svc.creations.lock(creationKey{owner: ownerID, tabID: tabID})
	defer unlock()

	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)

	row, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: ownerID, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errArtifactNotFound
	}
	if err != nil {
		return nil, err
	}
	if row.WorkspaceArchived {
		return nil, errArtifactAccess
	}
	if leapmuxv1.TabType(row.TabType) != leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
		return nil, errArtifactPrecondition
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return nil, err
	}
	existing := payload.GetArtifact()
	if existing == nil || existing.GetRef().GetArtifactId() == "" {
		return nil, errArtifactPrecondition
	}
	if existing.GetRef().GetArtifactId() != address.GetRef().GetArtifactId() {
		return nil, errArtifactPrecondition
	}
	if err := svc.authorizeArtifactViewerCreation(ctx, q, caller, address); err != nil {
		return nil, err
	}

	updatedAddress := &leapmuxv1.ArtifactAddress{
		Ref: &leapmuxv1.ArtifactRef{
			ArtifactId: address.GetRef().GetArtifactId(),
			RevisionId: address.GetRef().GetRevisionId(),
		},
		Source: &leapmuxv1.ArtifactSource{
			Reference: &leapmuxv1.ArtifactSource_TabId{TabId: tabID},
		},
	}
	if existing.GetRef().GetRevisionId() == updatedAddress.GetRef().GetRevisionId() &&
		existing.GetSource().GetTabId() == tabID {
		return &leapmuxv1.UpdateArtifactTabRevisionResponse{Address: updatedAddress}, nil
	}

	payload.Kind = &leapmuxv1.TabPayload_Artifact{Artifact: updatedAddress}
	blob, err := proto.Marshal(payload)
	if err != nil {
		return nil, err
	}
	updatedRows, err := q.UpdateWorkerTabPayload(ctx, db.UpdateWorkerTabPayloadParams{
		Payload: blob, UserID: ownerID, TabID: tabID,
	})
	if err != nil {
		return nil, err
	}
	if updatedRows == 0 {
		return nil, errArtifactNotFound
	}
	refRows, err := q.UpdateArtifactTabRef(ctx, db.UpdateArtifactTabRefParams{
		RevisionID: updatedAddress.GetRef().GetRevisionId(),
		UserID:     ownerID,
		TabID:      tabID,
	})
	if err != nil {
		return nil, err
	}
	if refRows == 0 {
		return nil, errArtifactNotFound
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	svc.TabPayloads.publishRegistered(caller.UserID, tabID, payload)
	return &leapmuxv1.UpdateArtifactTabRevisionResponse{Address: updatedAddress}, nil
}

func marshalNonEmptyFilter(raw []string, maxLen int, tooManyMsg string) (string, int64, error) {
	items := deduplicateNonEmpty(raw)
	if maxLen > 0 && len(items) > maxLen {
		return "", 0, artifactInvalid(tooManyMsg)
	}
	if items == nil {
		items = []string{}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return "", 0, err
	}
	var active int64
	if len(items) > 0 {
		active = 1
	}
	return string(encoded), active, nil
}
