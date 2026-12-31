import type { EditorRef } from './editorRef.store'
import { createMemo, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { computeSeparator, getEditorRef, insertIntoAgentEditor, openAgentSideQuestion, prependToAgentEditor, registerEditorRef, unregisterEditorRef } from './editorRef.store'

/** An EditorRef with the parts a test does not care about filled in. */
function makeRef(over: Partial<EditorRef> = {}): EditorRef {
  // Keep the draft in sync with writes through the test ref.
  let content = ''
  const ref: EditorRef = {
    get: () => content,
    set: (value) => { content = value },
    focus: vi.fn(),
    insert: vi.fn(),
    writable: () => true,
  }
  // A `set` override still records; keep the content mirror behind it so `get`
  // still reflects accepted changes.
  if (over.set) {
    const overridden = over.set
    over = {
      ...over,
      set: (value) => {
        const accepted = overridden(value)
        if (accepted !== false)
          content = value
        return accepted
      },
    }
  }
  return {
    ...ref,
    ...over,
  }
}

const writableRef = (over: Partial<EditorRef> = {}): EditorRef => makeRef(over)
function readOnlyRef(over: Partial<EditorRef> = {}): EditorRef {
  return makeRef({
    ...over,
    writable: () => false,
  })
}

describe('computeSeparator', () => {
  it('returns empty string when current is empty (block)', () => {
    expect(computeSeparator('', 'block')).toBe('')
  })

  it('returns empty string when current is empty (inline)', () => {
    expect(computeSeparator('', 'inline')).toBe('')
  })

  it('returns \\n\\n for block mode with existing content', () => {
    expect(computeSeparator('hello', 'block')).toBe('\n\n')
  })

  it('returns space for inline mode with existing content', () => {
    expect(computeSeparator('hello', 'inline')).toBe(' ')
  })

  it('returns empty string for inline mode when current ends with newline', () => {
    expect(computeSeparator('hello\n', 'inline')).toBe('')
  })

  it('returns \\n\\n for block mode even when current ends with newline', () => {
    expect(computeSeparator('hello\n', 'block')).toBe('\n\n')
  })
})

/**
 * A read-only composer is MOUNTED and registered like any other -- a
 * non-steerable subagent's editor is disabled, not absent -- so the registry is
 * the only place that can refuse a write to it. Refusing here rather than at
 * each call site is what covers the writers that never call a function in this
 * module (type-to-focus uses the ref directly) and the ones not written yet.
 */
describe('a read-only editor refuses writes', () => {
  it('makes insertIntoAgentEditor write nothing and report refused', () => {
    const set = vi.fn()
    registerEditorRef('ro', readOnlyRef({
      get: () => 'draft',
      set,
    }))
    try {
      expect(insertIntoAgentEditor('ro', 'quoted')).toBe('refused')
      expect(set).not.toHaveBeenCalled()
    }
    finally {
      unregisterEditorRef('ro')
    }
  })

  it('makes insertIntoAgentEditor report inserted for a writable editor', () => {
    const set = vi.fn()
    registerEditorRef('rw', writableRef({
      get: () => 'draft',
      set,
    }))
    try {
      expect(insertIntoAgentEditor('rw', 'quoted')).toBe('inserted')
      expect(set).toHaveBeenCalledWith('draft\n\nquoted')
    }
    finally {
      unregisterEditorRef('rw')
    }
  })

  // `queued` and `refused` are separate answers on purpose. Merging them into
  // one boolean is what let the quote handler read a refusing editor as an
  // absent one and park text nothing would ever flush.
  it('makes insertIntoAgentEditor report queued when no editor is registered', () => {
    const set = vi.fn()
    try {
      expect(insertIntoAgentEditor('missing', 'quoted')).toBe('queued')
      registerEditorRef('missing', writableRef({ set }))
      expect(set).toHaveBeenCalledWith('quoted')
    }
    finally {
      unregisterEditorRef('missing')
    }
  })

  it('makes getEditorRef hand out a handle whose set and insert are inert', () => {
    const set = vi.fn()
    const insert = vi.fn()
    registerEditorRef('ro', readOnlyRef({
      get: () => 'draft',
      set,
      insert,
    }))
    try {
      const ref = getEditorRef('ro')
      ref?.set('replaced')
      ref?.insert('x')
      expect(set).not.toHaveBeenCalled()
      expect(insert).not.toHaveBeenCalled()
      // Reading and focusing stay available: the transcript is still readable,
      // and focus moves without changing anything.
      expect(ref?.get()).toBe('draft')
    }
    finally {
      unregisterEditorRef('ro')
    }
  })

  it('makes getEditorRef still forward set and insert for a writable editor', () => {
    const set = vi.fn()
    const insert = vi.fn()
    registerEditorRef('rw', writableRef({ set, insert }))
    try {
      const ref = getEditorRef('rw')
      ref?.set('replaced')
      ref?.insert('x')
      expect(set).toHaveBeenCalledWith('replaced')
      expect(insert).toHaveBeenCalledWith('x')
    }
    finally {
      unregisterEditorRef('rw')
    }
  })

  it('reports queued text refused by a read-only editor and never replays it', () => {
    const id = 'later'
    const onDropped = vi.fn()
    const readOnly = readOnlyRef()
    try {
      expect(insertIntoAgentEditor(id, 'queued', 'inline', { onDropped })).toBe('queued')
      registerEditorRef(id, readOnly)
      expect(readOnly.get()).toBe('')
      expect(onDropped).toHaveBeenCalledExactlyOnceWith('read-only')
      expect(insertIntoAgentEditor(id, 'also refused', 'inline')).toBe('refused')

      const writable = writableRef()
      registerEditorRef(id, writable)
      expect(writable.get()).toBe('')
    }
    finally {
      unregisterEditorRef(id)
    }
  })
})

describe('writable is re-read on every write', () => {
  it('commits queued text before a replacement draft registers', () => {
    const id = 'replaced-draft'
    const onDropped = vi.fn()
    const first = makeRef()
    const replacement = makeRef()
    try {
      expect(insertIntoAgentEditor(id, 'original draft only', 'block', { onDropped })).toBe('queued')
      registerEditorRef(id, first)
      unregisterEditorRef(id)
      registerEditorRef(id, replacement)
      expect(first.get()).toBe('original draft only')
      expect(replacement.get()).toBe('')
      expect(onDropped).not.toHaveBeenCalled()
    }
    finally {
      unregisterEditorRef(id)
    }
  })

  it('reports a write that the registered editor refuses', () => {
    const id = 'refuses-write'
    const onDropped = vi.fn()
    expect(insertIntoAgentEditor(id, 'queued', 'block', { onDropped })).toBe('queued')
    const editor = makeRef({
      set: () => false,
    })
    const release = registerEditorRef(id, editor)
    try {
      expect(onDropped).toHaveBeenCalledWith('unavailable')
      expect(insertIntoAgentEditor(id, 'direct')).toBe('refused')
      expect(editor.get()).toBe('')
      expect(editor.focus).not.toHaveBeenCalled()
    }
    finally {
      release()
    }
  })

  it('follows a ref that becomes writable after registration', () => {
    const set = vi.fn()
    let writable = false
    registerEditorRef('flip', makeRef({
      get: () => '',
      set,
      writable: () => writable,
    }))
    try {
      expect(insertIntoAgentEditor('flip', 'first')).toBe('refused')
      writable = true
      expect(insertIntoAgentEditor('flip', 'second')).toBe('inserted')
      expect(set).toHaveBeenCalledTimes(1)
      expect(set).toHaveBeenCalledWith('second')
    }
    finally {
      unregisterEditorRef('flip')
    }
  })

  it('refuses delivery when the destination policy changes before registration', () => {
    const id = 'flip-flush'
    const onDropped = vi.fn()
    let allowed = true
    expect(insertIntoAgentEditor(id, 'queued', 'block', {
      canInsert: () => allowed,
      onDropped,
    })).toBe('queued')
    allowed = false
    const editor = makeRef()
    const release = registerEditorRef(id, editor)
    try {
      expect(editor.get()).toBe('')
      expect(editor.focus).not.toHaveBeenCalled()
      expect(onDropped).toHaveBeenCalledWith('unavailable')
    }
    finally {
      release()
    }
  })

  it('refuses writes through a stale registration and keeps the newer ref registered', () => {
    const id = 'gone-flush'
    const first = makeRef()
    const releaseFirst = registerEditorRef(id, first)
    const held = getEditorRef(id)!
    const replacement = makeRef()
    const releaseReplacement = registerEditorRef(id, replacement)
    try {
      releaseFirst()
      held.set('stale write')
      held.insert('stale insert')
      expect(first.get()).toBe('')
      expect(first.insert).not.toHaveBeenCalled()
      expect(insertIntoAgentEditor(id, 'new draft')).toBe('inserted')
      expect(replacement.get()).toBe('new draft')
    }
    finally {
      releaseReplacement()
    }
  })

  it('follows a ref that becomes read-only after registration', () => {
    const insert = vi.fn()
    let writable = true
    registerEditorRef('flip', makeRef({
      insert,
      writable: () => writable,
    }))
    try {
      getEditorRef('flip')?.insert('a')
      writable = false
      // The SAME handle, taken while the editor still accepted input, must stop
      // writing once it does not -- a caller can hold one across the change.
      const held = getEditorRef('flip')
      held?.insert('b')
      expect(insert).toHaveBeenCalledTimes(1)
      expect(insert).toHaveBeenCalledWith('a')
    }
    finally {
      unregisterEditorRef('flip')
    }
  })

  it('scopes getEditorRef reactivity per agentId so unrelated registrations do not fan out', () => {
    const runsA = vi.fn()
    const runsB = vi.fn()
    let dispose!: () => void
    createRoot((d) => {
      dispose = d
      const memoA = createMemo(() => {
        runsA()
        return getEditorRef('agent-a')
      })
      const memoB = createMemo(() => {
        runsB()
        return getEditorRef('agent-b')
      })
      expect(memoA()).toBeUndefined()
      expect(memoB()).toBeUndefined()
      expect(runsA).toHaveBeenCalledTimes(1)
      expect(runsB).toHaveBeenCalledTimes(1)

      const releaseA = registerEditorRef('agent-a', writableRef())
      expect(memoA()).toBeDefined()
      expect(memoB()).toBeUndefined()
      expect(runsA).toHaveBeenCalledTimes(2)
      expect(runsB).toHaveBeenCalledTimes(1)

      releaseA()
      expect(memoA()).toBeUndefined()
      expect(memoB()).toBeUndefined()
      expect(runsA).toHaveBeenCalledTimes(3)
      expect(runsB).toHaveBeenCalledTimes(1)
    })
    dispose()
  })
})

describe('inline caret insert, prepend, composerMode, and side-question helpers', () => {
  it('calls ref.insert on mounted inline insert and ref.prepend on mounted prepend', () => {
    const insert = vi.fn()
    const prepend = vi.fn()
    const focus = vi.fn()
    const release = registerEditorRef('ag-inline', writableRef({
      insert,
      prepend,
      focus,
      composerMode: () => 'message',
    }))
    try {
      expect(getEditorRef('ag-inline')?.composerMode?.()).toBe('message')
      expect(insertIntoAgentEditor('ag-inline', '[app.ts](leapmux:file/app.ts)', 'inline')).toBe('inserted')
      expect(insert).toHaveBeenCalledExactlyOnceWith('[app.ts](leapmux:file/app.ts)')
      expect(prependToAgentEditor('ag-inline', '/review ')).toBe('inserted')
      expect(prepend).toHaveBeenCalledExactlyOnceWith('/review ')
      expect(focus).toHaveBeenCalledTimes(2)
    }
    finally {
      release()
    }
  })

  it('refuses a rejected inline edit and leaves the destination unfocused', () => {
    const focus = vi.fn()
    const release = registerEditorRef('refusal', writableRef({ insert: () => false, focus }))
    try {
      expect(insertIntoAgentEditor('refusal', 'mention', 'inline')).toBe('refused')
      expect(focus).not.toHaveBeenCalled()
    }
    finally {
      release()
    }
  })

  it('rejects direct skill prepends to control replies and queue edits', () => {
    for (const mode of ['control', 'queue-edit'] as const) {
      const prepend = vi.fn()
      const release = registerEditorRef('guard', writableRef({ composerMode: () => mode, prepend }))
      try {
        expect(prependToAgentEditor('guard', '/run ')).toBe('refused')
        expect(prepend).not.toHaveBeenCalled()
      }
      finally {
        release()
      }
    }
  })

  it('queues prepend for an unmounted editor and prepends ahead of restored draft text on mount', () => {
    expect(prependToAgentEditor('ag-unmounted', '/review ')).toBe('queued')
    let draft = 'check auth.ts'
    const ref = writableRef({
      get: () => draft,
      set: (v) => {
        draft = v
      },
    })
    const release = registerEditorRef('ag-unmounted', ref)
    try {
      expect(draft).toBe('/review check auth.ts')
    }
    finally {
      release()
    }
  })

  it('opens side-question immediately when mounted and flushes queued side-question on mount', () => {
    const openSideQuestion = vi.fn()
    expect(openAgentSideQuestion('ag-sq', 'why?')).toBe(true)
    const release = registerEditorRef('ag-sq', writableRef({ openSideQuestion }))
    try {
      expect(openSideQuestion).toHaveBeenCalledExactlyOnceWith('why?')
      expect(openAgentSideQuestion('ag-sq', 'second')).toBe(true)
      expect(openSideQuestion).toHaveBeenCalledTimes(2)
      expect(openSideQuestion).toHaveBeenLastCalledWith('second')
    }
    finally {
      release()
    }
  })
})
