import type { Accessor } from 'solid-js'
import type { ShellDisplayedItem } from './useNavigationHistory'
import type { Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { untrack } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { endFocusRequest, keepFocusElsewhere, requestPromptFocus } from '~/stores/focusRequest.store'
import { hasFocusablePane } from '~/stores/focusTabPane'

const MODIFIER_HOLD_FOCUS_KEY = '__nav-history-hold__'

export type DeferredFocusTarget = { kind: 'tab', tabType: TabType, tabId: string } | null

export interface ModifierFocusHoldDeps {
  tabView: Pick<TabView, 'getById'>
  displayedItem: Accessor<ShellDisplayedItem | undefined>
  hasBlockingPrompt: (tab: Tab) => boolean
  focusEditor: () => void
  focusTerminal: (tabId: string) => void
  /** Focus the root of the pane of a Browser or Computer tab. */
  focusTabPane: (type: TabType, tabId: string) => void
}

export interface ModifierFocusHold {
  activate: (target: DeferredFocusTarget) => void
  clear: () => void
  releaseIfUnclaimed: (signalAborted: boolean) => void
  isActive: () => boolean
}

/**
 * Safeguard #2: holds focus outside terminals, composers, and Browser and Computer panes
 * while a keyboard navigation modifier stays pressed, then transfers focus to
 * the final destination tab when all navigation modifiers lift.
 */
export function createModifierFocusHold(deps: ModifierFocusHoldDeps): ModifierFocusHold {
  let active = false
  let deferredTarget: DeferredFocusTarget = null
  let listenersAttached = false

  const applySafeFocusToTarget = (target: DeferredFocusTarget) => {
    if (!target)
      return
    const live = untrack(() => deps.tabView.getById(target.tabType, target.tabId))
    if (!live)
      return
    const currentItem = untrack(deps.displayedItem)
    if (currentItem?.kind !== 'crdt' || currentItem.tab.type !== live.type || currentItem.tab.id !== live.id)
      return
    if (live.type === TabType.AGENT) {
      if (deps.hasBlockingPrompt(live))
        requestPromptFocus(live.id)
      else
        deps.focusEditor()
    }
    else if (live.type === TabType.TERMINAL) {
      deps.focusTerminal(live.id)
    }
    else if (hasFocusablePane(live.type)) {
      deps.focusTabPane(live.type, live.id)
    }
  }

  function handleKeyUp(e: KeyboardEvent) {
    if (!active)
      return
    // Stay held while any navigation modifier remains pressed so rapid
    // Alt+← ← ← bursts never focus intermediate terminals or composers.
    if (e.altKey || e.metaKey || e.ctrlKey)
      return
    const target = deferredTarget
    active = false
    deferredTarget = null
    detachListeners()
    endFocusRequest()
    applySafeFocusToTarget(target)
  }

  function handleWindowBlur() {
    if (!active)
      return
    // Never steal OS window focus back when the user switches windows mid-chord.
    active = false
    deferredTarget = null
    detachListeners()
    endFocusRequest()
  }

  function detachListeners() {
    if (!listenersAttached || typeof window === 'undefined')
      return
    window.removeEventListener('keyup', handleKeyUp, true)
    window.removeEventListener('blur', handleWindowBlur)
    listenersAttached = false
  }

  const activate = (target: DeferredFocusTarget) => {
    active = true
    deferredTarget = target
    keepFocusElsewhere(target ? target.tabId : MODIFIER_HOLD_FOCUS_KEY)
    if (!listenersAttached && typeof window !== 'undefined') {
      // Persistent listener (never `{ once: true }`) so releasing ArrowLeft
      // before releasing Alt keeps the hold armed until all modifiers lift.
      window.addEventListener('keyup', handleKeyUp, true)
      window.addEventListener('blur', handleWindowBlur)
      listenersAttached = true
    }
  }

  const clear = () => {
    if (!active)
      return
    active = false
    deferredTarget = null
    detachListeners()
    endFocusRequest()
  }

  const releaseIfUnclaimed = (signalAborted: boolean) => {
    if (!signalAborted && active && deferredTarget === null)
      clear()
  }

  return {
    activate,
    clear,
    releaseIfUnclaimed,
    isActive: () => active,
  }
}
