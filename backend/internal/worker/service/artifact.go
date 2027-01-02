package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"slices"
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
	"github.com/leapmux/leapmux/internal/worker/search/docindex"
	"github.com/leapmux/leapmux/internal/worker/search/query"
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
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure, dispatchPlain, svc.stageArtifactGroupUpload)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure, dispatchTracked, svc.publishArtifactGroup)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, dispatchPlain, svc.getArtifactGroupTree)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure, dispatchPlain, svc.getArtifactGroupArchive)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, dispatchTracked, svc.updateArtifactGroup)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, dispatchTracked, svc.hideArtifactGroup)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, dispatchTracked, svc.unhideArtifactGroup)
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

func artifactTabSource(tabID string) *leapmuxv1.ArtifactSource {
	return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_TabId{TabId: tabID}}
}

type artifactProvenanceColumns struct {
	captureKind              sql.NullInt64
	browserTabID             sql.NullString
	pageID                   sql.NullString
	sanitizedURL             sql.NullString
	pageTitle                sql.NullString
	viewportWidth            sql.NullInt64
	viewportHeight           sql.NullInt64
	elementLabel             sql.NullString
	capturedAtUnixMs         sql.NullInt64
	imageWidth               sql.NullInt64
	imageHeight              sql.NullInt64
	computerCaptureKind      sql.NullInt64
	computerTabID            sql.NullString
	displayID                sql.NullString
	appName                  sql.NullString
	windowTitle              sql.NullString
	computerElementLabel     sql.NullString
	computerCapturedAtUnixMs sql.NullInt64
	computerImageWidth       sql.NullInt64
	computerImageHeight      sql.NullInt64
}

func artifactProvenanceFromColumns(cols artifactProvenanceColumns) *leapmuxv1.ArtifactProvenance {
	if cols.captureKind.Valid {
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
	if cols.computerCaptureKind.Valid {
		return &leapmuxv1.ArtifactProvenance{
			Source: &leapmuxv1.ArtifactProvenance_Computer{
				Computer: &leapmuxv1.ArtifactComputerProvenance{
					CaptureKind:      leapmuxv1.ArtifactComputerCaptureKind(cols.computerCaptureKind.Int64),
					TabId:            cols.computerTabID.String,
					DisplayId:        cols.displayID.String,
					AppName:          cols.appName.String,
					WindowTitle:      cols.windowTitle.String,
					ElementLabel:     cols.computerElementLabel.String,
					CapturedAtUnixMs: cols.computerCapturedAtUnixMs.Int64,
					ImageWidth:       int32(cols.computerImageWidth.Int64),
					ImageHeight:      int32(cols.computerImageHeight.Int64),
				},
			},
		}
	}
	return nil
}

func artifactMetadataRevision(row db.GetArtifactRevisionMetadataRow, direct bool) *leapmuxv1.ArtifactRevision {
	prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:              row.CaptureKind,
		browserTabID:             row.BrowserTabID,
		pageID:                   row.PageID,
		sanitizedURL:             row.SanitizedUrl,
		pageTitle:                row.PageTitle,
		viewportWidth:            row.ViewportWidth,
		viewportHeight:           row.ViewportHeight,
		elementLabel:             row.ElementLabel,
		capturedAtUnixMs:         row.CapturedAtUnixMs,
		imageWidth:               row.ImageWidth,
		imageHeight:              row.ImageHeight,
		computerCaptureKind:      row.ComputerCaptureKind,
		computerTabID:            row.ComputerTabID,
		displayID:                row.DisplayID,
		appName:                  row.AppName,
		windowTitle:              row.WindowTitle,
		computerElementLabel:     row.ComputerElementLabel,
		computerCapturedAtUnixMs: row.ComputerCapturedAtUnixMs,
		computerImageWidth:       row.ComputerImageWidth,
		computerImageHeight:      row.ComputerImageHeight,
	})
	return revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
		row.MediaType, row.FileName, row.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID,
		visibleFamilyWorkingDir(direct, row.ArtifactFamily.WorkingDir), prov)
}

func artifactRevisionFromGetRow(row db.GetArtifactRevisionRow, direct bool) *leapmuxv1.ArtifactRevision {
	snapshot := row.ArtifactSnapshot
	prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:              row.CaptureKind,
		browserTabID:             row.BrowserTabID,
		pageID:                   row.PageID,
		sanitizedURL:             row.SanitizedUrl,
		pageTitle:                row.PageTitle,
		viewportWidth:            row.ViewportWidth,
		viewportHeight:           row.ViewportHeight,
		elementLabel:             row.ElementLabel,
		capturedAtUnixMs:         row.CapturedAtUnixMs,
		imageWidth:               row.ImageWidth,
		imageHeight:              row.ImageHeight,
		computerCaptureKind:      row.ComputerCaptureKind,
		computerTabID:            row.ComputerTabID,
		displayID:                row.DisplayID,
		appName:                  row.AppName,
		windowTitle:              row.WindowTitle,
		computerElementLabel:     row.ComputerElementLabel,
		computerCapturedAtUnixMs: row.ComputerCapturedAtUnixMs,
		computerImageWidth:       row.ComputerImageWidth,
		computerImageHeight:      row.ComputerImageHeight,
	})
	return revisionMeta(row.ArtifactRevision, snapshot.Kind, snapshot.SchemaVersion,
		snapshot.MediaType, snapshot.FileName, snapshot.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID,
		visibleFamilyWorkingDir(direct, row.ArtifactFamily.WorkingDir), prov)
}

// artifactMessageView describes a revision that a chat message shows. direct tells
// that the caller is the owner, who can see the work of an archived workspace.
func artifactMessageView(row db.GetArtifactRevisionMetadataRow, direct bool, agentID, messageID string, seq int64) *leapmuxv1.ArtifactRevisionView {
	return &leapmuxv1.ArtifactRevisionView{
		Revision: artifactMetadataRevision(row, direct),
		Source:   artifactMessageSource(messageID),
		Origin:   &leapmuxv1.ArtifactOrigin{AgentId: agentID, MessageId: messageID, MessageSeq: seq},
	}
}

// artifactLibraryView describes a revision that no chat message shows. direct has the
// same meaning as in artifactMessageView.
func artifactLibraryView(row db.GetArtifactRevisionMetadataRow, direct bool) *leapmuxv1.ArtifactRevisionView {
	return &leapmuxv1.ArtifactRevisionView{
		Revision: artifactMetadataRevision(row, direct),
		Source:   artifactLibrarySource(),
	}
}

// revisionMeta describes one revision. familyWorkingDir is the working directory
// of a revision that recorded none.
func revisionMeta(row db.ArtifactRevision, kind leapmuxv1.ArtifactKind,
	schemaVersion int64, mediaType, fileName string, size int64, derivedFrom, familyWorkingDir string,
	provenance *leapmuxv1.ArtifactProvenance,
) *leapmuxv1.ArtifactRevision {
	workingDir := row.WorkingDir
	if workingDir == "" {
		workingDir = familyWorkingDir
	}
	return &leapmuxv1.ArtifactRevision{
		Ref:     &leapmuxv1.ArtifactRef{ArtifactId: row.ArtifactID, RevisionId: row.ID},
		Ordinal: uint64(row.Ordinal), Kind: kind, SchemaVersion: uint32(schemaVersion),
		Title: row.Title, Summary: row.Summary, CreatedAt: timefmt.Format(row.CreatedAt.Time),
		MediaType: mediaType, FileName: fileName, SourceSize: uint64(size),
		DerivedFromRevisionId: derivedFrom,
		Provenance:            provenance,
		WorkingDir:            workingDir,
		AuthorAgentId:         row.AuthorAgentID,
		AuthorTerminalId:      row.AuthorTerminalID,
	}
}

// visibleFamilyWorkingDir is the fallback for a revision that recorded no working
// directory. The directory can come from an archived workspace, so only the owner
// gets it, and never a caller that must not see archived work.
func visibleFamilyWorkingDir(direct bool, workingDir string) string {
	if !direct {
		return ""
	}
	return workingDir
}

func batchArtifactOrigins(
	ctx context.Context,
	q *db.Queries,
	owner userid.UserID,
	revisionIDs []string,
	source *leapmuxv1.ArtifactSource,
	direct bool,
) (map[string]*leapmuxv1.ArtifactOrigin, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return nil, errArtifactAccess
	}
	if len(revisionIDs) == 0 {
		return nil, nil
	}
	rows, err := q.ListArtifactRevisionOrigins(ctx, db.ListArtifactRevisionOriginsParams{
		OwnerUserID:     ownerID,
		RevisionIds:     revisionIDs,
		ExcludeArchived: artifactGroupView{direct: direct}.excludeArchived(),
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
	if err := addArtifactGroupOrigins(ctx, q, owner, revisionIDs, source, direct, origins); err != nil {
		return nil, err
	}
	return origins, nil
}

// addArtifactGroupOrigins completes origins for the artifacts of a group that no
// message shows on their own. The card of the group is then their destination.
func addArtifactGroupOrigins(
	ctx context.Context, q *db.Queries, owner userid.UserID, revisionIDs []string,
	source *leapmuxv1.ArtifactSource, direct bool, origins map[string]*leapmuxv1.ArtifactOrigin,
) error {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return errArtifactAccess
	}
	var missing []string
	for _, revisionID := range revisionIDs {
		if origins[revisionID] == nil {
			missing = append(missing, revisionID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	grouped, err := q.ListArtifactRevisionGroups(ctx, db.ListArtifactRevisionGroupsParams{OwnerUserID: ownerID, RevisionIds: missing})
	if err != nil {
		return err
	}
	groupIDs := make([]string, 0, len(grouped))
	for _, row := range grouped {
		groupIDs = append(groupIDs, row.GroupID)
	}
	groupOrigins, err := batchArtifactGroupOrigins(ctx, q, owner, deduplicateNonEmpty(groupIDs), source.GetGroupMessageId(), direct)
	if err != nil {
		return err
	}
	for _, row := range grouped {
		if origin := groupOrigins[row.GroupID]; origin != nil {
			origins[row.RevisionID] = origin
		}
	}
	return nil
}

func isASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// matchesArtifactQuery repeats the text filter of ListArtifactFamilies for a query
// that SQLite cannot fold. projected tells that the row holds the newest revision
// that is not archived, whose own source path then replaces the one of the family.
func matchesArtifactQuery(row db.ListArtifactFamiliesRow, queryLower string, projected bool) bool {
	sourcePath := row.ArtifactFamily.SourcePath
	if projected {
		sourcePath = row.ArtifactRevision.SourcePath
	}
	return strings.Contains(strings.ToLower(row.ArtifactRevision.Title), queryLower) ||
		strings.Contains(strings.ToLower(row.ArtifactRevision.Summary), queryLower) ||
		strings.Contains(strings.ToLower(row.FileName), queryLower) ||
		strings.Contains(strings.ToLower(sourcePath), queryLower)
}

// findArtifactOrigin returns the transcript destination of one revision, or nil when
// no message shows it. It prefers the message through which the caller opened it.
func findArtifactOrigin(ctx context.Context, q *db.Queries, owner userid.UserID, ref *leapmuxv1.ArtifactRef, source *leapmuxv1.ArtifactSource, direct bool) (*leapmuxv1.ArtifactOrigin, error) {
	origins, err := batchArtifactOrigins(ctx, q, owner, []string{ref.GetRevisionId()}, source, direct)
	return origins[ref.GetRevisionId()], err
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
	origin, err := findArtifactOrigin(ctx, q, caller.UserID, address.GetRef(), address.GetSource(), isDirectArtifactCaller(caller))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// Build the body after the transaction ends, because a thumbnail takes CPU time
	// and must hold no read transaction open.
	body, err := svc.artifactRepresentation(ctx, row.ArtifactSnapshot, req.GetRepresentation())
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	meta := artifactRevisionFromGetRow(row, isDirectArtifactCaller(caller))
	response := &leapmuxv1.GetArtifactResponse{
		View: &leapmuxv1.ArtifactRevisionView{Revision: meta, Source: address.GetSource(), Origin: origin},
	}
	return artifactChunk(response, body, req.GetOffset(), req.GetLimit(), svc.payloadBudget(sender))
}

type artifactReadBody struct {
	data           []byte
	representation leapmuxv1.ArtifactRepresentation
	// mediaType is the type of data that differs from the type of the revision. It
	// is empty for every other body.
	mediaType string
}

func decodeArtifactSnapshot(row db.ArtifactSnapshot) ([]byte, error) {
	return artifact.DecodeSnapshot(artifact.Snapshot{
		Source: row.Source, Compression: row.ContentCompression, UncompressedSize: int(row.UncompressedSize),
	})
}

func (svc *Service) artifactRepresentation(ctx context.Context, row db.ArtifactSnapshot, representation leapmuxv1.ArtifactRepresentation) (artifactReadBody, error) {
	if row.UncompressedSize < 1 || row.UncompressedSize > contracts.MaxArtifactSourceBytes {
		return artifactReadBody{}, errors.New("invalid stored snapshot metadata")
	}
	delimited := row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV || row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV
	switch representation {
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE:
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_THUMBNAIL:
		return svc.artifactThumbnail(ctx, row)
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
	data, err := decodeArtifactSnapshot(row)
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
	response.TotalSize, response.Representation, response.MediaType = total, body.representation, body.mediaType
	count, err := chunkLength(total-offset, limit, budget-int64(proto.Size(response)))
	if err != nil {
		return nil, err
	}
	response.Chunk = body.data[offset : offset+count]
	return response, nil
}

// chunkLength returns how many of the remaining bytes fit into space together with
// the tag and the length prefix of a bytes field. A field number below 16 takes a
// tag of one byte, as every chunk field here does.
func chunkLength(remaining uint64, limit uint32, space int64) (uint64, error) {
	if remaining == 0 && space >= 0 {
		return 0, nil
	}
	count := remaining
	if limit > 0 {
		count = min(count, uint64(limit))
	}
	if space > 0 {
		for count = min(count, uint64(space)); count > 0; count-- {
			if int64(count)+int64(protowire.SizeTag(1)+protowire.SizeVarint(count)) <= space {
				return count, nil
			}
		}
	}
	return 0, &rpcStatusError{code: codes.ResourceExhausted, message: "channel has insufficient space for an artifact range"}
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
	direct := isDirectArtifactCaller(caller)
	var excludeArchived int64
	if !direct {
		excludeArchived = 1
	}
	rows, err := q.ListAccessibleArtifactRevisions(ctx, db.ListAccessibleArtifactRevisionsParams{
		OwnerUserID: ownerID, ArtifactID: ref.GetArtifactId(), BeforeOrdinal: int64(before),
		RevisionID: "", ExcludeArchived: excludeArchived, PageSize: int64(limit) + 1,
	})
	if err != nil {
		return nil, err
	}
	pageRows := rows[:min(len(rows), int(limit))]
	revIDs := make([]string, len(pageRows))
	for i, row := range pageRows {
		revIDs[i] = row.ArtifactRevision.ID
	}
	origins, err := batchArtifactOrigins(ctx, q, caller.UserID, revIDs, source, direct)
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
			captureKind:              row.CaptureKind,
			browserTabID:             row.BrowserTabID,
			pageID:                   row.PageID,
			sanitizedURL:             row.SanitizedUrl,
			pageTitle:                row.PageTitle,
			viewportWidth:            row.ViewportWidth,
			viewportHeight:           row.ViewportHeight,
			elementLabel:             row.ElementLabel,
			capturedAtUnixMs:         row.CapturedAtUnixMs,
			imageWidth:               row.ImageWidth,
			imageHeight:              row.ImageHeight,
			computerCaptureKind:      row.ComputerCaptureKind,
			computerTabID:            row.ComputerTabID,
			displayID:                row.DisplayID,
			appName:                  row.AppName,
			windowTitle:              row.WindowTitle,
			computerElementLabel:     row.ComputerElementLabel,
			computerCapturedAtUnixMs: row.ComputerCapturedAtUnixMs,
			computerImageWidth:       row.ComputerImageWidth,
			computerImageHeight:      row.ComputerImageHeight,
		})
		meta := revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.DerivedFromRevisionID,
			visibleFamilyWorkingDir(direct, row.FamilyWorkingDir), prov)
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

// listCursorReserve keeps room for next_cursor, so that a full page never overflows
// the budget of the channel.
const listCursorReserve = 256

func encodeArtifactListCursor(position artifactListPosition) string {
	return artifact.CatalogCursor{
		CreatedAt: timefmt.Format(position.at.Time), KindRank: position.rank, ID: position.id,
	}.Encode()
}

func decodeArtifactListCursor(cursor, workerID string) (artifactListPosition, error) {
	invalid := artifactInvalid("invalid artifact list cursor")
	if cursor == "" {
		return artifactListPosition{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return artifactListPosition{}, invalid
	}
	var parsed artifact.CatalogCursor
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.CreatedAt == "" || parsed.ID == "" ||
		parsed.KindRank < artifact.CatalogRankArtifact || parsed.KindRank > artifact.CatalogRankGroup {
		return artifactListPosition{}, invalid
	}
	at, err := time.Parse(time.RFC3339Nano, parsed.CreatedAt)
	if err != nil {
		return artifactListPosition{}, invalid
	}
	// At the cursor timestamp, skip every row on Workers that sort before
	// the cursor Worker and include every row on Workers that sort after it.
	// idFor applies the rank to each kind of row.
	rank := parsed.KindRank
	if parsed.WorkerID != "" {
		switch strings.Compare(workerID, parsed.WorkerID) {
		case -1:
			rank = artifact.CatalogRankGroup + 1
		case 1:
			rank = artifact.CatalogRankArtifact - 1
		}
	}
	return artifactListPosition{set: true, at: sqltime.NewSQLiteTime(at), rank: rank, id: parsed.ID}, nil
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
	GetGroupIds() []string
}

type parsedArtifactFilter struct {
	sourcePath             string
	kindsJSON              string
	agentIDsJSON           string
	workingDirsJSON        string
	artifactIDsJSON        string
	groupIDsJSON           string
	kinds                  []leapmuxv1.ArtifactKind
	queryLower             string
	sqlQueryLower          string
	unicodeFilterInGo      bool
	searchMatchedArtifacts map[string]struct{}
	searchMatchedGroups    map[string]struct{}
	includeHidden          int64
	filterKinds            int64
	enforceScope           int64
	filterAgents           int64
	filterWorkingDirs      int64
	filterArtifactIDs      int64
	filterGroupIDs         int64
	excludeArchived        int64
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
		out.kinds = append(out.kinds, k)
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
	out.groupIDsJSON, out.filterGroupIDs, err = marshalNonEmptyFilter(req.GetGroupIds(), contracts.MaxArtifactBatch, "too many group IDs in list filter")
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

func (f parsedArtifactFilter) listParams(owner string, position artifactListPosition, pageSize int64) db.ListArtifactFamiliesParams {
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
		FilterGroupIds:    f.filterGroupIDs,
		AgentIdsJson:      f.agentIDsJSON,
		WorkingDirsJson:   f.workingDirsJSON,
		ArtifactIdsJson:   f.artifactIDsJSON,
		GroupIdsJson:      f.groupIDsJSON,
		HasCursor:         position.hasCursor(),
		CursorCreatedAt:   position.at,
		CursorArtifactID:  position.idFor(artifact.CatalogRankArtifact),
		PageSize:          pageSize,
	}
}

func (f parsedArtifactFilter) listTopLevelParams(owner string, position artifactListPosition, pageSize int64) db.ListTopLevelArtifactFamiliesParams {
	return db.ListTopLevelArtifactFamiliesParams{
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
		FilterGroupIds:    f.filterGroupIDs,
		AgentIdsJson:      f.agentIDsJSON,
		WorkingDirsJson:   f.workingDirsJSON,
		ArtifactIdsJson:   f.artifactIDsJSON,
		HasCursor:         position.hasCursor(),
		CursorCreatedAt:   position.at,
		CursorArtifactID:  position.idFor(artifact.CatalogRankArtifact),
		PageSize:          pageSize,
	}
}

func (f parsedArtifactFilter) listActiveParams(owner string, topLevelOnly bool, position artifactListPosition, pageSize int64) db.ListActiveArtifactFamiliesParams {
	var topLevel int64
	if topLevelOnly {
		topLevel = 1
	}
	return db.ListActiveArtifactFamiliesParams{
		OwnerUserID:       owner,
		TopLevelOnly:      topLevel,
		IncludeHidden:     f.includeHidden,
		SourcePath:        f.sourcePath,
		FilterKinds:       f.filterKinds,
		KindsJson:         f.kindsJSON,
		QueryLower:        f.sqlQueryLower,
		EnforceScope:      f.enforceScope,
		FilterAgents:      f.filterAgents,
		FilterWorkingDirs: f.filterWorkingDirs,
		FilterArtifactIds: f.filterArtifactIDs,
		FilterGroupIds:    f.filterGroupIDs,
		AgentIdsJson:      f.agentIDsJSON,
		WorkingDirsJson:   f.workingDirsJSON,
		ArtifactIdsJson:   f.artifactIDsJSON,
		GroupIdsJson:      f.groupIDsJSON,
		HasCursor:         position.hasCursor(),
		CursorCreatedAt:   position.at,
		CursorArtifactID:  position.idFor(artifact.CatalogRankArtifact),
		PageSize:          pageSize,
	}
}

func artifactRowPositionTime(row db.ListArtifactFamiliesRow, direct bool) sqltime.SQLiteTime {
	if direct {
		return row.ArtifactFamily.LatestRevisionCreatedAt
	}
	return row.ArtifactRevision.CreatedAt
}

// artifactSummary describes one family by the revision in the row. For a caller
// that must not see archived work, that revision is the newest one that is not
// archived, and the origin fields come from it instead of from the family, whose
// creator can be archived.
func artifactSummary(row db.ListArtifactFamiliesRow, direct bool, source *leapmuxv1.ArtifactSource, origin *leapmuxv1.ArtifactOrigin) *leapmuxv1.ArtifactSummary {
	prov := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:              row.CaptureKind,
		browserTabID:             row.BrowserTabID,
		pageID:                   row.PageID,
		sanitizedURL:             row.SanitizedUrl,
		pageTitle:                row.PageTitle,
		viewportWidth:            row.ViewportWidth,
		viewportHeight:           row.ViewportHeight,
		elementLabel:             row.ElementLabel,
		capturedAtUnixMs:         row.CapturedAtUnixMs,
		imageWidth:               row.ImageWidth,
		imageHeight:              row.ImageHeight,
		computerCaptureKind:      row.ComputerCaptureKind,
		computerTabID:            row.ComputerTabID,
		displayID:                row.DisplayID,
		appName:                  row.AppName,
		windowTitle:              row.WindowTitle,
		computerElementLabel:     row.ComputerElementLabel,
		computerCapturedAtUnixMs: row.ComputerCapturedAtUnixMs,
		computerImageWidth:       row.ComputerImageWidth,
		computerImageHeight:      row.ComputerImageHeight,
	})
	summary := &leapmuxv1.ArtifactSummary{
		Latest: &leapmuxv1.ArtifactRevisionView{
			Revision: revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
				row.MediaType, row.FileName, row.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID,
				visibleFamilyWorkingDir(direct, row.ArtifactFamily.WorkingDir), prov),
			Source: source,
			Origin: origin,
		},
		RevisionCount:     uint64(row.VisibleRevisionCount),
		AuthorAgentId:     row.ArtifactFamily.AuthorAgentID,
		AuthorTerminalId:  row.ArtifactFamily.AuthorTerminalID,
		SourcePath:        row.ArtifactFamily.SourcePath,
		WorkingDir:        row.ArtifactFamily.WorkingDir,
		Hidden:            row.ArtifactFamily.HiddenFromLibraryAt.Valid,
		ParentGroupId:     row.ArtifactFamily.ParentGroupID.String,
		RootGroupId:       row.ArtifactFamily.RootGroupID,
		GroupRelativePath: row.ArtifactFamily.GroupRelativePath,
	}
	if !direct {
		summary.AuthorAgentId = row.ArtifactRevision.AuthorAgentID
		summary.AuthorTerminalId = row.ArtifactRevision.AuthorTerminalID
		summary.SourcePath = row.ArtifactRevision.SourcePath
		summary.WorkingDir = row.ArtifactRevision.WorkingDir
	}
	return summary
}

func parseArtifactListMode(mode leapmuxv1.ArtifactListMode) (leapmuxv1.ArtifactListMode, error) {
	switch mode {
	case leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_UNSPECIFIED,
		leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY:
		return leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY, nil
	case leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL,
		leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY:
		return mode, nil
	default:
		return leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_UNSPECIFIED, artifactInvalid("invalid artifact list mode")
	}
}

func (svc *Service) listArtifacts(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListArtifactsRequest, sender channel.ResponseWriter) (*leapmuxv1.ListArtifactsResponse, error) {
	launch := svc.artifactLaunch(caller)
	direct, err := svc.authorizeArtifactCallerIdentity(caller, launch)
	if err != nil {
		return nil, err
	}
	mode, err := parseArtifactListMode(req.GetMode())
	if err != nil {
		return nil, err
	}
	limit := min(req.GetLimit(), 100)
	if limit == 0 {
		limit = 50
	}
	position, err := decodeArtifactListCursor(req.GetCursor(), svc.WorkerID)
	if err != nil {
		return nil, err
	}

	filter, err := svc.parseArtifactFilter(req, direct)
	if err != nil {
		return nil, err
	}
	svc.augmentArtifactFilterWithSearch(ctx, caller, req, mode, direct, &filter)

	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if err := verifyArtifactCallerWorkspace(ctx, q, caller, launch); err != nil {
		return nil, err
	}
	budget := svc.payloadBudget(sender)
	response, err := svc.listArtifactCatalog(ctx, q, caller.UserID, filter, position, int(limit), budget, mode)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return response, nil
}

func (svc *Service) augmentArtifactFilterWithSearch(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListArtifactsRequest, mode leapmuxv1.ArtifactListMode, direct bool, filter *parsedArtifactFilter) {
	if filter.queryLower == "" || !svc.ensureSearchOwnerReady(ctx, caller) || svc.Search == nil || svc.Search.Docs == nil {
		return
	}
	parsed := query.Parse(strings.TrimSpace(req.GetQuery()))
	if parsed.Error != "" || parsed.Expr == nil {
		return
	}

	restrictToRevisions := len(req.GetKinds()) > 0 || len(req.GetArtifactIds()) > 0 || strings.TrimSpace(req.GetSourcePath()) != ""
	var domains []leapmuxv1.SearchDocDomain
	switch mode {
	case leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_GROUPS_ONLY:
		if restrictToRevisions {
			filter.searchMatchedArtifacts = make(map[string]struct{})
			filter.searchMatchedGroups = make(map[string]struct{})
			filter.sqlQueryLower = ""
			filter.unicodeFilterInGo = true
			return
		}
		domains = []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP}
	case leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL:
		if restrictToRevisions {
			domains = []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT}
		} else {
			domains = []leapmuxv1.SearchDocDomain{
				leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT,
				leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP,
			}
		}
	default:
		domains = []leapmuxv1.SearchDocDomain{leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT}
	}

	normWorkingDirs := make([]string, 0, len(req.GetWorkingDirs()))
	for _, wd := range req.GetWorkingDirs() {
		if strings.TrimSpace(wd) != "" {
			normWorkingDirs = append(normWorkingDirs, pathutil.Canonicalize(wd))
		}
	}

	svc.Search.ownerMu.RLock()
	if !svc.Search.ownerMatchesLocked(caller.UserID) {
		svc.Search.ownerMu.RUnlock()
		return
	}
	snap := svc.Search.Docs.Status(ctx)
	if !snap.BackfillComplete || snap.Paused || snap.State != leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_READY {
		svc.Search.ownerMu.RUnlock()
		return
	}
	vocabLookup := svc.Search.Docs.VocabLookup(ctx)
	res, err := svc.Search.Docs.Search(ctx, docindex.SearchOptions{
		Domains:         domains,
		Parsed:          parsed,
		ParentIDs:       req.GetArtifactIds(),
		ArtifactKinds:   req.GetKinds(),
		AuthorAgentIDs:  req.GetAgentIds(),
		WorkingDirs:     normWorkingDirs,
		IncludeArchived: direct,
		IncludeHidden:   req.GetIncludeHidden(),
		AllVersions:     false,
		Limit:           1000,
	})
	svc.Search.ownerMu.RUnlock()
	if err != nil || res.IndexWarming {
		return
	}

	owner := caller.UserID.String()
	includeHidden := req.GetIncludeHidden()
	compiledExpr := docindex.CompileExpressionWithOptions(parsed.Expr, docindex.CompileOptions{
		AllowSubstring: false,
		VocabLookup:    vocabLookup,
	})
	cache := newArtifactVerifyCache()
	matchedArtifacts := make(map[string]struct{})
	matchedGroups := make(map[string]struct{})
	for _, c := range res.Candidates {
		switch c.Domain {
		case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT:
			if artifactID, ok := svc.verifyArtifactListRevisionCandidate(ctx, owner, direct, includeHidden, req, normWorkingDirs, c.SourceID, compiledExpr, cache); ok {
				matchedArtifacts[artifactID] = struct{}{}
			}
		case leapmuxv1.SearchDocDomain_SEARCH_DOC_DOMAIN_ARTIFACT_GROUP:
			if svc.verifyArtifactListGroupCandidate(ctx, owner, direct, includeHidden, req, normWorkingDirs, c.SourceID, compiledExpr, cache) {
				matchedGroups[c.SourceID] = struct{}{}
			}
		default:
		}
	}
	filter.searchMatchedArtifacts = matchedArtifacts
	filter.searchMatchedGroups = matchedGroups
	filter.sqlQueryLower = ""
	filter.unicodeFilterInGo = true
}

func (svc *Service) verifyArtifactListRevisionCandidate(
	ctx context.Context,
	owner string,
	direct bool,
	includeHidden bool,
	req *leapmuxv1.ListArtifactsRequest,
	normWorkingDirs []string,
	revisionID string,
	compiledExpr *docindex.CompiledExpression,
	cache *artifactVerifyCache,
) (string, bool) {
	row, ok := svc.loadArtifactRevisionRow(ctx, owner, revisionID)
	if !ok || row.familyLatestID != revisionID {
		return "", false
	}
	if len(req.GetKinds()) > 0 && !slices.Contains(req.GetKinds(), row.snapKind) {
		return "", false
	}
	if len(req.GetArtifactIds()) > 0 && !slices.Contains(req.GetArtifactIds(), row.artifactID) {
		return "", false
	}
	if len(req.GetAgentIds()) > 0 && !slices.Contains(req.GetAgentIds(), row.authorAgentID) {
		return "", false
	}
	if len(normWorkingDirs) > 0 && !slices.Contains(normWorkingDirs, pathutil.Canonicalize(row.workingDir)) {
		return "", false
	}
	if len(req.GetGroupIds()) > 0 && !svc.matchesArtifactGroupFilterCached(ctx, owner, row.familyRootGrpID, row.familyParentGrpID.String, "", row.familyGrpPath, req.GetGroupIds(), cache) {
		return "", false
	}
	if sp := strings.TrimSpace(req.GetSourcePath()); sp != "" {
		if !strings.Contains(strings.ToLower(row.sourcePath), strings.ToLower(sp)) &&
			!strings.Contains(strings.ToLower(row.snapFileName), strings.ToLower(sp)) {
			return "", false
		}
	}
	if !direct && svc.isArtifactAuthorArchivedCached(ctx, row.authorAgentID, row.authorTerminalID, cache) {
		return "", false
	}
	hidden := row.familyHiddenAt.Valid && row.familyHiddenAt.String != ""
	if !hidden && row.familyRootGrpID != "" {
		hidden = svc.isAnyAncestorArtifactGroupHiddenCached(ctx, owner, row.familyRootGrpID, row.familyGrpPath, cache)
	}
	if hidden && !includeHidden {
		return "", false
	}
	extracted := decodeAndExtractArtifact(row)
	combined := strings.TrimSpace(strings.Join([]string{row.title, row.summary, row.snapFileName, row.sourcePath, row.familyGrpPath, extracted.Body}, "\n"))
	if !compiledExpr.MatchText(combined) {
		return "", false
	}
	return row.artifactID, true
}

func (svc *Service) verifyArtifactListGroupCandidate(
	ctx context.Context,
	owner string,
	direct bool,
	includeHidden bool,
	req *leapmuxv1.ListArtifactsRequest,
	normWorkingDirs []string,
	groupID string,
	compiledExpr *docindex.CompiledExpression,
	cache *artifactVerifyCache,
) bool {
	if svc.Queries == nil {
		return false
	}
	if len(req.GetKinds()) > 0 || len(req.GetArtifactIds()) > 0 || req.GetSourcePath() != "" {
		return false
	}
	row, ok := svc.loadArtifactGroupRow(ctx, owner, groupID)
	if !ok {
		return false
	}
	if len(req.GetGroupIds()) > 0 && !svc.matchesArtifactGroupFilterCached(ctx, owner, row.rootGroupID, row.parentGroupID.String, groupID, row.relPath, req.GetGroupIds(), cache) {
		return false
	}
	if len(req.GetAgentIds()) > 0 || len(normWorkingDirs) > 0 {
		if !svc.artifactGroupMatchesContributorFilters(ctx, owner, row.rootGroupID, row.relPath, req.GetAgentIds(), normWorkingDirs) {
			return false
		}
	}
	if !direct {
		ownerUID, ownerOK := userid.New(owner)
		if !ownerOK {
			return false
		}
		active, countErr := svc.Queries.CountActiveArtifactGroupContributors(ctx, dbCountGroupParams(ownerUID.String(), groupID))
		if countErr != nil || active == 0 {
			return false
		}
	}
	hidden := (row.hiddenAt.Valid && row.hiddenAt.String != "") || svc.isAnyAncestorArtifactGroupHiddenCached(ctx, owner, row.rootGroupID, row.relPath, cache)
	if hidden && !includeHidden {
		return false
	}
	combined := strings.TrimSpace(strings.Join([]string{row.title, row.summary, row.relPath}, "\n"))
	return compiledExpr.MatchText(combined)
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
	if err := verifyArtifactCallerWorkspace(ctx, q, caller, launch); err != nil {
		return err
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
	svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, family.RootGroupID, family.ID)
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
	// Hold the publish lock from the write to the event, as TabPayloadStore.Register
	// does. Two changes of one tab then reach a client in the order of their commits.
	unlockPublish := svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, tabID)
	defer unlockPublish()

	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)

	row, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: ownerID, TabID: tabID})
	if err != nil {
		return nil, artifactNotFoundOrErr(err)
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
		Source: artifactTabSource(tabID),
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
