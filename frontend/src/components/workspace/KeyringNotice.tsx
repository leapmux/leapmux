import type { Component } from 'solid-js'
import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import { createSignal, Match, Show, Switch } from 'solid-js'
import { ImportRecoveryKeyDialog } from './ImportRecoveryKeyDialog'
import * as styles from './KeyringNotice.css'
import { StartOverDialog } from './StartOverDialog'

/**
 * What a device without the current key of the titles can do. It shows nothing while the
 * device has the key, or while it still asks the Workers for it.
 */
export const KeyringNotice: Component<{ keyring: AccountKeyringStore }> = (props) => {
  const [open, setOpen] = createSignal<'import' | 'startOver'>()
  const close = () => setOpen(undefined)
  return (
    <>
      <Show when={!props.keyring.canSeal()}>
        <div class={styles.notice} data-testid="keyring-notice">
          <p class={styles.warningBanner} role="status">
            {props.keyring.access() === 'older'
              ? 'This device has an older key, so it cannot create or rename workspaces. Start one of your Workers, or import your current Recovery Key.'
              : 'This device cannot read the titles of your workspaces yet. Start one of your Workers, or import your Recovery Key.'}
          </p>
          <div class={styles.actions}>
            <button type="button" class={`outline small ${styles.action}`} onClick={() => setOpen('startOver')}>Start Over…</button>
            <button type="button" class={`small ${styles.action}`} onClick={() => setOpen('import')}>Import Recovery Key…</button>
          </div>
        </div>
      </Show>
      {/* Outside the notice, because a success removes the notice before the dialog closes. */}
      <Switch>
        <Match when={open() === 'import'}>
          <ImportRecoveryKeyDialog keyring={props.keyring} onClose={close} />
        </Match>
        <Match when={open() === 'startOver'}>
          <StartOverDialog keyring={props.keyring} onClose={close} />
        </Match>
      </Switch>
    </>
  )
}
