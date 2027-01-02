/**
 * The Automation views and dialogs that the shell opens. The menu of a row, the palette, and
 * an entry of Needs Attention ask for a dialog. They stand in different parts of the app, so the requests are signals of
 * this module, as `memoryShell` does it.
 */

import type { EditedAutomation } from './AutomationDialog'
import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Automation, AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import type { KnownAutomation } from '~/stores/automations.store'
import type { Tab } from '~/stores/tab.types'
import { createSignal, onCleanup } from 'solid-js'
import { AutomationPauseReason } from '~/generated/proto/leapmux/v1/automation_pb'
import { createLogger } from '~/lib/logger'
import { automationsStore } from '~/stores/automations.store'

/** Values that somebody prepared for a new Automation, and the machine that gets it. */
export interface PreparedAutomation {
  workerId: string
  spec: AutomationSpec
}

export type AutomationFormTarget
  = | { kind: 'new', prepared?: PreparedAutomation | undefined }
    | { kind: 'edit' } & AutomationRef

/** An Automation with everything that a call to its machine and a dialog about it need. */
export type AutomationRef = Omit<EditedAutomation, 'stored'>

export function knownAutomation({ workerId, automationId }: Pick<AutomationRef, 'workerId' | 'automationId'>): KnownAutomation | undefined {
  return automationsStore.all().find(item => item.workerId === workerId && item.automation.automationId === automationId)
}

export function refOf({ workerId, automation: { automationId, name, workspaceId } }: KnownAutomation): AutomationRef {
  return { automationId, name, workerId, workspaceId }
}

export type AutomationView = 'runs' | 'edit' | 'versions'
type AutomationTabOpener = (automation: AutomationRef, view: AutomationView) => Promise<boolean>

let tabOpener: AutomationTabOpener | undefined
let request = 0
const log = createLogger('automationShell')

export function provideAutomationTabOpener(open: AutomationTabOpener): void {
  tabOpener = open
  onCleanup(() => {
    if (tabOpener === open) {
      request++
      tabOpener = undefined
    }
  })
}

/** A late refusal must never replace a newer dialog or an unsaved form. */
function openSaved(automation: AutomationRef, view: AutomationView, fallback: () => void): void {
  const open = tabOpener
  const current = ++request
  if (!open) {
    fallback()
    return
  }
  void open(automation, view).catch((error: unknown) => {
    log.warn('Could not open the Automation tab', error)
    return false
  }).then((opened) => {
    if (!opened && current === request && open === tabOpener)
      fallback()
  })
}

const [target, setTarget] = createSignal<AutomationFormTarget>()

/** What the open form shows. Undefined while it is closed. */
export const automationFormTarget = target

export function newAutomation(prepared?: PreparedAutomation): void {
  request++
  setTarget({ kind: 'new', prepared })
}

export function editAutomation(automation: AutomationRef): void {
  openSaved(automation, 'edit', () => setTarget({ ...automation, kind: 'edit' }))
}

export function closeAutomationForm(): void {
  setTarget(undefined)
}

// ---- The other dialogs ----

export type AutomationDialogTarget
  = | { kind: 'text' | 'pause' | 'resume' | 'runs', automation: AutomationRef }
    /** What an agent did with it. */
    | { kind: 'review', known: KnownAutomation, onClosed?: (() => void) | undefined }

const [dialog, setDialog] = createSignal<AutomationDialogTarget>()

/** The open dialog beside the form. Undefined while none is open. */
export const automationDialogTarget = dialog

export function openAutomationDialog(next: AutomationDialogTarget): void {
  closeAutomationDialog()
  if (next.kind === 'runs')
    openSaved(next.automation, 'runs', () => setDialog(next))
  else
    setDialog(next)
}

export function closeAutomationDialog(): void {
  request++
  const closed = dialog()
  setDialog(undefined)
  if (closed?.kind === 'review')
    closed.onClosed?.()
}

// ---- The runs-retention setting dialog ----

const [runsSettingWorkerId, setRunsSettingWorkerId] = createSignal<string>()

/** The Worker whose retention setting dialog is open, or undefined when closed. */
export const automationRunsSettingTarget = runsSettingWorkerId

export function openAutomationRunsSetting(workerId: string): void {
  setRunsSettingWorkerId(workerId)
}

export function closeAutomationRunsSetting(): void {
  setRunsSettingWorkerId(undefined)
}

const [settingsVersions, setSettingsVersions] = createSignal<Readonly<Record<string, number>>>({})

/** Reactive counter incremented after a Worker's retention setting changes. */
export function automationSettingsVersion(workerId: string): number {
  return settingsVersions()[workerId] ?? 0
}

export function bumpAutomationSettingsVersion(workerId: string): void {
  setSettingsVersions(prev => ({ ...prev, [workerId]: (prev[workerId] ?? 0) + 1 }))
}

// ---- What the shell gives ----

export interface AutomationWorkspaceActions {
  setWorkspacePinned: (workspaceId: string, pinned: boolean) => void
  archiveWorkspace: (workspaceId: string) => void
  renameWorkspace?: ((workspaceId: string) => void) | undefined
}

const [workspaceActions, setWorkspaceActions] = createSignal<AutomationWorkspaceActions>()
const workspaceActionStack: AutomationWorkspaceActions[] = []

export const automationWorkspaceActions = workspaceActions

export function provideAutomationWorkspaceActions(next: AutomationWorkspaceActions): void {
  workspaceActionStack.push(next)
  setWorkspaceActions(next)
  onCleanup(() => {
    const idx = workspaceActionStack.lastIndexOf(next)
    if (idx !== -1)
      workspaceActionStack.splice(idx, 1)
    setWorkspaceActions(workspaceActionStack[workspaceActionStack.length - 1])
  })
}

export interface AutomationShell {
  /** Ask the user, and delete an Automation. It resolves with whether the Automation is gone. */
  deleteAutomation: (automation: AutomationRef) => Promise<boolean>
  /** Show the tab with the question of one of these agents, or the first tab without a question. It opens the tab of a subagent. */
  openRun: (tabIds: readonly string[], workspaceId: string) => void
  /** Show the workspace of an Automation. */
  openWorkspace: (workspaceId: string) => void
  /** Every open tab across all workspaces and machines, for tracing agents opened by a run. */
  listTabs?: (() => readonly Tab[]) | undefined
  /** ID of the agent that opened `agentId` (`tabMetadata.store.ts` `spawnedByAgentId`). */
  spawnedByAgentId?: ((agentId: string) => string | undefined) | undefined
  /** Published activity state of an agent, if known (`agentActivityStore.publishedStateIfKnown`). */
  agentActivity?: ((agentId: string) => AgentActivityState | undefined) | undefined
  /** Pin or unpin an agent tab using the same handler as the tab context menu. */
  toggleTabPin?: ((tab: Tab) => void) | undefined
  /** Whether `dir` (or any subdirectory of `dir`) on `workerId` is pinned in any workspace. */
  isFolderPinned?: ((workerId: string, dir: string) => boolean) | undefined
  /** Resolve any uncached checkout pins on `workerId`, including those in collapsed workspaces. */
  resolveWorkerPins?: ((workerId: string) => void) | undefined
  /** Whether a workspace is pinned in the sidebar. */
  isWorkspacePinned?: ((workspaceId: string) => boolean) | undefined
  /** Whether a workspace is currently archived. */
  isWorkspaceArchived?: ((workspaceId: string) => boolean) | undefined
  /** Start renaming an Automation's workspace in the sidebar. Falls back to `automationWorkspaceActions()` when omitted. */
  renameWorkspace?: ((workspaceId: string) => void) | undefined
  /** Pin or unpin a workspace. Falls back to `automationWorkspaceActions()` when omitted. */
  setWorkspacePinned?: ((workspaceId: string, pinned: boolean) => void) | undefined
  /** Archive a workspace. Falls back to `automationWorkspaceActions()` when omitted. */
  archiveWorkspace?: ((workspaceId: string) => void) | undefined
}

const [shell, setShell] = createSignal<AutomationShell>()

export const automationShell = shell

export function isAutomationArchived(workspaceId: string, automation: Automation | undefined): boolean {
  return automation?.pauseReason === AutomationPauseReason.WORKSPACE_ARCHIVED
    || automationShell()?.isWorkspaceArchived?.(workspaceId) === true
}

export function provideAutomationShell(next: AutomationShell): void {
  setShell(next)
  onCleanup(() => setShell(prev => prev === next ? undefined : prev))
}
