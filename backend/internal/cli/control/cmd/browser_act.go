package cmd

import (
	"cmp"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// browserLocatorHelp states the forms of a <loc> argument.
const browserLocatorHelp = `Give a snapshot ref such as "e5" or "@e5", "css=<selector>" for the first match of a CSS selector in the main frame, or "<x>,<y>" for a point in CSS pixels of the viewport.`

// browserRefPattern matches a ref, "e5", with an optional "@" before it.
var browserRefPattern = regexp.MustCompile(`^@?(e[0-9]+)$`)

// parseBrowserRef reads a ref: "e5" or "@e5". It returns the ref without the
// "@".
func parseBrowserRef(raw string) (string, error) {
	match := browserRefPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return "", cli.Usagef(`give a ref from a snapshot, such as "e5" or "@e5"`)
	}
	return match[1], nil
}

// parseBrowserLocator reads a <loc>: a ref, "css=<selector>", or "<x>,<y>".
func parseBrowserLocator(raw string) (*leapmuxv1.BrowserLocator, error) {
	value := strings.TrimSpace(raw)
	if selector, ok := strings.CutPrefix(value, "css="); ok {
		selector = strings.TrimSpace(selector)
		if selector == "" {
			return nil, cli.Usagef(`"css=" needs a CSS selector after the "="`)
		}
		return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: selector}}, nil
	}
	if match := browserRefPattern.FindStringSubmatch(value); match != nil {
		return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: match[1]}}, nil
	}
	if xRaw, yRaw, ok := strings.Cut(value, ","); ok {
		x, xErr := parseBrowserCoordinate(xRaw)
		y, yErr := parseBrowserCoordinate(yRaw)
		if xErr != nil || yErr != nil {
			return nil, cli.Usagef(`give "<x>,<y>" with two numbers of 0 or more, such as "120,48"`)
		}
		return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: x, Y: y}}}, nil
	}
	// The value can be the text of fill in the wrong place, so no error repeats it.
	return nil, cli.Usagef(`give an element: a ref such as "e5", "css=<selector>", or "<x>,<y>"`)
}

// parseBrowserCoordinate reads one coordinate of a point: a finite number of
// 0 or more.
func parseBrowserCoordinate(raw string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, strconv.ErrRange
	}
	return v, nil
}

// optionalBrowserLocator reads the locator of the flag name, or returns nil
// when the command line omits the flag.
func optionalBrowserLocator(inv *cli.Invocation, name string) (*leapmuxv1.BrowserLocator, error) {
	if !inv.Changed(name) {
		return nil, nil
	}
	loc, err := parseBrowserLocator(stringFlag(inv, name))
	if usage, ok := errors.AsType[*cli.Error](err); ok {
		return nil, cli.Usagef("--%s: %s", name, usage.Message)
	}
	return loc, err
}

// browserModifierBits holds the CDP Input bit of each modifier key.
var browserModifierBits = map[string]int32{
	"alt":     1,
	"ctrl":    2,
	"control": 2,
	"meta":    4,
	"shift":   8,
}

// parseBrowserModifiers reads --modifiers: modifier keys joined by "," or
// "+", such as "ctrl,shift". It returns the CDP Input bit mask.
func parseBrowserModifiers(raw string) (int32, error) {
	var mask int32
	for part := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == ',' || r == '+' }) {
		bit, ok := browserModifierBits[strings.ToLower(strings.TrimSpace(part))]
		if !ok {
			return 0, cli.Usagef("--modifiers takes alt, ctrl, meta, and shift")
		}
		mask |= bit
	}
	return mask, nil
}

// browserMouseButtons maps --button to its proto value.
var browserMouseButtons = map[string]leapmuxv1.BrowserMouseButton{
	"left":   leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT,
	"middle": leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_MIDDLE,
	"right":  leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT,
}

// nonNegativeIntFlag reads the int32 flag name and refuses a negative value.
// The Worker applies the upper limit that the protocol states.
func nonNegativeIntFlag(inv *cli.Invocation, name string) (int32, error) {
	v, err := inv.Command.Flags().GetInt32(name)
	if err != nil {
		return 0, cli.Wrap(cli.CodeUsage, err, "read --"+name)
	}
	if v < 0 {
		return 0, cli.Usagef("--%s must be 0 or more", name)
	}
	return v, nil
}

// browserActionBuilder builds the ActOnBrowser request of one action leaf from
// its arguments. It runs before any connection opens, so a usage error sends
// nothing.
type browserActionBuilder func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error)

// runBrowserAction runs one action leaf: it builds the request, sends it to
// ActOnBrowser under the action deadline and returns the target and effects.
func runBrowserAction(inv *cli.Invocation, build browserActionBuilder) (browserActionResult, error) {
	expectURL, err := browserExpectURL(inv)
	if err != nil {
		return browserActionResult{}, err
	}
	req, err := build(inv)
	if err != nil {
		return browserActionResult{}, err
	}
	req.ExpectUrlPrefix = expectURL

	b, err := openBrowserCall(inv, browserLimit(browserActionTimeout))
	if err != nil {
		return browserActionResult{}, err
	}
	defer b.close()
	// A guarded page operation supplies the page that it will select or close.
	if pageID := req.GetTarget().GetPageId(); pageID != "" {
		b.target.PageId = pageID
	}
	resp, err := b.act(req)
	if err != nil {
		return browserActionResult{}, err
	}
	return browserActionResultOf(resp), nil
}

// browserActionLeaf builds an action leaf whose result is the target and the
// effects of the action.
func browserActionLeaf(l cli.Leaf, build browserActionBuilder) *cobra.Command {
	l.Mutates = true
	flags := l.Flags
	l.Flags = func(fs *pflag.FlagSet) {
		if flags != nil {
			flags(fs)
		}
		addBrowserActionFlags(fs)
	}
	l.Run = func(inv *cli.Invocation) (any, error) {
		result, err := runBrowserAction(inv, build)
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	return browserLeaf(l)
}

func newBrowserGotoLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "goto <url>",
		Short: "Navigate the page to a URL",
		Args: map[string]string{
			"url": `An http or https URL, or "about:blank".`,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser goto http://localhost:5173/settings"},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		url := strings.TrimSpace(inv.Arg("url"))
		if url == "" {
			return nil, cli.Usagef("the URL is empty")
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: url}}, nil
	})
}

// browserHistoryShort holds the summary of each history leaf.
var browserHistoryShort = map[leapmuxv1.BrowserHistoryStep]string{
	leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK:    "Go back one page in the history of the page",
	leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD: "Go forward one page in the history of the page",
	leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD:  "Reload the page",
}

// newBrowserHistoryLeaf builds `back`, `forward`, or `reload`.
func newBrowserHistoryLeaf(verb string, step leapmuxv1.BrowserHistoryStep) *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   verb,
		Short: browserHistoryShort[step],
		Examples: []cli.Example{
			{Command: "leapmux browser " + verb},
		},
	}, func(*cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: step}}, nil
	})
}

// browserPointerVerb is one of the leaves that point at an element.
type browserPointerVerb int

const (
	browserClick browserPointerVerb = iota
	browserDoubleClick
	browserHover
)

// newBrowserPointerLeaf builds `click`, `dblclick`, or `hover`.
func newBrowserPointerLeaf(verb browserPointerVerb) *cobra.Command {
	use, short, example := "click", "Click an element", "leapmux browser click e5"
	switch verb {
	case browserDoubleClick:
		use, short, example = "dblclick", "Double-click an element", "leapmux browser dblclick e5"
	case browserHover:
		use, short, example = "hover", "Move the pointer over an element", "leapmux browser hover css=nav.menu"
	case browserClick:
	}
	return browserActionLeaf(cli.Leaf{
		Use:   use + " <loc>",
		Short: short,
		Args:  map[string]string{"loc": browserLocatorHelp},
		Examples: []cli.Example{
			{Command: example},
		},
		Flags: func(fs *pflag.FlagSet) {
			// A hover presses no button, so it takes no --button.
			if verb != browserHover {
				fs.String("button", "left", "mouse button to press")
				cli.SetEnum(fs, "button", "left", "middle", "right")
			}
			fs.String("modifiers", "", `modifier keys to hold, joined by "," or "+": alt, ctrl, meta, shift`)
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		loc, err := parseBrowserLocator(inv.Arg("loc"))
		if err != nil {
			return nil, err
		}
		modifiers, err := parseBrowserModifiers(stringFlag(inv, "modifiers"))
		if err != nil {
			return nil, err
		}
		pointer := &leapmuxv1.BrowserPointerAction{Locator: loc, Modifiers: modifiers}
		if verb == browserHover {
			return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: pointer}}, nil
		}
		button, ok := browserMouseButtons[stringFlag(inv, "button")]
		if !ok {
			return nil, cli.Usagef("--button must be one of left, middle, right")
		}
		pointer.Button = button
		pointer.ClickCount = 1
		if verb == browserDoubleClick {
			pointer.ClickCount = 2
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: pointer}}, nil
	})
}

func newBrowserFillLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "fill <loc> [text]",
		Short: "Replace the text of a field",
		Long: `Replace the text of a field.

fill focuses the element, selects its content, and inserts the text, so an
empty text clears the field. With --stdin, it reads the text from standard
input, exactly as given, instead of from the argument.`,
		Args: map[string]string{
			"loc":  browserLocatorHelp,
			"text": "The text of the field; an empty text clears it. Leave it out with --stdin.",
		},
		Examples: []cli.Example{
			{Command: `leapmux browser fill e3 "ada@example.com"`},
			{Comment: "Fill a text area with the content of a file.", Command: "leapmux browser fill e7 --stdin < notes.txt"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("stdin", false, "read the text from standard input")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		loc, err := parseBrowserLocator(inv.Arg("loc"))
		if err != nil {
			return nil, err
		}
		fromStdin := boolFlag(inv, "stdin")
		var text string
		switch {
		case fromStdin && inv.HasArg("text"):
			return nil, cli.Usagef("give the text as an argument or with --stdin, not both")
		case fromStdin:
			data, err := readStdinGuarded(inv.Stdin)
			if err != nil {
				return nil, err
			}
			text = string(data)
		case inv.HasArg("text"):
			text = inv.Arg("text")
		default:
			return nil, cli.Usagef("give the text to fill").
				WithHint(`pass "" to clear the field, or --stdin to read the text`)
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{
			Fill: &leapmuxv1.BrowserFillAction{Locator: loc, Text: text},
		}}, nil
	})
}

func newBrowserTypeLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "type <text>",
		Short: "Type text key by key into the focused element, or into an element",
		Args: map[string]string{
			"text": "The text to type.",
		},
		Examples: []cli.Example{
			{Command: `leapmux browser type "hello world" --into e3`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("into", "", "element to focus first: a ref, \"css=<selector>\", or \"<x>,<y>\" (default: the focused element)")
			fs.Int32("delay-ms", 0, "pause between keys in milliseconds; 0 types at once")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		text := inv.Arg("text")
		if text == "" {
			return nil, cli.Usagef("the text is empty")
		}
		loc, err := optionalBrowserLocator(inv, "into")
		if err != nil {
			return nil, err
		}
		delay, err := nonNegativeIntFlag(inv, "delay-ms")
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{
			Type: &leapmuxv1.BrowserTypeAction{Locator: loc, Text: text, DelayMs: delay},
		}}, nil
	})
}

func newBrowserPressLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "press <keys>",
		Short: "Press a key or a key chord on the focused element, or on an element",
		Args: map[string]string{
			"keys": `One key or a chord, such as "Enter", "Control+A", "Shift+Tab", or "Meta+K".`,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser press Enter"},
			{Comment: "Select all the text of a field.", Command: "leapmux browser press Control+A --on e3"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("on", "", "element to focus first: a ref, \"css=<selector>\", or \"<x>,<y>\" (default: the focused element)")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		keys := strings.TrimSpace(inv.Arg("keys"))
		if keys == "" {
			return nil, cli.Usagef("the keys are empty")
		}
		loc, err := optionalBrowserLocator(inv, "on")
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{
			Press: &leapmuxv1.BrowserPressAction{Locator: loc, Keys: keys},
		}}, nil
	})
}

func newBrowserSelectLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "select <loc> <value>...",
		Short: "Select options of a <select> element by value or label",
		Args: map[string]string{
			"loc":   browserLocatorHelp,
			"value": "The value or the label of an option; give several for a multiple select.",
		},
		Examples: []cli.Example{
			{Command: "leapmux browser select e9 dark"},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		loc, err := parseBrowserLocator(inv.Arg("loc"))
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{
			Select: &leapmuxv1.BrowserSelectAction{Locator: loc, Values: inv.Variadic("value")},
		}}, nil
	})
}

// newBrowserCheckLeaf builds `check` when checked is true, and `uncheck`
// otherwise.
func newBrowserCheckLeaf(checked bool) *cobra.Command {
	use, short := "check", "Check a checkbox or a radio button"
	if !checked {
		use, short = "uncheck", "Clear a checkbox"
	}
	return browserActionLeaf(cli.Leaf{
		Use:   use + " <loc>",
		Short: short,
		Args:  map[string]string{"loc": browserLocatorHelp},
		Examples: []cli.Example{
			{Command: "leapmux browser " + use + " e4"},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		loc, err := parseBrowserLocator(inv.Arg("loc"))
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{
			Check: &leapmuxv1.BrowserCheckAction{Locator: loc, Checked: checked},
		}}, nil
	})
}

// browserDefaultScrollY is the scroll of `scroll` without --dx and --dy, in
// CSS pixels.
const browserDefaultScrollY = 600

func newBrowserScrollLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "scroll [loc]",
		Short: "Scroll the page, or the element under a locator",
		Args:  map[string]string{"loc": "The element to scroll over (default: the center of the viewport). " + browserLocatorHelp},
		Examples: []cli.Example{
			{Command: "leapmux browser scroll"},
			{Comment: "Scroll a list up by 300 pixels.", Command: "leapmux browser scroll e12 --dy -300"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Float64("dx", 0, "pixels to scroll right; a negative value scrolls left")
			fs.Float64("dy", 0, "pixels to scroll down; a negative value scrolls up (default: 600 when neither --dx nor --dy is given)")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		var loc *leapmuxv1.BrowserLocator
		if inv.HasArg("loc") {
			var err error
			if loc, err = parseBrowserLocator(inv.Arg("loc")); err != nil {
				return nil, err
			}
		}
		dx, err := floatFlag(inv, "dx")
		if err != nil {
			return nil, err
		}
		dy, err := floatFlag(inv, "dy")
		if err != nil {
			return nil, err
		}
		if !inv.Changed("dx") && !inv.Changed("dy") {
			dy = browserDefaultScrollY
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{
			Scroll: &leapmuxv1.BrowserScrollAction{Locator: loc, DeltaX: dx, DeltaY: dy},
		}}, nil
	})
}

func newBrowserDragLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "drag <from> <to>",
		Short: "Drag an element and drop it on another element or point",
		Args: map[string]string{
			"from": "The element to drag. " + browserLocatorHelp,
			"to":   "The element or the point to drop it on. " + browserLocatorHelp,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser drag e14 e20"},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		from, err := parseBrowserLocator(inv.Arg("from"))
		if err != nil {
			return nil, err
		}
		to, err := parseBrowserLocator(inv.Arg("to"))
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{
			Drag: &leapmuxv1.BrowserDragAction{From: from, To: to},
		}}, nil
	})
}

func newBrowserUploadLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "upload <loc> <path>...",
		Short: "Give files to a file input",
		Long: `Give files to a file input.

The paths are files on the Worker that hosts the browser. An agent can
upload only when it runs on that Worker, and only from its working
directory. Inside a LeapMux tab, a relative path starts at the current
directory. Outside a tab, give absolute paths on the Worker's filesystem.`,
		Args: map[string]string{
			"loc":  browserLocatorHelp,
			"path": "A file on the Worker that hosts the browser tab.",
		},
		Examples: []cli.Example{
			{Command: "leapmux browser upload e11 ./fixtures/avatar.png"},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		loc, err := parseBrowserLocator(inv.Arg("loc"))
		if err != nil {
			return nil, err
		}
		paths, err := browserUploadPaths(inv.Variadic("path"))
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{
			Upload: &leapmuxv1.BrowserUploadAction{Locator: loc, Paths: paths},
		}}, nil
	})
}

// browserUploadPaths returns the absolute path of each path that `upload`
// gives. Inside a LeapMux tab, the command runs on the Worker's machine, so a
// relative path starts at the current directory. Outside a tab, the CLI can
// run on another machine than the Worker, so a relative path would identify a
// file there; it is refused. Cross-OS absolute paths (POSIX or Windows) keep
// their spelling so a CLI on one OS can address files on a Worker of another.
func browserUploadPaths(raw []string) ([]string, error) {
	inTab := os.Getenv(controlenv.SocketVariable) != ""
	out := make([]string, 0, len(raw))
	for _, path := range raw {
		if strings.TrimSpace(path) == "" {
			return nil, cli.Usagef("a path is empty")
		}
		if isRemoteAbsolutePath(path) {
			// A spelling that uses the other OS's separator is already the
			// Worker's form; Clean would rewrite it to this host's separators
			// and break the path there. A native spelling is cleaned so
			// `sub/../a.png` reaches the Worker as `a.png`.
			if strings.ContainsRune(path, foreignPathSeparator()) {
				out = append(out, path)
			} else {
				out = append(out, filepath.Clean(path))
			}
			continue
		}
		if filepath.IsAbs(path) {
			out = append(out, filepath.Clean(path))
			continue
		}
		if !inTab {
			return nil, cli.Usagef("a path is not absolute").
				WithHint("outside a LeapMux tab, give absolute paths on the Worker")
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, cli.Wrap(cli.CodeUsage, err, "resolve "+path)
		}
		out = append(out, abs)
	}
	return out, nil
}

// foreignPathSeparator is the path separator of the OS that is not this host.
func foreignPathSeparator() rune {
	if runtime.GOOS == "windows" {
		return '/'
	}
	return '\\'
}

// isRemoteAbsolutePath reports whether p is an absolute POSIX or Windows path
// (drive-letter with separator, or UNC share) regardless of the CLI host OS.
func isRemoteAbsolutePath(p string) bool {
	if strings.HasPrefix(p, "/") || (strings.HasPrefix(p, `\\`) && len(p) > 2) {
		return true
	}
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return false
}

func newBrowserDialogCommand() *cobra.Command {
	return cli.Group("dialog", "Answer the JavaScript dialog of the page: alert, confirm, prompt, or beforeunload",
		browserActionLeaf(cli.Leaf{
			Use:   "accept",
			Short: "Accept the open dialog, with the text of a prompt",
			Examples: []cli.Example{
				{Command: "leapmux browser dialog accept"},
				{Comment: "Answer a prompt.", Command: `leapmux browser dialog accept --text "Ada"`},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("text", "", "the answer of a prompt dialog")
			},
		}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
			return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{
				Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true, PromptText: stringFlag(inv, "text")},
			}}, nil
		}),
		browserActionLeaf(cli.Leaf{
			Use:   "dismiss",
			Short: "Dismiss the open dialog",
			Examples: []cli.Example{
				{Command: "leapmux browser dialog dismiss"},
			},
		}, func(*cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
			return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{
				Dialog: &leapmuxv1.BrowserDialogAnswer{},
			}}, nil
		}),
	)
}

func newBrowserEvalLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "eval <expression>",
		Short: "Run a JavaScript expression in the page and print its result as JSON",
		Args: map[string]string{
			"expression": "A JavaScript expression. With --on, el is the element.",
		},
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux browser eval document.title"},
			{Comment: "Read a property of an element.", Command: "leapmux browser eval el.validationMessage --on e3"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("on", "", "element that el refers to: a ref, \"css=<selector>\", or \"<x>,<y>\"")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		expression := inv.Arg("expression")
		if strings.TrimSpace(expression) == "" {
			return nil, cli.Usagef("the expression is empty")
		}
		loc, err := optionalBrowserLocator(inv, "on")
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{
			Eval: &leapmuxv1.BrowserEvalAction{Expression: expression, Element: loc},
		}}, nil
	})
}

func newBrowserViewportLeaf() *cobra.Command {
	return browserActionLeaf(cli.Leaf{
		Use:   "viewport <size>",
		Short: "Set the size of the viewport of the browser tab",
		Args: map[string]string{
			"size": `The width and the height in CSS pixels, such as "1280x800".`,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser viewport 390x844 --scale 3"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Float64("scale", 0, "device scale factor; 0 keeps the default of 1")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
		width, height, err := parseBrowserViewportSize(inv.Arg("size"))
		if err != nil {
			return nil, err
		}
		scale, err := floatFlag(inv, "scale")
		if err != nil {
			return nil, err
		}
		if scale < 0 {
			return nil, cli.Usagef("--scale must be 0 or more")
		}
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{
			Viewport: &leapmuxv1.BrowserViewport{Width: width, Height: height, DeviceScaleFactor: scale},
		}}, nil
	})
}

// parseBrowserViewportSize reads "<width>x<height>", two positive integers.
func parseBrowserViewportSize(raw string) (int32, int32, error) {
	wRaw, hRaw, ok := strings.Cut(strings.TrimSpace(raw), "x")
	if ok {
		w, wErr := strconv.ParseInt(wRaw, 10, 32)
		h, hErr := strconv.ParseInt(hRaw, 10, 32)
		if wErr == nil && hErr == nil && w > 0 && h > 0 {
			return int32(w), int32(h), nil
		}
	}
	return 0, 0, cli.Usagef(`give "<width>x<height>" in CSS pixels, such as "1280x800"`)
}

func newBrowserHandoffLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "handoff <message>",
		Short: "Hand a browser tab to the user with a message, such as to sign in",
		Long: `Hand a browser tab to the user with a message, such as to sign in.

handoff gives the user control and shows the message in the Browser tab. Use
it for sign-ins and CAPTCHAs. Until the user hands the tab back, commands
that drive the page fail with exit code 5. You can still inspect and record
the page if you have access.

The network inspector redacts the values of the Cookie, Set-Cookie,
Authorization, and Proxy-Authorization headers. It does not redact the bodies
of requests and responses, so "leapmux browser network show --bodies" can save
a password that the page sent. Do not read the bodies of a sign-in.

With --wait, handoff waits until the user hands the tab back, up to --timeout.
When the timeout passes first, it exits with code 6, and the user still
controls the tab; run "leapmux browser wait" with --agent-control to wait
again.`,
		Mutates: true,
		Args: map[string]string{
			"message": `What the user should do, such as "Sign in to GitHub, then hand the tab back".`,
		},
		Examples: []cli.Example{
			{Command: `leapmux browser handoff "Sign in to GitHub, then hand the tab back" --wait --timeout 2m`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("wait", false, "wait until the user hands the browser tab back")
			fs.Duration("timeout", browserMaxWaitTimeout, "with --wait, stop waiting after this long, such as 90s; at most 2m")
			for _, name := range []string{"wait", "timeout"} {
				cli.SetFlagGroup(fs, name, "Wait")
			}
			addBrowserTabFlag(fs)
		},
		Run: runBrowserHandoff,
	})
}

// runBrowserHandoff hands the browser tab to the user, and with --wait waits
// until the user hands it back. Every flag is checked before the hand-off: a
// wait that failed after the hand-off would leave the tab with the user and
// the command failed.
func runBrowserHandoff(inv *cli.Invocation) (any, error) {
	message := strings.TrimSpace(inv.Arg("message"))
	if message == "" {
		return nil, cli.Usagef("the message is empty").
			WithHint(`tell the user what to do, such as "Sign in to GitHub, then hand the tab back"`)
	}
	wait := boolFlag(inv, "wait")
	if inv.Changed("timeout") && !wait {
		return nil, cli.Usagef("--timeout needs --wait")
	}
	budget := browserActionTimeout
	var timeout time.Duration
	if wait {
		var err error
		if timeout, err = browserDurationFlag(inv, "timeout", browserMaxWaitTimeout); err != nil {
			return nil, err
		}
		budget += timeout + browserWaitMargin
	}
	b, err := openBrowserCall(inv, browserLimit(budget))
	if err != nil {
		return nil, err
	}
	defer b.close()
	return b.handoff(message, wait, timeout)
}

// handoff hands the browser tab of b to the user with message, and with wait,
// waits up to timeout until the user hands it back. Both calls go through the
// untimed lane (invokeIn), so only the deadline of the session limits them.
func (b *browserCall) handoff(message string, wait bool, timeout time.Duration) (browserHandoffResult, error) {
	resp, err := b.act(&leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: message}},
	})
	if err != nil {
		return browserHandoffResult{}, err
	}
	result := browserHandoffResult{Target: browserTargetViewOf(resp.GetTarget()), Message: message}
	if !wait {
		return result, nil
	}
	// The wait addresses the tab of the hand-off by its id, so it cannot wait
	// on another browser tab that became the default in the meantime.
	back := *b
	back.target = &leapmuxv1.BrowserTarget{TabId: cmp.Or(resp.GetTarget().GetTabId(), b.target.GetTabId())}
	waited, err := back.wait(&leapmuxv1.WaitForBrowserRequest{
		TimeoutMs: int32(timeout.Milliseconds()),
		Condition: &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true},
	})
	if err != nil {
		return browserHandoffResult{}, err
	}
	if !waited.GetMet() {
		return browserHandoffResult{}, cli.Newf(cli.CodeTimeout, "the user did not hand the browser tab back within %s", timeout).
			WithHint(`the user still controls the browser tab; wait again with "leapmux browser wait --agent-control --timeout 2m"`)
	}
	result.Waited = true
	result.ElapsedMS = waited.GetElapsedMs()
	return result, nil
}

func newBrowserRecordCommand() *cobra.Command {
	return cli.Group("record", "Record a browser tab, and list its recordings",
		newBrowserRecordLeaf(leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START),
		newBrowserRecordLeaf(leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP),
		browserLeaf(cli.Leaf{
			Use:   "list",
			Short: "List the recordings of a browser tab",
			Long: `List the recordings of a browser tab, oldest first: the id of each one, its
start, its length or that it still runs, its frames, and its size. The user
plays a recording in the browser tab.`,
			Examples: []cli.Example{
				{Command: "leapmux browser record list"},
			},
			Flags: addBrowserTabFlag,
			Run: func(inv *cli.Invocation) (any, error) {
				resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Recordings{
					Recordings: &leapmuxv1.BrowserRecordingsQuery{},
				}})
				if err != nil {
					return nil, err
				}
				return browserRecordingListOf(resp), nil
			},
		}),
	)
}

func newBrowserWindowCommand() *cobra.Command {
	return cli.Group("window", "Show or hide the window of a browser tab on the Worker's display",
		newBrowserWindowLeaf(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW),
		newBrowserWindowLeaf(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE),
	)
}

// browserWindowRefusal is the part of the help of `window show` and `window
// hide` that states who may run them.
const browserWindowRefusal = `Only the user can show or hide the window. Run this command outside a tab,
where it acts as you. Inside an agent tab or a terminal tab, the Worker refuses
it with exit code 3.`

// newBrowserWindowLeaf builds `window show` or `window hide`.
func newBrowserWindowLeaf(op leapmuxv1.BrowserWindowOperation) *cobra.Command {
	verb, short, done := "show", "Show the window of a browser tab's active page", "shown"
	long := `Show the window of a browser tab's active page on the display of the Worker's
machine, so the user can watch the page there. The window opens where it was
when it was last hidden, and it follows the active page. While an agent
controls the browser tab, the window ignores input until the user takes
control.

A browser that runs without windows refuses the command with exit code 5 (see
--browser-window in the Worker's browser options).

` + browserWindowRefusal
	if op == leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE {
		verb, short, done = "hide", "Hide the window of a browser tab", "hidden"
		long = `Hide the shown window of a browser tab: the window is minimized, and the page
keeps running.

` + browserWindowRefusal
	}
	return browserLeaf(cli.Leaf{
		Use:     verb,
		Short:   short,
		Long:    long,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux browser window " + verb + " --tab 4cbb3f34"},
		},
		Flags: addBrowserTabFlag,
		Run: func(inv *cli.Invocation) (any, error) {
			result, err := runBrowserAction(inv, func(*cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
				return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Window{
					Window: &leapmuxv1.BrowserWindowAction{Operation: op},
				}}, nil
			})
			if err != nil {
				return nil, err
			}
			return browserWindowResult{browserActionResult: result, Window: done}, nil
		},
	})
}

// newBrowserRecordLeaf builds `record start` or `record stop`.
func newBrowserRecordLeaf(op leapmuxv1.BrowserRecordOperation) *cobra.Command {
	verb, short, done := "start", "Start recording a browser tab", "started"
	long := `Start recording a browser tab.

The Worker stores each frame of the browser tab that differs from the frame
before it, until "leapmux browser record stop", the close of the tab, or the
stop of the Worker. While LeapMux Computer Use encodes the recording as video, the
recording also ends when LeapMux Computer Use ends. The user can play the recording
in the browser tab, and "leapmux browser record list" lists the recordings. The
recordings of a Worker share a quota: when a frame of your recording does not
fit, the Worker removes a finished recording that an agent started, or else
stops your recording.`
	if op == leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP {
		verb, short, done = "stop", "Stop the recording of a browser tab", "stopped"
		long = `Stop the recording of a browser tab.

An agent may not stop a recording that the user started; the command then
exits with code 5.`
	}
	return browserLeaf(cli.Leaf{
		Use:     verb,
		Short:   short,
		Long:    long,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux browser record " + verb},
		},
		Flags: addBrowserTabFlag,
		Run: func(inv *cli.Invocation) (any, error) {
			result, err := runBrowserAction(inv, func(*cli.Invocation) (*leapmuxv1.ActOnBrowserRequest, error) {
				return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{
					Record: &leapmuxv1.BrowserRecordAction{Operation: op},
				}}, nil
			})
			if err != nil {
				return nil, err
			}
			return browserRecordResult{browserActionResult: result, Recording: done}, nil
		},
	})
}
