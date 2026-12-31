package sshworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/util/backoffutil"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker/mux"
	"github.com/leapmux/leapmux/sshworker/sshtest"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "_ssh-bridge" && os.Getenv("LEAPMUX_SUPERVISOR_HELPER_SCENARIO") != "" {
		runSupervisorBridgeHelper()
		os.Exit(0)
	}
}

// TestHelperSupervisorBridge is a real child-process helper invoked over
// sshtest.Server to simulate remote `leapmux _ssh-bridge` behavior across
// bridge, direct, stale-state, worker_deleted, and ephemeral teardown tests.
func TestHelperSupervisorBridge(_ *testing.T) {
	if os.Getenv("LEAPMUX_SUPERVISOR_HELPER_SCENARIO") == "" {
		return
	}
	runSupervisorBridgeHelper()
}

func runSupervisorBridgeHelper() {
	scenario := os.Getenv("LEAPMUX_SUPERVISOR_HELPER_SCENARIO")
	if scenario == "" {
		return
	}

	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper read envelope: %v\n", err)
		os.Exit(1)
	}
	var env BootstrapEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		fmt.Fprintf(os.Stderr, "helper unmarshal envelope: %v\n", err)
		os.Exit(1)
	}

	stateDir := os.Getenv("LEAPMUX_SUPERVISOR_HELPER_STATE_DIR")
	countFile := filepath.Join(stateDir, "launch_count")
	var launchNum int
	if raw, err := os.ReadFile(countFile); err == nil {
		launchNum, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	launchNum++
	_ = os.WriteFile(countFile, []byte(strconv.Itoa(launchNum)), 0o600)

	// Record each launch's envelope for assertions.
	_ = os.WriteFile(filepath.Join(stateDir, fmt.Sprintf("env_%d.json", launchNum)), line, 0o600)

	if env.StopWorker {
		_ = os.WriteFile(filepath.Join(stateDir, "stopped"), []byte("1"), 0o600)
		out, _ := json.Marshal(BridgeSingleShotReply{OK: true, Stopped: true})
		_, _ = os.Stdout.Write(append(out, '\n'))
		os.Exit(0)
	}

	// The remote bridge fails after OpenSSH completed the handshake, as a
	// remote start error does.
	if scenario == "bridge_start_fails" {
		fmt.Fprintln(os.Stderr, "remote bridge failed to start: simulated failure")
		os.Exit(1)
	}

	// Direct mode scenarios.
	if env.TransportMode == BridgeTransportDirect {
		writeDirect := func(r BridgeSingleShotReply) {
			out, _ := json.Marshal(r)
			_, _ = os.Stdout.Write(append(out, '\n'))
		}
		switch scenario {
		case "inband_retry":
			stateMarker := filepath.Join(stateDir, "remote_state_worker_id")
			for {
				if env.ResetStaleRegistration {
					_ = os.Remove(stateMarker)
				}
				rawID, readErr := os.ReadFile(stateMarker)
				wID := strings.TrimSpace(string(rawID))
				reused := readErr == nil && wID != ""
				if !reused {
					if strings.TrimSpace(env.RegistrationKey) == "" {
						if env.AwaitRegistrationRetry {
							writeDirect(BridgeSingleShotReply{
								OK:            false,
								ErrorCode:     BridgeErrorRegistrationRequired,
								Message:       "registration_key is required when state.json is absent",
								AwaitingRetry: true,
							})
							cmdLine, rErr := reader.ReadBytes('\n')
							if rErr != nil {
								os.Exit(0)
							}
							var cmd BridgeControlCommand
							if json.Unmarshal(cmdLine, &cmd) != nil || cmd.Command != BridgeCmdRetryRegister {
								os.Exit(1)
							}
							env.RegistrationKey = cmd.RegistrationKey
							env.ResetStaleRegistration = cmd.ResetStaleRegistration
							env.AwaitRegistrationRetry = false
							continue
						}
						writeDirect(BridgeSingleShotReply{
							OK:        false,
							ErrorCode: BridgeErrorRegistrationRequired,
							Message:   "registration_key is required when state.json is absent",
						})
						os.Exit(1)
					}
					wID = "wrk-direct-inband-" + env.RegistrationKey
					_ = os.WriteFile(stateMarker, []byte(wID), 0o600)
				}
				if env.AwaitRegistrationAck {
					writeDirect(BridgeSingleShotReply{
						OK:                    true,
						WorkerID:              wID,
						ReusedState:           reused,
						UnusedRegistrationKey: reused && env.RegistrationKey != "",
						AwaitingAck:           true,
					})
					cmdLine, rErr := reader.ReadBytes('\n')
					if rErr != nil {
						os.Exit(1)
					}
					var cmd BridgeControlCommand
					if json.Unmarshal(cmdLine, &cmd) != nil {
						os.Exit(1)
					}
					if cmd.Command == BridgeCmdRetryRegister {
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						env.AwaitRegistrationAck = false
						continue
					}
				}
				writeDirect(BridgeSingleShotReply{
					OK:                    true,
					WorkerID:              wID,
					ReusedState:           reused,
					UnusedRegistrationKey: reused && env.RegistrationKey != "",
				})
				os.Exit(0)
			}
		case "direct_reg_required":
			stateMarker := filepath.Join(stateDir, "remote_state_worker_id")
			for {
				if env.ResetStaleRegistration {
					_ = os.Remove(stateMarker)
				}
				rawID, readErr := os.ReadFile(stateMarker)
				wID := strings.TrimSpace(string(rawID))
				reused := readErr == nil && wID != ""
				if !reused {
					if strings.TrimSpace(env.RegistrationKey) == "" {
						if env.AwaitRegistrationRetry {
							writeDirect(BridgeSingleShotReply{
								OK:            false,
								ErrorCode:     BridgeErrorRegistrationRequired,
								Message:       "registration_key is required when state.json is absent",
								AwaitingRetry: true,
							})
							cmdLine, rErr := reader.ReadBytes('\n')
							if rErr != nil {
								os.Exit(0)
							}
							var cmd BridgeControlCommand
							if json.Unmarshal(cmdLine, &cmd) != nil || cmd.Command != BridgeCmdRetryRegister {
								os.Exit(1)
							}
							env.RegistrationKey = cmd.RegistrationKey
							env.ResetStaleRegistration = cmd.ResetStaleRegistration
							env.AwaitRegistrationRetry = false
							continue
						}
						writeDirect(BridgeSingleShotReply{
							OK:        false,
							ErrorCode: BridgeErrorRegistrationRequired,
							Message:   "registration_key is required when state.json is absent",
						})
						os.Exit(1)
					}
					wID = "wrk-direct-fresh"
					_ = os.WriteFile(stateMarker, []byte(wID), 0o600)
				}
				if env.AwaitRegistrationAck {
					writeDirect(BridgeSingleShotReply{
						OK:                    true,
						WorkerID:              wID,
						ReusedState:           reused,
						UnusedRegistrationKey: reused && strings.TrimSpace(env.RegistrationKey) != "",
						AwaitingAck:           true,
					})
					cmdLine, rErr := reader.ReadBytes('\n')
					if rErr != nil {
						os.Exit(1)
					}
					var cmd BridgeControlCommand
					if json.Unmarshal(cmdLine, &cmd) != nil {
						os.Exit(1)
					}
					if cmd.Command == BridgeCmdRetryRegister {
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						env.AwaitRegistrationAck = false
						continue
					}
				}
				reply := BridgeSingleShotReply{
					OK:                    true,
					WorkerID:              wID,
					ReusedState:           reused,
					UnusedRegistrationKey: reused && strings.TrimSpace(env.RegistrationKey) != "",
				}
				out, _ := json.Marshal(reply)
				_ = os.WriteFile(filepath.Join(stateDir, fmt.Sprintf("reply_%d.json", launchNum)), out, 0o600)
				_, _ = os.Stdout.Write(append(out, '\n'))
				os.Exit(0)
			}
		case "direct_stale_retry":
			if !env.ResetStaleRegistration {
				writeDirect(BridgeSingleShotReply{
					OK:                    true,
					WorkerID:              "wrk-stale-direct",
					ReusedState:           true,
					UnusedRegistrationKey: true,
					AwaitingAck:           env.AwaitRegistrationAck,
				})
				if env.AwaitRegistrationAck {
					cmdLine, rErr := reader.ReadBytes('\n')
					if rErr != nil {
						os.Exit(1)
					}
					_ = os.WriteFile(filepath.Join(stateDir, "direct_retry_cmd.json"), cmdLine, 0o600)
					var cmd BridgeControlCommand
					if json.Unmarshal(cmdLine, &cmd) != nil || cmd.Command != BridgeCmdRetryRegister {
						os.Exit(1)
					}
				}
			}
			writeDirect(BridgeSingleShotReply{
				OK:                    true,
				WorkerID:              "wrk-direct-fresh",
				ReusedState:           false,
				UnusedRegistrationKey: false,
			})
			os.Exit(0)
		default:
			if env.AwaitRegistrationAck {
				writeDirect(BridgeSingleShotReply{
					OK:          true,
					WorkerID:    "wrk-direct-fresh",
					AwaitingAck: true,
				})
				cmdLine, rErr := reader.ReadBytes('\n')
				if rErr != nil {
					os.Exit(1)
				}
				var cmd BridgeControlCommand
				if json.Unmarshal(cmdLine, &cmd) != nil || cmd.Command != BridgeCmdProceed {
					os.Exit(1)
				}
			}
			writeDirect(BridgeSingleShotReply{
				OK:                    true,
				WorkerID:              "wrk-direct-fresh",
				ReusedState:           false,
				UnusedRegistrationKey: false,
			})
			os.Exit(0)
		}
	}

	// Optional synchronization gate for single-flight testing.
	if gateFile := os.Getenv("LEAPMUX_SUPERVISOR_HELPER_GATE_FILE"); gateFile != "" {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(gateFile); err == nil {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// Per-launch marker & gate for superseding / unwind tests.
	if os.Getenv("LEAPMUX_SUPERVISOR_HELPER_PER_LAUNCH_GATE") == "1" {
		_ = os.WriteFile(filepath.Join(stateDir, fmt.Sprintf("entered_%d", launchNum)), []byte("1"), 0o600)
		perGate := filepath.Join(stateDir, fmt.Sprintf("gate_%d", launchNum))
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(perGate); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// Bridge mode: emit banner + startup sentinel, then start mux.Session.
	metaBytes, _ := json.Marshal(BridgeStartupMeta{
		Protocol:     1,
		Version:      "0.4.0",
		HubKey:       env.HubKey,
		BridgeSocket: "/tmp/fake.sock",
	})
	_, _ = os.Stdout.WriteString("Welcome to test remote!\n" + MuxSentinel + string(metaBytes) + "\n")

	cmdCh := make(chan BridgeControlCommand, 8)
	sess := mux.New(reader, os.Stdout, mux.Config{
		IsServer: true,
		OnControl: func(p []byte) {
			var cmd BridgeControlCommand
			if json.Unmarshal(p, &cmd) == nil && cmd.Command != "" {
				cmdCh <- cmd
			}
		},
	})

	emitControl := func(ev BridgeControlEvent) {
		b, _ := json.Marshal(ev)
		_ = sess.SendControl(b)
	}
	awaitProceed := func() {
		if !env.AwaitRegistrationAck {
			return
		}
		select {
		case cmd := <-cmdCh:
			if cmd.Command != BridgeCmdProceed {
				os.Exit(1)
			}
		case <-sess.Done():
			os.Exit(0)
		}
	}

	switch scenario {
	case "bridge_and_proxy_check":
		// Actually dial back through the local BridgeProxy over mux!
		h1Client := &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return sess.Open(ctx)
				},
			},
		}
		respAllowed, err := h1Client.Post("http://localhost"+leapmuxv1connect.WorkerConnectorServiceRegisterProcedure, "application/proto", nil)
		if err != nil || respAllowed.StatusCode != http.StatusOK {
			emitControl(BridgeControlEvent{Event: BridgeEventError, ErrorCode: BridgeErrorRegistrationFailed, Message: fmt.Sprintf("allowed route failed: %v", err)})
			_ = sess.Close()
			os.Exit(1)
		}
		_ = respAllowed.Body.Close()

		respBlocked, err := h1Client.Post("http://localhost/leapmux.v1.AuthService/SetInitialSoloPassword", "application/json", nil)
		if err != nil || respBlocked.StatusCode != http.StatusForbidden {
			emitControl(BridgeControlEvent{Event: BridgeEventError, ErrorCode: BridgeErrorRegistrationFailed, Message: "AuthService route was NOT blocked!"})
			_ = sess.Close()
			os.Exit(1)
		}
		_ = respBlocked.Body.Close()

		emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-bridge-1", ReusedState: false, UnusedRegistrationKey: false})
		awaitProceed()
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: "wrk-bridge-1"})
		<-sess.Done()

	case "bridge_stale_retry":
		var seq uint64
		for {
			if !env.ResetStaleRegistration {
				// Emit stale reused worker ID and wait for either an in-band
				// retry_register command or session close (on transport-failure
				// fallback). Block exit on the test close gate when closed so
				// tests prove bridge #2 does not launch until bridge #1 exits.
				emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-stale-bridge", ReusedState: true, UnusedRegistrationKey: true, Seq: seq})
				select {
				case cmd := <-cmdCh:
					if cmd.Command == BridgeCmdRetryRegister {
						seq = cmd.Seq
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						continue
					}
					os.Exit(1)
				case <-sess.Done():
					waitProcessGate(os.Getenv("LEAPMUX_SUPERVISOR_HELPER_CLOSE_GATE_ADDR"))
					_ = os.WriteFile(filepath.Join(stateDir, "first_exited"), []byte("1"), 0o600)
					os.Exit(0)
				}
			}
			// Record whether first_exited was already present when #2 started!
			_, firstDone := os.Stat(filepath.Join(stateDir, "first_exited"))
			if firstDone == nil {
				_ = os.WriteFile(filepath.Join(stateDir, "second_saw_first_exited"), []byte("1"), 0o600)
			}
			emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-bridge-fresh", ReusedState: false, UnusedRegistrationKey: false, Seq: seq})
			awaitProceed()
			emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: "wrk-bridge-fresh", Seq: seq})
			<-sess.Done()
			break
		}

	case "bridge_worker_deleted":
		emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-to-delete", ReusedState: true, UnusedRegistrationKey: true})
		awaitProceed()
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: "wrk-to-delete"})
		deleteGate := filepath.Join(stateDir, "trigger_worker_deleted")
		for {
			if _, err := os.Stat(deleteGate); err == nil {
				break
			}
			select {
			case <-sess.Done():
				os.Exit(0)
			case <-time.After(10 * time.Millisecond):
			}
		}
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerExited, Reason: BridgeExitReasonWorkerDeleted, Message: "deleted by hub"})
		<-sess.Done()

	case "bridge_drop_then_reconnect":
		emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-reconn", ReusedState: launchNum > 1, UnusedRegistrationKey: launchNum > 1})
		awaitProceed()
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: "wrk-reconn"})
		if launchNum == 1 {
			// Wait for test trigger file to simulate an unexpected SSH drop.
			dropFile := filepath.Join(stateDir, "drop_1")
			for {
				if _, err := os.Stat(dropFile); err == nil {
					_ = sess.Close()
					os.Exit(0)
				}
				select {
				case <-sess.Done():
					os.Exit(0)
				case <-time.After(15 * time.Millisecond):
				}
			}
		}
		if launchNum == 2 {
			dropFile := filepath.Join(stateDir, "drop_2")
			for {
				if _, err := os.Stat(dropFile); err == nil {
					_ = sess.Close()
					os.Exit(0)
				}
				select {
				case <-sess.Done():
					os.Exit(0)
				case <-time.After(15 * time.Millisecond):
				}
			}
		}
		<-sess.Done()

	case "ephemeral_graceful":
		emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-ephem", ReusedState: false, UnusedRegistrationKey: false})
		awaitProceed()
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: "wrk-ephem"})
		<-sess.Done()
		// Hold exit behind a test-controlled gate after stdin EOF so the test
		// proves Shutdown waits under its detached timeout before escalating.
		waitProcessGate(os.Getenv("LEAPMUX_SUPERVISOR_HELPER_CLOSE_GATE_ADDR"))
		_ = os.WriteFile(filepath.Join(stateDir, "ephemeral_cleaned"), []byte(env.EphemeralRunID), 0o600)
		os.Exit(0)

	case "worker_hosted_lifecycle":
		stateMarker := filepath.Join(stateDir, "remote_state_worker_id")
		regCountFile := filepath.Join(stateDir, "reg_count")
		dropResetReply := func(reset bool, id string) {
			if reset && id == "wrk-reg-2" && os.Getenv("LEAPMUX_DROP_RESET_REPLY") == "1" {
				_ = sess.Close()
				os.Exit(0)
			}
		}
		nextRegWorkerID := func() string {
			var n int
			if raw, rErr := os.ReadFile(regCountFile); rErr == nil {
				n, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
			}
			n++
			_ = os.WriteFile(regCountFile, []byte(strconv.Itoa(n)), 0o600)
			return fmt.Sprintf("wrk-reg-%d", n)
		}
		var (
			seq      uint64
			workerID string
		)
		for {
			if env.ResetStaleRegistration {
				if strings.TrimSpace(env.RegistrationKey) == "" {
					emitControl(BridgeControlEvent{Event: BridgeEventError, ErrorCode: BridgeErrorRegistrationFailed, Message: "reset requires key", Seq: seq})
					_ = sess.Close()
					os.Exit(1)
				}
				_ = os.Remove(stateMarker)
			}
			rawID, readErr := os.ReadFile(stateMarker)
			existingID := strings.TrimSpace(string(rawID))
			reused := readErr == nil && existingID != ""
			if !reused && strings.TrimSpace(env.RegistrationKey) == "" {
				if env.AwaitRegistrationRetry {
					emitControl(BridgeControlEvent{
						Event:         BridgeEventError,
						ErrorCode:     BridgeErrorRegistrationRequired,
						Message:       "registration_key is required when state.json is absent",
						AwaitingRetry: true,
						Seq:           seq,
					})
					select {
					case cmd := <-cmdCh:
						if cmd.Command != BridgeCmdRetryRegister {
							os.Exit(1)
						}
						seq = cmd.Seq
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						env.AwaitRegistrationRetry = false
						continue
					case <-sess.Done():
						os.Exit(0)
					}
				}
				emitControl(BridgeControlEvent{Event: BridgeEventError, ErrorCode: BridgeErrorRegistrationRequired, Message: "registration_key is required when state.json is absent", Seq: seq})
				_ = sess.Close()
				os.Exit(1)
			}
			if reused {
				workerID = existingID
			} else {
				workerID = nextRegWorkerID()
				_ = os.WriteFile(stateMarker, []byte(workerID), 0o600)
				dropResetReply(env.ResetStaleRegistration, workerID)
			}
			emitControl(BridgeControlEvent{
				Event:                 BridgeEventRegistered,
				WorkerID:              workerID,
				ReusedState:           reused,
				UnusedRegistrationKey: reused && env.RegistrationKey != "",
				Seq:                   seq,
			})
			if env.AwaitRegistrationAck {
				select {
				case cmd := <-cmdCh:
					if cmd.Command == BridgeCmdRetryRegister {
						seq = cmd.Seq
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						env.AwaitRegistrationRetry = false
						continue
					}
				case <-sess.Done():
					os.Exit(0)
				}
			}
			break
		}
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: workerID, Seq: seq})

		dropFile := filepath.Join(stateDir, fmt.Sprintf("drop_%d", launchNum))
		for {
			if _, err := os.Stat(dropFile); err == nil {
				_ = sess.Close()
				os.Exit(0)
			}
			select {
			case cmd := <-cmdCh:
				if cmd.Command != BridgeCmdRetryRegister {
					continue
				}
				if cmd.ResetStaleRegistration {
					if strings.TrimSpace(cmd.RegistrationKey) == "" {
						emitControl(BridgeControlEvent{Event: BridgeEventError, ErrorCode: BridgeErrorRegistrationFailed, Message: "reset requires key", Seq: cmd.Seq})
						_ = sess.Close()
						os.Exit(1)
					}
					_ = os.Remove(stateMarker)
				}
				seq = cmd.Seq
				workerID = nextRegWorkerID()
				_ = os.WriteFile(stateMarker, []byte(workerID), 0o600)
				dropResetReply(cmd.ResetStaleRegistration, workerID)
				emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: workerID, Seq: seq})
				emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: workerID, Seq: seq})
			case <-sess.Done():
				os.Exit(0)
			case <-time.After(10 * time.Millisecond):
			}
		}

	case "inband_retry":
		stateMarker := filepath.Join(stateDir, "remote_state_worker_id")
		var seq uint64
		var workerID string
		for {
			if env.ResetStaleRegistration {
				_ = os.Remove(stateMarker)
			}
			rawID, readErr := os.ReadFile(stateMarker)
			existingID := strings.TrimSpace(string(rawID))
			reused := readErr == nil && existingID != ""
			if !reused && strings.TrimSpace(env.RegistrationKey) == "" {
				if env.AwaitRegistrationRetry {
					emitControl(BridgeControlEvent{
						Event:         BridgeEventError,
						ErrorCode:     BridgeErrorRegistrationRequired,
						Message:       "registration_key is required when state.json is absent",
						AwaitingRetry: true,
						Seq:           seq,
					})
					select {
					case cmd := <-cmdCh:
						if os.Getenv("LEAPMUX_INBAND_DROP_ON_AWAITING_RETRY") == "1" && launchNum == 1 {
							_ = sess.Close()
							os.Exit(0)
						}
						seq = cmd.Seq
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						env.AwaitRegistrationRetry = false
						continue
					case <-sess.Done():
						os.Exit(0)
					}
				}
				emitControl(BridgeControlEvent{Event: BridgeEventError, ErrorCode: BridgeErrorRegistrationRequired, Message: "registration required", Seq: seq})
				_ = sess.Close()
				os.Exit(1)
			}
			if reused {
				workerID = existingID
			} else {
				workerID = "wrk-inband-" + env.RegistrationKey
				_ = os.WriteFile(stateMarker, []byte(workerID), 0o600)
			}
			emitControl(BridgeControlEvent{
				Event:                 BridgeEventRegistered,
				WorkerID:              workerID,
				ReusedState:           reused,
				UnusedRegistrationKey: reused && env.RegistrationKey != "",
				Seq:                   seq,
			})
			if env.AwaitRegistrationAck {
				select {
				case cmd := <-cmdCh:
					if cmd.Command == BridgeCmdRetryRegister {
						seq = cmd.Seq
						env.RegistrationKey = cmd.RegistrationKey
						env.ResetStaleRegistration = cmd.ResetStaleRegistration
						env.AwaitRegistrationRetry = false
						continue
					}
				case <-sess.Done():
					os.Exit(0)
				}
			}
			break
		}
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: workerID, Seq: seq})

		dropFile := filepath.Join(stateDir, "drop_promoted")
		for {
			if _, err := os.Stat(dropFile); err == nil {
				_ = sess.Close()
				os.Exit(0)
			}
			select {
			case cmd := <-cmdCh:
				if cmd.Command != BridgeCmdRetryRegister {
					continue
				}
				if os.Getenv("LEAPMUX_INBAND_DROP_ON_LIVE_RETRY") == "1" && launchNum == 1 {
					_ = sess.Close()
					os.Exit(0)
				}
				prevSeq := seq
				seq = cmd.Seq
				if os.Getenv("LEAPMUX_INBAND_EMIT_STALE_EXIT") == "1" {
					// Inject a stale pre-retry worker_exited frame with older Seq
					// right before the fresh registered event to prove Supervisor ignores it.
					emitControl(BridgeControlEvent{
						Event:   BridgeEventWorkerExited,
						Reason:  BridgeExitReasonWorkerDeleted,
						Message: "stale pre-retry exit",
						Seq:     prevSeq,
					})
				}
				workerID = "wrk-inband-reset-" + cmd.RegistrationKey
				_ = os.WriteFile(stateMarker, []byte(workerID), 0o600)
				emitControl(BridgeControlEvent{
					Event:    BridgeEventRegistered,
					WorkerID: workerID,
					Seq:      seq,
				})
				emitControl(BridgeControlEvent{
					Event:    BridgeEventWorkerStarted,
					WorkerID: workerID,
					Seq:      seq,
				})
			case <-sess.Done():
				os.Exit(0)
			case <-time.After(10 * time.Millisecond):
			}
		}

	case "supersede_keyed":
		wID := fmt.Sprintf("wrk-attempt-%d", launchNum)
		if strings.TrimSpace(env.RegistrationKey) != "" {
			if env.ResetStaleRegistration {
				wID = "wrk-reset-" + env.RegistrationKey
			} else {
				wID = "wrk-keyed-" + env.RegistrationKey
			}
		}
		emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: wID, ReusedState: false, UnusedRegistrationKey: false})
		awaitProceed()
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: wID})
		<-sess.Done()

	default:
		emitControl(BridgeControlEvent{Event: BridgeEventRegistered, WorkerID: "wrk-ok", ReusedState: false, UnusedRegistrationKey: false})
		awaitProceed()
		emitControl(BridgeControlEvent{Event: BridgeEventWorkerStarted, WorkerID: "wrk-ok"})
		<-sess.Done()
	}
	os.Exit(0)
}

type fakeRegCallbacks struct {
	mu               sync.Mutex
	mintCount        int
	revokedKeys      []string
	existingWorkers  map[string]bool
	persistedWorkers map[string]string
	onlineWorkers    map[string]bool
	waitOnlineCalled atomic.Int32
}

func newFakeRegCallbacks() *fakeRegCallbacks {
	return &fakeRegCallbacks{
		existingWorkers:  make(map[string]bool),
		persistedWorkers: make(map[string]string),
		onlineWorkers:    make(map[string]bool),
	}
}

func (f *fakeRegCallbacks) MintRegistrationKey(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mintCount++
	return fmt.Sprintf("lmx_reg_secret_key-%d", f.mintCount), nil
}

func (f *fakeRegCallbacks) RevokeRegistrationKey(_ context.Context, registrationKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokedKeys = append(f.revokedKeys, registrationKey)
	return nil
}

func (f *fakeRegCallbacks) CheckWorkerExists(_ context.Context, _, workerID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.existingWorkers[workerID], nil
}

func (f *fakeRegCallbacks) persistWorkerID(_ context.Context, _, sshHostID, workerID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.persistedWorkers[sshHostID] = workerID
	return nil
}

func (f *fakeRegCallbacks) WaitWorkerOnline(_ context.Context, _ string) error {
	f.waitOnlineCalled.Add(1)
	return nil
}

func setupSupervisorHarness(t *testing.T, scenario string, extraEnv map[string]string) (
	srv *sshtest.Server,
	runner *Runner,
	cfg *leapmuxv1.SshHostConfig,
	stateDir string,
	endpoint *hubtransport.Endpoint,
) {
	t.Helper()
	stateDir = t.TempDir()
	remoteHome := t.TempDir()

	// Create a fake leapmux binary on remote PATH so ensureRemoteBinaryOnSession
	// takes Step 2 immediately without downloading or uploading real binaries.
	fakeBinDir := filepath.Join(remoteHome, "bin")
	require.NoError(t, os.MkdirAll(fakeBinDir, 0o700))
	fakeBin := filepath.Join(fakeBinDir, "leapmux")
	exe, err := os.Executable()
	require.NoError(t, err)
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo '0.4.0'; exit 0; fi\nexec %s -test.run=^TestHelperSupervisorBridge$\n", shellquote.ForOS("linux").Arg(exe))
	testutil.WriteExecutable(t, fakeBin, script)

	envMap := map[string]string{
		"PATH":                                fakeBinDir + ":" + os.Getenv("PATH"),
		"LEAPMUX_SUPERVISOR_HELPER_SCENARIO":  scenario,
		"LEAPMUX_SUPERVISOR_HELPER_STATE_DIR": stateDir,
	}
	maps.Copy(envMap, extraEnv)

	srv, err = sshtest.New(sshtest.Options{
		RemoteHome: remoteHome,
		ExtraEnv:   envMap,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, knownHosts, err := srv.WriteSSHConfig(cfgDir, "testbox")
	require.NoError(t, err)

	runner = &Runner{
		SSHConfigPath:  sshCfgPath,
		KnownHostsPath: knownHosts,
	}
	cfg = &leapmuxv1.SshHostConfig{
		Target:       "testbox",
		DisplayName:  "Test Box",
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING,
	}

	fakeHub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hub-ok"))
	}))
	endpoint, err = hubtransport.New(fakeHub.URL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	return srv, runner, cfg, stateDir, endpoint
}

func TestSupervisorHostKeyTestAndRotation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:   runner,
		Endpoint: endpoint,
		Version:  "0.4.0",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	// 1. Unknown host key returns HOST_KEY_UNKNOWN with fingerprint.
	res, err := sup.Test(context.Background(), cfg, TestOptions{})
	require.NoError(t, err)
	assert.False(t, res.Reachable)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, res.ErrorCode)
	assert.Equal(t, srv.HostKeyFingerprint(), res.GetHostKey().GetFingerprint())
	assert.NotEmpty(t, res.GetHostKey().GetKeyType())

	// 2. Mismatched expected fingerprint is rejected with HOST_KEY_CHANGED (TOCTOU protection).
	resBad, err := sup.Test(context.Background(), cfg, TestOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: "SHA256:wrongfingerprint"})
	require.NoError(t, err)
	assert.False(t, resBad.Reachable)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, resBad.ErrorCode)

	// 3. Matching expected fingerprint trusts and probes successfully.
	resOK, err := sup.Test(context.Background(), cfg, TestOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
	require.NoError(t, err)
	assert.True(t, resOK.Reachable, "err: %s", resOK.ErrorMessage)
	assert.Equal(t, runtime.GOOS, resOK.RemoteOs)
	assert.NotEmpty(t, resOK.RemoteHostname)
	assert.Equal(t, "0.4.0", resOK.ExistingWorkerVersion)

	// 4. Host key rotation refuses BOTH Test(trust=true) and Connect(trust=true) with HOST_KEY_CHANGED.
	newFP, err := srv.RotateHostKey()
	require.NoError(t, err)
	resRot, err := sup.Test(context.Background(), cfg, TestOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: newFP})
	require.NoError(t, err)
	assert.False(t, resRot.Reachable)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, resRot.ErrorCode)
	assert.Equal(t, newFP, resRot.GetHostKey().GetFingerprint())

	_, connErr := sup.Connect(context.Background(), HostSpec{
		ID:          "host-rot",
		OwnerUserID: "usr-1",
		Config:      cfg,
	}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: newFP})
	require.Error(t, connErr)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(connErr))
}

// TestSupervisorConnectIgnoresStaleHostKeyUnderDisabledChecking runs the real
// OpenSSH client against a server whose host key no longer matches its
// known_hosts entry. Under StrictHostKeyChecking no, OpenSSH warns about the
// stale entry and continues, so the host status must never report
// HOST_KEY_CHANGED.
func TestSupervisorConnectIgnoresStaleHostKeyUnderDisabledChecking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	// With password and keyboard-interactive authentication off, OpenSSH
	// prints its warning and no notice after it.
	const disabledChecking = "  StrictHostKeyChecking no\n" +
		"  PasswordAuthentication no\n" +
		"  KbdInteractiveAuthentication no\n"

	newSupervisorWithStaleHostKey := func(t *testing.T, scenario string) (*Supervisor, *leapmuxv1.SshHostConfig) {
		t.Helper()
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, scenario, nil)
		sshConfig, err := os.OpenFile(runner.SSHConfigPath, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = sshConfig.WriteString(disabledChecking)
		require.NoError(t, errors.Join(err, sshConfig.Close()))

		// Record the current key, then rotate it so the entry is stale.
		probe, err := ProbeHostKey(context.Background(), runner, cfg)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(runner.KnownHostsPath, []byte(probe.KnownHostsLine+"\n"), 0o600))
		_, err = srv.RotateHostKey()
		require.NoError(t, err)

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: newFakeRegCallbacks(),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
		return sup, cfg
	}

	t.Run("connects without a host key error", func(t *testing.T) {
		sup, cfg := newSupervisorWithStaleHostKey(t, "ok")
		res, err := sup.Connect(context.Background(), HostSpec{ID: "host-stale-ok", OwnerUserID: "usr-1", Config: cfg}, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, res.Status.GetErrorCode())
	})

	t.Run("reports a remote failure after the handshake instead of a changed host key", func(t *testing.T) {
		sup, cfg := newSupervisorWithStaleHostKey(t, "bridge_start_fails")
		res, err := sup.Connect(context.Background(), HostSpec{ID: "host-stale-fails", OwnerUserID: "usr-1", Config: cfg}, ConnectOptions{})
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, ErrorCodeOf(err))
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, res.Status.GetState())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, res.Status.GetErrorCode())
		assert.Contains(t, res.Status.GetErrorMessage(), "remote bridge failed to start: simulated failure")
		assert.NotContains(t, res.Status.GetErrorMessage(), "REMOTE HOST IDENTIFICATION HAS CHANGED")
		assert.Nil(t, res.Status.GetHostKey(), "a remote failure carries no host key to verify")
	})
}

func TestSupervisorBridgeAndProxyFilter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_and_proxy_check", nil)
	// Reuse the existing PATH binary while reporting the local upload a refresh would select.
	cfg.BinarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	exe, err := os.Executable()
	require.NoError(t, err)
	cb := newFakeRegCallbacks()

	var (
		stagesMu sync.Mutex
		stages   []leapmuxv1.SshHostStage
	)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:          runner,
		LocalBinaryPath: exe,
		Endpoint:        endpoint,
		Version:         "0.4.0",
		Callbacks:       cb,
		PersistWorkerID: cb.persistWorkerID,
		OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
			stagesMu.Lock()
			stages = append(stages, st.Stage)
			stagesMu.Unlock()
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	spec := HostSpec{ID: "host-1", OwnerUserID: "usr-1", Config: cfg}
	res, err := sup.Connect(context.Background(), spec, ConnectOptions{
		TrustHostKey:               true,
		ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
		WaitOnline:                 true,
	})
	require.NoError(t, err)
	assert.Equal(t, "wrk-bridge-1", res.WorkerID)
	require.NotNil(t, res.Status.GetRefreshBuild())
	assert.Equal(t, "0.4.0", res.Status.GetRefreshBuild().GetVersion())
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.State)
	assert.Equal(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY, res.Status.Stage)
	assert.Equal(t, "wrk-bridge-1", cb.persistedWorkers["host-1"])
	assert.Empty(t, cb.revokedKeys, "consumed registration key must not be revoked")
	assert.Equal(t, int32(1), cb.waitOnlineCalled.Load())

	stagesMu.Lock()
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_PROBING)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CHECKING_BINARY)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_CONNECTING_CHANNEL)
	assert.Contains(t, stages, leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY)
	stagesMu.Unlock()

	// Disconnect with stopRemoteWorker=true invokes _ssh-bridge with stop_worker=true.
	require.NoError(t, sup.Disconnect(context.Background(), "host-1", true))
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, sup.Status("host-1").State)
	_, err = os.Stat(filepath.Join(stateDir, "stopped"))
	assert.NoError(t, err, "stop_worker=true must reach remote _ssh-bridge")
}

func startProcessGate(t *testing.T) (addr string, entered <-chan struct{}, release func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	enteredCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() {
		releaseOnce.Do(func() { close(releaseCh) })
	}
	t.Cleanup(func() {
		releaseFn()
		_ = ln.Close()
	})
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		close(enteredCh)
		<-releaseCh
	}()
	return ln.Addr().String(), enteredCh, releaseFn
}

func waitProcessGate(addr string) {
	if addr == "" {
		return
	}
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.Copy(io.Discard, conn)
}

func TestSupervisorStaleStateRetryBridgeAndDirect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("bridge mode verifies reused_state even when spec.WorkerID is empty, waits for bridge #1 exit, and retries with same key", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		gateAddr, enteredClose, releaseClose := startProcessGate(t)
		defer releaseClose()
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_stale_retry", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_CLOSE_GATE_ADDR": gateAddr,
		})
		cb := newFakeRegCallbacks()
		// wrk-stale-bridge is NOT in cb.existingWorkers -> CheckWorkerExists returns false!

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		// Simulate a mid-registration sendBridgeControlCmd transport failure on
		// the stale-state retry so Supervisor closes bridge #1, waits for it to
		// exit, and falls back to launching bridge #2 via takeExecProcess.
		var failedOnce atomic.Bool
		sup.sendControlCmd = func(sess *mux.Session, cmd BridgeControlCommand) error {
			if cmd.Command == BridgeCmdRetryRegister && failedOnce.CompareAndSwap(false, true) {
				return mux.ErrSessionClosed
			}
			return sendBridgeControlCmd(sess, cmd)
		}
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		resCh := make(chan ConnectResult, 1)
		errCh := make(chan error, 1)
		go func() {
			r, e := sup.Connect(ctx, HostSpec{
				ID:          "host-stale-bridge",
				OwnerUserID: "usr-1",
				Config:      cfg,
				WorkerID:    "", // empty on purpose!
			}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
			resCh <- r
			errCh <- e
		}()

		select {
		case <-enteredClose:
		case <-ctx.Done():
			t.Fatal("timed out waiting for bridge #1 to enter close gate")
		}
		// While bridge #1 is held at its exit gate, launch #2 must not have started.
		rawCountDuringClose, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "1", strings.TrimSpace(string(rawCountDuringClose)), "_ssh-bridge #2 must not launch before #1 exits")

		releaseClose()
		require.NoError(t, <-errCh)
		res := <-resCh
		assert.Equal(t, "wrk-bridge-fresh", res.WorkerID)
		assert.Equal(t, "wrk-bridge-fresh", cb.persistedWorkers["host-stale-bridge"])
		assert.Equal(t, 1, cb.mintCount, "must reuse the same still-valid registration key on retry")
		assert.Empty(t, cb.revokedKeys, "key was consumed by retry #2 and must not have been revoked on #1")

		// Verify bridge #1 exited completely BEFORE bridge #2 started!
		_, err = os.Stat(filepath.Join(stateDir, "second_saw_first_exited"))
		assert.NoError(t, err, "_ssh-bridge #1 must exit cleanly before _ssh-bridge #2 starts")

		// Verify launch #2 had reset_stale_registration=true and the same RegistrationKey as #1.
		raw1, err := os.ReadFile(filepath.Join(stateDir, "env_1.json"))
		require.NoError(t, err)
		raw2, err := os.ReadFile(filepath.Join(stateDir, "env_2.json"))
		require.NoError(t, err)
		var env1, env2 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw1, &env1))
		require.NoError(t, json.Unmarshal(raw2, &env2))
		assert.False(t, env1.ResetStaleRegistration)
		assert.True(t, env2.ResetStaleRegistration)
		assert.Equal(t, env1.RegistrationKey, env2.RegistrationKey)
	})

	t.Run("direct mode applies the identical stale-state check and single in-band retry", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "direct_stale_retry", nil)
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Connect(context.Background(), HostSpec{
			ID:           "host-stale-direct",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		assert.Equal(t, "wrk-direct-fresh", res.WorkerID)
		assert.Equal(t, 1, cb.mintCount)
		assert.Empty(t, cb.revokedKeys)

		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "1", strings.TrimSpace(string(rawCount)), "direct stale-state retry must complete in-band on a single process")

		raw1, err := os.ReadFile(filepath.Join(stateDir, "env_1.json"))
		require.NoError(t, err)
		var env1 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw1, &env1))
		assert.Equal(t, BridgeTransportDirect, env1.TransportMode)

		rawCmd, err := os.ReadFile(filepath.Join(stateDir, "direct_retry_cmd.json"))
		require.NoError(t, err)
		var retryCmd BridgeControlCommand
		require.NoError(t, json.Unmarshal(rawCmd, &retryCmd))
		assert.Equal(t, BridgeCmdRetryRegister, retryCmd.Command)
		assert.True(t, retryCmd.ResetStaleRegistration)
		assert.Equal(t, env1.RegistrationKey, retryCmd.RegistrationKey)
	})

	t.Run("passes reset_stale_registration up front when recorded spec.WorkerID no longer exists", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_stale_retry", nil)
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-upfront-reset",
			OwnerUserID: "usr-1",
			Config:      cfg,
			WorkerID:    "wrk-already-gone",
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		assert.Equal(t, "wrk-bridge-fresh", res.WorkerID)

		raw1, err := os.ReadFile(filepath.Join(stateDir, "env_1.json"))
		require.NoError(t, err)
		var env1 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(raw1, &env1))
		assert.True(t, env1.ResetStaleRegistration, "launch #1 must pass reset_stale_registration up front")
	})
}

func TestSupervisorSingleFlightAndWorkerDeleted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("concurrent Connect calls share one single-flight attempt", func(t *testing.T) {
		gateFile := filepath.Join(t.TempDir(), "release-gate")
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "default", map[string]string{"LEAPMUX_SUPERVISOR_HELPER_GATE_FILE": gateFile})
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-sf", OwnerUserID: "usr-1", Config: cfg}
		const callers = 3
		results := make([]ConnectResult, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				results[idx], errs[idx] = sup.Connect(context.Background(), spec, ConnectOptions{
					TrustHostKey:               true,
					ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
				})
			}(i)
		}

		// Wait briefly until launch_count == 1 (first attempt reached the gate),
		// then release the gate.
		require.Eventually(t, func() bool {
			raw, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
			return err == nil && strings.TrimSpace(string(raw)) == "1"
		}, 10*time.Second, 20*time.Millisecond)
		require.NoError(t, os.WriteFile(gateFile, []byte("go"), 0o600))

		wg.Wait()
		for i := range callers {
			require.NoError(t, errs[i])
			assert.Equal(t, "wrk-ok", results[i].WorkerID)
		}
		assert.Equal(t, 1, cb.mintCount, "single-flight must mint exactly one registration key")
		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "1", strings.TrimSpace(string(rawCount)), "single-flight must launch exactly one _ssh-bridge")
	})

	t.Run("worker_exited with worker_deleted surfaces cleanly and revokes unused key without reconnecting", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_worker_deleted", nil)
		cb := newFakeRegCallbacks()
		cb.existingWorkers["wrk-to-delete"] = true

		deletedCh := make(chan *leapmuxv1.SshHostStatus, 1)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				if st.Stage == leapmuxv1.SshHostStage_SSH_HOST_STAGE_WORKER_DELETED {
					select {
					case deletedCh <- st:
					default:
					}
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		_, err = sup.Connect(context.Background(), HostSpec{
			ID:          "host-del",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "trigger_worker_deleted"), []byte("1"), 0o600))

		select {
		case st := <-deletedCh:
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, st.State)
			assert.Contains(t, st.ErrorMessage, "deleted")
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for worker_deleted status")
		}
		assert.Equal(t, []string{"lmx_reg_secret_key-1"}, cb.revokedKeys, "unused registration key must be revoked on reused_state")
	})
}

func TestSupervisorReconnectBackoffBeginDrainAndEphemeralShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("unexpected drop auto-reconnects via quartz.Clock and BeginDrain halts reconnects while keeping active bridges alive", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "bridge_drop_then_reconnect", nil)
		cb := newFakeRegCallbacks()
		cb.existingWorkers["wrk-reconn"] = true

		clk := testutil.NewQuartzMock(t)
		reconnTrap := clk.Trap().NewTimer(ReconnectBackoffTimerTag)
		defer reconnTrap.Close()

		ctx := testutil.WallClockContext(t)

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: cb,
			Clock:     clk,
		})
		require.NoError(t, err)
		sup.newReconnectBackoff = func() *backoffutil.Backoff {
			return backoffutil.NewBackoff(DefaultReconnectInitialDelay, DefaultReconnectMaxDelay, 0)
		}
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// Connect host A (will drop & reconnect) and host B (stays up across BeginDrain).
		_, err = sup.Connect(ctx, HostSpec{ID: "host-a", OwnerUserID: "usr-1", Config: cfg}, ConnectOptions{
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
		})
		require.NoError(t, err)

		// Trigger unexpected drop #1 on host A.
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_1"), []byte("1"), 0o600))

		// Wait deterministically for the reconnect backoff timer!
		timerDur := testutil.WaitForTimer(t, ctx, reconnTrap)
		assert.Equal(t, DefaultReconnectInitialDelay, timerDur)

		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING, sup.Status("host-a").State)
		assert.Equal(t, int32(1), sup.Status("host-a").ReconnectAttempt)

		// Advance clock to fire reconnect #1 and wait for CONNECTED again!
		clk.Advance(DefaultReconnectInitialDelay).MustWait(ctx)
		require.Eventually(t, func() bool {
			return sup.Status("host-a").State == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED &&
				sup.Status("host-a").ReconnectAttempt == 0
		}, 10*time.Second, 20*time.Millisecond)

		// Trigger drop #2 -> wait for backoff timer -> call BeginDrain().
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_2"), []byte("1"), 0o600))
		_ = testutil.WaitForTimer(t, ctx, reconnTrap)

		sup.BeginDrain()

		// New Connect after BeginDrain must fail with ErrSupervisorDraining.
		_, drainErr := sup.Connect(ctx, HostSpec{ID: "host-new", OwnerUserID: "usr-1", Config: cfg}, ConnectOptions{})
		assert.ErrorIs(t, drainErr, ErrSupervisorDraining)

		require.NoError(t, sup.Shutdown(context.Background()))
	})

	t.Run("ephemeral Shutdown closes stdin gracefully and waits under a detached timeout even when caller ctx is canceled", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		gateAddr, enteredClose, releaseClose := startProcessGate(t)
		defer releaseClose()
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "ephemeral_graceful", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_CLOSE_GATE_ADDR": gateAddr,
		})
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:               runner,
			Endpoint:             endpoint,
			Version:              "0.4.0",
			Callbacks:            cb,
			EphemeralStopTimeout: 5 * time.Second,
		})
		require.NoError(t, err)

		_, err = sup.Connect(ctx, HostSpec{
			ID:             "host-ephem",
			OwnerUserID:    "usr-1",
			Config:         cfg,
			EphemeralRunID: "ephem-run-42",
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)

		// Pass an ALREADY-CANCELED context to Shutdown: Supervisor must still
		// give the ephemeral `_ssh-bridge` time to stop and clean up!
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		shutdownDone := make(chan error, 1)
		go func() {
			shutdownDone <- sup.Shutdown(canceledCtx)
		}()

		select {
		case <-enteredClose:
		case <-ctx.Done():
			t.Fatal("timed out waiting for ephemeral _ssh-bridge to receive stdin EOF on Shutdown")
		}
		select {
		case err := <-shutdownDone:
			t.Fatalf("Shutdown returned before ephemeral cleanup finished: %v", err)
		default:
		}

		releaseClose()
		require.NoError(t, <-shutdownDone)

		raw, err := os.ReadFile(filepath.Join(stateDir, "ephemeral_cleaned"))
		require.NoError(t, err, "ephemeral _ssh-bridge must finish cleanup before Shutdown escalates to SIGKILL")
		assert.Equal(t, "ephem-run-42", string(raw))
	})

	t.Run("joining single-flight Connect with WaitOnline waits even when leader skipped WaitOnline", func(t *testing.T) {
		gateFile := filepath.Join(t.TempDir(), "release_gate")
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "ok", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_GATE_FILE": gateFile,
		})
		cb := newFakeRegCallbacks()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-join-wait", OwnerUserID: "usr-1", Config: cfg}
		// Leader starts async connect without WaitOnline.
		_, err = sup.Connect(context.Background(), spec, ConnectOptions{
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
			Async:                      true,
			WaitOnline:                 false,
		})
		require.NoError(t, err)

		// Joiner requests WaitOnline=true while leader is still connecting.
		joinDone := make(chan error, 1)
		go func() {
			_, joinErr := sup.Connect(context.Background(), spec, ConnectOptions{
				WaitOnline: true,
			})
			joinDone <- joinErr
		}()

		require.NoError(t, os.WriteFile(gateFile, []byte("go"), 0o600))
		require.NoError(t, <-joinDone)
		assert.GreaterOrEqual(t, cb.waitOnlineCalled.Load(), int32(1), "joining caller with WaitOnline=true must wait for Worker readiness")
	})

	t.Run("rotated host key on ssh config alias populates resolved known_hosts entry in Test and Connect status", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "ok", nil)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Endpoint:  endpoint,
			Version:   "0.4.0",
			Callbacks: newFakeRegCallbacks(),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// Trust the initial host key under the "devbox" SSH config alias.
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		// Rotate the server key so OpenSSH reports HOST_KEY_CHANGED.
		_, err = srv.RotateHostKey()
		require.NoError(t, err)

		wantEntry := fmt.Sprintf("[%s]:%d", srv.Host(), srv.Port())
		testRes, err := sup.Test(context.Background(), cfg, TestOptions{})
		require.NoError(t, err)
		assert.False(t, testRes.GetReachable())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, testRes.GetErrorCode())
		assert.Equal(t, wantEntry, testRes.GetHostKey().GetKnownHostsEntry())

		connRes, connErr := sup.Connect(context.Background(), HostSpec{
			ID:          "host-rotated-alias",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{})
		require.Error(t, connErr)
		assert.Equal(t, wantEntry, connRes.Status.GetHostKey().GetKnownHostsEntry())
	})

	t.Run("CheckOrTrustHostKey verifies and pins keys without running remote shell commands", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "remote-shell-ran")
		trapShell := filepath.Join(t.TempDir(), "trap-shell.sh")
		testutil.WriteExecutable(t, trapShell, fmt.Sprintf("#!/bin/sh\necho ran > %s\nexit 1\n", shellquote.POSIX.Arg(marker)))

		srv, err := sshtest.New(sshtest.Options{ShellPath: trapShell})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		cfgDir := t.TempDir()
		sshCfgPath, _, knownHosts, err := srv.WriteSSHConfig(cfgDir, "trustbox")
		require.NoError(t, err)
		runner := &Runner{
			SSHConfigPath:  sshCfgPath,
			KnownHostsPath: knownHosts,
		}
		cfg := &leapmuxv1.SshHostConfig{Target: "trustbox"}
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:    runner,
			Version:   "0.4.0",
			Callbacks: newFakeRegCallbacks(),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		wantEntry := fmt.Sprintf("[%s]:%d", srv.Host(), srv.Port())
		wantFP := srv.HostKeyFingerprint()

		// 1. Unknown key inspection returns UNKNOWN with key metadata and zero remote exec calls.
		inspected, err := sup.CheckOrTrustHostKey(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN, inspected.GetState())
		assert.Equal(t, wantFP, inspected.GetHostKey().GetFingerprint())
		assert.NotEmpty(t, inspected.GetHostKey().GetKeyType())
		assert.Equal(t, wantEntry, inspected.GetHostKey().GetKnownHostsEntry())

		// 2. Trust with mismatched fingerprint refuses with CHANGED.
		mismatch, err := sup.CheckOrTrustHostKey(context.Background(), cfg, true, "SHA256:wrong")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, mismatch.GetState())
		assert.Equal(t, wantFP, mismatch.GetHostKey().GetFingerprint())
		assert.Equal(t, wantEntry, mismatch.GetHostKey().GetKnownHostsEntry())

		// 3. Trust with exact fingerprint pins the key and reports newly_trusted=true.
		pinned, err := sup.CheckOrTrustHostKey(context.Background(), cfg, true, wantFP)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, pinned.GetState())
		assert.True(t, pinned.GetNewlyTrusted())
		assert.Equal(t, wantFP, pinned.GetHostKey().GetFingerprint())
		assert.NotEmpty(t, pinned.GetHostKey().GetKeyType())
		assert.Equal(t, wantEntry, pinned.GetHostKey().GetKnownHostsEntry())

		// 4. Subsequent inspection returns TRUSTED with full key metadata and newly_trusted=false.
		already, err := sup.CheckOrTrustHostKey(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, already.GetState())
		assert.False(t, already.GetNewlyTrusted())
		assert.Equal(t, wantFP, already.GetHostKey().GetFingerprint())
		assert.NotEmpty(t, already.GetHostKey().GetKeyType())
		assert.Equal(t, wantEntry, already.GetHostKey().GetKnownHostsEntry())

		// 5. After server key rotation, both inspect and trust refuse with CHANGED.
		newFP, err := srv.RotateHostKey()
		require.NoError(t, err)
		rotated, err := sup.CheckOrTrustHostKey(context.Background(), cfg, false, "")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, rotated.GetState())
		assert.Equal(t, newFP, rotated.GetHostKey().GetFingerprint())
		assert.Equal(t, wantEntry, rotated.GetHostKey().GetKnownHostsEntry())

		rotatedTrust, err := sup.CheckOrTrustHostKey(context.Background(), cfg, true, newFP)
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, rotatedTrust.GetState())
		assert.Equal(t, wantEntry, rotatedTrust.GetHostKey().GetKnownHostsEntry())

		_, statErr := os.Stat(marker)
		assert.True(t, os.IsNotExist(statErr), "CheckOrTrustHostKey must never execute remote shell commands")
	})
}

func TestSupervisorResetPolicy(t *testing.T) {
	t.Parallel()
	for _, confirm := range []bool{false, true} {
		t.Run(fmt.Sprintf("confirm=%t", confirm), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			broker := newTestStubAuthBroker()
			spec := HostSpec{ID: "host", OwnerUserID: "usr", Config: &leapmuxv1.SshHostConfig{Target: "testbox"}}
			// Hold the first admission before the bootstrap goroutine runs.
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var first atomic.Bool
			endpoint, err := hubtransport.New("http://127.0.0.1:1")
			require.NoError(t, err)
			t.Cleanup(endpoint.CloseIdleConnections)
			sup, err := NewSupervisor(SupervisorConfig{
				Runner:   &Runner{SSHBinary: filepath.Join(t.TempDir(), "absent")},
				Endpoint: endpoint, AuthBroker: broker, GatewayWorkerID: "gw",
				OnStatusChange: func(_, _, _ string, _ *leapmuxv1.SshHostStatus, _ int64) {
					if first.CompareAndSwap(false, true) {
						close(entered)
						<-release
					}
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
			for _, id := range []string{"first", "other"} {
				broker.addGrant(&ClaimedGrant{GrantID: id, HostID: spec.ID, GatewayWorkerID: "gw", Action: SignInActionConnect})
			}
			opts := ConnectOptions{Async: true, RequireResetConfirmation: confirm, DesktopAuthGrantID: "first"}
			done := make(chan error, 1)
			go func() {
				_, startErr := sup.Connect(ctx, spec, opts)
				done <- startErr
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("first admission returned before publishing status: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			other := opts
			other.DesktopAuthGrantID = "other"
			joined, err := sup.Connect(ctx, spec, other)
			require.NoError(t, err)
			assert.EqualValues(t, 1, joined.Status.GetGeneration())
			other.RequireResetConfirmation = !confirm
			for _, async := range []bool{false, true} {
				other.Async = async
				_, err = sup.Connect(ctx, spec, other)
				require.ErrorIs(t, err, ErrResetPolicyConflict)
			}
			require.True(t, broker.HasValidGrant("other", "gw", spec.ID, spec.Config, []SignInAction{SignInActionConnect}))
			unblock()
			require.NoError(t, <-done)
			other.ForceReconnect = true
			replacement, err := sup.Connect(ctx, spec, other)
			require.NoError(t, err)
			require.Greater(t, replacement.Status.GetGeneration(), joined.Status.GetGeneration())
			assert.False(t, broker.HasValidGrant("other", "gw", spec.ID, spec.Config, []SignInAction{SignInActionConnect}))
		})
	}
}

func TestSupervisorPreservesActiveConfirmedReset(t *testing.T) {
	t.Parallel()
	sup, err := NewSupervisor(SupervisorConfig{Runner: &Runner{}})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spec := HostSpec{ID: "host", Config: &leapmuxv1.SshHostConfig{Target: "box"}}
	active := &connectAttempt{opts: ConnectOptions{ExpectedResetTarget: &leapmuxv1.SshRegistrationResetTarget{WorkerId: "old"}}, done: make(chan struct{}), cancel: cancel}
	sup.mu.Lock()
	h := sup.getOrCreateHostWithoutMutatingLocked(spec)
	h.activeAttempt = active
	h.generation = 2
	sup.mu.Unlock()
	_, err = sup.Connect(ctx, spec, ConnectOptions{ForceReconnect: true, Async: true})
	assert.ErrorIs(t, err, ErrResetPolicyConflict)
	assert.False(t, active.superseded)
	assert.NoError(t, ctx.Err())
	assert.EqualValues(t, 2, h.generation)
	h.activeAttempt = nil
	require.NoError(t, sup.Shutdown(t.Context()))
}

func TestSupervisorResetRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	t.Parallel()
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "worker_hosted_lifecycle", nil)
	ctx := testutil.WallClockContext(t)
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))
	spec := HostSpec{ID: "host", OwnerUserID: "usr-1", Config: cfg}
	broker := newTestStubAuthBroker()
	start := func() (*Supervisor, *leapmuxv1.SshRegistrationResetTarget) {
		sup, err := NewSupervisor(SupervisorConfig{Runner: runner, Endpoint: endpoint, Version: "0.4.0", GatewayWorkerID: "gw", AuthBroker: broker})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
		require.Empty(t, sup.Status(spec.ID).GetRuntimeId())
		res, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "initial"})
		require.NoError(t, err)
		require.NotEmpty(t, res.Status.GetRuntimeId())
		return sup, &leapmuxv1.SshRegistrationResetTarget{
			Config: cfg, WorkerId: res.WorkerID, Generation: res.Status.GetGeneration(), RuntimeId: res.Status.GetRuntimeId(),
		}
	}
	old, previous := start()
	require.NoError(t, old.Shutdown(ctx))
	current, target := start()
	require.NotEqual(t, previous.RuntimeId, target.RuntimeId)
	require.Equal(t, previous.Generation, target.Generation)
	require.Equal(t, previous.WorkerId, target.WorkerId)
	spec.WorkerID = target.WorkerId
	broker.addGrant(&ClaimedGrant{GrantID: "grant", HostID: spec.ID, GatewayWorkerID: "gw", Action: SignInActionConnect})
	opts := ConnectOptions{ForceReconnect: true, ResetStaleRegistration: true, RequireResetConfirmation: true,
		ExpectedResetTarget: previous, RegistrationKey: "reset", DesktopAuthGrantID: "grant"}
	_, err := current.Connect(ctx, spec, opts)
	require.ErrorIs(t, err, ErrResetTargetChanged)
	require.True(t, broker.HasValidGrant("grant", "gw", spec.ID, cfg, []SignInAction{SignInActionConnect}))
	require.Equal(t, target.Generation, current.Status(spec.ID).GetGeneration())
	opts.ExpectedResetTarget = target
	opts.DesktopAuthGrantID = ""
	res, err := current.Connect(ctx, spec, opts)
	require.NoError(t, err)
	assert.NotEqual(t, target.WorkerId, res.WorkerID)
}

func TestSupervisorConfirmedResetLeavesParkedTestSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	t.Parallel()
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "worker_hosted_lifecycle", nil)
	ctx := testutil.WallClockContext(t)
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))
	broker := newTestStubAuthBroker()
	broker.addGrant(&ClaimedGrant{GrantID: "test", GatewayWorkerID: "gw", Action: SignInActionTest})
	broker.addGrant(&ClaimedGrant{GrantID: "adopt", HostID: "host", GatewayWorkerID: "gw", Action: SignInActionAdoptTest, LinkedTestGrantID: "test"})
	sup, err := NewSupervisor(SupervisorConfig{
		Runner: runner, Endpoint: endpoint, Version: "0.4.0", GatewayWorkerID: "gw", AuthBroker: broker,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
	spec := HostSpec{ID: "host", OwnerUserID: "usr-1", Config: cfg}
	initial, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "initial"})
	require.NoError(t, err)
	spec.WorkerID = initial.WorkerID
	parked, err := sup.Test(ctx, cfg, TestOptions{DesktopAuthGrantID: "test", OwnerUserID: spec.OwnerUserID})
	require.NoError(t, err)
	require.True(t, parked.GetParkedSessionReady())
	srv.ResetAuthAttempts()

	result, err := sup.Connect(ctx, spec, ConnectOptions{
		ForceReconnect: true, ResetStaleRegistration: true, RequireResetConfirmation: true,
		RegistrationKey: "reset", DesktopAuthGrantID: "adopt",
		ExpectedResetTarget: &leapmuxv1.SshRegistrationResetTarget{
			Config: cfg, WorkerId: initial.WorkerID, Generation: initial.Status.GetGeneration(), RuntimeId: initial.Status.GetRuntimeId(),
		},
	})
	require.NoError(t, err)
	assert.NotEqual(t, initial.WorkerID, result.WorkerID)
	assert.Equal(t, int32(1), srv.AuthAttempts(), "confirmed reset must authenticate a fresh SSH session")
	assert.True(t, broker.HasValidGrant("adopt", "gw", spec.ID, cfg, []SignInAction{SignInActionAdoptTest}))
}

func TestSupervisorConfirmedResetLostReply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	t.Parallel()
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			t.Parallel()
			srv, runner, cfg, dir, endpoint := setupSupervisorHarness(t, "worker_hosted_lifecycle", map[string]string{"LEAPMUX_DROP_RESET_REPLY": "1"})
			ctx := testutil.WallClockContext(t)
			require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))
			sup, err := NewSupervisor(SupervisorConfig{Runner: runner, Endpoint: endpoint, Version: "0.4.0"})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
			spec := HostSpec{ID: "host", OwnerUserID: "usr-1", Config: cfg}
			first, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "initial"})
			require.NoError(t, err)
			require.Equal(t, "wrk-reg-1", first.WorkerID)
			spec.WorkerID = first.WorkerID
			opts := ConnectOptions{RegistrationKey: "reset", ResetStaleRegistration: true, ForceReconnect: force}
			if force {
				opts.RequireResetConfirmation = true
				opts.ExpectedResetTarget = &leapmuxv1.SshRegistrationResetTarget{
					Config: cfg, WorkerId: first.WorkerID, Generation: first.Status.GetGeneration(), RuntimeId: first.Status.GetRuntimeId(),
				}
				require.NotEmpty(t, opts.ExpectedResetTarget.RuntimeId)
				changed := cloneHostSpec(spec)
				changed.Config.Target = "different"
				_, err = sup.Connect(ctx, changed, opts)
				require.ErrorIs(t, err, ErrResetTargetChanged)
				sup.mu.Lock()
				sup.hosts[spec.ID].spec = changed
				sup.mu.Unlock()
				_, err = sup.Connect(ctx, spec, opts)
				require.ErrorIs(t, err, ErrResetTargetChanged)
				sup.mu.Lock()
				sup.hosts[spec.ID].spec = cloneHostSpec(spec)
				sup.mu.Unlock()
				require.Equal(t, first.Status.GetGeneration(), sup.Status(spec.ID).GetGeneration())
				require.Equal(t, first.Status.GetState(), sup.Status(spec.ID).GetState())
			}
			_, err = sup.Connect(ctx, spec, opts)
			want := "3"
			if force {
				require.Error(t, err)
				want = "2"
			} else {
				require.NoError(t, err)
			}
			count, readErr := os.ReadFile(filepath.Join(dir, "reg_count"))
			require.NoError(t, readErr)
			assert.Equal(t, want, string(count))
		})
	}
}

func TestSupervisorWorkerHostedGenerationAndReconnect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("Callbacks nil with PersistWorkerID stamps accurate Generation across lifecycle and handles registration_required and ResetStaleRegistration", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "worker_hosted_lifecycle", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		ctx := testutil.WallClockContext(t)
		clk := testutil.NewQuartzMock(t)
		clk.Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)).MustWait(ctx)
		reconnTrap := clk.Trap().NewTimer(ReconnectBackoffTimerTag)
		defer reconnTrap.Close()

		var (
			mu         sync.Mutex
			persisted  []string
			broadcasts []*leapmuxv1.SshHostStatus
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			Clock:    clk,
			PersistWorkerID: func(_ context.Context, _, _, workerID string) error {
				mu.Lock()
				persisted = append(persisted, workerID)
				mu.Unlock()
				return nil
			},
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				mu.Lock()
				broadcasts = append(broadcasts, st)
				mu.Unlock()
			},
		})
		require.NoError(t, err)
		sup.newReconnectBackoff = func() *backoffutil.Backoff {
			return backoffutil.NewBackoff(DefaultReconnectInitialDelay, DefaultReconnectMaxDelay, 0)
		}
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-wh", OwnerUserID: "usr-1", Config: cfg}

		// Absent host in Snapshot carries Generation 0.
		_, absentSt, _ := sup.Snapshot(spec.ID)
		assert.Equal(t, uint64(0), absentSt.GetGeneration())

		// 1. Keyless connect when remote credentials.json is absent fails with REGISTRATION_REQUIRED.
		resMiss, errMiss := sup.Connect(ctx, spec, ConnectOptions{})
		require.Error(t, errMiss)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(errMiss))
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, resMiss.Status.GetErrorCode())
		gen1 := resMiss.Status.GetGeneration()
		assert.Equal(t, uint64(1), gen1)
		// Every status broadcast during attempt 1 carries generation == 1.
		mu.Lock()
		require.NotEmpty(t, broadcasts)
		for _, st := range broadcasts {
			assert.Equal(t, gen1, st.GetGeneration())
		}
		broadcasts = nil
		mu.Unlock()

		// 2. Connect with caller-supplied RegistrationKey registers in-band on the paused bridge and persists worker_id via PersistWorkerID.
		resReg, errReg := sup.Connect(ctx, spec, ConnectOptions{
			RegistrationKey: "lmx_reg_client_1",
		})
		require.NoError(t, errReg)
		assert.Equal(t, "wrk-reg-1", resReg.WorkerID)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, resReg.Status.GetState())
		gen2 := resReg.Status.GetGeneration()
		assert.Equal(t, uint64(2), gen2)
		mu.Lock()
		assert.Equal(t, []string{"wrk-reg-1"}, persisted)
		for _, st := range broadcasts {
			assert.Equal(t, gen2, st.GetGeneration())
		}
		broadcasts = nil
		mu.Unlock()

		// 3. Connect with ResetStaleRegistration=true while already CONNECTED resets and registers fresh in-band!
		resReset, errReset := sup.Connect(ctx, spec, ConnectOptions{
			RegistrationKey:        "lmx_reg_client_2",
			ResetStaleRegistration: true,
		})
		require.NoError(t, errReset)
		assert.Equal(t, "wrk-reg-2", resReset.WorkerID)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, resReset.Status.GetState())
		gen3 := resReset.Status.GetGeneration()
		assert.Greater(t, gen3, gen2)

		// 4. Unexpected drop while remote state exists reconnects automatically without a key.
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_1"), []byte("1"), 0o600))
		_ = testutil.WaitForTimer(t, ctx, reconnTrap)
		clk.Advance(DefaultReconnectInitialDelay).MustWait(ctx)
		require.Eventually(t, func() bool {
			st := sup.Status(spec.ID)
			return st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED && st.GetReconnectAttempt() == 0
		}, 10*time.Second, 20*time.Millisecond)
		assert.Equal(t, gen3, sup.Status(spec.ID).GetGeneration())

		// 5. Unexpected drop after remote credentials.json is removed stops reconnect loop permanently with REGISTRATION_REQUIRED.
		require.NoError(t, os.Remove(filepath.Join(stateDir, "remote_state_worker_id")))
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_2"), []byte("1"), 0o600))
		_ = testutil.WaitForTimer(t, ctx, reconnTrap)
		clk.Advance(DefaultReconnectInitialDelay).MustWait(ctx)
		require.Eventually(t, func() bool {
			st := sup.Status(spec.ID)
			return st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR &&
				st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED
		}, 10*time.Second, 20*time.Millisecond)

		// 6. stopHost (Disconnect) increments generation.
		require.NoError(t, sup.Disconnect(ctx, spec.ID, false))
		genAfterStop := sup.Status(spec.ID).GetGeneration()
		assert.Greater(t, genAfterStop, gen3)

		// 7. ResetStaleRegistration=true from disconnected with empty key is rejected.
		_, errEmptyReset := sup.Connect(ctx, spec, ConnectOptions{ResetStaleRegistration: true})
		require.Error(t, errEmptyReset)

		// 8. Connect from DISCONNECTED with ResetStaleRegistration=true and a
		// non-empty RegistrationKey clears stale remote state and registers fresh.
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-stale-disconnected"), 0o600))
		resDiscReset, errDiscReset := sup.Connect(ctx, spec, ConnectOptions{
			RegistrationKey:        "lmx_reg_client_3",
			ResetStaleRegistration: true,
		})
		require.NoError(t, errDiscReset)
		assert.Equal(t, "wrk-reg-3", resDiscReset.WorkerID)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, resDiscReset.Status.GetState())
		assert.Equal(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY, resDiscReset.Status.GetStage())
		assert.Greater(t, resDiscReset.Status.GetGeneration(), genAfterStop)
		assert.Equal(t, clk.Now().UnixMilli(), resDiscReset.LastConnectedAtMs)

		rawEnv4, err := os.ReadFile(filepath.Join(stateDir, "env_4.json"))
		require.NoError(t, err)
		var env4 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(rawEnv4, &env4))
		assert.True(t, env4.ResetStaleRegistration)
		assert.Equal(t, "lmx_reg_client_3", env4.RegistrationKey)

		rawStateMarker, err := os.ReadFile(filepath.Join(stateDir, "remote_state_worker_id"))
		require.NoError(t, err)
		assert.Equal(t, "wrk-reg-3", strings.TrimSpace(string(rawStateMarker)))

		mu.Lock()
		require.NotEmpty(t, persisted)
		assert.Equal(t, "wrk-reg-3", persisted[len(persisted)-1])
		mu.Unlock()
	})

	t.Run("direct mode maps registration_required, reuses existing state without key under Callbacks nil, and rejects invalid direct Hub URLs", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "direct_reg_required", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		clk := testutil.NewQuartzMock(t)
		clk.Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)).MustWait(ctx)

		type persistedEntry struct {
			owner    string
			hostID   string
			workerID string
		}
		var (
			persistedMu sync.Mutex
			persisted   []persistedEntry
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			Clock:    clk,
			PersistWorkerID: func(_ context.Context, ownerUserID, sshHostID, workerID string) error {
				persistedMu.Lock()
				persisted = append(persisted, persistedEntry{
					owner:    ownerUserID,
					hostID:   sshHostID,
					workerID: workerID,
				})
				persistedMu.Unlock()
				return nil
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// Invalid direct Hub URLs must be rejected.
		for _, badURL := range []string{"", "http://", "https://", "http://:8080", "unix:/tmp/hub.sock", "npipe:////./pipe/leapmux"} {
			_, urlErr := sup.Connect(ctx, HostSpec{
				ID:           "host-bad-url",
				OwnerUserID:  "usr-1",
				Config:       cfg,
				DirectHubURL: badURL,
			}, ConnectOptions{})
			require.Error(t, urlErr, "direct URL %q must be rejected", badURL)
			assert.False(t, IsValidDirectHubURL(badURL), "IsValidDirectHubURL(%q)", badURL)
		}

		// Valid direct Hub URL without key and absent remote state receives SSH_ERROR_CODE_REGISTRATION_REQUIRED.
		res, err := sup.Connect(ctx, HostSpec{
			ID:           "host-direct-rr",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}, ConnectOptions{})
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(err))
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, res.Status.GetErrorCode())
		persistedMu.Lock()
		assert.Empty(t, persisted)
		persistedMu.Unlock()

		// Existing remote state in direct mode with Callbacks=nil and empty
		// RegistrationKey succeeds with reusedState=true and invokes PersistWorkerID.
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-direct-reused"), 0o600))
		resReuse, errReuse := sup.Connect(ctx, HostSpec{
			ID:           "host-direct-reuse",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}, ConnectOptions{})
		require.NoError(t, errReuse)
		assert.Equal(t, "wrk-direct-reused", resReuse.WorkerID)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, resReuse.Status.GetState())
		assert.Equal(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_READY, resReuse.Status.GetStage())
		assert.Equal(t, clk.Now().UnixMilli(), resReuse.LastConnectedAtMs)

		persistedMu.Lock()
		assert.Equal(t, []persistedEntry{{
			owner:    "usr-1",
			hostID:   "host-direct-reuse",
			workerID: "wrk-direct-reused",
		}}, persisted)
		persistedMu.Unlock()

		rawEnv2, err := os.ReadFile(filepath.Join(stateDir, "env_2.json"))
		require.NoError(t, err)
		var env2 BootstrapEnvelope
		require.NoError(t, json.Unmarshal(rawEnv2, &env2))
		assert.Equal(t, BridgeTransportDirect, env2.TransportMode)
		assert.Empty(t, env2.RegistrationKey)
		assert.False(t, env2.ResetStaleRegistration)

		rawReply2, err := os.ReadFile(filepath.Join(stateDir, "reply_2.json"))
		require.NoError(t, err)
		var reply2 BridgeSingleShotReply
		require.NoError(t, json.Unmarshal(rawReply2, &reply2))
		assert.True(t, reply2.ReusedState)
		assert.False(t, reply2.UnusedRegistrationKey)
	})
}

func TestSupervisorSingleFlightSuperseding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("keyed caller supersedes keyless attempt without spurious ERROR, rejects pre-canceled ctx, and prevents stale WorkerID overwrite", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "supersede_keyed", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_PER_LAUNCH_GATE": "1",
		})
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		var (
			mu         sync.Mutex
			broadcasts []*leapmuxv1.SshHostStatus
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				mu.Lock()
				broadcasts = append(broadcasts, st)
				mu.Unlock()
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-sup-1", OwnerUserID: "usr-1", Config: cfg}

		// Start keyless async attempt #1 and wait until helper process #1 is at gate_1.
		snap1, err := sup.Connect(context.Background(), spec, ConnectOptions{Async: true})
		require.NoError(t, err)
		gen1 := snap1.Status.GetGeneration()
		require.Eventually(t, func() bool {
			_, statErr := os.Stat(filepath.Join(stateDir, "entered_1"))
			return statErr == nil
		}, 10*time.Second, 15*time.Millisecond)

		// A pre-canceled context with RegistrationKey must NOT supersede active attempt #1!
		canceledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		_, cancelErr := sup.Connect(canceledCtx, spec, ConnectOptions{RegistrationKey: "lmx_canceled"})
		require.ErrorIs(t, cancelErr, context.Canceled)
		assert.Equal(t, gen1, sup.Status(spec.ID).GetGeneration(), "pre-canceled ctx must not bump generation or supersede attempt #1")

		// Start keyed superseding attempt #2 AND a non-superseding caller #3 during supersede unwind.
		// Release gate_2 immediately so #2 finishes quickly once #1 unwinds.
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "gate_2"), []byte("go"), 0o600))

		res2Ch := make(chan ConnectResult, 1)
		err2Ch := make(chan error, 1)
		go func() {
			r, e := sup.Connect(context.Background(), spec, ConnectOptions{RegistrationKey: "key-super"})
			res2Ch <- r
			err2Ch <- e
		}()

		// Wait until attempt #1 is marked superseded (generation bumped above gen1),
		// then launch a non-superseding caller #3 while #1 is still blocked on gate_1.
		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() > gen1
		}, 5*time.Second, 10*time.Millisecond)

		res3Ch := make(chan ConnectResult, 1)
		err3Ch := make(chan error, 1)
		go func() {
			r, e := sup.Connect(context.Background(), spec, ConnectOptions{})
			res3Ch <- r
			err3Ch <- e
		}()

		// Release gate_1 so attempt #1 exits (even if it races finishing, its
		// stale WorkerID must NOT overwrite attempt #2).
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "gate_1"), []byte("go"), 0o600))

		require.NoError(t, <-err2Ch)
		res2 := <-res2Ch
		require.NoError(t, <-err3Ch)
		res3 := <-res3Ch

		assert.Equal(t, "wrk-keyed-key-super", res2.WorkerID)
		assert.Equal(t, "wrk-keyed-key-super", res3.WorkerID)
		assert.Greater(t, res2.Status.GetGeneration(), gen1)

		// Zero spurious ERROR broadcasts from canceling attempt #1!
		mu.Lock()
		for _, st := range broadcasts {
			assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, st.GetState(), "superseded attempt must not publish spurious ERROR")
		}
		mu.Unlock()
	})

	t.Run("superseder ctx cancel during unwind transitions status out of CONNECTING, handles non-superseding waiter, and never recreates Removed host", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "supersede_keyed", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		type attemptGate struct {
			once    sync.Once
			entered chan struct{}
			release chan struct{}
		}
		var (
			gateMu sync.Mutex
			gates  = map[string]*attemptGate{}
		)
		addGate := func(hostID string) *attemptGate {
			g := &attemptGate{
				entered: make(chan struct{}),
				release: make(chan struct{}),
			}
			gateMu.Lock()
			gates[hostID] = g
			gateMu.Unlock()
			t.Cleanup(func() {
				select {
				case <-g.release:
				default:
					close(g.release)
				}
			})
			return g
		}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			OnStatusChange: func(_, hostID, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				if st.GetStage() != leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING || st.GetGeneration() != 1 {
					return
				}
				gateMu.Lock()
				g := gates[hostID]
				gateMu.Unlock()
				if g != nil {
					g.once.Do(func() { close(g.entered) })
					<-g.release
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// Sub-case A: superseder cancels mid-unwind -> status leaves CONNECTING
		// and a concurrent non-superseding waiter waits on existing.done and then
		// connects cleanly once attempt #1 releases.
		specA := HostSpec{ID: "host-sup-cancel", OwnerUserID: "usr-1", Config: cfg}
		gateA := addGate(specA.ID)
		snap1, err := sup.Connect(context.Background(), specA, ConnectOptions{Async: true})
		require.NoError(t, err)
		gen1 := snap1.Status.GetGeneration()
		select {
		case <-gateA.entered:
		case <-time.After(15 * time.Second):
			t.Fatal("attempt #1 did not reach registering gate")
		}

		supCtx, supCancel := context.WithCancel(context.Background())
		supDone := make(chan error, 1)
		go func() {
			_, e := sup.Connect(supCtx, specA, ConnectOptions{RegistrationKey: "key-aborted"})
			supDone <- e
		}()

		require.Eventually(t, func() bool {
			return sup.Status(specA.ID).GetGeneration() > gen1
		}, 5*time.Second, 10*time.Millisecond)

		// Cancel the superseder BEFORE attempt #1 exits (gateA still blocks attempt #1).
		supCancel()
		require.ErrorIs(t, <-supDone, context.Canceled)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, sup.Status(specA.ID).GetState(), "canceling superseder mid-unwind must transition status out of CONNECTING")

		// A non-superseding caller arriving now waits on existing.done and then
		// launches attempt #2 cleanly once gateA is released.
		waiterDone := make(chan ConnectResult, 1)
		waiterErr := make(chan error, 1)
		go func() {
			r, e := sup.Connect(context.Background(), specA, ConnectOptions{})
			waiterDone <- r
			waiterErr <- e
		}()
		close(gateA.release)
		require.NoError(t, <-waiterErr)
		resWaiter := <-waiterDone
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, resWaiter.Status.GetState())

		// Sub-case B: Remove during supersede unwind + canceled superseder must NOT recreate removed host.
		specB := HostSpec{ID: "host-sup-remove", OwnerUserID: "usr-1", Config: cfg}
		gateB := addGate(specB.ID)
		snapB, err := sup.Connect(context.Background(), specB, ConnectOptions{Async: true})
		require.NoError(t, err)
		genB := snapB.Status.GetGeneration()
		select {
		case <-gateB.entered:
		case <-time.After(15 * time.Second):
			t.Fatal("specB attempt #1 did not reach registering gate")
		}

		supBCtx, supBCancel := context.WithCancel(context.Background())
		supBDone := make(chan error, 1)
		go func() {
			_, e := sup.Connect(supBCtx, specB, ConnectOptions{RegistrationKey: "key-removed"})
			supBDone <- e
		}()
		require.Eventually(t, func() bool {
			return sup.Status(specB.ID).GetGeneration() > genB
		}, 5*time.Second, 10*time.Millisecond)

		// Remove the host while attempt #1 is blocked on gateB, then cancel superseder and release gateB.
		removeDone := make(chan error, 1)
		go func() {
			removeDone <- sup.Remove(context.Background(), specB.ID)
		}()
		require.Eventually(t, func() bool {
			_, st, _ := sup.Snapshot(specB.ID)
			return st.GetGeneration() == 0
		}, 5*time.Second, 10*time.Millisecond)
		supBCancel()
		close(gateB.release)
		require.NoError(t, <-removeDone)
		require.Error(t, <-supBDone)

		// Host MUST remain removed (absent from s.hosts -> Generation 0).
		_, removedSt, _ := sup.Snapshot(specB.ID)
		assert.Equal(t, uint64(0), removedSt.GetGeneration(), "aborted superseder must not recreate a Remove()d host")

		// Sub-case C (deterministic): Remove during supersede unwind with an
		// UNCANCELED superseder must never resurrect the removed host when
		// existing.done closes.
		specC := HostSpec{ID: "host-sup-remove-uncanceled", OwnerUserID: "usr-1", Config: cfg}
		gateC := addGate(specC.ID)
		snapC, err := sup.Connect(context.Background(), specC, ConnectOptions{Async: true})
		require.NoError(t, err)
		genC := snapC.Status.GetGeneration()
		select {
		case <-gateC.entered:
		case <-time.After(15 * time.Second):
			t.Fatal("specC attempt #1 did not reach registering gate")
		}

		supCDone := make(chan error, 1)
		go func() {
			_, e := sup.Connect(context.Background(), specC, ConnectOptions{RegistrationKey: "key-removed-uncanceled"})
			supCDone <- e
		}()
		require.Eventually(t, func() bool {
			return sup.Status(specC.ID).GetGeneration() > genC
		}, 5*time.Second, 10*time.Millisecond)

		removeCDone := make(chan error, 1)
		go func() {
			removeCDone <- sup.Remove(context.Background(), specC.ID)
		}()
		// Wait until Remove has deleted specC from s.hosts while attempt #1 is still blocked on gateC.
		require.Eventually(t, func() bool {
			_, st, _ := sup.Snapshot(specC.ID)
			return st.GetGeneration() == 0
		}, 5*time.Second, 10*time.Millisecond)

		// Now let attempt #1 finish; the uncanceled superseder wakes on <-existing.done
		// and MUST abort instead of resurrecting the deleted host.
		close(gateC.release)
		require.NoError(t, <-removeCDone)
		require.Error(t, <-supCDone, "superseder must fail when host is Remove()d during unwind")

		_, removedStC, _ := sup.Snapshot(specC.ID)
		assert.Equal(t, uint64(0), removedStC.GetGeneration(), "uncanceled superseder must not resurrect a Remove()d host")
	})

	t.Run("TrustHostKey supersedes untrusted attempt and BeginDrain during unwind transitions to DISCONNECTED", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "supersede_keyed", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		type attemptGate struct {
			once    sync.Once
			entered chan struct{}
			release chan struct{}
		}
		var (
			gateMu sync.Mutex
			gates  = map[string]*attemptGate{}
		)
		addGate := func(hostID string) *attemptGate {
			g := &attemptGate{
				entered: make(chan struct{}),
				release: make(chan struct{}),
			}
			gateMu.Lock()
			gates[hostID] = g
			gateMu.Unlock()
			t.Cleanup(func() {
				select {
				case <-g.release:
				default:
					close(g.release)
				}
			})
			return g
		}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			OnStatusChange: func(_, hostID, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				if st.GetStage() != leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING || st.GetGeneration() != 1 {
					return
				}
				gateMu.Lock()
				g := gates[hostID]
				gateMu.Unlock()
				if g != nil {
					g.once.Do(func() { close(g.entered) })
					<-g.release
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// 1. TrustHostKey=true supersedes an active attempt started with TrustHostKey=false.
		specTrust := HostSpec{ID: "host-sup-trust", OwnerUserID: "usr-1", Config: cfg}
		gateTrust := addGate(specTrust.ID)
		snap1, err := sup.Connect(context.Background(), specTrust, ConnectOptions{Async: true})
		require.NoError(t, err)
		gen1 := snap1.Status.GetGeneration()
		select {
		case <-gateTrust.entered:
		case <-time.After(15 * time.Second):
			t.Fatal("specTrust attempt #1 did not reach registering gate")
		}

		trustResCh := make(chan ConnectResult, 1)
		trustErrCh := make(chan error, 1)
		go func() {
			r, e := sup.Connect(context.Background(), specTrust, ConnectOptions{
				TrustHostKey:               true,
				ExpectedHostKeyFingerprint: srv.HostKeyFingerprint(),
			})
			trustResCh <- r
			trustErrCh <- e
		}()
		require.Eventually(t, func() bool {
			return sup.Status(specTrust.ID).GetGeneration() > gen1
		}, 5*time.Second, 10*time.Millisecond)
		close(gateTrust.release)
		require.NoError(t, <-trustErrCh)
		trustRes := <-trustResCh
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, trustRes.Status.GetState())
		assert.Greater(t, trustRes.Status.GetGeneration(), gen1)

		// 2. BeginDrain during supersede unwind returns ErrSupervisorDraining and
		// transitions h.status to DISCONNECTED instead of leaving CONNECTING.
		specDrain := HostSpec{ID: "host-sup-drain", OwnerUserID: "usr-1", Config: cfg}
		gateDrain := addGate(specDrain.ID)
		snapD, err := sup.Connect(context.Background(), specDrain, ConnectOptions{Async: true})
		require.NoError(t, err)
		genD := snapD.Status.GetGeneration()
		select {
		case <-gateDrain.entered:
		case <-time.After(15 * time.Second):
			t.Fatal("specDrain attempt #1 did not reach registering gate")
		}

		drainErrCh := make(chan error, 1)
		go func() {
			_, e := sup.Connect(context.Background(), specDrain, ConnectOptions{RegistrationKey: "key-drain"})
			drainErrCh <- e
		}()
		require.Eventually(t, func() bool {
			return sup.Status(specDrain.ID).GetGeneration() > genD
		}, 5*time.Second, 10*time.Millisecond)

		sup.BeginDrain()
		require.ErrorIs(t, <-drainErrCh, ErrSupervisorDraining)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, sup.Status(specDrain.ID).GetState())
		close(gateDrain.release)
	})

	t.Run("superseded err==nil completion does not overwrite WorkerID or LastConnectedAtMs", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "direct_reg_required", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-stale-superseded"), 0o600))

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		clk := testutil.NewQuartzMock(t)
		clk.Set(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)).MustWait(ctx)
		require.Positive(t, clk.Now().UnixMilli())

		enteredPersist := make(chan struct{})
		releasePersist := make(chan struct{})
		var persistOnce sync.Once
		t.Cleanup(func() {
			select {
			case <-releasePersist:
			default:
				close(releasePersist)
			}
		})

		var (
			broadcastMu sync.Mutex
			broadcasts  []*leapmuxv1.SshHostStatus
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			Clock:    clk,
			PersistWorkerID: func(_ context.Context, _, _, _ string) error {
				persistOnce.Do(func() { close(enteredPersist) })
				<-releasePersist
				return nil
			},
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				broadcastMu.Lock()
				broadcasts = append(broadcasts, st)
				broadcastMu.Unlock()
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{
			ID:           "host-sup-err-nil",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}

		// Launch keyless attempt #1 and pause it inside PersistWorkerID right before
		// runConnectAttempt returns (reportedWorkerID, nil, nil).
		snap1, err := sup.Connect(ctx, spec, ConnectOptions{Async: true})
		require.NoError(t, err)
		gen1 := snap1.Status.GetGeneration()
		select {
		case <-enteredPersist:
		case <-ctx.Done():
			t.Fatal("attempt #1 did not reach PersistWorkerID gate")
		}

		sup.mu.Lock()
		attempt1 := sup.hosts[spec.ID].activeAttempt
		sup.mu.Unlock()
		require.NotNil(t, attempt1)

		// Supersede attempt #1 and cancel the superseder before attempt #1 exits
		// PersistWorkerID so no replacement attempt overwrites h.spec.WorkerID or
		// h.lastConnectedAtMs afterward.
		supCtx, supCancel := context.WithCancel(ctx)
		supDone := make(chan error, 1)
		go func() {
			_, e := sup.Connect(supCtx, spec, ConnectOptions{RegistrationKey: "key-sup-cancel"})
			supDone <- e
		}()

		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() > gen1
		}, 5*time.Second, 10*time.Millisecond)
		genAfterSupersede := sup.Status(spec.ID).GetGeneration()

		supCancel()
		require.ErrorIs(t, <-supDone, context.Canceled)

		// Release attempt #1 so runConnectAttempt returns err == nil and reaches
		// the superseded-completion guard.
		close(releasePersist)
		select {
		case <-attempt1.done:
		case <-ctx.Done():
			t.Fatal("superseded attempt #1 did not finish")
		}

		require.NoError(t, attempt1.err, "attempt #1 must reach the err == nil superseded-completion guard")

		gotWorkerID, gotStatus, gotLastMs := sup.Snapshot(spec.ID)
		assert.Empty(t, gotWorkerID, "superseded err == nil completion must not overwrite h.spec.WorkerID")
		assert.Zero(t, gotLastMs, "superseded err == nil completion must not overwrite h.lastConnectedAtMs")
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, gotStatus.GetState())
		assert.Equal(t, genAfterSupersede, gotStatus.GetGeneration())

		broadcastMu.Lock()
		for _, st := range broadcasts {
			assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, st.GetState(),
				"superseded err == nil completion must not publish CONNECTED")
		}
		broadcastMu.Unlock()
	})

	t.Run("ResetStaleRegistration supersedes active keyed non-reset attempt without spurious ERROR", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "supersede_keyed", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()

		enteredRegistering := make(chan struct{})
		releaseRegistering := make(chan struct{})
		var gateOnce sync.Once
		t.Cleanup(func() {
			select {
			case <-releaseRegistering:
			default:
				close(releaseRegistering)
			}
		})

		var (
			mu         sync.Mutex
			broadcasts []*leapmuxv1.SshHostStatus
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				mu.Lock()
				broadcasts = append(broadcasts, st)
				mu.Unlock()
				if st.GetStage() == leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING && st.GetGeneration() == 1 {
					gateOnce.Do(func() { close(enteredRegistering) })
					<-releaseRegistering
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-sup-reset", OwnerUserID: "usr-1", Config: cfg}

		// Start a keyed non-reset attempt so only ResetStaleRegistration can trigger
		// superseding when the incoming caller passes the same key with ResetStaleRegistration=true.
		snap1, err := sup.Connect(ctx, spec, ConnectOptions{
			Async:           true,
			RegistrationKey: "key-shared",
		})
		require.NoError(t, err)
		gen1 := snap1.Status.GetGeneration()
		select {
		case <-enteredRegistering:
		case <-ctx.Done():
			t.Fatal("keyed attempt #1 did not reach registering gate")
		}

		resCh := make(chan ConnectResult, 1)
		errCh := make(chan error, 1)
		go func() {
			r, e := sup.Connect(ctx, spec, ConnectOptions{
				RegistrationKey:        "key-shared",
				ResetStaleRegistration: true,
			})
			resCh <- r
			errCh <- e
		}()

		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() > gen1
		}, 5*time.Second, 10*time.Millisecond)
		close(releaseRegistering)

		require.NoError(t, <-errCh)
		res := <-resCh
		assert.Equal(t, "wrk-reset-key-shared", res.WorkerID)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())
		assert.Greater(t, res.Status.GetGeneration(), gen1)

		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		launchCount, err := strconv.Atoi(strings.TrimSpace(string(rawCount)))
		require.NoError(t, err)
		require.GreaterOrEqual(t, launchCount, 1)
		rawEnv, err := os.ReadFile(filepath.Join(stateDir, fmt.Sprintf("env_%d.json", launchCount)))
		require.NoError(t, err)
		var env BootstrapEnvelope
		require.NoError(t, json.Unmarshal(rawEnv, &env))
		assert.True(t, env.ResetStaleRegistration)
		assert.Equal(t, "key-shared", env.RegistrationKey)

		mu.Lock()
		for _, st := range broadcasts {
			assert.NotEqual(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, st.GetState(),
				"superseded keyed attempt must not publish spurious ERROR")
		}
		mu.Unlock()
	})
}

func TestSupervisorReviewBugFixes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("SCAN-6: superseded caller and joined waiters never beat superseder to relaunch weaker attempt", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "supersede_keyed", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_PER_LAUNCH_GATE": "1",
		})
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-scan6", OwnerUserID: "usr-1", Config: cfg}

		// Launch synchronous keyless Caller 1 + 12 joined keyless waiters so
		// attempt #1 completion wakes many weaker callers alongside the 1 superseder.
		const weakCallers = 13
		weakRes := make([]ConnectResult, weakCallers)
		weakErr := make([]error, weakCallers)
		var weakWG sync.WaitGroup
		weakWG.Go(func() {
			weakRes[0], weakErr[0] = sup.Connect(context.Background(), spec, ConnectOptions{})
		})
		require.Eventually(t, func() bool {
			_, statErr := os.Stat(filepath.Join(stateDir, "entered_1"))
			return statErr == nil
		}, 10*time.Second, 10*time.Millisecond)

		for i := 1; i < weakCallers; i++ {
			weakWG.Add(1)
			go func(idx int) {
				defer weakWG.Done()
				weakRes[idx], weakErr[idx] = sup.Connect(context.Background(), spec, ConnectOptions{})
			}(i)
		}
		// Wait until all 12 joiners have attached to attempt #1.
		require.Eventually(t, func() bool {
			sup.mu.Lock()
			defer sup.mu.Unlock()
			h := sup.hosts[spec.ID]
			return h != nil && h.activeAttempt != nil && h.activeAttempt.waiters == weakCallers
		}, 10*time.Second, 5*time.Millisecond)

		// Pre-open gates 2..10 so any launch after #1 completes immediately.
		for k := 2; k <= 10; k++ {
			require.NoError(t, os.WriteFile(filepath.Join(stateDir, fmt.Sprintf("gate_%d", k)), []byte("go"), 0o600))
		}

		// Supersede with keyed Caller 2.
		gen1 := sup.Status(spec.ID).GetGeneration()
		strongResCh := make(chan ConnectResult, 1)
		strongErrCh := make(chan error, 1)
		go func() {
			r, e := sup.Connect(context.Background(), spec, ConnectOptions{RegistrationKey: "key-scan6"})
			strongResCh <- r
			strongErrCh <- e
		}()
		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() > gen1
		}, 10*time.Second, 5*time.Millisecond)

		// Release attempt #1: none of the 13 weaker callers may relaunch a weaker attempt!
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "gate_1"), []byte("go"), 0o600))

		require.NoError(t, <-strongErrCh)
		strongRes := <-strongResCh
		assert.Equal(t, "wrk-keyed-key-scan6", strongRes.WorkerID)
		assert.Equal(t, uint64(3), strongRes.Status.GetGeneration(), "only attempt #1, supersede, and superseding attempt #2 may advance generation")
		weakWG.Wait()
		for i := range weakCallers {
			require.NoError(t, weakErr[i])
			assert.Equal(t, "wrk-keyed-key-scan6", weakRes[i].WorkerID)
		}

		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "2", strings.TrimSpace(string(rawCount)), "only attempt #1 and the superseding attempt #2 may launch")
	})

	t.Run("HANDOFF-2: canceled superseder does not overwrite status of removed-and-recreated host at same generation", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "direct_reg_required", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT

		enteredGate := make(chan struct{})
		releaseGate := make(chan struct{})
		var gateTaken atomic.Bool
		t.Cleanup(func() {
			select {
			case <-releaseGate:
			default:
				close(releaseGate)
			}
		})

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			OnStatusChange: func(_, hostID, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				if hostID == "host-handoff2" && st.GetStage() == leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING && st.GetGeneration() == 1 {
					if gateTaken.CompareAndSwap(false, true) {
						close(enteredGate)
						<-releaseGate
					}
				}
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{
			ID:           "host-handoff2",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}
		// 1. Old host starts attempt #1 (gen 1), paused at gate.
		_, err = sup.Connect(context.Background(), spec, ConnectOptions{Async: true})
		require.NoError(t, err)
		<-enteredGate

		// 2. Old superseder bumps oldH.generation to 2 (supersedeGen = 2).
		supCtx, supCancel := context.WithCancel(context.Background())
		supDone := make(chan error, 1)
		go func() {
			_, e := sup.Connect(supCtx, spec, ConnectOptions{RegistrationKey: "key-old"})
			supDone <- e
		}()
		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() == 2
		}, 5*time.Second, 5*time.Millisecond)

		// 3. Remove deletes oldH from s.hosts while old attempt #1 is still blocked on releaseGate.
		removeDone := make(chan error, 1)
		go func() {
			removeDone <- sup.Remove(context.Background(), spec.ID)
		}()
		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() == 0
		}, 5*time.Second, 5*time.Millisecond)

		// 4. Recreate the same host ID and advance newH to generation 2 in CONNECTED state!
		// Attempt 1 fails (missing remote state, gen 1); Attempt 2 succeeds with remote state (gen 2).
		_, err = sup.Connect(context.Background(), spec, ConnectOptions{})
		require.Error(t, err)
		assert.Equal(t, uint64(1), sup.Status(spec.ID).GetGeneration())

		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-recreated"), 0o600))
		resNew, err := sup.Connect(context.Background(), spec, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, uint64(2), resNew.Status.GetGeneration())
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, resNew.Status.GetState())

		// 5. Cancel the stale superseder from oldH (whose supersedeGen == 2 matches newH.generation!).
		supCancel()
		require.ErrorIs(t, <-supDone, context.Canceled)
		close(releaseGate)
		require.NoError(t, <-removeDone)

		// Recreated host MUST remain CONNECTED, never overwritten to ERROR!
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, sup.Status(spec.ID).GetState())
	})

	t.Run("RIPPLE-3: direct-mode Connect re-runs remote bootstrap instead of short-circuiting as CONNECTED", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "direct_reg_required", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-direct-1"), 0o600))

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{
			ID:           "host-ripple3",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}
		res1, err := sup.Connect(context.Background(), spec, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res1.Status.GetState())

		// Second Connect in direct mode must not short-circuit (h.live == nil).
		res2, err := sup.Connect(context.Background(), spec, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res2.Status.GetState())

		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "2", strings.TrimSpace(string(rawCount)), "direct-mode Connect must re-verify/wake remote Worker when h.live == nil")
	})

	t.Run("SWEEP-1: TrustHostKey non-SshError (disabled UserKnownHostsFile) propagates instead of HOST_KEY_UNKNOWN", func(t *testing.T) {
		srv, _, _, _, endpoint := setupSupervisorHarness(t, "default", nil)
		dir := t.TempDir()
		cfgPath, _, _, err := srv.WriteSSHConfig(dir, "nullkhbox")
		require.NoError(t, err)
		// Force UserKnownHostsFile /dev/null in ssh_config (and empty KnownHostsPath on Runner).
		origCfg, err := os.ReadFile(cfgPath)
		require.NoError(t, err)
		updatedCfg := "Host nullkhbox\n  UserKnownHostsFile /dev/null\n" + string(origCfg)
		require.NoError(t, os.WriteFile(cfgPath, []byte(updatedCfg), 0o600))

		runner := &Runner{SSHConfigPath: cfgPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "nullkhbox"}
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Test(context.Background(), cfg, TestOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.NoError(t, err)
		assert.False(t, res.GetReachable())
		assert.NotEqual(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, res.GetErrorCode(), "non-SshError trust failure must not masquerade as HOST_KEY_UNKNOWN")
		assert.Contains(t, res.GetErrorMessage(), "disabled")

		connRes, connErr := sup.Connect(context.Background(), HostSpec{
			ID:          "host-sweep1",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: srv.HostKeyFingerprint()})
		require.Error(t, connErr)
		assert.NotEqual(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, ErrorCodeOf(connErr))
		assert.NotEqual(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, connRes.Status.GetErrorCode())
	})

	t.Run("SWEEP-2: canceled ephemeral startup escalates to kill stalled pre-exec ssh instead of hanging SkipPreamble", func(t *testing.T) {
		dir := t.TempDir()
		startedBridge := filepath.Join(dir, "bridge_started")
		fakeSSH := filepath.Join(dir, "fake-ssh")
		script := fmt.Sprintf("#!/bin/sh\n"+
			"while IFS= read -r line; do\n"+
			"  [ \"$line\" = \"}\" ] && break\n"+
			"done\n"+
			"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=hangbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.lmx\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/leapmux\\n__LEAPMUX_PROBE_END__\\n'\n"+
			"IFS= read -r cmdline || exit 0\n"+
			"echo started > %s\n"+
			"exec sleep 30\n",
			shellquote.POSIX.Arg(startedBridge),
		)
		testutil.WriteExecutable(t, fakeSSH, script)

		fakeHub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		ep, err := hubtransport.New(fakeHub.URL)
		require.NoError(t, err)
		t.Cleanup(ep.CloseIdleConnections)

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:               &Runner{SSHBinary: fakeSSH},
			Endpoint:             ep,
			Version:              "0.4.0",
			EphemeralStopTimeout: 100 * time.Millisecond,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		deadlineCtx := testutil.WallClockContext(t)
		ctx, cancel := context.WithCancel(deadlineCtx)
		errCh := make(chan error, 1)
		go func() {
			_, e := sup.Connect(ctx, HostSpec{
				ID:             "host-sweep2",
				OwnerUserID:    "usr-1",
				Config:         &leapmuxv1.SshHostConfig{Target: "hangbox"},
				EphemeralRunID: "ephem-hang-1",
			}, ConnectOptions{})
			errCh <- e
		}()

		require.Eventually(t, func() bool {
			_, statErr := os.Stat(startedBridge)
			return statErr == nil
		}, 10*time.Second, 5*time.Millisecond)
		cancel()

		select {
		case connErr := <-errCh:
			require.ErrorIs(t, connErr, context.Canceled)
		case <-deadlineCtx.Done():
			t.Fatal("ephemeral Connect hung in SkipPreamble after ctx cancel without escalating to proc.Close")
		}
	})

	t.Run("SWEEP-3: remoteBridgeCommand wraps /bin/sh -c with no quotes, bangs, or backslashes and executes special paths", func(t *testing.T) {
		specialDir := filepath.Join(t.TempDir(), "my dir", "it's!here", "데이터")
		require.NoError(t, os.MkdirAll(specialDir, 0o700))
		specialBin := filepath.Join(specialDir, "leapmux")
		testutil.WriteExecutable(t, specialBin, "#!/bin/sh\nprintf 'ARG1=%s\\n' \"$1\"\n")

		remoteCmd := remoteBridgeCommand(specialBin)
		require.True(t, strings.HasPrefix(remoteCmd, "/bin/sh -c '"), "must wrap through /bin/sh -c '...'; got: %s", remoteCmd)
		require.True(t, strings.HasSuffix(remoteCmd, "'"))
		inner := remoteCmd[len("/bin/sh -c '") : len(remoteCmd)-1]
		assert.NotContains(t, inner, "'", "inner script must contain zero single quotes for nu/fish")
		assert.NotContains(t, inner, `\`, "inner script must contain zero backslashes for fish")
		assert.NotContains(t, inner, "!", "inner script must contain zero bangs for csh/tcsh")
		assert.NotContains(t, inner, "\n")

		cmd := exec.Command("/bin/sh", "-c", remoteCmd)
		out, err := cmd.Output()
		require.NoError(t, err)
		assert.Equal(t, "ARG1=_ssh-bridge\n", string(out))
	})

	t.Run("EFFICIENCY-4: warm reconnect skips speculative MintRegistrationKey and mints on demand if REGISTRATION_REQUIRED", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "worker_hosted_lifecycle", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-existing"), 0o600))

		cb := newFakeRegCallbacks()
		cb.existingWorkers["wrk-existing"] = true

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		// 1. Warm connect with known WorkerID: zero MintRegistrationKey / RevokeRegistrationKey RPCs!
		res, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-eff4",
			OwnerUserID: "usr-1",
			WorkerID:    "wrk-existing",
			Config:      cfg,
		}, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, "wrk-existing", res.WorkerID)
		assert.Equal(t, 0, cb.mintCount, "warm connect with valid WorkerID must not speculatively mint a registration key")
		assert.Empty(t, cb.revokedKeys)

		// 2. If remote credentials.json was unexpectedly wiped while WorkerID still exists on Hub,
		// supervisor retries in-band on REGISTRATION_REQUIRED and mints a key on demand.
		require.NoError(t, sup.Disconnect(context.Background(), "host-eff4", false))
		require.NoError(t, os.Remove(filepath.Join(stateDir, "remote_state_worker_id")))
		res2, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-eff4",
			OwnerUserID: "usr-1",
			WorkerID:    "wrk-existing",
			Config:      cfg,
		}, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, "wrk-reg-1", res2.WorkerID)
		assert.Equal(t, 1, cb.mintCount, "must mint on demand when remote reports REGISTRATION_REQUIRED")
		assert.Empty(t, cb.revokedKeys)
	})

	t.Run("EFFICIENCY-7: StopRemoteWorker runs in a single lightweight SSH invocation without full agent probe", func(t *testing.T) {
		dir := t.TempDir()
		callsFile := filepath.Join(dir, "calls.log")
		fakeSSH := filepath.Join(dir, "fake-ssh")
		script := fmt.Sprintf("#!/bin/sh\n"+
			"echo call >> %s\n"+
			"case \"$*\" in\n"+
			"  *_ssh-bridge*)\n"+
			"    printf '{\"ok\":true,\"stopped\":true}\\n'\n"+
			"    exit 0\n"+
			"    ;;\n"+
			"esac\n"+
			"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=stopbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.lmx\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/leapmux\\n'\n",
			shellquote.POSIX.Arg(callsFile),
		)
		testutil.WriteExecutable(t, fakeSSH, script)

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:  &Runner{SSHBinary: fakeSSH},
			Version: "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		err = sup.StopRemoteWorker(context.Background(), HostSpec{
			ID:          "host-eff7",
			OwnerUserID: "usr-1",
			Config:      &leapmuxv1.SshHostConfig{Target: "stopbox"},
		})
		require.NoError(t, err)

		rawCalls, err := os.ReadFile(callsFile)
		require.NoError(t, err)
		assert.Len(t, nonEmptyLines(string(rawCalls)), 1, "StopRemoteWorker must run in a single SSH invocation without a separate remote probe")
	})

	t.Run("EFFICIENCY-3: Test with trustHostKey=false runs single SSH probe and still enriches unknown/changed host keys", func(t *testing.T) {
		// 1. Trusted host path: fake ssh records all invocations; Test with
		// trustHostKey=false must run exactly 1 ssh invocation (no ssh -G or ssh -v pre-check).
		// The fake waits for the probe script and reads stdin until the session closes.
		dir := t.TempDir()
		argsLog := filepath.Join(dir, "ssh_args.log")
		fakeSSH := filepath.Join(dir, "fake-ssh")
		script := fmt.Sprintf("#!/bin/sh\n"+
			"printf '%%s\\n' \"$*\" >> %s\n"+
			"IFS= read -r line || exit 1\n"+
			"printf 'LMX_OS=Linux\\nLMX_ARCH=x86_64\\nLMX_HOST=fastbox\\nLMX_HOME=/tmp\\nLMX_DATA_DIR=/tmp/.lmx\\nLMX_WRITABLE=1\\nLMX_NOEXEC=0\\nLMX_CACHED=/tmp/leapmux\\n__LEAPMUX_PROBE_END__\\n'\n"+
			"exec cat >/dev/null\n",
			shellquote.POSIX.Arg(argsLog),
		)
		testutil.WriteExecutable(t, fakeSSH, script)

		supFast, err := NewSupervisor(SupervisorConfig{
			Runner:  &Runner{SSHBinary: fakeSSH},
			Version: "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = supFast.Shutdown(context.Background()) })

		fastRes, err := supFast.Test(testutil.WallClockContext(t), &leapmuxv1.SshHostConfig{Target: "fastbox"}, TestOptions{})
		require.NoError(t, err)
		require.True(t, fastRes.GetReachable(), "SSH probe failed with %s", fastRes.GetErrorMessage())

		rawLog, err := os.ReadFile(argsLog)
		require.NoError(t, err)
		lines := nonEmptyLines(string(rawLog))
		require.Len(t, lines, 1, "trusted Test must not run redundant ssh -G / ssh -v pre-checks")
		assert.NotContains(t, lines[0], " -G ")
		assert.NotContains(t, lines[0], " -v ")

		// 2. Real sshtest.Server with untrusted host key: Test with trustHostKey=false
		// still returns HOST_KEY_UNKNOWN with populated fingerprint and key type.
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
		supReal, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = supReal.Shutdown(context.Background()) })

		unkRes, err := supReal.Test(context.Background(), cfg, TestOptions{})
		require.NoError(t, err)
		assert.False(t, unkRes.GetReachable())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN, unkRes.GetErrorCode())
		assert.Equal(t, srv.HostKeyFingerprint(), unkRes.GetHostKey().GetFingerprint())
		assert.NotEmpty(t, unkRes.GetHostKey().GetKeyType())
	})
}

func TestLiveBridgeCloseSharesSingleTimeoutBudget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell process group test")
	}

	ctx := testutil.WallClockContext(t)
	clk := testutil.NewQuartzMock(t)
	sessTrap := clk.Trap().NewTimer(bridgeCloseSessWaitTimerTag)
	defer sessTrap.Close()
	procTrap := clk.Trap().NewTimer(bridgeCloseProcWaitTimerTag)
	defer procTrap.Close()

	// Start a real process that ignores stdin EOF so proc.Wait() blocks until
	// gracefulCloseWithClock escalates to proc.Close().
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "exec sleep 30")
	configureSSHCommand(cmd)
	stdinPipe, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	bp := &BridgeProcess{Cmd: cmd, Stdin: stdinPipe}
	t.Cleanup(func() {
		_ = bp.Close()
		_ = bp.Wait()
	})

	pr, pw := io.Pipe()
	t.Cleanup(func() {
		_ = pw.Close()
		_ = pr.Close()
	})
	sess := mux.New(pr, io.Discard, mux.Config{})

	lb := &liveBridge{
		proc:  bp,
		sess:  sess,
		clock: clk,
	}

	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		lb.close(10 * time.Second)
	}()

	// Phase 1: sess.Wait() receives the full 10s budget, then consumes 8s before
	// finishing cleanly when stdout reaches EOF.
	sessDur := testutil.WaitForTimer(t, ctx, sessTrap)
	assert.Equal(t, 10*time.Second, sessDur)
	clk.Advance(8 * time.Second).MustWait(ctx)
	require.NoError(t, pw.Close())

	// Phase 2: proc.gracefulCloseWithClock must receive ONLY the remaining 2s
	// of the shared deadline, never a fresh 10s budget.
	procDur := testutil.WaitForTimer(t, ctx, procTrap)
	assert.Equal(t, 2*time.Second, procDur, "liveBridge.close must share a single timeout budget across sess.Wait and proc.GracefulClose")

	clk.Advance(2 * time.Second).MustWait(ctx)
	select {
	case <-closeDone:
	case <-ctx.Done():
		t.Fatal("liveBridge.close did not escalate and return after shared timeout expired")
	}
}

func TestApplyErrorStatusLockedClearsStaleHostKey(t *testing.T) {
	t.Parallel()

	h := &managedHost{
		status:     &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTING},
		generation: 1,
	}

	stHK := applyErrorStatusLocked(h, &SshError{
		Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		Message:                "unknown host key",
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:testfingerprint",
		HostKeyKnownHostsEntry: "[127.0.0.1]:2222",
	})
	require.NotNil(t, stHK.GetHostKey())
	assert.Equal(t, "ssh-ed25519", stHK.GetHostKey().GetKeyType())
	assert.Equal(t, "SHA256:testfingerprint", stHK.GetHostKey().GetFingerprint())
	assert.Equal(t, "[127.0.0.1]:2222", stHK.GetHostKey().GetKnownHostsEntry())

	// A subsequent non-host-key error must clear HostKey completely so no stale
	// KeyType or Fingerprint leaks onto the new error status.
	stAuth := applyErrorStatusLocked(h, &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED,
		Message: "Permission denied",
	})
	assert.Nil(t, stAuth.GetHostKey(), "non-host-key error after HOST_KEY_UNKNOWN must clear HostKey to nil")

	// Re-populate HostKey and confirm applyConnectedStatusLocked clears it too.
	applyErrorStatusLocked(h, &SshError{
		Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		Message:                "unknown host key",
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:testfingerprint",
		HostKeyKnownHostsEntry: "[127.0.0.1]:2222",
	})
	stConn := applyConnectedStatusLocked(h)
	assert.Nil(t, stConn.GetHostKey(), "CONNECTED status must clear HostKey to nil")
}

func TestSupervisorReconnectAtomicNoDisconnectedFlash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	t.Run("Connect ForceReconnect and Reconnect on CONNECTED host advance generation and emit zero DISCONNECTED callbacks", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "default", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		var (
			mu             sync.Mutex
			recording      bool
			recordedStates []leapmuxv1.SshHostState
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
				mu.Lock()
				if recording {
					recordedStates = append(recordedStates, st.GetState())
				}
				mu.Unlock()
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		ctx := testutil.WallClockContext(t)
		spec := HostSpec{ID: "host-reconn-atomic", OwnerUserID: "usr-1", Config: cfg}

		res1, err := sup.Connect(ctx, spec, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res1.Status.GetState())
		gen1 := res1.Status.GetGeneration()

		// 1. Connect with ForceReconnect=true tears down and launches a fresh bridge with zero DISCONNECTED flash.
		mu.Lock()
		recording = true
		recordedStates = nil
		mu.Unlock()

		res2, err := sup.Connect(ctx, spec, ConnectOptions{ForceReconnect: true})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res2.Status.GetState())
		gen2 := res2.Status.GetGeneration()
		assert.Greater(t, gen2, gen1)

		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "2", strings.TrimSpace(string(rawCount)), "Connect(ForceReconnect:true) must launch a fresh remote bridge")

		mu.Lock()
		statesForce := append([]leapmuxv1.SshHostState(nil), recordedStates...)
		recordedStates = nil
		mu.Unlock()
		assert.NotContains(t, statesForce, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			"Connect(ForceReconnect:true) on CONNECTED host must not emit DISCONNECTED flash")

		// 2. Reconnect delegates to Connect(ForceReconnect:true) with zero DISCONNECTED flash.
		res3, err := sup.Reconnect(ctx, spec, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res3.Status.GetState())
		assert.Greater(t, res3.Status.GetGeneration(), gen2)

		rawCount, err = os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		assert.Equal(t, "3", strings.TrimSpace(string(rawCount)), "Reconnect must launch a fresh remote bridge")

		mu.Lock()
		statesReconn := append([]leapmuxv1.SshHostState(nil), recordedStates...)
		mu.Unlock()
		assert.NotContains(t, statesReconn, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED,
			"Reconnect on CONNECTED host must not emit DISCONNECTED flash")
	})

	t.Run("two concurrent ForceReconnect calls on a paused CONNECTING attempt converge cleanly without livelock", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "supersede_keyed", map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_PER_LAUNCH_GATE": "1",
		})
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		ctx := testutil.WallClockContext(t)
		spec := HostSpec{ID: "host-force-concurrent", OwnerUserID: "usr-1", Config: cfg}

		// Start initial attempt #1 paused on gate_1.
		snap1, err := sup.Connect(ctx, spec, ConnectOptions{Async: true})
		require.NoError(t, err)
		gen1 := snap1.Status.GetGeneration()
		require.Eventually(t, func() bool {
			_, statErr := os.Stat(filepath.Join(stateDir, "entered_1"))
			return statErr == nil
		}, 10*time.Second, 10*time.Millisecond)

		// Pre-open gates 3..10 while keeping gate_1 and gate_2 closed so the second
		// ForceReconnect caller is guaranteed to supersede the first caller's
		// replacement attempt (forcing the first caller to re-enter the loop and
		// converge via forcedOnce).
		for k := 3; k <= 10; k++ {
			require.NoError(t, os.WriteFile(filepath.Join(stateDir, fmt.Sprintf("gate_%d", k)), []byte("go"), 0o600))
		}

		// Launch two concurrent ForceReconnect callers while attempt #1 is blocked on gate_1.
		const callers = 2
		results := make([]ConnectResult, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				results[idx], errs[idx] = sup.Connect(ctx, spec, ConnectOptions{ForceReconnect: true})
			}(i)
		}

		// Wait until the first ForceReconnect caller supersedes attempt #1 (gen >= 2),
		// then release gate_1 so it launches attempt #2 (gen == 3).
		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() >= gen1+1
		}, 5*time.Second, 10*time.Millisecond)
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "gate_1"), []byte("go"), 0o600))

		// Wait until the second ForceReconnect caller supersedes attempt #2 (gen >= 4),
		// then release gate_2 so attempt #2 unwinds and both callers converge on attempt #3 (gen == 5).
		require.Eventually(t, func() bool {
			return sup.Status(spec.ID).GetGeneration() >= gen1+3
		}, 10*time.Second, 10*time.Millisecond)
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "gate_2"), []byte("go"), 0o600))

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("concurrent ForceReconnect callers livelocked instead of converging")
		}

		for i := range callers {
			require.NoError(t, errs[i])
			assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, results[i].Status.GetState())
			assert.Equal(t, gen1+4, results[i].Status.GetGeneration(), "both ForceReconnect callers must converge on the same replacement generation")
		}
		// At most initial attempt #1 plus one superseding launch per ForceReconnect caller (<= 3).
		rawCount, err := os.ReadFile(filepath.Join(stateDir, "launch_count"))
		require.NoError(t, err)
		launchCount, err := strconv.Atoi(strings.TrimSpace(string(rawCount)))
		require.NoError(t, err)
		assert.GreaterOrEqual(t, launchCount, 2)
		assert.LessOrEqual(t, launchCount, 3, "two concurrent ForceReconnect callers must converge in at most 3 launches without livelock")
	})
}

func TestSupervisorTestTrustHostKeyUnreachableSingleProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake ssh script")
	}

	dir := t.TempDir()
	gLog := filepath.Join(dir, "ssh_g.log")
	otherLog := filepath.Join(dir, "ssh_other.log")
	khFile := filepath.Join(dir, "known_hosts")
	fakeSSH := filepath.Join(dir, "fake-ssh")
	script := fmt.Sprintf("#!/bin/sh\n"+
		"if [ \"$1\" = \"-G\" ]; then\n"+
		"  echo g >> %s\n"+
		"  printf 'hostname 10.0.0.9\\nport 22\\nuserknownhostsfile %s\\n'\n"+
		"  exit 0\n"+
		"fi\n"+
		"echo other >> %s\n"+
		"echo 'ssh: connect to host 10.0.0.9 port 22: Connection refused' >&2\n"+
		"exit 255\n",
		shellquote.POSIX.Arg(gLog),
		khFile,
		shellquote.POSIX.Arg(otherLog),
	)
	testutil.WriteExecutable(t, fakeSSH, script)

	sup, err := NewSupervisor(SupervisorConfig{
		Runner:  &Runner{SSHBinary: fakeSSH},
		Version: "0.4.0",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	res, err := sup.Test(context.Background(), &leapmuxv1.SshHostConfig{Target: "10.0.0.9"}, TestOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: "SHA256:any"})
	require.NoError(t, err)
	assert.False(t, res.GetReachable())
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE, res.GetErrorCode())

	rawG, err := os.ReadFile(gLog)
	require.NoError(t, err)
	assert.Len(t, nonEmptyLines(string(rawG)), 1, "expected exactly one ssh -G invocation on UNREACHABLE")

	rawOther, err := os.ReadFile(otherLog)
	require.NoError(t, err)
	assert.Len(t, nonEmptyLines(string(rawOther)), 1, "expected exactly one non--G ssh invocation on UNREACHABLE (no extra ProbeHostKey)")
}

func TestBridgeErrorCodeClassification(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code BridgeErrorCode
		want leapmuxv1.SshErrorCode
	}{
		{BridgeErrorRegistrationRequired, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED},
		{BridgeErrorRegistrationFailed, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_FAILED},
		{BridgeErrorTimeout, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT},
		{BridgeErrorWorkerStartFailed, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED},
		{BridgeErrorStopFailed, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED},
		{BridgeErrorInvalidRequest, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED},
		{"", leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED},
		{BridgeErrorCode("unknown_future_code"), leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, bridgeErrorCode(tc.code), "bridgeErrorCode(%q)", tc.code)
	}
}

func TestStopRemoteWorkerClassifiesReplyErrorCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake ssh script")
	}

	cases := []struct {
		name      string
		errorCode BridgeErrorCode
		wantCode  leapmuxv1.SshErrorCode
	}{
		{"stop_failed maps to UNSPECIFIED", BridgeErrorStopFailed, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED},
		{"timeout maps to TIMEOUT", BridgeErrorTimeout, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeSSH := filepath.Join(dir, "fake-ssh")
			replyJSON, err := json.Marshal(BridgeSingleShotReply{
				OK:        false,
				ErrorCode: tc.errorCode,
				Message:   "stop failed: " + string(tc.errorCode),
			})
			require.NoError(t, err)
			script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' %s\nexit 1\n", shellquote.POSIX.Arg(string(replyJSON)))
			testutil.WriteExecutable(t, fakeSSH, script)

			sup, err := NewSupervisor(SupervisorConfig{
				Runner:  &Runner{SSHBinary: fakeSSH},
				Version: "0.4.0",
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

			stopErr := sup.StopRemoteWorker(context.Background(), HostSpec{
				ID:          "host-stop-err",
				OwnerUserID: "usr-1",
				Config:      &leapmuxv1.SshHostConfig{Target: "stoperrbox"},
			})
			require.Error(t, stopErr)
			assert.Equal(t, tc.wantCode, ErrorCodeOf(stopErr))
		})
	}
}

func TestSingleSessionConnectAuthenticatesOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	exeSHA, err := sha256File(exe)
	require.NoError(t, err)

	stateDir := t.TempDir()
	remoteHome := t.TempDir()
	srv, err := sshtest.New(sshtest.Options{
		RemoteHome: remoteHome,
		ExtraEnv: map[string]string{
			"LEAPMUX_SUPERVISOR_HELPER_SCENARIO":  "default",
			"LEAPMUX_SUPERVISOR_HELPER_STATE_DIR": stateDir,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	cfgDir := t.TempDir()
	sshCfgPath, _, knownHosts, err := srv.WriteSSHConfig(cfgDir, "testbox")
	require.NoError(t, err)
	runner := &Runner{
		SSHConfigPath:  sshCfgPath,
		KnownHostsPath: knownHosts,
	}
	cfg := &leapmuxv1.SshHostConfig{
		Target:       "testbox",
		DisplayName:  "Test Box",
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
	}

	fakeHub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hub-ok"))
	}))
	endpoint, err := hubtransport.New(fakeHub.URL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)

	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
	srv.ResetAuthAttempts()

	var (
		stagesMu       sync.Mutex
		sawUploadStage bool
	)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:   runner,
		Endpoint: endpoint,
		Version:  "0.4.0",
		OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
			if st.GetStage() == leapmuxv1.SshHostStage_SSH_HOST_STAGE_UPLOADING_BINARY {
				stagesMu.Lock()
				sawUploadStage = true
				stagesMu.Unlock()
			}
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	res, err := sup.Connect(context.Background(), HostSpec{
		ID:                 "host-single-auth",
		OwnerUserID:        "usr-1",
		Config:             cfg,
		OverrideBinaryPath: exe,
	}, ConnectOptions{})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())
	assert.Equal(t, int32(1), srv.AuthAttempts(), "cold Connect (probe + CheckOverrideHash + binary upload + bridge start) must authenticate over SSH exactly once")

	stagesMu.Lock()
	uploadedStage := sawUploadStage
	stagesMu.Unlock()
	assert.True(t, uploadedStage, "cold Connect must execute UploadBinary inside SingleSession")

	uploadedPath := filepath.Join(srv.RemoteHome(), ".local", "share", "leapmux", "ssh-worker", "bin", "override-"+exeSHA[:12], "leapmux")
	uploadedSHA, hashErr := sha256File(uploadedPath)
	require.NoError(t, hashErr, "override binary must be uploaded to remote home")
	assert.Equal(t, exeSHA, uploadedSHA, "uploaded override binary must match local binary checksum")

	rawCount, readErr := os.ReadFile(filepath.Join(stateDir, "launch_count"))
	require.NoError(t, readErr)
	assert.Equal(t, "1", strings.TrimSpace(string(rawCount)), "uploaded override binary must execute _ssh-bridge")
}

func TestSupervisorConnectSpecNotOverwrittenByWeakerCaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	dir := t.TempDir()
	gateFile := filepath.Join(dir, "gate")
	srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "supersede_keyed", map[string]string{
		"LEAPMUX_SUPERVISOR_HELPER_GATE_FILE": gateFile,
	})
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

	sup, err := NewSupervisor(SupervisorConfig{
		Runner:   runner,
		Endpoint: endpoint,
		Version:  "0.4.0",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	strongCfg := &leapmuxv1.SshHostConfig{
		Target:       cfg.GetTarget(),
		DisplayName:  "Strong Name",
		BinarySource: cfg.GetBinarySource(),
	}
	weakerCfg := &leapmuxv1.SshHostConfig{
		Target:       cfg.GetTarget(),
		DisplayName:  "Weaker Name",
		BinarySource: cfg.GetBinarySource(),
	}

	ctx := testutil.DeadlineContext(t)
	_, err = sup.Connect(ctx, HostSpec{
		ID:          "host-spec-guard",
		OwnerUserID: "usr-1",
		Config:      strongCfg,
	}, ConnectOptions{RegistrationKey: "reg-strong", Async: true})
	require.NoError(t, err)

	// Wait until attempt #1 has launched its remote bridge (waiting on gateFile).
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(filepath.Join(stateDir, "launch_count"))
		return statErr == nil
	}, 10*time.Second, 10*time.Millisecond)

	// A weaker concurrent caller joins the active attempt without superseding it.
	_, err = sup.Connect(ctx, HostSpec{
		ID:          "host-spec-guard",
		OwnerUserID: "usr-1",
		Config:      weakerCfg,
	}, ConnectOptions{Async: true})
	require.NoError(t, err)

	sup.mu.Lock()
	gotName := sup.hosts["host-spec-guard"].spec.Config.GetDisplayName()
	sup.mu.Unlock()
	assert.Equal(t, "Strong Name", gotName, "weaker joining caller must not overwrite active attempt's HostSpec")

	require.NoError(t, os.WriteFile(gateFile, []byte("go"), 0o600))
	require.Eventually(t, func() bool {
		return sup.Status("host-spec-guard").GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED
	}, 10*time.Second, 15*time.Millisecond)
}

func TestSupervisorShutdownReturnsTimeoutError(t *testing.T) {
	sup, err := NewSupervisor(SupervisorConfig{})
	require.NoError(t, err)

	unblock := make(chan struct{})
	sup.wg.Go(func() {
		<-unblock
	})
	t.Cleanup(func() {
		close(unblock)
		sup.wg.Wait()
	})

	shutCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	shutErr := sup.Shutdown(shutCtx)
	assert.ErrorIs(t, shutErr, context.DeadlineExceeded)
}

func TestSupervisorTestValidatesTrustHostKey(t *testing.T) {
	sup, err := NewSupervisor(SupervisorConfig{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	res, err := sup.Test(context.Background(), &leapmuxv1.SshHostConfig{Target: "example.com"}, TestOptions{TrustHostKey: true, ExpectedHostKeyFingerprint: ""})
	require.Error(t, err, "Test(trustHostKey=true, expectedFingerprint='') must return validation error before invoking ssh")
	assert.Nil(t, res)
}

func TestLiveBridgeCloseUsesInjectedClock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	ctx := testutil.WallClockContext(t)
	clk := testutil.NewQuartzMock(t)
	sessTrap := clk.Trap().NewTimer(bridgeCloseSessWaitTimerTag)
	defer sessTrap.Close()
	keepaliveStopTrap := clk.Trap().TickerStop(mux.KeepalivePingTimerTag)
	defer keepaliveStopTrap.Close()

	gateAddr, enteredClose, releaseClose := startProcessGate(t)
	// The test server waits for the remote helper even after the local SSH
	// process exits. Release the helper before the server's test cleanup runs.
	defer releaseClose()
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "ephemeral_graceful", map[string]string{
		"LEAPMUX_SUPERVISOR_HELPER_CLOSE_GATE_ADDR": gateAddr,
	})
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

	sup, err := NewSupervisor(SupervisorConfig{
		Runner:               runner,
		Endpoint:             endpoint,
		Version:              "0.4.0",
		Clock:                clk,
		EphemeralStopTimeout: 20 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	_, err = sup.Connect(ctx, HostSpec{
		ID:             "host-clock-close",
		OwnerUserID:    "usr-1",
		Config:         cfg,
		EphemeralRunID: "ephem-clock-1",
	}, ConnectOptions{})
	require.NoError(t, err)

	discDone := make(chan error, 1)
	go func() {
		discDone <- sup.Disconnect(ctx, "host-clock-close", false)
	}()

	select {
	case <-enteredClose:
	case <-ctx.Done():
		t.Fatal("timed out waiting for ephemeral bridge close gate")
	}

	// If liveBridge.clock was wired from sup.clock, liveBridge.close registers
	// its sessWait timer on clk instead of real wall clock.
	closeDelay := testutil.WaitForTimer(t, ctx, sessTrap)
	require.Equal(t, 20*time.Second, closeDelay)
	// Session.Close does not wait for the keepalive goroutine, so its 15s ticker
	// can outlive the start of the 20s close timer. The mock clock refuses to
	// advance past a pending ticker event, so wait until the ticker stops.
	keepaliveStopTrap.MustWait(ctx).MustRelease(ctx)
	clk.Advance(closeDelay).MustWait(ctx)
	select {
	case err := <-discDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("Disconnect did not finish after the bridge close timer expired")
	}
}

func TestInBandStaleRegistrationResetAuthenticatesOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	t.Run("CLI mode stale reused state retries in-band on one SSH auth", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "remote_state_worker_id"), []byte("wrk-stale"), 0o600))
		srv.ResetAuthAttempts()

		cb := newFakeRegCallbacks() // wrk-stale NOT in existingWorkers -> stale!
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			Callbacks:       cb,
			PersistWorkerID: cb.persistWorkerID,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-ib-cli",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, "wrk-inband-lmx_reg_secret_key-1", res.WorkerID)
		assert.Equal(t, int32(1), srv.AuthAttempts(), "CLI stale-state reset must complete in-band on 1 SSH auth")
	})

	t.Run("Desktop Worker-hosted awaitingReg and post-start h.live stale reset authenticate once, ignore stale Seq exits, and reconnect on subsequent drop", func(t *testing.T) {
		srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "inband_retry", map[string]string{
			"LEAPMUX_INBAND_EMIT_STALE_EXIT": "1",
		})
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		ctx := testutil.WallClockContext(t)
		clk := testutil.NewQuartzMock(t)
		clk.Set(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)).MustWait(ctx)
		reconnTrap := clk.Trap().NewTimer(ReconnectBackoffTimerTag)
		defer reconnTrap.Close()

		var (
			persistedMu sync.Mutex
			persisted   []string
		)
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
			Clock:    clk,
			PersistWorkerID: func(_ context.Context, _, _, workerID string) error {
				persistedMu.Lock()
				persisted = append(persisted, workerID)
				persistedMu.Unlock()
				return nil
			},
		})
		require.NoError(t, err)
		sup.newReconnectBackoff = func() *backoffutil.Backoff {
			return backoffutil.NewBackoff(DefaultReconnectInitialDelay, DefaultReconnectMaxDelay, 0)
		}
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-ib-wh", OwnerUserID: "usr-1", Config: cfg}

		// 1. Keyless connect parks open bridge in h.awaitingReg and returns REGISTRATION_REQUIRED.
		_, regReqErr := sup.Connect(ctx, spec, ConnectOptions{})
		require.Error(t, regReqErr)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(regReqErr))
		assert.Equal(t, int32(1), srv.AuthAttempts())

		// 2. Follow-up Connect with RegistrationKey completes in-band on the SAME SSH session.
		res1, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "k1"})
		require.NoError(t, err)
		assert.Equal(t, "wrk-inband-k1", res1.WorkerID)
		assert.Equal(t, int32(1), srv.AuthAttempts(), "awaitingReg retry_register must reuse the single SSH session")

		// 3. Post-start ResetStaleRegistration over h.live hands off live bridge,
		// ignores the injected stale-Seq worker_exited frame, persists new WorkerID,
		// and still uses 1 SSH auth total!
		res2, err := sup.Connect(ctx, spec, ConnectOptions{
			RegistrationKey:        "k2",
			ResetStaleRegistration: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "wrk-inband-reset-k2", res2.WorkerID)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res2.Status.GetState())
		assert.Equal(t, int32(1), srv.AuthAttempts(), "post-start h.live stale reset must complete in-band on the same SSH auth")

		persistedMu.Lock()
		assert.Equal(t, []string{"wrk-inband-k1", "wrk-inband-reset-k2"}, persisted)
		persistedMu.Unlock()

		// 4. Drop the promoted bridge: the fresh watchBridgeAndReconnect (with fresh
		// loopHandoff == false) must close it, clear h.live, and enter RECONNECTING!
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, "drop_promoted"), []byte("1"), 0o600))
		_ = testutil.WaitForTimer(t, ctx, reconnTrap)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_RECONNECTING, sup.Status(spec.ID).GetState())
		sup.mu.Lock()
		assert.Nil(t, sup.hosts[spec.ID].live, "fresh watcher must clear h.live when promoted bridge drops")
		sup.mu.Unlock()
	})

	t.Run("dead handed-off h.live or h.awaitingReg falls back to fresh SingleSession under claimed grant", func(t *testing.T) {
		for _, envFlag := range []string{"LEAPMUX_INBAND_DROP_ON_AWAITING_RETRY", "LEAPMUX_INBAND_DROP_ON_LIVE_RETRY"} {
			t.Run(envFlag, func(t *testing.T) {
				srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", map[string]string{
					envFlag: "1",
				})
				require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
				srv.ResetAuthAttempts()

				keyID := "key-fb-" + envFlag
				broker := newTestStubAuthBroker()
				broker.usedKeyIDs = []string{keyID}
				var (
					prepMu         sync.Mutex
					preparedGrants []*ClaimedGrant
				)
				broker.onPrepare = func(req PrepareAttemptRequest) {
					prepMu.Lock()
					if req.ClaimedGrant != nil {
						cp := *req.ClaimedGrant
						preparedGrants = append(preparedGrants, &cp)
					} else {
						preparedGrants = append(preparedGrants, nil)
					}
					prepMu.Unlock()
				}

				sup, err := NewSupervisor(SupervisorConfig{
					Runner:          runner,
					Endpoint:        endpoint,
					Version:         "0.4.0",
					GatewayWorkerID: "gw-1",
					AuthBroker:      broker,
				})
				require.NoError(t, err)
				t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

				ctx := testutil.WallClockContext(t)
				spec := HostSpec{ID: "host-ib-fb-" + envFlag, OwnerUserID: "usr-1", Config: cfg}
				grantID := "grant-fb-" + envFlag

				if envFlag == "LEAPMUX_INBAND_DROP_ON_AWAITING_RETRY" {
					_, err := sup.Connect(ctx, spec, ConnectOptions{})
					require.Error(t, err)
					assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(err))
					assert.Equal(t, 1, broker.refCount(keyID), "parked awaitingReg must hold key bridge-use")

					broker.addGrant(&ClaimedGrant{
						GrantID:         grantID,
						GatewayWorkerID: "gw-1",
						HostID:          spec.ID,
						Action:          SignInActionConnect,
					})
					res, err := sup.Connect(ctx, spec, ConnectOptions{
						RegistrationKey:    "fb-await",
						DesktopAuthGrantID: grantID,
					})
					require.NoError(t, err)
					assert.Equal(t, "wrk-inband-fb-await", res.WorkerID)
					assert.Equal(t, int32(2), srv.AuthAttempts(), "dead awaitingReg must fall back cleanly to fresh SingleSession")
				} else {
					res1, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "init"})
					require.NoError(t, err)
					assert.Equal(t, "wrk-inband-init", res1.WorkerID)
					assert.Equal(t, 1, broker.refCount(keyID), "initial live bridge must hold key bridge-use")

					broker.addGrant(&ClaimedGrant{
						GrantID:         grantID,
						GatewayWorkerID: "gw-1",
						HostID:          spec.ID,
						Action:          SignInActionConnect,
					})
					res2, err := sup.Connect(ctx, spec, ConnectOptions{
						RegistrationKey:        "fb-live",
						ResetStaleRegistration: true,
						DesktopAuthGrantID:     grantID,
					})
					require.NoError(t, err)
					assert.Equal(t, "wrk-inband-fb-live", res2.WorkerID)
					assert.Equal(t, int32(2), srv.AuthAttempts(), "dead handed-off h.live must fall back cleanly to fresh SingleSession")
				}

				prepMu.Lock()
				gotGrants := append([]*ClaimedGrant(nil), preparedGrants...)
				prepMu.Unlock()
				require.Len(t, gotGrants, 2, "initial connect and dead-handoff fallback must each call PrepareAttempt once")
				assert.Nil(t, gotGrants[0])
				require.NotNil(t, gotGrants[1], "dead-handoff fallback must pass the synchronously claimed grant to runConnectAttempt")
				assert.Equal(t, grantID, gotGrants[1].GrantID)
				assert.Equal(t, SignInActionConnect, gotGrants[1].Action)

				// Dead handed-off session released its key refcount; promoted fallback bridge holds 1.
				assert.Equal(t, 2, broker.acquireCount(keyID))
				assert.Equal(t, 1, broker.releaseCount(keyID))
				assert.Equal(t, 1, broker.refCount(keyID))

				require.NoError(t, sup.Disconnect(ctx, spec.ID, false))
				assert.Equal(t, 2, broker.releaseCount(keyID))
				assert.Equal(t, 0, broker.refCount(keyID))
			})
		}
	})
}

func TestAwaitingRegSurvivesCallerCancelAndDirectModeReleasesKeyUse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	t.Run("bridge mode awaitingReg survives first caller cancel and detaches re-attached attemptCtx before h.live promotion", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-ar-bridge", OwnerUserID: "usr-1", Config: cfg}

		// Caller 1 gets REGISTRATION_REQUIRED and immediately cancels its context.
		ctx1, cancel1 := context.WithCancel(context.Background())
		_, err1 := sup.Connect(ctx1, spec, ConnectOptions{})
		require.Error(t, err1)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(err1))
		cancel1()

		// Caller 2 supplies RegistrationKey and cancels its context right after Connect returns;
		// the promoted liveBridge must remain CONNECTED (proving re-attached attemptCtx was detached).
		ctx2, cancel2 := context.WithCancel(context.Background())
		res2, err2 := sup.Connect(ctx2, spec, ConnectOptions{RegistrationKey: "k-bridge"})
		require.NoError(t, err2)
		assert.Equal(t, "wrk-inband-k-bridge", res2.WorkerID)
		assert.Equal(t, int32(1), srv.AuthAttempts())
		cancel2()

		// Confirm bridge stays live and healthy after ctx2 cancellation.
		sup.mu.Lock()
		live := sup.hosts[spec.ID].live
		sup.mu.Unlock()
		require.NotNil(t, live)
		select {
		case <-live.sess.Done():
			t.Fatal("promoted liveBridge was killed when attemptCtx/ctx2 was canceled")
		case <-time.After(100 * time.Millisecond):
		}
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, sup.Status(spec.ID).GetState())
	})

	t.Run("direct mode awaitingReg survives caller cancel, completes in-band on 1 SSH auth, and releases usedKeyIDs immediately", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
		srv.ResetAuthAttempts()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{
			ID:           "host-ar-direct",
			OwnerUserID:  "usr-1",
			Config:       cfg,
			DirectHubURL: "https://hub.example.test",
		}

		ctx1, cancel1 := context.WithCancel(context.Background())
		_, err1 := sup.Connect(ctx1, spec, ConnectOptions{})
		require.Error(t, err1)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(err1))
		cancel1()

		// Verify awaitingReg holds directProc alive and inject a release spy to prove
		// direct-mode completion releases usedKeyIDs immediately.
		var releasedKeys []string
		sup.mu.Lock()
		ar := sup.hosts[spec.ID].awaitingReg
		require.NotNil(t, ar)
		ar.usedKeyIDs = []string{"key-direct-1"}
		ar.onRelease = func(ids []string) {
			releasedKeys = append(releasedKeys, ids...)
		}
		sup.mu.Unlock()

		res2, err2 := sup.Connect(context.Background(), spec, ConnectOptions{RegistrationKey: "k-direct"})
		require.NoError(t, err2)
		assert.Equal(t, "wrk-direct-inband-k-direct", res2.WorkerID)
		assert.Equal(t, int32(1), srv.AuthAttempts(), "direct-mode awaitingReg retry must complete on 1 SSH auth")
		assert.Equal(t, []string{"key-direct-1"}, releasedKeys, "direct-mode completion must release usedKeyIDs immediately")
	})
}

// testStubAuthBroker implements InteractiveAuthBroker inside package sshworker
// tests without importing sshworker/sshauth.
type testStubAuthBroker struct {
	mu                  sync.Mutex
	grants              map[string]*ClaimedGrant
	interactiveEligible bool
	verifiedFPs         string
	usedKeyIDs          []string
	execCfg             *AttemptExecConfig
	silentExecCfg       *AttemptExecConfig
	acquired            map[string]int
	acquireTotal        map[string]int
	releaseTotal        map[string]int
	prepareCalls        int
	onPrepare           func(req PrepareAttemptRequest)
}

func newTestStubAuthBroker() *testStubAuthBroker {
	return &testStubAuthBroker{
		grants:              make(map[string]*ClaimedGrant),
		interactiveEligible: true,
		verifiedFPs:         "SHA256:stubfp",
		acquired:            make(map[string]int),
		acquireTotal:        make(map[string]int),
		releaseTotal:        make(map[string]int),
	}
}

func (b *testStubAuthBroker) addGrant(g *ClaimedGrant) {
	b.mu.Lock()
	b.grants[g.GrantID] = g
	b.mu.Unlock()
}

func (b *testStubAuthBroker) HasValidGrant(grantID, gatewayWorkerID, hostID string, _ *leapmuxv1.SshHostConfig, allowedActions []SignInAction) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.grants[grantID]
	if !ok {
		return false
	}
	if !slices.Contains(allowedActions, g.Action) {
		return false
	}
	if g.GatewayWorkerID != gatewayWorkerID {
		return false
	}
	if g.HostID != "" && g.HostID != hostID {
		return false
	}
	return true
}

func (b *testStubAuthBroker) ConsumeGrant(grantID, gatewayWorkerID, hostID string, cfg *leapmuxv1.SshHostConfig, allowedActions []SignInAction) (*ClaimedGrant, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.grants[grantID]
	if !ok {
		return nil, false
	}
	if !slices.Contains(allowedActions, g.Action) || g.GatewayWorkerID != gatewayWorkerID {
		return nil, false
	}
	if g.HostID != "" && g.HostID != hostID {
		return nil, false
	}
	delete(b.grants, grantID)
	cp := *g
	return &cp, true
}

func (b *testStubAuthBroker) PrepareAttempt(ctx context.Context, req PrepareAttemptRequest) (*AttemptHandle, error) {
	b.mu.Lock()
	b.prepareCalls++
	cb := b.onPrepare
	eligible := b.interactiveEligible
	fps := b.verifiedFPs
	used := append([]string(nil), b.usedKeyIDs...)
	execCfg := b.execCfg
	if req.SilentAgentOnly {
		execCfg = b.silentExecCfg
	}
	b.mu.Unlock()
	if cb != nil {
		cb(req)
	}
	return &AttemptHandle{
		AttemptCtx:              ctx,
		ExecConfig:              execCfg,
		InteractiveEligible:     eligible,
		VerifiedHopFingerprints: fps,
		UsedKeyIDs:              func() []string { return used },
		CommitPendingSaves:      func(context.Context) error { return nil },
		OnAuthFailed:            func() {},
		Close:                   func() {},
	}, nil
}

func (b *testStubAuthBroker) AcquireBridgeUse(keyIDs ...string) {
	b.mu.Lock()
	for _, id := range keyIDs {
		b.acquired[id]++
		b.acquireTotal[id]++
	}
	b.mu.Unlock()
}

func (b *testStubAuthBroker) ReleaseBridgeUse(keyIDs ...string) {
	b.mu.Lock()
	for _, id := range keyIDs {
		b.releaseTotal[id]++
		if b.acquired[id] > 0 {
			b.acquired[id]--
		}
	}
	b.mu.Unlock()
}

func (b *testStubAuthBroker) refCount(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.acquired[id]
}

func (b *testStubAuthBroker) acquireCount(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.acquireTotal[id]
}

func (b *testStubAuthBroker) releaseCount(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.releaseTotal[id]
}

func (b *testStubAuthBroker) prepareCallCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prepareCalls
}

func (b *testStubAuthBroker) ResolveVerifiedHopFingerprints(context.Context, *Runner, *leapmuxv1.SshHostConfig) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.verifiedFPs
}

func (b *testStubAuthBroker) RegisterParkedTestCanceller(func(string) bool, func()) func() {
	return func() {}
}
func (b *testStubAuthBroker) ForgetHostCredentials(context.Context, string) error { return nil }

func TestParkedTestSessionAdoptedBySaveAndConnectAndFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	t.Run("granted Test parks session and ADOPT_TEST Connect adopts on 1 SSH auth transferring key refcount", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		broker := newTestStubAuthBroker()
		broker.usedKeyIDs = []string{"key-park-1"}
		broker.addGrant(&ClaimedGrant{GrantID: "test-grant-1", GatewayWorkerID: "gw-1", Action: SignInActionTest})
		broker.addGrant(&ClaimedGrant{GrantID: "adopt-grant-1", GatewayWorkerID: "gw-1", Action: SignInActionAdoptTest, LinkedTestGrantID: "test-grant-1"})

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			GatewayWorkerID: "gw-1",
			HubScope:        "https://hub.example.test",
			AuthBroker:      broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		testRes, err := sup.Test(context.Background(), cfg, TestOptions{
			DesktopAuthGrantID: "test-grant-1",
			OwnerUserID:        "usr-1",
			HubScope:           "https://hub.example.test",
		})
		require.NoError(t, err)
		require.True(t, testRes.GetReachable(), testRes.GetErrorMessage())
		assert.True(t, testRes.GetParkedSessionReady())
		assert.Positive(t, testRes.GetParkedSessionExpiresAtMs())
		assert.Equal(t, int32(1), srv.AuthAttempts())
		assert.Equal(t, 1, broker.refCount("key-park-1"), "parked Test must hold AcquireBridgeUse refcount")

		connRes, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-adopt-1",
			OwnerUserID: "usr-1",
			HubScope:    "https://hub.example.test",
			Config:      cfg,
		}, ConnectOptions{DesktopAuthGrantID: "adopt-grant-1"})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, connRes.Status.GetState())
		assert.Equal(t, int32(1), srv.AuthAttempts(), "Test + Save & connect adoption must authenticate once")
		assert.Equal(t, 1, broker.prepareCallCount(), "successful ADOPT_TEST must resolve hop fingerprints without calling PrepareAttempt")
		assert.Equal(t, 1, broker.refCount("key-park-1"), "key refcount must transfer to liveBridge without double-acquire or early release")

		// Second adopt attempt on the same linked test grant misses.
		_, okSecond := sup.parkedTests.Adopt(ParkedTestKey{
			OwnerUserID:             "usr-1",
			HubScope:                "https://hub.example.test",
			ConfigHash:              ParkedTestConfigHash(cfg),
			VerifiedHopFingerprints: broker.verifiedFPs,
			LinkedTestGrantID:       "test-grant-1",
		})
		assert.False(t, okSecond)

		// Disconnecting liveBridge releases the transferred key refcount.
		require.NoError(t, sup.Disconnect(context.Background(), "host-adopt-1", false))
		assert.Equal(t, 0, broker.refCount("key-park-1"))
	})

	t.Run("killed parked session falls back cleanly to fresh SingleSession under same ADOPT_TEST grant", func(t *testing.T) {
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		broker := newTestStubAuthBroker()
		broker.usedKeyIDs = []string{"key-fallback-1"}
		broker.addGrant(&ClaimedGrant{GrantID: "test-grant-dead", GatewayWorkerID: "gw-1", Action: SignInActionTest})
		broker.addGrant(&ClaimedGrant{GrantID: "adopt-grant-dead", GatewayWorkerID: "gw-1", Action: SignInActionAdoptTest, LinkedTestGrantID: "test-grant-dead"})

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:          runner,
			Endpoint:        endpoint,
			Version:         "0.4.0",
			GatewayWorkerID: "gw-1",
			HubScope:        "https://hub.example.test",
			AuthBroker:      broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		testRes, err := sup.Test(context.Background(), cfg, TestOptions{
			DesktopAuthGrantID: "test-grant-dead",
			OwnerUserID:        "usr-1",
			HubScope:           "https://hub.example.test",
		})
		require.NoError(t, err)
		require.True(t, testRes.GetParkedSessionReady())

		// Kill the parked SSH process directly before ADOPT_TEST runs.
		sup.parkedTests.mu.Lock()
		for _, rec := range sup.parkedTests.entries {
			_ = rec.entry.Session.proc.Close()
			_ = rec.entry.Session.proc.Wait()
		}
		sup.parkedTests.mu.Unlock()

		connRes, err := sup.Connect(context.Background(), HostSpec{
			ID:          "host-adopt-fallback",
			OwnerUserID: "usr-1",
			HubScope:    "https://hub.example.test",
			Config:      cfg,
		}, ConnectOptions{DesktopAuthGrantID: "adopt-grant-dead"})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, connRes.Status.GetState())
		assert.Equal(t, int32(2), srv.AuthAttempts(), "dead parked session must fall back to opening a fresh SingleSession")
		assert.Equal(t, 2, broker.prepareCallCount(), "dead parked session fallback must invoke PrepareAttempt")
		assert.Equal(t, 1, broker.refCount("key-fallback-1"), "dead parked session refcount released; liveBridge holds 1")
		require.NoError(t, sup.Disconnect(context.Background(), "host-adopt-fallback", false))
		assert.Equal(t, 0, broker.refCount("key-fallback-1"))
	})
}

func TestShouldSupersedeGrantedOverUngranted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}

	dir := t.TempDir()
	gateFile := filepath.Join(dir, "gate")
	srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "supersede_keyed", map[string]string{
		"LEAPMUX_SUPERVISOR_HELPER_GATE_FILE": gateFile,
	})
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

	broker := newTestStubAuthBroker()
	var sawGranted atomic.Bool
	broker.onPrepare = func(req PrepareAttemptRequest) {
		if req.ClaimedGrant != nil {
			sawGranted.Store(true)
			_ = os.WriteFile(gateFile, []byte("go"), 0o600)
		}
	}

	sup, err := NewSupervisor(SupervisorConfig{
		Runner:          runner,
		Endpoint:        endpoint,
		Version:         "0.4.0",
		GatewayWorkerID: "gw-1",
		AuthBroker:      broker,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	spec := HostSpec{ID: "host-supersede-grant", OwnerUserID: "usr-1", Config: cfg}
	ctx := testutil.WallClockContext(t)

	// Start an ungranted silent reconnect attempt that blocks on gateFile.
	_, err = sup.Connect(ctx, spec, ConnectOptions{AllowSilentVaultReuse: true, Async: true})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		_, statErr := os.Stat(filepath.Join(stateDir, "launch_count"))
		return statErr == nil
	}, 10*time.Second, 10*time.Millisecond)

	// 1. An invalid/attacker grant string must NOT supersede the active silent
	// attempt or flip hasClaimedGrant.
	sup.mu.Lock()
	origAttempt := sup.hosts[spec.ID].activeAttempt
	sup.mu.Unlock()
	require.NotNil(t, origAttempt)
	assert.False(t, origAttempt.hasClaimedGrant)

	_, err = sup.Connect(ctx, spec, ConnectOptions{DesktopAuthGrantID: "forged-invalid-grant", Async: true})
	require.NoError(t, err)

	sup.mu.Lock()
	afterForged := sup.hosts[spec.ID].activeAttempt
	sup.mu.Unlock()
	assert.Same(t, origAttempt, afterForged, "invalid grant string must not cancel active silent reconnect")
	assert.False(t, afterForged.hasClaimedGrant)

	// 2. A valid grant from clicking Sign in MUST supersede the ungranted attempt immediately.
	broker.addGrant(&ClaimedGrant{
		GrantID:         "valid-sign-in-grant",
		GatewayWorkerID: "gw-1",
		HostID:          spec.ID,
		Action:          SignInActionConnect,
	})
	res, err := sup.Connect(ctx, spec, ConnectOptions{DesktopAuthGrantID: "valid-sign-in-grant"})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())
	assert.True(t, sawGranted.Load(), "valid Sign in grant must supersede ungranted attempt")
}

func TestUnattendedAutoConnectAndReconnectStopOnAuthRequired(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	t.Run("initial ungranted auto_connect classifies AUTH_FAILED as AUTH_REQUIRED with AWAITING_AUTH stage", func(t *testing.T) {
		srv, err := sshtest.New(sshtest.Options{
			DisablePublicKey: true,
			Password:         "secret-pw",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = srv.Close() })

		cfgDir := t.TempDir()
		sshCfgPath, _, khPath, err := srv.WriteSSHConfig(cfgDir, "needauth")
		require.NoError(t, err)
		runner := &Runner{SSHConfigPath: sshCfgPath, KnownHostsPath: khPath}
		cfg := &leapmuxv1.SshHostConfig{Target: "needauth"}
		require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

		broker := newTestStubAuthBroker()
		sup, err := NewSupervisor(SupervisorConfig{
			Runner:     runner,
			AuthBroker: broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		res, connErr := sup.Connect(context.Background(), HostSpec{
			ID:          "host-need-auth",
			OwnerUserID: "usr-1",
			Config:      cfg,
		}, ConnectOptions{AllowSilentVaultReuse: true})
		require.Error(t, connErr)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED, ErrorCodeOf(connErr))
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR, res.Status.GetState())
		assert.Equal(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_AWAITING_AUTH, res.Status.GetStage())
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED, res.Status.GetErrorCode())
	})

	t.Run("post-drop watchBridgeAndReconnect halts immediately on AUTH_REQUIRED with zero further retries", func(t *testing.T) {
		clk := testutil.NewQuartzMock(t)
		ctx := testutil.WallClockContext(t)
		backoffTrap := clk.Trap().NewTimer(ReconnectBackoffTimerTag)
		defer backoffTrap.Close()

		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
		require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

		broker := newTestStubAuthBroker()
		var reconnectCalls atomic.Int32
		broker.onPrepare = func(req PrepareAttemptRequest) {
			if req.AllowSilentVaultReuse {
				reconnectCalls.Add(1)
			}
		}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:     runner,
			Endpoint:   endpoint,
			Version:    "0.4.0",
			Clock:      clk,
			AuthBroker: broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-reconn-auth", OwnerUserID: "usr-1", Config: cfg}
		res, err := sup.Connect(ctx, spec, ConnectOptions{})
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())

		// Disable publickey on the server so the silent reconnect fails auth,
		// then drop the live bridge.
		srv.SetAuthConfig(sshtest.AuthConfig{DisablePublicKey: true, Password: "locked-password"})
		sup.mu.Lock()
		live := sup.hosts[spec.ID].live
		sup.mu.Unlock()
		require.NotNil(t, live)
		_ = live.proc.Close()

		// Advance the single reconnect backoff timer.
		call, err := backoffTrap.Wait(ctx)
		require.NoError(t, err)
		require.NoError(t, call.Release(ctx))
		_, advWait := clk.AdvanceNext()
		advWait.MustWait(ctx)

		// Must transition permanently to ERROR / AWAITING_AUTH / AUTH_REQUIRED with zero retries.
		require.Eventually(t, func() bool {
			st := sup.Status(spec.ID)
			return st.GetState() == leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR &&
				st.GetStage() == leapmuxv1.SshHostStage_SSH_HOST_STAGE_AWAITING_AUTH &&
				st.GetErrorCode() == leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_REQUIRED
		}, 10*time.Second, 15*time.Millisecond)
		assert.Equal(t, int32(1), reconnectCalls.Load())
	})
}

func TestStopRemoteWorkerUsesUnlockedVaultSigners(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH agent socket test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	// Start sshtest.Server via setupSupervisorHarness, then use a key-less
	// ssh_config (IdentityAgent none, no IdentityFile) so BatchMode without an
	// agent fails with Permission denied.
	srv, runner, cfg, stateDir, endpoint := setupSupervisorHarness(t, "default", nil)
	_ = stateDir
	_ = endpoint
	require.NoError(t, TrustHostKey(context.Background(), runner, cfg, srv.HostKeyFingerprint()))

	// Serve the client's unlocked key via an in-memory SSH agent on a temp socket;
	// the key-less ssh_config below sets IdentityAgent none and no IdentityFile
	// so only our broker-provided IdentityAgent can authenticate StopRemoteWorker.
	rawKey, err := ssh.ParseRawPrivateKey(srv.ClientKeyPEM())
	require.NoError(t, err)

	kr := agent.NewKeyring()
	require.NoError(t, kr.Add(agent.AddedKey{PrivateKey: rawKey}))

	sockDir := testutil.ShortTempDir(t, "lmx-stop-ag-")
	agentSock := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", agentSock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				_ = agent.ServeAgent(kr, conn)
			}(c)
		}
	}()

	// Write a key-less ssh_config pointing to sshtest.Server so authentication
	// ONLY succeeds when StopRemoteWorker attaches our broker's silent agent!
	noKeyCfgPath := filepath.Join(t.TempDir(), "ssh_config")
	noKeyCfg := fmt.Sprintf("Host stopbox\n  HostName %s\n  Port %d\n  User %s\n  IdentityAgent none\n  StrictHostKeyChecking yes\n",
		srv.Host(), srv.Port(), srv.User())
	require.NoError(t, os.WriteFile(noKeyCfgPath, []byte(noKeyCfg), 0o600))

	noKeyRunner := &Runner{SSHConfigPath: noKeyCfgPath, KnownHostsPath: runner.KnownHostsPath}
	stopCfg := &leapmuxv1.SshHostConfig{Target: "stopbox"}

	// Without AuthBroker, StopRemoteWorker fails with AUTH_FAILED.
	supNoBroker, err := NewSupervisor(SupervisorConfig{Runner: noKeyRunner})
	require.NoError(t, err)
	t.Cleanup(func() { _ = supNoBroker.Shutdown(context.Background()) })
	err = supNoBroker.StopRemoteWorker(context.Background(), HostSpec{ID: "h-stop", OwnerUserID: "usr-1", Config: stopCfg})
	require.Error(t, err)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED, ErrorCodeOf(err))

	// With AuthBroker supplying silent unlocked vault signer via IdentityAgentPath,
	// StopRemoteWorker authenticates silently, runs the remote fake _ssh-bridge
	// with StopWorker=true, and succeeds.
	broker := newTestStubAuthBroker()
	broker.silentExecCfg = &AttemptExecConfig{
		Interactive:       false,
		IdentityAgentPath: agentSock,
		SSHAuthSock:       agentSock,
	}
	supWithBroker, err := NewSupervisor(SupervisorConfig{
		Runner:     noKeyRunner,
		AuthBroker: broker,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = supWithBroker.Shutdown(context.Background()) })
	require.NoError(t, supWithBroker.StopRemoteWorker(context.Background(), HostSpec{ID: "h-stop", OwnerUserID: "usr-1", Config: stopCfg}))
}

func TestAwaitingRegExpiryRaceWithHandoff(t *testing.T) {
	advanceClockTo := func(t *testing.T, ctx context.Context, clk *quartz.Mock, target time.Time) {
		t.Helper()
		for clk.Now().Before(target) {
			_, w := clk.AdvanceNext()
			w.MustWait(ctx)
		}
	}

	t.Run("timer firing right before handoff does not close handed-off session or release keys", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("OpenSSH shell helper test runs on Unix")
		}
		if _, err := exec.LookPath("ssh"); err != nil {
			t.Skip("system ssh binary not available")
		}

		ctx := testutil.WallClockContext(t)
		clk := testutil.NewQuartzMock(t)
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		broker := newTestStubAuthBroker()
		broker.usedKeyIDs = []string{"key-boundary"}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:     runner,
			Endpoint:   endpoint,
			Version:    "0.4.0",
			Clock:      clk,
			AuthBroker: broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-ar-race", OwnerUserID: "usr-1", Config: cfg}
		_, regErr := sup.Connect(ctx, spec, ConnectOptions{})
		require.Error(t, regErr)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(regErr))
		assert.Equal(t, int32(1), srv.AuthAttempts())
		assert.Equal(t, 1, broker.refCount("key-boundary"))

		// Hold sup.mu while firing the 30s expiry timer so the timer goroutine
		// enters `case <-ar.timer.C:` and blocks on sup.mu.Lock() right before
		// Connect hands off h.awaitingReg.
		target := clk.Now().Add(defaultAwaitingRegTimeout)
		sup.mu.Lock()
		locked := true
		defer func() {
			if locked {
				sup.mu.Unlock()
			}
		}()
		h := sup.hosts[spec.ID]
		require.NotNil(t, h)
		ar := h.awaitingReg
		require.NotNil(t, ar)
		require.NotNil(t, ar.live)

		advanceClockTo(t, ctx, clk, target)
		require.Eventually(t, func() bool {
			return len(ar.timer.C) == 0
		}, 5*time.Second, time.Millisecond, "expiry goroutine should consume timer tick before handoff")

		// Hand off ar exactly as Supervisor.Connect does under sup.mu.
		h.awaitingReg = nil
		ar.stopTimer()
		sup.mu.Unlock()
		locked = false
		t.Cleanup(func() { ar.close(sup) })

		// Wait for the expiry goroutine to finish after acquiring sup.mu.
		sup.wg.Wait()

		assert.Equal(t, 1, broker.refCount("key-boundary"), "expiry goroutine must not release usedKeyIDs of a handed-off session")
		select {
		case <-ar.live.sess.Done():
			t.Fatal("expiry goroutine closed the handed-off awaitingReg bridge")
		default:
		}

		// The handed-off bridge must still complete retry_register in-band on the same SSH auth.
		workerID, promoted, retryErr := sup.retryRegisterOnAwaiting(ctx, spec, 2, ConnectOptions{RegistrationKey: "k-boundary"}, ar)
		require.NoError(t, retryErr)
		assert.Equal(t, "wrk-inband-k-boundary", workerID)
		assert.Equal(t, int32(1), srv.AuthAttempts())
		require.NotNil(t, promoted)

		promoted.close(sup.closeTimeoutFor(promoted.ephemeral))
		assert.Equal(t, 0, broker.refCount("key-boundary"))
	})

	t.Run("unhanded awaitingReg closes session and releases keys on 30s expiry", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("OpenSSH shell helper test runs on Unix")
		}
		if _, err := exec.LookPath("ssh"); err != nil {
			t.Skip("system ssh binary not available")
		}

		ctx := testutil.WallClockContext(t)
		clk := testutil.NewQuartzMock(t)
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

		broker := newTestStubAuthBroker()
		broker.usedKeyIDs = []string{"key-expire"}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:     runner,
			Endpoint:   endpoint,
			Version:    "0.4.0",
			Clock:      clk,
			AuthBroker: broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-ar-expire", OwnerUserID: "usr-1", Config: cfg}
		_, regErr := sup.Connect(ctx, spec, ConnectOptions{})
		require.Error(t, regErr)
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(regErr))
		assert.Equal(t, 1, broker.refCount("key-expire"))

		advanceClockTo(t, ctx, clk, clk.Now().Add(defaultAwaitingRegTimeout))
		sup.wg.Wait()

		sup.mu.Lock()
		assert.Nil(t, sup.hosts[spec.ID].awaitingReg)
		sup.mu.Unlock()
		assert.Equal(t, 0, broker.refCount("key-expire"))
	})

	t.Run("concurrent stopTimer calls do not panic or race", func(t *testing.T) {
		clk := testutil.NewQuartzMock(t)
		ar := &awaitingRegSession{
			stopCh: make(chan struct{}),
			timer:  clk.NewTimer(defaultAwaitingRegTimeout, AwaitingRegTimerTag),
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				<-start
				ar.stopTimer()
			})
		}
		close(start)
		wg.Wait()
	})
}

func TestConnectExecBridgeFailureReleasesBridgeUseAndClosesSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script test runs on Unix")
	}

	dummyDial := func(context.Context) (net.Conn, error) {
		return nil, io.EOF
	}

	t.Run("broken pipe writing EXEC_BRIDGE releases AcquireBridgeUse", func(t *testing.T) {
		dir := t.TempDir()
		fakeSSH := filepath.Join(dir, "fake-ssh")
		script := `#!/bin/sh
while IFS= read -r line; do
  if [ "$line" = "}" ]; then
    break
  fi
done
printf 'LMX_OS=linux\nLMX_ARCH=amd64\nLMX_HOST=drop\nLMX_HOME=/tmp\nLMX_DATA_DIR=/tmp\nLMX_WRITABLE=1\nLMX_NOEXEC=0\nLMX_CURL=0\nLMX_WGET=0\nLMX_TAR=0\nLMX_GZIP=0\nLMX_SHA256=1\nLMX_CACHED=\nLMX_FALLBACK_CACHED=\nLMX_EXIST=/usr/local/bin/leapmux\nLMX_EXIST_VER=0.4.0\nLMX_AGENTS=\n__LEAPMUX_PROBE_END__\n'
while IFS= read -r line; do case "$line" in 'REVIEWED_BINARY '*) break;; esac; done
exec <&-
echo REVIEWED_MISS
exit 1
`
		testutil.WriteExecutable(t, fakeSSH, script)

		broker := newTestStubAuthBroker()
		broker.usedKeyIDs = []string{"key-exec-pipe"}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:     &Runner{SSHBinary: fakeSSH},
			DialPipe:   dummyDial,
			Version:    "0.4.0",
			AuthBroker: broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		ctx := testutil.WallClockContext(t)
		_, connErr := sup.Connect(ctx, HostSpec{
			ID:          "host-exec-pipe",
			OwnerUserID: "usr-1",
			Config: &leapmuxv1.SshHostConfig{
				Target:       "dropbox",
				BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING,
			},
		}, ConnectOptions{})
		require.Error(t, connErr)
		assert.Equal(t, 1, broker.acquireCount("key-exec-pipe"), "probe must acquire key bridge-use before ExecBridge")
		assert.Equal(t, 1, broker.releaseCount("key-exec-pipe"), "ExecBridge failure must release key bridge-use exactly once")
		assert.Equal(t, 0, broker.refCount("key-exec-pipe"), "ExecBridge failure must not leak AcquireBridgeUse refcount")
	})

	t.Run("pre-write ExecBridge validation failure closes SingleSession process and releases AcquireBridgeUse", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "ssh.pid")
		fakeSSH := filepath.Join(dir, "fake-ssh-invalid-path")
		script := fmt.Sprintf(`#!/bin/sh
while IFS= read -r line; do
  if [ "$line" = "}" ]; then
    break
  fi
done
printf '%%s\n' "$$" > %s
printf 'LMX_OS=linux\nLMX_ARCH=amd64\nLMX_HOST=badpath\nLMX_HOME=/tmp\nLMX_DATA_DIR=/tmp\nLMX_WRITABLE=1\nLMX_NOEXEC=0\nLMX_CURL=0\nLMX_WGET=0\nLMX_TAR=0\nLMX_GZIP=0\nLMX_SHA256=1\nLMX_CACHED=\nLMX_FALLBACK_CACHED=\nLMX_EXIST=/usr/local/bin/leap\rmux\nLMX_EXIST_VER=0.4.0\nLMX_AGENTS=\n__LEAPMUX_PROBE_END__\n'
while IFS= read -r line; do case "$line" in 'REVIEWED_BINARY '*) echo REVIEWED_MISS; break;; esac; done
cat >/dev/null
`, shellquote.ForOS("linux").Arg(pidFile))
		testutil.WriteExecutable(t, fakeSSH, script)

		t.Cleanup(func() {
			if raw, readErr := os.ReadFile(pidFile); readErr == nil {
				if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
					if p, findErr := os.FindProcess(pid); findErr == nil {
						_ = p.Kill()
					}
				}
			}
		})

		broker := newTestStubAuthBroker()
		broker.usedKeyIDs = []string{"key-exec-invalid"}

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:     &Runner{SSHBinary: fakeSSH},
			DialPipe:   dummyDial,
			Version:    "0.4.0",
			AuthBroker: broker,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		ctx := testutil.WallClockContext(t)
		_, connErr := sup.Connect(ctx, HostSpec{
			ID:          "host-exec-invalid",
			OwnerUserID: "usr-1",
			Config: &leapmuxv1.SshHostConfig{
				Target:       "badpathbox",
				BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING,
			},
		}, ConnectOptions{})
		require.Error(t, connErr)
		assert.Contains(t, connErr.Error(), "invalid remote bridge binary path")
		assert.Equal(t, 1, broker.acquireCount("key-exec-invalid"))
		assert.Equal(t, 1, broker.releaseCount("key-exec-invalid"))
		assert.Equal(t, 0, broker.refCount("key-exec-invalid"))

		rawPID, readErr := os.ReadFile(pidFile)
		require.NoError(t, readErr)
		pid, convErr := strconv.Atoi(strings.TrimSpace(string(rawPID)))
		require.NoError(t, convErr)
		require.Positive(t, pid)
		// session.Close() waits/reaps the process synchronously before Connect returns.
		aliveErr := exec.CommandContext(ctx, "/bin/sh", "-c", "kill -0 "+strconv.Itoa(pid)).Run()
		assert.Error(t, aliveErr, "SingleSession child process must be closed and reaped when ExecBridge rejects remoteBin")
	})
}

func TestSupervisorTestClosedParkedStoreReleasesUsedKeysOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	ctx := testutil.WallClockContext(t)
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "default", nil)
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

	broker := newTestStubAuthBroker()
	broker.usedKeyIDs = []string{"key-shared"}
	// Simulate another active bridge already holding key-shared on the same broker.
	broker.AcquireBridgeUse("key-shared")
	broker.addGrant(&ClaimedGrant{
		GrantID:         "test-grant-closed",
		GatewayWorkerID: "gw-1",
		Action:          SignInActionTest,
	})

	sup, err := NewSupervisor(SupervisorConfig{
		Runner:          runner,
		Endpoint:        endpoint,
		Version:         "0.4.0",
		GatewayWorkerID: "gw-1",
		HubScope:        "https://hub.example.test",
		AuthBroker:      broker,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	// Close the parked test store (as Supervisor.Shutdown does) before Test parks.
	sup.parkedTests.CloseAll()

	res, err := sup.Test(ctx, cfg, TestOptions{
		DesktopAuthGrantID: "test-grant-closed",
		OwnerUserID:        "usr-1",
		HubScope:           "https://hub.example.test",
	})
	require.NoError(t, err)
	require.True(t, res.GetReachable(), res.GetErrorMessage())
	assert.False(t, res.GetParkedSessionReady())
	assert.Equal(t, 2, broker.acquireCount("key-shared"))
	assert.Equal(t, 1, broker.releaseCount("key-shared"), "Supervisor.Test must release usedKeys strictly once when Park fails on a closed store")
	assert.Equal(t, 1, broker.refCount("key-shared"), "another active bridge's refcount on key-shared must remain intact")
}

func TestTakeExecProcessFallbackPassesExecConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH agent socket test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	ctx := testutil.WallClockContext(t)
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "bridge_stale_retry", nil)
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

	rawKey, err := ssh.ParseRawPrivateKey(srv.ClientKeyPEM())
	require.NoError(t, err)
	kr := agent.NewKeyring()
	require.NoError(t, kr.Add(agent.AddedKey{PrivateKey: rawKey}))

	sockDir := testutil.ShortTempDir(t, "lmx-fb-ag-")
	agentSock := filepath.Join(sockDir, "agent.sock")
	ln, err := net.Listen("unix", agentSock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				_ = agent.ServeAgent(kr, conn)
			}(c)
		}
	}()

	// Key-less ssh_config so BOTH attempt #0 (SingleSession) and attempt #1
	// (takeExecProcess fallback) can authenticate ONLY via broker.execCfg.
	noKeyCfgPath := filepath.Join(t.TempDir(), "ssh_config")
	noKeyCfg := fmt.Sprintf("Host fb-box\n  HostName %s\n  Port %d\n  User %s\n  IdentityAgent none\n  StrictHostKeyChecking yes\n",
		srv.Host(), srv.Port(), srv.User())
	require.NoError(t, os.WriteFile(noKeyCfgPath, []byte(noKeyCfg), 0o600))

	noKeyRunner := &Runner{SSHConfigPath: noKeyCfgPath, KnownHostsPath: runner.KnownHostsPath}
	fbCfg := &leapmuxv1.SshHostConfig{
		Target:       "fb-box",
		DisplayName:  "Fallback Box",
		BinarySource: leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING,
	}

	broker := newTestStubAuthBroker()
	broker.usedKeyIDs = []string{"key-fb-1"}
	broker.execCfg = &AttemptExecConfig{
		Interactive:       false,
		IdentityAgentPath: agentSock,
		SSHAuthSock:       agentSock,
	}
	broker.addGrant(&ClaimedGrant{
		GrantID:         "grant-fb-1",
		GatewayWorkerID: "gw-1",
		HostID:          "host-fb",
		Action:          SignInActionConnect,
	})

	cb := newFakeRegCallbacks() // wrk-stale-bridge is NOT in existingWorkers -> triggers stale reset retry
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:          noKeyRunner,
		Endpoint:        endpoint,
		Version:         "0.4.0",
		GatewayWorkerID: "gw-1",
		Callbacks:       cb,
		PersistWorkerID: cb.persistWorkerID,
		AuthBroker:      broker,
	})
	require.NoError(t, err)
	// Simulate a mid-registration sendBridgeControlCmd transport failure on the
	// in-band retry_register command so Supervisor exercises takeExecProcess's
	// StartBridgeWithConfig fallback with execCfg.
	var retryTransportFailures atomic.Int32
	sup.sendControlCmd = func(sess *mux.Session, cmd BridgeControlCommand) error {
		if cmd.Command == BridgeCmdRetryRegister && retryTransportFailures.Add(1) == 1 {
			return mux.ErrSessionClosed
		}
		return sendBridgeControlCmd(sess, cmd)
	}
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	res, err := sup.Connect(ctx, HostSpec{
		ID:          "host-fb",
		OwnerUserID: "usr-1",
		Config:      fbCfg,
	}, ConnectOptions{DesktopAuthGrantID: "grant-fb-1"})
	require.NoError(t, err, "attempt #1 fallback must pass execCfg to StartBridgeWithConfig")
	assert.Equal(t, int32(1), retryTransportFailures.Load(), "test must exercise the sendBridgeControlCmd transport failure fallback")
	assert.Equal(t, "wrk-bridge-fresh", res.WorkerID)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())
	assert.Equal(t, 1, broker.refCount("key-fb-1"))
	require.NoError(t, sup.Disconnect(ctx, "host-fb", false))
	assert.Equal(t, 0, broker.refCount("key-fb-1"))
}

func TestConnectWithTrustHostKeyDoesNotHandoffLiveOrAwaiting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	t.Run("TrustHostKey bypasses awaitingReg handoff and verifies fingerprint", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-trust-ar", OwnerUserID: "usr-1", Config: cfg}
		_, regErr := sup.Connect(ctx, spec, ConnectOptions{})
		require.Error(t, regErr)
		require.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(regErr))

		// Clear known_hosts so TrustHostKey must verify ExpectedHostKeyFingerprint.
		require.NoError(t, os.WriteFile(runner.KnownHostsPath, nil, 0o600))

		_, err = sup.Connect(ctx, spec, ConnectOptions{
			RegistrationKey:            "reg-k-1",
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: "SHA256:mismatched-fingerprint",
		})
		require.Error(t, err, "TrustHostKey must not silently hand off awaitingReg without verifying host key")
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(err))
	})

	t.Run("TrustHostKey bypasses live bridge handoff and verifies fingerprint", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
		require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))
		srv.ResetAuthAttempts()

		sup, err := NewSupervisor(SupervisorConfig{
			Runner:   runner,
			Endpoint: endpoint,
			Version:  "0.4.0",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

		spec := HostSpec{ID: "host-trust-live", OwnerUserID: "usr-1", Config: cfg}
		res, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "reg-initial"})
		require.NoError(t, err)
		require.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res.Status.GetState())

		// Clear known_hosts so TrustHostKey must verify ExpectedHostKeyFingerprint.
		require.NoError(t, os.WriteFile(runner.KnownHostsPath, nil, 0o600))

		_, err = sup.Connect(ctx, spec, ConnectOptions{
			RegistrationKey:            "reg-reset",
			ResetStaleRegistration:     true,
			TrustHostKey:               true,
			ExpectedHostKeyFingerprint: "SHA256:mismatched-fingerprint",
		})
		require.Error(t, err, "TrustHostKey must not silently hand off live bridge without verifying host key")
		assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, ErrorCodeOf(err))
	})
}

func TestSupervisorShutdownCapsAwaitingRegAndParkedTestTimeouts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell process test runs on Unix")
	}

	t.Run("awaitingReg live bridge close respects expired ctx deadline via capTimeout", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		clk := testutil.NewQuartzMock(t)
		sessTrap := clk.Trap().NewTimer(bridgeCloseSessWaitTimerTag)
		defer sessTrap.Close()

		sup, err := NewSupervisor(SupervisorConfig{Clock: clk})
		require.NoError(t, err)

		// Build a liveBridge backed by a pipe whose remote side stays open so
		// live.close registers bridgeCloseSessWaitTimerTag on clk.
		prOut, pwOut := io.Pipe()
		prIn, pwIn := io.Pipe()
		t.Cleanup(func() {
			_ = pwOut.Close()
			_ = prOut.Close()
			_ = prIn.Close()
			_ = pwIn.Close()
		})
		sess := mux.New(prOut, pwIn, mux.Config{Clock: clk})
		proxyDone := make(chan struct{})
		close(proxyDone)
		cmd := exec.Command("/bin/sh", "-c", "exit 0")
		require.NoError(t, cmd.Start())
		bp := &BridgeProcess{Cmd: cmd, Stdin: pwIn, Stdout: prOut}
		live := &liveBridge{
			proc:      bp,
			sess:      sess,
			proxyDone: proxyDone,
			clock:     clk,
		}
		sup.mu.Lock()
		sup.hosts["h-ar-cap"] = &managedHost{
			spec: HostSpec{ID: "h-ar-cap"},
			awaitingReg: &awaitingRegSession{
				live: live,
			},
		}
		sup.mu.Unlock()

		// Already-expired deadline causes capTimeout to clamp to 50ms instead of 5s.
		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		shutDone := make(chan error, 1)
		go func() {
			shutDone <- sup.Shutdown(expiredCtx)
		}()

		call, waitErr := sessTrap.Wait(ctx)
		require.NoError(t, waitErr)
		assert.Equal(t, 50*time.Millisecond, call.Duration, "awaitingReg close timeout must be capped by Shutdown ctx deadline")
		require.NoError(t, call.Release(ctx))
		_ = pwOut.Close()
		clk.Advance(call.Duration).MustWait(ctx)

		select {
		case shutErr := <-shutDone:
			if shutErr != nil {
				assert.ErrorIs(t, shutErr, context.DeadlineExceeded)
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for Shutdown")
		}
	})

	t.Run("parkedTests close respects expired ctx deadline via capTimeout", func(t *testing.T) {
		ctx := testutil.WallClockContext(t)
		sup, err := NewSupervisor(SupervisorConfig{})
		require.NoError(t, err)

		// Start a hung child process that ignores stdin EOF / QUIT.
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 30")
		stdinPipe, err := cmd.StdinPipe()
		require.NoError(t, err)
		stdoutPipe, err := cmd.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, cmd.Start())
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})

		hungSess := &SingleSession{
			proc: &BridgeProcess{Cmd: cmd, Stdin: stdinPipe, Stdout: stdoutPipe},
			br:   bufio.NewReader(stdoutPipe),
		}
		_, err = sup.parkedTests.Park(&ParkedTestEntry{
			Key: ParkedTestKey{
				OwnerUserID:       "usr-1",
				HubScope:          "https://hub.test",
				ConfigHash:        "hash-1",
				LinkedTestGrantID: "grant-hung",
			},
			Session: hungSess,
		})
		require.NoError(t, err)

		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		start := time.Now()
		_ = sup.Shutdown(expiredCtx)
		elapsed := time.Since(start)
		assert.Less(t, elapsed, 2*time.Second, "Shutdown with expired deadline must cap parkedTests close timeout instead of waiting 5s")
	})
}

func TestSupervisorResetHostConfigPreservesMonotonicGeneration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("system ssh binary not available")
	}

	ctx := testutil.WallClockContext(t)
	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "inband_retry", nil)
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

	clk := testutil.NewQuartzMock(t)
	clk.Set(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)).MustWait(ctx)

	type statusNotif struct {
		workerID string
		status   *leapmuxv1.SshHostStatus
		lastMs   int64
	}
	var (
		mu     sync.Mutex
		notifs []statusNotif
	)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:   runner,
		Endpoint: endpoint,
		Version:  "0.4.0",
		Clock:    clk,
		OnStatusChange: func(_, _, workerID string, st *leapmuxv1.SshHostStatus, lastMs int64) {
			mu.Lock()
			notifs = append(notifs, statusNotif{workerID: workerID, status: st, lastMs: lastMs})
			mu.Unlock()
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	// 1. ResetHostConfig on an absent host is a clean no-op and does not allocate an entry.
	sup.ResetHostConfig(ctx, "host-never-seen")
	wAbsent, stAbsent, lastAbsent := sup.Snapshot("host-never-seen")
	assert.Empty(t, wAbsent)
	assert.Equal(t, uint64(0), stAbsent.GetGeneration())
	assert.Zero(t, lastAbsent)
	sup.mu.Lock()
	_, existsAbsent := sup.hosts["host-never-seen"]
	sup.mu.Unlock()
	assert.False(t, existsAbsent)

	// 2. Connect a host, verify generation >= 1 and WorkerID set, then ResetHostConfig.
	spec := HostSpec{ID: "host-reset-gen", OwnerUserID: "usr-1", Config: cfg}
	res1, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "k-reset-1"})
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res1.Status.GetState())
	gen1 := res1.Status.GetGeneration()
	require.Equal(t, uint64(1), gen1)
	require.NotEmpty(t, res1.WorkerID)
	require.Positive(t, res1.LastConnectedAtMs)

	mu.Lock()
	notifs = nil
	mu.Unlock()

	sup.ResetHostConfig(ctx, spec.ID)

	wAfterReset, stAfterReset, lastAfterReset := sup.Snapshot(spec.ID)
	assert.Empty(t, wAfterReset, "ResetHostConfig must clear stale WorkerID")
	assert.Zero(t, lastAfterReset, "ResetHostConfig must clear stale LastConnectedAtMs")
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, stAfterReset.GetState())
	assert.Equal(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_UNSPECIFIED, stAfterReset.GetStage())
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, stAfterReset.GetErrorCode())
	assert.Empty(t, stAfterReset.GetErrorMessage())
	assert.Equal(t, gen1+1, stAfterReset.GetGeneration(), "ResetHostConfig must bump generation monotonically instead of resetting to 0")

	mu.Lock()
	require.NotEmpty(t, notifs)
	lastNotif := notifs[len(notifs)-1]
	mu.Unlock()
	assert.Empty(t, lastNotif.workerID)
	assert.Zero(t, lastNotif.lastMs)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, lastNotif.status.GetState())
	assert.Equal(t, gen1+1, lastNotif.status.GetGeneration())

	// 3. A follow-up Connect advances generation strictly past the reset generation (never drops to 1).
	res2, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "k-reset-2", ResetStaleRegistration: true})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, res2.Status.GetState())
	assert.Equal(t, gen1+2, res2.Status.GetGeneration())
	assert.Equal(t, "wrk-inband-k-reset-2", res2.WorkerID)

	// 4. ResetHostConfig on an ERROR host with a paused awaitingReg session
	// closes awaitingReg, clears ERROR status, and keeps generation monotonic.
	srv2, runner2, cfg2, _, endpoint2 := setupSupervisorHarness(t, "inband_retry", nil)
	require.NoError(t, TrustHostKey(ctx, runner2, cfg2, srv2.HostKeyFingerprint()))
	sup2, err := NewSupervisor(SupervisorConfig{
		Runner:   runner2,
		Endpoint: endpoint2,
		Version:  "0.4.0",
		Clock:    clk,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup2.Shutdown(context.Background()) })

	spec2 := HostSpec{ID: "host-reset-awaiting", OwnerUserID: "usr-1", Config: cfg2}
	_, errReg := sup2.Connect(ctx, spec2, ConnectOptions{})
	require.Error(t, errReg)
	require.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_REGISTRATION_REQUIRED, ErrorCodeOf(errReg))
	genErr := sup2.Status(spec2.ID).GetGeneration()
	require.Equal(t, uint64(1), genErr)
	sup2.mu.Lock()
	require.NotNil(t, sup2.hosts[spec2.ID].awaitingReg, "keyless connect must park awaitingReg")
	sup2.mu.Unlock()

	sup2.ResetHostConfig(ctx, spec2.ID)
	stErrReset := sup2.Status(spec2.ID)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, stErrReset.GetState())
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED, stErrReset.GetErrorCode())
	assert.Empty(t, stErrReset.GetErrorMessage())
	assert.Equal(t, genErr+1, stErrReset.GetGeneration())
	sup2.mu.Lock()
	assert.Nil(t, sup2.hosts[spec2.ID].awaitingReg, "ResetHostConfig must clear and close awaitingReg")
	sup2.mu.Unlock()
}

func TestSupervisorConnect_RestartWorkerWithoutForceReconnect_AndStageOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH shell helper test runs on Unix")
	}
	t.Parallel()

	srv, runner, cfg, _, endpoint := setupSupervisorHarness(t, "worker_hosted_lifecycle", nil)
	ctx := testutil.WallClockContext(t)
	require.NoError(t, TrustHostKey(ctx, runner, cfg, srv.HostKeyFingerprint()))

	var (
		mu     sync.Mutex
		stages []leapmuxv1.SshHostStage
	)
	sup, err := NewSupervisor(SupervisorConfig{
		Runner:   runner,
		Endpoint: endpoint,
		Version:  "0.4.0",
		OnStatusChange: func(_, _, _ string, st *leapmuxv1.SshHostStatus, _ int64) {
			mu.Lock()
			stages = append(stages, st.GetStage())
			mu.Unlock()
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })

	spec := HostSpec{ID: "host-restart", OwnerUserID: "usr-1", Config: cfg}
	initial, err := sup.Connect(ctx, spec, ConnectOptions{RegistrationKey: "initial"})
	require.NoError(t, err)
	spec.WorkerID = initial.WorkerID
	genBefore := initial.Status.GetGeneration()

	mu.Lock()
	stages = nil
	mu.Unlock()

	// Calling Connect with RestartWorker=true (without ForceReconnect=true) on
	// an already-connected live bridge must not take the no-op fast path, and
	// must emit RESTARTING_WORKER after REGISTERING rather than overwriting it
	// with STARTING_WORKER.
	res, err := sup.Connect(ctx, spec, ConnectOptions{RestartWorker: true})
	require.NoError(t, err)
	assert.Greater(t, res.Status.GetGeneration(), genBefore, "RestartWorker must reconnect even without ForceReconnect")

	mu.Lock()
	recorded := append([]leapmuxv1.SshHostStage(nil), stages...)
	mu.Unlock()

	regIdx := -1
	restartIdx := -1
	for i, st := range recorded {
		if st == leapmuxv1.SshHostStage_SSH_HOST_STAGE_REGISTERING && regIdx == -1 {
			regIdx = i
		}
		if st == leapmuxv1.SshHostStage_SSH_HOST_STAGE_RESTARTING_WORKER {
			restartIdx = i
		}
		assert.NotEqual(t, leapmuxv1.SshHostStage_SSH_HOST_STAGE_STARTING_WORKER, st,
			"RestartWorker bridge attempt must not overwrite RESTARTING_WORKER with STARTING_WORKER")
	}
	require.NotEqual(t, -1, regIdx, "expected REGISTERING stage in %v", recorded)
	require.NotEqual(t, -1, restartIdx, "expected RESTARTING_WORKER stage in %v", recorded)
	assert.Greater(t, restartIdx, regIdx, "RESTARTING_WORKER must occur after REGISTERING in %v", recorded)
}

func TestReviewedLifecycleMissingBinary(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake SSH")
	}
	fake := filepath.Join(t.TempDir(), "ssh")
	command := filepath.Join(t.TempDir(), "command")
	testutil.WriteExecutable(t, fake, "#!/bin/sh\nprintf '%s\\n' \"$@\" > "+shellquote.POSIX.Arg(command)+"\necho LMX_NO_BINARY\n")
	s, err := NewSupervisor(SupervisorConfig{Runner: &Runner{SSHBinary: fake}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	spec := HostSpec{ID: "host", OwnerUserID: "owner", WorkerID: "remote", Config: &leapmuxv1.SshHostConfig{Target: "fixture"}}
	spec.OverrideBinaryPath = fake
	spec.HubScope = "https://hub.example.test"
	spec.DirectHubURL = spec.HubScope
	spec.Config.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT
	s.mu.Lock()
	h := s.getOrCreateHostWithoutMutatingLocked(spec)
	h.generation = 1
	h.status.State = leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED
	s.mu.Unlock()
	reply := s.ApplyReviewedLifecycle(t.Context(), spec, ReviewChannel{Owner: spec.OwnerUserID, Hub: spec.HubScope, Lifetime: t, Live: func() bool { return true }}, &leapmuxv1.ApplySshWorkerLifecycleRequest{
		Target: &leapmuxv1.SshWorkerLifecycleTarget{HostId: spec.ID, Config: spec.Config, WorkerId: spec.WorkerID, AttemptId: strings.Repeat("1", 32), Generation: 1, RuntimeId: h.runtimeID},
		Action: leapmuxv1.WorkerLifecycleAction_WORKER_LIFECYCLE_ACTION_STOP, ReviewId: strings.Repeat("2", 32),
	})
	require.Equal(t, leapmuxv1.WorkerLifecycleOutcome_WORKER_LIFECYCLE_OUTCOME_UNAVAILABLE, reply.Outcome)
	data, err := os.ReadFile(command)
	require.NoError(t, err)
	sum, err := sha256File(fake)
	require.NoError(t, err)
	require.Contains(t, string(data), "reviewed-"+HubKey(spec.OwnerUserID, spec.ID)+" override-"+sum[:12])
}
