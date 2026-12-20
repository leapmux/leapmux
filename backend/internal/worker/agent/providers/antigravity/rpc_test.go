package antigravity

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityStartCascade(t *testing.T) {
	for _, scenario := range []struct {
		name, reply string
		status      int
		wantID      string
		wantError   string
	}{
		{name: "workspace URI", reply: `{"cascadeId":"native-cascade"}`, status: http.StatusOK, wantID: "native-cascade"},
		{name: "missing ID", reply: `{}`, status: http.StatusOK, wantError: "returned no cascade ID"},
		{name: "server refusal", reply: `{"message":"workspace unavailable"}`, status: http.StatusBadRequest, wantError: "workspace unavailable"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			rpc := testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, languageServerService+"StartCascade", r.URL.Path)
				var request map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				assert.Equal(t, map[string]any{
					"workspaceUris":  []any{"file:///workspace/skill%20files%231", "file:///extra/dir%202"},
					"source":         "CORTEX_TRAJECTORY_SOURCE_CLI",
					"trajectoryType": "CORTEX_TRAJECTORY_TYPE_CASCADE",
				}, request)
				w.WriteHeader(scenario.status)
				_, _ = io.WriteString(w, scenario.reply)
			})

			sessionID, err := rpc.startCascade(t.Context(), []string{"/workspace/skill files#1", "/extra/dir 2"})

			if scenario.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, scenario.wantError)
			}
			assert.Equal(t, scenario.wantID, sessionID)
		})
	}
}

func TestAntigravityFrameEncodesTheByteLengthAndOwnsItsPayload(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []byte{0, 0, 0, 0, 0}, encodeSingleFrame(nil))
	payload := bytes.Repeat([]byte{0xab}, 257)
	frame := encodeSingleFrame(payload)
	clear(payload)
	require.Len(t, frame, 262)
	assert.Equal(t, []byte{0, 0, 0, 1, 1}, frame[:5])
	assert.Equal(t, bytes.Repeat([]byte{0xab}, 257), frame[5:])
}

func TestAntigravityFrameDecoding(t *testing.T) {
	first := []byte(`{"update":{"status":"CASCADE_RUN_STATUS_RUNNING"}}`)
	second := []byte(`{"update":{"status":"CASCADE_RUN_STATUS_IDLE"}}`)
	stream := append(encodeSingleFrame(first), encodeSingleFrame(second)...)
	stream = append(stream, 2, 0, 0, 0, 2, '{', '}')
	var frames []string
	delivered, err := consumeStateStream(bytes.NewReader(stream), func(update agentStateUpdate) error {
		frames = append(frames, update.Status)
		return nil
	})
	assert.True(t, delivered)
	assert.ErrorIs(t, err, io.EOF)
	assert.Equal(t, []string{"CASCADE_RUN_STATUS_RUNNING", "CASCADE_RUN_STATUS_IDLE"}, frames)
}

// A resumed conversation can carry its full generator history in the first
// frame even when the requested page contains no steps.
func TestAntigravityLargeInitialStateAndNextUpdate(t *testing.T) {
	t.Parallel()
	const prefix = `{"update":{"mainTrajectoryUpdate":{"generatorMetadata":[{"payload":"`
	const suffix = `"}],"stepsUpdate":{"totalLength":513}}}}`
	const length = 56 << 20
	var header [5]byte
	binary.BigEndian.PutUint32(header[1:], length)
	stream := io.MultiReader(
		bytes.NewReader(header[:]),
		strings.NewReader(prefix),
		strings.NewReader(strings.Repeat("x", length-len(prefix)-len(suffix))),
		strings.NewReader(suffix),
		bytes.NewReader(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":514}}}}`))),
	)
	var counts []int
	delivered, err := consumeStateStream(stream, func(update agentStateUpdate) error {
		counts = append(counts, update.MainTrajectory.StepsUpdate.TotalLength)
		return nil
	})
	require.ErrorIs(t, err, io.EOF)
	assert.True(t, delivered)
	assert.Equal(t, []int{513, 514}, counts)
}

type measuredStateReader struct {
	io.Reader
	largest int
}

func (r *measuredStateReader) Read(p []byte) (int, error) {
	r.largest = max(r.largest, len(p))
	return r.Reader.Read(p)
}

func metadataStream(blocks int, projection string) io.Reader {
	const prefix = `{"update":{"mainTrajectoryUpdate":{"generatorMetadata":[`
	suffix := `{}],"stepsUpdate":` + projection + `}}}`
	block := strings.Repeat(`{"payload":"a small metadata value"},`, 1024)
	var header [5]byte
	binary.BigEndian.PutUint32(header[1:], uint32(len(prefix)+blocks*len(block)+len(suffix)))
	parts := []io.Reader{bytes.NewReader(header[:]), strings.NewReader(prefix)}
	for range blocks {
		parts = append(parts, strings.NewReader(block))
	}
	return io.MultiReader(append(parts, strings.NewReader(suffix), bytes.NewReader(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":514}}}}`))))...)
}

func TestAntigravitySkipsMetadataWithoutReadingAWholeFrame(t *testing.T) {
	t.Parallel()
	reader := &measuredStateReader{Reader: io.MultiReader(
		metadataStream(256, `{"totalLength":513}`),
		metadataStream(256, `{}`),
	)}
	var counts []int
	delivered, err := consumeStateStream(reader, func(update agentStateUpdate) error {
		counts = append(counts, update.MainTrajectory.StepsUpdate.TotalLength)
		return nil
	})
	require.ErrorIs(t, err, io.EOF)
	assert.True(t, delivered)
	assert.Equal(t, []int{513, 514, 0, 514}, counts)
	assert.LessOrEqual(t, reader.largest, connectReadBufferBytes)
}

func TestAntigravityRejectsTruncatedFrameWithValidJSON(t *testing.T) {
	t.Parallel()
	frame := encodeSingleFrame([]byte(`{"update":{}}`))
	frame[4]++
	delivered, err := consumeStateStream(bytes.NewReader(frame), func(agentStateUpdate) error {
		t.Error("delivered a truncated frame")
		return nil
	})
	assert.False(t, delivered)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

func TestStateFramePreservesTransportErrors(t *testing.T) {
	t.Parallel()
	header := []byte{0, 0, 0, 0, 9}
	reader := io.MultiReader(bytes.NewReader(header), iotest.ErrReader(assert.AnError))
	delivered, err := consumeStateStream(reader, func(agentStateUpdate) error { return nil })
	assert.False(t, delivered)
	assert.ErrorIs(t, err, assert.AnError)
	assert.False(t, isUndecodableFrame(err))
}

func BenchmarkAntigravityMetadata(b *testing.B) {
	for _, blocks := range []int{1, 256} {
		b.Run(fmt.Sprint(blocks), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, err := consumeStateStream(metadataStream(blocks, `{"totalLength":513}`), func(agentStateUpdate) error { return nil })
				if !errors.Is(err, io.EOF) {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestAntigravityStateRequiresAnUpdateObject(t *testing.T) {
	t.Parallel()
	for _, frame := range []string{`{"update":`, `{"update":{}} {}`, `"bad"`, `{}`, `{"update":null}`, `{"update":1}`} {
		delivered, err := consumeStateStream(bytes.NewReader(encodeSingleFrame([]byte(frame))), func(agentStateUpdate) error {
			t.Errorf("delivered invalid frame %s", frame)
			return nil
		})
		assert.False(t, delivered)
		assert.True(t, isUndecodableFrame(err), "frame %s", frame)
	}
}

func TestAntigravityFrameRejectsTruncationAndOversize(t *testing.T) {
	_, err := consumeStateStream(bytes.NewReader([]byte{0, 0, 0, 0, 5, '{'}), func(agentStateUpdate) error { return nil })
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	header := make([]byte, 5)
	binary.BigEndian.PutUint32(header[1:], antigravityMaxFrameBytes+1)
	_, err = consumeStateStream(bytes.NewReader(header), func(agentStateUpdate) error { return nil })
	assert.True(t, isFrameOversized(err), "%v", err)
}

func TestAntigravityFrameEndError(t *testing.T) {
	frame := encodeSingleFrame([]byte(`{"error":{"code":"not_found","message":"missing"}}`))
	frame[0] = 2
	_, err := consumeStateStream(bytes.NewReader(frame), func(agentStateUpdate) error { return nil })
	assert.True(t, isStreamNotFound(err), "%v", err)
}

func TestOrdinaryResumeAcceptsStatusOnly(t *testing.T) {
	t.Parallel()
	rpc := testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", connectJSONContentType)
		_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"status":"RUNNING"}}`)))
	})
	count, err := rpc.readStepCount(t.Context(), "cascade")
	require.NoError(t, err)
	assert.Zero(t, count)
	_, err = rpc.forkConversation(t.Context(), "cascade")
	require.ErrorContains(t, err, "no steps to fork")
}

func TestAntigravityReadStepCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, connectJSONContentType, r.Header.Get("Content-Type"))
		body, _ := io.ReadAll(r.Body)
		assert.Equal(t, []byte{0}, body[:1])
		var request map[string]any
		require.NoError(t, json.Unmarshal(body[5:], &request))
		assert.Equal(t, float64(pastEveryStep), request["initialStepsPageBounds"].(map[string]any)["startIndex"])
		w.Header().Set("Content-Type", connectJSONContentType)
		_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":17}}}}`)))
	}))
	defer server.Close()
	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	defer endpoint.Close()
	rpc := antigravityRPC{endpoint: endpoint, timeout: time.Second}
	count, err := rpc.readStepCount(t.Context(), "cascade")
	require.NoError(t, err)
	assert.Equal(t, 17, count)
}

func TestAntigravityReadStepCountNotFound(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frame := encodeSingleFrame([]byte(`{"error":{"code":"not_found"}}`))
		frame[0] = 2
		_, _ = w.Write(frame)
	}))
	defer server.Close()
	endpoint, err := providerkit.NewHTTPEndpoint(server.URL, nil)
	require.NoError(t, err)
	defer endpoint.Close()
	rpc := antigravityRPC{endpoint: endpoint, timeout: time.Second}
	_, err = rpc.readStepCount(t.Context(), "missing")
	assert.True(t, isStreamNotFound(err), "%v", err)
	assert.False(t, errors.Is(err, io.EOF))
}

// slashCommands keeps the whole info object of each command, byte for byte,
// because the language server needs it back unchanged to run a skill command.
// A command with no info, or with no name, is skipped.
func TestAntigravitySlashCommandsKeepEachInfo(t *testing.T) {
	for _, scenario := range []struct {
		name, reply string
		want        []listedSlashCommand
	}{
		{
			name: "every kind of entry",
			reply: `{"commands":[{"info":` + swarmCommandInfo + `,"title":"swarm"},{"title":"no info"},{"info":null},` +
				`{"info":"text"},{"info":{"type":"SLASH_COMMAND_TYPE_SYSTEM"}},{"info":{"name":"","type":"SLASH_COMMAND_TYPE_SYSTEM"}},` +
				`{"info":` + compactCommandInfo + `}]}`,
			want: []listedSlashCommand{
				{Name: "swarm", Type: "SLASH_COMMAND_TYPE_SKILL", DefinitionPath: testSwarmPath, Info: json.RawMessage(swarmCommandInfo)},
				{Name: "compact", Type: antigravitySystemSlashCommand, Info: json.RawMessage(compactCommandInfo)},
			},
		},
		{name: "an empty list", reply: `{"commands":[]}`, want: []listedSlashCommand{}},
		{name: "no list", reply: `{}`, want: []listedSlashCommand{}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			rpc := testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, languageServerService+"GetSlashCommands", r.URL.Path)
				var request map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				assert.Equal(t, "cascade", request["cascadeId"])
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(scenario.reply))
			})
			commands, err := rpc.slashCommands(t.Context(), "cascade", map[string]any{})
			require.NoError(t, err)
			assert.Equal(t, scenario.want, commands)
		})
	}
}

func TestAntigravitySlashCommandsReturnsTheCallError(t *testing.T) {
	rpc := testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"no cascade"}`))
	})
	commands, err := rpc.slashCommands(t.Context(), "cascade", map[string]any{})
	require.ErrorContains(t, err, "no cascade")
	assert.Nil(t, commands)
}

// cascadeSummaries reads each summary of GetAllCascadeTrajectories in the
// shape of agy 1.5.14, and skips one of another shape, so one such summary
// does not hide the rest.
func TestAntigravityCascadeSummaries(t *testing.T) {
	rpc := testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, languageServerService+"GetAllCascadeTrajectories", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"trajectorySummaries":{` +
			`"root":{"status":"CASCADE_RUN_STATUS_IDLE","trajectoryMetadata":{"rootConversationId":"root"}},` +
			`"worker":{"status":"CASCADE_RUN_STATUS_IDLE","killed":true,"trajectoryMetadata":{"parentConversationId":"root","subagentSpec":{"typeName":"worker","role":"Swarm Worker (prober)"}}},` +
			`"other-shape":{"killed":"yes"},` +
			`"":{"trajectoryMetadata":{"parentConversationId":"root"}}}}`))
	})
	summaries, err := rpc.cascadeSummaries(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]cascadeSummary{
		"root":   {},
		"worker": {ParentID: "root", TypeName: antigravitySwarmWorkerType, Killed: true},
	}, summaries)
}

func TestAntigravityCascadeSummariesReturnsTheCallError(t *testing.T) {
	rpc := testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"message":"busy"}`))
	})
	summaries, err := rpc.cascadeSummaries(t.Context())
	require.ErrorContains(t, err, "busy")
	assert.Nil(t, summaries)
}

func TestForkConversationUsesTheLastStepAndRejectsInvalidIDs(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{"fork", "source", ""} {
		t.Run("reply "+reply, func(t *testing.T) {
			t.Parallel()
			rpc := testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == languageServerService+"StreamAgentStateUpdates" {
					w.Header().Set("Content-Type", connectJSONContentType)
					_, _ = w.Write(encodeSingleFrame([]byte(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":3}}}}`)))
					return
				}
				assert.Equal(t, languageServerService+"ForkConversation", r.URL.Path)
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"sourceCascadeId":"source","forkAtStepIndex":2,"targetForkWorkspace":"FORK_TARGET_CURRENT_WORKSPACE"}`, string(data))
				w.Header().Set("Content-Type", "application/json")
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]string{"newCascadeId": reply}))
			})
			id, err := rpc.forkConversation(t.Context(), "source")
			if reply == "fork" {
				require.NoError(t, err)
				assert.Equal(t, reply, id)
			} else {
				require.Error(t, err)
				assert.Empty(t, id)
			}
		})
	}
}

func TestForkConversationRequiresASourceStep(t *testing.T) {
	t.Parallel()
	for _, count := range []int{0, -1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			t.Parallel()
			rpc := testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				if !assert.Equal(t, languageServerService+"StreamAgentStateUpdates", r.URL.Path) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", connectJSONContentType)
				frame := fmt.Sprintf(`{"update":{"mainTrajectoryUpdate":{"stepsUpdate":{"totalLength":%d}}}}`, count)
				_, _ = w.Write(encodeSingleFrame([]byte(frame)))
			})
			id, err := rpc.forkConversation(t.Context(), "source")
			require.ErrorContains(t, err, "no steps to fork")
			assert.Empty(t, id)
		})
	}
}
