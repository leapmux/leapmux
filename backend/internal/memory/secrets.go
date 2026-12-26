package memory

import "regexp"

// secretPattern finds one kind of secret in a text.
type secretPattern struct {
	name string
	hit  *regexp.Regexp
	// allowed matches a hit that is no secret, such as a placeholder. Nil: each hit is one.
	allowed *regexp.Regexp
}

var secretPatterns = func() []secretPattern {
	var out []secretPattern
	for _, p := range []struct{ name, hit, allowed string }{
		{"private key", `-----BEGIN [A-Z ]*PRIVATE KEY-----`, ``},
		{"AWS access key", `\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`, ``},
		{"GitHub token", `\bgh[pousr]_[A-Za-z0-9]{36,}\b`, ``},
		{"GitHub fine-grained token", `\bgithub_pat_[A-Za-z0-9_]{60,}\b`, ``},
		{"GitLab token", `\bglpat-[A-Za-z0-9_-]{20,}`, ``},
		{"Slack token", `\bxox[abeoprs]-[A-Za-z0-9-]{10,}`, ``},
		{"Slack webhook", `https://hooks\.slack\.com/services/[A-Za-z0-9/]{20,}`, ``},
		{"Google API key", `\bAIza[0-9A-Za-z_-]{35}`, ``},
		{"Stripe key", `\b[rs]k_live_[0-9a-zA-Z]{20,}\b`, ``},
		{"Anthropic or OpenAI key", `\bsk-(?:ant-|proj-|svcacct-)[A-Za-z0-9_-]{20,}`, ``},
		{"npm token", `\bnpm_[A-Za-z0-9]{36}\b`, ``},
		{"LeapMux token", `\blmx_[A-Za-z0-9_-]{20,}`, ``},
		{"JSON Web Token", `\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`, ``},
		// The URL of a database on this machine and a placeholder stay allowed. The end of the
		// host matters: localhost.example.com is another machine.
		{
			"password in a URL", `\b[a-z][a-z0-9+.-]*://[^\s/:@]*:[^\s/@]+@[^\s/]*`,
			`@(?:localhost|127\.0\.0\.1|\[::1\])(?:[^A-Za-z0-9.-]|\.?$)|://[^\s/:@]*:(?:[$<{*]|(?:password|pass|secret|xxx+)@)`,
		},
	} {
		pattern := secretPattern{name: p.name, hit: regexp.MustCompile(p.hit)}
		if p.allowed != "" {
			pattern.allowed = regexp.MustCompile(p.allowed)
		}
		out = append(out, pattern)
	}
	return out
}()

// FindSecret returns what kind of secret a text holds, such as "GitHub token", and an empty
// string without one. It knows only the forms of common services, so it finds a mistake and it
// is no guarantee.
func FindSecret(text string) string {
	for _, p := range secretPatterns {
		for _, hit := range p.hit.FindAllString(text, -1) {
			if p.allowed == nil || !p.allowed.MatchString(hit) {
				return p.name
			}
		}
	}
	return ""
}
