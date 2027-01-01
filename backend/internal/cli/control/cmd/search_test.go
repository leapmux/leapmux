package cmd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func sendMockSearchStream(w channel.ResponseWriter, hits []*leapmuxv1.SearchHit, end *leapmuxv1.SearchStreamEnd) {
	if len(hits) > 0 {
		raw, _ := proto.Marshal(&leapmuxv1.SearchStreamEvent{
			Event: &leapmuxv1.SearchStreamEvent_Hits{
				Hits: &leapmuxv1.SearchHitsBatch{Hits: hits},
			},
		})
		_ = w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: raw})
	}
	if end == nil {
		end = &leapmuxv1.SearchStreamEnd{Complete: true}
	}
	rawEnd, _ := proto.Marshal(&leapmuxv1.SearchStreamEvent{
		Event: &leapmuxv1.SearchStreamEvent_End{End: end},
	})
	_ = w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: rawEnd, End: true})
}

func sendMockSearchStreamError(w channel.ResponseWriter, code codes.Code, msg string) {
	_ = w.SendStream(context.Background(), channelwire.NewStreamError(int32(code), msg))
}

type unifiedSearchMockDispatcher struct {
	onCall func(method string, payload []byte, w channel.ResponseWriter)
}

func (d *unifiedSearchMockDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.onCall(req.GetMethod(), req.GetPayload(), w)
}

func TestUnifiedSearch_JSONFollowUpCoverageMaxBytesAndExitCode(t *testing.T) {
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			switch method {
			case leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure:
				var req leapmuxv1.SearchTranscriptsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				if req.GetCommon().GetStatsOnly() {
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{
						Complete: true,
						CorpusStats: &leapmuxv1.SearchCorpusStats{
							DocCount:      10,
							TotalTokenLen: 500,
						},
					})
					return
				}
				if req.GetCommon().GetRawQuery() == "no_such_hit" {
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
					Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
					HitId:       "chat:ag-closed:7",
					WorkerId:    "worker-A",
					Title:       "Closed Helper",
					Subtitle:    "#7 · reply",
					IsClosed:    true,
					TimestampMs: 1_700_000_000_000,
					Snippet: []*leapmuxv1.SearchTextSegment{
						{Text: "retry ", Matched: false},
						{Text: "backoff", Matched: true},
					},
					Target: &leapmuxv1.SearchHit_Chat{
						Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-closed", Seq: 7},
					},
				}}, &leapmuxv1.SearchStreamEnd{Complete: true, TotalEstimated: 1})
			default:
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			}
		},
	}
	hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// Closed chat follow-up includes --include-closed and --worker.
	out := runControl(t, "search", "backoff", "--type", "chat", "--include-closed").Data(t)
	hits := out["hits"].([]any)
	require.Len(t, hits, 1)
	hit := hits[0].(map[string]any)
	assert.Equal(t, "chat:ag-closed:7", hit["locator"])
	assert.Contains(t, hit["follow_up"], "--include-closed")
	assert.Contains(t, hit["follow_up"], "--worker worker-A")
	assert.Equal(t, true, out["complete"])

	// --exit-code returns exit code 1 when zero hits match.
	noHit := runControl(t, "search", "no_such_hit", "--type", "chat", "--exit-code")
	assert.Equal(t, 1, noHit.Code)

	// Quiet mode emits locators.
	quiet := runControlText(t, "search", "backoff", "--type", "chat", "-q")
	require.Equal(t, 0, quiet.Code)
	assert.Equal(t, "chat:ag-closed:7\n", quiet.Stdout)
}

func TestSearchStatusAndRebuildCommands(t *testing.T) {
	var lastAction leapmuxv1.SearchIndexAction
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			switch method {
			case leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure:
				writeProtoResponse(w, &leapmuxv1.GetSearchIndexStatusResponse{
					DocStore: &leapmuxv1.SearchIndexStoreStatus{
						State:           leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_READY,
						DiskBytes:       4096,
						QuotaBytes:      512 * 1024 * 1024,
						ProgressPercent: 100,
					},
					Domains: []*leapmuxv1.SearchIndexDomainStatus{{
						Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						DocCount: 42,
					}},
				})
			case leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure:
				var req leapmuxv1.ManageSearchIndexRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				lastAction = req.GetAction()
				writeProtoResponse(w, &leapmuxv1.ManageSearchIndexResponse{
					CodeStore: &leapmuxv1.SearchIndexStoreStatus{
						State:  leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_PAUSED,
						Paused: true,
					},
					Domains: []*leapmuxv1.SearchIndexDomainStatus{{
						Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
					}},
				})
			default:
				_ = w.SendError(int32(codes.Unimplemented), method)
			}
		},
	}
	hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	st := runControl(t, "search", "status", "--worker", "worker-A").Data(t)
	doms := st["domains"].([]any)
	require.Len(t, doms, 1)

	_ = runControl(t, "search", "rebuild", "--worker", "worker-A", "--domain", "code", "--action", "pause").Data(t)
	assert.Equal(t, leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE, lastAction)
}

func TestSearchArtifactCommandVersionsAll(t *testing.T) {
	var sawAllVersions bool
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			if method == leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure {
				var req leapmuxv1.SearchArtifactsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				sawAllVersions = req.GetAllVersions()
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
					Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
					HitId:    "artifact:a1:r1",
					WorkerId: "worker-A",
					Title:    "Design v1",
					Target: &leapmuxv1.SearchHit_Artifact{
						Artifact: &leapmuxv1.ArtifactHitTarget{ArtifactId: "a1", RevisionId: "r1", RevisionNumber: 1},
					},
				}}, &leapmuxv1.SearchStreamEnd{Complete: true})
				return
			}
			_ = w.SendError(int32(codes.Unimplemented), method)
		},
	}
	hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	res := runControl(t, "artifact", "search", "design", "--versions", "all").Data(t)
	assert.True(t, sawAllVersions)
	assert.Len(t, res["hits"].([]any), 1)
}

func TestUnifiedSearch_Rev5_HistoricalAttemptAndFiveAnchorReviews(t *testing.T) {
	var sawWorkspaceID string
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			switch method {
			case leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure:
				var req leapmuxv1.SearchTranscriptsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				if req.GetCommon().GetStatsOnly() {
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
					Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
					HitId:       "chat:ag-prev:4",
					WorkerId:    "worker-A",
					Title:       "Attempt 1",
					Subtitle:    "#4 · reply",
					IsClosed:    false,
					TimestampMs: 1_700_000_000_000,
					Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "needle", Matched: true}},
					Target: &leapmuxv1.SearchHit_Chat{
						Chat: &leapmuxv1.ChatHitTarget{
							AgentId:             "ag-prev",
							Seq:                 4,
							IsHistoricalAttempt: true,
							LiveAgentId:         "ag-live",
						},
					},
				}}, &leapmuxv1.SearchStreamEnd{Complete: true, TotalEstimated: 1})
			case leapmuxv1connect.WorkerSearchServiceSearchReviewsProcedure:
				var req leapmuxv1.SearchReviewsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				sawWorkspaceID = req.GetWorkspaceId()
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
						HitId:       "review:c-diff",
						WorkerId:    "worker-A",
						Title:       "pkg/a.go",
						Subtitle:    "Diff",
						TimestampMs: 1_700_000_000_003,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "needle diff", Matched: true}},
						Target: &leapmuxv1.SearchHit_Review{
							Review: &leapmuxv1.ReviewHitTarget{
								CommentId:       "c-diff",
								RepoRoot:        "/repo",
								FilePath:        "pkg/a.go",
								AttachmentNames: []string{"trace.png"},
								Anchor: &leapmuxv1.ReviewCommentAnchor{
									Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{
										FileDiff: &leapmuxv1.FileDiffAnchor{
											OldStartLine: 19,
											NewStartLine: 0,
										},
									},
								},
							},
						},
					},
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
						HitId:       "review:c-art",
						WorkerId:    "worker-A",
						Title:       "Plan · Diagram",
						Subtitle:    "Artifact",
						TimestampMs: 1_700_000_000_002,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "needle art", Matched: true}},
						Target: &leapmuxv1.SearchHit_Review{
							Review: &leapmuxv1.ReviewHitTarget{
								CommentId: "c-art",
								Anchor: &leapmuxv1.ReviewCommentAnchor{
									Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
										Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-7"},
									},
								},
							},
						},
					},
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW,
						HitId:       "review:c-chat",
						WorkerId:    "worker-A",
						Title:       "Planner",
						Subtitle:    "Chat",
						TimestampMs: 1_700_000_000_001,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "needle chat", Matched: true}},
						Target: &leapmuxv1.SearchHit_Review{
							Review: &leapmuxv1.ReviewHitTarget{
								CommentId: "c-chat",
								Anchor: &leapmuxv1.ReviewCommentAnchor{
									Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
										ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "ag-9", MessageSeq: 12},
									},
								},
							},
						},
					},
					{
						Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_REVIEW, HitId: "review:c-term", WorkerId: "worker-A", Title: "Build",
						Subtitle: "Terminal selection", TimestampMs: 1_700_000_000_000,
						Snippet: []*leapmuxv1.SearchTextSegment{{Text: "needle terminal", Matched: true}},
						Target: &leapmuxv1.SearchHit_Review{Review: &leapmuxv1.ReviewHitTarget{
							CommentId: "c-term",
							Anchor: &leapmuxv1.ReviewCommentAnchor{Target: &leapmuxv1.ReviewCommentAnchor_Terminal{
								Terminal: &leapmuxv1.TerminalAnchor{TerminalId: "term-1", TerminalTitle: "Build", LineCount: 1},
							}},
						}},
					},
				}, &leapmuxv1.SearchStreamEnd{Complete: true, TotalEstimated: 4})
			default:
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			}
		},
	}
	hub := &recordingHub{
		workers:    []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		workspaces: []*leapmuxv1.Workspace{{Id: "ws-42"}},
	}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// Historical failover attempt: is_closed=false still adds --include-closed + --worker in follow_up.
	chatOut := runControl(t, "search", "needle", "--type", "chat").Data(t)
	chatHits := chatOut["hits"].([]any)
	require.Len(t, chatHits, 1)
	chatHit := chatHits[0].(map[string]any)
	assert.Equal(t, true, chatHit["is_historical_attempt"])
	assert.Equal(t, "ag-live", chatHit["live_agent_id"])
	assert.Contains(t, chatHit["follow_up"], "--include-closed")
	assert.Contains(t, chatHit["follow_up"], "--worker worker-A")

	chatText := runControlText(t, "search", "needle", "--type", "chat")
	require.Equal(t, 0, chatText.Code)
	assert.Contains(t, chatText.Stdout, "Earlier attempt")

	// 5-anchor reviews: workspace_id forwarded, locators & anchor_kind & attachment_names serialized.
	revOut := runControl(t, "search", "needle", "--type", "review", "--workspace", "ws-42").Data(t)
	assert.Equal(t, "ws-42", sawWorkspaceID)
	revHits := revOut["hits"].([]any)
	require.Len(t, revHits, 4)

	byID := make(map[string]map[string]any, len(revHits))
	for _, raw := range revHits {
		m := raw.(map[string]any)
		byID[m["hit_id"].(string)] = m
	}
	assert.Equal(t, "file_diff", byID["review:c-diff"]["anchor_kind"])
	assert.Equal(t, "review:/repo:pkg/a.go:19", byID["review:c-diff"]["locator"])
	assert.Equal(t, []any{"trace.png"}, byID["review:c-diff"]["attachment_names"])
	assert.Equal(t, "artifact", byID["review:c-art"]["anchor_kind"])
	assert.Equal(t, "review:artifact:art-7:c-art", byID["review:c-art"]["locator"])
	assert.Equal(t, "chat_message", byID["review:c-chat"]["anchor_kind"])
	assert.Equal(t, "review:chat:ag-9:12:c-chat", byID["review:c-chat"]["locator"])
	assert.Equal(t, "terminal", byID["review:c-term"]["anchor_kind"])
	assert.Equal(t, "review:terminal:term-1:c-term", byID["review:c-term"]["locator"])

	revText := runControlText(t, "search", "needle", "--type", "review", "--workspace", "ws-42")
	require.Equal(t, 0, revText.Code)
	assert.Contains(t, revText.Stdout, "attachments: trace.png")
}

func TestUnifiedSearch_VC5_InTabWorkspaceScopeAndEmptyWorkspaceCodeSkip(t *testing.T) {
	t.Run("in-tab search without --workspace filters ListTabs to current workspace and does not leak other workspaces", func(t *testing.T) {
		selfID := fullTestID("ag-self-ws")
		otherID := fullTestID("ag-other-ws")
		var mu sync.Mutex
		var sawRoots []string

		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				switch method {
				case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
					writeProtoResponse(w, &leapmuxv1.ListAgentsResponse{
						Agents: []*leapmuxv1.AgentInfo{
							{Id: selfID, WorkingDir: "/repo/current"},
							{Id: otherID, WorkingDir: "/repo/other"},
						},
					})
				case leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure:
					var req leapmuxv1.SearchCodeRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					mu.Lock()
					sawRoots = append(sawRoots, req.GetRoots()...)
					mu.Unlock()
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
				default:
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
				}
			},
		}
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
			workspaces: []*leapmuxv1.Workspace{
				{Id: "ws-current"},
				{Id: "ws-other"},
			},
			locateTab: &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID},
				WorkerId:    "worker-A",
				WorkspaceId: "ws-current",
			},
			tabs: []*leapmuxv1.WorkspaceTab{
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID},
					WorkerId:    "worker-A",
					WorkspaceId: "ws-current",
				},
				{
					Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: otherID},
					WorkerId:    "worker-A",
					WorkspaceId: "ws-other",
				},
			},
		}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.TabTypeVariable, "agent")
		t.Setenv(controlenv.TabIDVariable, selfID)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		t.Setenv(controlenv.WorkingDirVariable, "/repo/current")

		_ = runControl(t, "search", "needle", "--type", "code").Data(t)

		var sawListTabsWS []string
		for _, call := range hub.recordedListCalls() {
			if call.procedure == leapmuxv1connect.WorkspaceServiceListTabsProcedure {
				sawListTabsWS = call.workspaceIDs
			}
		}
		assert.Equal(t, []string{"ws-current"}, sawListTabsWS, "in-tab search must pass current workspace ID to ListTabs")
		assert.Equal(t, []string{"/repo/current"}, sawRoots, "in-tab search must not leak roots from other workspaces")
	})

	t.Run("empty workspace skips all Workers for CODE instead of Worker-wide discovery", func(t *testing.T) {
		var codeCalls atomic.Int32
		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, _ []byte, w channel.ResponseWriter) {
				if method == leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure {
					codeCalls.Add(1)
				}
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
		hub := &recordingHub{
			workers:    []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-empty"}},
			tabs:       []*leapmuxv1.WorkspaceTab{},
		}
		h := startHubChannelHarness(t, hub, disp)
		d := harnessDispatcher(disp)
		d.Handle(leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
		h.managerForWorker("worker-A").SetDispatcher(d)

		_ = runControl(t, "search", "needle", "--type", "code", "--workspace", "ws-empty", "--hub", h.url).Data(t)
		assert.Zero(t, codeCalls.Load(), "empty workspace must skip CODE search on all Workers instead of sending empty roots")
	})
}

func TestUnifiedSearch_VC7_OfflineWorkerCoverageAndRequireComplete(t *testing.T) {
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, _ []byte, w channel.ResponseWriter) {
			sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
				Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
				HitId:    "chat:ag-1:1",
				WorkerId: "worker-A",
				Title:    "Online Hit",
				Snippet:  []*leapmuxv1.SearchTextSegment{{Text: "needle", Matched: true}},
				Target:   &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-1", Seq: 1}},
			}}, &leapmuxv1.SearchStreamEnd{Complete: true})
		},
	}
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{
			{Id: "worker-A", Online: true},
			{Id: "worker-off", Online: false},
		},
	}
	h := startHubChannelHarness(t, hub, disp)
	d := harnessDispatcher(disp)
	d.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, disp.DispatchWith)
	h.managerForWorker("worker-A").SetDispatcher(d)

	out := runControl(t, "search", "needle", "--type", "chat", "--hub", h.url).Data(t)
	assert.Equal(t, false, out["complete"])
	cov, ok := out["coverage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, false, cov["complete"])
	assert.Equal(t, []any{"worker-off"}, cov["offline_workers"])
	assert.NotEmpty(t, cov["warnings"])

	reqComplete := runControl(t, "search", "needle", "--type", "chat", "--require-complete", "--hub", h.url)
	reqComplete.requireFailure(t, cli.CodeUnavailable)
	assert.Equal(t, cli.ExitUnavailable, reqComplete.Code)
}

func TestUnifiedSearch_VC8_StreamNDJSONSynchronizedAndCapsLimitAndMaxBytes(t *testing.T) {
	makeDisp := func(wid string) *unifiedSearchMockDispatcher {
		return &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				if method != leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure {
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				var req leapmuxv1.SearchTranscriptsRequest
				_ = proto.Unmarshal(payload, &req)
				if req.GetCommon().GetStatsOnly() {
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true, CorpusStats: &leapmuxv1.SearchCorpusStats{DocCount: 10, TotalTokenLen: 100}})
					return
				}
				hits := make([]*leapmuxv1.SearchHit, 0, 8)
				for i := 1; i <= 8; i++ {
					hits = append(hits, &leapmuxv1.SearchHit{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						HitId:       wid + ":hit:" + string(rune('0'+i)),
						WorkerId:    wid,
						Title:       "Agent " + wid,
						Subtitle:    "reply",
						TimestampMs: 1_700_000_000_000 + int64(i),
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: strings.Repeat("needle ", 8), Matched: true}},
						Target:      &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-" + wid, Seq: int64(i)}},
					})
				}
				sendMockSearchStream(w, hits, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
	}
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{
			{Id: "worker-A", Online: true},
			{Id: "worker-B", Online: true},
		},
	}
	dispA := makeDisp("worker-A")
	dispB := makeDisp("worker-B")
	h := startHubChannelHarness(t, hub, dispA)
	dA := harnessDispatcher(dispA)
	dA.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, dispA.DispatchWith)
	h.managerForWorker("worker-A").SetDispatcher(dA)
	dB := harnessDispatcher(dispB)
	dB.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, dispB.DispatchWith)
	h.managerForWorker("worker-B").SetDispatcher(dB)

	// Cross-Worker --limit 5 must cap streamed NDJSON lines at 5.
	resLimit := runControlText(t, "search", "needle", "--type", "chat", "--stream", "--format", "ndjson", "--limit", "5", "--hub", h.url)
	require.Equal(t, cli.ExitOK, resLimit.Code, resLimit.Stderr)
	lines := strings.Split(strings.TrimRight(resLimit.Stdout, "\n"), "\n")
	require.Len(t, lines, 5, "streamed NDJSON must enforce cross-Worker --limit")
	for _, line := range lines {
		var obj map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &obj), "each streamed NDJSON line must be valid JSON")
	}

	// --max-bytes must cap cumulative serialized NDJSON bytes.
	resBytes := runControlText(t, "search", "needle", "--type", "chat", "--stream", "--format", "ndjson", "--max-bytes", "600", "--hub", h.url)
	require.Equal(t, cli.ExitOK, resBytes.Code, resBytes.Stderr)
	assert.LessOrEqual(t, len(resBytes.Stdout), 600, "streamed NDJSON must honor --max-bytes")
	assert.NotEmpty(t, resBytes.Stdout)
}

func TestUnifiedSearch_VC6_ShowAllLocatorsAndCodeContext(t *testing.T) {
	agID := fullTestID("ag-show-chat")
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			switch method {
			case leapmuxv1connect.WorkerAgentServiceGetAgentMessagesProcedure:
				var req leapmuxv1.GetAgentMessagesRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				reply := "chat show body"
				writeProtoResponse(w, &leapmuxv1.GetAgentMessagesResponse{
					Messages: []*leapmuxv1.AgentChatMessage{{
						Id:        "m-42",
						Seq:       42,
						Source:    leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
						ReplyText: &reply,
						Content:   []byte(`{"text":"chat show body"}`),
					}},
				})
			case leapmuxv1connect.WorkerFileServiceReadFileProcedure:
				writeProtoResponse(w, &leapmuxv1.ReadFileResponse{
					Content: []byte("line1\nline2\nline3\nline4\nline5\nline6\nline7\n"),
				})
			case leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure:
				var req leapmuxv1.GetArtifactRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				writeProtoResponse(w, &leapmuxv1.GetArtifactResponse{
					Chunk:     []byte("# Architecture Plan\nDetails here."),
					TotalSize: uint64(len("# Architecture Plan\nDetails here.")),
					View: &leapmuxv1.ArtifactRevisionView{
						Revision: &leapmuxv1.ArtifactRevision{
							Ref:   req.GetAddress().GetRef(),
							Title: "Architecture Plan",
						},
					},
				})
			case leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure:
				var req leapmuxv1.GetArtifactGroupTreeRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				writeProtoResponse(w, &leapmuxv1.GetArtifactGroupTreeResponse{
					Group: &leapmuxv1.ArtifactGroupSummary{
						GroupId: req.GetAddress().GetRef().GetGroupId(),
						Title:   "Release Bundle",
						Summary: "All reports",
					},
					Nodes: []*leapmuxv1.ArtifactGroupNode{{
						Entry: &leapmuxv1.ArtifactGroupNode_Artifact{
							Artifact: &leapmuxv1.ArtifactSummary{
								Latest: &leapmuxv1.ArtifactRevisionView{
									Revision: &leapmuxv1.ArtifactRevision{
										Ref:   &leapmuxv1.ArtifactRef{ArtifactId: "art-1", RevisionId: "rev-1"},
										Title: "Report 1",
									},
								},
							},
						},
					}},
				})
			case leapmuxv1connect.WorkerMemoryServiceGetMemoryEntryProcedure:
				var req leapmuxv1.GetMemoryEntryRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				writeProtoResponse(w, &leapmuxv1.GetMemoryEntryResponse{
					Entry: &leapmuxv1.MemoryEntryView{
						EntryId:  req.GetEntryId(),
						Revision: 3,
						Entry: &leapmuxv1.MemoryEntry{
							Title: "Retry Policy",
							Text:  "Always add jitter to backoff.",
						},
					},
				})
			case leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure:
				writeProtoResponse(w, &leapmuxv1.ListReviewDraftCommentsResponse{
					Comments: []*leapmuxv1.ReviewDraftComment{
						{
							Id:       "c-file-1",
							RepoRoot: "/repo",
							Body:     "Check bounds on line 19",
							Anchor: &leapmuxv1.ReviewCommentAnchor{
								Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{
									FileDiff: &leapmuxv1.FileDiffAnchor{FilePath: "pkg/a.go", NewStartLine: 19},
								},
							},
						},
						{
							Id:          "c-art-7",
							WorkspaceId: "ws-1",
							Body:        "Tighten diagram caption",
							Anchor: &leapmuxv1.ReviewCommentAnchor{
								Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
									Artifact: &leapmuxv1.ArtifactAnchor{ArtifactId: "art-7"},
								},
							},
						},
						{
							Id:          "c-chat-7",
							WorkspaceId: "ws-1",
							Body:        "Why not retry?",
							Anchor: &leapmuxv1.ReviewCommentAnchor{
								Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
									ChatMessage: &leapmuxv1.ChatMessageAnchor{AgentId: "ag-7"},
								},
							},
						},
						{
							Id:          "c-term-7",
							WorkspaceId: "ws-1",
							Body:        "Why does it stop?",
							Anchor: &leapmuxv1.ReviewCommentAnchor{
								Target: &leapmuxv1.ReviewCommentAnchor_Terminal{
									Terminal: &leapmuxv1.TerminalAnchor{TerminalId: "term-7", TerminalTitle: "Build", LineCount: 1},
								},
							},
						},
					},
				})
			case leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure:
				var req leapmuxv1.GetAutomationRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				writeProtoResponse(w, &leapmuxv1.GetAutomationResponse{
					Automation: &leapmuxv1.Automation{
						AutomationId: req.GetAutomationId(),
						Name:         "Nightly Audit",
					},
					Spec: &leapmuxv1.AutomationSpec{
						Name:        "Nightly Audit",
						Instruction: "Run security checks.",
					},
				})
			default:
				_ = w.SendError(int32(codes.Unimplemented), method)
			}
		},
	}
	hub := &recordingHub{
		workers:    []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		workspaces: []*leapmuxv1.Workspace{{Id: "ws-1"}},
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agID},
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
	}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// 1. chat:<agent>:<seq>
	chatData := runControl(t, "search", "show", "chat:"+agID+":42").Data(t)
	require.Len(t, chatData["messages"].([]any), 1)

	// 2. code:<worker>:<path>:<line> honors <line> and --context.
	codeData := runControl(t, "search", "show", "code:worker-A:/repo/main.go:4", "--context", "1").Data(t)
	assert.Equal(t, float64(4), codeData["line"])
	assert.Equal(t, float64(3), codeData["start_line"])
	assert.Equal(t, float64(5), codeData["end_line"])
	assert.Equal(t, "line3\nline4\nline5", codeData["content"])

	// 3. artifact:<id>:<rev>
	artData := runControl(t, "search", "show", "artifact:art-1:rev-2").Data(t)
	assert.Equal(t, "art-1", artData["artifact_id"])
	assert.Equal(t, "rev-2", artData["revision_id"])
	assert.Contains(t, artData["content"], "Architecture Plan")

	// 4. artifact-group:<group_id>
	grpData := runControl(t, "search", "show", "artifact-group:grp-9").Data(t)
	assert.Equal(t, "grp-9", grpData["group_id"])
	assert.Equal(t, "Release Bundle", grpData["title"])
	assert.Len(t, grpData["items"].([]any), 1)

	// 5. memory:<entry_id> (including documented example memory:8f2k)
	memData := runControl(t, "search", "show", "memory:8f2k").Data(t)
	assert.Equal(t, "8f2k", memData["entry_id"])
	assert.Equal(t, "Retry Policy", memData["title"])
	assert.Contains(t, memData["text"], "jitter")

	// 6. review: a file with a line, each other kind of anchor, and a comment ID alone
	for locator, commentID := range map[string]string{
		"review:/repo:pkg/a.go:19":        "c-file-1",
		"review:/repo:pkg/a.go":           "c-file-1",
		"review:artifact:art-7:c-art-7":   "c-art-7",
		"review:chat:ag-7:12:c-chat-7":    "c-chat-7",
		"review:terminal:term-7:c-term-7": "c-term-7",
		"review:c-art-7":                  "c-art-7",
	} {
		comments := runControl(t, "search", "show", locator).Data(t)["comments"].([]any)
		require.Len(t, comments, 1, locator)
		assert.Equal(t, commentID, comments[0].(map[string]any)["id"], locator)
	}
	for _, locator := range []string{"review:artifact:c-art-7", "review:chat:", "review:terminal", "review:artifact"} {
		runControl(t, "search", "show", locator).requireFailure(t, cli.CodeNotFound)
	}

	// 7. automation:<id>
	autoData := runControl(t, "search", "show", "automation:auto-42").Data(t)
	assert.Equal(t, "auto-42", autoData["automation_id"])
	assert.Equal(t, "Nightly Audit", autoData["name"])
	assert.Equal(t, "Run security checks.", autoData["instruction"])

	// 8. Invalid locators rejected with CodeUsage.
	for _, bad := range []string{
		"nocolon",
		"unknown:123",
		"chat:ag-1:notanumber",
		"code:worker-A:/repo/main.go:0",
		"code:worker-A:/repo/main.go:abc",
		"artifact:",
		"artifact-group:",
		"memory:",
		"review:",
		"automation:",
	} {
		runControl(t, "search", "show", bad).requireFailure(t, cli.CodeUsage)
	}
}

func TestUnifiedSearch_VC9_ANSIHighlightAndVC10_FlagsCursorAndEverywhere(t *testing.T) {
	t.Run("ANSI highlighting with --color always vs --color never, --query-file -, --exit-code >=1, --max-bytes JSON, and --everywhere", func(t *testing.T) {
		selfID := fullTestID("ag-self-ev")
		var mu sync.Mutex
		var lastQuery string
		var lastWorkspaceID string

		disp := &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				if method != leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure {
					sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
					return
				}
				var req leapmuxv1.SearchTranscriptsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				mu.Lock()
				lastQuery = req.GetCommon().GetRawQuery()
				lastWorkspaceID = req.GetWorkspaceId()
				mu.Unlock()
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						HitId:       "chat:ag-1:1",
						WorkerId:    "worker-A",
						Title:       "Hit One",
						Subtitle:    "#1 · reply",
						TimestampMs: 1_700_000_000_002,
						Snippet: []*leapmuxv1.SearchTextSegment{
							{Text: "before ", Matched: false},
							{Text: "matchedTerm", Matched: true},
							{Text: " after", Matched: false},
						},
						Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-1", Seq: 1}},
					},
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						HitId:       "chat:ag-1:2",
						WorkerId:    "worker-A",
						Title:       "Hit Two",
						Subtitle:    "#2 · reply",
						TimestampMs: 1_700_000_000_001,
						Snippet: []*leapmuxv1.SearchTextSegment{
							{Text: strings.Repeat("padding ", 40), Matched: false},
						},
						Target: &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-1", Seq: 2}},
					},
				}, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
		hub := &recordingHub{
			workers:    []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
			workspaces: []*leapmuxv1.Workspace{{Id: "ws-tab"}},
			locateTab: &leapmuxv1.WorkspaceTab{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID},
				WorkerId:    "worker-A",
				WorkspaceId: "ws-tab",
			},
		}
		startSpawnIPC(t, hub, disp)
		t.Setenv(controlenv.TabTypeVariable, "agent")
		t.Setenv(controlenv.TabIDVariable, selfID)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		// VC-9: --color always wraps matched segment in ANSI highlight; --color never omits ANSI escapes.
		colored := runControlText(t, "search", "matchedTerm", "--type", "chat", "--color", "always")
		require.Equal(t, cli.ExitOK, colored.Code, colored.Stderr)
		assert.Contains(t, colored.Stdout, "\x1b[1;33mmatchedTerm\x1b[0m")

		plain := runControlText(t, "search", "matchedTerm", "--type", "chat", "--color", "never")
		require.Equal(t, cli.ExitOK, plain.Code, plain.Stderr)
		assert.NotContains(t, plain.Stdout, "\x1b[")
		assert.Contains(t, plain.Stdout, "before matchedTerm after")

		// In-tab default scopes to ws-tab; --everywhere clears workspace_id.
		_ = runControl(t, "search", "matchedTerm", "--type", "chat").Data(t)
		assert.Equal(t, "ws-tab", lastWorkspaceID)

		_ = runControl(t, "search", "matchedTerm", "--type", "chat", "--everywhere").Data(t)
		assert.Empty(t, lastWorkspaceID)

		// --exit-code returns 0 when >=1 hits match.
		hasHit := runControl(t, "search", "matchedTerm", "--type", "chat", "--exit-code")
		assert.Equal(t, cli.ExitOK, hasHit.Code)

		// --query-file - reads query from stdin.
		stdinRes := runControlIn(t, "stdin_query_token\n", "search", "--query-file", "-", "--type", "chat", "--json")
		require.Equal(t, cli.ExitOK, stdinRes.Code, stdinRes.Stderr)
		assert.Equal(t, "stdin_query_token", lastQuery)

		// --max-bytes in JSON mode truncates hits to fit the byte ceiling.
		capped := runControl(t, "search", "matchedTerm", "--type", "chat", "--max-bytes", "650").Data(t)
		assert.Equal(t, true, capped["truncated"])
		assert.Equal(t, true, capped["more"])
		assert.Less(t, len(capped["hits"].([]any)), 2)
	})

	t.Run("composite --cursor forwards per-Worker cursors and global_corpus_stats on page 2", func(t *testing.T) {
		var mu sync.Mutex
		page2Cursors := map[string]string{}
		page2GlobalDocs := map[string]uint64{}

		makeDisp := func(wid, nextCur string, docs uint64) *unifiedSearchMockDispatcher {
			return &unifiedSearchMockDispatcher{
				onCall: func(method string, payload []byte, w channel.ResponseWriter) {
					if method != leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure {
						sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
						return
					}
					var req leapmuxv1.SearchTranscriptsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					if req.GetCommon().GetStatsOnly() {
						sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{
							Complete:    true,
							CorpusStats: &leapmuxv1.SearchCorpusStats{DocCount: docs, TotalTokenLen: docs * 10},
						})
						return
					}
					if cur := req.GetCommon().GetCursor(); cur != "" {
						mu.Lock()
						page2Cursors[wid] = cur
						page2GlobalDocs[wid] = req.GetCommon().GetGlobalCorpusStats().GetDocCount()
						mu.Unlock()
					}
					sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						HitId:       "chat:" + wid + ":1",
						WorkerId:    wid,
						Title:       wid,
						TimestampMs: 1_700_000_000_000,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "cursor_hit", Matched: true}},
						Target:      &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-" + wid, Seq: 1}},
					}}, &leapmuxv1.SearchStreamEnd{
						Complete:   true,
						HasMore:    true,
						NextCursor: nextCur,
					})
				},
			}
		}

		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "worker-A", Online: true},
				{Id: "worker-B", Online: true},
			},
		}
		dispA := makeDisp("worker-A", "cur-A-2", 10)
		dispB := makeDisp("worker-B", "cur-B-2", 25)
		h := startHubChannelHarness(t, hub, dispA)
		dA := harnessDispatcher(dispA)
		dA.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, dispA.DispatchWith)
		h.managerForWorker("worker-A").SetDispatcher(dA)
		dB := harnessDispatcher(dispB)
		dB.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, dispB.DispatchWith)
		h.managerForWorker("worker-B").SetDispatcher(dB)

		p1 := runControl(t, "search", "cursor_hit", "--type", "chat", "--limit", "2", "--hub", h.url).Data(t)
		nextCur, _ := p1["next_cursor"].(string)
		require.NotEmpty(t, nextCur, "page 1 must emit a composite next_cursor")

		_ = runControl(t, "search", "cursor_hit", "--type", "chat", "--limit", "2", "--cursor", nextCur, "--hub", h.url).Data(t)
		assert.Equal(t, "cur-A-2", page2Cursors["worker-A"])
		assert.Equal(t, "cur-B-2", page2Cursors["worker-B"])
		assert.Equal(t, uint64(35), page2GlobalDocs["worker-A"], "page 2 must forward merged global_corpus_stats")
		assert.Equal(t, uint64(35), page2GlobalDocs["worker-B"], "page 2 must forward merged global_corpus_stats")
	})
}

func TestUnifiedSearch_SD1_PerDomainBM25StatsNotCrossContaminated(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, _ []byte, w channel.ResponseWriter) {
			switch method {
			case leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure:
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						HitId:       "chat:ag-1:common",
						WorkerId:    "worker-A",
						Title:       "Common Chat",
						TimestampMs: nowMs,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "common_chat", Matched: true}},
						Target:      &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-1", Seq: 1}},
						Stats: &leapmuxv1.SearchHitStats{
							MatchTier:   1,
							DocTokenLen: 100,
							TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: "common_chat", Count: 1}},
						},
					},
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						HitId:       "chat:ag-1:rare",
						WorkerId:    "worker-A",
						Title:       "Rare Chat",
						TimestampMs: nowMs,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "rare_chat", Matched: true}},
						Target:      &leapmuxv1.SearchHit_Chat{Chat: &leapmuxv1.ChatHitTarget{AgentId: "ag-1", Seq: 2}},
						Stats: &leapmuxv1.SearchHitStats{
							MatchTier:   1,
							DocTokenLen: 100,
							TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: "rare_chat", Count: 1}},
						},
					},
				}, &leapmuxv1.SearchStreamEnd{
					Complete: true,
					CorpusStats: &leapmuxv1.SearchCorpusStats{
						DocCount:      100,
						TotalTokenLen: 10000,
						DocFreqs: []*leapmuxv1.SearchTermCount{
							{Term: "rare_chat", Count: 1},
							{Term: "common_chat", Count: 80},
						},
					},
				})
			case leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure:
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{
					{
						Domain:      leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
						HitId:       "artifact:a1:r1",
						WorkerId:    "worker-A",
						Title:       "Artifact",
						TimestampMs: nowMs,
						Snippet:     []*leapmuxv1.SearchTextSegment{{Text: "rare_chat", Matched: true}},
						Target:      &leapmuxv1.SearchHit_Artifact{Artifact: &leapmuxv1.ArtifactHitTarget{ArtifactId: "a1", RevisionId: "r1"}},
						Stats: &leapmuxv1.SearchHitStats{
							MatchTier:   1,
							DocTokenLen: 100,
							TermFreqs:   []*leapmuxv1.SearchTermCount{{Term: "rare_chat", Count: 1}},
						},
					},
				}, &leapmuxv1.SearchStreamEnd{
					Complete: true,
					CorpusStats: &leapmuxv1.SearchCorpusStats{
						DocCount:      1000,
						TotalTokenLen: 100000,
						DocFreqs: []*leapmuxv1.SearchTermCount{
							{Term: "rare_chat", Count: 900},
							{Term: "common_chat", Count: 1},
						},
					},
				})
			default:
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			}
		},
	}
	hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	out := runControl(t, "search", "rare_chat OR common_chat", "--type", "chat", "--type", "artifact").Data(t)
	hits := out["hits"].([]any)
	require.Len(t, hits, 3)

	var chatOrder []string
	for _, raw := range hits {
		m := raw.(map[string]any)
		if m["domain"] == "chat" {
			chatOrder = append(chatOrder, m["hit_id"].(string))
		}
	}
	assert.Equal(t, []string{"chat:ag-1:rare", "chat:ag-1:common"}, chatOrder,
		"CHAT hits must be scored with CHAT corpus stats without ARTIFACT corpus stats flipping their IDF order")
}

func TestUnifiedSearch_SD2_InlineFiltersMergedIntoDomainRequests(t *testing.T) {
	var (
		mu          sync.Mutex
		chatReq     *leapmuxv1.SearchTranscriptsRequest
		codeReq     *leapmuxv1.SearchCodeRequest
		artifactReq *leapmuxv1.SearchArtifactsRequest
		memoryReq   *leapmuxv1.SearchMemoryRequest
	)
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			mu.Lock()
			switch method {
			case leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure:
				var req leapmuxv1.SearchTranscriptsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				chatReq = &req
			case leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure:
				var req leapmuxv1.SearchCodeRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				codeReq = &req
			case leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure:
				var req leapmuxv1.SearchArtifactsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				artifactReq = &req
			case leapmuxv1connect.WorkerSearchServiceSearchMemoryProcedure:
				var req leapmuxv1.SearchMemoryRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				memoryReq = &req
			}
			mu.Unlock()
			sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
		},
	}
	hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
	startSpawnIPC(t, hub, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	q := "needle in:reply part:tool_output path:src/** -path:vendor/** lang:go kind:markdown level:user provider:claude since:2026-01-01T00:00:00Z before:2026-12-31T23:59:59Z sort:newest"
	_ = runControl(t,
		"search", q,
		"--type", "chat", "--type", "code", "--type", "artifact", "--type", "memory",
		"--in", "prompt",
		"--glob", "cmd/**",
		"--lang", "ts",
		"--kind", "html",
		"--level", "workspace:ws-1",
		"--provider", "codex",
	).Data(t)

	require.NotNil(t, chatReq)
	assert.ElementsMatch(t, []string{"prompt", "reply", "tool_output"}, chatReq.GetParts())
	assert.ElementsMatch(t, []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, chatReq.GetProviders())
	assert.Equal(t, "2026-01-01T00:00:00.000Z", chatReq.GetCommon().GetSinceRfc3339())
	assert.Equal(t, "2026-12-31T23:59:59.000Z", chatReq.GetCommon().GetBeforeRfc3339())
	assert.Equal(t, leapmuxv1.SearchSort_SEARCH_SORT_NEWEST, chatReq.GetCommon().GetSort())

	require.NotNil(t, codeReq)
	assert.ElementsMatch(t, []string{"cmd/**", "src/**"}, codeReq.GetGlob())
	assert.ElementsMatch(t, []string{"vendor/**"}, codeReq.GetExcludeGlob())
	assert.ElementsMatch(t, []string{"ts", "go"}, codeReq.GetLanguages())

	require.NotNil(t, artifactReq)
	assert.ElementsMatch(t, []leapmuxv1.ArtifactKind{
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
	}, artifactReq.GetKinds())

	require.NotNil(t, memoryReq)
	assert.ElementsMatch(t, []string{"workspace:ws-1", "user"}, memoryReq.GetLevels())

	// Explicit CLI --sort overrides inline sort:, and --literal does not extract inline filters.
	chatReq = nil
	_ = runControl(t, "search", "needle sort:newest", "--type", "chat", "--sort", "oldest").Data(t)
	require.NotNil(t, chatReq)
	assert.Equal(t, leapmuxv1.SearchSort_SEARCH_SORT_OLDEST, chatReq.GetCommon().GetSort())

	chatReq = nil
	_ = runControl(t, "search", "in:reply sort:newest", "--type", "chat", "--literal").Data(t)
	require.NotNil(t, chatReq)
	assert.Empty(t, chatReq.GetParts())
	assert.Equal(t, leapmuxv1.SearchSort_SEARCH_SORT_BEST, chatReq.GetCommon().GetSort())
}

func TestUnifiedSearch_SD3_WorkerWithExplicitWorkspacePreservesWorkspace(t *testing.T) {
	selfID := fullTestID("ag-self-sd3")
	var (
		mu             sync.Mutex
		queriedWorkers []string
		gotWorkspaceID string
		gotActiveWS    string
	)
	makeDisp := func(wid string) *unifiedSearchMockDispatcher {
		return &unifiedSearchMockDispatcher{
			onCall: func(method string, payload []byte, w channel.ResponseWriter) {
				if method == leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure {
					var req leapmuxv1.SearchTranscriptsRequest
					require.NoError(t, proto.Unmarshal(payload, &req))
					mu.Lock()
					queriedWorkers = append(queriedWorkers, wid)
					gotWorkspaceID = req.GetWorkspaceId()
					gotActiveWS = req.GetCommon().GetActiveWorkspaceId()
					mu.Unlock()
				}
				sendMockSearchStream(w, nil, &leapmuxv1.SearchStreamEnd{Complete: true})
			},
		}
	}
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{
			{Id: "worker-A", Online: true},
			{Id: "worker-B", Online: true},
		},
		workspaces: []*leapmuxv1.Workspace{
			{Id: "ws-tab"},
			{Id: "ws-target"},
		},
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID},
			WorkerId:    "worker-A",
			WorkspaceId: "ws-tab",
		},
	}
	dispA := makeDisp("worker-A")
	dispB := makeDisp("worker-B")
	h := startHubChannelHarness(t, hub, dispA)
	dA := harnessDispatcher(dispA)
	dA.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, dispA.DispatchWith)
	h.managerForWorker("worker-A").SetDispatcher(dA)
	dB := harnessDispatcher(dispB)
	dB.Handle(leapmuxv1connect.WorkerSearchServiceSearchTranscriptsProcedure, channel.Registration{Streaming: true}, dispB.DispatchWith)
	h.managerForWorker("worker-B").SetDispatcher(dB)

	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.TabIDVariable, selfID)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// Combining --worker with explicit --workspace must query only that Worker AND preserve --workspace.
	_ = runControl(t, "search", "needle", "--type", "chat", "--worker", "worker-A", "--workspace", "ws-target", "--hub", h.url).Data(t)
	assert.Equal(t, []string{"worker-A"}, queriedWorkers)
	assert.Equal(t, "ws-target", gotWorkspaceID)
	assert.Equal(t, "ws-target", gotActiveWS)

	// Passing --worker alone inside a tab must NOT apply the ambient tab workspace.
	queriedWorkers = nil
	gotWorkspaceID = "sentinel"
	gotActiveWS = "sentinel"
	_ = runControl(t, "search", "needle", "--type", "chat", "--worker", "worker-A", "--hub", h.url).Data(t)
	assert.Equal(t, []string{"worker-A"}, queriedWorkers)
	assert.Empty(t, gotWorkspaceID)
	assert.Empty(t, gotActiveWS)
}
