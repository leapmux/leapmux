import type { Component } from 'solid-js'
import type { SaveOutcome } from './useMemorySave'
import type { CompletionTargetContext } from '~/lib/completion/types'
import { createSignal, createUniqueId, onMount, Show, useContext } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { textLabel } from '~/components/common/textParts.css'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { useTextareaCompletion } from '~/lib/completion/useTextareaCompletion'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { utf8ByteLength } from '~/lib/validate'
import { errorText } from '~/styles/shared.css'
import * as styles from './memory.css'
import { MemoryTextEditor, resolveMemoryCompletionTarget } from './MemoryTextEditor'
import { MemoryViewContext } from './memoryView'
import { useMemorySave } from './useMemorySave'

export interface MemoryDraft {
  title: string
  text: string
}

export interface MemoryEntryFormProps {
  /** The accessible name of the form, such as "New Entry". */
  'label': string
  /** Undefined for instructions, which have no title. */
  'title': string | undefined
  'text': string
  'maxBytes': number
  /** Why nobody can save now. The user can still write. */
  'block': string | undefined
  /** The thing that the user saves, such as "the entry". It stands in the text about a missing answer. */
  'what': string
  /** Save the draft, as `send` of `SaveSteps`. It does not run for a draft without a change, which closes the form. */
  'onSave': (draft: MemoryDraft, changeId: string) => Promise<SaveOutcome>
  /** The draft is saved, so the form closes. */
  'onSaved': () => void
  /** Somebody changed the text meanwhile, so the draft is not saved. */
  'onConflict'?: (draft: MemoryDraft) => void
  'onCancel': () => void
  /** Whether the form has a text that closing it would lose. */
  'onDirty': (dirty: boolean) => void
  /** Optional target context for `@`/`:`/`&` completion. */
  'completionTarget'?: (() => CompletionTargetContext) | undefined
  'data-testid'?: string
}

/** Edit one text of the memory. It is no `<form>`, because the memory view can stand beside one. */
export const MemoryEntryForm: Component<MemoryEntryFormProps> = (props) => {
  const view = useContext(MemoryViewContext)
  const titleId = createUniqueId()
  const hasTitle = () => props.title !== undefined
  // oxlint-disable-next-line solid/reactivity -- The form keeps the text of the user when the entry changes.
  const [draft, setDraft] = createSignal<MemoryDraft>({ title: props.title ?? '', text: props.text })
  const { busy, refusal, pending, run, forget } = useMemorySave(() => props.what)
  let titleField: HTMLInputElement | undefined
  const [titleFieldEl, setTitleFieldEl] = createSignal<HTMLInputElement | undefined>(undefined)
  let focusText: (() => void) | undefined
  let form!: HTMLDivElement

  const textBytes = () => utf8ByteLength(draft().text)
  const titleTooLong = () => utf8ByteLength(draft().title.trim()) > MEMORY_LIMITS.entryTitleMaxBytes
  // Instructions without a text go away, and an entry needs both of its parts.
  const isComplete = () => !hasTitle() || (draft().title.trim() !== '' && draft().text.trim() !== '')
  const canSave = () => !busy() && !props.block && isComplete() && !titleTooLong() && textBytes() <= props.maxBytes

  // oxlint-disable-next-line solid/reactivity -- What the user saw at the start, also when the entry changes.
  const start = draft()
  const isChanged = () => draft().title !== start.title || draft().text !== start.text
  const edit = (patch: Partial<MemoryDraft>) => {
    setDraft({ ...draft(), ...patch })
    forget()
    props.onDirty(isChanged())
  }

  const save = () => {
    if (!canSave())
      return
    if (!isChanged()) {
      props.onCancel()
      return
    }
    const next = { title: draft().title.trim(), text: draft().text }
    void run({
      send: changeId => props.onSave(next, changeId),
      saved: () => props.onSaved(),
      conflict: () => props.onConflict?.(next),
    })
  }

  const onKeyDown = (e: KeyboardEvent) => {
    // The editor saves with its own key, and a menu of the editor closes first.
    if (e.isComposing || e.defaultPrevented || (e.target as Element).closest('[popover]') || hasOpenMenuPopover())
      return
    if (e.key === 'Escape') {
      // The dialog closes with this key otherwise.
      e.preventDefault()
      e.stopPropagation()
      if (!busy())
        props.onCancel()
    }
    else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault()
      save()
    }
    else if (e.key === 'Enter' && e.target === titleField) {
      e.preventDefault()
      focusText?.()
    }
  }

  const titleCompletion = useTextareaCompletion({
    element: titleFieldEl,
    value: () => draft().title,
    setValue: title => edit({ title }),
    config: () => (hasTitle() && !busy() && pending() === undefined
      ? {
          triggers: ['emoji', 'character'],
          getTarget: () => resolveMemoryCompletionTarget(props.completionTarget?.(), view),
          placement: 'below',
        }
      : undefined),
  })

  onMount(() => {
    if (props.title === '')
      titleField?.focus()
    form.scrollIntoView?.({ block: 'nearest' })
  })

  return (
    <div ref={form} role="group" aria-label={props.label} class={styles.form} data-testid={props['data-testid']} onKeyDown={onKeyDown}>
      <Show when={hasTitle()}>
        <div>
          <label class={textLabel} for={titleId}>Title</label>
          <input
            ref={(el) => {
              titleField = el
              setTitleFieldEl(el)
            }}
            id={titleId}
            type="text"
            class={styles.field}
            value={draft().title}
            readOnly={busy() || pending() !== undefined}
            aria-invalid={titleTooLong()}
            onInput={e => edit({ title: e.currentTarget.value })}
          />
          <titleCompletion.Popover />
          <Show when={titleTooLong()}>
            <div role="alert" class={errorText}>{`The title is longer than ${MEMORY_LIMITS.entryTitleMaxBytes} bytes.`}</div>
          </Show>
        </div>
      </Show>
      <MemoryTextEditor
        label="Text"
        initialText={start.text}
        maxBytes={props.maxBytes}
        readOnly={busy() || pending() !== undefined}
        autoFocus={props.title !== ''}
        focusRef={(focus) => { focusText = focus }}
        onChange={text => edit({ text })}
        onSave={save}
        {...(props.completionTarget !== undefined ? { completionTarget: props.completionTarget } : {})}
      />
      <Show when={refusal()}>
        {text => <NoticeBox warning>{text()}</NoticeBox>}
      </Show>
      <Show when={pending()}>
        {missing => (
          <NoticeBox
            warning
            actions={<button type="button" class="outline small" disabled={busy() || Boolean(props.block)} onClick={save}>Retry</button>}
          >
            {`${missing().text} Your text is still here.`}
          </NoticeBox>
        )}
      </Show>
      <div class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onCancel()}>Cancel</button>
        <Tooltip text={props.block}>
          <button type="button" disabled={!canSave() || pending() !== undefined} onClick={save}>
            <Show when={busy()}><Spinner /></Show>
            Save
          </button>
        </Tooltip>
      </div>
    </div>
  )
}
