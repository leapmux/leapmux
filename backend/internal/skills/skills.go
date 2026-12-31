// Package skills embeds LeapMux's curated Agent Skills catalog and manages
// safe installation, status inspection, drift detection, and Worker startup
// synchronization across standard coding-agent skill directories.
package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/skills/generated/catalog"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/version"
)

// MarkerFileName records LeapMux ownership and the installed per-file hashes
// inside each managed skill directory so upgrades never overwrite user edits.
const MarkerFileName = ".leapmux-skill.json"

// Target identifies one standard coding-agent skill directory target.
type Target string

const (
	TargetAuto        Target = "auto"
	TargetAgents      Target = "agents"
	TargetClaude      Target = "claude"
	TargetCodex       Target = "codex"
	TargetAntigravity Target = "antigravity"
	TargetHermes      Target = "hermes"
)

type targetSpec struct {
	target       Target
	relDirs      []string
	alwaysDetect bool
	probeParent  bool
}

var targetSpecs = []targetSpec{
	{target: TargetAgents, relDirs: []string{".agents", "skills"}, alwaysDetect: true},
	{target: TargetClaude, relDirs: []string{".claude", "skills"}, probeParent: true},
	{target: TargetCodex, relDirs: []string{".codex", "skills"}},
	{target: TargetAntigravity, relDirs: []string{".gemini", "config", "skills"}},
	// Hermes reads ~/.agents/skills only when its configuration lists it.
	{target: TargetHermes, relDirs: []string{".hermes", "skills"}},
}

func (s targetSpec) probePath(targetDir string) string {
	if s.probeParent {
		return filepath.Dir(targetDir)
	}
	return targetDir
}

// StandardTargets returns the supported standard skill targets in display order.
func StandardTargets() []Target {
	out := make([]Target, len(targetSpecs))
	for i, spec := range targetSpecs {
		out[i] = spec.target
	}
	return out
}

// DetectInstalledTargets returns the local standard skill targets detected
// under baseDir in display order. TargetAgents is always included first.
// TargetClaude is included whenever <baseDir>/.claude exists as a directory,
// because Claude Code reads ~/.claude/skills rather than ~/.agents/skills.
// Every other target is included when its own skill directory already exists so existing
// installs stay in sync without creating unused dot-directories on fresh
// machines.
func DetectInstalledTargets(baseDir string) []Target {
	return DiscoverUserTargets(baseDir, os.Getenv)
}

func DiscoverUserTargets(baseDir string, getenv func(string) string) []Target {
	out := make([]Target, 0, len(targetSpecs))
	for _, spec := range targetSpecs {
		if spec.alwaysDetect {
			out = append(out, spec.target)
			continue
		}
		if strings.TrimSpace(baseDir) == "" {
			continue
		}
		dir, err := UserTargetDir(baseDir, spec.target, getenv)
		if err != nil {
			continue
		}
		if isExistingDir(spec.probePath(dir)) {
			out = append(out, spec.target)
		}
	}
	return out
}

// ProbeUserTargetDir reports whether target's discovery path exists on disk
// without following a final symlink. Always-detected targets return (true, nil),
// absent paths and ordinary regular files return (false, nil), and stat errors
// are returned so callers can surface inspection failures.
func ProbeUserTargetDir(target Target, targetDir string) (bool, error) {
	spec, ok := lookupTargetSpec(target)
	if !ok {
		return false, nil
	}
	if spec.alwaysDetect {
		return true, nil
	}
	info, err := os.Lstat(spec.probePath(targetDir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode().IsRegular() {
		return false, nil
	}
	return true, nil
}

func isExistingDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func lookupTargetSpec(target Target) (targetSpec, bool) {
	for _, spec := range targetSpecs {
		if spec.target == target {
			return spec, true
		}
	}
	return targetSpec{}, false
}

func standardTargetNames() string {
	names := make([]string, len(targetSpecs))
	for i, spec := range targetSpecs {
		names[i] = string(spec.target)
	}
	return strings.Join(names, ", ")
}

// Domain error sentinels returned by skill resolution, validation, and disk
// operations. Callers can inspect them with errors.Is.
var (
	ErrSkillModified       = errors.New("skill has local edits")
	ErrSkillUnmanaged      = errors.New("skill is not managed by LeapMux")
	ErrUnsafeSymlink       = errors.New("symlink inside managed skill directory")
	ErrUnknownSkill        = errors.New("unknown skill")
	ErrInvalidTarget       = errors.New("invalid skill target")
	ErrManagedFileTooLarge = errors.New("skill file exceeds maximum size")
)

// maxManagedFileBytes caps the bytes read from one on-disk skill file so an
// oversized local file cannot exhaust memory during inspection or diffing.
const maxManagedFileBytes = 4 << 20 // 4 MiB

// State describes the on-disk installation state of a bundled skill.
type State string

const (
	StateNotInstalled State = "not_installed"
	StateUpToDate     State = "up_to_date"
	StateOutdated     State = "outdated"
	StateModified     State = "modified"
	StateUnmanaged    State = "unmanaged"
	StateNeedsReview  State = "needs_review"
)

// AggregateState rolls up per-target states for one skill by worst-case
// severity: needs_review > unmanaged > modified > outdated > not_installed > up_to_date.
// An empty slice returns StateNotInstalled.
func AggregateState(states []State) State {
	if len(states) == 0 {
		return StateNotInstalled
	}
	worst := StateUpToDate
	worstRank := stateSeverity(worst)
	for _, st := range states {
		if r := stateSeverity(st); r > worstRank {
			worst = st
			worstRank = r
		}
	}
	return worst
}

func stateSeverity(st State) int {
	switch st {
	case StateUpToDate:
		return 0
	case StateNotInstalled:
		return 1
	case StateOutdated:
		return 2
	case StateModified:
		return 3
	case StateUnmanaged:
		return 4
	case StateNeedsReview:
		return 5
	default:
		return 4
	}
}

// SkillFile is one file belonging to a bundled skill directory (for example
// SKILL.md, agents/openai.yaml, or references/review-schemas.md).
type SkillFile struct {
	RelPath     string `json:"rel_path"`
	Content     string `json:"-"`
	ContentHash string `json:"content_hash"`
}

// Skill is one bundled Agent Skill directory (SKILL.md plus optional metadata
// and companion reference files).
type Skill struct {
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	ArgumentHint  string      `json:"argument_hint,omitempty"`
	UserInvocable bool        `json:"user_invocable,omitempty"`
	ContentHash   string      `json:"content_hash"`
	Files         []SkillFile `json:"-"`
	References    []string    `json:"references,omitempty"`
}

// Content returns the bundled SKILL.md document derived from Files.
func (s Skill) Content() string {
	for _, f := range s.Files {
		if f.RelPath == "SKILL.md" {
			return f.Content
		}
	}
	return ""
}

// Body returns SKILL.md without its front matter and without the empty lines
// before its first text. The catalog rejects a skill whose front matter does
// not parse, so Body has no error to report.
func (s Skill) Body() string {
	_, body, _ := splitFrontmatter(s.Content())
	return strings.TrimLeft(body, "\n")
}

// Reference looks up one companion Markdown reference under references/.
// It accepts a bare name ("review-schemas"), filename ("review-schemas.md"),
// or relative path ("references/review-schemas.md").
func (s Skill) Reference(name string) (SkillFile, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "references/")
	norm = strings.TrimSuffix(norm, ".md")
	if norm == "" || norm == "." || norm == ".." || strings.Contains(norm, "/") {
		return SkillFile{}, false
	}
	want := "references/" + norm + ".md"
	for _, f := range s.Files {
		if f.RelPath == want {
			return f, true
		}
	}
	return SkillFile{}, false
}

// SkillStatus reports a bundled skill's installation state in one directory.
type SkillStatus struct {
	InspectErr       error    `json:"-"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	State            State    `json:"state"`
	InstalledVersion string   `json:"installed_version,omitempty"`
	BundledVersion   string   `json:"bundled_version"`
	Path             string   `json:"path"`
	References       []string `json:"references,omitempty"`
}

type Marker struct {
	Name           string            `json:"name"`
	ManagedBy      string            `json:"managed_by"`
	Version        string            `json:"version"`
	ContentHash    string            `json:"content_hash"`
	Files          map[string]string `json:"files,omitempty"`
	FileIdentities map[string]string `json:"file_identities,omitempty"`
}

type frontmatter struct {
	Name          string `yaml:"name"`
	Description   string `yaml:"description"`
	ArgumentHint  string `yaml:"argument-hint"`
	UserInvocable *bool  `yaml:"user-invocable"`
}

func (f frontmatter) isUserInvocable() bool {
	if f.UserInvocable == nil {
		return true
	}
	return *f.UserInvocable
}

var loadBundledSkills = sync.OnceValue(loadCatalog)

func cloneSkill(s Skill) Skill {
	s.Files = slices.Clone(s.Files)
	s.References = slices.Clone(s.References)
	return s
}

// Catalog returns a copy of all bundled skills in canonical order (`leapmux`
// first, then alphabetical).
func Catalog() []Skill {
	src := loadBundledSkills()
	out := make([]Skill, len(src))
	for i, s := range src {
		out[i] = cloneSkill(s)
	}
	return out
}

// Lookup finds one bundled skill by exact name.
func Lookup(name string) (Skill, bool) {
	want := strings.TrimSpace(name)
	for _, s := range loadBundledSkills() {
		if s.Name == want {
			return cloneSkill(s), true
		}
	}
	return Skill{}, false
}

// Names returns the canonical list of bundled skill names.
func Names() []string {
	src := loadBundledSkills()
	out := make([]string, len(src))
	for i, s := range src {
		out[i] = s.Name
	}
	return out
}

// BundledVersion returns the CLI/Worker version stamped into skill markers.
func BundledVersion() string {
	v := strings.TrimSpace(version.Value)
	if v == "" {
		return "dev"
	}
	return v
}

func walkSkillFiles(fsys fs.FS, root string, fn func(rel string, data []byte) error) error {
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel := p
		if root != "." {
			rel = strings.TrimPrefix(p, root+"/")
		}
		data, rErr := fs.ReadFile(fsys, p)
		if rErr != nil {
			return rErr
		}
		return fn(rel, data)
	})
}

func loadCatalog() []Skill {
	entries, err := fs.ReadDir(catalog.FS, "files")
	if err != nil {
		panic(fmt.Sprintf("skills: read catalog dir: %v", err))
	}
	out := make([]Skill, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dirName := e.Name()
		skillRoot := path.Join("files", dirName)
		skillMDPath := path.Join(skillRoot, "SKILL.md")
		rawSkillMD, err := catalog.FS.ReadFile(skillMDPath)
		if err != nil {
			panic(fmt.Sprintf("skills: read %s: %v", skillMDPath, err))
		}
		fm, err := parseFrontmatter(rawSkillMD)
		if err != nil {
			panic(fmt.Sprintf("skills: parse %s: %v", skillMDPath, err))
		}
		if fm.Name != dirName {
			panic(fmt.Sprintf("skills: %s frontmatter name %q != dir %q", skillMDPath, fm.Name, dirName))
		}

		var files []SkillFile
		var refs []string
		err = walkSkillFiles(catalog.FS, skillRoot, func(rel string, data []byte) error {
			files = append(files, SkillFile{
				RelPath:     rel,
				Content:     string(data),
				ContentHash: sha256Hex(data),
			})
			if strings.HasPrefix(rel, "references/") && strings.HasSuffix(rel, ".md") {
				refName := strings.TrimSuffix(strings.TrimPrefix(rel, "references/"), ".md")
				if !strings.Contains(refName, "/") {
					refs = append(refs, refName)
				}
			}
			return nil
		})
		if err != nil {
			panic(fmt.Sprintf("skills: walk %s: %v", skillRoot, err))
		}
		slices.SortFunc(files, func(a, b SkillFile) int {
			return strings.Compare(a.RelPath, b.RelPath)
		})
		slices.Sort(refs)

		out = append(out, Skill{
			Name:          fm.Name,
			Description:   strings.TrimSpace(fm.Description),
			ArgumentHint:  strings.TrimSpace(fm.ArgumentHint),
			UserInvocable: fm.isUserInvocable(),
			ContentHash:   bundleHash(files),
			Files:         files,
			References:    refs,
		})
	}
	slices.SortFunc(out, func(a, b Skill) int {
		if a.Name == "leapmux" && b.Name != "leapmux" {
			return -1
		}
		if b.Name == "leapmux" && a.Name != "leapmux" {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func bundleHash(files []SkillFile) string {
	h := sha256.New()
	for _, f := range files {
		_, _ = h.Write([]byte(f.RelPath))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(f.ContentHash))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// splitFrontmatter cuts a SKILL.md document at the two "---" lines that hold
// its front matter. It drops a byte order mark, and both parts have LF line
// endings.
func splitFrontmatter(document string) (header, body string, err error) {
	text := strings.TrimPrefix(document, "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) < 2 || strings.TrimRight(lines[0], " \t") != "---" {
		return "", "", errors.New("missing YAML frontmatter")
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == "---" {
			return strings.Join(lines[1:i], "\n"), strings.Join(lines[i+1:], "\n"), nil
		}
	}
	return "", "", errors.New("unterminated YAML frontmatter")
}

func parseFrontmatter(raw []byte) (frontmatter, error) {
	header, _, err := splitFrontmatter(string(raw))
	if err != nil {
		return frontmatter{}, err
	}
	var fm frontmatter
	dec := yaml.NewDecoder(strings.NewReader(header))
	dec.KnownFields(true)
	if err := dec.Decode(&fm); err != nil {
		return frontmatter{}, err
	}
	if strings.TrimSpace(fm.Name) == "" {
		return frontmatter{}, errors.New("missing frontmatter name")
	}
	if strings.TrimSpace(fm.Description) == "" {
		return frontmatter{}, errors.New("missing frontmatter description")
	}
	return fm, nil
}

// NormalizeTarget validates a standard target token ("agents", "claude",
// "codex", "antigravity", "hermes").
func NormalizeTarget(raw string) (Target, error) {
	t := Target(strings.ToLower(strings.TrimSpace(raw)))
	spec, ok := lookupTargetSpec(t)
	if !ok {
		return "", fmt.Errorf("%w: unknown skill target %q (expected one of: %s)", ErrInvalidTarget, raw, standardTargetNames())
	}
	return spec.target, nil
}

// NormalizeTargets validates and deduplicates standard targets in first-seen order.
func NormalizeTargets(raw []string) ([]Target, error) {
	out := make([]Target, 0, len(raw))
	for _, item := range raw {
		norm, err := NormalizeTarget(item)
		if err != nil {
			return nil, err
		}
		out = appendUnique(out, norm)
	}
	return out, nil
}

// ResolveStandardTargetDir resolves one validated standard Target against a
// non-empty baseDir via the target registry.
func ResolveStandardTargetDir(baseDir string, target Target) (string, error) {
	return UserTargetDir(baseDir, target, os.Getenv)
}

// UserTargetDir applies a harness's user configuration on the destination.
func UserTargetDir(baseDir string, target Target, getenv func(string) string) (string, error) {
	if target == TargetClaude {
		if cfg := getenv("CLAUDE_CONFIG_DIR"); cfg != "" {
			if !filepath.IsAbs(cfg) {
				return "", errors.New("CLAUDE_CONFIG_DIR must specify an absolute user configuration directory")
			}
			return filepath.Join(cfg, "skills"), nil
		}
	}
	if target == TargetHermes {
		if home := strings.TrimSpace(getenv("HERMES_HOME")); home != "" {
			if !filepath.IsAbs(home) {
				return "", errors.New("HERMES_HOME must specify an absolute directory")
			}
			return filepath.Join(home, "skills"), nil
		}
		// Hermes's default home is elsewhere on Windows.
		if local := strings.TrimSpace(getenv("LOCALAPPDATA")); runtime.GOOS == "windows" && local != "" {
			return filepath.Join(local, "hermes", "skills"), nil
		}
	}
	return standardTargetDir(baseDir, target)
}

func standardTargetDir(baseDir string, target Target) (string, error) {
	spec, ok := lookupTargetSpec(target)
	if !ok {
		return "", fmt.Errorf("%w: unknown skill target %q (expected one of: %s)", ErrInvalidTarget, target, standardTargetNames())
	}
	if strings.TrimSpace(baseDir) == "" {
		return "", errors.New("base directory is empty")
	}
	parts := make([]string, 0, 1+len(spec.relDirs))
	parts = append(parts, baseDir)
	parts = append(parts, spec.relDirs...)
	return filepath.Join(parts...), nil
}

// IsCustomTarget reports whether raw uses the local "dir:<path>" target prefix.
func IsCustomTarget(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), "dir:")
}

// ResolveLocalTargetDir resolves a local target ("agents", "claude", "codex",
// "antigravity", "hermes", or "dir:<path>") relative to baseDir for standard
// targets or CWD/home for "dir:<path>". It returns the resolved directory path and a
// normalized display label.
func ResolveLocalTargetDir(baseDir, raw string) (dir string, label string, err error) {
	return resolveLocalTargetDir(baseDir, raw, os.Getenv)
}

func resolveLocalTargetDir(baseDir, raw string, getenv func(string) string) (dir string, label string, err error) {
	trimmed := strings.TrimSpace(raw)
	if custom, ok := strings.CutPrefix(trimmed, "dir:"); ok {
		custom = strings.TrimSpace(custom)
		if custom == "" {
			return "", "", fmt.Errorf(`%w: "dir:" target needs a directory path`, ErrInvalidTarget)
		}
		if custom == "~" || strings.HasPrefix(custom, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(custom, `~\`)) {
			home, hErr := os.UserHomeDir()
			if hErr != nil {
				return "", "", fmt.Errorf("resolve home directory for %q: %w", raw, hErr)
			}
			custom = pathutil.ExpandHome(custom, home)
		}
		label = "dir:" + filepath.Clean(custom)
		dir, err = filepath.Abs(custom)
		if err != nil {
			return "", "", fmt.Errorf("resolve skill directory %q: %w", custom, err)
		}
		return dir, label, nil
	}
	norm, err := NormalizeTarget(trimmed)
	if err != nil {
		return "", "", err
	}
	dir, err = UserTargetDir(baseDir, norm, getenv)
	if err != nil {
		return "", "", err
	}
	return dir, string(norm), nil
}

// ResolveLocalTargetDirs validates every local target in raw upfront, expands
// TargetAuto ("auto") via DetectInstalledTargets(baseDir), resolves each
// directory path, and deduplicates resolved paths using pathutil.SamePath while
// preserving first-seen order.
func ResolveLocalTargetDirs(baseDir string, raw []string) (dirs []string, labels []string, err error) {
	return resolveLocalTargetDirs(baseDir, raw, os.Getenv)
}

// ResolveProjectTargetDirs keeps project skill directories under the selected
// repository even when the user's harness configuration lives elsewhere.
func ResolveProjectTargetDirs(baseDir string, raw []string) ([]string, []string, error) {
	return resolveLocalTargetDirs(baseDir, raw, func(string) string { return "" })
}

// ResolveSkillRoot resolves symlinks at or above a skill target directory while
// rejecting dangling symlinks and non-directory targets. Missing trailing
// components are preserved on top of the resolved deepest existing ancestor so
// a target inside a symlinked config directory (for example
// ~/.claude -> ~/dotfiles/claude before ~/.claude/skills exists) resolves
// cleanly. Symlinks below the returned root (inside a managed skill directory)
// are never followed here.
func ResolveSkillRoot(targetPath string) (string, error) {
	cleaned := filepath.Clean(targetPath)
	if !filepath.IsAbs(cleaned) {
		return "", errors.New("the skill directory must be absolute")
	}
	cur := cleaned
	var suffix []string
	for {
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				resolved, evalErr := filepath.EvalSymlinks(cur)
				if evalErr != nil {
					return "", fmt.Errorf("%w: %s", ErrUnsafeSymlink, cur)
				}
				targetInfo, statErr := os.Stat(resolved)
				if statErr != nil {
					return "", fmt.Errorf("inspect skills directory %s: %w", targetPath, statErr)
				}
				if !targetInfo.IsDir() {
					return "", fmt.Errorf("skills directory %s is not a directory", targetPath)
				}
				return joinSkillRootSuffix(resolved, suffix), nil
			}
			if !info.IsDir() {
				return "", fmt.Errorf("skills directory %s is not a directory", targetPath)
			}
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", fmt.Errorf("resolve skills directory %s: %w", targetPath, evalErr)
			}
			return joinSkillRootSuffix(resolved, suffix), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect skills directory %s: %w", targetPath, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned, nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func joinSkillRootSuffix(base string, reversed []string) string {
	if len(reversed) == 0 {
		return base
	}
	parts := make([]string, 0, 1+len(reversed))
	parts = append(parts, base)
	for _, r := range slices.Backward(reversed) {
		parts = append(parts, r)
	}
	return filepath.Join(parts...)
}

func resolveLocalTargetDirs(baseDir string, raw []string, getenv func(string) string) (dirs []string, labels []string, err error) {
	dirs = make([]string, 0, len(raw))
	canonDirs := make([]string, 0, len(raw))
	labels = make([]string, 0, len(raw))
	appendResolved := func(dir, label string) {
		canon := dir
		if resolved, rErr := ResolveSkillRoot(dir); rErr == nil {
			canon = resolved
		}
		for i, existing := range dirs {
			if pathutil.SamePath(existing, dir) || pathutil.SamePath(canonDirs[i], canon) {
				return
			}
		}
		dirs = append(dirs, dir)
		canonDirs = append(canonDirs, canon)
		labels = append(labels, label)
	}
	for _, item := range raw {
		if strings.EqualFold(strings.TrimSpace(item), string(TargetAuto)) {
			for _, detected := range DiscoverUserTargets(baseDir, getenv) {
				dir, rErr := UserTargetDir(baseDir, detected, getenv)
				if rErr != nil {
					return nil, nil, rErr
				}
				appendResolved(dir, string(detected))
			}
			continue
		}
		dir, label, rErr := resolveLocalTargetDir(baseDir, item, getenv)
		if rErr != nil {
			return nil, nil, rErr
		}
		appendResolved(dir, label)
	}
	return dirs, labels, nil
}

func validateTargetDir(targetDir string) error {
	fi, err := os.Stat(targetDir)
	if err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("skills directory %s is not a directory", targetDir)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect skills directory %s: %w", targetDir, err)
	}
	return nil
}

func openSkillRoot(targetRoot *os.Root, skillName string) (skillRoot *os.Root, exists bool, err error) {
	fi, err := targetRoot.Lstat(skillName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	fullPath := filepath.Join(targetRoot.Name(), skillName)
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, true, fmt.Errorf("%w: %s", ErrUnsafeSymlink, fullPath)
	}
	if !fi.IsDir() {
		return nil, true, fmt.Errorf("%w: non-directory skill path %s", ErrSkillUnmanaged, fullPath)
	}
	parent, err := targetRoot.Open(".")
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = parent.Close() }()
	verified, err := setupfs.OpenEntry(parent, skillName, true)
	if err != nil {
		return nil, true, fmt.Errorf("%w: %s: %w", ErrUnsafeSymlink, fullPath, err)
	}
	defer func() { _ = verified.Close() }()
	info, err := verified.Stat()
	if err != nil {
		return nil, true, err
	}
	if !os.SameFile(fi, info) {
		return nil, true, fmt.Errorf("%w: directory changed at %s", ErrUnsafeSymlink, fullPath)
	}
	skillRoot, err = targetRoot.OpenRoot(skillName)
	if err != nil {
		return nil, true, err
	}
	opened, err := skillRoot.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = skillRoot.Close()
		return nil, true, fmt.Errorf("%w: directory changed at %s", ErrUnsafeSymlink, fullPath)
	}
	return skillRoot, true, nil

}

func cleanManagedRelPath(rel string) (string, error) {
	clean := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", fmt.Errorf("invalid managed skill path %q", rel)
	}
	if !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", fmt.Errorf("invalid managed skill path %q", rel)
	}
	return clean, nil
}

// checkSafeManagedInRoot verifies that rel is a clean local relative path
// inside skillRoot and that no intermediate directory or leaf entry (when
// present) is a symlink (including in-root relative symlinks) or has the wrong
// file type. It returns the clean OS-native relative path inside skillRoot.
func checkSafeManagedInRoot(skillRoot *os.Root, rel string) (string, error) {
	clean, err := cleanManagedRelPath(rel)
	if err != nil {
		return "", err
	}
	parts := strings.Split(clean, "/")
	cur := ""
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		fi, err := skillRoot.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return "", err
		}
		fullPath := filepath.Join(skillRoot.Name(), cur)
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %s", ErrUnsafeSymlink, fullPath)
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return "", fmt.Errorf("%w: expected directory at %s", ErrSkillUnmanaged, fullPath)
		}
		if i == len(parts)-1 && !fi.Mode().IsRegular() {
			return "", fmt.Errorf("%w: expected regular file at %s", ErrSkillUnmanaged, fullPath)
		}
	}
	return filepath.FromSlash(clean), nil
}

func readSafeManagedInRoot(skillRoot *os.Root, rel string) ([]byte, error) {
	raw, _, err := readManagedInRoot(skillRoot, rel, "")
	return raw, err
}

var errSkillIdentityUnverified = errors.New("cannot verify the managed skill file identity")

func readManagedInRoot(skillRoot *os.Root, rel, expectedIdentity string) ([]byte, bool, error) {
	osRel, err := checkSafeManagedInRoot(skillRoot, rel)
	if err != nil {
		return nil, false, err
	}
	f, err := setupfs.OpenRegular(skillRoot, osRel)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	replaced := false
	if expectedIdentity != "" {
		identity, err := setupfs.InspectIdentity(f)
		if err != nil {
			return nil, false, errors.Join(errSkillIdentityUnverified, err)
		}
		if identity.Links != 1 {
			return nil, false, errSkillIdentityUnverified
		}
		replaced = identity.Object != expectedIdentity
	}
	if fi.Size() > maxManagedFileBytes {
		return nil, replaced, fmt.Errorf("%w: %s (%d bytes > %d)", ErrManagedFileTooLarge, filepath.Join(skillRoot.Name(), osRel), fi.Size(), maxManagedFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxManagedFileBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxManagedFileBytes {
		return nil, replaced, fmt.Errorf("%w: %s (> %d bytes)", ErrManagedFileTooLarge, filepath.Join(skillRoot.Name(), osRel), maxManagedFileBytes)
	}
	return data, replaced, nil
}

var errInvalidSkillMarker = errors.New("invalid skill marker")

func readSkillMarkerInRoot(skillRoot *os.Root, wantName string) (*Marker, error) {
	raw, err := readSafeManagedInRoot(skillRoot, MarkerFileName)
	if err != nil {
		return nil, err
	}
	marker, err := DecodeMarker(raw, wantName)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidSkillMarker, err)
	}
	return marker, nil
}

func DecodeMarker(raw []byte, wantName string) (*Marker, error) {
	var m Marker
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m.ManagedBy != "leapmux" {
		return nil, fmt.Errorf("%w: invalid marker owner", ErrSkillUnmanaged)
	}
	if m.Name == "" || (wantName != "" && m.Name != wantName) {
		return nil, fmt.Errorf("%w: mismatched marker skill name %q", ErrSkillUnmanaged, m.Name)
	}
	if len(m.Files) == 0 {
		return nil, fmt.Errorf("%w: empty skill marker manifest", ErrSkillUnmanaged)
	}
	for rel := range m.Files {
		clean, cleanErr := cleanManagedRelPath(rel)
		if cleanErr != nil || clean != rel || clean == MarkerFileName {
			return nil, fmt.Errorf("%w: invalid marker file path %q", ErrSkillUnmanaged, rel)
		}
	}
	return &m, nil
}

func defaultSkillStatus(targetDir string, s Skill) SkillStatus {
	return SkillStatus{
		Name:           s.Name,
		Description:    s.Description,
		State:          StateNotInstalled,
		BundledVersion: BundledVersion(),
		Path:           filepath.Join(targetDir, s.Name, "SKILL.md"),
		References:     slices.Clone(s.References),
	}
}

type skillInspection struct {
	status     SkillStatus
	marker     *Marker
	diskBytes  map[string][]byte
	diskHashes map[string]string
}

func skillTreeHasEntries(root *os.Root, s Skill) (bool, error) {
	parents := map[string]bool{}
	for _, f := range s.Files {
		for p := path.Dir(f.RelPath); p != "."; p = path.Dir(p) {
			parents[p] = true
		}
	}
	present := false
	err := fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name != "." && (!e.IsDir() || !parents[name]) {
			present = true
			return fs.SkipAll
		}
		return nil
	})
	return present, err
}

func inspectSkillRootDetailed(skillRoot *os.Root, s Skill, st SkillStatus, retainBytes bool) skillInspection {
	entries, readDirErr := fs.ReadDir(skillRoot.FS(), ".")
	if readDirErr != nil {
		st.InspectErr = readDirErr
		st.State = StateUnmanaged
		return skillInspection{status: st}
	}
	if len(entries) == 0 {
		return skillInspection{status: st}
	}

	marker, markerErr := readSkillMarkerInRoot(skillRoot, s.Name)
	if markerErr != nil {
		switch {
		case errors.Is(markerErr, os.ErrNotExist):
			present, err := skillTreeHasEntries(skillRoot, s)
			if err == nil && !present {
				return skillInspection{status: st}
			}
			st.InspectErr = err
		case !errors.Is(markerErr, errInvalidSkillMarker):
			st.InspectErr = markerErr
		}
		st.State = StateUnmanaged
		if st.InspectErr != nil {
			return skillInspection{status: st}
		}
	}

	var trackedFiles, identities map[string]string
	if marker != nil {
		trackedFiles = marker.Files
		identities = marker.FileIdentities
	}

	// Scan every bundled file without returning early on hash/missing mismatch
	// so any unsafe symlink or non-regular file always classifies as unmanaged.
	bundleMatches := true
	newFileConflict := false
	replaced := false
	diskHashes := make(map[string]string, len(s.Files))
	var diskBytes map[string][]byte
	if retainBytes {
		diskBytes = make(map[string][]byte, len(s.Files))
	}
	for _, f := range s.Files {
		raw, differentObject, err := readManagedInRoot(skillRoot, f.RelPath, identities[f.RelPath])
		replaced = replaced || differentObject
		_, tracked := trackedFiles[f.RelPath]
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				st.InspectErr = err
			}
			if errors.Is(err, errSkillIdentityUnverified) {
				st.State = StateNeedsReview
				return skillInspection{status: st, marker: marker, diskBytes: diskBytes}
			}
			if errors.Is(err, ErrUnsafeSymlink) || errors.Is(err, ErrSkillUnmanaged) {
				st.State = StateUnmanaged
				return skillInspection{status: st, marker: marker, diskBytes: diskBytes}
			}
			bundleMatches = false
			if errors.Is(err, ErrManagedFileTooLarge) && !tracked {
				newFileConflict = true
			}
			continue
		}
		if retainBytes {
			diskBytes[f.RelPath] = raw
		}
		if marker == nil {
			continue
		}
		h := sha256Hex(raw)
		diskHashes[f.RelPath] = h
		if h != f.ContentHash {
			bundleMatches = false
			if !tracked {
				newFileConflict = true
			}
		}
	}

	if marker == nil {
		return skillInspection{status: st, diskBytes: diskBytes, diskHashes: diskHashes}
	}

	st.InstalledVersion = marker.Version
	// Distinguish local edits from upstream bundle updates across every tracked
	// file. Scan all entries in sorted order so classification and errors are
	// deterministic and unsafe paths return unmanaged.
	modified := false
	for _, rel := range slices.Sorted(maps.Keys(marker.Files)) {
		wantHash := marker.Files[rel]
		cleanRel, cleanErr := cleanManagedRelPath(rel)
		if cleanErr != nil {
			st.State = StateUnmanaged
			return skillInspection{status: st, marker: marker, diskBytes: diskBytes, diskHashes: diskHashes}
		}
		if h, ok := diskHashes[cleanRel]; ok {
			if h != wantHash {
				modified = true
			}
			continue
		}
		raw, differentObject, err := readManagedInRoot(skillRoot, cleanRel, marker.FileIdentities[cleanRel])
		replaced = replaced || differentObject
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				st.InspectErr = err
			}
			if errors.Is(err, errSkillIdentityUnverified) {
				st.State = StateNeedsReview
				return skillInspection{status: st, marker: marker, diskBytes: diskBytes, diskHashes: diskHashes}
			}
			if errors.Is(err, ErrUnsafeSymlink) || errors.Is(err, ErrSkillUnmanaged) {
				st.State = StateUnmanaged
				return skillInspection{status: st, marker: marker, diskBytes: diskBytes, diskHashes: diskHashes}
			}
			modified = true
			continue
		}
		if retainBytes {
			diskBytes[cleanRel] = raw
		}
		h := sha256Hex(raw)
		diskHashes[cleanRel] = h
		if h != wantHash {
			modified = true
		}
	}
	if replaced || modified || newFileConflict {
		st.State = StateModified
		return skillInspection{status: st, marker: marker, diskBytes: diskBytes, diskHashes: diskHashes}
	}
	if bundleMatches {
		st.State = StateUpToDate
		return skillInspection{status: st, marker: marker, diskBytes: diskBytes, diskHashes: diskHashes}
	}
	st.State = StateOutdated
	return skillInspection{status: st, marker: marker, diskBytes: diskBytes, diskHashes: diskHashes}
}

func inspectInTargetRoot(targetRoot *os.Root, targetDir string, s Skill) skillInspection {
	st := defaultSkillStatus(targetDir, s)
	if targetRoot == nil {
		return skillInspection{status: st}
	}
	skillRoot, exists, dirErr := openSkillRoot(targetRoot, s.Name)
	if dirErr != nil {
		st.InspectErr = dirErr
		st.State = StateUnmanaged
		return skillInspection{status: st}
	}
	if !exists {
		return skillInspection{status: st}
	}
	defer func() { _ = skillRoot.Close() }()
	return inspectSkillRootDetailed(skillRoot, s, st, false)
}

// InspectOne returns the installation status of one bundled skill in targetDir.
func InspectOne(targetDir string, s Skill) SkillStatus {
	targetRoot, err := os.OpenRoot(targetDir)
	if err != nil {
		st := defaultSkillStatus(targetDir, s)
		if !errors.Is(err, os.ErrNotExist) {
			st.InspectErr = err
			st.State = StateUnmanaged
		}
		return st
	}
	defer func() { _ = targetRoot.Close() }()
	return inspectInTargetRoot(targetRoot, targetDir, s).status
}

// InspectAll returns the status of every bundled skill in targetDir.
func InspectAll(targetDir string) []SkillStatus {
	targetRoot, err := os.OpenRoot(targetDir)
	if err != nil {
		state := StateNotInstalled
		if !errors.Is(err, os.ErrNotExist) {
			state = StateUnmanaged
		}
		src := loadBundledSkills()
		out := make([]SkillStatus, 0, len(src))
		for _, s := range src {
			st := defaultSkillStatus(targetDir, s)
			st.State = state
			out = append(out, st)
		}
		return out
	}
	defer func() { _ = targetRoot.Close() }()
	return InspectAtRoot(targetRoot, targetDir)
}

// InspectAtRoot reads status from a caller-verified directory. A missing root
// produces absent rows for the catalog.
func InspectAtRoot(targetRoot *os.Root, targetDir string) []SkillStatus {
	src := loadBundledSkills()
	out := make([]SkillStatus, 0, len(src))
	for _, s := range src {
		out = append(out, inspectInTargetRoot(targetRoot, targetDir, s).status)
	}
	return out
}

// Options controls Install and Uninstall behavior.
type Options struct {
	// CheckWriteParent checks each parent where an install writes or retires a file.
	CheckWriteParent      func(string) error
	RemoveModifiedTracked bool
	ChangedFiles          *[]ChangedFile
	// Strict enables transactional setup semantics: propagate inspection errors
	// and non-missing marker read errors, fail on retired-file removal errors,
	// defer empty-parent pruning until all file mutations succeed, and return
	// *PruneError if directory cleanup fails.
	Strict        bool
	Force         bool
	SkipProtected bool
	DryRun        bool
}

// Action describes the per-skill result of Install or Uninstall.
type Action string

const (
	ActionInstalled        Action = "installed"
	ActionUpdated          Action = "updated"
	ActionUnchanged        Action = "unchanged"
	ActionSkippedModified  Action = "skipped_modified"
	ActionSkippedUnmanaged Action = "skipped_unmanaged"
	ActionRemoved          Action = "removed"
	ActionNotInstalled     Action = "not_installed"
	ActionFailed           Action = "failed"
	ActionNotStarted       Action = "not_started"
)

// InstallOutcome reports what Install or Uninstall did for one skill.
type InstallOutcome struct {
	Name   string `json:"name"`
	Action Action `json:"action"`
	Path   string `json:"path"`
}

type installPlan struct {
	changedFiles *[]ChangedFile
	skill        Skill
	action       Action
	path         string
	strict       bool
	needsWrite   bool
}

func planInstall(targetDir string, names []string, opts Options) ([]installPlan, bool, error) {
	selected, err := resolveSkillList(names)
	if err != nil {
		return nil, false, err
	}
	if err := validateTargetDir(targetDir); err != nil {
		return nil, false, err
	}

	var targetRoot *os.Root
	openedRoot, openErr := os.OpenRoot(targetDir)
	if openErr == nil {
		targetRoot = openedRoot
		defer func() { _ = targetRoot.Close() }()
	} else if !errors.Is(openErr, os.ErrNotExist) {
		return nil, false, fmt.Errorf("open skills directory %s: %w", targetDir, openErr)
	}

	plans := make([]installPlan, 0, len(selected))
	anyWrite := false
	for _, s := range selected {
		inspection := inspectInTargetRoot(targetRoot, targetDir, s)
		st := inspection.status
		if opts.Strict && st.InspectErr != nil {
			return nil, false, st.InspectErr
		}
		p := installPlan{
			changedFiles: opts.ChangedFiles,
			skill:        s,
			path:         st.Path,
			strict:       opts.Strict,
		}
		switch st.State {
		case StateUpToDate:
			p.action = ActionUnchanged
		case StateModified:
			if opts.Force {
				p.action = ActionUpdated
				p.needsWrite = true
			} else if opts.SkipProtected {
				p.action = ActionSkippedModified
			} else {
				return nil, false, fmt.Errorf("skill %q at %s: %w", s.Name, st.Path, ErrSkillModified)
			}
		case StateNeedsReview:
			return nil, false, fmt.Errorf("review skill %q at %s: %w", s.Name, st.Path, ErrUnsafeSymlink)
		case StateUnmanaged:
			if opts.Force {
				p.action = ActionUpdated
				p.needsWrite = true
			} else if opts.SkipProtected {
				p.action = ActionSkippedUnmanaged
			} else {
				return nil, false, fmt.Errorf("skill %q at %s: %w", s.Name, st.Path, ErrSkillUnmanaged)
			}
		case StateOutdated:
			p.action = ActionUpdated
			p.needsWrite = true
		case StateNotInstalled:
			p.action = ActionInstalled
			p.needsWrite = true
		}
		if p.needsWrite {
			if err := preflightWriteSkillInTargetRoot(targetRoot, targetDir, s, inspection.marker, inspection.diskHashes, opts.CheckWriteParent); err != nil {
				return nil, false, err
			}
			anyWrite = true
		}
		plans = append(plans, p)
	}
	return plans, anyWrite, nil
}

func executeInstall(targetDir string, plans []installPlan, anyWrite bool) ([]InstallOutcome, error) {
	if anyWrite {
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return nil, fmt.Errorf("create skills directory %s: %w", targetDir, err)
		}
	}
	outcomes := make([]InstallOutcome, 0, len(plans))
	for _, p := range plans {
		if p.needsWrite {
			if err := writeSkillFiles(targetDir, p.skill, p.strict, p.changedFiles); err != nil {
				return nil, err
			}
		}
		outcomes = append(outcomes, InstallOutcome{Name: p.skill.Name, Action: p.action, Path: p.path})
	}
	return outcomes, nil
}

func plannedOutcomes[T interface {
	plannedOutcome() InstallOutcome
}](plans []T) []InstallOutcome {
	outcomes := make([]InstallOutcome, 0, len(plans))
	for _, p := range plans {
		outcomes = append(outcomes, p.plannedOutcome())
	}
	return outcomes
}

func (p installPlan) plannedOutcome() InstallOutcome {
	return InstallOutcome{Name: p.skill.Name, Action: p.action, Path: p.path}
}

func (p uninstallPlan) plannedOutcome() InstallOutcome {
	return InstallOutcome{Name: p.skill.Name, Action: p.action, Path: p.path}
}

// Install writes the requested bundled skills into targetDir. When opts.Force
// is false, locally modified or unmanaged skills return an error unless
// opts.SkipProtected is true, in which case they are skipped. When opts.DryRun
// is true, preflight runs and planned outcomes are returned without mutating disk.
// All skills in the batch pass preflight validation before any disk mutation runs.
func Install(targetDir string, names []string, opts Options) ([]InstallOutcome, error) {
	plans, anyWrite, err := planInstall(targetDir, names, opts)
	if err != nil {
		return nil, err
	}
	if opts.DryRun {
		return plannedOutcomes(plans), nil
	}
	return executeInstall(targetDir, plans, anyWrite)
}

func applyTargets[P any](
	dirs []string,
	names []string,
	plan func(dir string) (P, error),
	exec func(dir string, p P) ([]InstallOutcome, error),
) ([][]InstallOutcome, error) {
	if _, err := resolveSkillList(names); err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	planned := make([]P, len(dirs))
	for i, dir := range dirs {
		p, err := plan(dir)
		if err != nil {
			return nil, err
		}
		planned[i] = p
	}
	results := make([][]InstallOutcome, len(dirs))
	for i, dir := range dirs {
		outcomes, err := exec(dir, planned[i])
		if err != nil {
			return nil, err
		}
		results[i] = outcomes
	}
	return results, nil
}

// InstallTargets installs the requested bundled skills across all dirs,
// preflighting every target directory before mutating any directory on disk.
// A conflict or safety error in a later target therefore leaves earlier targets
// untouched. The returned slice aligns one-to-one with dirs.
func InstallTargets(dirs []string, names []string, opts Options) ([][]InstallOutcome, error) {
	type installTargetPlan struct {
		plans    []installPlan
		anyWrite bool
	}
	return applyTargets(dirs, names,
		func(dir string) (installTargetPlan, error) {
			plans, anyWrite, err := planInstall(dir, names, opts)
			return installTargetPlan{plans: plans, anyWrite: anyWrite}, err
		},
		func(dir string, p installTargetPlan) ([]InstallOutcome, error) {
			if opts.DryRun {
				return plannedOutcomes(p.plans), nil
			}
			return executeInstall(dir, p.plans, p.anyWrite)
		},
	)
}

type uninstallPlan struct {
	changedFiles *[]ChangedFile
	skill        Skill
	action       Action
	path         string
	strict       bool
	remove       bool
	forceRemove  bool
	managedRels  []string
}

func planUninstallOne(targetRoot *os.Root, targetDir string, s Skill, opts Options) (uninstallPlan, error) {
	skillDir := filepath.Join(targetDir, s.Name)
	st := defaultSkillStatus(targetDir, s)

	skillRoot, exists, statErr := openSkillRoot(targetRoot, s.Name)
	if statErr != nil {
		if opts.SkipProtected && !opts.Force {
			return uninstallPlan{skill: s, action: ActionSkippedUnmanaged, path: st.Path}, nil
		}
		return uninstallPlan{}, fmt.Errorf("refusing to remove %s: %w", skillDir, statErr)
	}
	if !exists {
		return uninstallPlan{skill: s, action: ActionNotInstalled, path: st.Path}, nil
	}
	defer func() { _ = skillRoot.Close() }()

	st = inspectSkillRootDetailed(skillRoot, s, st, false).status
	if opts.Strict && st.InspectErr != nil {
		return uninstallPlan{}, st.InspectErr
	}
	switch st.State {
	case StateNotInstalled:
		return uninstallPlan{skill: s, action: ActionNotInstalled, path: st.Path}, nil
	case StateModified:
		if opts.RemoveModifiedTracked {
			return planTrackedRemoval(skillRoot, s, st, opts.Strict, opts.ChangedFiles)
		}
		if !opts.Force {
			if opts.SkipProtected {
				return uninstallPlan{skill: s, action: ActionSkippedModified, path: st.Path}, nil
			}
			return uninstallPlan{}, fmt.Errorf("skill %q at %s: %w", s.Name, st.Path, ErrSkillModified)
		}
		return uninstallPlan{skill: s, action: ActionRemoved, path: st.Path, remove: true, forceRemove: true}, nil
	case StateUnmanaged:
		if !opts.Force {
			if opts.SkipProtected {
				return uninstallPlan{skill: s, action: ActionSkippedUnmanaged, path: st.Path}, nil
			}
			return uninstallPlan{}, fmt.Errorf("skill %q at %s: %w", s.Name, st.Path, ErrSkillUnmanaged)
		}
		return uninstallPlan{skill: s, action: ActionRemoved, path: st.Path, remove: true, forceRemove: true}, nil
	case StateUpToDate, StateOutdated:
		if opts.Force {
			return uninstallPlan{skill: s, action: ActionRemoved, path: st.Path, remove: true, forceRemove: true}, nil
		}
		return planTrackedRemoval(skillRoot, s, st, opts.Strict, opts.ChangedFiles)
	default:
		return uninstallPlan{}, fmt.Errorf("unexpected skill state %q for %q", st.State, s.Name)
	}
}

func planTrackedRemoval(skillRoot *os.Root, s Skill, st SkillStatus, strict bool, changes *[]ChangedFile) (uninstallPlan, error) {
	marker, mErr := readSkillMarkerInRoot(skillRoot, s.Name)
	if mErr != nil {
		return uninstallPlan{}, fmt.Errorf("read marker for %q: %w", s.Name, mErr)
	}
	if _, mPathErr := checkSafeManagedInRoot(skillRoot, MarkerFileName); mPathErr != nil {
		return uninstallPlan{}, fmt.Errorf("unsafe marker path for %q: %w", s.Name, mPathErr)
	}
	managedRels := make([]string, 0, len(marker.Files))
	for rel := range marker.Files {
		osRel, fErr := checkSafeManagedInRoot(skillRoot, rel)
		if fErr != nil {
			return uninstallPlan{}, fmt.Errorf("unsafe managed file %q for %q: %w", rel, s.Name, fErr)
		}
		managedRels = append(managedRels, osRel)
	}
	slices.Sort(managedRels)
	return uninstallPlan{
		changedFiles: changes,
		skill:        s,
		action:       ActionRemoved,
		path:         st.Path,
		strict:       strict,
		remove:       true,
		managedRels:  managedRels,
	}, nil
}

func planUninstall(targetDir string, names []string, opts Options) ([]uninstallPlan, error) {
	selected, err := resolveSkillList(names)
	if err != nil {
		return nil, err
	}

	targetRoot, openErr := os.OpenRoot(targetDir)
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			plans := make([]uninstallPlan, 0, len(selected))
			for _, s := range selected {
				plans = append(plans, uninstallPlan{
					skill:  s,
					action: ActionNotInstalled,
					path:   filepath.Join(targetDir, s.Name, "SKILL.md"),
				})
			}
			return plans, nil
		}
		return nil, fmt.Errorf("open skills directory %s: %w", targetDir, openErr)
	}
	defer func() { _ = targetRoot.Close() }()

	plans := make([]uninstallPlan, 0, len(selected))
	for _, s := range selected {
		p, pErr := planUninstallOne(targetRoot, targetDir, s, opts)
		if pErr != nil {
			return nil, pErr
		}
		plans = append(plans, p)
	}
	return plans, nil
}

func executeUninstall(targetDir string, plans []uninstallPlan) ([]InstallOutcome, error) {
	anyRemove := false
	for _, p := range plans {
		if p.remove {
			anyRemove = true
			break
		}
	}

	var targetRoot *os.Root
	if anyRemove {
		var openErr error
		targetRoot, openErr = os.OpenRoot(targetDir)
		if openErr != nil {
			return nil, fmt.Errorf("open skills directory %s: %w", targetDir, openErr)
		}
		defer func() { _ = targetRoot.Close() }()
	}

	outcomes := make([]InstallOutcome, 0, len(plans))
	for _, p := range plans {
		if p.remove {
			if p.forceRemove {
				if err := removeAllForceInRoot(targetRoot, p.skill.Name); err != nil {
					return nil, fmt.Errorf("remove skill %q: %w", p.skill.Name, err)
				}
			} else if err := removeManagedSkillInRoot(targetRoot, p); err != nil {
				return nil, err
			}
		}
		outcomes = append(outcomes, InstallOutcome{Name: p.skill.Name, Action: p.action, Path: p.path})
	}
	return outcomes, nil
}

func removeManagedSkillInRoot(targetRoot *os.Root, p uninstallPlan) error {
	skillRoot, exists, err := openSkillRoot(targetRoot, p.skill.Name)
	if err != nil {
		return fmt.Errorf("open skill %q for removal: %w", p.skill.Name, err)
	}
	if !exists {
		return nil
	}
	for _, rel := range append(slices.Clone(p.managedRels), MarkerFileName) {
		if err := changeSkillFile(skillRoot, rel, nil, true, p.changedFiles, atomicfile.WriteFileInRoot); err != nil {
			_ = skillRoot.Close()
			return fmt.Errorf("remove %s from %s: %w", rel, p.skill.Name, err)
		}
		if !p.strict {
			_ = pruneEmptyParentsInRoot(skillRoot, []string{rel})
		}
	}
	var pruneErr error
	if p.strict {
		// Keep original parents available until all changes that setup may need to restore succeed.
		pruneErr = pruneEmptyParentsInRoot(skillRoot, p.managedRels)
	}
	_ = skillRoot.Close()
	if pruneErr != nil {
		return pruneErr
	}

	if rmErr := targetRoot.Remove(p.skill.Name); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		// Keep the directory intact if user-added files remain inside it.
		checkRoot, checkExists, checkErr := openSkillRoot(targetRoot, p.skill.Name)
		if checkErr == nil {
			if !checkExists {
				return nil
			}
			entries, readErr := fs.ReadDir(checkRoot.FS(), ".")
			_ = checkRoot.Close()
			if readErr == nil && len(entries) > 0 {
				return nil
			}
		}
		var failure PruneError
		failure.add(filepath.Join(targetRoot.Name(), p.skill.Name), rmErr)
		return &failure
	}
	return nil
}

// Uninstall removes the requested LeapMux-managed skills from targetDir. When
// opts.Force is false, only files tracked in the skill's manifest (plus the
// marker and empty subdirectories) are removed so user-added files survive. When
// opts.DryRun is true, preflight runs and planned outcomes are returned without
// mutating disk. All skills in the batch pass preflight validation before any
// disk mutation runs.
func Uninstall(targetDir string, names []string, opts Options) ([]InstallOutcome, error) {
	plans, err := planUninstall(targetDir, names, opts)
	if err != nil {
		return nil, err
	}
	if opts.DryRun {
		return plannedOutcomes(plans), nil
	}
	return executeUninstall(targetDir, plans)
}

// UninstallTargets removes the requested LeapMux-managed skills across all
// dirs, preflighting every target directory before mutating any directory on
// disk. A conflict or safety error in a later target therefore leaves earlier
// targets untouched. The returned slice aligns one-to-one with dirs.
func UninstallTargets(dirs []string, names []string, opts Options) ([][]InstallOutcome, error) {
	return applyTargets(dirs, names,
		func(dir string) ([]uninstallPlan, error) {
			return planUninstall(dir, names, opts)
		},
		func(dir string, plans []uninstallPlan) ([]InstallOutcome, error) {
			if opts.DryRun {
				return plannedOutcomes(plans), nil
			}
			return executeUninstall(dir, plans)
		},
	)
}

func resolveSkillList(names []string) ([]Skill, error) {
	if len(names) == 0 {
		return nil, errors.New("at least one skill name is required")
	}
	seen := make(map[string]bool, len(names))
	out := make([]Skill, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		s, ok := Lookup(name)
		if !ok {
			return nil, fmt.Errorf("%w %q (available: %s)", ErrUnknownSkill, name, strings.Join(Names(), ", "))
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New("at least one skill name is required")
	}
	return out, nil
}

// PreflightWriteAtRoot verifies that bundled skill name can be safely written
// under targetRoot (using checkWriteParent when provided) without modifying disk.
func PreflightWriteAtRoot(targetRoot *os.Root, targetDir, name string, checkWriteParent func(string) error) error {
	s, ok := Lookup(name)
	if !ok {
		return fmt.Errorf("%w %q (available: %s)", ErrUnknownSkill, name, strings.Join(Names(), ", "))
	}
	inspection := inspectInTargetRoot(targetRoot, targetDir, s)
	if inspection.status.State == StateNeedsReview {
		return fmt.Errorf("review skill %q at %s: %w", s.Name, inspection.status.Path, ErrUnsafeSymlink)
	}
	return preflightWriteSkillInTargetRoot(targetRoot, targetDir, s, inspection.marker, inspection.diskHashes, checkWriteParent)
}

func preflightWriteSkillInTargetRoot(targetRoot *os.Root, targetDir string, s Skill, prevMarker *Marker, diskHashes map[string]string, checkWriteParent func(string) error) error {
	for _, f := range s.Files {
		if _, err := cleanManagedRelPath(f.RelPath); err != nil {
			return fmt.Errorf("unsafe path for skill %s (%s): %w", s.Name, f.RelPath, err)
		}
	}
	skillDir := filepath.Join(targetDir, s.Name)
	if checkWriteParent != nil {
		// The marker is always published. For a new copy, the same check
		// covers its creation and all the directories inside it.
		if err := checkWriteParent(skillDir); err != nil {
			return err
		}
	}
	if targetRoot == nil {
		return nil
	}
	skillRoot, exists, err := openSkillRoot(targetRoot, s.Name)
	if err != nil {
		return fmt.Errorf("refusing to write into %s: %w", skillDir, err)
	}
	if !exists {
		return nil
	}
	defer func() { _ = skillRoot.Close() }()
	relPaths, err := preflightWriteSkillInRoot(skillRoot, s)
	if err != nil || checkWriteParent == nil {
		return err
	}
	checked := map[string]bool{".": true}
	checkParent := func(parent string) error {
		if checked[parent] {
			return nil
		}
		checked[parent] = true
		return checkWriteParent(filepath.Join(skillDir, parent))
	}
	for i, f := range s.Files {
		parent := filepath.Dir(relPaths[i])
		if checked[parent] {
			continue
		}
		if h, ok := diskHashes[f.RelPath]; ok && h == f.ContentHash {
			continue
		}
		if err := checkParent(parent); err != nil {
			return err
		}
	}
	if prevMarker != nil {
		bundle := bundleFileHashes(s)
		for _, rel := range slices.Sorted(maps.Keys(prevMarker.Files)) {
			wantHash := prevMarker.Files[rel]
			cleanRel, cleanErr := cleanManagedRelPath(rel)
			if cleanErr != nil {
				continue
			}
			if _, inBundle := bundle[cleanRel]; inBundle {
				continue
			}
			if h, ok := diskHashes[cleanRel]; ok && h == wantHash {
				if err := checkParent(filepath.Dir(filepath.FromSlash(cleanRel))); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func preflightWriteSkillInRoot(skillRoot *os.Root, s Skill) ([]string, error) {
	relPaths := make([]string, len(s.Files))
	for i, f := range s.Files {
		osRel, fErr := checkSafeManagedInRoot(skillRoot, f.RelPath)
		if fErr != nil {
			return nil, fmt.Errorf("unsafe path for skill %s (%s): %w", s.Name, f.RelPath, fErr)
		}
		relPaths[i] = osRel
	}
	if _, err := checkSafeManagedInRoot(skillRoot, MarkerFileName); err != nil {
		return nil, fmt.Errorf("unsafe marker path for %s: %w", s.Name, err)
	}
	return relPaths, nil
}

func managedFileMatchesHash(root *os.Root, rel, hash string) bool {
	raw, err := readSafeManagedInRoot(root, rel)
	return err == nil && sha256Hex(raw) == hash
}

func bundleFileHashes(s Skill) map[string]string {
	hashes := make(map[string]string, len(s.Files))
	for _, f := range s.Files {
		hashes[f.RelPath] = f.ContentHash
	}
	return hashes
}

func unchangedRetiredSkillFiles(root *os.Root, prevMarker *Marker, nextHashes map[string]string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, rel := range slices.Sorted(maps.Keys(prevMarker.Files)) {
			if _, keep := nextHashes[rel]; keep || !managedFileMatchesHash(root, rel, prevMarker.Files[rel]) {
				continue
			}
			if !yield(filepath.FromSlash(rel)) {
				return
			}
		}
	}
}

type skillWriteFunc func(*os.Root, string, []byte, os.FileMode) error

func writeSkillFiles(targetDir string, s Skill, strict bool, changes *[]ChangedFile) error {
	return writeSkillFilesWith(targetDir, s, strict, changes, atomicfile.WriteFileInRoot)
}

func writeSkillFilesWith(targetDir string, s Skill, strict bool, changes *[]ChangedFile, write skillWriteFunc) error {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create skills directory %s: %w", targetDir, err)
	}
	targetRoot, err := os.OpenRoot(targetDir)
	if err != nil {
		return fmt.Errorf("open skills directory %s: %w", targetDir, err)
	}
	defer func() { _ = targetRoot.Close() }()

	skillDir := filepath.Join(targetDir, s.Name)
	skillRoot, exists, err := openSkillRoot(targetRoot, s.Name)
	if err != nil {
		return fmt.Errorf("refusing to write into %s: %w", skillDir, err)
	}
	if !exists {
		if err := targetRoot.Mkdir(s.Name, 0o755); err != nil {
			return fmt.Errorf("create skill directory %s: %w", skillDir, err)
		}
		if changes != nil {
			*changes = append(*changes, createdSkillDirectory())
		}
		skillRoot, exists, err = openSkillRoot(targetRoot, s.Name)
		if err == nil && !exists {
			return os.ErrNotExist
		}
		if err != nil {
			return fmt.Errorf("open skill directory %s: %w", skillDir, err)
		}
	}
	defer func() { _ = skillRoot.Close() }()

	relPaths, err := preflightWriteSkillInRoot(skillRoot, s)
	if err != nil {
		return err
	}

	// Capture any existing valid LeapMux marker before writing so retired
	// managed files can be cleaned up without touching user-edited files.
	prevMarker, markerErr := readSkillMarkerInRoot(skillRoot, s.Name)
	if strict && markerErr != nil && !errors.Is(markerErr, os.ErrNotExist) && !errors.Is(markerErr, errInvalidSkillMarker) {
		return fmt.Errorf("read marker for %s: %w", s.Name, markerErr)
	}

	nextHashes := bundleFileHashes(s)
	for i, f := range s.Files {
		osRel := relPaths[i]
		if managedFileMatchesHash(skillRoot, f.RelPath, f.ContentHash) {
			continue
		}
		if parent := filepath.Dir(osRel); parent != "." {
			if err := makeSkillParents(skillRoot, parent, changes); err != nil {
				return fmt.Errorf("create parent directory for %s/%s: %w", s.Name, f.RelPath, err)
			}
		}
		if err := changeSkillFile(skillRoot, osRel, []byte(f.Content), false, changes, write); err != nil {
			return fmt.Errorf("write %s for %s: %w", f.RelPath, s.Name, err)
		}
	}

	marker, err := RecordBytes(NewMarker(s, nextHashes))
	if err != nil {
		return err
	}
	if err := changeSkillFile(skillRoot, MarkerFileName, marker, false, changes, write); err != nil {
		return fmt.Errorf("write marker for %s: %w", s.Name, err)
	}
	if prevMarker == nil {
		return nil
	}
	var removed []string
	for rel := range unchangedRetiredSkillFiles(skillRoot, prevMarker, nextHashes) {
		if err := changeSkillFile(skillRoot, rel, nil, true, changes, write); err != nil {
			if strict {
				return err
			}
			continue
		}
		removed = append(removed, rel)
	}
	if err := pruneEmptyParentsInRoot(skillRoot, removed); strict {
		return err
	}
	return nil
}

func appendUnique[T comparable](dst []T, item T) []T {
	if slices.Contains(dst, item) {
		return dst
	}
	return append(dst, item)
}

func mergeUnique[T comparable](lists ...[]T) []T {
	total := 0
	for _, list := range lists {
		total += len(list)
	}
	out := make([]T, 0, total)
	for _, list := range lists {
		for _, item := range list {
			out = appendUnique(out, item)
		}
	}
	return out
}

func removeAllForceInRoot(targetRoot *os.Root, name string) error {
	if err := targetRoot.RemoveAll(name); err == nil {
		return nil
	}
	// Make non-symlink files and directories writable (needed on Windows for
	// read-only files and on POSIX for read-only directories) before retrying.
	if fi, lErr := targetRoot.Lstat(name); lErr == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() {
		_ = targetRoot.Chmod(name, fi.Mode()|0o700)
	}
	if skillRoot, err := targetRoot.OpenRoot(name); err == nil {
		_ = fs.WalkDir(skillRoot.FS(), ".", func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				if p != "." {
					osRel := filepath.FromSlash(p)
					if fi, lErr := skillRoot.Lstat(osRel); lErr == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() {
						_ = skillRoot.Chmod(osRel, fi.Mode()|0o700)
					}
				}
				return nil
			}
			if p == "." || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			osRel := filepath.FromSlash(p)
			fi, lErr := skillRoot.Lstat(osRel)
			if lErr != nil || fi.Mode()&os.ModeSymlink != 0 {
				return nil
			}
			if fi.IsDir() {
				_ = skillRoot.Chmod(osRel, fi.Mode()|0o700)
			} else {
				_ = skillRoot.Chmod(osRel, fi.Mode()|0o200)
			}
			return nil
		})
		_ = skillRoot.Close()
	}
	return targetRoot.RemoveAll(name)
}

// PruneError identifies directories whose cleanup failed after
// the skill files and marker changed successfully.
type PruneError struct {
	failures []*os.PathError
}

func (e *PruneError) Error() string {
	return fmt.Sprintf("could not remove an empty skill folder: %v", errors.Join(e.Unwrap()...))
}

func (e *PruneError) Unwrap() []error {
	causes := make([]error, len(e.failures))
	for i, failure := range e.failures {
		causes[i] = failure
	}
	return causes
}

func (e *PruneError) Paths() []string {
	paths := make([]string, len(e.failures))
	for i, failure := range e.failures {
		paths[i] = failure.Path
	}
	return paths
}

func (e *PruneError) add(path string, err error) {
	if cause, ok := err.(*os.PathError); ok { //nolint:errorlint // Removes the path of this level only, and keeps the text of a wrapper.
		err = cause.Err
	}
	e.failures = append(e.failures, &os.PathError{Op: "remove", Path: path, Err: err})
}

func pruneEmptyParentsInRoot(root *os.Root, removed []string) error {
	var failures PruneError
	failed := make(map[string]bool)
	for _, rel := range removed {
		for dir := filepath.Dir(rel); dir != "." && filepath.IsLocal(dir); dir = filepath.Dir(dir) {
			if failed[dir] {
				break
			}
			if err := root.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
				entries, readErr := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
				if readErr != nil || len(entries) == 0 {
					failures.add(filepath.Join(root.Name(), dir), err)
					failed[dir] = true
				}
				break
			}
		}
	}
	if len(failures.failures) > 0 {
		return &failures
	}
	return nil
}

// ChangedFile records one successful change to a copy until setup finishes.
type ChangedFile struct {
	rel                         string
	mode                        os.FileMode
	existed, removed, directory bool
	published                   []byte
}

func createdSkillDirectory() ChangedFile { return ChangedFile{rel: ".", directory: true} }

func makeSkillParents(root *os.Root, dir string, changes *[]ChangedFile) error {
	current := ""
	for part := range strings.SplitSeq(filepath.ToSlash(dir), "/") {
		current = filepath.Join(current, part)
		if info, err := root.Lstat(current); err == nil {
			if !info.IsDir() {
				return ErrUnsafeSymlink
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := root.Mkdir(current, 0o755); err != nil {
			return err
		}
		if changes != nil {
			*changes = append(*changes, ChangedFile{rel: current, directory: true})
		}
	}
	return nil
}

func changeSkillFile(root *os.Root, rel string, data []byte, remove bool, changes *[]ChangedFile, write skillWriteFunc) error {
	item := ChangedFile{rel: rel, removed: remove, published: data}
	info, err := root.Lstat(rel)
	if err == nil {
		if !info.Mode().IsRegular() {
			return ErrSkillUnmanaged
		}
		item.existed, item.mode = true, info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if remove {
		err := root.Remove(rel)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
	} else if err := write(root, rel, data, 0o644); err != nil {
		return err
	}
	if changes != nil {
		*changes = append(*changes, item)
	}
	return nil
}

func restoreMember(root, backup *os.Root, item ChangedFile) error {
	rel, err := checkSafeManagedInRoot(root, item.rel)
	if err != nil {
		return err
	}
	if !item.removed {
		current, err := readSafeManagedInRoot(root, rel)
		if err != nil || !bytes.Equal(current, item.published) {
			return fmt.Errorf("the file changed at %s", rel)
		}
		if !item.existed {
			return root.Remove(rel)
		}
	}
	if backup == nil {
		return errors.New("the backup is missing")
	}
	original, err := readSafeManagedInRoot(backup, rel)
	if err != nil {
		return err
	}
	if !item.removed {
		return atomicfile.WriteFileInRoot(root, rel, original, item.mode)
	}
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	file, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, item.mode)
	if err != nil {
		return err
	}
	_, err = file.Write(original)
	return errors.Join(err, file.Chmod(item.mode), file.Close())
}

// RestoreBackup reverses only this attempt's changes. A new copy has no backup.
func RestoreBackup(targetDir, name, backupDir string, files []ChangedFile) error {
	if len(files) == 0 {
		return nil
	}
	if _, ok := Lookup(name); !ok {
		return ErrUnknownSkill
	}
	target, err := os.OpenRoot(targetDir)
	if err != nil {
		return err
	}
	defer func() { _ = target.Close() }()
	root, exists, err := openSkillRoot(target, name)
	if err != nil {
		return err
	}
	if !exists {
		return os.ErrNotExist
	}
	var backup *os.Root
	var failures []error
	if backupDir != "" {
		backup, err = os.OpenRoot(backupDir)
		if err != nil {
			failures = append(failures, err)
		} else {
			defer func() { _ = backup.Close() }()
		}
	}
	for _, marker := range []bool{false, true} {
		for _, item := range slices.Backward(files) {
			if item.directory || (item.rel == MarkerFileName) != marker {
				continue
			}
			if err := restoreMember(root, backup, item); err != nil {
				failures = append(failures, err)
			}
		}
	}
	removeRoot := false
	for _, item := range slices.Backward(files) {
		if !item.directory {
			continue
		}
		if item.rel == "." {
			removeRoot = true
			continue
		}
		if info, err := root.Lstat(item.rel); err != nil || !info.IsDir() {
			failures = append(failures, ErrUnsafeSymlink)
			continue
		}
		if err := root.Remove(item.rel); err != nil {
			failures = append(failures, err)
		}
	}
	_ = root.Close()
	if removeRoot {
		if info, err := target.Lstat(name); err != nil || !info.IsDir() {
			failures = append(failures, ErrUnsafeSymlink)
		} else if err := target.Remove(name); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
