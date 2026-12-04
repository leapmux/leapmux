import { createEffect, createSignal, onCleanup, Show } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { openPreferences } from '~/components/shell/UserMenuState'
import { setupSession } from '~/lib/developerToolsReceipts'
import { createLogger } from '~/lib/logger'
import * as styles from './DeveloperToolsInvitation.css'

const log = createLogger('developerToolsInvitation')
export function DeveloperToolsInvitation(props: { ready: boolean }) {
  const [show, setShow] = createSignal(false)
  const [waitingForWorker, setWaitingForWorker] = createSignal(false)
  let claimStarted = false
  let disposed = false
  let statusAtClaim = platformBridge.localWorkerStatus()
  onCleanup(() => {
    disposed = true
  })
  createEffect(() => {
    const status = platformBridge.localWorkerStatus()
    if (!props.ready)
      return
    const waiting = waitingForWorker()
    if (!claimStarted || (waiting && status !== statusAtClaim && status?.state === 'connected')) {
      claimStarted = true
      statusAtClaim = status
      setWaitingForWorker(false)
      void claim()
    }
  })
  async function claim() {
    try {
      const session = setupSession()
      const result = await platformBridge.claimSetupSuggestion()
      session.check()
      if (disposed)
        return
      if (result.temporarilyUnavailable)
        setWaitingForWorker(true)
      else if (result.claimed)
        setShow(true)
    }
    catch (err) {
      if (!disposed && !(err instanceof DOMException && err.name === 'AbortError'))
        log.warn('Could not check for a developer tools invitation', err)
    }
  }
  function dismiss() {
    setShow(false)
  }
  return (
    <Show when={props.ready && show()}>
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
