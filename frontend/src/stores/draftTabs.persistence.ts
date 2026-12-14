import type {
  AgentDraftForm,
  BrowserDraftForm,
  CheckoutDraftBase,
  DirectoryMemory,
  DraftSeed,
  DraftTab,
  DraftTabStore,
  LaunchMode,
  ParentChoice,
  TerminalDraftForm,
} from './draftTabs.store'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GitModeIntent, GitModeToken } from '~/hooks/useGitModeState'
import type { StorageAccount } from '~/lib/browserStorage'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { GitMode, gitModeFromToken, gitModeToken } from '~/hooks/useGitModeState'
import {
  flushStorageWrites,
  KEY_DRAFT_TABS,
  localStorageDrop,
  localStorageLoad,
  localStorageStore,
  onBeforeStorageFlush,
  onStorageAccountChange,
  storageAccountId,
} from '~/lib/browserStorage'
import { parentChoiceFromSeed } from './draftTabs.store'

export type PersistedGitModeIntent
  = | { mode: 'current' }
    | { mode: 'switch-branch', checkoutBranch: string, checkoutBranchError: string | null }
    | { mode: 'create-branch', createBranch: string, createBranchError: string | null, createBranchBase: string }
    | { mode: 'create-worktree', worktreeBranch: string, worktreeBranchError: string | null, worktreeBaseBranch: string }
    | { mode: 'use-worktree', useWorktreePath: string }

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
  directoriesByWorker: Record<string, DirectoryMemory | undefined>
  git?: PersistedGitModeIntent | undefined
  initialGitMode: GitModeToken
}

export interface PersistedAgentForm extends PersistedCheckoutDraftBase {
  scratch: boolean
  additionalDirs: string[]
  prompt: string
  provider?: AgentProvider | undefined
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  startupOptions: Record<string, string>
  resume: string
  history: boolean
}

export interface PersistedTerminalForm extends PersistedCheckoutDraftBase {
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

export interface PersistedDraftForms {
  agent: PersistedAgentForm
  terminal: PersistedTerminalForm
  browser: PersistedBrowserForm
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

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isLaunchMode(value: unknown): value is LaunchMode {
  return value === 'agent' || value === 'terminal' || value === 'browser' || value === 'file'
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
  if (!isRecord(raw))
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
  if (!isRecord(raw))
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

function serializeCheckoutBase(form: CheckoutDraftBase): PersistedCheckoutDraftBase {
  const directoriesByWorker: Record<string, DirectoryMemory | undefined> = {}
  for (const [workerId, entry] of Object.entries(form.directoriesByWorker)) {
    if (entry) {
      directoriesByWorker[workerId] = {
        workingDir: entry.workingDir,
        directoryChoice: entry.directoryChoice,
      }
    }
  }
  const persisted: PersistedCheckoutDraftBase = {
    workerId: form.workerId,
    workingDir: form.workingDir,
    checkoutPinId: form.checkoutPinId,
    parent: serializeParentChoice(form.parent),
    title: form.title,
    directoryChoice: form.directoryChoice,
    directoriesByWorker,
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
  return {
    ...serializeCheckoutBase(form),
    scratch: form.scratch,
    additionalDirs: [...form.additionalDirs],
    prompt: form.prompt,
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
  }
}

function serializeTerminalForm(form: TerminalDraftForm, origin: DraftSeed): PersistedTerminalForm {
  return {
    ...serializeCheckoutBase(form),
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

function stringMap(raw: unknown): Record<string, string> {
  if (!isRecord(raw))
    return {}
  const out: Record<string, string> = {}
  for (const [key, value] of Object.entries(raw)) {
    if (typeof value === 'string')
      out[key] = value
  }
  return out
}

function deserializeCheckoutBase(raw: unknown, origin: DraftSeed): CheckoutDraftBase {
  const rec = isRecord(raw)
    ? raw
    : {}
  const directoryChoice = rec.directoryChoice === 'selected' || rec.directoryChoice === 'retained'
    ? rec.directoryChoice
    : 'suggested'
  const directoriesByWorker: Record<string, DirectoryMemory | undefined> = {}
  if (isRecord(rec.directoriesByWorker)) {
    for (const [workerId, entry] of Object.entries(rec.directoriesByWorker)) {
      if (isRecord(entry) && typeof entry.workingDir === 'string') {
        directoriesByWorker[workerId] = {
          workingDir: entry.workingDir,
          directoryChoice: entry.directoryChoice === 'selected' || entry.directoryChoice === 'retained'
            ? entry.directoryChoice
            : 'suggested',
        }
      }
    }
  }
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
    directoriesByWorker,
    optionsOpen: parent.placement === 'child',
    git: deserializeGitIntent(rec.git),
    initialGitMode,
    error: '',
  }
}

function deserializeAgentForm(raw: unknown, origin: DraftSeed): AgentDraftForm {
  const rec = isRecord(raw)
    ? raw
    : {}
  return {
    ...deserializeCheckoutBase(rec, origin),
    scratch: rec.scratch === true,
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
  }
}

function deserializeTerminalForm(raw: unknown, origin: DraftSeed): TerminalDraftForm {
  const rec = isRecord(raw)
    ? raw
    : {}
  return {
    ...deserializeCheckoutBase(rec, origin),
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
  const rec = isRecord(raw)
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
  const rec = isRecord(raw)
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
    },
    implicit: d.implicit,
    review: d.review,
    updatedAt: now,
  }
}

export function deserializeDraftRecord(raw: unknown): DraftTab | undefined {
  if (!isRecord(raw) || typeof raw.id !== 'string' || !raw.id)
    return undefined
  if (typeof raw.workspaceId !== 'string' || typeof raw.tileId !== 'string' || !raw.tileId)
    return undefined
  const origin = deserializeSeed(raw.origin, raw.workspaceId, raw.tileId)
  const rawForms = isRecord(raw.forms)
    ? raw.forms
    : {}
  const forms = {
    agent: deserializeAgentForm(rawForms.agent, origin),
    terminal: deserializeTerminalForm(rawForms.terminal, origin),
    browser: deserializeBrowserForm(rawForms.browser, origin),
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
  if (!isRecord(raw))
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
  if (isRecord(raw.selected)) {
    for (const [tileId, draftId] of Object.entries(raw.selected)) {
      if (typeof draftId === 'string' && seenIds.has(draftId))
        selected[tileId] = draftId
    }
  }
  const recovered: { id: string, text: string }[] = []
  if (Array.isArray(raw.recovered)) {
    for (const row of raw.recovered) {
      if (isRecord(row) && typeof row.id === 'string' && typeof row.text === 'string' && row.text)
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

export function createDraftTabsPersistence(drafts: DraftTabStore, opts: DraftTabsPersistenceOptions): void {
  const debounceMs = opts.debounceMs ?? PERSIST_DEBOUNCE_MS
  const [hydrated, setHydrated] = createSignal<{ account: StorageAccount, generation: number } | null>(null)
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let lastPersistedEmpty = true

  const cancelDebounce = () => {
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  const canWrite = (): boolean => {
    const h = hydrated()
    return h !== null && storageAccountId() === h.account && drafts.generation() === h.generation
  }

  const writeOrDrop = (snapshot: PersistedDraftTabsSnapshot) => {
    if (isEmptySnapshot(snapshot)) {
      lastPersistedEmpty = true
      void localStorageDrop(KEY_DRAFT_TABS)
    }
    else {
      lastPersistedEmpty = false
      void localStorageStore(KEY_DRAFT_TABS, snapshot)
    }
  }

  const queueFlush = () => {
    cancelDebounce()
    if (!canWrite())
      return
    const snapshot = untrack(() => serializeDraftTabs(drafts))
    if (isEmptySnapshot(snapshot) && lastPersistedEmpty)
      return
    writeOrDrop(snapshot)
  }

  const flushNow = () => {
    queueFlush()
    void flushStorageWrites()
  }

  const loadForCurrentAccount = () => {
    cancelDebounce()
    setHydrated(null)
    lastPersistedEmpty = true
    const account = storageAccountId()
    if (!account)
      return
    const generation = drafts.generation()
    void localStorageLoad<PersistedDraftTabsSnapshot>(KEY_DRAFT_TABS).then(
      (raw) => {
        if (disposed || storageAccountId() !== account || drafts.generation() !== generation)
          return
        if (raw) {
          const decoded = deserializeDraftTabs(raw)
          lastPersistedEmpty = decoded.items.length === 0 && decoded.recovered.length === 0
          drafts.hydratePersisted(decoded)
        }
        setHydrated({ account, generation })
      },
      () => {
        if (disposed || storageAccountId() !== account || drafts.generation() !== generation)
          return
        setHydrated({ account, generation })
      },
    )
  }

  // Reactive persistence effect: tracks hydrated() as well as all persistable draft
  // fields once hydrated so edits made while localStorageLoad was in flight schedule
  // immediately when hydration completes (hydrated() flips from null to ready).
  createEffect(() => {
    const h = hydrated()
    if (h === null || storageAccountId() !== h.account || drafts.generation() !== h.generation)
      return
    const snapshot = serializeDraftTabs(drafts)
    cancelDebounce()
    if (isEmptySnapshot(snapshot) && lastPersistedEmpty)
      return
    timer = setTimeout(() => {
      timer = undefined
      if (!canWrite())
        return
      writeOrDrop(snapshot)
    }, debounceMs)
  })

  const stopAccountEnd = opts.onAccountEnd(() => {
    flushNow()
    setHydrated(null)
    drafts.clearAccount()
  })

  const stopAccountChange = onStorageAccountChange(() => {
    cancelDebounce()
    setHydrated(null)
    drafts.clearAccount()
    loadForCurrentAccount()
  })

  const stopUnloadFlush = onBeforeStorageFlush(queueFlush)

  loadForCurrentAccount()

  onCleanup(() => {
    disposed = true
    cancelDebounce()
    stopAccountEnd()
    stopAccountChange()
    stopUnloadFlush()
    drafts.clearAccount()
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
      event.returnValue = true
    }
    window.addEventListener('beforeunload', warn)
    onCleanup(() => window.removeEventListener('beforeunload', warn))
  })
}
