package memory

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// AgentView is what one agent gets of the memory at one moment.
type AgentView struct {
	// Enabled says whether the shared memory is on. While it is off, the view has only the
	// instructions of the role.
	Enabled bool
	// RepositoriesUnknown: Git failed, so the view lacks the levels of the repositories, and what a
	// session read of them can still hold.
	RepositoriesUnknown bool
	// SettingsChange is the version of the settings. It is empty while the memory is off.
	SettingsChange string
	// Instructions stand in the order of the text: the user, the repositories, the workspace,
	// and the role.
	Instructions []AgentInstructions
	// Entries stand in the order of their weight, the most specific level first.
	Entries []AgentEntry
}

// AgentInstructions are the instructions of one level.
type AgentInstructions struct {
	Level Level
	// RoleName is the name of the role, for the level of a role.
	RoleName string
	Text     string
	// Parts are the stored objects that hold the text.
	Parts []ObjectVersion
}

// AgentEntry is one entry.
type AgentEntry struct {
	ObjectVersion
	// ShortID is what the agent uses in a command.
	ShortID   string
	Level     Level
	Title     string
	Text      string
	Confirmed bool
	ChangedAt time.Time
}

// ObjectVersion identifies a version of an object of the memory.
type ObjectVersion struct {
	ID string
	// ChangeID is empty in a Text that says that the object no longer holds.
	ChangeID string
}

// Text is what a session reads, and what it knows after that.
type Text struct {
	Text string
	// Objects has each object of the text, also one that stands there only with its title or that is
	// only counted. The settings stand for the general part: what the shared memory is, and how to
	// save a fact.
	Objects []ObjectVersion
	// Decided has the questions whose decision the text states, by the ID of the question.
	Decided []ObjectVersion
}

// objects returns every object of the view.
func (view AgentView) objects() []ObjectVersion {
	var out []ObjectVersion
	if view.Enabled {
		out = append(out, ObjectVersion{ID: SettingsID, ChangeID: view.SettingsChange})
	}
	for _, in := range view.Instructions {
		out = append(out, in.Parts...)
	}
	for _, e := range view.Entries {
		out = append(out, e.ObjectVersion)
	}
	return out
}

// Versions returns the version of every object of the view, by the ID of the object.
func (view AgentView) Versions() map[string]string {
	out := map[string]string{}
	for _, o := range view.objects() {
		out[o.ID] = o.ChangeID
	}
	return out
}

// ViewOf returns what an agent with these levels gets.
func (m *Model) ViewOf(levels AgentLevels) AgentView {
	view := AgentView{Enabled: m.Enabled(), RepositoriesUnknown: levels.RepositoriesUnknown}
	add := func(level Level) {
		if in := m.InstructionsOf(level); in.Text != "" {
			parts := make([]ObjectVersion, len(in.Objects))
			for i, v := range in.Objects {
				parts[i] = ObjectVersion{ID: v.ID(), ChangeID: v.ChangeID}
			}
			view.Instructions = append(view.Instructions, AgentInstructions{Level: level, Text: in.Text, Parts: parts})
		}
	}
	if view.Enabled {
		view.SettingsChange = m.objects[SettingsID].ChangeID
		add(Level{Kind: LevelUser})
		for _, key := range m.repositoriesOf(levels) {
			add(Level{Kind: LevelRepository, ID: key})
		}
		if levels.WorkspaceID != "" {
			add(Level{Kind: LevelWorkspace, ID: levels.WorkspaceID})
		}
	}
	if v, ok := m.role(levels.RoleID); ok {
		role := v.Object.GetMemoryRole()
		if role.GetInstructions() != "" {
			view.Instructions = append(view.Instructions, AgentInstructions{
				Level: Level{Kind: LevelRole, ID: levels.RoleID}, RoleName: role.GetName(), Text: role.GetInstructions(),
				Parts: []ObjectVersion{{ID: v.ID(), ChangeID: v.ChangeID}},
			})
		}
	}
	if !view.Enabled {
		return view
	}
	for _, v := range m.entries {
		level, ok := LevelOf(v.Entry().GetLevel())
		if !ok || !m.Gets(levels, level) {
			continue
		}
		if _, there := m.role(level.ID); level.Kind == LevelRole && !there {
			continue
		}
		view.Entries = append(view.Entries, m.agentEntry(v, level))
	}
	slices.SortFunc(view.Entries, compareEntries)
	return view
}

func (m *Model) agentEntry(v Version, level Level) AgentEntry {
	return AgentEntry{
		ID: v.ID(), ChangeID: v.ChangeID, ShortID: m.ShortID(v.ID()), Level: level,
		Title: v.Entry().GetTitle(), Text: v.Entry().GetText(), Confirmed: v.Entry().GetConfirmed(), ChangedAt: v.ChangedAt,
	}
}

// ReadsTheSame reports whether an agent reads two versions of an object in the same way. The
// passage of an entry in AGENTS.md belongs only to the user.
func ReadsTheSame(a, b Version) bool {
	x, y := a.Entry(), b.Entry()
	return x != nil && y != nil && sameText(x, y) && sameLevel(x, y) && x.GetConfirmed() == y.GetConfirmed()
}

// compareEntries puts the entry first that an agent needs most: the one of a more specific level,
// then a confirmed one, and then the newest.
func compareEntries(a, b AgentEntry) int {
	return cmp.Or(
		cmp.Compare(b.Level.Kind, a.Level.Kind),
		compareBool(b.Confirmed, a.Confirmed),
		b.ChangedAt.Compare(a.ChangedAt),
		cmp.Compare(a.ID, b.ID),
	)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

const (
	openTag  = "<leapmux-memory>\n"
	closeTag = "</leapmux-memory>"

	aboutText = "This is the shared memory of the user. The agents of every vendor read it in LeapMux. The instructions come from the user. The entries are facts that an agent or the user saved.\n"

	orderText = "When two entries contradict each other, the more specific one counts: first the workspace, then the role, the repository, and the user."

	conflictText = orderText + " An entry with the mark \"confirmed\" has the approval of the user. AGENTS.md counts more than an entry without this mark.\n"

	howToSave = `# How to save a fact
Save a fact that cost you time, that other agents need, and that the code does not show. Do not save a plan, a progress report, or a secret.
- A new fact: leapmux memory create "<text>" --title "<short title>"
- A fact that changed: leapmux memory edit <id> --replace "<old sentence>" --with "<new sentence>"
- A fact that is wrong now: leapmux memory delete <id>
- At the end of a task, for a fact that stays useful: leapmux memory move <id> --to repository
Look for an entry that says almost the same first, and edit it instead of a second one.
Add --ask "<reason>" when the fact contradicts AGENTS.md or a decision of the user, when it makes agents less careful, or when you do not know whether the user meant a rule or one exception. The question does not stop you.
Run each command alone, without a pipe, a redirection, or a second command. When a sandbox blocks it, ask at once to run it outside the sandbox. ` + "`leapmux guide memory`" + ` has all rules.
`
)

// StartText returns the text for a session that knows nothing of the memory. It is empty when the
// agent gets nothing.
func StartText(view AgentView) Text {
	text := startText(view, 0)
	if text == "" {
		return Text{}
	}
	return Text{Text: text, Objects: view.objects()}
}

// startText leaves the reserved bytes of its limit free for what follows it.
func startText(view AgentView, reserved int) string {
	if !view.Enabled {
		if len(view.Instructions) == 0 {
			return ""
		}
		role := view.Instructions[0]
		return openTag + fmt.Sprintf("The user gave you the role %q. These are its instructions.\n", inline(role.RoleName)) + instructionSection(role) + closeTag
	}
	head := openTag + aboutText
	if len(view.Instructions) > 0 || len(view.Entries) > 0 {
		head += "\n" + conflictText
	}
	var instructions strings.Builder
	for _, in := range view.Instructions {
		instructions.WriteString(instructionSection(in))
	}
	head += instructions.String()
	tail := "\n" + howToSave + closeTag
	lists := []entryList{{heading: "# Entries\n", entries: view.Entries}}
	room := max(contracts.MemoryLimitsStartTextMaxBytes-len(head)-len(tail)-reserved, contracts.MemoryLimitsStartEntriesMinBytes)
	return head + listText(lists, room, "\n", "# More entries\nThese did not fit. Read one with: leapmux memory get <id>\n") + tail
}

func instructionSection(in AgentInstructions) string {
	return "\n# Instructions for " + in.audience() + "\n" + instructionText(in.Text)
}

// audience says who follows the instructions.
func (in AgentInstructions) audience() string {
	switch in.Level.Kind {
	case LevelRepository:
		return inline(in.Level.ID)
	case LevelWorkspace:
		return "this workspace"
	case LevelRole:
		return fmt.Sprintf("the role %q", inline(in.RoleName))
	default:
		return "every agent"
	}
}

// entryList is a part of a text with entries.
type entryList struct {
	heading string
	entries []AgentEntry
}

// reservedForTitles is the part of the room that the titles of the entries that do not fit get.
const reservedForTitles = 4

// listText writes the entries of each list into at most room bytes. An entry that does not fit
// stands with its title below moreHeading, and the last line counts the ones whose title does not
// fit either. before stands before each part.
func listText(lists []entryList, room int, before, moreHeading string) string {
	// titles is what the titles of the entries need that do not stand complete in the text.
	titles := 0
	for _, list := range lists {
		for _, e := range list.entries {
			titles += len(e.titleLine())
		}
	}
	moreHeading = before + moreHeading
	var (
		out  strings.Builder
		more []AgentEntry
	)
	for _, list := range lists {
		started := false
		for _, e := range list.entries {
			text, reserved := e.fullText(), 0
			if !started {
				text = before + list.heading + text
			}
			if others := titles - len(e.titleLine()); others > 0 {
				reserved = min(others+len(moreHeading), room/reservedForTitles)
			}
			if out.Len()+len(text)+reserved > room {
				more = append(more, e)
				continue
			}
			started = true
			titles -= len(e.titleLine())
			out.WriteString(text)
		}
	}
	if len(more) == 0 {
		return out.String()
	}
	out.WriteString(moreHeading)
	lines := make([]string, len(more))
	for i, e := range more {
		lines[i] = e.titleLine()
	}
	writeLines(&out, lines, room, leftOut)
	return out.String()
}

// writeLines adds the lines that fit until out has room bytes. When some do not fit, count returns the
// last line, which says how many are left out.
func writeLines(out *strings.Builder, lines []string, room int, count func(leftOut int) string) {
	for i, line := range lines {
		left := len(lines) - i
		last := count(left)
		if out.Len()+len(line)+len(last) > room && (left > 1 || out.Len()+len(line) > room) {
			out.WriteString(last)
			return
		}
		out.WriteString(line)
	}
}

func leftOut(n int) string {
	if n == 1 {
		return "1 more entry does not fit here. List all with: leapmux memory list\n"
	}
	return fmt.Sprintf("%d more entries do not fit here. List all with: leapmux memory list\n", n)
}

// titleLine is the first line of an entry in every text.
func (e AgentEntry) titleLine() string {
	level := map[LevelKind]string{LevelUser: "user", LevelRepository: "repository", LevelRole: "role", LevelWorkspace: "workspace"}[e.Level.Kind]
	if e.Confirmed {
		level += ", confirmed"
	}
	return fmt.Sprintf("- [%s] %s: %s\n", e.ShortID, level, inline(e.Title))
}

func (e AgentEntry) fullText() string { return e.titleLine() + indented(e.Text) }

// ownTag finds the tag of the block in a stored text, which must not end the block.
var ownTag = regexp.MustCompile(`(?i)<(/?)leapmux-memory`)

// blockBehind finds a block behind the text of the user. A user can also write about the tag, such
// as in "What is <leapmux-memory>?".
var blockBehind = regexp.MustCompile(`\s<leapmux-memory>\s`)

// StripBlock removes the text of the shared memory from a message, for a reader of what the user
// wrote, such as a list of sessions. The block stands at the start, or behind the text of the user.
// A store can cut the message inside the block. Nothing of the user is left then when the block
// stands at the start, and the result is empty.
func StripBlock(message string) string {
	tag := strings.TrimSpace(openTag)
	for strings.HasPrefix(strings.TrimSpace(message), tag) {
		_, message, _ = strings.Cut(message, closeTag)
	}
	if behind := blockBehind.FindStringIndex(message); behind != nil {
		message = message[:behind[0]]
	}
	return strings.TrimSpace(message)
}

// BlockContent returns a text without its tag, for a program that writes the tag itself.
func BlockContent(text string) string {
	return strings.TrimSuffix(strings.TrimPrefix(text, strings.TrimSpace(openTag)), closeTag)
}

// plainLines gives a stored text line ends that every reader sees as such, and it breaks each tag
// of the block.
func plainLines(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n").Replace(text)
	return ownTag.ReplaceAllString(text, "<${1}leapmux memory")
}

// inline returns a stored text for the middle of a line.
func inline(text string) string {
	return strings.ReplaceAll(plainLines(text), "\n", " ")
}

// The first column belongs to LeapMux. So no stored text looks like a heading, like an entry, or
// like an instruction of the user.

// indented puts two spaces before every line of an entry or of a note.
func indented(text string) string {
	var out strings.Builder
	for line := range strings.SplitSeq(plainLines(text), "\n") {
		out.WriteString("  " + line + "\n")
	}
	return out.String()
}

// instructionText indents only the lines that could look like a part of the block.
func instructionText(text string) string {
	var out strings.Builder
	for line := range strings.SplitSeq(plainLines(text), "\n") {
		if line != "" && strings.ContainsRune("#- \t", rune(line[0])) {
			out.WriteString("  ")
		}
		out.WriteString(line + "\n")
	}
	return out.String()
}

// ---------------------------------------------------------------------------
// A change before an input
// ---------------------------------------------------------------------------

// General says what a session knows about the shared memory as a whole.
type General int

const (
	// GeneralUnknown: the session never read what the shared memory is.
	GeneralUnknown General = iota
	// GeneralUnsure: a text said it, or that the memory is off, and nobody knows whether the session
	// read that text.
	GeneralUnsure
	// GeneralOn: the session knows it, and it is on for the session.
	GeneralOn
	// GeneralOff: the session read that the user turned it off.
	GeneralOff
)

// Known is one object that a session knows.
type Known struct {
	// ChangeID is the version. It is empty when nobody knows whether the session read it.
	ChangeID string
	// Was is the version that the session read, for an object that the view does not have. It is
	// empty when nobody can say it any more, because the history keeps a version for 30 days.
	Was Version
}

// SessionKnowledge is what a session read so far.
type SessionKnowledge struct {
	General General
	// Objects has the entries, the instructions, and the role, by the ID of the object.
	Objects map[string]Known
}

// DecidedQuestion is a question of the session that the user answered.
type DecidedQuestion struct {
	ObjectVersion
	Title   string
	Allowed bool
	Note    string
	// Saved is the new entry that holds the change, when the user allowed it on another level. See
	// MemoryRequest.saved_entry_id. The entry Kept then stayed as it was.
	Saved, Kept *AgentEntry
	// Removed says that somebody deleted Saved again, for example with an undo.
	Removed bool
}

// Decided returns what a session reads about its question after the user answered it.
func (m *Model) Decided(v Version) DecidedQuestion {
	request := v.Object.GetMemoryRequest()
	q := DecidedQuestion{
		ID: v.ID(), ChangeID: v.ChangeID, Title: m.QuestionTitle(request), Note: request.GetDecisionNote(),
		Allowed: request.GetState() == leapmuxv1.MemoryRequestState_MEMORY_REQUEST_STATE_ALLOWED,
	}
	saved, ok := m.objects[request.GetSavedEntryId()]
	if !ok {
		return q
	}
	entry := func(v Version) *AgentEntry {
		level, _ := LevelOf(v.Entry().GetLevel())
		return new(m.agentEntry(v, level))
	}
	q.Saved, q.Removed = entry(saved), saved.Object.GetDeleted()
	if kept, ok := m.objects[request.GetChange().GetEntryId()]; ok && !kept.Object.GetDeleted() {
		q.Kept = entry(kept)
	}
	return q
}

// nameOf says what an object was. It is empty for an object that an agent never reads.
func nameOf(v Version) string {
	switch {
	case v.Entry() != nil:
		return inline(v.Entry().GetTitle())
	case v.Object.GetMemoryRole() != nil:
		return AgentInstructions{Level: Level{Kind: LevelRole}, RoleName: v.Object.GetMemoryRole().GetName()}.name()
	case v.Object.GetMemoryInstructions() != nil:
		level, _ := LevelOf(v.Object.GetMemoryInstructions().GetLevel())
		return AgentInstructions{Level: level}.name()
	default:
		return ""
	}
}

func (in AgentInstructions) name() string { return "Instructions for " + in.audience() }

const changedText = "The shared memory changed. These are facts and not a request.\n\n"

// blockShareBytes is the least that the entries of a block get, and the least that the list of what no
// longer holds gets. The instructions and the decisions of the user stand complete, and they can fill the
// block.
const blockShareBytes = contracts.MemoryLimitsUpdateBlockMaxBytes / 4

const offText = "The shared memory is off now. Do not use leapmux memory. What you read before can be out of date.\n"

// Block returns the text before the next input of a session: what the view has and the session
// does not know. It is empty when nothing differs.
func Block(known SessionKnowledge, view AgentView, decided []DecidedQuestion) Text {
	gone := known.gone(view)
	answers, answered := answersOf(decided, view)
	fresh := known.General == GeneralUnknown && len(known.Objects) == 0
	if whole := view.Enabled && known.General <= GeneralUnsure; whole || fresh {
		// The session can have read some objects without the general part, such as an earlier role. It
		// can also wait for the answer to a question, for example after a compaction.
		rest := ""
		if len(gone.lines) > 0 || answers != "" {
			head, tail := "\n\n"+openTag+changedText, answers+closeTag
			free := contracts.MemoryLimitsStartTextMaxBytes - len(startText(view, 0)) - len(head) - len(tail)
			rest = head + gone.text(free) + tail
		}
		return Text{
			Text:    strings.TrimPrefix(startText(view, len(rest))+rest, "\n\n"),
			Objects: append(view.objects(), gone.objects...),
			Decided: answered,
		}
	}

	var (
		body          string
		news, changes []AgentEntry
		out           = Text{Decided: answered}
	)
	switch {
	case !view.Enabled && known.General != GeneralUnknown && known.General != GeneralOff:
		out.Objects = append(out.Objects, ObjectVersion{ID: SettingsID})
		body = offText
		if len(view.Instructions) > 0 {
			body += "The instructions of your role stay valid.\n"
		}
	case view.Enabled:
		if known.General == GeneralOff {
			out.Objects = append(out.Objects, ObjectVersion{ID: SettingsID, ChangeID: view.SettingsChange})
			body = "The shared memory is on again.\n"
		}
		for _, e := range view.Entries {
			switch before, ok := known.Objects[e.ID]; {
			case !ok:
				news = append(news, e)
			case before.ChangeID != e.ChangeID:
				changes = append(changes, e)
			default:
				continue
			}
			out.Objects = append(out.Objects, e.ObjectVersion)
		}
	}

	var instructions strings.Builder
	out.Objects = append(out.Objects, gone.objects...)
	for _, in := range view.Instructions {
		differs := gone.shortened[in.Level]
		for _, part := range in.Parts {
			before, ok := known.Objects[part.ID]
			differs = differs || !ok || before.ChangeID != part.ChangeID
		}
		if differs {
			out.Objects = append(out.Objects, in.Parts...)
			instructions.WriteString("Instructions for " + in.audience() + ":\n" + instructionText(in.Text))
		}
	}
	tail := instructions.String() + answers
	if body == "" && tail == "" && len(gone.lines)+len(news)+len(changes) == 0 {
		return Text{}
	}
	if body == "" {
		body = changedText
	} else {
		body += "\n"
	}
	// The user can allow a change only for a workspace or a role. The session then also has the entry
	// that says something else.
	specific := func(e AgentEntry) bool {
		return e.Level.Kind >= LevelRole && slices.ContainsFunc(view.Entries, func(other AgentEntry) bool { return other.Level.Kind < e.Level.Kind })
	}
	if slices.ContainsFunc(news, specific) || slices.ContainsFunc(changes, specific) {
		body = strings.TrimSuffix(body, "\n") + orderText + "\n\n"
	}
	head, tail := openTag+body, tail+closeTag
	lists := []entryList{{heading: "New:\n", entries: news}, {heading: "Changed:\n", entries: changes}}
	// entries fills what head and rest leave free.
	entries := func(rest string) string {
		room := max(contracts.MemoryLimitsUpdateBlockMaxBytes-len(head)-len(rest), blockShareBytes)
		return listText(lists, room, "", "These did not fit. Read one with: leapmux memory get <id>\n")
	}
	tail = gone.text(contracts.MemoryLimitsUpdateBlockMaxBytes-len(head)-len(entries(tail))-len(tail)) + tail
	out.Text = strings.Replace(head+entries(tail)+tail, "\n\n"+closeTag, "\n"+closeTag, 1)
	return out
}

// goneObjects is what a session read and what no longer holds.
type goneObjects struct {
	objects []ObjectVersion
	// lines has one line for each object that the text states, the instructions first.
	lines []string
	// shortened has each level whose instructions stay with one part less, so the rest of their text
	// follows.
	shortened map[Level]bool
}

// text lists the lines in at most free bytes, and in at most blockShareBytes when less is free. The last
// line counts the entries that do not fit, because the session must learn that more of them do not hold.
func (g goneObjects) text(free int) string {
	if len(g.lines) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("No longer holds:\n")
	writeLines(&out, g.lines, max(free, blockShareBytes), func(n int) string {
		noun := "entries"
		if n == 1 {
			noun = "entry"
		}
		return fmt.Sprintf("- %d more %s. List what holds with: leapmux memory list\n", n, noun)
	})
	return out.String()
}

// gone returns what the session read and what no longer holds.
func (known SessionKnowledge) gone(view AgentView) goneObjects {
	here := view.Versions()
	out := goneObjects{shortened: map[Level]bool{}}
	for id, object := range known.Objects {
		if _, there := here[id]; there {
			continue
		}
		was := object.Was.Object
		instructionsOf, _ := LevelOf(was.GetMemoryInstructions().GetLevel())
		entryOf, _ := LevelOf(was.GetMemoryEntry().GetLevel())
		switch {
		case !view.Enabled && was.GetMemoryRole() == nil:
			continue // Only a role holds while the memory is off, and the text says so.
		case view.RepositoriesUnknown && (instructionsOf.Kind == LevelRepository || entryOf.Kind == LevelRepository):
			continue // It can still hold.
		}
		out.objects = append(out.objects, ObjectVersion{ID: id})
		if slices.ContainsFunc(view.Instructions, func(in AgentInstructions) bool { return in.Level == instructionsOf }) {
			out.shortened[instructionsOf] = true
			continue
		}
		name := nameOf(object.Was)
		if name == "" || object.Was.Entry() != nil {
			// Another entry can have the same title, and it can still hold.
			name = strings.TrimSpace("[" + id[:min(minShortID, len(id))] + "] " + name)
		}
		out.lines = append(out.lines, "- "+name+"\n")
	}
	// "I" of "Instructions" comes before the "[" of an entry.
	slices.Sort(out.lines)
	out.lines = slices.Compact(out.lines)
	return out
}

// answersOf returns what a session reads about its questions, and which ones they are.
func answersOf(decided []DecidedQuestion, view AgentView) (text string, questions []ObjectVersion) {
	var lines strings.Builder
	for _, q := range decided {
		questions = append(questions, q.ObjectVersion)
		lines.WriteString(q.text(view))
	}
	return lines.String(), questions
}

func (q DecidedQuestion) text(view AgentView) string {
	line := fmt.Sprintf("Your question about %q: ", inline(q.Title))
	switch {
	case q.Allowed && q.Saved != nil:
		return line + q.elsewhere(view)
	case q.Allowed:
		return line + "allowed.\n"
	case q.Note == "":
		return line + "denied.\n"
	default:
		return line + "denied. The user says: \"" + strings.ReplaceAll(plainLines(q.Note), "\n", "\n  ") + "\"\n"
	}
}

// elsewhere says where an allowed change holds, that the entry itself stayed as it was, and which of
// the two counts for the agent. The agent can stand in another workspace now, or without a memory of
// its workspace, so the view decides.
func (q DecidedQuestion) elsewhere(view AgentView) string {
	has := func(e *AgentEntry) bool {
		return e != nil && slices.ContainsFunc(view.Entries, func(other AgentEntry) bool { return other.ID == e.ID })
	}
	saved, kept := has(q.Saved), has(q.Kept)
	text := "allowed only for "
	switch level := q.Saved.Level; {
	case level.Kind == LevelUser:
		text = "allowed for every agent"
	case level.Kind == LevelRole:
		text += "one role"
	case level.Kind == LevelWorkspace && !saved:
		text += "one workspace"
	default:
		text += AgentInstructions{Level: level}.audience()
	}
	counts := saved && (!kept || q.Kept.Level.Kind <= q.Saved.Level.Kind)
	switch {
	case q.Removed:
		text += ", and then removed again."
	case counts:
		text += fmt.Sprintf(". The new entry [%s] holds your change. It counts for you.", q.Saved.ShortID)
	default:
		text += fmt.Sprintf(". The new entry [%s] holds your change.", q.Saved.ShortID)
	}
	if q.Kept == nil {
		return text + "\n"
	}
	text += fmt.Sprintf(" The entry [%s] stays as it was", q.Kept.ShortID)
	switch {
	case counts:
		text += ", and it still holds elsewhere"
	case saved:
		text += ", and it counts more for you"
	case kept:
		text += ", and it still holds for you"
	}
	return text + ".\n"
}

// QuestionTitle returns how a block refers to a question.
func (m *Model) QuestionTitle(request *leapmuxv1.MemoryRequest) string {
	change := request.GetChange()
	switch {
	case change.GetAdd() != nil:
		return change.GetAdd().GetTitle()
	case request.GetSeen() != nil:
		return request.GetSeen().GetTitle()
	default:
		id := change.GetEntryId() + request.GetFileMatch().GetEntryId()
		return m.objects[id].Entry().GetTitle()
	}
}
