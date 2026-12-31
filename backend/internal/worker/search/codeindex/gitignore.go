package codeindex

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

type gitIgnoreRule struct {
	baseRel  string // slash-separated dir relative to root, "" for root
	negated  bool
	dirOnly  bool
	anchored bool
	matchFn  func(string) bool
}

// GitIgnoreMatcher evaluates layered .gitignore and .git/info/exclude rules
// in order, where later / deeper rules override earlier ones.
type GitIgnoreMatcher struct {
	rules []gitIgnoreRule
}

// LoadIgnoreFile appends rules parsed from a .gitignore or .git/info/exclude file.
// baseRel is the slash-separated directory path relative to the scan root ("" for root).
func (m *GitIgnoreMatcher) LoadIgnoreFile(filePath, baseRel string) {
	f, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if rule, ok := parseGitIgnoreLine(line, baseRel); ok {
			m.rules = append(m.rules, rule)
		}
	}
}

// Clone returns a shallow copy whose slice can be extended per directory.
func (m *GitIgnoreMatcher) Clone() *GitIgnoreMatcher {
	if m == nil {
		return &GitIgnoreMatcher{}
	}
	cp := make([]gitIgnoreRule, len(m.rules))
	copy(cp, m.rules)
	return &GitIgnoreMatcher{rules: cp}
}

// IsIgnored reports whether relPath (slash-separated, relative to scan root)
// is ignored by the accumulated rules.
func (m *GitIgnoreMatcher) IsIgnored(relPath string, isDir bool) bool {
	return m.isIgnored(relPath, isDir, true)
}

// isIgnoredWalked evaluates rules during a top-down WalkDir traversal where
// ignored directories are already pruned, skipping redundant parent-dir checks.
func (m *GitIgnoreMatcher) isIgnoredWalked(relPath string, isDir bool) bool {
	return m.isIgnored(relPath, isDir, false)
}

func (m *GitIgnoreMatcher) isIgnored(relPath string, isDir, checkParentDirs bool) bool {
	if m == nil || len(m.rules) == 0 {
		return false
	}
	relPath = strings.TrimPrefix(filepath.ToSlash(relPath), "./")
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			// A directory-only rule also ignores files inside a matched directory,
			// which the walker prunes when visiting the directory itself; also check
			// ancestor prefixes for standalone file queries.
			if checkParentDirs && matchesAnyParentDir(r, relPath) {
				ignored = !r.negated
			}
			continue
		}
		if r.matches(relPath) {
			ignored = !r.negated
		}
	}
	return ignored
}

func matchesAnyParentDir(r gitIgnoreRule, relPath string) bool {
	for idx := strings.IndexByte(relPath, '/'); idx >= 0; {
		dir := relPath[:idx]
		if r.matches(dir) {
			return true
		}
		next := strings.IndexByte(relPath[idx+1:], '/')
		if next < 0 {
			break
		}
		idx = idx + 1 + next
	}
	return false
}

func (r gitIgnoreRule) matches(relPath string) bool {
	sub := relPath
	if r.baseRel != "" {
		prefix := r.baseRel + "/"
		if !strings.HasPrefix(relPath, prefix) {
			return false
		}
		sub = relPath[len(prefix):]
	}
	if sub == "" {
		return false
	}
	if r.anchored {
		return r.matchFn(sub)
	}
	// Unanchored rule without internal slash matches any path segment or full sub-path.
	if r.matchFn(sub) {
		return true
	}
	if idx := strings.LastIndexByte(sub, '/'); idx >= 0 {
		return r.matchFn(sub[idx+1:])
	}
	return false
}

func parseGitIgnoreLine(rawLine, baseRel string) (gitIgnoreRule, bool) {
	// Strip unescaped trailing spaces.
	line := trimUnescapedTrailingSpaces(rawLine)
	if line == "" {
		return gitIgnoreRule{}, false
	}
	if strings.HasPrefix(line, "#") {
		return gitIgnoreRule{}, false
	}
	negated := false
	if strings.HasPrefix(line, "!") {
		negated = true
		line = line[1:]
		if line == "" {
			return gitIgnoreRule{}, false
		}
	} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	dirOnly := false
	if strings.HasSuffix(line, "/") {
		dirOnly = true
		line = strings.TrimRight(line, "/")
		if line == "" {
			return gitIgnoreRule{}, false
		}
	}
	anchored := false
	if strings.HasPrefix(line, "/") {
		anchored = true
		line = strings.TrimLeft(line, "/")
	} else if strings.Contains(line, "/") {
		anchored = true
	}
	if line == "" {
		return gitIgnoreRule{}, false
	}
	fn, err := CompilePathGlobPattern(line)
	if err != nil {
		return gitIgnoreRule{}, false
	}
	return gitIgnoreRule{
		baseRel:  strings.Trim(filepath.ToSlash(baseRel), "/"),
		negated:  negated,
		dirOnly:  dirOnly,
		anchored: anchored,
		matchFn:  fn,
	}, true
}

func trimUnescapedTrailingSpaces(s string) string {
	end := len(s)
	for end > 0 && s[end-1] == ' ' {
		if end >= 2 && s[end-2] == '\\' {
			// Unescape "\ " to " "
			return s[:end-2] + " "
		}
		end--
	}
	return s[:end]
}
