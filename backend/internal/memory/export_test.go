package memory

import (
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const goldenExport = "<!-- leapmux-memory-export 1 -->\n" + `# LeapMux memory, 2026-12-25

## You

### Instructions
<!-- {"instructions":{"level":{"user":{}}}} -->
` + "```text\nAnswer in English.\n```" + `

## github.com/acme/payments-api

### Retry tests use a fake clock
<!-- {"id":"8f2k3m1q0c7d","textSum":"94ef72a9d3e3","entry":{"level":{"repositoryKey":"github.com/acme/payments-api"},"createdAt":"2026-12-20T08:14:00Z","confirmed":true}} -->
` + "```text\nNever sleep in internal/retry. quartz.NewMock gives the clock.\n```" + `

## Checkout retry

### A block
<!-- {"id":"block","textSum":"1b1dea8ef72a","entry":{"level":{"workspaceId":"ws1"}}} -->
` + "`````text\n````sh\ntask test\n````\n`````" + `

## Roles

### On call
<!-- {"id":"oncall","role":{"whenToUse":"Production incidents.","agents":[{"provider":"AGENT_PROVIDER_CODEX","model":"a --\u003e b","options":{"service_tier":"fast"},"workers":["gpu-*"],"systems":["linux"]},{"provider":"AGENT_PROVIDER_CLAUDE_CODE","model":"opus"}]}} -->
` + "```text\nFind the cause first.\n```" + `

## Linked repositories

### github.com/a/b, github.com/c/d
<!-- {"id":"link","repositoryGroup":{"repositoryKeys":["github.com/a/b","github.com/c/d"]}} -->
`

func exportModel() *Model {
	object := func(id string, o *leapmuxv1.StoredObject) Version {
		o.ObjectId = "memory/" + id
		return Version{Object: o, ChangeID: "c-" + id}
	}
	entry := func(id string, e *leapmuxv1.MemoryEntry) Version {
		return object(id, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: e}})
	}
	deleted := entry("gone", &leapmuxv1.MemoryEntry{Title: "Gone", Text: "x", Level: userLevel.Proto()})
	deleted.Object.Deleted = true
	return New([]Version{
		object("i", &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryInstructions{MemoryInstructions: &leapmuxv1.MemoryInstructions{Level: userLevel.Proto(), Text: "Answer in English."}}}),
		entry("8f2k3m1q0c7d", &leapmuxv1.MemoryEntry{
			Title: "Retry tests use a fake clock", Text: "Never sleep in internal/retry. quartz.NewMock gives the clock.",
			Level: repoLevel.Proto(), Confirmed: true, CreatedAt: timestamppb.New(time.Date(2026, 12, 20, 8, 14, 0, 0, time.UTC)),
		}),
		entry("block", &leapmuxv1.MemoryEntry{Title: "A block", Text: "````sh\ntask test\n````", Level: workLevel.Proto()}),
		object("oncall", &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{
			Name: "On call", Instructions: "Find the cause first.", WhenToUse: "Production incidents.",
			Agents: []*leapmuxv1.RoleAgent{
				{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Model: "a --> b", Options: map[string]string{"service_tier": "fast"}, Workers: []string{"gpu-*"}, Systems: []string{"linux"}},
				{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Model: "opus"},
			},
		}}}),
		object("link", &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemoryRepositoryGroup{MemoryRepositoryGroup: &leapmuxv1.MemoryRepositoryGroup{RepositoryKeys: []string{"github.com/a/b", "github.com/c/d"}}}}),
		object(SettingsID, &leapmuxv1.StoredObject{Body: &leapmuxv1.StoredObject_MemorySettings{MemorySettings: &leapmuxv1.MemorySettings{Enabled: true}}}),
		deleted,
	}, Options{
		Now:            time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
		WorkspaceTitle: func(string) string { return "Checkout retry" },
	})
}

func TestExport_TheFormat(t *testing.T) {
	t.Parallel()
	assert.Equal(t, goldenExport, Export(exportModel(), nil))
	only := Export(exportModel(), []Level{repoLevel, roleLevel})
	assert.Contains(t, only, "### Retry tests")
	assert.Contains(t, only, "### On call")
	assert.NotContains(t, only, "Answer in English")
	assert.NotContains(t, only, "Linked repositories")
}

func TestExport_ComesBack(t *testing.T) {
	t.Parallel()
	items, err := ParseExport(goldenExport)
	require.NoError(t, err)
	require.Len(t, items, 5)
	m := exportModel()
	for _, item := range items {
		assert.Empty(t, item.Problem)
		v := m.objects[item.ID]
		switch {
		case item.Entry != nil:
			assert.True(t, proto.Equal(v.Entry(), item.Entry), "%v", item.Entry)
		case item.Role != nil:
			assert.True(t, proto.Equal(v.Object.GetMemoryRole(), item.Role), "%v", item.Role)
		case item.Group != nil:
			assert.True(t, proto.Equal(v.Object.GetMemoryRepositoryGroup(), item.Group))
		default:
			assert.Equal(t, "Answer in English.", item.Instructions.GetText())
			assert.NotNil(t, item.Instructions.GetLevel().GetUser())
		}
	}
	windows, err := ParseExport("\ufeff" + strings.ReplaceAll(goldenExport, "\n", "\r\n"))
	require.NoError(t, err)
	require.Len(t, windows, 5)
	assert.Equal(t, "````sh\ntask test\n````", cleanText(windows[2].Entry.GetText()))
}

func TestParseExport_AfterAnEdit(t *testing.T) {
	t.Parallel()
	edited := strings.NewReplacer("### Retry tests use a fake clock", "###  Fake clocks ", "Never sleep in", "Do not sleep in").Replace(goldenExport)
	edited = strings.Replace(edited, "\n## Checkout retry\n", "\n### By hand\n\n```\nAn entry without a comment.\n```\n\n## Checkout retry\n", 1)
	edited = strings.Replace(edited, "\n### Instructions\n", "\n### About me\n```text\nMy own words.\n```\n\n### Instructions\n", 1)
	items, err := ParseExport(edited)
	require.NoError(t, err)
	require.Len(t, items, 7)
	assert.Equal(t, "Fake clocks", items[2].Entry.GetTitle())
	assert.Contains(t, items[2].Entry.GetText(), "Do not sleep")
	assert.Equal(t, "8f2k3m1q0c7d", items[2].ID)
	byHand := items[3]
	assert.Empty(t, byHand.ID)
	assert.Equal(t, "An entry without a comment.", byHand.Entry.GetText())
	assert.Equal(t, repoLevel.ID, byHand.Entry.GetLevel().GetRepositoryKey(), "the level of its section")
	assert.NotNil(t, items[0].Entry.GetLevel().GetUser())
}

func TestParseExport_DamagedItems(t *testing.T) {
	t.Parallel()
	const good = "\n### Good\n<!-- {\"id\":\"good\",\"entry\":{\"level\":{\"user\":{}}}} -->\n```text\nx\n```\n"
	for name, damaged := range map[string]string{
		"no JSON":                      "<!-- {\"id\": -->\n```text\nx\n```\n",
		"a kind that nobody knows":     "<!-- {\"id\":\"a\",\"note\":{}} -->\n```text\nx\n```\n",
		"two kinds":                    "<!-- {\"id\":\"a\",\"entry\":{},\"role\":{}} -->\n```text\nx\n```\n",
		"a wrong value":                "<!-- {\"id\":\"a\",\"entry\":{\"confirmed\":\"yes\"}} -->\n```text\nx\n```\n",
		"no text":                      "<!-- {\"id\":\"a\",\"entry\":{}} -->\n",
		"no end of the text":           "<!-- {\"id\":\"a\",\"entry\":{}} -->\n````text\nx\n",
		"an ID that is not valid":      "<!-- {\"id\":\"../a\",\"entry\":{}} -->\n```text\nx\n```\n",
		"the ID of the settings":       "<!-- {\"id\":\"settings\",\"entry\":{}} -->\n```text\nx\n```\n",
		"the ID of the read state":     "<!-- {\"id\":\"read-state\",\"entry\":{}} -->\n```text\nx\n```\n",
		"the ID of the tidy state":     "<!-- {\"id\":\"tidy-state\",\"entry\":{}} -->\n```text\nx\n```\n",
		"the ID of another item":       "<!-- {\"id\":\"first\",\"entry\":{}} -->\n```text\nx\n```\n",
		"neither a comment nor a text": "Only a sentence.\n",
	} {
		items, err := ParseExport("<!-- leapmux-memory-export 1 -->\n" + strings.ReplaceAll(good, "good", "first") + "\n### Damaged\n" + damaged + good)
		require.NoError(t, err, name)
		require.Len(t, items, 3, name)
		assert.Equal(t, "Damaged", items[1].Heading, name)
		assert.NotEmpty(t, items[1].Problem, name)
		assert.Nil(t, items[1].Entry, name)
		assert.Equal(t, "good", items[2].ID, name)
		assert.Equal(t, "x", items[2].Entry.GetText(), name)
	}
}

func TestParseExport_AnotherFile(t *testing.T) {
	t.Parallel()
	for _, content := range []string{"", "# A README\n", "<!-- leapmux-memory-export 2 -->\n", "<!-- leapmux-memory-export -->\n", "<!-- leapmux-memory-export x -->\n", "\n" + goldenExport, "<!-- leapmux-memory-export 0 -->"} {
		_, err := ParseExport(content)
		assert.ErrorIs(t, err, ErrNoExport, content)
	}
	items, err := ParseExport("<!-- leapmux-memory-export 1 -->")
	require.NoError(t, err)
	assert.Empty(t, items)
}

// Every text and every title comes back, whatever it holds.
func FuzzExport(f *testing.F) {
	for _, text := range []string{
		"plain", "", "\n", "a\n", "a\r\nb\r\n", "# Heading\n### Another\n<!-- comment -->\n-->", "```\ncode\n```", "`````", "~~~\n```text\n```", "a\u2028b", "<!-- leapmux-memory-export 1 -->", " \t ", "```text",
	} {
		f.Add("A title", text)
	}
	f.Add("### <!-- --> ` `` ```", "x")
	f.Add("Title --> \\u003e \" ' &lt;", "x")
	f.Fuzz(func(t *testing.T, title, text string) {
		if !utf8.ValidString(title) || !utf8.ValidString(text) || title != strings.TrimSpace(title) || strings.ContainsFunc(title, unicode.IsControl) {
			t.Skip()
		}
		entry := &leapmuxv1.MemoryEntry{Title: title, Text: text, Level: Level{Kind: LevelRepository, ID: "a --> b"}.Proto()}
		file := Export(New([]Version{
			{Object: &leapmuxv1.StoredObject{ObjectId: "memory/e", Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: entry}}},
			{Object: &leapmuxv1.StoredObject{ObjectId: "memory/z", Body: &leapmuxv1.StoredObject_MemoryRole{MemoryRole: &leapmuxv1.MemoryRole{Name: title, Instructions: text}}}},
		}, Options{}), nil)
		items, err := ParseExport(file)
		require.NoError(t, err)
		require.Len(t, items, 2, file)
		assert.Empty(t, items[0].Problem)
		assert.True(t, proto.Equal(entry, items[0].Entry), file)
		assert.Equal(t, text, items[1].Role.GetInstructions())
		assert.Equal(t, title, items[1].Role.GetName())
	})
}
