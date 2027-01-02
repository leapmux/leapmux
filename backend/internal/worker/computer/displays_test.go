package computer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestADisplayHasItsOwnNameOrItsNumberAsItsLabel(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ names, labels []string }{
		"no display":                             {nil, nil},
		"short names of Linux":                   {[]string{"eDP-1", "HDMI-1"}, []string{"eDP-1", "HDMI-1"}},
		"a display without a name":               {[]string{""}, []string{"Display 1"}},
		"the longest name, and one letter more":  {[]string{"1234567890123456", "12345678901234567"}, []string{"1234567890123456", "Display 2"}},
		"a limit in characters and not in bytes": {[]string{"외장 모니터 외장 모니터 외장"}, []string{"외장 모니터 외장 모니터 외장"}},
		"two displays of one model":              {[]string{"LG HDR 4K", "Built-in", "LG HDR 4K"}, []string{"Display 1", "Built-in", "Display 3"}},
		"device paths of Windows":                {[]string{`\\.\DISPLAY1`, `\\.\DISPLAY5`}, []string{"Display 1", "Display 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var displays []*leapmuxv1.ComputerDisplay
			for _, name := range tc.names {
				displays = append(displays, &leapmuxv1.ComputerDisplay{Name: name})
			}
			labelDisplays(displays)
			var labels []string
			for _, display := range displays {
				labels = append(labels, display.GetLabel())
			}
			assert.Equal(t, tc.labels, labels)
		})
	}
}

func TestAPhysicalDesktopReportsEachDisplayThatItShows(t *testing.T) {
	t.Parallel()
	shown := make(chan ShownDisplay, 8)
	m := newTestManager(t, ManagerConfig{OnDisplay: func(display ShownDisplay) { shown <- display }})
	connectTestCompanion(t, m)
	user := userid.MustNew("user-1")
	_, err := m.OpenSession(t.Context(), SessionOptions{TabID: "virtual", UserID: user, Mode: modeVirtual})
	require.NoError(t, err)
	state, err := m.OpenSession(t.Context(), SessionOptions{TabID: "tab", UserID: user, Mode: modePhysical})
	require.NoError(t, err)
	assert.Equal(t, "Display 2", state.GetDisplays()[1].GetLabel(), "the state gives the label of each display to the toolbar")
	// The virtual desktop started first, and it reported nothing.
	assert.Equal(t, ShownDisplay{TabID: "tab", UserID: user, Label: "Display 1"}, await(t, shown))

	watch := openTestWatch(t, m, "tab", "viewer", fullHDConfig())
	require.Nil(t, watch.ApplyFeedback(t.Context(), "disp-2", nil, nil))
	assert.Equal(t, "Display 2", await(t, shown).Label)
	require.Nil(t, watch.ApplyFeedback(t.Context(), "unplugged", nil, nil))
	shutDown(m)
	assert.Empty(t, shown, "the companion refused the last display, so the old one stays")
}
