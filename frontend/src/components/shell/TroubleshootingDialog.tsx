import type { Component } from 'solid-js'
import { createSignal, createUniqueId, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { Spinner } from '~/components/common/Spinner'
import { formatResetLocalStorageError, resetLocalStorage } from '~/lib/resetLocalStorage'
import { isDesktopApp } from '~/lib/systemInfo'
import * as styles from './TroubleshootingDialog.css'

export interface TroubleshootingDialogProps {
  onClose: () => void
}

export const TroubleshootingDialog: Component<TroubleshootingDialogProps> = (props) => {
  const [includeTrust, setIncludeTrust] = createSignal(false)
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const trustNoteId = `troubleshooting-trust-note-${createUniqueId()}`

  const handleReset = async () => {
    if (busy())
      return
    setBusy(true)
    setError(null)
    try {
      const outcome = await resetLocalStorage({ includeTrust: includeTrust() })
      if (!outcome.ok)
        setError(formatResetLocalStorageError(outcome.results))
    }
    catch (err) {
      setError(err instanceof Error && err.message
        ? err.message
        : 'Could not reset local storage.')
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title="Troubleshooting"
      busy={busy()}
      onClose={props.onClose}
      data-testid="troubleshooting-dialog"
    >
      <section>
        <div class={styles.card}>
          <h3 class={styles.cardTitle}>
            {isDesktopApp()
              ? 'Local app storage'
              : 'Local browser storage'}
          </h3>
          <p>
            Use this if local storage is corrupted. LeapMux then reloads. Your workspaces, agents, and terminals are not affected.
          </p>
          <p>
            {isDesktopApp()
              ? 'For all accounts in this app, this permanently deletes:'
              : 'For all accounts in this browser, this permanently deletes:'}
          </p>
          <ul>
            <li>Unsent and scheduled drafts, and draft tabs</li>
            <li>Closed-tab history and unconfirmed actions</li>
            <li>Titles of new workspaces that no Worker has yet</li>
            <li>Device preferences, sidebar layout, and usage links</li>
          </ul>
          <div class={styles.option}>
            <label class={styles.optionLabel}>
              <input
                type="checkbox"
                checked={includeTrust()}
                disabled={busy()}
                aria-describedby={trustNoteId}
                data-testid="troubleshooting-include-trust"
                onChange={e => setIncludeTrust(e.currentTarget.checked)}
              />
              <span>Also delete trusted Worker keys</span>
            </label>
            <span id={trustNoteId} class={styles.optionNote}>
              Only if the key storage itself is damaged. LeapMux then trusts each Worker again on first contact.
            </span>
          </div>
          <Show when={error()}>
            {message => (
              <Alert variant="danger" data-testid="troubleshooting-error">
                {message()}
              </Alert>
            )}
          </Show>
          <div class={styles.cardActions}>
            <ConfirmButton
              class="outline"
              data-variant="danger"
              disabled={busy()}
              data-testid="troubleshooting-reset-storage"
              onClick={() => void handleReset()}
            >
              <Show when={busy()}>
                <Spinner data-testid="troubleshooting-reset-spinner" />
              </Show>
              {busy()
                ? 'Resetting…'
                : 'Reset Local Storage'}
            </ConfirmButton>
          </div>
        </div>
      </section>
      <footer class={actionsFooter}>
        <button
          type="button"
          class="outline"
          disabled={busy()}
          data-testid="troubleshooting-close"
          onClick={() => props.onClose()}
        >
          Close
        </button>
      </footer>
    </Dialog>
  )
}
