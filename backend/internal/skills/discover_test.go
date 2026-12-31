package skills

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func writeSkillMD(t *testing.T, dir, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	p := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	return p
}

func TestDiscoverEntries_SymlinkCycleAndDotfileDedup(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	agentsRoot := filepath.Join(tmp, ".agents", "skills")
	writeSkillMD(t, filepath.Join(agentsRoot, "deploy"), "---\nname: deploy\ndescription: Deploy app\n---\n")

	// Symlink cycle inside the root.
	loopDir := filepath.Join(agentsRoot, "nested")
	require.NoError(t, os.MkdirAll(loopDir, 0o755))
	createSymlinkOrSkip(t, agentsRoot, filepath.Join(loopDir, "loop"))

	// Dotfile symlink pointing ~/.claude/skills -> ~/.agents/skills.
	claudeParent := filepath.Join(tmp, ".claude")
	require.NoError(t, os.MkdirAll(claudeParent, 0o755))
	claudeRoot := filepath.Join(claudeParent, "skills")
	createSymlinkOrSkip(t, agentsRoot, claudeRoot)

	entries, err := DiscoverEntries(t.Context(), ScanConfig{
		Roots: []ScanRoot{
			{Dir: claudeRoot, Source: leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER, SourceLabel: "~/.claude/skills"},
			{Dir: agentsRoot, Source: leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER, SourceLabel: "~/.agents/skills"},
		},
	})
	require.NoError(t, err)
	require.Len(t, entries, 1, "cycle must terminate and duplicate symlinked root must deduplicate")
	assert.Equal(t, "deploy", entries[0].Name)
	assert.True(t, entries[0].UserInvocable)
}

func TestDiscoverEntries_ProjectSymlinkEscapingRepoRoot(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside-skill")
	outsideSkillMD := writeSkillMD(t, outside, "---\nname: ext\ndescription: External skill\n---\n")

	repo := filepath.Join(tmp, "repo")
	projectSkills := filepath.Join(repo, ".agents", "skills")
	require.NoError(t, os.MkdirAll(projectSkills, 0o755))
	createSymlinkOrSkip(t, outside, filepath.Join(projectSkills, "ext"))

	entries, err := DiscoverEntries(t.Context(), ScanConfig{
		Roots: []ScanRoot{
			{
				Dir:         projectSkills,
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: ".agents/skills",
				RepoRoot:    repo,
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, canonicalDiscoverPath(outsideSkillMD), entries[0].SourcePath)
	assert.True(t, entries[0].EscapesRepoRoot, "symlink resolving outside repo root must be flagged")
}

func TestDiscoverEntries_UnknownKeysMalformedAndOversizedFrontmatter(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeSkillMD(t, filepath.Join(root, "good"), "---\nname: good\ndescription: Third-party skill\nallowed-tools: [Bash, Read]\ncontext: fork\nmodel: sonnet\nargument-hint: <target>\n---\n")
	writeSkillMD(t, filepath.Join(root, "malformed"), "---\nname: [broken\n---\n")
	writeSkillMD(t, filepath.Join(root, "oversized"), "---\nname: big\ndescription: "+strings.Repeat("x", 70*1024)+"\n---\n")

	entries, err := DiscoverEntries(t.Context(), ScanConfig{
		Roots: []ScanRoot{{Dir: root, Source: leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER}},
	})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "good", entries[0].Name)
	assert.Equal(t, "Third-party skill", entries[0].Description)
	assert.Equal(t, "<target>", entries[0].ArgumentHint)
}

func TestDiscoverEntries_LeapMuxMarkerStampsSource(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	skillDir := filepath.Join(root, "leapmux-review")
	writeSkillMD(t, skillDir, "---\nname: leapmux-review\ndescription: Review\n---\n")
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, MarkerFileName), []byte(`{"name":"leapmux-review"}`), 0o644))

	entries, err := DiscoverEntries(t.Context(), ScanConfig{
		Roots: []ScanRoot{{Dir: root, Source: leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER}},
	})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_LEAPMUX, entries[0].Source)
}

func TestDiscoverEntries_DepthLimitAndFlatMarkdown(t *testing.T) {
	t.Parallel()

	skillRoot := t.TempDir()
	writeSkillMD(t, filepath.Join(skillRoot, "a", "b", "depth3"), "---\nname: depth3\ndescription: Nested depth 3\n---\n")
	writeSkillMD(t, filepath.Join(skillRoot, "a", "b", "c", "depth4"), "---\nname: depth4\ndescription: Nested depth 4\n---\n")

	cmdRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(cmdRoot, "team"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cmdRoot, "review.md"), []byte("# Review PR\nCheck diff.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(cmdRoot, "team", "deploy.md"), []byte("---\ndescription: Deploy service\nargument-hint: <env>\n---\nDeploy now\n"), 0o644))

	entries, err := DiscoverEntries(t.Context(), ScanConfig{
		Roots: []ScanRoot{
			{Dir: skillRoot, Source: leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT},
			{
				Dir:          cmdRoot,
				Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
				FlatMarkdown: true,
			},
		},
	})
	require.NoError(t, err)
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name
	}
	assert.Contains(t, names, "depth3")
	assert.NotContains(t, names, "depth4")
	assert.Contains(t, names, "review")
	assert.Contains(t, names, "team:deploy")
}

func TestDiscoverEntries_CapsAndCanceledContext(t *testing.T) {
	t.Parallel()

	root1 := t.TempDir()
	root2 := t.TempDir()
	for i := range 10 {
		writeSkillMD(t, filepath.Join(root1, fmt.Sprintf("s1-%02d", i)), fmt.Sprintf("---\nname: s1-%02d\ndescription: d\n---\n", i))
		writeSkillMD(t, filepath.Join(root2, fmt.Sprintf("s2-%02d", i)), fmt.Sprintf("---\nname: s2-%02d\ndescription: d\n---\n", i))
	}

	capped, err := DiscoverEntries(t.Context(), ScanConfig{
		Roots:      []ScanRoot{{Dir: root1}, {Dir: root2}},
		MaxPerRoot: 4,
		MaxTotal:   6,
	})
	require.NoError(t, err)
	require.Len(t, capped, 6)

	var fromRoot1, fromRoot2 []string
	for _, entry := range capped {
		switch {
		case strings.HasPrefix(entry.Name, "s1-"):
			fromRoot1 = append(fromRoot1, entry.Name)
		case strings.HasPrefix(entry.Name, "s2-"):
			fromRoot2 = append(fromRoot2, entry.Name)
		default:
			t.Fatalf("unexpected entry name %q", entry.Name)
		}
	}
	assert.Len(t, fromRoot1, 4, "root1 must be capped at MaxPerRoot=4")
	assert.Len(t, fromRoot2, 2, "root2 must fill remaining capacity up to MaxTotal=6")
	assert.Equal(t, []string{"s1-00", "s1-01", "s1-02", "s1-03"}, fromRoot1)
	assert.Equal(t, []string{"s2-00", "s2-01"}, fromRoot2)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = DiscoverEntries(ctx, ScanConfig{
		Roots:   []ScanRoot{{Dir: root1}},
		Timeout: time.Second,
	})
	assert.ErrorIs(t, err, context.Canceled)
}
