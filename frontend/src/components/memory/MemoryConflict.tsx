import type { Component } from 'solid-js'
import type { MemoryDraft } from './MemoryEntryForm'
import type { SaveOutcome } from './useMemorySave'
import type { CompletionTargetContext } from '~/lib/completion/types'
import { createSignal, createUniqueId, Show, useContext } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { NoticeBox } from '~/components/common/NoticeBox'
import { readOnlyText, textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { utf8ByteLength } from '~/lib/validate'
import * as styles from './memory.css'
import { resolveMemoryCompletionTarget } from './MemoryTextEditor'
import { MemoryViewContext } from './memoryView'
import { useMemorySave } from './useMemorySave'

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
  /** The thing that the user saves, such as "the entry". It stands in the text about a missing answer. */
  what: string
  /** The user decided for the other text. */
  onKeepTheirs: () => void
  /** The user leaves without a decision, with Escape. */
  onCancel: () => void
  /** Replace the present text, as `send` of `SaveSteps`. */
  onSaveMine: (draft: MemoryDraft, changeId: string) => Promise<SaveOutcome>
  /** The own text is saved, so the form closes. */
  onSaved: () => void
  /** Somebody changed the text once more, so the own one is not saved. */
  onConflict: (draft: MemoryDraft) => void
  /** Optional target context for `@`/`:`/`&` completion (falls back to MemoryViewContext). */
  completionTarget?: (() => CompletionTargetContext) | undefined
}

/** Two texts for one entry. The user can take over a part of the other one before **Save Mine**. */
export const MemoryConflict: Component<MemoryConflictProps> = (props) => {
  const view = useContext(MemoryViewContext)
  const id = createUniqueId()
  // oxlint-disable-next-line solid/reactivity -- The text of the user stays when the entry changes once more.
  const [mine, setMine] = createSignal(props.mine)
  const [bodyEl, setBodyEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
  const { busy, refusal, pending, run } = useMemorySave(() => props.what)
  const bodyCompletion = useTextareaCompletion({
    element: bodyEl,
    value: () => mine().text,
    setValue: text => setMine(prev => ({ ...prev, text })),
    config: () => (busy() || pending() !== undefined
      ? undefined
      : {
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => resolveMemoryCompletionTarget(props.completionTarget?.(), view),
          prioritizeDurableMentions: true,
          placement: 'below',
        }),
  })

  const canSave = () => !busy() && !props.block && utf8ByteLength(mine().text) <= props.maxBytes
    && (!props.hasTitle || (mine().title.trim() !== '' && mine().text.trim() !== ''))

  const problem = () => refusal() ?? (pending() && `${pending()!.text} Your text is still here.`)

  const saveMine = () => {
    if (!canSave())
      return
    const next = { title: mine().title.trim(), text: mine().text }
    void run({
      send: changeId => props.onSaveMine(next, changeId),
      saved: () => props.onSaved(),
      conflict: () => props.onConflict(next),
    })
  }

  /** Shows both titles. The own one stays while the user edits it. */
  const titlesDiffer = () => props.hasTitle && props.now !== undefined && props.now.title !== props.mine.title

  return (
    <div
      role="group"
      aria-label="Two Versions"
      class={styles.form}
      onKeyDown={(e) => {
        if (e.key !== 'Escape' || e.isComposing || e.defaultPrevented || hasOpenMenuPopover())
          return
        e.preventDefault()
        e.stopPropagation()
        if (!busy())
          props.onCancel()
      }}
    >
      <NoticeBox warning>{props.text}</NoticeBox>
      <div class={styles.sideBySide}>
        <div>
          <div class={textLabel} id={`${id}-now`}>Now</div>
          <div class={readOnlyText} role="group" aria-labelledby={`${id}-now`}>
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
          <label class={textLabel} for={`${id}-mine`}>Yours</label>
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
            ref={setBodyEl}
            id={`${id}-mine`}
            class={styles.textField}
            value={mine().text}
            readOnly={busy() || pending() !== undefined}
            onInput={e => setMine(prev => ({ ...prev, text: e.currentTarget.value }))}
          />
          <bodyCompletion.Popover />
        </div>
      </div>
      <Show when={problem()}>
        {text => (
          <NoticeBox
            warning
            actions={pending() !== undefined && (
              <button type="button" class="outline small" disabled={!canSave()} onClick={saveMine}>Retry</button>
            )}
          >
            {text()}
          </NoticeBox>
        )}
      </Show>
      <div class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onKeepTheirs()}>Keep Theirs</button>
        <Tooltip text={props.block}>
          <button type="button" disabled={!canSave() || pending() !== undefined} onClick={saveMine}>Save Mine</button>
        </Tooltip>
      </div>
    </div>
  )
}
