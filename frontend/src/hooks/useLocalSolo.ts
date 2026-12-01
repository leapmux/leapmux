import type { PlatformCapabilities } from '~/api/platformBridge'
import { createSignal, onMount } from 'solid-js'
import { getRuntimeState } from '~/api/platformBridge'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { createLogger } from '~/lib/logger'

const log = createLogger('useLocalSolo')

/** Read the desktop capabilities. The platform bridge shares the runtime request. */
export function useDesktopCapabilities() {
  const [capabilities, setCapabilities] = createSignal<PlatformCapabilities | undefined>(undefined)
  const runtime = createGuardedFetch<void, PlatformCapabilities>({
    fetch: async () => (await getRuntimeState()).capabilities,
    applySuccess: setCapabilities,
    onError: err => log.warn('Could not check desktop runtime capabilities', err),
  })
  onMount(() => void runtime.run())
  return capabilities
}

/** Read the desktop capability. The platform bridge shares the runtime request. */
export function useLocalSolo() {
  const capabilities = useDesktopCapabilities()
  return () => capabilities()?.localSolo ?? false
}
