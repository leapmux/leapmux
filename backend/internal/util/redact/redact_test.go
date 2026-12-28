package redact_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/redact"
)

func TestRedactorTextScrubsTokensURLsEmailsAssignmentsAndSecrets(t *testing.T) {
	t.Parallel()

	r := redact.New("/home/ada", []string{
		"",
		"test", // 4 characters: must stay untouched
		"plain-credential-value-99",
	})

	cases := []struct {
		name      string
		input     string
		want      string
		forbidden []string
	}{
		{
			name:  "empty text",
			input: "",
			want:  "",
		},
		{
			name:      "known token forms",
			input:     "sk-ant-api03-12345678 ghp_1234567890abcdef gho_abcdef1234567890 github_pat_11ABCDEF_12345678 xoxb-1234567890-abcdef AKIAIOSFODNN7EXAMPLE AIzaSyD-1234567890abcdef eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3OCJ9.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
			want:      "[redacted] [redacted] [redacted] [redacted] [redacted] [redacted] [redacted] [redacted]",
			forbidden: []string{"sk-ant", "ghp_", "gho_", "github_pat_", "xoxb-", "AKIA", "AIza", "eyJhbG"},
		},
		{
			name:      "bearer header",
			input:     "Authorization: Bearer opaque-bearer-secret-value",
			want:      "Authorization: Bearer [redacted]",
			forbidden: []string{"opaque-bearer-secret-value"},
		},
		{
			name:      "url with userinfo and query",
			input:     "request failed for https://alice:hunter2@api.example.com/v1/models?api_key=abc&foo=bar#top.",
			want:      "request failed for https://[redacted]@api.example.com/v1/models?[redacted]#top.",
			forbidden: []string{"alice", "hunter2", "api_key=abc", "foo=bar"},
		},
		{
			name:      "url containing configured secret still redacts userinfo and query",
			input:     "request failed for https://alice:plain-credential-value-99@api.example.com/v1?session=xyz",
			want:      "request failed for https://[redacted]@api.example.com/v1?[redacted]",
			forbidden: []string{"alice", "plain-credential-value-99", "session=xyz"},
		},
		{
			name:      "email address",
			input:     "signed in as ada.lovelace+dev@example.co.uk",
			want:      "signed in as [redacted]",
			forbidden: []string{"ada.lovelace", "example.co.uk"},
		},
		{
			name:      "key token secret password assignments",
			input:     `API_KEY=myval123 auth_token="quoted val" client_secret='single' DB_PASSWORD=pw123 {"accessToken": "tok-abc"} x-api-key: hdrval`,
			want:      `API_KEY=[redacted] auth_token=[redacted] client_secret=[redacted] DB_PASSWORD=[redacted] {"accessToken": "[redacted]"} x-api-key: [redacted]`,
			forbidden: []string{"myval123", "quoted val", "single", "pw123", "tok-abc", "hdrval"},
		},
		{
			name:      "assignments and bearer holding known token or configured secret keep clean placeholder",
			input:     "OPENAI_API_KEY=sk-ant-api03-12345678 DEEPSEEK_API_KEY=plain-credential-value-99 Authorization: Bearer plain-credential-value-99 x-api-key: sk-ant-api03-12345678\napi_key: plain-credential-value-99",
			want:      "OPENAI_API_KEY=[redacted] DEEPSEEK_API_KEY=[redacted] Authorization: Bearer [redacted] x-api-key: [redacted]\napi_key: [redacted]",
			forbidden: []string{"sk-ant", "plain-credential-value-99", "[redacted]]"},
		},
		{
			name:      "bracket-delimited URL and compound assignment with embedded secret preserve outer brackets",
			input:     "[https://alice:plain-credential-value-99@api.example.com/v1?session=xyz] [API_KEY=prefix-plain-credential-value-99-suffix] Bearer prefix-plain-credential-value-99-suffix",
			want:      "[https://[redacted]@api.example.com/v1?[redacted]] [API_KEY=[redacted]] Bearer [redacted]",
			forbidden: []string{"alice", "session=xyz", "prefix-", "-suffix", "plain-credential-value-99"},
		},
		{
			name:      "explicit environment secret and short secret",
			input:     "test failed with plain-credential-value-99 in stderr",
			want:      "test failed with [redacted] in stderr",
			forbidden: []string{"plain-credential-value-99"},
		},
		{
			name:  "escape sequences stripped before redaction",
			input: "\x1b[31mAPI_KEY=rawsecret\x1b[0m",
			want:  "API_KEY=[redacted]",
		},
		{
			name:      "github app/refresh tokens and AWS STS keys",
			input:     "ghs_1234567890abcdef ghu_1234567890abcdef ghr_1234567890abcdef ASIAIOSFODNN7EXAMPLE",
			want:      "[redacted] [redacted] [redacted] [redacted]",
			forbidden: []string{"ghs_", "ghu_", "ghr_", "ASIA"},
		},
		{
			name:      "auth headers and cookie headers without false positives on prose",
			input:     "Authorization: Basic dXNlcjpwYXNz\nAuthorization: Token tok123456789\nProxy-Authorization: Basic cHJveHk6cGFzcw==\nCookie: sid=abc123; theme=dark\nSet-Cookie: JSESSIONID=9876543210; HttpOnly\nbasic auth failed; token expired; bad cookie: missing",
			want:      "Authorization: Basic [redacted]\nAuthorization: Token [redacted]\nProxy-Authorization: Basic [redacted]\nCookie: [redacted]\nSet-Cookie: [redacted]\nbasic auth failed; token expired; bad cookie: missing",
			forbidden: []string{"dXNlcjpwYXNz", "tok123456789", "cHJveHk6cGFzcw==", "sid=abc123", "JSESSIONID=9876543210"},
		},
		{
			name:      "escaped quotes in JSON and double-encoded JSON payloads",
			input:     `{"password":"foo\"bar","Authorization":"Basic dXNlcjpwYXNz"} body="{\"api_key\":\"secret-val-123\",\"password\":\"a\\\"b\"}"`,
			want:      `{"password":"[redacted]","Authorization":"[redacted]"} body="{\"api_key\":\"[redacted]\",\"password\":\"[redacted]\"}"`,
			forbidden: []string{"foo", "bar", "dXNlcjpwYXNz", "secret-val-123"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := r.Text(tc.input)
			assert.Equal(t, tc.want, got)
			for _, bad := range tc.forbidden {
				assert.NotContains(t, got, bad)
			}
		})
	}
}

func TestRedactorHomeDirectoryBoundaries(t *testing.T) {
	t.Parallel()

	r := redact.New("/home/ada", nil)

	assert.Equal(t, "~", r.Path("/home/ada"))
	assert.Equal(t, "~/x", r.Path("/home/ada/x"))
	assert.Equal(t, "/home/adam/x", r.Path("/home/adam/x"))

	assert.Equal(t, "dir ~ and ~/x and /home/adam/x", r.Text("dir /home/ada and /home/ada/x and /home/adam/x"))
	assert.Equal(t, "PATH=~/bin:/usr/bin", r.Text("PATH=/home/ada/bin:/usr/bin"))
	assert.Equal(t, "file://~/x", r.Text("file:///home/ada/x"))

	win := redact.New(`C:\Users\Ada`, nil)
	assert.Equal(t, "~", win.Path(`C:\Users\Ada`))
	assert.Equal(t, "~/x", win.Path(`c:/users/ada/x`))
	assert.Equal(t, `C:\Users\Adam`, win.Path(`C:\Users\Adam`))
}

func TestRedactorTruncates10KiBKeepingHeadAndTailAfterRedaction(t *testing.T) {
	t.Parallel()

	r := redact.New("/home/ada", []string{"secret-straddling-the-cut-point"})

	// Place the head token starting at byte 2039 so a pre-redaction cut at byte
	// 2045 would leave only "sk-hea" (< 8 suffix chars, bypassing knownTokenPattern).
	head := "HEAD_CAUSE " + strings.Repeat("a", 2027) + " "
	// Place the tail secret so a pre-redaction cut at len-2046 splits it in half
	// (leaving only "g-the-cut-point", bypassing literal secret replacement).
	middle := "sk-headcut1234567890 " + strings.Repeat("m", 6500) + " secret-straddling-the-cut-point"
	tail := " " + strings.Repeat("z", 2018) + " TAIL_STDERR"
	input := head + middle + tail
	assert.Greater(t, len(input), 10<<10)

	got := r.Text(input)
	assert.LessOrEqual(t, len(got), 4<<10)
	assert.True(t, utf8.ValidString(got))
	assert.True(t, strings.HasPrefix(got, "HEAD_CAUSE "))
	assert.True(t, strings.HasSuffix(got, " TAIL_STDERR"))
	assert.NotContains(t, got, "sk-hea")
	assert.NotContains(t, got, "sk-headcut")
	assert.NotContains(t, got, "1234567890")
	assert.NotContains(t, got, "secret-straddling")
	assert.NotContains(t, got, "cut-point")
}

func TestRedactorEdgeCases(t *testing.T) {
	t.Parallel()

	// A nil receiver still scrubs tokens and strips escapes without panicking.
	var nilRedactor *redact.Redactor
	assert.Equal(t, "/home/ada/bin", nilRedactor.Path("\x1b[32m/home/ada/bin\x1b[0m"))
	assert.Equal(t, "Bearer [redacted]", nilRedactor.Text("Bearer my-bearer-secret-123"))

	// Bare filesystem roots must never be replaced with "~".
	unixRoot := redact.New("/", nil)
	assert.Equal(t, "/usr/bin/codex", unixRoot.Path("/usr/bin/codex"))
	assert.Equal(t, "path /usr/bin/codex", unixRoot.Text("path /usr/bin/codex"))

	winRoot := redact.New(`C:\`, nil)
	assert.Equal(t, `C:\Tools\codex.exe`, winRoot.Path(`C:\Tools\codex.exe`))

	// Longer secrets must be replaced before shorter prefixes so no suffix leaks.
	overlap := redact.New("", []string{"secret-prefix", "secret-prefix-suffix-99"})
	got := overlap.Text("failed with secret-prefix-suffix-99 and secret-prefix")
	assert.Equal(t, "failed with [redacted] and [redacted]", got)
	assert.NotContains(t, got, "suffix-99")

	// Empty query string keeps "?" without adding a spurious placeholder.
	assert.Equal(t, "https://api.example.com/v1?", overlap.Text("https://api.example.com/v1?"))

	// Multi-byte UTF-8 characters straddling the 4 KiB head/tail cut stay valid UTF-8.
	multiByte := strings.Repeat("한", 2000) // 6,000 bytes (> 4 KiB)
	truncated := overlap.Text(multiByte)
	assert.LessOrEqual(t, len(truncated), 4<<10)
	assert.True(t, utf8.ValidString(truncated))
	assert.Contains(t, truncated, "\n...\n")
}
