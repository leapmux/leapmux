import type { Component } from 'solid-js'
import { createSignal, Show } from 'solid-js'
import { noticeActions } from '~/components/common/NoticeBox.css'
import { Spinner } from '~/components/common/Spinner'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_SWITCH_TEXT } from '~/generated/contracts/memory'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { isUnconfirmed } from '~/stores/memory.store'
import * as styles from './memory.css'
import { useMemoryView } from './memoryView'
import { noAnswerText } from './useMemoryWriter'

/** "The own memories of 2 running agents change at their next start." Empty without such an agent. */
export function nextStartText(agents: number): string {
  if (agents === 0)
    return ''
  return agents === 1
    ? 'The own memory of 1 running agent changes at its next start.'
    : `The own memories of ${agents} running agents change at their next start.`
}

/** What the view says while the shared memory is off. The user can still work with every entry. */
export const MemorySwitchCard: Component<{ onImport: () => void }> = (props) => {
  const view = useMemoryView()
  const { store } = view
  const [busy, setBusy] = createSignal(false)
  let pending: string | undefined

  const turnOn = async () => {
    const changeId = pending ?? generateId()
    setBusy(true)
    try {
      await store.setSettings({ enabled: true }, changeId)
      pending = undefined
      showInfoToast(['The shared memory is on.', nextStartText(await store.agentsAtNextStart())].filter(Boolean).join(' '))
    }
    catch (err) {
      pending = isUnconfirmed(err) ? changeId : undefined
      if (isUnconfirmed(err))
        showWarnToastWithLoggedCause(`${noAnswerText(err, 'the setting')} Try again.`, err)
      else
        showWarnToast(formatErrorMessage(err), err)
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <Show when={store.settings()?.enabled === false}>
      <section class={styles.switchCard} aria-label="Shared memory" data-testid="memory-switch-card">
        <div class={styles.cardTitle}>The shared memory is off</div>
        <div>{MEMORY_SWITCH_TEXT}</div>
        <div class={noticeActions}>
          <button type="button" class="outline" onClick={() => props.onImport()}>Import Their Memories…</button>
          <Tooltip text={view.block()}>
            <button type="button" disabled={busy() || Boolean(view.block())} onClick={() => void turnOn()}>
              <Show when={busy()}><Spinner /></Show>
              Turn On
            </button>
          </Tooltip>
        </div>
      </section>
    </Show>
  )
}
