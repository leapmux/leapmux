import type { Component } from 'solid-js'
import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import { createSignal } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { StatusLine } from '~/components/common/StatusLine'
import { formatErrorMessage } from '~/lib/errors'
import { advice } from './KeyringNotice.css'

/** Creates a new key for the titles, although this device cannot open the old ones. */
export const StartOverDialog: Component<{ keyring: AccountKeyringStore, onClose: () => void }> = (props) => {
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal<string>()
  const startOver = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await props.keyring.startOver()
      props.onClose()
    }
    catch (e) {
      setError(formatErrorMessage(e, 'Could not create the new key.'))
    }
    finally {
      setBusy(false)
    }
  }
  return (
    <ConfirmDialog
      title="Start Over With a New Key?"
      confirmLabel="Start Over"
      danger
      busy={busy()}
      onConfirm={() => void startOver()}
      onCancel={props.onClose}
      data-testid="start-over-dialog"
    >
      <p>
        You cannot read the titles of your existing workspaces, unless a Worker that still has the old key connects again.
        The workspaces and their tabs stay, and you can rename them.
      </p>
      <p class={advice}>
        Do this only when you lost your Recovery Key and every device and Worker that could read the titles.
      </p>
      <StatusLine message={error() === undefined
        ? null
        : { type: 'error', text: error()! }}
      />
    </ConfirmDialog>
  )
}
