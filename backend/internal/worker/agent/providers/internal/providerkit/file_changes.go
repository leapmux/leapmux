package providerkit

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The files that a call asks to change.
//
// The user approves a change of a file only after a look at it, so a permission prompt says which files its call
// changes, and how (leapmuxv1.RequestedFileChanges). Each provider knows its own tools. Nearly all of them send the
// path with a pair of texts, the path with a whole text, or a patch, under a few common names. The readers below know
// these names.

// The names of the arguments, in the order of preference.
var (
	filePathArguments        = []string{"file_path", "filePath", "notebook_path", "path", "fileName", "directory"}
	sourcePathArguments      = []string{"source_path", "sourcePath", "old_path", "oldPath"}
	destinationPathArguments = []string{"destination_path", "destinationPath", "new_path", "newPath"}
	oldTextArguments         = []string{"old_string", "oldString", "old_text", "oldText", "old_str", "search", "find"}
	newTextArguments         = []string{"new_string", "newString", "new_text", "newText", "new_str", "replace"}
	wholeTextArguments       = []string{"content", "file_text"}
	partTextArguments        = []string{"new_source"}
	patchArguments           = []string{"patch", "patchText", "input"}
	everywhereArguments      = []string{"replace_all", "replaceAll"}
)

// patchHeader starts a patch that states its files itself.
const patchHeader = "*** Begin Patch"

// privateFolder matches a path below one of the three folders of macOS that have a second name below /private. Every
// other folder below /private is a folder of its own, on Linux also.
var privateFolder = regexp.MustCompile(`^/(?:tmp|var|etc)(?:/|$)`)

// patchedFile matches a file that such a patch states.
var patchedFile = regexp.MustCompile(`(?m)^\*\*\* (?:(?:Add|Update|Delete) File|Move to): (.+?)\s*$`)

// FileTools are the tools of one agent that work with files.
type FileTools struct {
	// Reads are the tools that read files or look for them, and that change none.
	Reads []string
	// Changes are the tools that change files.
	Changes []string
}

// ChangesOf returns what a call asks to change, or nil for a call that changes no file.
//
// A tool that t does not have, but that takes a path or a patch, counts as a change. The change of a path has no
// operation: nobody knows what such a tool does with the file. The tools of MCP servers are examples.
func (t FileTools) ChangesOf(tool string, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	switch {
	case slices.Contains(t.Reads, tool):
		return nil
	case slices.Contains(t.Changes, tool):
		return FileChangesOfArguments(arguments)
	default:
		return FileChangesOfUnknownTool(arguments)
	}
}

// FileChangesOfUnknownTool returns the file of a call whose tool nobody knows, or nil for a call without a path. A path
// can stand anywhere in the arguments, such as in the arguments of another tool. A patch that states its files itself
// also counts.
func FileChangesOfUnknownTool(arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	arguments = json.RawMessage(ArgumentsJSON(arguments))
	call := newFileCall(arguments)
	path, stated := call.takePath()
	if !stated {
		path = findPath(arguments)
	}
	if path == "" {
		if patch := call.takePatch(); patch != "" {
			requested := call.changes()
			requested.Patch = patch
			return requested
		}
		path = findPossiblePath(arguments)
	}
	if path == "" {
		return nil
	}
	return call.changes(&leapmuxv1.RequestedFileChange{Path: path})
}

// FileChangesAt returns the changes of a permission that states the one path that it is about. The arguments of its call
// have the texts. When they are about another file, or about none that this reader finds, every argument stays visible.
// The result always has the path of the permission, because the permission is what the user approves.
func FileChangesAt(file string, requested *leapmuxv1.RequestedFileChanges, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	isElsewhere := func(change *leapmuxv1.RequestedFileChange) bool { return !isOneFile(file, change.GetPath()) }
	if len(requested.GetChanges()) > 0 && !slices.ContainsFunc(requested.GetChanges(), isElsewhere) {
		for _, change := range requested.GetChanges() {
			change.Path = file
		}
		return requested
	}
	return newRawFileCall(arguments).changes(&leapmuxv1.RequestedFileChange{Path: file})
}

// IsSameFile reports whether an argument means the file at the complete path. An argument can be relative to a folder
// that nobody knows here, so its end must match. macOS has a second name for its temporary folder (privateFolder).
func IsSameFile(file, argument string) bool {
	file, argument = strings.ReplaceAll(file, `\`, "/"), strings.ReplaceAll(argument, `\`, "/")
	if file == argument || privateFolder.MatchString(argument) && file == "/private"+argument {
		return true
	}
	if argument == "" || strings.HasPrefix(argument, "/") {
		return false
	}
	argument = path.Clean(argument)
	for strings.HasPrefix(argument, "../") {
		argument = strings.TrimPrefix(argument, "../")
	}
	return argument != ".." && argument != "." && strings.HasSuffix(file, "/"+argument)
}

// isOneFile is IsSameFile for two paths when nobody knows which one is complete.
func isOneFile(one, other string) bool {
	return IsSameFile(one, other) || IsSameFile(other, one)
}

// ShowsFile reports whether requested has a change of the file.
func ShowsFile(requested *leapmuxv1.RequestedFileChanges, file string) bool {
	for _, change := range requested.GetChanges() {
		if isOneFile(file, change.GetPath()) || isOneFile(file, change.GetPreviousPath()) {
			return true
		}
	}
	for _, match := range patchedFile.FindAllStringSubmatch(requested.GetPatch(), -1) {
		if isOneFile(file, match[1]) {
			return true
		}
	}
	return false
}

// FileChangesWithFiles adds a change without an operation for each file that the program states outside of the arguments,
// such as the place of a call, and that requested does not show. requested is nil for arguments without a file.
// When a stated absolute path matches a relative path already in requested, the change's path is upgraded to the full path.
func FileChangesWithFiles(requested *leapmuxv1.RequestedFileChanges, files []string, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	var missing []string
	for _, file := range files {
		if file == "" || slices.Contains(missing, file) {
			continue
		}
		if ShowsFile(requested, file) {
			upgradeRelativePaths(requested, file)
			continue
		}
		missing = append(missing, file)
	}
	if len(missing) == 0 {
		return requested
	}
	if requested == nil {
		requested = newRawFileCall(arguments).changes()
	}
	if requested.GetPatch() != "" {
		// The changes are empty beside a patch.
		AddOtherArgument(requested, "files", JSONText(missing))
		return requested
	}
	stated := make([]*leapmuxv1.RequestedFileChange, 0, len(missing))
	for _, file := range missing {
		stated = append(stated, &leapmuxv1.RequestedFileChange{Path: file})
	}
	// What the program states stands first.
	requested.Changes = slices.Concat(stated, requested.GetChanges())
	return requested
}

// upgradeRelativePaths replaces a relative change path with file when file is absolute and identifies the same file.
func upgradeRelativePaths(requested *leapmuxv1.RequestedFileChanges, file string) {
	if !strings.HasPrefix(strings.ReplaceAll(file, `\`, "/"), "/") {
		return
	}
	for _, change := range requested.GetChanges() {
		if p := change.GetPath(); p != "" && !strings.HasPrefix(strings.ReplaceAll(p, `\`, "/"), "/") && IsSameFile(file, p) {
			change.Path = file
		}
		if p := change.GetPreviousPath(); p != "" && !strings.HasPrefix(strings.ReplaceAll(p, `\`, "/"), "/") && IsSameFile(file, p) {
			change.PreviousPath = file
		}
	}
}

// FileChangesWithDifferences puts the differences that the program made itself in place of the changes that the
// arguments state. They have the text of the file. When the arguments state anything else, such as another file, another
// text, or one more change, every argument stays visible. requested is nil for arguments without a file.
func FileChangesWithDifferences(requested *leapmuxv1.RequestedFileChanges, differences []*leapmuxv1.RequestedFileChange, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	if requested == nil || !AgreesWithDifferences(requested.GetChanges(), differences) {
		return newRawFileCall(arguments).changes(differences...)
	}
	// The difference of a replacement shows one place, also when the arguments say that it holds for each one.
	everywhere := slices.ContainsFunc(requested.GetChanges(), func(change *leapmuxv1.RequestedFileChange) bool { return change.GetReplacement().GetEverywhere() })
	for _, difference := range differences {
		if replacement := difference.GetReplacement(); replacement != nil {
			replacement.Everywhere = everywhere
		}
	}
	requested.Changes = differences
	return requested
}

// AgreesWithDifferences reports whether the differences of a program show each change that another statement about the
// same call has, such as its arguments. One difference can show several changes of its file.
func AgreesWithDifferences(stated, differences []*leapmuxv1.RequestedFileChange) bool {
	for _, difference := range differences {
		stated = changesOutside(difference, stated)
	}
	return len(stated) == 0
}

// changesOutside returns the changes that difference does not show. The changes that it shows lead from its old text to
// its new one, one after the other. A difference without these two texts shows one change of its file.
func changesOutside(difference *leapmuxv1.RequestedFileChange, stated []*leapmuxv1.RequestedFileChange) []*leapmuxv1.RequestedFileChange {
	text, after, hasTexts := textsOf(difference)
	isStarted := false
	var outside []*leapmuxv1.RequestedFileChange
	for i, change := range stated {
		if isStarted && (!hasTexts || text == after) {
			outside = append(outside, stated[i:]...)
			break
		}
		next, isInside := after, isOneFile(difference.GetPath(), change.GetPath())
		if hasTexts && isInside {
			next, isInside = textAfter(change, text, after)
		} else if difference.GetText() == nil && change.GetText() != nil {
			isInside = false
		}
		if isInside {
			text, isStarted = next, true
		} else {
			outside = append(outside, change)
		}
	}
	if hasTexts && text != after {
		return stated
	}
	return outside
}

// textsOf returns the text of a difference before and after it. A difference with hunks, or without a text, has none.
func textsOf(difference *leapmuxv1.RequestedFileChange) (before, after string, hasTexts bool) {
	switch text := difference.GetText().(type) {
	case *leapmuxv1.RequestedFileChange_Replacement:
		return text.Replacement.GetBefore(), text.Replacement.GetAfter(), true
	case *leapmuxv1.RequestedFileChange_Whole:
		if difference.GetOperation() == leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_DELETE {
			return text.Whole, "", true
		}
		return "", text.Whole, true
	default:
		return "", "", false
	}
}

// textAfter returns text with one change of the arguments. It returns false for a change that does not lead to after.
func textAfter(change *leapmuxv1.RequestedFileChange, text, after string) (string, bool) {
	switch stated := change.GetText().(type) {
	case nil:
		// The other arguments have everything that the call says about this change.
		return after, true
	case *leapmuxv1.RequestedFileChange_Whole:
		return stated.Whole, stated.Whole == after
	case *leapmuxv1.RequestedFileChange_Part:
		return after, strings.Contains(after, stated.Part)
	case *leapmuxv1.RequestedFileChange_Replacement:
		places := 1
		if stated.Replacement.GetEverywhere() {
			places = -1
		}
		return strings.Replace(text, stated.Replacement.GetBefore(), stated.Replacement.GetAfter(), places), strings.Contains(text, stated.Replacement.GetBefore())
	default:
		return text, false
	}
}

// ListedChanges reads a list with one change in each element. read takes everything that its change shows out of the
// element. isComplete is false when an element says more than that. The list must then stay visible as it is.
func ListedChanges(list json.RawMessage, read func(element *OrderedObject) *leapmuxv1.RequestedFileChange) (changes []*leapmuxv1.RequestedFileChange, isComplete bool) {
	elements, isList := RawArray(list)
	isComplete = isList || !StatesValue(list)
	for _, raw := range elements {
		if _, isObject := RawObject(raw); !isObject {
			isComplete = false
			continue
		}
		element := ReadOrderedObject(raw)
		changes = append(changes, read(element))
		element.DeleteEmpty()
		isComplete = isComplete && len(element.Keys()) == 0
	}
	return changes, isComplete
}

// AddOtherArgument makes one more statement visible beside the changes. It never replaces an argument (SetBeside).
func AddOtherArgument(requested *leapmuxv1.RequestedFileChanges, name string, value json.RawMessage) {
	others := &OrderedObject{}
	if text := json.RawMessage(requested.GetOtherArgumentsJson()); len(text) > 0 {
		others.AddArguments(text)
	}
	others.SetBeside(name, value)
	requested.OtherArgumentsJson = others.Text()
}

// FileChangesOfArguments returns what the arguments of a tool that changes files ask for. The result has no change when
// the arguments state no file.
func FileChangesOfArguments(arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	// A tool that takes only a patch can get it without a name.
	if patch, ok := RawString(arguments); ok && strings.HasPrefix(patch, patchHeader) {
		return &leapmuxv1.RequestedFileChanges{Patch: patch}
	}
	call := newFileCall(arguments)
	path, stated := call.takePath()
	if !stated {
		if patch, ok := call.takeText(patchArguments); ok {
			requested := call.changes()
			requested.Patch = patch
			return requested
		}
		return call.changes()
	}
	if changes := call.takeListedReplacements(path); len(changes) > 0 {
		return call.changes(changes...)
	}
	change := &leapmuxv1.RequestedFileChange{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT}
	if replacement := call.takeReplacement(); replacement != nil {
		change.Text = &leapmuxv1.RequestedFileChange_Replacement{Replacement: replacement}
	} else if text, ok := call.takeString(wholeTextArguments); ok {
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_WRITE
		change.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: text}
	} else if text, ok := call.takeText(partTextArguments); ok {
		change.Text = &leapmuxv1.RequestedFileChange_Part{Part: text}
	}
	return call.changes(change)
}

// FileDeletionOfArguments returns the deletion that the arguments of a call ask for.
func FileDeletionOfArguments(arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	call := newFileCall(arguments)
	path, stated := call.takePath()
	if !stated {
		return call.changes()
	}
	return call.changes(&leapmuxv1.RequestedFileChange{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_DELETE})
}

// FileMoveOfArguments returns the move that the arguments of a call ask for. A call with only one of the two paths
// states no move that a user could judge, so its change has no operation.
func FileMoveOfArguments(arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	call := newFileCall(arguments)
	from, hasFrom := call.takeText(sourcePathArguments)
	to, hasTo := call.takeText(destinationPathArguments)
	if hasFrom && hasTo {
		return call.changes(&leapmuxv1.RequestedFileChange{Path: to, PreviousPath: from, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_MOVE})
	}
	if requested := FileChangesOfUnknownTool(arguments); requested != nil {
		return requested
	}
	return newFileCall(arguments).changes()
}

// fileCall holds the arguments of a call that no change shows yet.
type fileCall struct {
	arguments *OrderedObject
	// raw is what the call has in place of an object of arguments. No change can show it.
	raw json.RawMessage
}

func newFileCall(arguments json.RawMessage) *fileCall {
	if _, isObject := RawObject(arguments); !isObject {
		return newRawFileCall(arguments)
	}
	return &fileCall{arguments: ReadOrderedObject(arguments)}
}

// newRawFileCall holds the arguments as they are, so all of them stay visible.
func newRawFileCall(arguments json.RawMessage) *fileCall {
	return &fileCall{arguments: &OrderedObject{}, raw: arguments}
}

// changes returns the changes with every argument that they do not show.
func (c *fileCall) changes(changes ...*leapmuxv1.RequestedFileChange) *leapmuxv1.RequestedFileChanges {
	requested := &leapmuxv1.RequestedFileChanges{Changes: changes, OtherArgumentsJson: c.arguments.Text()}
	if StatesValue(c.raw) {
		requested.OtherArgumentsJson = ArgumentsJSON(c.raw)
	}
	return requested
}

// PermissionCall states what a permission request leaves to the row of its call, or nil when it leaves nothing.
func PermissionCall(command, inputJSON string, isIncomplete bool) *leapmuxv1.PermissionCall {
	if command == "" && inputJSON == "" && !isIncomplete {
		return nil
	}
	return &leapmuxv1.PermissionCall{Command: command, InputJson: inputJSON, Incomplete: isIncomplete}
}

// ArgumentsJSON is raw as JSON text, or "" for none. Arguments that are no JSON become a string, so a client can still
// show them.
func ArgumentsJSON(raw json.RawMessage) string {
	if len(raw) == 0 || json.Valid(raw) {
		return string(raw)
	}
	return string(JSONText(string(raw)))
}

// takeString removes the first argument of names that is a string, and returns it.
func (c *fileCall) takeString(names []string) (string, bool) {
	for _, name := range names {
		if text, ok := c.arguments.TakeString(name); ok {
			return text, true
		}
	}
	return "", false
}

// takeText is takeString for an argument that says nothing when it is empty.
func (c *fileCall) takeText(names []string) (string, bool) {
	for _, name := range names {
		if text, ok := RawString(c.arguments.Get(name)); ok && text != "" {
			c.arguments.Delete(name)
			return text, true
		}
	}
	return "", false
}

func (c *fileCall) takePath() (string, bool) {
	return c.takeText(filePathArguments)
}

// takePatch removes the first argument that is a patch with its own files, and returns it. A patch that is not an
// argument of its own stays among the arguments also.
func (c *fileCall) takePatch() string {
	if text, _ := RawString(c.raw); isPatch(text) {
		c.raw = nil
		return text
	}
	for _, name := range c.arguments.Keys() {
		if text, _ := RawString(c.arguments.Get(name)); isPatch(text) {
			c.arguments.Delete(name)
			return text
		}
	}
	return findText("", "", c.arguments.Encode(), func(_, _, text string) bool { return isPatch(text) })
}

var unifiedDiffHeader = regexp.MustCompile(`(?m)^--- \S+.*\n\+\+\+ \S+`)

func isPatch(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, patchHeader) || unifiedDiffHeader.MatchString(trimmed)
}

// takeReplacement removes the pair of texts. A call with only one of them states no replacement, so its text stays
// among the other arguments.
func (c *fileCall) takeReplacement() *leapmuxv1.TextReplacement {
	hasText := func(names []string) bool {
		return slices.ContainsFunc(names, func(name string) bool {
			_, isText := RawString(c.arguments.Get(name))
			return isText
		})
	}
	if !hasText(oldTextArguments) || !hasText(newTextArguments) {
		return nil
	}
	before, _ := c.takeString(oldTextArguments)
	after, _ := c.takeString(newTextArguments)
	return &leapmuxv1.TextReplacement{Before: before, After: after, Everywhere: c.takeEverywhere()}
}

// takeEverywhere removes the argument that extends a replacement to each place with the old text.
func (c *fileCall) takeEverywhere() bool {
	for _, name := range everywhereArguments {
		if everywhere := RawOptionalBool(c.arguments.Get(name)); everywhere != nil {
			c.arguments.Delete(name)
			return *everywhere
		}
	}
	return false
}

// takeListedReplacements removes the list of replacements, and returns one change for each. A list with an element that
// states anything else stays among the other arguments.
func (c *fileCall) takeListedReplacements(path string) []*leapmuxv1.RequestedFileChange {
	elements, _ := RawArray(c.arguments.Get("edits"))
	changes := make([]*leapmuxv1.RequestedFileChange, 0, len(elements))
	for _, element := range elements {
		edit := newFileCall(element)
		replacement := edit.takeReplacement()
		if replacement == nil || edit.changes().GetOtherArgumentsJson() != "" {
			return nil
		}
		changes = append(changes, &leapmuxv1.RequestedFileChange{
			Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT,
			Text: &leapmuxv1.RequestedFileChange_Replacement{Replacement: replacement},
		})
	}
	if len(changes) > 0 {
		c.arguments.Delete("edits")
	}
	return changes
}
