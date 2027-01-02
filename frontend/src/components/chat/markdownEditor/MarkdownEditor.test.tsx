import type { EditorFocusRequest, MarkdownEditorAttachments } from './MarkdownEditor'
import type { PickerMode } from '~/lib/shortcuts/commands'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { batch, createSignal, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { isTauriApp, readClipboardImage } from '~/api/platformBridge'
import { MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { MentionActivationProvider } from '~/components/chat/markdownMentionChips'
import { showWarnToast } from '~/components/common/Toast'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { accountStorageKey, flushStorageWrites, localStorageLoad, localStorageStore, onAsyncKeyInvalidated, PREFIX_COMPOSER_SCHEDULE_DRAFT, PREFIX_EDITOR_DRAFT, setStorageAccountForTests } from '~/lib/browserStorage'
import { loadCharacterDataset, loadEmojiDataset } from '~/lib/completion/unicodeLoader'
import * as documentMarkdown from '~/lib/editor/documentMarkdown'
import { clearDraft, invalidateDraftCache, loadDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { deferred, flush } from '~/test-support/async'
import { pasteEvent } from '~/test-support/pasteEvent'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import { createDraftSwapper } from './draftManagement'
import { MarkdownEditor } from './MarkdownEditor'

// A HOLD-OPEN SEAM for one draft read.
//
// The swap race this file pins needs a read that is still in flight when the
// next key arrives, and fake-indexeddb answers inside a macrotask -- fast enough
// that every unaided attempt to interleave the two lands after the swap already
// applied. Only `loadDraft` is held open, and only for the key the case names;
// `saveDraft` fails for one key on demand (see `failingSaveKey`). Everything else
// is the real module, so the assertions still read real rows.
let gatedKey: string | null = null
let gateResolvers: Array<() => void> = []
let gateStarted = false
let gateCompleted = false

// A WRITE SEAM for one draft key. `saveDraft` throws for the key that the case
// names, as storage does when a key is not registered. Every other key writes for real.
let failingSaveKey: string | null = null

vi.mock('~/components/common/Toast', async (importActual) => {
  const actual = await importActual<typeof import('~/components/common/Toast')>()
  return {
    ...actual,
    showWarnToast: vi.fn(),
  }
})

vi.mock('~/api/platformBridge', async (importActual) => {
  const actual = await importActual<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    isTauriApp: vi.fn(() => false),
    readClipboardImage: vi.fn(async () => null),
  }
})

vi.mock('~/lib/editor/draftPersistence', async (importActual) => {
  const actual = await importActual<typeof import('~/lib/editor/draftPersistence')>()
  return {
    ...actual,
    loadDraft: async (agentId: string) => {
      const held = agentId === gatedKey
      if (held) {
        gateStarted = true
        // One resolver per call: a second reader of the same key must not
        // orphan the first one's promise.
        await new Promise<void>((resolve) => {
          gateResolvers.push(resolve)
        })
      }
      const draft = await actual.loadDraft(agentId)
      if (held)
        gateCompleted = true
      return draft
    },
    saveDraft: (...args: Parameters<typeof actual.saveDraft>) => {
      if (args[0] === failingSaveKey)
        throw new Error('the storage rejected the draft')
      return actual.saveDraft(...args)
    },
  }
})

function gateDraftRead(key: string): void {
  invalidateDraftCache(key)
  gatedKey = key
  gateStarted = false
  gateCompleted = false
  gateResolvers = []
}

function gatedReadStarted(): boolean {
  return gateStarted
}

function releaseGatedDraft(): void {
  gatedKey = null
  for (const resolve of gateResolvers)
    resolve()
  gateResolvers = []
}

/**
 * Yield to the real task queue until `done` holds.
 *
 * A swap reads storage through fake-indexeddb, which needs a few real tasks.
 * `vi.waitFor` cannot be used here because it advances the fake clock that these cases control explicitly.
 */
async function settleUntil(done: () => boolean): Promise<void> {
  for (let turn = 0; turn < 1000 && !done(); turn++)
    await new Promise<void>(resolve => setImmediate(resolve))
  expect(done()).toBe(true)
}

// A draft is on the ASYNCHRONOUS storage tier, which has no in-memory mirror, so
// a round trip here needs a database to round-trip through. Without one the
// write never leaves the write-behind queue and `loadDraft` answers from that
// queue -- so a case would pass while covering no persistence at all.
useTestStorage()

const DRAFT_KEY = 'markdown-editor-send'

afterEach(() => {
  clearDraft(DRAFT_KEY)
  vi.restoreAllMocks()
})

/**
 * `handleSend` awaits the send, and every call site discards the promise that
 * it answers with -- a ProseMirror key handler and two buttons cannot await it.
 * A throw after the await would therefore leave the browser with an unhandled
 * rejection instead of a message.
 */
describe('MarkdownEditor send', () => {
  it.each(['chat', 'launcher'] as const)('inserts an emoji and a Unicode character at the selection and caret in the %s editor', async (surface) => {
    // The picker loads its data at the first use. That can take longer than `findByRole` waits on a busy machine.
    await Promise.all([loadEmojiDataset(), loadCharacterDataset()])
    let open!: (mode: PickerMode) => void
    const [disabled, setDisabled] = createSignal(false)
    const ready = deferred<void>()
    const { container, queryByTestId, findByRole, getByRole, queryByRole } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface={surface}
          initialMarkdown="AxxB"
          onSend={() => {}}
          completion={{ triggers: ['skill'], getTarget: () => ({ supportsCharacterPicker: true }) }}
          disabled={disabled()}
          imperative={{ characterPickerRef: fn => open = fn, onReady: () => ready.resolve() }}
        />
      </PreferencesProvider>
    ))
    await ready.promise
    const editor = container.querySelector<HTMLElement>('.ProseMirror')!
    editor.focus()
    const text = editor.querySelector('p')!.firstChild!
    const range = document.createRange()
    range.setStart(text, 1)
    range.setEnd(text, 3)
    window.getSelection()?.removeAllRanges()
    window.getSelection()?.addRange(range)
    document.dispatchEvent(new Event('selectionchange'))
    expect(queryByTestId('emoji-picker-trigger')).toBeNull()
    open('emoji')
    fireEvent.input(getByRole('combobox', { name: 'Search emoji' }), { target: { value: 'rocket' } })
    fireEvent.click(await findByRole('gridcell', { name: 'rocket' }))
    expect(editor.textContent).toBe('A🚀B')
    expect(editor).toHaveFocus()
    open('unicode')
    fireEvent.click(await findByRole('gridcell', { name: 'MIDDLE DOT' }))
    expect(editor.textContent).toBe('A🚀·B')
    expect(editor).toHaveFocus()
    open('emoji')
    fireEvent.click(getByRole('tab', { name: 'Unicode' }))
    expect(getByRole('combobox')).toHaveAccessibleName('Search Unicode characters')
    open('emoji')
    expect(getByRole('combobox')).toHaveAccessibleName('Search emoji')
    setDisabled(true)
    expect(queryByRole('dialog')).toBeNull()
    open('unicode')
    expect(queryByRole('dialog')).toBeNull()
  })

  it('retains a hidden input draft and prevents focus and submission until the input returns', async () => {
    const [hidden, setHidden] = createSignal(true)
    const onSend = vi.fn()
    let send: (() => void | Promise<void>) | undefined
    let focus: (() => void) | undefined
    let insert: ((text: string) => void) | undefined
    saveDraft(DRAFT_KEY, 'saved message', -1)
    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          hideInput={hidden()}
          onSend={onSend}
          imperative={{
            sendRef: fn => send = fn,
            focusRef: fn => focus = fn,
            insertRef: fn => insert = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    const input = getByTestId('composer-editor')
    const document = input.querySelector('.ProseMirror') as HTMLElement
    await waitFor(() => expect(document).toHaveTextContent('saved message'))
    const focusInput = vi.spyOn(document, 'focus')
    expect(input).toHaveAttribute('hidden')
    focus?.()
    insert?.('hidden insertion')
    await send?.()
    expect(focusInput).not.toHaveBeenCalled()
    expect(onSend).not.toHaveBeenCalled()
    expect((await loadDraft(DRAFT_KEY)).content).toBe('saved message')
    setHidden(false)
    expect(input).not.toHaveAttribute('hidden')
    await send?.()
    // The imperative send is the Send button, which sends the primary chord.
    expect(onSend).toHaveBeenCalledWith('saved message', 'primary')
  })

  it.each([
    'accepted',
    'refused',
    'edited',
    'rejected',
  ])('reports a submitted draft clear only after replacing the document for %s input', async (result) => {
    const request = deferred<boolean>()
    const cleared = vi.fn(() => document.querySelector('.ProseMirror')?.textContent)
    const after = vi.fn()
    let send: (() => void | Promise<void>) | undefined
    let insert: ((text: string) => void) | undefined
    saveDraft(DRAFT_KEY, 'first line\n\nlast line', -1)
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={() => request.promise}
          onLayoutChange={cleared}
          onAfterSend={after}
          imperative={{
            sendRef: fn => send = fn,
            insertRef: fn => insert = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(document.querySelector('.ProseMirror')).toHaveTextContent('last line'))
    cleared.mockClear()
    const sending = send?.()
    expect(cleared).not.toHaveBeenCalled()
    if (result === 'edited')
      insert?.('new text')
    if (result === 'rejected')
      request.reject(new Error('Send failed'))
    else
      request.resolve(result !== 'refused')
    await sending
    expect(after).toHaveBeenCalledTimes(result === 'accepted' || result === 'edited'
      ? 1
      : 0)
    if (result === 'accepted') {
      expect(cleared).toHaveBeenCalledOnce()
      expect(cleared).toHaveReturnedWith('')
      expect(cleared).toHaveBeenCalledBefore(after)
    }
    else {
      expect(cleared).not.toHaveBeenCalled()
      expect(document.querySelector('.ProseMirror')).toHaveTextContent(result === 'edited'
        ? 'new text'
        : 'last line')
    }
  })

  it('finishes the accepted send when observing the cleared draft fails', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const failure = new Error('Observation failed')
    const after = vi.fn()
    let send: (() => void | Promise<void>) | undefined
    saveDraft(DRAFT_KEY, 'first message', -1)
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={() => {}}
          onLayoutChange={() => { throw failure }}
          onAfterSend={after}
          imperative={{
            sendRef: fn => send = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(document.querySelector('.ProseMirror')).toHaveTextContent('first message'))
    await send?.()
    expect(after).toHaveBeenCalledOnce()
    expect((await loadDraft(DRAFT_KEY)).content).toBe('')
    expect(warn).toHaveBeenCalledWith('[MarkdownEditor]', expect.any(String), failure)
  })

  it('reports a failure of the post-send reset rather than rejecting', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const resetFailure = new Error('reset failed')
    let send: (() => void | Promise<void>) | undefined
    saveDraft(DRAFT_KEY, 'hello worker', -1)
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={() => {}}
          onAfterSend={() => { throw resetFailure }}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(document.querySelector('.ProseMirror')).toHaveTextContent('hello worker'))

    await expect(send?.()).resolves.toBeUndefined()

    // The steps before the throw still ran, so the composer is empty.
    expect((await loadDraft(DRAFT_KEY)).content).toBe('')
    expect(warn).toHaveBeenCalledWith('[MarkdownEditor]', 'Failed to reset the composer after a send:', resetFailure)
  })

  it('notifies onLayoutChange after draft swap and programmatic content replacement', async () => {
    const [draftKey, setDraftKey] = createSignal('chat:a1')
    const events: string[] = []
    let setContent: ((text: string) => boolean) | undefined
    saveDraft('chat:a1', 'line 1\n\nline 2\n\nline 3', -1)
    saveDraft('control:a1:q1-q-0', 'custom answer', -1)

    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={draftKey()}
          onSend={() => {}}
          onLayoutChange={() => {
            events.push(`layout:${document.querySelector('.ProseMirror')?.textContent ?? ''}`)
          }}
          onDraftKeyChanged={(key) => {
            events.push(`key:${key ?? ''}`)
          }}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    await waitFor(() => expect(document.querySelector('.ProseMirror')).toHaveTextContent('line 3'))
    expect(events).toEqual([])

    // Swapping draft keys (e.g. opening/closing a control question) notifies onLayoutChange
    // after replaceAll writes the new DOM and before onDraftKeyChanged runs.
    setDraftKey('control:a1:q1-q-0')
    await waitFor(() => expect(events).toEqual([
      'layout:custom answer',
      'key:control:a1:q1-q-0',
    ]))

    // Programmatic replacement (e.g. switching multi-question pages) also notifies.
    events.length = 0
    expect(setContent?.('page two text')).toBe(true)
    expect(events).toEqual(['layout:page two text'])
  })

  it('swallows a throwing onLayoutChange during draft swap without breaking the editor', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const failure = new Error('layout observer boom')
    const [draftKey, setDraftKey] = createSignal('chat:a1')
    const onDraftKeyChanged = vi.fn()
    const onReady = vi.fn()
    saveDraft('chat:a1', 'first', -1)
    saveDraft('control:a1:q1-q-0', 'second', -1)

    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={draftKey()}
          onSend={() => {}}
          onLayoutChange={() => { throw failure }}
          onDraftKeyChanged={onDraftKeyChanged}
          imperative={{ onReady }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(onReady).toHaveBeenCalledOnce())
    await waitFor(() => expect(document.querySelector('.ProseMirror')).toHaveTextContent('first'))

    setDraftKey('control:a1:q1-q-0')
    await waitFor(() => expect(onDraftKeyChanged).toHaveBeenCalledWith('control:a1:q1-q-0'))
    expect(document.querySelector('.ProseMirror')).toHaveTextContent('second')
    expect(warn).toHaveBeenCalledWith('[MarkdownEditor]', 'Failed to observe the editor layout change', failure)
  })

  it('notifies onLayoutChange after accepted send clears the draft and swallows a throw', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const failure = new Error('send layout observer boom')
    let send: (() => void | Promise<void>) | undefined
    let seenTextOnLayoutChange: string | null = null
    saveDraft(DRAFT_KEY, 'multiline\n\nsend', -1)

    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={() => {}}
          onLayoutChange={() => {
            seenTextOnLayoutChange = document.querySelector('.ProseMirror')?.textContent ?? null
            throw failure
          }}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(document.querySelector('.ProseMirror')).toHaveTextContent('send'))

    await expect(send?.()).resolves.toBeUndefined()
    expect(seenTextOnLayoutChange).toBe('')
    expect(warn).toHaveBeenCalledWith('[MarkdownEditor]', 'Failed to observe the editor layout change', failure)
  })

  // The send resolves after an await, and only the user can move the caret
  // while that request runs. A send that takes the caret back raises the
  // on-screen keyboard over the transcript the reader just uncovered.
  it('leaves the caret where the user moved it during an async send', async () => {
    let send: (() => void | Promise<void>) | undefined
    saveDraft(DRAFT_KEY, 'hello worker', -1)
    const outside = document.createElement('button')
    document.body.append(outside)
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={() => Promise.resolve().then(() => { outside.focus() })}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    const view = document.querySelector('.ProseMirror') as HTMLElement
    await waitFor(() => expect(view).toHaveTextContent('hello worker'))
    const refocus = vi.spyOn(view, 'focus')
    view.focus()
    refocus.mockClear()

    await send?.()

    expect(refocus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(outside)
    outside.remove()
  })
})

// The composer takes the keyboard when it finishes building. That moment sits
// behind an AWAITED draft read, so it can land while something else already
// owns the keyboard -- the tab-rename input in the strip above is the case that
// pushed this in. `suppressAutoFocus` is how the shell says so.
//
// `imperative.onReady` fires AFTER `applyEditorState`, so it is the signal that
// makes the negative case a real assertion rather than a race the test happens
// to win: at that point an unsuppressed editor already holds the keyboard, and
// the first case proves it.
describe('MarkdownEditor autofocus', () => {
  const FOCUS_KEY = 'markdown-editor-focus'

  afterEach(() => {
    clearDraft(FOCUS_KEY)
    releaseGatedDraft()
  })

  /** Render the composer with the keyboard already elsewhere. */
  function renderWithFocusElsewhere(suppressAutoFocus?: () => boolean) {
    const elsewhere = document.createElement('input')
    document.body.append(elsewhere)
    elsewhere.focus()
    let ready = false
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={FOCUS_KEY}
          onSend={() => {}}
          {...(suppressAutoFocus === undefined
            ? {}
            : { suppressAutoFocus })}
          imperative={{
            onReady: () => { ready = true },
          }}
        />
      </PreferencesProvider>
    ))
    return {
      elsewhere,
      ready: () => ready,
    }
  }

  it('takes the keyboard once the editor is built', async () => {
    const { elsewhere, ready } = renderWithFocusElsewhere()
    await waitFor(() => expect(ready()).toBe(true))

    expect(document.activeElement).toBe(document.querySelector('.ProseMirror'))
    elsewhere.remove()
  })

  it.each([true, false])('checks whether another control took focus while the initial draft loaded (%s)', async (restored) => {
    gateDraftRead(FOCUS_KEY)
    const { elsewhere, ready } = renderWithFocusElsewhere()
    const { getByRole } = render(() => <button type="button">Worker menu</button>)
    const trigger = getByRole('button', { name: 'Worker menu' })
    await settleUntil(gatedReadStarted)
    elsewhere.remove()
    if (restored)
      trigger.focus()
    releaseGatedDraft()
    await waitFor(() => expect(ready()).toBe(true))

    const editor = document.querySelector('.ProseMirror')
    expect(restored ? trigger : editor).toHaveFocus()
    expect(editor).toHaveAttribute('contenteditable', 'true')
  })

  it('keeps focus on Cancel when a draftless goal editor finishes building', async () => {
    let ready = false
    const { getByRole, container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          imperative={{
            onReady: () => { ready = true },
          }}
        />
        <button type="button">Cancel</button>
      </PreferencesProvider>
    ))
    const cancel = getByRole('button', { name: 'Cancel' })
    expect(ready).toBe(false)
    cancel.focus()
    await waitFor(() => expect(ready).toBe(true))
    expect(cancel).toHaveFocus()
    expect(container.querySelector('.ProseMirror')).toHaveAttribute('contenteditable', 'true')
  })

  it('leaves the keyboard alone while the shell suppresses the autofocus', async () => {
    const { elsewhere, ready } = renderWithFocusElsewhere(() => true)
    await waitFor(() => expect(ready()).toBe(true))

    expect(document.activeElement).toBe(elsewhere)
    // Only the FOCUS is in question. The editor is still made editable, so a
    // composer the user then clicks into types normally.
    expect(document.querySelector('.ProseMirror')?.getAttribute('contenteditable')).toBe('true')
    elsewhere.remove()
  })
})

// The draft read is ASYNCHRONOUS, so between a key change and the replace it
// answers there is a window in which the editor still holds the OUTGOING key's
// prose. `prevDraftKey` names the key whose document is on screen, so it may
// only move when a replace actually lands -- and the save that every swap runs
// first reads it.
describe('MarkdownEditor draft key swaps', () => {
  const KEY_A = 'swap-key-a'
  const KEY_B = 'swap-key-b'
  const KEY_C = 'swap-key-c'

  afterEach(() => {
    clearDraft(KEY_A)
    clearDraft(KEY_B)
    clearDraft(KEY_C)
    releaseGatedDraft()
  })

  it.each([true, false])('applies an imperative focus request to the ready draft only while it remains current (%s)', async (stillCurrent) => {
    const [key, setKey] = createSignal(KEY_A)
    let focus: EditorFocusRequest | undefined
    let isCurrent = true
    const { container, getByRole } = render(() => (
      <PreferencesProvider>
        <button type="button">Launch agent</button>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{
            focusRef: fn => focus = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(focus).toBeTypeOf('function'))
    const button = getByRole('button', { name: 'Launch agent' })
    button.focus()
    gateDraftRead(KEY_B)
    setKey(KEY_B)
    await settleUntil(gatedReadStarted)
    focus?.(() => isCurrent)
    isCurrent = stillCurrent
    expect(button).toHaveFocus()
    releaseGatedDraft()
    const editor = container.querySelector('.ProseMirror')
    await waitFor(() => expect(editor).toHaveAttribute('contenteditable', 'true'))
    if (stillCurrent)
      expect(editor).toHaveFocus()
    else
      expect(button).toHaveFocus()
  })

  it('does not report outgoing text to the host while the incoming draft waits', async () => {
    saveDraft(KEY_A, 'the outgoing prompt', -1)
    await flushStorageWrites()
    const [key, setKey] = createSignal(KEY_A)
    const report = vi.fn()
    let insert: ((text: string) => void) | undefined
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          onMarkdownChange={report}
          imperative={{
            insertRef: fn => insert = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(insert).toBeTypeOf('function'))
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })
    try {
      insert?.(' still outgoing')
      gateDraftRead(KEY_B)
      setKey(KEY_B)
      await settleUntil(gatedReadStarted)
      report.mockClear()
      await vi.advanceTimersByTimeAsync(200)
      expect(container.querySelector('.ProseMirror')).toHaveTextContent('the outgoing prompt still outgoing')
      expect(report).not.toHaveBeenCalled()
      releaseGatedDraft()
      await settleUntil(() => container.querySelector('.ProseMirror')?.textContent === '')
      expect(report).toHaveBeenLastCalledWith('')
    }
    finally {
      releaseGatedDraft()
      vi.useRealTimers()
    }
  })

  it('keeps the current draft editable when the host states the same draft key again', async () => {
    saveDraft(KEY_A, 'the A document', -1)
    await flushStorageWrites()
    const [revision, setRevision] = createSignal(0)
    let send: (() => void | Promise<void>) | undefined
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={revision() >= 0 ? KEY_A : undefined}
          onSend={() => {}}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    gateDraftRead(KEY_A)
    setRevision(1)
    await flush()
    expect(gatedReadStarted()).toBe(false)
    expect(container.querySelector('.ProseMirror')).toHaveAttribute('contenteditable', 'true')
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('the A document')
  })

  it('prevents editing and sending until the incoming draft loads', async () => {
    saveDraft(KEY_A, 'the A document', -1)
    saveDraft(KEY_B, 'the B document', -1)
    await flushStorageWrites()
    const [key, setKey] = createSignal(KEY_A)
    const onSend = vi.fn()
    const ready = vi.fn<(key: string | null) => void>()
    let send: (() => void | Promise<void>) | undefined
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={onSend}
          onDocumentDraftReady={ready}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    const view = () => container.querySelector('.ProseMirror')
    await waitFor(() => expect(send).toBeTypeOf('function'))
    gateDraftRead(KEY_B)
    setKey(KEY_B)
    await waitFor(() => expect(gatedReadStarted()).toBe(true))
    expect(ready).toHaveBeenLastCalledWith(null)
    await waitFor(() => expect(view()).toHaveAttribute('contenteditable', 'false'))
    await send?.()
    expect(onSend).not.toHaveBeenCalled()
    releaseGatedDraft()
    await waitFor(() => expect(view()).toHaveTextContent('the B document'))
    await waitFor(() => expect(view()).toHaveAttribute('contenteditable', 'true'))
    expect(ready).toHaveBeenLastCalledWith(KEY_B)
    await send?.()
    expect(onSend).toHaveBeenCalledWith('the B document', 'primary')
  })

  it('cancels an incoming read when the user returns to the displayed draft', async () => {
    saveDraft(KEY_A, 'the A document', -1)
    saveDraft(KEY_B, 'the B document', -1)
    await flushStorageWrites()
    const [key, setKey] = createSignal(KEY_A)
    let send: (() => void | Promise<void>) | undefined
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    const view = () => container.querySelector('.ProseMirror')
    await waitFor(() => expect(send).toBeTypeOf('function'))
    gateDraftRead(KEY_B)
    setKey(KEY_B)
    await waitFor(() => expect(gatedReadStarted()).toBe(true))
    setKey(KEY_A)
    releaseGatedDraft()
    await waitFor(() => expect(gateCompleted).toBe(true))
    await flush()
    await waitFor(() => expect(view()).toHaveTextContent('the A document'))
    await flushStorageWrites()
    expect((await loadDraft(KEY_A)).content).toBe('the A document')
    expect((await loadDraft(KEY_B)).content).toBe('the B document')
  })

  it('does not save the outgoing document under a key whose read never landed', async () => {
    saveDraft(KEY_A, 'the A document', -1)
    saveDraft(KEY_B, 'the B document', -1)
    await flushStorageWrites()

    // B's read is HELD OPEN. fake-indexeddb answers within a macrotask, so
    // without a gate the swap always completes and the window this case is about
    // never opens.
    gateDraftRead(KEY_B)

    const [key, setKey] = createSignal(KEY_A)
    let send: (() => void | Promise<void>) | undefined
    // Scoped to THIS render's container: the cases above leave their own
    // `.ProseMirror` in the document, and a bare `querySelector` finds the first.
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    const view = () => container.querySelector('.ProseMirror')
    // `sendRef` is handed over at the END of `onMount`, so this is what says the
    // mount is finished. Waiting only for the text would start the race while
    // `onMount` is still deciding the ready key, and the swap effect would be
    // racing the mount rather than a second swap.
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(view()).toHaveTextContent('the A document'))

    // B's swap starts and blocks on the gate, so the editor still holds A's
    // prose when C arrives -- and it is that document the save at the top of the
    // effect writes, under whichever key `prevDraftKey` names.
    setKey(KEY_B)
    await waitFor(() => expect(gatedReadStarted()).toBe(true))
    setKey(KEY_C)
    await waitFor(() => expect(view()?.textContent).toBe(''))
    releaseGatedDraft()
    await flushStorageWrites()

    // B's saved draft must be untouched. With the pointer moved up front, C's
    // swap saved the document on screen -- A's prose -- under B, destroying a
    // draft the user never even opened.
    expect((await loadDraft(KEY_B)).content).toBe('the B document')
    expect((await loadDraft(KEY_A)).content).toBe('the A document')
  })

  // The unmount save is the third writer of a draft, after the debounced save and
  // the swap save. It follows the same rule: it writes the document on screen under
  // the key that owns that document.
  it('saves the document on screen under its own key when the editor unmounts', async () => {
    saveDraft(KEY_A, 'the A document', -1)
    await flushStorageWrites()

    let send: (() => void | Promise<void>) | undefined
    let type: ((text: string) => void) | undefined
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={KEY_A}
          onSend={() => {}}
          imperative={{
            sendRef: (fn) => { send = fn },
            insertRef: (fn) => { type = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(type).toBeTypeOf('function'))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).toHaveTextContent('the A document'))

    // Typed text is still inside the debounce when the editor unmounts.
    type?.(' and more')
    unmount()
    await flushStorageWrites()

    expect((await loadDraft(KEY_A)).content).toBe('the A document and more')
  })

  // The same mechanism through the unmount: the key moves while a read is open, so
  // the editor still shows the OUTGOING key's prose, and the host unmounts before
  // the read lands. The prop already names the incoming key, but the document on
  // screen belongs to the outgoing key.
  it('does not save the outgoing document under the key of a read that never landed when the editor unmounts', async () => {
    saveDraft(KEY_A, 'the A document', -1)
    saveDraft(KEY_B, 'the B document', -1)
    await flushStorageWrites()
    gateDraftRead(KEY_B)

    const [key, setKey] = createSignal(KEY_A)
    let send: (() => void | Promise<void>) | undefined
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{
            sendRef: (fn) => { send = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).toHaveTextContent('the A document'))

    setKey(KEY_B)
    await waitFor(() => expect(gatedReadStarted()).toBe(true))
    unmount()
    releaseGatedDraft()
    await flushStorageWrites()

    // B's saved draft must be untouched. The unmount save wrote the document on
    // screen, A's prose, under the key that the prop had already moved to.
    expect((await loadDraft(KEY_B)).content).toBe('the B document')
    expect((await loadDraft(KEY_A)).content).toBe('the A document')
  })

  it('swaps cached drafts synchronously without disabling editability and drops stale async reads via createDraftSwapper', async () => {
    saveDraft(KEY_A, 'cached A', -1)
    saveDraft(KEY_B, 'cached B', -1)
    await flushStorageWrites()

    const [key, setKey] = createSignal(KEY_A)
    let ready = false
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('cached A')

    setKey(KEY_B)
    // Synchronous cache-hit swap updates the DOM immediately without entering draftLoading.
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('cached B')
    expect(container.querySelector('.ProseMirror')).toHaveAttribute('contenteditable', 'true')

    // Generation token in createDraftSwapper drops a stale async miss after a later sync hit.
    const slowB = deferred<{ content: string, cursor: number }>()
    const applied: string[] = []
    const swap = createDraftSwapper(
      async k => k === KEY_B ? slowB.promise : { content: 'async', cursor: -1 },
      k => k === KEY_C ? { content: 'sync C', cursor: 2 } : undefined,
    )
    const pB = swap(KEY_B, d => applied.push(d.content))
    await swap(KEY_C, d => applied.push(d.content))
    expect(applied).toEqual(['sync C'])
    slowB.resolve({ content: 'stale B', cursor: 1 })
    await pB
    expect(applied).toEqual(['sync C'])
  })

  it('skips serializeEditorDocument on clean cached outgoing doc with a cursor move and falls back after LRU eviction', async () => {
    saveDraft(KEY_A, 'clean cached prose', 3)
    saveDraft(KEY_B, 'target B', -1)
    await flushStorageWrites()

    const [key, setKey] = createSignal(KEY_A)
    let ready = false
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('clean cached prose')

    const moveSelectionToOffset = (offset: number) => {
      const proseMirror = container.querySelector('.ProseMirror') as HTMLElement | null
      const textNode = proseMirror?.querySelector('p')?.firstChild
      expect(textNode?.nodeType).toBe(Node.TEXT_NODE)
      proseMirror?.focus()
      const range = document.createRange()
      range.setStart(textNode!, offset)
      range.collapse(true)
      const selection = window.getSelection()
      selection?.removeAllRanges()
      selection?.addRange(range)
      document.dispatchEvent(new Event('selectionchange'))
    }

    const serializeSpy = vi.spyOn(documentMarkdown, 'serializeEditorDocument')
    try {
      // Move the cursor on the clean cached doc before swapping: persists updated cursor without serializing.
      moveSelectionToOffset(8)
      setKey(KEY_B)
      expect(container.querySelector('.ProseMirror')).toHaveTextContent('target B')
      expect(serializeSpy).not.toHaveBeenCalled()
      await flushStorageWrites()
      expect(await loadDraft(KEY_A)).toEqual({ content: 'clean cached prose', cursor: 9 })

      // Switch back to A, evict A from LRU, move the cursor again, then swap to B: falls back to serializeEditorDocument and preserves prose and cursor.
      setKey(KEY_A)
      expect(container.querySelector('.ProseMirror')).toHaveTextContent('clean cached prose')
      invalidateDraftCache(KEY_A)
      moveSelectionToOffset(12)
      serializeSpy.mockClear()
      setKey(KEY_B)
      expect(serializeSpy).toHaveBeenCalled()
      await flushStorageWrites()
      expect(await loadDraft(KEY_A)).toEqual({ content: 'clean cached prose', cursor: 13 })
    }
    finally {
      serializeSpy.mockRestore()
    }
  })

  it('reloads a hidden invalidated draft on reactivation without overwriting IndexedDB with stale text', async () => {
    saveDraft(KEY_A, 'initial local draft', -1)
    await flushStorageWrites()

    const [active, setActive] = createSignal(true)
    let ready = false
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          active={active()}
          draftKey={KEY_A}
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('initial local draft')

    setActive(false)
    // Peer tab updates IndexedDB and broadcasts key invalidation.
    localStorageStore(`${PREFIX_EDITOR_DRAFT}${KEY_A}`, { content: 'peer updated draft', cursor: -1 })
    await flushStorageWrites()
    const sender = new BroadcastChannel('leapmux:browser-storage')
    let delivered = false
    const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
      if (k === `${PREFIX_EDITOR_DRAFT}${KEY_A}`)
        delivered = true
    })
    try {
      sender.postMessage({
        from: 'peer-tab-editor-hidden',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}${KEY_A}`), invalidate: true }],
      })
      await waitFor(() => expect(delivered).toBe(true))
      // Reactivate: must reload peer's draft without saving 'initial local draft' back over it.
      setActive(true)
      await waitFor(() => expect(container.querySelector('.ProseMirror')).toHaveTextContent('peer updated draft'))
      await flushStorageWrites()
      expect((await loadDraft(KEY_A)).content).toBe('peer updated draft')
    }
    finally {
      stopProbe()
      sender.close()
    }
  })

  it('skips saving stale prose on unmount when the hidden draft was invalidated while inactive', async () => {
    saveDraft(KEY_A, 'initial local draft', -1)
    await flushStorageWrites()

    const [active, setActive] = createSignal(true)
    let ready = false
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          active={active()}
          draftKey={KEY_A}
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('initial local draft')

    setActive(false)
    localStorageStore(`${PREFIX_EDITOR_DRAFT}${KEY_A}`, { content: 'peer updated draft', cursor: -1 })
    await flushStorageWrites()
    const sender = new BroadcastChannel('leapmux:browser-storage')
    let delivered = false
    const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
      if (k === `${PREFIX_EDITOR_DRAFT}${KEY_A}`)
        delivered = true
    })
    try {
      sender.postMessage({
        from: 'peer-tab-editor-hidden-unmount',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}${KEY_A}`), invalidate: true }],
      })
      await waitFor(() => expect(delivered).toBe(true))
      unmount()
      await flushStorageWrites()
      expect((await loadDraft(KEY_A)).content).toBe('peer updated draft')
    }
    finally {
      stopProbe()
      sender.close()
    }
  })

  it('prevents delayed markdownUpdated debounce from overwriting a hidden invalidated draft', async () => {
    saveDraft(KEY_A, 'initial local draft', -1)
    await flushStorageWrites()

    const [active, setActive] = createSignal(true)
    let ready = false
    let setContent: ((text: string) => boolean) | undefined
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          active={active()}
          draftKey={KEY_A}
          onSend={() => {}}
          imperative={{
            onReady: () => { ready = true },
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('initial local draft')

    // Edit while active, then hide immediately before Milkdown's 200 ms markdownUpdated fires.
    expect(setContent?.('edited right before hide')).toBe(true)
    setActive(false)
    await flushStorageWrites()

    // Peer tab updates IndexedDB and broadcasts key invalidation while this editor is hidden.
    localStorageStore(`${PREFIX_EDITOR_DRAFT}${KEY_A}`, { content: 'peer updated draft', cursor: -1 })
    await flushStorageWrites()
    const sender = new BroadcastChannel('leapmux:browser-storage')
    let delivered = false
    const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
      if (k === `${PREFIX_EDITOR_DRAFT}${KEY_A}`)
        delivered = true
    })
    try {
      sender.postMessage({
        from: 'peer-tab-editor-delayed-debounce',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}${KEY_A}`), invalidate: true }],
      })
      await waitFor(() => expect(delivered).toBe(true))

      // Wait past Milkdown's 200 ms listener debounce + 500 ms draftSaveDebounce.
      await new Promise(resolve => setTimeout(resolve, 900))
      await flushStorageWrites()
      expect((await loadDraft(KEY_A)).content).toBe('peer updated draft')

      // Reactivating must reload the peer draft rather than keeping stale local text.
      setActive(true)
      await waitFor(() => expect(container.querySelector('.ProseMirror')).toHaveTextContent('peer updated draft'))
    }
    finally {
      stopProbe()
      sender.close()
    }
  })

  it('enters draftLoading when saving the outgoing draft evicts the incoming key from the 2 MiB LRU cache', async () => {
    const nearCapDraft = 'b'.repeat(2 * 1024 * 1024 - 16)
    saveDraft(KEY_A, 'hi', -1)
    gateDraftRead(KEY_B)
    // Seed KEY_B back into the 2 MiB LRU while keeping loadDraft(KEY_B) blocked on an LRU miss.
    saveDraft(KEY_B, nearCapDraft, -1)
    await flushStorageWrites()

    const [key, setKey] = createSignal(KEY_A)
    const readyKeys: Array<string | null> = []
    let insert: ((text: string) => void) | undefined
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          onDocumentDraftReady={k => readyKeys.push(k)}
          imperative={{
            insertRef: (fn) => { insert = fn },
          }}
        />
      </PreferencesProvider>
    ))
    const view = () => container.querySelector('.ProseMirror')
    await waitFor(() => expect(insert).toBeTypeOf('function'))
    await waitFor(() => expect(view()).toHaveTextContent('hi'))

    // Make KEY_A dirty and large enough that saving it overflows 2 MiB and evicts KEY_B.
    insert?.(' plus outgoing text exceeding the 2 MiB cache cap')
    readyKeys.length = 0
    setKey(KEY_B)

    await waitFor(() => expect(gatedReadStarted()).toBe(true))
    expect(readyKeys).toContain(null)
    await waitFor(() => expect(view()).toHaveAttribute('contenteditable', 'false'))

    unmount()
    releaseGatedDraft()
    await flushStorageWrites()
  })

  it('skips saving the outgoing draft during unmount after an account switch', async () => {
    saveDraft(KEY_A, 'account one secret', -1)
    await flushStorageWrites()

    let ready = false
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={KEY_A}
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('account one secret')

    // Account changes before Solid disposes the editor subtree.
    setStorageAccountForTests('second-editor-account')
    unmount()
    await flushStorageWrites()

    expect((await loadDraft(KEY_A)).content).toBe('')
    setStorageAccountForTests(TEST_USER_ID)
  })

  it('does not overwrite a peer-invalidated draft when switching directly from hidden A to B in one batch', async () => {
    saveDraft(KEY_A, 'local A draft', -1)
    saveDraft(KEY_B, 'warm B draft', -1)
    await flushStorageWrites()

    const [active, setActive] = createSignal(true)
    const [key, setKey] = createSignal(KEY_A)
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="chat" active={active()} draftKey={key()} onSend={() => {}} />
      </PreferencesProvider>
    ))
    const view = () => container.querySelector('.ProseMirror')
    await waitFor(() => expect(view()).toHaveTextContent('local A draft'))

    setActive(false)
    // Peer tab writes newer draft for KEY_A and broadcasts invalidation while hidden.
    localStorageStore(`${PREFIX_EDITOR_DRAFT}${KEY_A}`, { content: 'peer A draft', cursor: 4 })
    await flushStorageWrites()
    let delivered = false
    const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
      if (k === `${PREFIX_EDITOR_DRAFT}${KEY_A}`)
        delivered = true
    })
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'peer-tab-hidden-a-to-b',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}${KEY_A}`), invalidate: true }],
      })
      await waitFor(() => expect(delivered).toBe(true))

      // Switch directly from hidden KEY_A to active KEY_B in a single batch.
      batch(() => {
        setActive(true)
        setKey(KEY_B)
      })
      await waitFor(() => expect(view()).toHaveTextContent('warm B draft'))
      await flushStorageWrites()
      expect((await loadDraft(KEY_A)).content).toBe('peer A draft')
    }
    finally {
      stopProbe()
      sender.close()
      unmount()
    }
  })

  it('does not overwrite a peer-invalidated draft if unmounted while reactivation reload is still pending', async () => {
    saveDraft(KEY_A, 'stale local A', -1)
    await flushStorageWrites()

    const [active, setActive] = createSignal(true)
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="chat" active={active()} draftKey={KEY_A} onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).toHaveTextContent('stale local A'))

    setActive(false)
    localStorageStore(`${PREFIX_EDITOR_DRAFT}${KEY_A}`, { content: 'peer newer A', cursor: 5 })
    await flushStorageWrites()
    let delivered = false
    const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
      if (k === `${PREFIX_EDITOR_DRAFT}${KEY_A}`)
        delivered = true
    })
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'peer-tab-unmount-during-reload',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}${KEY_A}`), invalidate: true }],
      })
      await waitFor(() => expect(delivered).toBe(true))

      // Hold the async reload open, reactivate, and unmount before reload lands.
      gateDraftRead(KEY_A)
      setActive(true)
      await waitFor(() => expect(gatedReadStarted()).toBe(true))
      unmount()
      releaseGatedDraft()
      await flushStorageWrites()
      expect((await loadDraft(KEY_A)).content).toBe('peer newer A')
    }
    finally {
      stopProbe()
      sender.close()
      releaseGatedDraft()
    }
  })

  it('refuses persistDraftRef while peer-invalidated and preserves peer drafts on active unedited switch', async () => {
    saveDraft(KEY_A, 'original active A', -1)
    saveDraft(KEY_B, 'target B', -1)
    await flushStorageWrites()

    const [key, setKey] = createSignal(KEY_A)
    let persist: ((k: string) => boolean) | undefined
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{ persistDraftRef: fn => persist = fn }}
        />
      </PreferencesProvider>
    ))
    const view = () => container.querySelector('.ProseMirror')
    await waitFor(() => expect(view()).toHaveTextContent('original active A'))
    await waitFor(() => expect(persist).toBeTypeOf('function'))

    // Peer updates KEY_A while editor is active and unedited (evicting draftCache).
    localStorageStore(`${PREFIX_EDITOR_DRAFT}${KEY_A}`, { content: 'peer edited active A', cursor: 6 })
    await flushStorageWrites()
    let delivered = false
    const stopProbe = onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (k) => {
      if (k === `${PREFIX_EDITOR_DRAFT}${KEY_A}`)
        delivered = true
    })
    const sender = new BroadcastChannel('leapmux:browser-storage')
    try {
      sender.postMessage({
        from: 'peer-tab-active-unedited',
        changes: [{ k: accountStorageKey(TEST_ACCOUNT, `${PREFIX_EDITOR_DRAFT}${KEY_A}`), invalidate: true }],
      })
      await waitFor(() => expect(delivered).toBe(true))

      expect(persist?.(KEY_A)).toBe(false)
      setKey(KEY_B)
      await waitFor(() => expect(view()).toHaveTextContent('target B'))
      await flushStorageWrites()
      expect((await loadDraft(KEY_A)).content).toBe('peer edited active A')
    }
    finally {
      stopProbe()
      sender.close()
      unmount()
    }
  })

  it('preserves initialMarkdown on clean unmount when draftKey is also supplied', async () => {
    saveDraft(KEY_A, 'abandoned draft', -1)
    await flushStorageWrites()

    let ready = false
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={KEY_A}
          initialMarkdown="seeded objective"
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    expect(container.querySelector('.ProseMirror')).toHaveTextContent('seeded objective')

    unmount()
    await flushStorageWrites()
    expect((await loadDraft(KEY_A)).content).toBe('seeded objective')
  })

  it('skips saveDraft and exportMarkdown on a clean warm swap off an empty draft when onMarkdownChange is absent', async () => {
    await loadDraft(KEY_A)
    saveDraft(KEY_B, 'warm target', -1)
    await flushStorageWrites()

    const [key, setKey] = createSignal(KEY_A)
    let ready = false
    const { container, unmount } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => {}}
          imperative={{ onReady: () => { ready = true } }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))

    const serializeSpy = vi.spyOn(documentMarkdown, 'serializeEditorDocument')
    const exportSpy = vi.spyOn(documentMarkdown, 'exportEditorDocument')
    try {
      setKey(KEY_B)
      expect(container.querySelector('.ProseMirror')).toHaveTextContent('warm target')
      expect(serializeSpy).not.toHaveBeenCalled()
      expect(exportSpy).not.toHaveBeenCalled()
    }
    finally {
      serializeSpy.mockRestore()
      exportSpy.mockRestore()
      unmount()
    }
  })
})

// A draft is saved by a chain of two debounces: Milkdown reports the document
// 200ms after the last edit, and the editor writes it 500ms after that report.
// The write happens long after the edit that caused it, so it can come due after
// a send emptied the composer, or after the draft key moved on. Each case below
// is one such order of events.
//
// The clock is fake and ONLY `setTimeout` and `Date` are faked. fake-indexeddb
// answers on `setImmediate`, so the storage tier keeps working while the test
// decides when each debounce comes due. No case sleeps.
describe('MarkdownEditor draft saves', () => {
  const AGENT_KEY = 'draft-save-agent'
  const CONTROL_KEY = 'draft-save-agent-ctrl-1'
  const FIRST_PART = 'Write a two-step to-do list. f2b'
  const LAST_PART = '0100d0130'

  afterEach(() => {
    failingSaveKey = null
    clearDraft(AGENT_KEY)
    clearDraft(CONTROL_KEY)
    releaseGatedDraft()
    vi.useRealTimers()
  })

  interface MountedComposer {
    send: () => void | Promise<void>
    /** Type into the composer, as a key press does. */
    type: (text: string) => void
    text: () => string
    setKey: (key: string) => void
    /** The draft keys that the editor finished swapping to, in order. */
    swappedTo: Array<string | null>
    /** Finish the send that `onSend` holds open. */
    finishSend: () => void
  }

  /** Mount the composer on real timers, then switch the two debounces to the fake clock. */
  async function mountComposer(initialKey: string): Promise<MountedComposer> {
    const [key, setKey] = createSignal(initialKey)
    const swappedTo: Array<string | null> = []
    let send: (() => void | Promise<void>) | undefined
    let type: ((text: string) => void) | undefined
    let text: (() => string) | undefined
    let finishSend = () => {}
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          onSend={() => new Promise<void>((resolve) => { finishSend = resolve })}
          onDraftKeyChanged={next => swappedTo.push(next)}
          imperative={{
            sendRef: (fn) => { send = fn },
            insertRef: (fn) => { type = fn },
            contentRef: (get) => { text = get },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(type).toBeTypeOf('function'))
    await waitFor(() => expect(text).toBeTypeOf('function'))
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })
    return {
      send: () => send?.(),
      type: value => type?.(value),
      text: () => text?.() ?? '',
      setKey,
      swappedTo,
      finishSend: () => finishSend(),
    }
  }

  /**
   * The order of events that the E2E failure shows. A stall splits the typing, so
   * Milkdown reports the FIRST PART alone, and the save of that report is due
   * 500ms later. The user types the rest and sends. The send empties the
   * composer 100ms before the save is due, and Milkdown's report of the empty
   * document is due 200ms after the send, so 100ms after the save.
   *
   * Returns with the send finished and the fake clock 400ms after the first
   * report: the save is due in 100ms and the empty report in 200ms.
   */
  async function sendWhileAStalePartialSaveIsPending(composer: MountedComposer): Promise<void> {
    composer.type(FIRST_PART)
    await vi.advanceTimersByTimeAsync(200)
    await vi.advanceTimersByTimeAsync(300)
    composer.type(LAST_PART)
    const sent = composer.send()
    await vi.advanceTimersByTimeAsync(100)
    composer.finishSend()
    await sent
    expect(composer.text()).toBe('')
  }

  // A save that reads the live document must still write the typed text and the
  // cursor, and it must not write before both debounces come due.
  it('saves the typed text and its cursor once the debounces come due', async () => {
    const composer = await mountComposer(AGENT_KEY)

    composer.type('an unsent message')
    await vi.advanceTimersByTimeAsync(699)
    await flushStorageWrites()
    // One millisecond before the save is due, nothing is stored yet.
    expect(await loadDraft(AGENT_KEY)).toEqual({ content: '', cursor: -1 })

    await vi.advanceTimersByTimeAsync(1)
    await flushStorageWrites()
    expect(await loadDraft(AGENT_KEY)).toEqual({ content: 'an unsent message', cursor: 1 + 'an unsent message'.length })
  })

  // The debounced save guards one failure: the read of the document of an editor
  // that is mid-teardown. A write that fails is another failure, and the guard must
  // not hide it.
  it('does not hide a failed write behind the guard for a torn-down editor', async () => {
    const composer = await mountComposer(AGENT_KEY)
    composer.type('an unsent message')
    failingSaveKey = AGENT_KEY
    await vi.advanceTimersByTimeAsync(200)

    await expect(vi.advanceTimersByTimeAsync(500)).rejects.toThrow('the storage rejected the draft')
  })

  it('saves the text that the user types after a send', async () => {
    const composer = await mountComposer(AGENT_KEY)
    await sendWhileAStalePartialSaveIsPending(composer)

    composer.type('the next message')
    await vi.advanceTimersByTimeAsync(700)
    await flushStorageWrites()

    expect((await loadDraft(AGENT_KEY)).content).toBe('the next message')
  })

  it('leaves no draft behind when a save that was pending before a send comes due after it', async () => {
    const composer = await mountComposer(AGENT_KEY)
    await sendWhileAStalePartialSaveIsPending(composer)

    // The first report's save comes due now: 100ms after the send emptied the
    // composer and 100ms before the report of the empty document.
    await vi.advanceTimersByTimeAsync(150)
    await flushStorageWrites()

    expect((await loadDraft(AGENT_KEY)).content).toBe('')
  })

  // The E2E failure itself. A control request moves the draft key to the
  // request's key and moves it back when the request ends. The way back reads
  // the draft of the agent key, so a stale write under that key reappears in the
  // composer, and the next message is typed after the one that was already sent.
  it('does not bring a sent message back when the draft key returns after a control request', async () => {
    const composer = await mountComposer(AGENT_KEY)
    await sendWhileAStalePartialSaveIsPending(composer)

    composer.setKey(CONTROL_KEY)
    await settleUntil(() => composer.swappedTo.includes(CONTROL_KEY))
    await vi.advanceTimersByTimeAsync(100)

    composer.setKey(AGENT_KEY)
    await settleUntil(() => composer.swappedTo.at(-1) === AGENT_KEY)

    expect(composer.text()).toBe('')
  })

  it('keeps both drafts intact when an insertion arrives while the next draft loads', async () => {
    saveDraft(AGENT_KEY, 'the agent document', -1)
    saveDraft(CONTROL_KEY, 'the control document', -1)
    await flushStorageWrites()
    const composer = await mountComposer(AGENT_KEY)
    await settleUntil(() => composer.text() === 'the agent document')
    gateDraftRead(CONTROL_KEY)

    composer.setKey(CONTROL_KEY)
    await settleUntil(gatedReadStarted)
    composer.type(' typed while the control draft loads')
    expect(composer.text()).toBe('the agent document')
    await vi.advanceTimersByTimeAsync(200)
    await vi.advanceTimersByTimeAsync(500)
    releaseGatedDraft()
    await settleUntil(() => composer.swappedTo.includes(CONTROL_KEY))
    await flushStorageWrites()

    expect((await loadDraft(CONTROL_KEY)).content).toBe('the control document')
    expect((await loadDraft(AGENT_KEY)).content).toBe('the agent document')
  })

  it('flushes an unsaved draft immediately on pagehide before the 500ms debounce fires', async () => {
    const composer = await mountComposer(AGENT_KEY)
    composer.type('typed right before reload')
    // Neither Milkdown's 200ms listener nor the 500ms draft debounce has fired yet.
    expect((await loadDraft(AGENT_KEY)).content).toBe('')

    window.dispatchEvent(new Event('pagehide'))
    await flushStorageWrites()

    expect((await loadDraft(AGENT_KEY)).content).toBe('typed right before reload')
  })

  it('does not re-save a sent draft on pagehide after submission clears the editor', async () => {
    const composer = await mountComposer(AGENT_KEY)
    composer.type('sent before hide')
    const sent = composer.send()
    composer.finishSend()
    await sent
    await flushStorageWrites()

    window.dispatchEvent(new Event('pagehide'))
    await flushStorageWrites()

    expect((await loadDraft(AGENT_KEY)).content).toBe('')
  })

  it('flushes pending markdown via onMarkdownChange on pagehide when no draft key is set', async () => {
    let type: ((text: string) => void) | undefined
    const reported: string[] = []
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          onSend={() => {}}
          onMarkdownChange={md => reported.push(md)}
          imperative={{
            insertRef: (fn) => { type = fn },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(type).toBeTypeOf('function'))
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'Date'],
    })

    type?.('launcher draft before reload')
    expect(reported).toEqual([])

    window.dispatchEvent(new Event('pagehide'))
    expect(reported.map(md => md.trim())).toEqual(['launcher draft before reload'])
  })
})

/**
 * The composer is one of the editor's hosts, and the session-goal dialog is
 * another. What separates them is one prop, because the two markers below are
 * one fact -- see `MarkdownEditorSurface`.
 */
describe('MarkdownEditor surface', () => {
  it('marks the chat composer as the chat input', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="chat" onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('[data-testid="composer-box"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="composer-editor"][data-chat-input]')).not.toBeNull()
  })

  /**
   * `useShortcuts` reads `data-chat-input` for the `chatInputFocused` context,
   * and `$mod+j` maps to `chat.sendMessage` there -- so a goal editor carrying
   * it would send a chat message from inside a dialog. The test ids are the
   * same fact: about twenty E2E specs address `composer-editor` with an unscoped
   * locator, which a second element of that name breaks.
   */
  it('leaves every chat marker off another surface', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="goal" onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('[data-testid="goal-box"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="goal-editor"]')).not.toBeNull()
    expect(container.querySelector('[data-chat-input]')).toBeNull()
    // Every id, not only the two that identify the editor. The three layout slots
    // would put the same collision back for anything that addresses one.
    for (const id of [
      'composer-editor',
      'composer-box',
      'composer-plus-slot',
      'composer-separator',
      'composer-footer-slot',
    ])
      expect(container.querySelector(`[data-testid="${id}"]`), id).toBeNull()
    expect(container.querySelector('[data-testid="goal-footer-slot"]')).not.toBeNull()
  })

  it('uses draft-comment markers and leaves Escape to the host on comment surface', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="comment" onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('[data-testid="draft-comment-box"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="draft-comment-editor"]')).not.toBeNull()
    expect(container.querySelector('[data-chat-input]')).toBeNull()
  })

  // The stylesheet reserves a left column for the `[+]` button. A box with no
  // `[+]` would otherwise start its text about 40px in, for a control that is
  // not there.
  it('reserves the left column only for a box that has a [+] button', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="chat" onSend={() => {}} plus={<button type="button">+</button>} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('[data-testid="composer-box"]')).toHaveAttribute('data-plus')
  })

  it('reserves no left column for a box with no [+] button', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="goal" onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('[data-testid="goal-box"]')).not.toHaveAttribute('data-plus')
  })

  /**
   * A slot that RESOLVES to nothing reserves nothing either.
   *
   * `children()` gives an ARRAY for a fragment, and `[]` is truthy -- so a bare
   * truthiness test on the resolved node reads an empty fragment, an empty
   * `<For>`, or a fragment of falsy entries as "a button is there" and leaves a
   * ~40px gutter with nothing in it.
   */
  it.each([
    ['an empty fragment', <></>],
    [
      'a fragment of falsy entries',
      <>
        {/* oxlint-disable-next-line no-constant-binary-expression -- the case under test is a child that renders nothing */}
        {false && <button type="button">a</button>}
        {null}
      </>,
    ],
    ['a bare false', false],
  ])('reserves no left column for %s', async (_name, plus) => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="chat" onSend={() => {}} plus={plus} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('[data-testid="composer-box"]')).not.toHaveAttribute('data-plus')
  })

  /**
   * `onContentChange` answers "is there anything here"; this one carries the
   * text. The goal dialog measures the objective's UTF-8 length against the
   * worker's cap, which the boolean cannot answer.
   *
   * The assertion is the WHOLE serialized string, not a substring of the input.
   * A `toContain` on the text just handed to `set` passes even when the editor
   * parsed nothing, because `set` used to echo its own argument back.
   */
  it('reports the document text to its host', async () => {
    const seen: string[] = []
    let setContent: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    setContent?.('ship the **auth refactor**')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('ship the **auth refactor**'))
  })

  /**
   * A caption outside the editor names the contenteditable.
   *
   * It has to land on the `.ProseMirror` element, not on the wrapper: the
   * wrapper is not the editable region, so naming it names nothing and a
   * screen reader announces an unnamed editable area.
   */
  it('names the contenteditable from the caption its host points at', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="goal" ariaLabelledBy="the-caption" onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    expect(container.querySelector('.ProseMirror')?.getAttribute('aria-labelledby')).toBe('the-caption')
  })

  it('applies a floor and a ceiling together for a host that states minHeight', async () => {
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor surface="goal" minHeight={120} maxHeight={320} onSend={() => {}} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).not.toBeNull())
    const wrapper = container.querySelector('[data-testid="goal-editor"]') as HTMLElement
    expect(wrapper.style.minHeight).toBe('120px')
    expect(wrapper.style.maxHeight).toBe('320px')
    // Never a fixed height: that is what would make the ceiling unreachable.
    expect(wrapper.style.height).toBe('')
  })

  it('keeps the minimum in CSS while pinning the height of a composer and its control reply', async () => {
    const [reply, setReply] = createSignal(false)
    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          pinnedHeight={180}
          actions={{ layout: reply() ? 'fullWidth' : 'corner', node: () => <button type="button">Send</button> }}
          onSend={() => {}}
        />
      </PreferencesProvider>
    ))
    const box = getByTestId('composer-editor')
    await waitFor(() => expect(box.querySelector('.ProseMirror')).not.toBeNull())
    expect(box.style.minHeight).toBe('')
    setReply(true)
    expect(box.style.minHeight).toBe('')
    expect(box.style.height).toBe('180px')
    setReply(false)
    expect(box.style.minHeight).toBe('')
    expect(box.style.height).toBe('180px')
  })

  /**
   * A seeded document is announced at all, and announced as the DOCUMENT.
   *
   * Milkdown's `markdownUpdated` listener never fires for `defaultValueCtx`, so
   * without this emit a host with `onMarkdownChange` learns nothing until the
   * reader types. The value is what a send would submit, because the goal dialog
   * measures it against the worker's byte cap. Nobody edited the text yet, so that
   * is the seed itself, although the editor would number the second item with 2.
   */
  it('reports an initialMarkdown seed as it came', async () => {
    const seen: string[] = []
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          initialMarkdown={'1. a\n1. b'}
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(seen.length).toBeGreaterThan(0))
    expect(seen.at(-1)).toBe('1. a\n1. b')
  })

  /**
   * The seed WINS over a stored draft.
   *
   * A host that states the starting text is editing a specific document; the
   * draft is what it abandoned last time. Showing the draft would silently edit
   * the wrong thing.
   */
  it('prefers an initialMarkdown seed over a stored draft', async () => {
    const KEY = 'seed-beats-draft'
    await saveDraft(KEY, 'the abandoned draft', -1)
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          draftKey={KEY}
          initialMarkdown="the real objective"
          onSend={() => {}}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(container.querySelector('.ProseMirror')).toHaveTextContent('the real objective'))
    expect(container.querySelector('.ProseMirror')).not.toHaveTextContent('abandoned')
  })

  /**
   * A loaded DRAFT is reported the same way: from the document, not from the
   * stored string.
   *
   * Milkdown's `markdownUpdated` listener never fires for a document seeded
   * through `defaultValueCtx`, so this one emit is everything a host with
   * `onMarkdownChange` learns about a restored draft — and it has to be the
   * text a send would submit.
   */
  it('reports the serialized document for a loaded draft, not the stored string', async () => {
    const KEY = 'draft-round-trip'
    await saveDraft(KEY, '1. a\n1. b', -1)
    const seen: string[] = []
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={KEY}
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(seen.length).toBeGreaterThan(0))
    expect(seen.at(-1)?.trim()).toBe('1. a\n2. b')
  })

  /**
   * A programmatic `set` reports what the DOCUMENT holds, not the string it was
   * handed.
   *
   * The round trip through ProseMirror is not the identity: it renumbers an
   * ordered list. A host that mirrors this report -- the goal dialog measures it against the worker's byte cap --
   * otherwise holds a string that differs from the one a send would submit, and
   * corrects itself a debounce later with no keystroke.
   */
  it('reports the serialized document after a programmatic set, not the raw seed', async () => {
    const seen: string[] = []
    let setContent: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    setContent?.('1. a\n1. b')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('1. a\n2. b'))
  })

  /**
   * A filename is not markup, and the agent is not a markdown reader.
   *
   * The GitHub Flavored Markdown autolink rule escapes every dot that follows a `w`
   * so a bare `www.example.com` cannot be re-read as a link, and it cannot tell that
   * from the end of an ordinary word. A live census asked ten providers for
   * `blank-new.txt`; the message they received said `blank-new\.txt`, and two of them
   * created a file with the backslash in its name (RL-021).
   */
  it('reports a filename without the autolink rule escape', async () => {
    const seen: string[] = []
    let setContent: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    setContent?.('Create blank-new.txt and raw.json')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('Create blank-new.txt and raw.json'))
  })

  /**
   * An identifier is not markup either.
   *
   * The serializer escapes every `_` of ordinary text, so a typed
   * `COMMANDCODE_MODE_CONTEXT` reached the agent as `COMMANDCODE\_MODE\_CONTEXT`.
   * An underscore between two letters can neither open nor close emphasis, so the
   * escape protects nothing. An emphasis that the reader built keeps its delimiters.
   */
  it('reports an identifier and an emphasis without the escape of the identifier', async () => {
    const seen: string[] = []
    let setContent: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    setContent?.('Keep COMMANDCODE_MODE_CONTEXT and _this_ emphasis in snake_case_name')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('Keep COMMANDCODE_MODE_CONTEXT and _this_ emphasis in snake_case_name'))
  })

  /**
   * A URL and an email address are not markup for the agent either.
   *
   * The autolink rule escapes the colon of `http://` and the `@` of an address, so
   * that the text cannot become a link on a second read. Typed text stays text in
   * the document, so the agent received `http\://localhost:5173`, which is not the
   * URL that the reader typed. `insert` puts the text in as a keystroke does.
   */
  it('reports a typed URL and email address without the autolink rule escapes', async () => {
    const seen: string[] = []
    let insert: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            insertRef: fn => insert = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(insert).toBeTypeOf('function'))
    insert?.('Open http://localhost:5173 and https://github.com/a/b, then mail ops@example.com')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('Open http://localhost:5173 and https://github.com/a/b, then mail ops@example.com'))
  })

  it('sends a typed URL without the autolink rule escape', async () => {
    const onSend = vi.fn()
    let send: (() => void | Promise<void>) | undefined
    let insert: ((text: string) => void) | undefined
    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={onSend}
          imperative={{
            sendRef: fn => send = fn,
            insertRef: fn => insert = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(insert).toBeTypeOf('function'))
    insert?.('Open http://localhost:5173 in the browser.')
    const document = getByTestId('composer-editor').querySelector('.ProseMirror') as HTMLElement
    await waitFor(() => expect(document).toHaveTextContent('http://localhost:5173'))
    await send?.()
    expect(onSend).toHaveBeenCalledWith('Open http://localhost:5173 in the browser.', 'primary')
  })

  it('sends an identifier without the serializer escape', async () => {
    const onSend = vi.fn()
    let send: (() => void | Promise<void>) | undefined
    saveDraft(DRAFT_KEY, 'Keep COMMANDCODE_MODE_CONTEXT before the native process restarts.', -1)
    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={DRAFT_KEY}
          onSend={onSend}
          imperative={{
            sendRef: fn => send = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    const document = getByTestId('composer-editor').querySelector('.ProseMirror') as HTMLElement
    await waitFor(() => expect(document).toHaveTextContent('COMMANDCODE_MODE_CONTEXT'))
    await send?.()
    expect(onSend).toHaveBeenCalledWith('Keep COMMANDCODE_MODE_CONTEXT before the native process restarts.', 'primary')
  })

  /** A backslash inside a code span is the reader's own, so it survives the send. */
  it('keeps a backslash that a code span holds', async () => {
    const seen: string[] = []
    let setContent: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    setContent?.('match `new\\.txt` exactly')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('match `new\\.txt` exactly'))
  })

  /**
   * The serializer writes a literal backtick of prose as a backslash and a backtick.
   * That backtick opens no code span, so the spans after it keep the backslashes that
   * the reader typed. The text before the span holds an underscore on purpose.
   * Milkdown writes a text without any escape when the text ends in white space and
   * holds no `*`, no `_` and no backslash. That text would carry the backtick as it is.
   */
  it('keeps a backslash that a code span holds after a literal backtick', async () => {
    const seen: string[] = []
    let setContent: ((text: string) => void) | undefined
    render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="goal"
          onSend={() => {}}
          onMarkdownChange={md => seen.push(md)}
          imperative={{
            contentRef: (_get, set) => { setContent = set },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(setContent).toBeTypeOf('function'))
    setContent?.('a lone \\` in snake_case, then `x\\_1` and `raw\\.json`')
    await waitFor(() => expect(seen.at(-1)?.trim()).toBe('a lone \\` in snake_case, then `x\\_1` and `raw\\.json`'))
  })

  /**
   * A host that unmounts the editor from inside its own `onSend` -- which
   * `SetGoalDialog` does, by closing on a successful submit -- leaves the send's
   * continuation running against a destroyed editor. It must not rebuild the
   * document there, and it must still clear the draft, or `onCleanup` leaves the
   * SENT text behind as a draft that reappears on the next open.
   */
  it('does not touch a disposed editor after a send that unmounted it', async () => {
    const KEY = 'disposed-after-send'
    const cleared = vi.fn()
    await saveDraft(KEY, 'the sent message', -1)
    const seen: string[] = []
    let send: (() => void | Promise<void>) | undefined
    const [open, setOpen] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <Show when={open()} keyed>
          <MarkdownEditor
            surface="chat"
            draftKey={KEY}
            onSend={() => { setOpen(false) }}
            onLayoutChange={cleared}
            onMarkdownChange={md => seen.push(md)}
            imperative={{
              sendRef: (fn) => { send = fn },
            }}
          />
        </Show>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(send).toBeTypeOf('function'))
    await waitFor(() => expect(seen.at(-1)).toContain('the sent message'))
    cleared.mockClear()
    const before = seen.length

    await send?.()

    // No report from the disposed editor: the reset never ran.
    expect(cleared).not.toHaveBeenCalled()
    expect(seen).toHaveLength(before)
    expect(await loadDraft(KEY)).toEqual({ content: '', cursor: -1 })
  })
})

describe('MarkdownEditor draft metadata', () => {
  it('waits for metadata preparation before exposing a persistent document', async () => {
    vi.useRealTimers()
    const key = 'prepared-draft'
    const preparation = deferred<void>()
    let prepared = false
    let persist: ((key: string, update?: () => void) => boolean) | undefined
    saveDraft(key, 'prepared text', -1)
    const prepare = vi.fn(() => preparation.promise.then(() => {
      prepared = true
    }))
    const metadata = vi.fn((draftKey: string) => {
      expect(prepared).toBe(true)
      return [
        { name: `${PREFIX_COMPOSER_SCHEDULE_DRAFT}${draftKey}` as const, value: 'schedule' },
      ]
    })
    const view = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key}
          prepareDraft={prepare}
          draftMetadataRecords={metadata}
          onSend={() => {}}
          imperative={{
            persistDraftRef: fn => persist = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await flush()
    expect(prepare).toHaveBeenCalledWith(key)
    expect(persist).toBeUndefined()
    expect(view.getByTestId('composer-editor').querySelector('.ProseMirror')).toBeNull()
    preparation.resolve()
    await waitFor(() => expect(persist).toBeTypeOf('function'))
    expect(persist?.(key)).toBe(true)
    await flushStorageWrites()
    expect((await loadDraft(key)).content).toBe('prepared text')
    expect(await localStorageLoad(`${PREFIX_COMPOSER_SCHEDULE_DRAFT}${key}`)).toBe('schedule')
    view.unmount()
    const update = vi.fn()
    expect(persist?.(key, update)).toBe(false)
    expect(update).not.toHaveBeenCalled()
  })

  it('persists the actual outgoing key and refuses an incoming key while its read is pending', async () => {
    vi.useRealTimers()
    const [key, setKey] = createSignal('metadata-a')
    saveDraft('metadata-a', 'text a', -1)
    saveDraft('metadata-b', 'text b', -1)
    const preparation = deferred<void>()
    const prepare = vi.fn((draftKey: string) => draftKey === 'metadata-b'
      ? preparation.promise
      : Promise.resolve())
    const metadataValues: Record<string, string> = { 'metadata-a': 'schedule a', 'metadata-b': 'schedule b' }
    let persist: ((key: string, update?: () => void) => boolean) | undefined
    const ready = vi.fn()
    const view = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          draftKey={key()}
          prepareDraft={prepare}
          draftMetadataRecords={draftKey => [
            { name: `${PREFIX_COMPOSER_SCHEDULE_DRAFT}${draftKey}`, value: metadataValues[draftKey] },
          ]}
          onDocumentDraftReady={ready}
          onSend={() => {}}
          imperative={{
            persistDraftRef: fn => persist = fn,
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(persist).toBeTypeOf('function'))
    setKey('metadata-b')
    await waitFor(() => expect(prepare).toHaveBeenCalledWith('metadata-b'))
    const update = vi.fn()
    expect(persist?.('metadata-b', update)).toBe(false)
    expect(update).not.toHaveBeenCalled()
    expect(persist?.('metadata-a')).toBe(true)
    expect(await localStorageLoad(`${PREFIX_COMPOSER_SCHEDULE_DRAFT}metadata-a`)).toBe('schedule a')
    expect(await localStorageLoad(`${PREFIX_COMPOSER_SCHEDULE_DRAFT}metadata-b`)).toBeUndefined()
    expect((await loadDraft('metadata-b')).content).toBe('text b')
    preparation.resolve()
    await waitFor(() => expect(ready).toHaveBeenLastCalledWith('metadata-b'))
    expect(persist?.('metadata-b', () => {
      metadataValues['metadata-b'] = 'changed schedule b'
    })).toBe(true)
    await flushStorageWrites()
    expect((await loadDraft('metadata-b')).content).toBe('text b')
    expect(await localStorageLoad(`${PREFIX_COMPOSER_SCHEDULE_DRAFT}metadata-b`)).toBe('changed schedule b')
    view.unmount()
  })
})

describe('MarkdownEditor paste and drop', () => {
  afterEach(() => {
    vi.mocked(showWarnToast).mockClear()
    vi.mocked(isTauriApp).mockReturnValue(false)
    vi.mocked(readClipboardImage).mockClear()
  })

  function makeDropEvent(files: File[]): DragEvent {
    const event = new Event('drop', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(event, 'dataTransfer', {
      value: {
        files,
        types: files.length > 0 ? ['Files'] : [],
      },
    })
    return event
  }

  const png = () => new File([new Uint8Array([1, 2, 3])], 'shot.png', { type: 'image/png' })

  /**
   * Mounts an editor, which takes no files unless `attachments` states a handler. The paste
   * and drop listeners exist when it returns, because the editor adds them right after `onReady`.
   */
  async function mountPasteTarget(props: { attachments?: MarkdownEditorAttachments, attachmentRefusal?: string, surface?: 'chat' | 'goal' } = {}) {
    let ready = false
    let getContent: (() => string) | undefined
    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface={props.surface ?? 'chat'}
          onSend={() => {}}
          {...(props.attachments !== undefined
            ? { attachments: props.attachments }
            : {})}
          {...(props.attachmentRefusal !== undefined
            ? { attachmentRefusal: props.attachmentRefusal }
            : {})}
          imperative={{
            contentRef: (get) => { getContent = get },
            onReady: () => { ready = true },
          }}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(ready).toBe(true))
    return {
      proseMirror: getByTestId(props.surface === 'goal' ? 'goal-editor' : 'composer-editor').querySelector<HTMLElement>('.ProseMirror')!,
      content: () => getContent?.().trim() ?? '',
    }
  }

  /** Dispatches `event` at `target`, and returns the spy on its `stopPropagation`. */
  function dispatchSpied(target: HTMLElement, event: Event) {
    const stopPropagation = vi.spyOn(event, 'stopPropagation')
    target.dispatchEvent(event)
    return stopPropagation
  }

  it.each([
    { label: 'a pasted image file', event: () => pasteEvent({ files: [png()] }) },
    // "Copy image" in a browser gives the image and an HTML tag, and no plain text.
    { label: 'an image that a browser copied', event: () => pasteEvent({ files: [png()], data: { 'text/html': '<img src="https://example.com/a.png">' } }) },
    { label: 'a dropped file', event: () => makeDropEvent([png()]) },
  ])('blocks $label and warns when the host takes no files', async ({ event: makeEvent }) => {
    const { proseMirror, content } = await mountPasteTarget()
    const event = makeEvent()
    const stopPropagation = dispatchSpied(proseMirror, event)

    expect(event.defaultPrevented).toBe(true)
    expect(stopPropagation).toHaveBeenCalledOnce()
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not attach the file')
    expect(content()).toBe('')
  })

  // Excel and Word put a picture of the copied text on the clipboard beside the text. The
  // user copied the text.
  it.each<{ label: string, surface?: 'chat' | 'goal', takesFiles: boolean, data: Record<string, string>, text: string }>([
    { label: 'cells into a chat that takes files', takesFiles: true, data: { 'text/plain': 'a\tb\n1\t2', 'text/html': '<table><tr><td>a</td><td>b</td></tr><tr><td>1</td><td>2</td></tr></table>' }, text: '| 1  | 2  |' },
    { label: 'a paragraph into a chat that takes files', takesFiles: true, data: { 'text/plain': 'Ship it', 'text/html': '<p>Ship <b>it</b></p>' }, text: 'Ship **it**' },
    { label: 'a paragraph into a chat that takes no files', takesFiles: false, data: { 'text/plain': 'Ship it', 'text/html': '<p>Ship it</p>' }, text: 'Ship it' },
    { label: 'a paragraph into the goal editor', surface: 'goal', takesFiles: false, data: { 'text/plain': 'Ship it', 'text/html': '<p>Ship it</p>' }, text: 'Ship it' },
  ])('pastes the text of $label, and not the picture of it', async ({ surface, takesFiles, data, text }) => {
    const onPaste = vi.fn()
    const { proseMirror, content } = await mountPasteTarget({
      ...(surface !== undefined
        ? { surface }
        : {}),
      ...(takesFiles
        ? { attachments: { onPaste } }
        : {}),
    })
    dispatchSpied(proseMirror, pasteEvent({ files: [png()], data }))

    expect(content()).toContain(text)
    expect(onPaste).not.toHaveBeenCalled()
    expect(showWarnToast).not.toHaveBeenCalled()
  })

  it.each<{ label: string, data: Record<string, string> }>([
    { label: 'an image that Chrome or Firefox copied', data: { 'text/html': '<meta charset="utf-8"><img src="https://example.com/a.png" alt="A chart">' } },
    // Safari also states the address of the image as the plain text.
    { label: 'an image that Safari copied', data: { 'text/html': '<img src="https://example.com/a.png">', 'text/plain': 'https://example.com/a.png' } },
    { label: 'a file that a file manager copied', data: { 'text/plain': 'shot.png' } },
  ])('attaches $label', async ({ data }) => {
    const onPaste = vi.fn()
    const { proseMirror, content } = await mountPasteTarget({ attachments: { onPaste } })
    const file = png()
    dispatchSpied(proseMirror, pasteEvent({ files: [file], data }))

    expect(onPaste).toHaveBeenCalledExactlyOnceWith([file])
    expect(content()).toBe('')
  })

  it('states the reason of the host in the message of a refused file', async () => {
    const { proseMirror } = await mountPasteTarget({ attachmentRefusal: 'Queueing input…' })
    dispatchSpied(proseMirror, pasteEvent({ files: [png()] }))
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not attach the file. Queueing input…')
  })

  it.each([true, false])('tells the host whether a drop held Shift (%s)', async (shiftKey) => {
    const onDrop = vi.fn<NonNullable<MarkdownEditorAttachments['onDrop']>>()
    const { proseMirror } = await mountPasteTarget({ attachments: { onDrop } })
    const event = makeDropEvent([png()])
    Object.defineProperty(event, 'shiftKey', { value: shiftKey })
    dispatchSpied(proseMirror, event)
    expect(onDrop).toHaveBeenCalledExactlyOnceWith(event.dataTransfer, shiftKey)
  })

  describe('with the clipboard of the desktop app, which delivers no image to the page', () => {
    beforeEach(() => {
      vi.mocked(isTauriApp).mockReturnValue(true)
    })

    it('blocks the empty paste without a message when the host takes no files', async () => {
      const { proseMirror } = await mountPasteTarget()
      const event = pasteEvent()
      const stopPropagation = dispatchSpied(proseMirror, event)

      expect(event.defaultPrevented).toBe(true)
      expect(stopPropagation).toHaveBeenCalledOnce()
      expect(readClipboardImage).not.toHaveBeenCalled()
      expect(showWarnToast).not.toHaveBeenCalled()
    })

    it.each<{ label: string, image: File | null, files: number }>([
      { label: 'an image', image: png(), files: 1 },
      { label: 'no image', image: null, files: 0 },
    ])('gives the host a promise at once, which answers $label', async ({ image, files }) => {
      const read = deferred<File | null>()
      vi.mocked(readClipboardImage).mockReturnValueOnce(read.promise)
      const onPaste = vi.fn<NonNullable<MarkdownEditorAttachments['onPaste']>>()
      const { proseMirror } = await mountPasteTarget({ attachments: { onPaste } })
      dispatchSpied(proseMirror, pasteEvent())

      // The host captures its draft now. The image can arrive after a request took the composer.
      expect(onPaste).toHaveBeenCalledOnce()
      read.resolve(image)
      await expect(onPaste.mock.calls[0]![0]).resolves.toHaveLength(files)
    })
  })

  it.each([
    { label: 'plain text', text: 'hello world', html: 'hello world' },
    { label: 'Markdown', text: '**bold**', html: '<strong>bold</strong>' },
  ])('pastes $label when the host takes no files', async ({ text, html }) => {
    const { proseMirror, content } = await mountPasteTarget()
    const stopPropagation = dispatchSpied(proseMirror, pasteEvent({ data: { 'text/plain': text } }))

    expect(stopPropagation).not.toHaveBeenCalled()
    expect(showWarnToast).not.toHaveBeenCalled()
    expect(proseMirror.innerHTML).toContain(html)
    expect(content()).toBe(text)
  })

  it('tells the user once when a paste had embedded images', async () => {
    const { proseMirror, content } = await mountPasteTarget()
    dispatchSpied(proseMirror, pasteEvent({ data: { 'text/html': '<p>see<img src="data:image/png;base64,AAAA"><img src="data:image/png;base64,BBBB"></p>' } }))

    expect(content()).toBe('see')
    await waitFor(() => expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('The pasted content has embedded images, which were left out'))
  })

  it('inserts atomic mention chips via insertRef inline/prepend, supports single-step undo, and isolates Shift mention drag-drop from file drop and send', async () => {
    let insertFn: ((text: string, mode?: 'inline' | 'prepend') => void) | undefined
    let readContent: (() => string) | undefined
    const onDrop = vi.fn()
    const onSend = vi.fn()
    const ready = deferred<void>()
    const { container } = render(() => (
      <PreferencesProvider>
        <MarkdownEditor
          surface="chat"
          initialMarkdown="check this"
          onSend={onSend}
          attachments={{ onDrop }}
          imperative={{
            contentRef: (get) => { readContent = get },
            insertRef: (fn) => { insertFn = fn },
            onReady: () => ready.resolve(),
          }}
        />
      </PreferencesProvider>
    ))
    await ready.promise
    insertFn!('/review ', 'prepend')
    expect(readContent!()).toBe('/review check this')

    insertFn!('[app.ts](leapmux:file/src/app.ts)', 'inline')
    expect(readContent!()).toContain('[app.ts](leapmux:file/src/app.ts)')
    expect(container.querySelector('[data-leapmux-mention="file"]')).toHaveAttribute('data-mention-id', 'src/app.ts')

    // Single-step Mod+Z undoes the inline mention insertion atomically.
    const proseMirror = container.querySelector('.ProseMirror') as HTMLElement
    proseMirror.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: true, bubbles: true, cancelable: true }))
    expect(readContent!()).toBe('/review check this')

    const editorHost = container.querySelector('[data-testid="composer-editor"]') as HTMLElement
    const dropEvent = new Event('drop', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(dropEvent, 'shiftKey', { value: true })
    Object.defineProperty(dropEvent, 'dataTransfer', {
      value: {
        files: [],
        getData: (type: string) => type === 'application/x-leapmux-mention'
          ? '[dropped.ts](leapmux:file/src/dropped.ts)'
          : '',
      },
    })
    Object.defineProperty(dropEvent, 'clientX', { value: 10 })
    Object.defineProperty(dropEvent, 'clientY', { value: 10 })
    editorHost.dispatchEvent(dropEvent)
    expect(onDrop).not.toHaveBeenCalled()
    expect(onSend).not.toHaveBeenCalled()
    expect(readContent!()).toContain('[dropped.ts](leapmux:file/src/dropped.ts)')
  })

  it('activates same-checkout file mention chips via Open using MarkdownLocalLinkProvider or completion target fallback', async () => {
    const activateWithLocalLinks = vi.fn()
    const localLinks = {
      workerId: 'wk_local',
      baseDir: '/repo',
      workingDir: '/repo',
      homeDir: '/home/dev',
      flavor: 'posix' as const,
      onActivate: vi.fn(),
    }
    const ready1 = deferred<void>()
    const first = render(() => (
      <PreferencesProvider>
        <MentionActivationProvider value={{ activate: activateWithLocalLinks }}>
          <MarkdownLocalLinkProvider value={localLinks}>
            <MarkdownEditor
              surface="chat"
              initialMarkdown="[app.ts](leapmux:file/src/app.ts)"
              onSend={() => {}}
              imperative={{ onReady: () => ready1.resolve() }}
            />
          </MarkdownLocalLinkProvider>
        </MentionActivationProvider>
      </PreferencesProvider>
    ))
    await ready1.promise
    const chip1 = first.container.querySelector('[data-leapmux-mention="file"]') as HTMLElement
    expect(chip1).not.toBeNull()
    chip1.click()
    const openBtn1 = Array.from(first.container.querySelectorAll('button')).find(b => b.textContent === 'Open')
    expect(openBtn1).toBeDefined()
    openBtn1!.click()
    expect(activateWithLocalLinks).toHaveBeenCalledTimes(1)
    expect(activateWithLocalLinks.mock.calls[0]![0].localLinks).toBe(localLinks)
    first.unmount()

    // Without MarkdownLocalLinkProvider, enrich missing worker/dir params from completion target.
    const activateWithTarget = vi.fn()
    const ready2 = deferred<void>()
    const second = render(() => (
      <PreferencesProvider>
        <MentionActivationProvider value={{ activate: activateWithTarget }}>
          <MarkdownEditor
            surface="launcher"
            initialMarkdown="[app.ts](leapmux:file/src/app.ts)"
            completion={{
              triggers: ['mention'],
              getTarget: () => ({ workerId: 'wk_target', workingDir: '/workspace/proj' }),
            }}
            onSend={() => {}}
            imperative={{ onReady: () => ready2.resolve() }}
          />
        </MentionActivationProvider>
      </PreferencesProvider>
    ))
    await ready2.promise
    const chip2 = second.container.querySelector('[data-leapmux-mention="file"]') as HTMLElement
    expect(chip2).not.toBeNull()
    chip2.click()
    const openBtn2 = Array.from(second.container.querySelectorAll('button')).find(b => b.textContent === 'Open')
    expect(openBtn2).toBeDefined()
    openBtn2!.click()
    expect(activateWithTarget).toHaveBeenCalledTimes(1)
    expect(activateWithTarget.mock.calls[0]![0].mention).toEqual({
      kind: 'file',
      id: 'src/app.ts',
      params: { worker: 'wk_target', dir: '/workspace/proj' },
    })
  })
})
