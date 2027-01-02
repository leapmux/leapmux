package skills

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

func createSymlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable on Windows without privileges: %v", err)
		}
		require.NoError(t, err)
	}
}

// verifyDirectoryMatchesCatalog compares every file under repoSkillsDir against
// the embedded catalog, returning an error if any skill or file is missing,
// extra, differs in bytes, or uses an underscore prefix that //go:embed omits.
func verifyDirectoryMatchesCatalog(repoSkillsDir string) error {
	cat := Catalog()
	seenSkills := make(map[string]bool, len(cat))
	for _, s := range cat {
		seenSkills[s.Name] = true
		skillRoot := filepath.Join(repoSkillsDir, s.Name)
		if err := filepath.WalkDir(skillRoot, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if p == skillRoot {
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), "_") {
				rel, _ := filepath.Rel(skillRoot, p)
				return fmt.Errorf("repo skill %q has underscore-prefixed entry %s which //go:embed omits", s.Name, filepath.ToSlash(rel))
			}
			return nil
		}); err != nil {
			return err
		}

		expected := make(map[string][]byte, len(s.Files))
		for _, f := range s.Files {
			expected[f.RelPath] = []byte(f.Content)
		}
		found := make(map[string]bool, len(s.Files))
		if err := walkSkillFiles(os.DirFS(skillRoot), ".", func(rel string, raw []byte) error {
			want, ok := expected[rel]
			if !ok {
				return fmt.Errorf("repo skill %q has extra file %s missing from embedded catalog", s.Name, rel)
			}
			if !bytes.Equal(raw, want) {
				return fmt.Errorf("embedded catalog for %q (%s) differs from %s", s.Name, rel, filepath.Join(skillRoot, filepath.FromSlash(rel)))
			}
			found[rel] = true
			return nil
		}); err != nil {
			return err
		}
		for _, f := range s.Files {
			if !found[f.RelPath] {
				return fmt.Errorf("embedded catalog file %q/%s is missing from %s", s.Name, f.RelPath, skillRoot)
			}
		}
	}
	entries, err := os.ReadDir(repoSkillsDir)
	if err != nil {
		return fmt.Errorf("read repo skills dir %s: %w", repoSkillsDir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if strings.HasPrefix(e.Name(), "_") {
			return fmt.Errorf("repo skills dir has underscore-prefixed entry %q which //go:embed omits", e.Name())
		}
		if !e.IsDir() {
			continue
		}
		if !seenSkills[e.Name()] {
			return fmt.Errorf("repo skill %q is missing from embedded backend/internal/skills/generated/catalog", e.Name())
		}
	}
	return nil
}

func TestBundledSkills_MatchRepoRoot(t *testing.T) {
	// Ensure repo-root skills/ (used by `npx skills add leapmux/leapmux` and
	// Hugo site) stays byte-for-byte identical to the generated embedded catalog.
	repoSkills := testutil.RepoPath(t, "skills")
	require.NoError(t, verifyDirectoryMatchesCatalog(repoSkills))

	cat := Catalog()
	require.Len(t, cat, 8)
	assert.Equal(t, "leapmux", cat[0].Name, "foundational leapmux skill must sort first")

	automations, ok := Lookup("leapmux-automations")
	require.True(t, ok)
	assert.True(t, automations.UserInvocable)
	assert.LessOrEqual(t, len(automations.Description), 1024, "leapmux-automations description must stay <= 1024 chars")
	assert.Contains(t, automations.References, "checks")
	checksRef, ok := automations.Reference("checks")
	require.True(t, ok)
	assert.Equal(t, "references/checks.md", checksRef.RelPath)
	assert.Contains(t, checksRef.Content, "exit 126")

	artifacts, ok := Lookup("leapmux-artifacts")
	require.True(t, ok)
	assert.True(t, artifacts.UserInvocable)
	assert.Contains(t, artifacts.Description, "LEAPMUX_CONTROL_SOCK")
	assert.Contains(t, artifacts.Description, "download")
	assert.Contains(t, artifacts.Description, "screenshots")
	assert.Contains(t, artifacts.Description, "UI mockups")
	assert.Contains(t, artifacts.Content(), "leapmux artifact revise")
	assert.Contains(t, artifacts.Content(), "--fork")
	assert.Contains(t, artifacts.Content(), "leapmux artifact group publish")
	assert.Contains(t, artifacts.Content(), "leapmux artifact group revise")
	assert.Contains(t, artifacts.Content(), "leapmux artifact list")
	assert.Contains(t, artifacts.Content(), "leapmux artifact hide")
	assert.Contains(t, artifacts.Content(), "--base-revision")
	assert.Contains(t, artifacts.Content(), "--source-*")
	assert.Contains(t, artifacts.Content(), "10 MiB")
	assert.Contains(t, artifacts.References, "artifact-authoring")
	artRef, ok := artifacts.Reference("artifact-authoring")
	require.True(t, ok)
	assert.Equal(t, "references/artifact-authoring.md", artRef.RelPath)
	assert.Contains(t, artRef.Content, "leapmux artifact publish")
	assert.Contains(t, artRef.Content, "leapmux artifact group publish --manifest")
	assert.Contains(t, artRef.Content, "--prune")
	assert.Contains(t, artRef.Content, "--base-revision")
	assert.Contains(t, artRef.Content, "screenshots")
	assert.Contains(t, artRef.Content, "UI mockups")
	assert.Contains(t, artRef.Content, "<a href=")
	assert.Contains(t, artRef.Content, "<textarea>")
	assert.Contains(t, artRef.Content, "<select>")

	leapmuxSkill, ok := Lookup("leapmux")
	require.True(t, ok)
	assert.False(t, leapmuxSkill.UserInvocable, "foundational leapmux skill is model-only")
	assert.Contains(t, leapmuxSkill.Content(), ".leapmux/conf/roles.yaml")
	chooseAgents, ok := leapmuxSkill.Reference("choose-agents")
	require.True(t, ok)
	assert.Contains(t, chooseAgents.Content, "--role")
	assert.Contains(t, chooseAgents.Content, "leapmux role list --json")
	assert.Contains(t, chooseAgents.Content, "leapmux role get")
	assert.Contains(t, chooseAgents.Content, "leapmux doctor --provider")

	review, ok := Lookup("leapmux-review")
	require.True(t, ok)
	assert.True(t, review.UserInvocable)
	assert.Contains(t, review.Content(), "as a child tab by passing `--child`")
	assert.Contains(t, review.Content(), "`--parent id:<coordinator>`")
	assert.Contains(t, review.Content(), "fallback provider")
	assert.Contains(t, review.Content(), "--reference choose-agents")
	assert.Contains(t, review.Content(), "--any")
	assert.Contains(t, review.Content(), "leapmux doctor --provider")
	assert.Contains(t, review.Content(), `--role "$ROLE"`)
	assert.Contains(t, review.Content(), "--role-agent")
	assert.Contains(t, review.Content(), "--worker self")
	assert.Contains(t, review.ArgumentHint, "--role <role>")
	assert.Contains(t, review.ArgumentHint, "[--provider <provider>]...")
	assert.Contains(t, review.ArgumentHint, "--reviewers <n>")
	assert.Contains(t, review.References, "review-schemas")
	ref, ok := review.Reference("review-schemas")
	require.True(t, ok)
	assert.Equal(t, "references/review-schemas.md", ref.RelPath)
	ref2, ok := review.Reference("references/review-schemas.md")
	require.True(t, ok)
	assert.Equal(t, ref.ContentHash, ref2.ContentHash)

	council, ok := Lookup("leapmux-council")
	require.True(t, ok)
	assert.True(t, council.UserInvocable)
	assert.Contains(t, council.Content(), "as a child tab by passing `--child`")
	assert.Contains(t, council.Content(), "`--parent id:<coordinator>`")
	assert.Contains(t, council.Content(), "fallback replacement")
	assert.Contains(t, council.Content(), "fallback provider using the same `--child`")
	assert.Contains(t, council.Content(), "--reference choose-agents")
	assert.Contains(t, council.Content(), "--any")
	assert.Contains(t, council.Content(), "leapmux doctor --provider")
	assert.Contains(t, council.Content(), `--role "$ROLE"`)
	assert.Contains(t, council.Content(), "--role-agent")
	assert.Contains(t, council.Content(), "--worker self")
	assert.Contains(t, council.ArgumentHint, "--role <role>")
	assert.Contains(t, council.ArgumentHint, "[--provider <provider>]...")
	assert.Contains(t, council.ArgumentHint, "--members <n>")

	for _, name := range []string{"leapmux-review", "leapmux-council"} {
		s, ok := Lookup(name)
		require.True(t, ok, name)
		for _, block := range extractFencedCodeBlocks(s.Content()) {
			assert.NotContains(t, block, "--provider claude", "%s code block must not hardcode provider claude", name)
			assert.NotContains(t, block, "--provider codex", "%s code block must not hardcode provider codex", name)
		}
	}

	delegate, ok := Lookup("leapmux-delegate")
	require.True(t, ok)
	assert.True(t, delegate.UserInvocable)
	assert.Contains(t, delegate.Content(), "as a child tab by passing `--child`")
	assert.Contains(t, delegate.Content(), "`--parent id:<coordinator>`")
	assert.Contains(t, delegate.Content(), "fallback replacement")
	assert.Contains(t, delegate.Content(), "with `--child` (or `--parent id:<coordinator>`)")
	assert.Contains(t, delegate.Content(), "--reference choose-agents")

	handoff, ok := Lookup("leapmux-handoff")
	require.True(t, ok)
	assert.Contains(t, handoff.Content(), "--reference choose-agents")
	assert.NotContains(t, handoff.Content(), "keep full conversation history")
	assert.NotContains(t, handoff.Content(), "conversation fork")
	assert.NotContains(t, handoff.Content(), "Fork with conversation context")
	assert.Contains(t, handoff.Content(), "leapmux agent fork self --fresh")
	assert.NotContains(t, handoff.Content(), "`leapmux agent fork self`.")
	assert.NotContains(t, handoff.Content(), "leapmux agent fork self \\\n  --worktree")
}

func extractFencedCodeBlocks(md string) []string {
	var blocks []string
	var cur strings.Builder
	inFence := false
	for line := range strings.SplitSeq(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				blocks = append(blocks, cur.String())
				cur.Reset()
				inFence = false
			} else {
				inFence = true
			}
			continue
		}
		if inFence {
			cur.WriteString(line)
			cur.WriteByte('\n')
		}
	}
	return blocks
}

func TestParseFrontmatter_UserInvocableDefault(t *testing.T) {
	t.Parallel()

	omitted, err := parseFrontmatter([]byte("---\nname: demo\ndescription: Demo skill\n---\nBody\n"))
	require.NoError(t, err)
	assert.Nil(t, omitted.UserInvocable)
	assert.True(t, omitted.isUserInvocable(), "omitted user-invocable must default to true")

	explicitFalse, err := parseFrontmatter([]byte("---\nname: demo\ndescription: Demo skill\nuser-invocable: false\n---\nBody\n"))
	require.NoError(t, err)
	require.NotNil(t, explicitFalse.UserInvocable)
	assert.False(t, explicitFalse.isUserInvocable())

	explicitTrue, err := parseFrontmatter([]byte("---\nname: demo\ndescription: Demo skill\nuser-invocable: true\n---\nBody\n"))
	require.NoError(t, err)
	require.NotNil(t, explicitTrue.UserInvocable)
	assert.True(t, explicitTrue.isUserInvocable())

	leapmuxSkill, ok := Lookup("leapmux")
	require.True(t, ok)
	assert.False(t, leapmuxSkill.UserInvocable, "skills/leapmux/SKILL.md must set user-invocable: false")
}

func TestVerifyDirectoryMatchesCatalog_RejectsUnderscoreEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, s := range Catalog() {
		for _, f := range s.Files {
			dst := filepath.Join(root, s.Name, filepath.FromSlash(f.RelPath))
			require.NoError(t, os.MkdirAll(filepath.Dir(dst), 0o755))
			require.NoError(t, os.WriteFile(dst, []byte(f.Content), 0o644))
		}
	}
	require.NoError(t, verifyDirectoryMatchesCatalog(root))

	// Underscore-prefixed file inside a skill fails parity verification.
	badFile := filepath.Join(root, "leapmux", "_draft.md")
	require.NoError(t, os.WriteFile(badFile, []byte("draft\n"), 0o644))
	require.Error(t, verifyDirectoryMatchesCatalog(root))
	require.NoError(t, os.Remove(badFile))

	// Underscore-prefixed empty directory inside a skill fails parity verification.
	badDir := filepath.Join(root, "leapmux", "_hidden")
	require.NoError(t, os.MkdirAll(badDir, 0o755))
	require.Error(t, verifyDirectoryMatchesCatalog(root))
	require.NoError(t, os.Remove(badDir))

	// Underscore-prefixed top-level directory fails parity verification.
	topBadDir := filepath.Join(root, "_wip")
	require.NoError(t, os.MkdirAll(topBadDir, 0o755))
	require.Error(t, verifyDirectoryMatchesCatalog(root))
}

var skillRelativeRefLink = regexp.MustCompile(`references/[a-zA-Z0-9._-]+\.md`)

// TestBundledSkills_ContractAndMetadata verifies frontmatter discipline,
// SKILL.md word budgets, Codex agents/openai.yaml metadata, and relative link
// integrity across every bundled skill.
func TestBundledSkills_ContractAndMetadata(t *testing.T) {
	// The budget counts words, not lines. A skill writes one paragraph per
	// line, so a line count does not track the context that an agent spends
	// each time it loads the skill. Keep in SKILL.md what every use of the
	// skill needs: an agent reads a file under references/ only when it decides
	// to, so a reference suits content that one branch of the work needs.
	const maxSkillWords = 3500

	type openAISkillYAML struct {
		Interface struct {
			DisplayName      string `yaml:"display_name"`
			ShortDescription string `yaml:"short_description"`
			DefaultPrompt    string `yaml:"default_prompt"`
		} `yaml:"interface"`
	}

	for _, s := range Catalog() {
		words := len(strings.Fields(s.Content()))
		assert.LessOrEqual(t, words, maxSkillWords, "skill %s SKILL.md exceeds %d-word budget (%d words)", s.Name, maxSkillWords, words)

		if s.Name != "leapmux" {
			assert.True(t, s.UserInvocable, "workflow/help skill %s must set user-invocable: true", s.Name)
			assert.NotEmpty(t, s.ArgumentHint, "workflow/help skill %s must set argument-hint", s.Name)
		}

		var openAIFile *SkillFile
		fileSet := make(map[string]bool, len(s.Files))
		for i := range s.Files {
			f := &s.Files[i]
			fileSet[f.RelPath] = true
			if f.RelPath == "agents/openai.yaml" {
				openAIFile = f
			}
		}
		require.NotNil(t, openAIFile, "skill %s must include agents/openai.yaml", s.Name)
		var meta openAISkillYAML
		dec := yaml.NewDecoder(strings.NewReader(openAIFile.Content))
		dec.KnownFields(true)
		require.NoError(t, dec.Decode(&meta), "parse %s/agents/openai.yaml", s.Name)
		assert.NotEmpty(t, meta.Interface.DisplayName, "%s/agents/openai.yaml missing display_name", s.Name)
		assert.NotEmpty(t, meta.Interface.ShortDescription, "%s/agents/openai.yaml missing short_description", s.Name)
		assert.NotEmpty(t, meta.Interface.DefaultPrompt, "%s/agents/openai.yaml missing default_prompt", s.Name)

		for _, match := range skillRelativeRefLink.FindAllString(s.Content(), -1) {
			assert.True(t, fileSet[match], "skill %s refers to missing file %q", s.Name, match)
		}
		// An agent finds a reference only through its SKILL.md.
		for _, name := range s.References {
			assert.Contains(t, s.Content(), "references/"+name+".md", "skill %s has a reference that SKILL.md does not link", s.Name)
		}
	}
}

// The guidance that every use of a skill needs stays in its SKILL.md, because
// an agent reads a file under references/ only when it decides to. The two
// rules for replies also stay in the description of the leapmux skill, which
// an agent sees on every turn, also when it does not load the skill.
func TestBundledSkills_KeepEssentialGuidanceInline(t *testing.T) {
	t.Parallel()

	inline := map[string][]string{
		"leapmux": {
			"worktree overlap", "worktree verify", "worker exec", "file put", "file get",
			"leapmux-artifacts",
			"never unpin a tab",
			"[src/auth.ts:42](src/auth.ts#L42)",
			"[src/auth.ts:42-50](src/auth.ts#L42-L50)",
			`click Auth "src/auth/handler.ts#L42"`,
			"<!-- slide -->",
			"```csv",
			"[src/auth.ts:42](../src/auth.ts#L42)",
			"leapmux artifact group publish", "leapmux guide supervise-agents",
		},
		"leapmux-artifacts": {
			"artifact get", "--revision", "workerId", "nextCursor", "groupId",
			"Two or more files that belong together are one [artifact group](#4-publish), and never separate artifacts.",
			"- A plan and its mockups", "--artifact <id>",
		},
		"leapmux-automations": {"exit 126", "automation test", "pull request", "Bypass only when the user says so", "leapmux role list"},
		"leapmux-handoff":     {"## 7. Verification Commands", "worktree status", "Integration evidence"},
		"leapmux-council":     {"worktree status", "snapshot freshness"},
		"leapmux-delegate":    {"## Reaching the Coordinator", "worktree overlap", "worktree preview", "worktree verify", "--require-current"},
		"leapmux-help": {
			"worktree status", "file stat", "worker exec", "artifact list", "ambiguous_target",
			"| Symptom | First Read-Only Checks | What to Verify |", "- Expected behavior:",
			"leapmux doctor --provider <provider> --worker <worker>", "- For a problem with an agent:",
		},
	}
	// A brief needs both IDs so every agent can read the same version.
	for _, name := range []string{"leapmux", "leapmux-artifacts", "leapmux-handoff", "leapmux-delegate", "leapmux-review", "leapmux-council"} {
		inline[name] = append(inline[name], "artifactId", "revisionId")
	}
	for name, phrases := range inline {
		s, ok := Lookup(name)
		require.True(t, ok, name)
		for _, phrase := range phrases {
			assert.Contains(t, s.Content(), phrase, "skill %s keeps this guidance in SKILL.md", name)
		}
	}

	// An agent decides from the description alone whether it opens the skill.
	artifacts, ok := Lookup("leapmux-artifacts")
	require.True(t, ok)
	assert.Contains(t, artifacts.Description, "a plan with its mockups, into one artifact group")
	assert.NotContains(t, artifacts.Description, "standalone")

	leapmux, ok := Lookup("leapmux")
	require.True(t, ok)
	assert.Contains(t, leapmux.Description, "leapmux guide tab-status")
	assert.Contains(t, leapmux.Description, "tab status or progress")
	assert.Contains(t, leapmux.Body(), "leapmux guide tab-status")
	assert.Contains(t, leapmux.Description, "as a Markdown link, such as [src/app.ts:42](src/app.ts#L42)")
	assert.Contains(t, leapmux.Description, "[src/app.ts:42-50](src/app.ts#L42-L50) for a range")
	assert.Contains(t, leapmux.Description, "as a `mermaid` code block")
}

func TestBundledSkills_OrchestrationTabStatus(t *testing.T) {
	t.Parallel()

	const instructions = "participant instructions from the tab status guide"
	for _, name := range []string{"leapmux-delegate", "leapmux-review", "leapmux-council", "leapmux-handoff"} {
		skill, ok := Lookup(name)
		require.True(t, ok, name)
		intro, _, found := strings.Cut(skill.Body(), "## 1. ")
		require.True(t, found, name)
		assert.Contains(t, intro, "leapmux guide tab-status", name)
		assert.Contains(t, intro, "--key "+name, name)
		assert.Contains(t, intro, "temporary", name)

		_, rest, found := strings.Cut(skill.Body(), "## 2. Write ")
		require.True(t, found, name)
		brief, _, found := strings.Cut(rest, "## 3. Open ")
		require.True(t, found, name)
		switch name {
		case "leapmux-delegate", "leapmux-handoff":
			blocks := extractFencedCodeBlocks(brief)
			require.Len(t, blocks, 1, name)
			assert.Contains(t, blocks[0], instructions, name)
		default:
			assert.Contains(t, brief, "- Copy the "+instructions, name)
		}
		if name == "leapmux-handoff" {
			assert.Contains(t, skill.Body(), "Do not wait for the new agent")
		}
		if name == "leapmux-council" {
			round, ok := skill.Reference("cross-examination")
			require.True(t, ok)
			prompt, _, found := strings.Cut(round.Content, "## Send them")
			require.True(t, found)
			blocks := extractFencedCodeBlocks(prompt)
			require.Len(t, blocks, 1)
			assert.Contains(t, blocks[0], instructions)
		}
	}

	base, ok := Lookup("leapmux")
	require.True(t, ok)
	guide, ok := base.Reference("tab-status")
	require.True(t, ok)
	general, temporary, found := strings.Cut(guide.Content, "## Temporary updates")
	require.True(t, found)
	assert.Contains(t, general, "LEAPMUX_CONTROL_SOCK")
	assert.Contains(t, general, "skill.<reporter>")
	assert.NotContains(t, general, "leapmux-task")
	coordinator, rest, found := strings.Cut(temporary, "## Participant instructions")
	require.True(t, found)
	participant, supervision, found := strings.Cut(rest, "## Supervise a child")
	require.True(t, found)

	// Check the temporary updates, including inline commands in the brief. Only the
	// final clear may change an entry on another tab.
	commands := regexp.MustCompile("leapmux tab status [^`\r\n]+")
	assert.Equal(t, []string{
		`leapmux tab status set self "2/3 reviews" --key leapmux-review --progress 66`,
		`leapmux tab status set self "Checking findings" --key leapmux-review`,
		"leapmux tab status clear self --key leapmux-review",
	}, commands.FindAllString(coordinator, -1))
	assert.Equal(t, []string{
		`leapmux tab status set self "Reading diff" --key leapmux-task`,
		"leapmux tab status clear self --key leapmux-task",
	}, commands.FindAllString(participant, -1))
	assert.Equal(t, []string{
		`leapmux tab status list "id:$CHILD" --json`,
		`leapmux tab status clear "id:$CHILD" --key leapmux-task`,
	}, commands.FindAllString(supervision, -1))
	assert.Contains(t, supervision, ".data.statuses")
	assert.Regexp(t, "(?m)^> .*`leapmux-task`", supervision)
	assert.NotContains(t, supervision, "agent send")
}

func TestAggregateState_SeverityOrdering(t *testing.T) {
	t.Parallel()

	assert.Equal(t, StateNotInstalled, AggregateState(nil))
	assert.Equal(t, StateNotInstalled, AggregateState([]State{}))
	assert.Equal(t, StateUpToDate, AggregateState([]State{StateUpToDate, StateUpToDate}))
	assert.Equal(t, StateNotInstalled, AggregateState([]State{StateUpToDate, StateNotInstalled}))
	assert.Equal(t, StateNotInstalled, AggregateState([]State{StateNotInstalled, StateNotInstalled}))
	assert.Equal(t, StateOutdated, AggregateState([]State{StateUpToDate, StateNotInstalled, StateOutdated}))
	assert.Equal(t, StateModified, AggregateState([]State{StateOutdated, StateModified, StateNotInstalled}))
	assert.Equal(t, StateUnmanaged, AggregateState([]State{StateModified, StateUnmanaged, StateUpToDate}))
	assert.Equal(t, StateNeedsReview, AggregateState([]State{StateUnmanaged, StateNeedsReview}))
	assert.Equal(t, StateNeedsReview, AggregateState([]State{StateNeedsReview, StateUnmanaged}))
}

func TestInstallStatusDriftAndUninstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".agents", "skills")

	// Initially everything is not_installed.
	for _, st := range InspectAll(dir) {
		assert.Equal(t, StateNotInstalled, st.State)
	}

	// Install two skills (including one with references/ + agents/openai.yaml).
	outcomes, err := Install(dir, []string{"leapmux", "leapmux-review"}, Options{})
	require.NoError(t, err)
	require.Len(t, outcomes, 2)
	assert.Equal(t, ActionInstalled, outcomes[0].Action)
	assert.Equal(t, ActionInstalled, outcomes[1].Action)
	assert.FileExists(t, filepath.Join(dir, "leapmux-review", "SKILL.md"))
	assert.FileExists(t, filepath.Join(dir, "leapmux-review", "agents", "openai.yaml"))
	assert.FileExists(t, filepath.Join(dir, "leapmux-review", "references", "review-schemas.md"))

	s, ok := Lookup("leapmux")
	require.True(t, ok)
	assert.Equal(t, StateUpToDate, InspectOne(dir, s).State)
	guide, ok := s.Reference("tab-status")
	require.True(t, ok)
	installed, err := os.ReadFile(filepath.Join(dir, s.Name, "references", "tab-status.md"))
	require.NoError(t, err)
	assert.Equal(t, guide.Content, string(installed))

	review, ok := Lookup("leapmux-review")
	require.True(t, ok)
	assert.Equal(t, StateUpToDate, InspectOne(dir, review).State)

	// Re-installing is idempotent (unchanged).
	outcomes, err = Install(dir, []string{"leapmux"}, Options{})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, outcomes[0].Action)

	// Simulate user editing a companion reference file -> detected as modified.
	refFile := filepath.Join(dir, "leapmux-review", "references", "review-schemas.md")
	require.NoError(t, os.WriteFile(refFile, []byte("# local schema tweak\n"), 0o644))
	assert.Equal(t, StateModified, InspectOne(dir, review).State)

	// Simulate user editing SKILL.md locally -> detected as modified and
	// refused without Force.
	skillFile := filepath.Join(dir, "leapmux", "SKILL.md")
	require.NoError(t, os.WriteFile(skillFile, []byte("# custom user edit\n"), 0o644))
	assert.Equal(t, StateModified, InspectOne(dir, s).State)

	_, err = Install(dir, []string{"leapmux"}, Options{Force: false})
	require.ErrorIs(t, err, ErrSkillModified)
	assert.Contains(t, err.Error(), "local edits")
	assert.NotContains(t, err.Error(), "--force")

	// Unknown skill returns ErrUnknownSkill.
	_, err = Install(dir, []string{"no-such-skill"}, Options{})
	require.ErrorIs(t, err, ErrUnknownSkill)

	// Empty skill name list fails.
	_, err = Install(dir, nil, Options{})
	require.Error(t, err)
	_, err = Install(dir, []string{"  "}, Options{})
	require.Error(t, err)

	// SkipProtected skips modified skills without clobbering user edits.
	syncOut, err := Install(dir, []string{"leapmux"}, Options{SkipProtected: true})
	require.NoError(t, err)
	require.Len(t, syncOut, 1)
	assert.Equal(t, ActionSkippedModified, syncOut[0].Action)

	// Force overwrites and restores up_to_date.
	outcomes, err = Install(dir, []string{"leapmux"}, Options{Force: true})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, outcomes[0].Action)
	assert.Equal(t, StateUpToDate, InspectOne(dir, s).State)

	// Uninstall removes cleanly.
	rmOut, err := Uninstall(dir, []string{"leapmux"}, Options{})
	require.NoError(t, err)
	assert.Equal(t, ActionRemoved, rmOut[0].Action)
	assert.Equal(t, StateNotInstalled, InspectOne(dir, s).State)

	// Uninstalling an absent skill reports ActionNotInstalled.
	rmOut, err = Uninstall(dir, []string{"leapmux"}, Options{})
	require.NoError(t, err)
	assert.Equal(t, ActionNotInstalled, rmOut[0].Action)
}

func TestObsoleteFilePruningAndUserFilePreservation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".agents", "skills")
	review, ok := Lookup("leapmux-review")
	require.True(t, ok)

	_, err := Install(dir, []string{review.Name}, Options{})
	require.NoError(t, err)

	// Simulate an obsolete previously-managed nested file alongside a user-added file.
	skillDir := filepath.Join(dir, review.Name)
	obsoletePath := filepath.Join(skillDir, "legacy", "nested", "old-removed.md")
	obsoleteContent := []byte("# removed in newer version\n")
	require.NoError(t, os.MkdirAll(filepath.Dir(obsoletePath), 0o755))
	require.NoError(t, os.WriteFile(obsoletePath, obsoleteContent, 0o644))
	userNotePath := filepath.Join(skillDir, "user-notes.md")
	require.NoError(t, os.WriteFile(userNotePath, []byte("# keep me\n"), 0o644))

	// Record obsolete file in marker as previously managed and remove
	// references/review-schemas.md from disk and marker so state is outdated.
	skillRoot, err := os.OpenRoot(skillDir)
	require.NoError(t, err)
	m, err := readSkillMarkerInRoot(skillRoot, review.Name)
	require.NoError(t, err)
	require.NoError(t, skillRoot.Close())

	m.Files["legacy/nested/old-removed.md"] = sha256Hex(obsoleteContent)
	require.NoError(t, os.Remove(filepath.Join(skillDir, "references", "review-schemas.md")))
	delete(m.Files, "references/review-schemas.md")
	rawMarker, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, MarkerFileName), rawMarker, 0o644))

	assert.Equal(t, StateOutdated, InspectOne(dir, review).State)
	outcomes, err := Install(dir, []string{review.Name}, Options{})
	require.NoError(t, err)
	assert.Equal(t, ActionUpdated, outcomes[0].Action)
	_, statErr := os.Stat(obsoletePath)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "unmodified retired managed file should be pruned")
	assert.NoDirExists(t, filepath.Join(skillDir, "legacy"), "empty retired parent directories must be pruned")
	assert.FileExists(t, userNotePath, "user-added extra file must be preserved")
}

func TestSymlinkSafety(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("outside\n"), 0o644))

	skillsDir := filepath.Join(base, ".agents", "skills")
	require.NoError(t, os.MkdirAll(skillsDir, 0o755))
	createSymlinkOrSkip(t, outside, filepath.Join(skillsDir, "leapmux"))

	s, ok := Lookup("leapmux")
	require.True(t, ok)
	assert.Equal(t, StateUnmanaged, InspectOne(skillsDir, s).State)

	// Install refuses symlinked skill directory even with Force.
	_, err := Install(skillsDir, []string{"leapmux"}, Options{Force: true})
	require.ErrorIs(t, err, ErrUnsafeSymlink)
	assert.Contains(t, err.Error(), "symlink")

	// Uninstall also refuses symlinked skill directory even with Force.
	_, err = Uninstall(skillsDir, []string{"leapmux"}, Options{Force: true})
	require.ErrorIs(t, err, ErrUnsafeSymlink)
	assert.Contains(t, err.Error(), "symlink")
}

func TestRootConfinement_RejectsInRootRelativeSymlinks(t *testing.T) {
	t.Parallel()
	review, ok := Lookup("leapmux-review")
	require.True(t, ok)

	t.Run("in-root relative file symlink is rejected", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{review.Name}, Options{})
		require.NoError(t, err)

		refPath := filepath.Join(dir, review.Name, "references", "review-schemas.md")
		require.NoError(t, os.Remove(refPath))
		// Relative symlink that stays inside skillRoot (which os.Root alone permits).
		createSymlinkOrSkip(t, filepath.Join("..", "SKILL.md"), refPath)

		assert.Equal(t, StateUnmanaged, InspectOne(dir, review).State)
		_, err = Install(dir, []string{review.Name}, Options{Force: true})
		require.ErrorIs(t, err, ErrUnsafeSymlink)
	})

	t.Run("in-root relative directory symlink is rejected", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{review.Name}, Options{})
		require.NoError(t, err)

		refsDir := filepath.Join(dir, review.Name, "references")
		require.NoError(t, os.RemoveAll(refsDir))
		createSymlinkOrSkip(t, "agents", refsDir)

		assert.Equal(t, StateUnmanaged, InspectOne(dir, review).State)
		_, err = Install(dir, []string{review.Name}, Options{Force: true})
		require.ErrorIs(t, err, ErrUnsafeSymlink)
	})

	t.Run("force uninstall removes read-only nested files via root", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{review.Name}, Options{})
		require.NoError(t, err)

		refFile := filepath.Join(dir, review.Name, "references", "review-schemas.md")
		require.NoError(t, os.WriteFile(refFile, []byte("# edited\n"), 0o644))
		require.NoError(t, os.Chmod(refFile, 0o444))
		refsDir := filepath.Join(dir, review.Name, "references")
		require.NoError(t, os.Chmod(refsDir, 0o555))

		outcomes, err := Uninstall(dir, []string{review.Name}, Options{Force: true})
		require.NoError(t, err)
		require.Len(t, outcomes, 1)
		assert.Equal(t, ActionRemoved, outcomes[0].Action)
		assert.NoDirExists(t, filepath.Join(dir, review.Name))
	})
}

func TestResolveStandardTargetDir_Antigravity(t *testing.T) {
	dir, err := ResolveStandardTargetDir("/home/dev", TargetAntigravity)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/home/dev", ".gemini", "config", "skills"), dir)

	_, err = ResolveStandardTargetDir("/home/dev", Target("unknown"))
	require.ErrorIs(t, err, ErrInvalidTarget)

	_, err = ResolveStandardTargetDir("   ", TargetAntigravity)
	require.Error(t, err)
}

func TestUninstall_SkipProtectedPreservesModifiedSkills(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := Install(dir, []string{"leapmux", "leapmux-review"}, Options{})
	require.NoError(t, err)
	modifiedPath := filepath.Join(dir, "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(modifiedPath, []byte("# local edit\n"), 0o644))

	outcomes, err := Uninstall(dir, []string{"leapmux", "leapmux-review"}, Options{SkipProtected: true})
	require.NoError(t, err)
	require.Len(t, outcomes, 2)
	assert.Equal(t, ActionRemoved, outcomes[0].Action)
	assert.Equal(t, ActionSkippedModified, outcomes[1].Action)
	assert.NoDirExists(t, filepath.Join(dir, "leapmux"))
	assert.FileExists(t, modifiedPath)
}

func TestApplyWorkerStateUpdate_ValidationAndSkipProtected(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()
	st := defaultTestWorkerState()

	_, _, err := applyWorkerStateInMemory(st, "  ", WorkerStateUpdate{})
	require.Error(t, err)

	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		UpdateEnabledSkills: true,
		EnabledSkills:       []string{"no-such-skill"},
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)
	require.ErrorIs(t, err, ErrUnknownSkill)

	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		Targets: []Target{""},
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)
	require.ErrorIs(t, err, ErrInvalidTarget)

	// Reject combining replacement and delta fields.
	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		UpdateEnabledSkills: true,
		AddSkills:           []string{"leapmux"},
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)

	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		AddAllSkills:    true,
		RemoveAllSkills: true,
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)

	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		AddAllSkills: true,
		RemoveSkills: []string{"leapmux"},
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)

	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		RemoveAllSkills: true,
		AddSkills:       []string{"leapmux"},
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)

	_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		Targets:    []Target{TargetAgents},
		AddTargets: []Target{TargetClaude},
	})
	require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate)

	autoSync := true
	st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		AutoSync:            &autoSync,
		Targets:             []Target{TargetAgents},
		UpdateEnabledSkills: true,
		EnabledSkills:       []string{"leapmux", "leapmux-review"},
		SyncNow:             true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"leapmux", "leapmux-review"}, st.Enabled)
	require.Len(t, outcomes, 2)
	assert.Equal(t, TargetAgents, outcomes[0].Target)
	assert.Equal(t, ActionInstalled, outcomes[0].Action)

	modifiedPath := filepath.Join(homeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(modifiedPath, []byte("# user edit\n"), 0o644))

	// Disabling both removes clean leapmux and skips modified leapmux-review.
	st, outcomes, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
		UpdateEnabledSkills: true,
		EnabledSkills:       []string{},
	})
	require.NoError(t, err)
	assert.Empty(t, st.Enabled)
	require.Len(t, outcomes, 2)
	assert.Equal(t, ActionRemoved, outcomes[0].Action)
	assert.Equal(t, ActionSkippedModified, outcomes[1].Action)
	assert.NoDirExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux"))
	assert.FileExists(t, modifiedPath)
}

func TestApplyWorkerStateUpdate_AtomicDeltasAndStrictConflicts(t *testing.T) {
	t.Parallel()

	t.Run("AddSkills with StrictConflicts fails on modified target skill without failing on unrelated modified skill", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		// Install leapmux and modify it locally.
		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux"},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"leapmux"}, st.Enabled)
		require.Len(t, outcomes, 1)
		assert.Equal(t, TargetOutcome{
			Name:   "leapmux",
			Target: TargetAgents,
			Action: ActionInstalled,
			Path:   filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md"),
		}, outcomes[0])

		leapmuxMD := filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md")
		require.NoError(t, os.WriteFile(leapmuxMD, []byte("# user edit\n"), 0o644))

		// Adding leapmux-review with StrictConflicts succeeds without touching modified leapmux.
		st, outcomes, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux-review"},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"leapmux", "leapmux-review"}, st.Enabled)
		require.Len(t, outcomes, 1)
		assert.Equal(t, "leapmux-review", outcomes[0].Name)
		assert.Equal(t, ActionInstalled, outcomes[0].Action)
		raw, err := os.ReadFile(leapmuxMD)
		require.NoError(t, err)
		assert.Equal(t, "# user edit\n", string(raw))

		// Adding leapmux again with StrictConflicts fails because leapmux itself is modified.
		_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux"},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.ErrorIs(t, err, ErrSkillModified)

		// Unmanaged directory at leapmux-help fails with ErrSkillUnmanaged and does not persist leapmux-help.
		unmanagedDir := filepath.Join(homeDir, ".agents", "skills", "leapmux-help")
		require.NoError(t, os.MkdirAll(unmanagedDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(unmanagedDir, "SKILL.md"), []byte("# unmanaged\n"), 0o644))
		next, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux-help"},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.ErrorIs(t, err, ErrSkillUnmanaged)
		assert.Equal(t, []string{"leapmux", "leapmux-review"}, next.Enabled)
	})

	t.Run("RemoveSkills removes already-disabled or locally-installed skills on disk (RIPPLE-2)", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		// Install leapmux-help directly on disk without enabling it in WorkerState.
		agentsDir := filepath.Join(homeDir, ".agents", "skills")
		_, err := Install(agentsDir, []string{"leapmux-help"}, Options{})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(agentsDir, "leapmux-help", "SKILL.md"), []byte("# edited\n"), 0o644))

		// StrictConflicts without Force refuses to remove the modified skill.
		_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveSkills:    []string{"leapmux-help"},
			StrictConflicts: true,
		})
		require.ErrorIs(t, err, ErrSkillModified)
		assert.FileExists(t, filepath.Join(agentsDir, "leapmux-help", "SKILL.md"))

		// Force removes it even though it was never in WorkerState.Enabled.
		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveSkills:    []string{"leapmux-help"},
			Force:           true,
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Empty(t, st.Enabled)
		require.Len(t, outcomes, 1)
		assert.Equal(t, ActionRemoved, outcomes[0].Action)
		assert.NoDirExists(t, filepath.Join(agentsDir, "leapmux-help"))
	})

	t.Run("AddAllSkills, RemoveAllSkills, AddTargets, and RemoveTargets", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddAllSkills:    true,
			AddTargets:      []Target{TargetClaude},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Equal(t, Names(), st.Enabled)
		assert.Equal(t, []Target{TargetAgents, TargetClaude}, st.Targets)
		assert.Len(t, outcomes, len(Names())*2)

		// Removing one target succeeds.
		st, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets: []Target{TargetAgents},
		})
		require.NoError(t, err)
		assert.Equal(t, []Target{TargetClaude}, st.Targets)

		// Removing the last target keeps the selected skills and removes its copies.
		st, outcomes, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			RemoveTargets: []Target{TargetClaude},
		})
		require.NoError(t, err)
		assert.NotNil(t, st.Targets)
		assert.Empty(t, st.Targets)
		assert.Equal(t, Names(), st.Enabled)
		assert.Len(t, outcomes, len(Names()))
		for _, o := range outcomes {
			assert.Equal(t, ActionRemoved, o.Action)
		}

		st, outcomes, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{RemoveAllSkills: true, StrictConflicts: true})
		require.NoError(t, err)
		assert.Empty(t, st.Enabled)
		assert.Empty(t, outcomes)
	})

	t.Run("multi-target strict conflict fails before mutating any target or state", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		// Place an unmanaged leapmux skill in claude while agents is empty.
		claudeSkillDir := filepath.Join(homeDir, ".claude", "skills", "leapmux")
		require.NoError(t, os.MkdirAll(claudeSkillDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(claudeSkillDir, "SKILL.md"), []byte("# unmanaged\n"), 0o644))

		next, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux"},
			AddTargets:      []Target{TargetClaude},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.ErrorIs(t, err, ErrSkillUnmanaged)
		assert.NoDirExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux"), "first target must not be written when second target fails strict preflight")
		assert.Empty(t, next.Enabled)
		assert.Equal(t, []Target{TargetAgents}, next.Targets)
	})
}

func TestInspectOne_MarkerlessForeignAndInvalidMarkersAreUnmanaged(t *testing.T) {
	t.Parallel()
	s, ok := Lookup("leapmux")
	require.True(t, ok)

	t.Run("empty skill directory is not_installed", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, s.Name), 0o755))
		assert.Equal(t, StateNotInstalled, InspectOne(dir, s).State)
	})

	t.Run("markerless directory with identical bundled bytes", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{s.Name}, Options{})
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(dir, s.Name, MarkerFileName)))
		assert.Equal(t, StateUnmanaged, InspectOne(dir, s).State)
	})

	t.Run("foreign managed_by with identical bundled bytes", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{s.Name}, Options{})
		require.NoError(t, err)
		foreign, err := json.Marshal(Marker{
			Name:      s.Name,
			ManagedBy: "other-tool",
			Version:   "1.0.0",
			Files:     map[string]string{"SKILL.md": sha256Hex([]byte(s.Content()))},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, s.Name, MarkerFileName), foreign, 0o644))
		assert.Equal(t, StateUnmanaged, InspectOne(dir, s).State)
	})

	t.Run("non-empty directory without SKILL.md or marker", func(t *testing.T) {
		dir := t.TempDir()
		skillDir := filepath.Join(dir, s.Name)
		require.NoError(t, os.MkdirAll(skillDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "notes.txt"), []byte("user file\n"), 0o644))
		assert.Equal(t, StateUnmanaged, InspectOne(dir, s).State)
	})

	t.Run("marker with mismatched name", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{s.Name}, Options{})
		require.NoError(t, err)
		wrongName, err := json.Marshal(Marker{
			Name:      "leapmux-review",
			ManagedBy: "leapmux",
			Version:   "1.0.0",
			Files:     map[string]string{"SKILL.md": sha256Hex([]byte(s.Content()))},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, s.Name, MarkerFileName), wrongName, 0o644))
		assert.Equal(t, StateUnmanaged, InspectOne(dir, s).State)
	})

	t.Run("marker with empty files map (no v1 fallback)", func(t *testing.T) {
		dir := t.TempDir()
		skillDir := filepath.Join(dir, s.Name)
		require.NoError(t, os.MkdirAll(skillDir, 0o755))
		oldMD := []byte("---\nname: leapmux\ndescription: old\n---\n# old\n")
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), oldMD, 0o644))
		emptyFiles, err := json.Marshal(Marker{
			Name:        s.Name,
			ManagedBy:   "leapmux",
			Version:     "0.1.0",
			ContentHash: sha256Hex(oldMD),
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, MarkerFileName), emptyFiles, 0o644))
		assert.Equal(t, StateUnmanaged, InspectOne(dir, s).State)
	})

	t.Run("marker with traversal key in files map", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{s.Name}, Options{})
		require.NoError(t, err)
		badKey, err := json.Marshal(Marker{
			Name:      s.Name,
			ManagedBy: "leapmux",
			Version:   "1.0.0",
			Files:     map[string]string{"../escape.md": "abc"},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, s.Name, MarkerFileName), badKey, 0o644))
		assert.Equal(t, StateUnmanaged, InspectOne(dir, s).State)
	})
}

func TestInspectOne_NewBundledFileCollisionReturnsModified(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	review, ok := Lookup("leapmux-review")
	require.True(t, ok)

	_, err := Install(dir, []string{review.Name}, Options{})
	require.NoError(t, err)

	// Simulate an older install whose marker did not track references/review-schemas.md,
	// while the user placed their own file at that path.
	skillDir := filepath.Join(dir, review.Name)
	rawMarker, err := os.ReadFile(filepath.Join(skillDir, MarkerFileName))
	require.NoError(t, err)
	var m Marker
	require.NoError(t, json.Unmarshal(rawMarker, &m))
	delete(m.Files, "references/review-schemas.md")
	updatedMarker, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, MarkerFileName), updatedMarker, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "references", "review-schemas.md"), []byte("# user custom file\n"), 0o644))

	assert.Equal(t, StateModified, InspectOne(dir, review).State)
}

func TestInspectOne_LateUnsafeSymlinkAndNonRegularFileNotMasked(t *testing.T) {
	t.Parallel()
	review, ok := Lookup("leapmux-review")
	require.True(t, ok)

	t.Run("late symlink not masked by earlier mismatch", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{review.Name}, Options{})
		require.NoError(t, err)

		skillDir := filepath.Join(dir, review.Name)
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# edited\n"), 0o644))
		outside := filepath.Join(t.TempDir(), "secret.md")
		require.NoError(t, os.WriteFile(outside, []byte("secret\n"), 0o644))
		refPath := filepath.Join(skillDir, "references", "review-schemas.md")
		require.NoError(t, os.Remove(refPath))
		createSymlinkOrSkip(t, outside, refPath)

		assert.Equal(t, StateUnmanaged, InspectOne(dir, review).State)
	})

	t.Run("late directory at bundled file path returns unmanaged", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{review.Name}, Options{})
		require.NoError(t, err)

		skillDir := filepath.Join(dir, review.Name)
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# edited\n"), 0o644))
		refPath := filepath.Join(skillDir, "references", "review-schemas.md")
		require.NoError(t, os.Remove(refPath))
		require.NoError(t, os.MkdirAll(refPath, 0o755))

		assert.Equal(t, StateUnmanaged, InspectOne(dir, review).State)
	})
}

func TestWriteSkillFiles_NonCanonicalKeyAndSkipsUnchangedFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	review, ok := Lookup("leapmux-review")
	require.True(t, ok)
	_, err := Install(dir, []string{review.Name}, Options{})
	require.NoError(t, err)

	skillDir := filepath.Join(dir, review.Name)
	rawMarker, err := os.ReadFile(filepath.Join(skillDir, MarkerFileName))
	require.NoError(t, err)
	var m Marker
	require.NoError(t, json.Unmarshal(rawMarker, &m))
	// Store SKILL.md under a non-canonical "./SKILL.md" key with the current hash.
	skillHash := m.Files["SKILL.md"]
	delete(m.Files, "SKILL.md")
	m.Files["./SKILL.md"] = skillHash
	updated, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, MarkerFileName), updated, 0o644))

	// Stamp an old mtime on an unchanged file to verify writeSkillFiles skips rewriting it.
	openAIPath := filepath.Join(skillDir, "agents", "openai.yaml")
	oldTime := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, os.Chtimes(openAIPath, oldTime, oldTime))

	require.NoError(t, writeSkillFiles(dir, review, false, nil))
	assert.FileExists(t, filepath.Join(skillDir, "SKILL.md"))
	fi, err := os.Stat(openAIPath)
	require.NoError(t, err)
	assert.True(t, fi.ModTime().Equal(oldTime), "unchanged bundled file should not be rewritten")
}

func TestUninstall_PreservesUserFilesWithoutForce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	review, ok := Lookup("leapmux-review")
	require.True(t, ok)
	_, err := Install(dir, []string{review.Name}, Options{})
	require.NoError(t, err)

	userNote := filepath.Join(dir, review.Name, "user-notes.md")
	require.NoError(t, os.WriteFile(userNote, []byte("# personal notes\n"), 0o644))

	outcomes, err := Uninstall(dir, []string{review.Name}, Options{})
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	assert.Equal(t, ActionRemoved, outcomes[0].Action)
	assert.NoFileExists(t, filepath.Join(dir, review.Name, "SKILL.md"))
	assert.NoFileExists(t, filepath.Join(dir, review.Name, MarkerFileName))
	assert.NoDirExists(t, filepath.Join(dir, review.Name, "references"))
	assert.FileExists(t, userNote, "non-force uninstall must preserve user-added files")
}

func TestUninstall_SkipProtectedOnSymlinkAndRefuseNonDir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	skillsDir := filepath.Join(base, "skills")
	require.NoError(t, os.MkdirAll(skillsDir, 0o755))
	createSymlinkOrSkip(t, outside, filepath.Join(skillsDir, "leapmux"))

	nonDirPath := filepath.Join(skillsDir, "leapmux-review")
	require.NoError(t, os.WriteFile(nonDirPath, []byte("not a dir\n"), 0o644))

	outcomes, err := Uninstall(skillsDir, []string{"leapmux", "leapmux-review"}, Options{SkipProtected: true})
	require.NoError(t, err)
	require.Len(t, outcomes, 2)
	assert.Equal(t, ActionSkippedUnmanaged, outcomes[0].Action)
	assert.Equal(t, ActionSkippedUnmanaged, outcomes[1].Action)

	// Even with Force: true, non-directory skill path must not be removed.
	_, err = Uninstall(skillsDir, []string{"leapmux-review"}, Options{Force: true})
	require.ErrorIs(t, err, ErrSkillUnmanaged)
	assert.FileExists(t, nonDirPath)
}

func TestInstallAndUninstall_BatchPreflightAtomic(t *testing.T) {
	t.Parallel()

	t.Run("install preflight prevents partial install", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{"leapmux-review"}, Options{})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "leapmux-review", "SKILL.md"), []byte("# edit\n"), 0o644))

		_, err = Install(dir, []string{"leapmux", "leapmux-review"}, Options{})
		require.ErrorIs(t, err, ErrSkillModified)
		assert.NoDirExists(t, filepath.Join(dir, "leapmux"), "first skill must not be installed when second skill fails preflight")
	})

	t.Run("uninstall preflight prevents partial removal", func(t *testing.T) {
		dir := t.TempDir()
		_, err := Install(dir, []string{"leapmux", "leapmux-review"}, Options{})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "leapmux-review", "SKILL.md"), []byte("# edit\n"), 0o644))

		_, err = Uninstall(dir, []string{"leapmux", "leapmux-review"}, Options{})
		require.ErrorIs(t, err, ErrSkillModified)
		assert.FileExists(t, filepath.Join(dir, "leapmux", "SKILL.md"), "first skill must not be removed when second skill fails preflight")
	})
}

func TestInstall_SkipProtectedSkipsModifiedAndUnmanaged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := Install(dir, []string{"leapmux"}, Options{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "leapmux", "SKILL.md"), []byte("# user edit\n"), 0o644))

	unmanagedDir := filepath.Join(dir, "leapmux-review")
	require.NoError(t, os.MkdirAll(unmanagedDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(unmanagedDir, "SKILL.md"), []byte("# unmanaged\n"), 0o644))

	outcomes, err := Install(dir, []string{"leapmux", "leapmux-review", "leapmux-help"}, Options{SkipProtected: true})
	require.NoError(t, err)
	require.Len(t, outcomes, 3)
	assert.Equal(t, ActionSkippedModified, outcomes[0].Action)
	assert.Equal(t, ActionSkippedUnmanaged, outcomes[1].Action)
	assert.Equal(t, ActionInstalled, outcomes[2].Action)
}

func TestTargets_NormalizeAndResolveHelpers(t *testing.T) {
	t.Parallel()

	// StandardTargets returns an immutable copy.
	targets := StandardTargets()
	require.Equal(t, []Target{TargetAgents, TargetClaude, TargetCodex, TargetAntigravity, TargetHermes}, targets)
	targets[0] = "mutated"
	assert.Equal(t, TargetAgents, StandardTargets()[0])

	assert.True(t, IsCustomTarget("dir:/tmp/skills"))
	assert.True(t, IsCustomTarget("  dir:./foo"))
	assert.False(t, IsCustomTarget("agents"))

	// Empty and "auto" are rejected with ErrInvalidTarget.
	for _, bad := range []string{"", "   ", "auto", "AUTO", "bogus"} {
		_, err := NormalizeTarget(bad)
		require.ErrorIs(t, err, ErrInvalidTarget, "target %q must fail", bad)
	}

	// NormalizeTargets deduplicates in order and fails on invalid items.
	norm, err := NormalizeTargets([]string{"AGENTS", "claude", "agents", " antigravity "})
	require.NoError(t, err)
	assert.Equal(t, []Target{TargetAgents, TargetClaude, TargetAntigravity}, norm)

	_, err = NormalizeTargets([]string{"agents", "auto"})
	require.ErrorIs(t, err, ErrInvalidTarget)

	// ResolveLocalTargetDirs validates upfront and deduplicates equivalent paths.
	baseDir := t.TempDir()
	dirs, labels, err := ResolveLocalTargetDirs(baseDir, []string{
		"AGENTS",
		"dir:" + filepath.Join(baseDir, ".agents", "skills"),
		"claude",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join(baseDir, ".agents", "skills"),
		filepath.Join(baseDir, ".claude", "skills"),
	}, dirs)
	assert.Equal(t, []string{"agents", "claude"}, labels)

	_, _, err = ResolveLocalTargetDirs(baseDir, []string{"agents", "dir:"})
	require.ErrorIs(t, err, ErrInvalidTarget)
}

func TestResolveLocalTargetDir_RelativeAndTilde(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	projectDir := filepath.Join(t.TempDir(), "project")
	got, label, err := ResolveLocalTargetDir(projectDir, "dir:~/custom-skills")
	require.NoError(t, err)
	wantTilde := filepath.Join(home, "custom-skills")
	assert.Equal(t, wantTilde, got)
	assert.Equal(t, "dir:"+wantTilde, label)

	gotHome, homeLabel, err := ResolveLocalTargetDir(projectDir, "dir:~")
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(home), gotHome)
	assert.Equal(t, "dir:"+filepath.Clean(home), homeLabel)

	// Custom paths are resolved against the current working directory.
	gotRel, relLabel, err := ResolveLocalTargetDir(projectDir, "dir:./custom/skills")
	require.NoError(t, err)
	wantRel := filepath.Join("custom", "skills")
	wantAbs, err := filepath.Abs(wantRel)
	require.NoError(t, err)
	assert.Equal(t, wantAbs, gotRel)
	assert.Equal(t, "dir:"+wantRel, relLabel)
}

func TestCheckSafeManagedInRoot_RejectsUnsafePaths(t *testing.T) {
	t.Parallel()
	skillDir := filepath.Join(t.TempDir(), "leapmux")
	require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "dir-as-file"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "file-as-dir"), []byte("x"), 0o644))

	skillRoot, err := os.OpenRoot(skillDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = skillRoot.Close() })

	for _, bad := range []string{"", ".", "..", "../outside", "/abs/path"} {
		_, err := checkSafeManagedInRoot(skillRoot, bad)
		require.Error(t, err, "path %q must be rejected", bad)
	}

	_, err = checkSafeManagedInRoot(skillRoot, "dir-as-file")
	require.ErrorIs(t, err, ErrSkillUnmanaged)

	_, err = checkSafeManagedInRoot(skillRoot, "file-as-dir/sub.md")
	require.ErrorIs(t, err, ErrSkillUnmanaged)
}

func TestCatalogAndLookup_ReturnClonedSlices(t *testing.T) {
	cat := Catalog()
	require.NotEmpty(t, cat)
	origRel := cat[0].Files[0].RelPath
	cat[0].Files[0].RelPath = "mutated"
	assert.Equal(t, origRel, Catalog()[0].Files[0].RelPath)

	review, ok := Lookup("leapmux-review")
	require.True(t, ok)
	require.NotEmpty(t, review.References)
	origRef := review.References[0]
	review.References[0] = "mutated"
	review2, ok := Lookup("leapmux-review")
	require.True(t, ok)
	assert.Equal(t, origRef, review2.References[0])
}

func TestSkillReference_AllowsDoubleDotsInFilename(t *testing.T) {
	t.Parallel()
	s := Skill{
		Name: "demo",
		Files: []SkillFile{
			{RelPath: "references/v1..v2.md", Content: "diff\n", ContentHash: "abc"},
		},
	}
	assert.Empty(t, s.Content(), "Content returns empty when SKILL.md is absent")
	s.Files = append(s.Files, SkillFile{RelPath: "SKILL.md", Content: "# demo\n", ContentHash: "def"})
	assert.Equal(t, "# demo\n", s.Content())

	f, ok := s.Reference("v1..v2")
	require.True(t, ok)
	assert.Equal(t, "references/v1..v2.md", f.RelPath)

	_, ok = s.Reference("..")
	assert.False(t, ok)
	_, ok = s.Reference(".")
	assert.False(t, ok)
	_, ok = s.Reference("../SKILL.md")
	assert.False(t, ok)
}

func TestParseFrontmatter_BOMAndEOFAndUnknownFields(t *testing.T) {
	t.Parallel()

	fm, err := parseFrontmatter([]byte("\xef\xbb\xbf---  \nname: demo\ndescription: hello\n---"))
	require.NoError(t, err)
	assert.Equal(t, "demo", fm.Name)
	assert.Equal(t, "hello", fm.Description)

	_, err = parseFrontmatter([]byte("---\nname: demo\ndescription: hello\nunknown-key: nope\n---\n"))
	require.Error(t, err, "unknown frontmatter field must be rejected")
}

// Body cuts at the first closing "---" line only, so a rule in the text stays.
func TestSkillBody_DropsOnlyTheFrontMatter(t *testing.T) {
	t.Parallel()

	const header = "---\nname: demo\ndescription: hello\n---\n"
	for _, tc := range []struct {
		name, content, want string
	}{
		{name: "LF", content: header + "\n# Demo\n\nText.\n", want: "# Demo\n\nText.\n"},
		{name: "CRLF", content: strings.ReplaceAll(header+"\n\n# Demo\n\nText.\n", "\n", "\r\n"), want: "# Demo\n\nText.\n"},
		{name: "byte order mark", content: "\xef\xbb\xbf" + header + "# Demo\n", want: "# Demo\n"},
		{name: "rule in the text", content: header + "\n# Demo\n\n---\n\nText.\n", want: "# Demo\n\n---\n\nText.\n"},
		{name: "rule at the start of the text", content: header + "\n---\n\nText.\n", want: "---\n\nText.\n"},
		{name: "indented code at the start of the text", content: header + "\n    code\n", want: "    code\n"},
		{name: "no text", content: strings.TrimSuffix(header, "\n"), want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := Skill{Files: []SkillFile{{RelPath: "SKILL.md", Content: tc.content}}}
			assert.Equal(t, tc.want, s.Body())
		})
	}

	for _, s := range Catalog() {
		body := s.Body()
		assert.True(t, strings.HasPrefix(body, "# "), "the text of skill %s starts with its title", s.Name)
		assert.True(t, strings.HasSuffix(strings.ReplaceAll(s.Content(), "\r\n", "\n"), body), "the text of skill %s is the end of its SKILL.md", s.Name)
	}
}

func TestApplyWorkerStateUpdate_PureUninstallAndCanonicalNamesAndPrevalidation(t *testing.T) {
	t.Parallel()

	t.Run("pure uninstall with Force does not clobber unrelated modified skill", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets:             []Target{TargetAgents},
			UpdateEnabledSkills: true,
			EnabledSkills:       []string{" leapmux ", "leapmux-review"},
			SyncNow:             true,
		})
		require.NoError(t, err)

		// Canonical name must be persisted without whitespace.
		assert.Equal(t, []string{"leapmux", "leapmux-review"}, st.Enabled)

		modifiedPath := filepath.Join(homeDir, ".agents", "skills", "leapmux-review", "SKILL.md")
		require.NoError(t, os.WriteFile(modifiedPath, []byte("# user custom\n"), 0o644))

		// Force-disable leapmux only; SyncNow is false so leapmux-review must NOT be overwritten.
		_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			UpdateEnabledSkills: true,
			EnabledSkills:       []string{"leapmux-review"},
			Force:               true,
		})
		require.NoError(t, err)
		assert.NoDirExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux"))
		got, err := os.ReadFile(modifiedPath)
		require.NoError(t, err)
		assert.Equal(t, "# user custom\n", string(got))
	})

	t.Run("blocked sync target fails before uninstalling disabled skill", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets:             []Target{TargetAgents},
			UpdateEnabledSkills: true,
			EnabledSkills:       []string{"leapmux"},
			SyncNow:             true,
		})
		require.NoError(t, err)

		// Block ~/.claude/skills with a regular file.
		require.NoError(t, os.MkdirAll(filepath.Join(homeDir, ".claude"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, ".claude", "skills"), []byte("blocker"), 0o644))

		_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets:             []Target{TargetAgents, TargetClaude},
			UpdateEnabledSkills: true,
			EnabledSkills:       []string{"leapmux-review"},
		})
		require.Error(t, err)
		assert.FileExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md"), "disabled skill must not be deleted when sync target validation fails")
	})

	t.Run("adding a new target syncs enabled skills only to new target when SyncNow is false", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets:             []Target{TargetAgents},
			UpdateEnabledSkills: true,
			EnabledSkills:       []string{"leapmux"},
			SyncNow:             true,
		})
		require.NoError(t, err)

		// Edit existing agents copy, then add claude target with Force: true and SyncNow: false.
		agentsSkill := filepath.Join(homeDir, ".agents", "skills", "leapmux", "SKILL.md")
		require.NoError(t, os.WriteFile(agentsSkill, []byte("# kept local edit\n"), 0o644))

		_, _, err = applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			Targets: []Target{TargetAgents, TargetClaude},
			Force:   true,
		})
		require.NoError(t, err)
		assert.FileExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux", "SKILL.md"))
		got, err := os.ReadFile(agentsSkill)
		require.NoError(t, err)
		assert.Equal(t, "# kept local edit\n", string(got))
	})
}

func TestApplyWorkerStateUpdate_DeltaBoundariesAndNarrowAddNewTarget(t *testing.T) {
	t.Parallel()

	t.Run("rejects conflicting delta combinations", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		cases := []struct {
			name string
			req  WorkerStateUpdate
		}{
			{
				name: "AddAllSkills with RemoveAllSkills",
				req:  WorkerStateUpdate{AddAllSkills: true, RemoveAllSkills: true},
			},
			{
				name: "AddAllSkills with RemoveSkills",
				req:  WorkerStateUpdate{AddAllSkills: true, RemoveSkills: []string{"leapmux"}},
			},
			{
				name: "RemoveAllSkills with AddSkills",
				req:  WorkerStateUpdate{RemoveAllSkills: true, AddSkills: []string{"leapmux"}},
			},
			{
				name: "Targets with AddTargets",
				req:  WorkerStateUpdate{Targets: []Target{TargetAgents}, AddTargets: []Target{TargetClaude}},
			},
			{
				name: "overlapping AddTargets and RemoveTargets",
				req:  WorkerStateUpdate{AddTargets: []Target{TargetClaude}, RemoveTargets: []Target{TargetClaude}},
			},
			{
				name: "overlapping AddSkills and RemoveSkills",
				req:  WorkerStateUpdate{AddSkills: []string{"leapmux"}, RemoveSkills: []string{" leapmux "}},
			},
		}
		for _, tc := range cases {
			_, _, err := applyWorkerStateInMemory(st, homeDir, tc.req)
			require.ErrorIs(t, err, ErrInvalidWorkerStateUpdate, tc.name)
		}
	})

	t.Run("narrow AddSkills with new target keeps unrelated modified skill non-strict", func(t *testing.T) {
		homeDir := t.TempDir()
		st := defaultTestWorkerState()

		// Enable leapmux on agents first.
		st, _, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills: []string{"leapmux"},
			SyncNow:   true,
		})
		require.NoError(t, err)

		// Place an unmanaged copy of leapmux in claude before adding claude.
		claudeLeapmux := filepath.Join(homeDir, ".claude", "skills", "leapmux")
		require.NoError(t, os.MkdirAll(claudeLeapmux, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(claudeLeapmux, "SKILL.md"), []byte("# custom claude leapmux\n"), 0o644))

		// Installing leapmux-review while adding claude with StrictConflicts: true
		// must install leapmux-review into both targets and skip unrelated unmanaged leapmux in claude.
		st, outcomes, err := applyWorkerStateInMemory(st, homeDir, WorkerStateUpdate{
			AddSkills:       []string{"leapmux-review"},
			AddTargets:      []Target{TargetClaude},
			SyncNow:         true,
			StrictConflicts: true,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"leapmux", "leapmux-review"}, st.Enabled)
		assert.Equal(t, []Target{TargetAgents, TargetClaude}, st.Targets)
		assert.FileExists(t, filepath.Join(homeDir, ".agents", "skills", "leapmux-review", "SKILL.md"))
		assert.FileExists(t, filepath.Join(homeDir, ".claude", "skills", "leapmux-review", "SKILL.md"))

		var sawSkippedLeapmux bool
		for _, o := range outcomes {
			if o.Name == "leapmux" && o.Target == TargetClaude && o.Action == ActionSkippedUnmanaged {
				sawSkippedLeapmux = true
			}
		}
		assert.True(t, sawSkippedLeapmux, "unrelated unmanaged skill in new target should be skipped, got %+v", outcomes)
		got, err := os.ReadFile(claudeLeapmux + string(os.PathSeparator) + "SKILL.md")
		require.NoError(t, err)
		assert.Equal(t, "# custom claude leapmux\n", string(got))
	})
}

func TestDetectInstalledTargetsAndAutoResolution(t *testing.T) {
	t.Parallel()

	t.Run("fresh baseDir detects only agents", func(t *testing.T) {
		t.Parallel()
		baseDir := t.TempDir()
		assert.Equal(t, []Target{TargetAgents}, DetectInstalledTargets(baseDir))
		assert.Equal(t, []Target{TargetAgents}, DetectInstalledTargets(""))

		dirs, labels, err := ResolveLocalTargetDirs(baseDir, []string{"auto"})
		require.NoError(t, err)
		assert.Equal(t, []string{filepath.Join(baseDir, ".agents", "skills")}, dirs)
		assert.Equal(t, []string{"agents"}, labels)
	})

	t.Run("claude directory without skills subdir is detected, while others require skills subdir", func(t *testing.T) {
		t.Parallel()
		baseDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(baseDir, ".claude"), 0o755))
		// .gemini without skills/ must NOT trigger detection.
		require.NoError(t, os.MkdirAll(filepath.Join(baseDir, ".gemini"), 0o755))
		// .codex/skills and .gemini/config/skills DO trigger detection.
		require.NoError(t, os.MkdirAll(filepath.Join(baseDir, ".codex", "skills"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(baseDir, ".gemini", "config", "skills"), 0o755))

		assert.Equal(t, []Target{TargetAgents, TargetClaude, TargetCodex, TargetAntigravity}, DetectInstalledTargets(baseDir))

		// Case-insensitive AUTO deduplicates with explicit targets and custom dir: paths in first-seen order.
		dirs, labels, err := ResolveLocalTargetDirs(baseDir, []string{
			"claude",
			"AUTO",
			"dir:" + filepath.Join(baseDir, ".codex", "skills"),
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			filepath.Join(baseDir, ".claude", "skills"),
			filepath.Join(baseDir, ".agents", "skills"),
			filepath.Join(baseDir, ".codex", "skills"),
			filepath.Join(baseDir, ".gemini", "config", "skills"),
		}, dirs)
		assert.Equal(t, []string{"claude", "agents", "codex", "antigravity"}, labels)
	})

	t.Run("file named .claude does not trigger TargetClaude", func(t *testing.T) {
		t.Parallel()
		baseDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(baseDir, ".claude"), []byte("not a dir"), 0o644))
		assert.Equal(t, []Target{TargetAgents}, DetectInstalledTargets(baseDir))
	})

	t.Run("auto fails when baseDir is empty", func(t *testing.T) {
		t.Parallel()
		_, _, err := ResolveLocalTargetDirs("   ", []string{"auto"})
		require.Error(t, err)
	})

	t.Run("auto deduplicates harness skill dirs symlinked to agents", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("uses POSIX relative directory symlinks")
		}
		baseDir := t.TempDir()
		agentsSkills := filepath.Join(baseDir, ".agents", "skills")
		require.NoError(t, os.MkdirAll(agentsSkills, 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(baseDir, ".claude"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(baseDir, ".codex"), 0o755))
		createSymlinkOrSkip(t, filepath.Join("..", ".agents", "skills"), filepath.Join(baseDir, ".claude", "skills"))
		createSymlinkOrSkip(t, filepath.Join("..", ".agents", "skills"), filepath.Join(baseDir, ".codex", "skills"))

		dirs, labels, err := ResolveLocalTargetDirs(baseDir, []string{"auto"})
		require.NoError(t, err)
		assert.Equal(t, []string{agentsSkills}, dirs)
		assert.Equal(t, []string{"agents"}, labels)

		// Explicit claude followed by agents keeps first-seen label and deduplicates.
		dirs, labels, err = ResolveLocalTargetDirs(baseDir, []string{"claude", "agents"})
		require.NoError(t, err)
		assert.Equal(t, []string{filepath.Join(baseDir, ".claude", "skills")}, dirs)
		assert.Equal(t, []string{"claude"}, labels)
	})
}

func TestResolveSkillRoot(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	_, err = ResolveSkillRoot("relative/path")
	require.Error(t, err)

	realDir := filepath.Join(base, "real-skills")
	require.NoError(t, os.MkdirAll(realDir, 0o755))

	got, err := ResolveSkillRoot(realDir)
	require.NoError(t, err)
	assert.Equal(t, realDir, got)

	// Non-existent trailing path below an existing directory resolves cleanly.
	absent := filepath.Join(base, "missing", "skills")
	got, err = ResolveSkillRoot(absent)
	require.NoError(t, err)
	assert.Equal(t, absent, got)

	// Regular file at root is rejected as non-directory (not ErrUnsafeSymlink).
	regFile := filepath.Join(base, "not-a-dir")
	require.NoError(t, os.WriteFile(regFile, []byte("x"), 0o644))
	_, err = ResolveSkillRoot(regFile)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrUnsafeSymlink)

	if runtime.GOOS == "windows" {
		return
	}

	// Symlinked target directory resolves to its canonical target.
	symRoot := filepath.Join(base, "linked-skills")
	createSymlinkOrSkip(t, realDir, symRoot)
	got, err = ResolveSkillRoot(symRoot)
	require.NoError(t, err)
	assert.Equal(t, realDir, got)

	// Symlinked parent with absent trailing skills subdir preserves trailing subdir.
	parentTarget := filepath.Join(base, "dotfiles")
	require.NoError(t, os.MkdirAll(parentTarget, 0o755))
	symParent := filepath.Join(base, ".claude")
	createSymlinkOrSkip(t, parentTarget, symParent)
	got, err = ResolveSkillRoot(filepath.Join(symParent, "skills"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(parentTarget, "skills"), got)

	// Dangling symlink at root or ancestor returns ErrUnsafeSymlink.
	dangling := filepath.Join(base, "dangling")
	createSymlinkOrSkip(t, filepath.Join(base, "missing-target"), dangling)
	_, err = ResolveSkillRoot(dangling)
	require.ErrorIs(t, err, ErrUnsafeSymlink)
	_, err = ResolveSkillRoot(filepath.Join(dangling, "skills"))
	require.ErrorIs(t, err, ErrUnsafeSymlink)

	// Symlink to a regular file is rejected as non-directory.
	symFile := filepath.Join(base, "link-to-file")
	createSymlinkOrSkip(t, regFile, symFile)
	_, err = ResolveSkillRoot(symFile)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrUnsafeSymlink)
}

func TestInstallTargetsAndUninstallTargets_CrossTargetAtomicPreflight(t *testing.T) {
	t.Parallel()

	t.Run("InstallTargets leaves target 1 untouched when target 2 has conflict", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		dir1 := filepath.Join(base, ".agents", "skills")
		dir2 := filepath.Join(base, ".claude", "skills")

		// Seed target 2 with an unmanaged leapmux skill.
		require.NoError(t, os.MkdirAll(filepath.Join(dir2, "leapmux"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir2, "leapmux", "SKILL.md"), []byte("# unmanaged\n"), 0o644))

		_, err := InstallTargets([]string{dir1, dir2}, []string{"leapmux"}, Options{})
		require.ErrorIs(t, err, ErrSkillUnmanaged)
		assert.NoDirExists(t, dir1, "target 1 must not be created or mutated when target 2 fails preflight")
	})

	t.Run("InstallTargets installs cleanly across all targets when preflight passes", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		dir1 := filepath.Join(base, ".agents", "skills")
		dir2 := filepath.Join(base, ".claude", "skills")

		results, err := InstallTargets([]string{dir1, dir2}, []string{"leapmux", "leapmux-review"}, Options{})
		require.NoError(t, err)
		require.Len(t, results, 2)
		require.Len(t, results[0], 2)
		require.Len(t, results[1], 2)
		assert.Equal(t, ActionInstalled, results[0][0].Action)
		assert.Equal(t, ActionInstalled, results[1][1].Action)
		assert.FileExists(t, filepath.Join(dir1, "leapmux", "SKILL.md"))
		assert.FileExists(t, filepath.Join(dir2, "leapmux-review", "SKILL.md"))
	})

	t.Run("UninstallTargets leaves target 1 untouched when target 2 has local edits", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		dir1 := filepath.Join(base, ".agents", "skills")
		dir2 := filepath.Join(base, ".claude", "skills")

		_, err := InstallTargets([]string{dir1, dir2}, []string{"leapmux"}, Options{})
		require.NoError(t, err)

		// Modify target 2 copy locally.
		require.NoError(t, os.WriteFile(filepath.Join(dir2, "leapmux", "SKILL.md"), []byte("# local edit\n"), 0o644))

		_, err = UninstallTargets([]string{dir1, dir2}, []string{"leapmux"}, Options{})
		require.ErrorIs(t, err, ErrSkillModified)
		assert.FileExists(t, filepath.Join(dir1, "leapmux", "SKILL.md"), "target 1 must not be removed when target 2 fails preflight")

		// Force removes both targets cleanly.
		results, err := UninstallTargets([]string{dir1, dir2}, []string{"leapmux"}, Options{Force: true})
		require.NoError(t, err)
		require.Len(t, results, 2)
		assert.Equal(t, ActionRemoved, results[0][0].Action)
		assert.Equal(t, ActionRemoved, results[1][0].Action)
		assert.NoDirExists(t, filepath.Join(dir1, "leapmux"))
		assert.NoDirExists(t, filepath.Join(dir2, "leapmux"))
	})

	t.Run("empty dirs still validates skill names", func(t *testing.T) {
		t.Parallel()
		_, err := InstallTargets(nil, []string{"no-such-skill"}, Options{})
		require.ErrorIs(t, err, ErrUnknownSkill)

		res, err := InstallTargets(nil, []string{"leapmux"}, Options{})
		require.NoError(t, err)
		assert.Nil(t, res)

		_, err = UninstallTargets(nil, []string{"no-such-skill"}, Options{})
		require.ErrorIs(t, err, ErrUnknownSkill)

		res, err = UninstallTargets(nil, []string{"leapmux"}, Options{})
		require.NoError(t, err)
		assert.Nil(t, res)
	})
}

func TestDiscoverConfiguredClaudeAndAntigravityRoots(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, "custom claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	require.NoError(t, os.MkdirAll(claude, 0o700))
	agy := filepath.Join(home, ".gemini", "config", "skills")
	require.NoError(t, os.MkdirAll(agy, 0o700))
	available := DetectInstalledTargets(home)
	assert.Contains(t, available, TargetClaude)
	assert.Contains(t, available, Target("antigravity"))
	resolved, err := ResolveStandardTargetDir(home, TargetClaude)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(claude, "skills"), resolved)
}

func TestHermesSkillDirectory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	if runtime.GOOS != "windows" {
		dir, err := UserTargetDir(home, TargetHermes, env(nil))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(home, ".hermes", "skills"), dir)
	}
	custom := filepath.Join(home, "profile")
	dir, err := UserTargetDir(home, TargetHermes, env(map[string]string{"HERMES_HOME": custom}))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(custom, "skills"), dir)
	_, err = UserTargetDir(home, TargetHermes, env(map[string]string{"HERMES_HOME": "relative"}))
	require.Error(t, err)

	getenv := env(map[string]string{"HERMES_HOME": custom})
	assert.NotContains(t, DiscoverUserTargets(home, getenv), TargetHermes, "a machine without Hermes gets no directory")
	require.NoError(t, os.MkdirAll(filepath.Join(custom, "skills"), 0o700))
	assert.Contains(t, DiscoverUserTargets(home, getenv), TargetHermes)
}

func TestWriteSkillFilesRetirement(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Unix directory permissions")
	}
	dir := t.TempDir()
	s, ok := Lookup("leapmux")
	require.True(t, ok)
	root := filepath.Join(dir, s.Name)
	parent := filepath.Join(root, "retired")
	require.NoError(t, os.MkdirAll(parent, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "old"), []byte("old"), 0o600))
	marker, err := RecordBytes(NewMarker(s, map[string]string{"retired/old": sha256Hex([]byte("old"))}))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, MarkerFileName), marker, 0o600))
	require.NoError(t, os.Chmod(parent, 0o500))
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	var changed []ChangedFile
	err = writeSkillFiles(dir, s, true, &changed)
	require.Error(t, err)
}

func TestRestoreBackup(t *testing.T) {
	t.Parallel()
	skill, ok := Lookup("leapmux-review")
	require.True(t, ok)
	for _, scenario := range []string{"fresh", "existing", "existing parent", "new parent", "first file", "forced edit", "update", "occupied"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			leaf := filepath.Join(dir, skill.Name)
			parent := filepath.Join(leaf, "agents")
			original := filepath.Join(leaf, "SKILL.md")
			markerPath := filepath.Join(leaf, MarkerFileName)
			var priorMarker []byte
			priorState := StateNotInstalled
			originalBytes := []byte("old")
			originalMode := os.FileMode(0o600)
			markerMode := os.FileMode(0o640)
			backup := ""
			if scenario != "fresh" {
				require.NoError(t, os.Mkdir(leaf, 0o700))
			}
			if scenario == "existing parent" {
				require.NoError(t, os.Mkdir(parent, 0o700))
			}
			if scenario == "forced edit" || scenario == "update" || scenario == "occupied" {
				require.NoError(t, os.WriteFile(original, originalBytes, originalMode))
				if scenario == "forced edit" || scenario == "update" {
					marker, err := RecordBytes(NewMarker(skill, map[string]string{"SKILL.md": sha256Hex(originalBytes)}))
					require.NoError(t, err)
					priorMarker = marker
					require.NoError(t, os.WriteFile(markerPath, priorMarker, markerMode))
					priorState = StateOutdated
					if scenario == "forced edit" {
						priorState = StateModified
						originalBytes = []byte("user edit after installation")
						require.NoError(t, os.WriteFile(original, originalBytes, originalMode))
					}
					require.Equal(t, priorState, InspectOne(dir, skill).State)
				}
				backup = t.TempDir()
				require.NoError(t, os.CopyFS(backup, os.DirFS(leaf)))
			}
			var changes []ChangedFile
			err := writeSkillFilesWith(dir, skill, true, &changes, func(root *os.Root, rel string, raw []byte, mode os.FileMode) error {
				if rel == MarkerFileName || scenario == "first file" || (scenario == "new parent" || scenario == "existing parent") && filepath.Dir(rel) == "agents" {
					return os.ErrPermission
				}
				return atomicfile.WriteFileInRoot(root, rel, raw, mode)
			})
			require.ErrorIs(t, err, os.ErrPermission)
			if scenario == "occupied" {
				require.NoError(t, os.WriteFile(original, []byte("other"), 0o600))
			}
			err = RestoreBackup(dir, skill.Name, backup, changes)
			if scenario == "occupied" {
				require.Error(t, err)
				raw, err := os.ReadFile(original)
				require.NoError(t, err)
				assert.Equal(t, "other", string(raw))
				return
			}
			require.NoError(t, err)
			if scenario == "fresh" {
				assert.NoDirExists(t, leaf)
			} else {
				assert.DirExists(t, leaf)
			}
			if scenario == "existing parent" {
				assert.DirExists(t, parent)
			} else {
				assert.NoDirExists(t, parent)
			}
			assertRestored := func(path string, expected []byte, mode os.FileMode) {
				t.Helper()
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, expected, raw)
				if runtime.GOOS != "windows" {
					info, err := os.Stat(path)
					require.NoError(t, err)
					assert.Equal(t, mode, info.Mode().Perm())
				}
			}
			if backup != "" {
				assertRestored(original, originalBytes, originalMode)
			} else {
				assert.NoFileExists(t, original)
			}
			if priorMarker != nil {
				assertRestored(markerPath, priorMarker, markerMode)
			} else {
				assert.NoFileExists(t, markerPath)
			}
			assert.Equal(t, priorState, InspectOne(dir, skill).State)
			_, err = Install(dir, []string{skill.Name}, Options{Force: true})
			require.NoError(t, err)
			assert.Equal(t, StateUpToDate, InspectOne(dir, skill).State)
		})
	}

	t.Run("a new occupant blocks only its own restoration", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		leaf := filepath.Join(dir, skill.Name)
		require.NoError(t, os.Mkdir(leaf, 0o700))
		root, err := os.OpenRoot(leaf)
		require.NoError(t, err)
		defer func() { require.NoError(t, root.Close()) }()
		backup := t.TempDir()
		var changes []ChangedFile
		for _, rel := range []string{"SKILL.md", "retired.md"} {
			require.NoError(t, root.WriteFile(rel, []byte(rel), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(backup, rel), []byte(rel), 0o600))
			require.NoError(t, changeSkillFile(root, rel, nil, true, &changes, atomicfile.WriteFileInRoot))
		}
		require.NoError(t, root.WriteFile("retired.md", []byte("new occupant"), 0o600))
		require.ErrorIs(t, RestoreBackup(dir, skill.Name, backup, changes), os.ErrExist)
		current, err := root.ReadFile("retired.md")
		require.NoError(t, err)
		assert.Equal(t, "new occupant", string(current))
		restored, err := root.ReadFile("SKILL.md")
		require.NoError(t, err)
		assert.Equal(t, "SKILL.md", string(restored))
		if runtime.GOOS != "windows" {
			info, err := root.Stat("SKILL.md")
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
	})

	for _, off := range []bool{true, false} {
		t.Run(fmt.Sprintf("prune after success off=%t", off), func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("Unix permission failure")
			}
			dir := t.TempDir()
			leaf := filepath.Join(dir, skill.Name)
			manifest := map[string]string{}
			for _, parent := range []string{"a", "z"} {
				require.NoError(t, os.MkdirAll(filepath.Join(leaf, parent), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(leaf, parent, "old"), []byte("old"), 0o600))
				manifest[parent+"/old"] = sha256Hex([]byte("old"))
			}
			marker, err := RecordBytes(NewMarker(skill, manifest))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(leaf, MarkerFileName), marker, 0o600))
			backup := t.TempDir()
			require.NoError(t, os.CopyFS(backup, os.DirFS(leaf)))
			blocked := filepath.Join(leaf, "z")
			require.NoError(t, os.Chmod(blocked, 0o500))
			t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })
			var files []ChangedFile
			apply := Install
			if off {
				apply = Uninstall
			}
			_, err = apply(dir, []string{skill.Name}, Options{Strict: true, ChangedFiles: &files})
			require.ErrorIs(t, err, os.ErrPermission)
			require.NotEmpty(t, files)
			assert.NoFileExists(t, filepath.Join(leaf, "a", "old"))
			require.NoError(t, RestoreBackup(dir, skill.Name, backup, files))
			info, err := os.Stat(filepath.Join(leaf, "a"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			for _, name := range []string{"a/old", "z/old", MarkerFileName} {
				raw, err := os.ReadFile(filepath.Join(leaf, name))
				require.NoError(t, err)
				if name == MarkerFileName {
					assert.Equal(t, marker, raw)
				} else {
					assert.Equal(t, "old", string(raw))
				}
			}
			require.NoError(t, os.Chmod(blocked, 0o700))
			_, err = apply(dir, []string{skill.Name}, Options{Strict: true, ChangedFiles: &files})
			require.NoError(t, err)
		})
	}
}

func TestUninstallPrunesAfterPartialFailure(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Unix directory permissions")
	}
	skill, ok := Lookup("leapmux")
	require.True(t, ok)
	dir := t.TempDir()
	leaf := filepath.Join(dir, skill.Name)
	first := filepath.Join(leaf, "a", "nested")
	blocked := filepath.Join(leaf, "z")
	manifest := map[string]string{}
	for _, rel := range []string{"a/nested/old", "z/old"} {
		member := filepath.Join(leaf, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(member), 0o700))
		require.NoError(t, os.WriteFile(member, []byte(rel), 0o600))
		manifest[rel] = sha256Hex([]byte(rel))
	}
	marker, err := RecordBytes(NewMarker(skill, manifest))
	require.NoError(t, err)
	markerPath := filepath.Join(leaf, MarkerFileName)
	require.NoError(t, os.WriteFile(markerPath, marker, 0o600))
	require.NoError(t, os.Chmod(blocked, 0o500))
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })

	_, err = Uninstall(dir, []string{skill.Name}, Options{})
	require.ErrorIs(t, err, os.ErrPermission)
	assert.ErrorContains(t, err, "z/old")
	assert.NoDirExists(t, first)
	assert.NoDirExists(t, filepath.Dir(first))
	raw, err := os.ReadFile(filepath.Join(blocked, "old"))
	require.NoError(t, err)
	assert.Equal(t, "z/old", string(raw))
	raw, err = os.ReadFile(markerPath)
	require.NoError(t, err)
	assert.Equal(t, marker, raw)
}

func TestUninstallModifiedTracked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	names := []string{"leapmux"}
	leaf := filepath.Join(dir, names[0])
	_, err := Install(dir, names, Options{})
	require.NoError(t, err)
	for _, file := range []string{"SKILL.md", "extra"} {
		require.NoError(t, os.WriteFile(filepath.Join(leaf, file), []byte("user"), 0o600))
	}
	opts := Options{SkipProtected: true, RemoveModifiedTracked: true}
	_, err = Uninstall(dir, names, opts)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(leaf, "SKILL.md"))
	raw, err := os.ReadFile(filepath.Join(leaf, "extra"))
	require.NoError(t, err)
	assert.Equal(t, "user", string(raw))
	require.NoError(t, os.WriteFile(filepath.Join(leaf, MarkerFileName), []byte("{bad"), 0o600))
	_, err = Uninstall(dir, names, opts)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(leaf, MarkerFileName))
	assert.FileExists(t, filepath.Join(leaf, "extra"))
}

func TestInspectMarkerFilesDeterministic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	skill, ok := Lookup("leapmux")
	require.True(t, ok)
	_, err := Install(dir, []string{skill.Name}, Options{})
	require.NoError(t, err)

	leaf := filepath.Join(dir, skill.Name)
	// Two extra tracked files failing with different errors (size limit vs unreadable/missing path).
	// Oversize files trigger ErrManagedFileTooLarge deterministically across OSes.
	oversize := make([]byte, maxManagedFileBytes+1)
	for _, name := range []string{"a_extra.txt", "b_extra.txt", "c_extra.txt", "z_extra.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(leaf, name), oversize, 0o600))
	}
	manifest := map[string]string{}
	for _, f := range skill.Files {
		manifest[f.RelPath] = f.ContentHash
	}
	for _, name := range []string{"a_extra.txt", "b_extra.txt", "c_extra.txt", "z_extra.txt"} {
		manifest[name] = sha256Hex([]byte(name))
	}
	marker, err := RecordBytes(NewMarker(skill, manifest))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(leaf, MarkerFileName), marker, 0o600))

	first := InspectOne(dir, skill)
	require.Error(t, first.InspectErr)
	for range 40 {
		got := InspectOne(dir, skill)
		require.Error(t, got.InspectErr)
		assert.Equal(t, first.State, got.State)
		assert.Equal(t, first.InspectErr.Error(), got.InspectErr.Error())
	}
}

func TestProbeUserTargetDir(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	agentsDir, err := UserTargetDir(home, TargetAgents, os.Getenv)
	require.NoError(t, err)
	present, err := ProbeUserTargetDir(TargetAgents, agentsDir)
	require.NoError(t, err)
	assert.True(t, present, "TargetAgents is always detected even when absent")

	claudeDir, err := UserTargetDir(home, TargetClaude, os.Getenv)
	require.NoError(t, err)
	present, err = ProbeUserTargetDir(TargetClaude, claudeDir)
	require.NoError(t, err)
	assert.False(t, present)
	// Ordinary regular file at ~/.claude is ignored as a non-target.
	require.NoError(t, os.WriteFile(filepath.Dir(claudeDir), []byte("not a dir"), 0o600))
	present, err = ProbeUserTargetDir(TargetClaude, claudeDir)
	require.NoError(t, err)
	assert.False(t, present, "regular file at ~/.claude must not be discovered as a skill target")
	require.NoError(t, os.Remove(filepath.Dir(claudeDir)))
	require.NoError(t, os.MkdirAll(filepath.Dir(claudeDir), 0o755))
	present, err = ProbeUserTargetDir(TargetClaude, claudeDir)
	require.NoError(t, err)
	assert.True(t, present, "TargetClaude probes parent ~/.claude directory")

	codexDir, err := UserTargetDir(home, TargetCodex, os.Getenv)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(codexDir), 0o755))
	present, err = ProbeUserTargetDir(TargetCodex, codexDir)
	require.NoError(t, err)
	assert.False(t, present, "TargetCodex probes ~/.codex/skills, not ~/.codex")
	require.NoError(t, os.WriteFile(codexDir, []byte("not a dir"), 0o600))
	present, err = ProbeUserTargetDir(TargetCodex, codexDir)
	require.NoError(t, err)
	assert.False(t, present, "regular file at ~/.codex/skills must not be discovered as a skill target")
	require.NoError(t, os.Remove(codexDir))
	require.NoError(t, os.MkdirAll(codexDir, 0o755))
	present, err = ProbeUserTargetDir(TargetCodex, codexDir)
	require.NoError(t, err)
	assert.True(t, present)

	present, err = ProbeUserTargetDir(Target("unknown"), codexDir)
	require.NoError(t, err)
	assert.False(t, present)
}

func TestStrictOptionDecoupledFromChangedFiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Unix directory permissions")
	}
	skill, ok := Lookup("leapmux")
	require.True(t, ok)

	setupRetired := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		leaf := filepath.Join(dir, skill.Name)
		_, err := Install(dir, []string{skill.Name}, Options{})
		require.NoError(t, err)
		manifest := map[string]string{}
		for _, f := range skill.Files {
			manifest[f.RelPath] = f.ContentHash
		}
		retiredDir := filepath.Join(leaf, "oldsub")
		require.NoError(t, os.MkdirAll(retiredDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(retiredDir, "old.txt"), []byte("old"), 0o600))
		manifest["oldsub/old.txt"] = sha256Hex([]byte("old"))
		// Make skill outdated by changing one bundled file hash mismatch in marker?
		// Actually, make SKILL.md match old marker hash different from current bundle so Install runs.
		require.NoError(t, os.WriteFile(filepath.Join(leaf, "SKILL.md"), []byte("old skill"), 0o600))
		manifest["SKILL.md"] = sha256Hex([]byte("old skill"))
		marker, err := RecordBytes(NewMarker(skill, manifest))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(leaf, MarkerFileName), marker, 0o600))
		require.NoError(t, os.Chmod(retiredDir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(retiredDir, 0o700) })
		return dir, retiredDir
	}

	t.Run("ChangedFiles without Strict records changes without failing on retired file removal", func(t *testing.T) {
		t.Parallel()
		dir, _ := setupRetired(t)
		var files []ChangedFile
		_, err := Install(dir, []string{skill.Name}, Options{ChangedFiles: &files})
		require.NoError(t, err)
		assert.NotEmpty(t, files)
	})

	t.Run("Strict without ChangedFiles fails on retired file removal", func(t *testing.T) {
		t.Parallel()
		dir, _ := setupRetired(t)
		_, err := Install(dir, []string{skill.Name}, Options{Strict: true})
		require.ErrorIs(t, err, os.ErrPermission)
	})
}
