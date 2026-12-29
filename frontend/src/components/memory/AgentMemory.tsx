import type { Component } from 'solid-js'
import type { MemoryAgent } from './memoryShell'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { formatErrorMessage } from '~/lib/errors'
import * as styles from './memory.css'
import { MemoryEntries } from './MemoryEntries'
import { useMemoryView } from './memoryView'

/** What an agent knows of an entry. Nothing when it has the present version. */
export function heldMark({ heldChangeId, changeId, lost }: MemoryEntryView): { text: string, warning: boolean } | undefined {
  if (lost)
    return { text: 'Gets no changes any more', warning: true }
  if (heldChangeId === '')
    return { text: 'Comes with its next input', warning: false }
  return heldChangeId === changeId
    ? undefined
    : { text: 'Has an older version', warning: true }
}

/** The entries of one agent. Only the machine of the agent knows them. */
export const AgentMemory: Component<{ agent: MemoryAgent, matches: (entry: MemoryEntryView) => boolean }> = (props) => {
  const view = useMemoryView()
  const { store } = view
  const [entries, setEntries] = createSignal<readonly MemoryEntryView[]>()
  const [failure, setFailure] = createSignal<string>()
  const [attempt, setAttempt] = createSignal(0)

  const agentKey = createMemo(() => `${props.agent.workerId}\0${props.agent.agentId}`)
  const entriesKey = createMemo(() => store.entries().map(e => `${e.entryId}:${e.changeId}`).join(','))

  // Every change of the memory can change what the agent has.
  createEffect(on([agentKey, entriesKey, attempt], () => {
    const agent = untrack(() => props.agent)
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    store.memoryOfAgent(agent.workerId, agent.agentId, abort.signal).then(
      (answer) => {
        if (abort.signal.aborted)
          return
        setFailure(undefined)
        setEntries(answer.entries)
      },
      (err: unknown) => {
        if (!abort.signal.aborted)
          setFailure(formatErrorMessage(err))
      },
    )
  }))

  return (
    <>
      <Show when={failure()}>
        {reason => (
          <NoticeBox warning actions={<button type="button" class="outline small" onClick={() => setAttempt(n => n + 1)}>Retry</button>}>
            {`LeapMux could not load what this agent has. ${reason()}`}
          </NoticeBox>
        )}
      </Show>
      <Show
        when={entries()}
        fallback={(
          <Show when={!failure()}>
            <NoticeBox>
              <Spinner />
              {' '}
              Loading the memory…
            </NoticeBox>
          </Show>
        )}
      >
        {all => (
          <>
            <Show when={all().length === 0 && view.editing() === undefined}>
              <div class={styles.empty}><strong>No entries</strong></div>
            </Show>
            <Show when={all().length > 0 || view.editing() !== undefined}>
              <MemoryEntries entries={all().filter(props.matches)} showLevel markOf={heldMark} />
            </Show>
          </>
        )}
      </Show>
    </>
  )
}
