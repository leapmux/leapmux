import type {
  CompletionItem,
  CompletionMatch,
  CompletionSourceResult,
  CompletionTargetContext,
  MentionCategoryFilter,
} from './types'
import { batch, createSignal } from 'solid-js'
import { isMac } from '~/lib/shortcuts/platform'
import { setSkinTone, skinTone, subscribeSkinToneChange } from './skinTone'

export interface CompletionQueryArgs {
  publishPartial?: ((result: CompletionSourceResult) => void) | undefined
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

export function completionTargetKey(target: CompletionTargetContext): string {
  return JSON.stringify([
    target.workspaceId,
    target.workerId,
    target.agentId,
    target.provider,
    target.workingDir,
    target.additionalDirs,
    target.isDraft,
    target.allowClientBuiltins,
    target.supportsSideQuestion,
    target.supportsCharacterPicker,
    target.workerOnline,
  ])
}

function tokenKey(match: CompletionMatch): string {
  return `${match.settingCommand ?? ''}:${match.trigger}:${match.from}:${match.prefix}${match.scope ? `${match.scope}:` : ''}${match.query}`
}

export function createCompletionController(opts: CompletionControllerOptions): CompletionController {
  const [match, setMatch] = createSignal<CompletionMatch | null>(null)
  const [resolvedItems, setItems] = createSignal<readonly CompletionItem[]>([])
  const [targetKey, setTargetKey] = createSignal<string>()
  const isCurrentTarget = () => targetKey() === completionTargetKey(opts.getTarget())
  const items = () => resolvedItems().length && isCurrentTarget() ? resolvedItems() : []
  const [activeIndex, setActiveIndexRaw] = createSignal(0)
  const [loading, setLoading] = createSignal(false)
  const [statusNote, setStatusNote] = createSignal<string | undefined>(undefined)
  const [hasArrowed, setHasArrowed] = createSignal(false)
  const [mentionCategory, setMentionCategoryRaw] = createSignal<MentionCategoryFilter>('all')

  let unsubscribeTone: (() => void) | undefined
  let requestSeq = 0
  let activeAbort: AbortController | undefined
  let dismissedKey: string | null = null
  let pinnedItemId: string | undefined

  const cancelInFlight = () => {
    activeAbort?.abort()
    activeAbort = undefined
  }

  const close = () => {
    cancelInFlight()
    unsubscribeTone?.()
    unsubscribeTone = undefined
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

  const open = () => {
    const m = match()
    if (!m || !isCurrentTarget())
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

  // The rows and the active row change together. Otherwise the highlight shows on the first row and then moves.
  const applyResult = (seq: number, result: CompletionSourceResult) => batch(() => {
    if (seq !== requestSeq)
      return
    if (!isCurrentTarget()) {
      close()
      return
    }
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
    // Without a query, start on the present value of a setting, so that Enter changes nothing by accident.
    const current = match()?.settingCommand && !match()?.query.trim()
      ? nextItems.findIndex(item => !item.disabled && item.settingAction?.isCurrent)
      : -1
    const firstEnabled = nextItems.findIndex(item => !item.disabled)
    const nextIdx = Math.max(current >= 0 ? current : firstEnabled, 0)
    setActiveIndexRaw(nextIdx)
    if (!result.loading)
      pinnedItemId = undefined
  })

  const runResolve = (currentMatch: CompletionMatch) => {
    cancelInFlight()
    const seq = ++requestSeq
    const controller = new AbortController()
    activeAbort = controller
    const target = opts.getTarget()
    const key = completionTargetKey(target)
    if (key !== targetKey()) {
      pinnedItemId = undefined
      setHasArrowed(false)
    }
    setItems([])
    setTargetKey(key)
    setStatusNote(undefined)
    const maybePromise = opts.resolve({
      publishPartial: result => applyResult(seq, { ...result, loading: true }),
      match: currentMatch,
      target,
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

    if (prev?.trigger !== next.trigger) {
      unsubscribeTone?.()
      unsubscribeTone = next.trigger === 'emoji'
        ? subscribeSkinToneChange(() => {
            const current = match()
            if (current)
              runResolve(current)
          })
        : undefined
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

const categories: readonly MentionCategoryFilter[] = ['all', 'files', 'tabs', 'memory', 'skills', 'branches']

/** Both adapters deliver key events before the surrounding form handles them. */
export function handleCompletionKey(controller: CompletionController, event: KeyboardEvent, accept: (item: CompletionItem) => void): boolean {
  if (!controller.open())
    return false
  const key = event.key
  const controlKey = isMac() && event.ctrlKey && !event.metaKey && !event.altKey
  if (key === 'Escape') {
    controller.dismiss()
  }
  else if (event.altKey && !event.ctrlKey && !event.metaKey && (key === 'ArrowLeft' || key === 'ArrowRight')) {
    const delta = key === 'ArrowRight' ? 1 : -1
    const match = controller.match()
    if (match?.trigger === 'emoji')
      controller.setSkinTone((controller.skinTone() + 6 + delta) % 6)
    else if (match?.trigger === 'mention' && !match.scope)
      controller.setMentionCategory(categories[(categories.indexOf(controller.mentionCategory()) + categories.length + delta) % categories.length]!)
    else
      return false
  }
  else if (key === 'ArrowDown' || (controlKey && key.toLowerCase() === 'n')) {
    controller.moveSelection(1)
  }
  else if (key === 'ArrowUp' || (controlKey && key.toLowerCase() === 'p')) {
    controller.moveSelection(-1)
  }
  else {
    if (event.shiftKey || event.metaKey || event.ctrlKey || event.altKey)
      return false
    if (key !== 'Tab' && !(key === 'Enter' && controller.shouldEnterAccept()))
      return false
    const item = controller.activeItem()
    if (!item || item.disabled)
      return false
    accept(item)
  }
  event.preventDefault()
  event.stopPropagation()
  return true
}
