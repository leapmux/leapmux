package developertools

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Principal describes trusted transport evidence. The adapter supplies these
// values after authenticating the caller. Setup messages contain no such authority.
type Principal struct {
	Kind              string
	AuthorityID       string
	UserID            string
	WorkerID          string
	PolicyOwnerID     string
	PolicyStoreID     string
	DesktopSession    string
	CanReadFiles      bool
	registrationEpoch string
}

func (p Principal) namespace(a Account) string {
	return digestParts("setup-journal-v1", p.Kind, p.AuthorityID, p.UserID, p.WorkerID, p.PolicyOwnerID, p.PolicyStoreID, a.InstallationID, a.ID)
}

func canonicalUUID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed != uuid.Nil && parsed.String() == value
}

// Different choices can have the same enum number
// in different oneof fields. Deterministic wire encoding keeps the field tag.
func keyID(key *leapmuxv1.SetupKey) (string, error) {
	if key == nil || key.Option == nil {
		return "", errors.New("a setup choice has no key")
	}
	msg := key.ProtoReflect()
	field := msg.WhichOneof(msg.Descriptor().Oneofs().Get(0))
	value := msg.Get(field)
	switch field.Kind() {
	case protoreflect.EnumKind:
		if value.Enum() == 0 || field.Enum().Values().ByNumber(value.Enum()) == nil {
			return "", errors.New("unknown setup choice")
		}
	case protoreflect.StringKind:
		if value.String() == "" {
			return "", errors.New("empty setup choice")
		}
	case protoreflect.MessageKind:
		if !value.Message().IsValid() {
			return "", errors.New("missing setup choice")
		}
	default:
		return "", errors.New("unsupported setup choice")
	}
	encoded, err := (proto.MarshalOptions{Deterministic: true}).Marshal(key)
	return string(encoded), err
}

func hasUnknownFields(msg protoreflect.Message) bool {
	if len(msg.GetUnknown()) > 0 {
		return true
	}
	unknown := false
	msg.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if field.Message() == nil {
			return true
		}
		if field.IsList() {
			list := value.List()
			for i := 0; i < list.Len() && !unknown; i++ {
				unknown = hasUnknownFields(list.Get(i).Message())
			}
		} else {
			unknown = hasUnknownFields(value.Message())
		}
		return !unknown
	})
	return unknown
}

func canonicalIntent(intent *leapmuxv1.SetupIntent, target string) (*leapmuxv1.SetupIntent, error) {
	if intent == nil || target == "" || target != intent.DestinationId {
		return nil, errors.New("the setup request belongs to a different destination")
	}
	if proto.Size(intent) > contracts.MaxMessageSize || hasUnknownFields(intent.ProtoReflect()) {
		return nil, errors.New("the setup request exceeds the size limit or contains an unknown field")
	}
	if intent.Mode == 0 || leapmuxv1.SetupMode_name[int32(intent.Mode)] == "" || leapmuxv1.SetupSuggestion_name[int32(intent.SetSuggestions)] == "" {
		return nil, errors.New("unknown setup mode or suggestion setting")
	}
	out := proto.CloneOf(intent)
	slices.Sort(out.Tools)
	for i, tool := range out.Tools {
		if tool == 0 || leapmuxv1.SetupTool_name[int32(tool)] == "" || i > 0 && out.Tools[i-1] == tool {
			return nil, errors.New("unknown or duplicate setup tool")
		}
	}
	choiceIDs := make(map[*leapmuxv1.SetupChoice]string, len(out.Changes))
	seenKeys := make(map[string]bool, len(out.Changes))
	for _, choice := range out.Changes {
		id, err := keyID(choice.GetKey())
		if err != nil {
			return nil, err
		}
		if seenKeys[id] {
			return nil, errors.New("the same setup choice appears twice")
		}
		seenKeys[id] = true
		choiceIDs[choice] = id
	}
	slices.SortFunc(out.Changes, func(a, b *leapmuxv1.SetupChoice) int { return strings.Compare(choiceIDs[a], choiceIDs[b]) })
	slices.SortFunc(out.Repairs, func(a, b *leapmuxv1.SetupRepair) int { return strings.Compare(a.GetResourceId(), b.GetResourceId()) })
	for i, r := range out.Repairs {
		if r.GetResourceId() == "" || r.GetRevision() == "" || i > 0 && out.Repairs[i-1].GetResourceId() == r.GetResourceId() {
			return nil, errors.New("a repair needs a unique resource and its reviewed revision")
		}
		if r.Decision != leapmuxv1.SetupEditDecision_SETUP_EDIT_DECISION_KEEP && r.Decision != leapmuxv1.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE {
			return nil, errors.New("unknown repair decision")
		}
	}
	slices.Sort(out.CompareResourceIds)
	for i, id := range out.CompareResourceIds {
		if id == "" || i > 0 && out.CompareResourceIds[i-1] == id {
			return nil, errors.New("empty or duplicate comparison resource")
		}
	}
	slices.SortFunc(out.Predecessors, func(a, b *leapmuxv1.SetupPredecessor) int {
		if c := strings.Compare(a.GetOperationId(), b.GetOperationId()); c != 0 {
			return c
		}
		return strings.Compare(a.GetUnitId(), b.GetUnitId())
	})
	for i, pred := range out.Predecessors {
		if !canonicalUUID(pred.GetOperationId()) || pred.GetUnitId() == "" || pred.GetJournalRevision() == "" {
			return nil, errors.New("incomplete predecessor review")
		}
		if i > 0 && out.Predecessors[i-1].OperationId == pred.OperationId && out.Predecessors[i-1].UnitId == pred.UnitId {
			return nil, errors.New("duplicate predecessor unit")
		}
	}
	return out, nil
}

func reviewSignature(key []byte, namespace, session, bundle string, intent *leapmuxv1.SetupIntent, approvals []*leapmuxv1.SetupApproval) (string, error) {
	mac := hmac.New(sha256.New, key)
	write := func(data []byte) {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(data)))
		mac.Write(length[:])
		mac.Write(data)
	}
	for _, field := range []string{"setup-review-v1", namespace, session, bundle} {
		write([]byte(field))
	}
	// The binary message includes every intent field and the order of the
	// approval vector. The operation UUID is assigned separately at dispatch.
	envelope, err := (proto.MarshalOptions{Deterministic: true}).Marshal(&leapmuxv1.ApplySetupRequest{Intent: intent, Approved: approvals})
	if err != nil {
		return "", err
	}
	write(envelope)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func approvedChanges(changes []*leapmuxv1.SetupChange) ([]*leapmuxv1.SetupApproval, error) {
	var out []*leapmuxv1.SetupApproval
	seen := make(map[string]bool)
	for _, c := range changes {
		if !c.GetActionable() {
			continue
		}
		if c.Id == "" || seen[c.Id] || c.UnitId == "" || c.Precondition == "" {
			return nil, fmt.Errorf("invalid review entry %q", c.Id)
		}
		seen[c.Id] = true
		out = append(out, &leapmuxv1.SetupApproval{ChangeId: c.Id, Precondition: c.Precondition, UnitId: c.UnitId})
	}
	return out, nil
}
