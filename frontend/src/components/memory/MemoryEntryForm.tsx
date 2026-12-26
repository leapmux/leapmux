import type { Component } from 'solid-js'
import { createSignal, createUniqueId, onMount, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { MEMORY_LIMITS } from '~/generated/contracts/memory'
import { formatErrorMessage } from '~/lib/errors'
import { generateId } from '~/lib/sync/id'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { utf8ByteLength } from '~/lib/validate'
import { isUnconfirmed } from '~/stores/memory.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './memory.css'
import { MemoryTextEditor } from './MemoryTextEditor'
import { NoticeBox } from './NoticeBox'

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
  /** Says what a missing answer means for this text. */
  'noAnswer': () => string
  /** Save the draft. It does not run for a draft without a change, which closes the form. A repeated call with the same change ID saves nothing twice. It rejects when the draft is not saved. */
  'onSave': (draft: MemoryDraft, changeId: string) => Promise<void>
  'onCancel': () => void
  /** Whether the form has a text that closing it would lose. */
  'onDirty': (dirty: boolean) => void
  'data-testid'?: string
}

/** Edit one text of the memory. It is no `<form>`, because the memory view can stand beside one. */
export const MemoryEntryForm: Component<MemoryEntryFormProps> = (props) => {
  const titleId = createUniqueId()
  const hasTitle = () => props.title !== undefined
  // oxlint-disable-next-line solid/reactivity -- The form keeps the text of the user when the entry changes.
  const [draft, setDraft] = createSignal<MemoryDraft>({ title: props.title ?? '', text: props.text })
  const [busy, setBusy] = createSignal(false)
  const [refusal, setRefusal] = createSignal<string>()
  /** The change that nobody confirmed. The fields are read-only then, because a retry sends the same text. */
  const [pending, setPending] = createSignal<string>()
  let titleField: HTMLInputElement | undefined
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
    setRefusal(undefined)
    props.onDirty(isChanged())
  }

  const save = async () => {
    if (!canSave())
      return
    if (!isChanged()) {
      props.onCancel()
      return
    }
    const changeId = pending() ?? generateId()
    setBusy(true)
    setRefusal(undefined)
    try {
      await props.onSave({ title: draft().title.trim(), text: draft().text }, changeId)
    }
    catch (err) {
      if (isUnconfirmed(err)) {
        setPending(changeId)
      }
      else {
        setPending(undefined)
        setRefusal(formatErrorMessage(err))
      }
    }
    finally {
      setBusy(false)
    }
  }

  const onKeyDown = (e: KeyboardEvent) => {
    // The editor saves with its own key, and a menu of the editor closes first.
    if (e.isComposing || e.defaultPrevented || (e.target as Element).closest('[popover]') || hasOpenMenuPopover())
      return
    if (e.key === 'Escape') {
      // The dialog closes with this key otherwise.
      e.preventDefault()
      e.stopPropagation()
      props.onCancel()
    }
    else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault()
      void save()
    }
    else if (e.key === 'Enter' && e.target === titleField) {
      e.preventDefault()
      focusText?.()
    }
  }

  onMount(() => {
    if (props.title === '')
      titleField?.focus()
    form.scrollIntoView?.({ block: 'nearest' })
  })

  return (
    <div ref={form} role="group" aria-label={props.label} class={styles.form} data-testid={props['data-testid']} onKeyDown={onKeyDown}>
      <Show when={hasTitle()}>
        <div>
          <label class={styles.label} for={titleId}>Title</label>
          <input
            ref={titleField}
            id={titleId}
            type="text"
            class={styles.field}
            value={draft().title}
            readOnly={busy() || pending() !== undefined}
            aria-invalid={titleTooLong()}
            onInput={e => edit({ title: e.currentTarget.value })}
          />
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
        onSave={() => void save()}
      />
      <Show when={refusal()}>
        {text => <NoticeBox warning>{text()}</NoticeBox>}
      </Show>
      <Show when={pending() !== undefined}>
        <NoticeBox
          warning
          actions={<button type="button" class="outline small" disabled={busy() || Boolean(props.block)} onClick={() => void save()}>Retry</button>}
        >
          {`${props.noAnswer()} Your text is still here.`}
        </NoticeBox>
      </Show>
      <div class={actionsFooter}>
        <button type="button" class="outline" disabled={busy()} onClick={() => props.onCancel()}>Cancel</button>
        <Tooltip text={props.block}>
          <button type="button" disabled={!canSave() || pending() !== undefined} onClick={() => void save()}>
            <Show when={busy()}><Spinner /></Show>
            Save
          </button>
        </Tooltip>
      </div>
    </div>
  )
}
