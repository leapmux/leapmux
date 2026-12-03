package service

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func (svc *Service) reconcileAgentMessages(ctx context.Context, _ channel.Caller, req *leapmuxv1.ReconcileAgentMessagesRequest, agent db.Agent, sender channel.ResponseWriter) {
	retained := req.GetRetained()
	if len(retained) > contracts.RetainedMessageLimit {
		sendInvalidArgument(sender, fmt.Sprintf("at most %d retained messages can be checked", contracts.RetainedMessageLimit))
		return
	}
	var previousSeq int64
	for _, row := range retained {
		seq := row.GetSeq()
		if seq <= previousSeq || row.GetSupplementalRevision() < 0 {
			sendInvalidArgument(sender, "retained sequences must be positive and strictly increasing, with non-negative revisions")
			return
		}
		previousSeq = seq
	}
	if len(retained) == 0 {
		sendProtoResponse(sender, &leapmuxv1.ReconcileAgentMessagesResponse{})
		return
	}

	resp, err := svc.compareRetainedAgentMessages(ctx, agent, retained, int(svc.payloadBudget(sender)))
	if err != nil {
		slog.Error("failed to reconcile retained transcript messages", "agent_id", agent.ID, "error", err)
		sendInternalError(sender, "failed to reconcile retained messages")
		return
	}
	if resp.GetCheckedMessages() == 0 {
		_ = sender.SendError(int32(codes.ResourceExhausted), "the first retained message exceeds the response payload limit")
		return
	}
	sendProtoResponse(sender, resp)
}

func (svc *Service) compareRetainedAgentMessages(ctx context.Context, agent db.Agent, retained []*leapmuxv1.RetainedMessageRevision, payloadLimit int) (*leapmuxv1.ReconcileAgentMessagesResponse, error) {
	queries := svc.Queries
	storedRevisions := make(map[int64]int64, len(retained))
	if !agent.ClosedAt.Valid {
		seqs := make([]int64, len(retained))
		for i, row := range retained {
			seqs[i] = row.GetSeq()
		}
		tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
		queries = svc.Queries.WithTx(tx)
		rows, err := queries.ListMessageRevisions(ctx, db.ListMessageRevisionsParams{AgentID: agent.ID, Seqs: seqs})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			storedRevisions[row.Seq] = row.SupplementalRevision
		}
	}

	resp := &leapmuxv1.ReconcileAgentMessagesResponse{}
	fields := resp.ProtoReflect().Descriptor().Fields()
	retracted := packedReconciliationSequences{seqs: &resp.RetractedSeqs, tagBytes: protowire.SizeTag(fields.ByName("retracted_seqs").Number())}
	unavailable := packedReconciliationSequences{seqs: &resp.UnavailableSeqs, tagBytes: protowire.SizeTag(fields.ByName("unavailable_seqs").Number())}
	singleBodyBudget := payloadLimit - proto.Size(&leapmuxv1.ReconcileAgentMessagesResponse{CheckedMessages: 1})
	var changeBytes int
	for i, row := range retained {
		checked := int32(i + 1)
		// The count can use fewer bytes in a partial response.
		remaining := payloadLimit - changeBytes - proto.Size(&leapmuxv1.ReconcileAgentMessagesResponse{CheckedMessages: checked})
		if remaining < 0 {
			break
		}
		seq := row.GetSeq()
		storedRevision, exists := storedRevisions[seq]
		var sequenceField *packedReconciliationSequences
		switch {
		case !exists:
			sequenceField = &retracted
		case storedRevision > row.GetSupplementalRevision():
			stored, err := queries.GetMessageByAgentIDAndSeq(ctx, db.GetMessageByAgentIDAndSeqParams{AgentID: agent.ID, Seq: seq})
			if err != nil {
				return nil, err
			}
			message, err := messageToProto(&stored, agent.AgentProvider)
			if err != nil {
				slog.Warn("failed to prepare a retained transcript revision", "agent_id", agent.ID, "seq", seq, "error", err)
				sequenceField = &unavailable
				break
			}
			size := proto.Size(&leapmuxv1.ReconcileAgentMessagesResponse{RevisedMessages: []*leapmuxv1.AgentChatMessage{message}})
			if size > singleBodyBudget {
				sequenceField = &unavailable
				break
			}
			if size > remaining {
				return resp, nil
			}
			resp.RevisedMessages = append(resp.RevisedMessages, message)
			changeBytes += size
		}
		if sequenceField != nil {
			size, fits := sequenceField.append(seq, remaining)
			if !fits {
				return resp, nil
			}
			changeBytes += size
		}
		resp.CheckedMessages = checked
	}
	return resp, nil
}

// A packed field has one tag and length prefix, irrespective of its element count.
type packedReconciliationSequences struct {
	seqs         *[]int64
	tagBytes     int
	payloadBytes int
}

func (field *packedReconciliationSequences) append(seq int64, remaining int) (int, bool) {
	next := field.payloadBytes + protowire.SizeVarint(uint64(seq))
	size := field.tagBytes + protowire.SizeBytes(next)
	if field.payloadBytes != 0 {
		size -= field.tagBytes + protowire.SizeBytes(field.payloadBytes)
	}
	if size > remaining {
		return 0, false
	}
	*field.seqs = append(*field.seqs, seq)
	field.payloadBytes = next
	return size, true
}
