package devtools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/useronly"
)

const accountStateFileName = "state.json"

// ManagedCLIEntry records one LeapMux-managed CLI binary or symlink so turn-off
// removes only entries still owned by LeapMux.
type ManagedCLIEntry struct {
	Path       string `json:"path"`
	LinkTarget string `json:"link_target"`
	SHA256     string `json:"sha256"`
	ObjectID   string `json:"object_id,omitempty"`
	Retired    bool   `json:"retired,omitempty"`
}

// ShellRecord tracks that LeapMux added its one-line guarded include to a
// specific shell profile so later deletion is recognized as an opt-out.
type ShellRecord struct {
	Shell       string `json:"shell"`
	ProfilePath string `json:"profile_path"`
	LineAdded   bool   `json:"line_added"`
}

// AccountState is the single account-scoped state file at <stateRoot>/state.json
// shared by Developer Tools, Worker startup refresh, and leapmux skill.
type AccountState struct {
	TerminalEnabled   bool                   `json:"terminal_enabled"`
	AgentsEnabled     bool                   `json:"agents_enabled"`
	AllBundledSkills  bool                   `json:"all_bundled_skills,omitempty"`
	EnabledSkills     []string               `json:"enabled_skills"`
	SkillTargets      *[]string              `json:"skill_targets,omitempty"`
	SuggestionClaimed bool                   `json:"suggestion_claimed"`
	LastVersion       string                 `json:"last_version"`
	ManagedCLIPaths   []ManagedCLIEntry      `json:"managed_cli_paths,omitempty"`
	Shells            map[string]ShellRecord `json:"shells,omitempty"`
}

func stateFilePath(a Account) string {
	return filepath.Join(a.stateRoot(), accountStateFileName)
}

func readAccountState(account Account) (AccountState, error) {
	if !checkAccount(account) {
		return AccountState{}, errInvalidAccount
	}
	root := account.stateRoot()
	if _, err := os.Lstat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AccountState{}, nil
		}
		return AccountState{}, fmt.Errorf("inspect developer tools state directory: %w", err)
	}
	if err := useronly.VerifyDirectory(root); err != nil {
		return AccountState{}, fmt.Errorf("verify developer tools state directory: %w", err)
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AccountState{}, nil
		}
		return AccountState{}, fmt.Errorf("open developer tools state directory: %w", err)
	}
	defer func() { _ = rootDir.Close() }()

	file, err := setupfs.OpenRegular(rootDir, accountStateFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AccountState{}, nil
		}
		return AccountState{}, fmt.Errorf("read developer tools settings: %w", err)
	}
	defer func() { _ = file.Close() }()

	if err := useronly.VerifyOpen(file); err != nil {
		return AccountState{}, fmt.Errorf("verify developer tools settings: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(file, contracts.MaxMessageSize+1))
	if err != nil {
		return AccountState{}, fmt.Errorf("read developer tools settings: %w", err)
	}
	if len(raw) > contracts.MaxMessageSize {
		return AccountState{}, errors.New("read developer tools settings: file exceeds size limit")
	}
	var parsed *AccountState
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return AccountState{}, fmt.Errorf("parse developer tools settings: %w", err)
	}
	if parsed == nil {
		return AccountState{}, errors.New("parse developer tools settings: unexpected null")
	}
	if parsed.SkillTargets != nil {
		if _, err := skills.NormalizeTargets(*parsed.SkillTargets); err != nil {
			return AccountState{}, fmt.Errorf("parse developer tools settings: %w", err)
		}
	}
	return *parsed, nil
}

func saveAccountState(account Account, st AccountState) error {
	if !checkAccount(account) {
		return errInvalidAccount
	}
	root := account.stateRoot()
	if err := validateDestinationPath(account, root); err != nil {
		return err
	}
	if err := ensurePrivateDir(root); err != nil {
		return fmt.Errorf("prepare developer tools state directory: %w", err)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode developer tools settings: %w", err)
	}
	raw = append(raw, '\n')
	if len(raw) > contracts.MaxMessageSize {
		return errors.New("developer tools settings exceed size limit")
	}
	return atomicfile.WriteFileDurable(stateFilePath(account), raw, 0o600)
}

func normalizedSkillTargets(rawTargets []string) []skills.Target {
	targets := make([]skills.Target, 0, len(rawTargets))
	for _, raw := range rawTargets {
		if norm, err := skills.NormalizeTarget(raw); err == nil && !slices.Contains(targets, norm) {
			targets = append(targets, norm)
		}
	}
	return targets
}

func (st AccountState) toWorkerState() skills.WorkerState {
	var enabled []string
	if st.AllBundledSkills {
		enabled = skills.Names()
	} else {
		enabled = make([]string, 0, len(st.EnabledSkills))
		for _, name := range st.EnabledSkills {
			if s, ok := skills.Lookup(name); ok && !slices.Contains(enabled, s.Name) {
				enabled = append(enabled, s.Name)
			}
		}
	}
	var targets []skills.Target
	if st.SkillTargets == nil {
		targets = []skills.Target{skills.TargetAgents}
	} else {
		targets = normalizedSkillTargets(*st.SkillTargets)
	}
	return skills.WorkerState{
		AutoSync: st.AgentsEnabled,
		Enabled:  enabled,
		Targets:  targets,
	}
}

func (st *AccountState) applyWorkerState(ws skills.WorkerState, upd skills.WorkerStateUpdate) {
	st.AgentsEnabled = ws.AutoSync
	switch {
	case upd.AddAllSkills:
		st.AllBundledSkills = true
	case upd.UpdateEnabledSkills || upd.RemoveAllSkills || len(upd.RemoveSkills) > 0:
		st.AllBundledSkills = false
	}
	if st.AllBundledSkills {
		st.EnabledSkills = nil
	} else {
		st.EnabledSkills = slices.Clone(ws.Enabled)
	}
	if ws.Targets != nil {
		targets := make([]string, len(ws.Targets))
		for i, t := range ws.Targets {
			targets[i] = string(t)
		}
		st.SkillTargets = &targets
	}
}
