package agent

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// PendingOutputError reports a write that the queue owns but did not finish.
// The caller must not submit a second copy. A later flush retries the retained write.
type PendingOutputError struct{ Err error }

func (err *PendingOutputError) Error() string {
	if err.Err == nil {
		return "output remains queued"
	}
	return "output remains queued: " + err.Err.Error()
}
func (err *PendingOutputError) Unwrap() error { return err.Err }

// RetainedOutputError reports err as the error of a write that a queue holds. An error
// that already reports a held write keeps its one wrapper. A nil error reports a write
// that another flush still runs (ErrOutputInFlight).
func RetainedOutputError(err error) error {
	if _, ok := errors.AsType[*PendingOutputError](err); ok {
		return err
	}
	if err == nil {
		err = ErrOutputInFlight
	}
	return &PendingOutputError{Err: err}
}

// OutputRetained reports whether the queue accepted this operation, including a deferred write.
func OutputRetained(err error) bool {
	var pending *PendingOutputError
	return err == nil || errors.As(err, &pending)
}

// OutputFailed reports whether an output operation failed with no queue that
// still holds its write: err is not nil, no queue retains the write
// (OutputRetained), and no flush in progress owns it (ErrOutputInFlight). A
// queue retries a write that it holds at a later flush. A retry that fails
// again keeps the write too, so that flush reports the failure as a held
// write, and the retry loop of the queue reports it once. So a caller that
// lets a retained write go on logs its error only when OutputFailed reports
// true.
func OutputFailed(err error) bool {
	return !OutputRetained(err) && !errors.Is(err, ErrOutputInFlight)
}

// outputExecution identifies the queue entry that already owns this forwarded write.
type outputExecution struct {
	ticket    *OutputTicket
	operation capturedOperation
	source    leapmuxv1.MessageSource
}

func (execution *outputExecution) active() bool {
	if execution == nil || execution.ticket == nil {
		return false
	}
	queue := execution.ticket.Queue()
	return queue != nil && queue.executes(execution.ticket)
}

// IsTranscriptWriteExecuting identifies an operation already admitted to its queue.
// A decorator can close fresh admission while preserving accepted immutable writes.
func IsTranscriptWriteExecuting(content MessageContent) bool {
	return content.outputExecution.active()
}

type orderedTranscript struct {
	TranscriptServices
	queue *OutputQueue
}

func validateOrderedContent(source leapmuxv1.MessageSource, content MessageContent) error {
	if source == leapmuxv1.MessageSource_MESSAGE_SOURCE_UNSPECIFIED {
		return errors.New("the transcript source is unspecified")
	}
	if _, known := leapmuxv1.MessageSource_name[int32(source)]; !known {
		return errors.New("the transcript source is unknown")
	}
	if err := ValidateMessageCompletion(content); err != nil {
		return err
	}
	return ValidateIncomingMessageMetadata(content.Metadata)
}

// FlushPendingOutput retries retained writes without submitting another copy.
func FlushPendingOutput(writer TranscriptServices) error {
	queue := OutputQueueFor(writer)
	if queue == nil {
		return nil
	}
	err := queue.Flush()
	if errors.Is(err, ErrOutputInFlight) {
		return nil
	}
	return err
}

// TranscriptSequence executes related writes at one queue position.
type TranscriptSequence struct {
	ticket *OutputTicket
}

// ReserveTranscriptSequence reserves a position before the caller lets it drain.
// The callback owns its completed substeps and retains them if a write fails.
func ReserveTranscriptSequence(writer TranscriptServices, label string, run func(TranscriptSequence) error) (func() error, error) {
	queue := OutputQueueFor(writer)
	if queue == nil {
		return func() error { return run(TranscriptSequence{}) }, nil
	}
	var ready atomic.Pointer[OutputTicket]
	tickets, err := writer.ReserveTranscriptOutput(queue, OutputWrite{Label: label, Run: func() error {
		ticket := ready.Load()
		if ticket == nil {
			return ErrOutputInFlight
		}
		return run(TranscriptSequence{ticket: ticket})
	}})
	if err != nil {
		return nil, err
	}
	ticket := tickets[0]
	ready.Store(ticket)
	return func() error {
		return transcriptTicketResult(ticket, queue.FlushAfterReady(ticket))
	}, nil
}

// Persist writes an immutable operation at the active position without taking another ticket.
func (sequence TranscriptSequence) Persist(operation CapturedTranscriptOperation) (bool, error) {
	if operation.err != nil {
		return false, operation.err
	}
	writer := operation.captured.TranscriptWriter()
	if writer == nil {
		return false, errors.New("the transcript operation has no writer")
	}
	if err := sequence.validateWriter(writer); err != nil {
		return false, err
	}
	var execution *outputExecution
	if sequence.ticket != nil {
		execution = &outputExecution{ticket: sequence.ticket, operation: operation.operation, source: operation.source}
	}
	return operation.captured.persistWithExecution(operation.operation, operation.source, execution)
}

// Retract applies the captured claim at the active position on its writer's queue.
func (sequence TranscriptSequence) Retract(writer TranscriptServices, captured MessageContent, keys []string) error {
	if writer == nil {
		return errors.New("the transcript retraction has no writer")
	}
	if err := sequence.validateWriter(writer); err != nil {
		return err
	}
	return DirectTranscript(writer).RetractMessagesByIdempotencyKey(captured, keys)
}

func (sequence TranscriptSequence) validateWriter(writer TranscriptServices) error {
	queue := OutputQueueFor(writer)
	if sequence.ticket == nil && queue == nil {
		return nil
	}
	if queue == nil || sequence.ticket == nil || sequence.ticket.Queue() != queue || !queue.executes(sequence.ticket) {
		return errors.New("the transcript operation has no active position on its output queue")
	}
	return writer.ValidateTranscriptOutput(sequence.ticket)
}

// TranscriptFrameOwner supplies all operations that need the same captured lifetime.
type TranscriptFrameOwner interface {
	TranscriptOwner
	IsTranscriptFrameCurrent() bool
	TranscriptFrameSpans() SpanServices
	SnapshotTranscriptFrame(SpanInfo) TranscriptPublication
}

// TranscriptFrameIsCurrent checks exact native lifetime authority for an admitted frame.
func TranscriptFrameIsCurrent(content MessageContent) bool {
	if content.Publication == nil {
		return true
	}
	owner, ok := content.Publication.Owner().(TranscriptFrameOwner)
	return ok && owner.IsTranscriptFrameCurrent()
}

// TranscriptFrameSpans returns span services for a frame's original lifetime.
// A capture without a publication comes from a sink that tracks spans directly.
func TranscriptFrameSpans(content MessageContent, live SpanServices) SpanServices {
	if content.Publication == nil {
		return live
	}
	if owner, ok := content.Publication.Owner().(TranscriptFrameOwner); ok {
		return owner.TranscriptFrameSpans()
	}
	return nil
}

// CaptureTranscriptFrame takes geometry at execution while keeping admission-time authority.
func CaptureTranscriptFrame(writer TranscriptServices, content MessageContent, span SpanInfo) (CapturedTranscript, error) {
	if content.Publication != nil {
		owner, ok := content.Publication.Owner().(TranscriptFrameOwner)
		if !ok {
			return CapturedTranscript{}, errors.New("the transcript publication has no frame authority")
		}
		content.Publication = owner.SnapshotTranscriptFrame(span)
	}
	return CaptureTranscriptWithReceipt(writer, content, span)
}

// TranscriptMessage supplies one immutable message in an ordered batch.
type TranscriptMessage struct {
	Source  leapmuxv1.MessageSource
	Content MessageContent
	Span    SpanInfo
}

// PersistTranscriptBatch reserves every row before capture or persistence can call the sink.
// A retained error transfers retry ownership to the queue. The caller must not submit the batch again.
func PersistTranscriptBatch(writer TranscriptServices, messages []TranscriptMessage) error {
	queue := OutputQueueFor(writer)
	if queue == nil {
		return errors.New("the transcript batch has no output queue")
	}
	messages = slices.Clone(messages)
	for i := range messages {
		messages[i].Content = messages[i].Content.Clone()
		messages[i].Span = messages[i].Span.Clone()
	}
	for _, message := range messages {
		if err := validateOrderedContent(message.Source, message.Content); err != nil {
			return err
		}
	}
	return persistCapturedTranscriptBatch(writer, queue, func() []CapturedTranscriptOperation {
		operations := make([]CapturedTranscriptOperation, 0, len(messages))
		for _, message := range messages {
			operations = append(operations, CaptureTranscript(writer, message.Content, message.Span).MessageOperation(message.Source))
		}
		return operations
	})
}

// PersistCapturedTranscriptBatch reserves one queue position before preparation.
// prepare freezes an already selected representation against its original
// writers. It must not read native history or change the representation.
// No batch operation runs until every capture is ready. A retained failure
// retries the captures, without invoking prepare again.
func PersistCapturedTranscriptBatch(writer TranscriptServices, prepare func() []CapturedTranscriptOperation) error {
	return persistCapturedTranscriptBatch(writer, OutputQueueFor(writer), prepare)
}

func persistCapturedTranscriptBatch(writer TranscriptServices, queue *OutputQueue, prepare func() []CapturedTranscriptOperation) error {
	if prepare == nil {
		return errors.New("the transcript batch has no preparation function")
	}
	batch, err := reserveCapturedTranscriptBatch(writer, queue)
	if err != nil {
		return err
	}
	return batch.Prepare(prepare)
}

const (
	capturedBatchReserved uint32 = iota
	capturedBatchPreparing
	capturedBatchReady
	capturedBatchDiscarded
)

// CapturedTranscriptBatch owns an output position before its captures are ready.
// Prepare fills it once. Discard releases an unused reservation.
type CapturedTranscriptBatch struct {
	queue      *OutputQueue
	ticket     *OutputTicket
	owner      *OutputOwner
	state      atomic.Uint32
	operations []CapturedTranscriptOperation
	index      int // Only the queue's current callback reads or changes index.
	stream     *capturedTranscriptStream
	rejection  atomic.Pointer[capturedOutputRefusal]
}

type capturedTranscriptStream struct {
	next      func() (CapturedTranscriptOperation, bool, error)
	pending   *CapturedTranscriptOperation
	submitted bool
	done      bool
}

// ReserveCapturedTranscriptBatch prevents later rows or effects from overtaking
// an admitted group. The caller must eventually Prepare or Discard the group.
func ReserveCapturedTranscriptBatch(writer TranscriptServices) (*CapturedTranscriptBatch, error) {
	return reserveCapturedTranscriptBatch(writer, OutputQueueFor(writer))
}

func reserveCapturedTranscriptBatch(writer TranscriptServices, queue *OutputQueue) (*CapturedTranscriptBatch, error) {
	if queue == nil {
		return nil, errors.New("the transcript batch has no output queue")
	}
	batch := &CapturedTranscriptBatch{queue: queue, owner: NewOutputOwner()}
	tickets, err := writer.ReserveTranscriptOutput(queue, OutputWrite{Owner: batch.owner, Label: "persist captured transcript batch", Run: batch.persist})
	if err != nil {
		return nil, err
	}
	batch.ticket = tickets[0]
	return batch, nil
}

func (batch *CapturedTranscriptBatch) persist() error {
	if batch.state.Load() != capturedBatchReady {
		return ErrOutputInFlight
	}
	if batch.stream != nil {
		return batch.persistStream()
	}
	for batch.index < len(batch.operations) {
		operation := batch.operations[batch.index]
		_, err := operation.captured.persistWithExecution(operation.operation, operation.source,
			&outputExecution{ticket: batch.ticket, operation: operation.operation, source: operation.source})
		if err != nil {
			return err
		}
		batch.index++
	}
	return nil
}

// PrepareStream installs one completely selected representation. The caller
// validates the whole native candidate before selecting archive or live output.
// next returns done=true at the end. A capture error must keep its position.
// A storage error retries the retained capture without calling next again.
// The queue owns the iterator and its recovery data until completion or a permanent
// destination refusal. A permanent refusal releases the remaining stream after any
// accepted prefix and allows later writes to continue.
func (batch *CapturedTranscriptBatch) PrepareStream(next func() (CapturedTranscriptOperation, bool, error)) error {
	if batch == nil {
		return errors.New("the transcript batch has no reservation")
	}
	if next == nil {
		batch.Discard()
		return errors.New("the transcript stream has no iterator")
	}
	if !batch.state.CompareAndSwap(capturedBatchReserved, capturedBatchPreparing) {
		return errors.New("the transcript batch preparation already began or was discarded")
	}
	batch.stream = &capturedTranscriptStream{next: next}
	batch.state.Store(capturedBatchReady)
	return batch.FlushAfterReady()
}

func (batch *CapturedTranscriptBatch) persistStream() error {
	stream := batch.stream
	if stream.done {
		return nil
	}
	for {
		if stream.pending == nil {
			operation, done, err := stream.next()
			if err != nil {
				return err
			}
			if done {
				stream.done = true
				stream.next = nil
				return nil
			}
			// A rejected operation stays here so a retry cannot omit its row.
			stream.pending = &operation
			stream.submitted = false
		}
		operation := stream.pending
		if !stream.submitted {
			if err := batch.validateStreamOperation(*operation); err != nil {
				if refusal, ok := errors.AsType[*capturedOutputRefusal](err); ok {
					// An expired destination cannot recover. Report partial failure and
					// release the remaining stream position so other transcripts can write.
					batch.rejection.Store(refusal)
					batch.state.Store(capturedBatchDiscarded)
					stream.pending = nil
					stream.next = nil
					batch.queue.ClearOwner(batch.owner)
				}
				return err
			}
			if err := operation.markSubmitted(); err != nil {
				return err
			}
			stream.submitted = true
		}
		_, err := operation.captured.persistWithExecution(operation.operation, operation.source,
			&outputExecution{ticket: batch.ticket, operation: operation.operation, source: operation.source})
		if err != nil {
			return err
		}
		stream.pending = nil
		stream.submitted = false
	}
}

func (batch *CapturedTranscriptBatch) validateStreamOperation(operation CapturedTranscriptOperation) error {
	if operation.err != nil {
		return operation.err
	}
	state := operation.captured.write
	if state == nil || state.writer == nil {
		return errors.New("the captured transcript write has no writer")
	}
	if err := validateOrderedContent(operation.source, state.content); err != nil {
		return err
	}
	switch operation.operation {
	case capturedMessage, capturedNotification:
	case capturedWorkerNotification:
		if operation.source != leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX {
			return errors.New("the worker notification has an invalid source")
		}
	case capturedTurnEnd, capturedTurnEndUnpublished:
		if operation.source != leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT {
			return errors.New("the transcript turn end has an invalid source")
		}
	default:
		return errors.New("the captured transcript operation is unknown")
	}
	if OutputQueueFor(state.writer) != batch.queue {
		return errors.New("the captured transcript operation belongs to another output queue")
	}
	if err := state.writer.ValidateTranscriptOutput(batch.ticket); err != nil {
		return &capturedOutputRefusal{err}
	}
	return nil
}

// FlushAfterReady wakes a batch when its stream can supply another operation.
// A concurrent drainer retains the readiness signal for this exact reservation.
func (batch *CapturedTranscriptBatch) FlushAfterReady() error {
	err := batch.queue.FlushAfterReady(batch.ticket)
	if refusal := batch.rejection.Load(); refusal != nil {
		_ = batch.queue.Flush()
		return refusal
	}
	return transcriptTicketResult(batch.ticket, err)
}

// Discard releases a group only before preparation begins. It invokes no sink.
// A caller that has no other publication to flush must flush its queue afterward.
func (batch *CapturedTranscriptBatch) Discard() bool {
	if batch == nil || !batch.state.CompareAndSwap(capturedBatchReserved, capturedBatchDiscarded) {
		return false
	}
	batch.queue.ClearOwner(batch.owner)
	return true
}

// Prepare installs one complete selected representation. It can run after the
// admission call returns. No operation publishes until all captures are ready.
// A failure in storage keeps this same representation for retry.
func (batch *CapturedTranscriptBatch) Prepare(prepare func() []CapturedTranscriptOperation) error {
	if batch == nil {
		return errors.New("the transcript batch has no reservation")
	}
	if prepare == nil {
		batch.Discard()
		return errors.New("the transcript batch has no preparation function")
	}
	if !batch.state.CompareAndSwap(capturedBatchReserved, capturedBatchPreparing) {
		return errors.New("the transcript batch preparation already began or was discarded")
	}
	prepared := false
	defer func() {
		if !prepared {
			// Invalid or panicking preparation admits no batch row. Remove its
			// unready position without discarding any reentrant submission.
			batch.state.Store(capturedBatchDiscarded)
			batch.queue.ClearOwner(batch.owner)
			_ = batch.queue.Flush()
		}
	}()
	batch.operations = slices.Clone(prepare())
	for _, operation := range batch.operations {
		if operation.err != nil {
			return operation.err
		}
		if operation.captured.write == nil || operation.captured.write.writer == nil {
			return errors.New("the captured transcript write has no writer")
		}
		if OutputQueueFor(operation.captured.write.writer) != batch.queue {
			return errors.New("the captured transcript operation belongs to another output queue")
		}
		if err := operation.captured.write.writer.ValidateTranscriptOutput(batch.ticket); err != nil {
			return err
		}
	}
	for _, operation := range batch.operations {
		if err := operation.markSubmitted(); err != nil {
			return err
		}
	}
	batch.state.Store(capturedBatchReady)
	prepared = true
	return batch.FlushAfterReady()
}

// PersistPreparedMessage reserves the row before capture or preparation can yield to another writer.
// The template fixes its publication and metadata. prepare supplies only the final payload; nil omits the row.
// A persistence failure retains the prepared bytes. A retry never calls prepare again.
func PersistPreparedMessage(writer TranscriptServices, source leapmuxv1.MessageSource, template MessageContent, span SpanInfo, prepare func() []byte) error {
	if prepare == nil {
		return errors.New("the transcript message has no preparation function")
	}
	if err := validateOrderedContent(source, template); err != nil {
		return err
	}
	if prepared := preparedTranscriptWriterFor(writer); prepared != nil {
		return prepared.PersistPreparedMessage(source, template, span, prepare)
	}
	if OutputQueueFor(writer) == nil {
		return errors.New("the transcript message has no output queue")
	}
	return PersistCapturedTranscriptBatch(writer, func() []CapturedTranscriptOperation {
		capture, present, err := CapturePreparedTranscript(writer, source, template, span, prepare)
		if err != nil {
			return []CapturedTranscriptOperation{{err: err}}
		}
		if !present {
			return nil
		}
		return []CapturedTranscriptOperation{capture.MessageOperation(source)}
	})
}

func preparedTranscriptWriterFor(writer TranscriptServices) PreparedTranscriptWriter {
	for {
		if prepared, ok := writer.(PreparedTranscriptWriter); ok {
			return prepared
		}
		switch value := writer.(type) {
		case *orderedProviderServices:
			writer = value.ProviderServices
		case orderedTranscript:
			writer = value.TranscriptServices
		case providerServices:
			writer = value.TranscriptServices
		case modelProgressResetTranscript:
			inner := preparedTranscriptWriterFor(value.TranscriptServices)
			if inner == nil {
				return nil
			}
			return preparedModelProgressResetWriter{inner: inner, reset: value}
		default:
			return nil
		}
	}
}

type preparedModelProgressResetWriter struct {
	inner PreparedTranscriptWriter
	reset modelProgressResetTranscript
}

func (w preparedModelProgressResetWriter) PersistPreparedMessage(source leapmuxv1.MessageSource, template MessageContent, span SpanInfo, prepare func() []byte) error {
	template = w.reset.captureWrite(template, span)
	err := w.inner.PersistPreparedMessage(source, template, span, prepare)
	if err == nil && source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT && span.ParentSpanID == "" {
		w.reset.resetModelProgress(template)
	}
	return err
}

// OutputQueueFor returns the ordering queue of an ordered transcript writer.
func OutputQueueFor(writer TranscriptServices) *OutputQueue {
	switch value := writer.(type) {
	case *orderedProviderServices:
		return value.transcript.queue
	case orderedTranscript:
		return value.queue
	case modelProgressResetTranscript:
		return OutputQueueFor(value.TranscriptServices)
	case providerServices:
		if queue := OutputQueueFor(value.TranscriptServices); queue != nil {
			return queue
		}
		if value.OutputEffectServices != nil {
			return value.OutputQueue()
		}
		return nil
	default:
		if owner, ok := writer.(interface{ OutputQueue() *OutputQueue }); ok {
			return owner.OutputQueue()
		}
		return nil
	}
}

// RetainSteerResolution orders the input row between the native output that
// preceded and followed the echo. Retries keep the original publisher, and
// span lines are snapshotted live inside the input-queue SQLite transaction.
func RetainSteerResolution(writer ProviderServices, resolution SteerResolution) error {
	run := writer.CaptureSteerResolution(resolution)
	if queue := OutputQueueFor(writer); queue != nil {
		return (orderedTranscript{queue: queue}).submit("resolve steered input", run)
	}
	return run()
}

// DirectTranscript preserves the decorated writer below the queue.
// A generation batch uses it after it reserves its own positions in that same queue.
func DirectTranscript(writer TranscriptServices) TranscriptServices {
	switch value := writer.(type) {
	case *orderedProviderServices:
		direct, _ := directForQueue(nil, value.ProviderServices)
		return direct
	case orderedTranscript:
		return value.TranscriptServices
	default:
		if services, ok := writer.(ProviderServices); ok {
			direct, _ := directForQueue(nil, services)
			return direct
		}
		return writer
	}
}

type directForQueueProvider interface {
	DirectProviderServicesForQueue(queue *OutputQueue) (ProviderServices, bool)
}

func directForQueue(queue *OutputQueue, services ProviderServices) (ProviderServices, bool) {
	unwrappedAny := false
	for {
		if ordered, ok := services.(*orderedProviderServices); ok {
			if queue != nil && ordered.transcript.queue != queue && ordered.transcript.queue.HasPending() {
				panic("cannot replace an output queue while it owns pending writes")
			}
			services = ordered.ProviderServices
			unwrappedAny = true
			continue
		}
		if composed, ok := services.(providerServices); ok {
			if next, unwrapped := composed.directForQueue(queue); unwrapped && next != nil {
				services = next
				unwrappedAny = true
				continue
			}
		}
		if provider, ok := services.(directForQueueProvider); ok {
			if next, unwrapped := provider.DirectProviderServicesForQueue(queue); unwrapped && next != nil {
				services = next
				unwrappedAny = true
				continue
			}
		}
		return services, unwrappedAny
	}
}

// DirectProviderServices exposes provider effects when a sequence already owns their order.
func DirectProviderServices(services ProviderServices) ProviderServices {
	direct, _ := directForQueue(nil, services)
	return direct
}

// DecorateProviderServices wraps inner with wrap while keeping any outer
// *orderedProviderServices on the outside, so a provider decorator cannot trap
// an inner OutputQueue below another ordered wrapper.
func DecorateProviderServices(inner ProviderServices, wrap func(direct ProviderServices) ProviderServices) ProviderServices {
	if inner == nil || wrap == nil {
		return inner
	}
	if queue := OutputQueueFor(inner); queue != nil {
		if direct, unwrapped := directForQueue(queue, inner); unwrapped {
			return NewOrderedProviderServices(queue, wrap(direct))
		}
	}
	return wrap(inner)
}

// OrderedTranscript shares one output queue with the caller's generation buffers.
// It captures each native record before submission and delegates to the supplied writer.
func OrderedTranscript(queue *OutputQueue, writer TranscriptServices) TranscriptServices {
	return orderedTranscript{TranscriptServices: writer, queue: queue}
}

func (writer orderedTranscript) submit(label string, run func() error) error {
	ticket := writer.queue.Append(OutputWrite{Label: label, Run: run})[0]
	return transcriptTicketResult(ticket, writer.queue.Flush())
}

func transcriptTicketResult(ticket *OutputTicket, err error) error {
	if ticket.Done() {
		return nil
	}
	return RetainedOutputError(err)
}

// orderedOutputRecord associates one caller receipt with one queued operation.
// A retry through an outer captured writer must find this operation instead of creating another one.
type orderedOutputRecord struct {
	queue     *OutputQueue
	operation capturedOperation
	source    leapmuxv1.MessageSource
	ticket    *OutputTicket
	captured  CapturedTranscript
	ready     atomic.Bool
	broadcast atomic.Bool
	reported  atomic.Bool
}

func (writer orderedTranscript) persist(operation capturedOperation, source leapmuxv1.MessageSource, content MessageContent, span SpanInfo) (bool, error) {
	if err := validateOrderedContent(source, content); err != nil {
		return false, err
	}
	if execution := content.outputExecution; execution.active() {
		if execution.operation != operation || execution.source != source {
			return false, errors.New("the forwarded output operation or source changed")
		}
		switch operation {
		case capturedMessage:
			return false, writer.TranscriptServices.PersistMessage(source, content, span)
		case capturedNotification:
			return writer.TranscriptServices.PersistNotification(source, content)
		case capturedWorkerNotification:
			return writer.TranscriptServices.PersistWorkerNotification(content)
		case capturedTurnEnd:
			return false, writer.TranscriptServices.PersistTurnEnd(content, span)
		case capturedTurnEndUnpublished:
			return false, writer.TranscriptServices.PersistTurnEndUnpublished(content, span)
		}
	}
	content.outputExecution = nil
	receipt := content.WriteReceipt
	if receipt == nil {
		receipt = NewTranscriptWriteReceipt()
	}
	receipt.orderedMu.Lock()
	record := receipt.ordered
	first := record == nil
	if first {
		record = &orderedOutputRecord{queue: writer.queue, operation: operation, source: source}
		tickets, reservationErr := writer.ReserveTranscriptOutput(writer.queue, OutputWrite{Label: "persist ordered transcript", Run: func() error {
			if !record.ready.Load() {
				return ErrOutputInFlight
			}
			broadcast, err := record.captured.persistWithExecution(record.operation, record.source, &outputExecution{ticket: record.ticket, operation: record.operation, source: record.source})
			record.broadcast.Store(broadcast)
			return err
		}})
		if reservationErr != nil {
			receipt.orderedMu.Unlock()
			return false, reservationErr
		}
		record.ticket = tickets[0]
		receipt.ordered = record
	}
	receipt.orderedMu.Unlock()
	if record.queue != writer.queue || record.operation != operation || record.source != source {
		return false, errors.New("the ordered transcript operation, source or queue changed")
	}
	var err error
	if first {
		record.captured = captureTranscriptWithReceipt(writer.TranscriptServices, content, span, receipt)
		record.ready.Store(true)
		err = writer.queue.FlushAfterReady(record.ticket)
	} else {
		err = writer.queue.Flush()
	}
	if record.ticket.Done() {
		return record.broadcast.Load() && record.reported.CompareAndSwap(false, true), nil
	}
	return false, RetainedOutputError(err)
}

func (writer orderedTranscript) PersistMessage(source leapmuxv1.MessageSource, content MessageContent, span SpanInfo) error {
	_, err := writer.persist(capturedMessage, source, content, span)
	return err
}
func (writer orderedTranscript) PersistNotification(source leapmuxv1.MessageSource, content MessageContent) (bool, error) {
	return writer.persist(capturedNotification, source, content, SpanInfo{})
}
func (writer orderedTranscript) PersistTurnEnd(content MessageContent, span SpanInfo) error {
	_, err := writer.persist(capturedTurnEnd, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span)
	return err
}
func (writer orderedTranscript) PersistTurnEndUnpublished(content MessageContent, span SpanInfo) error {
	_, err := writer.persist(capturedTurnEndUnpublished, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span)
	return err
}
func (writer orderedTranscript) PersistWorkerNotification(content MessageContent) (bool, error) {
	return writer.persist(capturedWorkerNotification, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, content, SpanInfo{})
}

// RetractMessagesByIdempotencyKey queues the retraction ahead of later writes
// on its destination, so a queued write of a retracted key executes only after
// the receipt lands and its insert is skipped. A storage failure retains the
// operation on the queue for the registered retry path.
func (writer orderedTranscript) RetractMessagesByIdempotencyKey(captured MessageContent, keys []string) error {
	return writer.submit("retract ordered transcript", func() error {
		return writer.TranscriptServices.RetractMessagesByIdempotencyKey(captured, keys)
	})
}

// IsMessageRetracted is a pure receipt lookup and takes no queue position: it
// reads the durable receipts that earlier completed writes recorded.
func (writer orderedTranscript) IsMessageRetracted(captured MessageContent, key string) (bool, error) {
	return writer.TranscriptServices.IsMessageRetracted(captured, key)
}

type orderedProviderServices struct {
	ProviderServices
	transcript orderedTranscript
}

// NewOrderedProviderServices orders transcript writes and their dependent lifecycle effects.
// OpenSpan, CloseSpan, and ResetSpans follow transcript submission order.
// Live progress, span types, and color reservations remain immediate.
func NewOrderedProviderServices(queue *OutputQueue, inner ProviderServices) ProviderServices {
	if queue == nil {
		queue = &OutputQueue{}
	}
	if existing, ok := inner.(*orderedProviderServices); ok && existing.transcript.queue == queue {
		return existing
	}
	inner, _ = directForQueue(queue, inner)
	return &orderedProviderServices{ProviderServices: inner, transcript: orderedTranscript{TranscriptServices: inner, queue: queue}}
}

func (services *orderedProviderServices) OutputQueue() *OutputQueue { return services.transcript.queue }

func (services *orderedProviderServices) PersistMessage(source leapmuxv1.MessageSource, content MessageContent, span SpanInfo) error {
	return services.transcript.PersistMessage(source, content, span)
}
func (services *orderedProviderServices) PersistNotification(source leapmuxv1.MessageSource, content MessageContent) (bool, error) {
	return services.transcript.PersistNotification(source, content)
}
func (services *orderedProviderServices) PersistTurnEnd(content MessageContent, span SpanInfo) error {
	return services.transcript.PersistTurnEnd(content, span)
}
func (services *orderedProviderServices) PersistTurnEndUnpublished(content MessageContent, span SpanInfo) error {
	return services.transcript.PersistTurnEndUnpublished(content, span)
}
func (services *orderedProviderServices) PersistWorkerNotification(content MessageContent) (bool, error) {
	return services.transcript.PersistWorkerNotification(content)
}
func (services *orderedProviderServices) RetractMessagesByIdempotencyKey(captured MessageContent, keys []string) error {
	return services.transcript.RetractMessagesByIdempotencyKey(captured, keys)
}
func (services *orderedProviderServices) IsMessageRetracted(captured MessageContent, key string) (bool, error) {
	return services.transcript.IsMessageRetracted(captured, key)
}
func (services *orderedProviderServices) PersistLeapMuxNotification(content map[string]any) {
	raw, err := json.Marshal(content)
	if err == nil {
		_, err = services.PersistWorkerNotification(MessageContent{Original: raw})
	}
	if OutputFailed(err) {
		slog.Error("persist ordered worker notification", "error", err)
	}
}

func (services *orderedProviderServices) submitEffect(label string, effect func() error) {
	err := services.transcript.submit(label, effect)
	if OutputFailed(err) {
		slog.Error("retain dependent output effect", "effect", label, "error", err)
	}
}

func isSpanOwnerCurrent(captured MessageContent) bool {
	if captured.Publication == nil {
		return true
	}
	owner := captured.Publication.Owner()
	if owner == nil {
		return true
	}
	if spanOwner, ok := owner.(interface{ IsSpanCurrent() bool }); ok {
		return spanOwner.IsSpanCurrent()
	}
	return owner.IsSessionCurrent()
}

func (services *orderedProviderServices) after(label string, effect func()) {
	captured := services.CaptureMessage(MessageContent{AuthorityOnly: true}, SpanInfo{})
	err := services.transcript.submit(label, func() error {
		if captured.Publication == nil || captured.Publication.Owner().IsCurrent() {
			effect()
		}
		return nil
	})
	if OutputFailed(err) {
		slog.Error("retain dependent output effect", "effect", label, "error", err)
	}
}

func (services *orderedProviderServices) afterSpan(label string, effect func()) {
	captured := services.CaptureMessage(MessageContent{AuthorityOnly: true}, SpanInfo{})
	services.transcript.queue.RunOrAppendDeferred(nil, label, func() {
		if isSpanOwnerCurrent(captured) {
			effect()
		}
	})
}

func (services *orderedProviderServices) OpenSpan(spanID, parentSpanID string) {
	services.afterSpan("open span", func() { services.ProviderServices.OpenSpan(spanID, parentSpanID) })
}

func (services *orderedProviderServices) CloseSpan(spanID string) {
	services.afterSpan("close span", func() { services.ProviderServices.CloseSpan(spanID) })
}

func (services *orderedProviderServices) ReleaseSpanRail(spanID string) {
	services.afterSpan("release span rail", func() { services.ProviderServices.ReleaseSpanRail(spanID) })
}

func (services *orderedProviderServices) ResetSpans() {
	services.afterSpan("reset spans", func() { services.ProviderServices.ResetSpans() })
}

func (services *orderedProviderServices) SetSpanType(spanID, spanType string) {
	services.ProviderServices.SetSpanType(spanID, spanType)
	if services.transcript.queue.HasPending() {
		services.afterSpan("set span type", func() { services.ProviderServices.SetSpanType(spanID, spanType) })
	}
}

func (services *orderedProviderServices) SetTurnState(state TurnState, seq uint64) {
	if state.Active {
		services.ProviderServices.SetTurnState(state, seq)
		return
	}
	services.submitEffect("release turn", func() error { services.ProviderServices.SetTurnState(state, seq); return nil })
}
func (services *orderedProviderServices) BindNativeInputTurn(receipt NativeInputReceipt, nativeTurnID string) error {
	return services.transcript.submit("bind native input", func() error {
		return services.ProviderServices.BindNativeInputTurn(receipt, nativeTurnID)
	})
}
func (services *orderedProviderServices) RetireNativeInputTurn(receipt NativeInputReceipt, outcome leapmuxv1.AgentInputTurnOutcome) error {
	return services.transcript.submit("retire native input", func() error {
		return services.ProviderServices.RetireNativeInputTurn(receipt, outcome)
	})
}
func (services *orderedProviderServices) PublishNativeReplyTurn(turn NativeReplyTurn) error {
	turn.Items = slices.Clone(turn.Items)
	turn.Inputs = slices.Clone(turn.Inputs)
	return services.transcript.submit("publish canonical native reply", func() error {
		return services.ProviderServices.PublishNativeReplyTurn(turn)
	})
}
func (services *orderedProviderServices) SetNativeControlInputs(control NativeControlInputs) error {
	control.InputIDs = slices.Clone(control.InputIDs)
	return services.transcript.submit("bind native control inputs", func() error {
		return services.ProviderServices.SetNativeControlInputs(control)
	})
}
func (services *orderedProviderServices) ReportSteersEchoed(count int) {
	if count <= 0 {
		return
	}
	services.submitEffect("report steer echo", services.CaptureSteerReport(count, SteerOutcomeEchoed))
}
func (services *orderedProviderServices) ReportSteersDropped(count int) {
	if count <= 0 {
		return
	}
	services.submitEffect("report dropped steer", services.CaptureSteerReport(count, SteerOutcomeDropped))
}
func (services *orderedProviderServices) ReportSteersUncertain(count int) {
	if count <= 0 {
		return
	}
	services.submitEffect("report uncertain steer", services.CaptureSteerReport(count, SteerOutcomeUncertain))
}
func (services *orderedProviderServices) ScheduleUsageLimitRetry(resetAt time.Time, sourcePayload []byte) {
	sourcePayload = slices.Clone(sourcePayload)
	writer := services.CaptureAutoRetry()
	services.after("schedule usage-limit retry", func() { writer.ScheduleUsageLimitRetry(resetAt, sourcePayload) })
}
func (services *orderedProviderServices) ScheduleServerErrorRetry(sourcePayload []byte) {
	sourcePayload = slices.Clone(sourcePayload)
	writer := services.CaptureAutoRetry()
	services.after("schedule server-error retry", func() { writer.ScheduleServerErrorRetry(sourcePayload) })
}
func (services *orderedProviderServices) CancelUsageLimitRetry(match UsageLimitMatch) {
	writer := services.CaptureAutoRetry()
	services.after("cancel usage-limit retry", func() { writer.CancelUsageLimitRetry(match) })
}
func (services *orderedProviderServices) CancelServerErrorRetry() {
	writer := services.CaptureAutoRetry()
	services.after("cancel server-error retry", func() { writer.CancelServerErrorRetry() })
}

// ChildSink gives each child a stable queue and retains the child's original writer.
func (services *orderedProviderServices) ChildSink(childAgentID string) ProviderServices {
	child := services.ProviderServices.ChildSink(childAgentID)
	if child == nil {
		return nil
	}
	return NewOrderedProviderServices(OutputQueueFor(child), child)
}

func (services *orderedProviderServices) AcquireChildSink(childAgentID string) ChildSinkLease {
	lease := services.ProviderServices.AcquireChildSink(childAgentID)
	if lease.Sink != nil {
		lease.Sink = NewOrderedProviderServices(OutputQueueFor(lease.Sink), lease.Sink)
	}
	return lease
}

func (services *orderedProviderServices) AcquireChildStateSink(childAgentID string) ChildSinkLease {
	lease := services.ProviderServices.AcquireChildStateSink(childAgentID)
	if lease.Sink != nil {
		lease.Sink = NewOrderedProviderServices(OutputQueueFor(lease.Sink), lease.Sink)
	}
	return lease
}

func (services *orderedProviderServices) PersistChildMessage(childAgentID string, source leapmuxv1.MessageSource, content []byte, span SpanInfo) error {
	child := services.ChildSink(childAgentID)
	if child == nil {
		return errors.New("the child transcript sink is unavailable")
	}
	return child.PersistMessage(source, MessageContent{Original: content}, span)
}

func (services *orderedProviderServices) PersistChildTurnEnd(childAgentID string, content MessageContent, span SpanInfo) error {
	child := services.ChildSink(childAgentID)
	if child == nil {
		return errors.New("the child transcript sink is unavailable")
	}
	return child.PersistTurnEnd(content, span)
}

// ValidateTranscriptOutputTicket checks that a reservation has an ordering queue.
func ValidateTranscriptOutputTicket(ticket *OutputTicket) error {
	if ticket == nil || ticket.Queue() == nil {
		return errors.New("the captured output has no reservation")
	}
	return nil
}

type capturedOutputRefusal struct{ err error }

func (refusal *capturedOutputRefusal) Error() string { return refusal.err.Error() }
func (refusal *capturedOutputRefusal) Unwrap() error { return refusal.err }

// TranscriptOutputPrecedes checks the queue order of two existing reservations.
func TranscriptOutputPrecedes(ticket, cutoff *OutputTicket) bool {
	if ticket == nil || cutoff == nil || ticket == cutoff {
		return false
	}
	queue := ticket.Queue()
	if queue == nil || cutoff.Queue() != queue {
		return false
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	found := false
	for _, pending := range queue.pending {
		if pending == cutoff {
			return found
		}
		if pending == ticket {
			found = true
		}
	}
	return false
}

// TranscriptWritePrecedes requires an active forwarded write before the cutoff.
func TranscriptWritePrecedes(content MessageContent, cutoff *OutputTicket) bool {
	execution := content.outputExecution
	return execution.active() && TranscriptOutputPrecedes(execution.ticket, cutoff)
}
