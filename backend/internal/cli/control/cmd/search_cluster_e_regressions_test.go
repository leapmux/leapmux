package cmd

import (
	"context"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/search/rank"
)

func TestDeepReviewClusterERegressions(t *testing.T) {
	t.Run("WRAPPERS-4 and DUPLICATION-22 error code preservation", func(t *testing.T) {
		t.Parallel()
		cErr := connect.NewError(connect.CodeNotFound, "missing item")
		gotConnect := rpcErrorToCLI("worker-A", cErr)
		assert.Equal(t, cli.CodeNotFound, cli.FromError(gotConnect).Code)

		gotAlready := rpcErrorToCLI("worker-A", &channelwire.RPCError{Code: int32(codes.AlreadyExists), Message: "dup"})
		assert.Equal(t, cli.CodeConflict, cli.FromError(gotAlready).Code)

		gotUnimpl := rpcErrorToCLI("worker-A", &channelwire.RPCError{Code: int32(codes.Unimplemented), Message: "nope"})
		assert.Equal(t, cli.CodeVersionMismatch, cli.FromError(gotUnimpl).Code)
	})

	t.Run("WRAPPERS-6 clean close without SearchStreamEnd fails", func(t *testing.T) {
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, _ []byte, w channel.ResponseWriter) {
				if method == leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure {
					// Send a hit batch and end the transport stream WITHOUT SearchStreamEvent_End.
					raw, _ := proto.Marshal(&leapmuxv1.SearchStreamEvent{
						Event: &leapmuxv1.SearchStreamEvent_Hits{
							Hits: &leapmuxv1.SearchHitsBatch{
								Hits: []*leapmuxv1.SearchHit{{HitId: "chat:a:1", Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT}},
							},
						},
					})
					_ = w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: raw, End: true})
					return
				}
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		out := runControl(t, "search", "needle", "--type", "chat").Data(t)
		assert.Equal(t, false, out["complete"], "stream closed without SearchStreamEnd must not report complete:true")
	})

	t.Run("SCAN-3 multi-worker composite pagination consumes exact offsets and skips exhausted workers", func(t *testing.T) {
		var callsA, callsB atomic.Int32
		hitsA := []*leapmuxv1.SearchHit{
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, HitId: "chat:a:1", WorkerId: "worker-A", Title: "A1", TimestampMs: 4000, Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "a", Seq: 1}}},
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, HitId: "chat:a:2", WorkerId: "worker-A", Title: "A2", TimestampMs: 3000, Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "a", Seq: 2}}},
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, HitId: "chat:a:3", WorkerId: "worker-A", Title: "A3", TimestampMs: 2000, Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "a", Seq: 3}}},
		}
		hitsB := []*leapmuxv1.SearchHit{
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, HitId: "chat:b:1", WorkerId: "worker-B", Title: "B1", TimestampMs: 5000, Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "b", Seq: 1}}},
		}
		makeDisp := func(all []*leapmuxv1.SearchHit, counter *atomic.Int32) *unifiedSearchMockDispatcher {
			return &unifiedSearchMockDispatcher{
				onCall: func(_ string, payload []byte, w channel.ResponseWriter) {
					var req leapmuxv1.SearchTranscriptsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					counter.Add(1)
					offset, err := rank.DecodeWorkerCursor(req.GetCommon().GetCursor())
					require.NoError(t, err)
					limit := int(req.GetCommon().GetLimit())
					if offset > len(all) {
						offset = len(all)
					}
					endIdx := min(offset+limit, len(all))
					hasMore := endIdx < len(all)
					nextCur := ""
					if hasMore {
						nextCur = rank.EncodeWorkerCursor(endIdx)
					}
					sendMockSearchStream(w, all[offset:endIdx], &leapmuxv1.SearchStreamEnd{
						Complete:   true,
						HasMore:    hasMore,
						NextCursor: nextCur,
					})
				},
			}
		}
		dispA := makeDisp(hitsA, &callsA)
		dispB := makeDisp(hitsB, &callsB)
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-A", Online: true},
				{Id: "worker-B", Online: true},
			},
		}
		h := startHubChannelHarness(t, hub, dispA)
		mountDisp := func(wid string, disp *unifiedSearchMockDispatcher) {
			d := harnessDispatcher(disp)
			d.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
			h.managerForWorker(wid).SetDispatcher(d)
		}
		mountDisp("worker-A", dispA)
		mountDisp("worker-B", dispB)

		// Page 1 (limit=2, sort=newest): B1 (5000), A1 (4000). Worker B is exhausted; Worker A still has A2, A3.
		page1 := runControl(t, "search", "needle", "--type", "chat", "--sort", "newest", "--limit", "2", "--hub", h.url).Data(t)
		p1Hits := page1["hits"].([]any)
		require.Len(t, p1Hits, 2)
		assert.Equal(t, "chat:b:1", p1Hits[0].(map[string]any)["hit_id"])
		assert.Equal(t, "chat:a:1", p1Hits[1].(map[string]any)["hit_id"])
		nextCursor, _ := page1["next_cursor"].(string)
		require.NotEmpty(t, nextCursor, "page 1 must emit next_cursor when hits remain")

		callsBBeforeP2 := callsB.Load()
		page2 := runControl(t, "search", "needle", "--type", "chat", "--sort", "newest", "--limit", "2", "--cursor", nextCursor, "--hub", h.url).Data(t)
		p2Hits := page2["hits"].([]any)
		require.Len(t, p2Hits, 2, "page 2 must return remaining A2 and A3 without losing truncated hits or duplicating B1")
		assert.Equal(t, "chat:a:2", p2Hits[0].(map[string]any)["hit_id"])
		assert.Equal(t, "chat:a:3", p2Hits[1].(map[string]any)["hit_id"])
		assert.Equal(t, callsBBeforeP2, callsB.Load(), "exhausted worker-B must not be re-queried on page 2")
	})

	t.Run("SCAN-4 and ALTITUDE-7 multi-domain pagination preserves all hits across domains", func(t *testing.T) {
		chatHits := []*leapmuxv1.SearchHit{
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, HitId: "chat:a:1", WorkerId: "worker-A", TimestampMs: 4000, Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "a", Seq: 1}}},
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT, HitId: "chat:a:2", WorkerId: "worker-A", TimestampMs: 2000, Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "a", Seq: 2}}},
		}
		artHits := []*leapmuxv1.SearchHit{
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT, HitId: "artifact:x:1", WorkerId: "worker-A", TimestampMs: 3000, Target: &leapmuxv1.SearchHit_Artifact{Artifact: &leapmuxv1.ArtifactHitTarget{ArtifactId: "x", RevisionId: "1"}}},
			{Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT, HitId: "artifact:x:2", WorkerId: "worker-A", TimestampMs: 1000, Target: &leapmuxv1.SearchHit_Artifact{Artifact: &leapmuxv1.ArtifactHitTarget{ArtifactId: "x", RevisionId: "2"}}},
		}
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				var all []*leapmuxv1.SearchHit
				var common *leapmuxv1.SearchCommonQuery
				switch method {
				case leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure:
					var req leapmuxv1.SearchTranscriptsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					common = req.GetCommon()
					all = chatHits
				case leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure:
					var req leapmuxv1.SearchArtifactsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					common = req.GetCommon()
					all = artHits
				default:
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				offset, err := rank.DecodeWorkerCursor(common.GetCursor())
				require.NoError(t, err)
				limit := int(common.GetLimit())
				if offset > len(all) {
					offset = len(all)
				}
				endIdx := min(offset+limit, len(all))
				hasMore := endIdx < len(all)
				nextCur := ""
				if hasMore {
					nextCur = rank.EncodeWorkerCursor(endIdx)
				}
				sendMockSearchStream(w, all[offset:endIdx], &leapmuxv1.SearchStreamEnd{
					Complete:   true,
					HasMore:    hasMore,
					NextCursor: nextCur,
				})
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		p1 := runControl(t, "search", "needle", "--type", "chat", "--type", "artifact", "--sort", "newest", "--limit", "2").Data(t)
		p1Hits := p1["hits"].([]any)
		require.Len(t, p1Hits, 2)
		assert.Equal(t, "chat:a:1", p1Hits[0].(map[string]any)["hit_id"])
		assert.Equal(t, "artifact:x:1", p1Hits[1].(map[string]any)["hit_id"])
		cur, _ := p1["next_cursor"].(string)
		require.NotEmpty(t, cur)

		p2 := runControl(t, "search", "needle", "--type", "chat", "--type", "artifact", "--sort", "newest", "--limit", "2", "--cursor", cur).Data(t)
		p2Hits := p2["hits"].([]any)
		require.Len(t, p2Hits, 2)
		assert.Equal(t, "chat:a:2", p2Hits[0].(map[string]any)["hit_id"])
		assert.Equal(t, "artifact:x:2", p2Hits[1].(map[string]any)["hit_id"])
	})

	t.Run("SCAN-24 worker not double-counted across succeeded and failed", func(t *testing.T) {
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, _ []byte, w channel.ResponseWriter) {
				if method == leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure {
					sendMockSearchStreamError(w, codes.Unavailable, "code index offline")
					return
				}
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		out := runControl(t, "search", "needle", "--type", "chat", "--type", "code").Data(t)
		cov := out["coverage"].(map[string]any)
		assert.Equal(t, float64(1), cov["workers_queried"])
		assert.Equal(t, float64(0), cov["workers_succeeded"], "a worker that failed in any domain must not also count as succeeded")
		assert.Equal(t, float64(1), cov["workers_failed"])
	})

	t.Run("SCAN-25 inline filters branch ext case word are translated", func(t *testing.T) {
		var gotReviewBranch string
		var gotCodeGlobs []string
		var gotCodeCase leapmuxv1.SearchCaseMode
		var gotCodeWholeWord bool
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				switch method {
				case leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure:
					var req leapmuxv1.SearchReviewsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					gotReviewBranch = req.GetBranch()
				case leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure:
					var req leapmuxv1.SearchCodeRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					gotCodeGlobs = req.GetGlob()
					gotCodeCase = req.GetCommon().GetCaseMode()
					gotCodeWholeWord = req.GetCommon().GetWholeWord()
				}
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		_ = runControl(t, "search", "branch:feat/x ext:go case:sensitive word:true needle", "--type", "code", "--type", "review").Data(t)
		assert.Equal(t, "feat/x", gotReviewBranch)
		assert.True(t, slices.Contains(gotCodeGlobs, "**/*.go"), "ext:go must translate to glob **/*.go, got %v", gotCodeGlobs)
		assert.Equal(t, leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE, gotCodeCase)
		assert.True(t, gotCodeWholeWord)
	})

	t.Run("RIPPLE-4 search show supports artifact_group memory instructions/role chunked code and predecessor chat", func(t *testing.T) {
		var readOffsets []int64
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				switch method {
				case leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure:
					writeProtoResponse(w, &leapmuxv1.GetArtifactGroupTreeResponse{
						Group: &leapmuxv1.ArtifactGroupSummary{GroupId: "grp-1", Title: "Design Pack", Summary: "Specs"},
					})
				case leapmuxv1connect.WorkerMemoryServiceListMemoryProcedure:
					writeProtoResponse(w, &leapmuxv1.ListMemoryResponse{
						Instructions: []*leapmuxv1.MemoryInstructionsView{{
							Instructions: &leapmuxv1.MemoryInstructions{
								Level: &leapmuxv1.MemoryLevel{Level: &leapmuxv1.MemoryLevel_User{}},
								Text:  "Always test edge cases.",
							},
						}},
					})
				case leapmuxv1connect.WorkerMemoryServiceListMemoryRolesProcedure:
					writeProtoResponse(w, &leapmuxv1.ListMemoryRolesResponse{
						Roles: []*leapmuxv1.MemoryRoleView{{
							RoleId: "r-1",
							Role:   &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "Review carefully."},
						}},
					})
				case leapmuxv1connect.WorkerFileServiceReadFileProcedure:
					var req leapmuxv1.ReadFileRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					readOffsets = append(readOffsets, req.GetOffset())
					if req.GetOffset() == 0 {
						writeProtoResponse(w, &leapmuxv1.ReadFileResponse{
							Content:   []byte("line1\nline2\n"),
							TotalSize: 24,
						})
					} else {
						writeProtoResponse(w, &leapmuxv1.ReadFileResponse{
							Content:   []byte("line3\nline4\n"),
							TotalSize: 24,
						})
					}
				case leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure:
					var req leapmuxv1.GetAgentMessagesRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					if req.GetAgentId() == "ag-prev" && req.GetIncludeClosed() {
						writeProtoResponse(w, &leapmuxv1.GetAgentMessagesResponse{
							Messages: []*leapmuxv1.AgentChatMessage{{Id: "m-4", Seq: 4, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte(`{"content":"earlier attempt"}`)}},
						})
						return
					}
					writeProtoResponse(w, &leapmuxv1.GetAgentMessagesResponse{})
				default:
					_ = w.SendError(int32(codes.Unimplemented), method)
				}
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		grp := runControl(t, "search", "show", "artifact_group:grp-1").Data(t)
		assert.Equal(t, "Design Pack", grp["title"])

		ins := runControl(t, "search", "show", "memory:instructions:user").Data(t)
		assert.Contains(t, ins["text"], "Always test edge cases.")

		role := runControl(t, "search", "show", "memory:role:r-1").Data(t)
		assert.Contains(t, role["text"], "Review carefully.")

		codeRes := runControl(t, "search", "show", "code:worker-A:/big.go:4", "--context", "0").Data(t)
		assert.Equal(t, "line4", codeRes["content"])
		assert.GreaterOrEqual(t, len(readOffsets), 2, "chunked ReadFile must continue reading with Offset")

		chatRes := runControl(t, "search", "show", "chat:ag-prev:4").Data(t)
		msgs := chatRes["messages"].([]any)
		require.Len(t, msgs, 1, "open-tab failover predecessor locator must work without requiring manual --include-closed")
	})

	t.Run("HANDOFF-32 artifact search reports offline workers", func(t *testing.T) {
		disp := &unifiedSearchMockDispatcher{
			onCall: func(_ string, _ []byte, w channel.ResponseWriter) {
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-A", Online: true},
				{Id: "worker-offline", Online: false},
			},
		}
		h := startHubChannelHarness(t, hub, disp)
		d := harnessDispatcher(disp)
		d.Handle(leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
		h.managerForWorker("worker-A").SetDispatcher(d)

		res := runControl(t, "artifact", "search", "design", "--hub", h.url).Data(t)
		assert.Equal(t, false, res["complete"])
		cov := res["coverage"].(map[string]any)
		assert.Equal(t, []any{"worker-offline"}, cov["offline_workers"])
	})

	t.Run("HANDOFF-43 REMOVALS-8 DUPLICATION-30 agent search literal default sort and strict sort validation", func(t *testing.T) {
		var sawQueryMode leapmuxv1.SearchQueryMode
		var sawSort leapmuxv1.SearchSort
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				if method == leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure {
					var req leapmuxv1.SearchTranscriptsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					sawQueryMode = req.GetCommon().GetQueryMode()
					sawSort = req.GetCommon().GetSort()
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				_ = w.SendError(int32(codes.Unimplemented), method)
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		_ = runControl(t, "agent", "search", "[unclosed").Data(t)
		assert.Equal(t, leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL, sawQueryMode, "agent search without --regex must set SEARCH_QUERY_MODE_LITERAL")
		assert.Equal(t, leapmuxv1.SearchSort_SEARCH_SORT_NEWEST, sawSort, "agent search default sort must send SEARCH_SORT_NEWEST")

		bad := runControl(t, "agent", "search", "hello", "--sort", "bogus")
		bad.requireFailure(t, cli.CodeUsage)
	})

	t.Run("HANDOFF-8 streamWorkerSearchEvents does not deadlock on ctx cancel", func(t *testing.T) {
		disp := &unifiedSearchMockDispatcher{
			onCall: func(_ string, _ []byte, w channel.ResponseWriter) {
				// Bind stream and stall without sending End.
				release, ok := w.BindStream(noopStreamCtrl{})
				if ok {
					defer release()
				}
				time.Sleep(500 * time.Millisecond)
			},
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		c, err := control.NewLocalClient(os.Getenv(controlenv.SocketVariable), os.Getenv(controlenv.TokenVariable))
		require.NoError(t, err)

		done := make(chan error, 1)
		go func() {
			done <- streamWorkerSearchEvents(ctx, c, "worker-A", leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, &leapmuxv1.SearchTranscriptsRequest{
				Common: &leapmuxv1.SearchCommonQuery{RawQuery: "stall"},
			}, nil)
		}()
		select {
		case err := <-done:
			assert.Error(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("streamWorkerSearchEvents deadlocked after context cancellation")
		}
	})
}
