package cmd

import (
	"strings"
	"testing"

	xterm "github.com/gitpod-io/xterm-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

// newTestRun starts a watch over the output of command, which the Worker wrote
// to a terminal of cols by rows that showed before.
func newTestRun(t *testing.T, cols, rows uint32, before, command string, match lineMatcher) *screenWatch {
	t.Helper()
	w, err := newRunOutputWatch(screenInfo(cols, rows, before), match, typedCommand{line: command, screenOffset: int64(len(before))})
	require.NoError(t, err)
	t.Cleanup(w.dispose)
	return w
}

// requireOutput feeds the output of the terminal that follows the text that w
// already holds.
func requireOutput(t *testing.T, w *screenWatch, output string) {
	t.Helper()
	require.NoError(t, w.consumeScreenOutput(&leapmuxv1.TerminalData{
		Data: []byte(output), EndOffset: w.position.offset + int64(len(output)),
		ScreenEpoch: w.position.epoch, GeometryRevision: w.position.revision,
	}, nil))
}

// The bytes of these cases are recordings of the real programs. Each terminal
// first ran the same command, so an old DONE is on its screen. The wait must
// find the DONE that the new run prints, whatever the size of the parts in
// which the output arrives.
func TestRunOutput_SkipsTheEchoOfRealShells(t *testing.T) {
	t.Parallel()
	const line = "echo a; echo DONE"
	const loop = "for i in 1 2; do\n  echo DONE\ndone"
	const long = "echo aaaaaaaaaaaaaaaaaaaaaa; echo DONE"
	for name, tc := range map[string]struct {
		cols    uint32
		command string
		before  string
		after   string
		// want is the line that matches. It is DONE by default.
		want string
	}{
		"zsh": {
			command: line,
			before:  "% echo a; echo DONE\r\r\na\r\nDONE\r\n\r\x1b[0m\x1b[27m\x1b[24m\x1b[J% \x1b[K\x1b[?2004h",
			after:   "\x1b[7mecho a; echo DONE\x1b[27m\x1b[17D\x1b[27me\x1b[27mc\x1b[27mh\x1b[27mo\x1b[27m \x1b[27ma\x1b[27m;\x1b[27m \x1b[27me\x1b[27mc\x1b[27mh\x1b[27mo\x1b[27m \x1b[27mD\x1b[27mO\x1b[27mN\x1b[27mE\x1b[?2004l\r\r\na\r\nDONE\r\n\r\x1b[0m\x1b[27m\x1b[24m\x1b[J% \x1b[K\x1b[?2004h",
		},
		"zsh, a command of several lines": {
			command: loop,
			before:  "DONE\r\n\r\x1b[J% \x1b[K\x1b[?2004h",
			after:   "\x1b[7mfor i in 1 2; do\x1b[27m\r\r\n\x1b[7m  echo DONE\x1b[27m\x1b[K\r\r\n\x1b[7mdone\x1b[27m\x1b[K\x1b[A\x1b[A\x1b[2D\x1b[27mf\x1b[27mo\x1b[27mr\x1b[27m \x1b[27mi\x1b[27m \x1b[27mi\x1b[27mn\x1b[27m \x1b[27m1\x1b[27m \x1b[27m2\x1b[27m;\x1b[27m \x1b[27md\x1b[27mo\x1b[1B\r\x1b[27m \x1b[27m \x1b[27me\x1b[27mc\x1b[27mh\x1b[27mo\x1b[27m \x1b[27mD\x1b[27mO\x1b[27mN\x1b[27mE\x1b[1B\r\x1b[27md\x1b[27mo\x1b[27mn\x1b[27me\x1b[?2004l\r\r\nDONE\r\nDONE\r\n",
		},
		"zsh, busy when the command arrives": {
			command: line,
			before:  "DONE\r\n% \x1b[K\x1b[?2004hsleep 1\x1b[?2004l\r\r\n",
			after:   "echo a; echo DONE\r\n\r\x1b[J% \x1b[K\x1b[?2004he\x08echo a; echo DONE\x1b[?2004l\r\r\na\r\nDONE\r\n",
		},
		"Bash 5": {
			command: line,
			before:  "DONE\r\n\x1b[?2004h$ ",
			after:   "\x1b[7mecho a; echo DONE\x1b[27m\r\x1b[C\x1b[Cecho a; echo DONE\r\n\x1b[?2004l\ra\r\nDONE\r\n\x1b[?2004h$ ",
		},
		"Bash 5, a command of several lines": {
			command: loop,
			before:  "DONE\r\n\x1b[?2004h$ ",
			after:   "\x1b[7mfor i in 1 2; do\x1b[27m\r\n\r\x1b[7m  echo DONE\x1b[27m\r\n\r\x1b[7mdone\x1b[27m\x1b[A\x1b[A\x1b[2Dfor i in 1 2; do\r\n\r  echo DONE\r\n\rdone\r\n\x1b[?2004l\rDONE\r\nDONE\r\n\x1b[?2004h$ ",
		},
		"Bash 5, busy when the command arrives": {
			command: line,
			before:  "DONE\r\n\x1b[?2004h$ sleep 2\r\n\x1b[?2004l\r",
			after:   "echo a; echo DONE\r\n\x1b[?2004h$ echo a; echo DONE\r\n\x1b[?2004l\ra\r\nDONE\r\n\x1b[?2004h$ ",
		},
		// readline without bracketed paste
		"Bash 3.2": {
			command: line,
			before:  "DONE\r\n\x1b[?1034h$ ",
			after:   "echo a; echo DONE\r\na\r\nDONE\r\n$ ",
		},
		"Bash 3.2, busy when the command arrives": {
			command: line,
			before:  "DONE\r\n$ sleep 2\r\n",
			after:   "echo a; echo DONE\r\n$ echo a; echo DONE\r\na\r\nDONE\r\n$ ",
		},
		// fish leaves bracketed paste for a moment before it draws the command.
		"fish": {
			command: line,
			before:  "DONE\r\n\x1b[?2004h\x1b]133;A;click_events=1\x1b\\~> \x1b]133;B\x1b\\\x1b[K\r\x1b[3C",
			after:   "\x1b[?2004l\x1b[>4;0m\x1b>\x1b[?2004h\x1b[>4;1m\x1b=echo a; echo DONE\r\x1b[20C\x1b[?2004l\x1b[>4;0m\x1b>\x1b[17Decho a; echo DONE\r\x1b[20C\r\n\x1b[m\x1b]133;C;cmdline_url=echo%20a%3B%20echo%20DONE\x1b\\\x1b[m\ra\r\nDONE\r\n",
		},
		"fish, a prompt that fills its row": {
			cols:    30,
			command: line,
			before:  "DONE\r\n\x1b[?2004h~/a/path/that/fills/the/row/> \r\n\x1b[K",
			after:   "\x1b[?2004l\x1b[>4;0m\x1b>\x1b[?2004h\x1b[>4;1m\x1b=echo a; echo DONE\r\x1b[17C\x1b[?2004l\x1b[>4;0m\x1b>\x1b[17Decho a; echo DONE\r\x1b[17C\r\n\x1b[m\ra\r\nDONE\r\n",
		},
		"Nushell": {
			command: line,
			before:  "DONE\r\n\x1b[?2004h\x1b[?25l\r\x1b[K~> \x1b[59G10:19:49 PM\x1b[4G\x1b[?25h",
			after:   "\x1b[6n\x1b[?25l\r\x1b[K\x1b[2G\x1b[J\x1b[1G\x1b[92m~\x1b[96m> \x1b[0m\x1b[1;36mecho\x1b[0m \x1b[32ma\x1b[0m; \x1b[1;36mecho\x1b[0m \x1b[32mDONE\x1b[0m\x1b[21G\x1b[?25h\x1b[J\r\r\n\x1b[?2004l\x1b]133;C\x1b\\a\r\nDONE\r\n",
		},
		// prompt_toolkit breaks the line with a line feed.
		"Xonsh, a command wider than the terminal": {
			cols:    30,
			command: long,
			before:  "DONE\r\n\x1b[?2004h~ @ ",
			after:   "\x1b[?25l\x1b[?7l\x1b[4D\x1b[0m\x1b[J~ @ echo aaaaaaaaaaaaaaaaaaaa\r\x1b[29Ca\x1b[0m\r\r\n\x1b[0ma; echo DONE\x1b[12D\x1b[0m\r\r\n\x1b[J\x1b[?7h\x1b[0m\x1b[?12l\x1b[?25h\x1b[?2004l\x1b[>4;0maaaaaaaaaaaaaaaaaaaaaa\r\nDONE\r\n",
		},
		"dash": {
			command: line,
			before:  "DONE\r\n$ ",
			after:   "echo a; echo DONE\r\na\r\nDONE\r\n$ ",
		},
		// dash prints its two continuation prompts in front of the output.
		"dash, a command of several lines": {
			command: loop,
			before:  "DONE\r\n$ ",
			after:   "for i in 1 2; do\r\n  echo DONE\r\ndone\r\n> > DONE\r\n",
			want:    "> > DONE",
		},
		// tcsh runs the first line while the second one waits.
		"tcsh, two commands": {
			command: "echo a\necho DONE",
			before:  "DONE\r\n> ",
			after:   "echo a\r\r\na\r\necho DONE\r\n> echo DONE\r\r\nDONE\r\n> ",
		},
		"dash, a wrapped command": {
			cols:    30,
			command: long,
			before:  "DONE\r\n$ ",
			after:   long + "\r\naaaaaaaaaaaaaaaaaaaaaa\r\nDONE\r\n$ ",
		},
		// tmux draws the pane without a line feed behind the cleared line.
		"tmux": {
			command: "clear; echo DONE",
			before:  "\x1b[?1049h\x1b[H\x1b[J$ echo DONE\r\nDONE\r\n$ ",
			after:   "clear; echo DONE\r\n\x1b[1;23r\x1b[1;1H\x1b[2;23r\x1b[22S\x1b[1;1H\x1b[K\x1b[1;24r\x1b[1;1HDONE\r\n$ ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cols, want := tc.cols, tc.want
			if cols == 0 {
				cols = 80
			}
			if want == "" {
				want = "DONE"
			}
			run := func(match lineMatcher, parts ...string) string {
				w := newTestRun(t, cols, 24, tc.before, tc.command, match)
				defer w.dispose()
				for _, part := range parts {
					requireOutput(t, w, part)
					if line := requireCheck(t, w); line != "" {
						return line
					}
				}
				return ""
			}
			for _, match := range []lineMatcher{containing(t, "DONE"), matching(t, "DO+NE")} {
				require.Equal(t, want, run(match, strings.Split(tc.after, "")...), "one byte at a time")
				for i := range len(tc.after) {
					require.Equalf(t, want, run(match, tc.after[:i], tc.after[i:]), "in two parts, %q and %q", tc.after[:i], tc.after[i:])
				}
			}
		})
	}
}

// A command that prints nothing leaves the old text and its own echo on the
// screen. Neither ends the wait.
func TestRunOutput_FindsNothingWhenTheCommandPrintsNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ before, after string }{
		"a line editor":            {"DONE\r\n\x1b[?2004h$ ", "true DONE\r\n\x1b[?2004l\r\x1b[?2004h$ "},
		"the kernel":               {"DONE\r\n$ ", "true DONE\r\n$ "},
		"both, for a busy shell":   {"DONE\r\n$ sleep 2\r\n", "true DONE\r\n\x1b[?2004h$ true DONE\r\n\x1b[?2004l\r\x1b[?2004h$ "},
		"a right prompt behind it": {"DONE\r\n\x1b[?2004h$ ", "true DONE   12:00\x1b[?2004l\r\r\n\x1b[?2004h$ "},
		"a suggestion behind it":   {"DONE\r\n\x1b[?2004h$ ", "true DONE\x1b[2m; echo DONE\x1b[m\x1b[11D\x1b[K\x1b[?2004l\r\r\n\x1b[?2004h$ "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, match := range []lineMatcher{containing(t, "DONE"), matching(t, "DONE")} {
				w := newTestRun(t, 80, 24, tc.before, "true DONE", match)
				assert.Empty(t, requireCheck(t, w), "the text from before does not count")
				for _, part := range strings.Split(tc.after, "") {
					requireOutput(t, w, part)
					require.Empty(t, requireCheck(t, w))
				}
			}
		})
	}
}

func TestRunOutput_FindsNewTextWhereverAProgramDrawsIt(t *testing.T) {
	t.Parallel()
	const editor = "\x1b[?2004h$ "
	const accepted = "x\r\n\x1b[?2004l\r"
	for name, tc := range map[string]struct {
		before, after string
		// want is the line that matches. Empty stands for no match.
		want string
	}{
		"above the prompt, after a clear": {
			before: "one\r\nREADY 1\r\nthree\r\n" + editor,
			after:  accepted + "\x1b[H\x1b[2JREADY 2\r\n",
			want:   "READY 2",
		},
		"after a full reset": {
			before: "READY 1\r\n" + editor, after: accepted + "\x1bcREADY 2\r\n", want: "READY 2",
		},
		"over the old text": {
			before: "READY\r\n" + editor, after: accepted + "\x1b[1;1HREADY", want: "READY",
		},
		"on the alternate screen": {
			before: "READY 1\r\n" + editor, after: accepted + "\x1b[?1049h\x1b[HREADY 2", want: "READY 2",
		},
		"on an alternate screen that showed the text": {
			before: "\x1b[?1049h\x1b[HREADY 1\r\n$ ", after: "x\r\nREADY 2\r\n", want: "READY 2",
		},
		"off the screen again, within one part": {
			before: "READY 1\r\n" + editor, after: accepted + "READY 2\r\n" + strings.Repeat("later\r\n", 100), want: "READY 2",
		},
		"nowhere, behind the alternate screen": {
			before: "READY 1\r\n" + editor, after: accepted + "\x1b[?1049h\x1b[Hmenu\x1b[?1049l",
		},
		"nowhere, but the old text moves": {
			before: "one\r\nREADY 1\r\nthree\r\n" + editor,
			after:  accepted + "\x1b[1;1H\x1b[L\x1b[2;1H\x1b[2@\x1b[M" + strings.Repeat("\r\n", 30),
		},
		"nowhere, but the line of the old text grows": {
			before: "READY", after: "x\r\n\x1b[1;7Hset", want: "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTestRun(t, 40, 24, tc.before, "x", containing(t, "READY"))
			requireOutput(t, w, tc.after)
			assert.Equal(t, tc.want, requireCheck(t, w))
		})
	}
}

// A match counts when a part of it is new. A regular expression then matches
// the whole line, so its anchors work, also when an old prompt starts the line.
func TestRunOutput_AMatchNeedsNewText(t *testing.T) {
	t.Parallel()
	const before = "Building "
	const after = "x\r\n\x1b[1;10Hdone"
	for pattern, want := range map[string]string{
		"^Building done$": "Building done",
		"done":            "Building done",
		"^Building":       "",
		"Buil":            "",
	} {
		w := newTestRun(t, 40, 24, before, "x", matching(t, pattern))
		requireOutput(t, w, after)
		assert.Equal(t, want, requireCheck(t, w), pattern)
	}
}

// The echo hides its own text only. Output that holds the text of the command
// line counts once the command runs.
func TestRunOutput_FindsOutputThatRepeatsTheCommand(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ before, command, after, text, want string }{
		"a line editor": {
			"\x1b[?2004h$ ", "tool", "tool\r\n\x1b[?2004l\rtool: ready\r\n", "tool", "tool: ready",
		},
		"the kernel": {
			"$ ", "tool", "tool\r\ntool: ready\r\n", "tool", "tool: ready",
		},
		"the kernel, and a word that contains the command": {
			"$ ", "ls", "ls\r\ntools\r\n", "ls", "tools",
		},
		"the kernel, and a line that equals a line of the command": {
			"$ ", "cat <<END\nDONE\nEND", "cat <<END\r\nDONE\r\nEND\r\n> > DONE\r\n", "DONE", "> > DONE",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTestRun(t, 40, 24, tc.before, tc.command, containing(t, tc.text))
			requireOutput(t, w, tc.after)
			assert.Equal(t, tc.want, requireCheck(t, w))
		})
	}
}

// A terminal shows a tab as blanks.
func TestRunOutput_FindsTheEchoOfATab(t *testing.T) {
	t.Parallel()
	w := newTestRun(t, 80, 24, "$ ", "echo a;\techo DONE", containing(t, "DONE"))
	requireOutput(t, w, "echo a;\techo DONE")
	assert.Empty(t, requireCheck(t, w))
	requireOutput(t, w, "\r\na\r\n")
	assert.Empty(t, requireCheck(t, w))
	requireOutput(t, w, "DONE\r\n")
	assert.Equal(t, "DONE", requireCheck(t, w))
}

// A program that does not echo its input prints no copy of the command line,
// so its output is the first text that arrives.
func TestRunOutput_FindsOutputWithoutAnEcho(t *testing.T) {
	t.Parallel()
	for _, before := range []string{"Password: ", "\x1b[?2004hPassword: "} {
		w := newTestRun(t, 80, 24, before, "secret", containing(t, "Welcome"))
		requireOutput(t, w, "\r\nWelcome")
		assert.Equal(t, "Welcome", requireCheck(t, w))
	}
}

// screenRunInfo is the record of a live terminal: its retained bytes start at
// startOffset of its output.
func screenRunInfo(startOffset int64, screen string) *leapmuxv1.TerminalInfo {
	info := screenInfo(20, 5, screen)
	info.ScreenEndOffset = startOffset + int64(len(screen))
	info.ScreenTimeline = &leapmuxv1.TerminalScreenTimeline{
		Base:        &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 1, Cols: 20, Rows: 5},
		StartOffset: startOffset,
	}
	return info
}

func newTestRunAt(t *testing.T, info *leapmuxv1.TerminalInfo, screenOffset int64) *screenWatch {
	t.Helper()
	w, err := newRunOutputWatch(info, containing(t, "READY"), typedCommand{line: "x", screenOffset: screenOffset})
	require.NoError(t, err)
	t.Cleanup(w.dispose)
	return w
}

// Output can arrive after the CLI read the screen and before the Worker wrote
// the command line. It is older than the command. Output that arrives between
// the write and the start of the watch belongs to the command.
func TestRunOutput_StartsAtTheOffsetOfTheWorker(t *testing.T) {
	t.Parallel()
	const before, between, after = "$ ", "READY 1\r\n", "x\r\nREADY 2\r\n"
	t.Run("in one part", func(t *testing.T) {
		t.Parallel()
		w := newTestRunAt(t, screenRunInfo(0, before), int64(len(before+between)))
		requireOutput(t, w, between+after)
		assert.Equal(t, "READY 2", requireCheck(t, w))
	})
	t.Run("in two parts", func(t *testing.T) {
		t.Parallel()
		w := newTestRunAt(t, screenRunInfo(0, before), int64(len(before+between)))
		requireOutput(t, w, between)
		assert.Empty(t, requireCheck(t, w))
		requireOutput(t, w, after)
		assert.Equal(t, "READY 2", requireCheck(t, w))
	})
}

// A repeated request returns the offset of its first run. The output since then
// counts, also when it scrolled off the screen, and the text before it does not.
func TestRunOutput_FindsTheOutputOfARepeatedRequest(t *testing.T) {
	t.Parallel()
	const before = "READY 0\r\n$ "
	for name, tc := range map[string]struct{ after, want string }{
		"on the screen":                 {"x\r\nREADY 1\r\n$ ", "READY 1"},
		"above the screen":              {"x\r\nREADY 1\r\n" + strings.Repeat("later\r\n", 20), "READY 1"},
		"nowhere, only the old text":    {"x\r\n", ""},
		"nowhere, and no output at all": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTestRunAt(t, screenRunInfo(0, before+tc.after), int64(len(before)))
			assert.Equal(t, tc.want, requireCheck(t, w))
		})
	}
	t.Run("the Worker no longer retains the start", func(t *testing.T) {
		t.Parallel()
		w := newTestRunAt(t, screenRunInfo(5000, "x\r\nREADY 1\r\n"), 100)
		assert.Equal(t, "READY 1", requireCheck(t, w), "all retained output follows the command line")
	})
}

// A watch that reconnects receives the missed output with the sizes of the
// terminal. A resize reflows the old text, and the old text still does not
// count.
func TestRunOutput_ContinuesAcrossAResizeAndAReconnect(t *testing.T) {
	t.Parallel()
	const before = "a long line that ends with READY 1\r\n$ "
	w := newTestRunAt(t, screenRunInfo(0, before), int64(len(before)))
	geometry := func(revision uint64, offset int64, cols uint32) *leapmuxv1.TerminalScreenGeometry {
		return &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: revision, Offset: offset, Cols: cols, Rows: 5}
	}
	requireOutput(t, w, "x\r\n")
	for _, cols := range []uint32{12, 60, 20} {
		require.NoError(t, w.applyLiveScreenGeometry(geometry(w.position.revision+1, w.position.offset, cols)))
		require.Empty(t, requireCheck(t, w), "%d columns", cols)
	}

	const missed = "working\r\nREADY 2"
	start := w.position.offset
	require.NoError(t, w.consumeScreenOutput(&leapmuxv1.TerminalData{
		Data: []byte(missed), EndOffset: start + int64(len(missed)), ReplayComplete: true,
		ScreenTimeline: &leapmuxv1.TerminalScreenTimeline{
			Base:        geometry(w.position.revision, start, 20),
			Changes:     []*leapmuxv1.TerminalScreenGeometry{geometry(w.position.revision+1, start+9, 40)},
			StartOffset: start,
		},
	}, nil))
	assert.Equal(t, "READY 2", requireCheck(t, w))
}

// A restart of the shell replaces the screen. All text of the new shell is
// newer than the command line.
func TestRunOutput_CountsTheScreenOfARestartedShell(t *testing.T) {
	t.Parallel()
	const before = "READY 1\r\n$ "
	w := newTestRunAt(t, screenRunInfo(0, before), int64(len(before)))
	requireOutput(t, w, "x\r\n")
	require.NoError(t, w.applyLiveScreenGeometry(&leapmuxv1.TerminalScreenGeometry{
		Epoch: "restarted", Revision: 1, Offset: w.position.offset, Cols: 20, Rows: 5,
	}))
	assert.Empty(t, requireCheck(t, w))
	requireOutput(t, w, "READY 2")
	assert.Equal(t, "READY 2", requireCheck(t, w))
}

// The mark of an old cell shares its field with the attributes of the
// emulator. An upgrade that uses its bit would hide output or show old text.
func TestShownCellFlag_IsNoAttributeOfTheEmulator(t *testing.T) {
	t.Parallel()
	used := xterm.AttrRGBMask | xterm.AttrCMMask | xterm.BgFlagItalic | xterm.BgFlagDim |
		xterm.BgFlagHasExtended | xterm.BgFlagProtected | xterm.BgFlagOverline
	assert.Zero(t, shownCellFlag&used)

	term := xterm.New(xterm.WithCols(10), xterm.WithRows(2))
	defer term.Dispose()
	// Every attribute that a program can set, on each cell.
	_, err := term.Write([]byte("\x1b[1;2;3;4:3;5;7;8;9;21;53;38;2;255;255;255;48;2;255;255;255;58;2;1;2;3m\x1b[1\"q\x1b]8;;http://x\x07abc"))
	require.NoError(t, err)
	row := term.Buffer().Lines.Get(0)
	for column := range 3 {
		assert.Zero(t, row.GetBg(column)&shownCellFlag)
		markShown(row, column)
		assert.NotZero(t, row.GetBg(column)&shownCellFlag)
	}
	assert.Equal(t, "abc", row.TranslateToString(true, 0, -1), "a mark changes no text")
}

// The text of a line and its cells must agree byte by byte, or a mark hides the
// wrong text: a wide character fills two cells, a combined one holds several
// characters in one cell, and a wide character that does not fit at the end of
// a row leaves that cell empty.
func TestReadRunLine_FindsTheCellOfEachByte(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"plain", "a日本語b", "e\u0301te\u0301 done", "a  b", "👩‍👩‍👧 x", "日本語日本語日本語", "a日本語日本語日本語 e\u0301", "\x1b[5Cgap",
	} {
		em := newTestEmulator(t, 7, 6, text)
		buf := em.term.Buffer()
		want, next := logicalLine(buf, 0, 0)
		line, lineEnd := readRunLine(buf, 0, 0)
		line.findCursor(buf)
		assert.Equal(t, want, line.text)
		assert.Equal(t, next, lineEnd)
		assert.Equal(t, len(want), line.cursor, "the cursor stands behind %q", text)
		for i := 0; i < len(want); {
			cell := line.cellAt(i)
			held := cell.row.GetString(cell.column)
			if held == "" {
				held = " "
			}
			require.Truef(t, strings.HasPrefix(want[i:], held), "byte %d of %q is not in the cell %q", i, want, held)
			i += len(held)
		}
	}
}

// The Worker states where the output of the command starts, so the CLI sends
// that offset from the reply into the watch, and a repeated request finds the
// output of its first run.
func TestTerminalRunWaitOverIPC_StartsAtTheOffsetOfTheReply(t *testing.T) {
	const before, after = "DONE 1\r\n$ ", "x\r\nDONE 2\r\n$ "
	id := fullTestID("term-1")
	w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, before+after))
	offset := int64(len(before))
	w.inputOffset = &offset
	startWatchedTerminalWorker(t, w, id)

	o := runControlText(t, "terminal", "run", id, "x", "--wait", "--text", "DONE", "--request-id", "again")
	require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
	assert.Equal(t, "DONE 2\n", o.Stdout)
}

// The screen still shows the output of the run before, and that run printed
// the same marker. The wait must skip it, skip the echo of the command line,
// and end at the marker of the new run.
func TestTerminalRunWaitOverIPC_IgnoresTheTextFromBeforeTheCommand(t *testing.T) {
	const before = "$ make test; echo DONE 1\r\nDONE 1\r\n$ "
	const after = "make test; echo DONE 2\r\nok\r\nDONE 2\r\n$ "
	for name, condition := range map[string][]string{
		"text":  {"--text", "DONE"},
		"regex": {"--regex", "DONE"},
	} {
		t.Run(name, func(t *testing.T) {
			id := fullTestID("term-1")
			w := newWatchedTerminalWorker(terminalRecord(id, terminalReady, before))
			startWatchedTerminalWorker(t, w, id)
			waitWatch := onWatched(t, w, func(_ *leapmuxv1.WatchEventsRequest) {
				w.push(id, dataEvent(after, int64(len(before)+len(after)), false))
			})

			args := append([]string{"terminal", "run", id, "make test; echo DONE 2", "--wait"}, condition...)
			o := runControlText(t, args...)
			require.Equal(t, cli.ExitOK, o.Code, "stderr: %s", o.Stderr)
			assert.Equal(t, "DONE 2\n", o.Stdout)
			waitWatch()
		})
	}
}
