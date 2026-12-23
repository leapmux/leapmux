import type { Editor } from '@milkdown/core'
import { defaultValueCtx, Editor as EditorImpl, editorViewCtx, rootCtx, serializerCtx } from '@milkdown/core'
import { commonmark } from '@milkdown/preset-commonmark'
import { gfm } from '@milkdown/preset-gfm'
import { AllSelection, TextSelection } from '@milkdown/prose/state'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPlaceholderPlugin, createSelectAllPlugin, createSendOnEnterPlugin, createTabKeyPlugin } from './keyboardPlugins'

/**
 * Unit tests for `createTabKeyPlugin` exercising every branch of the keyboard
 * handler against a real Milkdown editor mounted in jsdom.
 */

let editor: Editor | undefined
let host: HTMLDivElement | undefined

afterEach(async () => {
  await editor?.destroy()
  editor = undefined
  host?.remove()
  host = undefined
})

async function makeEditor(initialMarkdown: string, togglePlanMode?: () => void) {
  host = document.createElement('div')
  document.body.appendChild(host)

  editor = await EditorImpl.make()
    .config((ctx) => {
      ctx.set(rootCtx, host!)
      ctx.set(defaultValueCtx, initialMarkdown)
    })
    .use(commonmark)
    .use(gfm)
    .use(createTabKeyPlugin({
      getOnTogglePlanMode: () => togglePlanMode,
    }))
    .create()
  return editor
}

function setSelectionAt(pos: number) {
  editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    const $pos = view.state.doc.resolve(Math.min(pos, view.state.doc.content.size))
    view.dispatch(view.state.tr.setSelection(TextSelection.near($pos)))
  })
}

/** Send Tab to the plugins and the keymaps. False means that the browser gets it. */
function dispatchTab(shift = false): boolean | undefined {
  return editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    const event = new KeyboardEvent('keydown', {
      key: 'Tab',
      shiftKey: shift,
      bubbles: true,
      cancelable: true,
    })
    return view.someProp('handleKeyDown', f => f(view, event)) ?? false
  })
}

function getMarkdown(): string {
  let md = ''
  editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    const serializer = ctx.get(serializerCtx)
    md = serializer(view.state.doc)
  })
  return md
}

function getDoc(): { topNodeName: string, level?: number, html: string } {
  let topNodeName = ''
  let level: number | undefined
  let html = ''
  editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    const first = view.state.doc.firstChild
    topNodeName = first?.type.name ?? ''
    level = first?.attrs.level as number | undefined
    html = view.dom.innerHTML
  })
  return {
    topNodeName,
    ...(level !== undefined
      ? { level }
      : {}),
    html,
  }
}

describe('tab key plugin — Shift+Tab', () => {
  it.each([
    ['a paragraph', 'hello'],
    ['a heading', '## title'],
    ['a list item', '- a\n  - b'],
    ['a quote', '> quoted'],
    ['a code block', '```\n    code\n```'],
    ['a table', '| a |\n| - |'],
  ])('toggles the plan mode and changes nothing in %s', async (_name, markdown) => {
    const togglePlanMode = vi.fn()
    await makeEditor(markdown, togglePlanMode)
    const before = getMarkdown()
    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      view.dispatch(view.state.tr.setSelection(TextSelection.atEnd(view.state.doc)))
    })
    dispatchTab(true)
    expect(togglePlanMode).toHaveBeenCalledOnce()
    expect(getMarkdown()).toBe(before)
  })

  it('leaves the key to Milkdown and the browser without a plan mode', async () => {
    await makeEditor('hello')
    setSelectionAt(1)
    expect(dispatchTab(true)).toBe(false)
  })
})

describe('tab key plugin — paragraph', () => {
  it('leaves Tab to the browser, which moves the focus', async () => {
    await makeEditor('hello')
    setSelectionAt(1)
    expect(dispatchTab()).toBe(false)
    expect(getDoc().topNodeName).toBe('paragraph')
  })
})

describe('tab key plugin — heading', () => {
  it('tab on H1 promotes to H2', async () => {
    await makeEditor('# title')
    setSelectionAt(1)
    dispatchTab()
    expect(getDoc().level).toBe(2)
  })

  it('tab on H6 stays at H6 (clamped)', async () => {
    await makeEditor('###### deepest')
    setSelectionAt(1)
    dispatchTab()
    expect(getDoc().level).toBe(6)
  })
})

/**
 * Locate a position inside the first paragraph that contains the given text
 * substring. Used to put the cursor on a specific list item / blockquote line
 * without relying on hard-coded offsets that vary between Milkdown versions.
 */
function selectInsideText(needle: string) {
  editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    let target = -1
    view.state.doc.descendants((node, pos) => {
      if (target !== -1)
        return false
      if (node.isTextblock && node.textContent.includes(needle)) {
        const offset = node.textContent.indexOf(needle)
        target = pos + 1 + offset + 1
        return false
      }
      return true
    })
    if (target === -1)
      throw new Error(`could not find textblock containing "${needle}"`)
    const $pos = view.state.doc.resolve(target)
    view.dispatch(view.state.tr.setSelection(TextSelection.near($pos)))
  })
}

describe('tab key plugin — list items', () => {
  it('tab indents a bullet list item one level (sinkListItem)', async () => {
    await makeEditor('- item 1\n- item 2')
    selectInsideText('item 2')
    dispatchTab()

    const md = getMarkdown()
    // After indenting, item 2 becomes a nested list under item 1. Milkdown's
    // serializer may emit `-` or `*` for the inner marker; accept either.
    expect(md).toMatch(/[-*]\s+item 1\n\s+[-*]\s+item 2/)
  })

  it('shift+Tab on a nested bullet list item lifts it back out', async () => {
    await makeEditor('- item 1\n  - nested')
    selectInsideText('nested')
    dispatchTab(true)

    const md = getMarkdown()
    // After lifting, "nested" must no longer be indented under "item 1".
    expect(md).not.toMatch(/\n\s{2,}[-*]\s+nested/)
    // Both list items should appear at top-level (with either bullet marker).
    expect(md).toMatch(/[-*]\s+item 1/)
    expect(md).toMatch(/[-*]\s+nested/)
  })
})

describe('tab key plugin — blockquote', () => {
  it('tab inside a blockquote nests it deeper', async () => {
    await makeEditor('> quoted')
    // Position cursor inside the blockquote text.
    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      // Blockquote starts at 0, paragraph inside at 1, text at 2.
      const $pos = view.state.doc.resolve(3)
      view.dispatch(view.state.tr.setSelection(TextSelection.near($pos)))
    })

    dispatchTab()

    const html = getDoc().html
    expect(html).toContain('<blockquote>')
    // Two nested blockquotes.
    expect((html.match(/<blockquote>/g) ?? []).length).toBeGreaterThanOrEqual(2)
  })
})

describe('tab key plugin — code block', () => {
  it('tab at column 0 inserts spaces to the next tab stop (2 spaces)', async () => {
    await makeEditor('```\n```')
    // Cursor inside the empty code block.
    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      // Code block at pos 0; text inside at pos 1.
      const $pos = view.state.doc.resolve(1)
      view.dispatch(view.state.tr.setSelection(TextSelection.near($pos)))
    })

    dispatchTab()

    const md = getMarkdown()
    // Two spaces inserted on the empty line inside the fence.
    expect(md).toContain('```\n  \n```')
  })
})

describe('tab key plugin — modifier guards', () => {
  it('cmd+Tab is ignored', async () => {
    const onShift = vi.fn()
    await makeEditor('hello', onShift)
    setSelectionAt(1)

    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      const event = new KeyboardEvent('keydown', {
        key: 'Tab',
        metaKey: true,
        bubbles: true,
        cancelable: true,
      })
      view.someProp('handleKeyDown', f => f(view, event))
    })

    // No transformation — paragraph stays a paragraph.
    expect(getDoc().topNodeName).toBe('paragraph')
    expect(onShift).not.toHaveBeenCalled()
  })

  it('ctrl+Shift+Tab is ignored', async () => {
    const onShift = vi.fn()
    await makeEditor('hello', onShift)
    setSelectionAt(1)

    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      const event = new KeyboardEvent('keydown', {
        key: 'Tab',
        ctrlKey: true,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      view.someProp('handleKeyDown', f => f(view, event))
    })

    expect(getDoc().topNodeName).toBe('paragraph')
    expect(onShift).not.toHaveBeenCalled()
  })

  it('non-Tab key is a no-op', async () => {
    await makeEditor('hello')
    setSelectionAt(1)

    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      const event = new KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true })
      view.someProp('handleKeyDown', f => f(view, event))
    })

    expect(getDoc().topNodeName).toBe('paragraph')
  })
})

async function makeSelectAllEditor(initialMarkdown: string) {
  host = document.createElement('div')
  document.body.appendChild(host)

  editor = await EditorImpl.make()
    .config((ctx) => {
      ctx.set(rootCtx, host!)
      ctx.set(defaultValueCtx, initialMarkdown)
    })
    .use(createSelectAllPlugin())
    .use(commonmark)
    .use(gfm)
    .create()
  return editor
}

function dispatchSelectAll(modifier: 'meta' | 'ctrl' = 'meta') {
  let handled = false
  editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    const event = new KeyboardEvent('keydown', {
      key: 'a',
      metaKey: modifier === 'meta',
      ctrlKey: modifier === 'ctrl',
      bubbles: true,
      cancelable: true,
    })
    handled = view.someProp('handleKeyDown', f => f(view, event)) ?? false
  })
  return handled
}

function getSelection() {
  let info: { type: string, from: number, to: number, docSize: number } | undefined
  editor?.action((ctx) => {
    const view = ctx.get(editorViewCtx)
    const sel = view.state.selection
    info = {
      type: sel instanceof AllSelection
        ? 'all'
        : sel instanceof TextSelection
          ? 'text'
          : 'other',
      from: sel.from,
      to: sel.to,
      docSize: view.state.doc.content.size,
    }
  })
  if (!info)
    throw new Error('editor not ready')
  return info
}

describe('select-all plugin', () => {
  it('cmd+a produces a TextSelection (not the default AllSelection)', async () => {
    await makeSelectAllEditor('hello')
    const handled = dispatchSelectAll('meta')

    expect(handled).toBe(true)
    const sel = getSelection()
    expect(sel.type).toBe('text')
  })

  it('ctrl+a also produces a TextSelection', async () => {
    await makeSelectAllEditor('hello')
    const handled = dispatchSelectAll('ctrl')

    expect(handled).toBe(true)
    expect(getSelection().type).toBe('text')
  })

  it('the resulting TextSelection covers all text content including a code block', async () => {
    await makeSelectAllEditor('before\n\n```\ncode\n```\n\nafter')
    dispatchSelectAll('meta')

    const sel = getSelection()
    expect(sel.type).toBe('text')
    // First textblock content starts at position 1 (just inside the opening
    // <p>), last textblock content ends at docSize - 1.
    expect(sel.from).toBe(1)
    expect(sel.to).toBe(sel.docSize - 1)
  })

  it('cmd+shift+a is not intercepted (passes through to default handlers)', async () => {
    await makeSelectAllEditor('hello')
    let handled = false
    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      const event = new KeyboardEvent('keydown', {
        key: 'a',
        metaKey: true,
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      })
      handled = view.someProp('handleKeyDown', f => f(view, event)) ?? false
    })

    expect(handled).toBe(false)
  })

  it('plain "a" is not intercepted', async () => {
    await makeSelectAllEditor('hello')
    let handled = false
    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      const event = new KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true })
      handled = view.someProp('handleKeyDown', f => f(view, event)) ?? false
    })

    expect(handled).toBe(false)
  })

  it('cmd+a on an empty document is a no-op', async () => {
    await makeSelectAllEditor('')
    const handled = dispatchSelectAll('meta')

    expect(handled).toBe(false)
  })
})

/**
 * The disabled placeholder is caller-supplied: a read-only subagent transcript
 * must say so rather than blame a lost connection it never had. Asserted
 * against a real mounted editor's rendered `data-placeholder`, so the test
 * fails if the plugin stops consulting the ref.
 */
describe('createPlaceholderPlugin disabled text', () => {
  async function placeholderAttr(opts: {
    disabled: boolean
    disabledPlaceholder?: string
  }): Promise<string | null> {
    host = document.createElement('div')
    document.body.appendChild(host)
    editor = await EditorImpl.make()
      .config((ctx) => {
        ctx.set(rootCtx, host!)
        ctx.set(defaultValueCtx, '')
      })
      .use(commonmark)
      .use(createPlaceholderPlugin({
        getDisabled: () => opts.disabled,
        getPlaceholder: () => 'Send a message…',
        getDisabledPlaceholder: () => opts.disabledPlaceholder ?? '',
      }))
      .create()
    return host.querySelector('[data-placeholder]')?.getAttribute('data-placeholder') ?? null
  }

  it('renders the caller-supplied reason while disabled', async () => {
    expect(await placeholderAttr({
      disabled: true,
      disabledPlaceholder: 'This subagent doesn\'t accept messages.',
    })).toBe('This subagent doesn\'t accept messages.')
  })

  // The plugin applies no default of its own -- the composer resolves one
  // reason and hands the resolved string down. Asserting a fallback here would
  // only re-check the `??` in this file's own helper.
  it('renders whatever the caller resolved, including an empty reason', async () => {
    expect(await placeholderAttr({ disabled: true })).toBe('')
  })

  it('renders the normal placeholder while enabled', async () => {
    expect(await placeholderAttr({
      disabled: false,
      disabledPlaceholder: 'This subagent doesn\'t accept messages.',
    })).toBe('Send a message…')
  })
})

describe('createSendOnEnterPlugin', () => {
  async function makeSendEditor(mode: 'enter-sends' | 'cmd-enter-sends', disabled = false) {
    host = document.createElement('div')
    document.body.appendChild(host)
    const onSend = vi.fn()
    editor = await EditorImpl.make()
      .config((ctx) => {
        ctx.set(rootCtx, host!)
        ctx.set(defaultValueCtx, 'hello')
      })
      .use(commonmark)
      .use(createSendOnEnterPlugin({
        getDisabled: () => disabled,
        getEnterMode: () => mode,
        onSend,
      }))
      .create()
    return onSend
  }

  /** Press Enter with the modifiers, and report whether a plugin handled it. */
  function pressEnter(modifiers: { altKey?: boolean, ctrlKey?: boolean, metaKey?: boolean, shiftKey?: boolean, isComposing?: boolean, keyCode?: number } = {}): boolean {
    let handled = false
    editor?.action((ctx) => {
      const view = ctx.get(editorViewCtx)
      const event = new KeyboardEvent('keydown', {
        key: 'Enter',
        bubbles: true,
        cancelable: true,
        ...modifiers,
      })
      handled = view.someProp('handleKeyDown', f => f(view, event)) ?? false
    })
    return handled
  }

  it.each([
    ['Enter', {}, 'primary'],
    [
      'Alt+Enter',
      { altKey: true },
      'alternate',
    ],
  ] as const)('sends %s as the %s chord when Enter sends', async (_name, modifiers, chord) => {
    const onSend = await makeSendEditor('enter-sends')
    expect(pressEnter(modifiers)).toBe(true)
    expect(onSend).toHaveBeenCalledExactlyOnceWith(chord)
  })

  it.each([
    [
      'Cmd+Enter',
      { metaKey: true },
      'primary',
    ],
    [
      'Ctrl+Enter',
      { ctrlKey: true },
      'primary',
    ],
    [
      'Cmd+Alt+Enter',
      { metaKey: true, altKey: true },
      'alternate',
    ],
    [
      'Ctrl+Alt+Enter',
      { ctrlKey: true, altKey: true },
      'alternate',
    ],
  ] as const)('sends %s as the %s chord when Cmd/Ctrl+Enter sends', async (_name, modifiers, chord) => {
    const onSend = await makeSendEditor('cmd-enter-sends')
    expect(pressEnter(modifiers)).toBe(true)
    expect(onSend).toHaveBeenCalledExactlyOnceWith(chord)
  })

  it.each([
    [
      'enter-sends',
      'Shift+Enter',
      { shiftKey: true },
    ],
    [
      'enter-sends',
      'Cmd+Enter',
      { metaKey: true },
    ],
    ['cmd-enter-sends', 'Enter', {}],
    [
      'cmd-enter-sends',
      'Alt+Enter',
      { altKey: true },
    ],
  ] as const)('leaves %s mode\'s %s to the editor', async (mode, _name, modifiers) => {
    const onSend = await makeSendEditor(mode)
    pressEnter(modifiers)
    expect(onSend).not.toHaveBeenCalled()
  })

  it('sends nothing while the editor is disabled', async () => {
    const onSend = await makeSendEditor('enter-sends', true)
    // The editor's own Enter keymap still splits the block, so whether a
    // plugin handled the key says nothing here. Only the send spy does.
    pressEnter()
    expect(onSend).not.toHaveBeenCalled()
  })

  it('sends nothing during IME composition', async () => {
    const onSend = await makeSendEditor('enter-sends')
    pressEnter({ isComposing: true })
    pressEnter({ keyCode: 229 })
    expect(onSend).not.toHaveBeenCalled()
  })
})
