package main

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/auth"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/internal/worker/hub"
)

// promptedUser reads the output of a command, and acts once it shows a code, as the
// person in front of the browser does.
type promptedUser struct {
	act func(code string)

	mu   sync.Mutex
	once sync.Once
	buf  bytes.Buffer
}

var shownCode = regexp.MustCompile(`Code: (\S+)\n`)

func (u *promptedUser) Write(p []byte) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.buf.Write(p)
	if match := shownCode.FindSubmatch(u.buf.Bytes()); match != nil && u.act != nil {
		u.once.Do(func() { u.act(string(match[1])) })
	}
	return len(p), nil
}

func (u *promptedUser) String() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.buf.String()
}

// approve approves code as the administrator, who proves no factor on a solo Hub.
func (e *registerEnv) approve(t *testing.T) func(code string) {
	return func(code string) {
		admin, err := e.store.Users().GetByUsername(t.Context(), "admin")
		assert.NoError(t, err)
		ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(admin.ID), Username: admin.Username, Solo: true})
		_, err = e.management.ApproveRegistration(ctx, &leapmuxv1.ApproveRegistrationRequest{UserCode: code})
		assert.NoError(t, err)
	}
}

func registerWithoutAKey(t *testing.T, env *registerEnv, dataDir string, stdout, stderr io.Writer, extra ...string) int {
	t.Helper()
	args := append([]string{"daemon", "worker", "register", "--hub", env.url, "--data-dir", dataDir}, extra...)
	return cli.Execute(t.Context(), newRootCommand(defaultCLIRunners()), args, strings.NewReader(""), stdout, stderr)
}

func TestWorkerRegisterWaitsForTheApprovalOfItsCode(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	stdout := &promptedUser{act: env.approve(t)}
	var stderr bytes.Buffer
	require.Equal(t, cli.ExitOK, registerWithoutAKey(t, env, dataDir, stdout, &stderr), stderr.String())

	state := requireRegistered(t, workerConfigOf(t, dataDir))
	hubtestutil.RequireWorkerToken(t, env.store, state.WorkerID, state.AuthToken)
	output := stdout.String()
	code := shownCode.FindStringSubmatch(output)[1]
	assert.Contains(t, output, "http://hub.test/?registerWorker="+code+"\n")
	assert.Contains(t, output, "The code expires in 10 minutes…\n")
	assert.Contains(t, output, "Approved by admin.\nWorker registered.\n")
}

// A program that reads the JSON still has a person who needs the code.
func TestWorkerRegisterShowsTheCodeBesideJSON(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	var stdout bytes.Buffer
	stderr := &promptedUser{act: env.approve(t)}
	require.Equal(t, cli.ExitOK, registerWithoutAKey(t, env, t.TempDir(), &stdout, stderr, "--json"), stderr.String())
	var result struct {
		Data workerRegisterResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result), stdout.String())
	assert.Equal(t, "registered", result.Data.Status)
	assert.Equal(t, "admin", result.Data.ApprovedBy)
}

func TestWorkerRegisterSavesNothingAfterADenial(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	stdout := &promptedUser{act: func(code string) {
		ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew("somebody")})
		_, err := env.management.DenyRegistration(ctx, &leapmuxv1.DenyRegistrationRequest{UserCode: code})
		assert.NoError(t, err)
	}}
	var stderr bytes.Buffer
	require.NotEqual(t, cli.ExitOK, registerWithoutAKey(t, env, dataDir, stdout, &stderr))
	assert.Contains(t, stderr.String(), hub.ErrApprovalDenied.Error())
	assert.Contains(t, stderr.String(), "run the same command again to get a new code")
	cfg := workerConfigOf(t, dataDir)
	assert.NoFileExists(t, cfg.StatePath())
	assert.NoFileExists(t, cfg.PendingPath())
	assert.Zero(t, env.registerCalls.Load())
}

// The key of an interrupted run can expire before the next run. That run must then ask
// for a new approval, and not only report the old key.
func TestWorkerRegisterAsksAgainWhenTheKeyOfAnEarlierRunIsWorthless(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	saveAttempt(t, env, dataDir, "an-expired-key")
	stdout := &promptedUser{act: env.approve(t)}
	var stderr bytes.Buffer
	require.Equal(t, cli.ExitOK, registerWithoutAKey(t, env, dataDir, stdout, &stderr), stderr.String())
	requireRegistered(t, workerConfigOf(t, dataDir))
}

// A key that is still valid needs no second approval.
func TestWorkerRegisterFinishesAnEarlierRunWithoutANewApproval(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	dataDir := t.TempDir()
	saveAttempt(t, env, dataDir, env.key)
	stdout := &promptedUser{act: func(string) { t.Error("the command asked for an approval") }}
	var stderr bytes.Buffer
	require.Equal(t, cli.ExitOK, registerWithoutAKey(t, env, dataDir, stdout, &stderr), stderr.String())
	requireRegistered(t, workerConfigOf(t, dataDir))
}

// A full account refuses each new key too, so an approval would only waste the time of
// the user.
func TestWorkerRegisterAsksForNoApprovalAfterAFullAccount(t *testing.T) {
	t.Parallel()
	env := startRegisterEnv(t)
	require.NoError(t, runWorkerRegister(env.key, registerArgs(env, t.TempDir())))
	env.connector.SetMaxWorkersPerUser(1)
	dataDir := t.TempDir()
	saveAttempt(t, env, dataDir, mintRegistrationFixtureKey(t, env.store))
	stdout := &promptedUser{act: func(string) { t.Error("the command asked for an approval") }}
	var stderr bytes.Buffer
	require.NotEqual(t, cli.ExitOK, registerWithoutAKey(t, env, dataDir, stdout, &stderr))
	assert.Contains(t, stderr.String(), "deregister one first")
}

func saveAttempt(t *testing.T, env *registerEnv, dataDir, key string) {
	t.Helper()
	cfg := workerConfigOf(t, dataDir)
	pending := &config.PendingRegistration{AttemptID: "d9a0425886d148f68a8f94716ed47a78", HubURL: env.url, RegKey: key}
	_, err := pending.GenerateKeypair()
	require.NoError(t, err)
	require.NoError(t, cfg.Validate())
	require.NoError(t, cfg.SavePendingRegistration(pending))
}

// The Hub sends the address and the code, and a hostile Hub must not control the terminal
// of the machine.
func TestPrintApprovalPromptRemovesTerminalControls(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	printApprovalPrompt(&out, hub.RegistrationApprovalPrompt{UserCode: "ABC\x1b[2J-234", URL: "https://hub.example/\x1b]0;title\x07x\ny", ExpiresIn: 20 * time.Second})
	assert.NotContains(t, out.String(), "\x1b")
	assert.NotContains(t, out.String(), "\x07")
	assert.Contains(t, out.String(), "ABC-234")
	assert.NotContains(t, out.String(), "x\ny")
	assert.Contains(t, out.String(), "The code expires in 1 minute…\n")
}

// An address with a loopback host leads to the Hub only on the computer of the command.
func TestPrintApprovalPromptStatesWhereTheAddressWorks(t *testing.T) {
	t.Parallel()
	for address, want := range map[string]string{
		"http://127.0.0.1:4327/?registerWorker=ABC-234": "on this computer",
		"http://[::1]:4327/?registerWorker=ABC-234":     "on this computer",
		"http://localhost:4327/?registerWorker=ABC-234": "on this computer",
		"https://hub.example/?registerWorker=ABC-234":   "on any device",
		"http://192.168.1.20:4327/":                     "on any device",
		"https://localhost.example/":                    "on any device",
	} {
		var out bytes.Buffer
		printApprovalPrompt(&out, hub.RegistrationApprovalPrompt{UserCode: "ABC-234", URL: address, ExpiresIn: 10 * time.Minute})
		assert.Contains(t, out.String(), "Open this address in a browser "+want+", and approve this machine:\n\n    "+address+"\n")
	}
}

func TestPrintApprovalPromptWithoutAnAddress(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	printApprovalPrompt(&out, hub.RegistrationApprovalPrompt{UserCode: "ABC-234", ExpiresIn: 10 * time.Minute})
	assert.Equal(t, "To approve this machine, open Register Worker in LeapMux, and enter the code:\n\n    Code: ABC-234\n\n"+
		"Waiting for the approval. The code expires in 10 minutes…\n", out.String())
}
