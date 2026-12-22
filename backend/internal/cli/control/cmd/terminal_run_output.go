package cmd

import (
	"slices"
	"strings"

	xterm "github.com/gitpod-io/xterm-go"
)

// This file finds the output of the command line that `terminal run` sent.
//
// The screen also shows two other kinds of text, and neither may end the wait:
//
//   - The text from before the command line, such as the output of the last run.
//   - The echo: the command line itself, as the shell or the kernel prints it
//     while it arrives.
//
// A row number cannot separate them. A program can clear the screen and print
// from the top, insert lines, or use the alternate screen, and a prompt shares
// its line with the echo. runOutput therefore marks the cells of the old text,
// and a match counts only when it holds a character that carries no mark.
//
// One limit remains. A program that draws an old text again, such as a
// full-screen program after a resize, prints new characters, so they count.

// shownCellFlag marks a cell that the terminal showed before the command
// started. xterm.js and its Go port leave this bit of the background attribute
// unused. The emulator moves the attributes of a cell together with its
// character when it scrolls, inserts, deletes, or reflows, and each character
// that a program prints replaces them. The mark therefore follows the old text,
// and disappears with it.
const shownCellFlag uint32 = 1 << 31

// typedCommand is a command line that `terminal run` sent to a terminal.
type typedCommand struct {
	line string
	// screenOffset is the offset of the terminal output just before the Worker
	// wrote the line, as SendInputResponse.screen_offset states it.
	screenOffset int64
}

// runOutput separates the output of one command line from the text that the
// terminal showed before the command started. It belongs to one
// screenEmulator, which attaches each terminal that it creates.
type runOutput struct {
	sentAt int64
	// command holds the lines of the command line, without the empty lines.
	command []commandLine

	term     *xterm.Terminal
	boundary *screenBoundary
	// begun reports that the emulator holds all output from before sentAt, and
	// that the marks are set. No line counts before that.
	begun bool
	// echo finds the echo of the command line. It is nil before begun, and once
	// no echo can follow.
	echo commandEcho
}

// commandLine is one line of a command line.
type commandLine struct {
	// text is the line without its blanks. See squeezeBlanks.
	text string
	// word is the first word of the line.
	word string
}

// commandEcho follows the echo of a command line. The two implementations
// differ in who prints the echo.
type commandEcho interface {
	// lineFeed runs after a line feed moved the cursor.
	lineFeed()
	// bracketedPaste runs when a program turns bracketed paste on or off.
	bracketedPaste(on bool)
	// find sets the echo of each line that holds one. lines are the lines of the
	// screen from top to bottom.
	find(lines []runLine)
}

func newRunOutput(command typedCommand) *runOutput {
	r := &runOutput{sentAt: command.screenOffset}
	for _, line := range strings.FieldsFunc(command.line, func(c rune) bool { return c == '\r' || c == '\n' }) {
		if text, _ := squeezeBlanks(line); text != "" {
			r.command = append(r.command, commandLine{text: text, word: strings.Fields(line)[0]})
		}
	}
	return r
}

// attach follows the output of term, a new and empty terminal.
func (r *runOutput) attach(term *xterm.Terminal, boundary *screenBoundary) {
	r.term, r.boundary = term, boundary
	r.begun, r.echo = false, nil
	term.OnLineFeed(func() {
		if r.echo != nil {
			r.echo.lineFeed()
		}
	})
	follow := func(final byte, on bool) {
		term.RegisterCsiHandler(xterm.FunctionIdentifier{Prefix: '?', Final: final}, func(params *xterm.Params) bool {
			for _, mode := range params.Params[:params.Length] {
				if mode == bracketedPasteMode && r.echo != nil {
					r.echo.bracketedPaste(on)
				}
			}
			return false
		})
	}
	follow('h', true)
	follow('l', false)
}

// bracketedPasteMode is the DEC private mode of bracketed paste.
const bracketedPasteMode = 2004

// begin marks all text of the terminal as old. The emulator calls it when the
// next byte to write is the byte at offset.
func (r *runOutput) begin(offset int64) {
	r.begun = true
	r.boundary.followInitialViewport(r.term)
	r.markAll()
	switch {
	case offset > r.sentAt:
		// The Worker no longer retains the first bytes after sentAt, and the
		// echo is among them. All text that follows is output.
	case r.term.DecPrivateModes().BracketedPasteMode:
		r.echo = &lineEditorEcho{run: r}
	default:
		r.echo = &typedEcho{run: r}
	}
}

// markAll marks every cell that a check can read.
func (r *runOutput) markAll() {
	for _, buf := range []*xterm.Buffer{r.term.NormalBuffer(), r.term.AltBuffer()} {
		first := 0
		if buf == r.boundary.normal {
			// A check never reads a row above the boundary.
			first = r.boundary.row
		}
		for y := first; y < buf.Lines.Length(); y++ {
			row := buf.Lines.Get(y)
			if row == nil {
				continue
			}
			for column := range row.Len {
				markShown(row, column)
			}
		}
	}
}

func markShown(row *xterm.BufferLine, column int) {
	if row.HasContent(column) == 0 {
		return
	}
	cell := row.LoadCell(column, xterm.NewCellData())
	cell.Bg |= shownCellFlag
	row.SetCell(column, cell)
}

// match returns the lowest line of the rows from first to end that holds a
// match that counts.
func (r *runOutput) match(buf *xterm.Buffer, first, end, firstColumn int, match lineMatcher) (string, bool) {
	var lines []runLine
	for y := first; y < end; {
		line, next := readRunLine(buf, y, firstColumn)
		line.findCursor(buf)
		lines = append(lines, line)
		y, firstColumn = next, 0
	}
	if r.echo != nil {
		r.echo.find(lines)
	}
	for _, line := range slices.Backward(lines) {
		for start, end := range match(line.text) {
			if line.isNew(start, min(end, line.echo)) {
				return line.text, true
			}
		}
	}
	return "", false
}

// runLine is one logical line.
type runLine struct {
	text string
	// rows holds the rows of the line, with the columns that belong to it.
	rows []rowSpan
	// cells holds the cell of each byte of text, once cellAt needed one. Most
	// lines of a long output hold no match and no echo.
	cells []lineCell
	// cursor is the index of the cursor in text, or -1 when the cursor is on
	// another line.
	cursor int
	// echo is the index where an echo of the command line starts. The rest of
	// the line does not count, because an editor can print a suggestion or a
	// right prompt behind the echo. It is the length of text without an echo.
	echo int
}

type rowSpan struct {
	row      *xterm.BufferLine
	from, to int
}

type lineCell struct {
	row    *xterm.BufferLine
	column int
}

// readRunLine reads the line that starts at row y of buf, as logicalLine does.
func readRunLine(buf *xterm.Buffer, y, firstColumn int) (runLine, int) {
	line := runLine{cursor: -1}
	var next int
	line.text, next = visitLogicalLine(buf, y, firstColumn, func(row *xterm.BufferLine, from, to int) {
		line.rows = append(line.rows, rowSpan{row: row, from: from, to: to})
	})
	line.echo = len(line.text)
	return line, next
}

// findCursor sets the cursor of the line that holds the cursor of buf.
func (l *runLine) findCursor(buf *xterm.Buffer) {
	cursorRow := buf.Lines.Get(buf.YBase + buf.Y)
	last := slices.IndexFunc(l.rows, func(span rowSpan) bool { return span.row == cursorRow })
	if last < 0 {
		return
	}
	before := 0
	for i, span := range l.rows[:last+1] {
		to := span.to
		if i == last {
			to = max(span.from, min(buf.X, to))
		}
		before += len(span.row.TranslateToString(false, span.from, to))
	}
	l.cursor = min(before, len(l.text))
}

// cellAt returns the cell that holds the byte at index i of the text.
func (l *runLine) cellAt(i int) lineCell {
	if l.cells == nil {
		for _, span := range l.rows {
			for column := span.from; column < span.to; column += max(span.row.GetWidth(column), 1) {
				for range max(len(span.row.GetString(column)), 1) {
					l.cells = append(l.cells, lineCell{row: span.row, column: column})
				}
			}
		}
	}
	return l.cells[i]
}

// isNew reports whether the text from start to end holds a character, other
// than a blank, that carries no mark.
func (l *runLine) isNew(start, end int) bool {
	for i := start; i < end; i++ {
		if l.text[i] == ' ' {
			continue
		}
		if cell := l.cellAt(i); cell.row.GetBg(cell.column)&shownCellFlag == 0 {
			return true
		}
	}
	return false
}

// markFrom marks the text from start to the end of the line.
func (l *runLine) markFrom(start int) {
	for i := start; i < len(l.text); i++ {
		cell := l.cellAt(i)
		markShown(cell.row, cell.column)
	}
}

// squeezeBlanks returns text without its blanks, and the index that each byte
// has in text. A terminal shows a tab as the blanks up to the next tab stop, so
// a comparison without blanks also finds the echo of a tab.
func squeezeBlanks(text string) (squeezed string, index []int) {
	var sb strings.Builder
	for i := range len(text) {
		if text[i] != ' ' && text[i] != '\t' {
			sb.WriteByte(text[i])
			index = append(index, i)
		}
	}
	return sb.String(), index
}

// partialEcho returns the length of the longest first part of command that text
// ends with, but not of the whole command. The echo can arrive in two parts,
// and a check can run between them.
func partialEcho(text, command string) int {
	for n := min(len(command)-1, len(text)); n > 0; n-- {
		if strings.HasSuffix(text, command[:n]) {
			return n
		}
	}
	return 0
}

// lineEditorEcho is the echo of a line editor that waited for input when the
// command line arrived, such as the prompt of zsh, Bash 5, fish, or Nushell.
// These editors turn bracketed paste on while they read a line, and off when
// they accept it. The end of the echo therefore needs no comparison of texts,
// which an abbreviation, a suggestion, or a redrawn prompt would defeat.
//
// The two signals of the end arrive in either order:
//
//   - bash prints the line feed first, and then turns bracketed paste off.
//   - zsh and fish turn it off first. They then draw the command line a last
//     time, and print the line feed.
//
// fish also turns bracketed paste off and on again before it draws the command
// line, with no output in between.
//
// Until the end, each copy of the command line is an echo. A full-screen
// program that keeps bracketed paste on the whole time never reaches the end.
type lineEditorEcho struct {
	run *runOutput
	// accepted is the last row of the command line, when the editor accepted
	// the line and the cursor is still on that row.
	accepted *xterm.Marker
	// started is where the output of the command starts, once it is known.
	started *cursorPosition
}

type cursorPosition struct {
	buffer *xterm.Buffer
	row    int
	column int
}

func cursorOf(term *xterm.Terminal) cursorPosition {
	buf := term.Buffer()
	return cursorPosition{buffer: buf, row: buf.YBase + buf.Y, column: buf.X}
}

func (e *lineEditorEcho) bracketedPaste(on bool) {
	cursor := cursorOf(e.run.term)
	switch {
	case on && e.started != nil && *e.started != cursor:
		// The next prompt, or a program that the command runs.
		e.run.echo = nil
	case on:
		e.started = nil
		e.forgetAccepted()
	case e.started != nil:
	case cursor.column == 0:
		e.commandStarts(cursor)
	default:
		e.forgetAccepted()
		e.accepted = cursor.buffer.AddMarker(cursor.row)
	}
}

func (e *lineEditorEcho) lineFeed() {
	if e.accepted == nil {
		return
	}
	cursor := cursorOf(e.run.term)
	if !e.accepted.IsDisposed && cursor.row <= e.accepted.Line {
		// The editor draws a command line of several lines a last time.
		return
	}
	e.forgetAccepted()
	e.commandStarts(cursor)
}

// commandStarts marks everything on the screen as old. The output of the
// command follows.
func (e *lineEditorEcho) commandStarts(cursor cursorPosition) {
	e.run.markAll()
	e.started = &cursor
}

func (e *lineEditorEcho) forgetAccepted() {
	if e.accepted != nil {
		e.accepted.Dispose()
		e.accepted = nil
	}
}

// find searches all lines as one text, because some editors break a long command
// line with a line feed at the width of the terminal.
func (e *lineEditorEcho) find(lines []runLine) {
	if e.started != nil {
		return
	}
	type position struct{ line, index int }
	var sb strings.Builder
	var positions []position
	cursor := -1
	for i, line := range lines {
		if line.cursor >= 0 {
			before, _ := squeezeBlanks(line.text[:line.cursor])
			cursor = sb.Len() + len(before)
		}
		text, index := squeezeBlanks(line.text)
		sb.WriteString(text)
		for _, at := range index {
			positions = append(positions, position{line: i, index: at})
		}
	}
	screen := sb.String()
	hide := func(start, end int) {
		first, last := positions[start], positions[end-1]
		lines[first.line].echo = min(lines[first.line].echo, first.index)
		for i := first.line + 1; i <= last.line; i++ {
			lines[i].echo = 0
		}
	}
	for _, command := range e.run.command {
		for from := 0; ; {
			i := strings.Index(screen[from:], command.text)
			if i < 0 {
				break
			}
			hide(from+i, from+i+len(command.text))
			from += i + len(command.text)
		}
		if cursor >= 0 {
			if n := partialEcho(screen[:cursor], command.text); n > 0 {
				hide(cursor-n, cursor)
			}
		}
	}
}

// typedEcho is the echo of a command line that arrived when no line editor with
// bracketed paste waited for it. Two programs can print it:
//
//  1. The kernel, or a line editor without bracketed paste, such as dash, ksh,
//     and Bash 3.2.
//  2. The shell, once more, when it was still busy at that time. It then reads
//     the line later, and prints it behind its next prompt.
//
// Only the text tells such an echo from output. typedEcho therefore expects the
// lines of the command in their order, and each line at most two times. A later
// line that repeats the command line is output, and it counts.
type typedEcho struct {
	run *runOutput
	// echoed counts the lines of the command that the terminal echoed once.
	echoed int
	// repeated counts the lines whose second echo came, or can no longer come.
	repeated int
}

func (e *typedEcho) bracketedPaste(bool) {}

func (e *typedEcho) lineFeed() {
	buf := e.run.term.Buffer()
	y := buf.YBase + buf.Y - 1
	if y < 0 {
		return
	}
	line, _ := readRunLine(buf, firstRowOfLine(buf, y, 0), 0)
	start, ok := e.accept(&line)
	if !ok {
		return
	}
	line.markFrom(start)
	if e.repeated == len(e.run.command) {
		e.run.echo = nil
	}
}

func (e *typedEcho) find(lines []runLine) {
	for i, line := range lines {
		if line.cursor >= 0 {
			expected := *e
			if start, ok := expected.accept(&lines[i]); ok {
				lines[i].echo = start
			}
		}
	}
}

// accept returns the index where line holds the next echo that it expects, and
// counts that echo.
func (e *typedEcho) accept(line *runLine) (int, bool) {
	command := e.run.command
	if e.echoed < len(command) {
		if start, ok := e.locate(line, command[e.echoed], false); ok {
			e.echoed++
			return start, true
		}
	}
	// A shell that runs the first line of the command does not repeat the echo
	// of that line. It repeats the echo of the lines that wait meanwhile, so
	// the line that was echoed last can also be next.
	for _, i := range []int{e.repeated, e.echoed - 1} {
		if i < e.repeated || i >= e.echoed {
			continue
		}
		if start, ok := e.locate(line, command[i], true); ok {
			e.repeated = i + 1
			return start, true
		}
	}
	return 0, false
}

// locate returns the index in line where the echo of command starts. A first
// part of command directly before the cursor is enough.
func (e *typedEcho) locate(line *runLine, command commandLine, again bool) (int, bool) {
	if line.cursor < 0 && !strings.Contains(line.text, command.word) {
		// Each line of a long output passes here, and almost none is an echo.
		return 0, false
	}
	editing := e.run.term.DecPrivateModes().BracketedPasteMode
	text, index := squeezeBlanks(line.text)
	for from := 0; ; {
		i := strings.Index(text[from:], command.text)
		if i < 0 {
			break
		}
		start, end := index[from+i], index[from+i+len(command.text)-1]+1
		// It is not certain that a second echo comes. It stands behind a prompt
		// and ends its line, unless an editor with a right prompt prints it. A
		// line of output that only contains a short command is none, such as
		// "tools" for the command "ls".
		second := start > 0 && line.text[start-1] == ' ' &&
			(end == len(line.text) || editing && line.text[end] == ' ')
		if line.isNew(start, start+1) && (!again || second) {
			return start, true
		}
		from += i + 1
	}
	if line.cursor >= 0 && (!again || editing) {
		before, index := squeezeBlanks(line.text[:line.cursor])
		if n := partialEcho(before, command.text); n > 0 {
			start := index[len(index)-n]
			return start, line.isNew(start, start+1)
		}
	}
	return 0, false
}
