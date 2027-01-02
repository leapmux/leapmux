package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

type computerRectView struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func computerRectViewOf(r *leapmuxv1.ComputerRect) computerRectView {
	return computerRectView{X: r.GetX(), Y: r.GetY(), Width: r.GetWidth(), Height: r.GetHeight()}
}

type computerDisplayView struct {
	DisplayID      string  `json:"display_id"`
	Name           string  `json:"name"`
	Primary        bool    `json:"primary"`
	OriginX        int32   `json:"origin_x"`
	OriginY        int32   `json:"origin_y"`
	PhysicalWidth  int32   `json:"physical_width"`
	PhysicalHeight int32   `json:"physical_height"`
	LogicalWidth   float64 `json:"logical_width"`
	LogicalHeight  float64 `json:"logical_height"`
	ScaleFactor    float64 `json:"scale_factor"`
}

func computerDisplayViewOf(d *leapmuxv1.ComputerDisplay) computerDisplayView {
	return computerDisplayView{
		DisplayID:      d.GetDisplayId(),
		Name:           d.GetName(),
		Primary:        d.GetPrimary(),
		OriginX:        d.GetOriginX(),
		OriginY:        d.GetOriginY(),
		PhysicalWidth:  d.GetPhysicalWidth(),
		PhysicalHeight: d.GetPhysicalHeight(),
		LogicalWidth:   d.GetLogicalWidth(),
		LogicalHeight:  d.GetLogicalHeight(),
		ScaleFactor:    d.GetScaleFactor(),
	}
}

// computerViews returns the output form of each message. An empty list prints as [], and
// never as null.
func computerViews[M, V any](messages []M, view func(M) V) []V {
	views := make([]V, 0, len(messages))
	for _, message := range messages {
		views = append(views, view(message))
	}
	return views
}

type computerOpenResult struct {
	TabID        string `json:"tab_id"`
	Mode         string `json:"mode"`
	Controller   string `json:"controller,omitempty"`
	DisplayID    string `json:"display_id,omitempty"`
	BoundAgentID string `json:"bound_agent_id,omitempty"`
	WorkspaceID  string `json:"workspace_id,omitempty"`
	TileID       string `json:"tile_id,omitempty"`
	Position     string `json:"position,omitempty"`
}

func (r computerOpenResult) QuietLines() []string { return []string{r.TabID} }

func (r computerOpenResult) RenderText(w io.Writer) error {
	details := "mode=" + r.Mode
	if r.Controller != "" {
		details += " controller=" + r.Controller
	}
	_, err := fmt.Fprintf(w, "Opened computer tab %s (%s)\n", cli.ShortID(r.TabID), termsanitize.SingleLine(details))
	return err
}

type computerStateView struct {
	TabID             string                `json:"tab_id"`
	Mode              string                `json:"mode"`
	Status            string                `json:"status"`
	Controller        string                `json:"controller"`
	SessionGeneration uint64                `json:"session_generation"`
	BlockedReason     string                `json:"blocked_reason,omitempty"`
	BlockedMessage    string                `json:"blocked_message,omitempty"`
	PrivateEntry      bool                  `json:"private_entry,omitempty"`
	Recording         bool                  `json:"recording,omitempty"`
	RecordingStatus   string                `json:"recording_status,omitempty"`
	ActiveRecordingID string                `json:"active_recording_id,omitempty"`
	ActiveDisplayID   string                `json:"active_display_id,omitempty"`
	BoundAgentID      string                `json:"bound_agent_id,omitempty"`
	LeaseHolderID     string                `json:"lease_holder_id,omitempty"`
	EffectivePolicy   string                `json:"effective_policy,omitempty"`
	LocalOptInCeiling string                `json:"local_opt_in_ceiling,omitempty"`
	HandoffMessage    string                `json:"handoff_message,omitempty"`
	Interruption      string                `json:"interruption,omitempty"`
	Displays          []computerDisplayView `json:"displays,omitempty"`
}

func computerStateViewOf(st *leapmuxv1.ComputerState) computerStateView {
	return computerStateView{
		TabID:             st.GetTabId(),
		Mode:              enumToken(st.GetMode()),
		Status:            enumToken(st.GetStatus()),
		Controller:        enumToken(st.GetController()),
		SessionGeneration: st.GetSessionGeneration(),
		BlockedReason:     enumToken(st.GetBlockedReason()),
		BlockedMessage:    st.GetBlockedMessage(),
		PrivateEntry:      st.GetPrivateEntry(),
		Recording:         st.GetRecording(),
		ActiveRecordingID: st.GetActiveRecordingId(),
		RecordingStatus:   st.GetRecordingStatus(),
		ActiveDisplayID:   st.GetActiveDisplayId(),
		BoundAgentID:      st.GetBoundAgentId(),
		LeaseHolderID:     st.GetLeaseHolderId(),
		EffectivePolicy:   enumToken(st.GetEffectivePolicy()),
		LocalOptInCeiling: enumToken(st.GetLocalOptInCeiling()),
		HandoffMessage:    st.GetHandoffMessage(),
		Interruption:      st.GetInterruption(),
		Displays:          computerViews(st.GetDisplays(), computerDisplayViewOf),
	}
}

func (v computerStateView) QuietLines() []string { return []string{v.TabID} }

func (v computerStateView) RenderText(w io.Writer) error {
	lines := []string{
		fmt.Sprintf("[computer %s mode=%s status=%s controller=%s gen=%d]", computerDefaultTabLabel(v.TabID), v.Mode, v.Status, v.Controller, v.SessionGeneration),
	}
	if v.EffectivePolicy != "" {
		lines = append(lines, fmt.Sprintf("policy: %s (ceiling=%s)", v.EffectivePolicy, v.LocalOptInCeiling))
	}
	if v.BoundAgentID != "" {
		lines = append(lines, "bound agent: "+cli.ShortID(v.BoundAgentID))
	}
	if v.ActiveDisplayID != "" {
		lines = append(lines, "display: "+termsanitize.SingleLine(v.ActiveDisplayID))
	}
	if v.PrivateEntry {
		lines = append(lines, "private entry: active")
	}
	if v.Recording {
		lines = append(lines, "recording: "+termsanitize.SingleLine(v.ActiveRecordingID))
	} else if v.RecordingStatus != "" {
		lines = append(lines, termsanitize.SingleLine(v.RecordingStatus))
	}
	if v.BlockedReason != "" {
		msg := v.BlockedReason
		if v.BlockedMessage != "" {
			msg += ": " + v.BlockedMessage
		}
		lines = append(lines, "blocked: "+termsanitize.SingleLine(msg))
	}
	if v.Interruption != "" {
		lines = append(lines, "interrupted: "+termsanitize.SingleLine(v.Interruption))
	}
	if v.HandoffMessage != "" {
		lines = append(lines, "handoff: "+termsanitize.SingleLine(v.HandoffMessage))
	}
	return writeBrowserLines(w, lines...)
}

type computerSessionListResult struct {
	Sessions []computerStateView `json:"sessions"`
}

func computerSessionListOf(list []*leapmuxv1.ComputerState) computerSessionListResult {
	return computerSessionListResult{Sessions: computerViews(list, computerStateViewOf)}
}

func (r computerSessionListResult) PrimaryListKey() string { return "sessions" }

func (r computerSessionListResult) QuietLines() []string {
	lines := make([]string, 0, len(r.Sessions))
	for _, s := range r.Sessions {
		lines = append(lines, s.TabID)
	}
	return lines
}

func (r computerSessionListResult) RenderText(w io.Writer) error {
	if len(r.Sessions) == 0 {
		_, err := fmt.Fprintln(w, "No active computer sessions.")
		return err
	}
	for _, s := range r.Sessions {
		line := fmt.Sprintf("%s  mode=%-8s status=%-18s controller=%-6s gen=%d", cli.ShortID(s.TabID), s.Mode, s.Status, s.Controller, s.SessionGeneration)
		if s.BoundAgentID != "" {
			line += "  bound=" + cli.ShortID(s.BoundAgentID)
		}
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

type computerAvailabilityView struct {
	PhysicalUnavailableReason string   `json:"physical_unavailable_reason,omitempty"`
	OS                        string   `json:"os"`
	CompanionInstalled        bool     `json:"companion_installed"`
	CompanionConnected        bool     `json:"companion_connected"`
	ScreenRecordingGranted    bool     `json:"screen_recording_granted"`
	AccessibilityGranted      bool     `json:"accessibility_granted"`
	WorkerHasMacOSTCCWarn     bool     `json:"worker_has_macos_tcc_warning"`
	VirtualModeAvailable      bool     `json:"virtual_mode_available"`
	VirtualBackend            string   `json:"virtual_backend,omitempty"`
	HWEncoders                []string `json:"hw_encoders,omitempty"`
	OpenH264Available         bool     `json:"openh264_available"`
	OpenH264DownloadAllowed   bool     `json:"openh264_download_allowed"`
	EffectivePolicy           string   `json:"effective_policy"`
	LocalOptInCeiling         string   `json:"local_opt_in_ceiling"`
	Diagnostics               []string `json:"diagnostics,omitempty"`
	ScreenRecordingHelp       string   `json:"screen_recording_help,omitempty"`
	AccessibilityHelp         string   `json:"accessibility_help,omitempty"`
}

func computerAvailabilityViewOf(a *leapmuxv1.ComputerAvailability) computerAvailabilityView {
	return computerAvailabilityView{
		PhysicalUnavailableReason: a.GetPhysicalUnavailableReason(),
		OS:                        a.GetOs(),
		CompanionInstalled:        a.GetCompanionInstalled(),
		CompanionConnected:        a.GetCompanionConnected(),
		ScreenRecordingGranted:    a.GetScreenRecordingGranted(),
		AccessibilityGranted:      a.GetAccessibilityGranted(),
		WorkerHasMacOSTCCWarn:     a.GetWorkerHasMacosTccWarning(),
		VirtualModeAvailable:      a.GetVirtualModeAvailable(),
		VirtualBackend:            a.GetVirtualBackend(),
		HWEncoders:                a.GetHwEncoders(),
		OpenH264Available:         a.GetOpenh264Available(),
		OpenH264DownloadAllowed:   a.GetOpenh264DownloadAllowed(),
		EffectivePolicy:           enumToken(a.GetEffectivePolicy()),
		LocalOptInCeiling:         enumToken(a.GetLocalOptInCeiling()),
		Diagnostics:               a.GetDiagnostics(),
		ScreenRecordingHelp:       a.GetScreenRecordingHelp(),
		AccessibilityHelp:         a.GetAccessibilityHelp(),
	}
}

// permissionHelp returns what the user must do for each permission that macOS did not give yet.
func (v computerAvailabilityView) permissionHelp() []string {
	return slices.DeleteFunc([]string{v.ScreenRecordingHelp, v.AccessibilityHelp}, func(help string) bool { return help == "" })
}

func (v computerAvailabilityView) RenderText(w io.Writer) error {
	lines := []string{
		fmt.Sprintf("OS: %s  policy=%s (ceiling=%s)", termsanitize.SingleLine(v.OS), v.EffectivePolicy, v.LocalOptInCeiling),
		fmt.Sprintf("Companion: installed=%v connected=%v", v.CompanionInstalled, v.CompanionConnected),
		fmt.Sprintf("Permissions: screen_recording=%v accessibility=%v", v.ScreenRecordingGranted, v.AccessibilityGranted),
	}
	if v.PhysicalUnavailableReason != "" {
		lines = append(lines, termsanitize.SingleLine(v.PhysicalUnavailableReason))
	}
	if v.WorkerHasMacOSTCCWarn {
		lines = append(lines, "warning: the Worker binary holds macOS TCC permissions; grant permissions only to the companion app")
	}
	if len(v.HWEncoders) > 0 {
		lines = append(lines, "HW encoders: "+termsanitize.SingleLine(strings.Join(v.HWEncoders, ", ")))
	}
	if v.VirtualModeAvailable {
		lines = append(lines, "Virtual mode: "+termsanitize.SingleLine(v.VirtualBackend))
	}
	for _, d := range slices.Concat(v.Diagnostics, v.permissionHelp()) {
		lines = append(lines, "note: "+termsanitize.SingleLine(d))
	}
	return writeBrowserLines(w, lines...)
}

type computerDisplayListResult struct {
	TabID             string                `json:"tab_id"`
	SessionGeneration uint64                `json:"session_generation"`
	Displays          []computerDisplayView `json:"displays"`
}

func (r computerDisplayListResult) PrimaryListKey() string { return "displays" }

func (r computerDisplayListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Displays))
	for _, d := range r.Displays {
		out = append(out, d.DisplayID)
	}
	return out
}

func (r computerDisplayListResult) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintln(w, computerHeader(r.TabID, r.SessionGeneration)); err != nil {
		return err
	}
	for _, d := range r.Displays {
		primary := ""
		if d.Primary {
			primary = " (primary)"
		}
		if _, err := fmt.Fprintf(w, "%s  %s%s  %dx%d scale=%.2f origin=%d,%d\n",
			termsanitize.SingleLine(d.DisplayID),
			termsanitize.SingleLine(d.Name),
			primary,
			d.PhysicalWidth, d.PhysicalHeight, d.ScaleFactor, d.OriginX, d.OriginY,
		); err != nil {
			return err
		}
	}
	return nil
}

// computerHeader returns the first line of a result: the tab and its generation.
func computerHeader(tabID string, generation uint64) string {
	return fmt.Sprintf("[computer %s gen=%d]", computerDefaultTabLabel(tabID), generation)
}

type computerElementView struct {
	Offscreen bool             `json:"offscreen,omitempty"`
	Parent    string           `json:"parent,omitempty"`
	RefID     string           `json:"ref_id"`
	AppID     string           `json:"app_id,omitempty"`
	AppName   string           `json:"app_name,omitempty"`
	Role      string           `json:"role"`
	Name      string           `json:"name"`
	Value     string           `json:"value,omitempty"`
	Redacted  bool             `json:"redacted,omitempty"`
	Bounds    computerRectView `json:"bounds"`
}

func computerElementViewOf(e *leapmuxv1.ComputerElement) computerElementView {
	value := e.GetValue()
	if e.GetRedacted() {
		value = ""
	}
	return computerElementView{
		Offscreen: e.GetOffscreen(),
		Parent:    e.GetParent(),
		RefID:     e.GetRefId(),
		AppID:     e.GetAppId(),
		AppName:   e.GetAppName(),
		Role:      e.GetRole(),
		Name:      e.GetName(),
		Value:     value,
		Redacted:  e.GetRedacted(),
		Bounds:    computerRectViewOf(e.GetBounds()),
	}
}

type computerSnapshotResult struct {
	TabID             string                `json:"tab_id"`
	SessionGeneration uint64                `json:"session_generation"`
	Text              string                `json:"text"`
	Elements          []computerElementView `json:"elements"`
	// Notice says why elements are missing, and what helps.
	Notice string `json:"notice,omitempty"`
}

func (r computerSnapshotResult) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintln(w, computerHeader(r.TabID, r.SessionGeneration)); err != nil {
		return err
	}
	if strings.TrimSpace(r.Text) != "" {
		if _, err := fmt.Fprintln(w, termsanitize.Text(r.Text)); err != nil {
			return err
		}
		return writeComputerNotice(w, r.Notice)
	}
	for _, el := range r.Elements {
		if _, err := fmt.Fprintf(w, "- [%s] %s %q\n", termsanitize.SingleLine(el.RefID), termsanitize.SingleLine(el.Role), termsanitize.SingleLine(el.Name)); err != nil {
			return err
		}
	}
	return writeComputerNotice(w, r.Notice)
}

// writeComputerNotice writes one line with a remark of the companion about a result, or
// nothing when there is none.
func writeComputerNotice(w io.Writer, notice string) error {
	if notice == "" {
		return nil
	}
	_, err := fmt.Fprintln(w, "note: "+termsanitize.SingleLine(notice))
	return err
}

type computerFindResult struct {
	context           bool
	waited            bool
	TabID             string                `json:"tab_id"`
	SessionGeneration uint64                `json:"session_generation"`
	Query             string                `json:"query"`
	Elements          []computerElementView `json:"matches"`
	// Truncated is true when more elements match than the limit, and when the search ended
	// before it saw each element. An absent match can then still exist.
	Truncated bool `json:"truncated"`
	// Notice says why elements are missing, and what helps.
	Notice string `json:"notice,omitempty"`
}

func (r computerFindResult) PrimaryListKey() string { return "matches" }

func (r computerFindResult) QuietLines() []string {
	out := make([]string, 0, len(r.Elements))
	for _, m := range r.Elements {
		out = append(out, m.RefID)
	}
	return out
}

func (r computerFindResult) RenderText(w io.Writer) error {
	if r.waited && r.Truncated && len(r.Elements) > 0 {
		if err := writeComputerNotice(w, "The search is incomplete. More elements can match."); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, computerHeader(r.TabID, r.SessionGeneration)); err != nil {
		return err
	}
	if len(r.Elements) == 0 {
		message := "No matching elements. An element that is scrolled out of view can be missing here. Scroll to its place, and search again."
		if r.Truncated {
			message = "No element matches so far. The search is incomplete, because it ended before it saw each element."
		}
		if _, err := fmt.Fprintln(w, message); err != nil {
			return err
		}
		return writeComputerNotice(w, r.Notice)
	}
	for _, el := range r.Elements {
		if el.Offscreen {
			if _, err := fmt.Fprint(w, "offscreen "); err != nil {
				return err
			}
		}
		if r.context {
			if _, err := fmt.Fprintf(w, "%s  %s  %q  parent=%q (%.0f,%.0f %.0fx%.0f)", termsanitize.SingleLine(el.RefID), termsanitize.SingleLine(el.Role), el.Name, el.Parent, el.Bounds.X, el.Bounds.Y, el.Bounds.Width, el.Bounds.Height); err != nil {
				return err
			}
			if !el.Redacted && r.Query != "" && strings.Contains(strings.ToLower(el.Value), strings.ToLower(r.Query)) {
				if _, err := fmt.Fprintf(w, " value=%q", el.Value); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
			continue
		}

		if _, err := fmt.Fprintf(w, "%s  %s  %q  app=%s\n", termsanitize.SingleLine(el.RefID), termsanitize.SingleLine(el.Role), termsanitize.SingleLine(el.Name), termsanitize.SingleLine(el.AppName)); err != nil {
			return err
		}
	}
	return writeComputerNotice(w, r.Notice)
}

type computerReadResult struct {
	ValueOnly         bool                `json:"-"`
	Available         bool                `json:"value_available,omitempty"`
	TabID             string              `json:"tab_id"`
	SessionGeneration uint64              `json:"session_generation"`
	Element           computerElementView `json:"element"`
}

func (r computerReadResult) RenderText(w io.Writer) error {
	if r.ValueOnly {
		value := "value unavailable"
		if r.Available && !r.Element.Redacted {
			value = termsanitize.Text(r.Element.Value)
		}
		_, err := fmt.Fprintln(w, value)
		return err
	}
	_, err := fmt.Fprintf(w, "%s\n%s  %s  %q  bounds=(%.0f,%.0f %.0fx%.0f)\n",
		computerHeader(r.TabID, r.SessionGeneration),
		termsanitize.SingleLine(r.Element.RefID),
		termsanitize.SingleLine(r.Element.Role),
		termsanitize.SingleLine(r.Element.Name),
		r.Element.Bounds.X, r.Element.Bounds.Y, r.Element.Bounds.Width, r.Element.Bounds.Height,
	)
	return err
}

type computerScreenshotResult struct {
	TabID             string `json:"tab_id"`
	SessionGeneration uint64 `json:"session_generation"`
	ShotID            string `json:"shot_id"`
	DisplayID         string `json:"display_id,omitempty"`
	Path              string `json:"path"`
	Format            string `json:"format"`
	Width             int32  `json:"width,omitempty"`
	Height            int32  `json:"height,omitempty"`
	Bytes             int    `json:"bytes"`
}

func (r computerScreenshotResult) QuietLines() []string { return []string{r.Path} }

func (r computerScreenshotResult) RenderText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "[computer %s gen=%d shot=%s]\n%s (%dx%d, %d bytes)\n",
		computerDefaultTabLabel(r.TabID), r.SessionGeneration,
		termsanitize.SingleLine(r.ShotID),
		termsanitize.SingleLine(r.Path),
		r.Width, r.Height, r.Bytes,
	)
	return err
}

type computerOCRBlockView struct {
	RefID string `json:"ref_id"`
	Text  string `json:"text"`
	// Confidence keeps the type of the message. As a float64, 0.95 prints as
	// 0.949999988079071.
	Confidence float32 `json:"confidence"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Width      float64 `json:"width"`
	Height     float64 `json:"height"`
}

func computerOCRBlockViewOf(b *leapmuxv1.ComputerTextBlock) computerOCRBlockView {
	return computerOCRBlockView{
		RefID:      b.GetRefId(),
		Text:       b.GetText(),
		Confidence: b.GetConfidence(),
		X:          b.GetBounds().GetX(),
		Y:          b.GetBounds().GetY(),
		Width:      b.GetBounds().GetWidth(),
		Height:     b.GetBounds().GetHeight(),
	}
}

type computerOCRResult struct {
	plain             bool
	TabID             string                 `json:"tab_id"`
	SessionGeneration uint64                 `json:"session_generation"`
	Text              string                 `json:"text"`
	Blocks            []computerOCRBlockView `json:"blocks"`
	// Truncated is true when the time was over before the last line. Without a block, no line
	// was ready in time.
	Truncated bool `json:"truncated"`
}

func (r computerOCRResult) RenderText(w io.Writer) error {
	if r.Truncated && len(r.Blocks) > 0 {
		if err := writeComputerNotice(w, computerIncompleteText+" More text can be on the screen. Try a smaller window."); err != nil {
			return err
		}
	}
	if r.plain {
		if r.Truncated && len(r.Blocks) == 0 {
			return writeComputerNotice(w, computerIncompleteText)
		}
		if len(r.Blocks) == 0 {
			return nil
		}
		_, err := fmt.Fprintln(w, termsanitize.Text(r.Text))
		return err
	}
	if _, err := fmt.Fprintln(w, computerHeader(r.TabID, r.SessionGeneration)); err != nil {
		return err
	}
	if r.Truncated && len(r.Blocks) == 0 {
		// An empty line would look like a screen without text.
		_, err := fmt.Fprintln(w, "The computer could not read a line in time, so this says nothing about the text of the screen. Try again, or make the window smaller.")
		return err
	}
	if _, err := fmt.Fprintln(w, termsanitize.Text(r.Text)); err != nil {
		return err
	}
	return nil
}

// computerIncompleteText says that a text recognition did not read each line.
const computerIncompleteText = "The computer could not read the complete display in time."

type computerAppView struct {
	AppID     string `json:"app_id"`
	Name      string `json:"name"`
	PID       int32  `json:"pid"`
	Frontmost bool   `json:"frontmost"`
}

func computerAppViewOf(a *leapmuxv1.ComputerApp) computerAppView {
	return computerAppView{AppID: a.GetAppId(), Name: a.GetName(), PID: a.GetPid(), Frontmost: a.GetFrontmost()}
}

type computerAppListResult struct {
	TabID             string            `json:"tab_id"`
	SessionGeneration uint64            `json:"session_generation"`
	Apps              []computerAppView `json:"apps"`
}

func (r computerAppListResult) PrimaryListKey() string { return "apps" }

func (r computerAppListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Apps))
	for _, a := range r.Apps {
		out = append(out, a.Name)
	}
	return out
}

func (r computerAppListResult) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintln(w, computerHeader(r.TabID, r.SessionGeneration)); err != nil {
		return err
	}
	for _, a := range r.Apps {
		front := ""
		if a.Frontmost {
			front = " *"
		}
		if _, err := fmt.Fprintf(w, "%s%s  pid=%d  id=%s\n", termsanitize.SingleLine(a.Name), front, a.PID, termsanitize.SingleLine(a.AppID)); err != nil {
			return err
		}
	}
	return nil
}

type computerWindowView struct {
	WindowID          string `json:"window_id"`
	AppID             string `json:"app_id"`
	AppName           string `json:"app_name"`
	PID               int32  `json:"pid"`
	Title             string `json:"title"`
	DisplayID         string `json:"display_id,omitempty"`
	Focused           bool   `json:"focused"`
	AttributedAgentID string `json:"attributed_agent_id,omitempty"`
}

func computerWindowViewOf(win *leapmuxv1.ComputerWindow) computerWindowView {
	return computerWindowView{
		WindowID:          win.GetWindowId(),
		AppID:             win.GetAppId(),
		AppName:           win.GetAppName(),
		PID:               win.GetPid(),
		Title:             win.GetTitle(),
		DisplayID:         win.GetDisplayId(),
		Focused:           win.GetFocused(),
		AttributedAgentID: win.GetAttributedAgentId(),
	}
}

type computerWindowListResult struct {
	TabID             string               `json:"tab_id"`
	SessionGeneration uint64               `json:"session_generation"`
	Windows           []computerWindowView `json:"windows"`
}

func (r computerWindowListResult) PrimaryListKey() string { return "windows" }

func (r computerWindowListResult) QuietLines() []string {
	out := make([]string, 0, len(r.Windows))
	for _, win := range r.Windows {
		out = append(out, win.WindowID)
	}
	return out
}

func (r computerWindowListResult) RenderText(w io.Writer) error {
	if _, err := fmt.Fprintln(w, computerHeader(r.TabID, r.SessionGeneration)); err != nil {
		return err
	}
	for _, win := range r.Windows {
		focused := ""
		if win.Focused {
			focused = " *"
		}
		line := fmt.Sprintf("%s%s  %s  %q", win.WindowID, focused, win.AppName, win.Title)
		if win.AttributedAgentID != "" {
			line += "  agent=" + cli.ShortID(win.AttributedAgentID)
		}
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

type computerClipboardReadResult struct {
	TabID             string `json:"tab_id"`
	SessionGeneration uint64 `json:"session_generation"`
	Text              string `json:"text"`
}

func (r computerClipboardReadResult) RenderText(w io.Writer) error {
	_, err := fmt.Fprintln(w, termsanitize.Text(r.Text))
	return err
}

type computerPickView struct {
	PickID            string           `json:"pick_id"`
	DisplayID         string           `json:"display_id,omitempty"`
	AppID             string           `json:"app_id,omitempty"`
	AppName           string           `json:"app_name,omitempty"`
	Role              string           `json:"role,omitempty"`
	Name              string           `json:"name,omitempty"`
	RefID             string           `json:"ref_id,omitempty"`
	Breadcrumb        string           `json:"breadcrumb,omitempty"`
	Bounds            computerRectView `json:"bounds"`
	RegionPick        bool             `json:"region_pick,omitempty"`
	OCRText           string           `json:"ocr_text,omitempty"`
	SessionGeneration uint64           `json:"session_generation"`
}

func computerPickViewOf(p *leapmuxv1.ComputerPick) computerPickView {
	return computerPickView{
		PickID:            p.GetPickId(),
		DisplayID:         p.GetDisplayId(),
		AppID:             p.GetAppId(),
		AppName:           p.GetAppName(),
		Role:              p.GetRole(),
		Name:              p.GetName(),
		RefID:             p.GetRefId(),
		Breadcrumb:        p.GetBreadcrumb(),
		Bounds:            computerRectViewOf(p.GetBounds()),
		RegionPick:        p.GetRegionPick(),
		OCRText:           p.GetOcrText(),
		SessionGeneration: p.GetSessionGeneration(),
	}
}

type computerPickResult struct {
	TabID string           `json:"tab_id"`
	Pick  computerPickView `json:"pick"`
}

func (r computerPickResult) QuietLines() []string { return []string{r.Pick.RefID} }

func (r computerPickResult) RenderText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s\npick %s  ref=%s  %s %q  app=%s\n",
		computerHeader(r.TabID, r.Pick.SessionGeneration),
		termsanitize.SingleLine(r.Pick.PickID),
		termsanitize.SingleLine(r.Pick.RefID),
		termsanitize.SingleLine(r.Pick.Role),
		termsanitize.SingleLine(r.Pick.Name),
		termsanitize.SingleLine(r.Pick.AppName),
	)
	return err
}

type computerAuditEntryView struct {
	Seq int64 `json:"seq"`
	// TabID is empty for an event that concerns no tab, such as a change of the policy.
	TabID             string `json:"tab_id,omitempty"`
	OccurredUnixMS    int64  `json:"occurred_unix_ms"`
	ActorKind         string `json:"actor_kind"`
	ActorID           string `json:"actor_id,omitempty"`
	EventKind         string `json:"event_kind"`
	SurfaceApp        string `json:"surface_app,omitempty"`
	Detail            string `json:"detail,omitempty"`
	SessionGeneration uint64 `json:"session_generation"`
}

type computerAuditListResult struct {
	Entries []computerAuditEntryView `json:"entries"`
}

func computerAuditListOf(entries []*leapmuxv1.ComputerAuditEntry) computerAuditListResult {
	return computerAuditListResult{Entries: computerViews(entries, func(e *leapmuxv1.ComputerAuditEntry) computerAuditEntryView {
		return computerAuditEntryView{
			Seq:               e.GetSeq(),
			TabID:             e.GetTabId(),
			OccurredUnixMS:    e.GetOccurredUnixMs(),
			ActorKind:         enumToken(e.GetActorKind()),
			ActorID:           e.GetActorId(),
			EventKind:         enumToken(e.GetEventKind()),
			SurfaceApp:        e.GetSurfaceApp(),
			Detail:            e.GetDetail(),
			SessionGeneration: e.GetSessionGeneration(),
		}
	})}
}

func (r computerAuditListResult) PrimaryListKey() string { return "entries" }

func (r computerAuditListResult) RenderText(w io.Writer) error {
	if len(r.Entries) == 0 {
		_, err := fmt.Fprintln(w, "No audit entries.")
		return err
	}
	for _, e := range r.Entries {
		line := fmt.Sprintf("#%d  %s  actor=%s  gen=%d", e.Seq, e.EventKind, e.ActorKind, e.SessionGeneration)
		if e.TabID != "" {
			line += "  tab=" + cli.ShortID(e.TabID)
		}
		line += "  " + e.Detail
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
			return err
		}
	}
	return nil
}

type computerEffectView struct {
	Status         string            `json:"status"`
	ChangedPercent float64           `json:"changed_percent,omitempty"`
	ChangedRect    *computerRectView `json:"changed_rect,omitempty"`
	// ErrorMessage says what the companion could not confirm, also for an action that
	// did not fail.
	ErrorMessage string `json:"error_message,omitempty"`
}

type computerActionResult struct {
	Diff              *computerChanges     `json:"diff,omitempty"`
	Window            *computerWindowView  `json:"focused_window,omitempty"`
	TabID             string               `json:"tab_id"`
	Action            string               `json:"action"`
	SessionGeneration uint64               `json:"session_generation"`
	Effects           []computerEffectView `json:"effects,omitempty"`
}

func computerActionResultOf(tabID, word string, resp *leapmuxv1.ActOnComputerResponse) computerActionResult {
	return computerActionResult{
		TabID:             tabID,
		Action:            word,
		SessionGeneration: resp.GetSessionGeneration(),
		Effects: computerViews(resp.GetEffects(), func(e *leapmuxv1.ComputerActionEffect) computerEffectView {
			view := computerEffectView{Status: enumToken(e.GetStatus()), ChangedPercent: e.GetChangedPercent(), ErrorMessage: e.GetErrorMessage()}
			if e.GetChangedRect() != nil {
				view.ChangedRect = new(computerRectViewOf(e.GetChangedRect()))
			}
			return view
		}),
	}
}

func (r computerActionResult) QuietLines() []string { return []string{r.TabID} }

func (r computerActionResult) RenderText(w io.Writer) error {
	if r.Window != nil {
		if err := renderComputerFocus(w, r.Window); err != nil {
			return err
		}
	}
	status := "ok"
	if len(r.Effects) > 0 && r.Effects[0].Status != "" {
		status = r.Effects[0].Status
	}
	if _, err := fmt.Fprintf(w, "%s %s (%s)\n", computerHeader(r.TabID, r.SessionGeneration), termsanitize.SingleLine(r.Action), termsanitize.SingleLine(status)); err != nil {
		return err
	}
	for _, effect := range r.Effects {
		if err := writeComputerNotice(w, effect.ErrorMessage); err != nil {
			return err
		}
	}
	if r.Diff != nil {
		return r.Diff.RenderText(w)
	}
	return nil
}

type computerHandoffResult struct {
	TabID             string `json:"tab_id"`
	SessionGeneration uint64 `json:"session_generation"`
	Reason            string `json:"reason"`
	Waited            bool   `json:"waited,omitempty"`
}

func (r computerHandoffResult) QuietLines() []string { return []string{r.TabID} }

func (r computerHandoffResult) RenderText(w io.Writer) error {
	if r.Waited {
		_, err := fmt.Fprintf(w, "%s human handed control back\n", computerHeader(r.TabID, r.SessionGeneration))
		return err
	}
	_, err := fmt.Fprintf(w, "%s handed off to human: %s\n", computerHeader(r.TabID, r.SessionGeneration), termsanitize.SingleLine(r.Reason))
	return err
}

type computerWaitResult struct {
	Window            *computerWindowView `json:"focused_window,omitempty"`
	TabID             string              `json:"tab_id"`
	SessionGeneration uint64              `json:"session_generation"`
	Condition         string              `json:"condition"`
	Matched           bool                `json:"matched"`
}

func (r computerWaitResult) RenderText(w io.Writer) error {
	if r.Window != nil {
		return renderComputerFocus(w, r.Window)
	}
	_, err := fmt.Fprintf(w, "%s wait %s matched\n", computerHeader(r.TabID, r.SessionGeneration), termsanitize.SingleLine(r.Condition))
	return err
}

func computerFocusView(window *leapmuxv1.ComputerWindow) *computerWindowView {
	if window == nil {
		return nil
	}
	return new(computerWindowViewOf(window))
}
func renderComputerFocus(w io.Writer, window *computerWindowView) error {
	_, err := fmt.Fprintf(w, "Focused window %q in %q (%s)\n", window.Title, window.AppName, termsanitize.SingleLine(window.WindowID))
	return err
}
