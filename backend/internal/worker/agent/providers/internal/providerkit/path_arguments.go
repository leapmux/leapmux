package providerkit

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// The path of a file in the arguments of a tool that nobody knows.
//
// A wrong hit costs the user one click, because the prompt then has Review… in place of Allow. A miss costs the approval
// of a change that nobody looked at. So a text counts when it can be a path.

// The names that an argument with a path has, as plainArgumentName writes them. A name of possiblePathNames, or another
// one that ends with "path", also stands for other things, such as a branch, the order of a list, or a place in a page.
// So its value must look like a path, or like the name of a file.
var (
	pathNames = []string{
		"path", "paths", "file", "files", "filepath", "filepaths", "filename", "filenames", "relativepath", "absolutepath", "notebookpath",
		"targetfile", "targetpath", "sourcepath", "destinationpath", "oldpath", "newpath", "directory", "directorypath", "folderpath",
	}
	possiblePathNames = []string{"source", "destination", "src", "dst", "dest", "from", "to", "target", "output", "uri", "dir", "folder"}
	// A call with a name of both lists moves or copies something. A pull request has a source and a target.
	moveSourceNames      = []string{"source", "src"}
	moveDestinationNames = []string{"destination", "dst", "dest"}
	// pathWords are the words in the other names of files and folders, such as "output_file" and "save_dir".
	pathWords = []string{"file", "path", "dir", "folder"}
)

const (
	// xpathName is the name of a place in a web page. Such a text looks like a complete path.
	xpathName = "xpath"
	// keyName is the name that findText gives to the key of an object. No argument has it.
	keyName = "<key>"
)

var (
	// pathSyntax matches a complete path, one that says where it starts, and a relative one of a file with an extension.
	pathSyntax = regexp.MustCompile(`^(?:file://|~?[/\\]|\.{1,2}[/\\]|[A-Za-z]:[/\\]|[^\s:]+[/\\][^\s/\\]*\.[A-Za-z][A-Za-z0-9]*$)`)
	// startedPath matches a path that says where it starts, whatever its name is. A slash also starts a comment and a
	// command such as "/plan do this", so no space can stand in the first folder.
	startedPath = regexp.MustCompile(`^(?:(?i:file):[/\\]|/[^\s/*][^\s/]*(?:/|$)|~(?:[\w.-]*[/\\]|$)|\.{1,2}[/\\]|[A-Za-z]:[/\\]|\\\\[^\s\\]|\$\{?[A-Za-z_]\w*\}?[/\\]|%\w+%[/\\])`)
	// relativePath matches a text with a separator, and one with the extension of a file.
	relativePath = regexp.MustCompile(`[/\\]|(?:^|[^\s.])\.[A-Za-z][\w-]*$`)
	// fileName matches one word with the extension of a file, and a name such as ".env".
	fileName = regexp.MustCompile(`^(?:[^\s:/\\]+\.[A-Za-z][A-Za-z0-9]*|\.[A-Za-z][\w.-]*)$`)
	// mailAddress matches an address of mail. Its end looks like an extension.
	mailAddress = regexp.MustCompile(`^[^/\\]*@[^/\\]*$`)
	// jsonPath matches a place in a JSON document. Its last part looks like an extension.
	jsonPath = regexp.MustCompile(`^\$[.\[]`)
	// webAddress matches an address of the web, and a file that stands in the address itself.
	webAddress = regexp.MustCompile(`^(?i:https?|wss?|data):`)
)

// maxPathLength is the length in bytes of the longest path that Linux takes. macOS takes a shorter one.
const maxPathLength = 4096

// IsPossiblePath reports whether a text without a name can be a path: a complete one, or one with a separator or an
// extension.
func IsPossiblePath(text string) bool {
	return isPathText(text, startedPath) || isPathText(text, relativePath) && !jsonPath.MatchString(text)
}

// isPathText reports whether syntax matches a text that is one line, no web address, and not too long for a path.
func isPathText(text string, syntax *regexp.Regexp) bool {
	text = strings.TrimSpace(text)
	return len(text) <= maxPathLength && !strings.ContainsAny(text, "\r\n") && !webAddress.MatchString(text) && syntax.MatchString(text)
}

func hasPathWord(name string) bool {
	return name != xpathName && slices.ContainsFunc(pathWords, func(word string) bool { return strings.Contains(name, word) })
}

// hasName reports whether an object in the arguments has a member with one of the names.
func hasName(arguments json.RawMessage, names []string) bool {
	return findText("", "", arguments, func(_, name, key string) bool {
		return name == keyName && slices.Contains(names, plainArgumentName(key))
	}) != ""
}

// findPath returns the first text whose name stands for a path, or "" for none.
func findPath(arguments json.RawMessage) string {
	return findText("", "", arguments, func(_, name, text string) bool {
		isPossible := slices.Contains(possiblePathNames, name) || strings.HasSuffix(name, "path") && name != xpathName
		return text != "" && slices.Contains(pathNames, name) || isPossible && pathSyntax.MatchString(text)
	})
}

// findPossiblePath returns the first text that can be a path, or "" for none.
func findPossiblePath(arguments json.RawMessage) string {
	nested := ""
	isMove := hasName(arguments, moveSourceNames) && hasName(arguments, moveDestinationNames)
	path := findText("", "", arguments, func(parent, name, text string) bool {
		if name == xpathName {
			return false
		}
		// {"files": {"a.txt": "text"}}.
		isNamed := hasPathWord(name) || name == keyName && hasPathWord(parent)
		isMoved := isMove && (slices.Contains(moveSourceNames, name) || slices.Contains(moveDestinationNames, name))
		isFile := isMoved || slices.Contains(possiblePathNames, name) && isPathText(text, fileName)
		if isPathText(text, startedPath) || (isNamed || isFile && !mailAddress.MatchString(text)) && IsPossiblePath(text) {
			return true
		}
		// {"output_file": "Makefile"}, and {"files": [{"name": "Makefile"}]}. A profile is no file.
		if strings.HasSuffix(name, "file") && !strings.HasSuffix(name, "profile") || name == "name" && hasPathWord(parent) {
			return isPathText(text, anyText)
		}
		// Some tools take the arguments of another tool as JSON text.
		if inner := json.RawMessage(text); nested == "" && isJSONStructure(inner) {
			nested = cmp.Or(findPath(inner), findPossiblePath(inner))
		}
		return false
	})
	return cmp.Or(path, nested)
}

// anyText matches a text that is not empty.
var anyText = regexp.MustCompile(`.`)

func isJSONStructure(raw json.RawMessage) bool {
	_, isObject := RawObject(raw)
	_, isList := RawArray(raw)
	return isObject || isList
}

// findText returns the first text in raw that matches, or "" for none. name is the name of the member with raw, as
// plainArgumentName writes it, and parent the one of the member around it. An element of a list has the name of the
// list. A key is a text also, with the name keyName.
func findText(parent, name string, raw json.RawMessage, matches func(parent, name, text string) bool) string {
	if text, isText := RawString(raw); isText {
		if matches(parent, name, text) {
			return text
		}
		return ""
	}
	if elements, isList := RawArray(raw); isList {
		for _, element := range elements {
			if text := findText(parent, name, element, matches); text != "" {
				return text
			}
		}
		return ""
	}
	object := ReadOrderedObject(raw)
	for _, key := range object.Keys() {
		if matches(name, keyName, key) {
			return key
		}
		if text := findText(name, plainArgumentName(key), object.Get(key), matches); text != "" {
			return text
		}
	}
	return ""
}
