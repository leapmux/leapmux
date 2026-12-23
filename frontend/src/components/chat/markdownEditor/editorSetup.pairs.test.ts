import type { Nodes } from 'mdast'
import type { TestComposer } from '~/test-support/composerEditor'
import { describe, expect, it } from 'vitest'
import { createMarkdownParser } from '~/lib/markdownParse'
import { makeComposer } from '~/test-support/composerEditor'

/**
 * Overlapping pairs, with the Markdown parser as the judge.
 *
 * The scenarios of `composerScenarios.ts` hold the cases that somebody thought of. Here,
 * every short sequence of delimiters and a large sample of the longer ones go through the
 * composer, one typed character after the other.
 */

const PARTS = [
  '**',
  '~~',
  '`',
  '[',
  '](u)',
  '](',
  ')',
  '\\',
  'a',
  ' ',
  'b ',
]

/** Korean writes a letter directly after a sign, where a format of a Latin text cannot close. */
const KOREAN_PARTS = [
  '**',
  '~~',
  '`',
  '가',
  '(나)',
  '"다"',
  '은 ',
  ' ',
]

/** Every sequence of up to `length` parts. */
function sequences(length: number): string[] {
  let all = ['']
  const result: string[] = []
  for (let index = 0; index < length; index++) {
    all = all.flatMap(text => PARTS.map(part => text + part))
    result.push(...all)
  }
  return result
}

/** `count` sequences of `length` of the `parts`, the same ones in each run. */
function sampledSequences(count: number, length: number, parts = PARTS): string[] {
  let state = 20261223
  // A linear congruential generator, because Math.random has no seed.
  const next = (limit: number) => {
    state = (Math.imul(state, 1103515245) + 12345) & 0x7FFFFFFF
    return Math.floor(state / 0x80000000 * limit)
  }
  return Array.from({ length: count }, () =>
    Array.from({ length }, () => parts[next(parts.length)]).join(''))
}

const parser = createMarkdownParser()

/** The characters of the user. The export can move a space out of a format, and a backslash can come or go. */
const characters = (text: string) => text.replaceAll('&#x20;', '').replace(/[\\\s]/g, '')

/** The formats of a Markdown text with the text in each, such as `b:a c`. */
function formatsOf(markdown: string): string[] {
  const names: Partial<Record<Nodes['type'], string>> = {
    strong: 'b',
    delete: 's',
    inlineCode: 'c',
    link: 'a',
  }
  const formats: string[] = []
  const textOf = (node: Nodes): string => {
    const text = 'children' in node
      ? node.children.map(textOf).join('')
      : 'value' in node
        ? node.value
        : ''
    const name = names[node.type]
    if (name)
      formats.push(`${name}:${characters(text)}`)
    return text
  }
  textOf(parser.parse(markdown))
  return formats
}

/** The formats that the composer shows. Adjacent texts with one mark are one format. */
function formatsShown({ view }: TestComposer): string[] {
  const names: Record<string, string> = {
    strong: 'b',
    strike_through: 's',
    inlineCode: 'c',
    link: 'a',
  }
  const formats: string[] = []
  view.state.doc.descendants((node) => {
    if (!node.isTextblock)
      return
    for (const [type, name] of Object.entries(names)) {
      let text: string | undefined
      const flush = () => {
        if (text !== undefined)
          formats.push(`${name}:${characters(text)}`)
        text = undefined
      }
      node.forEach((child) => {
        if (child.marks.some(mark => mark.type.name === type))
          text = (text ?? '') + child.text!
        else
          flush()
      })
      flush()
    }
  })
  return formats
}

/**
 * The texts whose meaning depends on characters that the user did not type yet:
 *
 * - A run of backticks. Its first one already ends the code before it.
 * - A Latin letter after a `**` that follows a sign, as in `**a)**b`. Markdown then closes nothing.
 * - A line of tildes, which starts a code block in Markdown and not in the composer.
 */
const UNDECIDABLE = /``|[^\w\s](?:\*\*|~~)[a-z]|^\s*~~~/

/**
 * A longer run of `*` or `~` after a text, as in `**a****`. The composer formats at the first
 * two signs. Markdown reads the run as a whole, and then it can close nothing.
 */
const CLOSED_BEFORE_ITS_RUN_ENDED = /[^\s*~](?:\*{4}|~{4})/

/** What is wrong with the composer after the user typed `text`, or undefined. */
function problemWith(composer: TestComposer, text: string): string | undefined {
  composer.clear()
  composer.enter(text)
  const sent = composer.sent()
  const shown = formatsShown(composer)

  // Each format that the composer shows is one that Markdown reads in the typed text.
  const inMarkdown = formatsOf(text)
  const surprising = !CLOSED_BEFORE_ITS_RUN_ENDED.test(text) && shown.find(format => !inMarkdown.includes(format))
  if (surprising)
    return `the composer shows ${surprising}, and Markdown reads [${inMarkdown.join(', ')}]`

  // The agent gets the typed characters.
  if (characters(sent) !== characters(text))
    return `the agent gets ${sent}`

  // The chat shows each format that the composer shows.
  const inChat = formatsOf(sent)
  const lost = shown.find(format => !inChat.includes(format))
  return lost && `the chat loses ${lost} in ${sent}`
}

/** `texts` in groups of 500, so that each test stays far from the time limit on a busy machine. */
function inGroups(name: string, texts: string[]): [name: string, texts: string[]][] {
  const size = 500
  return Array.from({
    length: Math.ceil(texts.length / size),
  }, (_, index) => [
    `${name}, group ${index + 1}`,
    texts.slice(index * size, (index + 1) * size),
  ])
}

describe('overlapping pairs in the composer', () => {
  it.each([
    ...inGroups('every sequence of up to three parts', sequences(3)),
    ...inGroups('a sample of the sequences of five parts', sampledSequences(2500, 5)),
    ...inGroups('a sample of the sequences of eight parts', sampledSequences(2500, 8)),
    ...inGroups('a sample of the sequences of six Korean parts', sampledSequences(2500, 6, KOREAN_PARTS)),
  ])('agrees with Markdown for %s', async (_name, texts) => {
    const composer = await makeComposer()
    const problems = texts.filter(text => !UNDECIDABLE.test(text)).flatMap((text) => {
      const problem = problemWith(composer, text)
      return problem
        ? [`${text}  ->  ${problem}`]
        : []
    })
    expect(problems.slice(0, 40)).toEqual([])
  })
})
