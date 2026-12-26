package service

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type notificationWrite struct {
	reference *notifThreadRef
	message   *leapmuxv1.AgentChatMessage
}

type notificationWriteMode uint8

const (
	notificationThreaded notificationWriteMode = iota + 1
	notificationStandalone
	notificationReport
	notificationRetryResolution
)

func (h *OutputHandler) persistNotificationThreaded(agentID string, provider leapmuxv1.AgentProvider, plugin agent.Provider, source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	return h.writeNotification(agentID, provider, plugin, source, content, notificationThreaded)
}

// notificationModeForType preserves neutral notification reduction semantics.
func notificationModeForType(kind string, fallback notificationWriteMode) notificationWriteMode {
	switch kind {
	case contracts.NotificationTypeApiRetryResolved:
		return notificationRetryResolution
	case contracts.NotificationTypeSubagentReport:
		return notificationReport
	default:
		return fallback
	}
}

func (h *OutputHandler) writeNotification(agentID string, provider leapmuxv1.AgentProvider, plugin agent.Provider, source leapmuxv1.MessageSource, content agent.MessageContent, mode notificationWriteMode) (bool, error) {
	if mode != notificationThreaded && mode != notificationStandalone && mode != notificationReport && mode != notificationRetryResolution {
		return false, errors.New("the notification write mode is invalid")
	}
	if h.db == nil {
		return false, errors.New("the notification store has no database")
	}
	if err := agent.ValidateMessageCompletion(content); err != nil {
		return false, err
	}
	providerCapture := content.Publication != nil
	var owner *transcriptOwner
	rootID := h.resolveRoot(agentID, "")
	if content.Publication == nil {
		if sink := h.sinkForAgent(agentID); sink != nil {
			content = sink.CaptureMessage(content, agent.SpanInfo{})
		}
	}
	if content.Publication != nil {
		captured, err := readCapturedOwner(content)
		if err != nil {
			return false, err
		}
		if captured.sink.h != h || captured.sink.agentID != agentID || captured.sink.agentProvider != provider {
			return false, errors.New("the captured notification owner does not match its destination")
		}
		owner = captured
		rootID = captured.sink.rootAgentID
	}
	if content.Publication != nil && owner == nil {
		return false, errors.New("the captured notification has no matching destination")
	}
	if content.AgentSessionID == "" && content.Publication == nil {
		content.AgentSessionID = h.messageSessionID(agentID)
	}
	content = content.Clone()
	entry, err := agent.NewNotificationEntry(provider, source, content)
	if err != nil {
		return false, err
	}
	mutation := h.transcriptMutationMutex(rootID)
	mutex := h.notifMutex(agentID)
	for {
		prepared, err := h.prepareNotification(agentID, provider, plugin, source, content, owner, mode)
		if err != nil {
			return false, err
		}
		mutation.RLock()
		mutex.Lock()
		write, err := h.writeNotificationLocked(agentID, provider, source, content, entry, owner, mode, prepared)
		if err == nil && write.reference != nil {
			if owner != nil {
				owner.thread.reference = write.reference
			}
			if owner == nil || owner.IsCurrent() {
				h.lastNotifThread.Store(agentID, write.reference)
			}
			if write.message != nil {
				content.WriteReceipt.RecordStoredWrite(true)
				if owner != nil {
					owner.enqueueMessage(write.message)
				} else {
					h.enqueueMessage(agentID, write.message)
				}
			}
		}
		mutex.Unlock()
		mutation.RUnlock()
		if errors.Is(err, errNotificationPreparationChanged) {
			continue
		}
		// A provider that states its list through a notification (Muse's
		// todoListChanged) carries its to-do event here: the message paths extract
		// their own, and this one owes the same reading to the sidebar.
		var todoChanged bool
		if err == nil {
			resolved := agent.ResolveMessageContent(plugin, content.Clone())
			if event, present := plugin.ExtractTodoEvent("", resolved, nil); present {
				var release func()
				if providerCapture {
					src := nativeSessionSource{sink: owner.sink, publisher: owner.sink.turnPublisherSink(), session: owner.session, publisherSession: owner.publisherSession}
					release = src.lock()
					if !src.currentLocked() || src.publisher.processOutputRetired.Load() {
						release()
						h.watcher.DrainAgentEvents(agentID)
						return write.message != nil, nil
					}
				}
				items, changed, applyErr := h.applyTodoEvent(agentID, cloneTodoEvent(event))
				if changed && applyErr == nil {
					h.enqueueTodoChange(agentID, items)
					todoChanged = true
				}
				if release != nil {
					release()
				}
				if applyErr != nil {
					slog.Warn("apply a notification todo event", "agent_id", agentID, "error", applyErr)
				}

			}
		}
		h.watcher.DrainAgentEvents(agentID)
		if todoChanged && h.onAgentStateChanged != nil {
			h.onAgentStateChanged(agentID)
		}
		return write.message != nil && err == nil, err
	}
}

var errNotificationPreparationChanged = errors.New("the notification parent changed during preparation")

type notificationPreparation struct {
	parent   *db.Message
	wrapper  *notifThreadWrapper
	state    agent.NotificationReductionState
	tail     []db.Message
	landmark leapmuxv1.LandmarkKind
	// endsCompaction: see notificationReductionResult.
	endsCompaction bool
}

// notificationStoreInput holds what one notification write stores.
type notificationStoreInput struct {
	agentID    string
	provider   leapmuxv1.AgentProvider
	source     leapmuxv1.MessageSource
	content    agent.MessageContent
	entry      agent.NotificationEntry
	completion leapmuxv1.MessageCompletion
	stale      bool
	lines      string
	standalone bool
	prepared   notificationPreparation
}

func notificationTypeOf(raw []byte) string {
	var envelope struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return ""
	}
	return envelope.Type
}

// notificationLandmarkKind applies the rules of a notification row.
func notificationLandmarkKind(parent *db.Message, content agent.MessageContent, completedCompaction, hasAgentError bool) leapmuxv1.LandmarkKind {
	var parentKind leapmuxv1.LandmarkKind
	if parent != nil {
		parentKind = workerdb.StorageEnumValue(parent.LandmarkKind)
	}
	notifType := notificationTypeOf(content.Original)
	if parentKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR ||
		hasAgentError ||
		notifType == contracts.NotificationTypeAgentError {
		return leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR
	}
	if parentKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT ||
		(parent == nil && notifType == contracts.NotificationTypeSubagentReport) {
		return leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT
	}
	if completedCompaction {
		return leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION
	}
	return leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
}

func (h *OutputHandler) notificationReference(agentID string, provider leapmuxv1.AgentProvider, source leapmuxv1.MessageSource, content agent.MessageContent, owner *transcriptOwner, standalone bool) *notifThreadRef {
	if standalone {
		return nil
	}
	var reference *notifThreadRef
	if owner != nil {
		reference = owner.thread.reference
	}
	if reference == nil && (owner == nil || owner.IsCurrent()) {
		if cached, present := h.lastNotifThread.Load(agentID); present {
			reference = cached.(*notifThreadRef)
		}
	}
	if reference == nil || reference.source != source || reference.sessionID != content.AgentSessionID || reference.provider != provider {
		return nil
	}
	copy := *reference
	return &copy
}

func (h *OutputHandler) readNotificationParent(queries *db.Queries, agentID string, source leapmuxv1.MessageSource, content agent.MessageContent, owner *transcriptOwner, standalone bool, reference *notifThreadRef) (*db.Message, error) {
	if standalone || (reference == nil && owner != nil && !owner.IsCurrent()) {
		return nil, nil
	}
	var row db.Message
	var err error
	if owner == nil || owner.IsCurrent() {
		// A current notification thread ends as soon as any writer (including the
		// input queue, which bypasses OutputHandler and may store an empty session
		// id) appends a visible (non-transcript-only) row after it. Late
		// transcript-only rows from a replaced session do not break the live
		// session's thread.
		row, err = queries.GetLatestVisibleMessageByAgentID(bgCtx(), agentID)
	} else {
		row, err = queries.GetMessageByAgentAndID(bgCtx(), db.GetMessageByAgentAndIDParams{AgentID: agentID, ID: reference.msgID})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if (owner == nil || owner.IsCurrent()) && reference != nil && row.ID != reference.msgID {
		return nil, nil
	}
	if row.Source != source || row.AgentSessionID != content.AgentSessionID {
		if reference != nil {
			return nil, errors.New("the notification aggregate does not match its entry owner")
		}
		return nil, nil
	}
	if (owner == nil || owner.IsCurrent()) && row.TranscriptOnly {
		return nil, nil
	}
	data, err := msgcodec.Decompress(row.Content, row.ContentCompression)
	if err != nil {
		return nil, err
	}
	wrapper, err := unwrapNotifContent(data)
	if err != nil || wrapper.Type != notifThreadWrapperType {
		if reference != nil {
			return nil, errors.New("the notification aggregate has an invalid wrapper")
		}
		return nil, nil
	}
	return &row, nil
}

func (h *OutputHandler) prepareNotification(agentID string, provider leapmuxv1.AgentProvider, plugin agent.Provider, source leapmuxv1.MessageSource, content agent.MessageContent, owner *transcriptOwner, mode notificationWriteMode) (notificationPreparation, error) {
	if err := agent.ValidateIncomingMessageMetadata(content.Metadata); err != nil {
		return notificationPreparation{}, err
	}
	if err := agent.ValidateNotificationLandmarkKind(content.LandmarkKind); err != nil {
		slog.Error("ignoring invalid notification landmark kind", "agent_id", agentID, "landmark_kind", content.LandmarkKind, "error", err)
		content.LandmarkKind = leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
	}
	var parent *db.Message
	var tail []db.Message
	var err error
	if mode == notificationRetryResolution {
		tail, err = readRetryResolutionTail(h.queries, agentID, content.AgentSessionID, owner)
		if err == nil {
			parent, err = retryResolutionParent(tail, plugin)
		}
	} else {
		standalone := mode != notificationThreaded
		mutex := h.notifMutex(agentID)
		mutex.Lock()
		reference := h.notificationReference(agentID, provider, source, content, owner, standalone)
		mutex.Unlock()
		parent, err = h.readNotificationParent(h.queries, agentID, source, content, owner, standalone, reference)
	}
	if err != nil {
		return notificationPreparation{}, err
	}
	prepared := notificationPreparation{parent: parent, tail: tail, wrapper: &notifThreadWrapper{Type: notifThreadWrapperType, Messages: []json.RawMessage{}}}
	if parent != nil {
		data, err := msgcodec.Decompress(parent.Content, parent.ContentCompression)
		if err != nil {
			return notificationPreparation{}, err
		}
		prepared.wrapper, err = unwrapNotifContent(data)
		if err != nil {
			return notificationPreparation{}, err
		}
		supplement, err := msgcodec.Decompress(parent.SupplementalContent, parent.SupplementalContentCompression)
		if err != nil {
			return notificationPreparation{}, err
		}
		parsed, err := agent.ParseStoredMessageSupplement(supplement)
		if err != nil {
			return notificationPreparation{}, err
		}
		prepared.state, err = parsed.NotificationReduction(len(prepared.wrapper.Messages))
		if err != nil {
			return notificationPreparation{}, err
		}
	}
	reduced, err := reduceNotificationThread(prepared.wrapper.Messages, prepared.state, content.Original, plugin)
	if err != nil {
		return notificationPreparation{}, err
	}
	prepared.wrapper.Messages = reduced.messages
	prepared.state = reduced.state
	prepared.landmark = notificationLandmarkKind(parent, content, reduced.completedCompaction, reduced.hasAgentError)
	prepared.endsCompaction = reduced.endsCompaction
	return prepared, nil
}

func notificationParentEqual(first, second *db.Message) bool {
	if first == nil || second == nil {
		return first == second
	}
	return first.ID == second.ID && first.AgentID == second.AgentID && first.AgentSessionID == second.AgentSessionID &&
		first.Source == second.Source && first.Seq == second.Seq &&
		first.ContentCompression == second.ContentCompression && bytes.Equal(first.Content, second.Content) &&
		first.SupplementalContentCompression == second.SupplementalContentCompression && bytes.Equal(first.SupplementalContent, second.SupplementalContent) &&
		first.SupplementalRevision == second.SupplementalRevision && first.TranscriptOnly == second.TranscriptOnly &&
		workerdb.StorageEnumValue(first.LandmarkKind) == workerdb.StorageEnumValue(second.LandmarkKind) &&
		workerdb.StorageEnumValue(first.Completion) == workerdb.StorageEnumValue(second.Completion) && first.SpanLines == second.SpanLines
}

func (h *OutputHandler) writeNotificationLocked(agentID string, provider leapmuxv1.AgentProvider, source leapmuxv1.MessageSource, content agent.MessageContent, entry agent.NotificationEntry, owner *transcriptOwner, mode notificationWriteMode, prepared notificationPreparation) (notificationWrite, error) {
	standalone := mode == notificationStandalone || mode == notificationReport
	ctx := bgCtx()
	connection, err := h.db.Conn(ctx)
	if err != nil {
		return notificationWrite{}, err
	}
	// The only Close error means that the connection already returned to the pool.
	// That state needs no further cleanup.
	defer func() { _ = connection.Close() }()
	if _, err := connection.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return notificationWrite{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = connection.ExecContext(ctx, "ROLLBACK")
		}
	}()
	queries := db.New(connection)
	_, completion := agent.MessageMetadata(content)
	if content.IdempotencyKey != "" {
		duplicate, err := findNotificationDuplicate(queries, agentID, source, content.AgentSessionID, entry, mode)
		if err != nil || duplicate {
			return notificationWrite{}, err
		}
	}
	if mode == notificationRetryResolution {
		tail, err := readRetryResolutionTail(queries, agentID, content.AgentSessionID, owner)
		if err != nil {
			return notificationWrite{}, err
		}
		if !slices.EqualFunc(prepared.tail, tail, func(a, b db.Message) bool { return notificationParentEqual(&a, &b) }) {
			return notificationWrite{}, errNotificationPreparationChanged
		}
		if prepared.parent == nil {
			return notificationWrite{}, nil
		}
	} else {
		reference := h.notificationReference(agentID, provider, source, content, owner, standalone)
		parent, err := h.readNotificationParent(queries, agentID, source, content, owner, standalone, reference)
		if err != nil {
			return notificationWrite{}, err
		}
		if !notificationParentEqual(prepared.parent, parent) {
			return notificationWrite{}, errNotificationPreparationChanged
		}
	}
	stale := owner != nil && !owner.IsCurrent()
	var lines string
	if owner != nil {
		liveTracker := owner.sink.currentSpanTracker()
		if !owner.usesLiveSpanSnapshot(liveTracker) {
			lines = owner.passthroughLines
		} else if liveTracker != nil {
			_, lines, _ = liveTracker.Snapshot("", "", false)
		} else {
			lines = "[]"
		}
	} else {
		lines = h.snapshotSpanLines(agentID, "")
	}
	write, err := h.storePreparedNotification(queries, notificationStoreInput{
		agentID:    agentID,
		provider:   provider,
		source:     source,
		content:    content,
		entry:      entry,
		completion: completion,
		stale:      stale,
		lines:      lines,
		standalone: standalone,
		prepared:   prepared,
	})
	if err != nil || write.reference == nil {
		return notificationWrite{}, err
	}
	if prepared.endsCompaction {
		if err := h.forgetMemoryBlocks(ctx, queries, agentID, content.AgentSessionID, provider); err != nil {
			return notificationWrite{}, err
		}
	}
	if _, err := connection.ExecContext(ctx, "COMMIT"); err != nil {
		return notificationWrite{}, err
	}
	committed = true
	return write, nil
}

func findNotificationDuplicate(queries *db.Queries, agentID string, source leapmuxv1.MessageSource, sessionID string, expected agent.NotificationEntry, mode notificationWriteMode) (bool, error) {
	rows, err := queries.ListMessageSupplementsByAgentAndSession(bgCtx(), db.ListMessageSupplementsByAgentAndSessionParams{
		AgentID: agentID, AgentSessionID: sessionID,
	})
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		supplement, err := msgcodec.Decompress(row.SupplementalContent, row.SupplementalContentCompression)
		if err != nil {
			return false, err
		}
		entries, err := agent.DecodeNotificationJournal(supplement)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			if entry.IdempotencyKey != expected.IdempotencyKey {
				continue
			}
			if row.Source != source || (mode != notificationReport && entry.Fingerprint != expected.Fingerprint) {
				return false, fmt.Errorf("notification identity conflict for key %q", expected.IdempotencyKey)
			}
			return true, nil
		}
	}
	return false, nil
}

func (h *OutputHandler) storePreparedNotification(queries *db.Queries, in notificationStoreInput) (notificationWrite, error) {
	ctx := bgCtx()
	var previous []byte
	if in.prepared.parent != nil {
		var err error
		previous, err = msgcodec.Decompress(in.prepared.parent.SupplementalContent, in.prepared.parent.SupplementalContentCompression)
		if err != nil {
			return notificationWrite{}, err
		}
	}
	supplement, err := agent.AppendNotificationJournal(previous, in.content, in.entry)
	if err != nil {
		return notificationWrite{}, err
	}
	supplement, err = agent.WithNotificationReduction(supplement, in.prepared.state, len(in.prepared.wrapper.Messages))
	if err != nil {
		return notificationWrite{}, err
	}
	rendering, err := agent.ProjectMessageSupplement(supplement, len(in.prepared.wrapper.Messages))
	if err != nil {
		return notificationWrite{}, err
	}
	supplementalCompressed, supplementalCompression := msgcodec.Compress(supplement)
	renderingCompressed, renderingCompression := msgcodec.Compress(rendering)
	wrapper := *in.prepared.wrapper
	wrapper.OldSeqs = slices.Clone(in.prepared.wrapper.OldSeqs)
	merged, err := json.Marshal(wrapper)
	if err != nil {
		return notificationWrite{}, fmt.Errorf("encode the notification aggregate: %w", err)
	}
	if in.prepared.parent == nil {
		now := nowMillis()
		messageID := id.Generate()
		compressed, compression := msgcodec.Compress(merged)
		key := ""
		if in.standalone {
			key = in.content.IdempotencyKey
		}
		seq, err := createMessageRow(ctx, queries, db.CreateMessageParams{
			ID: messageID, AgentID: in.agentID, AgentSessionID: in.content.AgentSessionID, IdempotencyKey: key,
			Source: in.source, Content: compressed, ContentCompression: compression,
			SupplementalContent: supplementalCompressed, SupplementalContentCompression: supplementalCompression,
			LandmarkKind: workerdb.OptionalStorageEnum(in.prepared.landmark),
			Completion:   workerdb.OptionalStorageEnum(in.completion), TranscriptOnly: in.stale, SpanLines: in.lines, CreatedAt: sqltime.NewSQLiteTime(now),
		})
		if errors.Is(err, sql.ErrNoRows) && in.standalone && key != "" {
			return notificationWrite{}, nil
		}
		if err != nil {
			return notificationWrite{}, err
		}
		return notificationWrite{
			reference: &notifThreadRef{msgID: messageID, seq: seq, source: in.source, sessionID: in.content.AgentSessionID, provider: in.provider},
			message: &leapmuxv1.AgentChatMessage{Id: messageID, Source: in.source, AgentSessionId: in.content.AgentSessionID, AgentProvider: in.provider,
				Content: compressed, ContentCompression: compression, SupplementalContent: renderingCompressed,
				SupplementalContentCompression: renderingCompression,
				ArtifactDiscoveryFingerprint: artifactMessageFingerprint(compressed, supplementalCompressed, in.source,
					leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED, in.completion, compression, supplementalCompression),
				LandmarkKind: agent.EffectiveLandmarkKind(in.prepared.landmark, in.completion),
				Completion:   in.completion, TranscriptOnly: in.stale,
				Seq: seq, SpanLines: in.lines, CreatedAt: timefmt.Format(now)},
		}, nil
	}
	parent := in.prepared.parent
	data, err := msgcodec.Decompress(parent.Content, parent.ContentCompression)
	if err != nil {
		return notificationWrite{}, err
	}
	previousWrapper, err := unwrapNotifContent(data)
	if err != nil {
		return notificationWrite{}, err
	}
	previousRendering, err := agent.ProjectMessageSupplement(previous, len(previousWrapper.Messages))
	if err != nil {
		return notificationWrite{}, err
	}
	reference := &notifThreadRef{msgID: parent.ID, seq: parent.Seq, source: parent.Source, sessionID: in.content.AgentSessionID, provider: in.provider}
	if agent.JSONCanonicalEqual(data, merged) && agent.JSONCanonicalEqual(previousRendering, rendering) &&
		workerdb.StorageEnumValue(parent.LandmarkKind) == in.prepared.landmark &&
		workerdb.StorageEnumValue(parent.Completion) == in.completion && parent.SpanLines == in.lines {
		if !bytes.Equal(previous, supplement) || parent.TranscriptOnly != in.stale {
			rows, err := queries.UpdateNotificationJournal(ctx, db.UpdateNotificationJournalParams{
				TranscriptOnly: in.stale, ID: parent.ID, AgentID: in.agentID,
				SupplementalContent: supplementalCompressed, SupplementalContentCompression: supplementalCompression,
			})
			if err != nil {
				return notificationWrite{}, err
			}
			if rows != 1 {
				return notificationWrite{}, errors.New("the notification aggregate disappeared during its identity append")
			}
		}
		return notificationWrite{reference: reference}, nil
	}
	wrapper.OldSeqs = append(wrapper.OldSeqs, parent.Seq)
	if len(wrapper.OldSeqs) > 16 {
		wrapper.OldSeqs = wrapper.OldSeqs[len(wrapper.OldSeqs)-16:]
	}
	merged, err = json.Marshal(wrapper)
	if err != nil {
		return notificationWrite{}, fmt.Errorf("encode the moved notification aggregate: %w", err)
	}
	compressed, compression := msgcodec.Compress(merged)
	prospective := *parent
	prospective.Content, prospective.ContentCompression, prospective.SpanLines = compressed, compression, in.lines
	prospective.SupplementalContent, prospective.SupplementalContentCompression = supplementalCompressed, supplementalCompression
	prospective.LandmarkKind = workerdb.OptionalStorageEnum(in.prepared.landmark)
	prospective.Completion, prospective.TranscriptOnly = workerdb.OptionalStorageEnum(in.completion), in.stale
	message, err := messageToProto(&prospective, in.provider)
	if err != nil {
		return notificationWrite{}, err
	}
	seq, err := queries.UpdateNotificationThread(ctx, db.UpdateNotificationThreadParams{
		ID: parent.ID, AgentID: in.agentID, Content: compressed, ContentCompression: compression, SpanLines: in.lines,
		TranscriptOnly: in.stale, SupplementalContent: supplementalCompressed, SupplementalContentCompression: supplementalCompression,
		LandmarkKind: workerdb.OptionalStorageEnum(in.prepared.landmark),
		Completion:   workerdb.OptionalStorageEnum(in.completion),
	})
	if err != nil {
		return notificationWrite{}, err
	}
	message.Seq, message.PreviousSeq = seq, parent.Seq
	reference.seq = seq
	return notificationWrite{reference: reference, message: message}, nil
}
