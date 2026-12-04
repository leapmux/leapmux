package developertools

import (
	"context"
	"errors"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

var errSetupRecoveryScopeUnavailable = errors.New("the original setup route is unavailable")

func (s journalStore) recoveryScope() string {
	return digestParts("setup-recovery-scope-v1", s.principal.namespace(s.account))
}

func (s journalStore) requireRecoveryScope(scope string) error {
	if scope != s.recoveryScope() {
		return errSetupRecoveryScopeUnavailable
	}
	return nil
}

// receiptStore can read a former Desktop association's receipts. The scope ID
// is only a comparison. Each candidate comes from a verified private journal.
func (h *Host) receiptStore(ctx context.Context, destination, scope, operation string) (journalStore, error) {
	s, err := h.journalStore(ctx, destination)
	if err != nil {
		return s, err
	}
	if scope == "" || scope == s.recoveryScope() {
		return s, nil
	}
	if s.principal.Kind != "desktop" || operation != "" && !canonicalUUID(operation) {
		return journalStore{}, errSetupRecoveryScopeUnavailable
	}
	journals, err := allAccountJournals(ctx, s.account)
	if err != nil {
		return journalStore{}, err
	}
	return s.historicalReceiptStore(scope, operation, journals)
}

func (s journalStore) historicalReceiptStore(scope, operation string, journals []*pb.SetupJournal) (journalStore, error) {
	for _, journal := range journals {
		if operation != "" && journal.GetReceipt().GetOperationId() != operation {
			continue
		}
		owner, err := journalPrincipal(s.account, journal)
		if err != nil || owner.Kind != "desktop" || owner.AuthorityID != s.principal.AuthorityID || owner.UserID != s.principal.UserID {
			continue
		}
		owner.DesktopSession = s.principal.DesktopSession
		owner.CanReadFiles = s.principal.CanReadFiles
		historic := journalStore{account: s.account, principal: owner}
		if historic.recoveryScope() == scope {
			return historic, nil
		}
	}
	return journalStore{}, errSetupRecoveryScopeUnavailable
}
