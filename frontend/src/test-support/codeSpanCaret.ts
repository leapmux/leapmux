/**
 * A model of the caret in a line with inline code spans, and the scenarios that the
 * editor must follow.
 *
 * The caret stops twice at each boundary of a span: once inside the span, and once
 * outside. Both stops have the same position in the document, so only the text that
 * the user types there shows on which side the caret is.
 *
 * Two test files run the same scenarios. `keyboardPlugins.codeSpan.test.ts` runs in CI
 * and moves the caret between ordinary characters itself.
 * `tests/e2e/markdown-editor-code-span.spec.ts` lets a real browser move it.
 */

/**
 * A line of the editor. `|` is a boundary of a code span, and `^` is the caret:
 * `ab|c^|d` is the caret inside the span `c`, at its end.
 */
export type CaretLine = string

export type ArrowKey = 'ArrowLeft' | 'ArrowRight'

export type CaretStep = { press: ArrowKey } | { type: string }

export interface CaretScenario {
  /** The line at the start, without the caret, which is at the end. */
  content: string
  steps: CaretStep[]
}

/** What an editor shows of a line. The side of a boundary on which the caret is does not show. */
export interface VisibleLine {
  content: string
  beforeCaret: string
}

/**
 * Whether the caret can move. A span at the start of the line has no outside stop on
 * its left, because no plain text exists there to move into.
 */
export function canMoveCaret(line: CaretLine, key: ArrowKey): boolean {
  return key === 'ArrowLeft'
    ? !/^\|?\^/.test(line)
    : !line.endsWith('^')
}

/** The line after one step. An arrow key moves the caret over one character or over one boundary. */
export function applyCaretStep(line: CaretLine, step: CaretStep): CaretLine {
  if ('type' in step)
    return line.replace('^', () => `${step.type}^`)
  return step.press === 'ArrowLeft'
    ? line.replace(/(.)\^/u, '^$1')
    : line.replace(/\^(.)/u, '$1^')
}

export function visibleLine(line: CaretLine): VisibleLine {
  return {
    content: line.replace('^', ''),
    beforeCaret: line.slice(0, line.indexOf('^')).replaceAll('|', ''),
  }
}

/** The steps of a scenario up to `count`, for the message of a failed comparison. */
export function describeCaretSteps(scenario: CaretScenario, count: number): string {
  const steps = scenario.steps.slice(0, count).map(step => 'type' in step
    ? `"${step.type}"`
    : step.press)
  return [`${scenario.content}^`, ...steps].join(' ')
}

const CONTENTS = [
  // One span, with one character and with several.
  'ab|c|d',
  'a|bcd|e',
  // Several spans, and the shortest text between them.
  'a|b|c|de|f',
  // A span at the start, at the end, and alone.
  '|ab|c',
  'a|bc|',
  '|a|',
  // A space on each side of each boundary.
  'a | b | c',
  // Characters outside ASCII. An emoji takes two UTF-16 code units.
  '가|나다|라',
  'a|🙂|b',
  '|a|🙂|b|',
]

/** Presses `key` until the caret is at that end of the line. */
function pressToEnd(line: CaretLine, key: ArrowKey): CaretStep[] {
  const steps: CaretStep[] = []
  for (let current = line; canMoveCaret(current, key); current = applyCaretStep(current, { press: key }))
    steps.push({ press: key })
  return steps
}

/** Each content, with the steps that reach each stop from the end and from the start of the line. */
function arrivals(): CaretScenario[] {
  return CONTENTS.flatMap((content) => {
    const toStart = pressToEnd(`${content}^`, 'ArrowLeft')
    const back = toStart.map((): CaretStep => ({ press: 'ArrowRight' }))
    return [
      ...Array.from({ length: toStart.length + 1 }, (_, count) => ({
        content,
        steps: toStart.slice(0, count),
      })),
      ...back.map((_, index) => ({
        content,
        steps: [
          ...toStart,
          ...back.slice(0, index + 1),
        ],
      })),
    ]
  })
}

/**
 * Type `text` at each stop. Several characters show more than one, because the first
 * character can change the marks that the next one gets.
 */
export function typeAtEachStop(text: string): CaretScenario[] {
  return arrivals().map(({ content, steps }) => ({
    content,
    steps: [
      ...steps,
      { type: text },
    ],
  }))
}

/** Turn around at each stop: go one stop back and return, and then type. */
export function turnAtEachStop(text: string): CaretScenario[] {
  return arrivals().flatMap(({ content, steps }) => {
    const last = steps.at(-1)
    if (!last || !('press' in last))
      return []
    const opposite: ArrowKey = last.press === 'ArrowLeft'
      ? 'ArrowRight'
      : 'ArrowLeft'
    return [
      {
        content,
        steps: [
          ...steps,
          { press: opposite },
          last,
          { type: text },
        ],
      },
    ]
  })
}

/**
 * Walk through the whole line, and type `text` at each stop on the way. To the left,
 * the walk also goes back over the text that it typed.
 */
export function typeOnTheWay(text: string): CaretScenario[] {
  return CONTENTS.flatMap((content) => {
    const walk = (start: CaretStep[], key: ArrowKey, afterTyping: CaretStep[]): CaretScenario => {
      const steps = [...start]
      let line = start.reduce(applyCaretStep, `${content}^`)
      const add = (...added: CaretStep[]) => {
        steps.push(...added)
        line = added.reduce(applyCaretStep, line)
      }
      add({ type: text }, ...afterTyping)
      while (canMoveCaret(line, key))
        add({ press: key }, { type: text }, ...afterTyping)
      return { content, steps }
    }
    return [
      walk([], 'ArrowLeft', Array.from(text, () => ({ press: 'ArrowLeft' }))),
      walk(pressToEnd(`${content}^`, 'ArrowLeft'), 'ArrowRight', []),
    ]
  })
}
