package computer

import (
	"fmt"
	"strings"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// maxDisplayLabel is the longest name of a display, in characters, that the toolbar has
// room for.
const maxDisplayLabel = 16

// labelDisplays gives each display the short name that a person reads: its own name, or
// its number in the list. A name that is too long or that another display has also does not
// tell two displays apart in the toolbar, and a device path of Windows, such as
// \\.\DISPLAY1, is no name.
func labelDisplays(displays []*leapmuxv1.ComputerDisplay) {
	uses := make(map[string]int, len(displays))
	for _, display := range displays {
		uses[display.GetName()]++
	}
	for i, display := range displays {
		name := display.GetName()
		if name == "" || uses[name] > 1 || utf8.RuneCountInString(name) > maxDisplayLabel || strings.HasPrefix(name, `\\.\`) {
			name = fmt.Sprintf("Display %d", i+1)
		}
		display.Label = name
	}
}

// ShownDisplay is the display that the session of a physical desktop shows.
type ShownDisplay struct {
	TabID  string
	UserID userid.UserID
	// Label is the name of the display in the toolbar.
	Label string
}

// reportDisplayLocked tells OnDisplay which display a physical desktop shows now. The
// display of a virtual desktop is always the same one, and its name says nothing.
func (m *Manager) reportDisplayLocked(s *computerSession) {
	if m.cfg.OnDisplay == nil || s.mode != leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL {
		return
	}
	for _, display := range s.displays {
		if display.GetDisplayId() == s.activeDisplayID {
			shown := ShownDisplay{TabID: s.tabID, UserID: s.userID, Label: display.GetLabel()}
			m.callHookLocked(func() { m.cfg.OnDisplay(shown) })
			return
		}
	}
}
