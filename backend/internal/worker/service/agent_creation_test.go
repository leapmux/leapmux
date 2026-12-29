package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/util/pathutil"
)

func TestOpenAgentWithSameSettings(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	defer drainAllInFlight(svc)
	started := make(chan agent.Options, 1)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		started <- opts
		return opts.Options, nil
	}
	ctx := t.Context()
	dir := pathutil.Canonicalize(t.TempDir())
	extra := []string{pathutil.Canonicalize(t.TempDir()), pathutil.Canonicalize(t.TempDir())}
	dirs, err := json.Marshal(extra)
	require.NoError(t, err)
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	options := OptionMap{
		agent.OptionIDModel:                    "custom-model",
		agent.OptionIDEffort:                   "high",
		agent.OptionIDPermissionMode:           codex.ModeUnlessTrusted,
		contracts.CodexOptionPermissionProfile: codex.ProfileReadOnly,
		contracts.CodexOptionCollaborationMode: codex.CollaborationPlan,
		"private-option":                       "saved",
	}
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "source", Title: "Original", AgentProvider: provider, WorkingDir: dir,
	}))
	require.NoError(t, svc.Queries.SetAgentOptions(ctx, db.SetAgentOptionsParams{ID: "source", Options: marshalOptions(options)}))
	_, err = svc.Queries.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: "source", AdditionalDirs: string(dirs)})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "source", AgentSessionID: "original-session"}))
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		SessionSource: &leapmuxv1.OpenAgentRequest_SettingsSourceAgentId{SettingsSourceAgentId: "source"},
	}, writer)
	info := decodeOpenAgentResponse(t, writer).GetAgent()
	require.NotEmpty(t, info.GetId())
	assert.NotEqual(t, "source", info.GetId())
	assert.NotEqual(t, "Original", info.GetTitle())
	assert.Equal(t, provider, info.GetAgentProvider())
	assert.Empty(t, info.GetForkedFromAgentId())
	assert.Empty(t, info.GetAgentSessionId())
	select {
	case opts := <-started:
		assert.Equal(t, agent.FreshSession(), opts.Session)
		assert.Equal(t, dir, opts.WorkingDir)
		assert.Equal(t, extra, opts.AdditionalDirs)
		for id, value := range options {
			assert.Equal(t, value, opts.Get(id), id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new agent did not start")
	}
}

func TestOpenAgentRejectsInvalidSettingsSource(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	dir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	seedTranscriptSource(t, svc, "closed", dir, "closed-session", provider, true)
	seedTranscriptSource(t, svc, "archived", dir, "archived-session", provider, false)
	_, err := svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{ID: "archived", WorkspaceArchived: true})
	require.NoError(t, err)
	seedTranscriptSource(t, svc, "root", dir, "root-session", provider, false)
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "child", ParentAgentID: sql.NullString{String: "root", Valid: true},
		SpawnSpanID: "span", WorkingDir: dir, AgentProvider: provider, AgentSessionID: "child-session",
	}))
	before, err := svc.Queries.ListAllAgentIDs(ctx)
	require.NoError(t, err)
	for _, tc := range []struct {
		id, message string
		code        int32
		request     *leapmuxv1.OpenAgentRequest
	}{
		{"", "settings_source_agent_id", codeInvalidArgument, nil},
		{"missing", "unavailable", codeFailedPrecondition, nil},
		{"closed", "unavailable", codeFailedPrecondition, nil},
		{"archived", "unavailable", codeFailedPrecondition, nil},
		{"child", "subagent", codeFailedPrecondition, nil},
		{"root", "other launch settings", codeInvalidArgument, &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{Options: map[string]string{"model": "other"}}}},
		{"root", "initial input", codeInvalidArgument, &leapmuxv1.OpenAgentRequest{InitialMessage: new("do not send")}},
		{"root", "initial input", codeInvalidArgument, &leapmuxv1.OpenAgentRequest{InitialAttachments: []*leapmuxv1.Attachment{testPNGAttachment("input.png")}}},
	} {
		t.Run(tc.message+" "+tc.id, func(t *testing.T) {
			req := tc.request
			if req == nil {
				req = &leapmuxv1.OpenAgentRequest{}
			}
			req.SessionSource = &leapmuxv1.OpenAgentRequest_SettingsSourceAgentId{SettingsSourceAgentId: tc.id}
			writer := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, req, writer)
			require.Len(t, writer.errors, 1)
			assert.Equal(t, tc.code, writer.errors[0].code)
			if tc.code == codeFailedPrecondition {
				assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, writer.errors[0].reason)
			}
			assert.Contains(t, writer.errors[0].message, tc.message)
			assert.Empty(t, writer.responses)
			after, err := svc.Queries.ListAllAgentIDs(ctx)
			require.NoError(t, err)
			assert.ElementsMatch(t, before, after)
		})
	}
}

func TestOpenAgentRejectsMissingLaunch(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	ctx := t.Context()

	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{}, writer)

	require.Len(t, writer.errors, 1)
	assert.Equal(t, codeInvalidArgument, writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "launch is required")
	assert.Empty(t, writer.responses)
	ids, err := svc.Queries.ListAllAgentIDs(ctx)
	require.NoError(t, err)
	assert.Empty(t, ids)
}

func testPNGAttachment(name string) *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{
		Filename: name,
		MimeType: contracts.AttachmentMediaImageMIMEPng,
		Data:     []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d},
	}
}

func TestOpenAgent_InitialAttachments(t *testing.T) {
	t.Parallel()

	t.Run("stages text and PNG attachment atomically", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		svc, d, w := setupTestService(t)
		defer drainAllInFlight(svc)

		msg := "Inspect this screenshot"
		msgID := "init-attach-1"
		dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repoDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			},
			InitialMessage:     &msg,
			InitialMessageId:   &msgID,
			InitialAttachments: []*leapmuxv1.Attachment{testPNGAttachment("screen.png")},
		}, w)

		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.OpenAgentResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

		snap, err := svc.InputQueue.Snapshot(t.Context(), resp.GetAgent().GetId())
		require.NoError(t, err)
		require.Len(t, snap.Items, 1)
		assert.Equal(t, msgID, snap.Items[0].ID)
		assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, snap.Items[0].Kind)
		assert.Equal(t, msg, snap.Items[0].TextPreview)
		require.Len(t, snap.Items[0].Metadata, 1)
		assert.Equal(t, "screen.png", snap.Items[0].Metadata[0].Filename)
		assert.Equal(t, contracts.AttachmentMediaImageMIMEPng, snap.Items[0].Metadata[0].MimeType)
	})

	t.Run("stages attachment-only input and preserves AGENT_MESSAGE sender attribution", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		svc, d, w := setupTestService(t)
		defer drainAllInFlight(svc)

		require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
			ID:            "caller-agent-1",
			Title:         "Caller",
			WorkingDir:    repoDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:       "{}",
		}))

		msgID := "attach-only-agent-1"
		req := &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repoDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			},
			InitialMessageId:   &msgID,
			InitialAttachments: []*leapmuxv1.Attachment{testPNGAttachment("diagram.png")},
		}
		payload, err := proto.Marshal(req)
		require.NoError(t, err)
		caller := channel.LocalAgentCaller(userid.MustNew("user-1"))
		caller.SourceTabID, caller.Agents = "caller-agent-1", []channel.CallingAgent{claudeAgent("caller-agent-1")}
		dispatchTestRequest(d, t.Context(), caller, &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure,
			Payload: payload,
		}, w)

		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.OpenAgentResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

		snap, err := svc.InputQueue.Snapshot(t.Context(), resp.GetAgent().GetId())
		require.NoError(t, err)
		require.Len(t, snap.Items, 1)
		assert.Equal(t, msgID, snap.Items[0].ID)
		assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE, snap.Items[0].Kind)
		require.NotNil(t, snap.Items[0].Sender)
		assert.Equal(t, "caller-agent-1", snap.Items[0].Sender.TabID)
		assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, snap.Items[0].Sender.Provider)
		require.Len(t, snap.Items[0].Metadata, 1)
		assert.Equal(t, "diagram.png", snap.Items[0].Metadata[0].Filename)
	})

	t.Run("rejects unsupported media type with zero agent rows created", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		svc, d, w := setupTestService(t)
		defer drainAllInFlight(svc)

		dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repoDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
			},
			InitialAttachments: []*leapmuxv1.Attachment{
				{
					Filename: "spec.pdf",
					MimeType: contracts.AttachmentMediaDocumentMIMEPdf,
					Data:     []byte("%PDF-1.7\n"),
				},
			},
		}, w)

		require.Len(t, w.errors, 1)
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
		ids, err := svc.Queries.ListAllAgentIDs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, ids)
	})

	t.Run("rejects payload over 10 MiB with zero agent rows created", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		svc, d, w := setupTestService(t)
		defer drainAllInFlight(svc)

		oversized := make([]byte, inputqueue.MaxItemBytes+1)
		copy(oversized, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
		dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repoDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			},
			InitialAttachments: []*leapmuxv1.Attachment{
				{
					Filename: "huge.png",
					MimeType: contracts.AttachmentMediaImageMIMEPng,
					Data:     oversized,
				},
			},
		}, w)

		require.Len(t, w.errors, 1)
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
		ids, err := svc.Queries.ListAllAgentIDs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, ids)
	})

	t.Run("rejects more than 100 attachments with zero agent rows created", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		svc, d, w := setupTestService(t)
		defer drainAllInFlight(svc)

		many := make([]*leapmuxv1.Attachment, inputqueue.MaxAttachmentsPerItem+1)
		for i := range many {
			many[i] = testPNGAttachment("a.png")
		}
		dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    repoDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			},
			InitialAttachments: many,
		}, w)

		require.Len(t, w.errors, 1)
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
		ids, err := svc.Queries.ListAllAgentIDs(t.Context())
		require.NoError(t, err)
		assert.Empty(t, ids)
	})

	t.Run("preserves tab_creations request_payload fingerprint across restart recovery", func(t *testing.T) {
		t.Parallel()
		ctx := creationOutcomeContext(t)
		hub := newRecoveryPublicationHub(t)
		dir := t.TempDir()
		databasePath := filepath.Join(dir, "worker.db")
		database := openRecoveryDatabase(t, databasePath)
		cfg := hub.config(database, dir)
		attempted := make(chan struct{})
		var once sync.Once
		cfg.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			once.Do(func() { close(attempted) })
			return nil, errors.New("lost publish acknowledgement")
		}
		svc, dispatcher := newRecoveryService(t, cfg)

		primary := t.TempDir()
		const agentID = "recovery-attach-1"
		msgID := "recovery-msg-1"
		req := &leapmuxv1.OpenAgentRequest{
			Creation: hub.intent(agentID),
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    primary,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			},
			InitialMessageId:   &msgID,
			InitialAttachments: []*leapmuxv1.Attachment{testPNGAttachment("recovered.png")},
		}
		expectedHash, err := tabcreation.Fingerprint(req)
		require.NoError(t, err)

		// Fail publication on the first attempt and shut down before recovery so
		// tab_creations retains request_payload for restart replay.
		w1 := newTestWriter()
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			dispatchRecoveryRequest(ctx, svc, dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, req, w1)
		}()
		select {
		case <-attempted:
		case <-ctx.Done():
			t.Fatal("initial publish attempt did not run")
		}
		svc.Shutdown()
		<-firstDone

		var storedPayload []byte
		var storedHash []byte
		require.NoError(t, database.QueryRowContext(ctx,
			"SELECT request_hash, request_payload FROM tab_creations WHERE tab_id = ?", agentID,
		).Scan(&storedHash, &storedPayload))
		assert.Equal(t, expectedHash, storedHash)
		var decoded leapmuxv1.OpenAgentRequest
		require.NoError(t, proto.Unmarshal(storedPayload, &decoded))
		recomputedHash, err := tabcreation.Fingerprint(&decoded)
		require.NoError(t, err)
		assert.Equal(t, storedHash, recomputedHash)
		require.Len(t, decoded.GetInitialAttachments(), 1)

		// Replay through a fresh service on the same SQLite database with startup
		// blocked so the staged queue item remains inspectable and is not duplicated.
		svc2, dispatcher2 := newRecoveryService(t, hub.config(database, dir))
		failCreationProcessStarts(svc2)
		w2 := newTestWriter()
		dispatchRecoveryRequest(ctx, svc2, dispatcher2, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, req, w2)
		requireNoRejection(t, w2)
		svc2.AgentStartup.WaitForInFlight()

		snap, err := svc2.InputQueue.Snapshot(ctx, agentID)
		require.NoError(t, err)
		require.Len(t, snap.Items, 1)
		assert.Equal(t, msgID, snap.Items[0].ID)
		require.Len(t, snap.Items[0].Metadata, 1)
		assert.Equal(t, "recovered.png", snap.Items[0].Metadata[0].Filename)
	})
}
