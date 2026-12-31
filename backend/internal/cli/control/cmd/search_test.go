package cmd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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
					Domains: []*leapmuxv1.SearchIndexDomainStatus{{
						Domain:          leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT,
						State:           leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_READY,
						DocCount:        42,
						ProgressPercent: 100,
					}},
				})
			case leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure:
				var req leapmuxv1.ManageSearchIndexRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				lastAction = req.GetAction()
				writeProtoResponse(w, &leapmuxv1.ManageSearchIndexResponse{
					Domains: []*leapmuxv1.SearchIndexDomainStatus{{
						Domain: leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE,
						State:  leapmuxv1.SearchIndexState_SEARCH_INDEX_STATE_PAUSED,
						Paused: true,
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
				}, &leapmuxv1.SearchStreamEnd{Complete: true, TotalEstimated: 3})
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
	require.Len(t, revHits, 3)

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

	revText := runControlText(t, "search", "needle", "--type", "review", "--workspace", "ws-42")
	require.Equal(t, 0, revText.Code)
	assert.Contains(t, revText.Stdout, "attachments: trace.png")
}
