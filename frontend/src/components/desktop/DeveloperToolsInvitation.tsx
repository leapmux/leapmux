import { createSignal, onCleanup, onMount, Show } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { openPreferences } from '~/components/shell/UserMenuState'
import { setupSession } from '~/lib/developerToolsReceipts'
import { createLogger } from '~/lib/logger'
import * as styles from './DeveloperToolsInvitation.css'

const log = createLogger('developerToolsInvitation')
export function DeveloperToolsInvitation() {
  const [show, setShow] = createSignal(false)
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  onMount(async () => {
    try {
      const session = setupSession()
      const claimed = await platformBridge.claimSetupSuggestion()
      session.check()
      if (!disposed && claimed)
        setShow(true)
    }
    catch (err) {
      log.debug('Could not check for a developer tools invitation', err)
    }
  })
  function dismiss() {
    setShow(false)
  }
  return (
    <Show when={show()}>
      <aside class={styles.banner} aria-label="Developer tools invitation">
        <strong>Set up developer tools</strong>
        <span>Choose command-line tools, shell completion, and Agent Skills for your machines.</span>
        <button
          type="button"
          class="outline"
          onClick={() => {
            dismiss()
            openPreferences('developer-tools')
          }}
        >
          Review
        </button>
        <button type="button" class="ghost" onClick={dismiss}>Dismiss</button>
      </aside>
    </Show>
  )
}
