package browser

import (
	"context"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	defaultDiagnosticConsoleLimit  = 200
	defaultDiagnosticNetworkLimit  = 200
	defaultDiagnosticActivityLimit = 100
	// diagnosticScreenshotMaxBytes leaves generous headroom inside
	// contracts.MaxArtifactMarkupBytes (10 MiB) after base64 expansion (~4/3)
	// plus console/network/activity tables.
	diagnosticScreenshotMaxBytes = 4 << 20
)

// DiagnosticData holds the structured browser state collected by
// Session.CollectDiagnosticData for downstream Markdown report assembly.
// PageURL and every console/network entry URL are pre-sanitized via
// SanitizeProvenanceURL.
type DiagnosticData struct {
	Target     *leapmuxv1.BrowserTargetInfo
	PageURL    string
	Viewport   *leapmuxv1.BrowserViewport
	Screenshot *leapmuxv1.BrowserScreenshotResult
	Console    []*leapmuxv1.BrowserConsoleEntry
	Network    []*leapmuxv1.BrowserNetworkEntry
	Activity   []*leapmuxv1.BrowserActivityEntry
}

func clampDiagnosticLimit(requested uint32, def, maxAllowed int) int {
	if requested == 0 {
		return def
	}
	if maxAllowed <= 0 {
		return 0
	}
	if requested > uint32(maxAllowed) {
		return maxAllowed
	}
	return int(requested)
}

// CollectDiagnosticData snapshots a page's console, network, activity,
// viewport, and optional JPEG screenshot without advancing any caller's
// console or network read cursors. All reported URLs are sanitized for
// provenance safety.
func (s *Session) CollectDiagnosticData(
	ctx context.Context,
	pageID string,
	actor Actor,
	q *leapmuxv1.BrowserDiagnosticReportQuery,
) (*DiagnosticData, error) {
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, err
	}
	target := s.targetInfo(p)

	consoleLimit := clampDiagnosticLimit(q.GetMaxConsoleEntries(), defaultDiagnosticConsoleLimit, maxConsoleLimit)
	networkLimit := clampDiagnosticLimit(q.GetMaxNetworkEntries(), defaultDiagnosticNetworkLimit, maxNetworkLimit)
	activityLimit := clampDiagnosticLimit(q.GetMaxActivityEntries(), defaultDiagnosticActivityLimit, maxActivityLimit)

	consoleEntries, _, consoleTarget, err := s.snapshotConsole(p.id, q.GetMinConsoleLevel(), consoleLimit)
	if err != nil {
		return nil, err
	}
	if consoleTarget != nil {
		target = consoleTarget
	}
	for _, entry := range consoleEntries {
		entry.Url = SanitizeProvenanceURL(entry.GetUrl())
	}

	networkEntries, _, _, err := s.snapshotNetwork(p.id, q.GetFailedNetworkOnly(), networkLimit)
	if err != nil {
		return nil, err
	}
	for _, entry := range networkEntries {
		entry.Url = SanitizeProvenanceURL(entry.GetUrl())
	}

	actResult, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: int32(activityLimit)})
	if err != nil {
		return nil, err
	}

	var shot *leapmuxv1.BrowserScreenshotResult
	if q.GetIncludeScreenshot() {
		shotQuery := &leapmuxv1.BrowserScreenshotQuery{
			FullPage:  q.GetFullPageScreenshot(),
			Format:    leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG,
			Quality:   defaultJPEGQuality,
			MaxHeight: int32(contracts.MaxArtifactRasterDimension),
			MaxPixels: int64(contracts.MaxArtifactRasterPixels),
		}
		shot, target, err = s.screenshotWithMaxBytes(ctx, p.id, shotQuery, actor, diagnosticScreenshotMaxBytes)
		if err != nil {
			return nil, err
		}
	}

	return &DiagnosticData{
		Target:     target,
		PageURL:    SanitizeProvenanceURL(target.GetUrl()),
		Viewport:   s.State().GetViewport(),
		Screenshot: shot,
		Console:    consoleEntries,
		Network:    networkEntries,
		Activity:   actResult.GetEntries(),
	}, nil
}
