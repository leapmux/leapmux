import type { Component } from 'solid-js'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import type { EntryChange } from '~/stores/memory.store'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { source } from '~/components/common/sourceLine.css'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { pluralize } from '~/lib/plural'
import { keyOfLevel, levelOfKey, levelParts } from './levelKeys'
import * as styles from './memory.css'
import { arrivesInArchive } from './memoryShell'
import { MemoryText } from './MemoryText'
import { useMemoryView } from './memoryView'
import { MoveMenu } from './MoveMenu'

const DAY_MS = 24 * 60 * 60 * 1000

/** How long a deleted entry stays: "27 days left". */
export function daysLeft(deletedAt: Date, now: Date): string {
  const days = Math.ceil((deletedAt.getTime() - now.getTime()) / DAY_MS) + MEMORY_LIMITS.recoverDays
  return days < 1
    ? 'less than a day left'
    : `${pluralize(days, 'day')} left`
}

/** The deleted entries. An entry whose workspace or role is gone needs another level. */
export const MemoryDeleted: Component<{ entries: readonly MemoryEntryView[] }> = (props) => {
  const view = useMemoryView()
  const { names, writer } = view

  const where = (entry: MemoryEntryView): string => {
    const key = keyOfLevel(entry.entry?.level)
    if (!key)
      return ''
    if (!names.isGone(key)) {
      const who = names.actorName(entry.changedBy)
      return `${names.nameOf(key)} · deleted by ${who === 'You' ? 'you' : who}`
    }
    const name = names.goneName(key)
    return `Its ${levelParts(key).kind} ${name ? `“${name}” ` : ''}is gone`
  }
  const restore = (entry: MemoryEntryView): EntryChange =>
    ({ entryId: entry.entryId, expectedChangeId: entry.changeId, change: { case: 'restoreChangeId', value: '' } })

  return (
    <ul class={styles.entries}>
      <For each={props.entries}>
        {(entry) => {
          const level = () => keyOfLevel(entry.entry?.level)
          return (
            <li ref={el => view.registerCard(entry.entryId, el)} tabIndex={-1} class={styles.card} aria-label={entry.entry?.title} data-memory-entry={entry.entryId}>
              <div class={styles.cardHead}>
                <ClippedText text={entry.entry?.title ?? ''} class={styles.cardTitle} focusWhenClipped />
                <div class={styles.cardActions}>
                  <Show
                    when={level() && (names.isGone(level()!) || arrivesInArchive(entry, level()))}
                    fallback={(
                      <Tooltip text={view.block()}>
                        <button
                          type="button"
                          class="outline small"
                          disabled={writer.busy() || Boolean(view.block())}
                          onClick={() => void writer.write([restore(entry)], { done: `Restored to ${names.nameOf(level()!)}.` })}
                        >
                          Restore
                        </button>
                      </Tooltip>
                    )}
                  >
                    <MoveMenu
                      except={level()}
                      title="Restore To"
                      buttonClass="outline small"
                      disabled={writer.busy()}
                      onMove={to => void writer.write(
                        [restore(entry), { entryId: entry.entryId, change: { case: 'moveTo', value: levelOfKey(to) } }],
                        { done: `Restored to ${names.nameOf(to)}.` },
                      )}
                    />
                  </Show>
                </div>
              </div>
              <MemoryText text={entry.entry?.text ?? ''} />
              <div class={source}>
                {[where(entry), entry.changedAt && daysLeft(timestampDate(entry.changedAt), new Date())].filter(Boolean).join(' · ')}
              </div>
            </li>
          )
        }}
      </For>
    </ul>
  )
}
