import type { Code } from 'mdast'
import { visit } from 'unist-util-visit'
import { describe, expect, it } from 'vitest'
import { createMarkdownParser } from '~/lib/markdownParse'
import { CAROUSEL_MAX_DEPTH, isCodeFenceClosed, splitCarouselSlides } from './remarkCarousel'

function firstCodeNode(markdown: string): Code {
  const tree = createMarkdownParser().parse(markdown)
  let found: Code | undefined
  visit(tree, 'code', (node) => {
    if (!found)
      found = node
  })
  if (!found)
    throw new Error('Expected at least one code node')
  return found
}

describe('splitCarouselSlides', () => {
  it('splits slides on column-zero <!-- slide --> markers while ignoring markers inside fenced or indented code blocks and indented list items', () => {
    expect(CAROUSEL_MAX_DEPTH).toBe(1)

    const body = [
      '![Before](./before.png)',
      '<!-- slide -->',
      '```ts',
      '// literal marker inside fenced code:',
      '<!-- slide -->',
      'export const x = 1',
      '```',
      '<!--\tSLIDE  -->   ',
      '```mermaid',
      'flowchart LR',
      '  A --> B',
      '```',
      '<!-- slide -->',
      '    <!-- slide -->',
      '- List item',
      '  <!-- slide -->',
    ].join('\n')

    const slides = splitCarouselSlides(body)
    expect(slides).toHaveLength(4)
    expect(slides[0]).toBe('![Before](./before.png)')
    expect(slides[1]).toContain('<!-- slide -->')
    expect(slides[1]).toContain('export const x = 1')
    expect(slides[2]).toContain('```mermaid')
    expect(slides[3]).toContain('    <!-- slide -->')
    expect(slides[3]).toContain('  <!-- slide -->')
  })

  it('handles CRLF line endings and drops empty or whitespace-only slides', () => {
    const body = [
      '   ',
      '<!-- slide -->',
      'Slide One',
      '<!-- slide -->',
      '\t  ',
      '<!-- slide -->',
      'Slide Two',
      '<!-- slide -->',
    ].join('\r\n')

    expect(splitCarouselSlides(body)).toEqual(['Slide One', 'Slide Two'])
    expect(splitCarouselSlides('   \r\n  ')).toEqual([])
  })
})

describe('isCodeFenceClosed', () => {
  it('distinguishes closed and unclosed backtick and tilde fences including length mismatches and trailing text', () => {
    const closedBacktick = '```mermaid\nflowchart LR\n  A --> B\n```'
    expect(isCodeFenceClosed(closedBacktick, firstCodeNode(closedBacktick))).toBe(true)

    const closedLongerBacktick = '```mermaid\nflowchart LR\n  A --> B\n````'
    expect(isCodeFenceClosed(closedLongerBacktick, firstCodeNode(closedLongerBacktick))).toBe(true)

    const closedTilde = '~~~mermaid\nflowchart LR\n  A --> B\n~~~'
    expect(isCodeFenceClosed(closedTilde, firstCodeNode(closedTilde))).toBe(true)

    const unclosedOneLine = '```mermaid'
    expect(isCodeFenceClosed(unclosedOneLine, firstCodeNode(unclosedOneLine))).toBe(false)

    const unclosedMismatchedChar = '```mermaid\nflowchart LR\n~~~'
    expect(isCodeFenceClosed(unclosedMismatchedChar, firstCodeNode(unclosedMismatchedChar))).toBe(false)

    const unclosedShorterFence = '````carousel\nSlide 1\n```'
    expect(isCodeFenceClosed(unclosedShorterFence, firstCodeNode(unclosedShorterFence))).toBe(false)

    const unclosedTrailingText = '```mermaid\nflowchart LR\n``` extra'
    expect(isCodeFenceClosed(unclosedTrailingText, firstCodeNode(unclosedTrailingText))).toBe(false)

    // 4-space-indented literal closing fence at EOF stays inside node.value, so fence remains open.
    const indentedLiteralFenceAtEof = '```mermaid\n    ```'
    expect(isCodeFenceClosed(indentedLiteralFenceAtEof, firstCodeNode(indentedLiteralFenceAtEof))).toBe(false)

    // Indented code block (not a fence) is always closed.
    const indentedCode = '    const a = 1'
    expect(isCodeFenceClosed(indentedCode, firstCodeNode(indentedCode))).toBe(true)

    // Missing position offset defaults to closed.
    expect(isCodeFenceClosed('```mermaid', { type: 'code', value: '' })).toBe(true)
  })

  it('handles fences inside blockquotes and lists, including implicit closure by trailing content', () => {
    const closedInQuote = '> ```mermaid\n> flowchart LR\n>   A --> B\n> ```'
    expect(isCodeFenceClosed(closedInQuote, firstCodeNode(closedInQuote))).toBe(true)

    const openInQuote = '> ```mermaid\n> flowchart LR\n>   A --> B'
    expect(isCodeFenceClosed(openInQuote, firstCodeNode(openInQuote))).toBe(false)

    const implicitlyClosedQuote = '> ```mermaid\n> flowchart LR\n>   A --> B\n\nFollowing paragraph'
    expect(isCodeFenceClosed(implicitlyClosedQuote, firstCodeNode(implicitlyClosedQuote))).toBe(true)

    const closedInList = '- item\n\n  ```mermaid\n  flowchart LR\n    A --> B\n  ```'
    expect(isCodeFenceClosed(closedInList, firstCodeNode(closedInList))).toBe(true)

    const openInList = '- item\n\n  ```mermaid\n  flowchart LR\n    A --> B'
    expect(isCodeFenceClosed(openInList, firstCodeNode(openInList))).toBe(false)

    const implicitlyClosedList = '- item\n\n  ```mermaid\n  flowchart LR\n\nOutside list'
    expect(isCodeFenceClosed(implicitlyClosedList, firstCodeNode(implicitlyClosedList))).toBe(true)
  })
})
