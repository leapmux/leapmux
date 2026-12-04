package developertools

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
)

var (
	ErrResultUnavailable = errors.New("no setup result is available for this operation")
	ErrOperationConflict = errors.New("the operation ID already belongs to a different request")
	ErrReviewChanged     = errors.New("the reviewed setup changed")
)

// The authority in a private journal contains the original verified identity
// tuple. A hash selects its directory. Readers also verify the tuple itself.
func (p Principal) journalAuthority(account Account) string {
	data, err := json.Marshal([]string{p.Kind, p.AuthorityID, p.WorkerID, p.PolicyOwnerID, p.PolicyStoreID, account.InstallationID, account.ID})
	if err != nil {
		panic(err)
	} // A slice of strings always encodes as JSON.
	return string(data)
}

func (p Principal) ownsJournal(account Account, j *leapmuxv1.SetupJournal, operation string) bool {
	return canonicalUUID(operation) && j.GetReceipt().GetOperationId() == operation &&
		j.GetReceipt().GetDestinationId() == account.destinationID() &&
		j.GetPrincipalId() == p.UserID && j.GetAuthorityId() == p.journalAuthority(account)
}

func identicalAdmission(stored, requested proto.Message) bool {
	return stored != nil && requested != nil && stored.ProtoReflect().IsValid() && proto.Equal(stored, requested)
}

func reviewMatches(expected, provided string) bool {
	return expected != "" && subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

// receiptSummary counts only work that has a recovery action. A skipped
// optional item without a next action does not make the batch incomplete.
func receiptSummary(r *leapmuxv1.SetupReceipt) *leapmuxv1.SetupResultSummary {
	s := &leapmuxv1.SetupResultSummary{OperationId: r.OperationId, State: r.State, CreatedUnixMillis: r.CreatedUnixMillis, RecoveryScopeId: r.RecoveryScopeId}
	for _, item := range r.Items {
		if item.GetNextAction() != leapmuxv1.SetupRecovery_SETUP_RECOVERY_UNSPECIFIED {
			s.OutstandingItems++
		}
	}
	return s
}

// A cursor identifies the previous entry within this principal's stable order.
// The reader matches the operation against its own verified journals.
func resultCursor(namespace, operation string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(namespace + "\n" + operation))
}

func cursorOperation(namespace, cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	if len(cursor) > 256 {
		return "", errors.New("invalid history cursor")
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", errors.New("invalid history cursor")
	}
	owner, operation, ok := strings.Cut(string(raw), "\n")
	if !ok || owner != namespace || !canonicalUUID(operation) || cursor != resultCursor(namespace, operation) {
		return "", errors.New("invalid history cursor")
	}
	return operation, nil
}

func reviseJournal(j *leapmuxv1.SetupJournal) error {
	if j.GetReceipt() == nil {
		return errors.New("cannot record an operation without its receipt")
	}
	j.Receipt.JournalRevision = ""
	r, err := revision(j)
	if err != nil {
		return err
	}
	j.Receipt.JournalRevision = r
	return nil
}
