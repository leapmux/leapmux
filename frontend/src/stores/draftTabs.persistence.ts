import type {
  AgentDraftForm,
  AgentWorkerState,
  BrowserDraftForm,
  CheckoutDraftBase,
  CheckoutWorkerState,
  ComputerDraftForm,
  DraftSeed,
  DraftTab,
  DraftTabStore,
  LaunchMode,
  ParentChoice,
  TerminalDraftForm,
  TerminalWorkerState,
} from './draftTabs.store'
import type { MemoryTask } from './memoryTask'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GitModeIntent, GitModeToken } from '~/hooks/useGitModeState'
import { createEffect, onCleanup } from 'solid-js'
import { GitMode, gitModeFromToken, gitModeToken } from '~/hooks/useGitModeState'
import { KEY_DRAFT_TABS } from '~/lib/browserStorage'
import { isObject } from '~/lib/jsonPick'
import { createAccountSnapshotPersistence } from './accountSnapshotPersistence'
import { parentChoiceFromSeed } from './draftTabs.store'
import { newMemoryTask, withoutTaskText } from './memoryTask'
import { isComputerSessionModeChoice } from './tab.types'

export type PersistedGitModeIntent
  = | { mode: 'current' }
    | { mode: 'switch-branch', checkoutBranch: string, checkoutBranchError: string | null }
    | { mode: 'create-branch', createBranch: string, createBranchError: string | null, createBranchBase: string }
    | { mode: 'create-worktree', worktreeBranch: string, worktreeBranchError: string | null, worktreeBaseBranch: string }
    | { mode: 'use-worktree', useWorktreePath: string }

export interface PersistedCheckoutWorkerState {
  workingDir: string
  directoryChoice: 'suggested' | 'selected' | 'retained'
  checkoutPinId: string
  git?: PersistedGitModeIntent | undefined
  initialGitMode: GitModeToken
  scratch: boolean
}

export interface PersistedAgentWorkerState extends PersistedCheckoutWorkerState {
  additionalDirs: string[]
  provider?: AgentProvider | undefined
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  startupOptions: Record<string, string>
  resume: string
}

export interface PersistedTerminalWorkerState extends PersistedCheckoutWorkerState {
  shell: string
  shellStartDir: string
}

/**
 * Exact persisted fields shared by checkout-targeted draft forms (`agent` and `terminal`).
 * Deliberately omits transient UI fields (`error`, `optionsOpen`, `initialShell`)
 * and binary attachment payloads (`attachments` resets to `[]` on reload).
 */
export interface PersistedCheckoutDraftBase {
  workerId: string
  workingDir: string
  checkoutPinId: string
  parent: ParentChoice
  title: string
  generatedTitle?: boolean | undefined
  directoryChoice: 'suggested' | 'selected' | 'retained'
  git?: PersistedGitModeIntent | undefined
  initialGitMode: GitModeToken
}

export interface PersistedAgentForm extends PersistedCheckoutDraftBase {
  stateByWorker: Record<string, PersistedAgentWorkerState | undefined>
  additionalDirs: string[]
  prompt: string
  provider?: AgentProvider | undefined
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  startupOptions: Record<string, string>
  resume: string
  history: boolean
  /** The text of the task has entries of the shared memory, so only the repository stands here. */
  memoryTask?: Pick<MemoryTask, 'repository'> | undefined
  roleId?: string | undefined
  roleAgentNumber?: number | undefined
  withoutWorkspaceMemory?: boolean | undefined
}

export interface PersistedTerminalForm extends PersistedCheckoutDraftBase {
  stateByWorker: Record<string, PersistedTerminalWorkerState | undefined>
  shell: string
  shellStartDir: string
  initialCommand: string
}

export interface PersistedBrowserForm {
  workerId: string
  workingDir: string
  checkoutPinId: string
  url: string
  networkWorkerId: string
}

export type PersistedComputerForm = Pick<ComputerDraftForm, 'workerId' | 'mode'>

export interface PersistedDraftForms {
  agent: PersistedAgentForm
  terminal: PersistedTerminalForm
  browser: PersistedBrowserForm
  computer: PersistedComputerForm
}

export interface PersistedDraftRecord {
  id: string
  workspaceId: string
  tileId: string
  leftId?: string | undefined
  rightId?: string | undefined
  origin: DraftSeed
  mode: LaunchMode
  sharedParent?: ParentChoice | undefined
  forms: PersistedDraftForms
  implicit: boolean
  review: string
  scratch: boolean
  targetSectionId?: string | undefined
  pendingWorkspaceId?: string | undefined
  updatedAt: number
}

export interface PersistedDraftTabsSnapshot {
  /** Editing drafts with meaningful content or explicit non-implicit state. */
  items: PersistedDraftRecord[]
  /** Active draft ID per tileId at save time. */
  selected: Record<string, string>
  /** Unclaimed prompt text salvaged from deleted workspaces. */
  recovered: { id: string, text: string }[]
}

const PERSIST_DEBOUNCE_MS = 300

function isLaunchMode(value: unknown): value is LaunchMode {
  return value === 'agent' || value === 'terminal' || value === 'browser' || value === 'computer' || value === 'file'
}

function serializeGitIntent(intent: GitModeIntent | undefined): PersistedGitModeIntent | undefined {
  if (!intent)
    return undefined
  switch (intent.mode) {
    case GitMode.Current:
      return { mode: 'current' }
    case GitMode.SwitchBranch:
      return {
        mode: 'switch-branch',
        checkoutBranch: intent.checkoutBranch,
        checkoutBranchError: intent.checkoutBranchError,
      }
    case GitMode.CreateBranch:
      return {
        mode: 'create-branch',
        createBranch: intent.createBranch,
        createBranchError: intent.createBranchError,
        createBranchBase: intent.createBranchBase,
      }
    case GitMode.CreateWorktree:
      return {
        mode: 'create-worktree',
        worktreeBranch: intent.worktreeBranch,
        worktreeBranchError: intent.worktreeBranchError,
        worktreeBaseBranch: intent.worktreeBaseBranch,
      }
    case GitMode.UseWorktree:
      return {
        mode: 'use-worktree',
        useWorktreePath: intent.useWorktreePath,
      }
  }
}

function deserializeGitIntent(raw: unknown): GitModeIntent | undefined {
  if (!isObject(raw))
    return undefined
  const mode = gitModeFromToken(raw.mode)
  if (mode === undefined)
    return { mode: GitMode.Current }
  switch (mode) {
    case GitMode.Current:
      return { mode }
    case GitMode.SwitchBranch:
      return {
        mode,
        checkoutBranch: typeof raw.checkoutBranch === 'string'
          ? raw.checkoutBranch
          : '',
        checkoutBranchError: typeof raw.checkoutBranchError === 'string'
          ? raw.checkoutBranchError
          : null,
      }
    case GitMode.CreateBranch:
      return {
        mode,
        createBranch: typeof raw.createBranch === 'string'
          ? raw.createBranch
          : '',
        createBranchError: typeof raw.createBranchError === 'string'
          ? raw.createBranchError
          : null,
        createBranchBase: typeof raw.createBranchBase === 'string'
          ? raw.createBranchBase
          : '',
      }
    case GitMode.CreateWorktree:
      return {
        mode,
        worktreeBranch: typeof raw.worktreeBranch === 'string'
          ? raw.worktreeBranch
          : '',
        worktreeBranchError: typeof raw.worktreeBranchError === 'string'
          ? raw.worktreeBranchError
          : null,
        worktreeBaseBranch: typeof raw.worktreeBaseBranch === 'string'
          ? raw.worktreeBaseBranch
          : '',
      }
    case GitMode.UseWorktree:
      return {
        mode,
        useWorktreePath: typeof raw.useWorktreePath === 'string'
          ? raw.useWorktreePath
          : '',
      }
  }
}

function serializeParentChoice(choice: ParentChoice): ParentChoice {
  if (choice.placement === 'top-level') {
    return choice.lastParentTabId
      ? { placement: 'top-level', lastParentTabId: choice.lastParentTabId }
      : { placement: 'top-level' }
  }
  if (choice.status === 'selected')
    return { placement: 'child', status: 'selected', tabId: choice.tabId }
  return { placement: 'child', status: choice.status }
}

function deserializeParentChoice(raw: unknown, fallback: ParentChoice): ParentChoice {
  if (!isObject(raw))
    return fallback
  if (raw.placement === 'top-level') {
    return typeof raw.lastParentTabId === 'string' && raw.lastParentTabId
      ? { placement: 'top-level', lastParentTabId: raw.lastParentTabId }
      : { placement: 'top-level' }
  }
  if (raw.placement === 'child') {
    if (raw.status === 'unavailable')
      return { placement: 'child', status: 'unavailable' }
    if (raw.status === 'selected' && typeof raw.tabId === 'string' && raw.tabId)
      return { placement: 'child', status: 'selected', tabId: raw.tabId }
    if (raw.status === 'unset')
      return { placement: 'child', status: 'unset' }
  }
  return fallback
}

function serializeCheckoutWorkerState(entry: CheckoutWorkerState): PersistedCheckoutWorkerState {
  const persisted: PersistedCheckoutWorkerState = {
    workingDir: entry.workingDir,
    directoryChoice: entry.directoryChoice,
    checkoutPinId: entry.checkoutPinId,
    initialGitMode: gitModeToken(entry.initialGitMode),
    scratch: entry.scratch,
  }
  const git = serializeGitIntent(entry.git)
  if (git !== undefined)
    persisted.git = git
  return persisted
}

function serializeCheckoutBase(form: CheckoutDraftBase): PersistedCheckoutDraftBase {
  const persisted: PersistedCheckoutDraftBase = {
    workerId: form.workerId,
    workingDir: form.workingDir,
    checkoutPinId: form.checkoutPinId,
    parent: serializeParentChoice(form.parent),
    title: form.title,
    directoryChoice: form.directoryChoice,
    initialGitMode: gitModeToken(form.initialGitMode),
  }
  if (form.generatedTitle !== undefined)
    persisted.generatedTitle = form.generatedTitle
  const git = serializeGitIntent(form.git)
  if (git !== undefined)
    persisted.git = git
  return persisted
}

function serializeAgentForm(form: AgentDraftForm): PersistedAgentForm {
  const options: Record<string, string> = {}
  for (const [key, value] of Object.entries(form.options))
    options[key] = value
  const startupOptions: Record<string, string> = {}
  for (const [key, value] of Object.entries(form.startupOptions))
    startupOptions[key] = value
  const stateByWorker: Record<string, PersistedAgentWorkerState | undefined> = {}
  for (const [workerId, entry] of Object.entries(form.stateByWorker)) {
    if (!entry)
      continue
    const entryOptions: Record<string, string> = {}
    for (const [k, v] of Object.entries(entry.options))
      entryOptions[k] = v
    const entryStartupOptions: Record<string, string> = {}
    for (const [k, v] of Object.entries(entry.startupOptions))
      entryStartupOptions[k] = v
    stateByWorker[workerId] = {
      ...serializeCheckoutWorkerState(entry),
      additionalDirs: [...entry.additionalDirs],
      ...(entry.provider !== undefined
        ? { provider: entry.provider }
        : {}),
      ...(entry.lastProvider !== undefined
        ? { lastProvider: entry.lastProvider }
        : {}),
      options: entryOptions,
      startupOptions: entryStartupOptions,
      resume: entry.resume,
    }
  }
  const { prompt, memoryTask } = withoutTaskText(form)
  return {
    ...serializeCheckoutBase(form),
    stateByWorker,
    additionalDirs: [...form.additionalDirs],
    prompt,
    ...(form.provider !== undefined
      ? { provider: form.provider }
      : {}),
    ...(form.lastProvider !== undefined
      ? { lastProvider: form.lastProvider }
      : {}),
    options,
    startupOptions,
    resume: form.resume,
    history: form.history,
    ...(memoryTask !== undefined && { memoryTask: { repository: memoryTask.repository } }),
    ...(form.roleId !== undefined && { roleId: form.roleId }),
    ...(form.roleAgentNumber !== undefined && { roleAgentNumber: form.roleAgentNumber }),
    ...(form.withoutWorkspaceMemory !== undefined && { withoutWorkspaceMemory: form.withoutWorkspaceMemory }),
  }
}

function serializeTerminalForm(form: TerminalDraftForm, origin: DraftSeed): PersistedTerminalForm {
  const stateByWorker: Record<string, PersistedTerminalWorkerState | undefined> = {}
  for (const [workerId, entry] of Object.entries(form.stateByWorker)) {
    if (!entry)
      continue
    stateByWorker[workerId] = {
      ...serializeCheckoutWorkerState(entry),
      shell: entry.initialShell !== undefined && entry.shell === entry.initialShell && entry.shell !== (origin.shell ?? '')
        ? ''
        : entry.shell,
      shellStartDir: entry.shellStartDir,
    }
  }
  return {
    ...serializeCheckoutBase(form),
    stateByWorker,
    // Omit an untouched auto-loaded default shell so reload does not treat it as an explicit edit.
    shell: form.initialShell !== undefined && form.shell === form.initialShell && form.shell !== (origin.shell ?? '')
      ? ''
      : form.shell,
    shellStartDir: form.shellStartDir,
    initialCommand: form.initialCommand,
  }
}

function serializeBrowserForm(form: BrowserDraftForm): PersistedBrowserForm {
  return {
    workerId: form.workerId,
    workingDir: form.workingDir,
    checkoutPinId: form.checkoutPinId,
    url: form.url,
    networkWorkerId: form.networkWorkerId,
  }
}

function serializeComputerForm(form: ComputerDraftForm): PersistedComputerForm {
  return {
    workerId: form.workerId,
    ...(form.mode !== undefined
      ? { mode: form.mode }
      : {}),
  }
}

function stringMap(raw: unknown): Record<string, string> {
  if (!isObject(raw))
    return {}
  const out: Record<string, string> = {}
  for (const [key, value] of Object.entries(raw)) {
    if (typeof value === 'string')
      out[key] = value
  }
  return out
}

function deserializeCheckoutWorkerState(entry: Record<string, unknown>): CheckoutWorkerState | undefined {
  if (typeof entry.workingDir !== 'string')
    return undefined
  return {
    workingDir: entry.workingDir,
    directoryChoice: entry.directoryChoice === 'selected' || entry.directoryChoice === 'retained'
      ? entry.directoryChoice
      : 'suggested',
    checkoutPinId: typeof entry.checkoutPinId === 'string'
      ? entry.checkoutPinId
      : '',
    git: deserializeGitIntent(entry.git),
    initialGitMode: gitModeFromToken(entry.initialGitMode) ?? GitMode.Current,
    scratch: entry.scratch === true,
  }
}

function deserializeCheckoutBase(raw: unknown, origin: DraftSeed): Omit<CheckoutDraftBase, 'stateByWorker'> {
  const rec = isObject(raw)
    ? raw
    : {}
  const directoryChoice = rec.directoryChoice === 'selected' || rec.directoryChoice === 'retained'
    ? rec.directoryChoice
    : 'suggested'
  const initialGitMode = gitModeFromToken(rec.initialGitMode) ?? GitMode.Current
  const parent = deserializeParentChoice(rec.parent, { placement: 'top-level' })
  return {
    workerId: typeof rec.workerId === 'string'
      ? rec.workerId
      : (origin.workerId ?? ''),
    workingDir: typeof rec.workingDir === 'string'
      ? rec.workingDir
      : (origin.workingDir ?? ''),
    checkoutPinId: typeof rec.checkoutPinId === 'string'
      ? rec.checkoutPinId
      : (origin.checkoutPinId ?? ''),
    parent,
    title: typeof rec.title === 'string'
      ? rec.title
      : '',
    ...(typeof rec.generatedTitle === 'boolean'
      ? { generatedTitle: rec.generatedTitle }
      : {}),
    directoryChoice,
    optionsOpen: parent.placement === 'child',
    git: deserializeGitIntent(rec.git),
    initialGitMode,
    error: '',
  }
}

function deserializeAgentForm(raw: unknown, origin: DraftSeed): AgentDraftForm {
  const rec = isObject(raw)
    ? raw
    : {}
  const stateByWorker: Record<string, AgentWorkerState | undefined> = {}
  if (isObject(rec.stateByWorker)) {
    for (const [workerId, entry] of Object.entries(rec.stateByWorker)) {
      if (!isObject(entry))
        continue
      const base = deserializeCheckoutWorkerState(entry)
      if (!base)
        continue
      stateByWorker[workerId] = {
        ...base,
        additionalDirs: Array.isArray(entry.additionalDirs)
          ? entry.additionalDirs.filter((d): d is string => typeof d === 'string')
          : [],
        ...(typeof entry.provider === 'number'
          ? { provider: entry.provider as AgentProvider }
          : {}),
        ...(typeof entry.lastProvider === 'number'
          ? { lastProvider: entry.lastProvider as AgentProvider }
          : {}),
        options: stringMap(entry.options),
        startupOptions: stringMap(entry.startupOptions),
        resume: typeof entry.resume === 'string'
          ? entry.resume
          : '',
      }
    }
  }
  return {
    ...deserializeCheckoutBase(rec, origin),
    stateByWorker,
    additionalDirs: Array.isArray(rec.additionalDirs)
      ? rec.additionalDirs.filter((d): d is string => typeof d === 'string')
      : [],
    prompt: typeof rec.prompt === 'string'
      ? rec.prompt
      : '',
    ...(typeof rec.provider === 'number'
      ? { provider: rec.provider as AgentProvider }
      : {}),
    ...(typeof rec.lastProvider === 'number'
      ? { lastProvider: rec.lastProvider as AgentProvider }
      : {}),
    options: stringMap(rec.options),
    startupOptions: stringMap(rec.startupOptions),
    attachments: [],
    resume: typeof rec.resume === 'string'
      ? rec.resume
      : '',
    history: rec.history === true,
    ...(isObject(rec.memoryTask) && typeof rec.memoryTask.repository === 'string' && { memoryTask: newMemoryTask(rec.memoryTask.repository) }),
    ...(typeof rec.roleId === 'string' && { roleId: rec.roleId }),
    ...(typeof rec.roleAgentNumber === 'number' && Number.isInteger(rec.roleAgentNumber) && rec.roleAgentNumber >= 1 && { roleAgentNumber: rec.roleAgentNumber }),
    ...(typeof rec.withoutWorkspaceMemory === 'boolean' && { withoutWorkspaceMemory: rec.withoutWorkspaceMemory }),
  }
}

function deserializeTerminalForm(raw: unknown, origin: DraftSeed): TerminalDraftForm {
  const rec = isObject(raw)
    ? raw
    : {}
  const stateByWorker: Record<string, TerminalWorkerState | undefined> = {}
  if (isObject(rec.stateByWorker)) {
    for (const [workerId, entry] of Object.entries(rec.stateByWorker)) {
      if (!isObject(entry))
        continue
      const base = deserializeCheckoutWorkerState(entry)
      if (!base)
        continue
      stateByWorker[workerId] = {
        ...base,
        shell: typeof entry.shell === 'string'
          ? entry.shell
          : '',
        shellStartDir: typeof entry.shellStartDir === 'string'
          ? entry.shellStartDir
          : '',
      }
    }
  }
  return {
    ...deserializeCheckoutBase(rec, origin),
    stateByWorker,
    shell: typeof rec.shell === 'string'
      ? rec.shell
      : (origin.shell ?? ''),
    initialShell: origin.shell,
    shellStartDir: typeof rec.shellStartDir === 'string'
      ? rec.shellStartDir
      : (origin.shellStartDir ?? ''),
    initialCommand: typeof rec.initialCommand === 'string'
      ? rec.initialCommand
      : (origin.initialCommand ?? ''),
  }
}

function deserializeBrowserForm(raw: unknown, origin: DraftSeed): BrowserDraftForm {
  const rec = isObject(raw)
    ? raw
    : {}
  return {
    workerId: typeof rec.workerId === 'string'
      ? rec.workerId
      : (origin.workerId ?? ''),
    workingDir: typeof rec.workingDir === 'string'
      ? rec.workingDir
      : (origin.workingDir ?? ''),
    checkoutPinId: typeof rec.checkoutPinId === 'string'
      ? rec.checkoutPinId
      : (origin.checkoutPinId ?? ''),
    url: typeof rec.url === 'string'
      ? rec.url
      : '',
    networkWorkerId: typeof rec.networkWorkerId === 'string'
      ? rec.networkWorkerId
      : '',
    error: '',
  }
}

function deserializeComputerForm(raw: unknown, origin: DraftSeed): ComputerDraftForm {
  const rec = isObject(raw)
    ? raw
    : {}
  return {
    workerId: typeof rec.workerId === 'string'
      ? rec.workerId
      : (origin.workerId ?? ''),
    ...(isComputerSessionModeChoice(rec.mode)
      ? { mode: rec.mode }
      : {}),
    error: '',
  }
}

function serializeSeed(origin: DraftSeed): DraftSeed {
  return {
    workspaceId: origin.workspaceId,
    tileId: origin.tileId,
    ...(origin.workerId !== undefined
      ? { workerId: origin.workerId }
      : {}),
    ...(origin.workingDir !== undefined
      ? { workingDir: origin.workingDir }
      : {}),
    ...(origin.checkoutPinId !== undefined
      ? { checkoutPinId: origin.checkoutPinId }
      : {}),
    ...(origin.parentTabId !== undefined
      ? { parentTabId: origin.parentTabId }
      : {}),
    ...(origin.forkId !== undefined
      ? { forkId: origin.forkId }
      : {}),
    ...(origin.provider !== undefined
      ? { provider: origin.provider }
      : {}),
    ...(origin.mode !== undefined
      ? { mode: origin.mode }
      : {}),
    ...(origin.exact !== undefined
      ? { exact: origin.exact }
      : {}),
    ...(origin.stickyKey !== undefined
      ? { stickyKey: origin.stickyKey }
      : {}),
    ...(origin.showInventory !== undefined
      ? { showInventory: origin.showInventory }
      : {}),
    ...(origin.shell !== undefined
      ? { shell: origin.shell }
      : {}),
    ...(origin.shellStartDir !== undefined
      ? { shellStartDir: origin.shellStartDir }
      : {}),
    ...(origin.initialCommand !== undefined
      ? { initialCommand: origin.initialCommand }
      : {}),
  }
}

function deserializeSeed(raw: unknown, workspaceId: string, tileId: string): DraftSeed {
  const rec = isObject(raw)
    ? raw
    : {}
  return {
    workspaceId: typeof rec.workspaceId === 'string'
      ? rec.workspaceId
      : workspaceId,
    tileId: typeof rec.tileId === 'string'
      ? rec.tileId
      : tileId,
    ...(typeof rec.workerId === 'string'
      ? { workerId: rec.workerId }
      : {}),
    ...(typeof rec.workingDir === 'string'
      ? { workingDir: rec.workingDir }
      : {}),
    ...(typeof rec.checkoutPinId === 'string'
      ? { checkoutPinId: rec.checkoutPinId }
      : {}),
    ...(typeof rec.parentTabId === 'string'
      ? { parentTabId: rec.parentTabId }
      : {}),
    ...(typeof rec.forkId === 'string'
      ? { forkId: rec.forkId }
      : {}),
    ...(typeof rec.provider === 'number'
      ? { provider: rec.provider as AgentProvider }
      : {}),
    ...(isLaunchMode(rec.mode)
      ? { mode: rec.mode }
      : {}),
    ...(typeof rec.exact === 'boolean'
      ? { exact: rec.exact }
      : {}),
    ...(typeof rec.stickyKey === 'string'
      ? { stickyKey: rec.stickyKey }
      : {}),
    ...(typeof rec.showInventory === 'boolean'
      ? { showInventory: rec.showInventory }
      : {}),
    ...(typeof rec.shell === 'string'
      ? { shell: rec.shell }
      : {}),
    ...(typeof rec.shellStartDir === 'string'
      ? { shellStartDir: rec.shellStartDir }
      : {}),
    ...(typeof rec.initialCommand === 'string'
      ? { initialCommand: rec.initialCommand }
      : {}),
  }
}

export function serializeDraftRecord(d: DraftTab, now = Date.now()): PersistedDraftRecord {
  return {
    id: d.id,
    workspaceId: d.workspaceId,
    tileId: d.tileId,
    ...(d.leftId !== undefined
      ? { leftId: d.leftId }
      : {}),
    ...(d.rightId !== undefined
      ? { rightId: d.rightId }
      : {}),
    origin: serializeSeed(d.origin),
    mode: d.mode,
    ...(d.sharedParent !== undefined
      ? {
          sharedParent: serializeParentChoice(d.sharedParent),
        }
      : {}),
    forms: {
      agent: serializeAgentForm(d.forms.agent),
      terminal: serializeTerminalForm(d.forms.terminal, d.origin),
      browser: serializeBrowserForm(d.forms.browser),
      computer: serializeComputerForm(d.forms.computer),
    },
    implicit: d.implicit,
    review: d.review,
    scratch: d.scratch,
    ...(d.targetSectionId !== undefined
      ? { targetSectionId: d.targetSectionId }
      : {}),
    ...(d.pendingWorkspaceId !== undefined
      ? { pendingWorkspaceId: d.pendingWorkspaceId }
      : {}),
    updatedAt: now,
  }
}

export function deserializeDraftRecord(raw: unknown): DraftTab | undefined {
  if (!isObject(raw) || typeof raw.id !== 'string' || !raw.id)
    return undefined
  if (typeof raw.workspaceId !== 'string' || typeof raw.tileId !== 'string' || !raw.tileId)
    return undefined
  const origin = deserializeSeed(raw.origin, raw.workspaceId, raw.tileId)
  const rawForms = isObject(raw.forms)
    ? raw.forms
    : {}
  const forms = {
    agent: deserializeAgentForm(rawForms.agent, origin),
    terminal: deserializeTerminalForm(rawForms.terminal, origin),
    browser: deserializeBrowserForm(rawForms.browser, origin),
    computer: deserializeComputerForm(rawForms.computer, origin),
  }
  const hasSharedParent = Boolean(origin.parentTabId && !origin.forkId)
  const sharedParent = hasSharedParent
    ? deserializeParentChoice(raw.sharedParent, parentChoiceFromSeed(origin.parentTabId))
    : undefined
  return {
    id: raw.id,
    generation: 0,
    workspaceId: raw.workspaceId,
    tileId: raw.tileId,
    ...(typeof raw.leftId === 'string'
      ? { leftId: raw.leftId }
      : {}),
    ...(typeof raw.rightId === 'string'
      ? { rightId: raw.rightId }
      : {}),
    origin,
    mode: isLaunchMode(raw.mode)
      ? raw.mode
      : 'agent',
    ...(sharedParent !== undefined
      ? { sharedParent }
      : {}),
    forms,
    phase: 'editing',
    hidden: false,
    implicit: raw.implicit === true,
    scratch: raw.scratch === true,
    ...(typeof raw.targetSectionId === 'string'
      ? { targetSectionId: raw.targetSectionId }
      : {}),
    ...(typeof raw.pendingWorkspaceId === 'string'
      ? { pendingWorkspaceId: raw.pendingWorkspaceId }
      : {}),
    review: typeof raw.review === 'string'
      ? raw.review
      : '',
  }
}

export function serializeDraftTabs(drafts: DraftTabStore, now = Date.now()): PersistedDraftTabsSnapshot {
  const exported = drafts.exportPersisted()
  const items: PersistedDraftRecord[] = exported.items.map(d => serializeDraftRecord(d, now))
  return {
    items,
    selected: { ...exported.selected },
    recovered: exported.recovered.map(r => ({ id: r.id, text: r.text })),
  }
}

export function deserializeDraftTabs(raw: unknown): {
  items: DraftTab[]
  selected: Record<string, string>
  recovered: { id: string, text: string }[]
} {
  if (!isObject(raw))
    return { items: [], selected: {}, recovered: [] }
  const items: DraftTab[] = []
  const seenIds = new Set<string>()
  if (Array.isArray(raw.items)) {
    for (const entry of raw.items) {
      const draft = deserializeDraftRecord(entry)
      if (!draft || seenIds.has(draft.id))
        continue
      seenIds.add(draft.id)
      items.push(draft)
    }
  }
  const selected: Record<string, string> = {}
  if (isObject(raw.selected)) {
    for (const [tileId, draftId] of Object.entries(raw.selected)) {
      if (typeof draftId === 'string' && seenIds.has(draftId))
        selected[tileId] = draftId
    }
  }
  const recovered: { id: string, text: string }[] = []
  if (Array.isArray(raw.recovered)) {
    for (const row of raw.recovered) {
      if (isObject(row) && typeof row.id === 'string' && typeof row.text === 'string' && row.text)
        recovered.push({ id: row.id, text: row.text })
    }
  }
  return { items, selected, recovered }
}

function isEmptySnapshot(snapshot: PersistedDraftTabsSnapshot): boolean {
  return snapshot.items.length === 0 && snapshot.recovered.length === 0
}

export interface DraftTabsPersistenceOptions {
  onAccountEnd: (fn: () => void) => () => void
  debounceMs?: number
}

/** Returns whether the saved drafts of the present account are loaded. */
export function createDraftTabsPersistence(drafts: DraftTabStore, opts: DraftTabsPersistenceOptions): () => boolean {
  return createAccountSnapshotPersistence<PersistedDraftTabsSnapshot, ReturnType<typeof deserializeDraftTabs>>({
    storageKey: KEY_DRAFT_TABS,
    debounceMs: opts.debounceMs ?? PERSIST_DEBOUNCE_MS,
    onAccountEnd: opts.onAccountEnd,
    generation: drafts.generation,
    track: () => {
      serializeDraftTabs(drafts)
    },
    hasLocalData: () => !isEmptySnapshot(serializeDraftTabs(drafts)),
    serialize: () => serializeDraftTabs(drafts),
    deserialize: deserializeDraftTabs,
    hydratePersisted: decoded => drafts.hydratePersisted(decoded),
    clearAccount: () => drafts.clearAccount(),
    isEmptySnapshot,
    isEmptyDecoded: decoded => decoded.items.length === 0 && decoded.recovered.length === 0,
  })
}

/**
 * Register a `beforeunload` warning only while at least one draft has a
 * pending launch or in-memory file attachments that cannot survive reload.
 */
export function useDraftBeforeUnloadGuard(drafts: DraftTabStore): void {
  createEffect(() => {
    if (!drafts.pending().length && !drafts.hasUnsavedAttachments())
      return
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      // oxlint-disable-next-line typescript/no-deprecated -- Chromium before 119 shows the prompt only for `returnValue`
      event.returnValue = true
    }
    window.addEventListener('beforeunload', warn)
    onCleanup(() => window.removeEventListener('beforeunload', warn))
  })
}
