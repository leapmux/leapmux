import type { Component } from 'solid-js'
import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import { createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { StatusLine } from '~/components/common/StatusLine'
import { Tooltip } from '~/components/common/Tooltip'
import { ImportRecoveryKeyDialog } from '~/components/workspace/ImportRecoveryKeyDialog'
import { warningBanner } from '~/components/workspace/KeyringNotice.css'
import { triggerBlobDownload } from '~/lib/blobDownload'
import { NO_CURRENT_KEY_REASON } from '~/lib/workspaceTitle'
import { accountKeyring } from '~/stores/accountKeyring.store'
import { createAccountAction } from './createAccountAction'

const RECOVERY_KEY_FILE = 'leapmux-recovery-key.txt'

/** Why the download is off, or undefined when it can run. */
function downloadBlockedReason(keyring: AccountKeyringStore): string | undefined {
  switch (keyring.access()) {
    case 'none':
      return 'Your account gets its Recovery Key with its first workspace.'
    case 'older':
    case 'locked':
      return NO_CURRENT_KEY_REASON
    default:
      return undefined
  }
}

/** Downloads and imports the key that opens the workspace titles without a device or a Worker. */
export const AccountRecoveryKey: Component = () => {
  const [importing, setImporting] = createSignal(false)
  const action = createAccountAction()
  const download = (keyring: AccountKeyringStore) => action.run({
    fallback: 'Could not download the Recovery Key',
    work: async () => {
      const text = await keyring.exportRecoveryKey()
      triggerBlobDownload(new Blob([`${text}\n`], { type: 'text/plain' }), RECOVERY_KEY_FILE)
      return `Downloaded ${RECOVERY_KEY_FILE}.`
    },
  })
  return (
    <Show when={accountKeyring()}>
      {keyring => (
        <div class="vstack gap-4" data-testid="account-recovery-key">
          <Show when={keyring().recoveryKeyOutdated()}>
            <p class={warningBanner} role="status">
              Your encryption key changed after a Worker was removed. The Recovery Key that you saved no longer opens new titles.
            </p>
          </Show>
          <div class={actionsFooter}>
            <button type="button" class="outline" disabled={action.running()} onClick={() => setImporting(true)}>
              Import Recovery Key…
            </button>
            <Tooltip text={downloadBlockedReason(keyring())}>
              <button
                type="button"
                disabled={action.running() || downloadBlockedReason(keyring()) !== undefined}
                onClick={() => void download(keyring())}
              >
                Download Recovery Key
              </button>
            </Tooltip>
          </div>
          <StatusLine message={action.message()} />
          <Show when={importing()}>
            <ImportRecoveryKeyDialog keyring={keyring()} onClose={() => setImporting(false)} />
          </Show>
        </div>
      )}
    </Show>
  )
}
