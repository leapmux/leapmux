package developertools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/util/atomicfile"
)

func managedShellDir(a Account, getenv func(string) string) string {
	if runtime.GOOS == "windows" {
		return joinUnder(a.LocalData, "LeapMux", "shell")
	}
	_, data := configDirectories(a, getenv)
	return joinUnder(data, "leapmux", "shell")
}

func shellNoteID(shell pb.SetupShell, profilePath string) string {
	sum := sha256.Sum256([]byte(canonicalProfileKey(profilePath)))
	return fmt.Sprintf("shell:%s:%s", shellNames[shell], hex.EncodeToString(sum[:6]))
}

func initScriptPath(a Account, getenv func(string) string, shell pb.SetupShell) string {
	base := managedShellDir(a, getenv)
	switch shell {
	case pb.SetupShell_SETUP_SHELL_ZSH:
		return filepath.Join(base, "init.zsh")
	case pb.SetupShell_SETUP_SHELL_BASH:
		return filepath.Join(base, "init.bash")
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		return filepath.Join(base, "init.nu")
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		return filepath.Join(base, "init.ps1")
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		config, _ := configDirectories(a, getenv)
		return joinUnder(config, "elvish", "lib", "leapmux.elv")
	default:
		return ""
	}
}

func includeLineFor(shell pb.SetupShell, initPath string) string {
	switch shell {
	case pb.SetupShell_SETUP_SHELL_ZSH, pb.SetupShell_SETUP_SHELL_BASH:
		return "[ -f " + quoteSh(initPath) + " ] && . " + quoteSh(initPath)
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		return "use leapmux"
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		return "source " + quoteNuPath(initPath)
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		return "if (Test-Path " + quotePowerShell(initPath) + ") { . " + quotePowerShell(initPath) + " }"
	default:
		return ""
	}
}

func renderShellInit(shell pb.SetupShell, binDir, completionsDir string, script []byte) []byte {
	var b strings.Builder
	b.WriteString("# Managed by LeapMux. Do not edit; updated automatically.\n")
	switch shell {
	case pb.SetupShell_SETUP_SHELL_ZSH:
		b.WriteString("case \":$PATH:\" in\n")
		b.WriteString("  *:" + quoteSh(binDir) + ":*) ;;\n")
		b.WriteString("  *) path=(" + quoteSh(binDir) + " $path) ;;\n")
		b.WriteString("esac\n")
		if len(script) > 0 {
			compFile := filepath.Join(completionsDir, "_leapmux")
			b.WriteString("if (( $+functions[compdef] )); then\n")
			b.WriteString("  source " + quoteSh(compFile) + "\n")
			b.WriteString("  compdef _leapmux leapmux lmx\n")
			b.WriteString("else\n")
			b.WriteString("  fpath=(" + quoteSh(completionsDir) + " $fpath)\n")
			b.WriteString("  autoload -Uz compinit && compinit\n")
			b.WriteString("fi\n")
		}
	case pb.SetupShell_SETUP_SHELL_BASH:
		b.WriteString("case \":$PATH:\" in\n")
		b.WriteString("  *:" + quoteSh(binDir) + ":*) ;;\n")
		b.WriteString("  *) export PATH=" + quoteSh(binDir) + ":\"$PATH\" ;;\n")
		b.WriteString("esac\n")
		if len(script) > 0 {
			compFile := filepath.Join(completionsDir, "leapmux.bash")
			b.WriteString("if [ -n \"${BASH_VERSION-}\" ] && [ -f " + quoteSh(compFile) + " ]; then\n")
			b.WriteString("  . " + quoteSh(compFile) + "\n")
			b.WriteString("fi\n")
		}
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		qBin := quoteNuPath(binDir)
		b.WriteString("if not (" + qBin + " in $env.PATH) {\n")
		b.WriteString("  $env.PATH = ($env.PATH | prepend " + qBin + ")\n")
		b.WriteString("}\n")
		if len(script) > 0 {
			b.Write(script)
			if !strings.HasSuffix(string(script), "\n") {
				b.WriteByte('\n')
			}
		}
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		qBin := quoteElvish(binDir)
		b.WriteString("if (not (has-value $paths " + qBin + ")) {\n")
		b.WriteString("  set paths = [" + qBin + " $@paths]\n")
		b.WriteString("}\n")
		if len(script) > 0 {
			b.Write(script)
			if !strings.HasSuffix(string(script), "\n") {
				b.WriteByte('\n')
			}
		}
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		b.WriteString("$leapmuxBin = " + quotePowerShell(binDir) + "\n")
		b.WriteString("if (($env:PATH -split [IO.Path]::PathSeparator) -notcontains $leapmuxBin) {\n")
		b.WriteString("  $env:PATH = \"$leapmuxBin$([IO.Path]::PathSeparator)$env:PATH\"\n")
		b.WriteString("}\n")
		if len(script) > 0 {
			b.Write(script)
			if !strings.HasSuffix(string(script), "\n") {
				b.WriteByte('\n')
			}
		}
	case pb.SetupShell_SETUP_SHELL_UNSPECIFIED, pb.SetupShell_SETUP_SHELL_FISH:
		// Fish uses drop-in files in completions/ and conf.d/ instead of init.*.
	}
	return []byte(b.String())
}

func renderFishConfD(binDir string) []byte {
	return []byte("# Managed by LeapMux. Do not edit; updated automatically.\nfish_add_path --prepend " + quoteSh(binDir) + "\n")
}

func nonEmptyRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

type shellInspection struct {
	shells          []*pb.SetupShellStatus
	notes           []*pb.SetupNote
	resolvableNotes map[string]shellTarget
	configuredCount int
}

func (h *Host) inspectShells(a Account, state AccountState, inv shelldiscovery.Inventory) shellInspection {
	targets := resolveDetectedShellTargets(a, h.cfg.Getenv, inv)
	out := shellInspection{
		resolvableNotes: make(map[string]shellTarget),
	}
	config, _ := configDirectories(a, h.cfg.Getenv)

	for _, target := range targets {
		if target.shell == pb.SetupShell_SETUP_SHELL_FISH {
			compDir := joinUnder(config, "fish", "completions")
			configured := nonEmptyRegularFile(filepath.Join(compDir, "leapmux.fish")) &&
				nonEmptyRegularFile(filepath.Join(compDir, "lmx.fish"))
			if configured {
				out.configuredCount++
			}
			out.shells = append(out.shells, &pb.SetupShellStatus{
				Shell:       target.shell,
				ProfilePath: compDir,
				Configured:  configured,
				LineManaged: false,
				Label:       target.label,
			})
			continue
		}

		initPath := initScriptPath(a, h.cfg.Getenv, target.shell)
		includeLine := includeLineFor(target.shell, initPath)
		initPresent := nonEmptyRegularFile(initPath)
		key := canonicalProfileKey(target.profilePath)
		rec, hasRec := state.Shells[key]

		raw, exists, readErr := readProfileNoFollow(target.profilePath)
		status := &pb.SetupShellStatus{
			Shell:       target.shell,
			ProfilePath: target.profilePath,
			IncludeLine: includeLine,
			Label:       target.label,
		}

		if readErr != nil {
			// Symlink or unreadable profile file: never write automatically.
			if state.TerminalEnabled {
				out.notes = append(out.notes, &pb.SetupNote{
					Id:         "manual:" + shellNoteID(target.shell, target.profilePath),
					Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
					Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL,
					Title:      fmt.Sprintf("%s startup file requires manual edit", target.label),
					Message:    fmt.Sprintf("Could not update %s automatically (%v). Add this line yourself:", target.profilePath, readErr),
					Path:       target.profilePath,
					ManualLine: includeLine,
					Shell:      target.shell,
					CanResolve: false,
				})
			}
			out.shells = append(out.shells, status)
			continue
		}

		hasLine := false
		if exists {
			var parseErr error
			hasLine, parseErr = profileHasIncludeLine(raw, includeLine)
			if parseErr != nil {
				if state.TerminalEnabled {
					out.notes = append(out.notes, &pb.SetupNote{
						Id:         "manual:" + shellNoteID(target.shell, target.profilePath),
						Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
						Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL,
						Title:      fmt.Sprintf("%s startup file requires manual edit", target.label),
						Message:    fmt.Sprintf("Could not decode %s (%v). Add this line yourself:", target.profilePath, parseErr),
						Path:       target.profilePath,
						ManualLine: includeLine,
						Shell:      target.shell,
						CanResolve: false,
					})
				}
				out.shells = append(out.shells, status)
				continue
			}
		}

		if hasLine {
			status.LineManaged = true
			status.Configured = initPresent
			if status.Configured {
				out.configuredCount++
			}
		} else if state.TerminalEnabled {
			if hasRec && rec.LineAdded {
				noteID := shellNoteID(target.shell, target.profilePath)
				out.resolvableNotes[noteID] = target
				out.notes = append(out.notes, &pb.SetupNote{
					Id:         noteID,
					Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
					Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED,
					Title:      fmt.Sprintf("%s startup line was removed", target.label),
					Message:    fmt.Sprintf("You removed LeapMux from %s, so LeapMux leaves it out.", target.profilePath),
					Path:       target.profilePath,
					ManualLine: includeLine,
					Shell:      target.shell,
					CanResolve: true,
				})
			} else if _, writable, wErr := checkProfileWritable(target.profilePath); wErr != nil || !writable {
				out.notes = append(out.notes, &pb.SetupNote{
					Id:         "manual:" + shellNoteID(target.shell, target.profilePath),
					Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
					Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL,
					Title:      fmt.Sprintf("%s startup file is read-only", target.label),
					Message:    fmt.Sprintf("LeapMux cannot write %s. Add this line yourself:", target.profilePath),
					Path:       target.profilePath,
					ManualLine: includeLine,
					Shell:      target.shell,
					CanResolve: false,
				})
			}
		}
		out.shells = append(out.shells, status)
	}
	return out
}

func (h *Host) syncShellCompletions(
	ctx context.Context,
	a Account,
	state *AccountState,
	sp accountSearchPath,
	inv shelldiscovery.Inventory,
	resolveIDs map[string]bool,
	dryRun bool,
	allowDotfileEdit bool,
	now time.Time,
) ([]*pb.SetupPlannedChange, []string, error) {
	targets := resolveDetectedShellTargets(a, h.cfg.Getenv, inv)
	if len(targets) == 0 {
		return nil, nil, nil
	}

	binDir := userCommandDir(a)
	binOnPath := sp.containsDir(binDir)
	managedDir := managedShellDir(a, h.cfg.Getenv)
	completionsDir := filepath.Join(managedDir, "completions")
	config, _ := configDirectories(a, h.cfg.Getenv)

	// Generate each shell family's completion script once per run.
	scripts := make(map[pb.SetupShell][]byte)
	var warnings []string
	var changes []*pb.SetupPlannedChange

	if h.cfg.Generator != "" {
		for _, target := range targets {
			if _, ok := scripts[target.shell]; ok {
				continue
			}
			script, err := completionScript(ctx, h.cfg.Generator, target.shell)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("could not generate %s completion: %v", target.label, err))
				scripts[target.shell] = nil
				continue
			}
			scripts[target.shell] = script
		}
	}

	writtenInit := make(map[pb.SetupShell]bool)
	for _, target := range targets {
		script := scripts[target.shell]
		if target.shell == pb.SetupShell_SETUP_SHELL_FISH {
			if len(script) > 0 {
				compDir := joinUnder(config, "fish", "completions")
				paths := make([]string, 0, 3)
				if !dryRun {
					if err := os.MkdirAll(compDir, 0o755); err != nil {
						return changes, warnings, fmt.Errorf("create fish completions directory: %w", err)
					}
					for _, name := range completionFileNames(pb.SetupShell_SETUP_SHELL_FISH) {
						p := filepath.Join(compDir, name)
						if err := atomicfile.WriteFile(p, completionFileContent(name, script), 0o644); err != nil {
							return changes, warnings, fmt.Errorf("write %s: %w", p, err)
						}
						paths = append(paths, p)
					}
				} else {
					for _, name := range completionFileNames(pb.SetupShell_SETUP_SHELL_FISH) {
						paths = append(paths, filepath.Join(compDir, name))
					}
				}
				confDPath := joinUnder(config, "fish", "conf.d", "leapmux.fish")
				if !binOnPath {
					if !dryRun {
						if err := os.MkdirAll(filepath.Dir(confDPath), 0o755); err != nil {
							return changes, warnings, fmt.Errorf("create fish conf.d directory: %w", err)
						}
						if err := atomicfile.WriteFile(confDPath, renderFishConfD(binDir), 0o644); err != nil {
							return changes, warnings, fmt.Errorf("write %s: %w", confDPath, err)
						}
					}
					paths = append(paths, confDPath)
				} else if !dryRun {
					_ = os.Remove(confDPath)
				}
				changes = append(changes, &pb.SetupPlannedChange{
					Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
					Summary:    "Install fish completions",
					Paths:      paths,
				})
			}
			continue
		}

		// Write managed init + completion scripts once per shell family.
		initPath := initScriptPath(a, h.cfg.Getenv, target.shell)
		if !writtenInit[target.shell] {
			writtenInit[target.shell] = true
			initContent := renderShellInit(target.shell, binDir, completionsDir, script)
			existingInit, initExists, readInitErr := readProfileNoFollow(initPath)
			initNeedsWrite := readInitErr != nil || !initExists || !bytes.Equal(existingInit, initContent)
			if !dryRun {
				if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
					return changes, warnings, fmt.Errorf("create shell init directory: %w", err)
				}
				if len(script) > 0 && (target.shell == pb.SetupShell_SETUP_SHELL_ZSH || target.shell == pb.SetupShell_SETUP_SHELL_BASH) {
					if err := os.MkdirAll(completionsDir, 0o755); err != nil {
						return changes, warnings, fmt.Errorf("create completions directory: %w", err)
					}
					for _, name := range completionFileNames(target.shell) {
						compPath := filepath.Join(completionsDir, name)
						if err := atomicfile.WriteFile(compPath, script, 0o644); err != nil {
							return changes, warnings, fmt.Errorf("write completion %s: %w", compPath, err)
						}
					}
				}
				if initNeedsWrite {
					if err := atomicfile.WriteFile(initPath, initContent, 0o644); err != nil {
						return changes, warnings, fmt.Errorf("write %s: %w", initPath, err)
					}
				}
			}
			if initNeedsWrite {
				changes = append(changes, &pb.SetupPlannedChange{
					Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
					Summary:    fmt.Sprintf("Write %s shell init script", shellNames[target.shell]),
					Paths:      []string{initPath},
				})
			}
		}

		includeLine := includeLineFor(target.shell, initPath)
		key := canonicalProfileKey(target.profilePath)
		if state.Shells == nil {
			state.Shells = make(map[string]ShellRecord)
		}
		rec, hasRec := state.Shells[key]
		raw, exists, readErr := readProfileNoFollow(target.profilePath)
		if readErr != nil {
			// Symlink or unreadable rc file: leave untouched; inspectShells emits PROFILE_MANUAL.
			continue
		}
		hasLine := false
		if exists {
			var parseErr error
			hasLine, parseErr = profileHasIncludeLine(raw, includeLine)
			if parseErr != nil {
				continue
			}
		}
		if hasLine {
			if !dryRun {
				state.Shells[key] = ShellRecord{
					Shell:       shellNames[target.shell],
					ProfilePath: target.profilePath,
					LineAdded:   true,
					OptedOut:    false,
				}
			}
			continue
		}

		// User deleted a previously added line.
		noteID := shellNoteID(target.shell, target.profilePath)
		if hasRec && rec.LineAdded {
			if !allowDotfileEdit || !resolveIDs[noteID] {
				if !dryRun {
					rec.OptedOut = true
					state.Shells[key] = rec
				}
				continue
			}
		}

		if !allowDotfileEdit {
			continue
		}

		_, writable, wErr := checkProfileWritable(target.profilePath)
		if wErr != nil || !writable {
			// Read-only or unwritable profile: leave untouched; inspectShells emits PROFILE_MANUAL.
			continue
		}

		updated, changed, err := appendProfileInclude(raw, includeLine)
		if err != nil {
			continue
		}
		if !changed {
			continue
		}

		var backupPath string
		if !dryRun {
			if exists {
				backupPath, err = backupFile(a, now, target.profilePath)
				if err != nil {
					return changes, warnings, fmt.Errorf("back up %s: %w", target.profilePath, err)
				}
			}
			wrote, err := writeProfileSafe(target.profilePath, updated)
			if err != nil {
				return changes, warnings, fmt.Errorf("update %s: %w", target.profilePath, err)
			}
			if !wrote {
				continue
			}
			state.Shells[key] = ShellRecord{
				Shell:       shellNames[target.shell],
				ProfilePath: target.profilePath,
				LineAdded:   true,
				OptedOut:    false,
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{
			Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			Summary:    fmt.Sprintf("Add LeapMux line to %s", target.profilePath),
			Paths:      []string{target.profilePath},
			BackupPath: backupPath,
		})
	}
	return changes, warnings, nil
}

func (h *Host) removeShellCompletions(a Account, state *AccountState, inv shelldiscovery.Inventory, dryRun bool) ([]*pb.SetupPlannedChange, error) {
	type profileEntry struct {
		shell       pb.SetupShell
		profilePath string
	}
	seen := make(map[string]bool)
	var entries []profileEntry
	addEntry := func(shell pb.SetupShell, path string) {
		if path == "" || shell == pb.SetupShell_SETUP_SHELL_FISH || shell == pb.SetupShell_SETUP_SHELL_UNSPECIFIED {
			return
		}
		key := shell.String() + "|" + canonicalProfileKey(path)
		if !seen[key] {
			seen[key] = true
			entries = append(entries, profileEntry{shell: shell, profilePath: path})
		}
	}
	for _, rec := range state.Shells {
		addEntry(shellFamily(rec.Shell), rec.ProfilePath)
	}
	for _, target := range resolveDetectedShellTargets(a, h.cfg.Getenv, inv) {
		addEntry(target.shell, target.profilePath)
	}

	nuLineKept := false
	elvishLineKept := false
	var changes []*pb.SetupPlannedChange

	for _, entry := range entries {
		initPath := initScriptPath(a, h.cfg.Getenv, entry.shell)
		includeLine := includeLineFor(entry.shell, initPath)
		raw, exists, readErr := readProfileNoFollow(entry.profilePath)
		if readErr != nil {
			// Symlink or unreadable profile: cannot confirm removal.
			if entry.shell == pb.SetupShell_SETUP_SHELL_NUSHELL {
				nuLineKept = true
			}
			if entry.shell == pb.SetupShell_SETUP_SHELL_ELVISH {
				elvishLineKept = true
			}
			continue
		}
		if !exists {
			continue
		}
		updated, changed, parseErr := removeProfileInclude(raw, includeLine)
		if parseErr != nil {
			if entry.shell == pb.SetupShell_SETUP_SHELL_NUSHELL {
				nuLineKept = true
			}
			if entry.shell == pb.SetupShell_SETUP_SHELL_ELVISH {
				elvishLineKept = true
			}
			continue
		}
		if !changed {
			// If the user edited the line so it still references initPath or leapmux,
			// keep an empty stub for Nushell/Elvish so shell startup never errors.
			if text, _, err := decodeProfile(raw); err == nil {
				if entry.shell == pb.SetupShell_SETUP_SHELL_NUSHELL &&
					(strings.Contains(text, initPath) || strings.Contains(text, quoteNuPath(initPath))) {
					nuLineKept = true
				}
				if entry.shell == pb.SetupShell_SETUP_SHELL_ELVISH && strings.Contains(text, "use leapmux") {
					elvishLineKept = true
				}
			}
			continue
		}
		_, writable, wErr := checkProfileWritable(entry.profilePath)
		if wErr != nil || !writable {
			if entry.shell == pb.SetupShell_SETUP_SHELL_NUSHELL {
				nuLineKept = true
			}
			if entry.shell == pb.SetupShell_SETUP_SHELL_ELVISH {
				elvishLineKept = true
			}
			continue
		}
		if !dryRun {
			wrote, err := writeProfileSafe(entry.profilePath, updated)
			if err != nil {
				return changes, fmt.Errorf("remove LeapMux line from %s: %w", entry.profilePath, err)
			}
			if !wrote {
				if entry.shell == pb.SetupShell_SETUP_SHELL_NUSHELL {
					nuLineKept = true
				}
				if entry.shell == pb.SetupShell_SETUP_SHELL_ELVISH {
					elvishLineKept = true
				}
				continue
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{
			Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			Summary:    fmt.Sprintf("Remove LeapMux line from %s", entry.profilePath),
			Paths:      []string{entry.profilePath},
		})
	}

	// Clean up fish drop-ins.
	config, _ := configDirectories(a, h.cfg.Getenv)
	fishFiles := []string{
		joinUnder(config, "fish", "completions", "leapmux.fish"),
		joinUnder(config, "fish", "completions", "lmx.fish"),
		joinUnder(config, "fish", "conf.d", "leapmux.fish"),
	}
	for _, p := range fishFiles {
		if p == "" {
			continue
		}
		if _, err := os.Lstat(p); err == nil {
			if !dryRun {
				_ = os.Remove(p)
			}
			changes = append(changes, &pb.SetupPlannedChange{
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Summary:    fmt.Sprintf("Remove %s", p),
				Paths:      []string{p},
			})
		}
	}

	// Clean up Elvish drop-in module: truncate to empty stub if rc.elv line wasn't confirmed removed.
	elvishLib := initScriptPath(a, h.cfg.Getenv, pb.SetupShell_SETUP_SHELL_ELVISH)
	if elvishLib != "" {
		if _, err := os.Lstat(elvishLib); err == nil {
			if !dryRun {
				if elvishLineKept {
					_ = atomicfile.WriteFile(elvishLib, []byte(""), 0o644)
				} else {
					_ = os.Remove(elvishLib)
				}
			}
			changes = append(changes, &pb.SetupPlannedChange{
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Summary:    fmt.Sprintf("Clean up %s", elvishLib),
				Paths:      []string{elvishLib},
			})
		}
	}

	// Clean up managedShellDir scripts; truncate init.nu to empty stub if config.nu line wasn't confirmed removed.
	managedDir := managedShellDir(a, h.cfg.Getenv)
	if !dryRun && managedDir != "" {
		_ = os.RemoveAll(filepath.Join(managedDir, "completions"))
		for _, name := range []string{"init.zsh", "init.bash", "init.ps1"} {
			_ = os.Remove(filepath.Join(managedDir, name))
		}
		nuInit := filepath.Join(managedDir, "init.nu")
		if _, err := os.Lstat(nuInit); err == nil {
			if nuLineKept {
				_ = atomicfile.WriteFile(nuInit, []byte(""), 0o644)
			} else {
				_ = os.Remove(nuInit)
			}
		}
		// Remove managedShellDir only if it is now empty (keeps stub init.nu intact).
		_ = os.Remove(managedDir)
		state.Shells = nil
	}
	return changes, nil
}
