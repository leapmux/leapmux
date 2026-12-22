package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	maxBranchDeletionIDBytes         = 128
	maxBranchDeletionRecords         = 1024
	maxBranchDeletionDiagnosticBytes = 4096
	branchDeletionLifetime           = 5 * time.Minute
)

// The same account can reconnect on a different channel. Keep tab-scoped
// callers separate from the account and from other tabs.
type branchDeletionKey struct {
	owner, tab, relay, launch, operation string
	origin                               channel.CallerOrigin
}

func deletionKey(caller channel.Caller, operation string) branchDeletionKey {
	return branchDeletionKey{
		owner: caller.UserID.String(), tab: caller.SourceTabID, relay: caller.RelayWorkerID,
		launch: caller.ControlLaunchID, origin: caller.Origin, operation: operation,
	}
}

// A nil value marks an admitted deletion. Only completed results expire.
// A restart loses this in-memory record, so absence cannot prove failure.
type branchDeletionOutcomes struct {
	mu      sync.Mutex
	entries map[branchDeletionKey]*leapmuxv1.GetBranchDeletionStatusResponse
}

func (o *branchDeletionOutcomes) begin(key branchDeletionKey) codes.Code {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, exists := o.entries[key]; exists {
		return codes.AlreadyExists
	}
	if len(o.entries) >= maxBranchDeletionRecords {
		return codes.ResourceExhausted
	}
	if o.entries == nil {
		o.entries = make(map[branchDeletionKey]*leapmuxv1.GetBranchDeletionStatusResponse)
	}
	o.entries[key] = nil
	return codes.OK
}

func (svc *Service) finishBranchDeletion(key branchDeletionKey, result *leapmuxv1.DeleteBranchResponse, err error) {
	status := &leapmuxv1.GetBranchDeletionStatusResponse{}
	if err != nil {
		status.Outcome = &leapmuxv1.GetBranchDeletionStatusResponse_Refusal{Refusal: truncateGitDiagnostic(err.Error(), maxBranchDeletionDiagnosticBytes)}
	} else {
		status.Outcome = &leapmuxv1.GetBranchDeletionStatusResponse_Result{Result: result}
	}
	o := svc.branchDeletions
	o.mu.Lock()
	o.entries[key] = status
	o.mu.Unlock()
	svc.Clock.AfterFunc(branchDeletionLifetime, func() {
		o.mu.Lock()
		delete(o.entries, key)
		o.mu.Unlock()
	}, "expire-branch-deletion")
}

func (svc *Service) handleGetBranchDeletionStatus(_ context.Context, caller channel.Caller, req *leapmuxv1.GetBranchDeletionStatusRequest, sender channel.ResponseWriter) {
	if req.OperationId == "" || len(req.OperationId) > maxBranchDeletionIDBytes {
		sendInvalidArgument(sender, fmt.Sprintf("A deletion operation ID must contain 1 to %d bytes.", maxBranchDeletionIDBytes))
		return
	}
	o := svc.branchDeletions
	o.mu.Lock()
	status, found := o.entries[deletionKey(caller, req.OperationId)]
	o.mu.Unlock()
	if !found {
		status = &leapmuxv1.GetBranchDeletionStatusResponse{}
	} else if status == nil {
		status = &leapmuxv1.GetBranchDeletionStatusResponse{Outcome: &leapmuxv1.GetBranchDeletionStatusResponse_Pending{Pending: true}}
	}
	sendProtoResponse(sender, status)
}

// The Worker finishes both phases even if the client disconnects. Publish
// the result before replying so a reconnect can observe a lost reply.
func (svc *Service) handleDeleteBranch(_ context.Context, caller channel.Caller, req *leapmuxv1.DeleteBranchRequest, sender channel.ResponseWriter) {
	dir, err := validate.ResolveLiteralPath(req.Path, svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	key := deletionKey(caller, req.OperationId)
	if req.OperationId != "" {
		if len(req.OperationId) > maxBranchDeletionIDBytes {
			sendInvalidArgument(sender, fmt.Sprintf("A deletion operation ID must contain at most %d bytes.", maxBranchDeletionIDBytes))
			return
		}
		if code := svc.branchDeletions.begin(key); code != codes.OK {
			message := "The Worker cannot track another branch deletion yet."
			if code == codes.AlreadyExists {
				message = "The Worker already received this deletion operation ID."
			}
			_ = sender.SendError(int32(code), message)
			return
		}
	}
	ctx, cancel := context.WithTimeout(bgCtx(), 2*branchMutationTimeout)
	defer cancel()
	result := &leapmuxv1.DeleteBranchResponse{}
	err = svc.withRepoIndexLockForDir(ctx, dir, func(current *gitPathInfo) error {
		if _, err := svc.verifyPinnedGit(ctx, caller.UserID, req.GetCheckoutPinId(), dir); err != nil {
			return err
		}
		if req.GetCheckoutPinId() != "" && (current.IsWorktree || current.BranchName != req.GetBranchToDelete()) {
			return errPinChanged
		}
		deletion, deleteErr := deleteBranchInDirWithInfo(ctx, dir, current, req)
		result.DeletedCommit = deletion.deletedCommit
		if !deletion.switched {
			return deleteErr
		}
		// A hook can have changed HEAD. Read the attachment while this
		// mutation still holds the lock, even after a deletion timeout.
		probe, stop := context.WithTimeout(context.WithoutCancel(ctx), gitReadTimeout)
		defer stop()
		info, probeErr := queryGitPathInfo(probe, dir)
		if probeErr == nil {
			result.CheckedOutBranch = info.BranchName
		}
		if deleteErr != nil {
			if probeErr != nil {
				deleteErr = fmt.Errorf("%w. Could not verify the checkout: %v", deleteErr, probeErr)
			}
			result.DeletionError = truncateGitDiagnostic(deleteErr.Error(), maxBranchDeletionDiagnosticBytes)
		}
		return nil
	})
	if err == nil && svc.GitRepos != nil {
		svc.GitRepos.TriggerRefresh(dir)
	}
	if req.OperationId != "" {
		svc.finishBranchDeletion(key, result, err)
	}
	sendBranchMutationResult(sender, result, err)
}
