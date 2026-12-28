package cmd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

type fakeDiagnoseWorker struct {
	name       string
	os         string
	fn         func(ctx context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error)
	timedProbe chan struct{}
}

func (f *fakeDiagnoseWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure:
		writeProtoResponse(rw, &leapmuxv1.GetWorkerSystemInfoResponse{Name: f.name, Os: f.os})
	case leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure:
		if f.timedProbe != nil {
			<-f.timedProbe
		}
		writeProtoResponse(rw, &leapmuxv1.ListBrowserDevServersResponse{})
	case leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure:
		var in leapmuxv1.DiagnoseAgentProviderRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		resp, err := f.fn(ctx, &in)
		if err != nil {
			_ = rw.SendError(int32(codes.FailedPrecondition), err.Error())
			return
		}
		writeProtoResponse(rw, resp)
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func TestDoctorProvider_UsageAndOfflineWorker(t *testing.T) {
	t.Run("--worker or --refresh without --provider is a usage error", func(t *testing.T) {
		isolateCLIEnv(t)
		o1 := runControl(t, "doctor", "--worker", "w1")
		o1.requireFailure(t, cli.CodeUsage)
		o2 := runControl(t, "doctor", "--refresh")
		o2.requireFailure(t, cli.CodeUsage)
	})

	t.Run("--worker selecting an offline Worker exits with worker_offline (7)", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "w-off", Online: false},
			},
		}
		h := startHubChannelHarness(t, hub, &fakeDiagnoseWorker{name: "laptop"})
		o := runControl(t, "doctor", "--provider", "codex", "--worker", "w-off", "--hub", h.url)
		assert.Equal(t, cli.ExitUnavailable, o.Code)
		f := o.requireFailure(t, cli.CodeWorkerOffline)
		assert.Contains(t, f.Message, "offline")
	})
}

func TestDoctorProvider_SingleAllCheckFailedAndFormats(t *testing.T) {
	t.Run("one provider across two online Workers and an offline Worker in JSON, TSV, and text", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{
				{Id: "w1", Online: true},
				{Id: "w2", Online: true},
				{Id: "w3", Online: false},
			},
		}
		wk := &fakeDiagnoseWorker{
			name: "build-box",
			fn: func(_ context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:  req.GetProvider(),
						Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_SIGNED_OUT,
						Commands:  []string{"codex"},
						Executables: []*leapmuxv1.AgentExecutable{
							{Path: "~/.local/bin/codex", Selected: true},
							{Path: "/usr/local/bin/codex", Selected: false},
						},
						Version: "0.180.0",
						SignIn:  leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
						Variables: []*leapmuxv1.AgentEnvironmentVariable{
							{Name: "OPENAI_API_KEY", Set: false},
						},
						Available: &leapmuxv1.AvailableAgentProvider{
							Provider: req.GetProvider(),
							OptionGroups: []*leapmuxv1.AvailableOptionGroup{{
								Id:           optionids.Model,
								DefaultValue: "gpt-6.2-sol",
								Options:      []*leapmuxv1.AvailableOption{{Id: "gpt-6.2-sol", Name: "GPT-6.2 Sol"}},
							}},
						},
						Hint:      "Open a terminal on this Worker, run `codex`, and sign in. Then check again.",
						CheckedAt: "2026-12-27T14:00:00Z",
					},
					Environment: &leapmuxv1.AgentLaunchEnvironment{
						Shell:      "/usr/bin/zsh",
						LoginShell: true,
						Path:       []string{"~/.local/bin", "/usr/bin"},
					},
				}, nil
			},
		}
		h := startHubChannelHarness(t, hub, wk)

		// JSON output: exit 1, healthy=false, all three Workers represented in order.
		oJSON := runControl(t, "doctor", "--provider", "codex", "--hub", h.url, "--json")
		assert.Equal(t, cli.ExitFailure, oJSON.Code)
		var env struct {
			Data doctorProviderReport `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(oJSON.Stdout), &env), oJSON.Stdout)
		assert.False(t, env.Data.Healthy)
		require.Len(t, env.Data.Providers, 3)
		for i, wantID := range []string{"w1", "w2"} {
			assert.Equal(t, wantID, env.Data.Providers[i].WorkerID)
			assert.Equal(t, "build-box", env.Data.Providers[i].Worker)
			assert.True(t, env.Data.Providers[i].Online)
			assert.Equal(t, "codex", env.Data.Providers[i].Provider)
			assert.Equal(t, doctorReadinessSignedOut, env.Data.Providers[i].Readiness)
			assert.Equal(t, "0.180.0", env.Data.Providers[i].Version)
			assert.Equal(t, doctorSignInSignedOut, env.Data.Providers[i].SignIn)
			assert.Equal(t, "~/.local/bin/codex", env.Data.Providers[i].Path)
			assert.Equal(t, 1, env.Data.Providers[i].Models)
			assert.Equal(t, "gpt-6.2-sol", env.Data.Providers[i].DefaultModel)
		}
		assert.Equal(t, "w3", env.Data.Providers[2].WorkerID)
		assert.False(t, env.Data.Providers[2].Online)
		assert.Equal(t, doctorReadinessWorkerOffline, env.Data.Providers[2].Readiness)
		require.Len(t, env.Data.Workers, 3)
		assert.Equal(t, "w1", env.Data.Workers[0].WorkerID)
		assert.Equal(t, "/usr/bin/zsh", env.Data.Workers[0].Shell)
		assert.Equal(t, "w2", env.Data.Workers[1].WorkerID)
		assert.Equal(t, "/usr/bin/zsh", env.Data.Workers[1].Shell)
		assert.Equal(t, "w3", env.Data.Workers[2].WorkerID)
		assert.False(t, env.Data.Workers[2].Online)

		// Text output matches structured layout for both online Workers and the offline Worker.
		oText := runControlText(t, "doctor", "--provider", "codex", "--hub", h.url)
		assert.Equal(t, cli.ExitFailure, oText.Code)
		assert.Equal(t, 2, strings.Count(oText.Stdout, "build-box (online)"))
		assert.Equal(t, 2, strings.Count(oText.Stdout, "[fail] Codex"))
		assert.Contains(t, oText.Stdout, "~/.local/bin/codex (also /usr/local/bin/codex)")
		assert.Contains(t, oText.Stdout, "OPENAI_API_KEY: not set")
		assert.Contains(t, oText.Stdout, "w3 (offline)")
		assert.Contains(t, oText.Stdout, "[warn] not checked")

		// TSV output prints Providers table with all three Workers.
		oTSV := runControlText(t, "doctor", "--provider", "codex", "--hub", h.url, "--format", "tsv")
		assert.Equal(t, cli.ExitFailure, oTSV.Code)
		assert.Contains(t, oTSV.Stdout, "WORKER ID\tWORKER\tONLINE\tPROVIDER\tREADINESS")
		assert.Contains(t, oTSV.Stdout, "w1\tbuild-box\ttrue\tcodex\tsigned_out")
		assert.Contains(t, oTSV.Stdout, "w2\tbuild-box\ttrue\tcodex\tsigned_out")
		assert.Contains(t, oTSV.Stdout, "w3\tw3\tfalse\tcodex\tworker_offline")

		// --json --fields projects the primary providers slice rather than returning {}.
		oJSONFields := runControl(t, "doctor", "--provider", "codex", "--hub", h.url, "--json", "--fields", "provider,readiness")
		assert.Equal(t, cli.ExitFailure, oJSONFields.Code)
		var fieldEnv struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(oJSONFields.Stdout), &fieldEnv), oJSONFields.Stdout)
		rawProviders, ok := fieldEnv.Data["providers"].([]any)
		require.True(t, ok, "expected projected providers list, got: %s", oJSONFields.Stdout)
		require.Len(t, rawProviders, 3)
		assert.Equal(t, map[string]any{"provider": "codex", "readiness": "signed_out"}, rawProviders[0])

		// Text --fields renders the projected providers table instead of empty output.
		oTextFields := runControlText(t, "doctor", "--provider", "codex", "--hub", h.url, "--fields", "provider,readiness")
		assert.Equal(t, cli.ExitFailure, oTextFields.Code)
		assert.Contains(t, oTextFields.Stdout, "PROVIDER")
		assert.Contains(t, oTextFields.Stdout, "READINESS")
		assert.Contains(t, oTextFields.Stdout, "codex")
		assert.Contains(t, oTextFields.Stdout, "signed_out")

		// NDJSON --fields projects one line per provider row.
		oNDJSON := runControlText(t, "doctor", "--provider", "codex", "--hub", h.url, "--format", "ndjson", "--fields", "worker_id,readiness")
		assert.Equal(t, cli.ExitFailure, oNDJSON.Code)
		ndLines := strings.Split(strings.TrimSpace(oNDJSON.Stdout), "\n")
		require.Len(t, ndLines, 3)
		assert.JSONEq(t, `{"worker_id":"w1","readiness":"signed_out"}`, ndLines[0])
	})

	t.Run("all mode treats not_found without file as healthy and not_found with file or check_failed as fault", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "w1", Online: true}},
		}
		var mode atomic.Int32 // 0: healthy (1 ready, rest not_found w/o execs), 1: not_found with file, 2: RPC refusal
		wk := &fakeDiagnoseWorker{
			name: "dev-box",
			fn: func(_ context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				if req.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX {
					return &leapmuxv1.DiagnoseAgentProviderResponse{
						Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
							Provider:  req.GetProvider(),
							Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY,
							Version:   "0.180.0",
							SignIn:    leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
						},
					}, nil
				}
				if mode.Load() == 1 && req.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE {
					return &leapmuxv1.DiagnoseAgentProviderResponse{
						Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
							Provider:    req.GetProvider(),
							Readiness:   leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND,
							Executables: []*leapmuxv1.AgentExecutable{{Path: "/usr/local/bin/claude"}},
							Hint:        "Check the startup files of the shell.",
						},
					}, nil
				}
				if mode.Load() == 2 && req.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE {
					return nil, context.DeadlineExceeded
				}
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:  req.GetProvider(),
						Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND,
					},
				}, nil
			},
		}
		h := startHubChannelHarness(t, hub, wk)

		// Healthy all mode: exit 0 and "Not installed:" line.
		mode.Store(0)
		oOK := runControlText(t, "doctor", "--provider", "all", "--hub", h.url)
		assert.Equal(t, cli.ExitOK, oOK.Code, oOK.Stderr)
		assert.Contains(t, oOK.Stdout, "[ok]   Codex")
		assert.Contains(t, oOK.Stdout, "Not installed:")

		// not_found with an executable is a fault line (exit 1).
		mode.Store(1)
		oWithFile := runControlText(t, "doctor", "--provider", "all", "--hub", h.url)
		assert.Equal(t, cli.ExitFailure, oWithFile.Code)
		assert.Contains(t, oWithFile.Stdout, "[fail] Claude Code")
		assert.Contains(t, oWithFile.Stdout, "Check the startup files of the shell.")

		// Worker refusal gives check_failed row and exit 1.
		mode.Store(2)
		oRefused := runControl(t, "doctor", "--provider", "all", "--hub", h.url, "--json")
		assert.Equal(t, cli.ExitFailure, oRefused.Code)
		var env struct {
			Data doctorProviderReport `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(oRefused.Stdout), &env))
		assert.False(t, env.Data.Healthy)
		foundCheckFailed := false
		for _, r := range env.Data.Providers {
			if r.Provider == "claude-code" {
				assert.Equal(t, doctorReadinessCheckFailed, r.Readiness)
				assert.NotEmpty(t, r.Error)
				foundCheckFailed = true
			}
		}
		assert.True(t, foundCheckFailed)
	})
}

type untimedLaneProbeTracker struct {
	inFlight      atomic.Int32
	peakInFlight  atomic.Int32
	totalCalls    atomic.Int32
	firstEntered  chan struct{}
	release       chan struct{}
	probeRelease  chan struct{}
	deadlinesMu   sync.Mutex
	seenDeadlines []time.Duration
	firstOnce     sync.Once
}

func newUntimedLaneProbeTracker(t *testing.T) *untimedLaneProbeTracker {
	t.Helper()
	tr := &untimedLaneProbeTracker{
		firstEntered: make(chan struct{}),
		release:      make(chan struct{}),
		probeRelease: make(chan struct{}),
	}
	t.Cleanup(func() {
		close(tr.probeRelease)
		select {
		case <-tr.release:
		default:
			close(tr.release)
		}
	})
	return tr
}

func (tr *untimedLaneProbeTracker) enter(ctx context.Context) func() {
	cur := tr.inFlight.Add(1)
	for old := tr.peakInFlight.Load(); cur > old && !tr.peakInFlight.CompareAndSwap(old, cur); old = tr.peakInFlight.Load() {
	}
	tr.totalCalls.Add(1)
	if deadline, ok := ctx.Deadline(); ok {
		tr.deadlinesMu.Lock()
		tr.seenDeadlines = append(tr.seenDeadlines, time.Until(deadline))
		tr.deadlinesMu.Unlock()
	}
	tr.firstOnce.Do(func() { close(tr.firstEntered) })
	<-tr.release
	return func() { tr.inFlight.Add(-1) }
}

func runUntimedLaneConcurrencyProbe(
	t *testing.T,
	hub *recordingHub,
	wk controlipc.LocalDispatcher,
	tr *untimedLaneProbeTracker,
	runFn func(s *session),
) {
	t.Helper()
	startSpawnIPC(t, hub, wk)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.TabIDVariable, "agent-1")
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	ipc, ok := peer.(*control.WorkerIPCClient)
	require.True(t, ok)
	capped := *ipc.HTTPClient
	capped.Timeout = 100 * time.Millisecond
	ipc.HTTPClient = &capped

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &session{inv: &cli.Invocation{Context: ctx}, c: ipc, ctx: ctx, cancel: cancel}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runFn(s)
	}()

	<-tr.firstEntered
	// Confirm a held RPC on the timed lane gives up at its 100 ms limit while the untimed calls stay alive.
	var probeResp leapmuxv1.ListBrowserDevServersResponse
	probeErr := callInnerRPC(ctx, ipc, "worker-A", leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, &leapmuxv1.ListBrowserDevServersRequest{}, &probeResp)
	require.Error(t, probeErr, "the timed lane must give up at its 100 ms limit")
	select {
	case <-done:
		t.Fatal("untimed-lane call ended while the Worker still held its calls")
	default:
	}
	close(tr.release)
	<-done

	assert.Equal(t, int32(len(agentlabels.AllProviders())), tr.totalCalls.Load())
	assert.LessOrEqual(t, tr.peakInFlight.Load(), int32(providerCheckConcurrency), "at most 4 calls may run concurrently per Worker")
	assert.GreaterOrEqual(t, tr.peakInFlight.Load(), int32(2), "multiple calls should run in parallel")
	require.NotEmpty(t, tr.seenDeadlines)
	for _, d := range tr.seenDeadlines {
		assert.True(t, d >= 59*time.Minute && d <= 60*time.Minute, "expected deadline between 59m and 60m, got %s", d)
	}
}

func TestDoctorProvider_UsesUntimedLaneOneHourDeadlineAndCapsConcurrencyAt4(t *testing.T) {
	t.Run("end-to-end command sends a 1-hour deadline through openStreamSession", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		}
		var (
			mu       sync.Mutex
			deadline time.Duration
		)
		wk := &fakeDiagnoseWorker{
			name: "ipc-worker",
			fn: func(ctx context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				if d, ok := ctx.Deadline(); ok {
					mu.Lock()
					deadline = time.Until(d)
					mu.Unlock()
				}
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:  req.GetProvider(),
						Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY,
					},
				}, nil
			},
		}
		startSpawnIPC(t, hub, wk)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		t.Setenv(controlenv.TabIDVariable, "agent-1")

		out := runControl(t, "doctor", "--provider", "codex")
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		mu.Lock()
		got := deadline
		mu.Unlock()
		assert.True(t, got >= 59*time.Minute && got <= 60*time.Minute, "expected deadline between 59m and 60m, got %s", got)
	})

	t.Run("15 held providers outlive a 100 ms timed lane and cap concurrency at 4", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		}
		tr := newUntimedLaneProbeTracker(t)
		wk := &fakeDiagnoseWorker{
			name:       "ipc-worker",
			timedProbe: tr.probeRelease,
			fn: func(ctx context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				defer tr.enter(ctx)()
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:  req.GetProvider(),
						Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY,
					},
				}, nil
			},
		}
		runUntimedLaneConcurrencyProbe(t, hub, wk, tr, func(s *session) {
			res := diagnoseWorkerProviders(s, hub.workers[0], agentlabels.AllProviders(), true, false)
			for _, r := range res.rows {
				assert.Equal(t, doctorReadinessReady, r.Readiness, "provider=%s err=%s", r.Provider, r.Error)
			}
		})
	})
}

func TestDoctorProvider_Regressions(t *testing.T) {
	t.Run("doctor --provider allows temporary SSH policy", func(t *testing.T) {
		t.Parallel()
		cmd := newDoctorCommand(time.Second)
		require.NoError(t, cmd.Flags().Set("provider", "codex"))
		allowed, waitHint := commandAllowsTemporarySsh(&cli.Invocation{Command: cmd})
		assert.True(t, allowed, "doctor --provider must allow temporary SSH bridges")
		assert.False(t, waitHint)

		plainCmd := newDoctorCommand(time.Second)
		plainAllowed, _ := commandAllowsTemporarySsh(&cli.Invocation{Command: plainCmd})
		assert.False(t, plainAllowed, "plain doctor without --provider must not enable temporary SSH")
	})

	t.Run("channel open failure in --provider all mode sets non-empty provider label", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "w-err", Online: true}},
		}
		h := startHubChannelHarness(t, hub, &fakeDiagnoseWorker{name: "bad-box"})
		hub.refuseChannelOpen = errTestChannelOpenFailed()

		out := runControlText(t, "doctor", "--provider", "all", "--hub", h.url)
		assert.Equal(t, cli.ExitFailure, out.Code)
		assert.NotContains(t, out.Stdout, "[fail]                    check failed", "provider column must not be blank")
		assert.Contains(t, out.Stdout, "All providers")

		outJSON := runControl(t, "doctor", "--provider", "all", "--hub", h.url, "--json")
		var env struct {
			Data doctorProviderReport `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(outJSON.Stdout), &env))
		require.Len(t, env.Data.Providers, 1)
		assert.Equal(t, "all", env.Data.Providers[0].Provider)
	})

	t.Run("version_error is preserved in JSON and text output and Windows PATH uses semicolons", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "w-win", Online: true}},
		}
		wk := &fakeDiagnoseWorker{
			name: "win-box",
			os:   "windows",
			fn: func(_ context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:     req.GetProvider(),
						Readiness:    leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY,
						VersionError: "version probe timed out",
						SignIn:       leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
					},
					Environment: &leapmuxv1.AgentLaunchEnvironment{
						Shell: `C:\Program Files\PowerShell\7\pwsh.exe`,
						Path:  []string{`C:\Users\~\AppData\Roaming\npm`, `C:\Windows\System32`},
					},
				}, nil
			},
		}
		h := startHubChannelHarness(t, hub, wk)

		outText := runControlText(t, "doctor", "--provider", "codex", "--hub", h.url)
		require.Equal(t, cli.ExitOK, outText.Code, outText.Stderr)
		assert.Contains(t, outText.Stdout, "version probe timed out")
		assert.Contains(t, outText.Stdout, `C:\Users\~\AppData\Roaming\npm;C:\Windows\System32`)
		assert.NotContains(t, outText.Stdout, `npm:C:\Windows`)

		outJSON := runControl(t, "doctor", "--provider", "codex", "--hub", h.url, "--json")
		require.Equal(t, cli.ExitOK, outJSON.Code, outJSON.Stderr)
		var env struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(outJSON.Stdout), &env))
		rows := env.Data["providers"].([]any)
		require.Len(t, rows, 1)
		assert.Equal(t, "version probe timed out", rows[0].(map[string]any)["version_error"])
	})

	t.Run("prefers error-free worker environment across concurrent providers and flags NOT_FOUND with CommandOverride as fault", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "w-env", Online: true}},
		}
		wk := &fakeDiagnoseWorker{
			name: "env-box",
			os:   "linux",
			fn: func(_ context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				if req.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE {
					return &leapmuxv1.DiagnoseAgentProviderResponse{
						Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
							Provider:        req.GetProvider(),
							Readiness:       leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND,
							CommandOverride: "LEAPMUX_ZCODE_SCRIPT=/missing/zcode.cjs",
							Hint:            "Fix LEAPMUX_ZCODE_SCRIPT.",
						},
						Environment: &leapmuxv1.AgentLaunchEnvironment{
							Shell: "/bin/zsh",
							Error: "transient login shell timeout",
						},
					}, nil
				}
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:  req.GetProvider(),
						Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_NOT_FOUND,
					},
					Environment: &leapmuxv1.AgentLaunchEnvironment{
						Shell:      "/bin/zsh",
						LoginShell: true,
						Path:       []string{"/usr/local/bin", "/usr/bin"},
					},
				}, nil
			},
		}
		h := startHubChannelHarness(t, hub, wk)

		outJSON := runControl(t, "doctor", "--provider", "all", "--hub", h.url, "--json")
		assert.Equal(t, cli.ExitFailure, outJSON.Code)
		var env struct {
			Data doctorProviderReport `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(outJSON.Stdout), &env))
		assert.False(t, env.Data.Healthy)
		require.Len(t, env.Data.Workers, 1)
		assert.Empty(t, env.Data.Workers[0].Error)
		assert.Equal(t, []string{"/usr/local/bin", "/usr/bin"}, env.Data.Workers[0].Path)

		outText := runControlText(t, "doctor", "--provider", "all", "--hub", h.url)
		assert.Equal(t, cli.ExitFailure, outText.Code)
		assert.Contains(t, outText.Stdout, "[fail] ZCode")
		assert.Contains(t, outText.Stdout, "Fix LEAPMUX_ZCODE_SCRIPT.")
		assert.NotContains(t, outText.Stdout, "transient login shell timeout")
	})

	t.Run("prefers explicit AgentLaunchEnvironment.path_separator even when OS is absent and paths are redacted", func(t *testing.T) {
		hub := &recordingHub{
			workers: []*leapmuxv1.Worker{{Id: "w-sep", Online: true}},
		}
		wk := &fakeDiagnoseWorker{
			name: "sep-box",
			fn: func(_ context.Context, req *leapmuxv1.DiagnoseAgentProviderRequest) (*leapmuxv1.DiagnoseAgentProviderResponse, error) {
				return &leapmuxv1.DiagnoseAgentProviderResponse{
					Diagnostic: &leapmuxv1.AgentProviderDiagnostic{
						Provider:  req.GetProvider(),
						Readiness: leapmuxv1.AgentProviderReadiness_AGENT_PROVIDER_READINESS_READY,
					},
					Environment: &leapmuxv1.AgentLaunchEnvironment{
						Shell:         "pwsh.exe",
						Path:          []string{"~/AppData/Roaming/npm", "~/.local/bin"},
						PathSeparator: ";",
					},
				}, nil
			},
		}
		h := startHubChannelHarness(t, hub, wk)

		outText := runControlText(t, "doctor", "--provider", "codex", "--hub", h.url)
		require.Equal(t, cli.ExitOK, outText.Code, outText.Stderr)
		assert.Contains(t, outText.Stdout, "~/AppData/Roaming/npm;~/.local/bin")
	})
}

func errTestChannelOpenFailed() error {
	return cli.Newf(cli.CodeUnavailable, "channel refused")
}
