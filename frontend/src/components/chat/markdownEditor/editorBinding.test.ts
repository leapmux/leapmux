import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, onTestFinished, vi } from 'vitest'
import { createEditorBinding } from './editorBinding'

/** Binds a fake document. The reader keeps the empty lines around the text, and the content reference drops them. */
function bind(initial: string | undefined, documentText = initial ?? '') {
  const [value, setValue] = createSignal(initial)
  const onChange = vi.fn((text: string) => void setValue(text))
  let text = documentText
  const binding = createRoot((dispose) => {
    onTestFinished(dispose)
    return createEditorBinding({ value, onChange })
  })
  const set = vi.fn((next: string) => {
    text = next
    // A real document reports every change, also one that the host made.
    binding.onDocChange()
    return true
  })
  // Each reader exports the whole document, which costs more for a longer text.
  const exports = vi.fn(() => text)
  const mount = () => {
    binding.readRef(exports)
    binding.contentRef(() => exports().trim(), set)
  }
  const type = (next: string) => {
    text = next
    binding.onDocChange()
  }
  return { binding, mount, type, set, setValue, onChange, exports, text: () => text }
}

describe('createEditorBinding', () => {
  it('reports each new text once, also when the editor reports again while it goes away', () => {
    const f = bind('')
    f.mount()
    f.type('Why?')
    // The late listener, and the last report of an editor that unmounts.
    f.binding.onMarkdownChange()
    f.binding.onMarkdownChange()
    expect(f.onChange.mock.calls).toEqual([['Why?']])
  })

  it('reports nothing for a text that nobody changed', () => {
    const f = bind('A saved text.')
    f.mount()
    f.binding.onMarkdownChange()
    expect(f.onChange).not.toHaveBeenCalled()
  })

  it('reports nothing before the document is known, and then the text that the user typed meanwhile', () => {
    const f = bind('', 'Typed early')
    f.binding.onMarkdownChange()
    expect(f.onChange).not.toHaveBeenCalled()
    f.mount()
    expect(f.onChange.mock.calls).toEqual([['Typed early']])
  })

  it('puts a text of the host into the document without an echo, and reports the next change', () => {
    const f = bind('')
    f.mount()
    f.setValue('From another editor')
    expect(f.text()).toBe('From another editor')
    f.binding.onMarkdownChange()
    expect(f.onChange).not.toHaveBeenCalled()
    f.type('')
    expect(f.onChange.mock.calls).toEqual([['']])
  })

  it('keeps the empty lines that the user typed', () => {
    const f = bind('')
    f.mount()
    f.type('Line\n\n')
    expect(f.onChange).toHaveBeenLastCalledWith('Line\n\n')
    expect(f.set).not.toHaveBeenCalled()
  })

  it('exports the document once for a change', () => {
    const f = bind('')
    f.mount()
    f.exports.mockClear()
    f.type('Why?')
    expect(f.exports).toHaveBeenCalledOnce()
  })
})
