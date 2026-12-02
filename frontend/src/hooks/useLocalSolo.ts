import { createSignal, onMount } from 'solid-js'
import { getRuntimeState } from '~/api/platformBridge'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { createLogger } from '~/lib/logger'

const log = createLogger('useLocalSolo')

/** Read the desktop capability. The platform bridge shares the runtime request. */
export function useLocalSolo() {
  const [localSolo, setLocalSolo] = createSignal(false)
  const runtime = createGuardedFetch<void, boolean>({
    fetch: async () => (await getRuntimeState()).capabilities.localSolo,
    applySuccess: setLocalSolo,
    onError: err => log.warn('Could not check whether the app runs in solo mode', err),
  })
  onMount(() => void runtime.run())
  return localSolo
}
