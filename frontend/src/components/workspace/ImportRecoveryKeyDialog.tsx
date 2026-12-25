import type { Component } from 'solid-js'
import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import { createSignal } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { StatusLine } from '~/components/common/StatusLine'
import { showInfoToast } from '~/components/common/Toast'
import { formatErrorMessage } from '~/lib/errors'
import { recoveryKeyInput } from './KeyringNotice.css'

/** Reads a Recovery Key, and adds its keys to the ones that this device holds. */
export const ImportRecoveryKeyDialog: Component<{ keyring: AccountKeyringStore, onClose: () => void }> = (props) => {
  const [text, setText] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal<string>()
  const importKey = async () => {
    if (!text().trim()) {
      setError('Paste your Recovery Key first.')
      return
    }
    setBusy(true)
    setError(undefined)
    try {
      const { older } = await props.keyring.importRecoveryKey(text())
      showInfoToast(older
        ? 'This Recovery Key is older than your current key. It opens only the titles from before the key changed.'
        : 'This device can read the titles of your workspaces now.')
      props.onClose()
    }
    catch (e) {
      setError(formatErrorMessage(e, 'Could not import the Recovery Key.'))
    }
    finally {
      setBusy(false)
    }
  }
  return (
    <ConfirmDialog
      title="Import Recovery Key"
      confirmLabel="Import"
      busy={busy()}
      onConfirm={() => void importKey()}
      onCancel={props.onClose}
      data-testid="import-recovery-key-dialog"
    >
      <label>
        Recovery Key
        <textarea
          class={recoveryKeyInput}
          value={text()}
          disabled={busy()}
          placeholder="LMXR1-…"
          // A password manager or a spelling service must not receive the key.
          autocomplete="off"
          autocapitalize="off"
          spellcheck={false}
          onInput={(e) => {
            setText(e.currentTarget.value)
            setError(undefined)
          }}
        />
      </label>
      <StatusLine message={error() === undefined
        ? null
        : { type: 'error', text: error()! }}
      />
    </ConfirmDialog>
  )
}
