package cursor

import (
	"context"
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

var (
	_ agent.StartFunc        = Start
	_ agent.CatalogProbeFunc = ProbeCatalog
)

// ProbeCatalog runs a Cursor ACP initialize + session/new handshake to read
// live models and option groups without spawning tool-transcript observers or
// applying startup mode mutations.
func ProbeCatalog(ctx context.Context, opts agent.Options) ([]*leapmuxv1.AvailableOptionGroup, error) {
	return acp.ProbeCatalog(ctx, opts, acp.StartSpec[Agent]{
		Registration: Registration(),
		ProviderName: "cursor",
		BaseArgs:     []string{"acp"},
		NewAgent:     func() *Agent { return &Agent{} },
		Base:         func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, _ agent.ProviderServices) acp.Hooks {
			return acp.Hooks{
				LocalOptionGroups:    a.localOptionGroups,
				ClientCapabilityMeta: map[string]any{"subagents": true, "parameterizedModelPicker": true},
				ModelIDNormalizer:    normalizeCursorModelID,
				ModelDecorator:       func(m *agent.ModelInfo, _ json.RawMessage) { decorateCursorModel(m) },
				ModeChannel:          acp.ModeChannelPermissionMode,
			}
		},
	}, ModeAgent)
}

// Start starts a Cursor CLI ACP agent process and performs the handshake.
func Start(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
	bypass, err := opts.Options.Bool(contracts.CursorOptionBypassPermissions)
	if err != nil {
		return nil, err
	}
	if resumeID := opts.Session.ResumeID(); resumeID != "" {
		storedBypass, err := readCursorBypassPolicy(ctx, agent.StoredSessionQuery{HomeDir: opts.HomeDir, WorkingDir: opts.WorkingDir}, resumeID)
		if err != nil {
			return nil, err
		}
		bypass = bypass || storedBypass
	}
	args := []string{"acp"}
	if bypass {
		args = []string{"--force", "acp"}
	}
	return acp.Start(ctx, opts, sink, acp.StartSpec[Agent]{
		Registration: Registration(),
		ProviderName: "cursor",
		BaseArgs:     args,
		NewAgent:     func() *Agent { return &Agent{bypassPermissions: bypass} },
		Base:         func(a *Agent) *acp.Base { return &a.Base },
		Configure: func(a *Agent, sink agent.ProviderServices) acp.Hooks {
			storeQuery := agent.StoredSessionQuery{HomeDir: opts.HomeDir, WorkingDir: opts.WorkingDir}
			transcript := newCursorToolTranscriptWithObserver(
				ctx,
				sink,
				func() string { return cursorACPStorePath(storeQuery, a.CurrentSessionID()) },
				a.captureCursorTaskRecordObserver,
			)
			a.transcript = transcript
			return acp.Hooks{
				PDFPathPolicy:          cursorProvider{}.ValidateAttachment,
				LocalOptionGroups:      a.localOptionGroups,
				Sink:                   transcript,
				ClientCapabilityMeta:   map[string]any{"subagents": true, "parameterizedModelPicker": true},
				SessionMetadataHandler: a.handleCursorSubagentLifecycle,
				SessionUpdateHandler:   a.handleCursorSessionUpdate,
				IsReplayUpdate:         isCursorSubagentLifecycleUpdate,
				// Cursor stores the normalized (display) model id, not the wire form. The
				// registration hands the same normalizeCursorModelID to NormalizeModelID, so
				// the offline-label and live paths can't diverge.
				InitialModel:      normalizeCursorModelID(opts.Model()),
				ModelIDNormalizer: normalizeCursorModelID,
				// Cursor writes models through setCursorModel (id -> wire form); the base
				// UpdateSettings / reapply / refresh use this via effectiveSetModel, so Cursor
				// needs no model-specific lifecycle overrides.
				ModelSetter: a.setCursorModel,
				// Native model parameters are separate selectors. Keep the model's supplied display name.
				ModelDecorator:       func(m *agent.ModelInfo, _ json.RawMessage) { decorateCursorModel(m) },
				ModeChannel:          acp.ModeChannelPermissionMode,
				ExtraMethod:          a.handleExtraMethod,
				ControlRequestSpanID: cursorControlRequestSpanID,
				// Cursor's Task tool supplies the prompt. Its local store supplies the
				// report that ACP omits. The tool-call id links both to one child.
				SubagentFromToolCall:       a.spawnObservation,
				SubagentFromToolCallUpdate: a.finishedObservation,
				ClearProviderState: func() {
					a.clearTaskToolCalls()
					transcript.Reset()
				},
			}
		},
		AfterHandshake: func(a *Agent, handshake *acp.SessionResult, opts agent.Options) error {
			return a.ApplyPermissionModeStartup(handshake, opts, ModeAgent, normalizeCursorModelID(opts.Model()))
		},
	})
}

var cursorControlRequestSpanID = acp.ToolCallIDSpanForMethods(
	contracts.CursorMethodAskQuestion,
	contracts.CursorMethodCreatePlan,
)
