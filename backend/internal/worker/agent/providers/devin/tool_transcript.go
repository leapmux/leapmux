package devin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/tooltranscript"
)

// devinToolSource adds what the session store holds to the rows of one transcript.
type devinToolSource struct {
	tooltranscript.SourceDefaults
	store storeReader
}

func newDevinToolTranscript(ctx context.Context, sink agent.ProviderServices, store storeReader) *tooltranscript.Transcript {
	return tooltranscript.New(ctx, sink, &devinToolSource{store: store})
}

func (*devinToolSource) ProviderName() string { return "Devin" }

// Locate returns the store of the main agent for every transcript, because Devin keeps the messages of a subagent in the
// session of the main agent.
func (s *devinToolSource) Locate(string) tooltranscript.Location {
	sessionID := s.store.sessionID()
	path := s.store.path()
	return tooltranscript.Location{SessionKey: sessionID, Path: path, Ready: sessionID != "" && path != ""}
}

// NewChild reads the results of a subagent.
func (s *devinToolSource) NewChild(string, agent.ProviderServices) tooltranscript.Source {
	return &devinToolSource{store: s.store}
}

// ToolCallID identifies a completed call whose update can lack a part of the result.
func (*devinToolSource) ToolCallID(original []byte) string {
	call, final := readDevinClosingCall(original)
	if !final || call.Status != "completed" || !devinStoredBodyTools[call.Meta.Tool] && call.Meta.Tool != devinExecTool {
		return ""
	}
	return call.ToolCallID
}

// InitialSupplement states the exit of a command with its closing row. An earlier update stated it, so no read is
// necessary.
func (s *devinToolSource) InitialSupplement(_ context.Context, _ string, original []byte, span agent.SpanInfo) ([]byte, error) {
	call, final := readDevinClosingCall(original)
	if !final || !span.Closing {
		return nil, nil
	}
	exit, found := s.store.exits.read(call.ToolCallID)
	if !found {
		return nil, nil
	}
	supplement, err := supplementFor(original)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(exit)
	if err != nil {
		return nil, err
	}
	supplement[contracts.DevinSupplementTerminalExit] = encoded
	return json.Marshal(supplement)
}

// devinStorePollInterval is the pause between two reads of one interim pass.
const devinStorePollInterval = 10 * time.Millisecond

// ReadsAfterClose answers true: Devin stores a result a few milliseconds after the update that closes the call.
func (*devinToolSource) ReadsAfterClose() bool { return true }

// ReadSupplements reads the results of the pending rows.
//
// No event announces a stored result, and the next event of the transcript can be the next answer of the model. So an
// interim pass reads the store again until it holds each result or the time of the pass ends. At a final pass, the store
// holds every result that it will hold.
func (s *devinToolSource) ReadSupplements(ctx context.Context, location tooltranscript.Location, pending map[string]agent.MessageContent, final bool) (map[string][]byte, error) {
	supplements, complete, err := readDevinSupplements(ctx, s.store, location.SessionKey, pending, final)
	for err == nil && !complete && !final {
		select {
		case <-ctx.Done():
			return supplements, nil
		case <-time.After(devinStorePollInterval):
		}
		newer, newerComplete, newerErr := readDevinSupplements(ctx, s.store, location.SessionKey, pending, false)
		if ctx.Err() != nil {
			return supplements, nil
		}
		supplements, complete, err = newer, newerComplete, newerErr
	}
	return supplements, err
}

// CaptureSupplement freezes the inputs of a read that can outlive the session.
func (s *devinToolSource) CaptureSupplement(location tooltranscript.Location, content agent.MessageContent, _ agent.SpanInfo) tooltranscript.SupplementReader {
	toolCallID := s.ToolCallID(content.Original)
	if toolCallID == "" {
		return nil
	}
	store, sessionID := s.store, location.SessionKey
	pending := map[string]agent.MessageContent{toolCallID: content.Clone()}
	return func(ctx context.Context, _ bool) ([]byte, error) {
		supplements, _, err := readDevinSupplements(ctx, store, sessionID, pending, true)
		return supplements[toolCallID], err
	}
}

// readDevinSupplements reads the store once. complete reports that it holds the result of each call that needs one.
func readDevinSupplements(ctx context.Context, store storeReader, sessionID string, pending map[string]agent.MessageContent, finalRead bool) (supplements map[string][]byte, complete bool, err error) {
	calls := make(map[string]devinClosingCall, len(pending))
	wanted := make(map[string]bool, len(pending))
	for toolCallID, content := range pending {
		call, final := readDevinClosingCall(content.Original)
		if !final || call.ToolCallID != toolCallID {
			continue
		}
		// The store adds a path to a command only when Devin left out a part of the output.
		if call.Meta.Tool == devinExecTool && !strings.Contains(string(content.Original)+string(content.Supplemental), devinOmittedOutputMarker) {
			continue
		}
		calls[toolCallID], wanted[toolCallID] = call, true
	}
	results, err := store.readResults(ctx, sessionID, wanted, finalRead)
	supplements = make(map[string][]byte, len(results))
	for toolCallID, result := range results {
		encoded, encodeErr := encodeResult(calls[toolCallID], pending[toolCallID].Original, sessionID, result)
		err = errors.Join(err, encodeErr)
		if len(encoded) > 0 {
			supplements[toolCallID] = encoded
		}
	}
	return supplements, len(results) == len(calls), err
}
