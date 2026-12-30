package sshworker

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/sshbinary"
)

const (
	// maxDiscoveredSSHConfigAliases caps the number of Host aliases resolved via
	// `ssh -G` during DiscoverSSHConfigHosts so large fleet-generated configs do
	// not trigger unlimited subprocess storms.
	maxDiscoveredSSHConfigAliases = 200

	sshConfigDiscoverCacheTTL = 30 * time.Second
	maxDiscoverCacheEntries   = 16
)

type sshVersionCacheEntry struct {
	size      int64
	modTimeNs int64
	version   string
}

type sshDiscoverCacheEntry struct {
	expiresAt time.Time
	resp      *leapmuxv1.DiscoverSshConfigHostsResponse
}

var (
	sshVersionCacheMu sync.Mutex
	sshVersionCache   = make(map[string]sshVersionCacheEntry)

	sshDiscoverCacheMu sync.Mutex
	sshDiscoverCache   = make(map[string]sshDiscoverCacheEntry)
)

// DetectSSH locates the local OpenSSH client binary and returns its path,
// first-line version banner, and availability.
func DetectSSH(ctx context.Context) (sshBin, sshVersion string, available bool) {
	bin := sshbinary.Resolve()
	if bin == "" {
		return "", "", false
	}
	return bin, detectSSHVersion(ctx, bin), true
}

// ParseOpenSSHVersion extracts (major, minor) from an `ssh -V` version banner
// such as "OpenSSH_9.9p1, LibreSSL 3.3.6" or "OpenSSH_for_Windows_9.5p1".
func ParseOpenSSHVersion(banner string) (major, minor int, ok bool) {
	_, after, ok := strings.Cut(banner, "OpenSSH_")
	if !ok {
		return 0, 0, false
	}
	rest := after
	rest = strings.TrimPrefix(rest, "for_Windows_")

	dot := strings.IndexByte(rest, '.')
	if dot <= 0 {
		return 0, 0, false
	}
	maj, err := strconv.Atoi(rest[:dot])
	if err != nil || maj <= 0 {
		return 0, 0, false
	}
	minorPart := rest[dot+1:]
	end := 0
	for end < len(minorPart) && minorPart[end] >= '0' && minorPart[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, 0, false
	}
	minVal, err := strconv.Atoi(minorPart[:end])
	if err != nil || minVal < 0 {
		return 0, 0, false
	}
	return maj, minVal, true
}

// SupportsInteractiveAuth reports whether banner describes OpenSSH 8.5 or newer
// (SSH_ASKPASS_REQUIRE=force landed in 8.4; the client-enforced
// "(<user>@<host>) " prefix for keyboard-interactive prompts landed in 8.5).
func SupportsInteractiveAuth(banner string) bool {
	major, minor, ok := ParseOpenSSHVersion(banner)
	if !ok {
		return false
	}
	return major > 8 || (major == 8 && minor >= 5)
}

// DiscoverSSHConfigAliases returns concrete Host aliases from ~/.ssh/config
// (or sshConfigPath / LEAPMUX_SSH_CONFIG) filtered by prefix without spawning
// `ssh -G` subprocesses. Ideal for interactive shell completion.
func DiscoverSSHConfigAliases(sshConfigPath, prefix string) []string {
	cfgPath := resolveDiscoveryConfigPath(sshConfigPath)
	if cfgPath == "" {
		return nil
	}
	if _, statErr := os.Stat(cfgPath); statErr != nil {
		return nil
	}
	homeDir, _ := os.UserHomeDir()
	all := collectConfigAliases(cfgPath, homeDir)
	if prefix == "" {
		return all
	}
	lowerPrefix := strings.ToLower(prefix)
	var filtered []string
	for _, alias := range all {
		if strings.HasPrefix(strings.ToLower(alias), lowerPrefix) {
			filtered = append(filtered, alias)
		}
	}
	return filtered
}

// DiscoverSSHConfigHosts parses ~/.ssh/config (or sshConfigPath /
// LEAPMUX_SSH_CONFIG), following Include globs with cycle detection, skips
// wildcard patterns, and enriches each host entry concurrently using `ssh -G`.
//
// When the OpenSSH `ssh` binary is absent, returns ssh_available=false with a
// nil error so UI and CLI callers can display clear setup instructions.
func DiscoverSSHConfigHosts(ctx context.Context, sshConfigPath string) (*leapmuxv1.DiscoverSshConfigHostsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sshBin, version, ok := DetectSSH(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ok {
		return &leapmuxv1.DiscoverSshConfigHostsResponse{
			SshAvailable: false,
		}, nil
	}

	cfgPath := resolveDiscoveryConfigPath(sshConfigPath)
	resp := &leapmuxv1.DiscoverSshConfigHostsResponse{
		SshAvailable: true,
		SshVersion:   version,
	}
	if cfgPath == "" {
		return resp, nil
	}
	if _, statErr := os.Stat(cfgPath); statErr != nil {
		return resp, nil
	}

	homeDir, _ := os.UserHomeDir()
	aliases, visitedFiles := collectConfigAliasesWithFiles(cfgPath, homeDir)
	if len(aliases) == 0 {
		return resp, nil
	}
	if len(aliases) > maxDiscoveredSSHConfigAliases {
		aliases = aliases[:maxDiscoveredSSHConfigAliases]
	}

	cacheKey := buildDiscoverCacheKey(sshBin, cfgPath, visitedFiles)
	if cached, ok := lookupDiscoverCache(cacheKey); ok {
		return cached, nil
	}

	runner := &Runner{
		SSHBinary:     sshBin,
		SSHConfigPath: cfgPath,
	}
	hosts := make([]*leapmuxv1.SshConfigHost, len(aliases))
	workers := min(len(aliases), 8)
	jobs := make(chan int, len(aliases))
	for i := range aliases {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				alias := aliases[idx]
				entry := &leapmuxv1.SshConfigHost{Alias: alias}
				if ctx.Err() == nil {
					if resolved, gErr := runner.ResolveSSHConfig(ctx, &leapmuxv1.SshHostConfig{Target: alias}); gErr == nil {
						entry.Hostname = resolved["hostname"]
						entry.User = resolved["user"]
						if p, pErr := strconv.ParseInt(resolved["port"], 10, 32); pErr == nil && p > 0 && p <= 65535 {
							entry.Port = int32(p)
						}
						if pj := resolved["proxyjump"]; pj != "" && !strings.EqualFold(pj, "none") {
							entry.ProxyJump = pj
						}
						if idf := resolved["identityfile"]; idf != "" {
							// ssh -G prints the first identityfile when parsed with first-wins.
							entry.IdentityFile = idf
						}
					}
				}
				hosts[idx] = entry
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resp.Hosts = hosts
	storeDiscoverCache(cacheKey, resp)
	return resp, nil
}

// SavedHostRef pairs a persisted SSH host ID with its config for annotating
// discovered ~/.ssh/config entries.
type SavedHostRef struct {
	ID     string
	Config *leapmuxv1.SshHostConfig
}

// AnnotateDiscoveredHosts marks discovered ~/.ssh/config entries whose alias
// matches a saved host's raw or canonical target.
func AnnotateDiscoveredHosts(discovered []*leapmuxv1.SshConfigHost, saved []SavedHostRef) {
	if len(discovered) == 0 || len(saved) == 0 {
		return
	}
	savedByTarget := make(map[string]string, len(saved)*2)
	for _, s := range saved {
		if s.Config == nil {
			continue
		}
		if raw := strings.ToLower(strings.TrimSpace(s.Config.GetTarget())); raw != "" {
			savedByTarget[raw] = s.ID
		}
		if canonical, err := CanonicalTarget(s.Config); err == nil {
			savedByTarget[strings.ToLower(canonical)] = s.ID
		}
	}
	for _, h := range discovered {
		if savedID, ok := savedByTarget[strings.ToLower(strings.TrimSpace(h.GetAlias()))]; ok {
			h.AlreadySaved = true
			h.SavedHostId = savedID
		}
	}
}

func detectSSHVersion(ctx context.Context, sshBin string) string {
	var (
		statOK    bool
		size      int64
		modTimeNs int64
	)
	if info, err := os.Stat(sshBin); err == nil {
		statOK = true
		size = info.Size()
		modTimeNs = info.ModTime().UnixNano()
		sshVersionCacheMu.Lock()
		if cached, ok := sshVersionCache[sshBin]; ok && cached.size == size && cached.modTimeNs == modTimeNs {
			sshVersionCacheMu.Unlock()
			return cached.version
		}
		sshVersionCacheMu.Unlock()
	}

	cmd := exec.CommandContext(ctx, sshBin, "-V")
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	if statOK && line != "" {
		sshVersionCacheMu.Lock()
		if len(sshVersionCache) >= maxDiscoverCacheEntries {
			clear(sshVersionCache)
		}
		sshVersionCache[sshBin] = sshVersionCacheEntry{
			size:      size,
			modTimeNs: modTimeNs,
			version:   line,
		}
		sshVersionCacheMu.Unlock()
	}
	return line
}

func buildDiscoverCacheKey(sshBin, cfgPath string, visitedFiles []string) string {
	var b strings.Builder
	b.WriteString(sshBin)
	if info, err := os.Stat(sshBin); err == nil {
		fmt.Fprintf(&b, "|%d|%d", info.Size(), info.ModTime().UnixNano())
	}
	b.WriteByte('\x00')
	b.WriteString(cfgPath)
	for _, path := range visitedFiles {
		b.WriteByte('\x00')
		b.WriteString(path)
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(&b, "|%d|%d", info.Size(), info.ModTime().UnixNano())
		}
	}
	return b.String()
}

func lookupDiscoverCache(key string) (*leapmuxv1.DiscoverSshConfigHostsResponse, bool) {
	now := time.Now()
	sshDiscoverCacheMu.Lock()
	defer sshDiscoverCacheMu.Unlock()
	entry, ok := sshDiscoverCache[key]
	if !ok {
		return nil, false
	}
	if now.After(entry.expiresAt) {
		delete(sshDiscoverCache, key)
		return nil, false
	}
	return proto.CloneOf(entry.resp), true
}

func storeDiscoverCache(key string, resp *leapmuxv1.DiscoverSshConfigHostsResponse) {
	sshDiscoverCacheMu.Lock()
	defer sshDiscoverCacheMu.Unlock()
	if len(sshDiscoverCache) >= maxDiscoverCacheEntries {
		clear(sshDiscoverCache)
	}
	sshDiscoverCache[key] = sshDiscoverCacheEntry{
		expiresAt: time.Now().Add(sshConfigDiscoverCacheTTL),
		resp:      proto.CloneOf(resp),
	}
}

func resolveDiscoveryConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := strings.TrimSpace(os.Getenv(EnvSSHConfig)); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// walkSSHConfigFiles traverses an OpenSSH config file and its Include globs
// with symlink-aware cycle detection. For each directive line it invokes
// visit(keyLower, args), which returns (followInclude, stop). When a file
// starts, onEnterFile (if non-nil) receives the canonical file path and returns
// an optional restore callback run when traversal leaves that file.
func walkSSHConfigFiles(
	configPath, homeDir string,
	onEnterFile func(canonPath string) func(),
	visit func(keyLower string, args []string) (followInclude bool, stop bool),
) {
	visited := make(map[string]bool)
	stopped := false

	var walk func(path string)
	walk = func(path string) {
		if stopped {
			return
		}
		canon := canonicalizeConfigPath(path)
		if visited[canon] {
			return
		}
		visited[canon] = true

		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()

		if onEnterFile != nil {
			if onExit := onEnterFile(canon); onExit != nil {
				defer onExit()
			}
		}
		baseDir := filepath.Dir(path)
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			if stopped {
				return
			}
			key, args := parseSSHConfigLine(scanner.Text())
			if key == "" {
				continue
			}
			keyLower := strings.ToLower(key)
			followInclude, stop := visit(keyLower, args)
			if stop {
				stopped = true
				return
			}
			if keyLower == "include" && followInclude {
				for _, pattern := range args {
					for _, incPath := range expandIncludePattern(pattern, baseDir, homeDir) {
						walk(incPath)
						if stopped {
							return
						}
					}
				}
			}
		}
	}

	walk(configPath)
}

// collectConfigAliases traverses an OpenSSH config file and its Include globs
// with cycle detection, returning unique concrete Host aliases in file order.
func collectConfigAliases(configPath, homeDir string) []string {
	aliases, _ := collectConfigAliasesWithFiles(configPath, homeDir)
	return aliases
}

func collectConfigAliasesWithFiles(configPath, homeDir string) ([]string, []string) {
	seen := make(map[string]bool)
	var aliases []string
	var visitedFiles []string

	walkSSHConfigFiles(
		configPath,
		homeDir,
		func(canonPath string) func() {
			visitedFiles = append(visitedFiles, canonPath)
			return nil
		},
		func(keyLower string, args []string) (bool, bool) {
			switch keyLower {
			case "include":
				return true, false
			case "host":
				for _, pat := range args {
					if isWildcardHostPattern(pat) {
						continue
					}
					if _, err := ParseTarget(pat); err != nil {
						continue
					}
					if !seen[pat] {
						seen[pat] = true
						aliases = append(aliases, pat)
					}
				}
			}
			return false, false
		},
	)
	return aliases, visitedFiles
}

// extractQuotedUserKnownHostsTokens walks the Include-aware SSH config chain
// for the given target alias/host and returns the first matching
// UserKnownHostsFile directive's parsed tokens (preserving quoted spaces).
// Returns (nil, false) when no concrete Host block sets UserKnownHostsFile or
// when a Match block could affect evaluation.
func extractQuotedUserKnownHostsTokens(configPath, target, homeDir string) ([]string, bool) {
	if configPath == "" {
		return nil, false
	}
	if _, err := os.Stat(configPath); err != nil {
		return nil, false
	}
	var (
		found   []string
		matched bool
		active  = true
	)

	walkSSHConfigFiles(
		configPath,
		homeDir,
		func(string) func() {
			prev := active
			active = true
			return func() { active = prev }
		},
		func(keyLower string, args []string) (bool, bool) {
			switch keyLower {
			case "host":
				active = matchHostPatterns(args, target)
			case "match":
				// Match blocks cannot be evaluated reliably without ssh -G;
				// deactivate so we only disambiguate unambiguous Host blocks.
				active = false
			case "include":
				return active, false
			case "userknownhostsfile":
				if active && len(args) > 0 {
					found = append([]string(nil), args...)
					matched = true
					return false, true
				}
			}
			return false, false
		},
	)
	return found, matched
}

func matchHostPatterns(patterns []string, target string) bool {
	if len(patterns) == 0 {
		return false
	}
	matched := false
	for _, pat := range patterns {
		negated := false
		if strings.HasPrefix(pat, "!") {
			negated = true
			pat = pat[1:]
		}
		if sshWildcardMatch(pat, target) {
			if negated {
				return false
			}
			matched = true
		}
	}
	return matched
}

// sshWildcardMatch implements OpenSSH '*' and '?' glob matching.
func sshWildcardMatch(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func canonicalizeConfigPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return pathutil.Canonicalize(abs)
	}
	return pathutil.Canonicalize(path)
}

func expandIncludePattern(pattern, baseDir, homeDir string) []string {
	p := pathutil.ExpandHome(pattern, homeDir)
	if !filepath.IsAbs(p) {
		// OpenSSH resolves relative Include patterns against ~/.ssh for user
		// configs, or the including file's directory when using -F.
		candidate := filepath.Join(baseDir, p)
		matches, _ := filepath.Glob(candidate)
		if len(matches) > 0 {
			return matches
		}
		if homeDir != "" {
			p = filepath.Join(homeDir, ".ssh", p)
		} else {
			p = candidate
		}
	}
	matches, err := filepath.Glob(p)
	if err != nil {
		return nil
	}
	return matches
}

func isWildcardHostPattern(pat string) bool {
	return pat == "" || strings.HasPrefix(pat, "!") || strings.ContainsAny(pat, "*?")
}

// parseSSHConfigLine parses one OpenSSH config line into its keyword and
// quote-aware argument tokens. Comments starting with '#' and blank lines
// return ("", nil).
func parseSSHConfigLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", nil
	}
	// Strip unquoted trailing comments.
	var tokens []string
	var cur strings.Builder
	inQuote := false
	hasToken := false

	flush := func() {
		if hasToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			hasToken = false
		}
	}

	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inQuote {
			if ch == '"' {
				inQuote = false
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '"':
			inQuote = true
			hasToken = true
		case '#':
			if !hasToken {
				flush()
				i = len(line)
			} else {
				cur.WriteByte(ch)
			}
		case ' ', '\t':
			flush()
		case '=':
			// First '=' separates keyword from value in OpenSSH config.
			if len(tokens) == 0 && hasToken {
				flush()
			} else if len(tokens) == 1 && !hasToken {
				// Skip standalone '=' between keyword and value.
			} else {
				cur.WriteByte(ch)
				hasToken = true
			}
		default:
			cur.WriteByte(ch)
			hasToken = true
		}
	}
	flush()
	if len(tokens) == 0 {
		return "", nil
	}
	return tokens[0], tokens[1:]
}
