package memory

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

// A question that nobody can allow any more ends by itself, and it says why.

// endReason returns why nobody can ever allow a waiting question, or "" while somebody can.
func (m *Model) endReason(request *leapmuxv1.MemoryRequest) string {
	if fm := request.GetFileMatch(); fm != nil {
		present, ok := m.objects[fm.GetEntryId()]
		if !ok || present.Object.GetDeleted() {
			return "The entry was deleted."
		}
	}
	return ""
}

// noAnswer refuses an answer to a question that ended.
func noAnswer(reason string) error {
	return &Refusal{Code: codes.Aborted, Text: "This question does not wait any more. " + reason}
}

// WithEnded returns the objects of a change with the end of each question that this change makes hopeless. Both arrive
// together. A question that finds no room in the change ends with the next one (EndHopeless).
func WithEnded(m *Model, objects []*leapmuxv1.StoredObject) []*leapmuxv1.StoredObject {
	if len(m.requests) == 0 || len(objects) == 0 {
		return objects
	}
	changed := make(map[string]bool, len(objects))
	for _, o := range objects {
		changed[strings.TrimPrefix(o.GetObjectId(), seal.MemoryObjectPrefix)] = true
	}
	return m.after(objects).endInto(m, objects, func(v Version) bool {
		return !changed[v.ID()] && m.endReason(v.Object.GetMemoryRequest()) == ""
	})
}

// EndHopeless returns the objects of a change with the end of each question that nobody can allow after it, also when an
// earlier change made it hopeless. That change can come from a machine that ends nothing, or it had no room. Without
// objects, it returns only the questions.
func EndHopeless(m *Model, objects []*leapmuxv1.StoredObject) []*leapmuxv1.StoredObject {
	if len(m.requests) == 0 {
		return objects
	}
	return m.after(objects).endInto(m, objects, func(Version) bool { return true })
}

// after returns the memory as it is after a change.
func (m *Model) after(objects []*leapmuxv1.StoredObject) *Model {
	versions := maps.Clone(m.objects)
	defaults := m.launchDefaults
	for _, o := range objects {
		if o.GetObjectId() == seal.LaunchDefaultsObjectID {
			if o.GetDeleted() {
				defaults = Version{}
			} else {
				defaults = Version{Object: &leapmuxv1.StoredObject{ObjectId: o.GetObjectId(), Body: o.GetBody()}}
			}
			continue
		}
		id := strings.TrimPrefix(o.GetObjectId(), seal.MemoryObjectPrefix)
		next := &leapmuxv1.StoredObject{ObjectId: o.GetObjectId(), Deleted: o.GetDeleted(), Body: o.GetBody()}
		if next.GetDeleted() && next.GetBody() == nil {
			next.Body = versions[id].Object.GetBody() // See deletion.
		}
		versions[id] = Version{Object: next}
	}
	all := slices.Collect(maps.Values(versions))
	if defaults.Object != nil {
		all = append(all, defaults)
	}
	return New(all, m.opts)
}

// addedPerObject is more than the account store adds to an object: its revision, the change that it replaces, and what a
// change that goes out again needs.
const addedPerObject = 256

// endInto appends the end of the hopeless questions of m that ends selects, while they fit into one change. before is the
// memory that has the present content of the objects.
func (m *Model) endInto(before *Model, objects []*leapmuxv1.StoredObject, ends func(Version) bool) []*leapmuxv1.StoredObject {
	size := 0
	for _, o := range objects {
		size += proto.Size(o) + addedPerObject
		if o.GetDeleted() && o.GetBody() == nil {
			if o.GetObjectId() == seal.LaunchDefaultsObjectID {
				size += proto.Size(before.launchDefaults.Object)
			} else {
				size += proto.Size(before.objects[strings.TrimPrefix(o.GetObjectId(), seal.MemoryObjectPrefix)].Object)
			}
		}
	}
	for _, v := range m.requests {
		if len(objects) >= contracts.MemoryLimitsObjectsPerChange {
			break
		}
		reason := m.endReason(v.Object.GetMemoryRequest())
		if reason == "" || !ends(v) {
			continue
		}
		ended := m.withdrawn(v, reason)
		if size += proto.Size(ended) + addedPerObject; size > seal.MaxChangeMessageSize {
			break
		}
		objects = append(objects, ended)
	}
	return objects
}

var errDecided = refuse(codes.Aborted, "Somebody already decided this question.")

// isOver refuses an answer to a question that does not wait.
func isOver(request *leapmuxv1.MemoryRequest) error {
	switch request.GetState() {
	case leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_DENIED:
		return errDecided
	case leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WITHDRAWN:
		if reason := request.GetEndedReason(); reason != "" {
			return noAnswer(reason)
		}
		return errWithdrawn
	case leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_UNSPECIFIED, leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_WAITING:
	}
	return nil
}

// refusal returns why an allowing answer would save nothing now, or nil.
func (m *Model) refusal(request *leapmuxv1.MemoryRequest) error {
	if err := isOver(request); err != nil {
		return err
	}
	if reason := m.endReason(request); reason != "" {
		return noAnswer(reason)
	}
	_, err := m.consequence(proto.CloneOf(request), Answer{Allow: true})
	return err
}

// RefusalOf returns why nobody can allow a question as it is, or "" when the user can.
func (m *Model) RefusalOf(request *leapmuxv1.MemoryRequest) string {
	err := m.refusal(request)
	if err == nil {
		return ""
	}
	if refused, ok := errors.AsType[*Refusal](err); ok {
		return refused.Text
	}
	return err.Error()
}
