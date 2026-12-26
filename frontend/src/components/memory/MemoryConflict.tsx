import type { Component } from 'solid-js'
import type { MemoryDraft } from './MemoryEntryForm'
import { createSignal, createUniqueId, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Tooltip } from '~/components/common/Tooltip'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { utf8ByteLength } from '~/lib/validate'
import { isUnconfirmed } from '~/stores/memory.store'
import * as styles from './memory.css'
import { NoticeBox } from './NoticeBox'

export interface MemoryConflictProps {
  /** What happened, such as "Codex changed this entry while you edited it." */
  text: string
  /** What the memory has now. Undefined after a deletion. */
  now: MemoryDraft | undefined
  /** What the user wrote. */
  mine: MemoryDraft
  hasTitle: boolean
  maxBytes: number
  block: string | undefined
  noAnswer: () => string
  onKeepTheirs: () => void
  /** Replace the present text. It rejects when nothing is saved. */
  onSaveMine: (draft: MemoryDraft, changeId: string) => Promise<void>
}

/** Two texts for one entry. The user can take over a part of the other one before **Save Mine**. */
export const MemoryConflict: Component<MemoryConflictProps> = (props) => {
  const id = createUniqueId()
  // oxlint-disable-next-line solid/reactivity -- The text of the user stays when the entry changes once more.
  const [mine, setMine] = createSignal(props.mine)
  const [busy, setBusy] = createSignal(false)
  const [problem, setProblem] = createSignal<string>()
  const [pending, setPending] = createSignal<string>()

  const canSave = () => !busy() && !props.block && utf8ByteLength(mine().text) <= props.maxBytes
    && (!props.hasTitle || (mine().title.trim() !== '' && mine().text.trim() !== ''))

  const saveMine = async () => {
    if (!canSave())
      return
    const changeId = pending() ?? generateId()
    setBusy(true)
    setProblem(undefined)
    try {
      await props.onSaveMine({ title: mine().title.trim(), text: mine().text }, changeId)
    }
    catch (err) {
      const missing = isUnconfirmed(err)
      setPending(missing ? changeId : undefined)
      setProblem(missing ? `${props.noAnswer()} Your text is still here.` : formatErrorMessage(err))
    }
    finally {
      setBusy(false)
    }
  }

  /** Shows both titles. The own one stays while the user edits it. */
  const titlesDiffer = () => props.hasTitle && props.now !== undefined && props.now.title !== props.mine.title

  return (
    <div
      role="group"
      aria-label="Two Versions"
      class={styles.form}
      onKeyDown={(e) => {
        if (e.key !== 'Escape' || e.isComposing)
          return
        e.preventDefault()
        e.stopPropagation()
        props.onKeepTheirs()
      }}
    >
      <NoticeBox warning>{props.text}</NoticeBox>
      <div class={styles.sideBySide}>
        <div>
          <div class={styles.label} id={`${id}-now`}>Now</div>
          <div class={styles.otherText} role="group" aria-labelledby={`${id}-now`}>
            <Show when={props.now} fallback="Deleted">
              {now => (
                <>
                  <Show when={titlesDiffer()}>
                    <div class={styles.cardTitle}>{now().title}</div>
                  </Show>
                  {now().text}
                </>
              )}
            </Show>
          </div>
        </div>
        <div>
          <label class={styles.label} for={`${id}-mine`}>Yours</label>
          <Show when={titlesDiffer()}>
            <input
              type="text"
              class={styles.field}
              aria-label="Your title"
              value={mine().title}
              readOnly={busy() || pending() !== undefined}
              onInput={e => setMine(prev => ({ ...prev, title: e.currentTarget.value }))}
            />
          </Show>
          <textarea
            id={`${id}-mine`}
            class={styles.textField}
            value={mine().text}
            readOnly={busy() || pending() !== undefined}
            onInput={e => setMine(prev => ({ ...prev, text: e.currentTarget.value }))}
          />
        </div>
      </div>
      <Show when={problem()}>
        {text => (
          <NoticeBox
            warning
            actions={pending() !== undefined && (
              <button type="button" class="outline small" disabled={!canSave()} onClick={() => void saveMine()}>Retry</button>
            )}
          >
            {text()}
          </NoticeBox>
        )}
      </Show>
      <div class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onKeepTheirs()}>Keep Theirs</button>
        <Tooltip text={props.block}>
          <button type="button" disabled={!canSave() || pending() !== undefined} onClick={() => void saveMine()}>Save Mine</button>
        </Tooltip>
      </div>
    </div>
  )
}
