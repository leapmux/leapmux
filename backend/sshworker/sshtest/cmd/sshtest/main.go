// Command sshtestd runs an in-process OpenSSH-compatible test server for
// Playwright E2E tests and site media capture, printing one JSON readiness line
// on stdout and exposing a loopback HTTP control endpoint for
// POST /rotate-host-key, POST /pacing, POST /disconnect-all,
// GET /auth-attempts, POST /reset-auth-attempts, and POST /auth-config.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/leapmux/leapmux/sshworker/sshtest"
)

type readyPayload struct {
	Addr                 string `json:"addr"`
	ControlURL           string `json:"control_url"`
	HostKeyFingerprint   string `json:"host_key_fingerprint"`
	KeyPath              string `json:"key_path"`
	ClientKeyFingerprint string `json:"client_key_fingerprint,omitempty"`
	RemoteHome           string `json:"remote_home"`
	User                 string `json:"user"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "sshtestd: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		remoteHome       = flag.String("remote-home", "", "directory exported as remote HOME (defaults to temp dir)")
		envFile          = flag.String("env-file", "", "path to JSON map of extra environment variables for remote exec")
		keyOut           = flag.String("key-out", "", "path to write the generated client Ed25519 private key")
		user             = flag.String("user", "testuser", "SSH username")
		password         = flag.String("password", "", "enable SSH password authentication accepting this secret")
		passphrase       = flag.String("passphrase", "", "encrypt the generated client Ed25519 private key with this passphrase")
		kbdIntFile       = flag.String("kbdint-file", "", "path to JSON array of keyboard-interactive steps")
		kbdIntJSON       = flag.String("kbdint-json", "", "inline JSON array of keyboard-interactive steps")
		banner           = flag.String("banner", "", "optional SSH pre-auth banner text")
		disablePublicKey = flag.Bool("disable-public-key", false, "disable public-key authentication")
	)
	flag.Parse()

	extraEnv := make(map[string]string)
	if *envFile != "" {
		raw, err := os.ReadFile(*envFile)
		if err != nil {
			return fmt.Errorf("read --env-file: %w", err)
		}
		if err := json.Unmarshal(raw, &extraEnv); err != nil {
			return fmt.Errorf("parse --env-file JSON: %w", err)
		}
	}

	var kbdSteps []sshtest.KbdIntStep
	if *kbdIntFile != "" {
		raw, err := os.ReadFile(*kbdIntFile)
		if err != nil {
			return fmt.Errorf("read --kbdint-file: %w", err)
		}
		if err := json.Unmarshal(raw, &kbdSteps); err != nil {
			return fmt.Errorf("parse --kbdint-file JSON: %w", err)
		}
	} else if *kbdIntJSON != "" {
		if err := json.Unmarshal([]byte(*kbdIntJSON), &kbdSteps); err != nil {
			return fmt.Errorf("parse --kbdint-json: %w", err)
		}
	}

	srv, err := sshtest.New(sshtest.Options{
		RemoteHome:               *remoteHome,
		ExtraEnv:                 extraEnv,
		User:                     *user,
		Password:                 *password,
		PassphraseEncryptedKey:   *passphrase,
		KeyboardInteractiveSteps: kbdSteps,
		Banner:                   *banner,
		DisablePublicKey:         *disablePublicKey,
	})
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()

	keyPath := *keyOut
	var keyTempDir string
	if keyPath == "" {
		keyTempDir, err = os.MkdirTemp("", "leapmux-sshtestd-key-*")
		if err != nil {
			return fmt.Errorf("create key temp dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(keyTempDir) }()
		keyPath = filepath.Join(keyTempDir, "id_ed25519")
	} else {
		if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
			return fmt.Errorf("create key parent dir: %w", err)
		}
	}
	if err := os.WriteFile(keyPath, srv.ClientKeyPEM(), 0o600); err != nil {
		return fmt.Errorf("write client private key: %w", err)
	}

	ctrlLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen control endpoint: %w", err)
	}
	controlMux := newControlMux(srv)
	ctrlSrv := &http.Server{
		Handler:           controlMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if serveErr := ctrlSrv.Serve(ctrlLn); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "sshtestd control server error: %v\n", serveErr)
		}
	}()

	var clientKeyFP string
	if pub := srv.ClientPublicKey(); pub != nil {
		clientKeyFP = ssh.FingerprintSHA256(pub)
	}
	ready := readyPayload{
		Addr:                 srv.Addr(),
		ControlURL:           "http://" + ctrlLn.Addr().String(),
		HostKeyFingerprint:   srv.HostKeyFingerprint(),
		KeyPath:              keyPath,
		ClientKeyFingerprint: clientKeyFP,
		RemoteHome:           srv.RemoteHome(),
		User:                 srv.User(),
	}
	line, err := json.Marshal(ready)
	if err != nil {
		return fmt.Errorf("marshal ready payload: %w", err)
	}
	if _, err := fmt.Fprintln(os.Stdout, string(line)); err != nil {
		return fmt.Errorf("write ready payload: %w", err)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ctrlSrv.Shutdown(shutCtx)
	return nil
}

func newControlMux(srv *sshtest.Server) *http.ServeMux {
	controlMux := http.NewServeMux()
	controlMux.HandleFunc("POST /rotate-host-key", func(w http.ResponseWriter, _ *http.Request) {
		fp, rotErr := srv.RotateHostKey()
		if rotErr != nil {
			http.Error(w, rotErr.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"host_key_fingerprint": fp,
		})
	})
	controlMux.HandleFunc("POST /pacing", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			HandshakeDelayMs int64 `json:"handshake_delay_ms"`
			ExecDelayMs      int64 `json:"exec_delay_ms"`
		}
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil {
			http.Error(w, fmt.Sprintf("invalid pacing JSON: %v", decErr), http.StatusBadRequest)
			return
		}
		if req.HandshakeDelayMs < 0 || req.ExecDelayMs < 0 {
			http.Error(w, "pacing delays must be non-negative", http.StatusBadRequest)
			return
		}
		srv.SetPacing(sshtest.Pacing{
			HandshakeDelay: time.Duration(req.HandshakeDelayMs) * time.Millisecond,
			ExecDelay:      time.Duration(req.ExecDelayMs) * time.Millisecond,
		})
		applied := srv.Pacing()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int64{
			"handshake_delay_ms": applied.HandshakeDelay.Milliseconds(),
			"exec_delay_ms":      applied.ExecDelay.Milliseconds(),
		})
	})
	controlMux.HandleFunc("POST /disconnect-all", func(w http.ResponseWriter, _ *http.Request) {
		srv.DisconnectAll()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	controlMux.HandleFunc("GET /auth-attempts", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int32{
			"auth_attempts": srv.AuthAttempts(),
		})
	})
	controlMux.HandleFunc("POST /reset-auth-attempts", func(w http.ResponseWriter, _ *http.Request) {
		srv.ResetAuthAttempts()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int32{
			"auth_attempts": srv.AuthAttempts(),
		})
	})
	controlMux.HandleFunc("POST /auth-config", func(w http.ResponseWriter, r *http.Request) {
		var req sshtest.AuthConfig
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil {
			http.Error(w, fmt.Sprintf("invalid auth-config JSON: %v", decErr), http.StatusBadRequest)
			return
		}
		srv.SetAuthConfig(req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(srv.AuthConfig())
	})
	return controlMux
}
