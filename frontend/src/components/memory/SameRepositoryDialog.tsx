import type { Component } from 'solid-js'
import type { MemoryView } from './memoryView'
import { createMemo, createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { NoticeBox } from '~/components/common/NoticeBox'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Spinner } from '~/components/common/Spinner'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { levelKey, levelParts } from './levelKeys'
import * as styles from './memory.css'
import { useMemoryView } from './memoryView'
import { useMemorySave } from './useMemorySave'

/** The repositories of the memory that can be linked with `key`. */
export function linkable(view: MemoryView, key: string): { key: string, name: string }[] {
  const linked = view.names.linkedWith(key)
  return view.names.levels(undefined)
    .filter(level => level.kind === 'repository')
    .map(level => ({ key: levelParts(level.key).id, name: view.names.repositoryLabel(levelParts(level.key).id) }))
    .filter(other => other.key !== key && !linked.includes(other.key))
}

/** Say that two repositories are the same one, such as after a move to another host. */
export const SameRepositoryDialog: Component<{ repositoryKey: string, onClose: () => void }> = (props) => {
  const view = useMemoryView()
  const { store, names } = view
  const options = createMemo(() => linkable(view, props.repositoryKey).map(({ key, name }) => ({ value: key, label: name })))
  const [chosen, setChosen] = createSignal('')
  const { busy, refusal, pending, run, forget } = useMemorySave(() => 'the link')
  const problem = () => refusal() ?? (pending() && `${pending()!.text} Try again.`)

  const link = () => {
    const keys = [props.repositoryKey, chosen()]
    void run({
      send: async (changeId) => {
        await store.linkRepositories(keys, changeId)
        return 'saved'
      },
      saved: () => props.onClose(),
    })
  }

  return (
    <Dialog title="Same Repository" busy={busy()} onClose={props.onClose} data-testid="memory-same-repository">
      <section class={styles.dialogBody}>
        <div>{`${names.nameOf(levelKey('repository', props.repositoryKey))} is the same repository as:`}</div>
        <div>
          <div class={textLabel}>Repository</div>
          <SelectMenu
            options={options()}
            value={chosen()}
            ariaLabel="Repository"
            placeholder="Choose a repository"
            emptyLabel="No other repository holds something"
            disabled={busy()}
            data-testid="memory-same-repository-choice"
            onChange={(key) => {
              forget()
              setChosen(key)
            }}
          />
        </div>
        <p class={styles.muted}>Agents in both repositories then read the entries of both. New entries stay with the repository where the agent works.</p>
        <Show when={problem()}>
          {text => <NoticeBox warning>{text()}</NoticeBox>}
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onClose()}>Cancel</button>
        <Tooltip text={view.block()}>
          <button type="button" disabled={busy() || !chosen() || Boolean(view.block())} onClick={link}>
            <Show when={busy()}><Spinner /></Show>
            Link
          </button>
        </Tooltip>
      </footer>
    </Dialog>
  )
}
