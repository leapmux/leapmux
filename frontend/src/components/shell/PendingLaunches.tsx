import type { Launcher } from './useLauncher'
import { createUniqueId, For, Show } from 'solid-js'
import { assertNever } from '~/lib/assertNever'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { COMPUTER_SESSION_MODE_LABELS, computerSessionMode } from './computerLaunch'
import * as styles from './TabLauncher.css'
import { launchModeChoices } from './useLauncher'

export function PendingLaunches(props: { launcher: Launcher }) {
  const pending = () => props.launcher.drafts.pending()
  const workerLabel = (id: string) => workerInfoStore.getName(id) || id
  return (
    <Show when={pending().length}>
      <section aria-label="Pending launches" class={styles.card}>
        <h3 class={styles.sectionOverline}>
          Pending launches
          {' '}
          <span class="badge compact" data-variant="secondary">{pending().length}</span>
        </h3>
        <For each={pending()}>
          {(draft) => {
            const targetId = createUniqueId()
            const blocked = () => props.launcher.workspaceBlock(draft)
            const location = () => {
              if (draft.scratch)
                return 'Scratch'
              switch (draft.mode) {
                case 'agent':
                case 'terminal':
                case 'browser':
                  return draft.forms[draft.mode].workingDir
                case 'computer':
                case 'file':
                  return ''
                default:
                  return assertNever(draft.mode)
              }
            }
            const runsOnHost = () => draft.mode === 'browser' || draft.mode === 'computer'
            return (
              <div class={styles.pendingRow}>
                <div class={styles.pendingDetails} id={targetId}>
                  <strong class={styles.pendingTitle}>{launchModeChoices[draft.mode].label}</strong>
                  <div>{props.launcher.workspaceLabel(draft.workspaceId)}</div>
                  <Show when={draft.preparedWorker}>
                    {worker => (
                      <div>
                        {`${runsOnHost()
                          ? 'Host Worker'
                          : 'Worker'}: ${workerLabel(worker())}`}
                      </div>
                    )}
                  </Show>
                  <Show when={draft.mode === 'browser'}>
                    <div>{draft.forms.browser.url || 'about:blank'}</div>
                    <Show when={draft.forms.browser.networkWorkerId && draft.forms.browser.networkWorkerId !== draft.preparedWorker && draft.forms.browser.networkWorkerId}>
                      {network => <div>{`Network Worker: ${workerLabel(network())}`}</div>}
                    </Show>
                  </Show>
                  <Show when={draft.mode === 'computer'}>
                    <div>{`Session mode: ${COMPUTER_SESSION_MODE_LABELS[computerSessionMode(draft.forms.computer)]}`}</div>
                  </Show>
                  <Show when={location()}>
                    {value => <div class={styles.path}>{value()}</div>}
                  </Show>
                  <Show when={draft.mode === 'terminal'}>
                    <Show when={draft.forms.terminal.shell}>
                      {shell => <div>{`Shell: ${shell()}`}</div>}
                    </Show>
                    <Show when={draft.forms.terminal.shellStartDir}>
                      {path => <div>{`Shell starts in: ${path()}`}</div>}
                    </Show>
                    <Show when={draft.forms.terminal.initialCommand.trim()}>
                      {command => <div class={styles.path}>{`Command: ${command()}`}</div>}
                    </Show>
                  </Show>
                  <Show when={blocked()}>{reason => <span role="status">{reason()}</span>}</Show>
                </div>
                <button
                  type="button"
                  class={`outline ${styles.compactActionButton}`}
                  aria-describedby={targetId}
                  disabled={draft.phase !== 'pending' || !!blocked()}
                  onClick={() => void props.launcher.drafts.recoverAttempt(draft.id)}
                >
                  Retry Same Launch
                </button>
              </div>
            )
          }}
        </For>
      </section>
    </Show>
  )
}
