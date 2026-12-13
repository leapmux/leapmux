import type { DraftForm, DraftSeed, DraftTab, DraftTabStore, LaunchMode, TabPlacement } from './draftTabs.store'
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
  onStorageAccountChange,
  storageAccountId,
} from '~/lib/browserStorage'
import { hasMeaningfulFormContent, isDraftDirty } from './draftTabs.store'

export type PersistedGitModeIntent
  = | { mode: 'current' }
    | { mode: 'switch-branch', checkoutBranch: string, checkoutBranchError: string | null }
    | { mode: 'create-branch', createBranch: string, createBranchError: string | null, createBranchBase: string }
    | { mode: 'create-worktree', worktreeBranch: string, worktreeBranchError: string | null, worktreeBaseBranch: string }
    | { mode: 'use-worktree', useWorktreePath: string }

/**
 * Exact persisted fields of DraftForm.
 * Deliberately omits transient UI fields (`error`, `optionsOpen`, `edited`, `initialShell`)
 * and binary attachment payloads (`attachments` resets to `[]` on reload).
 */
export interface PersistedDraftForm {
  workerId: string
  workingDir: string
  checkoutPinId: string
  parentPlacement: TabPlacement
  parentTabId: string | null
  scratch: boolean
  additionalDirs: string[]
  prompt: string
  title: string
  generatedTitle?: boolean | undefined
  directoryChoice: 'suggested' | 'selected' | 'retained'
  directoriesByWorker: Record<string, Pick<DraftForm, 'workingDir' | 'directoryChoice'> | undefined>
  url: string
  networkWorkerId: string
  shell: string
  shellStartDir: string
  provider?: AgentProvider | undefined
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  startupOptions: Record<string, string>
  git?: PersistedGitModeIntent | undefined
  initialGitMode: GitModeToken
  resume: string
  history: boolean
}

export interface PersistedDraftRecord {
  id: string
  workspaceId: string
  tileId: string
  leftId?: string | undefined
  rightId?: string | undefined
  origin: DraftSeed
  mode: LaunchMode
  parentTabId?: string | null | undefined
  forms: Record<LaunchMode, PersistedDraftForm>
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

const LAUNCH_MODES: readonly LaunchMode[] = ['agent', 'terminal', 'browser', 'file']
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

function serializeForm(form: DraftForm, origin: DraftSeed): PersistedDraftForm {
  const directoriesByWorker: PersistedDraftForm['directoriesByWorker'] = {}
  for (const [workerId, entry] of Object.entries(form.directoriesByWorker)) {
    if (entry) {
      directoriesByWorker[workerId] = {
        workingDir: entry.workingDir,
        directoryChoice: entry.directoryChoice,
      }
    }
  }
  const options: Record<string, string> = {}
  for (const [key, value] of Object.entries(form.options))
    options[key] = value
  const startupOptions: Record<string, string> = {}
  for (const [key, value] of Object.entries(form.startupOptions))
    startupOptions[key] = value

  const persisted: PersistedDraftForm = {
    workerId: form.workerId,
    workingDir: form.workingDir,
    checkoutPinId: form.checkoutPinId,
    parentPlacement: form.parentPlacement,
    parentTabId: form.parentTabId,
    scratch: form.scratch,
    additionalDirs: [...form.additionalDirs],
    prompt: form.prompt,
    title: form.title,
    directoryChoice: form.directoryChoice,
    directoriesByWorker,
    url: form.url,
    networkWorkerId: form.networkWorkerId,
    // Omit an untouched auto-loaded default shell so reload does not treat it as an explicit edit.
    shell: form.initialShell !== undefined && form.shell === form.initialShell && form.shell !== (origin.shell ?? '')
      ? ''
      : form.shell,
    shellStartDir: form.shellStartDir,
    options,
    startupOptions,
    initialGitMode: gitModeToken(form.initialGitMode),
    resume: form.resume,
    history: form.history,
  }
  if (form.generatedTitle !== undefined)
    persisted.generatedTitle = form.generatedTitle
  if (form.provider !== undefined)
    persisted.provider = form.provider
  if (form.lastProvider !== undefined)
    persisted.lastProvider = form.lastProvider
  const git = serializeGitIntent(form.git)
  if (git !== undefined)
    persisted.git = git
  return persisted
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

function deserializeForm(raw: unknown, origin: DraftSeed, mode: LaunchMode): DraftForm {
  const rec = isRecord(raw)
    ? raw
    : {}
  const directoryChoice = rec.directoryChoice === 'selected' || rec.directoryChoice === 'retained'
    ? rec.directoryChoice
    : 'suggested'
  const directoriesByWorker: DraftForm['directoriesByWorker'] = {}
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
  const form: DraftForm = {
    workerId: typeof rec.workerId === 'string'
      ? rec.workerId
      : (origin.workerId ?? ''),
    workingDir: typeof rec.workingDir === 'string'
      ? rec.workingDir
      : (origin.workingDir ?? ''),
    checkoutPinId: typeof rec.checkoutPinId === 'string'
      ? rec.checkoutPinId
      : (origin.checkoutPinId ?? ''),
    parentPlacement: rec.parentPlacement === 'child'
      ? 'child'
      : 'top-level',
    parentTabId: rec.parentTabId === null
      ? null
      : typeof rec.parentTabId === 'string'
        ? rec.parentTabId
        : (origin.forkId
            ? ''
            : origin.parentTabId ?? ''),
    scratch: rec.scratch === true,
    additionalDirs: Array.isArray(rec.additionalDirs)
      ? rec.additionalDirs.filter((d): d is string => typeof d === 'string')
      : [],
    prompt: typeof rec.prompt === 'string'
      ? rec.prompt
      : '',
    title: typeof rec.title === 'string'
      ? rec.title
      : '',
    ...(typeof rec.generatedTitle === 'boolean'
      ? { generatedTitle: rec.generatedTitle }
      : {}),
    directoryChoice,
    directoriesByWorker,
    url: typeof rec.url === 'string'
      ? rec.url
      : '',
    networkWorkerId: typeof rec.networkWorkerId === 'string'
      ? rec.networkWorkerId
      : '',
    shell: typeof rec.shell === 'string'
      ? rec.shell
      : (origin.shell ?? ''),
    initialShell: origin.shell,
    shellStartDir: typeof rec.shellStartDir === 'string'
      ? rec.shellStartDir
      : (mode === 'terminal'
          ? (origin.shellStartDir ?? '')
          : ''),
    ...(typeof rec.provider === 'number'
      ? { provider: rec.provider as AgentProvider }
      : {}),
    ...(typeof rec.lastProvider === 'number'
      ? { lastProvider: rec.lastProvider as AgentProvider }
      : {}),
    options: stringMap(rec.options),
    startupOptions: stringMap(rec.startupOptions),
    attachments: [],
    optionsOpen: !!origin.parentTabId,
    git: deserializeGitIntent(rec.git),
    initialGitMode,
    resume: typeof rec.resume === 'string'
      ? rec.resume
      : '',
    history: rec.history === true,
    edited: false,
    error: '',
  }
  form.edited = hasMeaningfulFormContent(form, origin, mode)
  return form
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
  }
}

export function serializeDraftTabs(drafts: DraftTabStore, now = Date.now()): PersistedDraftTabsSnapshot {
  const exported = drafts.exportPersisted()
  const items: PersistedDraftRecord[] = exported.items.map(d => ({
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
    ...(d.parentTabId !== undefined
      ? { parentTabId: d.parentTabId }
      : {}),
    forms: {
      agent: serializeForm(d.forms.agent, d.origin),
      terminal: serializeForm(d.forms.terminal, d.origin),
      browser: serializeForm(d.forms.browser, d.origin),
      file: serializeForm(d.forms.file, d.origin),
    },
    implicit: d.implicit,
    review: d.review,
    updatedAt: now,
  }))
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
      if (!isRecord(entry) || typeof entry.id !== 'string' || !entry.id || seenIds.has(entry.id))
        continue
      if (typeof entry.workspaceId !== 'string' || typeof entry.tileId !== 'string' || !entry.tileId)
        continue
      seenIds.add(entry.id)
      const origin = deserializeSeed(entry.origin, entry.workspaceId, entry.tileId)
      const rawForms = isRecord(entry.forms)
        ? entry.forms
        : {}
      const forms = {} as Record<LaunchMode, DraftForm>
      for (const mode of LAUNCH_MODES)
        forms[mode] = deserializeForm(rawForms[mode], origin, mode)
      const draft: DraftTab = {
        id: entry.id,
        generation: 0,
        workspaceId: entry.workspaceId,
        tileId: entry.tileId,
        ...(typeof entry.leftId === 'string'
          ? { leftId: entry.leftId }
          : {}),
        ...(typeof entry.rightId === 'string'
          ? { rightId: entry.rightId }
          : {}),
        origin,
        mode: isLaunchMode(entry.mode)
          ? entry.mode
          : 'agent',
        ...(entry.parentTabId === null || typeof entry.parentTabId === 'string'
          ? { parentTabId: entry.parentTabId }
          : {}),
        forms,
        dirty: false,
        phase: 'editing',
        hidden: false,
        implicit: entry.implicit === true,
        review: typeof entry.review === 'string'
          ? entry.review
          : '',
      }
      draft.dirty = isDraftDirty(draft)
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

  const flushNow = () => {
    cancelDebounce()
    if (!canWrite())
      return
    const snapshot = untrack(() => serializeDraftTabs(drafts))
    if (isEmptySnapshot(snapshot) && lastPersistedEmpty)
      return
    writeOrDrop(snapshot)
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
  // fields so edits made while localStorageLoad was in flight schedule immediately
  // once hydration completes (even if localStorageLoad returned undefined).
  createEffect(() => {
    const h = hydrated()
    const snapshot = serializeDraftTabs(drafts)
    if (h === null || storageAccountId() !== h.account || drafts.generation() !== h.generation)
      return
    if (isEmptySnapshot(snapshot) && lastPersistedEmpty)
      return
    cancelDebounce()
    timer = setTimeout(() => {
      timer = undefined
      if (!canWrite())
        return
      writeOrDrop(untrack(() => serializeDraftTabs(drafts)))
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

  const onPageHide = () => flushNow()
  const onVisibilityChange = () => {
    if (document.visibilityState === 'hidden')
      flushNow()
  }
  window.addEventListener('pagehide', onPageHide)
  document.addEventListener('visibilitychange', onVisibilityChange)

  loadForCurrentAccount()

  onCleanup(() => {
    disposed = true
    cancelDebounce()
    stopAccountEnd()
    stopAccountChange()
    window.removeEventListener('pagehide', onPageHide)
    document.removeEventListener('visibilitychange', onVisibilityChange)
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
