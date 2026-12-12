package devtools

import (
	"bytes"
	"context"

	"errors"
	"regexp"
	"slices"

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

func shellNoteID(a Account, kind pb.SetupNoteKind, shell pb.SetupShell, path string) string {
	return digestParts("terminal", kind.String(), a.destinationID(), canonicalProfileKey(path), shell.String())
}

func initScriptPath(a Account, shell pb.SetupShell) string {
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
		return filepath.Join(base, "init.elv")
	case pb.SetupShell_SETUP_SHELL_FISH:
		return filepath.Join(base, "init.fish")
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
		// Fish loads its private scripts through drop-ins.
	}
	return []byte(b.String())
}

func renderFishConfD(binDir string) []byte {
	return []byte(managedInitHeader + "fish_add_path --path --prepend " + shellquote.Fish.Quote(binDir) + "\n")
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

func manualProfileNote(a Account, target shellTarget, title, message, includeLine string) *pb.SetupNote {
	return &pb.SetupNote{
		Severity: errorNote, Id: shellNoteID(a, pb.SetupNoteKind_SETUP_NOTE_KIND_PROFILE_MANUAL, target.shell, target.profilePath),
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

func (h *Host) cachedCompletionScript(a Account, shell pb.SetupShell, binDir, completionsDir string) ([]byte, bool) {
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
		compDir := completionsDir
		raw, exists, err := readProfileNoFollow(filepath.Join(compDir, "leapmux.fish"))
		if err == nil && exists && len(bytes.TrimSpace(raw)) > 0 && nonEmptyRegularFile(filepath.Join(compDir, "lmx.fish")) {
			return raw, true
		}
		return nil, false
	case pb.SetupShell_SETUP_SHELL_NUSHELL, pb.SetupShell_SETUP_SHELL_ELVISH, pb.SetupShell_SETUP_SHELL_POWERSHELL:
		initPath := initScriptPath(a, shell)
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

// A redirected private directory would let a generated filename select
// an unrelated file for replacement or removal.
func checkShellDirectory(a Account, dir string) error {
	if dir != managedShellDir(a) {
		if err := checkShellDirectory(a, managedShellDir(a)); err != nil {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("the shell directory is a link or a file")
	}
	return nil
}

func shellDirectoryWarning(dir string) string {
	return "Check that " + dir + " is an accessible directory and not a symbolic link."
}

type shellFile struct {
	path    string
	loader  string
	content []byte
}

func shellLoader(shell pb.SetupShell, path string) []byte {
	if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
		q := shellquote.Elvish.Quote(path)
		return []byte(managedInitHeader + "use path\nif (path:is-regular " + q + ") { eval (slurp < " + q + ") }\n")
	}
	q := shellquote.Fish.Quote(path)
	return []byte(managedInitHeader + "if test -f " + q + "\n    source " + q + "\nend\n")
}

// Inspection and installation use the same set of private files and public loaders.
func (h *Host) shellFiles(a Account, shell pb.SetupShell, completions, binOnPath bool, script []byte) []shellFile {
	config, _ := configDirectories(a, h.cfg.Getenv)
	dir := filepath.Join(managedShellDir(a), "completions")
	var files []shellFile
	if completions {
		for _, name := range completionFileNames(shell) {
			file := shellFile{path: filepath.Join(dir, name), content: completionFileContent(name, script)}
			if shell == pb.SetupShell_SETUP_SHELL_FISH {
				file.loader = joinUnder(config, "fish", "completions", name)
			}
			files = append(files, file)
		}
	}
	init := shellFile{path: initScriptPath(a, shell)}
	switch shell {
	case pb.SetupShell_SETUP_SHELL_FISH:
		if binOnPath {
			return files
		}
		init.loader = joinUnder(config, "fish", "conf.d", "leapmux.fish")
		init.content = renderFishConfD(userCommandDir(a))
	default:
		if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
			init.loader = joinUnder(config, "elvish", "lib", "leapmux.elv")
		}
		init.content = renderShellInit(shell, userCommandDir(a), dir, script)
	}
	return append(files, init)
}

func (f shellFile) checkLoader(shell pb.SetupShell) (bool, error) {
	if f.loader == "" {
		return true, nil
	}
	raw, exists, err := readProfileNoFollow(f.loader)
	if err != nil || exists && !bytes.Equal(raw, shellLoader(shell, f.path)) {
		return false, errors.New("move the existing shell file aside and try again")
	}
	if !exists {
		if _, writable, err := checkProfileWritable(f.loader); err != nil || !writable {
			return false, errors.New("allow writes to the shell folder and try again")
		}
	}
	return exists, nil
}

func recordedLine(state AccountState, t shellTarget) bool {
	rec := state.Shells[canonicalProfileKey(t.profilePath)]
	return rec.LineAdded && rec.Shell == shellNames[t.shell] && samePath(rec.ProfilePath, t.profilePath)
}

func (h *Host) inspectShells(a Account, state AccountState, sp accountSearchPath, inv shelldiscovery.Inventory) shellInspection {
	out := shellInspection{resolvableNotes: make(map[string]shellTarget)}
	for _, target := range resolveDetectedShellTargets(a, h.cfg.Getenv, inv) {
		status, note := h.inspectShell(a, state, target, sp.containsDir(userCommandDir(a)))
		out.shells = append(out.shells, status)
		if state.TerminalEnabled && note != nil {
			out.notes = append(out.notes, note)
			if note.CanResolve {
				out.resolvableNotes[note.Id] = target
			}
		}
	}
	return out
}

func (h *Host) inspectShell(a Account, state AccountState, target shellTarget, binOnPath bool) (*pb.SetupShellStatus, *pb.SetupNote) {
	shell, path := target.shell, target.profilePath
	init := initScriptPath(a, shell)
	line := includeLineFor(shell, a.Home, init)
	status := &pb.SetupShellStatus{Shell: shell, Label: target.label, ProfilePath: path, IncludeLine: line}
	manual := func(message string) *pb.SetupNote {
		return manualProfileNote(a, target, target.label+" needs a manual edit", message, line)
	}
	kind := pb.SetupNoteKind_SETUP_NOTE_KIND_SHELL_INCOMPLETE
	title, message := target.label+" setup is incomplete", "Restore the missing files or update the startup line."
	complete := true
	if shell != pb.SetupShell_SETUP_SHELL_FISH {
		raw, _, err := readProfileNoFollow(path)
		if err != nil {
			if info, _ := os.Lstat(path); info != nil && info.Mode()&os.ModeSymlink != 0 {
				return status, manual("The startup file is a symbolic link. Add the line to its target yourself.")
			}
			return status, manual("Check the startup file permissions and size. Add the line yourself if needed.")
		}
		inc, err := inspectProfileInclude(raw, shell, line, init)
		if err != nil {
			return status, manual("Save the startup file as UTF-8 or add the line yourself.")
		}
		status.LineManaged = inc.hasManaged
		if inc.needsSync {
			complete = false
			if _, writable, err := checkProfileWritable(path); err != nil || !writable {
				return status, manual("The startup file is read-only. Add the line yourself.")
			}
			if !inc.hasManaged {
				if recordedLine(state, target) {
					kind = pb.SetupNoteKind_SETUP_NOTE_KIND_LINE_REMOVED
					title = "LeapMux line missing from " + target.label + " startup file"
					message = "LeapMux leaves the line out until you ask to add it back. Add it back to restore PATH and tab completion."
				} else {
					kind = pb.SetupNoteKind_SETUP_NOTE_KIND_SHELL_UNCONFIGURED
					title, message = target.label+" is not configured", "Add the startup line to enable LeapMux."
				}
			}
		}
	}
	for _, file := range h.shellFiles(a, shell, h.cfg.Generator != "", binOnPath, nil) {
		if dir := filepath.Dir(file.path); checkShellDirectory(a, dir) != nil {
			n := manual(shellDirectoryWarning(dir))
			n.Path, n.ManualLine = dir, ""
			return status, n
		}
		ok, err := file.checkLoader(shell)
		if err != nil {
			n := manual("To configure " + target.label + ", " + err.Error() + ".")
			n.Path = file.loader
			return status, n
		}
		if !ok || !nonEmptyRegularFile(file.path) {
			complete = false
		}
	}
	status.Configured = complete
	if complete {
		return status, nil
	}
	return status, &pb.SetupNote{Id: shellNoteID(a, kind, shell, path), Kind: kind, Severity: warningNote, Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Shell: shell, Title: title, Message: message, Path: path, ManualLine: line, CanResolve: true}
}

func applyProfileEdit(a Account, path string, raw, updated []byte, exists, dryRun bool, now time.Time, write func(string, []byte) (bool, error)) (*pb.SetupPlannedChange, error) {
	if bytes.Equal(raw, updated) {
		return nil, nil
	}
	_, writable, err := checkProfileWritable(path)
	if err != nil || !writable {
		return nil, err
	}
	change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Paths: []string{path}}
	if dryRun {
		return change, nil
	}
	if err := validateDestinationPath(a, path); err != nil {
		return nil, err
	}
	if exists {
		change.BackupPath, err = requiredBackup(a, now, path)
		if err != nil {
			return nil, err
		}
	}
	wrote, err := write(path, updated)
	if err != nil || !wrote {
		return nil, err
	}
	return change, nil
}

func (h *Host) syncShellProfile(a Account, state *AccountState, target shellTarget, force, dryRun bool, now time.Time) (*pb.SetupPlannedChange, error) {
	init := initScriptPath(a, target.shell)
	line := includeLineFor(target.shell, a.Home, init)
	raw, exists, err := readProfileNoFollow(target.profilePath)
	if err != nil {
		return nil, nil
	}
	inc, err := inspectProfileInclude(raw, target.shell, line, init)
	if err != nil || !inc.needsSync || !inc.hasManaged && recordedLine(*state, target) && !force {
		return nil, nil
	}
	updated, changed, err := syncProfileInclude(raw, target.shell, line, init)
	if err != nil || !changed {
		return nil, err
	}
	change, err := applyProfileEdit(a, target.profilePath, raw, updated, exists, dryRun, now, writeProfileSafe)
	if err != nil || change == nil {
		return nil, err
	}
	change.Summary = "Add LeapMux line to " + target.profilePath
	if inc.hasManaged {
		change.Summary = "Update LeapMux line in " + target.profilePath
	}
	if !dryRun {
		if state.Shells == nil {
			state.Shells = make(map[string]ShellRecord)
		}
		state.Shells[canonicalProfileKey(target.profilePath)] = ShellRecord{Shell: shellNames[target.shell], ProfilePath: target.profilePath, LineAdded: true}
	}
	return change, nil
}

func (h *Host) syncInitAndCompletions(a Account, shell pb.SetupShell, files []shellFile, explicit, dryRun bool) (*pb.SetupPlannedChange, error) {
	change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: "Configure " + shellNames[shell]}
	for _, file := range files {
		loaded, err := file.checkLoader(shell)
		if err != nil || !loaded && !explicit {
			continue
		}
		if !loaded {
			if !dryRun {
				if err := validateDestinationPath(a, file.loader); err != nil {
					return change, err
				}
				if err := os.MkdirAll(filepath.Dir(file.loader), 0o755); err != nil {
					return change, err
				}
				if err := atomicfile.CreateFileDurable(file.loader, shellLoader(shell, file.path), 0o644); err != nil {
					return change, err
				}
			}
			change.Paths = append(change.Paths, file.loader)
		}
		if !managedFileNeedsWrite(file.path, file.content) {
			continue
		}
		if !dryRun {
			if err := validateDestinationPath(a, file.path); err != nil {
				return change, err
			}
			if err := os.MkdirAll(filepath.Dir(file.path), 0o755); err != nil {
				return change, err
			}
			if err := atomicfile.WriteFile(file.path, file.content, 0o644); err != nil {
				return change, err
			}
		}
		change.Paths = append(change.Paths, file.path)
	}
	return change, nil
}

func (h *Host) syncShellCompletions(ctx context.Context, a Account, state *AccountState, sp accountSearchPath, inv shelldiscovery.Inventory, resolveIDs map[string]bool, force, dryRun, explicit, skipGeneratorIfCurrent bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var changes []*pb.SetupPlannedChange
	var warnings []string
	var failures []error
	written := make(map[pb.SetupShell]bool)
	failed := make(map[pb.SetupShell]bool)
	bin := userCommandDir(a)
	for _, target := range resolveDetectedShellTargets(a, h.cfg.Getenv, inv) {
		shell := target.shell
		selected := resolveIDs[canonicalProfileKey(target.profilePath)]
		if len(resolveIDs) > 0 && !selected || failed[shell] {
			continue
		}
		dir := managedShellDir(a)
		if h.cfg.Generator != "" && len(completionFileNames(shell)) > 0 {
			dir = filepath.Join(dir, "completions")
		}
		if err := checkShellDirectory(a, dir); err != nil {
			if !slices.Contains(warnings, shellDirectoryWarning(dir)) {
				warnings = append(warnings, shellDirectoryWarning(dir))
			}
			failed[shell] = true
			continue
		}
		if !explicit && !recordedLine(*state, target) && !nonEmptyRegularFile(initScriptPath(a, shell)) && shell != pb.SetupShell_SETUP_SHELL_FISH {
			continue
		}
		if !written[shell] {
			written[shell] = true
			var script []byte
			var cached bool
			if h.cfg.Generator != "" {
				if skipGeneratorIfCurrent {
					script, cached = h.cachedCompletionScript(a, shell, bin, filepath.Join(managedShellDir(a), "completions"))
				}
				if !cached {
					var err error
					script, err = completionScript(ctx, h.cfg.Generator, shell)
					if err != nil {
						message := "Couldn’t generate " + target.label + " completions. Check the LeapMux installation and try again."
						if errors.Is(err, errGeneratorVersion) {
							message = "The CLI version differs from LeapMux. Install the matching version and try again."
						}
						warnings = append(warnings, message)
						failed[shell] = true
						continue
					}
				}
			}
			if !cached || script != nil {
				files := h.shellFiles(a, shell, len(script) > 0, sp.containsDir(bin), script)
				change, err := h.syncInitAndCompletions(a, shell, files, explicit, dryRun)
				if len(change.Paths) > 0 {
					changes = append(changes, change)
				}
				if err != nil {
					failures = append(failures, err)
					failed[shell] = true
					continue
				}
			}
		}
		if shell == pb.SetupShell_SETUP_SHELL_FISH || !explicit {
			continue
		}
		if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
			file := h.shellFiles(a, shell, false, false, nil)[0]
			if _, err := file.checkLoader(shell); err != nil {
				continue
			}
		}
		change, err := h.syncShellProfile(a, state, target, force || selected, dryRun, now)
		if err != nil {
			failures = append(failures, err)
		}
		if change != nil {
			changes = append(changes, change)
		}
	}
	return changes, warnings, errors.Join(failures...)
}

var elvishUse = regexp.MustCompile(`(?:^|[;\s])use\s+(?:leapmux|"leapmux"|'leapmux')(?:$|[;\s])`)

func remainingShellReference(shell pb.SetupShell, text, initPath string) bool {
	switch shell {
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		return strings.Contains(text, initPath) || strings.Contains(text, quoteNuPath(initPath))
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		return elvishUse.MatchString(text)
	default:
		return false
	}
}

func (h *Host) removeShellCompletions(a Account, state *AccountState, inv shelldiscovery.Inventory, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var warnings []string
	// Check current static paths even when the shell is no longer installed.
	inv.Paths = append(slices.Clone(inv.Paths), "bash", "zsh", "nu", "elvish", "pwsh", "powershell")
	var changes []*pb.SetupPlannedChange
	var failures []error
	var nuKept, elvishKept bool
	for _, target := range resolveDetectedShellTargets(a, h.cfg.Getenv, inv) {
		if target.shell == pb.SetupShell_SETUP_SHELL_FISH {
			continue
		}
		if target.shell == pb.SetupShell_SETUP_SHELL_ELVISH {
			// An unqualified import alone cannot identify the current installation.
			loader := h.shellFiles(a, target.shell, false, false, nil)[0]
			if _, err := loader.checkLoader(target.shell); err != nil {
				continue
			}
		}
		init := initScriptPath(a, target.shell)
		line := includeLineFor(target.shell, a.Home, init)
		raw, exists, err := readProfileNoFollow(target.profilePath)
		if err != nil {
			markLineKept(target.shell, &nuKept, &elvishKept)
			continue
		}
		if !exists {
			continue
		}
		updated, changed, err := removeProfileInclude(raw, target.shell, line, init, recordedLine(*state, target))
		if err != nil {
			markLineKept(target.shell, &nuKept, &elvishKept)
			continue
		}
		if changed {
			change, err := applyProfileEdit(a, target.profilePath, raw, updated, true, dryRun, now, writeProfileSafe)
			if err != nil {
				failures = append(failures, err)
			}
			if change == nil && err == nil {
				warnings = append(warnings, "Remove the LeapMux startup line from "+target.profilePath+" manually.")
			}
			if change != nil {
				change.Summary = "Remove LeapMux line from " + target.profilePath
				changes = append(changes, change)
				raw = updated
			}
		}
		if text, _, err := decodeProfile(raw); err != nil || remainingShellReference(target.shell, text, init) {
			markLineKept(target.shell, &nuKept, &elvishKept)
		}
	}
	clean := func(path string, stub bool) {
		if path == "" {
			return
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			failures = append(failures, err)
			return
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			failures = append(failures, errors.New("move the folder at the shell script path and try again"))
			return
		}
		if stub && info.Mode().IsRegular() && info.Size() == 0 {
			return
		}
		summary := "Remove shell file"
		if stub {
			summary = "Disable Nushell setup"
		}
		if !dryRun {
			if err = validateDestinationPath(a, path); err == nil {
				if stub {
					err = atomicfile.WriteFile(path, nil, 0o644)
				} else {
					err = os.Remove(path)
				}
			}
			if err != nil {
				failures = append(failures, err)
				return
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: summary, Paths: []string{path}})
	}
	for _, shell := range []pb.SetupShell{pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH, pb.SetupShell_SETUP_SHELL_FISH, pb.SetupShell_SETUP_SHELL_NUSHELL, pb.SetupShell_SETUP_SHELL_ELVISH, pb.SetupShell_SETUP_SHELL_POWERSHELL} {
		for _, file := range h.shellFiles(a, shell, true, false, nil) {
			dir := filepath.Dir(file.path)
			if err := checkShellDirectory(a, dir); err != nil {
				if !slices.Contains(warnings, shellDirectoryWarning(dir)) {
					warnings = append(warnings, shellDirectoryWarning(dir))
				}
			} else {
				clean(file.path, shell == pb.SetupShell_SETUP_SHELL_NUSHELL && nuKept)
			}
			if file.loader != "" && (shell != pb.SetupShell_SETUP_SHELL_ELVISH || !elvishKept) {
				if exact, err := file.checkLoader(shell); err == nil && exact {
					clean(file.loader, false)
				}
			}
		}
	}
	if !dryRun {
		for _, dir := range []string{filepath.Join(managedShellDir(a), "completions"), managedShellDir(a)} {
			if checkShellDirectory(a, dir) != nil {
				continue
			}
			if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
				if err := os.Remove(dir); err != nil {
					failures = append(failures, err)
				}
			}
		}
		if len(failures) == 0 {
			state.Shells = nil
		}
	}
	return changes, warnings, errors.Join(failures...)
}
