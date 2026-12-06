package service

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func registerArtifactHandlers(d ownerOnlyRegistrar, svc *Service) {
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, dispatchPlain, svc.getArtifact)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, dispatchPlain, svc.listArtifactRevisions)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, dispatchTracked, svc.publishArtifactRevision)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure, dispatchTracked, svc.discoverArtifacts)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure, dispatchPlain, svc.stageArtifactDiscovery)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, dispatchTracked, svc.linkArtifactRevision)
	registerArtifactHandler(d, leapmuxv1connect.WorkerArtifactServiceListMessageArtifactsProcedure, dispatchPlain, svc.listMessageArtifacts)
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

type artifactRequestError struct {
	code    codes.Code
	message string
}

func (e *artifactRequestError) Error() string { return e.message }

func artifactInvalid(message string) error {
	return &artifactRequestError{code: codes.InvalidArgument, message: message}
}

func sendArtifactError(sender channel.ResponseWriter, err error) {
	var request *artifactRequestError
	var input *artifact.InputError
	switch {
	case errors.Is(err, errArtifactAccess):
		sendPermissionDenied(sender, errArtifactAccess.Error())
	case errors.As(err, &request):
		_ = sender.SendError(int32(request.code), request.message)
	case errors.As(err, &input):
		sendInvalidArgument(sender, input.Error())
	case errors.Is(err, context.Canceled):
		_ = sender.SendError(int32(codes.Canceled), "artifact request cancelled")
	case errors.Is(err, context.DeadlineExceeded):
		_ = sender.SendError(int32(codes.DeadlineExceeded), "artifact request timed out")
	default:
		sendInternalError(sender, "artifact storage is unavailable")
	}
}

func artifactMessageView(row db.GetArtifactRevisionMetadataRow, agentID, messageID string, seq int64) *leapmuxv1.ArtifactRevisionView {
	return &leapmuxv1.ArtifactRevisionView{
		Revision: revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID),
		Source: artifactMessageSource(messageID),
		Origin: &leapmuxv1.ArtifactOrigin{AgentId: agentID, MessageId: messageID, MessageSeq: seq},
	}
}

func revisionMeta(row db.ArtifactRevision, kind leapmuxv1.ArtifactKind,
	schemaVersion int64, mediaType, fileName string, size int64, derivedFrom string,
) *leapmuxv1.ArtifactRevision {
	return &leapmuxv1.ArtifactRevision{
		Ref:     &leapmuxv1.ArtifactRef{ArtifactId: row.ArtifactID, RevisionId: row.ID},
		Ordinal: uint64(row.Ordinal), Kind: kind, SchemaVersion: uint32(schemaVersion),
		Title: row.Title, Summary: row.Summary, CreatedAt: timefmt.Format(row.CreatedAt.Time),
		MediaType: mediaType, FileName: fileName, SourceSize: uint64(size),
		DerivedFromRevisionId: derivedFrom,
	}
}

func findArtifactOrigin(ctx context.Context, q *db.Queries, owner string, ref *leapmuxv1.ArtifactRef, source *leapmuxv1.ArtifactSource) (*leapmuxv1.ArtifactOrigin, error) {
	preferredMessageID := source.GetMessageId()
	if preferredMessageID != "" {
		row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
			OwnerUserID: owner, ArtifactID: ref.GetArtifactId(),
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
		OwnerUserID: owner, RevisionID: ref.GetRevisionId(),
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
	origin, err := svc.authorizeArtifactAddressFor(ctx, q, caller, address, launch)
	if err != nil {
		return nil, err
	}
	row, err := loadArtifactRevision(ctx, q, caller.UserID.String(), address.GetRef())
	if err != nil {
		return nil, err
	}
	if origin == nil {
		origin, err = findArtifactOrigin(ctx, q, caller.UserID.String(), address.GetRef(), address.GetSource())
		if err != nil {
			return nil, err
		}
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
	meta := revisionMeta(row.ArtifactRevision, snapshot.Kind, snapshot.SchemaVersion,
		snapshot.MediaType, snapshot.FileName, snapshot.UncompressedSize, row.ArtifactFamily.DerivedFromRevisionID)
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
	return nil, &artifactRequestError{code: codes.ResourceExhausted, message: "channel has insufficient space for an artifact range"}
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
	localOrigin, err := svc.authorizeArtifactAddressFor(ctx, q, caller, address, launch)
	if err != nil {
		return nil, err
	}
	ref, source := address.GetRef(), address.GetSource()
	if _, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID.String(), ref); err != nil {
		return nil, err
	}
	limit := min(req.GetLimit(), 100)
	if limit == 0 {
		limit = 25
	}
	revisionID := ""
	if localOrigin != nil {
		revisionID = ref.GetRevisionId()
	}
	before := req.GetBeforeOrdinal()
	if before > math.MaxInt64 {
		before = 0
	}
	rows, err := q.ListAccessibleArtifactRevisions(ctx, db.ListAccessibleArtifactRevisionsParams{
		OwnerUserID: caller.UserID.String(), ArtifactID: ref.GetArtifactId(), BeforeOrdinal: int64(before),
		RevisionID: revisionID, PageSize: int64(limit) + 1,
	})
	if err != nil {
		return nil, err
	}
	response := &leapmuxv1.ListArtifactRevisionsResponse{}
	budget := svc.payloadBudget(sender)
	// Keep space for a cursor even when the last planned revision fits only
	// after accounting for the actual size of the response entries.
	const cursorOverhead = 1 + 10
	var used int64
	for _, row := range rows[:min(len(rows), int(limit))] {
		meta := revisionMeta(row.ArtifactRevision, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.DerivedFromRevisionID)
		origin := localOrigin
		if origin == nil {
			origin, err = findArtifactOrigin(ctx, q, caller.UserID.String(), meta.GetRef(), source)
			if err != nil {
				return nil, err
			}
		}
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
			return nil, &artifactRequestError{code: codes.ResourceExhausted, message: "channel has insufficient space for artifact history"}
		}
		response.NextBeforeOrdinal = response.Revisions[len(response.Revisions)-1].GetRevision().GetOrdinal()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return response, nil
}
