import type { WorkerTrustScope } from '~/context/AuthContext'
import { onCleanup } from 'solid-js'
import { useAuth } from '~/context/AuthContext'

/** Whether an account scope that a component captured still holds. */
export interface TrustScopeGuard {
  /**
   * Whether `scope` is still the live account scope and the component is still
   * mounted. Check it after every wait: a write after it fails belongs to an
   * account or a component that ended.
   */
  isLive: (scope: WorkerTrustScope) => boolean
  /** Whether the component unmounted. */
  disposed: () => boolean
}

/** Create the guard of the calling component. Call it while the component sets up. */
export function createTrustScopeGuard(): TrustScopeGuard {
  const auth = useAuth()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  return {
    isLive: scope => !disposed && auth.workerTrustScope() === scope && !scope.signal.aborted,
    disposed: () => disposed,
  }
}
