/** The source context available to Quote and Paste. */
export interface SelectionSource {
  agentId?: string | undefined
  workerId?: string | undefined
  gitToplevel?: string | undefined
  workingDir?: string | undefined
}

/** A resolved composer. Use this same object to describe and deliver an insertion. */
export interface SelectionDestination {
  title: string
  /** Returns whether this composer accepted or queued the insertion. */
  insert: (markdown: string) => boolean
  formatSourcePath: (path: string) => string
}

export function selectionActionTitle(label: string, destination?: string): string {
  return destination
    ? `${label} → ${destination}`
    : label
}
