import { describe, expect, it } from 'vitest'
import { makeEditorAtCaret, outlineAtCaret, pressKey } from '~/test-support/milkdownEditor'
import { createListItemEnterPlugin } from './inputPlugins'

describe('createListItemEnterPlugin', () => {
  const plugin = (enterMode: 'enter-sends' | 'cmd-enter-sends' = 'cmd-enter-sends') =>
    createListItemEnterPlugin({
      getEnterMode: () => enterMode,
    })

  it.each([
    ['the last item', '- a\n- ^', 'ul(li(p(a))) p(^)'],
    ['the only item', '- ^', 'p(^)'],
    ['the first item', '- ^\n- b', 'p(^) ul(li(p(b)))'],
    ['a middle item', '- a\n- ^\n- c', 'ul(li(p(a))) p(^) ul(li(p(c)))'],
    ['a middle ordered item', '1. a\n2. ^\n3. c', 'ol(li(p(a))) p(^) ol(li(p(c)))'],
    ['a middle task', '- [ ] a\n- [ ] ^\n- [ ] c', 'ul(li(p(a))) p(^) ul(li(p(c)))'],
    ['a middle item in a quote', '> - a\n> - ^\n> - c', 'quote(ul(li(p(a))) p(^) ul(li(p(c))))'],
    ['a middle item with a nested list', '- a\n- ^\n  - c\n- d', 'ul(li(p(a))) p(^) ul(li(p(c)) li(p(d)))'],
    ['a middle item with a nested list of another kind', '- a\n- ^\n  1. c\n- d', 'ul(li(p(a))) p(^) ol(li(p(c))) ul(li(p(d)))'],
    ['the last item with a nested list', '- a\n- ^\n  - c', 'ul(li(p(a))) p(^) ul(li(p(c)))'],
    ['an item with a code block', '- a\n- ^\n\n  ```\n  c\n  ```\n- d', 'ul(li(p(a))) p(^) pre(c) ul(li(p(d)))'],
  ])('ends the list at %s', async (_name, markdown, expected) => {
    const { view } = await makeEditorAtCaret(markdown, plugin())
    expect(pressKey(view, 'Enter')).toBe(true)
    expect(outlineAtCaret(view)).toBe(expected)
  })

  it.each([
    ['the last nested item', '- a\n  - b\n  - ^', 'ul(li(p(a) ul(li(p(b)))) li(p(^)))'],
    ['a middle nested item', '- a\n  - b\n  - ^\n  - d', 'ul(li(p(a) ul(li(p(b)))) li(p(^) ul(li(p(d)))))'],
    ['the only nested item', '- a\n  - ^\n- c', 'ul(li(p(a)) li(p(^)) li(p(c)))'],
  ])('moves %s out by one level', async (_name, markdown, expected) => {
    const { view } = await makeEditorAtCaret(markdown, plugin())
    expect(pressKey(view, 'Enter')).toBe(true)
    expect(outlineAtCaret(view)).toBe(expected)
  })

  it('splits an item that has text', async () => {
    const { view } = await makeEditorAtCaret('- a\n- b^\n- c', plugin())
    pressKey(view, 'Enter')
    expect(outlineAtCaret(view)).toBe('ul(li(p(a)) li(p(b)) li(p(^)) li(p(c)))')
  })

  it('starts a new item from an empty last paragraph of an item', async () => {
    const { view } = await makeEditorAtCaret('- a\n\n  ^\n- c', plugin())
    pressKey(view, 'Enter')
    expect(outlineAtCaret(view)).toBe('ul(li(p(a)) li(p(^)) li(p(c)))')
  })

  it.each([
    { shiftKey: true },
    { metaKey: true },
    { ctrlKey: true },
  ])('leaves the item alone for %o', async (modifiers) => {
    const { view } = await makeEditorAtCaret('- a\n- ^\n- c', plugin())
    pressKey(view, 'Enter', modifiers)
    expect(outlineAtCaret(view)).toMatch(/^ul\(li\(p\(a\)\) li\([^\n\r\u2028\u2029^]*\^.*\) li\(p\(c\)\)\)$/)
  })
})
