package browser

import (
	"fmt"
	"math"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// maxPickErrors caps the errors that a pick's block lists.
	maxPickErrors = contracts.BrowserPickMaxErrors
)

// formatPickBlock formats BrowserPick.block, the text that an agent receives
// for a pick: a fenced block of the pick's fields, then one line that tells
// the agent how to act on it. Absent fields are left out. The fence is one
// backtick longer than the longest run of backticks in the content, and at
// least three, so text from the page cannot end the block; every field but
// the outer HTML has its CR and LF removed, so it stays on its line.
func formatPickBlock(tabID string, pick *leapmuxv1.BrowserPick) string {
	var lines []string
	add := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	tab := oneLine(tabID)
	page := strings.TrimSpace(oneLine(pick.GetPageId()))
	pickID := strings.TrimSpace(oneLine(pick.GetPickId()))
	ref := oneLine(pick.GetRef())
	if pickID != "" {
		add("tab: %s page: %s pick: %s url: %s", tab, page, pickID, oneLine(pick.GetUrl()))
	} else {
		add("tab: %s page: %s url: %s", tab, page, oneLine(pick.GetUrl()))
	}
	element := oneLine(pick.GetRole())
	if pick.GetName() != "" {
		element += fmt.Sprintf(" %q", oneLine(pick.GetName()))
	}
	add("element: %s ref=%s", strings.TrimSpace(element), ref)
	if pick.GetLocator() != "" {
		add("locator: %s", oneLine(pick.GetLocator()))
	}
	if pick.GetElementPath() != "" {
		add("path: %s", oneLine(pick.GetElementPath()))
	}
	if source := pick.GetSource(); source.GetFile() != "" {
		add("source: %s", sourceLine(source))
	}
	if box := pick.GetBox(); box != nil {
		add("box: %d,%d %dx%d", int(math.Round(box.GetX())), int(math.Round(box.GetY())), int(math.Round(box.GetWidth())), int(math.Round(box.GetHeight())))
	}
	if styles := pick.GetStyles(); len(styles) > 0 {
		parts := make([]string, 0, len(styles))
		for _, style := range styles {
			parts = append(parts, oneLine(style.GetProperty())+": "+oneLine(style.GetValue()))
		}
		add("styles: %s", strings.Join(parts, "; "))
	}
	for i, entry := range pick.GetRecentErrors() {
		if i == maxPickErrors {
			break
		}
		add("errors: %s", oneLine(entry.GetText()))
	}
	if html := pick.GetOuterHtml(); html != "" {
		add("html: %s", html)
	}
	content := strings.Join(lines, "\n")
	fence := strings.Repeat("`", max(3, longestBacktickRun(content)+1))
	target := "--tab " + tab
	if page != "" {
		target += " --page " + page
	}
	return fence + contracts.BrowserPickFenceInfo + "\n" + content + "\n" + fence + "\n" +
		fmt.Sprintf("%s… %s %s` to act on the element. Run `leapmux browser screenshot %s %s` to save an image. See `leapmux guide browser`.", contracts.BrowserPickInstructionPrefix, ref, target, ref, target)
}

// sourceLine is a location as the block shows it:
// <file>:<line>:<column> <component> (<framework>).
func sourceLine(source *leapmuxv1.BrowserSourceLocation) string {
	var b strings.Builder
	b.WriteString(oneLine(source.GetFile()))
	if source.GetLine() > 0 {
		fmt.Fprintf(&b, ":%d", source.GetLine())
		if source.GetColumn() > 0 {
			fmt.Fprintf(&b, ":%d", source.GetColumn())
		}
	}
	if source.GetComponent() != "" {
		b.WriteString(" " + oneLine(source.GetComponent()))
	}
	if source.GetFramework() != "" {
		b.WriteString(" (" + oneLine(source.GetFramework()) + ")")
	}
	if source.GetApproximate() {
		b.WriteString(contracts.BrowserPickApproximateNote)
	}
	return b.String()
}

// oneLine replaces each CR and LF with a space, so a field stays on its line.
func oneLine(s string) string {
	return strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(s)
}

// longestBacktickRun is the length of the longest run of backticks in s.
func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
			continue
		}
		run = 0
	}
	return longest
}
