import { describe, expect, it } from 'vitest'
import { extractFirstLineInlineMarkdown } from './inlineMarkdownPreview'

describe('extractFirstLineInlineMarkdown', () => {
  it('extracts inline formatting from a single-line paragraph or heading', () => {
    expect(extractFirstLineInlineMarkdown('Fix **auth**, *retry*, ~~old~~, and `token`')).toEqual({
      nodes: [
        { kind: 'text', value: 'Fix ' },
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'auth' },
          ],
        },
        { kind: 'text', value: ', ' },
        {
          kind: 'em',
          children: [
            { kind: 'text', value: 'retry' },
          ],
        },
        { kind: 'text', value: ', ' },
        {
          kind: 'del',
          children: [
            { kind: 'text', value: 'old' },
          ],
        },
        { kind: 'text', value: ', and ' },
        { kind: 'code', value: 'token' },
      ],
      hasMore: false,
    })

    expect(extractFirstLineInlineMarkdown('## Ship `v2` **now**')).toEqual({
      nodes: [
        { kind: 'text', value: 'Ship ' },
        { kind: 'code', value: 'v2' },
        { kind: 'text', value: ' ' },
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'now' },
          ],
        },
      ],
      hasMore: false,
    })
  })

  it('stops at the first line break and reports hasMore for multi-line or multi-block content', () => {
    expect(extractFirstLineInlineMarkdown('First **line**\nSecond line')).toEqual({
      nodes: [
        { kind: 'text', value: 'First ' },
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'line' },
          ],
        },
      ],
      hasMore: true,
    })

    expect(extractFirstLineInlineMarkdown('Only one line  \n\n')).toEqual({
      nodes: [
        { kind: 'text', value: 'Only one line' },
      ],
      hasMore: false,
    })
  })

  it('unwraps links and images into phrasing text without emitting interactive tags', () => {
    expect(extractFirstLineInlineMarkdown('See [**docs**](https://example.com) and ![diagram](./arch.png)')).toEqual({
      nodes: [
        { kind: 'text', value: 'See ' },
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'docs' },
          ],
        },
        { kind: 'text', value: ' and ' },
        { kind: 'text', value: 'diagram' },
      ],
      hasMore: false,
    })
  })

  it('handles lists, blockquotes, fenced code blocks, tables, and <details><summary>', () => {
    expect(extractFirstLineInlineMarkdown('- First **bullet**\n- Second bullet')).toEqual({
      nodes: [
        { kind: 'text', value: 'First ' },
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'bullet' },
          ],
        },
      ],
      hasMore: true,
    })

    expect(extractFirstLineInlineMarkdown('> Quoted `code`')).toEqual({
      nodes: [
        { kind: 'text', value: 'Quoted ' },
        { kind: 'code', value: 'code' },
      ],
      hasMore: false,
    })

    expect(extractFirstLineInlineMarkdown('```ts\nconst a = 1\nconst b = 2\n```')).toEqual({
      nodes: [
        { kind: 'code', value: 'const a = 1' },
      ],
      hasMore: true,
    })

    expect(extractFirstLineInlineMarkdown('| Key | Val |\n| --- | --- |\n| a | 1 |')).toEqual({
      nodes: [
        { kind: 'text', value: 'Key' },
        { kind: 'text', value: ' · ' },
        { kind: 'text', value: 'Val' },
      ],
      hasMore: true,
    })

    expect(extractFirstLineInlineMarkdown('<details><summary>See `plan`</summary>\n\nBody\n</details>')).toEqual({
      nodes: [
        { kind: 'text', value: 'See ' },
        { kind: 'code', value: 'plan' },
      ],
      hasMore: true,
    })
  })

  it('keeps raw HTML as literal text and returns null for empty or rule-only input', () => {
    expect(extractFirstLineInlineMarkdown('Replace <old-token> with new')).toEqual({
      nodes: [
        { kind: 'text', value: 'Replace ' },
        { kind: 'text', value: '<old-token>' },
        { kind: 'text', value: ' with new' },
      ],
      hasMore: false,
    })

    expect(extractFirstLineInlineMarkdown('')).toBeNull()
    expect(extractFirstLineInlineMarkdown('   \n  ')).toBeNull()
    expect(extractFirstLineInlineMarkdown('---')).toBeNull()
    expect(extractFirstLineInlineMarkdown('---\n\nAfter rule')).toEqual({
      nodes: [
        { kind: 'text', value: 'After rule' },
      ],
      hasMore: false,
    })
  })

  it('handles hard breaks, multi-line inline code, nested formatting, empty-alt images, and footnotes', () => {
    // Hard line break (two trailing spaces) splits at line 1 and sets hasMore.
    expect(extractFirstLineInlineMarkdown('Line one  \nLine two')).toEqual({
      nodes: [
        { kind: 'text', value: 'Line one' },
      ],
      hasMore: true,
    })

    // Multi-line inline code collapses newlines into spaces without truncating the span.
    expect(extractFirstLineInlineMarkdown('Run `a\nb` now')).toEqual({
      nodes: [
        { kind: 'text', value: 'Run ' },
        { kind: 'code', value: 'a b' },
        { kind: 'text', value: ' now' },
      ],
      hasMore: false,
    })

    // Formatting spanning a newline preserves inline wrappers on line 1 and flags hasMore.
    expect(extractFirstLineInlineMarkdown('**bold *and* `code`\nsecond**')).toEqual({
      nodes: [
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'bold ' },
            {
              kind: 'em',
              children: [
                { kind: 'text', value: 'and' },
              ],
            },
            { kind: 'text', value: ' ' },
            { kind: 'code', value: 'code' },
          ],
        },
      ],
      hasMore: true,
    })

    // An image with empty alt contributes nothing, so extraction advances to the next block.
    expect(extractFirstLineInlineMarkdown('![](./empty.png)')).toBeNull()
    expect(extractFirstLineInlineMarkdown('![](./empty.png)\n\nNext **line**')).toEqual({
      nodes: [
        { kind: 'text', value: 'Next ' },
        {
          kind: 'strong',
          children: [
            { kind: 'text', value: 'line' },
          ],
        },
      ],
      hasMore: false,
    })

    // Footnote references flatten to their textual marker without interactive tags.
    expect(extractFirstLineInlineMarkdown('Claim[^1]\n\n[^1]: Source')).toEqual({
      nodes: [
        { kind: 'text', value: 'Claim' },
        { kind: 'text', value: '[^1]' },
      ],
      hasMore: false,
    })
  })

  it('keeps unclosed <details> and summary-less <details> as literal text', () => {
    expect(extractFirstLineInlineMarkdown('<details><summary>Unclosed</summary>\n\nBody')).toEqual({
      nodes: [
        { kind: 'text', value: '<details><summary>Unclosed</summary>' },
      ],
      hasMore: true,
    })

    expect(extractFirstLineInlineMarkdown('<details>\n\nBody only\n</details>')).toEqual({
      nodes: [
        { kind: 'text', value: '<details>' },
      ],
      hasMore: true,
    })
  })

  it('outputs clean label text for leapmux: mention links and bare URIs', () => {
    expect(extractFirstLineInlineMarkdown('Check [ChatInput.tsx](leapmux:file/src/ChatInput.tsx) and leapmux:agent/ag_1')).toEqual({
      nodes: [
        { kind: 'text', value: 'Check ' },
        { kind: 'text', value: 'ChatInput.tsx' },
        { kind: 'text', value: ' and ag_1' },
      ],
      hasMore: false,
    })
  })
})
