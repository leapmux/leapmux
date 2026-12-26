package memory

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func parsed(t *testing.T, content string) []ExportItem {
	t.Helper()
	items, err := ParseExport(content)
	require.NoError(t, err)
	return items
}

func (s *store) fileStates(items []ExportItem) []leapmuxv1.MemoryImportState {
	f := s.model().FileImport(items)
	states := make([]leapmuxv1.MemoryImportState, len(items))
	for i, item := range items {
		states[i] = f.State(item).State
	}
	return states
}

func all(items []ExportItem) []SelectedItem {
	selected := make([]SelectedItem, len(items))
	for i, item := range items {
		selected[i] = SelectedItem{ExportItem: item, NewID: fmt.Sprintf("item%d", i)}
	}
	return selected
}

// importFile makes changes of at most size objects until nothing is left.
func (s *store) importFile(items []ExportItem, selected []SelectedItem, size int) int {
	s.t.Helper()
	for n := range 100 {
		objects, err := ImportFile(s.model(), items, selected)
		require.NoError(s.t, err)
		if len(objects) == 0 {
			return n
		}
		s.commit(objects[:min(len(objects), size)])
	}
	require.Fail(s.t, "the import never ends")
	return 0
}

func repeated(state leapmuxv1.MemoryImportState, n int) []leapmuxv1.MemoryImportState {
	states := make([]leapmuxv1.MemoryImportState, n)
	for i := range states {
		states[i] = state
	}
	return states
}

// An export is the backup of an account, so an empty account gets the same memory out of it.
func TestImportFile_IntoAnEmptyAccount(t *testing.T) {
	t.Parallel()
	source := newStore(t)
	source.titles["ws1"] = "Checkout retry"
	source.entry("e1", userLevel, true)
	source.entry("e2", repoLevel, false)
	source.entry("e3", workLevel, true)
	source.entry("e4", roleLevel, true)
	source.write(SetInstructions(source.model(), repoLevel.Proto(), "", "Run the tests."))
	source.write(Link(source.model(), []string{repoLevel.ID, otherRepo.ID}))
	content := Export(source.model(), nil)
	items := parsed(t, content)
	require.Len(t, items, 7)
	assert.Equal(t, repeated(stateSaved, 7), source.fileStates(items), "the account itself has everything")

	for _, size := range []int{1, 3, 100} {
		target := newStore(t)
		target.titles["ws1"] = "Checkout retry"
		target.write(DeleteRole(target.model(), roleLevel.ID, "")) // newStore makes one.
		delete(target.present, "memory/"+roleLevel.ID)
		assert.Equal(t, repeated(stateNew, 7), target.fileStates(items))
		target.importFile(items, all(items), size)
		assert.Equal(t, repeated(stateSaved, 7), target.fileStates(items))
		// The keys identify a link, so it gets an ID of its own.
		linkID := regexp.MustCompile(`"id":"new\d+"`)
		assert.Equal(t, linkID.ReplaceAllString(content, ""), linkID.ReplaceAllString(Export(target.model(), nil), ""), "changes of %d objects", size)
		assert.Zero(t, target.importFile(items, all(items), size), "a second import changes nothing")
		assert.False(t, target.get("e2").Entry().GetConfirmed())
		assert.True(t, target.get("e1").Entry().GetConfirmed(), "only the user can import, so the mark of the file counts")
	}
}

func TestImportFile_WhatTheAccountHas(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	for _, id := range []string{"same", "edited", "deleted", "kept"} {
		s.entry(id, repoLevel, true)
	}
	s.write(SetInstructions(s.model(), userLevel.Proto(), "", "Old instructions."))
	items := parsed(t, Export(s.model(), nil))
	byHeading := func(heading string) SelectedItem {
		for _, item := range items {
			if item.Heading == heading {
				return SelectedItem{ExportItem: item}
			}
		}
		require.Fail(t, "no such item", heading)
		return SelectedItem{}
	}
	s.must(theUser, seen(newText("edited", "Mine."), s.changeID("edited")))
	s.must(theUser, move("edited", otherRepo))
	s.must(theUser, move("same", userLevel))
	s.must(theUser, remove("deleted"))
	s.write(SetInstructions(s.model(), userLevel.Proto(), s.model().InstructionsOf(userLevel).ChangeID, "New instructions."))
	s.write(SaveRole(s.model(), roleLevel.ID, s.changeID(roleLevel.ID), &leapmuxv1.MemoryRole{Name: "On call", Instructions: "Other."}))

	state := func(heading string) ImportState {
		return s.model().FileImport(items).State(byHeading(heading).ExportItem)
	}
	assert.Equal(t, stateSaved, state("Title of same").State, "also after a move")
	assert.Equal(t, ImportState{State: stateBothChanged, Parts: 1, EntryIDs: []string{"edited"}, SavedText: "Mine."}, state("Title of edited"))
	assert.Equal(t, stateDeleted, state("Title of deleted").State)
	assert.Equal(t, ImportState{State: stateBothChanged, Parts: 1, SavedText: "New instructions."}, state("Instructions"))
	assert.Equal(t, ImportState{State: stateBothChanged, Parts: 1, SavedText: "Other."}, state("On call"))

	s.importFile(items, []SelectedItem{byHeading("Title of same"), byHeading("Title of edited"), byHeading("Title of deleted"), byHeading("Instructions"), byHeading("On call")}, 100)
	assert.Equal(t, repeated(stateSaved, len(items)), s.fileStates(items))
	assert.Equal(t, "Text of edited", s.get("edited").Entry().GetText())
	level, _ := LevelOf(s.get("same").Entry().GetLevel())
	assert.Equal(t, userLevel, level, "a copy of what the account has changes nothing")
	assert.Equal(t, "Old instructions.", s.model().InstructionsOf(userLevel).Text)
}

const byHand = "<!-- leapmux-memory-export 1 -->\n" + `
## You

### Written by hand
` + "```text\nNo ID.\n```" + `

### Settings
<!-- {"id":"settings","entry":{"level":{"user":{}}}} -->
` + "```text\nx\n```" + `

### Twice
<!-- {"id":"twice","entry":{"level":{"user":{}}}} -->
` + "```text\nOne.\n```" + `

### Twice again
<!-- {"id":"twice","entry":{"level":{"user":{}}}} -->
` + "```text\nTwo.\n```" + `

### A secret
<!-- {"id":"secret","entry":{"level":{"user":{}}}} -->
` + "```text\npostgres://app:hunter2@db.internal/x\n```" + `

### A secret in the passage
<!-- {"id":"passage","entry":{"level":{"user":{}},"passage":{"path":"AGENTS.md","passage":"The key is AKIAIOSFODNN7EXAMPLE."}}} -->
` + "```text\nUse the key of the team.\n```" + `
`

func TestImportFile_WrittenByHand(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	items := parsed(t, byHand)
	require.Len(t, items, 6)
	assert.NotEmpty(t, items[1].Problem, "this ID belongs to LeapMux")
	assert.Empty(t, items[2].Problem)
	assert.NotEmpty(t, items[3].Problem, "an ID that occurs twice")
	secret := s.model().FileImport(items).State(items[4])
	assert.Equal(t, stateSecret, secret.State)
	assert.Equal(t, "password in a URL", secret.SecretName)
	_, err := ImportFile(s.model(), items, all(items[4:5]))
	require.ErrorContains(t, err, "“A secret”: This text contains a password in a URL.")
	passage := s.model().FileImport(items).State(items[5])
	assert.Equal(t, stateSecret, passage.State)
	assert.Equal(t, "AWS access key", passage.SecretName)
	_, err = ImportFile(s.model(), items, all(items[5:]))
	require.ErrorContains(t, err, "“A secret in the passage”: ")
	require.ErrorContains(t, err, "AWS access key")
	withoutPassage := all(items[5:])
	withoutPassage[0].NewText = new("The user edited the text.")
	objects, err := ImportFile(s.model(), items, withoutPassage)
	require.NoError(t, err, "an edit removes the passage")
	require.Len(t, objects, 1)
	assert.Nil(t, objects[0].GetMemoryEntry().GetPassage())

	s.importFile(items, all([]ExportItem{items[0], items[2]}), 1)
	require.Len(t, s.model().Entries(), 2)
	assert.Equal(t, stateSaved, s.fileStates(items)[0], "an entry without an ID is not added again")
	assert.Zero(t, s.importFile(items, all(items[:1]), 100))
}

// The import must recognize what it wrote, also when the file and the account differ after it.
func TestImportFile_WithoutAnID(t *testing.T) {
	t.Parallel()
	const file = exportHeader + `1 -->

## You

### Port
` + "```text\nThe port is 4327.\n```" + `

## Checkout retry

### Instructions
<!-- {"instructions":{"level":{"workspaceId":"gone"}}} -->
` + "```text\nUse staging.\n```" + `

### Queue
` + "```text\nThe queue is slow.\n```" + `

## Roles

### Reviewer
<!-- {"role":{}} -->
` + "```text\nRead the tests.\n```" + `
`
	items := parsed(t, file)
	require.Len(t, items, 4)
	port, queue, reviewer := 0, 2, 3
	for name, tc := range map[string]struct {
		item   int
		change func(*SelectedItem)
		// known: the account has a role with the name in the file.
		known bool
		// The title, the text, and the level of the entry, or the name of the role.
		want string
	}{
		"as it stands":                                   {item: port, change: func(*SelectedItem) {}, want: "Port: The port is 4327. (user)"},
		"on another level":                               {item: port, change: func(s *SelectedItem) { s.Level = repoLevel.Proto() }, want: "Port: The port is 4327. (repository)"},
		"with another text":                              {item: port, change: func(s *SelectedItem) { s.NewText = new("The port is 5433.") }, want: "Port: The port is 5433. (user)"},
		"with another title":                             {item: port, change: func(s *SelectedItem) { s.NewTitle = new("Staging") }, want: "Staging: The port is 4327. (user)"},
		"of a workspace that is gone":                    {item: queue, change: func(s *SelectedItem) { s.Level = workLevel.Proto() }, want: "Queue: The queue is slow. (workspace)"},
		"a role":                                         {item: reviewer, change: func(*SelectedItem) {}, want: "Reviewer: Read the tests."},
		"a role with another name":                       {item: reviewer, change: func(s *SelectedItem) { s.NewTitle = new("Auditor") }, want: "Auditor: Read the tests."},
		"a role with other instructions":                 {item: reviewer, change: func(s *SelectedItem) { s.NewText = new("Read all.") }, want: "Reviewer: Read all."},
		"a role that the account has, with another name": {item: reviewer, change: func(s *SelectedItem) { s.NewTitle = new(" Auditor ") }, known: true, want: "Auditor: Read the tests."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			s.write(DeleteRole(s.model(), roleLevel.ID, ""))
			if tc.known {
				s.write(SaveRole(s.model(), "other", "", &leapmuxv1.MemoryRole{Name: "Reviewer", Instructions: "Old."}))
			}
			selected := all(items)[tc.item : tc.item+1]
			tc.change(&selected[0])
			assert.Equal(t, 1, s.importFile(items, selected, 100))
			assert.Zero(t, s.importFile(items, selected, 100), "a repeated call")
			var got []string
			for _, v := range s.model().Entries() {
				level := map[LevelKind]string{LevelUser: "user", LevelRepository: "repository", LevelWorkspace: "workspace"}
				on, _ := LevelOf(v.Entry().GetLevel())
				assert.NotNil(t, v.Entry().GetCreatedBy().GetUser())
				assert.NotNil(t, v.Entry().GetCreatedAt())
				got = append(got, fmt.Sprintf("%s: %s (%s)", v.Entry().GetTitle(), v.Entry().GetText(), level[on.Kind]))
			}
			for _, v := range s.model().Roles() {
				got = append(got, v.Object.GetMemoryRole().GetName()+": "+v.Object.GetMemoryRole().GetInstructions())
			}
			assert.Equal(t, []string{tc.want}, got)
		})
	}
}

// Another machine can have made a role with this name, and the workspace of an entry can be gone.
func TestImportFile_TheLevelOfAnEntry(t *testing.T) {
	t.Parallel()
	source := newStore(t)
	source.entry("role-entry", roleLevel, true)
	source.entry("work-entry", workLevel, true)
	items := parsed(t, Export(source.model(), nil))
	var role, roleEntry, workEntry ExportItem
	for _, item := range items {
		switch item.ID {
		case roleLevel.ID:
			role = item
		case "role-entry":
			roleEntry = item
		case "work-entry":
			workEntry = item
		}
	}

	s := newStore(t)
	level := func(item ExportItem) Level {
		out, _ := LevelOf(s.model().FileImport(items).Level(item))
		return out
	}
	assert.Equal(t, roleLevel, level(roleEntry))
	assert.Zero(t, level(workEntry), "nobody knows this workspace")
	gone := s.model().FileImport(items).GoneLevel(workEntry)
	assert.Equal(t, "ws1", gone.GetLevel().GetWorkspaceId())
	assert.Equal(t, workEntry.Section, gone.GetName())
	assert.NotEmpty(t, gone.GetName(), "the heading of its section")
	assert.Nil(t, s.model().FileImport(items).GoneLevel(roleEntry))
	assert.Nil(t, s.model().FileImport(items).GoneLevel(role), "a role stands on no level")
	s.titles["ws1"] = "Checkout retry"
	assert.Equal(t, workLevel, level(workEntry))
	assert.Nil(t, s.model().FileImport(items).GoneLevel(workEntry))
	s.archived["ws1"] = WorkspaceDeleted
	assert.Zero(t, level(workEntry))
	_, err := ImportFile(s.model(), items, all([]ExportItem{workEntry}))
	require.EqualError(t, err, "“Title of work-entry”: Choose a level.")
	s.importFile(items, []SelectedItem{{ExportItem: workEntry, Level: otherRepo.Proto()}}, 100)
	assert.False(t, s.get("work-entry").Object.GetDeleted())

	// The role has another ID here.
	s.write(DeleteRole(s.model(), roleLevel.ID, ""))
	assert.Equal(t, roleLevel, level(roleEntry), "the file brings the role")
	s.write(SaveRole(s.model(), "other-id", "", &leapmuxv1.MemoryRole{Name: "ON CALL", Instructions: "Find the cause first."}))
	assert.Equal(t, Level{Kind: LevelRole, ID: "other-id"}, level(roleEntry))
	assert.Equal(t, stateBothChanged, s.model().FileImport(items).State(role).State, "the name differs in its letters")
	s.importFile(items, all([]ExportItem{roleEntry, role}), 100)
	got, _ := LevelOf(s.get("role-entry").Entry().GetLevel())
	assert.Equal(t, "other-id", got.ID)
	assert.Len(t, s.model().Roles(), 1)

	// Without the role in the file and in the account, the user must choose.
	s.write(DeleteRole(s.model(), "other-id", ""))
	out, _ := LevelOf(s.model().FileImport([]ExportItem{roleEntry}).Level(roleEntry))
	assert.Zero(t, out)
}

func TestImportFile_ADeletedRole(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	s.entry("e1", roleLevel, true)
	items := parsed(t, Export(s.model(), nil))
	s.write(DeleteRole(s.model(), roleLevel.ID, ""))
	assert.Equal(t, repeated(stateDeleted, 2), s.fileStates(items))
	entryOnly := all(items[:1])
	_, err := ImportFile(s.model(), items, entryOnly)
	require.EqualError(t, err, "“Title of e1”: This role does not exist.", "the entry needs its role")
	s.importFile(items, all(items), 1)
	assert.Equal(t, repeated(stateSaved, 2), s.fileStates(items))
}

func TestImportFile_AnEdit(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	source := newStore(t)
	source.entry("e1", repoLevel, false)
	source.must(codexAgent, passage("e1", "", nil))
	items := parsed(t, Export(source.model(), []Level{repoLevel}))
	require.NotNil(t, items[0].Entry.GetPassage())
	s.importFile(items, []SelectedItem{{ExportItem: items[0]}}, 100)
	assert.NotNil(t, s.get("e1").Entry().GetPassage(), "an export has the report about AGENTS.md")
	assert.False(t, s.get("e1").Entry().GetConfirmed())

	s = newStore(t)
	s.importFile(items, []SelectedItem{{ExportItem: items[0], NewText: new("Edited."), Level: userLevel.Proto()}}, 100)
	assert.True(t, s.get("e1").Entry().GetConfirmed())
	assert.Nil(t, s.get("e1").Entry().GetPassage())
	assert.Equal(t, "Edited.", s.get("e1").Entry().GetText())
}

// The dialog can change the name and the text of each item before the import.
func TestImportFile_AnEditOfEachKind(t *testing.T) {
	t.Parallel()
	items := parsed(t, exportHeader+`1 -->

## Checkout retry

### Instructions
<!-- {"instructions":{"level":{"workspaceId":"gone"}}} -->
`+"```text\nUse staging.\n```"+`

### Docker
<!-- {"id":"docker","entry":{"level":{"user":{}}}} -->
`+"```text\nTests need Docker.\n```"+`

## Roles

### On call
<!-- {"id":"oncall","role":{"model":"gpt"}} -->
`+"```text\nFind the cause first.\n```"+`

### Reviewer
<!-- {"role":{"model":"gpt"}} -->
`+"```text\nRead the tests.\n```\n")
	require.Len(t, items, 4)
	s := newStore(t)

	_, err := ImportFile(s.model(), items, all(items[:1]))
	require.EqualError(t, err, "“Instructions”: Choose a level.", "nobody knows this workspace")
	selected := all(items)
	selected[0].Level, selected[0].NewText = otherWork.Proto(), new("Use production.")
	selected[1].NewTitle = new(" Docker first ")
	selected[2].NewTitle, selected[2].NewText = new("Pager"), new("Page somebody.")
	objects, err := ImportFile(s.model(), items, selected)
	require.NoError(t, err)
	s.commit(objects)

	assert.Equal(t, "Use production.", s.model().InstructionsOf(otherWork).Text)
	assert.Equal(t, "Docker first", s.get("docker").Entry().GetTitle())
	assert.True(t, s.get("docker").Entry().GetConfirmed(), "the user wrote the title")
	oncall := s.get("oncall").Object.GetMemoryRole()
	assert.Equal(t, "Pager", oncall.GetName())
	assert.Equal(t, "Page somebody.", oncall.GetInstructions())
	assert.Equal(t, "gpt", oncall.GetModel(), "the edit changes nothing else")
	require.Len(t, s.model().Roles(), 2, "a role without an ID gets one")
	assert.Equal(t, stateSaved, s.fileStates(items)[3], "the role is not added again")
}

func TestImportFile_AnIDOfSomethingElse(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	items := parsed(t, exportHeader+"1 -->\n\n## You\n\n### Docker\n<!-- {\"id\":\"oncall\",\"entry\":{\"level\":{\"user\":{}}}} -->\n```text\nTests need Docker.\n```\n")
	_, err := ImportFile(s.model(), items, all(items))
	require.EqualError(t, err, "“Docker”: Its ID belongs to something else.")
	assert.Equal(t, "On call", s.get("oncall").Object.GetMemoryRole().GetName(), "an entry must not replace a role")
}

func TestImportFile_AFullLevel(t *testing.T) {
	t.Parallel()
	var file strings.Builder
	file.WriteString(exportHeader + "1 -->\n\n## You\n")
	for i := range contracts.MemoryLimitsEntriesPerLevel + 1 {
		fmt.Fprintf(&file, "\n### Entry %d\n<!-- {\"id\":\"e%d\",\"entry\":{\"level\":{\"user\":{}}}} -->\n```text\nText %d.\n```\n", i, i, i)
	}
	items := parsed(t, file.String())
	s := newStore(t)
	_, err := ImportFile(s.model(), items, all(items))
	require.ErrorIs(t, err, errFullLevel, "before the first change")
	assert.Equal(t, 5, s.importFile(items, all(items[1:]), 100))
}

func TestExportItem_Sum(t *testing.T) {
	t.Parallel()
	items := parsed(t, goldenExport)
	sums := map[string]bool{}
	for _, item := range items {
		sums[string(item.Sum())] = true
	}
	assert.Len(t, sums, len(items))
	assert.Equal(t, items[0].Sum(), parsed(t, goldenExport)[0].Sum())
	assert.NotEqual(t, items[0].Sum(), parsed(t, strings.Replace(goldenExport, "Answer in English.", "Answer in Korean.", 1))[0].Sum())
}
