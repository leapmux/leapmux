package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// openCodeFailOnceSink fails the first write of each key that fails selects,
// so the output queue holds that write until a later flush retries it. A nil
// fails fails no write.
type openCodeFailOnceSink struct {
	*agenttest.ControlSink
	fails  func(key string) bool
	mu     sync.Mutex
	failed map[string]bool
}

func (s *openCodeFailOnceSink) fail(key string) error {
	if s.fails == nil || !s.fails(key) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed[key] {
		return nil
	}
	if s.failed == nil {
		s.failed = make(map[string]bool)
	}
	s.failed[key] = true
	return errors.New("transient store failure")
}

// openCodeFailsKey selects the writes of one key. An empty key selects none.
func openCodeFailsKey(key string) func(string) bool {
	return func(candidate string) bool { return key != "" && candidate == key }
}

func (s *openCodeFailOnceSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if err := s.fail(content.IdempotencyKey); err != nil {
		return err
	}
	return s.ControlSink.PersistMessage(source, content, span)
}

func (s *openCodeFailOnceSink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	if err := s.fail(content.IdempotencyKey); err != nil {
		return false, err
	}
	return s.ControlSink.PersistNotification(source, content)
}

func (s *openCodeFailOnceSink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	if err := s.fail(content.IdempotencyKey); err != nil {
		return err
	}
	return s.ControlSink.PersistTurnEnd(content, span)
}

func (s *openCodeFailOnceSink) PublishNativeReplyTurn(turn agent.NativeReplyTurn) error {
	if err := s.fail("reply:" + turn.TurnID); err != nil {
		return err
	}
	return s.ControlSink.PublishNativeReplyTurn(turn)
}

// openCodeOrderedServices gives sink the ordered output queue of a Worker.
func openCodeOrderedServices(sink agent.ServiceFacets) agent.ProviderServices {
	return agent.NewOrderedProviderServices(&agent.OutputQueue{}, agent.NewModelProgressResetSink(agent.NewProviderServices(sink)))
}

const (
	openCodeRestoredFirstTurn = `{"id":"msg_user_1","type":"user"},
		{"id":"msg_a","type":"assistant","content":[
			{"type":"reasoning","text":"think","time":{"completed":1}},
			{"type":"tool","id":"call_1","name":"read","state":{"status":"completed","input":{},"content":[{"type":"text","text":"file"}]}},
			{"type":"text","text":"answer one"}],"time":{"completed":2}},
		{"id":"msg_done_1","type":"idle","outcome":"succeeded"}`
	openCodeRestoredSecondTurn = `{"id":"msg_model","type":"model-switched","model":{"providerID":"p","id":"a"},"previous":{"providerID":"p","id":"b"}},
		{"id":"msg_user_2","type":"user"},
		{"id":"msg_b","type":"assistant","content":[
			{"type":"reasoning","text":"still thinking"},
			{"type":"tool","id":"call_2","name":"read","state":{"status":"running","input":{},"metadata":{}}}],"time":{}}`
)

// restoreOpenCodeHistory restores a root run from history while the store
// fails the first write of failKey. It returns the keys of the rows and
// notifications after a later flush, and the error of the restore.
func restoreOpenCodeHistory(t *testing.T, history string, wasActive bool, failKey string) ([]string, error) {
	t.Helper()
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/ses_1":
			_, _ = fmt.Fprint(w, `{"data":{"id":"ses_1","agent":"build"}}`)
		case "/api/session/ses_1/message":
			_, _ = fmt.Fprintf(w, `{"data":[%s],"cursor":{}}`, history)
		case "/api/session/active":
			_, _ = fmt.Fprint(w, `{"data":{}}`)
		case "/api/session/ses_1/permission", "/api/session/ses_1/form":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		default:
			t.Errorf("unexpected recovery request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	sink := &openCodeFailOnceSink{ControlSink: &agenttest.ControlSink{}, fails: openCodeFailsKey(failKey)}
	a := assemblyAgentWithServices(t, rpc, openCodeOrderedServices(sink))
	if wasActive {
		a.root.setNativeActivity(true, false)
	}
	restoreErr := a.restoreRun(t.Context(), a.root)
	require.NoError(t, a.root.sink.OutputQueue().Flush())
	var keys []string
	for _, row := range sink.Messages() {
		keys = append(keys, row.IdempotencyKey)
	}
	// The test sink keeps no key for a notification, so this one rebuilds the
	// key of a native record from its ID.
	for _, note := range sink.PersistedNotifications() {
		var record struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(note.Content, &record))
		keys = append(keys, "record:"+record.ID)
	}
	return keys, restoreErr
}

func TestOpenCodeRestoreGoesOnAfterAWriteThatTheQueueHolds(t *testing.T) {
	t.Parallel()
	for _, history := range []struct {
		name      string
		messages  string
		wasActive bool
	}{
		{"an unfinished turn after a Worker restart", openCodeRestoredFirstTurn + `,` + openCodeRestoredSecondTurn, false},
		{"a turn that ended while the Worker was away", openCodeRestoredFirstTurn, true},
	} {
		t.Run(history.name, func(t *testing.T) {
			t.Parallel()
			want, err := restoreOpenCodeHistory(t, history.messages, history.wasActive, "")
			require.NoError(t, err)
			require.NotEmpty(t, want)
			for _, key := range want {
				require.NotEmpty(t, key, "every restored row needs a key that the store can fail")
				t.Run(key, func(t *testing.T) {
					t.Parallel()
					got, err := restoreOpenCodeHistory(t, history.messages, history.wasActive, key)
					assert.NoError(t, err, "a write that the queue holds is not a failure")
					assert.Equal(t, want, got, "the restore must go on after the held write")
				})
			}
		})
	}
}

func TestOpenCodeRestoreStopsAtARealFailure(t *testing.T) {
	t.Parallel()
	// A history that OpenCode cannot have fails the restore at once.
	keys, err := restoreOpenCodeHistory(t, `{"id":"msg_user_1","type":"user"},{"id":"msg_a","type":"assistant"}`, false, "")
	require.Error(t, err)
	assert.Equal(t, []string{"opencode-user:msg_user_1"}, keys)
}
