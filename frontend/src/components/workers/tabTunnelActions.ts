import type { TabTunnelStore, TabTunnelView } from '~/stores/tabTunnel.store'
import type { TabView } from '~/stores/tabView'
import { workerPrivate } from '~/api/workerRpc'
import { placedTabOnWorker } from '~/components/shell/useWorkerPrivateStreams'
import { tabDisplayLabel } from '~/stores/tab.helpers'

/**
 * What the Workers section needs to list the tab tunnels of a Worker and to
 * stop one: the tunnel sessions that processes in tabs hold open
 * (`leapmux tunnel forward` and `leapmux tunnel connect` inside a tab).
 */
export interface TabTunnelActions {
  /** The sessions that reach `targetWorkerId`, ordered by session id. Reactive. */
  sessionsForTarget: (targetWorkerId: string) => TabTunnelView[]
  /** The words that identify the tab whose process opened the session. */
  label: (tunnel: TabTunnelView) => string
  /** End the session. The command that opened it then ends. */
  stop: (tunnel: TabTunnelView) => Promise<void>
}

/** The label of a session that a quake terminal opened: it has no tab. */
const QUAKE_TERMINAL_LABEL = 'Quake terminal'
/** The label of a session whose tab this client does not know. */
const UNKNOWN_TAB_LABEL = 'Tab'

export function createTabTunnelActions(deps: { store: TabTunnelStore, view: TabView }): TabTunnelActions {
  return {
    sessionsForTarget: targetWorkerId => deps.store.sessionsForTarget(targetWorkerId),

    label(tunnel) {
      if (!tunnel.tabId)
        return QUAKE_TERMINAL_LABEL
      // The tab that the HOST worker hosts. A tab of another worker with the
      // same id is not the one that opened the session.
      const tab = placedTabOnWorker(deps.view, tunnel.hostWorkerId, tunnel.tabId)
      return tab
        ? tabDisplayLabel(tab)
        : UNKNOWN_TAB_LABEL
    },

    async stop(tunnel) {
      // The HOST worker holds the session, and so it ends the session. The row
      // shows under the TARGET worker, which can be another one.
      await workerPrivate.closeTabTunnelSession(tunnel.hostWorkerId, { sessionId: tunnel.sessionId })
    },
  }
}
