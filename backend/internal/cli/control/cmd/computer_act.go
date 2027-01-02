package cmd

import (
	"errors"
	"iter"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/computeraction"
)

const computerTargetHelp = `Give a ref from snapshot or ocr such as "e5" or "@e5", a part of a line from ocr such as "e5:Save As", or "<x>,<y>" coordinates (combine with --shot <id> for shot-indexed coordinates).`

// computerLinePartPattern matches a ref with a part of the text of its line, "e5:Save As".
var computerLinePartPattern = regexp.MustCompile(`^@?(e[0-9]+):(.*\S.*)$`)

// A command of this file can receive secret text at the wrong place, so no usage
// error repeats a value of the command line.

type computerActionBuilder func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error)

func parseComputerPoint(raw string) (float64, float64, error) {
	xRaw, yRaw, _ := strings.Cut(strings.TrimSpace(raw), ",")
	x, xErr := parseComputerNumber(xRaw)
	y, yErr := parseComputerNumber(yRaw)
	if xErr != nil || yErr != nil {
		return 0, 0, cli.Usagef(`give "<x>,<y>" with two numbers, such as "120,48"`)
	}
	return x, y, nil
}

// parseComputerRef reads a ref, "e5" or "@e5", and returns it without the "@".
func parseComputerRef(raw string) (string, error) {
	match := browserRefPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return "", cli.Usagef(`give a ref from snapshot or ocr, such as "e5" or "@e5"`)
	}
	return match[1], nil
}

func parseComputerNumber(raw string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, strconv.ErrSyntax
	}
	return v, nil
}

func parseComputerSize(raw string) (float64, float64, error) {
	wRaw, hRaw, _ := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), "x")
	w, wErr := parseComputerNumber(wRaw)
	h, hErr := parseComputerNumber(hRaw)
	if wErr != nil || hErr != nil || w <= 0 || h <= 0 {
		return 0, 0, cli.Usagef(`give "<w>x<h>" with two positive numbers, such as "1280x800"`)
	}
	return w, h, nil
}

// computerModifierNames holds each accepted name of a modifier key.
var computerModifierNames = map[string]leapmuxv1.ComputerModifier{
	"ctrl": computerControl, "control": computerControl, "control_l": computerControl,
	"alt": computerAlt, "option": computerAlt, "opt": computerAlt, "alt_l": computerAlt,
	"shift": computerShift, "shift_l": computerShift,
	"meta": computerMeta, "super": computerMeta, "command": computerMeta, "cmd": computerMeta, "win": computerMeta, "super_l": computerMeta,
}

const (
	computerControl = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_CONTROL
	computerAlt     = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_ALT
	computerShift   = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_SHIFT
	computerMeta    = leapmuxv1.ComputerModifier_COMPUTER_MODIFIER_META
)

// appendComputerModifiers adds the modifiers that names state, each one once. It reports
// false for an unknown name.
func appendComputerModifiers(modifiers []leapmuxv1.ComputerModifier, names iter.Seq[string]) ([]leapmuxv1.ComputerModifier, bool) {
	for name := range names {
		modifier, known := computerModifierNames[strings.ToLower(strings.TrimSpace(name))]
		if !known {
			return nil, false
		}
		if !slices.Contains(modifiers, modifier) {
			modifiers = append(modifiers, modifier)
		}
	}
	return modifiers, true
}

// computerModifiersFlag adds the modifiers of --modifiers to the ones that a chord holds.
func computerModifiersFlag(inv *cli.Invocation, modifiers []leapmuxv1.ComputerModifier) ([]leapmuxv1.ComputerModifier, error) {
	names := strings.FieldsFuncSeq(strings.TrimSpace(stringFlag(inv, "modifiers")), func(r rune) bool { return r == ',' || r == '+' })
	modifiers, known := appendComputerModifiers(modifiers, names)
	if !known {
		return nil, cli.Usagef("--modifiers takes alt, ctrl, meta, and shift")
	}
	return modifiers, nil
}

// parseComputerChord splits a chord such as "Ctrl+S" into its key and its modifiers,
// because an action holds one key. The key can be "+" or a space.
func parseComputerChord(raw string) (string, []leapmuxv1.ComputerModifier, error) {
	names := strings.Split(raw, "+")
	held, key := names[:len(names)-1], names[len(names)-1]
	if before, found := strings.CutSuffix(strings.TrimSpace(raw), "+"); found && (before == "" || strings.HasSuffix(before, "+")) {
		// The last "+" is the key: "+" alone, or "Ctrl++".
		held, key = names[:len(names)-2], "+"
	}
	if key != " " {
		key = strings.TrimSpace(key)
	}
	if key == "" && len(held) == 0 {
		return "", nil, cli.Usagef("the key is empty")
	}
	modifiers, known := appendComputerModifiers(nil, slices.Values(held))
	if !known || key == "" || strings.ContainsFunc(key, unicode.IsControl) {
		return "", nil, cli.Usagef(`give one key, such as "Enter" or "s", or a chord, such as "Ctrl+S"`)
	}
	return key, modifiers, nil
}

// addComputerPointerFlags adds the flags of an action that presses a mouse button.
func addComputerPointerFlags(fs *pflag.FlagSet) {
	fs.String("button", "left", "mouse button: left, right, or middle")
	cli.SetEnum(fs, "button", "left", "right", "middle")
	fs.String("modifiers", "", `modifier keys to hold, joined by "," or "+", such as "meta,shift"`)
}

// computerPointerFlags reads the flags of addComputerPointerFlags.
func computerPointerFlags(inv *cli.Invocation) (leapmuxv1.ComputerMouseButton, []leapmuxv1.ComputerModifier, error) {
	var button leapmuxv1.ComputerMouseButton
	switch strings.ToLower(strings.TrimSpace(stringFlag(inv, "button"))) {
	case "left":
		button = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_LEFT
	case "right":
		button = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_RIGHT
	case "middle":
		button = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_MIDDLE
	default:
		return button, nil, cli.Usagef("--button must be left, right, or middle")
	}
	modifiers, err := computerModifiersFlag(inv, nil)
	return button, modifiers, err
}

// computerCoordinates is what the flags of addComputerPointFlags state about a point.
type computerCoordinates struct {
	shotID, space string
}

// computerCoordinateFlags reads the flags of addComputerPointFlags. It refuses a
// combination that the companion would read differently from what it states.
func computerCoordinateFlags(inv *cli.Invocation) (computerCoordinates, error) {
	c := computerCoordinates{
		shotID: strings.TrimSpace(stringFlag(inv, computerShotFlag)),
		space:  strings.TrimSpace(stringFlag(inv, computerCoordSpaceFlag)),
	}
	switch c.space {
	case "", "shot", "logical", "normalized":
	default:
		return c, cli.Usagef("--%s must be shot, logical, or normalized", computerCoordSpaceFlag)
	}
	if c.shotID != "" && c.space != "" && c.space != "shot" {
		return c, cli.Usagef("--%s already selects the coordinate space shot; leave out --%s", computerShotFlag, computerCoordSpaceFlag)
	}
	if c.shotID == "" && c.space == "shot" {
		return c, cli.Usagef("the coordinate space shot needs --%s", computerShotFlag)
	}
	if c.shotID != "" {
		c.space = "shot"
	}
	return c, nil
}

// refuseWithoutPoint refuses the flags of a point for an action that has none.
func (c computerCoordinates) refuseWithoutPoint() error {
	if c.space == "" {
		return nil
	}
	return cli.Usagef(`--%s and --%s apply only to an "<x>,<y>" point`, computerShotFlag, computerCoordSpaceFlag)
}

func (c computerCoordinates) target(x, y float64) *leapmuxv1.ComputerTarget {
	switch c.space {
	case "shot":
		return computeraction.InShot(c.shotID, x, y)
	case "normalized":
		return computeraction.Normalized(x, y)
	default:
		return computeraction.At(x, y)
	}
}

// parseComputerTarget reads a ref, a part of a line, or a point.
func parseComputerTarget(raw string, coordinates computerCoordinates) (*leapmuxv1.ComputerTarget, error) {
	if ref, err := parseComputerRef(raw); err == nil {
		return computeraction.Ref(ref), coordinates.refuseWithoutPoint()
	}
	if part := computerLinePartPattern.FindStringSubmatch(strings.TrimSpace(raw)); part != nil {
		return computeraction.LinePart(part[1], strings.TrimSpace(part[2])), coordinates.refuseWithoutPoint()
	}
	x, y, err := parseComputerPoint(raw)
	if err != nil {
		return nil, cli.Usagef("the target is not valid. %s", computerTargetHelp)
	}
	return coordinates.target(x, y), nil
}

func runComputerAction(inv *cli.Invocation, word string, build computerActionBuilder) (computerActionResult, error) {
	expectApp, err := computerExpectFlag(inv, computerExpectAppFlag)
	if err != nil {
		return computerActionResult{}, err
	}
	expectWindow, err := computerExpectFlag(inv, computerExpectWindowFlag)
	if err != nil {
		return computerActionResult{}, err
	}
	gen, err := computerGenerationFlagValue(inv)
	if err != nil {
		return computerActionResult{}, err
	}
	var focusTimeout time.Duration
	if word == "app_run" {
		if boolFlag(inv, "wait-focused") {
			focusTimeout, err = browserDurationFlag(inv, "timeout", computerMaxWaitTimeout)
			if err != nil {
				return computerActionResult{}, err
			}
		} else if inv.Changed("timeout") {
			return computerActionResult{}, cli.Usagef("--timeout needs --wait-focused")
		}
	}
	var cc *computerCall
	if inv.Changed("name") || inv.Changed("from-name") || inv.Changed("to-name") {
		cc, err = openComputerCall(inv, computerLimit(computerActionTimeout+focusTimeout))
		if err != nil {
			return computerActionResult{}, err
		}
		defer cc.close()
		inv, gen, err = cc.resolveTargets(inv, gen)
		if err != nil {
			return computerActionResult{}, err
		}
	}
	action, err := build(inv)
	if err != nil {
		return computerActionResult{}, err
	}
	action.ExpectApp = expectApp
	action.ExpectWindow = expectWindow
	if cc == nil {
		cc, err = openComputerCall(inv, computerLimit(computerActionTimeout+focusTimeout))
		if err != nil {
			return computerActionResult{}, err
		}
		defer cc.close()
	}
	var before *leapmuxv1.ComputerSnapshot
	if boolFlag(inv, "diff") {
		prior, err := cc.diffSnapshot(gen, true)
		if err != nil {
			return computerActionResult{}, err
		}
		gen, before = prior.GetSessionGeneration(), prior.GetSnapshot()
	}
	resp, err := cc.act(&leapmuxv1.ActOnComputerRequest{
		SessionGeneration: gen,
		Actions:           []*leapmuxv1.ComputerAction{action},
		StopOnError:       true,
	})
	if failure, ok := errors.AsType[*cli.Error](err); ok && word == "type" && computerInterrupted(err) {
		// A part of a long text can have arrived, and the message says how much.
		return computerActionResult{}, failure.WithRetryDisabled()
	}
	if err != nil {
		return computerActionResult{}, err
	}
	result := computerActionResultOf(cc.tabID, word, resp)
	if focusTimeout > 0 {
		reply, err := cc.wait(&leapmuxv1.WaitForComputerRequest{ExpectedSessionGeneration: resp.GetSessionGeneration(), TimeoutMs: uint32(focusTimeout.Milliseconds()), Focused: true, Condition: &leapmuxv1.WaitForComputerRequest_App{App: path.Base(inv.Args[0])}})
		if err != nil {
			return computerActionResult{}, cli.FromError(err).WithHint("The program already started. Check windows before starting it again.").WithRetryDisabled()
		}
		if !reply.GetMatched() {
			failure := cli.Newf(cli.CodeTimeout, "The program started but did not receive focus within %s.", focusTimeout)
			if w := reply.GetFocusedWindow(); w != nil {
				failure = failure.WithHint("The focused application is %q. Its window title is %q.", w.GetAppName(), w.GetTitle())
			}
			return computerActionResult{}, failure
		}
		result.Window = computerFocusView(reply.GetFocusedWindow())
	}
	if before != nil {
		after, err := cc.diffSnapshot(resp.GetSessionGeneration(), false)
		if err != nil {
			result.Diff = &computerChanges{Notice: "The action ran. The next snapshot is unavailable. Check the screen before repeating the action."}
		} else {
			result.Diff = compareComputerSnapshots(before, after.GetSnapshot())
		}
	}
	return result, nil
}

// computerActionLeaf builds a command that sends one action. word is the action in the
// output. It comes from the command, because hover and move send the same event.
func computerActionLeaf(word string, l cli.Leaf, build computerActionBuilder) *cobra.Command {
	l.Mutates = true
	if word == "click" || word == "fill" {
		// A batch invokes run. Keep the examples of this leaf executable on their own.
		l.Long = l.Short + ".\n\nTo fill and click in one batch, use \"leapmux computer run\". " +
			computerBatchExample.Comment + "\n\n`" + computerBatchExample.Command + "`"
	}
	flags := l.Flags
	l.Flags = func(fs *pflag.FlagSet) {
		if flags != nil {
			flags(fs)
		}
		addComputerActionFlags(fs)
		fs.Bool("diff", false, "show only controls that appeared, disappeared or changed")
	}
	l.Run = func(inv *cli.Invocation) (any, error) {
		return runComputerAction(inv, word, build)
	}
	return computerLeaf(l)
}

type computerPointerVerb int

const (
	computerClick computerPointerVerb = iota
	computerDoubleClick
	computerHover
)

func newComputerPointerLeaf(verb computerPointerVerb) *cobra.Command {
	word, short, example := "click", "Click a UI element or coordinate", "leapmux computer click e1"
	switch verb {
	case computerDoubleClick:
		word, short, example = "dblclick", "Double-click a UI element or coordinate", "leapmux computer dblclick e1"
	case computerHover:
		word, short, example = "hover", "Move the pointer over a UI element or coordinate", "leapmux computer hover e1"
	case computerClick:
	}
	return computerActionLeaf(word, cli.Leaf{
		Use:        word + " [target]",
		Short:      short,
		Args:       map[string]string{"target": computerTargetHelp},
		Examples:   []cli.Example{{Command: example}},
		SignedArgs: true,
		Flags: func(fs *pflag.FlagSet) {
			addComputerNameFlags(fs, "")
			if verb != computerHover {
				addComputerPointerFlags(fs)
			}
			addComputerPointFlags(fs)
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		coordinates, err := computerCoordinateFlags(inv)
		if err != nil {
			return nil, err
		}
		target, err := parseComputerTarget(inv.Arg("target"), coordinates)
		if err != nil {
			return nil, err
		}
		if verb == computerHover {
			return computeraction.Input(computeraction.Move(target)), nil
		}
		button, modifiers, err := computerPointerFlags(inv)
		if err != nil {
			return nil, err
		}
		count := uint32(1)
		if verb == computerDoubleClick {
			count = 2
		}
		return computeraction.Click(target, button, count, modifiers...), nil
	})
}

func newComputerMoveLeaf() *cobra.Command {
	return computerActionLeaf("move", cli.Leaf{
		Use:   "move <point>",
		Short: "Move the pointer to <x>,<y>",
		Args:  map[string]string{"point": `Coordinates "<x>,<y>" (optionally with --shot <id>).`},
		Examples: []cli.Example{
			{Command: "leapmux computer move 320,240"},
		},
		SignedArgs: true,
		Flags:      addComputerPointFlags,
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		x, y, err := parseComputerPoint(inv.Arg("point"))
		if err != nil {
			return nil, err
		}
		coordinates, err := computerCoordinateFlags(inv)
		if err != nil {
			return nil, err
		}
		return computeraction.Input(computeraction.Move(coordinates.target(x, y))), nil
	})
}

func newComputerDragLeaf() *cobra.Command {
	return computerActionLeaf("drag", cli.Leaf{
		Use:   "drag [from] [to]",
		Short: "Press at <from>, drag to <to>, and release",
		Args: map[string]string{
			"from": `Start ref or point. Omit with --from-name.`,
			"to":   `End ref or point. Omit with --to-name.`,
		},
		Examples: []cli.Example{
			{Command: "leapmux computer drag 100,100 300,200"},
			{Command: "leapmux computer drag e1 e2"},
			{Command: "leapmux computer drag --from-name Amber --to-name Sent"},
		},
		SignedArgs: true,
		Flags: func(fs *pflag.FlagSet) {
			addComputerPointerFlags(fs)
			addComputerNameFlags(fs, "from-")
			addComputerNameFlags(fs, "to-")
			addComputerPointFlags(fs)
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		coordinates, err := computerCoordinateFlags(inv)
		if err != nil {
			return nil, err
		}
		hasPoint := false
		endpoint := func(raw string) (*leapmuxv1.ComputerTarget, error) {
			if x, y, err := parseComputerPoint(raw); err == nil {
				hasPoint = true
				return coordinates.target(x, y), nil
			}
			return parseComputerTarget(raw, computerCoordinates{})
		}
		from, err := endpoint(inv.Arg("from"))
		if err != nil {
			return nil, err
		}
		to, err := endpoint(inv.Arg("to"))
		if err != nil {
			return nil, err
		}
		if !hasPoint {
			if err := coordinates.refuseWithoutPoint(); err != nil {
				return nil, err
			}
		}
		button, modifiers, err := computerPointerFlags(inv)
		if err != nil {
			return nil, err
		}
		return computeraction.Drag(from, to, button, modifiers...), nil
	})
}

func newComputerScrollLeaf() *cobra.Command {
	return computerActionLeaf("scroll", cli.Leaf{
		Use:   "scroll <delta>",
		Short: "Scroll by <dx>,<dy> at the current pointer or --at target",
		Args: map[string]string{
			"delta": `Distance "<dx>,<dy>" in pixels of the desktop, such as "0,240". A positive value scrolls right and down. Linux turns the wheel only once for each 40 pixels, so use at least 40 there.`,
		},
		Examples: []cli.Example{
			{Comment: "Scroll down.", Command: "leapmux computer scroll 0,240"},
			{Comment: "Scroll up in a list.", Command: "leapmux computer scroll 0,-240 --at e5"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerNameFlags(fs, "")
			fs.String("at", "", "optional target to scroll at: a ref, a part of a line such as e5:Inbox, or a <x>,<y> point")
			addComputerPointFlags(fs)
		},
		SignedArgs: true,
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		dx, dy, err := parseComputerPoint(inv.Args[len(inv.Args)-1])
		if err != nil {
			return nil, err
		}
		coordinates, err := computerCoordinateFlags(inv)
		if err != nil {
			return nil, err
		}
		at := strings.TrimSpace(stringFlag(inv, "at"))
		if inv.Changed("name") {
			at = inv.Args[0]
		}
		if at == "" {
			// Without a target, the wheel turns at the pointer.
			return computeraction.Input(computeraction.Scroll(nil, dx, dy)), coordinates.refuseWithoutPoint()
		}
		target, err := parseComputerTarget(at, coordinates)
		if err != nil {
			return nil, err
		}
		return computeraction.Input(computeraction.Scroll(target, dx, dy)), nil
	})
}

// readComputerTextInput reads text from --stdin or the positional "text"
// argument without ever echoing or embedding the text in errors or logs.
func readComputerTextInput(inv *cli.Invocation, useStdin bool) (string, error) {
	hasPos := inv.HasArg("text")
	if useStdin && hasPos {
		return "", cli.Usagef("--stdin cannot be combined with a positional text argument")
	}
	if useStdin {
		data, err := readStdinGuarded(inv.Stdin)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	if !hasPos {
		return "", cli.Usagef("give text as an argument or pass --stdin")
	}
	return inv.Arg("text"), nil
}

func newComputerFillLeaf() *cobra.Command {
	return computerActionLeaf("fill", cli.Leaf{
		Use:   "fill [ref] [text]",
		Short: "Focus a text field by ref and set its text (never logs or echoes input text)",
		Args: map[string]string{
			"ref":  `An element ref from snapshot, such as "e2".`,
			"text": "Text to enter. Use YYYY-MM-DD, YYYY-MM, HH:MM or YYYY-MM-DDTHH:MM only on a verified browser field. Other layouts need individual keys. Omit with --stdin.",
		},
		Examples: []cli.Example{
			{Command: `leapmux computer fill e2 "hello world"`},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerNameFlags(fs, "")
			fs.Bool("stdin", false, "read text from standard input instead of an argument")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		ref, err := parseComputerRef(inv.Arg("ref"))
		if err != nil {
			return nil, err
		}
		text, err := readComputerTextInput(inv, boolFlag(inv, "stdin"))
		if err != nil {
			return nil, err
		}
		return computeraction.Fill(computeraction.Ref(ref), text), nil
	})
}

func newComputerTypeLeaf() *cobra.Command {
	return computerActionLeaf("type", cli.Leaf{
		Use:   "type [text]",
		Short: "Type text into the focused element (never logs or echoes input text)",
		Args: map[string]string{
			"text": "Text to type. Omit when passing --stdin.",
		},
		Examples: []cli.Example{
			{Command: `leapmux computer type "hello"`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("stdin", false, "read text from standard input instead of an argument")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		text, err := readComputerTextInput(inv, boolFlag(inv, "stdin"))
		if err != nil {
			return nil, err
		}
		return computeraction.Input(computeraction.Type(text)), nil
	})
}

func newComputerPressLeaf() *cobra.Command {
	return computerActionLeaf("press", cli.Leaf{
		Use:   "press <key>",
		Short: "Press a key or key chord",
		Args:  map[string]string{"key": `Key name such as "Enter", "Tab", "Escape", or "s", or a chord such as "Ctrl+S".`},
		Examples: []cli.Example{
			{Command: "leapmux computer press Enter"},
			{Command: "leapmux computer press Ctrl+S"},
			{Command: "leapmux computer press s --modifiers meta"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("modifiers", "", `modifier keys to hold, joined by "," or "+", such as "meta,shift"`)
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		key, modifiers, err := parseComputerChord(inv.Arg("key"))
		if err != nil {
			return nil, err
		}
		if modifiers, err = computerModifiersFlag(inv, modifiers); err != nil {
			return nil, err
		}
		return computeraction.Input(computeraction.Press(key, modifiers...)), nil
	})
}

func newComputerMenuLeaf() *cobra.Command {
	return computerActionLeaf("menu", cli.Leaf{
		Use:   "menu <path>",
		Short: `Activate an application menu item (separate levels with ">", e.g. "File>Save")`,
		Args:  map[string]string{"path": `Menu path separated by ">", such as "File>Save".`},
		Examples: []cli.Example{
			{Command: `leapmux computer menu "File>Save"`},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		raw := strings.TrimSpace(inv.Arg("path"))
		var segments []string
		for part := range strings.SplitSeq(raw, ">") {
			p := strings.TrimSpace(part)
			if p != "" {
				segments = append(segments, p)
			}
		}
		if len(segments) == 0 {
			return nil, cli.Usagef(`give a menu path separated by ">", such as "File>Save"`)
		}
		return computeraction.Menu(segments...), nil
	})
}

func newComputerAppCommand() *cobra.Command {
	return cli.Group("app", "Open, run, focus, or quit an application in the Computer session",
		newComputerAppVerbLeaf("open", "Launch or open an application", computeraction.AppOpen),
		newComputerAppRunLeaf(),
		newComputerAppVerbLeaf("focus", "Bring an application to the front", computeraction.AppFocus),
		newComputerAppVerbLeaf("quit", "Quit an application gracefully", computeraction.AppQuit),
	)
}

func newComputerAppVerbLeaf(verb, short string, action func(app string) *leapmuxv1.ComputerAction) *cobra.Command {
	examples := []cli.Example{{Command: "leapmux computer app " + verb + " TextEdit"}}
	if verb == "open" {
		examples = append(examples, cli.Example{Comment: "Open Clock on Windows if installed.", Command: `leapmux computer app open 'Microsoft.WindowsAlarms_8wekyb3d8bbwe!App'`})
	}
	return computerActionLeaf("app_"+verb, cli.Leaf{
		Use:      verb + " <app>",
		Short:    short,
		Args:     map[string]string{"app": "Application name or bundle/desktop id."},
		Examples: examples,
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		app := strings.TrimSpace(inv.Arg("app"))
		if app == "" {
			return nil, cli.Usagef("the application name is empty")
		}
		return action(app), nil
	})
}

func newComputerAppRunLeaf() *cobra.Command {
	return computerActionLeaf("app_run", cli.Leaf{
		Use: "run [flags] -- <program> [arg...]",
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("wait-focused", false, "wait for the program name in the focused application name or ID on Linux")
			fs.Duration("timeout", computerDefaultWaitTimeout, "limit --wait-focused to this duration, at most 2m")
		},
		Short: "Run a program on a Linux desktop",
		Long: `Run a program on the desktop of the Computer session. macOS and Windows refuse
it.

The program starts in your home directory on the Worker, so give an absolute path
for a program that is not on PATH. The command returns when the program opens a
window, and after 2 seconds at the latest. LeapMux keeps no output of the program.

On a virtual desktop, the program has its own empty settings and ends with the
desktop. On a physical desktop, it has your settings and keeps running.`,
		Args: map[string]string{
			"program": "Program on the Worker: a name on PATH, or an absolute path.",
			"arg":     "Argument of the program. The log of the Worker holds only the name of the program.",
		},
		Examples: []cli.Example{
			{Command: "leapmux computer app run -- gnome-calculator"},
			{Command: `leapmux computer app run -- "$PWD/target/debug/myapp" --demo`},
			{Comment: "Keep the output of the program.", Command: `leapmux computer app run -- sh -c 'exec myapp > /tmp/myapp.log 2>&1'`},
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		if inv.Args[0] == "" {
			return nil, cli.Usagef("the program is empty")
		}
		return computeraction.AppRun(inv.Args...), nil
	})
}

func computerWindowID(inv *cli.Invocation) (string, error) {
	id := strings.TrimSpace(inv.Arg("window-id"))
	if id == "" {
		return "", cli.Usagef("the window id is empty")
	}
	return id, nil
}

func newComputerWindowCommand() *cobra.Command {
	return cli.Group("window", "Focus, move, resize, or close a window in the Computer session",
		computerActionLeaf("window_focus", cli.Leaf{
			Use:   "focus <window-id>",
			Short: "Focus a window by id",
			Args:  map[string]string{"window-id": `Window id from "leapmux computer windows".`},
			Examples: []cli.Example{
				{Command: "leapmux computer window focus w1"},
			},
		}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
			wid, err := computerWindowID(inv)
			if err != nil {
				return nil, err
			}
			return computeraction.WindowFocus(wid), nil
		}),
		computerActionLeaf("window_move", cli.Leaf{
			Use:   "move <window-id> <point>",
			Short: "Move a window to <x>,<y>",
			Args: map[string]string{
				"window-id": `Window id from "leapmux computer windows".`,
				"point":     `Target top-left coordinates "<x>,<y>".`,
			},
			Examples: []cli.Example{
				{Command: "leapmux computer window move w1 100,80"},
			},
			SignedArgs: true,
		}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
			wid, err := computerWindowID(inv)
			if err != nil {
				return nil, err
			}
			x, y, err := parseComputerPoint(inv.Arg("point"))
			if err != nil {
				return nil, err
			}
			return computeraction.WindowMove(wid, x, y), nil
		}),
		computerActionLeaf("window_resize", cli.Leaf{
			Use:   "resize <window-id> <size>",
			Short: "Resize a window to <w>x<h>",
			Args: map[string]string{
				"window-id": `Window id from "leapmux computer windows".`,
				"size":      `Target size "<w>x<h>", such as "1280x800".`,
			},
			Examples: []cli.Example{
				{Command: "leapmux computer window resize w1 1280x800"},
			},
		}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
			wid, err := computerWindowID(inv)
			if err != nil {
				return nil, err
			}
			w, h, err := parseComputerSize(inv.Arg("size"))
			if err != nil {
				return nil, err
			}
			return computeraction.WindowResize(wid, w, h), nil
		}),
		computerActionLeaf("window_close", cli.Leaf{
			Use:         "close <window-id>",
			Short:       "Close a window by id",
			Destructive: true,
			Args:        map[string]string{"window-id": `Window id from "leapmux computer windows".`},
			Examples: []cli.Example{
				{Command: "leapmux computer window close w1"},
			},
		}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
			wid, err := computerWindowID(inv)
			if err != nil {
				return nil, err
			}
			return computeraction.WindowClose(wid), nil
		}),
	)
}

func newComputerClipboardWriteLeaf() *cobra.Command {
	return computerActionLeaf("clipboard_write", cli.Leaf{
		Use:   "write [text]",
		Short: "Write plain text to the Computer session clipboard (never logs or echoes input text)",
		Args: map[string]string{
			"text": "Text to copy to the clipboard. Omit when passing --stdin.",
		},
		Examples: []cli.Example{
			{Command: `leapmux computer clipboard write "build-123"`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("stdin", false, "read clipboard text from standard input instead of an argument")
		},
	}, func(inv *cli.Invocation) (*leapmuxv1.ComputerAction, error) {
		text, err := readComputerTextInput(inv, boolFlag(inv, "stdin"))
		if err != nil {
			return nil, err
		}
		return computeraction.ClipboardWrite(text), nil
	})
}

func newComputerHandoffLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "handoff <reason>",
		Short: "Pause agent control and ask the user for a step, such as a sign-in",
		Long: `Pause agent control and ask the user for a step, such as a sign-in. Do not read the
screen until control returns.`,
		Mutates: true,
		Args: map[string]string{
			"reason": `What the human should do, such as "Complete login and hand control back".`,
		},
		Examples: []cli.Example{
			{Command: `leapmux computer handoff "Sign in and approve the prompt, then hand back" --wait --timeout 2m`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("wait", false, "wait until the human explicitly hands control back to the agent")
			fs.Duration("timeout", computerMaxWaitTimeout, "with --wait, stop waiting after this long (at most 2m)")
			addComputerTabFlag(fs)
			addComputerGenerationFlag(fs)
		},
		Run: runComputerHandoff,
	})
}

func runComputerHandoff(inv *cli.Invocation) (any, error) {
	reason := strings.TrimSpace(inv.Arg("reason"))
	if reason == "" {
		return nil, cli.Usagef("the handoff reason is empty")
	}
	wait := boolFlag(inv, "wait")
	if inv.Changed("timeout") && !wait {
		return nil, cli.Usagef("--timeout needs --wait")
	}
	gen, err := computerGenerationFlagValue(inv)
	if err != nil {
		return nil, err
	}
	budget := computerActionTimeout
	var timeout time.Duration
	if wait {
		timeout, err = browserDurationFlag(inv, "timeout", computerMaxWaitTimeout)
		if err != nil {
			return nil, err
		}
		budget += timeout + computerWaitMargin
	}
	cc, err := openComputerCall(inv, computerLimit(budget))
	if err != nil {
		return nil, err
	}
	defer cc.close()

	state, err := cc.handOff(gen, reason)
	// A paused session waits for a user already, so --wait then waits for the same
	// handback as after a handoff.
	if err != nil && (!wait || !refusedAsPaused(err)) {
		return nil, err
	}
	res := computerHandoffResult{
		TabID:             cc.tabID,
		SessionGeneration: state.GetSessionGeneration(),
		Reason:            reason,
	}
	if !wait {
		return res, nil
	}
	waited, err := cc.wait(&leapmuxv1.WaitForComputerRequest{
		TimeoutMs: uint32(timeout.Milliseconds()),
		Condition: &leapmuxv1.WaitForComputerRequest_AgentControl{AgentControl: &emptypb.Empty{}},
	})
	if err != nil {
		return nil, err
	}
	if !waited.GetMatched() {
		return nil, cli.Newf(cli.CodeTimeout, "the human did not hand control back within %s", timeout).
			WithHint(`wait again with "leapmux computer wait --agent-control --timeout 2m"`)
	}
	res.Waited = true
	res.SessionGeneration = waited.GetSessionGeneration()
	return res, nil
}

func newComputerRecordCommand() *cobra.Command {
	return cli.Group("record", "Start or stop recording a Computer session",
		newComputerRecordLeaf("start", "record_start", "Start recording a Computer session", true),
		newComputerRecordLeaf("stop", "record_stop", "Stop recording a Computer session", false),
	)
}

func newComputerRecordLeaf(verb, word, short string, active bool) *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:     verb,
		Short:   short,
		Mutates: true,
		Examples: []cli.Example{
			{Command: "leapmux computer record " + verb},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			addComputerGenerationFlag(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			generation, err := computerGenerationFlagValue(inv)
			if err != nil {
				return nil, err
			}
			cc, err := openComputerCall(inv, computerLimit(computerActionTimeout))
			if err != nil {
				return nil, err
			}
			defer cc.close()
			state, err := cc.setRecording(generation, active)
			if err != nil {
				return nil, err
			}
			return computerActionResult{
				TabID:             cc.tabID,
				Action:            word,
				SessionGeneration: state.GetSessionGeneration(),
				Effects:           []computerEffectView{{Status: enumToken(leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED)}},
			}, nil
		},
	})
}
