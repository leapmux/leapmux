import { batch, createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createManualFrames } from '~/test-support/manualFrames'
import { createInlineRenameSession } from './inlineRenameSession'

interface Item {
  id: string
  label: string
  renamable?: boolean
}

function createHarness(initialItems: Item[], opts?: {
  onCommit?: (item: Item, nextTitle: string) => void
  registerEditing?: (isEditing: () => boolean) => (() => void) | void
}) {
  const onCommit = opts?.onCommit ?? vi.fn()
  const [items, setItems] = createSignal(initialItems)
  let dispose!: () => void
  let session!: ReturnType<typeof createInlineRenameSession<Item>>
  const host = document.createElement('div')
  document.body.appendChild(host)

  createRoot((d) => {
    dispose = d
    session = createInlineRenameSession<Item>({
      keyOf: item => item.id,
      labelOf: item => item.label,
      lookup: key => items().find(i => i.id === key),
      canRename: item => item.renamable !== false,
      onCommit,
      ...(opts?.registerEditing ? { registerEditing: opts.registerEditing } : {}),
    })
  })

  const mountInput = () => {
    const input = document.createElement('input')
    input.type = 'text'
    input.value = session.editingValue()
    input.addEventListener('focus', () => session.onInputFocus())
    host.appendChild(input)
    let cleanupInput!: () => void
    createRoot((d) => {
      cleanupInput = d
      session.bindInput(input)
    })
    return {
      input,
      unmountInput: () => {
        cleanupInput()
        input.remove()
      },
    }
  }

  return {
    session,
    onCommit,
    setItems,
    mountInput,
    cleanup: () => {
      dispose()
      host.remove()
    },
  }
}

describe('createInlineRenameSession', () => {
  afterEach(() => {
    vi.useRealTimers()
    document.body.innerHTML = ''
  })

  it('registers editing state and deregisters on dispose', () => {
    let reader: (() => boolean) | undefined
    const deregister = vi.fn(() => {
      reader = undefined
    })
    const h = createHarness([{ id: 'a', label: 'Alpha' }], {
      registerEditing: (fn) => {
        reader = fn
        return deregister
      },
    })

    expect(reader?.()).toBe(false)
    h.session.startEditing({ id: 'a', label: 'Alpha' })
    expect(reader?.()).toBe(true)

    h.session.cancelEdit()
    expect(reader?.()).toBe(false)

    h.cleanup()
    expect(deregister).toHaveBeenCalledOnce()
    expect(reader).toBeUndefined()
  })

  it('refuses non-renamable items and preserves in-progress edits on repeated startEditing for the same key', () => {
    const h = createHarness([
      { id: 'a', label: 'Alpha', renamable: true },
      { id: 'f', label: 'readme.md', renamable: false },
    ])
    try {
      expect(h.session.startEditing({ id: 'f', label: 'readme.md', renamable: false })).toBe(false)
      expect(h.session.editingKey()).toBeNull()

      expect(h.session.startEditing({ id: 'a', label: 'Alpha' })).toBe(true)
      h.session.setEditingValue('Typing...')
      expect(h.session.startEditing({ id: 'a', label: 'Alpha' })).toBe(true)
      expect(h.session.editingValue()).toBe('Typing...')
    }
    finally {
      h.cleanup()
    }
  })

  it('commits trimmed changed titles and skips empty or unchanged titles', () => {
    const onCommit = vi.fn()
    const h = createHarness([{ id: 'a', label: 'Alpha' }], { onCommit })
    try {
      h.session.startEditing({ id: 'a', label: 'Alpha' })
      h.session.setEditingValue('   ')
      h.session.commitEdit({ id: 'a', label: 'Alpha' })
      expect(onCommit).not.toHaveBeenCalled()

      h.session.startEditing({ id: 'a', label: 'Alpha' })
      h.session.setEditingValue('  Alpha  ')
      h.session.commitEdit({ id: 'a', label: 'Alpha' })
      expect(onCommit).not.toHaveBeenCalled()

      h.session.startEditing({ id: 'a', label: 'Alpha' })
      h.session.setEditingValue('  Beta  ')
      // Committing for a different key is a no-op and leaves the active edit open.
      h.session.commitEdit({ id: 'b', label: 'Other' })
      expect(onCommit).not.toHaveBeenCalled()
      expect(h.session.editingKey()).toBe('a')

      h.session.commitEdit({ id: 'a', label: 'Alpha' })
      expect(onCommit).toHaveBeenCalledExactlyOnceWith({ id: 'a', label: 'Alpha' }, 'Beta')
      expect(h.session.editingKey()).toBeNull()
    }
    finally {
      h.cleanup()
    }
  })

  it('ignores bare blur and pre-caret focusin, then commits on outside pointerdown or post-caret focusin', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const onCommit = vi.fn()
    const h = createHarness([{ id: 'a', label: 'Alpha' }], { onCommit })
    try {
      h.session.startEditing({ id: 'a', label: 'Alpha' })
      const { input } = h.mountInput()
      h.session.setEditingValue('Renamed')

      // Bare blur must not commit.
      input.dispatchEvent(new FocusEvent('blur'))
      expect(h.session.editingKey()).toBe('a')
      expect(onCommit).not.toHaveBeenCalled()

      // focusin before the deferred frame focuses the input (closing popover) must not commit.
      document.body.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(h.session.editingKey()).toBe('a')
      expect(onCommit).not.toHaveBeenCalled()

      // pointerdown inside the input must not commit.
      input.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      expect(h.session.editingKey()).toBe('a')

      // Once the animation frame focuses the input, focusin outside commits.
      frames.runFrames()
      expect(document.activeElement).toBe(input)
      document.body.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
      expect(onCommit).toHaveBeenCalledExactlyOnceWith({ id: 'a', label: 'Alpha' }, 'Renamed')
      expect(h.session.editingKey()).toBeNull()

      // pointerdown outside commits even before caret arrival.
      h.session.startEditing({ id: 'a', label: 'Alpha' })
      h.mountInput()
      h.session.setEditingValue('Pointer Commit')
      document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      expect(onCommit).toHaveBeenCalledTimes(2)
      expect(onCommit).toHaveBeenLastCalledWith({ id: 'a', label: 'Alpha' }, 'Pointer Commit')
      expect(h.session.editingKey()).toBeNull()
    }
    finally {
      h.cleanup()
      vi.unstubAllGlobals()
    }
  })

  it('cancels editing immediately when the edited item vanishes from lookup', () => {
    const onCommit = vi.fn()
    let isEditing: (() => boolean) | undefined
    const h = createHarness([{ id: 'a', label: 'Alpha' }], {
      onCommit,
      registerEditing: (fn) => {
        isEditing = fn
      },
    })
    try {
      h.session.startEditing({ id: 'a', label: 'Alpha' })
      h.mountInput()
      h.session.setEditingValue('Orphan')
      expect(isEditing?.()).toBe(true)

      h.setItems([])
      expect(h.session.editingKey()).toBeNull()
      expect(isEditing?.()).toBe(false)

      document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
      expect(onCommit).not.toHaveBeenCalled()
    }
    finally {
      h.cleanup()
    }
  })

  it('focuses and selects the mounted input synchronously when focusSync is true and falls back to the next frame when batched', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const h = createHarness([{ id: 'a', label: 'Alpha' }])
    try {
      const { input, unmountInput } = h.mountInput()
      input.value = 'Alpha'
      // Even before any animation frame runs, focusSync focuses and selects immediately.
      h.session.startEditing({ id: 'a', label: 'Alpha' }, { focusSync: true })
      expect(document.activeElement).toBe(input)
      expect(input.selectionStart).toBe(0)
      expect(input.selectionEnd).toBe('Alpha'.length)

      // Unmounting before the deferred frame cancels the scheduled focus callback.
      h.session.cancelEdit()
      unmountInput()
      h.session.startEditing({ id: 'a', label: 'Alpha' })
      const second = h.mountInput()
      const focusSpy = vi.spyOn(second.input, 'focus')
      second.unmountInput()
      frames.runFrames()
      expect(focusSpy).not.toHaveBeenCalled()

      // When focusSync opens inside a batch before the input connects, the rAF fallback still focuses it.
      h.session.cancelEdit()
      let batchedInput!: HTMLInputElement
      batch(() => {
        h.session.startEditing({ id: 'a', label: 'Alpha' }, { focusSync: true })
        batchedInput = h.mountInput().input
      })
      expect(document.activeElement).not.toBe(batchedInput)
      frames.runFrames()
      expect(document.activeElement).toBe(batchedInput)
    }
    finally {
      h.cleanup()
      vi.unstubAllGlobals()
    }
  })
})
