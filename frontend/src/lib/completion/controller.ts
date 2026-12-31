import type {
  CompletionItem,
  CompletionMatch,
  CompletionSourceResult,
  CompletionTargetContext,
  MentionCategoryFilter,
} from './types'
import { createSignal } from 'solid-js'
import { KEY_COMPLETION_SKIN_TONE, localStorageGet, localStorageSet } from '~/lib/browserStorage'

export interface CompletionQueryArgs {
  match: CompletionMatch
  target: CompletionTargetContext
  category: MentionCategoryFilter
  skinTone: number
  signal: AbortSignal
  prioritizeDurableMentions?: boolean | undefined
}

export type CompletionSourceResolver = (
  args: CompletionQueryArgs,
) => CompletionSourceResult | Promise<CompletionSourceResult>

export interface CompletionControllerOptions {
  resolve: CompletionSourceResolver
  getTarget: () => CompletionTargetContext
  prioritizeDurableMentions?: boolean | undefined
}

export interface CompletionController {
  open: () => boolean
  match: () => CompletionMatch | null
  items: () => readonly CompletionItem[]
  activeIndex: () => number
  activeItem: () => CompletionItem | undefined
  loading: () => boolean
  statusNote: () => string | undefined
  hasArrowed: () => boolean
  mentionCategory: () => MentionCategoryFilter
  skinTone: () => number
  setActiveIndex: (index: number, fromKeyboard?: boolean) => void
  moveSelection: (delta: number) => void
  setMentionCategory: (category: MentionCategoryFilter) => void
  setSkinTone: (tone: number) => void
  /** Update the active match from editor/input state and kick off source resolution. */
  updateMatch: (next: CompletionMatch | null) => void
  /** Dismiss the popup for the current trigger token (until the user edits or leaves the token). */
  dismiss: () => void
  /** Reset all state (e.g., on blur or after accepting an item). */
  close: () => void
  /** Whether pressing `Enter` should accept the active item right now. */
  shouldEnterAccept: () => boolean
  dispose: () => void
}

function tokenKey(match: CompletionMatch): string {
  return `${match.trigger}:${match.from}:${match.prefix}${match.scope ? `${match.scope}:` : ''}`
}

function readStoredSkinTone(): number {
  const raw = localStorageGet<number>(KEY_COMPLETION_SKIN_TONE)
  return typeof raw === 'number' && Number.isInteger(raw) && raw >= 0 && raw <= 5 ? raw : 0
}

export function createCompletionController(opts: CompletionControllerOptions): CompletionController {
  const [match, setMatch] = createSignal<CompletionMatch | null>(null)
  const [items, setItems] = createSignal<readonly CompletionItem[]>([])
  const [activeIndex, setActiveIndexRaw] = createSignal(0)
  const [loading, setLoading] = createSignal(false)
  const [statusNote, setStatusNote] = createSignal<string | undefined>(undefined)
  const [hasArrowed, setHasArrowed] = createSignal(false)
  const [mentionCategory, setMentionCategoryRaw] = createSignal<MentionCategoryFilter>('all')
  const [skinTone, setSkinToneRaw] = createSignal(readStoredSkinTone())

  let requestSeq = 0
  let activeAbort: AbortController | undefined
  let dismissedKey: string | null = null
  let pinnedItemId: string | undefined

  const cancelInFlight = () => {
    activeAbort?.abort()
    activeAbort = undefined
  }

  const open = () => {
    const m = match()
    if (!m)
      return false
    // `:` and `&` stay silently closed until at least one match is available,
    // so non-matching queries never flash a transient "Loading…" popover.
    if (m.trigger === 'emoji' || m.trigger === 'character')
      return items().length > 0
    return items().length > 0 || loading() || Boolean(statusNote())
  }

  const activeItem = () => {
    const list = items()
    const idx = activeIndex()
    return idx >= 0 && idx < list.length ? list[idx] : undefined
  }

  const applyResult = (seq: number, result: CompletionSourceResult) => {
    if (seq !== requestSeq)
      return
    const nextItems = result.items
    setItems(nextItems)
    setLoading(Boolean(result.loading))
    setStatusNote(result.statusNote)

    // Stable-ID selection pinning: if the previously highlighted item still
    // exists in the updated list (e.g., after late async FindFiles arrives),
    // keep highlight pinned on it so the cursor never jumps under the user's finger.
    if (pinnedItemId && nextItems.length > 0) {
      const preservedIdx = nextItems.findIndex(item => item.id === pinnedItemId)
      if (preservedIdx >= 0) {
        setActiveIndexRaw(preservedIdx)
        return
      }
    }
    const firstEnabled = nextItems.findIndex(item => !item.disabled)
    const nextIdx = firstEnabled >= 0 ? firstEnabled : 0
    setActiveIndexRaw(nextIdx)
    pinnedItemId = nextItems[nextIdx]?.id
  }

  const runResolve = (currentMatch: CompletionMatch) => {
    cancelInFlight()
    const seq = ++requestSeq
    const controller = new AbortController()
    activeAbort = controller
    const maybePromise = opts.resolve({
      match: currentMatch,
      target: opts.getTarget(),
      category: mentionCategory(),
      skinTone: skinTone(),
      signal: controller.signal,
      prioritizeDurableMentions: opts.prioritizeDurableMentions,
    })

    if (maybePromise instanceof Promise) {
      setLoading(true)
      void maybePromise.then(
        (res) => {
          if (!controller.signal.aborted)
            applyResult(seq, res)
        },
        () => {
          if (seq === requestSeq && !controller.signal.aborted)
            setLoading(false)
        },
      )
    }
    else {
      applyResult(seq, maybePromise)
    }
  }

  const close = () => {
    cancelInFlight()
    requestSeq++
    setMatch(null)
    setItems([])
    setActiveIndexRaw(0)
    setLoading(false)
    setStatusNote(undefined)
    setHasArrowed(false)
    setMentionCategoryRaw('all')
    pinnedItemId = undefined
  }

  const dismiss = () => {
    const current = match()
    if (current)
      dismissedKey = tokenKey(current)
    close()
  }

  const updateMatch = (next: CompletionMatch | null) => {
    if (!next) {
      dismissedKey = null
      if (match() !== null)
        close()
      return
    }
    const key = tokenKey(next)
    if (dismissedKey === key)
      return
    dismissedKey = null

    const prev = match()
    if (prev && prev.trigger !== next.trigger) {
      setItems([])
      setStatusNote(undefined)
      setHasArrowed(false)
      setMentionCategoryRaw('all')
      pinnedItemId = undefined
    }
    else if (!prev) {
      setHasArrowed(false)
      pinnedItemId = undefined
    }

    setMatch(next)
    runResolve(next)
  }

  const setActiveIndex = (index: number, fromKeyboard = false) => {
    const list = items()
    if (list.length === 0)
      return
    const clamped = ((index % list.length) + list.length) % list.length
    setActiveIndexRaw(clamped)
    pinnedItemId = list[clamped]?.id
    if (fromKeyboard)
      setHasArrowed(true)
  }

  const moveSelection = (delta: number) => {
    const list = items()
    if (list.length === 0)
      return
    const next = ((activeIndex() + delta) % list.length + list.length) % list.length
    setActiveIndex(next, true)
  }

  const setMentionCategory = (category: MentionCategoryFilter) => {
    setMentionCategoryRaw(category)
    const current = match()
    if (current && current.trigger === 'mention')
      runResolve(current)
  }

  const setSkinTone = (tone: number) => {
    const clamped = Math.max(0, Math.min(5, Math.trunc(tone)))
    setSkinToneRaw(clamped)
    localStorageSet(KEY_COMPLETION_SKIN_TONE, clamped)
    const current = match()
    if (current && current.trigger === 'emoji')
      runResolve(current)
  }

  const shouldEnterAccept = () => {
    const m = match()
    if (!m || !open())
      return false
    const item = activeItem()
    if (!item || item.disabled)
      return false
    // `:` and `&` are passive on Enter until the user explicitly arrows down/up.
    if (m.trigger === 'emoji' || m.trigger === 'character')
      return hasArrowed()
    return true
  }

  return {
    open,
    match,
    items,
    activeIndex,
    activeItem,
    loading,
    statusNote,
    hasArrowed,
    mentionCategory,
    skinTone,
    setActiveIndex,
    moveSelection,
    setMentionCategory,
    setSkinTone,
    updateMatch,
    dismiss,
    close,
    shouldEnterAccept,
    dispose: close,
  }
}
