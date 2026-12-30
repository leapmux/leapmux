package memory

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The texts are put together here, so that no scanner takes this file for a leak.
func TestFindSecret(t *testing.T) {
	t.Parallel()
	letters := strings.Repeat("aB3", 30)
	for _, c := range []struct{ name, text, want string }{
		{"a private key", "-----BEGIN " + "OPENSSH PRIVATE KEY-----\nabc", "private key"},
		{"a private key without its kind", "-----BEGIN " + "PRIVATE KEY-----", "private key"},
		{"a public key", "-----BEGIN PUBLIC KEY-----", ""},
		{"an AWS key", "key: AKIA" + strings.Repeat("Q", 16), "AWS access key"},
		{"a temporary AWS key", "ASIA" + strings.Repeat("7", 16) + ".", "AWS access key"},
		{"an AWS key that is too short", "AKIA" + strings.Repeat("Q", 15), ""},
		{"an AWS key inside a longer word", "AKIA" + strings.Repeat("Q", 17), ""},
		{"a GitHub token", "ghp_" + letters[:36], "GitHub token"},
		{"a GitHub token of an app", "ghs_" + letters[:40], "GitHub token"},
		{"a GitHub token that is too short", "ghp_" + letters[:35], ""},
		{"a fine-grained GitHub token", "github_pat_" + letters[:22] + "_" + letters[:59], "GitHub fine-grained token"},
		{"a GitLab token", "glpat-" + letters[:20], "GitLab token"},
		{"a Slack token", "xoxb-" + "1234567890-abc", "Slack token"},
		{"a Slack webhook", "https://hooks.slack.com/services/" + "T00000000/B00000000/" + letters[:24], "Slack webhook"},
		{"a Slack webhook in prose", "Post to (https://hooks.slack.com/services/" + "T00000000/B00000000/" + letters[:24] + ").", "Slack webhook"},
		{"a webhook on another host", "https://hooks.slack.com.example.com/services/" + "T00000000/B00000000/" + letters[:24], ""},
		{"a page of Slack", "https://hooks.slack.com/services/", ""},
		{"a Google key", "AIza" + letters[:35], "Google API key"},
		{"a Stripe key", "sk_live_" + letters[:24], "Stripe key"},
		{"a Stripe key for tests", "sk_test_" + letters[:24], ""},
		{"an Anthropic key", "sk-ant-" + "api03-" + letters[:30], "Anthropic or OpenAI key"},
		{"an OpenAI key", "sk-proj-" + letters[:30], "Anthropic or OpenAI key"},
		{"an npm token", "npm_" + letters[:36], "npm token"},
		{"a LeapMux token", "lmx_" + letters[:43], "LeapMux token"},
		{"a word with the prefix of LeapMux", "lmx_completion", ""},
		{"a JSON Web Token", "eyJ" + letters[:12] + ".eyJ" + letters[:12] + "." + letters[:12], "JSON Web Token"},
		{"two parts of a JSON Web Token", "eyJ" + letters[:12] + ".eyJ" + letters[:12], ""},

		{"a real host", "postgres://app:hunter2@db.internal/app", "password in a URL"},
		{"a real host in a list", "- https://bot:hunter2@git.example.com/team/api.git\n", "password in a URL"},
		{"a password without a user", "redis://:hunter2@db.internal:6379/0", "password in a URL"},
		{"a password without a user on this machine", "redis://:hunter2@localhost:6379", ""},
		{"a variable without a user", "redis://:$PASSWORD@db.internal", ""},
		{"the word password without a user", "redis://:password@db.internal", ""},
		{"an allowed URL without a user before a real one", "redis://:password@db.internal and redis://:hunter2@db.internal", "password in a URL"},
		{"no user and no password", "redis://:@db.internal", ""},
		{"a host that starts with localhost", "postgres://app:hunter2@localhost.example.com/app", "password in a URL"},
		{"a host that starts with the local address", "postgres://app:hunter2@127.0.0.1.example.com/app", "password in a URL"},
		{"an allowed URL before a real one", "postgres://app:app@localhost/app and postgres://app:hunter2@db.internal/app", "password in a URL"},
		{"localhost", "postgres://app:hunter2@localhost/app", ""},
		{"localhost with a port", "postgres://app:hunter2@localhost:5433/app", ""},
		{"localhost with a query", "postgres://app:hunter2@localhost?sslmode=disable", ""},
		{"localhost in brackets", "(postgres://app:hunter2@localhost)", ""},
		{"localhost in quotes", `"postgres://app:hunter2@localhost"`, ""},
		{"localhost in backticks", "`postgres://app:hunter2@localhost`", ""},
		{"localhost at the end of a sentence", "Use postgres://app:hunter2@localhost.", ""},
		{"localhost at the end of a text", "postgres://app:hunter2@localhost", ""},
		{"the local address", "redis://app:hunter2@127.0.0.1:6379", ""},
		{"the local address of IPv6", "redis://app:hunter2@[::1]:6379", ""},
		{"the word password", "https://user:password@host.example.com", ""},
		{"a row of the letter x", "https://user:xxxx@host.example.com", ""},
		{"a variable", "postgres://app:$PASSWORD@db.internal", ""},
		{"a placeholder in brackets", "postgres://app:<password>@db.internal", ""},
		{"a hidden password", "postgres://app:***@db.internal", ""},
		{"a password that only starts like a placeholder", "https://user:password1@host.example.com", "password in a URL"},
		{"a URL without a password", "ssh://git@github.com/acme/api.git", ""},
		{"a port in a path", "http://example.com:8080/a@b", ""},
		{"a port of a short host", "http://host:8080/a@b", ""},
		{"a name in a path", "https://example.com/@name", ""},
		{"a remote of Git", "git@github.com:a/b.git", ""},
		{"a plain text", "Retry tests use a fake clock.", ""},
		{"nothing", "", ""},
	} {
		assert.Equal(t, c.want, FindSecret(c.text), c.name)
	}
}

// The word "secret" is a placeholder, so FindSecret lets these two through. The pattern itself must see them.
func TestFindSecret_PatternOfAPasswordInAURL(t *testing.T) {
	t.Parallel()
	index := slices.IndexFunc(secretPatterns, func(p secretPattern) bool { return p.name == "password in a URL" })
	require.GreaterOrEqual(t, index, 0)
	hit := secretPatterns[index].hit
	for text, want := range map[string]bool{
		"redis://:secret@db.internal": true,
		"postgres://user:secret@db":   true,
		"http://host:8080/a@b":        false,
		"https://example.com/@name":   false,
		"git@github.com:a/b.git":      false,
	} {
		assert.Equal(t, want, hit.MatchString(text), text)
	}
}
