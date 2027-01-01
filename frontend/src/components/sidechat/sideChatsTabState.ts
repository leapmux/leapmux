import type { SideChatRef } from '~/stores/tabMetadata.store'
import { createSignal } from 'solid-js'
import { createAccountScopedCache } from '~/components/artifacts/accountScopedCache'
import { lruGet, lruSet } from '~/lib/mapLru'

export type SideChatsScope = 'workspace' | 'all'

function createSideChatsTabState() {
  const [selected, setSelected] = createSignal<SideChatRef>()
  const [scope, setScope] = createSignal<SideChatsScope>('workspace')
  const [query, setQuery] = createSignal('')
  return { selected, setSelected, scope, setScope, query, setQuery }
}

export type SideChatsTabState = ReturnType<typeof createSideChatsTabState>

const MAX_TAB_STATES = 64
const states = new Map<string, SideChatsTabState>()
const stateAccount = createAccountScopedCache(() => states.clear())

/**
 * What one Side Chats tab shows. The state outlives the view, because the app builds the view again when
 * the window changes between the wide and the narrow layout, and when the tab moves to another tile.
 */
export function sideChatsTabState(tabId: string): SideChatsTabState {
  stateAccount.sync()
  const existing = lruGet(states, tabId)
  if (existing !== undefined)
    return existing
  const state = createSideChatsTabState()
  lruSet(states, tabId, state, MAX_TAB_STATES)
  return state
}

/** Whether two references point at one chat. */
export function sameSideChat(a: SideChatRef | undefined, b: SideChatRef | undefined): boolean {
  return a?.workerId === b?.workerId && a?.chatId === b?.chatId
}
