import type { Component } from 'solid-js'
import { createSignal, onMount, Show } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { labelRow } from '~/components/common/Dialog.css'
import { showWarnToast } from '~/components/common/Toast'
import { createLogger } from '~/lib/logger'
import * as styles from './DesktopLogFile.css'

const log = createLogger('DesktopLogFile')

function openLogFolder() {
  platformBridge.openDesktopLogFolder().catch((err: unknown) => {
    showWarnToast('Could not open the log folder', err)
  })
}

/**
 * The log file of the running LeapMux Desktop, with a button that opens its
 * folder. It renders nothing when the app could not write the file.
 *
 * Render it in LeapMux Desktop only: a browser has no such file.
 */
export const DesktopLogFile: Component = () => {
  const [path, setPath] = createSignal<string | null>(null)

  onMount(async () => {
    try {
      setPath(await platformBridge.getDesktopLogFile())
    }
    catch (err) {
      log.warn('could not read the path of the log file', err)
    }
  })

  return (
    <Show when={path()}>
      {file => (
        <div data-testid="desktop-log-file">
          <div class={labelRow}>Log file</div>
          <div class={styles.location}>
            <span class={styles.path}>{file()}</span>
            <button type="button" class="outline small" onClick={openLogFolder}>
              Open Log Folder
            </button>
          </div>
        </div>
      )}
    </Show>
  )
}
