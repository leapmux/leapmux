/**
 * What the shell gives to the views of the shared memory, and the request to open the memory view.
 *
 * The view and Preferences render beside the shell, not inside it, so they can use no context of it. The
 * shell provides its part here, as `provideMemory` does for the store.
 */

import type { LevelKey } from './levelKeys'
import { createSignal, onCleanup } from 'solid-js'

export interface MemoryShell {
  /** The workspaces of the account that are not archived, with their titles. Reactive. */
  activeWorkspaces: () => readonly { id: string, title: string }[]
  /** The title of a workspace, also of an archived one. Undefined when the account has no such workspace. */
  workspaceTitle: (id: string) => string | undefined
  /** Whether the workspaces of the account are known, so that a missing one is gone. */
  workspacesLoaded: () => boolean
  /** Each repository that a tab of this browser works in. Reactive. */
  repositories: () => readonly { key: string, label: string }[]
  /**
   * Open the launcher with the task that writes the entries of a repository into its AGENTS.md. The keys are the ones of
   * the repository and of each one that the user linked with it.
   */
  incorporate: (repository: string, keys: readonly string[]) => void
}

const [shell, setShell] = createSignal<MemoryShell>()

export const memoryShell = shell

export function provideMemoryShell(next: MemoryShell): void {
  setShell(next)
  onCleanup(() => setShell(prev => prev === next
    ? undefined
    : prev))
}

/** An agent whose memory the view shows. */
export interface MemoryAgent {
  workerId: string
  agentId: string
  title: string
}

/** What the memory view shows first. Without any field, it is the level of the user. */
export interface MemoryTarget {
  level?: LevelKey
  entryId?: string
  agent?: MemoryAgent
}

const [target, setTarget] = createSignal<MemoryTarget>()

/** What the open memory view shows first. Undefined while it is closed. */
export const memoryTarget = target

export function openMemory(next: MemoryTarget = {}): void {
  setTarget(next)
}

export function closeMemory(): void {
  setTarget(undefined)
}

/** The question whose dialog is open. */
export interface QuestionTarget {
  requestId: string
  /** The text of the entry stands in a field at once. */
  edit?: boolean
}

const [question, setQuestion] = createSignal<QuestionTarget>()

/** The question that the open dialog shows. Undefined while it is closed. */
export const questionTarget = question

export function openQuestion(next: QuestionTarget): void {
  setQuestion(next)
}

export function closeQuestion(): void {
  setQuestion(undefined)
}
