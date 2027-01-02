// Package computeraction builds the actions of a Computer tab, and gives each one its word.
//
// An action is a message with up to three nested fields, so the command line and the Worker
// write it with the functions of this package.
package computeraction

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Verb is the word of an action in the logs and in the output of a command. It is the name of
// the field that the action sets, with a word of its own for two and three clicks. It is
// empty for an action that this version does not know.
func Verb(action *leapmuxv1.ComputerAction) string {
	if input, ok := action.GetAction().(*leapmuxv1.ComputerAction_Input); ok {
		return InputVerb(input.Input)
	}
	switch action.GetClick().GetClickCount() {
	case 2:
		return "dblclick"
	case 3:
		return "triple_click"
	default:
		return selectedField(action, "action")
	}
}

// InputVerb is the word of an event of the pointer or of the keyboard.
func InputVerb(input *leapmuxv1.ComputerInput) string {
	return selectedField(input, "event")
}

func selectedField(message proto.Message, oneof protoreflect.Name) string {
	reflected := message.ProtoReflect()
	field := reflected.WhichOneof(reflected.Descriptor().Oneofs().ByName(oneof))
	if field == nil {
		return ""
	}
	return string(field.Name())
}

// Ref is the element with a ref of a snapshot, of a text recognition, or of a pick.
func Ref(refID string) *leapmuxv1.ComputerTarget {
	return &leapmuxv1.ComputerTarget{Target: &leapmuxv1.ComputerTarget_RefId{RefId: refID}}
}

// LinePart is a part of a line of a text recognition, such as one word.
func LinePart(refID, text string) *leapmuxv1.ComputerTarget {
	return &leapmuxv1.ComputerTarget{Target: &leapmuxv1.ComputerTarget_LinePart{LinePart: &leapmuxv1.ComputerLinePart{RefId: refID, Text: text}}}
}

// At is a point in the desktop space.
func At(x, y float64) *leapmuxv1.ComputerTarget {
	return &leapmuxv1.ComputerTarget{Target: &leapmuxv1.ComputerTarget_Desktop{Desktop: &leapmuxv1.ComputerPosition{X: x, Y: y}}}
}

// InShot is a pixel of the image of a screenshot.
func InShot(shotID string, x, y float64) *leapmuxv1.ComputerTarget {
	return &leapmuxv1.ComputerTarget{Target: &leapmuxv1.ComputerTarget_Shot{Shot: &leapmuxv1.ComputerShotPosition{ShotId: shotID, X: x, Y: y}}}
}

// Normalized is a point of the active display, from 0 to 1000 on each axis.
func Normalized(x, y float64) *leapmuxv1.ComputerTarget {
	return &leapmuxv1.ComputerTarget{Target: &leapmuxv1.ComputerTarget_Normalized{Normalized: &leapmuxv1.ComputerPosition{X: x, Y: y}}}
}

// Input is an action with one event of the pointer or of the keyboard.
func Input(input *leapmuxv1.ComputerInput) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_Input{Input: input}}
}

// Move moves the pointer. It drags while a button is down.
func Move(target *leapmuxv1.ComputerTarget) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_Move{Move: target}}
}

// MouseDown presses a button, and keeps it down.
func MouseDown(target *leapmuxv1.ComputerTarget, button leapmuxv1.ComputerMouseButton, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_MouseDown{MouseDown: &leapmuxv1.ComputerButtonInput{Target: target, Button: button, Modifiers: modifiers}}}
}

// MouseUp releases a button.
func MouseUp(target *leapmuxv1.ComputerTarget, button leapmuxv1.ComputerMouseButton, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_MouseUp{MouseUp: &leapmuxv1.ComputerButtonInput{Target: target, Button: button, Modifiers: modifiers}}}
}

// Scroll turns the wheel. A nil target scrolls at the pointer.
func Scroll(target *leapmuxv1.ComputerTarget, deltaX, deltaY float64, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_Scroll{Scroll: &leapmuxv1.ComputerScroll{Target: target, DeltaX: deltaX, DeltaY: deltaY, Modifiers: modifiers}}}
}

// Press presses and releases one key.
func Press(key string, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_Press{Press: keyInput(key, modifiers)}}
}

// KeyDown presses one key, and keeps it down.
func KeyDown(key string, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_KeyDown{KeyDown: keyInput(key, modifiers)}}
}

// KeyUp releases one key.
func KeyUp(key string, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_KeyUp{KeyUp: keyInput(key, modifiers)}}
}

func keyInput(key string, modifiers []leapmuxv1.ComputerModifier) *leapmuxv1.ComputerKeyInput {
	return &leapmuxv1.ComputerKeyInput{Key: key, Modifiers: modifiers}
}

// Type enters a text into the focused element.
func Type(text string) *leapmuxv1.ComputerInput {
	return &leapmuxv1.ComputerInput{Event: &leapmuxv1.ComputerInput_Type{Type: text}}
}

// Click clicks count times with a button.
func Click(target *leapmuxv1.ComputerTarget, button leapmuxv1.ComputerMouseButton, count uint32, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_Click{Click: &leapmuxv1.ComputerClick{Target: target, Button: button, ClickCount: count, Modifiers: modifiers}}}
}

// Drag presses a button at one point, and releases it at another one.
func Drag(from, to *leapmuxv1.ComputerTarget, button leapmuxv1.ComputerMouseButton, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_Drag{Drag: &leapmuxv1.ComputerDrag{From: from, To: to, Button: button, Modifiers: modifiers}}}
}

// Fill replaces the text of a field.
func Fill(target *leapmuxv1.ComputerTarget, text string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_Fill{Fill: &leapmuxv1.ComputerFill{Target: target, Text: text}}}
}

// ClipboardWrite replaces the text of the clipboard.
func ClipboardWrite(text string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_ClipboardWrite{ClipboardWrite: text}}
}

// Menu selects an item of a menu. Each item is one level.
func Menu(items ...string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_Menu{Menu: &leapmuxv1.ComputerMenuPath{Items: items}}}
}

// AppOpen starts an application, or shows it when it runs already.
func AppOpen(app string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_AppOpen{AppOpen: app}}
}

// AppFocus gives the focus to an application.
func AppFocus(app string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_AppFocus{AppFocus: app}}
}

// AppQuit ends an application.
func AppQuit(app string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_AppQuit{AppQuit: app}}
}

// AppRun starts a program with its arguments.
func AppRun(args ...string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_AppRun{AppRun: &leapmuxv1.ComputerCommand{Args: args}}}
}

// WindowFocus gives the focus to a window.
func WindowFocus(windowID string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_WindowFocus{WindowFocus: windowID}}
}

// WindowMove moves the top left corner of a window to a point of the desktop space.
func WindowMove(windowID string, x, y float64) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_WindowMove{WindowMove: &leapmuxv1.ComputerWindowMove{WindowId: windowID, Position: &leapmuxv1.ComputerPosition{X: x, Y: y}}}}
}

// WindowResize changes the size of a window, in units of the desktop space.
func WindowResize(windowID string, width, height float64) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_WindowResize{WindowResize: &leapmuxv1.ComputerWindowResize{WindowId: windowID, Width: width, Height: height}}}
}

// WindowClose closes a window.
func WindowClose(windowID string) *leapmuxv1.ComputerAction {
	return &leapmuxv1.ComputerAction{Action: &leapmuxv1.ComputerAction_WindowClose{WindowClose: windowID}}
}
