package devtools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const managedInitHeader = "# Managed by LeapMux. Do not edit; updated automatically.\n"

// managedShellDir is the directory of the shell init scripts, in the LeapMux
// data root of the account.
func managedShellDir(a Account) string {
	return joinUnder(a.DataRoot, "shell")
}

func shellNoteID(shell pb.SetupShell, profilePath string) string {
	sum := sha256.Sum256([]byte(canonicalProfileKey(profilePath)))
	return fmt.Sprintf("shell:%s:%s", shellNames[shell], hex.EncodeToString(sum[:6]))
}

func initScriptPath(a Account, getenv func(string) string, shell pb.SetupShell) string {
	base := managedShellDir(a)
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

var posixDoubleQuoteReplacer = strings.NewReplacer(
	`\`, `\\`,
	`"`, `\"`,
	`$`, `\$`,
	"`", "\\`",
)

// relativeToHome returns initPath relative to home when initPath sits strictly
// inside home and home is not a filesystem root (where "$HOME/..." would expand
// to "//..."). Otherwise it returns false so callers fall back to a quoted
// absolute path.
func relativeToHome(home, initPath string) (string, bool) {
	if !filepath.IsAbs(home) || !filepath.IsAbs(initPath) {
		return "", false
	}
	cleanHome := filepath.Clean(home)
	if filepath.Dir(cleanHome) == cleanHome {
		return "", false
	}
	rel, err := filepath.Rel(cleanHome, filepath.Clean(initPath))
	if err != nil || rel == "" || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func posixPathExpr(home, initPath string) string {
	if rel, ok := relativeToHome(home, initPath); ok {
		return `"$HOME/` + posixDoubleQuoteReplacer.Replace(filepath.ToSlash(rel)) + `"`
	}
	return shellquote.POSIX.Quote(initPath)
}

func powerShellPathExpr(home, initPath string) string {
	if rel, ok := relativeToHome(home, initPath); ok {
		return "(Join-Path $HOME " + shellquote.PowerShell.Quote(rel) + ")"
	}
	return shellquote.PowerShell.Quote(initPath)
}

func includeLineFor(shell pb.SetupShell, home, initPath string) string {
	switch shell {
	case pb.SetupShell_SETUP_SHELL_ZSH, pb.SetupShell_SETUP_SHELL_BASH:
		expr := posixPathExpr(home, initPath)
		return "if [ -f " + expr + " ]; then . " + expr + "; fi"
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		return "use leapmux"
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		return "source " + quoteNuPath(initPath)
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		expr := powerShellPathExpr(home, initPath)
		return "if (Test-Path -LiteralPath " + expr + ") { . " + expr + " }"
	default:
		return ""
	}
}

func appendScript(b *strings.Builder, script []byte) {
	if len(script) == 0 {
		return
	}
	b.Write(script)
	if script[len(script)-1] != '\n' {
		b.WriteByte('\n')
	}
}

func renderShellInit(shell pb.SetupShell, binDir, completionsDir string, script []byte) []byte {
	var b strings.Builder
	b.WriteString(managedInitHeader)
	switch shell {
	case pb.SetupShell_SETUP_SHELL_ZSH:
		qBin := shellquote.POSIX.Quote(binDir)
		b.WriteString("case \":$PATH:\" in\n")
		b.WriteString("  *:" + qBin + ":*) ;;\n")
		b.WriteString("  *) path=(" + qBin + " $path) ;;\n")
		b.WriteString("esac\n")
		if len(script) > 0 {
			qComp := shellquote.POSIX.Quote(filepath.Join(completionsDir, "_leapmux"))
			b.WriteString("if [[ -o interactive && -f " + qComp + " ]]; then\n")
			b.WriteString("  if (( ! $+functions[compdef] )); then\n")
			b.WriteString("    autoload -Uz compinit && compinit -D -i\n")
			b.WriteString("  fi\n")
			b.WriteString("  if (( $+functions[compdef] )); then\n")
			b.WriteString("    source " + qComp + "\n")
			b.WriteString("    compdef _leapmux leapmux lmx\n")
			b.WriteString("  fi\n")
			b.WriteString("fi\n")
		}
	case pb.SetupShell_SETUP_SHELL_BASH:
		qBin := shellquote.POSIX.Quote(binDir)
		b.WriteString("case \":$PATH:\" in\n")
		b.WriteString("  *:" + qBin + ":*) ;;\n")
		b.WriteString("  *) export PATH=" + qBin + ":\"$PATH\" ;;\n")
		b.WriteString("esac\n")
		if len(script) > 0 {
			compFile := filepath.Join(completionsDir, "leapmux.bash")
			qComp := shellquote.POSIX.Quote(compFile)
			b.WriteString("if [ -n \"${BASH_VERSION-}\" ] && [ -f " + qComp + " ]; then\n")
			b.WriteString("  . " + qComp + "\n")
			b.WriteString("fi\n")
		}
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		qBin := quoteNuPath(binDir)
		b.WriteString("if not (" + qBin + " in $env.PATH) {\n")
		b.WriteString("  $env.PATH = ($env.PATH | prepend " + qBin + ")\n")
		b.WriteString("}\n")
		appendScript(&b, script)
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		qBin := shellquote.Elvish.Quote(binDir)
		b.WriteString("if (not (has-value $paths " + qBin + ")) {\n")
		b.WriteString("  set paths = [" + qBin + " $@paths]\n")
		b.WriteString("}\n")
		if len(script) > 0 {
			// Evaluate the completion script dynamically inside try/catch so
			// interactive Elvish registers $edit:completion:arg-completer while
			// non-interactive `elvish -c` (where $edit: is absent) loads cleanly.
			b.WriteString("try {\n")
			b.WriteString("  eval " + shellquote.Elvish.Quote(string(script)) + "\n")
			b.WriteString("} catch { }\n")
		}
	case pb.SetupShell_SETUP_SHELL_POWERSHELL:
		b.WriteString("$leapmuxBin = " + shellquote.PowerShell.Quote(binDir) + "\n")
		b.WriteString("if (($env:PATH -split [IO.Path]::PathSeparator) -notcontains $leapmuxBin) {\n")
		b.WriteString("  $env:PATH = \"$leapmuxBin$([IO.Path]::PathSeparator)$env:PATH\"\n")
		b.WriteString("}\n")
		appendScript(&b, script)
	case pb.SetupShell_SETUP_SHELL_UNSPECIFIED, pb.SetupShell_SETUP_SHELL_FISH:
		// Fish uses drop-in files in completions/ and conf.d/ instead of init.*.
	}
	return []byte(b.String())
}

func renderFishConfD(binDir string) []byte {
	return []byte(managedInitHeader + "fish_add_path --prepend " + shellquote.Fish.Quote(binDir) + "\n")
}

func nonEmptyRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func managedFileNeedsWrite(path string, want []byte) bool {
	existing, exists, err := readProfileNoFollow(path)
	return err != nil || !exists || !bytes.Equal(existing, want)
}

func manualProfileNote(target shellTarget, title, message, includeLine string) *pb.SetupNote {
	return &pb.SetupNote{
		Id:         "manual:" + shellNoteID(target.shell, target.profilePath),
		Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
		Kind:       pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL,
		Title:      title,
		Message:    message,
		Path:       target.profilePath,
		ManualLine: includeLine,
		Shell:      target.shell,
		CanResolve: false,
	}
}

func markLineKept(shell pb.SetupShell, nuKept, elvishKept *bool) {
	if shell == pb.SetupShell_SETUP_SHELL_NUSHELL {
		*nuKept = true
	}
	if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
		*elvishKept = true
	}
}

type shellInspection struct {
	shells          []*pb.SetupShellStatus
	notes           []*pb.SetupNote
	resolvableNotes map[string]shellTarget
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
		includeLine := includeLineFor(target.shell, a.Home, initPath)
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
				out.notes = append(out.notes, manualProfileNote(
					target,
					fmt.Sprintf("%s startup file requires manual edit", target.label),
					fmt.Sprintf("Could not update %s automatically (%v). Add this line yourself:", target.profilePath, readErr),
					includeLine,
				))
			}
			out.shells = append(out.shells, status)
			continue
		}

		hasLine := false
		if exists {
			incState, parseErr := inspectProfileInclude(raw, target.shell, includeLine)
			if parseErr != nil {
				if state.TerminalEnabled {
					out.notes = append(out.notes, manualProfileNote(
						target,
						fmt.Sprintf("%s startup file requires manual edit", target.label),
						fmt.Sprintf("Could not decode %s (%v). Add this line yourself:", target.profilePath, parseErr),
						includeLine,
					))
				}
				out.shells = append(out.shells, status)
				continue
			}
			hasLine = incState.hasManaged
		}

		if hasLine {
			status.LineManaged = true
			status.Configured = initPresent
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
				out.notes = append(out.notes, manualProfileNote(
					target,
					fmt.Sprintf("%s startup file is read-only", target.label),
					fmt.Sprintf("LeapMux cannot write %s. Add this line yourself:", target.profilePath),
					includeLine,
				))
			}
		}
		out.shells = append(out.shells, status)
	}
	return out
}

func (h *Host) cachedCompletionScript(a Account, shell pb.SetupShell, binDir, completionsDir, config string) ([]byte, bool) {
	switch shell {
	case pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH:
		names := completionFileNames(shell)
		if len(names) == 0 {
			return nil, false
		}
		raw, exists, err := readProfileNoFollow(filepath.Join(completionsDir, names[0]))
		if err == nil && exists && len(bytes.TrimSpace(raw)) > 0 {
			return raw, true
		}
		return nil, false
	case pb.SetupShell_SETUP_SHELL_FISH:
		compDir := joinUnder(config, "fish", "completions")
		raw, exists, err := readProfileNoFollow(filepath.Join(compDir, "leapmux.fish"))
		if err == nil && exists && len(bytes.TrimSpace(raw)) > 0 && nonEmptyRegularFile(filepath.Join(compDir, "lmx.fish")) {
			return raw, true
		}
		return nil, false
	case pb.SetupShell_SETUP_SHELL_NUSHELL, pb.SetupShell_SETUP_SHELL_ELVISH, pb.SetupShell_SETUP_SHELL_POWERSHELL:
		initPath := initScriptPath(a, h.cfg.Getenv, shell)
		raw, exists, err := readProfileNoFollow(initPath)
		if err != nil || !exists || !bytes.HasPrefix(raw, []byte(managedInitHeader)) {
			return nil, false
		}
		var expectedBin string
		switch shell {
		case pb.SetupShell_SETUP_SHELL_NUSHELL:
			expectedBin = quoteNuPath(binDir)
		case pb.SetupShell_SETUP_SHELL_ELVISH:
			expectedBin = shellquote.Elvish.Quote(binDir)
		case pb.SetupShell_SETUP_SHELL_POWERSHELL:
			expectedBin = shellquote.PowerShell.Quote(binDir)
		default:
			return nil, false
		}
		if expectedBin != "" && bytes.Contains(raw, []byte(expectedBin)) {
			return nil, true
		}
		return nil, false
	default:
		return nil, false
	}
}

func (h *Host) syncFishShell(a Account, config, binDir string, binOnPath bool, script []byte, dryRun bool) ([]*pb.SetupPlannedChange, error) {
	var changes []*pb.SetupPlannedChange
	var writtenPaths []string

	if len(script) > 0 {
		compDir := joinUnder(config, "fish", "completions")
		if err := validateDestinationPath(a, compDir); err != nil {
			return nil, err
		}
		for _, name := range completionFileNames(pb.SetupShell_SETUP_SHELL_FISH) {
			p := filepath.Join(compDir, name)
			content := completionFileContent(name, script)
			if !managedFileNeedsWrite(p, content) {
				continue
			}
			if !dryRun {
				if err := validateDestinationPath(a, p); err != nil {
					return changes, err
				}
				if err := os.MkdirAll(compDir, 0o755); err != nil {
					return changes, fmt.Errorf("create fish completions directory: %w", err)
				}
				if err := atomicfile.WriteFile(p, content, 0o644); err != nil {
					return changes, fmt.Errorf("write %s: %w", p, err)
				}
			}
			writtenPaths = append(writtenPaths, p)
		}
	}

	confDPath := joinUnder(config, "fish", "conf.d", "leapmux.fish")
	if !binOnPath {
		confContent := renderFishConfD(binDir)
		if managedFileNeedsWrite(confDPath, confContent) {
			if !dryRun {
				if err := validateDestinationPath(a, confDPath); err != nil {
					return changes, err
				}
				if err := os.MkdirAll(filepath.Dir(confDPath), 0o755); err != nil {
					return changes, fmt.Errorf("create fish conf.d directory: %w", err)
				}
				if err := atomicfile.WriteFile(confDPath, confContent, 0o644); err != nil {
					return changes, fmt.Errorf("write %s: %w", confDPath, err)
				}
			}
			writtenPaths = append(writtenPaths, confDPath)
		}
	} else if _, err := os.Lstat(confDPath); err == nil {
		if !dryRun {
			if err := validateDestinationPath(a, confDPath); err != nil {
				return changes, err
			}
			_ = os.Remove(confDPath)
		}
		changes = append(changes, &pb.SetupPlannedChange{
			Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			Summary:    fmt.Sprintf("Remove %s", confDPath),
			Paths:      []string{confDPath},
		})
	}

	if len(writtenPaths) > 0 {
		summary := "Install fish shell integration"
		if len(script) > 0 {
			summary = "Install fish completions"
		}
		changes = append(changes, &pb.SetupPlannedChange{
			Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
			Summary:    summary,
			Paths:      writtenPaths,
		})
	}
	return changes, nil
}

func (h *Host) syncInitAndCompletions(a Account, shell pb.SetupShell, initPath, binDir, completionsDir string, script []byte, dryRun bool) (*pb.SetupPlannedChange, error) {
	initContent := renderShellInit(shell, binDir, completionsDir, script)
	initNeedsWrite := managedFileNeedsWrite(initPath, initContent)

	var compPathsToWrite []string
	if len(script) > 0 && (shell == pb.SetupShell_SETUP_SHELL_ZSH || shell == pb.SetupShell_SETUP_SHELL_BASH) {
		for _, name := range completionFileNames(shell) {
			compPath := filepath.Join(completionsDir, name)
			if managedFileNeedsWrite(compPath, script) {
				compPathsToWrite = append(compPathsToWrite, compPath)
			}
		}
	}

	if !initNeedsWrite && len(compPathsToWrite) == 0 {
		return nil, nil
	}

	var changedPaths []string
	if !dryRun {
		if len(compPathsToWrite) > 0 {
			if err := validateDestinationPath(a, completionsDir); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(completionsDir, 0o755); err != nil {
				return nil, fmt.Errorf("create completions directory: %w", err)
			}
			for _, compPath := range compPathsToWrite {
				if err := validateDestinationPath(a, compPath); err != nil {
					return nil, err
				}
				if err := atomicfile.WriteFile(compPath, script, 0o644); err != nil {
					return nil, fmt.Errorf("write completion %s: %w", compPath, err)
				}
			}
		}
		if initNeedsWrite {
			if err := validateDestinationPath(a, initPath); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
				return nil, fmt.Errorf("create shell init directory: %w", err)
			}
			if err := atomicfile.WriteFile(initPath, initContent, 0o644); err != nil {
				return nil, fmt.Errorf("write %s: %w", initPath, err)
			}
		}
	}
	if initNeedsWrite {
		changedPaths = append(changedPaths, initPath)
	}
	changedPaths = append(changedPaths, compPathsToWrite...)
	return &pb.SetupPlannedChange{
		Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
		Summary:    fmt.Sprintf("Write %s shell init script", shellNames[shell]),
		Paths:      changedPaths,
	}, nil
}

func (h *Host) syncShellProfile(
	a Account,
	state *AccountState,
	target shellTarget,
	initPath string,
	resolveIDs map[string]bool,
	force, dryRun, allowDotfileEdit bool,
	now time.Time,
) (*pb.SetupPlannedChange, error) {
	includeLine := includeLineFor(target.shell, a.Home, initPath)
	key := canonicalProfileKey(target.profilePath)
	if state.Shells == nil {
		state.Shells = make(map[string]ShellRecord)
	}
	rec, hasRec := state.Shells[key]
	raw, exists, readErr := readProfileNoFollow(target.profilePath)
	if readErr != nil {
		// Symlink or unreadable rc file: leave untouched; inspectShells emits PROFILE_MANUAL.
		return nil, nil
	}
	var incState profileIncludeState
	if exists {
		var parseErr error
		incState, parseErr = inspectProfileInclude(raw, target.shell, includeLine)
		if parseErr != nil {
			return nil, nil
		}
	}
	if incState.hasManaged && !incState.needsSync {
		if !dryRun {
			state.Shells[key] = ShellRecord{
				Shell:       shellNames[target.shell],
				ProfilePath: target.profilePath,
				LineAdded:   true,
			}
		}
		return nil, nil
	}

	// User deleted a previously added line.
	noteID := shellNoteID(target.shell, target.profilePath)
	if !incState.hasManaged && hasRec && rec.LineAdded {
		if !allowDotfileEdit || (!force && !resolveIDs[noteID]) {
			return nil, nil
		}
	}

	if !allowDotfileEdit {
		return nil, nil
	}

	_, writable, wErr := checkProfileWritable(target.profilePath)
	if wErr != nil || !writable {
		// Read-only or unwritable profile: leave untouched; inspectShells emits PROFILE_MANUAL.
		return nil, nil
	}

	updated, changed, err := syncProfileInclude(raw, target.shell, includeLine)
	if err != nil || !changed {
		return nil, nil
	}

	var backupPath string
	if !dryRun {
		if err := validateDestinationPath(a, target.profilePath); err != nil {
			return nil, err
		}
		if exists {
			backupPath, err = backupFile(a, now, target.profilePath)
			if err != nil {
				return nil, fmt.Errorf("back up %s: %w", target.profilePath, err)
			}
		}
		wrote, err := writeProfileSafe(target.profilePath, updated)
		if err != nil {
			return nil, fmt.Errorf("update %s: %w", target.profilePath, err)
		}
		if !wrote {
			return nil, nil
		}
		state.Shells[key] = ShellRecord{
			Shell:       shellNames[target.shell],
			ProfilePath: target.profilePath,
			LineAdded:   true,
		}
	}
	summary := fmt.Sprintf("Add LeapMux line to %s", target.profilePath)
	if incState.hasManaged {
		summary = fmt.Sprintf("Update LeapMux line in %s", target.profilePath)
	}
	return &pb.SetupPlannedChange{
		Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
		Summary:    summary,
		Paths:      []string{target.profilePath},
		BackupPath: backupPath,
	}, nil
}

func (h *Host) syncShellCompletions(
	ctx context.Context,
	a Account,
	state *AccountState,
	sp accountSearchPath,
	inv shelldiscovery.Inventory,
	resolveIDs map[string]bool,
	force, dryRun, allowDotfileEdit, skipGeneratorIfCurrent bool,
	now time.Time,
) ([]*pb.SetupPlannedChange, []string, error) {
	targets := resolveDetectedShellTargets(a, h.cfg.Getenv, inv)
	if len(targets) == 0 {
		return nil, nil, nil
	}

	binDir := userCommandDir(a)
	binOnPath := sp.containsDir(binDir)
	managedDir := managedShellDir(a)
	completionsDir := filepath.Join(managedDir, "completions")
	config, _ := configDirectories(a, h.cfg.Getenv)

	// Generate each shell family's completion script once per run, reusing
	// current-version on-disk scripts during steady-state startup refreshes.
	scripts := make(map[pb.SetupShell][]byte)
	skipInitWrite := make(map[pb.SetupShell]bool)
	var warnings []string
	var changes []*pb.SetupPlannedChange

	if h.cfg.Generator != "" {
		for _, target := range targets {
			if _, ok := scripts[target.shell]; ok {
				continue
			}
			if skipGeneratorIfCurrent {
				if cached, ok := h.cachedCompletionScript(a, target.shell, binDir, completionsDir, config); ok {
					scripts[target.shell] = cached
					if cached == nil {
						skipInitWrite[target.shell] = true
					}
					continue
				}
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
			if !writtenInit[target.shell] {
				writtenInit[target.shell] = true
				fishChanges, err := h.syncFishShell(a, config, binDir, binOnPath, script, dryRun)
				changes = append(changes, fishChanges...)
				if err != nil {
					return changes, warnings, err
				}
			}
			continue
		}

		initPath := initScriptPath(a, h.cfg.Getenv, target.shell)
		if !writtenInit[target.shell] {
			writtenInit[target.shell] = true
			if !skipInitWrite[target.shell] {
				ch, err := h.syncInitAndCompletions(a, target.shell, initPath, binDir, completionsDir, script, dryRun)
				if err != nil {
					return changes, warnings, err
				}
				if ch != nil {
					changes = append(changes, ch)
				}
			}
		}

		ch, err := h.syncShellProfile(a, state, target, initPath, resolveIDs, force, dryRun, allowDotfileEdit, now)
		if err != nil {
			return changes, warnings, err
		}
		if ch != nil {
			changes = append(changes, ch)
		}
	}
	return changes, warnings, nil
}

func remainingShellReference(shell pb.SetupShell, text, initPath string) bool {
	if shell == pb.SetupShell_SETUP_SHELL_NUSHELL {
		return strings.Contains(text, initPath) || strings.Contains(text, quoteNuPath(initPath))
	}
	if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
		return strings.Contains(text, "use leapmux")
	}
	return false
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
		includeLine := includeLineFor(entry.shell, a.Home, initPath)
		raw, exists, readErr := readProfileNoFollow(entry.profilePath)
		if readErr != nil {
			// Symlink or unreadable profile: cannot confirm removal.
			markLineKept(entry.shell, &nuLineKept, &elvishLineKept)
			continue
		}
		if !exists {
			continue
		}
		updated, changed, parseErr := removeProfileInclude(raw, entry.shell, includeLine)
		if parseErr != nil {
			markLineKept(entry.shell, &nuLineKept, &elvishLineKept)
			continue
		}
		if !changed {
			// If a user-edited line still points at initPath or leapmux,
			// keep an empty stub for Nushell/Elvish so shell startup succeeds.
			if text, _, err := decodeProfile(raw); err == nil && remainingShellReference(entry.shell, text, initPath) {
				markLineKept(entry.shell, &nuLineKept, &elvishLineKept)
			}
			continue
		}
		_, writable, wErr := checkProfileWritable(entry.profilePath)
		if wErr != nil || !writable {
			markLineKept(entry.shell, &nuLineKept, &elvishLineKept)
			continue
		}
		if !dryRun {
			if err := validateDestinationPath(a, entry.profilePath); err != nil {
				return changes, err
			}
			wrote, err := writeProfileSafe(entry.profilePath, updated)
			if err != nil {
				return changes, fmt.Errorf("remove LeapMux line from %s: %w", entry.profilePath, err)
			}
			if !wrote {
				markLineKept(entry.shell, &nuLineKept, &elvishLineKept)
				continue
			}
		}
		// Check the final profile content after removing the exact managed line
		// in case a second edited line still points at initPath or leapmux.
		if text, _, err := decodeProfile(updated); err == nil && remainingShellReference(entry.shell, text, initPath) {
			markLineKept(entry.shell, &nuLineKept, &elvishLineKept)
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
				if err := validateDestinationPath(a, p); err != nil {
					return changes, err
				}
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
				if err := validateDestinationPath(a, elvishLib); err != nil {
					return changes, err
				}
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
	managedDir := managedShellDir(a)
	if managedDir != "" {
		var managedPaths []string
		compDir := filepath.Join(managedDir, "completions")
		if _, err := os.Lstat(compDir); err == nil {
			managedPaths = append(managedPaths, compDir)
		}
		for _, name := range []string{"init.zsh", "init.bash", "init.ps1", "init.nu"} {
			p := filepath.Join(managedDir, name)
			if _, err := os.Lstat(p); err == nil {
				managedPaths = append(managedPaths, p)
			}
		}
		if !dryRun {
			if len(managedPaths) > 0 {
				if err := validateDestinationPath(a, managedDir); err != nil {
					return changes, err
				}
			}
			_ = os.RemoveAll(compDir)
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
		if len(managedPaths) > 0 {
			changes = append(changes, &pb.SetupPlannedChange{
				Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL,
				Summary:    fmt.Sprintf("Clean up managed shell scripts in %s", managedDir),
				Paths:      managedPaths,
			})
		}
	}
	return changes, nil
}
