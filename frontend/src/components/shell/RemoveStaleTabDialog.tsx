import type { Component } from 'solid-js'
import type { Tab } from '~/stores/tab.types'
import { createSignal, For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { formatErrorMessage } from '~/lib/errors'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import * as styles from './CloseTabTreeDialog.css'

export interface RemoveStaleTabDialogProps {
  tabs: readonly Tab[]
  hints: readonly string[]
  lookupTab?: ((type: Tab['type'], id: string) => Tab | undefined) | undefined
  onCancel: () => void
  onRemove: () => Promise<string | undefined>
}

export const RemoveStaleTabDialog: Component<RemoveStaleTabDialogProps> = (props) => {
  const [pending, setPending] = createSignal(false)
  const [message, setMessage] = createSignal('')

  const submit = async () => {
    if (pending())
      return
    setPending(true)
    setMessage('')
    try {
      const error = await props.onRemove()
      if (error)
        setMessage(error)
    }
    catch (err) {
      setMessage(formatErrorMessage(err, 'Could not remove the stale tab.'))
    }
    finally {
      setPending(false)
    }
  }

  return (
    <Dialog title="Remove Stale Tab" busy={pending()} onClose={() => !pending() && props.onCancel()}>
      <section class={styles.content}>
        <ul class={styles.tabs}>
          <For each={props.tabs}>
            {tab => <li>{tabDisplayLabel(props.lookupTab?.(tab.type, tab.id) ?? tab)}</li>}
          </For>
        </ul>
        <For each={props.hints}>
          {hint => <p role="status">{hint}</p>}
        </For>
        <Show when={message()}>
          <p role="status">{message()}</p>
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={pending()} onClick={() => props.onCancel()}>Cancel</button>
        <button type="button" disabled={pending()} onClick={() => void submit()}>Remove Tab from Layout</button>
      </footer>
    </Dialog>
  )
}
