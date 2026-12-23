import remarkGfm from 'remark-gfm'
import remarkStringify from 'remark-stringify'
import { unified } from 'unified'
import { describe, expect, it } from 'vitest'
import { createMarkdownParser } from './markdownParse'
import { remarkCjkFormats } from './remarkCjkFormats'

const parser = createMarkdownParser()
const stringifier = unified()
  .use(remarkGfm)
  .use(remarkCjkFormats)
  .use(remarkStringify, { bullet: '-' })

const rewrite = (markdown: string) => stringifier.stringify(parser.parse(markdown)).trimEnd()

// `markdownParse.test.ts` covers what the parser reads.
describe('remarkCjkFormats as a serializer', () => {
  it.each([
    '**굵게(bold)**은 *강조(x)*는 ~~취소(x)~~는',
    '이것은**(중요)**합니다',
    '***둘 다(x)***는',
    '~~**둘 다(x)**~~는',
    '# **「引用」**です',
    '> **“注意”**这',
    '- **굵게(bold)**은',
    '| **굵게(bold)**은 |\n| ------------- |',
  ])('writes the letter after a format as it is: %s', (markdown) => {
    expect(rewrite(markdown)).toBe(markdown)
  })

  it('writes a reference for a letter that would keep the format open', () => {
    const tree = parser.parse('**a)** b')
    const paragraph = tree.children[0]!
    if (paragraph.type !== 'paragraph' || paragraph.children[1]?.type !== 'text')
      throw new Error('expected a text after the format')
    paragraph.children[1].value = 'b'
    expect(stringifier.stringify(tree)).toBe('**a)**&#x62;\n')
  })

  it('leaves the other handlers of GFM in place', () => {
    const markdown = '- [ ] **굵게(bold)**은\n- [x] done\n\n[^1]\n\n[^1]: note'
    expect(rewrite(markdown)).toBe(markdown)
  })

  it('writes a table cell that has no children', () => {
    const cell = { type: 'tableCell' } as never
    expect(stringifier.stringify({
      type: 'root',
      children: [
        {
          type: 'table',
          children: [
            {
              type: 'tableRow',
              children: [cell, cell],
            },
          ],
        },
      ],
    })).toBe('|   |   |\n| - | - |\n')
  })

  it('writes an empty document', () => {
    expect(rewrite('')).toBe('')
  })

  it('keeps the root handler of an earlier extension, which can sit inside another one', () => {
    const wrapped = unified()
      .use(remarkGfm)
      .use(function () {
        (this.data().toMarkdownExtensions ??= []).push({
          extensions: [
            {
              handlers: {
                root: () => 'own root',
              },
            },
          ],
        })
      })
      .use(remarkCjkFormats)
      .use(remarkStringify)
    expect(wrapped.stringify(parser.parse('a'))).toBe('own root\n')
  })
})
