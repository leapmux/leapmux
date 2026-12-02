package zcode

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// zcodeProgressPublication restricts automatic model resets to the scopes of
// the record's owner. Captured writes never clear scopes admitted afterward.
type zcodeProgressPublication struct {
	agent.TranscriptPublication
	scopes []string
}

func (p zcodeProgressPublication) ReportProgress(update agent.ProgressUpdate) {
	if update.Operation != agent.ProgressModelReset || update.ScopeID != "" {
		p.TranscriptPublication.ReportProgress(update)
		return
	}
	for _, scope := range p.scopes {
		p.TranscriptPublication.ReportProgress(agent.ResetModelScopeProgress(scope))
	}
}

type zcodeProgressSink struct {
	agent.ProviderServices
	scopes        []string
	source        agent.MessageContent
	nativeInputID string
	nativeTurnID  string
	turnScoped    bool
}

func (s zcodeProgressSink) CaptureMessage(content agent.MessageContent, span agent.SpanInfo) agent.MessageContent {
	if s.turnScoped {
		content.NativeInputID = s.nativeInputID
		content.NativeTurnID = s.nativeTurnID
	}
	if content.Publication != nil {
		return content.Clone()
	}
	if s.source.Publication != nil && span.IsZero() {
		content = content.Clone()
		content.AgentSessionID, content.Publication = s.source.AgentSessionID, s.source.Publication
	} else {
		if s.source.AgentSessionID != "" && content.AgentSessionID == "" {
			content = content.Clone()
			content.AgentSessionID = s.source.AgentSessionID
		}
		content = s.ProviderServices.CaptureMessage(content, span)
	}
	if content.Publication != nil {
		content.Publication = zcodeProgressPublication{TranscriptPublication: content.Publication, scopes: s.scopes}
	}
	return content
}

func (s zcodeProgressSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	return s.ProviderServices.PersistMessage(source, s.CaptureMessage(content, span), span)
}
func (s zcodeProgressSink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	return s.ProviderServices.PersistNotification(source, s.CaptureMessage(content, agent.SpanInfo{}))
}
func (s zcodeProgressSink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	return s.ProviderServices.PersistTurnEnd(s.CaptureMessage(content, span), span)
}
func (s zcodeProgressSink) PersistTurnEndUnpublished(content agent.MessageContent, span agent.SpanInfo) error {
	return s.ProviderServices.PersistTurnEndUnpublished(s.CaptureMessage(content, span), span)
}

func (s zcodeProgressSink) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	return s.ProviderServices.PersistWorkerNotification(s.CaptureMessage(content, agent.SpanInfo{}))
}
func (s zcodeProgressSink) ReportProgress(update agent.ProgressUpdate) {
	if s.source.Publication != nil {
		zcodeProgressPublication{TranscriptPublication: s.source.Publication, scopes: s.scopes}.ReportProgress(update)
		return
	}
	s.ProviderServices.ReportProgress(update)
}

type zcodeTurnReplyScope struct {
	nativeInputID string
	nativeTurnID  string
}

func (a *Agent) zcodeProgressSinkForTurn(owner *zcodeTurnState) agent.ProviderServices {
	sink, _ := a.zcodeReplySinkForTurn(owner)
	return sink
}

func (a *Agent) zcodeReplySinkForTurn(owner *zcodeTurnState) (agent.ProviderServices, zcodeTurnReplyScope) {
	a.Mu.Lock()
	scopes := make([]string, 0, len(owner.contentByScope))
	for scope := range owner.contentByScope {
		scopes = append(scopes, scope)
	}
	source := owner.outputSource
	if source.Publication == nil && owner.pendingNative != nil {
		source = owner.pendingNative.source
	}
	var scope zcodeTurnReplyScope
	if owner.inputConfirmed && !owner.replyUnproved {
		scope.nativeInputID = owner.inputID
		scope.nativeTurnID = owner.id
		if len(owner.steerReceipts) > 0 && !owner.steerReplyUnproved {
			// Each input bound to this turn can read shared rows after its own.
			scope.nativeInputID = ""
		}
	}
	a.Mu.Unlock()
	sink := agent.DecorateProviderServices(a.sink, func(direct agent.ProviderServices) agent.ProviderServices {
		return zcodeProgressSink{
			ProviderServices: direct, scopes: scopes, source: source, turnScoped: true,
			nativeInputID: scope.nativeInputID, nativeTurnID: scope.nativeTurnID,
		}
	})
	return sink, scope
}
