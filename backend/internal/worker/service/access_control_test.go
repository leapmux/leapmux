package service

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The following codes mirror the connect/gRPC codes used by sendInvalid /
// sendPermissionDenied / sendNotFoundError (see service.go).
const (
	codeInvalidArgument    = int32(3)
	codeNotFound           = int32(5)
	codePermissionDenied   = int32(7)
	codeFailedPrecondition = int32(9)
	codeAborted            = int32(10)
)

// seedAgent and seedTerminal create minimal DB rows.
func seedAgent(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         agentID,
		WorkingDir: t.TempDir(),
	}))
}

func seedTerminal(t *testing.T, svc *Service, terminalID string) {
	t.Helper()
	require.NoError(t, svc.Queries.UpsertTerminal(context.Background(), db.UpsertTerminalParams{
		ID:         terminalID,
		WorkingDir: t.TempDir(),
		Screen:     []byte{},
	}))
}

// agentHandlerCases lists the agent-ID-scoped handlers.
// Each entry builds the request proto for a given
// agent ID and returns the RPC method name to dispatch.
type agentHandlerCase struct {
	method string
	req    func(agentID string) proto.Message
}

var agentHandlerCases = []agentHandlerCase{
	{leapmuxv1connect.WorkerTabServiceCloseTabProcedure, func(id string) proto.Message {
		return &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(id)}
	}},
	{leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, func(id string) proto.Message {
		return &leapmuxv1.FailoverAgentRequest{AgentId: id, RequestId: "failover", TargetProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.EnqueueAgentInputRequest{
			InputId: newTestAgentInputID(),
			Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, AgentId: id, Text: "hello"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, func(id string) proto.Message {
		return &leapmuxv1.BeginQueuedAgentInputEditRequest{AgentId: id, InputId: "input", ClientId: "client"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.UpdateQueuedAgentInputRequest{AgentId: id, InputId: "input", ClientId: "client"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceCancelQueuedAgentInputEditProcedure, func(id string) proto.Message {
		return &leapmuxv1.CancelQueuedAgentInputEditRequest{AgentId: id, InputId: "input", ClientId: "client"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.DeleteQueuedAgentInputRequest{AgentId: id, InputId: "input"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceMoveQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.MoveQueuedAgentInputRequest{AgentId: id, InputId: "input"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, func(id string) proto.Message {
		return &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: id, Paused: true}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.SteerQueuedAgentInputRequest{AgentId: id, InputId: "input"}
	}},
	{leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: id, InputId: "input"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, func(id string) proto.Message {
		return &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.RetryQueuedAgentInputRequest{AgentId: id, InputId: "input"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure, func(id string) proto.Message {
		return &leapmuxv1.RecoverAgentInputProcessRequest{AgentId: id,
			Recovery: &leapmuxv1.AgentInputProcessRecovery{OutputGeneration: 1, AgentSessionId: "saved-session", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ProcessInstanceId: "process-instance"},
		}
	}},
	{leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, func(id string) proto.Message {
		return &leapmuxv1.SendAgentRawMessageRequest{AgentId: id, Content: "{}"}
	}},
	{leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, func(id string) proto.Message {
		return &leapmuxv1.RenameAgentRequest{AgentId: id, Title: "renamed"}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceListAgentInputQueueProcedure, func(id string) proto.Message {
		return &leapmuxv1.ListAgentInputQueueRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentInputServiceGetQueuedAgentInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.GetQueuedAgentInputRequest{AgentId: id, InputId: "input-1"}
	}},
	{leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, func(id string) proto.Message {
		return &leapmuxv1.UpdateAgentSettingsRequest{AgentId: id, Settings: &leapmuxv1.AgentSettings{Options: map[string]string{"model": "opus"}}}
	}},
	{leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure, func(id string) proto.Message {
		return &leapmuxv1.RecordControlResponseRequest{AgentId: id, RequestId: "request", ClaimToken: "claim"}
	}},
	{leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure, func(id string) proto.Message {
		return &leapmuxv1.ListControlRequestsRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure, func(id string) proto.Message {
		return &leapmuxv1.AnswerControlRequest{AgentId: id, RequestId: "request", ClaimToken: "claim"}
	}},
	{leapmuxv1connect.WorkerAgentServiceAnswerControlGroupProcedure, func(id string) proto.Message {
		return &leapmuxv1.AnswerControlGroupRequest{AgentId: id, Items: []*leapmuxv1.AnswerControlGroupItem{{RequestId: "request", ClaimToken: "claim"}}}
	}},
	{leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, func(id string) proto.Message {
		return &leapmuxv1.UpdateAgentGoalRequest{
			AgentId:   id,
			Action:    leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_CLEAR,
			Objective: "",
		}
	}},
	{leapmuxv1connect.WorkerAgentServiceApproveAutoReviewDenialProcedure, func(id string) proto.Message {
		return &leapmuxv1.ApproveAutoReviewDenialRequest{AgentId: id, MessageId: "message-1", ReviewId: "review-1"}
	}},
	{leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, func(id string) proto.Message {
		return &leapmuxv1.RetryAgentTurnRequest{AgentId: id, TurnId: "turn-1", Model: "gpt-6-luna"}
	}},
	{leapmuxv1connect.WorkerAgentServiceRespondAgentStartupPromptProcedure, func(id string) proto.Message {
		return &leapmuxv1.RespondAgentStartupPromptRequest{AgentId: id, PromptId: "prompt-1", Proceed: true}
	}},
	{leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, func(id string) proto.Message {
		return &leapmuxv1.ListAgentMessagesRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure, func(id string) proto.Message {
		return &leapmuxv1.GetAgentMessagesRequest{AgentId: id, Lookups: []*leapmuxv1.AgentMessageLookup{{Seq: 1}}}
	}},
	{leapmuxv1connect.WorkerAgentServiceReconcileAgentMessagesProcedure, func(id string) proto.Message {
		return &leapmuxv1.ReconcileAgentMessagesRequest{AgentId: id, Retained: []*leapmuxv1.RetainedMessageRevision{{Seq: 1}}}
	}},
	{leapmuxv1connect.WorkerAgentServiceGetAgentSpanMessagesProcedure, func(id string) proto.Message {
		return &leapmuxv1.GetAgentSpanMessagesRequest{AgentId: id, SpanId: "call"}
	}},
	{leapmuxv1connect.WorkerAgentServiceListLandmarksProcedure, func(id string) proto.Message {
		return &leapmuxv1.ListLandmarksRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentServiceGetAgentReadPositionProcedure, func(id string) proto.Message {
		return &leapmuxv1.GetAgentReadPositionRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure, func(id string) proto.Message {
		return &leapmuxv1.AdvanceAgentReadPositionRequest{AgentId: id, Seq: 1}
	}},
	{leapmuxv1connect.WorkerAgentServiceGetAgentSessionInfoProcedure, func(id string) proto.Message {
		return &leapmuxv1.GetAgentSessionInfoRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentServiceGetAgentSnapshotProcedure, func(id string) proto.Message {
		return &leapmuxv1.GetAgentSnapshotRequest{AgentId: id}
	}},
	{leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, func(id string) proto.Message { return &leapmuxv1.RestartAgentRequest{AgentId: id} }},
	{leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, func(id string) proto.Message { return &leapmuxv1.InspectAgentRestartRequest{AgentId: id} }},
	// InterruptAgent is agent-ID-scoped via registerAgentGuardedByID.
	{leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, func(id string) proto.Message {
		return &leapmuxv1.InterruptAgentRequest{AgentId: id}
	}},
}

// terminalHandlerCases lists the terminal-ID-scoped handlers.
type terminalHandlerCase struct {
	method string
	req    func(terminalID string) proto.Message
}

var terminalHandlerCases = []terminalHandlerCase{
	{leapmuxv1connect.WorkerTabServiceCloseTabProcedure, func(id string) proto.Message {
		return &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent(id)}
	}},
	{leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, func(id string) proto.Message {
		return &leapmuxv1.RestartTerminalRequest{TerminalId: id, Cols: 80, Rows: 25}
	}},
	{leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, func(id string) proto.Message {
		return &leapmuxv1.SendInputRequest{TerminalId: id, Data: []byte("x")}
	}},
	{leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, func(id string) proto.Message {
		return &leapmuxv1.ResizeTerminalRequest{TerminalId: id, Cols: 80, Rows: 25}
	}},
	{leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, func(id string) proto.Message {
		return &leapmuxv1.RenameTerminalRequest{TerminalId: id, Title: "renamed"}
	}},
}

// useridFromTest mints a UserID for tests; empty input yields the zero value
// (matching userid.New's fail-closed mint).
func useridFromTest(s string) userid.UserID {
	u, _ := userid.New(s)
	return u
}

// configureFailoverAccessTest lets a request reach its access rule and fails
// the test if a refused request contacts the Hub.
func configureFailoverAccessTest(t *testing.T, svc *Service) {
	t.Helper()
	svc.HubAuthorityID = "access-control-hub"
	svc.ReplacePublishedTab = func(context.Context, *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
		t.Error("a refused failover tried to replace a published tab")
		return nil, errors.New("unexpected tab replacement")
	}
	svc.ListOwnedTabs = func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		t.Error("a refused failover tried to read the Hub inventory")
		return nil, errors.New("unexpected inventory read")
	}
}

// TestAccessControl_AgentHandlers_NotFound verifies that agent-ID-scoped
// handlers return NOT_FOUND when the agent does not exist.
func TestAccessControl_AgentHandlers_NotFound(t *testing.T) {
	t.Parallel()

	for _, tc := range agentHandlerCases {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)

			if tc.method == leapmuxv1connect.WorkerTabServiceCloseTabProcedure {
				response := closeTabAndWait(t, svc, d, tc.req("agent-missing").(*leapmuxv1.CloseTabRequest))
				assert.Equal(t, teardownPending, response.GetTeardownState())
				return
			}

			if tc.method == leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure {
				configureFailoverAccessTest(t, svc)
			}
			dispatch(d, tc.method, tc.req("agent-missing"), w)

			require.Len(t, w.errors, 1, "%s: expected one error", tc.method)
			assert.Equal(t, codeNotFound, w.errors[0].code, "%s: expected NOT_FOUND", tc.method)
			assert.Empty(t, w.responses)
		})
	}
}

// TestAccessControl_AgentHandlers_EmptyID verifies INVALID_ARGUMENT when the
// agent_id is not provided.
func TestAccessControl_AgentHandlers_EmptyID(t *testing.T) {
	t.Parallel()

	for _, tc := range agentHandlerCases {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			_, d, w := setupTestService(t)

			dispatch(d, tc.method, tc.req(""), w)

			require.Len(t, w.errors, 1, "%s: expected one error", tc.method)
			assert.Equal(t, codeInvalidArgument, w.errors[0].code, "%s: expected INVALID_ARGUMENT", tc.method)
		})
	}
}

func TestAccessControl_TerminalHandlers_NotFound(t *testing.T) {
	t.Parallel()

	for _, tc := range terminalHandlerCases {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)

			if tc.method == leapmuxv1connect.WorkerTabServiceCloseTabProcedure {
				response := closeTabAndWait(t, svc, d, tc.req("term-missing").(*leapmuxv1.CloseTabRequest))
				assert.Equal(t, teardownPending, response.GetTeardownState())
				return
			}

			dispatch(d, tc.method, tc.req("term-missing"), w)

			require.Len(t, w.errors, 1, "%s: expected one error", tc.method)
			assert.Equal(t, codeNotFound, w.errors[0].code, "%s: expected NOT_FOUND", tc.method)
			assert.Empty(t, w.responses)
		})
	}
}

func TestAccessControl_TerminalHandlers_EmptyID(t *testing.T) {
	t.Parallel()

	for _, tc := range terminalHandlerCases {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			_, d, w := setupTestService(t)

			dispatch(d, tc.method, tc.req(""), w)

			require.Len(t, w.errors, 1, "%s: expected one error", tc.method)
			assert.Equal(t, codeInvalidArgument, w.errors[0].code, "%s: expected INVALID_ARGUMENT", tc.method)
		})
	}
}

// Happy-path smoke tests — dispatching against an accessible resource should
// not produce an access-control error. We pick representative handlers that
// cover both the simple "look up row" path (RenameAgent, RenameTerminal)
// and the "use returned row" path that exercises the second return value
// (ListAgentMessages).

func TestAccessControl_AgentHandlers_HappyPath(t *testing.T) {
	t.Parallel()

	t.Run("RenameAgent", func(t *testing.T) {
		svc, d, w := setupTestService(t)
		seedAgent(t, svc, "agent-1")

		dispatch(d, leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{
			AgentId: "agent-1",
			Title:   "Renamed",
		}, w)

		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
	})

	t.Run("ListAgentMessages", func(t *testing.T) {
		svc, d, w := setupTestService(t)
		seedAgent(t, svc, "agent-1")

		dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{AgentId: "agent-1"}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
	})
}

func TestAccessControl_TerminalHandlers_HappyPath(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	seedTerminal(t, svc, "term-1")

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{
		TerminalId: "term-1",
		Title:      "New Title",
	}, w)

	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
}

// ownerGuardedProbe describes one non-owner denial probe for a method the
// registrar wires behind the owner gate. Completeness is enforced by
// TestAccessControl_OwnerGuardedProbesAreComplete against registerAllWithGuards.
//
// The gate replaced here was the per-workspace one. It is gone because there is
// nothing left for it to narrow: a Worker is registered by exactly one user and
// stores no workspace id, so "the caller owns this Worker" and "the caller owns
// every row it holds" are the same statement. What still has to be proved, and
// is proved below, is that EVERY method is behind that one gate -- an unguarded
// handler would parse and act on a stranger's request.
type ownerGuardedProbe struct {
	name   string
	method string
	req    func() proto.Message
}

// ownerGuardedProbes covers every guardOwnerOnly method that takes a typed request
// with at least one non-owner denial. Derived entries reuse agentHandlerCases /
// terminalHandlerCases; the residue is hand-written.
var ownerGuardedProbes = func() []ownerGuardedProbe {
	var probes []ownerGuardedProbe
	probes = append(probes, developmentProbes...)
	for _, tc := range setupProcedureRequests() {
		probes = append(probes, ownerGuardedProbe{tc.method, tc.method, func() proto.Message { return tc.request }})
	}
	for _, tc := range agentHandlerCases {
		probes = append(probes, ownerGuardedProbe{
			name:   tc.method,
			method: tc.method,
			req:    func() proto.Message { return tc.req("agent-1") },
		})
	}
	for _, tc := range terminalHandlerCases {
		probes = append(probes, ownerGuardedProbe{
			name:   tc.method,
			method: tc.method,
			req:    func() proto.Message { return tc.req("term-1") },
		})
	}
	probes = append(probes,
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceGetWorkerDigestProcedure, leapmuxv1connect.WorkerPrivateServiceGetWorkerDigestProcedure, func() proto.Message {
			return &leapmuxv1.GetWorkerDigestRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure, leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure, func() proto.Message {
			return &leapmuxv1.AskSideChatRequest{ChatId: "chat-1", TurnId: "turn-1", AgentId: "agent-1", Question: "What is the current task?"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceWatchSideChatProcedure, leapmuxv1connect.WorkerAgentServiceWatchSideChatProcedure, func() proto.Message {
			return &leapmuxv1.WatchSideChatRequest{ChatId: "chat-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceListSideChatsProcedure, leapmuxv1connect.WorkerAgentServiceListSideChatsProcedure, func() proto.Message {
			return &leapmuxv1.ListSideChatsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceListSideChatStepsProcedure, leapmuxv1connect.WorkerAgentServiceListSideChatStepsProcedure, func() proto.Message {
			return &leapmuxv1.ListSideChatStepsRequest{ChatId: "chat-1", TurnId: "turn-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceStopSideChatProcedure, leapmuxv1connect.WorkerAgentServiceStopSideChatProcedure, func() proto.Message {
			return &leapmuxv1.StopSideChatRequest{ChatId: "chat-1", TurnId: "turn-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceDeleteSideChatProcedure, leapmuxv1connect.WorkerAgentServiceDeleteSideChatProcedure, func() proto.Message {
			return &leapmuxv1.DeleteSideChatRequest{ChatId: "chat-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, func() proto.Message {
			return &leapmuxv1.PublishArtifactRequest{RequestId: "unauthorized", Source: []byte("source")}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure, leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure, func() proto.Message {
			return &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_CancelTransferId{CancelTransferId: "transfer-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure, leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure, func() proto.Message {
			return &leapmuxv1.PublishArtifactGroupRequest{Input: &leapmuxv1.PublishArtifactGroupRequest_Batch{
				Batch: &leapmuxv1.ArtifactGroupBatch{RequestId: "unauthorized", Title: "Group", AllowEmpty: true},
			}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, func() proto.Message {
			return &leapmuxv1.GetArtifactGroupTreeRequest{Address: &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: "group-1"}, Source: artifactGroupLibrarySource()}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure, leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure, func() proto.Message {
			return &leapmuxv1.GetArtifactGroupArchiveRequest{Address: &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: "group-1"}, Source: artifactGroupLibrarySource()}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, func() proto.Message {
			return &leapmuxv1.UpdateArtifactGroupRequest{GroupId: "group-1", Title: new("Renamed")}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, func() proto.Message {
			return &leapmuxv1.HideArtifactGroupRequest{GroupId: "group-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, func() proto.Message {
			return &leapmuxv1.UnhideArtifactGroupRequest{GroupId: "group-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure, func() proto.Message {
			return &leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_Batch{
				Batch: &leapmuxv1.ArtifactDiscoveryBatch{MessageId: "message-1"},
			}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure, leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure, func() proto.Message {
			return &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_CancelTransferId{CancelTransferId: "transfer-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, func() proto.Message {
			return &leapmuxv1.GetArtifactRequest{Address: &leapmuxv1.ArtifactAddress{Ref: &leapmuxv1.ArtifactRef{ArtifactId: "artifact-1", RevisionId: "rev-1"}}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, func() proto.Message {
			return &leapmuxv1.ListArtifactRevisionsRequest{Address: &leapmuxv1.ArtifactAddress{Ref: &leapmuxv1.ArtifactRef{ArtifactId: "artifact-1", RevisionId: "rev-1"}}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, func() proto.Message {
			return &leapmuxv1.LinkArtifactRevisionRequest{CandidateMessageId: "message-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceListMessageArtifactsProcedure, leapmuxv1connect.WorkerArtifactServiceListMessageArtifactsProcedure, func() proto.Message {
			return &leapmuxv1.ListMessageArtifactsRequest{MessageIds: []string{"message-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, func() proto.Message {
			return &leapmuxv1.ListArtifactsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure, func() proto.Message {
			return &leapmuxv1.HideArtifactRequest{ArtifactId: "artifact-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure, func() proto.Message {
			return &leapmuxv1.UnhideArtifactRequest{ArtifactId: "artifact-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure, func() proto.Message {
			return &leapmuxv1.UpdateArtifactTabRevisionRequest{
				TabId: "tab-1",
				Address: &leapmuxv1.ArtifactAddress{
					Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "artifact-1", RevisionId: "rev-2"},
					Source: artifactLibrarySource(),
				},
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentInputServiceListAgentInputRecoveriesProcedure, leapmuxv1connect.WorkerAgentInputServiceListAgentInputRecoveriesProcedure, func() proto.Message {
			return &leapmuxv1.ListAgentInputRecoveriesRequest{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, func() proto.Message {
			return &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: "/tmp"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceListAgentCommandsProcedure, leapmuxv1connect.WorkerAgentServiceListAgentCommandsProcedure, func() proto.Message {
			return &leapmuxv1.ListAgentCommandsRequest{Target: &leapmuxv1.ListAgentCommandsRequest_AgentId{AgentId: "agent-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, func() proto.Message {
			return &leapmuxv1.OpenTerminalRequest{WorkingDir: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, func() proto.Message {
			return &leapmuxv1.WatchWorkerPrivateEventsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceSetQuakePanelProcedure, leapmuxv1connect.WorkerPrivateServiceSetQuakePanelProcedure, func() proto.Message {
			return &leapmuxv1.SetQuakePanelRequest{
				WorkingDir: "/tmp",
				Action:     leapmuxv1.QuakePanelAction_QUAKE_PANEL_ACTION_TOGGLE,
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceNotifyProcedure, leapmuxv1connect.WorkerPrivateServiceNotifyProcedure, func() proto.Message {
			return &leapmuxv1.NotifyRequest{Title: "Build finished", Body: "All tests passed"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListNotificationsProcedure, leapmuxv1connect.WorkerPrivateServiceListNotificationsProcedure, func() proto.Message {
			return &leapmuxv1.ListNotificationsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceClearNotificationProcedure, leapmuxv1connect.WorkerPrivateServiceClearNotificationProcedure, func() proto.Message {
			return &leapmuxv1.ClearNotificationRequest{Id: "notification"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure, leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure, func() proto.Message {
			return &leapmuxv1.RevealTabRequest{TabId: "agent-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceSetTabStatusProcedure, leapmuxv1connect.WorkerPrivateServiceSetTabStatusProcedure, func() proto.Message {
			return &leapmuxv1.SetTabStatusRequest{TabId: "agent-1", Status: &leapmuxv1.TabStatus{Text: "Running the tests"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListTabStatusesProcedure, leapmuxv1connect.WorkerPrivateServiceListTabStatusesProcedure, func() proto.Message {
			return &leapmuxv1.ListTabStatusesRequest{TabId: "agent-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceCloseTabTunnelSessionProcedure, leapmuxv1connect.WorkerPrivateServiceCloseTabTunnelSessionProcedure, func() proto.Message {
			return &leapmuxv1.CloseTabTunnelSessionRequest{SessionId: "session-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, func() proto.Message {
			return &leapmuxv1.AckTabAttentionRequest{Tab: agentTabIdent("agent-1"), ThroughSeq: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure, leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure, func() proto.Message {
			return &leapmuxv1.ListTabAttentionRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure, func() proto.Message {
			return &leapmuxv1.QueryUsageOverviewRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure, func() proto.Message {
			return &leapmuxv1.QueryUsageSessionsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionTurnsProcedure, leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionTurnsProcedure, func() proto.Message {
			return &leapmuxv1.QueryUsageSessionTurnsRequest{
				AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				AgentSessionId: "sess-1",
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListUsageQuotasProcedure, leapmuxv1connect.WorkerPrivateServiceListUsageQuotasProcedure, func() proto.Message {
			return &leapmuxv1.ListUsageQuotasRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure, leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure, func() proto.Message {
			return &leapmuxv1.RefreshUsageQuotasRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListUsagePriceOverridesProcedure, leapmuxv1connect.WorkerPrivateServiceListUsagePriceOverridesProcedure, func() proto.Message {
			return &leapmuxv1.ListUsagePriceOverridesRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure, leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure, func() proto.Message {
			return &leapmuxv1.SetUsagePriceOverrideRequest{
				Override: &leapmuxv1.UsagePriceOverride{ModelPattern: "my-model", InputUsdPerMtokMicros: 1_000_000},
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceGetUsageConfigProcedure, leapmuxv1connect.WorkerPrivateServiceGetUsageConfigProcedure, func() proto.Message {
			return &leapmuxv1.GetUsageConfigRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure, leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure, func() proto.Message {
			return &leapmuxv1.UpdateUsageConfigRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, func() proto.Message {
			return &leapmuxv1.GetModelCatalogRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, func() proto.Message {
			return &leapmuxv1.RefreshModelCatalogRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, func() proto.Message {
			return &leapmuxv1.RegisterTabPayloadRequest{Creation: &leapmuxv1.TabCreation{TabId: "tab-1"}, Payload: fileTabPayload("/tmp/x", "")}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, func() proto.Message {
			return &leapmuxv1.CleanupWorkspaceRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTabServiceOpenNativeAgentTabProcedure, leapmuxv1connect.WorkerTabServiceOpenNativeAgentTabProcedure, func() proto.Message {
			return &leapmuxv1.OpenNativeAgentTabRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure, leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure, func() proto.Message {
			return &leapmuxv1.GetAgentLaunchStatusRequest{AttemptedAgentId: "agent"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure, leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure, func() proto.Message {
			return &leapmuxv1.PrepareCheckoutPinRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceResolveSidebarLocationsProcedure, leapmuxv1connect.WorkerPrivateServiceResolveSidebarLocationsProcedure, func() proto.Message {
			return &leapmuxv1.ResolveSidebarLocationsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure, leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure, func() proto.Message {
			return &leapmuxv1.ResolveCheckoutPinsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure, leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure, func() proto.Message {
			return &leapmuxv1.ListScratchFoldersRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure, leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure, func() proto.Message {
			return &leapmuxv1.DeleteScratchFolderRequest{ScratchId: "scratch-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure, func() proto.Message {
			return &leapmuxv1.ListWorkspaceInfoRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, func() proto.Message {
			return &leapmuxv1.ListAutomationsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, func() proto.Message {
			return &leapmuxv1.SetAutomationWebhookSecretRequest{AutomationId: "automation-1", EventId: "event-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceListAutomationWebhookDeliveriesProcedure, leapmuxv1connect.WorkerAutomationServiceListAutomationWebhookDeliveriesProcedure, func() proto.Message {
			return &leapmuxv1.ListAutomationWebhookDeliveriesRequest{AutomationId: "automation-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, func() proto.Message {
			return &leapmuxv1.GetAutomationRequest{AutomationId: "automation"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceListAutomationVersionsProcedure, leapmuxv1connect.WorkerAutomationServiceListAutomationVersionsProcedure, func() proto.Message {
			return &leapmuxv1.ListAutomationVersionsRequest{AutomationId: "automation"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, func() proto.Message {
			return &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure, leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure, func() proto.Message {
			return &leapmuxv1.GetAutomationSettingsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServicePreviewAutomationTimeProcedure, leapmuxv1connect.WorkerAutomationServicePreviewAutomationTimeProcedure, func() proto.Message {
			return &leapmuxv1.PreviewAutomationTimeRequest{Time: &leapmuxv1.AutomationSchedule{Expression: "daily 09:00"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure, leapmuxv1connect.WorkerAutomationServiceSaveAutomationProcedure, func() proto.Message {
			return &leapmuxv1.SaveAutomationRequest{AutomationId: "automation"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, leapmuxv1connect.WorkerAutomationServiceChangeAutomationStateProcedure, func() proto.Message {
			return &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_PAUSE}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure, leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure, func() proto.Message {
			return &leapmuxv1.RunAutomationRequest{AutomationId: "automation", RequestId: "request"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure, leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure, func() proto.Message {
			return &leapmuxv1.StopAutomationRunRequest{RunId: "run"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure, leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure, func() proto.Message {
			return &leapmuxv1.TestAutomationCommandRequest{Command: &leapmuxv1.TestAutomationCommandRequest_Check{Check: &leapmuxv1.AutomationCheck{Command: "exit 0"}}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, leapmuxv1connect.WorkerNotificationChannelServiceGetWebPushVapidKeyProcedure, func() proto.Message {
			return &leapmuxv1.GetWebPushVapidKeyRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, leapmuxv1connect.WorkerNotificationChannelServiceSubscribeWebPushProcedure, func() proto.Message {
			return &leapmuxv1.SubscribeWebPushRequest{Endpoint: "https://push.example.test/sub"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, leapmuxv1connect.WorkerNotificationChannelServiceListWebPushSubscriptionsProcedure, func() proto.Message {
			return &leapmuxv1.ListWebPushSubscriptionsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, leapmuxv1connect.WorkerNotificationChannelServiceDeleteWebPushSubscriptionProcedure, func() proto.Message {
			return &leapmuxv1.DeleteWebPushSubscriptionRequest{SubscriptionId: "sub-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, leapmuxv1connect.WorkerNotificationChannelServiceTestWebPushSubscriptionProcedure, func() proto.Message {
			return &leapmuxv1.TestWebPushSubscriptionRequest{SubscriptionId: "sub-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, leapmuxv1connect.WorkerNotificationChannelServiceListMessagingChannelsProcedure, func() proto.Message {
			return &leapmuxv1.ListMessagingChannelsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, leapmuxv1connect.WorkerNotificationChannelServiceCreateMessagingChannelProcedure, func() proto.Message {
			return &leapmuxv1.CreateMessagingChannelRequest{Kind: leapmuxv1.MessagingChannelKind_MESSAGING_CHANNEL_KIND_TELEGRAM}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, leapmuxv1connect.WorkerNotificationChannelServiceUpdateMessagingChannelProcedure, func() proto.Message {
			return &leapmuxv1.UpdateMessagingChannelRequest{ChannelId: "chan-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, leapmuxv1connect.WorkerNotificationChannelServiceDeleteMessagingChannelProcedure, func() proto.Message {
			return &leapmuxv1.DeleteMessagingChannelRequest{ChannelId: "chan-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure, leapmuxv1connect.WorkerNotificationChannelServiceTestMessagingChannelProcedure, func() proto.Message {
			return &leapmuxv1.TestMessagingChannelRequest{ChannelId: "chan-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure, func() proto.Message {
			return &leapmuxv1.ResolveMessagingActionRequest{Token: "act_12345678_token", ChannelId: "chan-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure, leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure, func() proto.Message {
			return &leapmuxv1.RestoreAutomationRequest{AutomationId: "automation", ExpectedRevision: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, func() proto.Message {
			return &leapmuxv1.RetryAutomationEventRequest{AutomationId: "automation"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, func() proto.Message {
			return &leapmuxv1.SetAutomationNoticeRequest{AutomationId: "automation", Change: &leapmuxv1.SetAutomationNoticeRequest_Dismiss{Dismiss: "news"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure, leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure, func() proto.Message {
			return &leapmuxv1.SetAutomationSettingsRequest{Settings: &leapmuxv1.AutomationSettings{KeepRuns: 1}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, leapmuxv1connect.WorkerMemoryServiceGetMemoryStateProcedure, func() proto.Message {
			return &leapmuxv1.GetMemoryStateRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure, func() proto.Message {
			return &leapmuxv1.ListMemoryRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure, func() proto.Message {
			return &leapmuxv1.GetMemoryEntryRequest{EntryId: "entry-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, leapmuxv1connect.WorkerMemoryServiceListMemoryRequestsProcedure, func() proto.Message {
			return &leapmuxv1.ListMemoryRequestsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure, func() proto.Message {
			return &leapmuxv1.ListMemoryRolesRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticesProcedure, func() proto.Message {
			return &leapmuxv1.ListMemoryNoticesRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, leapmuxv1connect.WorkerMemoryServiceGetMemoryNoticeProcedure, func() proto.Message {
			return &leapmuxv1.GetMemoryNoticeRequest{NoticeId: "settings"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, leapmuxv1connect.WorkerMemoryServiceListMemoryNoticeVersionsProcedure, func() proto.Message {
			return &leapmuxv1.ListMemoryNoticeVersionsRequest{NoticeId: "settings"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, leapmuxv1connect.WorkerMemoryServiceSetMemoryNoticeProcedure, func() proto.Message {
			return &leapmuxv1.SetMemoryNoticeRequest{NoticeId: "settings", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryRoleProcedure, func() proto.Message {
			return &leapmuxv1.RestoreMemoryRoleRequest{RoleId: "role-1", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, leapmuxv1connect.WorkerMemoryServiceRestoreMemoryNoticeTargetProcedure, func() proto.Message {
			return &leapmuxv1.RestoreMemoryNoticeTargetRequest{NoticeId: "settings", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, leapmuxv1connect.WorkerMemoryServiceExportMemoryProcedure, func() proto.Message {
			return &leapmuxv1.ExportMemoryRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure, leapmuxv1connect.WorkerMemoryServiceGetMemoryIncorporationPromptProcedure, func() proto.Message {
			return &leapmuxv1.GetMemoryIncorporationPromptRequest{WorkingDir: "/"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, leapmuxv1connect.WorkerMemoryServiceChangeMemoryEntriesProcedure, func() proto.Message {
			return &leapmuxv1.ChangeMemoryEntriesRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, leapmuxv1connect.WorkerMemoryServiceSetMemoryInstructionsProcedure, func() proto.Message {
			return &leapmuxv1.SetMemoryInstructionsRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure, leapmuxv1connect.WorkerMemoryServiceMarkMemorySeenProcedure, func() proto.Message {
			return &leapmuxv1.MarkMemorySeenRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, leapmuxv1connect.WorkerMemoryServiceSetMemorySettingsProcedure, func() proto.Message {
			return &leapmuxv1.SetMemorySettingsRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, leapmuxv1connect.WorkerMemoryServiceDecideMemoryRequestProcedure, func() proto.Message {
			return &leapmuxv1.DecideMemoryRequestRequest{RequestId: "request-1", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure, leapmuxv1connect.WorkerMemoryServiceSnoozeMemoryRequestProcedure, func() proto.Message {
			return &leapmuxv1.SnoozeMemoryRequestRequest{RequestId: "request-1", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, leapmuxv1connect.WorkerMemoryServiceLinkMemoryRepositoriesProcedure, func() proto.Message {
			return &leapmuxv1.LinkMemoryRepositoriesRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure, leapmuxv1connect.WorkerMemoryServiceUnlinkMemoryRepositoryProcedure, func() proto.Message {
			return &leapmuxv1.UnlinkMemoryRepositoryRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, leapmuxv1connect.WorkerMemoryServiceSaveMemoryRoleProcedure, func() proto.Message {
			return &leapmuxv1.SaveMemoryRoleRequest{RoleId: "role-1", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, leapmuxv1connect.WorkerMemoryServiceDeleteMemoryRoleProcedure, func() proto.Message {
			return &leapmuxv1.DeleteMemoryRoleRequest{RoleId: "role-1", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, leapmuxv1connect.WorkerMemoryServiceListMemoryProgramsProcedure, func() proto.Message {
			return &leapmuxv1.ListMemoryProgramsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure, leapmuxv1connect.WorkerMemoryServiceListImportableMemoriesProcedure, func() proto.Message {
			return &leapmuxv1.ListImportableMemoriesRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, leapmuxv1connect.WorkerMemoryServiceImportMemoriesProcedure, func() proto.Message {
			return &leapmuxv1.ImportMemoriesRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure, leapmuxv1connect.WorkerMemoryServiceNextMemoryTidyPageProcedure, func() proto.Message {
			return &leapmuxv1.NextMemoryTidyPageRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure, leapmuxv1connect.WorkerMemoryServiceCheckMemoryEntryProcedure, func() proto.Message {
			return &leapmuxv1.CheckMemoryEntryRequest{EntryId: "entry-1", Look: &leapmuxv1.CheckMemoryEntryRequest_Path{Path: "README.md"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure, leapmuxv1connect.WorkerMemoryServiceGetMemoryTidyStatusProcedure, func() proto.Message {
			return &leapmuxv1.GetMemoryTidyStatusRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure, leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure, func() proto.Message {
			return &leapmuxv1.SetWorkspaceTitleRequest{WorkspaceId: "workspace-1", Title: "Title", ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure, func() proto.Message {
			return &leapmuxv1.SetLaunchDefaultsRequest{ChangeId: "change-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure, func() proto.Message {
			return &leapmuxv1.GetAccountStoreRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure, func() proto.Message {
			return &leapmuxv1.GetTabPayloadRequest{TabId: "tab-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTabServiceCloseTabProcedure, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, func() proto.Message {
			return &leapmuxv1.CloseTabRequest{Tab: fileTabIdent("tab-1")}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, func() proto.Message {
			return &leapmuxv1.ListAgentsRequest{TabIds: []string{"agent-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceInspectAgentActivityProcedure, leapmuxv1connect.WorkerAgentServiceInspectAgentActivityProcedure, func() proto.Message {
			return &leapmuxv1.InspectAgentActivityRequest{TabIds: []string{"agent-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, func() proto.Message {
			return &leapmuxv1.ListTerminalsRequest{TabIds: []string{"term-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, func() proto.Message {
			return &leapmuxv1.WatchEventsRequest{
				Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1"}},
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerWatchServiceWatchSemanticEventsProcedure, leapmuxv1connect.WorkerWatchServiceWatchSemanticEventsProcedure, func() proto.Message {
			return &leapmuxv1.WatchSemanticEventsRequest{Tab: terminalTabIdent("term-1")}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerWatchServiceWatchWorkerSemanticEventsProcedure, leapmuxv1connect.WorkerWatchServiceWatchWorkerSemanticEventsProcedure, func() proto.Message {
			return &leapmuxv1.WatchWorkerSemanticEventsRequest{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceListAgentSessionsProcedure, leapmuxv1connect.WorkerAgentServiceListAgentSessionsProcedure, func() proto.Message {
			return &leapmuxv1.ListAgentSessionsRequest{
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				WorkingDir:    "/tmp",
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure, func() proto.Message {
			return &leapmuxv1.SearchAgentMessagesRequest{Query: "hello"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, func() proto.Message {
			return &leapmuxv1.SearchTranscriptsRequest{Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, func() proto.Message {
			return &leapmuxv1.SearchCodeRequest{Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure, leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure, func() proto.Message {
			return &leapmuxv1.SearchArtifactsRequest{Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure, leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure, func() proto.Message {
			return &leapmuxv1.SearchMemoryRequest{Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure, func() proto.Message {
			return &leapmuxv1.SearchReviewsRequest{Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, leapmuxv1connect.WorkerSearchServiceSearchAutomationsProcedure, func() proto.Message {
			return &leapmuxv1.SearchAutomationsRequest{Common: &leapmuxv1.SearchCommonQuery{RawQuery: "hello"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure, leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure, func() proto.Message {
			return &leapmuxv1.GetSearchIndexStatusRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, func() proto.Message {
			return &leapmuxv1.ManageSearchIndexRequest{Action: leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD}
		}},

		// The machine-scoped families. Their reach is the whole filesystem
		// rather than one tab, so the populated request is where the denial
		// matters most: every one of these carries an absolute path, a target
		// address or a connection id that the handler must never read from a
		// stranger. TestMachineScopedFamiliesAreOwnerOnly dispatches them with
		// an EMPTY payload, which proves the gate refuses SOMETHING; these
		// prove it refuses a request that would otherwise have work to do.
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceResolveCheckoutRootsProcedure, leapmuxv1connect.WorkerGitServiceResolveCheckoutRootsProcedure, func() proto.Message { return &leapmuxv1.ResolveCheckoutRootsRequest{WorkingDirs: []string{"/tmp"}} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, func() proto.Message {
			return &leapmuxv1.GetGitInfoRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure, leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure, func() proto.Message {
			return &leapmuxv1.GetGitWorkingTreeStateRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, func() proto.Message {
			return &leapmuxv1.GetGitFileStatusRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceListGitBranchesProcedure, leapmuxv1connect.WorkerGitServiceListGitBranchesProcedure, func() proto.Message {
			return &leapmuxv1.ListGitBranchesRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceListGitWorktreesProcedure, leapmuxv1connect.WorkerGitServiceListGitWorktreesProcedure, func() proto.Message {
			return &leapmuxv1.ListGitWorktreesRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, func() proto.Message {
			return &leapmuxv1.GetGitWorktreeRequest{Target: &leapmuxv1.GetGitWorktreeRequest_Self{Self: true}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, func() proto.Message {
			return &leapmuxv1.GetGitFileMetadataRequest{Path: "/tmp/x"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, func() proto.Message {
			return &leapmuxv1.ReadGitFileRequest{Path: "/tmp/x", Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceCheckoutBranchProcedure, leapmuxv1connect.WorkerGitServiceCheckoutBranchProcedure, func() proto.Message {
			return &leapmuxv1.CheckoutBranchRequest{Path: "/tmp", Branch: "main"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceCreateBranchProcedure, leapmuxv1connect.WorkerGitServiceCreateBranchProcedure, func() proto.Message {
			return &leapmuxv1.CreateBranchRequest{Path: "/tmp", NewBranch: "feature", BaseBranch: "main"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, func() proto.Message {
			return &leapmuxv1.DeleteBranchRequest{Path: "/tmp", BranchToDelete: "feature", SwitchToBranch: "main"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure, leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure, func() proto.Message {
			return &leapmuxv1.GetBranchDeletionStatusRequest{OperationId: "review"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure, leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure, func() proto.Message {
			return &leapmuxv1.PrepareReviewedPushRequest{WorkingDir: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServicePushBranchProcedure, leapmuxv1connect.WorkerGitServicePushBranchProcedure, func() proto.Message {
			return &leapmuxv1.PushBranchRequest{WorkingDir: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceInspectBranchChangeProcedure, leapmuxv1connect.WorkerGitServiceInspectBranchChangeProcedure, func() proto.Message {
			return &leapmuxv1.InspectBranchChangeRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, func() proto.Message {
			return &leapmuxv1.InspectBranchDeletionRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, func() proto.Message {
			return &leapmuxv1.InspectWorktreeRemovalRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, func() proto.Message {
			return &leapmuxv1.InspectLastTabCloseRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, func() proto.Message {
			return &leapmuxv1.InspectTabsCloseRequest{Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure, func() proto.Message {
			return &leapmuxv1.ListGitBranchChangesRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure, func() proto.Message {
			return &leapmuxv1.ListReviewMarksRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure, func() proto.Message {
			return &leapmuxv1.MarkFileReviewedRequest{Path: "/tmp/file", Reviewed: true}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure, func() proto.Message {
			return &leapmuxv1.ListReviewDraftCommentsRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure, func() proto.Message {
			return &leapmuxv1.GetReviewDraftAttachmentRequest{CommentId: "draft-1", AttachmentId: "att-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure, func() proto.Message {
			return &leapmuxv1.SaveReviewDraftCommentRequest{Path: "/tmp", Comment: &leapmuxv1.ReviewDraftComment{
				Anchor: &leapmuxv1.ReviewCommentAnchor{
					Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{
						FileDiff: &leapmuxv1.FileDiffAnchor{
							FilePath:     "file",
							Side:         leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW,
							NewStartLine: 1,
							NewEndLine:   1,
						},
					},
				},
				Body: "comment",
			}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure, func() proto.Message {
			return &leapmuxv1.ClaimReviewDraftCommentsRequest{Path: "/tmp", Ids: []string{"draft-1"}, AgentId: "agent-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure, leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure, func() proto.Message {
			return &leapmuxv1.ReleaseReviewDraftCommentsRequest{ClaimId: "claim-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure, func() proto.Message {
			return &leapmuxv1.DeleteReviewDraftCommentsRequest{Ids: []string{"draft-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, func() proto.Message {
			return &leapmuxv1.SnoozeTabAttentionRequest{
				Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}, ThroughSeq: 1, SnoozedUntilMs: 1,
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitDiffProcedure, leapmuxv1connect.WorkerGitServiceGetGitDiffProcedure, func() proto.Message {
			return &leapmuxv1.GetGitDiffRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGetGitLogProcedure, leapmuxv1connect.WorkerGitServiceGetGitLogProcedure, func() proto.Message {
			return &leapmuxv1.GetGitLogRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceGitCommitProcedure, leapmuxv1connect.WorkerGitServiceGitCommitProcedure, func() proto.Message {
			return &leapmuxv1.GitCommitRequest{Path: "/tmp", Message: "test"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, func() proto.Message {
			return &leapmuxv1.CreateGitWorktreeRequest{Path: "/tmp", Branch: "feature"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, func() proto.Message {
			return &leapmuxv1.RemoveGitWorktreeRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, func() proto.Message {
			return &leapmuxv1.RemoveReviewedWorktreeRequest{Path: "/tmp"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceListDirectoryProcedure, leapmuxv1connect.WorkerFileServiceListDirectoryProcedure, func() proto.Message {
			return &leapmuxv1.ListDirectoryRequest{Path: "/tmp", MaxDepth: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceListFilesystemRootsProcedure, leapmuxv1connect.WorkerFileServiceListFilesystemRootsProcedure, func() proto.Message {
			return &leapmuxv1.ListFilesystemRootsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceReadFileProcedure, leapmuxv1connect.WorkerFileServiceReadFileProcedure, func() proto.Message {
			return &leapmuxv1.ReadFileRequest{Path: "/tmp/x", Limit: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceStatFileProcedure, leapmuxv1connect.WorkerFileServiceStatFileProcedure, func() proto.Message {
			return &leapmuxv1.StatFileRequest{Path: "/tmp/x"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, leapmuxv1connect.WorkerFileServiceSearchFilesProcedure, func() proto.Message {
			return &leapmuxv1.SearchFilesRequest{Path: "/tmp", Pattern: "hello"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, func() proto.Message {
			return &leapmuxv1.GlobFilesRequest{Path: "/tmp", Pattern: "*.go"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerFileServiceFindFilesProcedure, leapmuxv1connect.WorkerFileServiceFindFilesProcedure, func() proto.Message {
			return &leapmuxv1.FindFilesRequest{RootPath: "/tmp", Query: "main"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure, leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure, func() proto.Message {
			return &leapmuxv1.InspectTerminalProcessesRequest{TerminalIds: []string{"term-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, func() proto.Message {
			return &leapmuxv1.ListAvailableShellsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure, func() proto.Message {
			return &leapmuxv1.ListAvailableProvidersRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure, leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure, func() proto.Message {
			return &leapmuxv1.RefreshProviderOptionCatalogRequest{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure, leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure, func() proto.Message {
			return &leapmuxv1.DiagnoseAgentProviderRequest{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, func() proto.Message {
			return &leapmuxv1.GetWorkerSystemInfoRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, func() proto.Message {
			return &leapmuxv1.GetBrowserAvailabilityRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceGetWorkerSkillsProcedure, leapmuxv1connect.WorkerSystemServiceGetWorkerSkillsProcedure, func() proto.Message {
			return &leapmuxv1.GetWorkerSkillsRequest{Targets: []string{"agents"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, leapmuxv1connect.WorkerSystemServiceDiffWorkerSkillsProcedure, func() proto.Message {
			return &leapmuxv1.DiffWorkerSkillsRequest{Targets: []string{"agents"}, SkillNames: []string{"leapmux"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure, func() proto.Message {
			return &leapmuxv1.UpdateWorkerSkillsRequest{SyncNow: true}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure, leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure, func() proto.Message { return &leapmuxv1.ReviewHermesGatewayRestartRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceReviewWorkerLifecycleProcedure, leapmuxv1connect.WorkerSystemServiceReviewWorkerLifecycleProcedure, func() proto.Message { return &leapmuxv1.ReviewWorkerLifecycleRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceApplyWorkerLifecycleProcedure, leapmuxv1connect.WorkerSystemServiceApplyWorkerLifecycleProcedure, func() proto.Message { return &leapmuxv1.ApplyWorkerLifecycleRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceStageSshWorkerRefreshProcedure, leapmuxv1connect.WorkerSystemServiceStageSshWorkerRefreshProcedure, func() proto.Message { return &leapmuxv1.StageSshWorkerRefreshRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, leapmuxv1connect.WorkerSystemServiceDiscardSshWorkerRefreshProcedure, func() proto.Message { return &leapmuxv1.DiscardSshWorkerRefreshRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceApplySshWorkerLifecycleProcedure, leapmuxv1connect.WorkerSystemServiceApplySshWorkerLifecycleProcedure, func() proto.Message { return &leapmuxv1.ApplySshWorkerLifecycleRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure, leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure, func() proto.Message { return &leapmuxv1.RestartHermesGatewayRequest{} }},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, func() proto.Message {
			return &leapmuxv1.RenameWorkerRequest{Name: "GPU Box"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, func() proto.Message {
			return &leapmuxv1.UpdateWorkerAppearanceRequest{Icon: "lucide:rocket", Color: leapmuxv1.WorkerColor_WORKER_COLOR_BLUE}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure, leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure, func() proto.Message {
			return &leapmuxv1.OpenTunnelConnRequest{
				ConnId: "conn-1", TargetAddr: "127.0.0.1", TargetPort: 9,
			}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTunnelServiceSendTunnelDataProcedure, leapmuxv1connect.WorkerTunnelServiceSendTunnelDataProcedure, func() proto.Message {
			return &leapmuxv1.SendTunnelDataRequest{ConnId: "conn-1", Data: []byte("x"), Seq: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure, leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure, func() proto.Message {
			return &leapmuxv1.CloseTunnelConnRequest{ConnId: "conn-1", Seq: 2}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerTunnelServiceGrantTunnelReadCreditProcedure, leapmuxv1connect.WorkerTunnelServiceGrantTunnelReadCreditProcedure, func() proto.Message {
			return &leapmuxv1.GrantTunnelReadCreditRequest{ConnId: "conn-1", Credit: 4}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, func() proto.Message {
			return &leapmuxv1.WatchBrowserRequest{TabId: "browser-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, func() proto.Message {
			return &leapmuxv1.ListBrowserProfilesRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure, leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure, func() proto.Message {
			return &leapmuxv1.CreateBrowserProfileRequest{Name: "Profile"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure, leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure, func() proto.Message {
			return &leapmuxv1.UpdateBrowserProfileRequest{ProfileId: "profile-1", Name: "Renamed"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure, leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure, func() proto.Message {
			return &leapmuxv1.DeleteBrowserProfileRequest{ProfileId: "profile-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, func() proto.Message {
			return &leapmuxv1.SendBrowserInputRequest{TabId: "browser-1", ViewerId: "viewer-1", Seq: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, func() proto.Message {
			return &leapmuxv1.SetBrowserControlRequest{TabId: "browser-1", Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, func() proto.Message {
			return &leapmuxv1.BindBrowserTabRequest{TabId: "browser-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, func() proto.Message {
			return &leapmuxv1.InspectBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: "browser-1"}, Query: &leapmuxv1.InspectBrowserRequest_Snapshot{Snapshot: &leapmuxv1.BrowserSnapshotQuery{}}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, func() proto.Message {
			return &leapmuxv1.ActOnBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: "browser-1"}, Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "about:blank"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, func() proto.Message {
			return &leapmuxv1.WaitForBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: "browser-1"}, Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: 1}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, func() proto.Message {
			return &leapmuxv1.ListBrowserTabsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure, leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure, func() proto.Message {
			return &leapmuxv1.SetBrowserPickerRequest{TabId: "browser-1", Active: true, ActivationId: "activation-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, func() proto.Message {
			return &leapmuxv1.ListBrowserDevServersRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure, leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure, func() proto.Message {
			return &leapmuxv1.ReadBrowserRecordingRequest{TabId: "browser-1", Read: readStills("recording1")}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, func() proto.Message {
			return &leapmuxv1.ReadBrowserDownloadRequest{TabId: "browser-1", DownloadId: "download1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, func() proto.Message {
			return &leapmuxv1.ProvideBrowserFilesRequest{TabId: "browser-1", ChooserId: "chooser1", Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt", Data: []byte("x")}}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, func() proto.Message {
			return &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: "browser-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, func() proto.Message {
			return &leapmuxv1.CheckBrowserCloseRequest{TabIds: []string{"browser-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure, leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure, func() proto.Message {
			return &leapmuxv1.CaptureBrowserReportRequest{Target: &leapmuxv1.BrowserTarget{TabId: "browser-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure, leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure, func() proto.Message {
			return &leapmuxv1.CaptureBrowserViewportMatrixRequest{Target: &leapmuxv1.BrowserTarget{TabId: "browser-1"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceListSshHostsProcedure, leapmuxv1connect.SshHostServiceListSshHostsProcedure, func() proto.Message {
			return &leapmuxv1.ListSshHostsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceCreateSshHostProcedure, leapmuxv1connect.SshHostServiceCreateSshHostProcedure, func() proto.Message {
			return &leapmuxv1.CreateSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, leapmuxv1connect.SshHostServiceUpdateSshHostProcedure, func() proto.Message {
			return &leapmuxv1.UpdateSshHostRequest{Id: "ssh-1", Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, leapmuxv1connect.SshHostServiceDeleteSshHostProcedure, func() proto.Message {
			return &leapmuxv1.DeleteSshHostRequest{Id: "ssh-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceConnectSshHostProcedure, leapmuxv1connect.SshHostServiceConnectSshHostProcedure, func() proto.Message {
			return &leapmuxv1.ConnectSshHostRequest{Id: "ssh-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, leapmuxv1connect.SshHostServiceDisconnectSshHostProcedure, func() proto.Message {
			return &leapmuxv1.DisconnectSshHostRequest{Id: "ssh-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceTestSshHostProcedure, leapmuxv1connect.SshHostServiceTestSshHostProcedure, func() proto.Message {
			return &leapmuxv1.TestSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, leapmuxv1connect.SshHostServiceTrustSshHostKeyProcedure, func() proto.Message {
			return &leapmuxv1.TrustSshHostKeyRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, leapmuxv1connect.SshHostServiceDiscoverSshConfigHostsProcedure, func() proto.Message {
			return &leapmuxv1.DiscoverSshConfigHostsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, leapmuxv1connect.SshHostServiceEnsureSshHostProcedure, func() proto.Message {
			return &leapmuxv1.EnsureSshHostRequest{Config: &leapmuxv1.SshHostConfig{Target: "devbox"}}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, func() proto.Message {
			return &leapmuxv1.GetComputerAvailabilityRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, func() proto.Message {
			return &leapmuxv1.ListComputerSessionsRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure, leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure, func() proto.Message {
			return &leapmuxv1.WatchComputerRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, func() proto.Message {
			return computerQuery("comp-1", "windows")
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceHitTestComputerElementProcedure, leapmuxv1connect.WorkerComputerServiceHitTestComputerElementProcedure, func() proto.Message {
			return &leapmuxv1.HitTestComputerElementRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func() proto.Message {
			return &leapmuxv1.WaitForComputerRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, func() proto.Message {
			return &leapmuxv1.SendComputerInputRequest{TabId: "comp-1", ViewerId: "v1", SessionGeneration: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, func() proto.Message {
			return &leapmuxv1.ActOnComputerRequest{TabId: "comp-1", SessionGeneration: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, func() proto.Message {
			return &leapmuxv1.HandOffComputerRequest{TabId: "comp-1", SessionGeneration: 1, Reason: "Sign in"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure, leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure, func() proto.Message {
			return &leapmuxv1.SetComputerRecordingRequest{TabId: "comp-1", SessionGeneration: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, func() proto.Message {
			return &leapmuxv1.SetComputerControlRequest{TabId: "comp-1", SessionGeneration: 1}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure, leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure, func() proto.Message {
			return &leapmuxv1.BindComputerTabRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceSetComputerPickerProcedure, leapmuxv1connect.WorkerComputerServiceSetComputerPickerProcedure, func() proto.Message {
			return &leapmuxv1.SetComputerPickerRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceListComputerRecordingsProcedure, leapmuxv1connect.WorkerComputerServiceListComputerRecordingsProcedure, func() proto.Message {
			return &leapmuxv1.ListComputerRecordingsRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceReadComputerRecordingProcedure, leapmuxv1connect.WorkerComputerServiceReadComputerRecordingProcedure, func() proto.Message {
			return &leapmuxv1.ReadComputerRecordingRequest{TabId: "comp-1"}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, func() proto.Message {
			return &leapmuxv1.ListComputerAuditLogRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceSetComputerPolicyProcedure, leapmuxv1connect.WorkerComputerServiceSetComputerPolicyProcedure, func() proto.Message {
			return &leapmuxv1.SetComputerPolicyRequest{}
		}},
		ownerGuardedProbe{leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, func() proto.Message {
			return &leapmuxv1.CheckComputerCloseRequest{TabIds: []string{"comp-1"}}
		}},
	)
	return probes
}()

// TestAccessControl_OwnerGuardedProbesAreComplete is the check three comments in
// this file already claimed to perform, and did not.
//
// EVERY method the registrar puts behind the owner gate carries a typed denial
// probe, with no exemption list. A new owner-gated method therefore fails this
// test until its author writes one, which is what stops the next handler from
// reaching a stranger's populated request unproved. ListAgentSessions joined the
// gate with no probe and nothing failed, because the test the comments named had
// never been written.
func TestAccessControl_OwnerGuardedProbesAreComplete(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	gates := registerAllWithGuards(channel.NewDispatcher(), svc)

	probed := make(map[string]struct{}, len(ownerGuardedProbes))
	for _, p := range ownerGuardedProbes {
		probed[p.method] = struct{}{}
	}

	var unproved []string
	for method, gate := range gates {
		if gate != guardOwnerOnly {
			continue
		}
		if _, ok := probed[method]; !ok {
			unproved = append(unproved, method)
		}
	}
	sort.Strings(unproved)
	assert.Empty(t, unproved,
		"every owner-gated method needs a typed denial probe in ownerGuardedProbes")

	// And no probe may outlive its gate: an entry for a method that nothing
	// registers, or one the registrar moved to another gate, passes forever
	// while proving nothing.
	for _, p := range ownerGuardedProbes {
		assert.Equal(t, guardOwnerOnly, gates[p.method],
			"%s has a denial probe but is not an owner-gated method", p.method)
	}
}

// A caller who is NOT the worker's registrant must be refused by every one of
// these, with no row read and no response.
//
// The rows exist and the ids are real: the point is that ownership, not
// existence, is what decides. A probe that passed because the row was missing
// would prove nothing.
func TestAccessControl_OwnerGuardedMethods_DenyOtherUser(t *testing.T) {
	t.Parallel()

	for _, tc := range ownerGuardedProbes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			seedAgent(t, svc, "agent-1")
			seedTerminal(t, svc, "term-1")

			// "user-2" holds a valid channel but does not own this worker.
			dispatchAs(d, userid.MustNew("user-2"), tc.method, tc.req(), w)

			// rejections(), not w.errors: a streaming method reports its
			// denial as a stream frame, and the denial is what this asserts.
			rejected := w.rejections()
			require.Len(t, rejected, 1, "%s: expected one error", tc.name)
			assert.Equal(t, codePermissionDenied, rejected[0].code, "%s: expected PERMISSION_DENIED", tc.name)
			assert.Contains(t, rejected[0].message, "only the worker owner", "%s: denial should name the owner gate", tc.name)
			assert.Empty(t, w.responses, "%s: no response should be sent", tc.name)
		})
	}
}

// TestStreamingDenialArrivesAsAStreamFrame pins the SHAPE of a streaming
// method's refusal, which is this commit's headline gate change and which
// nothing asserted.
//
// TestMachineScopedFamiliesAreOwnerOnly already covers every owner-gated method
// denying a non-owner, but it checks through `rejections()`, which folds unary
// errors and error stream frames into one list -- so it passes whichever shape
// the gate emits. That is exactly the distinction that mattered: a streaming
// method whose gate answered unary left the browser holding a stream
// subscription with no End frame to terminate on.
//
// Asserted per streaming method, from the proto declarations of every
// registered method, so a new streaming method is covered the moment it is
// registered.
func TestStreamingDenialArrivesAsAStreamFrame(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	streaming := declaredMethodsByShape(t, d.Methods(), true)
	require.NotEmpty(t, streaming, "there must be streaming methods to check")

	for _, method := range streaming {
		t.Run(method, func(t *testing.T) {
			w := newTestWriter()
			dispatchTestRequest(d, context.Background(), channel.LocalAgentCaller(userid.MustNew("user-2")), &leapmuxv1.InnerRpcRequest{
				Method: method,
			}, w)

			assert.Empty(t, w.errors,
				"a streaming method must not answer a denial with a unary error frame")
			frames := w.streamsSnapshot()
			require.Len(t, frames, 1, "the denial must arrive as exactly one stream frame")
			assert.NotNil(t, frames[0].GetError(), "the frame must be flagged as an error")
			assert.True(t, frames[0].GetEnd(),
				"and as terminal, so a receiver can end the stream on it generically")
			assert.Equal(t, int32(codePermissionDenied), frames[0].GetError().GetCode())
		})
	}
}

// CleanupWorkspace takes the tab list the caller resolved before the hub
// dropped the workspace: the worker tracks no workspace id, so it cannot
// enumerate the set itself.
func TestCleanupWorkspace_ClosesTheNamedTabs(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	seedAgent(t, svc, "agent-untouched")

	dispatch(d, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{
		Tabs: []*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"},
		},
	}, w)

	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.True(t, row.ClosedAt.Valid, "the named agent should be soft-closed by cleanup")

	// A tab the caller did not name is untouched. That is not a gap: the list
	// is a best effort snapshot, and the orphan reconciler is what converges
	// anything it missed.
	other, err := svc.Queries.GetAgentByID(context.Background(), "agent-untouched")
	require.NoError(t, err)
	assert.False(t, other.ClosedAt.Valid, "cleanup must not close a tab the caller did not name")
}

// workspace:write alone authorizes CleanupWorkspace, whatever the listed tabs are.
// The per-type scopes of CloseTab do not apply: the same grant stops these
// processes anyway through a layout close, an archive or a delete.
func TestAccessControl_CleanupWorkspaceRequiresOnlyWorkspaceWrite(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-1")
	cleanup := func(t *testing.T, d testRPCDispatcher, grant string, tabs ...*leapmuxv1.TabIdent) *testResponseWriter {
		t.Helper()
		payload, err := proto.Marshal(&leapmuxv1.CleanupWorkspaceRequest{Tabs: tabs})
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(d, context.Background(), channel.NewCaller(owner, mustScopes(grant)), &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, Payload: payload,
		}, w)
		return w
	}

	t.Run("workspace:write alone closes a live agent and a live terminal", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		seedAgent(t, svc, "agent-1")
		seedTerminal(t, svc, "term-1")

		w := cleanup(t, d, "workspace:write", agentTabIdent("agent-1"), terminalTabIdent("term-1"))

		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		agent, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
		require.NoError(t, err)
		assert.True(t, agent.ClosedAt.Valid, "the agent tab must close")
		terminal, err := svc.Queries.GetTerminal(context.Background(), "term-1")
		require.NoError(t, err)
		assert.True(t, terminal.ClosedAt.Valid, "the terminal tab must close")
	})

	t.Run("the per-type scopes alone do not", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		seedAgent(t, svc, "agent-1")

		w := cleanup(t, d, "worker:read agent:write terminal:write file:read", agentTabIdent("agent-1"))

		require.Len(t, w.errors, 1)
		assert.Equal(t, codePermissionDenied, w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "workspace:write")
		row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
		require.NoError(t, err)
		assert.False(t, row.ClosedAt.Valid, "a denied cleanup must leave the tab open")
	})
}

// An empty tab list is a legitimate request (a workspace that held nothing on
// this worker), not an error, and must not be read as "close everything".
func TestCleanupWorkspace_EmptyTabListClosesNothing(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	seedAgent(t, svc, "agent-1")

	dispatch(d, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{}, w)

	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
	require.NoError(t, err)
	assert.False(t, row.ClosedAt.Valid, "an empty list must close nothing")
}

// The machine-scoped families -- file, git, sysinfo, tunnel -- must admit ONLY
// the worker's registered owner.
//
// Their reach is the whole machine, not a workspace: validate.SanitizePath
// normalizes a path and blocks traversal, but does NOT confine it to a root, so
// any absolute path is fair game. That is fine for the owner (their agents already
// run as them on their own machine) and must be denied to everyone else -- above
// all a delegation bearer, which is handed to a prompt-injectable agent.
//
// Methods are enumerated from the guardOwnerOnly bucket of registerAllWithGuards
// rather than by replaying the four family register functions. An empty payload
// suffices: accessRefusal runs callerIsWorkerOwner BEFORE the handler
// unmarshals anything, so a non-owner is refused without a valid request ever
// being built -- which is itself the property worth pinning (an ungated handler
// would get as far as parsing attacker-supplied bytes).
//
// Tab-scoped methods sit behind the SAME gate, wired structurally via
// registerOwnerGuarded / registerAgentGuarded / registerTerminalGuarded (and the
// ByID / ForRestart variants); their per-method denials are covered by
// ownerGuardedProbes. Completeness is asserted by
// TestAccessControl_OwnerGuardedProbesAreComplete and
// TestEveryRegisteredMethodIsClassified.
func TestMachineScopedFamiliesAreOwnerOnly(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	gates := registerAllWithGuards(channel.NewDispatcher(), svc)

	var methods []string
	for method, gate := range gates {
		if gate == guardOwnerOnly {
			methods = append(methods, method)
		}
	}
	require.NotEmpty(t, methods, "the machine-scoped families must register something")

	for _, method := range methods {
		t.Run(method+" denies a non-owner", func(t *testing.T) {
			w := newTestWriter()
			// "user-2" holds a valid channel but does not own this worker.
			dispatchTestRequest(d, context.Background(), channel.LocalAgentCaller(userid.MustNew("user-2")), &leapmuxv1.InnerRpcRequest{
				Method: method,
			}, w)

			// rejections(), not w.errors: a streaming method reports its
			// denial as a stream frame -- a unary error on a correlation id
			// the client holds as a stream carries no End flag.
			rejected := w.rejections()
			require.Len(t, rejected, 1, "a non-owner must be refused")
			assert.Equal(t, codePermissionDenied, rejected[0].code)
			assert.Empty(t, w.responses, "a refused call must return no data")
		})
	}
}

func TestListAvailableProvidersLetsTheOwnerRetryAnIncompleteScan(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	registration, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	ready, probes := false, 0
	registration.Locator = agenttest.RetryableLocator("codex", func(ctx context.Context) bool {
		assert.NoError(t, ctx.Err())
		probes++
		return ready
	})
	_, dispatcher, _ := setupTestService(t, withRegistry(agenttest.MustNewRegistry(registration)))
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))
	request := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure}
	failed := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, request, failed)
	require.Len(t, failed.errors, 1)
	assert.Equal(t, int32(codes.Unavailable), failed.errors[0].code)
	assert.Equal(t, "provider scan did not finish; retry", failed.errors[0].message)
	assert.Empty(t, failed.responses)
	assert.Equal(t, 1, probes)

	ready = true
	retried := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), caller, request, retried)
	require.Empty(t, retried.errors)
	require.Len(t, retried.responses, 1)
	var response leapmuxv1.ListAvailableProvidersResponse
	require.NoError(t, proto.Unmarshal(retried.responses[0].GetPayload(), &response))
	require.Len(t, response.GetProviders(), 1)
	assert.Equal(t, provider, response.GetProviders()[0].GetProvider())
	presets := response.GetProviders()[0].GetPermissionPresets()
	require.Len(t, presets, 2)
	assert.Equal(t, agent.PermissionPresetSmart, presets[0].GetKind())
	assert.Equal(t, agent.PermissionPresetBypass, presets[1].GetKind())
	assert.Equal(t, 2, probes)
}

// TestListAvailableShells_OwnerAllowed pins the ALLOW side of the owner gate
// that registerOwnerGuarded puts the capability probes behind: the worker owner
// (the identity the local-IPC remote CLI dispatches with) must still be able
// to enumerate installed shells. The deny side is covered per-method by
// TestMachineScopedFamiliesAreOwnerOnly; ListAvailableProviders registers
// through the same registerOwnerGuarded wrapper, so one end-to-end allow probe
// covers the gate (its body forks discovery subprocesses, too slow for a unit
// test).
func TestListAvailableShells_OwnerAllowed(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, &leapmuxv1.ListAvailableShellsRequest{}, w)

	require.Empty(t, w.errors, "the owner must pass the owner-only gate")
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListAvailableShellsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.NotEmpty(t, resp.GetShells(), "owner should see at least one installed shell")
}

// TestEveryRegisteredMethodIsClassified is the default-deny companion: EVERY
// method registerAllWithGuards wires must appear in the gate map, the wired set
// must be exactly the methods the protos declare on WORKER services, and the
// open-by-design bucket is pinned with an explicit list so additions are
// reviewed decisions. Disjointness (no method recorded twice) is enforced by
// the registrar's and the dispatcher's duplicate panics at registration time.
func TestEveryRegisteredMethodIsClassified(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	gates := registerAllWithGuards(channel.NewDispatcher(), svc)

	var gated []string
	for method := range gates {
		gated = append(gated, method)
	}
	assert.ElementsMatch(t, d.Methods(), gated,
		"every method RegisterAll wires must have a recorded methodGate")

	var declared []string
	for _, m := range rpcaccess.Methods(leapmuxv1.ServiceHost_SERVICE_HOST_WORKER) {
		declared = append(declared, m.Procedure)
	}
	assert.ElementsMatch(t, declared, d.Methods(),
		"RegisterAll must serve exactly the methods the protos declare on WORKER services")

	var ungated []string
	for method, gate := range gates {
		if gate == gateNone {
			ungated = append(ungated, method)
		}
	}
	assert.ElementsMatch(t, []string{leapmuxv1connect.WorkerSystemServicePingProcedure}, ungated,
		"gateNone additions must be an explicit reviewed decision")
}

// TestScopeDenialsFollowTheDeclaredShape pins that every registered method
// refuses a caller whose grant lacks its scope in the reply shape its proto
// declares: a server-streaming method with one final stream error frame, every
// other method with one unary error and no stream frame.
//
// The expected shape comes from the declarations (rpcaccess.Lookup), and the
// observed shape from what the method sends, so a registrar that answered in a
// shape its declaration does not state fails here. The caller is the owner, so
// the scope check is the only refusal that can fire, and it fires for every
// method, Ping included.
func TestScopeDenialsFollowTheDeclaredShape(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	noGrant := channel.NewCaller(userid.MustNew("user-1"), authscope.ScopeSet{})
	streaming := declaredMethodsByShape(t, d.Methods(), true)
	unary := declaredMethodsByShape(t, d.Methods(), false)
	require.NotEmpty(t, streaming, "no streaming method at all; the stream case would prove nothing")
	require.NotEmpty(t, unary, "no unary method at all; the unary case would prove nothing")

	for _, method := range streaming {
		t.Run(method, func(t *testing.T) {
			w := newTestWriter()
			dispatchTestRequest(d, context.Background(), noGrant, &leapmuxv1.InnerRpcRequest{Method: method}, w)
			assert.Empty(t, w.errors, "a streaming method must not refuse with a unary error")
			frames := w.streamsSnapshot()
			require.Len(t, frames, 1, "the denial must arrive as exactly one stream frame")
			assert.True(t, frames[0].GetEnd())
			assert.Equal(t, codePermissionDenied, frames[0].GetError().GetCode())
		})
	}
	for _, method := range unary {
		t.Run(method, func(t *testing.T) {
			w := newTestWriter()
			dispatchTestRequest(d, context.Background(), noGrant, &leapmuxv1.InnerRpcRequest{Method: method}, w)
			assert.Empty(t, w.streamsSnapshot(), "a unary method must not refuse with a stream frame")
			require.Len(t, w.errors, 1, "the denial must arrive as exactly one unary error")
			assert.Equal(t, codePermissionDenied, w.errors[0].code)
			assert.Empty(t, w.responses, "a refused call must return no data")
		})
	}
}

// declaredMethodsByShape returns, in sorted order, the methods whose proto
// declaration is server-streaming when streaming is true, and the others when
// it is false. It reads the shape from the declarations, never from the
// registrar under test, so a test that uses it does not check the registrar
// against itself.
func declaredMethodsByShape(t *testing.T, methods []string, streaming bool) []string {
	t.Helper()
	var matched []string
	for _, method := range methods {
		declared, ok := rpcaccess.Lookup(method)
		require.Truef(t, ok, "%s is registered but not declared", method)
		if declared.ServerStreaming == streaming {
			matched = append(matched, method)
		}
	}
	sort.Strings(matched)
	return matched
}

// TestAStreamingMethodDeniesWithAStreamFrame pins every refusal of a
// server-streaming method -- a decode failure, a scope denial and an owner
// denial -- to one final stream frame, because the client holds the
// correlation id as a stream and a unary error there carries no End.
func TestAStreamingMethodDeniesWithAStreamFrame(t *testing.T) {
	t.Parallel()

	const method = leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure
	_, d, _ := setupTestService(t)
	for _, tc := range []struct {
		name   string
		caller channel.Caller
		body   []byte
		code   codes.Code
	}{
		{"decode failure", channel.LocalAgentCaller(userid.MustNew("user-1")), []byte{0xff}, codes.InvalidArgument},
		{"scope denial", channel.NewCaller(userid.MustNew("user-1"), mustScopes("workspace:read")), nil, codes.PermissionDenied},
		{"owner denial", channel.LocalAgentCaller(userid.MustNew("user-2")), nil, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTestWriter()
			dispatchTestRequest(d, context.Background(), tc.caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: tc.body}, w)
			assert.Empty(t, w.errors, "a streaming method must not refuse with a unary error")
			frames := w.streamsSnapshot()
			require.Len(t, frames, 1)
			assert.NotNil(t, frames[0].GetError())
			assert.True(t, frames[0].GetEnd())
			assert.Equal(t, int32(tc.code), frames[0].GetError().GetCode())
		})
	}
}

// TestAUnaryMethodDeniesWithAUnaryError is the other half: a unary method's
// decode failure, scope denial and owner denial each arrive as one unary error
// and never as a stream frame.
func TestAUnaryMethodDeniesWithAUnaryError(t *testing.T) {
	t.Parallel()

	const method = leapmuxv1connect.WorkerAgentServiceListAgentSessionsProcedure
	_, d, _ := setupTestService(t)
	for _, tc := range []struct {
		name   string
		caller channel.Caller
		body   []byte
		code   codes.Code
	}{
		{"decode failure", channel.LocalAgentCaller(userid.MustNew("user-1")), []byte{0xff}, codes.InvalidArgument},
		{"scope denial", channel.NewCaller(userid.MustNew("user-1"), mustScopes("workspace:read")), nil, codes.PermissionDenied},
		{"owner denial", channel.LocalAgentCaller(userid.MustNew("user-2")), nil, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTestWriter()
			dispatchTestRequest(d, context.Background(), tc.caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: tc.body}, w)
			assert.Empty(t, w.streamsSnapshot(), "a unary method must not refuse with a stream frame")
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(tc.code), w.errors[0].code)
		})
	}
}

// ownerOnlyMethodsThatReadNoRequest lists the owner-only methods whose handler
// never decodes its payload, with the reason for each. Such a method answers
// whatever payload arrives, so it has no decode refusal to check.
var ownerOnlyMethodsThatReadNoRequest = map[string]string{
	leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure: "its request has no fields, and its handler reports the worker's own facts without reading the payload",
}

// TestEveryOwnerOnlyMethodRefusesAnUndecodablePayloadInItsShape pins the decode
// refusal of every owner-only method that reads its request: one
// InvalidArgument "invalid request", as one final stream error frame for a
// server-streaming method and as one unary error otherwise.
//
// The caller is the owner and holds every scope, so the decode is the only
// refusal that can fire. The expected shape comes from the declarations
// (rpcaccess.Lookup, through declaredMethodsByShape), never from the registrar
// under test. The method list comes from the gate map, so a new owner-only
// method is checked as soon as it is registered.
func TestEveryOwnerOnlyMethodRefusesAnUndecodablePayloadInItsShape(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	gates := registerAllWithGuards(channel.NewDispatcher(), svc)

	var methods []string
	for method, gate := range gates {
		if gate != guardOwnerOnly {
			continue
		}
		if _, readsNoRequest := ownerOnlyMethodsThatReadNoRequest[method]; readsNoRequest {
			continue
		}
		methods = append(methods, method)
	}
	// An exclusion must still identify an owner-only method, or it outlives the
	// method and hides nothing while it claims to.
	for method, reason := range ownerOnlyMethodsThatReadNoRequest {
		assert.Equalf(t, guardOwnerOnly, gates[method], "%s is excluded (%s) but is not an owner-only method", method, reason)
	}

	streaming := declaredMethodsByShape(t, methods, true)
	unary := declaredMethodsByShape(t, methods, false)
	require.NotEmpty(t, streaming, "no streaming owner-only method; the stream case would prove nothing")
	require.NotEmpty(t, unary, "no unary owner-only method; the unary case would prove nothing")

	// 0xff starts a varint and never ends it, so no message decodes it.
	undecodable := []byte{0xff}
	owner := channel.Caller{
		UserID:          userid.MustNew("user-1"),
		Scopes:          authscope.UnscopedGrant(),
		Origin:          channel.CallerOriginDirect,
		ChannelLifetime: channel.NewChannelLifetime(context.Background()),
	}
	listenerRelay := channel.Caller{
		UserID:        userid.MustNew("user-1"),
		Scopes:        authscope.UnscopedGrant(),
		Origin:        channel.CallerOriginRelay,
		RelayWorkerID: "listener-worker",
	}
	for _, method := range streaming {
		t.Run(method, func(t *testing.T) {
			w := newTestWriter()
			dispatchTestRequest(d, context.Background(), owner, &leapmuxv1.InnerRpcRequest{Method: method, Payload: undecodable}, w)
			assert.Empty(t, w.errors, "a streaming method must not refuse with a unary error")
			assert.Empty(t, w.responses, "a refused call must return no data")
			frames := w.streamsSnapshot()
			require.Len(t, frames, 1, "the refusal must arrive as exactly one stream frame")
			assert.True(t, frames[0].GetEnd(), "the refusal must end the stream")
			assert.Equal(t, codeInvalidArgument, frames[0].GetError().GetCode())
			assert.Equal(t, "invalid request", frames[0].GetError().GetMessage())
		})
	}
	for _, method := range unary {
		t.Run(method, func(t *testing.T) {
			w := newTestWriter()
			caller := owner
			// ResolveMessagingAction checks the authenticated listener relay origin before decoding.
			if method == leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure {
				caller = listenerRelay
			}
			dispatchTestRequest(d, context.Background(), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: undecodable}, w)
			assert.Empty(t, w.streamsSnapshot(), "a unary method must not refuse with a stream frame")
			assert.Empty(t, w.responses, "a refused call must return no data")
			require.Len(t, w.errors, 1, "the refusal must arrive as exactly one unary error")
			assert.Equal(t, codeInvalidArgument, w.errors[0].code)
			assert.Equal(t, "invalid request", w.errors[0].message)
		})
	}
}

// The owner is written by the connect loop and read by handlers on their own
// goroutines, so the two genuinely race and the field must be atomic.
//
// Within ONE connection the DispatchAsync goroutine spawn orders them. A RECONNECT
// does not: Manager.CloseAll cancels session contexts WITHOUT waiting for in-flight
// handlers, so a handler from the previous connection can still be inside
// the owner gate while the next connection's receive loop delivers WorkerIdentity
// and writes. The value is identical every time, which is precisely what makes a
// plain field's race invisible -- nothing misbehaves until the detector or a torn
// read finds it.
//
// The suite does not run under -race by default (task test-backend does not pass
// it), so this only bites under `go test -race ./internal/worker/service/`. It
// still earns its place: it is the only thing that exercises the write against
// concurrent gate reads at all, so a future revert to a plain field is caught the
// moment anyone runs the detector.
func TestRegisteredByConcurrentSetAndGate(t *testing.T) {
	t.Parallel()

	svc := &Service{}
	svc.SetRegisteredBy(userid.MustNew("user-1"))

	const rounds = 200
	var wg sync.WaitGroup

	// The connect loop: re-delivers the owner on every reconnect.
	wg.Go(func() {
		for range rounds {
			svc.SetRegisteredBy(userid.MustNew("user-1"))
		}
	})

	// Handlers left over from a previous connection, still gating.
	gate := withAccessCheck(svc, leapmuxv1.Scope_SCOPE_FILE_READ, guardOwnerOnly,
		func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {})
	for range 4 {
		wg.Go(func() {
			for range rounds {
				gate(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{}, newTestWriter())
			}
		})
	}
	wg.Wait()

	assert.Equal(t, "user-1", svc.RegisteredBy().String(), "the owner must survive concurrent access")
}

func TestRestartRequiresMatchingOwners(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, caller, owner, worker string
		allowed                     bool
	}{
		{"matching owner", "user", "user", "worker", true},
		{"different owner", "other", "user", "worker", false},
		{"missing caller", "", "user", "worker", false},
		{"missing owner", "user", "", "worker", false},
		{"both missing", "", "", "worker", false},
		{"missing Worker", "user", "user", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := &Service{WorkerID: tc.worker}
			svc.SetRegisteredBy(useridFromTest(tc.owner))
			caller := channel.LocalAgentCaller(useridFromTest(tc.caller))
			caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
			svc.restartOwners.Store("agent", restartRegistration{owner: caller.UserID, workerID: tc.worker})

			assert.Equal(t, tc.allowed, svc.gatewayOwner(caller))
			if tc.allowed {
				assert.Equal(t, caller.UserID, svc.agentPublicationOwner("agent"))
			} else {
				assert.True(t, svc.agentPublicationOwner("agent").IsZero())
			}
		})
	}
}

// An empty caller id must NOT match an empty RegisteredBy.
//
// MatchesUser fails closed when either identity is zero. The standalone worker
// receives its owner from the Hub's WorkerIdentity greeting. Solo can seed the
// owner from its launcher cache before the greeting arrives. The service keeps
// the owner in memory, but an unset owner must never admit any caller, and an
// empty caller id must never satisfy the owner check.
func TestOwnerGateRefusesEmptyIdentities(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		userID       string
		registeredBy string
	}{
		{"both empty", "", ""},
		{"empty caller against a real owner", "", "user-1"},
		{"real caller against an unset owner", "user-1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &Service{}
			svc.SetRegisteredBy(useridFromTest(tc.registeredBy))
			reached := false
			gate := withAccessCheck(svc, leapmuxv1.Scope_SCOPE_FILE_READ, guardOwnerOnly,
				func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
					reached = true
				})
			w := newTestWriter()
			gate(context.Background(), channel.LocalAgentCaller(useridFromTest(tc.userID)), &leapmuxv1.InnerRpcRequest{}, w)
			assert.False(t, reached, "an empty identity must never satisfy the owner gate")
			require.Len(t, w.errors, 1, "the refusal is reported to the caller")
			assert.Equal(t, codePermissionDenied, w.errors[0].code)
		})
	}
}

// ...and the owner keeps unrestricted reach, including outside the home directory.
// This is deliberate: the worker and its agents already have it.
func TestMachineScopedFamiliesAllowOwnerOutsideHome(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)

	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
	require.Empty(t, w.errors, "the owner must not be refused")
	require.Len(t, w.responses, 1)

	// An absolute path outside HomeDir still resolves for the owner. Use the
	// parent of HomeDir rather than a hard-coded path like /etc: it is always
	// absolute, always exists, and is outside the home on every GOOS, so the
	// test does not regress on Windows where /etc fails SanitizePath.
	outsideHome := filepath.Dir(svc.HomeDir)
	w2 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerFileServiceStatFileProcedure, &leapmuxv1.StatFileRequest{Path: outsideHome}, w2)
	require.Empty(t, w2.errors, "the owner may stat outside their home directory")
}

// TestNoUnaryHandlerSendsStreamFrames checks that no handler of a method the
// proto declares unary emits stream frames.
//
// The registrar takes a method's reply shape from its declaration, so a
// registration can no longer pick the wrong shape. What it cannot see is the
// handler body: a unary method whose handler calls SendStream compiles and
// passes its own tests, and fails only in production, because the client holds
// the correlation id as a unary request. So the invariant needs a source of
// truth outside the registration call: what the handler body actually does.
//
// Parses this package and flags any registration of a unary method whose
// handler reaches a stream-emitting call (SendStream).
// Deliberately shallow -- it matches the handler function literal, the named
// function or method value passed at the registration site, not an arbitrary
// call graph -- which is enough, because a handler that streams does so
// directly through its ResponseWriter.
func TestNoUnaryHandlerSendsStreamFrames(t *testing.T) {
	t.Parallel()

	_, files := parseServiceSources(t)

	// The declared worker methods, by their leapmuxv1connect constant name.
	declared := map[string]rpcaccess.Method{}
	for _, m := range rpcaccess.Methods(leapmuxv1.ServiceHost_SERVICE_HOST_WORKER) {
		declared[rpcaccess.ConstName(m.Procedure)] = m
	}

	// Handler bodies that emit stream frames, by enclosing function name.
	streamers := map[string]bool{}
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if emitsStreamFrames(fn.Body) {
				streamers[fn.Name.Name] = true
			}
		}
	}
	require.Contains(t, streamers, "broadcastWatchEvent",
		"the detector must at minimum see broadcastWatchEvent's own body -- if it does not, it is matching nothing")

	// Every registration of a UNARY method, with why we believe its handler
	// streams: either the named function it passes is a known streamer, or the
	// inline literal it passes emits stream frames itself.
	offenders := map[string]string{}
	scanned := 0
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if _, ok := registrarHelperName(call); !ok {
				return true
			}
			constName, handler, lit, ok := registrationMethodAndHandler(call)
			if !ok {
				return true
			}
			method, isDeclared := declared[constName]
			require.Truef(t, isDeclared, "a registration passes leapmuxv1connect.%s, which no WORKER service declares", constName)
			if method.ServerStreaming {
				return true
			}
			scanned++
			switch {
			case handler != "" && streamers[handler]:
				offenders[method.Procedure] = "its handler " + handler
			// An inline literal is the common shape, and the streamers map cannot
			// see it: that scan attributes a literal's body to the ENCLOSING
			// function, not to the registration. Inspect it here instead.
			case lit != nil && emitsStreamFrames(lit):
				offenders[method.Procedure] = "its inline handler"
			}
			return true
		})
	}
	require.Positive(t, scanned, "the scan must find unary registrations")

	for method, why := range offenders {
		assert.Fail(t,
			"unary method's handler emits stream frames",
			"%s is declared unary but %s emits stream frames; declare it server-streaming in the proto "+
				"or answer with a unary response", method, why)
	}
}

// parseServiceSources parses every non-test .go file of this package.
//
// It parses file by file rather than through parser.ParseDir, which is
// deprecated (it ignores build tags when it groups files into packages). The
// grouping does not matter here: every non-test .go file in this directory is
// package service by definition of the directory.
func parseServiceSources(t *testing.T) (*token.FileSet, []*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, perr := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, perr, "parsing %s", name)
		files = append(files, f)
	}
	require.NotEmpty(t, files, "the service package must have source files to scan")
	return fset, files
}

// TestOnlyDecodeIntoUnmarshalsARequest checks that decodeInto is the one place
// in this package that decodes an InnerRpcRequest payload.
//
// decodeInto refuses an undecodable payload with one InvalidArgument. A handler
// that decodes by hand must restate that refusal, and a hand-written refusal can
// drift in its code and its words. A registration through registerOwnerGuarded
// (or a row guard built on decodeInto) cannot make that mistake, so every handler
// that reads its request must register through one.
func TestOnlyDecodeIntoUnmarshalsARequest(t *testing.T) {
	t.Parallel()

	fset, files := parseServiceSources(t)

	var offenders []string
	sawDecodeInto := false
	report := func(enclosing string, n ast.Node) {
		ast.Inspect(n, func(node ast.Node) bool {
			id, ok := node.(*ast.Ident)
			if !ok || id.Name != "unmarshalRequest" {
				return true
			}
			if enclosing == "decodeInto" {
				sawDecodeInto = true
				return true
			}
			where := enclosing
			if where == "" {
				where = "a package-level declaration"
			}
			offenders = append(offenders, fmt.Sprintf("%s (in %s)", fset.Position(id.Pos()), where))
			return true
		})
	}
	for _, f := range files {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				// The body only: the declaration's own name is not a use.
				if d.Body != nil {
					report(d.Name.Name, d.Body)
				}
			case *ast.GenDecl:
				report("", d)
			}
		}
	}

	require.True(t, sawDecodeInto,
		"decodeInto must call unmarshalRequest; if it does not, this scan matches nothing")
	assert.Empty(t, offenders,
		"only decodeInto may call unmarshalRequest; register these handlers through registerOwnerGuarded "+
			"so that every undecodable payload gets the same refusal")
}

// emitsStreamFrames reports whether n's subtree calls SendStream.
func emitsStreamFrames(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(node ast.Node) bool {
		if x, ok := node.(*ast.SelectorExpr); ok && x.Sel.Name == "SendStream" {
			found = true
		}
		return !found
	})
	return found
}

// registrarHelperName returns the called registrar helper's name, if the call is
// one. Covers both the bare `registerX(...)` form and `d.Register(...)`.
func registrarHelperName(call *ast.CallExpr) (string, bool) {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		if strings.HasPrefix(fn.Name, "register") {
			return fn.Name, true
		}
	case *ast.SelectorExpr:
		if strings.HasPrefix(fn.Sel.Name, "register") || strings.HasPrefix(fn.Sel.Name, "Register") {
			return fn.Sel.Name, true
		}
	case *ast.IndexExpr:
		// The generic helpers: registerOwnerGuarded[T, PT](...).
		if id, ok := fn.X.(*ast.Ident); ok && strings.HasPrefix(id.Name, "register") {
			return id.Name, true
		}
	case *ast.IndexListExpr:
		if id, ok := fn.X.(*ast.Ident); ok && strings.HasPrefix(id.Name, "register") {
			return id.Name, true
		}
	}
	return "", false
}

// registrationMethodAndHandler pulls the leapmuxv1connect procedure constant out
// of a registration call, plus whichever handler form it passes: a named
// function, a method value (tunnels.openConn), an inline literal, or a factory
// call. Returns ok=false for a call that passes no procedure constant.
func registrationMethodAndHandler(call *ast.CallExpr) (constName, handler string, lit *ast.FuncLit, ok bool) {
	for _, arg := range call.Args {
		switch a := arg.(type) {
		case *ast.SelectorExpr:
			if pkg, isIdent := a.X.(*ast.Ident); isIdent && pkg.Name == "leapmuxv1connect" {
				if constName == "" {
					constName = a.Sel.Name
				}
				continue
			}
			// A method value such as tunnels.openConn: the method IS the handler.
			handler = a.Sel.Name
		case *ast.Ident:
			handler = a.Name
		case *ast.FuncLit:
			lit = a
		case *ast.CallExpr:
			// e.g. handleCleanupWorkspace(svc) -- the factory IS the handler.
			if id, idOK := a.Fun.(*ast.Ident); idOK {
				handler = id.Name
			}
		}
	}
	return constName, handler, lit, constName != ""
}

// A tab credential may call ordinary Worker methods. Host administration,
// developer tools setup, and taking control of browser tabs require separate grants.
func TestEveryRegisteredMethodIsWithinTheDelegationGrant(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	d := channel.NewDispatcher()
	gates := registerAllWithGuards(d, svc)

	grant := authscope.DelegationCeiling()

	methods := d.Methods()
	require.NotEmpty(t, methods)
	excluded := map[leapmuxv1.Scope]int{
		leapmuxv1.Scope_SCOPE_WORKER_ADMIN:   0,
		leapmuxv1.Scope_SCOPE_WORKER_SETUP:   0,
		leapmuxv1.Scope_SCOPE_COMPUTER_ADMIN: 0,
	}
	for _, method := range methods {
		_, gated := gates[method]
		require.Truef(t, gated, "%s is wired without a recorded gate", method)
		declared, ok := rpcaccess.Lookup(method)
		require.Truef(t, ok, "%s is wired but not declared", method)
		scope := declared.Access.GetScope()
		token, _ := authscope.Token(scope)
		if _, restricted := excluded[scope]; restricted {
			excluded[scope]++
			assert.Falsef(t, grant.Allows(scope),
				"%s requires %s, which a delegated credential cannot receive", method, token)
			continue
		}
		assert.Truef(t, grant.Allows(scope),
			"%s requires %s, which the delegation ceiling does not carry: a sibling-worker or local-IPC call answers PermissionDenied", method, token)
	}
	for scope, count := range excluded {
		assert.Positivef(t, count, "expected registered methods requiring %s", scope)
	}
}

// TestAccessControl_WorktreeRemoveNeedsGitWrite pins the action-level gate on
// CloseTab: WORKTREE_ACTION_REMOVE runs `git worktree remove --force` and
// `git branch -D` -- a destructive write that scope.proto places under
// git:write, the same family rule every other destructive verb follows. The
// scope that closes a tab of each type (agent:write, terminal:write, file:read)
// never carries that permission, so a REMOVE close of ANY tab type needs
// git:write as well, and a KEEP close does not.
func TestAccessControl_WorktreeRemoveNeedsGitWrite(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-1")
	// Each grant is closed the way the mint closes it, so it carries the
	// worker:read that CloseTab's method gate requires.
	closedGrant := func(t *testing.T, raw string) authscope.ScopeSet {
		t.Helper()
		scopes, err := authscope.Parse(raw)
		require.NoError(t, err)
		return scopes.Close()
	}

	cases := []struct {
		name      string
		closeWith string
		// seed creates the tab and returns its identity.
		seed func(t *testing.T, svc *Service, tabID string) *leapmuxv1.TabIdent
		// open reports whether the tab is still open, which proves that a
		// denied close changed nothing.
		open func(t *testing.T, svc *Service, tabID string) bool
	}{
		{
			name:      "agent",
			closeWith: "agent:write",
			seed: func(t *testing.T, svc *Service, tabID string) *leapmuxv1.TabIdent {
				seedAgent(t, svc, tabID)
				return agentTabIdent(tabID)
			},
			open: func(t *testing.T, svc *Service, tabID string) bool {
				row, err := svc.Queries.GetAgentByID(context.Background(), tabID)
				require.NoError(t, err)
				return !row.ClosedAt.Valid
			},
		},
		{
			name:      "terminal",
			closeWith: "terminal:write",
			seed: func(t *testing.T, svc *Service, tabID string) *leapmuxv1.TabIdent {
				seedTerminal(t, svc, tabID)
				return terminalTabIdent(tabID)
			},
			open: func(t *testing.T, svc *Service, tabID string) bool {
				row, err := svc.Queries.GetTerminal(context.Background(), tabID)
				require.NoError(t, err)
				return !row.ClosedAt.Valid
			},
		},
		{
			// file:read alone: what a read-only file-viewer consent holds.
			name:      "file",
			closeWith: "file:read",
			seed: func(t *testing.T, svc *Service, tabID string) *leapmuxv1.TabIdent {
				// Per-OS absolute paths: the store refuses a file path that is
				// not absolute on the running system, and a Unix literal is not
				// one on Windows.
				repo := filepath.Join(t.TempDir(), "repo")
				require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
					UserID: owner.String(), TabID: tabID, Payload: fileTabPayload(filepath.Join(repo, "file"), repo),
				}))
				return fileTabIdent(tabID)
			},
			open: func(t *testing.T, svc *Service, tabID string) bool {
				_, err := svc.TabPayloads.TabTypeOf(context.Background(), owner.String(), tabID)
				if errors.Is(err, ErrTabPayloadNotFound) {
					return false
				}
				require.NoError(t, err)
				return true
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			withoutGitWrite := closedGrant(t, tc.closeWith)
			require.False(t, withoutGitWrite.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE),
				"precondition: the grant that closes the tab must not reach git:write")
			withGitWrite := closedGrant(t, tc.closeWith+" git:write")

			svc, d, _ := setupTestService(t)
			defer drainAllInFlight(svc)
			closeTab := func(scopes authscope.ScopeSet, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction) *testResponseWriter {
				payload, err := proto.Marshal(&leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: action})
				require.NoError(t, err)
				w := newTestWriter()
				dispatchTestRequest(d, context.Background(), channel.NewCaller(owner, scopes), &leapmuxv1.InnerRpcRequest{
					Method: leapmuxv1connect.WorkerTabServiceCloseTabProcedure, Payload: payload,
				}, w)
				return w
			}
			closeAndWait := func(scopes authscope.ScopeSet, tab *leapmuxv1.TabIdent, action leapmuxv1.WorktreeAction) *leapmuxv1.TabCloseOutcome {
				return startCloseAs(t, d, context.Background(), channel.NewCaller(owner, scopes), &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: action}).wait(t, svc)
			}

			// REMOVE without git:write is refused before the tab is touched.
			removed := tc.seed(t, svc, "tab-remove")
			w := closeTab(withoutGitWrite, removed, leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE)
			rejected := w.rejections()
			require.Len(t, rejected, 1)
			assert.Equal(t, codePermissionDenied, rejected[0].code)
			assert.Contains(t, rejected[0].message, "git:write",
				"the denial should state the permission the escalation needs")
			assert.True(t, tc.open(t, svc, "tab-remove"), "a denied close must leave the tab open")

			// The same grant closes the tab when it keeps the worktree...
			kept := tc.seed(t, svc, "tab-keep")
			closeAndWait(withoutGitWrite, kept, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP)
			assert.False(t, tc.open(t, svc, "tab-keep"), "the KEEP close closes the tab")

			// ...and git:write lets the REMOVE close proceed.
			closeAndWait(withGitWrite, removed, leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE)
			assert.False(t, tc.open(t, svc, "tab-remove"), "the allowed REMOVE close closes the tab")
		})
	}
}

// CloseTab requires only worker:read at the method, because the scope a close
// needs depends on the tab type. Each case checks that the handler then
// requires the scope of the per-type close RPC it replaced: agent:write for an
// AGENT tab, terminal:write for a TERMINAL tab, file:read for a FILE or IMAGE
// tab. The grants are exact sets, so each one holds worker:read and lacks only
// the scope under test.
func TestAccessControl_CloseTabRequiresTheScopeOfItsTabType(t *testing.T) {
	t.Parallel()

	owner := userid.MustNew("user-1")
	grant := func(t *testing.T, raw string) authscope.ScopeSet {
		t.Helper()
		scopes, err := authscope.Parse(raw)
		require.NoError(t, err)
		return scopes
	}
	closeTab := func(t *testing.T, svc *Service, d testRPCDispatcher, scopes authscope.ScopeSet, tab *leapmuxv1.TabIdent) *testResponseWriter {
		t.Helper()
		payload, err := proto.Marshal(&leapmuxv1.CloseTabRequest{Tab: tab})
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(d, context.Background(), channel.NewCaller(owner, scopes), &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerTabServiceCloseTabProcedure, Payload: payload,
		}, w)
		return w
	}
	closeAndWait := func(t *testing.T, svc *Service, d testRPCDispatcher, scopes authscope.ScopeSet, tab *leapmuxv1.TabIdent) *leapmuxv1.TabCloseOutcome {
		t.Helper()
		return startCloseAs(t, d, context.Background(), channel.NewCaller(owner, scopes), &leapmuxv1.CloseTabRequest{Tab: tab}).wait(t, svc)
	}

	t.Run("an agent close without agent:write is denied", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		seedAgent(t, svc, "agent-1")

		w := closeTab(t, svc, d, grant(t, "worker:read terminal:write"), agentTabIdent("agent-1"))
		require.Len(t, w.errors, 1)
		assert.Equal(t, codePermissionDenied, w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "agent:write")
		row, err := svc.Queries.GetAgentByID(context.Background(), "agent-1")
		require.NoError(t, err)
		assert.False(t, row.ClosedAt.Valid, "a denied close must not stamp closed_at")

		closeAndWait(t, svc, d, grant(t, "worker:read agent:write"), agentTabIdent("agent-1"))
	})

	t.Run("a terminal close with terminal:write is allowed", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		seedTerminal(t, svc, "term-1")

		w := closeTab(t, svc, d, grant(t, "worker:read agent:write"), terminalTabIdent("term-1"))
		require.Len(t, w.errors, 1)
		assert.Equal(t, codePermissionDenied, w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "terminal:write")

		closeAndWait(t, svc, d, grant(t, "worker:read terminal:write"), terminalTabIdent("term-1"))
		row, err := svc.Queries.GetTerminal(context.Background(), "term-1")
		require.NoError(t, err)
		assert.True(t, row.ClosedAt.Valid, "the allowed close stamps closed_at")
	})

	t.Run("an image close without file:read is denied", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		repo := filepath.Join(t.TempDir(), "repo")
		require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
			UserID: owner.String(), TabID: "image-1", Payload: &leapmuxv1.TabPayload{WorkingDir: repo, Kind: &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{AgentId: "source", Seq: 1}}},
		}))
		image := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_IMAGE, TabId: "image-1"}

		w := closeTab(t, svc, d, grant(t, "worker:read agent:write"), image)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codePermissionDenied, w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "file:read")
		_, err := svc.TabPayloads.TabTypeOf(context.Background(), owner.String(), "image-1")
		require.NoError(t, err, "a denied close must not revoke the payload row")

		closeAndWait(t, svc, d, grant(t, "worker:read file:read"), image)
	})

	t.Run("a file close without file:read is denied", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		defer drainAllInFlight(svc)
		repo := filepath.Join(t.TempDir(), "repo")
		require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
			UserID: owner.String(), TabID: "file-1", Payload: fileTabPayload(filepath.Join(repo, "file"), repo),
		}))

		w := closeTab(t, svc, d, grant(t, "worker:read agent:write"), fileTabIdent("file-1"))
		require.Len(t, w.errors, 1)
		assert.Equal(t, codePermissionDenied, w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "file:read")
		_, err := svc.TabPayloads.TabTypeOf(context.Background(), owner.String(), "file-1")
		require.NoError(t, err, "a denied close must not revoke the payload row")

		closeAndWait(t, svc, d, grant(t, "worker:read file:read"), fileTabIdent("file-1"))
		_, err = svc.TabPayloads.TabTypeOf(context.Background(), owner.String(), "file-1")
		require.ErrorIs(t, err, ErrTabPayloadNotFound, "the allowed close revokes the payload row")
	})
}
