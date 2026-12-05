package service

import (
	"context"
	"crypto/sha256"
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

func artifactMeta(row db.GetArtifactRevisionMetadataRow, source *leapmuxv1.ArtifactSource) *leapmuxv1.ArtifactRevision {
	return revisionMeta(row.ArtifactRevision, source, row.Kind, row.SchemaVersion,
		row.MediaType, row.FileName, row.UncompressedSize, row.Sha256, row.ArtifactFamily.DerivedFromRevisionID)
}

func revisionMeta(row db.ArtifactRevision, source *leapmuxv1.ArtifactSource, kind leapmuxv1.ArtifactKind,
	schemaVersion int64, mediaType, fileName string, size int64, digest []byte, derivedFrom string,
) *leapmuxv1.ArtifactRevision {
	return &leapmuxv1.ArtifactRevision{
		Address: &leapmuxv1.ArtifactAddress{
			Ref:    &leapmuxv1.ArtifactRef{ArtifactId: row.ArtifactID, RevisionId: row.ID},
			Source: source,
		},
		Ordinal: uint64(row.Ordinal), Kind: kind, SchemaVersion: uint32(schemaVersion),
		Title: row.Title, Summary: row.Summary, CreatedAt: timefmt.Format(row.CreatedAt.Time),
		Sha256: digest, MediaType: mediaType, FileName: fileName, SourceSize: uint64(size),
		DerivedFromRevisionId: derivedFrom,
	}
}

func findArtifactOrigin(ctx context.Context, q *db.Queries, owner string, address *leapmuxv1.ArtifactAddress) (*leapmuxv1.ArtifactOrigin, error) {
	preferredMessageID := address.GetSource().GetMessageId()
	if preferredMessageID != "" {
		row, err := q.GetArtifactMessageAccess(ctx, db.GetArtifactMessageAccessParams{
			OwnerUserID: owner, ArtifactID: address.GetRef().GetArtifactId(),
			MessageID:  preferredMessageID,
			RevisionID: address.GetRef().GetRevisionId(),
		})
		if err == nil {
			return &leapmuxv1.ArtifactOrigin{AgentId: row.AgentID, MessageId: row.ID, MessageSeq: row.Seq}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	row, err := q.FindArtifactRevisionOrigin(ctx, db.FindArtifactRevisionOriginParams{
		OwnerUserID: owner, RevisionID: address.GetRef().GetRevisionId(),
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
		origin, err = findArtifactOrigin(ctx, q, caller.UserID.String(), address)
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
	meta := revisionMeta(row.ArtifactRevision, address.GetSource(), snapshot.Kind, snapshot.SchemaVersion,
		snapshot.MediaType, snapshot.FileName, snapshot.UncompressedSize, snapshot.Sha256, row.ArtifactFamily.DerivedFromRevisionID)
	response := &leapmuxv1.GetArtifactResponse{Revision: meta, Origin: origin}
	return artifactChunk(response, body, req.GetOffset(), req.GetLimit(), svc.payloadBudget(sender))
}

type artifactReadBody struct {
	data   []byte
	digest [sha256.Size]byte
}

func artifactRepresentation(row db.ArtifactSnapshot, representation leapmuxv1.ArtifactRepresentation) (artifactReadBody, error) {
	if len(row.Sha256) != sha256.Size || row.UncompressedSize < 1 || row.UncompressedSize > contracts.MaxArtifactSourceBytes {
		return artifactReadBody{}, errors.New("invalid stored snapshot metadata")
	}
	sourceDigest := [sha256.Size]byte(row.Sha256)
	data, err := artifact.DecodeSnapshot(artifact.Snapshot{
		Source: row.Source, Compression: row.ContentCompression,
		UncompressedSize: int(row.UncompressedSize), SHA256: sourceDigest,
	})
	if err != nil {
		return artifactReadBody{}, err
	}
	source := artifactReadBody{data: data, digest: sourceDigest}
	delimited := row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV || row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV
	switch representation {
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE:
		return source, nil
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW:
		if len(row.MarkdownPreview) > 0 {
			if len(row.MarkdownPreviewSha256) != sha256.Size || row.MarkdownPreviewSize < 1 || row.MarkdownPreviewSize > contracts.MaxArtifactMarkupBytes {
				return artifactReadBody{}, errors.New("invalid stored Markdown preview metadata")
			}
			previewDigest := [sha256.Size]byte(row.MarkdownPreviewSha256)
			preview, err := artifact.DecodeSnapshot(artifact.Snapshot{
				Source: row.MarkdownPreview, Compression: row.MarkdownPreviewCompression,
				UncompressedSize: int(row.MarkdownPreviewSize), SHA256: previewDigest,
			})
			if err != nil {
				return artifactReadBody{}, err
			}
			return artifactReadBody{data: preview, digest: previewDigest}, nil
		}
		if !delimited {
			return source, nil
		}
		fallthrough
	case leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE:
		if !delimited {
			return artifactReadBody{}, artifactInvalid("this artifact has no delimited table representation")
		}
		table, err := artifact.ParseDelimitedTable(row.Kind, data)
		if err != nil {
			return artifactReadBody{}, err
		}
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(table)
		if err != nil {
			return artifactReadBody{}, err
		}
		return artifactReadBody{data: encoded, digest: sha256.Sum256(encoded)}, nil
	default:
		return artifactReadBody{}, artifactInvalid("select a supported artifact representation")
	}
}

func artifactChunk(response *leapmuxv1.GetArtifactResponse, body artifactReadBody, offset uint64, limit uint32, budget int64) (*leapmuxv1.GetArtifactResponse, error) {
	total := uint64(len(body.data))
	if offset > total {
		return nil, artifactInvalid("artifact read offset exceeds representation length")
	}
	response.TotalSize, response.RepresentationSha256 = total, body.digest[:]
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
		meta := revisionMeta(row.ArtifactRevision, source, row.Kind, row.SchemaVersion,
			row.MediaType, row.FileName, row.UncompressedSize, row.Sha256, row.DerivedFromRevisionID)
		origin := localOrigin
		if origin == nil {
			origin, err = findArtifactOrigin(ctx, q, caller.UserID.String(), meta.GetAddress())
			if err != nil {
				return nil, err
			}
		}
		meta.OriginAgentId, meta.OriginMessageId, meta.OriginMessageSeq = origin.GetAgentId(), origin.GetMessageId(), origin.GetMessageSeq()
		size := int64(protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(meta)))
		if used+size+cursorOverhead > budget {
			break
		}
		response.Revisions = append(response.Revisions, meta)
		used += size
	}
	if len(response.Revisions) < len(rows) {
		if len(response.Revisions) == 0 {
			return nil, &artifactRequestError{code: codes.ResourceExhausted, message: "channel has insufficient space for artifact history"}
		}
		response.NextBeforeOrdinal = response.Revisions[len(response.Revisions)-1].GetOrdinal()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return response, nil
}
