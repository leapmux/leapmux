package providerkit

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlApprovalHandleCannotClaimAReplacement(t *testing.T) {
	t.Parallel()
	base, sink, output := approvalProcess(t)
	old := approvalHandle(base, "jsonrpc:1")
	base.WithdrawControlRequest(sink, old.RequestID)
	replacement := base.PublishControlRequest(sink, ControlRequestPublication{Content: []byte(`{"id":1,"method":"new"}`), ApproveAnswer: map[string]any{"decision": "accept"}})
	require.NotEmpty(t, replacement.RequestID)
	assert.NotEqual(t, old.record.instanceID, replacement.record.instanceID)
	assert.False(t, base.ApproveOutstandingControlRequest(old))
	assert.True(t, base.OutstandingControlForTest(replacement.RequestID))
	require.NoError(t, base.SendResponse([]byte(`"marker"`), map[string]any{}))
	assert.NotContains(t, output.String(), `"id":1`)
}

func TestControlApprovalAdmissionFailureAnswersAFailedPublication(t *testing.T) {
	t.Parallel()
	base, sink, output := approvalProcess(t)
	handle := approvalHandle(base, "jsonrpc:1")
	base.outstandingMu.Lock()
	handle.record.pending = true
	handle.record.publicationErr = errors.New("publication failed while approval waited for admission")
	base.outstandingMu.Unlock()
	base.releaseControlApprovals([]controlApprovalWrite{{requestID: handle.RequestID, record: handle.record}})
	require.NoError(t, base.SendResponse([]byte(`"marker"`), map[string]any{}))
	assert.Contains(t, output.String(), `"error":{"code":-32603`)
	assert.False(t, base.OutstandingControlForTest(handle.RequestID))
	assert.Empty(t, sink.CanceledControls())
}

func TestUnpublishedApprovalAdmissionFailureNeverReopensTheRecord(t *testing.T) {
	t.Parallel()
	base := &JSONRPCProcess{}
	identity, ok := agent.NewControlRequestIdentity([]byte(`1`))
	require.True(t, ok)
	record := base.registerControl(identity, &outstandingControlRequest{pending: true, publishOnFailure: true})
	base.releaseControlApprovals([]controlApprovalWrite{{requestID: identity.Key, record: record}})
	assert.False(t, base.OutstandingControlForTest(identity.Key), "the caller republishes after refusal; no sweep can claim an intermediate open record")
}

func TestUnpublishedApprovalIsPendingBeforeDispatch(t *testing.T) {
	t.Parallel()
	base, sink, output := approvalProcess(t)
	base.approvalMu.Lock()
	unlock := sync.OnceFunc(base.approvalMu.Unlock)
	defer unlock()
	done := make(chan bool, 1)
	go func() {
		done <- base.ApproveUnpublishedControlRequest(sink, ControlRequestPublication{Content: []byte(`{"id":3,"method":"approve"}`), ApproveAnswer: map[string]any{}})
	}()
	require.Eventually(t, func() bool {
		base.outstandingMu.Lock()
		defer base.outstandingMu.Unlock()
		record := base.outstandingControls["jsonrpc:3"]
		return record != nil && record.pending && record.publishOnFailure
	}, 30*time.Second, time.Millisecond)
	// The unrelated request in approvalProcess must not enter this test's sweep.
	base.outstandingMu.Lock()
	base.outstandingControls["jsonrpc:1"].approveAnswer = nil
	base.outstandingMu.Unlock()
	assert.Zero(t, base.ApproveOutstandingControlRequests(nil))
	unlock()
	require.True(t, <-done)
	require.NoError(t, base.SendResponse([]byte(`"marker"`), map[string]any{}))
	assert.Equal(t, 1, strings.Count(output.String(), `"id":3`))
}

func TestControlApprovalUncertainWriteRetiresWithoutConfirmation(t *testing.T) {
	t.Parallel()
	base := &JSONRPCProcess{Process: Process{stdin: partialStdinWriter{written: 1, err: errors.New("partial write")}}}
	sink := &agenttest.ControlSink{}
	base.PublishControlRequest(sink, ControlRequestPublication{Content: []byte(`{"id":1,"method":"approve"}`), ApproveAnswer: map[string]any{}})
	done := make(chan int, 1)
	require.Equal(t, 1, base.ApproveOutstandingControlRequests(func(count int) { done <- count }))
	assert.Zero(t, <-done)
	assert.False(t, base.OutstandingControlForTest("jsonrpc:1"))
	assert.Equal(t, []string{"jsonrpc:1"}, sink.CanceledControls())
}

func TestControlApprovalSweepRetiresEachRequestThroughItsPublisher(t *testing.T) {
	t.Parallel()
	base, stdin := newRegistryBase()
	parent := &agenttest.ControlSink{}
	child := &agenttest.ControlSink{}
	answer := map[string]string{"outcome": "allow"}
	base.PublishControlRequest(parent, ControlRequestPublication{Owner: ControlRequestOwner{SessionID: "parent-session"}, Content: []byte(`{"id":1,"method":"session/request_permission"}`), ApproveAnswer: answer})
	base.PublishControlRequest(child, ControlRequestPublication{Owner: ControlRequestOwner{SessionID: "child-session"}, Content: []byte(`{"id":2,"method":"session/request_permission"}`), ApproveAnswer: answer})

	done := make(chan int, 1)
	require.Equal(t, 2, base.ApproveOutstandingControlRequests(func(count int) { done <- count }))
	select {
	case count := <-done:
		assert.Equal(t, 2, count)
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the standing approvals did not finish")
	}
	assert.Contains(t, stdin.String(), `"id":1,"result":{"outcome":"allow"}`)
	assert.Contains(t, stdin.String(), `"id":2,"result":{"outcome":"allow"}`)
	assert.Equal(t, []string{"jsonrpc:1"}, parent.CanceledControls())
	assert.Equal(t, []string{"jsonrpc:2"}, child.CanceledControls())
}

func TestUnpublishedControlApprovalFailurePublishesTheRequest(t *testing.T) {
	t.Parallel()
	base := &JSONRPCProcess{Process: Process{stdin: agenttest.FailingStdin{}}}
	sink := &agenttest.ControlSink{}
	raw := []byte(`{"id":1,"method":"approve"}`)
	require.True(t, base.ApproveUnpublishedControlRequest(sink, ControlRequestPublication{Content: raw, ApproveAnswer: map[string]any{}}))
	require.Eventually(t, func() bool { return sink.PublishedControlCount() == 1 }, 30*time.Second, time.Millisecond)
	assert.Equal(t, raw, sink.LastPublishedControl().Payload)
	assert.True(t, base.OutstandingControlForTest("jsonrpc:1"))
	assert.Empty(t, sink.CanceledControls())
}

func TestControlApprovalReceivesTheWriterReceiptAtShutdown(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	process := &Process{stdinQueue: make(chan stdinFrame, 1), stdinClosed: make(chan struct{})}
	result, err := process.enqueueStdinResult([]byte("approval"))
	require.NoError(t, err)
	process.stdinMu.Lock()
	close(process.stdinClosed)
	process.stdinMu.Unlock()
	go process.runStdinWriter(process.stdinQueue, process.stdinClosed)
	select {
	case err := <-result:
		assert.ErrorIs(t, err, errStdinClosed)
	case <-ctx.Done():
		t.Fatal("shutdown lost the writer receipt")
	}
	_, err = process.enqueueStdinResult([]byte("too late"))
	assert.ErrorIs(t, err, errStdinClosed)
}

type approvalBlockingWriter struct {
	blockingWriter
	entered chan struct{}
	once    sync.Once
}

func (w *approvalBlockingWriter) Write(data []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	return w.blockingWriter.Write(data)
}

func TestControlApprovalQueueRefusalKeepsTheCard(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	writer := &approvalBlockingWriter{blockingWriter: blockingWriter{release: make(chan struct{})}, entered: make(chan struct{})}
	defer close(writer.release)
	base := &JSONRPCProcess{Process: Process{stdin: agenttest.NopStdin(writer)}}
	base.writeStdinDetached([]byte("first\n"), "first")
	select {
	case <-writer.entered:
	case <-ctx.Done():
		t.Fatal("the first write did not start")
	}
	for range stdinQueueDepth {
		base.writeStdinDetached([]byte("queued\n"), "queued")
	}
	sink := &agenttest.ControlSink{}
	base.PublishControlRequest(sink, ControlRequestPublication{Content: []byte(`{"id":1,"method":"approve"}`), ApproveAnswer: map[string]any{}})
	done := make(chan int, 1)
	queued := make(chan int, 1)
	go func() { queued <- base.ApproveOutstandingControlRequests(func(count int) { done <- count }) }()
	select {
	case count := <-queued:
		require.Equal(t, 1, count)
	case <-ctx.Done():
		t.Fatal("a full queue blocked approval admission")
	}
	select {
	case count := <-done:
		assert.Zero(t, count)
	case <-ctx.Done():
		t.Fatal("a full queue blocked approval completion")
	}
	assert.Empty(t, sink.CanceledControls())
	assert.True(t, base.OutstandingControlForTest("jsonrpc:1"))
}

// A standing approval owns the answer of its request until its write
// finishes. A reader answer to the same request in that window is a second
// answer, so both raw input paths refuse it and write nothing.
func TestControlApprovalCannotRaceAReaderAnswer(t *testing.T) {
	t.Parallel()
	for name, send := range map[string]func(*JSONRPCProcess, agent.RawInput) error{
		"SendRawInput":                     (*JSONRPCProcess).SendRawInput,
		"SendRawInputToOutstandingRequest": (*JSONRPCProcess).SendRawInputToOutstandingRequest,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			writer := newGatedStdin(0, nil)
			release := sync.OnceFunc(func() { close(writer.release) })
			defer release()
			ctx := testutil.DeadlineContext(t)
			base := &JSONRPCProcess{Process: Process{stdin: writer}}
			sink := &agenttest.ControlSink{}
			publication := base.PublishControlRequest(sink, ControlRequestPublication{Content: []byte(`{"id":1,"method":"approve"}`), ApproveAnswer: map[string]any{}})
			queued := make(chan bool, 1)
			go func() { queued <- base.ApproveOutstandingControlRequest(publication) }()
			select {
			case accepted := <-queued:
				require.True(t, accepted)
			case <-ctx.Done():
				t.Fatal("approval admission waited for stdin")
			}
			select {
			case <-writer.entered:
			case <-ctx.Done():
				t.Fatal("the approval write did not start")
			}
			assert.Empty(t, sink.CanceledControls())
			answered := make(chan error, 1)
			go func() { answered <- send(base, sink.Answer(publication.RequestID, []byte(`{"id":1,"result":{}}`))) }()
			select {
			case err := <-answered:
				assert.ErrorIs(t, err, agent.ErrControlRequestNotPending)
			case <-writer.entered:
				t.Fatal("a second answer reached the agent while the standing approval wrote its own")
			case <-ctx.Done():
				t.Fatal("the reader answer waited for the standing approval")
			}
			release()
			require.Eventually(t, func() bool { return len(sink.CanceledControls()) == 1 }, 30*time.Second, time.Millisecond)
		})
	}
}

func TestControlApprovalPreservesSortedOrderBeforeLaterFrames(t *testing.T) {
	t.Parallel()
	output := &agenttest.Stdin{}
	base := &JSONRPCProcess{Process: Process{stdin: agenttest.NopStdin(output)}}
	sink := &agenttest.ControlSink{}
	for _, id := range []string{"3", "1", "2"} {
		base.PublishControlRequest(sink, ControlRequestPublication{Content: []byte(`{"id":` + id + `,"method":"approve"}`), ApproveAnswer: map[string]any{}})
	}
	done := make(chan int, 1)
	require.Equal(t, 3, base.ApproveOutstandingControlRequests(func(count int) { done <- count }))
	require.NoError(t, base.SendResponse([]byte(`"marker"`), map[string]any{}))
	assert.Equal(t, 3, <-done)
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	require.Len(t, lines, 4)
	for i, id := range []string{"1", "2", "3", `"marker"`} {
		assert.Contains(t, lines[i], `"id":`+id)
	}
}

func TestControlPublicationAndFallbackPreserveSpanID(t *testing.T) {
	t.Parallel()

	t.Run("PublishControlRequest forwards SpanID", func(t *testing.T) {
		t.Parallel()
		base := &JSONRPCProcess{Process: Process{stdin: agenttest.NopStdin(&agenttest.Stdin{})}}
		sink := &agenttest.ControlSink{}
		pub := base.PublishControlRequest(sink, ControlRequestPublication{
			Content: []byte(`{"id":1,"method":"approve"}`),
			SpanID:  "call-1",
		})
		require.NotEmpty(t, pub.RequestID)
		require.Equal(t, 1, sink.PublishedControlCount())
		assert.Equal(t, "call-1", sink.LastPublishedControl().SpanID)
	})

	t.Run("ApproveUnpublishedControlRequest fallback preserves SpanID", func(t *testing.T) {
		t.Parallel()
		// A zero-byte error from stdin fails delivery with certainty (not ErrDeliveryUncertain),
		// causing completeControlApproval to fall back to publishRegisteredControl.
		base := &JSONRPCProcess{Process: Process{stdin: partialStdinWriter{written: 0, err: errors.New("write refused")}}}
		sink := &agenttest.ControlSink{}
		require.True(t, base.ApproveUnpublishedControlRequest(sink, ControlRequestPublication{
			Content:       []byte(`{"id":2,"method":"approve"}`),
			SpanID:        "call-1",
			ApproveAnswer: map[string]any{"decision": "accept"},
		}))
		require.Eventually(t, func() bool { return sink.PublishedControlCount() == 1 }, 30*time.Second, time.Millisecond)
		assert.Equal(t, "call-1", sink.LastPublishedControl().SpanID)
	})
}
