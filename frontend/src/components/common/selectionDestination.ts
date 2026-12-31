import type { EditorInsertMode } from '~/stores/editorRef.store'
import { formatPathMentionMarkdown } from '~/lib/mentions/mentionUri'

/** The source context for selection actions. */
export interface SelectionSource {
  agentId?: string | undefined
  workerId?: string | undefined
  gitToplevel?: string | undefined
  workingDir?: string | undefined
}

/** A resolved composer. Use this same object to describe and deliver an insertion. */
export interface SelectionDestination {
  workerId?: string | undefined
  title: string
  /** Returns whether this composer accepted or queued the insertion. */
  insert: (markdown: string, mode?: EditorInsertMode) => boolean
  formatSourcePath: (path: string) => string
}

/** A composer with the agent that it writes to, for a message that goes to the agent without the composer. */
export interface AgentSelectionDestination extends SelectionDestination {
  agentId: string
  /** The Worker of the agent. */
  workerId: string
}

export function selectionActionTitle(label: string, destination?: string): string {
  return destination
    ? `${label} → ${destination}`
    : label
}

export function selectionPathMention(destination: SelectionDestination, kind: 'file' | 'dir', path: string, workerId?: string): string {
  const worker = destination.workerId && destination.workerId !== workerId ? workerId : undefined
  return formatPathMentionMarkdown(kind, destination.formatSourcePath(path), path, { worker })
}
