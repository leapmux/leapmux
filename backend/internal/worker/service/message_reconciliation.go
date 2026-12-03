package service

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"google.golang.org/grpc/codes"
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
	seqs := make([]int64, len(retained))
	var previousSeq int64
	for i, row := range retained {
		seq := row.GetSeq()
		if seq <= previousSeq || row.GetSupplementalRevision() < 0 {
			sendInvalidArgument(sender, "retained sequences must be positive and strictly increasing, with non-negative revisions")
			return
		}
		seqs[i] = seq
		previousSeq = seq
	}
	if len(seqs) == 0 {
		sendProtoResponse(sender, &leapmuxv1.ReconcileAgentMessagesResponse{})
		return
	}

	resp, err := svc.compareRetainedAgentMessages(ctx, agent, retained, seqs, int(svc.payloadBudget(sender)))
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

func (svc *Service) compareRetainedAgentMessages(ctx context.Context, agent db.Agent, retained []*leapmuxv1.RetainedMessageRevision, seqs []int64, payloadLimit int) (*leapmuxv1.ReconcileAgentMessagesResponse, error) {
	queries := svc.Queries
	storedRevisions := make(map[int64]int64, len(retained))
	if !agent.ClosedAt.Valid {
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
		switch {
		case !exists:
			// A separate response per sequence includes at least its share of the packed field.
			size := proto.Size(&leapmuxv1.ReconcileAgentMessagesResponse{RetractedSeqs: []int64{seq}})
			if size > remaining {
				return resp, nil
			}
			resp.RetractedSeqs = append(resp.RetractedSeqs, seq)
			changeBytes += size
		case storedRevision > row.GetSupplementalRevision():
			stored, err := queries.GetMessageByAgentIDAndSeq(ctx, db.GetMessageByAgentIDAndSeqParams{AgentID: agent.ID, Seq: seq})
			if err != nil {
				return nil, err
			}
			message, err := messageToProto(&stored, agent.AgentProvider)
			if err != nil {
				return nil, err
			}
			size := proto.Size(&leapmuxv1.ReconcileAgentMessagesResponse{RevisedMessages: []*leapmuxv1.AgentChatMessage{message}})
			if size > remaining {
				return resp, nil
			}
			resp.RevisedMessages = append(resp.RevisedMessages, message)
			changeBytes += size
		}
		resp.CheckedMessages = checked
	}
	return resp, nil
}
