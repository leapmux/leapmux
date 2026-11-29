import type { WorkerTabTunnel } from '~/lib/workerPrivateEvents'
import type { TabTunnelView } from '~/stores/tabTunnel.store'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'

/**
 * A tunnel session as its host Worker reports it: the session `s1` of the
 * terminal tab `t1`, to 127.0.0.1:5432 on the Worker `w2`. `overrides`
 * replaces any field.
 */
export function makeWorkerTabTunnel(overrides: Partial<WorkerTabTunnel> = {}): WorkerTabTunnel {
  return {
    sessionId: 's1',
    tabId: 't1',
    tabType: TabType.TERMINAL,
    targetWorkerId: 'w2',
    targetAddr: '127.0.0.1',
    targetPort: 5432,
    ...overrides,
  }
}

/** The session of `makeWorkerTabTunnel`, as the store lists it under the host Worker `w1`. */
export function makeTabTunnel(overrides: Partial<TabTunnelView> = {}): TabTunnelView {
  const { hostWorkerId = 'w1', ...session } = overrides
  return {
    ...makeWorkerTabTunnel(session),
    hostWorkerId,
  }
}
