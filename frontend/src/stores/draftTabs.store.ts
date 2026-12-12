import type { DraftPlacement, StripItem } from './draftStrip'
import type { Tab } from './tab.types'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import { batch } from 'solid-js'
import { createStore, produce, reconcile } from 'solid-js/store'
import { generateId } from '~/lib/crdt/ops'
import { draftStrip } from './draftStrip'

export type LaunchMode = 'agent' | 'terminal' | 'browser' | 'file'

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
}

export interface DraftForm {
  workerId: string
  workingDir: string
  checkoutPinId: string
  parentTabId: string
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
  options: Record<string, string>
  optionsOpen: boolean
  git?: GitModeIntent | undefined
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
  forms: Record<LaunchMode, DraftForm>
  dirty: boolean
  phase: 'editing' | 'sending' | 'pending' | 'published'
  hidden: boolean
  implicit: boolean
  review: string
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
    parentTabId: seed.parentTabId ?? '',
    scratch: false,
    additionalDirs: [],
    provider: seed.provider,
    prompt: '',
    title: '',
    directoryChoice: seed.exact ? 'selected' : 'suggested',
    directoriesByWorker: {},
    url: '',
    networkWorkerId: '',
    shell: seed.shell ?? '',
    shellStartDir: '',
    options: {},
    optionsOpen: !!seed.parentTabId,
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
    dirty: false,
    hidden: false,
    implicit: false,
    phase: 'editing',
    review: '',
    forms: {
      agent: form(seed),
      terminal: form(seed),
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
  const get = (id: string | undefined) => id
    ? state.items.find(d => d.id === id)
    : undefined
  const selected = (tileId: string) => get(state.selected[tileId])
  const update = (id: string, change: Partial<DraftTab>) => set('items', d => d.id === id, change)
  const selectDraft = (id: string) => {
    const d = get(id)
    if (!d)
      return
    selectionVersion++
    batch(() => {
      update(id, { hidden: false })
      set('selected', d.tileId, id)
    })
  }
  function selectReal(tileId: string) {
    selectionVersion++
    set('selected', tileId, undefined)
  }
  function stripForTile(tileId: string, tabs: readonly Tab[]) {
    return draftStrip(tabs, state.items.filter(d => d.tileId === tileId && !d.hidden && !d.implicit))
  }
  function displayedItem(tileId: string, active: Tab | undefined, tabs: readonly Tab[]): StripItem | undefined {
    const draft = selected(tileId)
    if (draft) {
      const tab = draft.preparedTabId && tabs.find(t => t.id === draft.preparedTabId && t.workerId === draft.preparedWorker && t.type === draft.preparedType)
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
      && d.origin.showInventory === seed.showInventory && d.origin.shell === seed.shell && d.origin.provider === seed.provider && d.origin.forkId === seed.forkId && d.origin.exact === seed.exact)
    if (existing) {
      update(existing.id, { implicit: false })
      selectDraft(existing.id)
      return existing
    }
    const current = selected(seed.tileId)
    const left = tabs.findIndex(t => t.id === activeId)
    const draft = newDraft(seed, state.generation)
    draft.leftId = current ? current.leftId : tabs[left]?.id
    draft.rightId = current
      ? current.rightId
      : tabs[left + 1]?.id
    const strip = stripForTile(seed.tileId, tabs)
    const following = strip[strip.findIndex(item => item.kind === 'crdt' && item.tab.id === activeId) + 1]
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
    batch(() => {
      if (user)
        promote(id)
      set('items', item => item.id === id, 'forms', d.mode, { ...patch, edited: user || d.forms[d.mode].edited })
      if (user)
        update(id, { dirty: true })
    })
  }
  function remove(id: string) {
    const d = get(id)
    retries.delete(id)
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
  function remap(from: string, to: string, review = '') {
    const ids = new Set(state.items.filter(d => d.tileId === from).map(d => d.id))
    const active = state.selected[from]
    const prior = state.selected[to]
    if (!ids.size || from === to)
      return () => {}
    batch(() => {
      set('items', d => ids.has(d.id), d => ({ tileId: to, review: review || d.review }))
      set('selected', from, undefined)
      if (active && !prior)
        set('selected', to, active)
    })
    return () => batch(() => {
      const restore = state.selected[to]
      set('items', d => ids.has(d.id) && d.tileId === to, { tileId: from })
      if (restore && ids.has(restore)) {
        set('selected', to, undefined)
        set('selected', from, restore)
      }
    })
  }
  function reconcileDrafts(workspaceId: string, leaves: readonly string[], tileOf: (id: string) => string | undefined) {
    if (!leaves[0])
      return
    const live = new Set(leaves)
    for (const d of state.items) {
      if (d.workspaceId !== workspaceId || live.has(d.tileId))
        continue
      const dest = [d.leftId, d.rightId].map(id => id && tileOf(id)).find(id => id && live.has(id))
      remap(d.tileId, dest || leaves[0], 'The original tile closed. Review this destination before launching.')
    }
  }
  function deleteWorkspace(workspaceId: string) {
    for (const d of state.items.filter(d => d.workspaceId === workspaceId)) {
      if (d.forms.agent.prompt) {
        set('recovered', rows => [
          ...rows,
          { id: d.id, text: d.forms.agent.prompt },
        ])
      }
      remove(d.id)
    }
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
    batch(() => {
      set('selected', reconcile({}))
      set({ generation: state.generation + 1, items: [], recovered: [] })
    })
  }
  return {
    all: () => state.items,
    get,
    generation: () => state.generation,
    selected,
    openDraft,
    promote,
    empty,
    selectReal,
    selectDraft,
    closeDraft,
    remove,
    edit,
    update,
    stripForTile,
    displayedItem,
    remap,
    reconcileDrafts,
    deleteWorkspace,
    pending: () => state.items.filter(d => d.phase !== 'editing'),
    recoveredText: () => state.recovered,
    discardText: (id: string) => set('recovered', rows => rows.filter(row => row.id !== id)),
    hasEdits: () => state.recovered.length > 0 || state.items.some(d => d.dirty || d.phase !== 'editing'),
    originFor,
    fail,
    recoverAttempt,
    clearAccount,
  }
}

export type DraftTabStore = ReturnType<typeof createDraftTabStore>
