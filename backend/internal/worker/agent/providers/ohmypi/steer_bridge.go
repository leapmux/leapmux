package ohmypi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

//go:embed steer_identity.mjs
var ompSteerIdentityProgram []byte

type ompSteerBridge = providerkit.SteerIdentityBridge

func writeOMPSteerBridge(directory string, roots ...string) (string, ompSteerBridge, error) {
	paths, err := json.Marshal(map[string]any{"roots": roots, "receipt": filepath.Join(directory, "grants.ready")})
	if err != nil {
		return "", ompSteerBridge{}, err
	}
	program := fmt.Appendf(nil, "const directoryPolicy = %s\n", paths)
	return providerkit.WriteSteerIdentityBridge(directory, "Oh My Pi", append(program, ompSteerIdentityProgram...), true)
}

func (a *Agent) observeOMPSteerCapability(raw []byte) {
	a.observeAvailableCommands(raw)
}
