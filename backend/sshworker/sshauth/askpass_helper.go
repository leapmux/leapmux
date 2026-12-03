package sshauth

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/locallisten"
)

const (
	// EnvAskpassEndpoint holds the per-attempt local IPC URL (`unix:<path>` or
	// `npipe:<name>`) for the self-re-exec SSH_ASKPASS helper.
	EnvAskpassEndpoint = "LEAPMUX_SSH_ASKPASS_ENDPOINT"
	// EnvAskpassToken holds the per-attempt 256-bit hex secret authenticating
	// the askpass helper to AskpassServer.
	EnvAskpassToken = "LEAPMUX_SSH_ASKPASS_TOKEN"

	askpassDialTimeout = 5 * time.Second
)

// RunAskpassHelper handles self-re-exec invocations when OpenSSH launches the
// LeapMux binary via SSH_ASKPASS. Unlike provider helpers, OpenSSH passes the
// prompt string in args[0], so dispatch checks LEAPMUX_SSH_ASKPASS_HELPER=1
// regardless of len(args).
//
// On success it writes ONLY the raw secret to stdout and returns (0, true).
// On hold_open=true (SSH_ASKPASS_PROMPT=none) it writes nothing to stdout and
// blocks until EOF or SIGTERM. On error or cancellation it writes nothing to
// stdout and returns (1, true).
func RunAskpassHelper(args []string, stdout, stderr io.Writer) (int, bool) {
	return runAskpassHelperWithEnv(args, os.Getenv, stdout, stderr)
}

// UnsetAskpassHelperEnv removes all SSH askpass helper environment variables
// from the current process so normal child processes never inherit them.
func UnsetAskpassHelperEnv() {
	_ = os.Unsetenv(contracts.EnvSshAskpassHelper)
	_ = os.Unsetenv(EnvAskpassEndpoint)
	_ = os.Unsetenv(EnvAskpassToken)
}

func runAskpassHelperWithEnv(args []string, getenv func(string) string, stdout, _ io.Writer) (int, bool) {
	if getenv(contracts.EnvSshAskpassHelper) != "1" {
		return 0, false
	}

	endpoint := getenv(EnvAskpassEndpoint)
	token := getenv(EnvAskpassToken)
	if endpoint == "" || token == "" {
		return 1, true
	}

	prompt := ""
	if len(args) > 0 {
		prompt = args[0]
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dial, err := locallisten.Dialer(endpoint)
	if err != nil {
		return 1, true
	}
	dialCtx, cancelDial := context.WithTimeout(sigCtx, askpassDialTimeout)
	conn, err := dial(dialCtx)
	cancelDial()
	if err != nil {
		return 1, true
	}
	defer func() { _ = conn.Close() }()

	// Close the connection immediately on SIGTERM/SIGINT so blocked reads
	// unblock cleanly.
	stopClose := context.AfterFunc(sigCtx, func() {
		_ = conn.Close()
	})
	defer stopClose()

	reqBytes, err := json.Marshal(askpassRequest{
		Token:            token,
		Prompt:           prompt,
		AskpassPromptEnv: getenv("SSH_ASKPASS_PROMPT"),
	})
	if err != nil {
		return 1, true
	}
	reqBytes = append(reqBytes, '\n')
	_, writeErr := conn.Write(reqBytes)
	clear(reqBytes)
	if writeErr != nil {
		return 1, true
	}

	br := bufio.NewReaderSize(conn, 8192)
	line, err := readLimitedLine(br, maxAskpassLineBytes)
	if err != nil {
		return 1, true
	}
	var resp askpassResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		clear(line)
		return 1, true
	}
	clear(line)

	if !resp.OK {
		return 1, true
	}

	if resp.HoldOpen {
		// Hold the process alive with empty stdout until either OpenSSH sends
		// SIGTERM, the server closes the connection, or the server sends a
		// follow-up cancellation frame.
		followLine, readErr := readLimitedLine(br, maxAskpassLineBytes)
		if readErr == nil && len(followLine) > 0 {
			var followResp askpassResponse
			if json.Unmarshal(followLine, &followResp) == nil && !followResp.OK {
				return 1, true
			}
		}
		return 0, true
	}

	if _, err := io.WriteString(stdout, resp.Secret); err != nil {
		return 1, true
	}
	return 0, true
}
