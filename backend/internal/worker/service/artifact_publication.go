package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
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
	envelope  artifactPublicationPayload
	document  artifact.Document
	snapshot  artifact.Snapshot
	kind      leapmuxv1.ArtifactKind
	requestID string
	digest    []byte
	base      *leapmuxv1.ArtifactAddress
	write     messageWrite
}

func artifactPublicationDigest(req *leapmuxv1.PublishArtifactRequest) ([]byte, error) {
	base, err := proto.MarshalOptions{Deterministic: true}.Marshal(req.GetBase())
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	for _, part := range [][]byte{
		binary.BigEndian.AppendUint32(nil, uint32(req.GetKind())), []byte(req.GetMediaType()),
		[]byte(req.GetFileName()), []byte(req.GetTitle()), []byte(req.GetSummary()), req.GetSource(), base,
	} {
		writeArtifactDigestPart(h, part)
	}
	return h.Sum(nil), nil
}

func artifactKindToken(kind leapmuxv1.ArtifactKind) string {
	return strings.ToLower(strings.TrimPrefix(kind.String(), "ARTIFACT_KIND_"))
}

func (svc *Service) publishArtifactRevision(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactPublication, error) {
	if svc.artifactLaunch(caller).agentID == "" || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return nil, errArtifactAccess
	}
	if len(req.GetRequestId()) == 0 || utf8.RuneCountInString(req.GetRequestId()) > 80 || strings.ContainsRune(req.GetRequestId(), 0) ||
		len(req.GetSource()) == 0 || len(req.GetSource()) > contracts.MaxArtifactSourceBytes {
		return nil, artifactInvalid("publication requires a request ID of at most 80 characters and source within the artifact size limit")
	}
	turn := svc.Output.captureArtifactTurn(caller.SourceTabID)
	digest, err := artifactPublicationDigest(req)
	if err != nil {
		return nil, err
	}
	var receipt *leapmuxv1.ArtifactPublication
	err = func() error {
		svc.agentCleanups.mu.Lock()
		defer svc.agentCleanups.mu.Unlock()
		if svc.agentCleanups.artifactLaunchLocked(caller).agentID == "" {
			return errArtifactAccess
		}
		var err error
		receipt, err = loadArtifactPublication(ctx, svc.Queries, caller, req.GetRequestId(), digest)
		return err
	}()
	if err != nil || receipt != nil {
		return receipt, err
	}
	if turn == nil {
		return nil, artifactTurnEnded()
	}

	prepared, err := svc.prepareArtifactPublication(ctx, caller, req, digest, turn)
	if err != nil {
		return nil, err
	}
	result, committed, err := svc.commitArtifactPublication(ctx, caller, turn, prepared)
	if committed {
		svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, result.GetRevision().GetAddress().GetRef().GetArtifactId())
		svc.Watchers.DrainAgentEvents(caller.SourceTabID)
	}
	return result, err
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

func (svc *Service) prepareArtifactPublication(
	ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactRequest,
	digest []byte, turn *providerTurnAdmission,
) (preparedArtifactPublication, error) {
	kind := req.GetKind()
	agentRow, err := openArtifactAgent(ctx, svc.Queries, caller.SourceTabID)
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	artifactID := id.Generate()
	ordinal := int64(1)
	if base := req.GetBase(); base != nil {
		if err := svc.authorizeArtifactAddress(ctx, svc.Queries, caller, base); err != nil {
			return preparedArtifactPublication{}, err
		}
		row, err := loadArtifactRevisionMetadata(ctx, svc.Queries, caller.UserID.String(), base.GetRef())
		if err != nil {
			return preparedArtifactPublication{}, err
		}
		if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
			kind = row.Kind
		}
		if kind != row.Kind {
			return preparedArtifactPublication{}, artifactInvalid("a revision must preserve the artifact kind")
		}
		if row.ArtifactFamily.AuthorAgentID == agentRow.ID {
			artifactID = row.ArtifactFamily.ID
			ordinal = row.ArtifactRevision.Ordinal + 1
		}
	}
	doc, err := artifact.ValidateSource(kind, req.GetSource(), req.GetMediaType(), req.GetFileName())
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	title, summary := req.GetTitle(), req.GetSummary()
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
	snapshot, err := artifact.EncodeSnapshot(req.GetSource())
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	envelope := artifactPublicationPayload{
		ArtifactID: artifactID, RevisionID: id.Generate(), Ordinal: ordinal,
		Kind: artifactKindToken(kind), Title: title, Summary: summary, Inline: doc.Inline,
		MediaType: doc.MediaType, FileName: doc.FileName, SourceSize: len(req.GetSource()),
	}
	content, err := json.Marshal(artifactPublicationEnvelope{Publication: envelope})
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	write := svc.Output.prepareMessageWithSpanLines(agentRow.ID, agentRow.AgentProvider,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX,
		agent.MessageContent{Original: content, AgentSessionID: turn.session.id},
		agent.SpanInfo{}, 0, 0, "[]")
	return preparedArtifactPublication{
		envelope: envelope, document: doc, snapshot: snapshot, kind: kind,
		requestID: req.GetRequestId(), digest: digest, base: req.GetBase(), write: write,
	}, nil
}

func openArtifactAgent(ctx context.Context, q *db.Queries, agentID string) (db.Agent, error) {
	row, err := q.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.ClosedAt.Valid || row.WorkspaceArchived || row.ParentAgentID.Valid)) {
		return db.Agent{}, artifactTurnEnded()
	}
	return row, err
}

// commitArtifactPublication prevents a turn change and IPC retirement from
// slipping between admission and commit. Event delivery starts after commit,
// with the root mutation lease still holding transcript order.
func (svc *Service) commitArtifactPublication(ctx context.Context, caller channel.Caller, turn *providerTurnAdmission, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactPublication, bool, error) {
	mutation := svc.Output.transcriptMutationMutex(caller.SourceTabID)
	mutation.RLock()
	defer mutation.RUnlock()
	var committed bool
	result, err := func() (*leapmuxv1.ArtifactPublication, error) {
		turn.activity.mu.Lock()
		defer turn.activity.mu.Unlock()
		svc.agentCleanups.mu.Lock()
		defer svc.agentCleanups.mu.Unlock()
		launch := svc.agentCleanups.artifactLaunchLocked(caller)
		if launch.agentID == "" || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
			return nil, errArtifactAccess
		}
		tx, err := svc.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
		q := svc.Queries.WithTx(tx)
		receipt, err := loadArtifactPublication(ctx, q, caller, prepared.requestID, prepared.digest)
		if err != nil || receipt != nil {
			return receipt, err
		}
		if !turn.currentLocked(true) {
			return nil, artifactTurnEnded()
		}
		if _, err := openArtifactAgent(ctx, q, caller.SourceTabID); err != nil {
			return nil, err
		}
		result, err := svc.persistArtifactPublication(ctx, q, caller, launch, prepared)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		committed = true
		return result, nil
	}()
	if committed {
		svc.Output.publishMessageWrite(prepared.write, result.MessageSeq)
	}
	return result, committed, err
}

func (svc *Service) persistArtifactPublication(ctx context.Context, q *db.Queries, caller channel.Caller, launch artifactLaunch, prepared preparedArtifactPublication) (*leapmuxv1.ArtifactPublication, error) {
	envelope := prepared.envelope
	now := sqltime.NewSQLiteTime(svc.Clock.Now())
	derivedFrom := ""
	if base := prepared.base; base != nil {
		if _, err := svc.authorizeArtifactAddressFor(ctx, q, caller, base, launch); err != nil {
			return nil, err
		}
		row, err := loadArtifactRevisionMetadata(ctx, q, caller.UserID.String(), base.GetRef())
		if err != nil {
			return nil, err
		}
		head, err := q.GetArtifactHead(ctx, row.ArtifactFamily.ID)
		if err != nil {
			return nil, err
		}
		if head.ID != row.ArtifactRevision.ID {
			return nil, &artifactRequestError{code: codes.Aborted, message: "artifact base revision is no longer current"}
		}
		if row.ArtifactFamily.ID != envelope.ArtifactID {
			derivedFrom = row.ArtifactRevision.ID
		}
	}
	if envelope.Ordinal == 1 {
		if err := q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
			ID: envelope.ArtifactID, OwnerUserID: caller.UserID.String(), AuthorAgentID: caller.SourceTabID,
			DerivedFromRevisionID: derivedFrom, CreatedAt: now,
		}); err != nil {
			return nil, err
		}
	}
	snapshotID := id.Generate()
	if err := createArtifactSnapshot(ctx, q, snapshotID, prepared.kind, prepared.document, prepared.snapshot); err != nil {
		return nil, err
	}
	revision, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: envelope.RevisionID, ArtifactID: envelope.ArtifactID, SnapshotID: snapshotID,
		Title: envelope.Title, Summary: envelope.Summary, CreatedAt: now,
	})
	if err != nil {
		return nil, err
	}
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
	if err := q.CreateArtifactPublicationReceipt(ctx, db.CreateArtifactPublicationReceiptParams{
		AgentID: caller.SourceTabID, RequestID: prepared.requestID, RequestSha256: prepared.digest,
		RevisionID: revision.ID, MessageID: messageID,
	}); err != nil {
		return nil, err
	}
	row, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: caller.UserID.String(), ID: revision.ID})
	if err != nil {
		return nil, err
	}
	meta := artifactMeta(row, artifactMessageSource(messageID))
	meta.OriginAgentId, meta.OriginMessageId, meta.OriginMessageSeq = caller.SourceTabID, messageID, seq
	return &leapmuxv1.ArtifactPublication{Revision: meta, MessageSeq: seq}, nil
}

func loadArtifactPublication(ctx context.Context, q *db.Queries, caller channel.Caller, requestID string, digest []byte) (*leapmuxv1.ArtifactPublication, error) {
	receipt, err := q.GetArtifactPublicationReceipt(ctx, db.GetArtifactPublicationReceiptParams{
		AgentID: caller.SourceTabID, RequestID: requestID,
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
	row, err := q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: caller.UserID.String(), ID: receipt.RevisionID})
	if err != nil {
		return nil, err
	}
	message, err := q.GetMessageByAgentAndID(ctx, db.GetMessageByAgentAndIDParams{AgentID: caller.SourceTabID, ID: receipt.MessageID})
	if err != nil {
		return nil, err
	}
	meta := artifactMeta(row, artifactMessageSource(message.ID))
	meta.OriginAgentId, meta.OriginMessageId, meta.OriginMessageSeq = message.AgentID, message.ID, message.Seq
	return &leapmuxv1.ArtifactPublication{Revision: meta, MessageSeq: message.Seq}, nil
}
