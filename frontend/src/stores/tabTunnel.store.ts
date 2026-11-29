import type { WorkerTabTunnel } from '~/lib/workerPrivateEvents'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'

/**
 * One tunnel session that a process of a tab holds open, and the Worker that
 * hosts the tab and reported the session.
 */
export interface TabTunnelView extends WorkerTabTunnel {
  hostWorkerId: string
}

interface TabTunnelStoreState {
  byHost: Record<string, TabTunnelView[]>
}

/**
 * The tunnel sessions that processes in tabs hold open, as the tabs' Workers
 * report them on their private-event streams (`TabTunnelsChanged`).
 *
 * Each Worker holds its sessions in memory and is their one source. This store
 * is a copy that flows one way, from the stream, and every rule below rebuilds
 * it from that source:
 *
 * - An event states the whole list of one host Worker, never one change, so
 *   `apply` replaces that Worker's list. A later event repairs one that the
 *   stream dropped.
 * - A new stream to a Worker drops that Worker's list first (`forgetWorker`),
 *   because its bootstrap replays the list only when it is not empty. A session
 *   that ended while the stream was down would otherwise stay.
 * - A closed stream drops its Worker's list: nothing reports its changes any
 *   more. An account switch closes every stream, and so drops every list.
 *
 * Keyed by HOST Worker, because the host is the Worker of the stream, and the
 * event does not state it. A reader asks by TARGET Worker
 * (`sessionsForTarget`): the view lists a session under the Worker whose
 * network it reaches.
 */
export function createTabTunnelStore() {
  const [state, setState] = createStore<TabTunnelStoreState>({ byHost: {} })

  const dropHost = (hostWorkerId: string) => {
    if (unwrap(state).byHost[hostWorkerId] === undefined)
      return
    setState(produce((s) => {
      delete s.byHost[hostWorkerId]
    }))
  }

  return {
    /** Replace the whole list of one host Worker. An empty list drops it. */
    apply(hostWorkerId: string, sessions: readonly WorkerTabTunnel[]) {
      if (sessions.length === 0) {
        dropHost(hostWorkerId)
        return
      }
      const next = sessions.map(session => ({ ...session, hostWorkerId }))
      // Reconciled by session id, so a row keeps its object identity while its
      // fields stay equal: a list that states the same sessions again causes
      // no render.
      setState('byHost', hostWorkerId, reconcile(next, { key: 'sessionId' }))
    },

    /** Drop the list that one host Worker reported. */
    forgetWorker(hostWorkerId: string) {
      dropHost(hostWorkerId)
    },

    /**
     * The sessions of every host Worker that reach `targetWorkerId`, ordered by
     * session id. Reactive.
     */
    sessionsForTarget(targetWorkerId: string): TabTunnelView[] {
      const sessions: TabTunnelView[] = []
      for (const hostSessions of Object.values(state.byHost)) {
        for (const session of hostSessions) {
          if (session.targetWorkerId === targetWorkerId)
            sessions.push(session)
        }
      }
      return sessions.sort((a, b) => a.sessionId < b.sessionId
        ? -1
        : a.sessionId > b.sessionId
          ? 1
          : 0)
    },
  }
}

export type TabTunnelStore = ReturnType<typeof createTabTunnelStore>
