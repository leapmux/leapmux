import type { DraftPlacement, StripItem } from './draftStrip'
import type { Tab } from './tab.types'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import { batch, createSignal, untrack } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { clearAttachments, clearAttachmentsWithPrefix, DRAFT_ATTACHMENT_KEY_PREFIX, draftAttachmentKey } from '~/components/chat/attachments'
import { GitMode } from '~/hooks/useGitModeState'
import { generateId } from '~/lib/crdt/ops'
import { splitQuickFolderLabel } from '~/lib/paths'
import { draftStrip, isDraftPublication } from './draftStrip'

export type LaunchMode = 'agent' | 'terminal' | 'browser' | 'file'
export type TabPlacement = 'top-level' | 'child'

/** Synthetic tile ID for the no-workspace welcome launcher before a workspace is created. */
export const NO_WORKSPACE_TILE_ID = '__no_workspace__'

export interface DraftSeed {
  workspaceId: string
  tileId: string
  workerId?: string | undefined
  workingDir?: string | undefined
  checkoutPinId?: string | undefined
  parentTabId?: string | undefined
  forkId?: string | undefined
  provider?: AgentProvider | undefined
  mode?: LaunchMode | undefined
  exact?: boolean | undefined
  stickyKey?: string | undefined
  showInventory?: boolean
  shell?: string | undefined
  shellStartDir?: string | undefined
}

export interface DraftAttachmentMeta {
  id: string
  filename: string
  mimeType: string
  size: number
}

export interface DraftForm {
  workerId: string
  workingDir: string
  checkoutPinId: string
  parentPlacement: TabPlacement
  /** Empty before a choice, null when the chosen parent disappears. */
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
  /** Auto-loaded default shell for this draft, used to tell user changes from defaults. */
  initialShell?: string | undefined
  shellStartDir: string
  provider?: AgentProvider | undefined
  /** Effective provider that owns the saved startup options and resume handle. */
  lastProvider?: AgentProvider | undefined
  options: Record<string, string>
  /** Explicit user overrides for immutable startup options (e.g., Muse startup groups). */
  startupOptions: Record<string, string>
  /** Lightweight metadata for in-memory pre-launch attachments (bytes live in attachments.ts cache). */
  attachments: DraftAttachmentMeta[]
  optionsOpen: boolean
  git?: GitModeIntent | undefined
  /** Baseline Git mode applied at open time (including sticky repo Git mode) so sticky defaults do not mark a fresh draft dirty. */
  initialGitMode: GitMode
  resume: string
  history: boolean
  edited: boolean
  error: string
}

export interface DraftTab extends DraftPlacement {
  generation: number
  tileId: string
  workspaceId: string
  origin: DraftSeed
  mode: LaunchMode
  parentTabId?: string | null | undefined
  forms: Record<LaunchMode, DraftForm>
  dirty: boolean
  phase: 'editing' | 'sending' | 'pending' | 'published'
  hidden: boolean
  implicit: boolean
  /** True while this draft is a hidden background-launch tracking copy. */
  detached?: boolean
  review: string
}

const DRAFT_LABEL_MAX_CHARS = 28
const LAUNCH_MODES: readonly LaunchMode[] = ['agent', 'terminal', 'browser', 'file']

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
    return 'Pending launch'
  if (draft.mode === 'agent') {
    const firstLine = draft.forms.agent.prompt
      .split(/\r?\n/)
      .map(line => line.trim())
      .find(line => line.length > 0)
    if (firstLine)
      return truncateDraftLabel(firstLine)
  }
  if (draft.mode === 'browser') {
    const snippet = formatBrowserDraftLabel(draft.forms.browser.url)
    if (snippet)
      return snippet
  }
  const activeForm = draft.forms[draft.mode]
  if (draft.mode !== 'browser' && activeForm.directoryChoice === 'selected' && activeForm.workingDir.trim()) {
    const { name } = splitQuickFolderLabel(activeForm.workingDir.trim())
    if (name)
      return truncateDraftLabel(name)
  }
  return 'New tab'
}

export function hasMeaningfulFormContent(f: DraftForm, origin: DraftSeed, mode: LaunchMode): boolean {
  const dirChanged = f.directoryChoice === 'selected' && f.workingDir !== (origin.workingDir ?? '')
  const gitChanged = (f.git?.mode ?? f.initialGitMode) !== f.initialGitMode
  const baselineParent = origin.forkId
    ? ''
    : (origin.parentTabId ?? '')
  const formParentChanged = (f.parentTabId ?? '') !== baselineParent
  const userEditedTitle = f.generatedTitle !== true && f.title.trim() !== ''
  switch (mode) {
    case 'agent':
      return f.prompt.trim() !== ''
        || f.attachments.length > 0
        || f.resume.trim() !== ''
        || userEditedTitle
        || f.additionalDirs.length > 0
        || Object.keys(f.options).length > 0
        || Object.keys(f.startupOptions).length > 0
        || f.scratch
        || dirChanged
        || gitChanged
        || formParentChanged
    case 'terminal': {
      const shellBaseline = f.initialShell ?? origin.shell ?? ''
      const shellChanged = f.shell !== '' && f.shell !== shellBaseline
      return f.shellStartDir.trim() !== (origin.shellStartDir ?? '').trim()
        || userEditedTitle
        || dirChanged
        || gitChanged
        || formParentChanged
        || shellChanged
    }
    case 'browser':
      return f.url.trim() !== ''
        || (f.networkWorkerId !== '' && f.networkWorkerId !== f.workerId)
    case 'file':
      return false
  }
}

export function isDraftDirty(draft: DraftTab): boolean {
  if ((draft.parentTabId ?? null) !== (draft.origin.parentTabId ?? null))
    return true
  return LAUNCH_MODES.some(mode => hasMeaningfulFormContent(draft.forms[mode], draft.origin, mode))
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

function form(seed: DraftSeed): DraftForm {
  return {
    workerId: seed.workerId ?? '',
    workingDir: seed.workingDir ?? '',
    checkoutPinId: seed.checkoutPinId ?? '',
    parentPlacement: seed.parentTabId ? 'child' : 'top-level',
    parentTabId: seed.forkId
      ? ''
      : seed.parentTabId ?? '',
    scratch: false,
    additionalDirs: [],
    provider: seed.provider,
    prompt: '',
    title: '',
    directoryChoice: seed.exact && seed.workingDir
      ? 'selected'
      : 'suggested',
    directoriesByWorker: {},
    url: '',
    networkWorkerId: '',
    shell: seed.shell ?? '',
    initialShell: seed.shell,
    shellStartDir: '',
    options: {},
    startupOptions: {},
    attachments: [],
    optionsOpen: !!seed.parentTabId,
    initialGitMode: GitMode.Current,
    resume: '',
    history: !!seed.forkId,
    edited: false,
    error: '',
  }
}

export function newDraft(seed: DraftSeed, generation: number): DraftTab {
  return {
    id: generateId(),
    generation,
    workspaceId: seed.workspaceId,
    tileId: seed.tileId,
    origin: { ...seed },
    mode: seed.mode ?? 'agent',
    parentTabId: seed.parentTabId,
    dirty: false,
    hidden: false,
    implicit: false,
    phase: 'editing',
    review: '',
    forms: {
      agent: form(seed),
      terminal: {
        ...form(seed),
        shellStartDir: seed.shellStartDir ?? '',
      },
      browser: form(seed),
      file: form(seed),
    },
  }
}

export function createDraftTabStore() {
  const [state, set] = createStore({
    generation: 0,
    items: [] as DraftTab[],
    selected: {} as Record<string, string | undefined>,
    recovered: [] as { id: string, text: string }[],
  })
  const retries = new Map<string, Retry>()
  let selectionVersion = 0
  const tileSelectionVersions = new Map<string, number>()
  const recordSelection = (tileId: string) => {
    tileSelectionVersions.set(tileId, ++selectionVersion)
  }
  const get = (id: string | undefined) => id
    ? state.items.find(d => d.id === id)
    : undefined
  const selected = (tileId: string) => get(state.selected[tileId])
  const recomputeDirty = (id: string) => {
    const d = get(id)
    if (!d)
      return
    const nextDirty = isDraftDirty(d)
    if (d.dirty !== nextDirty)
      set('items', item => item.id === id, 'dirty', nextDirty)
  }
  const update = (id: string, change: Partial<DraftTab>) => {
    batch(() => {
      set('items', d => d.id === id, change)
      if ('parentTabId' in change || 'forms' in change || 'origin' in change)
        recomputeDirty(id)
    })
  }
  const selectDraft = (id: string) => {
    const d = get(id)
    if (!d)
      return
    recordSelection(d.tileId)
    batch(() => {
      update(id, { hidden: false })
      set('selected', d.tileId, id)
    })
  }
  function selectReal(tileId: string) {
    recordSelection(tileId)
    set('selected', tileId, undefined)
  }
  function stripForTile(tileId: string, tabs: readonly Tab[]) {
    return draftStrip(tabs, state.items.filter(d => d.tileId === tileId && !d.hidden && !d.implicit))
  }
  function displayedItem(tileId: string, active: Tab | undefined, tabs: readonly Tab[]): StripItem | undefined {
    const draft = selected(tileId)
    if (draft) {
      const tab = draft.preparedTabId && tabs.find(tab => isDraftPublication(draft, tab))
      return tab
        ? { kind: 'crdt', tab }
        : { kind: 'draft', draft }
    }
    return active
      ? { kind: 'crdt', tab: active }
      : undefined
  }
  function openDraft(seed: DraftSeed, tabs: readonly Tab[] = [], activeId?: string): DraftTab {
    const existing = state.items.find(d => d.tileId === seed.tileId && !d.dirty && d.phase === 'editing'
      && d.mode === (seed.mode ?? 'agent') && !d.review
      && d.origin.workspaceId === seed.workspaceId && d.origin.workerId === seed.workerId && d.origin.workingDir === seed.workingDir
      && d.origin.parentTabId === seed.parentTabId && d.origin.checkoutPinId === seed.checkoutPinId
      && d.origin.shell === seed.shell && d.origin.shellStartDir === seed.shellStartDir
      && d.origin.showInventory === seed.showInventory && d.origin.provider === seed.provider && d.origin.forkId === seed.forkId
      && d.origin.exact === seed.exact && d.origin.stickyKey === seed.stickyKey)
    if (existing) {
      update(existing.id, { implicit: false })
      selectDraft(existing.id)
      return existing
    }
    if (tabs.length === 0) {
      const tileDrafts = state.items.filter(d => d.tileId === seed.tileId)
      const sole = tileDrafts.length === 1
        ? tileDrafts[0]
        : undefined
      if (sole && !sole.dirty && sole.phase === 'editing' && !sole.review) {
        const replacement = newDraft(seed, state.generation)
        batch(() => {
          set('items', items => items.map(item => (item.id === sole.id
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
    const draft = newDraft(seed, state.generation)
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
    const existing = state.items.find(d => d.tileId === seed.tileId && d.implicit)
    if (existing)
      return existing
    const draft = newDraft(seed, state.generation)
    draft.implicit = true
    set('items', items => [...items, draft])
    return get(draft.id)!
  }
  function edit(id: string, patch: Partial<DraftForm>, user = true) {
    const d = get(id)
    if (d?.phase !== 'editing')
      return
    const mode = d.mode
    const currentForm = d.forms[mode]
    const nextPatch: Partial<DraftForm> = { ...patch }
    if (!user && patch.shell !== undefined && currentForm.shell === '' && currentForm.initialShell === undefined)
      nextPatch.initialShell = patch.shell
    batch(() => {
      if (user)
        promote(id)
      set('items', item => item.id === id, 'forms', mode, nextPatch)
      const updated = get(id)
      if (!updated)
        return
      const edited = hasMeaningfulFormContent(updated.forms[mode], updated.origin, mode)
      if (updated.forms[mode].edited !== edited)
        set('items', item => item.id === id, 'forms', mode, 'edited', edited)
      const dirty = isDraftDirty(updated)
      if (updated.dirty !== dirty)
        set('items', item => item.id === id, 'dirty', dirty)
    })
  }
  function restoreDraft(snapshot: DraftTab, wasSelected: boolean) {
    if (get(snapshot.id))
      return get(snapshot.id)!
    const restored: DraftTab = {
      ...snapshot,
      generation: state.generation,
      hidden: false,
      implicit: false,
      phase: 'editing',
    }
    for (const mode of LAUNCH_MODES)
      restored.forms[mode].edited = hasMeaningfulFormContent(restored.forms[mode], restored.origin, mode)
    restored.dirty = isDraftDirty(restored)
    batch(() => {
      set('items', items => [...items, restored])
      if (wasSelected)
        selectDraft(restored.id)
    })
    return get(restored.id)!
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
        const restored: DraftTab = {
          ...raw,
          generation: state.generation,
          phase: 'editing',
          hidden: false,
        }
        for (const mode of LAUNCH_MODES)
          restored.forms[mode].edited = hasMeaningfulFormContent(restored.forms[mode], restored.origin, mode)
        restored.dirty = isDraftDirty(restored)
        added.push(restored)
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
        if (tileSelectionVersions.has(tileId) || state.selected[tileId])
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
    const items = state.items.filter(d => d.phase === 'editing' && !d.detached && (!d.implicit || d.dirty))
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
    clearAttachments(draftAttachmentKey(id))
    if (!d)
      return
    batch(() => {
      if (selected(d.tileId) === d)
        selectReal(d.tileId)
      set('items', items => items.filter(item => item.id !== id))
    })
  }
  function closeDraft(id: string, tabs: readonly Tab[] = [], activate?: (tab: Tab) => void) {
    const d = get(id)
    if (!d)
      return
    const strip = stripForTile(d.tileId, tabs)
    const i = strip.findIndex(row => row.kind === 'draft' && row.draft.id === id)
    const next = selected(d.tileId) === d && i >= 0
      ? strip[i + 1] ?? strip[i - 1]
      : undefined
    batch(() => {
      if (d.phase === 'editing') {
        remove(id)
      }
      else {
        update(id, { hidden: true })
        if (selected(d.tileId) === d)
          selectReal(d.tileId)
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
        origin: {
          ...d.origin,
          workspaceId,
          tileId,
        },
      })
      recordSelection(tileId)
      set('selected', tileId, id)
    })
  }
  function remap(from: string, to: string) {
    const ids = new Set(state.items.filter(d => d.tileId === from).map(d => d.id))
    if (!ids.size || from === to)
      return () => {}
    const active = state.selected[from]
    const sourceVersion = tileSelectionVersions.get(from)
    batch(() => {
      set('items', d => ids.has(d.id), { tileId: to })
      set('selected', from, undefined)
      if (active && !state.selected[to])
        set('selected', to, active)
    })
    return () => batch(() => {
      const destinationSelection = selected(to)
      if (destinationSelection && ids.has(destinationSelection.id))
        set('selected', to, undefined)
      const sourceDraft = get(active)
      const canRestore = sourceDraft && sourceDraft.tileId === to && !sourceDraft.hidden
        && !state.selected[from] && tileSelectionVersions.get(from) === sourceVersion
      set('items', d => ids.has(d.id) && d.tileId === to, { tileId: from })
      if (canRestore)
        set('selected', from, sourceDraft.id)
    })
  }
  // The Hub projection can remove a window before its close promise resolves.
  // Keep the local choice in charge until the commit or refusal is known.
  const [localCloses, setLocalCloses] = createSignal<ReadonlySet<string>[]>([])
  function deferRelocation(drafts: readonly DraftTab[]) {
    const ids = new Set(drafts.map(draft => draft.id))
    setLocalCloses(current => [...current, ids])
    return () => setLocalCloses(current => current.filter(close => close !== ids))
  }
  function reconcileDrafts(workspaceId: string, leaves: readonly string[], tileOf: (id: string) => string | undefined) {
    const closing = localCloses()
    untrack(() => relocateMissingDrafts(workspaceId, leaves, tileOf, closing))
  }
  function relocateMissingDrafts(workspaceId: string, leaves: readonly string[], tileOf: (id: string) => string | undefined, closing: readonly ReadonlySet<string>[]) {
    const firstLeaf = leaves[0]
    if (!firstLeaf)
      return
    const live = new Set(leaves)
    const moves = state.items.flatMap((draft) => {
      if (draft.workspaceId !== workspaceId || live.has(draft.tileId) || closing.some(ids => ids.has(draft.id)))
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
        if (d.forms.agent.prompt.trim())
          salvaged.push({ id: d.id, text: d.forms.agent.prompt })
        if (d.forms.browser.url.trim()) {
          salvaged.push({
            id: salvaged.length
              ? `${d.id}:browser`
              : d.id,
            text: d.forms.browser.url,
          })
        }
        if (d.forms.terminal.edited && d.forms.terminal.shellStartDir.trim()) {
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
      tileId: d.tileId,
      leftId: d.leftId,
      rightId: d.rightId,
      isCurrent: () => version === selectionVersion && selected(d.tileId)?.id === d.id,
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
    edit(id, {
      prompt: '',
      attachments: [],
      resume: '',
      error: '',
    }, false)
  }
  function fail(id: string, message: string, definitive: boolean) {
    const d = get(id)
    if (!d)
      return
    batch(() => {
      set('items', item => item.id === id, 'forms', d.mode, 'error', message)
      if (!definitive) {
        update(id, { phase: 'pending' })
        return
      }
      retries.delete(id)
      if (d.detached) {
        const keepVisible = d.mode === 'agent' && (d.forms.agent.prompt.trim() !== '' || d.forms.agent.attachments.length > 0)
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
    tileSelectionVersions.clear()
    clearAttachmentsWithPrefix(DRAFT_ATTACHMENT_KEY_PREFIX)
    batch(() => {
      setLocalCloses([])
      set('selected', reconcile({}))
      set({ generation: state.generation + 1, items: [], recovered: [] })
    })
  }
  return {
    all: () => state.items,
    get,
    generation: () => state.generation,
    selectionRevision: () => selectionVersion,
    selected,
    openDraft,
    promote,
    empty,
    selectReal,
    selectDraft,
    closeDraft,
    restoreDraft,
    hydratePersisted,
    exportPersisted,
    remove,
    edit,
    update,
    stripForTile,
    displayedItem,
    adoptWorkspace,
    remap,
    deferRelocation,
    reconcileDrafts,
    deleteWorkspace,
    pending: () => state.items.filter(d => d.phase !== 'editing'),
    recoveredText: () => state.recovered,
    discardText: (id: string) => set('recovered', rows => rows.filter(row => row.id !== id)),
    hasEdits: () => state.recovered.length > 0 || state.items.some(d => d.dirty || d.phase !== 'editing'),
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
