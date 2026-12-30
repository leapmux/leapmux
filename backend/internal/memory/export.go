package memory

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// exportVersion is the form of the file. ParseExport refuses a higher one.
const exportVersion = 1

const exportHeader = "<!-- leapmux-memory-export "

// ErrNoExport: the content is no file of Export, or a newer version of LeapMux wrote it.
var ErrNoExport = errors.New("This is no file of leapmux memory export, or a newer version of LeapMux wrote it.") //nolint:staticcheck // The user reads this sentence.

// exportComment is what a file holds of an object besides the parts that a person reads.
type exportComment struct {
	ID string `json:"id,omitempty"`
	// TextSum proves that nobody edited the title and the text of an entry in the file.
	TextSum      string          `json:"textSum,omitempty"`
	Entry        json.RawMessage `json:"entry,omitempty"`
	Instructions json.RawMessage `json:"instructions,omitempty"`
	Role         json.RawMessage `json:"role,omitempty"`
	Group        json.RawMessage `json:"repositoryGroup,omitempty"`
}

// Export writes the memory as a Markdown file that a person can read and edit, and that
// ParseExport reads. Without levels, it writes everything: the entries and the instructions of
// each level, the roles, and the linked repositories. It leaves out earlier versions, deleted
// entries, questions, and the settings.
func Export(m *Model, levels []Level) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s%d -->\n# LeapMux memory, %s\n", exportHeader, exportVersion, m.opts.Now.Format("2006-01-02"))
	for _, section := range m.exportSections(levels) {
		out.WriteString("\n## " + section.heading + "\n")
		if in := m.InstructionsOf(section.level); in.Text != "" {
			out.WriteString("\n### Instructions\n" + commentLine(exportComment{Instructions: compactJSON(&leapmuxv1.MemoryInstructions{Level: section.level.Proto()})}) + textBlock(in.Text))
		}
		for _, v := range section.entries {
			rest := proto.CloneOf(v.Entry())
			rest.Title, rest.Text = "", ""
			out.WriteString("\n### " + v.Entry().GetTitle() + "\n" + commentLine(exportComment{ID: v.ID(), TextSum: textSum(v.Entry()), Entry: compactJSON(rest)}) + textBlock(v.Entry().GetText()))
		}
	}
	heading := "\n## Roles\n"
	for _, v := range sortedBy(m.roles, func(v Version) string { return v.Object.GetMemoryRole().GetName() }) {
		if len(levels) > 0 && !slices.Contains(levels, Level{Kind: LevelRole, ID: v.ID()}) {
			continue
		}
		rest := proto.CloneOf(v.Object.GetMemoryRole())
		rest.Name, rest.Instructions = "", ""
		out.WriteString(heading + "\n### " + v.Object.GetMemoryRole().GetName() + "\n" + commentLine(exportComment{ID: v.ID(), Role: compactJSON(rest)}) + textBlock(v.Object.GetMemoryRole().GetInstructions()))
		heading = ""
	}
	if len(levels) > 0 {
		return out.String()
	}
	heading = "\n## Linked repositories\n"
	for _, v := range m.groups {
		out.WriteString(heading + "\n### " + strings.Join(groupKeys(v), ", ") + "\n" + commentLine(exportComment{ID: v.ID(), Group: compactJSON(v.Object.GetMemoryRepositoryGroup())}))
		heading = ""
	}
	return out.String()
}

// textSum returns a short sum of the title and the text of an entry, as the account stores them. So the line ends
// of Windows in a file give the same sum.
func textSum(entry *leapmuxv1.MemoryEntry) string {
	entry = cleanEntry(entry)
	sum := sha256.Sum256([]byte(entry.GetTitle() + "\n" + entry.GetText()))
	return hex.EncodeToString(sum[:6])
}

type exportSection struct {
	level   Level
	heading string
	entries []Version
}

// exportSections returns the levels that hold something, in the order of the memory view.
func (m *Model) exportSections(levels []Level) []exportSection {
	byLevel := map[Level]*exportSection{}
	section := func(level Level) *exportSection {
		if _, ok := byLevel[level]; !ok {
			byLevel[level] = &exportSection{level: level, heading: m.exportHeading(level)}
		}
		return byLevel[level]
	}
	for _, v := range m.entries {
		if level, ok := LevelOf(v.Entry().GetLevel()); ok {
			s := section(level)
			s.entries = append(s.entries, v)
		}
	}
	for _, v := range m.instructions {
		if level, ok := LevelOf(v.Object.GetMemoryInstructions().GetLevel()); ok {
			section(level)
		}
	}
	var sections []exportSection
	for level, s := range byLevel {
		if len(levels) > 0 && !slices.Contains(levels, level) {
			continue
		}
		slices.SortFunc(s.entries, func(a, b Version) int {
			return cmp.Or(b.ChangedAt.Compare(a.ChangedAt), cmp.Compare(a.ID(), b.ID()))
		})
		sections = append(sections, *s)
	}
	// The memory view shows the workspaces before the roles.
	order := map[LevelKind]int{LevelUser: 0, LevelRepository: 1, LevelWorkspace: 2, LevelRole: 3}
	slices.SortFunc(sections, func(a, b exportSection) int {
		return cmp.Or(cmp.Compare(order[a.level.Kind], order[b.level.Kind]), cmp.Compare(a.heading, b.heading), cmp.Compare(a.level.ID, b.level.ID))
	})
	return sections
}

func (m *Model) exportHeading(level Level) string {
	name := ""
	switch level.Kind {
	case LevelUser:
		return "You"
	case LevelRepository:
	case LevelWorkspace:
		if m.opts.WorkspaceTitle != nil {
			name = m.opts.WorkspaceTitle(level.ID)
		}
	case LevelRole:
		if v, ok := m.role(level.ID); ok {
			name = v.Object.GetMemoryRole().GetName()
		}
	}
	return inline(cmp.Or(name, level.ID))
}

func sortedBy(versions []Version, name func(Version) string) []Version {
	return slices.SortedFunc(slices.Values(versions), func(a, b Version) int {
		return cmp.Or(cmp.Compare(name(a), name(b)), cmp.Compare(a.ID(), b.ID()))
	})
}

// compactJSON returns a message in the JSON form of Protocol Buffers, without a line break and
// always in the same bytes.
func compactJSON(message proto.Message) json.RawMessage {
	raw, err := protojson.Marshal(message)
	if err != nil {
		// Every string of a stored message is valid UTF-8, because the message came as one.
		return nil
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil
	}
	return out.Bytes()
}

// commentLine hides an object from a person who reads the file.
func commentLine(comment exportComment) string {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(comment) // It has only strings and valid JSON.
	text := strings.TrimSuffix(out.String(), "\n")
	// Nothing inside the JSON ends the comment.
	text = strings.NewReplacer("-->", `--\u003e`, "--!>", `--!\u003e`).Replace(text)
	return "<!-- " + text + " -->\n"
}

var backtickRow = regexp.MustCompile("`+")

// textBlock writes a text that nothing inside it can end.
func textBlock(text string) string {
	longest := 2
	for _, row := range backtickRow.FindAllString(text, -1) {
		longest = max(longest, len(row))
	}
	fence := strings.Repeat("`", longest+1)
	return fence + "text\n" + text + "\n" + fence + "\n"
}

// ExportItem is one object of a file. Exactly one of the four objects is set, or Problem.
type ExportItem struct {
	// Heading identifies the item for a person.
	Heading string
	// Section is the heading of its level, such as the title of its workspace.
	Section string
	// Problem says why nobody can use this one item.
	Problem string
	// ID is empty for an item that somebody added by hand.
	ID string
	// EditedByHand: somebody changed the title or the text of the entry in the file.
	EditedByHand bool
	Entry        *leapmuxv1.MemoryEntry
	Instructions *leapmuxv1.MemoryInstructions
	Role         *leapmuxv1.MemoryRole
	Group        *leapmuxv1.MemoryRepositoryGroup
}

// ParseExport reads a file of Export, also after an edit by hand: the title and the text come
// from the heading and the block, and not from the comment. The only error is ErrNoExport.
func ParseExport(content string) ([]ExportItem, error) {
	lines := strings.Split(strings.TrimPrefix(content, "\ufeff"), "\n")
	version, ok := strings.CutPrefix(strings.TrimSpace(lines[0]), strings.TrimSpace(exportHeader)+" ")
	number, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(version, "-->")))
	if !ok || err != nil || number < 1 || number > exportVersion {
		return nil, ErrNoExport
	}
	var (
		items []ExportItem
		// The level of a section, for an entry that somebody added without a comment.
		level   *leapmuxv1.MemoryLevel
		section string
		used    = map[string]bool{}
	)
	for i := 1; i < len(lines); {
		line := strings.TrimRight(lines[i], "\r")
		i++
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			level, section = nil, strings.TrimSpace(heading)
			if section == "You" {
				level = Level{Kind: LevelUser}.Proto()
			}
			continue
		}
		heading, ok := strings.CutPrefix(line, "### ")
		if !ok {
			continue
		}
		item := ExportItem{Heading: strings.TrimSpace(heading)}
		i = item.read(lines, i, level)
		switch {
		case item.Problem != "":
		case item.ID != "" && checkObjectID(item.ID) != nil:
			item = ExportItem{Heading: item.Heading, Problem: "Its ID is not valid."}
		case item.ID != "" && used[item.ID]:
			item = ExportItem{Heading: item.Heading, Problem: "Its ID occurs twice in the file."}
		}
		if item.ID != "" {
			used[item.ID] = true
		}
		if item.Entry.GetLevel() != nil {
			level = item.Entry.GetLevel()
		} else if item.Instructions.GetLevel() != nil {
			level = item.Instructions.GetLevel()
		}
		item.Section = section
		items = append(items, item)
	}
	return items, nil
}

// read reads the comment and the block of an item, and returns the line after it.
func (item *ExportItem) read(lines []string, i int, level *leapmuxv1.MemoryLevel) int {
	skipEmpty := func() {
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
	}
	skipEmpty()
	var comment exportComment
	hasComment := i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "<!--")
	if hasComment {
		text := strings.TrimSpace(lines[i])
		i++
		if json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(text, "<!--"), "-->")), &comment) != nil || !item.decode(comment) {
			item.Problem = "Its comment is damaged."
		}
		skipEmpty()
	}
	if item.Group != nil {
		return i
	}
	text, next, ok := readBlock(lines, i)
	switch {
	case item.Problem != "":
	case !ok:
		*item = ExportItem{Heading: item.Heading, Problem: "It has no text, or the end of its text is missing."}
	case !hasComment:
		item.Entry = &leapmuxv1.MemoryEntry{Title: item.Heading, Text: text, Level: proto.CloneOf(level)}
	case item.Entry != nil && !validOrigin(item.Entry.GetOrigin()):
		*item = ExportItem{Heading: item.Heading, Problem: "The branch or the commit in its comment is not valid."}
	case item.Entry != nil:
		item.Entry.Title, item.Entry.Text = item.Heading, text
		item.EditedByHand = comment.TextSum != "" && comment.TextSum != textSum(item.Entry)
	case item.Instructions != nil:
		item.Instructions.Text = text
	case item.Role != nil:
		item.Role.Name, item.Role.Instructions = item.Heading, text
	}
	return next
}

// decode reads the object of a comment. It is false unless the comment has exactly one.
func (item *ExportItem) decode(comment exportComment) bool {
	item.ID = comment.ID
	found, valid := 0, true
	read := func(raw json.RawMessage, message proto.Message) bool {
		if raw == nil {
			return false
		}
		found++
		valid = valid && protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(raw, message) == nil
		return true
	}
	entry, instructions, role, group := &leapmuxv1.MemoryEntry{}, &leapmuxv1.MemoryInstructions{}, &leapmuxv1.MemoryRole{}, &leapmuxv1.MemoryRepositoryGroup{}
	if read(comment.Entry, entry) {
		item.Entry = entry
	}
	if read(comment.Instructions, instructions) {
		item.Instructions = instructions
	}
	if read(comment.Role, role) {
		item.Role = role
	}
	if read(comment.Group, group) {
		item.Group = group
	}
	if found == 1 && valid {
		return true
	}
	*item = ExportItem{Heading: item.Heading}
	return false
}

// readBlock reads the text of a block that starts at a line. Without an end, the next line is
// the one after the start, so the items after a damaged one stay usable.
func readBlock(lines []string, i int) (text string, next int, ok bool) {
	if i >= len(lines) {
		return "", i, false
	}
	start := strings.TrimSpace(lines[i])
	fence := backtickRow.FindString(start)
	if len(fence) < 3 || !strings.HasPrefix(start, fence) {
		return "", i, false
	}
	for end := i + 1; end < len(lines); end++ {
		if strings.TrimRight(lines[end], "\r ") == fence {
			return strings.Join(lines[i+1:end], "\n"), end + 1, true
		}
	}
	return "", i + 1, false
}
