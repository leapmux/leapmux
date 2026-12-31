package skills

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	defaultDiscoverMaxDepth            = 3
	defaultDiscoverMaxPerRoot          = 512
	DefaultDiscoverMaxTotal            = 1024
	DefaultDiscoverTimeout             = 2 * time.Second
	defaultDiscoverMaxFrontmatterBytes = 64 << 10 // 64 KiB
)

// ScanRoot describes one on-disk directory to scan for skills or Markdown commands/prompts.
type ScanRoot struct {
	Dir                string
	Source             leapmuxv1.AgentCommandSource
	SourceLabel        string
	Kind               leapmuxv1.AgentCommandKind
	FlatMarkdown       bool
	MaxDepth           int
	NamespacePrefix    string
	NamespaceSeparator string
	// RepoRoot, when non-empty, marks whether a resolved symlink escapes the repository root.
	RepoRoot string
}

// ScanConfig sets limits for on-disk discovery across multiple roots.
type ScanConfig struct {
	Roots               []ScanRoot
	MaxPerRoot          int
	MaxTotal            int
	Timeout             time.Duration
	MaxFrontmatterBytes int64
}

// DiscoveredEntry is one normalized skill, command, or prompt found on disk.
type DiscoveredEntry struct {
	Name            string
	Description     string
	ArgumentHint    string
	Kind            leapmuxv1.AgentCommandKind
	Source          leapmuxv1.AgentCommandSource
	SourceLabel     string
	SourcePath      string
	EscapesRepoRoot bool
	UserInvocable   bool
	Aliases         []string
}

type thirdPartyFrontmatter struct {
	Name          string   `yaml:"name"`
	Description   string   `yaml:"description"`
	ArgumentHint  string   `yaml:"argument-hint"`
	UserInvocable *bool    `yaml:"user-invocable"`
	Aliases       []string `yaml:"aliases"`
}

// DiscoverEntries safely scans configured roots for SKILL.md directories and
// optional Markdown command/prompt files. It never executes anything, caps
// frontmatter reads at 64 KiB, breaks symlink cycles via (dev, ino) or
// os.SameFile, deduplicates by resolved path, and enforces per-root, total,
// depth, and time limits.
func DiscoverEntries(ctx context.Context, cfg ScanConfig) ([]DiscoveredEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	maxPerRoot := cfg.MaxPerRoot
	if maxPerRoot <= 0 {
		maxPerRoot = defaultDiscoverMaxPerRoot
	}
	maxTotal := cfg.MaxTotal
	if maxTotal <= 0 {
		maxTotal = DefaultDiscoverMaxTotal
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultDiscoverTimeout
	}
	maxFrontmatter := cfg.MaxFrontmatterBytes
	if maxFrontmatter <= 0 {
		maxFrontmatter = defaultDiscoverMaxFrontmatterBytes
	}

	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var out []DiscoveredEntry
	seenPaths := make(map[string]struct{})

	for _, root := range cfg.Roots {
		if scanCtx.Err() != nil || len(out) >= maxTotal {
			break
		}
		dir := strings.TrimSpace(root.Dir)
		if dir == "" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}

		maxDepth := root.MaxDepth
		if maxDepth <= 0 {
			maxDepth = defaultDiscoverMaxDepth
		}
		kind := root.Kind
		if kind == leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_UNSPECIFIED {
			if root.FlatMarkdown {
				kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
			} else {
				kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL
			}
		}
		sep := root.NamespaceSeparator
		if sep == "" {
			sep = ":"
		}
		repoRootCanon := ""
		if strings.TrimSpace(root.RepoRoot) != "" {
			repoRootCanon = canonicalDiscoverPath(root.RepoRoot)
		}

		visited := newVisitedDirs()
		visited.mark(info)

		s := &rootScanner{
			ctx:            scanCtx,
			root:           root,
			kind:           kind,
			sep:            sep,
			repoRootCanon:  repoRootCanon,
			maxDepth:       maxDepth,
			maxPerRoot:     maxPerRoot,
			maxTotal:       maxTotal,
			maxFrontmatter: maxFrontmatter,
			visited:        visited,
			seenPaths:      seenPaths,
			out:            &out,
		}
		s.walk(dir, nil, 0)
	}

	return out, scanCtx.Err()
}

type rootScanner struct {
	ctx            context.Context
	root           ScanRoot
	kind           leapmuxv1.AgentCommandKind
	sep            string
	repoRootCanon  string
	maxDepth       int
	maxPerRoot     int
	maxTotal       int
	maxFrontmatter int64
	visited        *visitedDirs
	seenPaths      map[string]struct{}
	perRoot        int
	out            *[]DiscoveredEntry
}

func (s *rootScanner) limitReached() bool {
	return s.ctx.Err() != nil || s.perRoot >= s.maxPerRoot || len(*s.out) >= s.maxTotal
}

func (s *rootScanner) walk(dir string, relParts []string, depth int) {
	if s.limitReached() {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	if !s.root.FlatMarkdown && depth >= 1 {
		for _, entry := range entries {
			if entry.Name() == "SKILL.md" {
				s.inspectFile(filepath.Join(dir, "SKILL.md"), relParts[len(relParts)-1])
				return
			}
		}
	}

	for _, entry := range entries {
		if s.limitReached() {
			return
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		info, statErr := os.Stat(fullPath)
		if statErr != nil {
			continue
		}
		if info.IsDir() {
			if depth >= s.maxDepth {
				continue
			}
			if !s.visited.mark(info) {
				continue
			}
			nextParts := append(slices.Clone(relParts), name)
			s.walk(fullPath, nextParts, depth+1)
			continue
		}
		if s.root.FlatMarkdown && info.Mode().IsRegular() && strings.HasSuffix(strings.ToLower(name), ".md") {
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			if stem != "" {
				s.inspectFile(fullPath, strings.Join(append(slices.Clone(relParts), stem), s.sep))
			}
		}
	}
}

func (s *rootScanner) inspectFile(filePath, defaultName string) {
	resolved := canonicalDiscoverPath(filePath)
	dedupKey := DiscoveryPathKey(resolved)
	if _, dup := s.seenPaths[dedupKey]; dup {
		return
	}

	raw, err := readDiscoveryPrefix(filePath, s.maxFrontmatter)
	if err != nil {
		return
	}
	text := strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
	var fm thirdPartyFrontmatter
	if s.root.FlatMarkdown && !hasFrontmatterDelimiter(strings.ReplaceAll(text, "\r\n", "\n")) {
		fm.Description = firstMarkdownSummaryLine(text)
	} else {
		header, _, err := splitFrontmatter(text)
		if err != nil || yaml.Unmarshal([]byte(header), &fm) != nil {
			return
		}
	}
	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = defaultName
	}
	if name == "" {
		return
	}
	if s.root.NamespacePrefix != "" && !strings.HasPrefix(name, s.root.NamespacePrefix) {
		name = s.root.NamespacePrefix + name
	}

	source := s.root.Source
	if !s.root.FlatMarkdown {
		if marker, err := os.Stat(filepath.Join(filepath.Dir(filePath), MarkerFileName)); err == nil && marker.Mode().IsRegular() {
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_LEAPMUX
		}
	}

	userInvocable := true
	if fm.UserInvocable != nil {
		userInvocable = *fm.UserInvocable
	}

	s.seenPaths[dedupKey] = struct{}{}
	s.perRoot++
	*s.out = append(*s.out, DiscoveredEntry{
		Name:            name,
		Description:     strings.TrimSpace(fm.Description),
		ArgumentHint:    strings.TrimSpace(fm.ArgumentHint),
		Kind:            s.kind,
		Source:          source,
		SourceLabel:     s.root.SourceLabel,
		SourcePath:      resolved,
		EscapesRepoRoot: s.repoRootCanon != "" && !pathutil.HasPathPrefix(resolved, s.repoRootCanon),
		UserInvocable:   userInvocable,
		Aliases:         normalizeAliases(fm.Aliases),
	})
}

func readDiscoveryPrefix(path string, limit int64) ([]byte, error) {
	f, _, err := regularfile.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit))
}

func hasFrontmatterDelimiter(text string) bool {
	line, _, found := strings.Cut(text, "\n")
	if !found {
		return false
	}
	return strings.TrimRight(line, " \t") == "---"
}

func firstMarkdownSummaryLine(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "<!--") {
			continue
		}
		trimmed = strings.TrimLeft(trimmed, "#")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		if len(runes) > 160 {
			return string(runes[:159]) + "…"
		}
		return trimmed
	}
	return ""
}

func canonicalDiscoverPath(p string) string {
	cleaned := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	return pathutil.Canonicalize(cleaned)
}

func DiscoveryPathKey(resolved string) string {
	cleaned := filepath.Clean(resolved)
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

func normalizeAliases(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, a := range in {
		trimmed := strings.TrimSpace(a)
		if trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
