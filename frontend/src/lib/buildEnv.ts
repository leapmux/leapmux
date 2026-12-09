// Build identity returned by the Hub (GetSystemInfo) and the desktop
// sidecar (get_startup_info).

export interface BuildInfo {
  version: string
  commitHash: string
  commitTime: string
  buildTime: string
  branch: string
}
