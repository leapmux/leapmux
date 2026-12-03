import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, untrack } from 'solid-js'
import { useAuth } from '~/context/AuthContext'
import { usePreferences } from '~/context/PreferencesContext'
import { createLogger } from '~/lib/logger'

const log = createLogger('preferencesIdentity')

/** Reload account settings for each adopted session. Device settings follow the storage account. */
export function usePreferencesForIdentity(): void {
  const auth = useAuth()
  const prefs = usePreferences()
  let loadedScope: WorkerTrustScope | undefined
  createEffect(() => {
    if (auth.loading())
      return
    // A profile refresh keeps this scope. Signing in again creates a new
    // scope even when the Hub user ID stays the same.
    const scope = auth.workerTrustScope()
    if (scope === loadedScope)
      return
    loadedScope = scope
    untrack(() => {
      if (scope.userId === null) {
        prefs.resetForSignOut()
        return
      }
      prefs.resetAccountSettings()
      prefs.reload().catch((err: unknown) => {
        log.warn('account settings reload after an identity change failed', err)
      })
    })
  })
}
