package sshworker

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// DiscoverSSHConfigHosts parses ~/.ssh/config (or sshConfigPath /
// LEAPMUX_SSH_CONFIG), following Include globs with cycle detection, skips
// wildcard patterns, and enriches each host entry using `ssh -G`.
//
// When the OpenSSH `ssh` binary is absent, returns ssh_available=false with a
// nil error so UI and CLI callers can display clear setup instructions.
func DiscoverSSHConfigHosts(ctx context.Context, sshConfigPath string) (*leapmuxv1.DiscoverSshConfigHostsResponse, error) {
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return &leapmuxv1.DiscoverSshConfigHostsResponse{
			SshAvailable: false,
		}, nil
	}

	version := detectSSHVersion(ctx, sshBin)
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
	aliases := collectConfigAliases(cfgPath, homeDir)
	if len(aliases) == 0 {
		return resp, nil
	}

	runner := &Runner{
		SSHBinary:     sshBin,
		SSHConfigPath: cfgPath,
	}
	hosts := make([]*leapmuxv1.SshConfigHost, 0, len(aliases))
	for _, alias := range aliases {
		entry := &leapmuxv1.SshConfigHost{Alias: alias}
		resolved, gErr := runner.ResolveSSHConfig(ctx, &leapmuxv1.SshHostConfig{Target: alias})
		if gErr == nil {
			entry.Hostname = resolved["hostname"]
			entry.User = resolved["user"]
			if p, pErr := strconv.Atoi(resolved["port"]); pErr == nil && p > 0 {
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
		hosts = append(hosts, entry)
	}
	resp.Hosts = hosts
	return resp, nil
}

func detectSSHVersion(ctx context.Context, sshBin string) string {
	cmd := exec.CommandContext(ctx, sshBin, "-V")
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	return line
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

// collectConfigAliases traverses an OpenSSH config file and its Include globs
// with cycle detection, returning unique concrete Host aliases in file order.
func collectConfigAliases(configPath, homeDir string) []string {
	visited := make(map[string]bool)
	seen := make(map[string]bool)
	var aliases []string

	var walk func(path string)
	walk = func(path string) {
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

		baseDir := filepath.Dir(path)
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			key, args := parseSSHConfigLine(scanner.Text())
			if key == "" {
				continue
			}
			switch strings.ToLower(key) {
			case "include":
				for _, pattern := range args {
					for _, incPath := range expandIncludePattern(pattern, baseDir, homeDir) {
						walk(incPath)
					}
				}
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
		}
	}

	walk(configPath)
	return aliases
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
	visited := make(map[string]bool)
	var (
		found   []string
		matched bool
	)

	var walk func(path string, parentActive bool)
	walk = func(path string, parentActive bool) {
		if matched {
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

		baseDir := filepath.Dir(path)
		active := parentActive
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			if matched {
				return
			}
			key, args := parseSSHConfigLine(scanner.Text())
			if key == "" {
				continue
			}
			switch strings.ToLower(key) {
			case "host":
				active = matchHostPatterns(args, target)
			case "match":
				// Match blocks cannot be evaluated reliably without ssh -G;
				// deactivate so we only disambiguate unambiguous Host blocks.
				active = false
			case "include":
				if !active {
					continue
				}
				for _, pattern := range args {
					for _, incPath := range expandIncludePattern(pattern, baseDir, homeDir) {
						walk(incPath, true)
					}
				}
			case "userknownhostsfile":
				if active && len(args) > 0 {
					found = append([]string(nil), args...)
					matched = true
					return
				}
			}
		}
	}

	walk(configPath, true)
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
	if eval, err := filepath.EvalSymlinks(path); err == nil {
		return eval
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

func expandIncludePattern(pattern, baseDir, homeDir string) []string {
	p := pattern
	if strings.HasPrefix(p, "~/") && homeDir != "" {
		p = filepath.Join(homeDir, p[2:])
	} else if !filepath.IsAbs(p) {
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
