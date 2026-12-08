package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/artifact"
)

func buildDiagnosticReportForTest(ctx context.Context, s *Session, pageID string, actor Actor, q *leapmuxv1.BrowserDiagnosticReportQuery) ([]byte, *leapmuxv1.BrowserTargetInfo, error) {
	data, err := s.CollectDiagnosticData(ctx, pageID, actor, q)
	if err != nil {
		return nil, nil, err
	}
	raw, err := artifact.BuildBrowserDiagnosticReport(artifact.BrowserDiagnosticInput{
		PageTitle:  data.Target.GetTitle(),
		PageURL:    data.PageURL,
		Viewport:   data.Viewport,
		Screenshot: data.Screenshot,
		Console:    data.Console,
		Network:    data.Network,
		Activity:   data.Activity,
	})
	return raw, data.Target, err
}

func captureViewportMatrixForTest(ctx context.Context, s *Session, pageID string, actor Actor, q *leapmuxv1.BrowserViewportMatrixQuery) ([]byte, *leapmuxv1.BrowserTargetInfo, error) {
	data, err := s.CaptureViewportMatrixImages(ctx, pageID, actor, q)
	if err != nil {
		return nil, nil, err
	}
	shots := make([]artifact.BrowserViewportShot, len(data.Shots))
	for i, sh := range data.Shots {
		shots[i] = artifact.BrowserViewportShot{
			Viewport: sh.Viewport,
			Shot:     sh.Shot,
			PageURL:  sh.PageURL,
		}
	}
	raw, err := artifact.BuildBrowserViewportMatrixReport(artifact.BrowserViewportMatrixInput{
		PageTitle: data.Target.GetTitle(),
		PageURL:   data.PageURL,
		Shots:     shots,
	})
	return raw, data.Target, err
}

func TestBuildDiagnosticReportSanitizesAndPreservesCursors(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-diag", "https://user:pass@app.example:8443/settings?token=secret#frag")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	jpg := encodedJPEG(t, 64, 48)
	hookScreenshotCaptures(f, func(int) []byte { return jpg })

	s.mu.Lock()
	p1.url = "https://user:pass@app.example:8443/settings?token=secret#frag"
	p1.title = "Settings"
	p1.console.add(&leapmuxv1.BrowserConsoleEntry{
		Seq: 1, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO,
		Text: "boot", Url: "https://user:pass@app.example/app.js?sig=1", Line: 4, TimeUnixMs: 1700000000000,
	})
	p1.console.add(&leapmuxv1.BrowserConsoleEntry{
		Seq: 2, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
		Text: "boom", Url: "https://user:pass@app.example/app.js?sig=2", Line: 9, TimeUnixMs: 1700000001000,
	})
	p1.network.add(&networkEntry{
		entry: &leapmuxv1.BrowserNetworkEntry{
			RequestId: "r1", Method: "GET", Url: "https://user:pass@app.example/ok?k=v",
			Status: 200, ResourceType: "xhr", DurationMs: 5, EncodedBytes: 42,
		},
	})
	p1.network.add(&networkEntry{
		entry: &leapmuxv1.BrowserNetworkEntry{
			RequestId: "r2", Method: "POST", Url: "https://user:pass@app.example/fail?token=secret",
			Status: 500, ResourceType: "fetch", DurationMs: 12, EncodedBytes: 128,
		},
	})
	s.activity.add(&leapmuxv1.BrowserActivityEntry{
		Seq: 1, TimeUnixMs: 1700000002000, AgentId: "agent-1", Verb: "click",
		Origin: "https://app.example:8443", Ref: "e3", Element: "button Save", Result: "ok",
	})
	s.mu.Unlock()

	raw, target, err := buildDiagnosticReportForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserDiagnosticReportQuery{
		IncludeScreenshot: true,
		MinConsoleLevel:   leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
		FailedNetworkOnly: true,
	})
	require.NoError(t, err)
	require.NotNil(t, target)

	// Valid artifact report JSON.
	_, err = artifact.ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, raw, "", "diagnostic-report.json")
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "token=secret")
	assert.NotContains(t, string(raw), "user:pass@")
	assert.NotContains(t, string(raw), "sig=2")

	var report leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &report))
	// Filtered console has only the error row; filtered network has only the 500 row.
	var consoleTable, networkTable *leapmuxv1.ArtifactReportTable
	for _, tbl := range report.GetTables() {
		switch tbl.GetId() {
		case "console":
			consoleTable = tbl
		case "network":
			networkTable = tbl
		}
	}
	require.NotNil(t, consoleTable)
	require.Len(t, consoleTable.GetRows(), 1)
	assert.Equal(t, "error", consoleTable.GetRows()[0].GetCells()[0].GetText())
	assert.Equal(t, "https://app.example/app.js:9", consoleTable.GetRows()[0].GetCells()[3].GetText())

	require.NotNil(t, networkTable)
	require.Len(t, networkTable.GetRows(), 1)
	assert.Equal(t, "https://app.example/fail", networkTable.GetRows()[0].GetCells()[2].GetText())

	// Crucially: BuildDiagnosticReport MUST NOT advance caller cursors!
	consoleRes, _, err := s.Console(t.Context(), "", "agent-1", &leapmuxv1.BrowserConsoleQuery{IncludeRead: false})
	require.NoError(t, err)
	assert.Len(t, consoleRes.GetEntries(), 2, "agent console cursor must remain untouched")

	netRes, _, err := s.NetworkList(t.Context(), "", "agent-1", &leapmuxv1.BrowserNetworkListQuery{IncludeRead: false})
	require.NoError(t, err)
	assert.Len(t, netRes.GetEntries(), 2, "agent network cursor must remain untouched")
}

func TestBuildDiagnosticReportCapsRowsCellsAndScreenshotBytes(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-diag-caps", "https://app.example/heavy")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	smallJPG := encodedJPEG(t, 64, 48)
	oversizedJPG := append(append([]byte(nil), smallJPG...), make([]byte, diagnosticScreenshotMaxBytes+1-len(smallJPG))...)
	shots := hookScreenshotCaptures(f, func(attempt int) []byte {
		if attempt == 1 {
			return oversizedJPG
		}
		return smallJPG
	})

	const cellCap = 1000
	longMessage := strings.Repeat("m", cellCap+250)
	s.mu.Lock()
	p1.url = "https://app.example/heavy"
	p1.title = strings.Repeat("T", contracts.MaxArtifactTitleChars+40)
	for i := range consoleRingSize {
		msg := fmt.Sprintf("msg-%d", i+1)
		if i == consoleRingSize-1 {
			msg = longMessage
		}
		p1.console.add(&leapmuxv1.BrowserConsoleEntry{
			Seq: uint64(i + 1), Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
			Text: msg, Url: "https://app.example/app.js", Line: int32(i + 1), TimeUnixMs: 1700000000000 + int64(i),
		})
	}
	for i := range networkRingSize {
		p1.network.add(&networkEntry{
			entry: &leapmuxv1.BrowserNetworkEntry{
				RequestId: fmt.Sprintf("r-%d", i+1), Method: "GET", Url: fmt.Sprintf("https://app.example/api/%d", i+1),
				Status: 500, ResourceType: "fetch", DurationMs: 10, EncodedBytes: 64,
			},
		})
	}
	for i := range maxActivityEntries {
		s.activity.add(&leapmuxv1.BrowserActivityEntry{
			Seq: uint64(i + 1), TimeUnixMs: 1700000000000 + int64(i), AgentId: "agent-1",
			Verb: fmt.Sprintf("act-%d", i+1), Origin: "https://app.example", Result: "ok",
		})
	}
	s.mu.Unlock()

	raw, _, err := buildDiagnosticReportForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserDiagnosticReportQuery{
		IncludeScreenshot:  true,
		MaxConsoleEntries:  5000,
		MaxNetworkEntries:  5000,
		MaxActivityEntries: 5000,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), contracts.MaxArtifactMarkupBytes)
	_, err = artifact.ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, raw, "", "diagnostic-report.json")
	require.NoError(t, err)

	// Screenshot exceeding diagnosticScreenshotMaxBytes must retry with smaller scale.
	allShots := shots.all()
	require.Len(t, allShots, 2)
	assert.Equal(t, "jpeg", allShots[0].Format)
	assert.Less(t, allShots[1].Clip.Scale, allShots[0].Clip.Scale)

	var report leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &report))
	assert.LessOrEqual(t, utf8.RuneCountInString(report.GetTitle()), contracts.MaxArtifactTitleChars)

	var totalRows, totalCells int
	var consoleTable, networkTable, activityTable *leapmuxv1.ArtifactReportTable
	for _, tbl := range report.GetTables() {
		totalRows += len(tbl.GetRows())
		totalCells += len(tbl.GetRows()) * len(tbl.GetColumns())
		switch tbl.GetId() {
		case "console":
			consoleTable = tbl
		case "network":
			networkTable = tbl
		case "activity":
			activityTable = tbl
		}
	}
	require.NotNil(t, consoleTable)
	require.NotNil(t, networkTable)
	require.NotNil(t, activityTable)
	assert.Equal(t, contracts.MaxArtifactRows, totalRows, "combined rows must cap at contracts.MaxArtifactRows")
	assert.LessOrEqual(t, totalCells, contracts.MaxArtifactDelimitedCells, "combined cells must fit contracts.MaxArtifactDelimitedCells")
	assert.Len(t, consoleTable.GetRows(), consoleRingSize)
	assert.Len(t, networkTable.GetRows(), networkRingSize)
	assert.Len(t, activityTable.GetRows(), contracts.MaxArtifactRows-consoleRingSize-networkRingSize)
	// Activity cap keeps the newest entries.
	assert.Equal(t, "act-501", activityTable.GetRows()[0].GetCells()[2].GetText())
	assert.Equal(t, fmt.Sprintf("act-%d", maxActivityEntries), activityTable.GetRows()[len(activityTable.GetRows())-1].GetCells()[2].GetText())
	// Oversized console message is truncated to cellCap.
	lastConsoleMsg := consoleTable.GetRows()[len(consoleTable.GetRows())-1].GetCells()[2].GetText()
	assert.Equal(t, cellCap, len(lastConsoleMsg))

	var shotBlock *leapmuxv1.ArtifactReportImage
	for _, b := range report.GetBlocks() {
		if img := b.GetImage(); img != nil {
			shotBlock = img
		}
	}
	require.NotNil(t, shotBlock)
	assert.LessOrEqual(t, len(shotBlock.GetData()), diagnosticScreenshotMaxBytes)
}

func TestCaptureViewportMatrix_DefaultsValidationAndRestore(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-matrix", "http://localhost:5173/responsive")

	// Pre-EnsureOpen validation rejects > 8 viewports, invalid dimensions, and invalid quality.
	tooMany := make([]*leapmuxv1.BrowserViewport, 9)
	for i := range tooMany {
		tooMany[i] = &leapmuxv1.BrowserViewport{Width: 800, Height: 600}
	}
	_, _, err := captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{Viewports: tooMany})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	_, _, err = captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{{Width: 0, Height: 600}},
	})
	require.ErrorAs(t, err, &argErr)
	_, _, err = captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Format:  leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_PNG,
		Quality: 80,
	})
	require.ErrorAs(t, err, &argErr)
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "invalid viewport_matrix queries must fail before EnsureOpen")

	// Open session with initial 1000x700 viewport.
	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	s.mu.Lock()
	s.viewport = &leapmuxv1.BrowserViewport{Width: 1000, Height: 700, DeviceScaleFactor: 1}
	s.mu.Unlock()

	var mu sync.Mutex
	var appliedWidths []int64
	f.server.hook("Emulation.setDeviceMetricsOverride", func(raw json.RawMessage) (any, error) {
		var p struct {
			Width int64 `json:"width"`
		}
		_ = json.Unmarshal(raw, &p)
		mu.Lock()
		appliedWidths = append(appliedWidths, p.Width)
		mu.Unlock()
		return map[string]any{}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	jpg := encodedJPEG(t, 80, 60)
	shots := hookScreenshotCaptures(f, func(int) []byte { return jpg })

	// Empty viewports uses 3 default presets (1440, 1280, 390), defaults UNSPECIFIED
	// format to JPEG, fits MaxArtifactMarkupBytes, and restores 1000x700.
	raw, _, err := captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), contracts.MaxArtifactMarkupBytes)
	_, err = artifact.ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, raw, "", "viewport-matrix.json")
	require.NoError(t, err)
	allShots := shots.all()
	require.Len(t, allShots, 3)
	for i, shot := range allShots {
		assert.Equal(t, "jpeg", shot.Format, "viewport %d must default UNSPECIFIED format to jpeg", i)
		require.NotNil(t, shot.Quality)
		assert.Equal(t, defaultJPEGQuality, *shot.Quality)
	}
	assert.Equal(t, int32(1000), s.State().GetViewport().GetWidth())
	assert.Equal(t, int32(700), s.State().GetViewport().GetHeight())
	mu.Lock()
	assert.Equal(t, []int64{1440, 1280, 390, 1000}, appliedWidths)
	mu.Unlock()

	// Cancellation mid-matrix (Take Control) cancels promptly and restores viewport under context.WithoutCancel.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	var canceledOnce sync.Once
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		canceledOnce.Do(func() {
			s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
		})
		return map[string]any{"data": jpg}, nil
	})
	_, _, err = captureViewportMatrixForTest(t.Context(), s, "", Actor{AgentTabID: "agent-1"}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{
			{Width: 1440, Height: 900},
			{Width: 390, Height: 844},
		},
	})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, int32(1000), s.State().GetViewport().GetWidth(), "viewport restored after Take Control cancellation")
	assert.Equal(t, int32(700), s.State().GetViewport().GetHeight())
}

func TestCaptureViewportMatrixPerViewportByteBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		fullPage   bool
		wantHeight float64
	}{
		{name: "viewport", fullPage: false, wantHeight: 800},
		{name: "full_page", fullPage: true, wantHeight: 2400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-matrix-budget-"+tc.name, "http://localhost:5173/responsive")
			f.open(s)
			s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
			s.mu.Lock()
			s.viewport = &leapmuxv1.BrowserViewport{Width: 1000, Height: 700, DeviceScaleFactor: 1}
			s.mu.Unlock()

			f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
				return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 2400), nil
			})

			viewports := []*leapmuxv1.BrowserViewport{
				{Width: 1440, Height: 900},
				{Width: 390, Height: 844},
			}
			perViewportBudget := max(64<<10, (contracts.MaxArtifactMarkupBytes*3/4-(256<<10))/len(viewports))
			baseJPG := encodedJPEG(t, 80, 60)
			oversizedJPG := append(append([]byte(nil), baseJPG...), make([]byte, perViewportBudget+1-len(baseJPG))...)
			fitJPG := append(append([]byte(nil), baseJPG...), make([]byte, perViewportBudget-len(baseJPG))...)

			shots := hookScreenshotCaptures(f, func(attempt int) []byte {
				// First attempt for each viewport exceeds perViewportBudget; second fits.
				if attempt%2 == 1 {
					return oversizedJPG
				}
				return fitJPG
			})

			raw, _, err := captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
				Viewports: viewports,
				FullPage:  tc.fullPage,
			})
			require.NoError(t, err)
			assert.LessOrEqual(t, len(raw), contracts.MaxArtifactMarkupBytes, "marshaled report must fit MaxArtifactMarkupBytes")
			_, err = artifact.ValidateSource(leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT, raw, "", "viewport-matrix.json")
			require.NoError(t, err)

			all := shots.all()
			require.Len(t, all, 4, "each viewport must scale down and retry once")
			for i, shot := range all {
				assert.Equal(t, "jpeg", shot.Format, "shot %d must default to jpeg", i)
				assert.InDelta(t, tc.wantHeight, shot.Clip.Height, 0)
			}
			assert.Less(t, all[1].Clip.Scale, all[0].Clip.Scale, "viewport 1 must scale down on retry")
			assert.Less(t, all[3].Clip.Scale, all[2].Clip.Scale, "viewport 2 must scale down on retry")
			assert.Equal(t, int32(1000), s.State().GetViewport().GetWidth())
			assert.Equal(t, int32(700), s.State().GetViewport().GetHeight())
		})
	}
}

func TestCaptureViewportMatrixCallerCancelRestoresViaWithoutCancel(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-matrix-ctx-cancel", "http://localhost:5173/responsive")
	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	s.mu.Lock()
	s.viewport = &leapmuxv1.BrowserViewport{Width: 1000, Height: 700, DeviceScaleFactor: 1}
	s.mu.Unlock()

	type dims struct {
		Width  int64 `json:"width"`
		Height int64 `json:"height"`
	}
	var mu sync.Mutex
	var applied []dims
	f.server.hook("Emulation.setDeviceMetricsOverride", func(raw json.RawMessage) (any, error) {
		var d dims
		_ = json.Unmarshal(raw, &d)
		mu.Lock()
		applied = append(applied, d)
		mu.Unlock()
		return map[string]any{}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})

	callCtx, cancelCall := context.WithCancel(t.Context())
	defer cancelCall()
	jpg := encodedJPEG(t, 80, 60)
	var cancelOnce sync.Once
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		cancelOnce.Do(cancelCall)
		return map[string]any{"data": jpg}, nil
	})

	_, _, err := captureViewportMatrixForTest(callCtx, s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{
			{Width: 1440, Height: 900},
			{Width: 390, Height: 844},
		},
	})
	require.ErrorIs(t, err, context.Canceled)
	mu.Lock()
	assert.Equal(t, []dims{{Width: 1440, Height: 900}, {Width: 1000, Height: 700}}, applied, "restore must run via context.WithoutCancel after caller ctx cancellation")
	mu.Unlock()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus(), "session must remain ready when restore succeeds under context.WithoutCancel")
	assert.Equal(t, int32(1000), s.State().GetViewport().GetWidth())
	assert.Equal(t, int32(700), s.State().GetViewport().GetHeight())
}

func TestCaptureViewportMatrixRestoreFailureSuspendsAndResetsViewport(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-matrix-restore-fail", "http://localhost:5173/responsive")
	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	s.mu.Lock()
	s.viewport = &leapmuxv1.BrowserViewport{Width: 1000, Height: 700, DeviceScaleFactor: 1}
	s.mu.Unlock()

	f.server.hook("Emulation.setDeviceMetricsOverride", func(raw json.RawMessage) (any, error) {
		var p struct {
			Width int64 `json:"width"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.Width == 1000 {
			return nil, errors.New("restore failed")
		}
		return map[string]any{}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	jpg := encodedJPEG(t, 80, 60)
	hookScreenshotCaptures(f, func(int) []byte { return jpg })

	_, _, err := captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{{Width: 1440, Height: 900}},
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "restore the viewport")
	assert.ErrorContains(t, err, "restore failed")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
	assert.Contains(t, s.State().GetStatusMessage(), "viewport could not be restored")
	assert.Equal(t, int32(1000), s.State().GetViewport().GetWidth(), "viewport state must still reset to original after restore-failure suspension")
	assert.Equal(t, int32(700), s.State().GetViewport().GetHeight())
}

func TestClampDiagnosticLimitPreventsUint32Overflow(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 200, clampDiagnosticLimit(0, 200, 500))
	assert.Equal(t, 42, clampDiagnosticLimit(42, 200, 500))
	assert.Equal(t, 500, clampDiagnosticLimit(501, 200, 500))
	assert.Equal(t, 500, clampDiagnosticLimit(math.MaxUint32, 200, 500))
	assert.Equal(t, 500, clampDiagnosticLimit(uint32(math.MaxInt32)+1, 200, 500))
}

func TestBuildDiagnosticReportCapsMultiByteUTF8CellsAndTotalBytes(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-diag-utf8", "https://app.example/utf8")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	// Four-byte UTF-8 emoji: 1000 runes would be 4000 bytes if capped by runes.
	emojiMsg := strings.Repeat("🔥", 600)
	s.mu.Lock()
	p1.url = "https://app.example/utf8"
	for i := range consoleRingSize {
		p1.console.add(&leapmuxv1.BrowserConsoleEntry{
			Seq: uint64(i + 1), Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
			Text: emojiMsg, Url: "https://app.example/" + strings.Repeat("한", 400), Line: int32(i + 1), TimeUnixMs: 1700000000000 + int64(i),
		})
	}
	s.mu.Unlock()

	raw, _, err := buildDiagnosticReportForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserDiagnosticReportQuery{
		MaxConsoleEntries: 5000,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), contracts.MaxArtifactMarkupBytes)

	var report leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &report))
	for _, tbl := range report.GetTables() {
		for _, row := range tbl.GetRows() {
			for _, cell := range row.GetCells() {
				txt := cell.GetText()
				assert.True(t, utf8.ValidString(txt), "truncated cell text must stay valid UTF-8")
				assert.LessOrEqual(t, len(txt), 1000, "cell text must stay within the UTF-8 byte cap")
			}
		}
	}
}

func TestCaptureViewportMatrixResizesOnlyTargetPageAndPausesScreencastOnce(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-matrix-single-page", "http://localhost:5173/responsive")
	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Page{
			Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	p1 := pageOf(t, s, "p1")
	p2 := pageOf(t, s, "p2")

	// Watch the active page (p2) so a screencast is active before the matrix runs.
	viewer := s.Watch(ViewSize{Width: 1000, Height: 600, DPR: 1})
	defer viewer.Close()
	eventually(t, "initial screencast start", func() bool { return f.server.called("Page.startScreencast") == 1 })

	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	jpg := encodedJPEG(t, 80, 60)
	hookScreenshotCaptures(f, func(int) []byte { return jpg })

	beforeMetrics := len(f.server.callLog("Emulation.setDeviceMetricsOverride"))
	beforeStarts := f.server.called("Page.startScreencast")
	beforeStops := f.server.called("Page.stopScreencast")

	_, _, err = captureViewportMatrixForTest(t.Context(), s, p2.id, Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{
			{Width: 1440, Height: 900},
			{Width: 1280, Height: 800},
			{Width: 390, Height: 844},
		},
	})
	require.NoError(t, err)

	metricCalls := f.server.callLog("Emulation.setDeviceMetricsOverride")[beforeMetrics:]
	require.Len(t, metricCalls, 4, "3 matrix viewports + 1 restore on target page only")
	for _, call := range metricCalls {
		assert.Equal(t, p2.sessionID, call.sessionID, "must not resize non-target page p1")
		assert.NotEqual(t, p1.sessionID, call.sessionID)
	}
	assert.Equal(t, beforeStops+1, f.server.called("Page.stopScreencast"), "screencast pauses once around the matrix loop")
	assert.Equal(t, beforeStarts+1, f.server.called("Page.startScreencast"), "screencast resumes once after restore")
}

func TestBuildDiagnosticReportOmitsDanglingSeparatorsWithoutURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-diag-offline", "about:blank")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	jpg := encodedJPEG(t, 64, 48)
	hookScreenshotCaptures(f, func(int) []byte { return jpg })

	s.mu.Lock()
	p1.url = "file:///tmp/offline.html"
	p1.title = "Offline"
	s.mu.Unlock()

	raw, _, err := buildDiagnosticReportForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserDiagnosticReportQuery{
		IncludeScreenshot: true,
	})
	require.NoError(t, err)
	var report leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &report))
	assert.False(t, strings.HasPrefix(report.GetSummary(), "·"), "summary must not start with dangling separator: %q", report.GetSummary())

	var metricDetail, imageAlt string
	for _, blk := range report.GetBlocks() {
		if m := blk.GetMetric(); m != nil {
			metricDetail = m.GetDetail()
		}
		if img := blk.GetImage(); img != nil {
			imageAlt = img.GetAlt()
		}
	}
	assert.False(t, strings.HasPrefix(strings.TrimSpace(metricDetail), "·"), "metric detail must not start with dangling separator: %q", metricDetail)
	assert.Equal(t, "Diagnostic screenshot", imageAlt)
}

func TestCaptureViewportMatrixPreservesHiDPIWidth(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-matrix-hidpi", "http://localhost:5173/hidpi")
	f.open(s)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1000, 800, 1000, 800), nil
	})
	jpg := encodedJPEG(t, 2000, 1600)
	shots := hookScreenshotCaptures(f, func(int) []byte { return jpg })

	_, _, err := captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{
			{Width: 1000, Height: 800, DeviceScaleFactor: 2},
		},
	})
	require.NoError(t, err)
	all := shots.all()
	require.Len(t, all, 1)
	assert.InDelta(t, 1.0, all[0].Clip.Scale, 1e-9, "HiDPI viewport must not be scaled down to 1/dsf")
}

func TestDiagnosticReportAndViewportMatrixStripNULFromTitle(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-diag-nul", "http://localhost:5173/nul")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
	})
	jpg := encodedJPEG(t, 64, 48)
	hookScreenshotCaptures(f, func(int) []byte { return jpg })

	s.mu.Lock()
	p1.title = "App\x00Title"
	s.mu.Unlock()

	raw, target, err := buildDiagnosticReportForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserDiagnosticReportQuery{})
	require.NoError(t, err)
	assert.NotContains(t, target.GetTitle(), "\x00")
	var diagReport leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(raw, &diagReport))
	assert.NotContains(t, diagReport.GetTitle(), "\x00")
	assert.Contains(t, diagReport.GetTitle(), "AppTitle")

	matrixRaw, matrixTarget, err := captureViewportMatrixForTest(t.Context(), s, "", Actor{User: true}, &leapmuxv1.BrowserViewportMatrixQuery{
		Viewports: []*leapmuxv1.BrowserViewport{{Width: 800, Height: 600, DeviceScaleFactor: 1}},
	})
	require.NoError(t, err)
	assert.NotContains(t, matrixTarget.GetTitle(), "\x00")
	var matrixReport leapmuxv1.ArtifactReport
	require.NoError(t, protojson.Unmarshal(matrixRaw, &matrixReport))
	assert.NotContains(t, matrixReport.GetTitle(), "\x00")
	assert.Contains(t, matrixReport.GetTitle(), "AppTitle")

	assert.Equal(t, "SaveButton", axText(&accessibility.Value{
		Type:  accessibility.ValueTypeString,
		Value: []byte(`"Save\u0000Button"`),
	}))
}
