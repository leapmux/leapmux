import type { DraftPlacement, StripItem } from './draftStrip'
import type { MemoryTask } from './memoryTask'
import type { ComputerSessionModeChoice, Tab } from './tab.types'
import type { TilePlacement } from './tilePlacement'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { GitPathInfoSeed } from '~/hooks/useGitPathInfo'
import { batch, createSignal, untrack } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { clearAttachments, clearAttachmentsWithPrefix, DRAFT_ATTACHMENT_KEY_PREFIX, draftAttachmentKey } from '~/components/chat/attachments'
import { GitMode } from '~/hooks/useGitModeState'
import { splitQuickFolderLabel } from '~/lib/paths'
import { generateId } from '~/lib/sync/id'
import { draftStrip, isDraftPublication } from './draftStrip'
import { withoutTaskText } from './memoryTask'
import { createTilePlacement } from './tilePlacement'

export type LaunchMode = 'agent' | 'terminal' | 'browser' | 'computer' | 'file'
export type FormLaunchMode = 'agent' | 'terminal' | 'browser' | 'computer'
export type CheckoutLaunchMode = 'agent' | 'terminal'
export type TabPlacement = 'top-level' | 'child'

export type ParentChoice
  = | { placement: 'top-level', lastParentTabId?: string | undefined }
    | { placement: 'child', status: 'unset' }
    | { placement: 'child', status: 'selected', tabId: string }
    | { placement: 'child', status: 'unavailable' }

export function parentChoiceFromSeed(parentTabId: string | undefined): ParentChoice {
  return parentTabId
    ? { placement: 'child', status: 'selected', tabId: parentTabId }
    : { placement: 'top-level' }
}

export function parentChoiceTabId(choice: ParentChoice | undefined): string | undefined {
  return choice?.placement === 'child' && choice.status === 'selected'
    ? choice.tabId
    : undefined
}

export function parentChoiceEquals(a: ParentChoice | undefined, b: ParentChoice | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b)
    return false
  if (a.placement !== b.placement)
    return false
  if (a.placement === 'top-level')
    return true
  if (b.placement !== 'child')
    return false
  if (a.status !== b.status)
    return false
  return a.status !== 'selected' || (b.status === 'selected' && a.tabId === b.tabId)
}

/** Synthetic tile ID for the no-workspace welcome launcher before a workspace is created. */
export const NO_WORKSPACE_TILE_ID = '__no_workspace__'

export interface DraftSeed {
  workspaceId: string
  tileId: string
  workerId?: string | undefined
  workingDir?: string | undefined
  checkoutPinId?: string | undefined
  parentTabId?: string | undefined
  focusedTabId?: string | undefined
  forkId?: string | undefined
  provider?: AgentProvider | undefined
  mode?: LaunchMode | undefined
  exact?: boolean | undefined
  stickyKey?: string | undefined
  pathInfoSeed?: GitPathInfoSeed | undefined
  showInventory?: boolean
  shell?: string | undefined
  shellStartDir?: string | undefined
  initialCommand?: string | undefined
  initialPrompt?: string | undefined
}

export interface DraftAttachmentMeta {
  id: string
  filename: string
  mimeType: string
  size: number
}

export interface CheckoutWorkerState {
  workingDir: string
  directoryChoice: 'suggested' | 'selected' | 'retained'
  checkoutPinId: string
  git?: GitModeIntent | undefined
  initialGitMode: GitMode
  scratch: boolean
}

export interface AgentWorkerState extends CheckoutWorkerState {
  additionalDirs: string[]
  provider?: AgentProvider | undefined
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  startupOptions: Record<string, string>
  resume: string
}

export interface TerminalWorkerState extends CheckoutWorkerState {
  shell: string
  initialShell?: string | undefined
  shellStartDir: string
}

export interface CheckoutDraftBase {
  workerId: string
  workingDir: string
  checkoutPinId: string
  parent: ParentChoice
  title: string
  generatedTitle?: boolean | undefined
  directoryChoice: 'suggested' | 'selected' | 'retained'
  optionsOpen: boolean
  git?: GitModeIntent | undefined
  /** Baseline Git mode applied at open time (including sticky repo Git mode) so sticky defaults do not mark a fresh draft dirty. */
  initialGitMode: GitMode
  error: string
}

export interface AgentDraftForm extends CheckoutDraftBase {
  stateByWorker: Record<string, AgentWorkerState | undefined>
  additionalDirs: string[]
  prompt: string
  provider?: AgentProvider | undefined
  /** Effective provider that owns the saved startup options and resume handle. */
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  /** Explicit user overrides for immutable startup options (e.g., Muse startup groups). */
  startupOptions: Record<string, string>
  /** Lightweight metadata for in-memory pre-launch attachments (bytes live in attachments.ts cache). */
  attachments: DraftAttachmentMeta[]
  resume: string
  history: boolean
  memoryTask?: MemoryTask | undefined
  /** The role of the new agent. Empty for **No Role**, and undefined before a choice, when a fork has the role of its source. */
  roleId?: string | undefined
  /** 1-based index of an agent explicitly clicked in **Agents of …**. Undefined until the user clicks one. */
  roleAgentNumber?: number | undefined
  /** Undefined before a choice, when a fork has the choice of its source. */
  withoutWorkspaceMemory?: boolean | undefined
}

export interface TerminalDraftForm extends CheckoutDraftBase {
  stateByWorker: Record<string, TerminalWorkerState | undefined>
  shell: string
  /** Auto-loaded default shell for this draft, used to tell user changes from defaults. */
  initialShell?: string | undefined
  shellStartDir: string
  initialCommand: string
}

export interface BrowserDraftForm {
  workerId: string
  workingDir: string
  checkoutPinId: string
  url: string
  networkWorkerId: string
  profileId?: string
  error: string
}

/** A Computer tab shows a desktop, so its form has neither a folder nor a checkout pin. */
export interface ComputerDraftForm {
  workerId: string
  /** The session mode that the user selected. Undefined before a choice, when the operating system of the Worker decides. */
  mode?: ComputerSessionModeChoice | undefined
  error: string
}

export interface DraftForms {
  agent: AgentDraftForm
  terminal: TerminalDraftForm
  browser: BrowserDraftForm
  computer: ComputerDraftForm
}

export type DraftFormPatch = Partial<AgentDraftForm> | Partial<TerminalDraftForm> | Partial<BrowserDraftForm> | Partial<ComputerDraftForm>

export interface DraftTab extends DraftPlacement {
  generation: number
  tileId: string
  workspaceId: string
  origin: DraftSeed
  mode: LaunchMode
  /** Shared parent placement for child-tab launchers (when `origin.parentTabId` is set and not a fork). */
  sharedParent?: ParentChoice | undefined
  forms: DraftForms
  fileError?: string | undefined
  phase: 'editing' | 'sending' | 'pending' | 'published'
  /** Start the agent or the terminal in a new scratch folder of the Worker. */
  scratch: boolean
  /** The sidebar section of the workspace that this draft creates. Empty uses the default section. */
  targetSectionId?: string | undefined
  /**
   * The workspace that a launch of this draft asked the Hub to create. It stays until the
   * first tile of the workspace arrives, so a retry and a reload continue the same attempt.
   */
  pendingWorkspaceId?: string | undefined
  hidden: boolean
  implicit: boolean
  /** True while this draft is a hidden background-launch tracking copy. */
  detached?: boolean
  review: string
}

const DRAFT_LABEL_MAX_CHARS = 28
export const FORM_LAUNCH_MODES: readonly FormLaunchMode[] = ['agent', 'terminal', 'browser', 'computer']

export function draftFormError(draft: DraftTab): string {
  return draft.mode === 'file'
    ? (draft.fileError ?? '')
    : draft.forms[draft.mode].error
}

export function draftCheckoutPinId(draft: DraftTab): string {
  return draft.mode === 'file' || draft.mode === 'computer'
    ? ''
    : draft.forms[draft.mode].checkoutPinId
}

function firstNonEmptyLine(text: string): string {
  let start = 0
  while (start < text.length) {
    let end = text.indexOf('\n', start)
    if (end === -1)
      end = text.length
    const line = text.slice(start, end).trim()
    if (line.length > 0)
      return line
    start = end + 1
  }
  return ''
}

function truncateDraftLabel(text: string): string {
  const clean = text.trim()
  if (clean.length <= DRAFT_LABEL_MAX_CHARS)
    return clean
  return `${clean.slice(0, DRAFT_LABEL_MAX_CHARS - 1).trimEnd()}…`
}

function formatBrowserDraftLabel(rawUrl: string): string {
  const trimmed = rawUrl.trim()
  if (!trimmed)
    return ''
  try {
    const parsed = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed)
      ? trimmed
      : `http://${trimmed}`)
    const path = parsed.pathname === '/'
      ? ''
      : parsed.pathname
    return truncateDraftLabel(`${parsed.host}${path}`)
  }
  catch {
    return truncateDraftLabel(trimmed)
  }
}

export function draftTabLabel(draft: DraftTab): string {
  if (draft.phase !== 'editing')
    return 'Pending Launch'
  if (draft.mode === 'agent') {
    const firstLine = firstNonEmptyLine(draft.forms.agent.prompt)
    if (firstLine)
      return truncateDraftLabel(firstLine)
    const { attachments } = draft.forms.agent
    if (attachments.length === 1)
      return truncateDraftLabel(attachments[0]!.filename)
    if (attachments.length > 1)
      return `${attachments.length} attachments`
  }
  if (draft.mode === 'terminal') {
    const firstLine = firstNonEmptyLine(draft.forms.terminal.initialCommand)
    if (firstLine)
      return truncateDraftLabel(firstLine)
  }
  if (draft.mode === 'browser') {
    const snippet = formatBrowserDraftLabel(draft.forms.browser.url)
    if (snippet)
      return snippet
  }
  if (draft.mode === 'computer')
    return 'Computer'
  if (draft.mode === 'agent' || draft.mode === 'terminal') {
    const activeForm = draft.forms[draft.mode]
    const hasExplicitDir = activeForm.directoryChoice === 'selected' || activeForm.directoryChoice === 'retained'
    if (hasExplicitDir && activeForm.workingDir.trim()) {
      const { name } = splitQuickFolderLabel(activeForm.workingDir.trim())
      if (name)
        return truncateDraftLabel(name)
    }
  }
  return 'New Tab'
}

function hasMeaningfulCheckoutBase(f: CheckoutDraftBase, origin: DraftSeed): boolean {
  const hasExplicitDir = f.directoryChoice === 'selected' || f.directoryChoice === 'retained'
  const dirChanged = hasExplicitDir && f.workingDir !== (origin.workingDir ?? '')
  const gitChanged = (f.git?.mode ?? f.initialGitMode) !== f.initialGitMode
  const formParentChanged = !parentChoiceEquals(f.parent, { placement: 'top-level' })
  const userEditedTitle = f.generatedTitle !== true && f.title.trim() !== ''
  return dirChanged || gitChanged || formParentChanged || userEditedTitle
}

/** Whether `mode` holds user-authored input (prompt, attachments, command, or URL) rather than only configuration. */
export function hasAuthoredFormContent(forms: DraftForms, origin: DraftSeed, mode: FormLaunchMode): boolean {
  switch (mode) {
    case 'agent': {
      const f = forms.agent
      return f.prompt.trim() !== '' || f.attachments.length > 0
    }
    case 'terminal':
      return forms.terminal.initialCommand.trim() !== (origin.initialCommand ?? '').trim()
    case 'browser':
      return forms.browser.url.trim() !== ''
    case 'computer':
      return false
  }
}

export function hasMeaningfulFormContent(forms: DraftForms, origin: DraftSeed, mode: FormLaunchMode): boolean {
  switch (mode) {
    case 'agent': {
      const f = forms.agent
      return f.prompt.trim() !== ''
        || f.attachments.length > 0
        || f.resume.trim() !== ''
        || f.additionalDirs.length > 0
        || Object.keys(f.options).length > 0
        || Object.keys(f.startupOptions).length > 0
        || f.memoryTask !== undefined
        || f.roleId !== undefined
        || f.withoutWorkspaceMemory !== undefined
        || hasMeaningfulCheckoutBase(f, origin)
    }
    case 'terminal': {
      const f = forms.terminal
      const shellBaseline = f.initialShell ?? origin.shell ?? ''
      const shellChanged = f.shell !== '' && f.shell !== shellBaseline
      return f.initialCommand.trim() !== (origin.initialCommand ?? '').trim()
        || f.shellStartDir.trim() !== (origin.shellStartDir ?? '').trim()
        || shellChanged
        || hasMeaningfulCheckoutBase(f, origin)
    }
    case 'browser': {
      const f = forms.browser
      return f.url.trim() !== ''
        || (f.networkWorkerId !== '' && f.networkWorkerId !== f.workerId)
    }
    case 'computer':
      return forms.computer.mode !== undefined
  }
}

export function isDraftDirty(draft: DraftTab): boolean {
  const baselineSharedParent = draft.origin.parentTabId && !draft.origin.forkId
    ? parentChoiceFromSeed(draft.origin.parentTabId)
    : undefined
  if (draft.scratch || !parentChoiceEquals(draft.sharedParent, baselineSharedParent))
    return true
  return FORM_LAUNCH_MODES.some(mode => hasMeaningfulFormContent(draft.forms, draft.origin, mode))
}

type Retry = () => Promise<boolean>
export interface DraftOrigin {
  id: string
  tileId: string
  leftId?: string | undefined
  rightId?: string | undefined
  isCurrent: () => boolean
  onPrepared: (tabId: string, type: TabType, workerId: string, retry: Retry) => void
  onEnded?: () => void
}

function checkoutBase(seed: DraftSeed): CheckoutDraftBase {
  return {
    workerId: seed.workerId ?? '',
    workingDir: seed.workingDir ?? '',
    checkoutPinId: seed.checkoutPinId ?? '',
    parent: { placement: 'top-level' },
    title: '',
    directoryChoice: seed.exact && seed.workingDir
      ? 'selected'
      : 'suggested',
    optionsOpen: false,
    initialGitMode: GitMode.Current,
    error: '',
  }
}

/**
 * The patch that clears each field of a form that a scratch launch cannot carry. The Worker
 * refuses a request that has `scratch` and one of these fields. This is the one list of them.
 */
export function scratchFormPatch<M extends 'agent' | 'terminal'>(mode: M): Partial<DraftForms[M]>
export function scratchFormPatch(mode: 'agent' | 'terminal'): Partial<AgentDraftForm> | Partial<TerminalDraftForm> {
  const checkout = {
    workingDir: '',
    checkoutPinId: '',
    git: undefined,
    initialGitMode: GitMode.Current,
  }
  return mode === 'agent'
    ? { ...checkout, additionalDirs: [], resume: '' }
    : { ...checkout, shellStartDir: '' }
}

function agentForm(seed: DraftSeed): AgentDraftForm {
  return {
    ...checkoutBase(seed),
    stateByWorker: {},
    additionalDirs: [],
    provider: seed.provider,
    prompt: seed.initialPrompt ?? '',
    options: {},
    startupOptions: {},
    attachments: [],
    resume: '',
    history: !!seed.forkId,
  }
}

function terminalForm(seed: DraftSeed): TerminalDraftForm {
  return {
    ...checkoutBase(seed),
    stateByWorker: {},
    shell: seed.shell ?? '',
    initialShell: seed.shell,
    shellStartDir: seed.shellStartDir ?? '',
    initialCommand: seed.initialCommand ?? '',
  }
}

function browserForm(seed: DraftSeed): BrowserDraftForm {
  return {
    workerId: seed.workerId ?? '',
    workingDir: seed.workingDir ?? '',
    checkoutPinId: seed.checkoutPinId ?? '',
    url: '',
    networkWorkerId: '',
    error: '',
  }
}

function computerForm(seed: DraftSeed): ComputerDraftForm {
  return {
    workerId: seed.workerId ?? '',
    error: '',
  }
}

/** Whether both seeds ask for the same launch, apart from its location and its mode. */
function isSameLaunch(a: DraftSeed, b: DraftSeed): boolean {
  return a.workspaceId === b.workspaceId
    && a.parentTabId === b.parentTabId
    && a.checkoutPinId === b.checkoutPinId
    && a.shell === b.shell
    && a.shellStartDir === b.shellStartDir
    && a.initialCommand === b.initialCommand
    && a.showInventory === b.showInventory
    && a.provider === b.provider
    && a.forkId === b.forkId
    && !!a.exact === !!b.exact
    && a.stickyKey === b.stickyKey
}

function isSameLocation(
  a: { workerId?: string | undefined, workingDir?: string | undefined },
  b: { workerId?: string | undefined, workingDir?: string | undefined },
): boolean {
  return (a.workerId ?? '') === (b.workerId ?? '') && (a.workingDir ?? '') === (b.workingDir ?? '')
}

/**
 * Whether the user selected another Worker in the launcher. `isDraftDirty` does not count this
 * choice. The Computer launcher also selects a Worker by itself, so there the choice counts only
 * after an edit of the user.
 */
function hasSwitchedWorker(draft: DraftTab, userEdited: boolean): boolean {
  if (draft.mode === 'file')
    return false
  if (draft.mode === 'browser')
    return !!draft.origin.workerId && draft.forms.browser.workerId !== draft.origin.workerId
  if (draft.mode === 'computer')
    return userEdited && !!draft.origin.workerId && draft.forms.computer.workerId !== draft.origin.workerId
  return Object.keys(draft.forms[draft.mode].stateByWorker).length > 0
}

export function newDraft(seed: DraftSeed, generation: number): DraftTab {
  return {
    id: generateId(),
    generation,
    workspaceId: seed.workspaceId,
    tileId: seed.tileId,
    origin: { ...seed },
    mode: seed.mode ?? 'agent',
    ...(seed.parentTabId && !seed.forkId
      ? {
          sharedParent: parentChoiceFromSeed(seed.parentTabId),
        }
      : {}),
    hidden: false,
    implicit: false,
    phase: 'editing',
    scratch: false,
    review: '',
    forms: {
      agent: agentForm(seed),
      terminal: terminalForm(seed),
      browser: browserForm(seed),
      computer: computerForm(seed),
    },
  }
}

export function createDraftTabStore(opts?: {
  placement?: TilePlacement
  onBeforeSelectDraft?: () => void
}) {
  const [state, set] = createStore({
    generation: 0,
    items: [] as DraftTab[],
    selected: {} as Record<string, string | undefined>,
    recovered: [] as { id: string, text: string }[],
  })
  const placement = opts?.placement ?? createTilePlacement()
  const effectiveTileId = (draft: DraftTab) => placement.effective(draft.tileId, draft).tileId
  const editVersions = new Map<string, number>()
  const editVersion = (id: string) => editVersions.get(id) ?? 0
  const retries = new Map<string, Retry>()
  let selectionVersion = 0
  const [tileSelectionVersions, setTileSelectionVersion] = createStore<Record<string, number | undefined>>({})
  interface StripReveal {
    key: string
    revision: number
  }
  const [stripReveals, setStripReveals] = createStore<Record<string, StripReveal | undefined>>({})
  // A draft's request follows the selected draft through promotion and refusal.
  const [draftReveals, setDraftReveals] = createStore<Record<string, StripReveal | undefined>>({})
  let revealRevision = 0
  const revealSelectedTab = (tileId: string, key: string) => {
    setStripReveals(tileId, { key, revision: ++revealRevision })
  }
  const recordSelection = (tileId: string, key?: string) => {
    if (key)
      revealSelectedTab(tileId, key)
    else
      setStripReveals(tileId, undefined)
    setTileSelectionVersion(tileId, ++selectionVersion)
  }
  const get = (id: string | undefined) => id
    ? state.items.find(d => d.id === id)
    : undefined
  const selected = (tileId: string) => {
    if (!placement.pending().length)
      return get(state.selected[tileId])
    let latest = tileSelectionVersions[tileId] ?? 0
    let chosen: DraftTab | undefined
    for (const draft of state.items) {
      if (state.selected[draft.tileId] !== draft.id || effectiveTileId(draft) !== tileId)
        continue
      const revision = tileSelectionVersions[draft.tileId] ?? 0
      if (selectionWins(draft.id, revision, chosen?.id, latest)) {
        latest = revision
        chosen = draft
      }
    }
    return chosen
  }
  function stripReveal(tileId: string) {
    const draftId = selected(tileId)?.id
    const draftReveal = draftId ? draftReveals[draftId] : undefined
    const tileReveal = stripReveals[tileId]
    return draftReveal && (!tileReveal || draftReveal.revision > tileReveal.revision) ? draftReveal : tileReveal
  }
  function finishStripReveal(tileId: string, revision: number) {
    if (stripReveal(tileId)?.revision !== revision)
      return
    const draftId = selected(tileId)?.id
    batch(() => {
      setStripReveals(tileId, undefined)
      if (draftId)
        setDraftReveals(draftId, undefined)
    })
  }
  function selectionWins(candidate: string, version: number, current: string | undefined, currentVersion: number) {
    return version > currentVersion || (version === currentVersion && (!current || candidate > current))
  }
  const update = (id: string, change: Partial<DraftTab>) => {
    set('items', d => d.id === id, change)
  }
  const selectDraft = (id: string) => {
    const d = get(id)
    if (!d)
      return
    opts?.onBeforeSelectDraft?.()
    batch(() => {
      setTileSelectionVersion(d.tileId, ++selectionVersion)
      setStripReveals(effectiveTileId(d), undefined)
      setDraftReveals(id, { key: `draft:${id}`, revision: ++revealRevision })
      update(id, { hidden: false })
      set('selected', d.tileId, id)
    })
  }
  function selectReal(tileId: string, key?: string) {
    const active = selected(tileId)
    batch(() => {
      recordSelection(tileId, key)
      if (active) {
        setDraftReveals(active.id, undefined)
        set('selected', active.tileId, undefined)
      }
      set('selected', tileId, undefined)
    })
  }
  function stripForTile(tileId: string, tabs: readonly Tab[]) {
    return draftStrip(tabs, state.items.filter(d => effectiveTileId(d) === tileId && !d.hidden && !d.implicit))
  }
  function hasLiveDraftsOnTile(tileId: string): boolean {
    return state.items.some(d => effectiveTileId(d) === tileId && (!d.implicit || d.phase !== 'editing'))
  }
  function displayedItem(tileId: string, active: Tab | undefined, tabs: readonly Tab[]): StripItem | undefined {
    const draft = selected(tileId)
    if (draft) {
      const tab = draft.preparedTabId && tabs.find(tab => isDraftPublication(draft, tab))
      return tab
        ? { kind: 'crdt', tab }
        : { kind: 'draft', draft }
    }
    if (active)
      return { kind: 'crdt', tab: active }
    // The last tab left the tile, and it was the selected one. Show a draft that stays there, not a new empty one.
    return tabs.length === 0
      ? stripForTile(tileId, tabs).at(-1)
      : undefined
  }
  function openDraft(seed: DraftSeed, tabs: readonly Tab[] = [], activeId?: string, select = true): DraftTab {
    const untouched = state.items.filter(d => effectiveTileId(d) === seed.tileId && !isDraftDirty(d) && d.phase === 'editing'
      && d.mode === (seed.mode ?? 'agent') && !d.review && isSameLaunch(d.origin, seed))
    // A draft shows the location of its seed until the user or a fallback
    // changes it, so compare both.
    const existing = untouched.find(d => (d.mode !== 'file' && isSameLocation(d.forms[d.mode], seed))
      || (!hasSwitchedWorker(d, editVersion(d.id) > 0) && isSameLocation(d.origin, seed)))
    if (existing) {
      batch(() => {
        update(existing.id, { implicit: false })
        if (seed.initialPrompt !== undefined && existing.mode === 'agent')
          set('items', d => d.id === existing.id, 'forms', 'agent', 'prompt', seed.initialPrompt)
        if (select)
          selectDraft(existing.id)
      })
      return get(existing.id) ?? existing
    }
    if (select) {
      // A draft that took over the location of another tab holds nothing of the
      // user. Move it to the new location instead of adding one for each tab.
      const stale = seed.exact
        ? undefined
        : untouched.find(d => !hasSwitchedWorker(d, editVersion(d.id) > 0))
      const tileDrafts = state.items.filter(d => effectiveTileId(d) === seed.tileId)
      const sole = tabs.length === 0 && tileDrafts.length === 1
        ? tileDrafts[0]
        : undefined
      const replaced = stale ?? (sole && !isDraftDirty(sole) && sole.phase === 'editing' && !sole.review
        ? sole
        : undefined)
      if (replaced) {
        const replacement = {
          ...newDraft({ ...seed, tileId: placement.origin(seed.tileId) }, state.generation),
          leftId: replaced.leftId,
          rightId: replaced.rightId,
        }
        batch(() => {
          setDraftReveals(replaced.id, undefined)
          set('items', items => items.map(item => (item.id === replaced.id
            ? replacement
            : item)))
          selectDraft(replacement.id)
        })
        return get(replacement.id)!
      }
    }
    const displayed = displayedItem(seed.tileId, tabs.find(tab => tab.id === activeId), tabs)
    const current = displayed?.kind === 'draft'
      ? displayed.draft
      : undefined
    const displayedTabId = displayed?.kind === 'crdt'
      ? displayed.tab.id
      : undefined
    const left = displayedTabId !== undefined
      ? tabs.findIndex(t => t.id === displayedTabId)
      : -1
    const draft = newDraft({ ...seed, tileId: placement.origin(seed.tileId) }, state.generation)
    if (current) {
      draft.leftId = current.leftId
      draft.rightId = current.rightId
    }
    else if (left >= 0) {
      draft.leftId = tabs[left]?.id
      draft.rightId = tabs[left + 1]?.id
    }
    else if (tabs.length > 0) {
      draft.leftId = tabs[tabs.length - 1]?.id
      draft.rightId = undefined
    }
    const strip = stripForTile(seed.tileId, tabs)
    const following = left >= 0
      ? strip[strip.findIndex(item => item.kind === 'crdt' && item.tab.id === displayedTabId) + 1]
      : undefined
    const index = current
      ? state.items.indexOf(current) + 1
      : following?.kind === 'draft'
        ? state.items.indexOf(following.draft)
        : state.items.length
    batch(() => {
      set('items', produce(items => items.splice(index, 0, draft)))
      if (select)
        selectDraft(draft.id)
    })
    return get(draft.id)!
  }
  function promote(id: string) {
    const d = get(id)
    if (d?.implicit) {
      update(id, { implicit: false })
      selectDraft(id)
    }
  }
  function empty(seed: DraftSeed) {
    const existing = state.items.find(d => effectiveTileId(d) === seed.tileId && d.implicit)
    if (existing)
      return existing
    const draft = newDraft({ ...seed, tileId: placement.origin(seed.tileId) }, state.generation)
    draft.implicit = true
    set('items', items => [...items, draft])
    return get(draft.id)!
  }
  /** The draft of the launcher without a workspace. */
  function welcome(): DraftTab {
    return selected(NO_WORKSPACE_TILE_ID)
      ?? untrack(() => empty({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID }))
  }
  function markUserEdit(id: string) {
    editVersions.set(id, editVersion(id) + 1)
    promote(id)
  }
  function editSettings(id: string, change: Partial<Pick<DraftTab, 'mode' | 'scratch' | 'sharedParent'>>, user = true) {
    if (get(id)?.phase !== 'editing')
      return
    batch(() => {
      if (user)
        markUserEdit(id)
      update(id, change)
    })
  }
  function editForm<M extends FormLaunchMode>(id: string, mode: M, patch: Partial<DraftForms[M]>, user = true) {
    const d = get(id)
    if (d?.phase !== 'editing')
      return
    batch(() => {
      if (user)
        markUserEdit(id)
      if (mode === 'agent') {
        set('items', item => item.id === id, 'forms', 'agent', { ...patch as Partial<AgentDraftForm> })
      }
      else if (mode === 'terminal') {
        const current = d.forms.terminal
        const nextPatch: Partial<TerminalDraftForm> = { ...patch as Partial<TerminalDraftForm> }
        if (!user && nextPatch.shell !== undefined && current.shell === '' && current.initialShell === undefined)
          nextPatch.initialShell = nextPatch.shell
        set('items', item => item.id === id, 'forms', 'terminal', nextPatch)
      }
      else if (mode === 'browser') {
        set('items', item => item.id === id, 'forms', 'browser', { ...patch as Partial<BrowserDraftForm> })
      }
      else {
        set('items', item => item.id === id, 'forms', 'computer', { ...patch as Partial<ComputerDraftForm> })
      }
    })
  }
  function edit(id: string, patch: DraftFormPatch, user = true) {
    const d = get(id)
    if (d?.phase !== 'editing' || d.mode === 'file')
      return
    editForm(id, d.mode, patch as Partial<DraftForms[typeof d.mode]>, user)
  }
  function normalizeRestoredDraft(raw: DraftTab, forceExplicit: boolean): DraftTab {
    return {
      ...raw,
      generation: state.generation,
      hidden: false,
      phase: 'editing',
      ...(forceExplicit
        ? { implicit: false }
        : {}),
    }
  }
  function restoreDraft(snapshot: DraftTab, wasSelected: boolean) {
    if (get(snapshot.id))
      return get(snapshot.id)!
    const restored = normalizeRestoredDraft(snapshot, true)
    batch(() => {
      set('items', items => [...items, restored])
      if (wasSelected)
        selectDraft(restored.id)
    })
    return get(restored.id)!
  }
  function replaceDraft(id: string, snapshot: DraftTab, select = true) {
    const existing = get(id)
    if (!existing)
      return restoreDraft(snapshot, select)
    const replacement = normalizeRestoredDraft({
      ...snapshot,
      tileId: existing.tileId,
      ...(existing.leftId !== undefined
        ? { leftId: existing.leftId }
        : {}),
      ...(existing.rightId !== undefined
        ? { rightId: existing.rightId }
        : {}),
    }, true)
    retries.delete(id)
    if (replacement.id !== id)
      clearAttachments(draftAttachmentKey(id))
    batch(() => {
      setDraftReveals(id, undefined)
      set('items', items => items.map(item => (item.id === id
        ? replacement
        : item)))
      if (select)
        selectDraft(replacement.id)
    })
    return get(replacement.id)!
  }
  function hydratePersisted(snapshot: {
    items: DraftTab[]
    selected: Record<string, string>
    recovered: { id: string, text: string }[]
  }) {
    batch(() => {
      const existingIds = new Set(state.items.map(item => item.id))
      const added: DraftTab[] = []
      for (const raw of snapshot.items) {
        if (existingIds.has(raw.id))
          continue
        existingIds.add(raw.id)
        added.push(normalizeRestoredDraft(raw, false))
      }
      if (added.length) {
        set('items', items => [
          ...added,
          ...items,
        ])
      }
      const allIds = new Set(state.items.map(item => item.id))
      for (const [tileId, draftId] of Object.entries(snapshot.selected)) {
        if (!allIds.has(draftId))
          continue
        // Never override a tile where the user already selected a tab or opened a draft while load was in flight.
        if (tileSelectionVersions[tileId] !== undefined || state.selected[tileId])
          continue
        set('selected', tileId, draftId)
      }
      if (snapshot.recovered.length) {
        const seenRecovered = new Set(state.recovered.map(r => r.id))
        const extra = snapshot.recovered.filter(r => !seenRecovered.has(r.id))
        if (extra.length) {
          set('recovered', rows => [
            ...rows,
            ...extra,
          ])
        }
      }
    })
  }
  function exportPersisted() {
    // A draft that waits for its workspace also leaves the phase `editing`. A reload must
    // return its prompt and the ID of the workspace, which can exist already.
    const items = state.items.filter(d => (d.phase === 'editing' || d.pendingWorkspaceId !== undefined)
      && !d.detached && (!d.implicit || isDraftDirty(d)))
    const ids = new Set(items.map(d => d.id))
    const selectedMap: Record<string, string> = {}
    for (const [tileId, draftId] of Object.entries(state.selected)) {
      if (draftId && ids.has(draftId))
        selectedMap[tileId] = draftId
    }
    return {
      items,
      selected: selectedMap,
      recovered: state.recovered.map(row => ({ id: row.id, text: row.text })),
    }
  }
  function remove(id: string) {
    const d = get(id)
    retries.delete(id)
    editVersions.delete(id)
    clearAttachments(draftAttachmentKey(id))
    if (!d)
      return
    batch(() => {
      setDraftReveals(id, undefined)
      if (selected(effectiveTileId(d)) === d)
        selectReal(effectiveTileId(d))
      set('items', items => items.filter(item => item.id !== id))
    })
  }
  function closeDraft(id: string, tabs: readonly Tab[] = [], activate?: (tab: Tab) => void) {
    const d = get(id)
    if (!d)
      return
    const strip = stripForTile(effectiveTileId(d), tabs)
    const i = strip.findIndex(row => row.kind === 'draft' && row.draft.id === id)
    const next = selected(effectiveTileId(d)) === d && i >= 0
      ? strip[i + 1] ?? strip[i - 1]
      : undefined
    batch(() => {
      if (d.phase === 'editing') {
        remove(id)
      }
      else {
        update(id, { hidden: true })
        if (selected(effectiveTileId(d)) === d)
          selectReal(effectiveTileId(d))
      }
      if (next?.kind === 'draft')
        selectDraft(next.draft.id)
      else if (next)
        activate?.(next.tab)
    })
  }
  function adoptWorkspace(id: string, workspaceId: string, tileId: string) {
    const d = get(id)
    if (!d || d.workspaceId)
      return
    const oldTileId = d.tileId
    batch(() => {
      if (state.selected[oldTileId] === id)
        set('selected', oldTileId, undefined)
      set('items', items => items.filter(item => !(item.tileId === tileId && item.implicit && item.id !== id)))
      set('items', item => item.id === id, {
        workspaceId,
        tileId,
        implicit: false,
        pendingWorkspaceId: undefined,
        targetSectionId: undefined,
        origin: {
          ...d.origin,
          workspaceId,
          tileId,
        },
      })
      selectDraft(id)
    })
  }
  function remap(from: string, to: string, eligible?: ReadonlySet<string>) {
    const ids = new Set(state.items.filter(d => d.tileId === from && (!eligible || eligible.has(d.id))).map(d => d.id))
    if (!ids.size || from === to)
      return () => {}
    const active = state.selected[from]
    const activeMoved = active !== undefined && ids.has(active)
    const previous = state.selected[to]
    const previousVersion = tileSelectionVersions[to]
    const sourceVersion = tileSelectionVersions[from]
    const selectMoved = activeMoved && selectionWins(active, sourceVersion ?? 0, previous, previousVersion ?? 0)
    batch(() => {
      set('items', d => ids.has(d.id), { tileId: to })
      if (activeMoved)
        set('selected', from, undefined)
      if (selectMoved) {
        set('selected', to, active)
        setTileSelectionVersion(to, sourceVersion)
      }
    })
    return () => batch(() => {
      if (selectMoved && state.selected[to] === active && tileSelectionVersions[to] === sourceVersion) {
        set('selected', to, previous)
        setTileSelectionVersion(to, previousVersion)
      }
      else if (ids.has(state.selected[to] ?? '')) {
        set('selected', to, undefined)
      }
      const sourceDraft = get(active)
      const canRestore = activeMoved && sourceDraft && sourceDraft.tileId === to && !sourceDraft.hidden
        && !state.selected[from] && tileSelectionVersions[from] === sourceVersion
      set('items', d => ids.has(d.id) && d.tileId === to, { tileId: from })
      if (canRestore)
        set('selected', from, sourceDraft.id)
    })
  }
  function remapConfirmed(from: string, to: string, eligible?: ReadonlySet<string>) {
    const byDestination = new Map<string, Set<string>>()
    for (const draft of state.items) {
      if (draft.tileId !== from || (eligible && !eligible.has(draft.id)))
        continue
      const destination = placement.confirmedDestination(from, to, draft)
      if (!destination) {
        update(draft.id, { review: 'The original tile closed. Review this destination before launching.' })
        continue
      }
      if (!byDestination.has(destination))
        byDestination.set(destination, new Set())
      byDestination.get(destination)!.add(draft.id)
    }
    for (const [destination, ids] of byDestination)
      remap(from, destination, ids)
  }
  // The Hub projection can remove a window before its close promise resolves.
  // Keep the local choice in charge until the commit or refusal is known.
  const [localCloses, setLocalCloses] = createSignal<ReadonlySet<string>[]>([])
  function deferRelocation(drafts: readonly DraftTab[]) {
    const ids = new Set(drafts.map(draft => draft.id))
    setLocalCloses(current => [...current, ids])
    return () => setLocalCloses(current => current.filter(close => close !== ids))
  }
  function reconcileDrafts(workspaceId: string, leaves: readonly string[], tileOf: (id: string) => string | undefined, isProjectedLeaf?: (id: string) => boolean) {
    const closing = localCloses()
    placement.pending()
    untrack(() => relocateMissingDrafts(workspaceId, leaves, tileOf, closing, isProjectedLeaf))
  }
  function relocateMissingDrafts(workspaceId: string, leaves: readonly string[], tileOf: (id: string) => string | undefined, closing: readonly ReadonlySet<string>[], isProjectedLeaf?: (id: string) => boolean) {
    const firstLeaf = leaves[0]
    if (!firstLeaf)
      return
    const live = new Set(leaves)
    const moves = state.items.flatMap((draft) => {
      if (draft.workspaceId !== workspaceId || live.has(draft.tileId) || isProjectedLeaf?.(draft.tileId) || placement.effective(draft.tileId, draft).producer || closing.some(ids => ids.has(draft.id)))
        return []
      const neighbors = [draft.leftId, draft.rightId].map(id => id && tileOf(id))
      const destination = neighbors.find(id => id && live.has(id)) || firstLeaf
      return [
        {
          id: draft.id,
          source: draft.tileId,
          destination,
          active: state.selected[draft.tileId] === draft.id,
        },
      ]
    })
    if (!moves.length)
      return
    const destinations = new Map(moves.map(({ id, destination }) => [id, destination]))
    batch(() => {
      set('items', draft => destinations.has(draft.id), draft => ({
        tileId: destinations.get(draft.id)!,
        review: 'The original tile closed. Review this destination before launching.',
      }))
      for (const { id, source, destination, active } of moves) {
        if (active) {
          set('selected', source, undefined)
          if (!state.selected[destination])
            set('selected', destination, id)
        }
      }
    })
  }
  function deleteWorkspace(workspaceId: string) {
    const targets = state.items.filter(d => d.workspaceId === workspaceId)
    if (!targets.length)
      return
    batch(() => {
      for (const d of targets) {
        const salvaged: { id: string, text: string }[] = []
        const { prompt } = withoutTaskText(d.forms.agent)
        if (prompt.trim())
          salvaged.push({ id: d.id, text: prompt })
        if (d.forms.browser.url.trim()) {
          salvaged.push({
            id: salvaged.length
              ? `${d.id}:browser`
              : d.id,
            text: d.forms.browser.url,
          })
        }
        if (d.forms.terminal.initialCommand.trim()) {
          salvaged.push({
            id: salvaged.length
              ? `${d.id}:terminal-command`
              : d.id,
            text: d.forms.terminal.initialCommand,
          })
        }
        if (hasMeaningfulFormContent(d.forms, d.origin, 'terminal') && d.forms.terminal.shellStartDir.trim()) {
          salvaged.push({
            id: salvaged.length
              ? `${d.id}:terminal`
              : d.id,
            text: d.forms.terminal.shellStartDir,
          })
        }
        if (salvaged.length) {
          set('recovered', rows => [
            ...rows,
            ...salvaged,
          ])
        }
        remove(d.id)
      }
    })
  }
  function originFor(d: DraftTab): DraftOrigin {
    const version = selectionVersion
    return {
      id: d.id,
      tileId: effectiveTileId(d),
      leftId: d.leftId,
      rightId: d.rightId,
      isCurrent: () => version === selectionVersion && selected(effectiveTileId(d))?.id === d.id,
      onPrepared: (preparedTabId, preparedType, preparedWorker, retry) => {
        if (!get(d.id))
          return
        retries.set(d.id, retry)
        update(d.id, {
          preparedTabId,
          preparedType,
          preparedWorker,
          phase: 'sending',
        })
      },
      onEnded: () => remove(d.id),
    }
  }
  function spawnDetachedAttempt(fromDraftId: string): DraftTab | undefined {
    const source = get(fromDraftId)
    if (!source)
      return undefined
    const cloned = structuredClone(unwrap(source))
    const detached: DraftTab = {
      ...cloned,
      id: generateId(),
      generation: state.generation,
      hidden: true,
      implicit: false,
      detached: true,
      phase: 'editing',
      preparedTabId: undefined,
      preparedType: undefined,
      preparedWorker: undefined,
    }
    set('items', items => [...items, detached])
    return get(detached.id)
  }
  function resetAfterBackgroundLaunch(id: string) {
    const d = get(id)
    if (!d)
      return
    clearAttachments(draftAttachmentKey(id))
    if (d.mode === 'agent') {
      editForm(id, 'agent', {
        prompt: '',
        attachments: [],
        resume: '',
        error: '',
      }, false)
    }
    else if (d.mode === 'terminal') {
      editForm(id, 'terminal', {
        initialCommand: '',
        error: '',
      }, false)
    }
  }
  function fail(id: string, message: string, definitive: boolean) {
    const d = get(id)
    if (!d)
      return
    batch(() => {
      if (d.mode === 'file')
        update(id, { fileError: message })
      else
        set('items', item => item.id === id, 'forms', d.mode, 'error', message)
      if (!definitive) {
        update(id, { phase: 'pending' })
        return
      }
      retries.delete(id)
      if (d.detached) {
        const keepVisible = (d.mode === 'agent' && (d.forms.agent.prompt.trim() !== '' || d.forms.agent.attachments.length > 0))
          || (d.mode === 'terminal' && d.forms.terminal.initialCommand.trim() !== '')
        if (!keepVisible) {
          remove(id)
          return
        }
        update(id, {
          phase: 'editing',
          hidden: false,
          detached: false,
          preparedTabId: undefined,
          preparedType: undefined,
          preparedWorker: undefined,
        })
        return
      }
      update(id, {
        phase: 'editing',
        hidden: false,
        preparedTabId: undefined,
        preparedType: undefined,
        preparedWorker: undefined,
      })
    })
  }
  function recoverAttempt(id: string) {
    const retry = retries.get(id)
    if (!retry || get(id)?.phase !== 'pending')
      return Promise.resolve(false)
    update(id, { phase: 'sending' })
    return retry()
  }
  function clearAccount() {
    selectionVersion++
    retries.clear()
    editVersions.clear()
    placement.clear()
    setTileSelectionVersion(reconcile({}))
    setStripReveals(reconcile({}))
    setDraftReveals(reconcile({}))
    clearAttachmentsWithPrefix(DRAFT_ATTACHMENT_KEY_PREFIX)
    batch(() => {
      setLocalCloses([])
      set('selected', reconcile({}))
      set({ generation: state.generation + 1, items: [], recovered: [] })
    })
  }
  return {
    all: () => state.items,
    editVersion,
    effectiveTileId,
    placementDependency: (d: DraftTab) => placement.effective(d.tileId, d).producer,
    placementContext(tileId: string, workspaceId: string) {
      const draft = get(state.selected[tileId])
      return draft?.workspaceId === workspaceId ? draft : { workspaceId }
    },
    get,
    generation: () => state.generation,
    selectionRevision: () => selectionVersion,
    stripReveal,
    revealSelectedTab,
    finishStripReveal,
    selected,
    openDraft,
    promote,
    empty,
    welcome,
    selectReal,
    selectDraft,
    closeDraft,
    restoreDraft,
    replaceDraft,
    hydratePersisted,
    exportPersisted,
    remove,
    edit,
    editForm,
    editSettings,
    update,
    stripForTile,
    hasLiveDraftsOnTile,
    displayedItem,
    adoptWorkspace,
    remap,
    remapConfirmed,
    deferRelocation,
    reconcileDrafts,
    deleteWorkspace,
    pending: () => state.items.filter(d => d.phase !== 'editing'),
    recoveredText: () => state.recovered,
    discardText: (id: string) => set('recovered', rows => rows.filter(row => row.id !== id)),
    hasEdits: () => state.recovered.length > 0 || state.items.some(d => isDraftDirty(d) || d.phase !== 'editing'),
    hasUnsavedAttachments: () => state.items.some(d => d.phase === 'editing' && d.forms.agent.attachments.length > 0),
    originFor,
    spawnDetachedAttempt,
    resetAfterBackgroundLaunch,
    fail,
    recoverAttempt,
    clearAccount,
  }
}

export type DraftTabStore = ReturnType<typeof createDraftTabStore>
