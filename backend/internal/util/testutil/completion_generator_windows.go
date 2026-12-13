//go:build windows

package testutil

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

const completionGeneratorTrailerMagic = "LMXCOMP_TRLR_V1\x00"

const completionGeneratorStubSource = `package main

import (
	"bytes"
	"encoding/binary"
	"os"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		os.Exit(3)
	}
	magic := []byte("LMXCOMP_TRLR_V1\x00")
	const footerSize = 8 + 16
	if len(data) < footerSize || !bytes.HasSuffix(data, magic) {
		os.Exit(4)
	}
	lengthOffset := len(data) - footerSize
	payloadLen := binary.BigEndian.Uint64(data[lengthOffset : lengthOffset+8])
	if payloadLen > uint64(lengthOffset) {
		os.Exit(5)
	}
	payload := data[lengthOffset-int(payloadLen) : lengthOffset]
	if _, err := os.Stdout.Write(payload); err != nil {
		os.Exit(6)
	}
	if _, err := os.Stdout.Write([]byte{'\n'}); err != nil {
		os.Exit(7)
	}
}
`

var (
	completionGeneratorStubOnce  sync.Once
	completionGeneratorStubBytes []byte
	completionGeneratorStubErr   error
)

// completionGeneratorStub compiles a minimal PE executable once per test binary
// that prints the length-prefixed payload appended as an overlay trailer.
// Using a real PE overlay keeps the fixture executable under runGenerator's
// stripped environment without needing cmd.exe or sidecar files.
func completionGeneratorStub() ([]byte, error) {
	completionGeneratorStubOnce.Do(func() {
		dir, err := os.MkdirTemp("", "leapmux-completion-gen-*")
		if err != nil {
			completionGeneratorStubErr = fmt.Errorf("create temp dir for completion generator stub: %w", err)
			return
		}
		defer func() { _ = os.RemoveAll(dir) }()

		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module completiongen\n"), 0o600); err != nil {
			completionGeneratorStubErr = fmt.Errorf("write go.mod for completion generator stub: %w", err)
			return
		}
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(completionGeneratorStubSource), 0o600); err != nil {
			completionGeneratorStubErr = fmt.Errorf("write main.go for completion generator stub: %w", err)
			return
		}

		outPath := filepath.Join(dir, "gen.exe")
		cmd := exec.Command("go", "build", "-o", outPath, ".")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if output, err := cmd.CombinedOutput(); err != nil {
			completionGeneratorStubErr = fmt.Errorf("build completion generator stub: %w: %s", err, strings.TrimSpace(string(output)))
			return
		}
		data, err := os.ReadFile(outPath)
		if err != nil {
			completionGeneratorStubErr = fmt.Errorf("read completion generator stub: %w", err)
			return
		}
		completionGeneratorStubBytes = data
	})
	return completionGeneratorStubBytes, completionGeneratorStubErr
}

func writeCompletionGeneratorPayload(t testing.TB, path string, payload []byte) {
	t.Helper()
	require.True(t, strings.EqualFold(filepath.Ext(path), ".exe"), "Windows completion generator path %q must end with .exe", path)
	stub, err := completionGeneratorStub()
	require.NoError(t, err)

	buf := make([]byte, 0, len(stub)+len(payload)+8+len(completionGeneratorTrailerMagic))
	buf = append(buf, stub...)
	buf = append(buf, payload...)
	buf = binary.BigEndian.AppendUint64(buf, uint64(len(payload)))
	buf = append(buf, completionGeneratorTrailerMagic...)
	WriteExecutable(t, path, string(buf))
}
