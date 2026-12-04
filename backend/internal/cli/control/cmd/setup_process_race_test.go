package cmd

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupCLIProcessesOrderRetirementAndAdmission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX command links")
	}
	const homeEnv = "LEAPMUX_TEST_RETIRE_RACE_HOME"
	const modeEnv = "LEAPMUX_TEST_RETIRE_RACE_MODE"
	const opEnv = "LEAPMUX_TEST_RETIRE_RACE_OP"
	if home := os.Getenv(homeEnv); home != "" {
		fixture := setupFixtureAtHome(t, home)
		var args []string
		switch mode := os.Getenv(modeEnv); mode {
		case "retire":
			args = []string{"setup", "retire", os.Getenv(opEnv), "--yes", "--json"}
		case "history":
			args = []string{"setup", "history", "--json"}
		default:
			boundary, err := strconv.Atoi(mode)
			require.NoError(t, err)
			calls := 0
			fixture.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
				calls++
				if calls == boundary {
					_, err := fmt.Fprintln(os.Stdout, "at admission barrier")
					require.NoError(t, err)
					line, err := bufio.NewReader(os.Stdin).ReadString('\n')
					require.NoError(t, err)
					require.Equal(t, "continue\n", line)
				}
				return func() {}, nil
			}
			args = []string{"setup", "--path", "--yes", "--json"}
		}
		out := fixture.run(args...)
		t.Logf("CLI_EXIT: %d\n%s%s", out.Code, out.Stdout, out.Stderr)
		return
	}

	for _, tc := range []struct {
		name          string
		admissionCall int
	}{
		{"retirement first", 1},
		{"admission first", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSetupFixture(t)
			host := developertools.New(fixture.config)
			inventory, err := host.Inspect(t.Context(), nil)
			require.NoError(t, err)
			exe, err := os.Executable()
			require.NoError(t, err)
			process := func(mode, operation string) *exec.Cmd {
				child := exec.CommandContext(t.Context(), exe, "-test.v", "-test.run=^TestSetupCLIProcessesOrderRetirementAndAdmission$")
				env := filepath.Join(fixture.home, "environment-"+mode)
				child.Env = append(os.Environ(), homeEnv+"="+fixture.home, modeEnv+"="+mode, opEnv+"="+operation,
					"HOME="+filepath.Join(env, "home"), "XDG_STATE_HOME="+filepath.Join(env, "state"), "XDG_CONFIG_HOME="+filepath.Join(env, "config"))
				return child
			}
			apply := process(strconv.Itoa(tc.admissionCall), "")
			input, err := apply.StdinPipe()
			require.NoError(t, err)
			output, err := apply.StdoutPipe()
			require.NoError(t, err)
			var stderr bytes.Buffer
			apply.Stderr = &stderr
			require.NoError(t, apply.Start())
			defer func() {
				_ = apply.Process.Kill()
				_ = apply.Wait()
			}()

			lines := bufio.NewReader(output)
			var atBarrier bool
			for !atBarrier {
				line, err := lines.ReadString('\n')
				require.NoError(t, err, "Apply exited before its admission barrier: %s", line)
				atBarrier = strings.TrimSpace(line) == "at admission barrier"
			}
			batches, err := host.ListOutgoing(t.Context(), "local")
			require.NoError(t, err)
			require.Len(t, batches, 1)
			require.Len(t, batches[0].Destinations, 1)
			slot := batches[0].Destinations[0]
			assert.Equal(t, "unknown", slot.Admission)
			history, err := process("history", "").CombinedOutput()
			require.NoError(t, err, "%s", history)
			assert.Contains(t, string(history), slot.OperationID)
			assert.Contains(t, string(history), `"admission":"unknown"`)

			retire, err := process("retire", slot.OperationID).CombinedOutput()
			require.NoError(t, err, "%s", retire)
			assert.Contains(t, string(retire), slot.OperationID)
			want := pb.SetupRunState_SETUP_RUN_STATE_IN_PROGRESS
			if tc.admissionCall == 1 {
				want = pb.SetupRunState_SETUP_RUN_STATE_RETIRED
				assert.Contains(t, string(retire), "CLI_EXIT: 0")
			} else {
				assert.Contains(t, string(retire), "CLI_EXIT: 1")
			}
			assert.Contains(t, string(retire), want.String())
			bin := filepath.Join(fixture.home, ".local", "bin")
			assert.NoFileExists(t, filepath.Join(bin, "lmx"))
			_, err = io.WriteString(input, "continue\n")
			require.NoError(t, err)
			require.NoError(t, input.Close())
			finished, err := io.ReadAll(lines)
			require.NoError(t, err)
			require.NoError(t, apply.Wait(), "%s\n%s", finished, stderr.String())

			status, err := host.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: slot.OperationID})
			require.NoError(t, err)
			if tc.admissionCall == 1 {
				assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_RETIRED, status.Receipt.State)
				assert.NoFileExists(t, filepath.Join(bin, "lmx"))
			} else {
				assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, status.Receipt.State)
				target, err := os.Readlink(filepath.Join(bin, "lmx"))
				require.NoError(t, err)
				assert.Equal(t, fixture.config.CommandSource, target)
			}
			batches, err = host.ListOutgoing(t.Context(), "local")
			require.NoError(t, err)
			require.Len(t, batches, 1)
			state := "admitted"
			if tc.admissionCall == 1 {
				state = "retired"
			}
			assert.Equal(t, state, batches[0].Destinations[0].Admission)
			for _, mode := range []string{strconv.Itoa(tc.admissionCall), "retire", "history"} {
				assert.NoDirExists(t, filepath.Join(fixture.home, "environment-"+mode))
			}
			root := filepath.Join(fixture.home, ".local", "state", "leapmux", "developer-tools", "cli-fixture")
			assert.FileExists(t, filepath.Join(root, "account.lock"))
			records, err := filepath.Glob(filepath.Join(root, "operations", "*", slot.OperationID+".pb"))
			require.NoError(t, err)
			assert.Len(t, records, 1)
		})
	}
}

func TestSetupCLIReviewsOneHeldUnitOfTheSavedOperation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX command links")
	}
	f := newSetupFixture(t)
	calls := 0
	f.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
		calls++
		if calls > 1 {
			return nil, developertools.ErrReviewChanged
		}
		return func() {}, nil
	}
	interrupted := f.run("setup", "--path", "--yes", "--json")
	require.Contains(t, interrupted.Stdout, "SETUP_RUN_STATE_INTERRUPTED")
	f.config.AdmitUnit = nil
	h := developertools.New(f.config)
	batches, err := h.ListOutgoing(t.Context(), "local")
	require.NoError(t, err)
	require.Len(t, batches, 1)
	require.Len(t, batches[0].Destinations, 1)
	member := batches[0].Destinations[0]
	parentQuery := &pb.GetSetupResultRequest{DestinationId: member.DestinationID, OperationId: member.OperationID}
	prior, err := h.Result(t.Context(), parentQuery)
	require.NoError(t, err)
	require.Len(t, prior.Receipt.Items, 2)
	item := prior.Receipt.Items[0]
	require.True(t, item.CanSupersede)
	require.True(t, prior.Receipt.Items[1].CanSupersede)
	require.Len(t, item.Paths, 1)
	path := item.Paths[0]
	require.NoError(t, os.WriteFile(path, []byte("keep this local command"), 0o600))
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	var revision string
	for _, resource := range status.Resources {
		if resource.Id == item.ResourceId {
			revision = resource.Revision
		}
	}
	require.NotEmpty(t, revision)
	args := []string{"setup", "repair", "--operation", member.OperationID, "--resource", item.ResourceId, "--revision", revision, "--keep", "--json"}
	ambiguous := f.run(append(slices.Clone(args), "--dry-run")...)
	require.NotEqual(t, 0, ambiguous.Code)
	assert.Contains(t, ambiguous.Stdout, "more than one unit needs a fresh review")
	args = append(args, "--unit", item.UnitId)
	preview := f.run(append(slices.Clone(args), "--dry-run")...)
	require.Equal(t, 0, preview.Code, preview.Stdout+preview.Stderr)
	assert.Contains(t, preview.Stdout, "SETUP_ACTION_KEEP_EDIT")
	unchanged, err := h.Result(t.Context(), parentQuery)
	require.NoError(t, err)
	assert.Empty(t, unchanged.Receipt.Items[0].SuccessorOperationId)

	applied := f.run(append(args, "--yes")...)
	require.Equal(t, 0, applied.Code, applied.Stdout+applied.Stderr)
	assert.Contains(t, applied.Stdout, "SETUP_OUTCOME_KEPT")
	updated, err := h.Result(t.Context(), parentQuery)
	require.NoError(t, err)
	assert.NotEmpty(t, updated.Receipt.Items[0].SuccessorOperationId)
	assert.Equal(t, item.UnitId, updated.Receipt.Items[0].SuccessorUnitId)
	assert.True(t, updated.Receipt.Items[1].CanSupersede)
	assert.NoFileExists(t, updated.Receipt.Items[1].Paths[0])
	file, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "keep this local command", string(file))
}
