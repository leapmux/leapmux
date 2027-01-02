/** What a desktop capture shows: the application, or else the display. Empty when the capture states neither one. */
export function computerCaptureSource(provenance: { appName: string, displayId: string }): string {
  return provenance.appName || provenance.displayId
}
