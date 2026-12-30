import type { Component } from 'solid-js'
import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { MemoryStore } from '~/stores/memory.store'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show } from 'solid-js'
import { openMemory } from '~/components/memory/memoryShell'
import { roleDisplayName } from '~/components/memory/roleMenu'
import { createHostPopoverOpen } from '~/hooks/createHostPopoverOpen'
import { createLogger } from '~/lib/logger'
import { pluralize } from '~/lib/plural'
import { memory } from '~/stores/memory.store'
import * as styles from './ChatView.css'

const log = createLogger('agentMemoryRows')

/** "41 entries · 2 changes wait". `hasSession` is false before the first session of the agent. */
export function heldText(entries: readonly MemoryEntryView[], hasSession: boolean): string {
  const held = entries.filter(({ heldChangeId }) => heldChangeId !== '').length
  // The agent has a lost entry and gets nothing more about it, except when the entry is deleted.
  const waiting = entries.filter(({ heldChangeId, changeId, lost, deleted }) => lost
    ? deleted
    : heldChangeId !== changeId).length
  if (held === 0) {
    return waiting === 0
      ? 'No entries'
      : `Comes with the ${hasSession ? 'next' : 'first'} input`
  }
  const count = pluralize(held, 'entry', 'entries')
  return waiting === 0
    ? count
    : `${count} · ${waiting === 1 ? '1 change waits' : `${waiting} changes wait`}`
}

/** What the agent has of the shared memory. Only its machine knows it, so the row asks when the card opens. */
const MemoryRow: Component<{ store: MemoryStore, agent: AgentInfo }> = (props) => {
  const id = createUniqueId()
  let row!: HTMLDivElement
  const open = createHostPopoverOpen(() => row)
  const [text, setText] = createSignal('Loading…')
  const target = createMemo(() => ({ workerId: props.agent.workerId, agentId: props.agent.id }), undefined, {
    equals: (a, b) => a.workerId === b.workerId && a.agentId === b.agentId,
  })
  createEffect(on(target, () => setText('Loading…'), { defer: true }))
  createEffect(on([open, target, () => props.store.entries()], ([isOpen, { workerId, agentId }]) => {
    if (!isOpen)
      return
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    props.store.memoryOfAgent(workerId, agentId, abort.signal).then(
      ({ entries }) => {
        if (!abort.signal.aborted)
          setText(heldText(entries, Boolean(props.agent.agentSessionId)))
      },
      (err: unknown) => {
        if (abort.signal.aborted)
          return
        log.debug('Failed to read the memory of an agent', { agentId, err })
        setText('Its machine did not answer')
      },
    )
  }))
  return (
    <div ref={row} class={styles.infoRow} data-testid="info-row-memory">
      <span class={styles.infoLabel} id={`${id}-name`}>Memory</span>
      <button
        type="button"
        class={styles.infoValueButton}
        id={`${id}-value`}
        aria-labelledby={`${id}-name ${id}-value`}
        onClick={() => openMemory({ agent: { ...target(), title: props.agent.title } })}
      >
        {text()}
      </button>
    </div>
  )
}

/** The role of an agent, and what it has of the shared memory. */
export const AgentMemoryRows: Component<{ agent: AgentInfo }> = (props) => {
  const role = () => props.agent.roleId
    ? roleDisplayName(memory()?.roles() ?? [], props.agent.roleId)
    : undefined
  return (
    <>
      <Show when={role()}>
        {name => (
          <div class={styles.infoRow} data-testid="info-row-role">
            <span class={styles.infoLabel}>Role</span>
            <span class={styles.infoValueText}>{name()}</span>
          </div>
        )}
      </Show>
      <Show when={memory()?.settings()?.enabled && props.agent.workerId ? memory() : undefined}>
        {store => <MemoryRow store={store()} agent={props.agent} />}
      </Show>
    </>
  )
}
