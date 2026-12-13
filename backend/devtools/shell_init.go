package devtools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
)

const managedInitHeader = "# Managed by LeapMux. Do not edit; updated automatically.\n"

// managedShellDir is the directory of the shell init scripts, in the LeapMux
// data root of the account.
func managedShellDir(a Account) string {
	return joinUnder(a.DataRoot, "shell")
}

func managedCompletionsDir(a Account) string {
	return filepath.Join(managedShellDir(a), "completions")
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

func openDataRoot(a Account, create bool) (*os.Root, error) {
	if create {
		if err := validateDestinationPath(a, a.DataRoot); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(a.DataRoot, 0o755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(a.DataRoot)
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

func shellDataRelPath(a Account, path string) (string, error) {
	rel, err := filepath.Rel(a.DataRoot, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", errors.New("shell file path is outside the account data root")
	}
	return rel, nil
}

func checkShellDirInRoot(dataRoot *os.Root, relDir string) error {
	if dataRoot == nil {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(filepath.Clean(relDir)), "/")
	var cur string
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := dataRoot.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("the shell directory is a link or a file")
		}
	}
	return nil
}

func ensureShellDirInRoot(dataRoot *os.Root, relDir string) error {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(relDir)), "/")
	var cur string
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := dataRoot.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := dataRoot.Mkdir(cur, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return mkErr
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("the shell directory is a link or a file")
		}
	}
	return nil
}

func readRegularInRoot(root *os.Root, rel string) (raw []byte, exists bool, err error) {
	if root == nil {
		return nil, false, nil
	}
	f, err := setupfs.OpenRegular(root, rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxProfileBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxProfileBytes {
		return nil, true, fmt.Errorf("%s exceeds %d bytes", rel, maxProfileBytes)
	}
	return data, true, nil
}

func nonEmptyRegularInRoot(root *os.Root, rel string) bool {
	if root == nil || rel == "" {
		return false
	}
	info, err := root.Lstat(rel)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func readableShellPayloadInRoot(root *os.Root, rel string) bool {
	if root == nil || rel == "" {
		return false
	}
	file, err := setupfs.OpenRegular(root, rel)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	var firstByte [1]byte
	n, err := file.Read(firstByte[:])
	return err == nil && n > 0
}

func managedFileNeedsWriteInRoot(root *os.Root, rel string, want []byte) bool {
	existing, exists, err := readRegularInRoot(root, rel)
	return err != nil || !exists || !bytes.Equal(existing, want)
}

func openLoaderRoot(loaderPath string, create bool) (*os.Root, string, error) {
	dir, base := filepath.Dir(loaderPath), filepath.Base(loaderPath)
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, "", err
		}
	}
	root, err := os.OpenRoot(dir)
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil, base, nil
	}
	return root, base, err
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

type shellInspection struct {
	shells          []*pb.SetupShellStatus
	notes           []*pb.SetupNote
	resolvableNotes map[string]shellTarget
}

type completionCacheResult struct {
	hit              bool
	skipPayloadWrite bool
	script           []byte
}

func (h *Host) cachedCompletionScript(dataRoot *os.Root, a Account, shell pb.SetupShell, binDir string) completionCacheResult {
	if dataRoot == nil {
		return completionCacheResult{}
	}
	switch shell {
	case pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH:
		names := completionFileNames(shell)
		if len(names) == 0 {
			return completionCacheResult{}
		}
		raw, exists, err := readRegularInRoot(dataRoot, filepath.Join("shell", "completions", names[0]))
		if err == nil && exists && len(bytes.TrimSpace(raw)) > 0 {
			return completionCacheResult{hit: true, script: raw}
		}
		return completionCacheResult{}
	case pb.SetupShell_SETUP_SHELL_FISH:
		raw, exists, err := readRegularInRoot(dataRoot, filepath.Join("shell", "completions", "leapmux.fish"))
		if err == nil && exists && len(bytes.TrimSpace(raw)) > 0 && nonEmptyRegularInRoot(dataRoot, filepath.Join("shell", "completions", "lmx.fish")) {
			return completionCacheResult{hit: true, script: raw}
		}
		return completionCacheResult{}
	case pb.SetupShell_SETUP_SHELL_NUSHELL, pb.SetupShell_SETUP_SHELL_ELVISH, pb.SetupShell_SETUP_SHELL_POWERSHELL:
		rel, err := shellDataRelPath(a, initScriptPath(a, shell))
		if err != nil {
			return completionCacheResult{}
		}
		raw, exists, err := readRegularInRoot(dataRoot, rel)
		if err != nil || !exists || !bytes.HasPrefix(raw, []byte(managedInitHeader)) {
			return completionCacheResult{}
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
			return completionCacheResult{}
		}
		if expectedBin != "" && bytes.Contains(raw, []byte(expectedBin)) {
			return completionCacheResult{hit: true, skipPayloadWrite: true}
		}
		return completionCacheResult{}
	default:
		return completionCacheResult{}
	}
}

func shellDirectoryWarning(dir string) string {
	return "Check that " + dir + " is an accessible directory and not a symbolic link."
}

type shellFile struct {
	path                   string
	loader                 string
	loaderNeedsEnumeration bool
	content                []byte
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
	dir := managedCompletionsDir(a)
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
		init.loaderNeedsEnumeration = true
		init.content = renderFishConfD(userCommandDir(a))
	default:
		if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
			init.loader = joinUnder(config, "elvish", "lib", "leapmux.elv")
		}
		init.content = renderShellInit(shell, userCommandDir(a), dir, script)
	}
	return append(files, init)
}

func (f shellFile) readLoader(shell pb.SetupShell) (bool, error) {
	if f.loader == "" {
		return true, nil
	}
	var raw []byte
	var exists bool
	loaderRoot, base, err := openLoaderRoot(f.loader, false)
	if errors.Is(err, os.ErrPermission) {
		// os.OpenRoot fails with EACCES on 0300 (write+search-only) directories
		// because Go opens the root fd read-only; Fish completion directories
		// require only lookup/write access, so fall back to no-follow leaf I/O.
		raw, exists, err = readProfileNoFollow(f.loader)
	} else if err != nil {
		return false, err
	} else if loaderRoot != nil {
		defer func() { _ = loaderRoot.Close() }()
		raw, exists, err = readRegularInRoot(loaderRoot, base)
	}
	if err != nil {
		return false, err
	}
	if exists && !bytes.Equal(raw, shellLoader(shell, f.path)) {
		return false, errors.New("the existing shell loader has different contents")
	}
	return exists, nil
}

func (f shellFile) checkLoaderDirectory() error {
	if !f.loaderNeedsEnumeration || f.loader == "" {
		return nil
	}
	// Fish enumerates conf.d during startup. Its completion directory only
	// needs to allow lookup by command name.
	dir := filepath.Dir(f.loader)
	_, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Looking up "." also checks search permission on the directory itself.
	_, err = os.Stat(dir + string(filepath.Separator) + ".")
	return err
}

func fishLoaderDirectoryWarning(dir string) string {
	return "Give Fish read and search access to " + dir + " so it can load the LeapMux startup file."
}

func (f shellFile) checkLoader(shell pb.SetupShell) (bool, error) {
	exists, err := f.readLoader(shell)
	if err != nil {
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

type profileInspectFailure int

const (
	profileInspectOK profileInspectFailure = iota
	profileInspectSymlink
	profileInspectReadError
	profileInspectEncodingError
)

func readAndInspectProfile(path string, shell pb.SetupShell, line, home, init string) (raw []byte, exists bool, inc profileIncludeState, failure profileInspectFailure, err error) {
	raw, exists, err = readProfileNoFollow(path)
	if err != nil {
		if errors.Is(err, errProfileSymlink) {
			return nil, exists, profileIncludeState{}, profileInspectSymlink, err
		}
		return nil, exists, profileIncludeState{}, profileInspectReadError, err
	}
	inc, err = inspectProfileInclude(raw, shell, line, home, init)
	if err != nil {
		return raw, exists, profileIncludeState{}, profileInspectEncodingError, err
	}
	return raw, exists, inc, profileInspectOK, nil
}

func (h *Host) inspectShells(a Account, state AccountState, sp accountSearchPath, inv shelldiscovery.Inventory) shellInspection {
	out := shellInspection{resolvableNotes: make(map[string]shellTarget)}
	binOnPath := sp.containsDir(userCommandDir(a))
	for _, target := range resolveDetectedShellTargets(a, h.cfg.Getenv, inv) {
		status, note := h.inspectShell(a, state, target, binOnPath)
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
		_, _, inc, failure, _ := readAndInspectProfile(path, shell, line, a.Home, init)
		switch failure {
		case profileInspectSymlink:
			return status, manual("The startup file is a symbolic link. Add the line to its target yourself.")
		case profileInspectReadError:
			return status, manual("Check the startup file permissions and size. Add the line yourself if needed.")
		case profileInspectEncodingError:
			return status, manual("Save the startup file as UTF-8 or add the line yourself.")
		case profileInspectOK:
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
	dataRoot, dataErr := openDataRoot(a, false)
	if dataRoot != nil {
		defer func() { _ = dataRoot.Close() }()
	}
	for _, file := range h.shellFiles(a, shell, h.cfg.Generator != "", binOnPath, nil) {
		dir := filepath.Dir(file.path)
		rel, relErr := shellDataRelPath(a, file.path)
		if dataErr != nil || relErr != nil || checkShellDirInRoot(dataRoot, filepath.Dir(rel)) != nil {
			n := manual(shellDirectoryWarning(dir))
			n.Path, n.ManualLine = dir, ""
			return status, n
		}
		if err := file.checkLoaderDirectory(); err != nil {
			loaderDir := filepath.Dir(file.loader)
			n := manual(fishLoaderDirectoryWarning(loaderDir))
			n.Path, n.ManualLine = loaderDir, ""
			return status, n
		}
		ok, err := file.checkLoader(shell)
		if err != nil {
			n := manual("To configure " + target.label + ", " + err.Error() + ".")
			n.Path, n.ManualLine = file.loader, ""
			return status, n
		}
		if !ok || !readableShellPayloadInRoot(dataRoot, rel) {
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
	if err != nil {
		return nil, err
	}
	if !writable {
		return nil, os.ErrPermission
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
	if err != nil {
		return nil, err
	}
	if !wrote {
		return nil, os.ErrPermission
	}
	return change, nil
}

func (h *Host) syncShellProfile(a Account, state *AccountState, target shellTarget, force, dryRun bool, now time.Time) (*pb.SetupPlannedChange, string, error) {
	path := target.profilePath
	init := initScriptPath(a, target.shell)
	line := includeLineFor(target.shell, a.Home, init)
	raw, exists, inc, failure, err := readAndInspectProfile(path, target.shell, line, a.Home, init)
	switch failure {
	case profileInspectSymlink:
		return nil, "The startup file at " + path + " is a symbolic link. Add the LeapMux line to its target.", nil
	case profileInspectReadError:
		return nil, "Check read access and file size for " + path + " or add the LeapMux line manually.", err
	case profileInspectEncodingError:
		return nil, "Save " + path + " as UTF-8 or add the LeapMux line manually.", nil
	case profileInspectOK:
	}
	if !inc.needsSync {
		if !dryRun && target.shell != pb.SetupShell_SETUP_SHELL_ELVISH {
			if state.Shells == nil {
				state.Shells = make(map[string]ShellRecord)
			}
			state.Shells[canonicalProfileKey(path)] = ShellRecord{Shell: shellNames[target.shell], ProfilePath: path, LineAdded: true}
		}
		return nil, "", nil
	}
	if !inc.hasManaged && recordedLine(*state, target) && !force {
		return nil, "", nil
	}
	updated, changed, err := syncProfileInclude(raw, target.shell, line, a.Home, init)
	if err != nil {
		return nil, "Add the LeapMux line to " + path + " manually.", err
	}
	if !changed {
		return nil, "", nil
	}
	_, writable, wErr := checkProfileWritable(path)
	if wErr != nil {
		return nil, "Check write access to " + path + " or add the LeapMux line manually.", wErr
	}
	if !writable {
		return nil, "Check write access to " + path + " or add the LeapMux line manually.", nil
	}
	change, err := applyProfileEdit(a, path, raw, updated, exists, dryRun, now, writeProfileSafe)
	if err != nil {
		return nil, "Check write access to " + path + " or add the LeapMux line manually.", err
	}
	if change == nil {
		return nil, "", nil
	}
	change.Summary = "Add LeapMux line to " + path
	if inc.hasManaged {
		change.Summary = "Update LeapMux line in " + path
	}
	if !dryRun {
		if state.Shells == nil {
			state.Shells = make(map[string]ShellRecord)
		}
		state.Shells[canonicalProfileKey(path)] = ShellRecord{Shell: shellNames[target.shell], ProfilePath: path, LineAdded: true}
	}
	return change, "", nil
}

func createShellLoaderInRoot(a Account, path string, content []byte) error {
	if err := validateDestinationPath(a, path); err != nil {
		return err
	}
	loaderRoot, base, err := openLoaderRoot(path, true)
	if errors.Is(err, os.ErrPermission) {
		// os.OpenRoot cannot open 0300 write+search-only loader directories;
		// O_CREATE|O_EXCL still refuses symlinks at the leaf path.
		return createShellLoaderDirect(path, content)
	}
	if err != nil {
		return err
	}
	defer func() { _ = loaderRoot.Close() }()
	f, err := loaderRoot.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	// Keep the opened file's identity for cleanup if its write or close fails.
	created, statErr := f.Stat()
	_, writeErr := f.Write(content)
	err = errors.Join(writeErr, f.Close())
	if err == nil {
		return nil
	}
	if statErr != nil {
		return errors.Join(err, statErr)
	}
	current, statErr := loaderRoot.Lstat(base)
	if os.IsNotExist(statErr) {
		return err
	}
	if statErr != nil {
		return errors.Join(err, statErr)
	}
	if os.SameFile(created, current) {
		return errors.Join(err, loaderRoot.Remove(base))
	}
	return err
}

func createShellLoaderDirect(path string, content []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	created, statErr := f.Stat()
	_, writeErr := f.Write(content)
	err = errors.Join(writeErr, f.Close())
	if err == nil {
		return nil
	}
	if statErr != nil {
		return errors.Join(err, statErr)
	}
	current, statErr := os.Lstat(path)
	if os.IsNotExist(statErr) {
		return err
	}
	if statErr != nil {
		return errors.Join(err, statErr)
	}
	if os.SameFile(created, current) {
		return errors.Join(err, os.Remove(path))
	}
	return err
}

func writeShellPayloadInRoot(a Account, path string, content []byte) error {
	if err := validateDestinationPath(a, path); err != nil {
		return err
	}
	rel, err := shellDataRelPath(a, path)
	if err != nil {
		return err
	}
	dataRoot, err := openDataRoot(a, true)
	if err != nil {
		return err
	}
	defer func() { _ = dataRoot.Close() }()
	if err := ensureShellDirInRoot(dataRoot, filepath.Dir(rel)); err != nil {
		return err
	}
	return atomicfile.WriteFileInRoot(dataRoot, rel, content, 0o644)
}

func removeShellPayloadInRoot(a Account, path string) error {
	if err := validateDestinationPath(a, path); err != nil {
		return err
	}
	rel, err := shellDataRelPath(a, path)
	if err != nil {
		return err
	}
	dataRoot, err := openDataRoot(a, false)
	if err != nil || dataRoot == nil {
		return err
	}
	defer func() { _ = dataRoot.Close() }()
	if err := dataRoot.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func removeLoaderInRoot(a Account, path string) error {
	if err := validateDestinationPath(a, path); err != nil {
		return err
	}
	loaderRoot, base, err := openLoaderRoot(path, false)
	if errors.Is(err, os.ErrPermission) {
		if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	}
	if err != nil || loaderRoot == nil {
		return err
	}
	defer func() { _ = loaderRoot.Close() }()
	if err := loaderRoot.Remove(base); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (f shellFile) sync(a Account, shell pb.SetupShell, recorded, explicit, dryRun bool) ([]string, string, error) {
	readLoader := f.readLoader
	if explicit {
		readLoader = f.checkLoader
	}
	loaded, err := readLoader(shell)
	dataRoot, dataErr := openDataRoot(a, false)
	if dataRoot != nil {
		defer func() { _ = dataRoot.Close() }()
	}
	rel, relErr := shellDataRelPath(a, f.path)
	if !explicit && !loaded && !recorded && (dataErr != nil || relErr != nil || !nonEmptyRegularInRoot(dataRoot, rel)) {
		// Startup has no evidence that this integration uses the loader.
		return nil, "", nil
	}
	if dirErr := f.checkLoaderDirectory(); dirErr != nil {
		return nil, fishLoaderDirectoryWarning(filepath.Dir(f.loader)), dirErr
	}
	if err != nil {
		return nil, "Check access to " + f.loader + " and move any custom shell file at that path aside before retrying.", err
	}
	if !loaded && !explicit {
		return nil, "", errors.New("a loader must be repaired before its shell files can be refreshed")
	}
	dir := filepath.Dir(f.path)
	if dataErr != nil {
		return nil, shellDirectoryWarning(dir), dataErr
	}
	if relErr != nil {
		return nil, shellDirectoryWarning(dir), relErr
	}
	if err := checkShellDirInRoot(dataRoot, filepath.Dir(rel)); err != nil {
		return nil, shellDirectoryWarning(dir), err
	}
	var paths []string
	if f.content != nil && managedFileNeedsWriteInRoot(dataRoot, rel, f.content) {
		if !dryRun {
			if err := writeShellPayloadInRoot(a, f.path, f.content); err != nil {
				return nil, "Check that " + f.path + " can be written as a regular file and try again.", err
			}
		}
		paths = append(paths, f.path)
	}
	if !loaded {
		if !dryRun {
			if err := createShellLoaderInRoot(a, f.loader, shellLoader(shell, f.path)); err != nil {
				return paths, "Check access to " + f.loader + " and move any incomplete or custom shell file at that path aside before retrying.", err
			}
		}
		paths = append(paths, f.loader)
	}
	return paths, "", nil
}

type shellSyncOptions struct {
	resolveIDs             map[string]bool
	force                  bool
	dryRun                 bool
	explicit               bool
	skipGeneratorIfCurrent bool
	now                    time.Time
}

func (h *Host) cleanupRedundantFishInit(a Account, dryRun bool) ([]string, error) {
	config, _ := configDirectories(a, h.cfg.Getenv)
	initPath := initScriptPath(a, pb.SetupShell_SETUP_SHELL_FISH)
	confD := shellFile{path: initPath, loader: joinUnder(config, "fish", "conf.d", "leapmux.fish")}
	var removed []string
	var failures []error
	if exact, err := confD.readLoader(pb.SetupShell_SETUP_SHELL_FISH); err == nil && exact {
		if !dryRun {
			if err := removeLoaderInRoot(a, confD.loader); err != nil {
				failures = append(failures, err)
			} else {
				removed = append(removed, confD.loader)
			}
		} else {
			removed = append(removed, confD.loader)
		}
	}
	dataRoot, err := openDataRoot(a, false)
	if err == nil && dataRoot != nil {
		defer func() { _ = dataRoot.Close() }()
		if rel, relErr := shellDataRelPath(a, initPath); relErr == nil && checkShellDirInRoot(dataRoot, filepath.Dir(rel)) == nil {
			if info, statErr := dataRoot.Lstat(rel); statErr == nil && info.Mode().IsRegular() {
				if !dryRun {
					if err := validateDestinationPath(a, initPath); err != nil {
						failures = append(failures, err)
					} else if err := dataRoot.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
						failures = append(failures, err)
					} else {
						removed = append(removed, initPath)
					}
				} else {
					removed = append(removed, initPath)
				}
			}
		}
	}
	return removed, errors.Join(failures...)
}

func (h *Host) syncShellCompletions(ctx context.Context, a Account, state *AccountState, sp accountSearchPath, inv shelldiscovery.Inventory, opts shellSyncOptions) ([]*pb.SetupPlannedChange, []string, error) {
	var changes []*pb.SetupPlannedChange
	var warnings []string
	var failures []error
	profileReady := make(map[pb.SetupShell]bool)
	bin := userCommandDir(a)
	binOnPath := sp.containsDir(bin)
	dataRoot, dataErr := openDataRoot(a, false)
	if dataRoot != nil {
		defer func() { _ = dataRoot.Close() }()
	}

	targets := resolveDetectedShellTargets(a, h.cfg.Getenv, inv)
	type shellPrep struct {
		shell pb.SetupShell
		cache completionCacheResult
		err   error
	}
	prepByShell := make(map[pb.SetupShell]*shellPrep)
	var toGenerate []*shellPrep
	if h.cfg.Generator != "" {
		for _, target := range targets {
			shell := target.shell
			selected := opts.resolveIDs[canonicalProfileKey(target.profilePath)]
			if len(opts.resolveIDs) > 0 && !selected {
				continue
			}
			initPath := initScriptPath(a, shell)
			initRel, initRelErr := shellDataRelPath(a, initPath)
			recorded := recordedLine(*state, target)
			if !opts.explicit && !recorded && (dataErr != nil || initRelErr != nil || !nonEmptyRegularInRoot(dataRoot, initRel)) && shell != pb.SetupShell_SETUP_SHELL_FISH {
				continue
			}
			if _, ok := prepByShell[shell]; ok {
				continue
			}
			prep := &shellPrep{shell: shell}
			prepByShell[shell] = prep
			cacheRelDir := "shell"
			if len(completionFileNames(shell)) > 0 {
				cacheRelDir = filepath.Join("shell", "completions")
			}
			if opts.skipGeneratorIfCurrent && dataErr == nil && checkShellDirInRoot(dataRoot, cacheRelDir) == nil {
				prep.cache = h.cachedCompletionScript(dataRoot, a, shell, bin)
			}
			if !prep.cache.hit {
				toGenerate = append(toGenerate, prep)
			}
		}
		if len(toGenerate) == 1 {
			toGenerate[0].cache.script, toGenerate[0].err = completionScript(ctx, h.cfg.Generator, toGenerate[0].shell)
		} else if len(toGenerate) > 1 {
			var wg sync.WaitGroup
			for _, prep := range toGenerate {
				wg.Go(func() {
					prep.cache.script, prep.err = completionScript(ctx, h.cfg.Generator, prep.shell)
				})
			}
			wg.Wait()
		}
	}

	for _, target := range targets {
		shell := target.shell
		selected := opts.resolveIDs[canonicalProfileKey(target.profilePath)]
		if len(opts.resolveIDs) > 0 && !selected {
			continue
		}
		initPath := initScriptPath(a, shell)
		initRel, initRelErr := shellDataRelPath(a, initPath)
		recorded := recordedLine(*state, target)
		if !opts.explicit && !recorded && (dataErr != nil || initRelErr != nil || !nonEmptyRegularInRoot(dataRoot, initRel)) && shell != pb.SetupShell_SETUP_SHELL_FISH {
			continue
		}
		if ready, synced := profileReady[shell]; synced {
			if !ready {
				continue
			}
		} else {
			profileReady[shell] = false
			var cache completionCacheResult
			if prep := prepByShell[shell]; prep != nil {
				if prep.err != nil {
					message := "Couldn’t generate " + target.label + " completions. Check the LeapMux installation and try again."
					if errors.Is(prep.err, errGeneratorVersion) {
						message = "The CLI version differs from LeapMux. Install the matching version and try again."
					}
					warnings = append(warnings, message)
					failures = append(failures, prep.err)
					continue
				}
				cache = prep.cache
			}
			profileReady[shell] = true
			change := &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: "Configure " + shellNames[shell]}
			for _, file := range h.shellFiles(a, shell, len(cache.script) > 0, binOnPath, cache.script) {
				if cache.skipPayloadWrite {
					file.content = nil
				}
				paths, warning, err := file.sync(a, shell, recorded, opts.explicit, opts.dryRun)
				change.Paths = append(change.Paths, paths...)
				if warning != "" && !slices.Contains(warnings, warning) {
					warnings = append(warnings, warning)
				}
				if err != nil {
					failures = append(failures, err)
					if file.path == initPath {
						profileReady[shell] = false
					}
				}
			}
			if shell == pb.SetupShell_SETUP_SHELL_FISH && binOnPath {
				removed, err := h.cleanupRedundantFishInit(a, opts.dryRun)
				change.Paths = append(change.Paths, removed...)
				if err != nil {
					failures = append(failures, err)
				}
			}
			if len(change.Paths) > 0 {
				changes = append(changes, change)
			}
		}
		if shell == pb.SetupShell_SETUP_SHELL_FISH || !opts.explicit || !profileReady[shell] {
			continue
		}
		change, warning, err := h.syncShellProfile(a, state, target, opts.force || selected, opts.dryRun, opts.now)
		if warning != "" {
			warnings = append(warnings, warning)
		}
		if err != nil {
			failures = append(failures, err)
		}
		if change != nil {
			changes = append(changes, change)
		}
	}
	return changes, warnings, errors.Join(failures...)
}

var elvishUse = regexp.MustCompile(`(?m)(?:^|[;|{])[ \t]*use[ \t]+("(?:[^"\\\r\n]|\\.)*"|'(?:[^'\r\n]|'')*'|[^ \t\r\n;|}'"]+)`)

var nushellSource = regexp.MustCompile(`(?m)(?:^|[;|{(])[ \t]*source(?:-env)?[ \t]+(r#+'[^\r\n]*?'#+|"(?:[^"\\\r\n]|\\.)*"|'[^'\r\n]*'|\x60[^\x60\r\n]*\x60|[^ \t\r\n;|})'"\x60]+)`)

func nushellSourceLiteral(expr string) (string, bool) {
	switch expr[0] {
	case '"':
		return unquoteNuManagedPath(expr)
	case '\'', '\x60':
		return expr[1 : len(expr)-1], true
	case '(', '$':
		return "", false
	}
	if strings.HasPrefix(expr, "r#") {
		if prefix, literal, ok := strings.Cut(expr, "'"); ok {
			return strings.CutSuffix(literal, "'"+prefix[1:])
		}
	}
	return expr, true
}

func nushellSourcesCurrentInit(text, profilePath, initPath, home string, relevant bool) bool {
	// Keep dependencies for current absolute references that use a source
	// expression other than a single literal.
	if strings.Contains(text, initPath) || strings.Contains(text, quoteNuPath(initPath)) {
		return true
	}
	for _, match := range nushellSource.FindAllStringSubmatchIndex(text, -1) {
		end := match[3]
		path, literal := nushellSourceLiteral(text[match[2]:end])
		if !literal || end < len(text) && !strings.ContainsRune(" \t\r\n;|})", rune(text[end])) {
			// An expression we cannot resolve cannot prove the current script
			// is unused. Keep an existing dependency without running the profile.
			if relevant {
				return true
			}
			continue
		}
		path = pathutil.ExpandHome(path, home)
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(profilePath), path)
		}
		if samePath(path, initPath) {
			return true
		}
	}
	return false
}

func elvishUsesCurrentLoader(text, profilePath, loader string) bool {
	for _, match := range elvishUse.FindAllStringSubmatchIndex(text, -1) {
		end := match[3]
		if end < len(text) && !strings.ContainsRune(" \t\r\n;|}", rune(text[end])) {
			// Compound quoted or concatenated module specifiers cannot be resolved statically.
			return true
		}
		spec := text[match[2]:end]
		switch spec[0] {
		case '"':
			value, err := strconv.Unquote(spec)
			if err != nil {
				// Elvish double-quote escapes outside Go syntax cannot prove the loader is unused.
				return true
			}
			spec = value
		case '\'':
			spec = strings.ReplaceAll(spec[1:len(spec)-1], "''", "'")
		}
		if spec == "leapmux" {
			return true
		}
		if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
			modulePath := filepath.Join(filepath.Dir(profilePath), spec) + ".elv"
			if samePath(modulePath, loader) {
				return true
			}
		}
	}
	return false
}

func (h *Host) removeShellProfile(a Account, target shellTarget, recorded, dryRun bool, now time.Time) (*pb.SetupPlannedChange, bool, error) {
	shell, path := target.shell, target.profilePath
	init := initScriptPath(a, shell)
	relevant := recorded
	var loader string
	if shell == pb.SetupShell_SETUP_SHELL_ELVISH {
		// A bare module import identifies this installation only when its
		// loader is exact or a saved record identifies the import.
		file := h.shellFiles(a, shell, false, false, nil)[0]
		exact, err := file.readLoader(shell)
		if err != nil || !exact && !recorded {
			return nil, false, relevantProfileError(err, recorded)
		}
		loader, relevant = file.loader, true
	} else if !relevant {
		// An existing empty Nushell stub also ties the profile to this installation.
		info, err := os.Lstat(init)
		relevant = err == nil && info.Mode().IsRegular() && (info.Size() > 0 || shell == pb.SetupShell_SETUP_SHELL_NUSHELL)
	}
	raw, exists, err := readProfileNoFollow(path)
	if err != nil {
		return nil, relevant, relevantProfileError(err, relevant)
	}
	if !exists {
		return nil, false, nil
	}
	line := includeLineFor(shell, a.Home, init)
	updated, changed, err := removeProfileInclude(raw, shell, line, a.Home, init, recorded)
	if err != nil {
		return nil, relevant, relevantProfileError(err, relevant)
	}
	var change *pb.SetupPlannedChange
	if changed {
		change, err = applyProfileEdit(a, path, raw, updated, true, dryRun, now, writeProfileSafe)
		if change != nil {
			change.Summary = "Remove LeapMux line from " + path
			raw = updated
		}
	}
	// Only unguarded imports need an inactive dependency after cleanup.
	switch shell {
	case pb.SetupShell_SETUP_SHELL_NUSHELL:
		text, _, _ := decodeProfile(raw) // removeProfileInclude already decoded these bytes.
		return change, nushellSourcesCurrentInit(text, path, init, a.Home, relevant), err
	case pb.SetupShell_SETUP_SHELL_ELVISH:
		text, _, _ := decodeProfile(raw)
		return change, elvishUsesCurrentLoader(text, path, loader), err
	default:
		return change, false, err
	}
}

func relevantProfileError(err error, relevant bool) error {
	if relevant {
		return err
	}
	return nil
}

func (h *Host) removeShellCompletions(a Account, state *AccountState, inv shelldiscovery.Inventory, dryRun bool, now time.Time) ([]*pb.SetupPlannedChange, []string, error) {
	var warnings []string
	var changes []*pb.SetupPlannedChange
	var failures []error
	keepDependency := make(map[pb.SetupShell]bool)
	var pendingProfiles map[string]ShellRecord
	for _, target := range resolveShellCleanupTargets(a, h.cfg.Getenv, inv, *state) {
		if target.shell == pb.SetupShell_SETUP_SHELL_FISH {
			continue
		}
		recorded := recordedLine(*state, target)
		change, keep, err := h.removeShellProfile(a, target, recorded, dryRun, now)
		if keep {
			keepDependency[target.shell] = true
		}
		if err != nil {
			failures = append(failures, err)
			warnings = append(warnings, "Remove the startup line for this LeapMux installation from "+target.profilePath+" manually.")
			if recorded {
				if pendingProfiles == nil {
					pendingProfiles = make(map[string]ShellRecord)
				}
				key := canonicalProfileKey(target.profilePath)
				pendingProfiles[key] = state.Shells[key]
			}
		}
		if change != nil {
			changes = append(changes, change)
		}
	}
	dataRoot, dataErr := openDataRoot(a, false)
	if dataRoot != nil {
		defer func() { _ = dataRoot.Close() }()
	}
	cleanPayload := func(path string, stub bool) {
		if path == "" {
			return
		}
		reportFailure := func(err error) {
			failures = append(failures, err)
			if stub {
				warnings = append(warnings, "Leave an empty file at "+path+" so Nushell can start.")
			} else {
				warnings = append(warnings, "Remove the LeapMux shell file at "+path+" manually.")
			}
		}
		rel, err := shellDataRelPath(a, path)
		if err != nil {
			reportFailure(err)
			return
		}
		if dataRoot == nil {
			if !stub {
				return
			}
		} else {
			info, statErr := dataRoot.Lstat(rel)
			if errors.Is(statErr, os.ErrNotExist) {
				if !stub {
					return
				}
			} else if statErr != nil {
				reportFailure(statErr)
				return
			} else {
				if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
					reportFailure(errors.New("the shell file path is occupied by a non-regular file"))
					return
				}
				if stub && info.Mode().IsRegular() && info.Size() == 0 {
					return
				}
			}
		}
		summary := "Remove shell file"
		if stub {
			summary = "Disable Nushell setup"
		}
		if !dryRun {
			if stub {
				err = writeShellPayloadInRoot(a, path, nil)
			} else {
				err = removeShellPayloadInRoot(a, path)
			}
			if err != nil {
				reportFailure(err)
				return
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: summary, Paths: []string{path}})
	}
	cleanLoader := func(path string) {
		if path == "" {
			return
		}
		reportFailure := func(err error) {
			failures = append(failures, err)
			warnings = append(warnings, "Remove the LeapMux shell file at "+path+" manually.")
		}
		var info os.FileInfo
		var removeFn func() error
		loaderRoot, base, err := openLoaderRoot(path, false)
		if errors.Is(err, os.ErrPermission) {
			info, err = os.Lstat(path)
			removeFn = func() error { return os.Remove(path) }
		} else if err != nil {
			reportFailure(err)
			return
		} else if loaderRoot == nil {
			return
		} else {
			defer func() { _ = loaderRoot.Close() }()
			info, err = loaderRoot.Lstat(base)
			removeFn = func() error { return loaderRoot.Remove(base) }
		}
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil {
			reportFailure(err)
			return
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			reportFailure(errors.New("the shell file path is occupied by a non-regular file"))
			return
		}
		if !dryRun {
			if err := validateDestinationPath(a, path); err != nil {
				reportFailure(err)
				return
			}
			if err := removeFn(); err != nil && !errors.Is(err, os.ErrNotExist) {
				reportFailure(err)
				return
			}
		}
		changes = append(changes, &pb.SetupPlannedChange{Capability: pb.SetupCapability_SETUP_CAPABILITY_TERMINAL, Summary: "Remove shell file", Paths: []string{path}})
	}
	for _, shell := range []pb.SetupShell{pb.SetupShell_SETUP_SHELL_BASH, pb.SetupShell_SETUP_SHELL_ZSH, pb.SetupShell_SETUP_SHELL_FISH, pb.SetupShell_SETUP_SHELL_NUSHELL, pb.SetupShell_SETUP_SHELL_ELVISH, pb.SetupShell_SETUP_SHELL_POWERSHELL} {
		for _, file := range h.shellFiles(a, shell, true, false, nil) {
			dir := filepath.Dir(file.path)
			stub := shell == pb.SetupShell_SETUP_SHELL_NUSHELL && keepDependency[shell]
			rel, relErr := shellDataRelPath(a, file.path)
			dirErr := dataErr
			if dirErr == nil {
				dirErr = relErr
			}
			if dirErr == nil {
				dirErr = checkShellDirInRoot(dataRoot, filepath.Dir(rel))
			}
			if dirErr != nil {
				if stub {
					failures = append(failures, dirErr)
					warnings = append(warnings, "Leave an empty file at "+file.path+" so Nushell can start.")
				}
				if !slices.Contains(warnings, shellDirectoryWarning(dir)) {
					warnings = append(warnings, shellDirectoryWarning(dir))
				}
			} else {
				cleanPayload(file.path, stub)
			}
			if file.loader != "" && (shell != pb.SetupShell_SETUP_SHELL_ELVISH || !keepDependency[shell]) {
				if exact, err := file.readLoader(shell); err == nil && exact {
					cleanLoader(file.loader)
				}
			}
		}
	}
	if !dryRun {
		if dataRoot != nil {
			for _, relDir := range []string{filepath.Join("shell", "completions"), "shell"} {
				if checkShellDirInRoot(dataRoot, relDir) != nil {
					continue
				}
				d, err := dataRoot.Open(relDir)
				if err != nil {
					continue
				}
				entries, readErr := d.ReadDir(1)
				_ = d.Close()
				if (readErr == nil || errors.Is(readErr, io.EOF)) && len(entries) == 0 {
					if err := dataRoot.Remove(relDir); err != nil {
						failures = append(failures, err)
					}
				}
			}
		}
		state.Shells = pendingProfiles
	}
	return changes, warnings, errors.Join(failures...)
}
