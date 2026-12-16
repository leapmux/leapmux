package service

import (
	"context"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/validate"
)

// validateSyncClientMeta validates optional lane-scoped client_id and
// client_seq fields carried on direct-push Hub mutation RPCs before opening a
// SQL transaction.
func validateSyncClientMeta(clientID string, clientSeq uint64) error {
	if err := validate.SyncClientMeta(clientID, clientSeq); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return nil
}

// upsertSyncClientAck records the caller's lane-scoped client sequence watermark
// inside an active SQL transaction when both client_id and client_seq are set.
func upsertSyncClientAck(ctx context.Context, tx store.Store, userID userid.UserID, clientID string, clientSeq uint64) error {
	if clientID == "" || clientSeq == 0 {
		return nil
	}
	return tx.UserSync().UpsertClientAck(ctx, userID, clientID, clientSeq, time.Now().UTC())
}

func publishSync(b syncbus.SyncBroadcaster, userID userid.UserID, note syncbus.Notification) {
	if b == nil {
		return
	}
	b.Publish(userID, note)
}
