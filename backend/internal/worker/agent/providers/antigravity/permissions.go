package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type autoPermissionSettings struct {
	Allow []string `json:"allow"`
	Ask   []string `json:"ask"`
	Deny  []string `json:"deny"`
}

func (a *Agent) serverSettings(ctx context.Context) (string, bool, error) {
	var reply struct {
		Config struct {
			SandboxAvailable bool   `json:"sandboxAvailable"`
			AppDataDir       string `json:"appDataDir"`
		} `json:"config"`
	}
	if err := a.rpc.do(ctx, "GetServerConfiguration", map[string]any{}, &reply); err != nil {
		return "", false, fmt.Errorf("read the Antigravity server configuration: %w", err)
	}
	path, err := resolveAutoSettingsPath(a.homeDir, reply.Config.AppDataDir)
	return path, reply.Config.SandboxAvailable, err
}

func nativeSwarmPath(path string) string {
	return filepath.Join(filepath.Dir(path), "builtin", "skills", "native_swarm", "SKILL.md")
}

func (a *Agent) discoverCapabilities(ctx context.Context) autoCapability {
	path, sandbox, err := a.serverSettings(ctx)
	if err != nil {
		return autoCapability{err: err}
	}
	result := autoCapability{swarmPath: nativeSwarmPath(path)}
	if !sandbox {
		result.err = fmt.Errorf("%w: the Antigravity language server reports no terminal sandbox", agent.ErrPermissionPresetUnavailable)
	} else if err := a.confirmAccountAutoMode(ctx); err != nil {
		result.err = err
	} else {
		result.path = path
	}
	return result
}

// GetServerConfiguration reports appDataDir either as a directory name beneath
// ~/.gemini (such as "antigravity-cli") or as an absolute directory path.
func resolveAutoSettingsPath(homeDir, appDataDir string) (string, error) {
	appDataDir = strings.TrimSpace(appDataDir)
	if appDataDir == "" {
		return "", fmt.Errorf("%w: the Antigravity language server did not report its settings directory", agent.ErrPermissionPresetUnavailable)
	}
	if filepath.IsAbs(appDataDir) {
		return filepath.Join(appDataDir, "settings.json"), nil
	}
	if !filepath.IsAbs(homeDir) {
		return "", fmt.Errorf("%w: the Antigravity home directory is unavailable for settings directory %q", agent.ErrPermissionPresetUnavailable, appDataDir)
	}
	clean := filepath.Clean(appDataDir)
	if !filepath.IsLocal(appDataDir) || clean == "." {
		return "", fmt.Errorf("%w: the Antigravity language server reported an invalid settings directory %q", agent.ErrPermissionPresetUnavailable, appDataDir)
	}
	return filepath.Join(homeDir, ".gemini", clean, "settings.json"), nil
}

// The language server reports the sandbox, but the ACP mode catalog also
// checks the account's rollout and policy. Probe a separate empty session
// before opening the working cascade. Never attach an ACP stream to a
// working cascade because the two streams would compete for approvals.
func (a *Agent) confirmAccountAutoMode(ctx context.Context) error {
	request, _ := json.Marshal(map[string]any{"cwd": a.workingDir, "mcpServers": []any{}})
	result, err := a.SendRequestContext(ctx, "session/new", request, a.APITimeout())
	if err != nil {
		return fmt.Errorf("check the Antigravity account's modes: %w", err)
	}
	type modeOption struct {
		ID string `json:"id"`
	}
	var reply struct {
		SessionID string `json:"sessionId"`
		Modes     struct {
			AvailableModes []modeOption `json:"availableModes"`
		} `json:"modes"`
	}
	parseErr := json.Unmarshal(result, &reply)
	if reply.SessionID == "" {
		return errors.New("the Antigravity CLI did not identify the permission capability session")
	}
	modeErr := parseErr
	if modeErr == nil {
		autoOffered := slices.ContainsFunc(reply.Modes.AvailableModes, func(mode modeOption) bool {
			return mode.ID == contracts.AntigravityModeAuto
		})
		if autoOffered {
			selection, _ := json.Marshal(map[string]string{"sessionId": reply.SessionID, "modeId": contracts.AntigravityModeAuto})
			_, modeErr = a.SendRequestContext(ctx, "session/set_mode", selection, a.APITimeout())
			if providerkit.HasJSONRPCErrorCode(modeErr, -32602) {
				modeErr = fmt.Errorf("%w: %w", agent.ErrPermissionPresetUnavailable, modeErr)
			}
		} else {
			modeErr = fmt.Errorf("%w: the Antigravity account does not offer Auto", agent.ErrPermissionPresetUnavailable)
		}
	}
	// Finish retiring the empty cascade even if startup was canceled after
	// session/new returned its ID.
	cleanupCtx := context.WithoutCancel(ctx)
	closeRequest, _ := json.Marshal(map[string]string{"sessionId": reply.SessionID})
	_, closeErr := a.SendRequestContext(cleanupCtx, "session/close", closeRequest, a.APITimeout())
	deleteErr := a.rpc.do(cleanupCtx, "DeleteCascadeTrajectory", map[string]string{"cascadeId": reply.SessionID}, nil)
	if cleanupErr := errors.Join(closeErr, deleteErr); cleanupErr != nil {
		return fmt.Errorf("retire the Antigravity permission capability session: %w", cleanupErr)
	}
	return modeErr
}

func readAutoPermissionSettings(path string) (*autoPermissionSettings, error) {
	if path == "" {
		return nil, errors.New("the Antigravity Auto permission settings are unavailable")
	}
	settings := &struct {
		Permissions    autoPermissionSettings `json:"permissions"`
		ToolPermission string                 `json:"toolPermission"`
	}{}
	contents, err := regularfile.Read(path, regularfile.ConfigLimit)
	switch {
	case err == nil:
		if err := json.Unmarshal(contents, &settings); err != nil {
			return nil, fmt.Errorf("read Antigravity permission settings: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read Antigravity permission settings: %w", err)
	}
	if settings == nil {
		return nil, errors.New("the Antigravity settings file must contain a JSON object")
	}
	switch settings.ToolPermission {
	case "", "request-review", "proceed-in-sandbox":
		return &settings.Permissions, nil
	default:
		return nil, fmt.Errorf("the Antigravity tool permission setting %q overrides Auto", settings.ToolPermission)
	}
}
