import type { Component } from 'solid-js'
import type { MemoryEntryView } from '~/generated/proto/leapmux/v1/memory_pb'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { formatErrorMessage } from '~/lib/errors'
import { keyOfLevel } from './levelKeys'
import * as styles from './memory.css'
import { entryBranch, writtenText } from './memoryNames'
import { MemoryPanel } from './MemoryPanel'
import { ARCHIVED_TARGET, arrivesInArchive } from './memoryShell'
import { MemoryText } from './MemoryText'
import { isoTime, useMemoryView } from './memoryView'
import { UnconfirmedNotice } from './UnconfirmedNotice'

/** The versions of an entry, the newest first. */
export const MemoryHistory: Component<{ entryId: string, onClose: () => void }> = (props) => {
  const view = useMemoryView()
  const { store, names, writer } = view
  const [versions, setVersions] = createSignal<readonly MemoryEntryView[]>()
  const [failure, setFailure] = createSignal<string>()
  const [attempt, setAttempt] = createSignal(0)
  let closed = false
  onCleanup(() => {
    closed = true
  })

  const present = createMemo(() => [...store.entries(), ...store.deleted()].find(({ entryId }) => entryId === props.entryId))
  // Another device can add a version while the history is open.
  createEffect(on([() => present()?.changeId, attempt], () => {
    let current = true
    onCleanup(() => {
      current = false
    })
    store.history(props.entryId).then(
      (next) => {
        if (current) {
          setFailure(undefined)
          setVersions(next)
        }
      },
      (err: unknown) => {
        if (current)
          setFailure(formatErrorMessage(err))
      },
    )
  }))

  const restore = ({ changeId, revision }: MemoryEntryView) => void writer.write(
    [{ entryId: props.entryId, expectedChangeId: versions()![0]!.changeId, change: { case: 'restoreChangeId', value: changeId } }],
    {
      done: `Restored version ${revision}.`,
      countReaders: true,
      after: () => {
        // The history of another entry can be open now.
        if (!closed)
          props.onClose()
      },
    },
  )

  /** Why nobody can restore a version now. */
  const blockOf = (version: MemoryEntryView) => view.block() ?? (arrivesInArchive(versions()?.[0], keyOfLevel(version.entry?.level))
    ? ARCHIVED_TARGET
    : undefined)

  const title = () => versions()?.[0]?.entry?.title ?? present()?.entry?.title ?? ''
  /** What a version changed beside its text. */
  const whereabouts = (version: MemoryEntryView, before: MemoryEntryView | undefined): string | undefined => {
    if (version.deleted)
      return 'Deleted'
    const [here, there] = [keyOfLevel(version.entry?.level), keyOfLevel(before?.entry?.level)]
    return here && there && here !== there
      ? `Moved to ${names.nameOf(here)}`
      : undefined
  }

  return (
    <MemoryPanel inline={view.inline} title={`History of “${title()}”`} class={styles.dialog} onClose={props.onClose} data-testid="memory-history">
      <section class={styles.dialogBody}>
        <UnconfirmedNotice />
        <Show when={failure()}>
          {reason => (
            <NoticeBox warning actions={<button type="button" class="outline small" onClick={() => setAttempt(n => n + 1)}>Retry</button>}>
              {`LeapMux could not load the versions. ${reason()}`}
            </NoticeBox>
          )}
        </Show>
        <Show
          when={versions()}
          fallback={(
            <Show when={!failure()}>
              <NoticeBox>
                <Spinner />
                {' '}
                Loading the versions…
              </NoticeBox>
            </Show>
          )}
        >
          {all => (
            <ul class={styles.entries}>
              <For each={all()}>
                {(version, i) => (
                  <li class={styles.card}>
                    <div class={styles.versionHead}>
                      <span class={`${styles.cardTitle} ${styles.versionName}`}>
                        {i() === 0
                          ? 'Now'
                          : `Version ${version.revision}`}
                      </span>
                      <span class={`${styles.muted} ${styles.versionSource}`}>
                        {names.sourceOf(version)}
                        <Show when={entryBranch(version)}>
                          {branch => (
                            <>
                              {' · '}
                              <Tooltip text={writtenText(version)}>
                                <span>{branch().short}</span>
                              </Tooltip>
                            </>
                          )}
                        </Show>
                      </span>
                      <Show when={whereabouts(version, all()[i() + 1])}>
                        {text => <span class="badge compact" data-variant="secondary">{text()}</span>}
                      </Show>
                      <div class={styles.versionActions}>
                        <RelativeTime class={`${styles.versionAge} ${styles.muted}`} timestamp={isoTime(version.changedAt)} />
                        <Show when={i() > 0 && !version.deleted}>
                          <Tooltip text={blockOf(version)}>
                            <button
                              type="button"
                              class="outline small"
                              disabled={writer.busy() || Boolean(blockOf(version))}
                              onClick={() => restore(version)}
                            >
                              Restore
                            </button>
                          </Tooltip>
                        </Show>
                      </div>
                    </div>
                    <Show when={version.entry?.title !== all()[0]?.entry?.title}>
                      <div>{version.entry?.title}</div>
                    </Show>
                    <MemoryText text={version.entry?.text ?? ''} />
                  </li>
                )}
              </For>
            </ul>
          )}
        </Show>
        <p class={styles.muted}>{`LeapMux keeps each version for ${MEMORY_LIMITS.recoverDays} days.`}</p>
      </section>
      <Show when={view.inline}>
        <button type="button" class="outline small" onClick={() => props.onClose()}>Close</button>
      </Show>
    </MemoryPanel>
  )
}
