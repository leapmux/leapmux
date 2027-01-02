/**
 * What the shell gives to the views of the shared memory, and the request to open the memory view.
 *
 * Preferences and the fallback dialog can render outside the shell. The shell provides its part here,
 * as `provideMemory` does for the store.
 */

import type { LevelKey } from './levelKeys'
import type { AutomationRef } from '~/components/automation/automationShell'
import type { SelectionDestination, SelectionSource } from '~/components/common/selectionDestination'
import type { AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import { createSignal, onCleanup } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { keyOfLevel, levelParts } from './levelKeys'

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
  /** Open the New Automation form pre-filled to tidy up the shared memory. */
  tidyMemory?: ((workerId: string, spec: AutomationSpec) => void) | undefined
  /** Show the runs of an existing tidying Automation. */
  openTidyRuns?: ((automation: AutomationRef) => void) | undefined
  /** The machine and folder of the active tab, for repository roles in the memory view. */
  activeFolder?: (() => MemoryFolder | undefined) | undefined
  /** Open a file on a machine in a tab, for **Open File** on a repository role. */
  openFile?: ((workerId: string, path: string, workingDir: string) => void) | undefined
  /** Resolve the active chat destination for Mention in Chat actions inside Memory. */
  resolveSelectionDestination?: ((source?: SelectionSource) => SelectionDestination | undefined) | undefined
}

/** A machine and working folder whose repository may hold `.leapmux/conf/roles.yaml`. */
export interface MemoryFolder {
  workerId: string
  directory: string
}

const [shell, setShell] = createSignal<MemoryShell>()

export const memoryShell = shell

export function provideMemoryShell(next: MemoryShell): void {
  setShell(next)
  onCleanup(() => setShell(prev => prev === next
    ? undefined
    : prev))
}

export const ARCHIVED_TARGET = 'This workspace is archived.'

/**
 * Whether an entry would get a place in an archived workspace on `level`. A machine does not know the archive, so the app
 * looks before the call, as it does for a rename. An entry that stands there already can change.
 */
export function arrivesInArchive(entry: MemoryEntryView | undefined, level: LevelKey | undefined): boolean {
  const current = shell()
  if (!level || !current?.workspacesLoaded() || (entry && !entry.deleted && keyOfLevel(entry.entry?.level) === level))
    return false
  const { kind, id } = levelParts(level)
  return kind === 'workspace' && current.workspaceTitle(id) !== undefined && !current.activeWorkspaces().some(workspace => workspace.id === id)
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
  folder?: MemoryFolder
}

type MemoryTabOpener = (target: MemoryTarget) => Promise<boolean>
let tabOpener: MemoryTabOpener | undefined
let request = 0

/** A shell without a writable workspace returns false so the dialog can still open. */
export function provideMemoryTabOpener(open: MemoryTabOpener): void {
  tabOpener = open
  onCleanup(() => {
    if (tabOpener === open) {
      tabOpener = undefined
      request++
    }
  })
}

const [target, setTarget] = createSignal<MemoryTarget>()

/** What the fallback dialog shows first. Undefined while it is closed. */
export const memoryTarget = target

export function openMemory(next: MemoryTarget = {}): void {
  const opener = tabOpener
  const current = ++request
  if (!opener) {
    setTarget(next)
    return
  }
  void opener(next).then((opened) => {
    if (!opened && current === request && opener === tabOpener)
      setTarget(next)
  }).catch((err: unknown) => {
    if (current === request && opener === tabOpener)
      showWarnToast('LeapMux could not open Memory.', err)
  })
}

export function closeMemory(): void {
  request++
  setTarget(undefined)
}

/** The question whose dialog is open. */
export interface QuestionTarget {
  requestId: string
  /** Runs after the dialog of this question is gone. */
  onClosed?: () => void
}

const [question, setQuestion] = createSignal<QuestionTarget>()

/** The question that the open dialog shows. Undefined while it is closed. */
export const questionTarget = question

export function openQuestion(next: QuestionTarget): void {
  setQuestion(next)
}

export function closeQuestion(): void {
  const closed = question()
  setQuestion(undefined)
  closed?.onClosed?.()
}

/** The post-change notice whose review dialog is open. */
export interface NoticeReviewTarget {
  noticeId: string
  /** Runs after the review dialog is closed. */
  onClosed?: () => void
}

const [noticeReview, setNoticeReview] = createSignal<NoticeReviewTarget>()

/** The notice that the open review dialog shows. Undefined while closed. */
export const noticeTarget = noticeReview

export function openNoticeReview(next: NoticeReviewTarget): void {
  setNoticeReview(next)
}

export function closeNoticeReview(): void {
  const closed = noticeReview()
  setNoticeReview(undefined)
  closed?.onClosed?.()
}
