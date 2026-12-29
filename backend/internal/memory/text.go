package memory

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
)

func textVersion(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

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

	// repositories has the key of each repository of the agent.
	repositories []string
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
	// StatedAt is the time of MemoryEntry.stated_at.
	StatedAt time.Time
	// From says from which branch the entry comes, such as "from feat/token-store". It is empty for a branch
	// that is merged. A change of it alone sends nothing to a running session.
	From string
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
	view := AgentView{Enabled: m.Enabled(), RepositoriesUnknown: levels.RepositoriesUnknown, repositories: m.repositoriesOf(levels)}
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
	if repoRole := RepositoryRoleName(levels.RoleID); repoRole != "" {
		if levels.RoleInstructions != "" {
			view.Instructions = append(view.Instructions, AgentInstructions{
				Level:    Level{Kind: LevelRole, ID: levels.RoleID},
				RoleName: repoRole,
				Text:     levels.RoleInstructions,
				Parts:    []ObjectVersion{{ID: levels.RoleID, ChangeID: textVersion(levels.RoleInstructions)}},
			})
		}
	} else if v, ok := m.role(levels.RoleID); ok {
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
		view.Entries = append(view.Entries, m.agentEntry(v, level, view.repositories, view.RepositoriesUnknown))
	}
	slices.SortFunc(view.Entries, compareEntries)
	return view
}

// agentEntry returns what an agent with these repositories reads of an entry.
func (m *Model) agentEntry(v Version, level Level, repositories []string, repositoriesUnknown bool) AgentEntry {
	return AgentEntry{
		ID: v.ID(), ChangeID: v.ChangeID, ShortID: m.ShortID(v.ID()), Level: level,
		Title: v.Entry().GetTitle(), Text: v.Entry().GetText(), Confirmed: v.Entry().GetConfirmed(),
		StatedAt: v.Entry().GetStatedAt().AsTime(), From: m.markOf(v.Entry().GetOrigin(), repositories, repositoriesUnknown),
	}
}

// ReadsTheSame reports whether an agent reads two versions of an object in the same way. The
// passage of an entry in AGENTS.md belongs only to the user, and a new date or a new branch alone is no
// news for a running session. For a role, only its name and instructions reach a running session.
func ReadsTheSame(a, b Version) bool {
	if ra, rb := a.Object.GetMemoryRole(), b.Object.GetMemoryRole(); ra != nil && rb != nil {
		return ra.GetName() == rb.GetName() && ra.GetInstructions() == rb.GetInstructions()
	}
	x, y := a.Entry(), b.Entry()
	return x != nil && y != nil && sameText(x, y) && sameLevel(x, y) && x.GetConfirmed() == y.GetConfirmed()
}

// compareEntries puts the entry first that an agent needs most: the one of a more specific level,
// then a confirmed one, and then the newest.
func compareEntries(a, b AgentEntry) int {
	return cmp.Or(
		cmp.Compare(b.Level.Kind, a.Level.Kind),
		compareBool(b.Confirmed, a.Confirmed),
		b.StatedAt.Compare(a.StatedAt),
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

	conflictText = orderText + " An entry with the mark \"confirmed\" has the approval of the user. AGENTS.md counts more than an entry without this mark. An entry was true on its date. The mark \"from <branch>\" means that this branch is not merged yet: its code can differ from the code of your branch, and everything else holds for you also. Check a file, a command, or a version that an entry gives before you rely on it.\n"

	// guideText says when to look, when to save, and how to save.
	guideText = `# When to look
Before you run a test, commit, push, publish, or delete something, and after the same error twice:
1. Find each entry above whose title fits this step.
2. When you do not see its whole text, read it first: leapmux memory get <id>
3. When more entries exist than you see, search them: leapmux memory list --search "<word>"
Do not look for a small edit, or twice for one step.

# When to save a fact
Check each message of the user before you answer it, and each result of your work. Save a fact first when the code and Git do not show it, and when it is one of these:
- A decision, a goal, a limit, or a date. Give the day as 2027-01-15.
- A page or a system outside the repository. Save where it is, and not its content.
- What happened and why, after a problem that cost time.
When an entry above is wrong now, correct it at once. When it is right on another branch, leave it, and save a new entry for your branch.
Do not save a plan, a progress report, an exception for one time, or a secret.

# How to save a fact
- For later work in this repository: leapmux memory create "<text>" --title "<title>" --level repository
- Only for the present task: the same command with --level workspace
- For every repository of the user, such as a preference: the same command with --level user
- An entry says almost the same, or it is wrong now: leapmux memory edit <id> --title "<title>" --replace "<old words of the text>" --with "<new words>"
  Correct each other entry with the old value also.
- An entry has no use any more: leapmux memory delete <id>
The text has the fact, its reason, and when it applies.
The title has the fact itself, because other agents often see only the title.
Run each command alone, without a pipe, a redirection, or a second command, and without a backtick, $, or \ in the text. When a sandbox blocks it, ask at once to run it outside the sandbox. ` + "`" + `leapmux guide memory` + "`" + ` has all rules.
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
	tail := "\n" + guideText + closeTag
	lists := []entryList{{heading: "# Entries\n", entries: view.Entries}}
	room := max(contracts.MemoryLimitsStartTextMaxBytes-len(head)-len(tail)-reserved, contracts.MemoryLimitsStartEntriesMinBytes)
	return head + listText(lists, room, "\n", "# More entries\nThese did not fit. Read one with: leapmux memory get <id>\n", AgentEntry.text) + tail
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
		if RepositoryRoleName(in.Level.ID) != "" {
			return fmt.Sprintf("the role %q from .leapmux/conf/roles.yaml", inline(in.RoleName))
		}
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

// reservedForTitles is the part of the room that the titles of the entries that do not fit get: a half. An
// agent can only look for an entry whose title it sees.
const reservedForTitles = 2

// listText writes the entries of each list into at most room bytes, each one as write returns it. An entry
// that does not fit stands with its title below moreHeading, and the last line counts the ones whose title
// does not fit either. before stands before each part.
func listText(lists []entryList, room int, before, moreHeading string, write func(AgentEntry) string) string {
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
			text, reserved := write(e), 0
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
	rest := 0
	for _, line := range lines {
		rest += len(line)
	}
	for i, line := range lines {
		last := count(len(lines) - i)
		if out.Len()+rest > room && out.Len()+len(line)+len(last) > room {
			out.WriteString(last)
			return
		}
		out.WriteString(line)
		rest -= len(line)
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
	level += ", " + e.StatedAt.UTC().Format(time.DateOnly)
	if e.From != "" {
		level += ", " + e.From
	}
	return fmt.Sprintf("- [%s] %s: %s\n", e.ShortID, level, inline(e.Title))
}

// text is what a session reads of an entry: all of it, or the short form of a long one.
func (e AgentEntry) text() string {
	if len(e.Text) > contracts.MemoryLimitsEntryInlineMaxBytes {
		return e.shortText()
	}
	return e.fullText()
}

func (e AgentEntry) fullText() string { return e.titleLine() + indented(e.Text) }

// shortText has the first sentence of an entry, and the command that reads the rest.
func (e AgentEntry) shortText() string {
	_, sentence := e.summary()
	return e.titleLine() + indented(fmt.Sprintf("%s [… leapmux memory get %s]", sentence, e.ShortID))
}

// summary returns the title and the first sentence of an entry, each one in one line.
func (e AgentEntry) summary() (title, sentence string) {
	return inline(e.Title), firstSentence(plainLines(e.Text))
}

// sentenceEnd finds the end of a sentence. The marks of Chinese and Japanese need no white space after them.
var sentenceEnd = regexp.MustCompile(`[.!?](?:\s|$)|[。！？]`)

// firstSentence returns the first sentence of the first line that says something. It ends inside the line,
// and it is short enough to stand there for the whole text.
func firstSentence(text string) string {
	says := func(line string) bool {
		return strings.ContainsFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
	}
	first := ""
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); says(line) {
			first = strings.TrimSpace(strings.TrimLeft(line, "#"))
			break
		}
		first = cmp.Or(first, line)
	}
	for _, end := range sentenceEnd.FindAllStringIndex(first, -1) {
		// "1." at the start of a list is no sentence.
		if sentence := first[:end[1]]; strings.ContainsFunc(sentence, unicode.IsLetter) {
			first = strings.TrimSpace(sentence)
			break
		}
	}
	if len(first) <= contracts.MemoryLimitsEntrySummaryMaxBytes {
		return first
	}
	first = first[:contracts.MemoryLimitsEntrySummaryMaxBytes+1]
	if space := strings.LastIndexFunc(first, unicode.IsSpace); space > 0 {
		return strings.TrimSpace(first[:space])
	}
	first = first[:contracts.MemoryLimitsEntrySummaryMaxBytes]
	for !utf8.ValidString(first) { // A cut inside a character. The text itself is valid.
		first = first[:len(first)-1]
	}
	return first
}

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
// longer holds gets. The instructions stand complete, and they can fill the block.
const blockShareBytes = contracts.MemoryLimitsUpdateBlockMaxBytes / 4

const offText = "The shared memory is off now. Do not use leapmux memory. What you read before can be out of date.\n"

// Block returns the text before the next input of a session: what the view has and the session
// does not know. It is empty when nothing differs.
func Block(known SessionKnowledge, view AgentView) Text {
	gone := known.gone(view)
	fresh := known.General == GeneralUnknown && len(known.Objects) == 0
	if whole := view.Enabled && known.General <= GeneralUnsure; whole || fresh {
		// The session can have read some objects without the general part, such as an earlier role.
		rest := ""
		if len(gone.lines) > 0 {
			head, tail := "\n\n"+openTag+changedText, closeTag
			free := contracts.MemoryLimitsStartTextMaxBytes - len(startText(view, 0)) - len(head) - len(tail)
			rest = head + gone.text(free) + tail
		}
		return Text{
			Text:    strings.TrimPrefix(startText(view, len(rest))+rest, "\n\n"),
			Objects: append(view.objects(), gone.objects...),
		}
	}

	var (
		body          string
		news, changes []AgentEntry
		out           Text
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
	tail := instructions.String()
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
		return listText(lists, room, "", "These did not fit. Read one with: leapmux memory get <id>\n", AgentEntry.text)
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
		repoRole := RepositoryRoleName(id)
		instructionsOf, _ := LevelOf(was.GetMemoryInstructions().GetLevel())
		entryOf, _ := LevelOf(was.GetMemoryEntry().GetLevel())
		switch {
		case !view.Enabled && was.GetMemoryRole() == nil && repoRole == "":
			continue // Only a role holds while the memory is off, and the text says so.
		case view.RepositoriesUnknown && (instructionsOf.Kind == LevelRepository || entryOf.Kind == LevelRepository):
			continue // It can still hold.
		}
		out.objects = append(out.objects, ObjectVersion{ID: id})
		if slices.ContainsFunc(view.Instructions, func(in AgentInstructions) bool { return in.Level == instructionsOf }) {
			out.shortened[instructionsOf] = true
			continue
		}
		var name string
		if repoRole != "" {
			name = AgentInstructions{Level: Level{Kind: LevelRole, ID: id}, RoleName: repoRole}.name()
		} else {
			name = nameOf(object.Was)
			if name == "" || object.Was.Entry() != nil {
				// Another entry can have the same title, and it can still hold.
				name = strings.TrimSpace("[" + id[:min(minShortID, len(id))] + "] " + name)
			}
		}
		out.lines = append(out.lines, "- "+name+"\n")
	}
	// "I" of "Instructions" comes before the "[" of an entry.
	slices.Sort(out.lines)
	out.lines = slices.Compact(out.lines)
	return out
}
