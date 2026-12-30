package repoidentity

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// A user copies the URL of a clone, or the key that LeapMux prints. Both must give the key that an agent in
// this clone reads.
func TestStatedKey_IsTheOneOfTheClone(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "repository_key_conformance.json"))
	require.NoError(t, err)
	var fixture normalizeCases
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.NotEmpty(t, fixture.Cases)
	for _, c := range fixture.Cases {
		key, sure := statedKey(c.URL, func(host string) string {
			if real, ok := c.SSHHosts[host]; ok {
				return real
			}
			return host
		})
		assert.Equal(t, c.Key, key, c.Name)
		assert.Equal(t, c.Key != "", sure, "%s: a URL states its host", c.Name)
		if c.Key != "" {
			again, _ := statedKey(c.Key, noAlias)
			assert.Equal(t, c.Key, again, "%s: a key stands for itself", c.Name)
		}
	}
}

func TestStatedKey(t *testing.T) {
	t.Parallel()
	local := localPrefix + id.Generate()
	long := "example.com/" + strings.Repeat("x", contracts.MemoryLimitsRepositoryKeyMaxBytes-len("example.com/"))
	for stated, want := range map[string]struct {
		key  string
		sure bool
	}{
		" GitHub.com/Acme/App.git/ ":          {"github.com/acme/app", true},
		"git.example.com/Team/App":            {"git.example.com/Team/App", true},
		"git.example.com:443/team/app":        {"git.example.com:443/team/app", true},
		"git.example.com/team/c#":             {"git.example.com/team/c#", true},
		"git.example.com/team/100%":           {"git.example.com/team/100%", true},
		"gitserver:8080/team/app":             {"gitserver:8080/team/app", true},
		"git@gitserver/team/app":              {"gitserver/team/app", true},
		"git@github.com:123/app":              {"github.com/123/app", true},
		"me:secret@git.example.com:8443/t/a":  {"git.example.com:8443/t/a", true},
		"me:secret@github.com/acme/app":       {"github.com/acme/app", true},
		"me:secret@github.com:acme/app":       {"github.com/acme/app", true},
		"https://ghp_token@github.com/acme/a": {"github.com/acme/a", true},
		local:                                 {local, true},
		long:                                  {long, true},

		"acme/app":           {"acme/app", false},
		"gitserver/team/app": {"gitserver/team/app", false},

		long + "x":                               {},
		"app":                                    {},
		"github.com":                             {},
		"/github.com/acme/app":                   {},
		"local/app":                              {},
		"../app":                                 {},
		"two words/app":                          {},
		"github.com/acme/app\n":                  {"github.com/acme/app", true},
		"github.com/ac\nme/app":                  {},
		"github.com/ac\x00me/app":                {},
		"[::1]:team/app":                         {},
		"https://me:sec/ret@github.com/acme/app": {},
		"https://me:12/34@github.com/acme/app":   {},
		"me:sec/ret@github.com:acme/app":         {},
		"me:12/34@github.com/acme/app":           {},
		"gcrypt::https://me:12/3@github.com/acme/ap": {},
	} {
		key, sure := statedKey(stated, noAlias)
		assert.Equal(t, want.key, key, stated)
		assert.Equal(t, want.sure, sure, stated)
	}
}
