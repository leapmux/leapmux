import type { ParentComponent } from 'solid-js'
import type { TabTunnelActions } from '~/components/workers/tabTunnelActions'
import { useContext } from 'solid-js'
import { createStableContext } from '~/lib/createStableContext'

const TabTunnelContext = createStableContext<TabTunnelActions>('context/TabTunnelContext')

/**
 * Gives the Workers section the tab tunnels and the action that stops one. A
 * context carries them, as TunnelContext carries the desktop tunnels, so the
 * sidebar's prop types need no new member.
 */
export const TabTunnelProvider: ParentComponent<{ actions: TabTunnelActions }> = (props) => {
  // eslint-disable-next-line solid/reactivity -- actions is a stable object, not a reactive primitive
  const actions = props.actions
  return (
    <TabTunnelContext.Provider value={actions}>
      {props.children}
    </TabTunnelContext.Provider>
  )
}

export function useTabTunnels(): TabTunnelActions {
  const actions = useContext(TabTunnelContext)
  if (!actions) {
    throw new Error('useTabTunnels must be used within TabTunnelProvider')
  }
  return actions
}
