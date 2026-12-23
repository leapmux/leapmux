import type { Editor } from '@milkdown/core'
import type { EditorView } from '@milkdown/prose/view'
import type { CaretLine, CaretScenario, CaretStep, VisibleLine } from '~/test-support/codeSpanCaret'
import { Editor as EditorImpl, editorViewCtx, rootCtx } from '@milkdown/core'
import { commonmark } from '@milkdown/preset-commonmark'
import { TextSelection } from '@milkdown/prose/state'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { applyCaretStep, ARROW_KEYS, describeCaretSteps, touchedCharacter, turnAtEachStop, typeAtEachStop, typeOnTheWay, visibleLine } from '~/test-support/codeSpanCaret'
import { touchedCharacterAtCodeSpan } from './codeSpanCaretPlugin'
import { createCodeSpanEscapePlugin, createFormatResetPlugin, makeInlineCodeInclusive } from './keyboardPlugins'

/**
 * The caret at the boundaries of a code span, against a real Milkdown editor. The
 * scenarios are those of tests/e2e/markdown-editor-code-span.spec.ts, which CI does
 * not run. A step that the plugin leaves to the browser moves the caret here by one
 * character, because no DOM of a unit test moves a caret on an arrow key.
 */

let editor: Editor
let host: HTMLDivElement
let view: EditorView

beforeAll(async () => {
  host = document.createElement('div')
  document.body.appendChild(host)
  editor = await EditorImpl.make()
    .config((ctx) => {
      ctx.set(rootCtx, host)
      makeInlineCodeInclusive(ctx)
    })
    .use(commonmark)
    .use(createCodeSpanEscapePlugin())
    .use(createFormatResetPlugin())
    .create()
  view = editor.action(ctx => ctx.get(editorViewCtx))
})

afterAll(async () => {
  await editor.destroy()
  host.remove()
})

/** Put `content` in the editor, with the caret at its end and outside a span that ends there. */
function setContent(content: string): void {
  const { schema } = view.state
  const texts = content.split('|').flatMap((text, index) => text === ''
    ? []
    : [
        schema.text(text, index % 2 === 1
          ? [
              schema.marks.inlineCode!.create(),
            ]
          : []),
      ])
  const paragraph = schema.nodes.paragraph!.create(null, texts)
  const tr = view.state.tr.replaceWith(0, view.state.doc.content.size, paragraph)
  tr.setSelection(TextSelection.atEnd(tr.doc))
  // The input rule of a code span leaves the caret outside the span in the same way.
  view.dispatch(tr.setStoredMarks([]))
}

function readLine(): VisibleLine {
  const { doc, selection } = view.state
  let content = ''
  doc.firstChild!.forEach((node) => {
    content += node.marks.some(mark => mark.type.name === 'inlineCode')
      ? `|${node.text}|`
      : node.text
  })
  return {
    content,
    beforeCaret: doc.textBetween(1, selection.from),
  }
}

/** Send a key to the plugins. False means that they leave the key to the browser. */
function isHandled(key: string): boolean {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
  return view.someProp('handleKeyDown', handle => handle(view, event)) ?? false
}

function perform(step: CaretStep): void {
  if ('type' in step) {
    for (const character of step.type) {
      const { from, to } = view.state.selection
      const insert = () => view.state.tr.insertText(character)
      if (!view.someProp('handleTextInput', handle => handle(view, from, to, character, insert)))
        view.dispatch(insert())
    }
    return
  }
  if (isHandled(step.press))
    return
  const { $from, from } = view.state.selection
  const target = step.press === 'ArrowLeft'
    ? from - (Array.from($from.nodeBefore?.text ?? '').at(-1)?.length ?? 0)
    : from + (Array.from($from.nodeAfter?.text ?? '')[0]?.length ?? 0)
  view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, target)))
}

function runScenario(scenario: CaretScenario): void {
  setContent(scenario.content)
  let line: CaretLine = `${scenario.content}^`
  scenario.steps.forEach((step, index) => {
    perform(step)
    line = applyCaretStep(line, step)
    const message = `${describeCaretSteps(scenario, index + 1)} gives ${line}`
    expect(readLine(), message).toEqual(visibleLine(line))
    expect(touchedCharacterAtCodeSpan(view.state), message).toBe(touchedCharacter(line))
  })
}

/** One title for each scenario, so that a failure shows its steps. */
function titled(scenarios: CaretScenario[]): [string, CaretScenario][] {
  return scenarios.map(scenario => [
    describeCaretSteps(scenario, scenario.steps.length),
    scenario,
  ])
}

describe('createCodeSpanEscapePlugin', () => {
  describe('types several characters at each stop', () => {
    it.each(titled(ARROW_KEYS.flatMap(key => typeAtEachStop('XYZ', key))))('follows %s', (_title, scenario) => runScenario(scenario))
  })

  describe('turns around at each stop', () => {
    it.each(titled(ARROW_KEYS.flatMap(key => turnAtEachStop('XY', key))))('follows %s', (_title, scenario) => runScenario(scenario))
  })

  describe('types at each stop on the way', () => {
    it.each(titled(['X', 'XYZ', ' X '].flatMap(typeOnTheWay)))('follows %s', (_title, scenario) => runScenario(scenario))
  })

  describe('after a deletion', () => {
    it.each([
      [
        'the whole line',
        '|ab|c',
        1,
        4,
        'XYZ^',
      ],
      [
        'a span at the start',
        '|ab|c',
        1,
        3,
        'XYZ^c',
      ],
      [
        'a span between text',
        'a|bc|d',
        2,
        4,
        'aXYZ^d',
      ],
      [
        'a span at the end',
        'a|bc|',
        2,
        4,
        'aXYZ^',
      ],
      [
        'a span of one emoji',
        'a|🙂|c',
        2,
        4,
        'aXYZ^c',
      ],
    ])('types plain text after it removes %s', (_name, content, from, to, line) => {
      setContent(content)
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, from, to)))
      view.dispatch(view.state.tr.deleteSelection())
      perform({ type: 'XYZ' })
      expect(readLine()).toEqual(visibleLine(line))
    })

    it('stays in a span that keeps a character', () => {
      setContent('a|bcd|e')
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 3, 5)))
      view.dispatch(view.state.tr.deleteSelection())
      perform({ type: 'XYZ' })
      expect(readLine()).toEqual(visibleLine('a|bXYZ^|e'))
    })

    it('keeps the mark while an input method composes again', () => {
      setContent('a|b|c')
      view.dispatch(view.state.tr.setSelection(TextSelection.create(view.state.doc, 2, 3)))
      view.dispatch(view.state.tr.deleteSelection().setMeta('composition', 1))
      perform({ type: '한' })
      expect(readLine()).toEqual(visibleLine('a|한^|c'))
    })
  })

  describe('after the input rule creates a span', () => {
    it('undoes the rule on Backspace outside the span', () => {
      setContent('a')
      perform({ type: '`bcd`' })
      expect(readLine().content).toBe('a|bcd|')
      expect(isHandled('Backspace')).toBe(true)
      expect(readLine().content).toBe('a`bcd`')
    })

    it('leaves Backspace to the browser after the caret moves into the span', () => {
      setContent('a')
      perform({ type: '`bcd`' })
      perform({ press: 'ArrowLeft' })
      expect(isHandled('Backspace')).toBe(false)
      expect(readLine().content).toBe('a|bcd|')
    })
  })

  it('passes over a grapheme of several code points to the stop at the boundary', () => {
    setContent('a|b|👨‍👩‍👧')
    perform({ press: 'ArrowLeft' })
    perform({ type: 'XY' })
    expect(readLine()).toEqual(visibleLine('a|b|XY^👨‍👩‍👧'))
  })
})
