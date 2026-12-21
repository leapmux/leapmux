import { describe, expect, it } from 'vitest'
import { markdownToPlainText } from './markdownPlainText'

describe('markdownToPlainText', () => {
  it('drops emphasis marks and keeps the words', () => {
    expect(markdownToPlainText('ship the **auth refactor**')).toBe('ship the auth refactor')
    expect(markdownToPlainText('_every_ test passes')).toBe('every test passes')
    expect(markdownToPlainText('~~drop~~ this')).toBe('drop this')
  })

  it('keeps the text inside a code span and a fence', () => {
    expect(markdownToPlainText('run `task test` first')).toBe('run task test first')
    expect(markdownToPlainText('```sh\nbun run lint\n```')).toBe('bun run lint')
  })

  it('reads a link as its label, not its URL', () => {
    expect(markdownToPlainText('see [the plan](https://example.com/p)')).toBe('see the plan')
  })

  it('reads an image as its alt text', () => {
    expect(markdownToPlainText('![a chart](chart.png)')).toBe('a chart')
  })

  it('separates list items so they do not run together', () => {
    expect(markdownToPlainText('- fix the parser\n- rerun CI')).toBe('fix the parser rerun CI')
  })

  it('separates paragraphs and headings', () => {
    expect(markdownToPlainText('# Goal\n\nShip it.\n\nThen rest.')).toBe('Goal Ship it. Then rest.')
  })

  it('collapses every block boundary to one line', () => {
    expect(markdownToPlainText('a\n\n\nb')).toBe('a b')
    expect(markdownToPlainText('> quoted\n\nafter')).toBe('quoted after')
  })

  /**
   * The renderer shows a raw-HTML run as literal text rather than dropping it,
   * so the spoken reading has to carry the same characters -- see
   * `remarkHtmlAsText` in `./markdownProcessor.ts`.
   */
  it('keeps a bare angle-bracket run, matching what the renderer shows', () => {
    expect(markdownToPlainText('Replace <old-token> with the new one'))
      .toBe('Replace <old-token> with the new one')
  })

  it('returns an empty string for empty and whitespace-only input', () => {
    expect(markdownToPlainText('')).toBe('')
    expect(markdownToPlainText('   \n  ')).toBe('')
  })

  it('leaves plain prose untouched', () => {
    expect(markdownToPlainText('every test passes')).toBe('every test passes')
  })

  it('reads a table row by row', () => {
    expect(markdownToPlainText('| a | b |\n| - | - |\n| 1 | 2 |')).toBe('a b 1 2')
  })

  it('strips matched <details> and <summary> wrapper tags while keeping their text', () => {
    expect(markdownToPlainText('<details>\n<summary>More **info**</summary>\n\nBody **text**\n\n</details>'))
      .toBe('More info Body text')
    expect(markdownToPlainText('<details open><summary>Title</summary>Compact **body**</details>'))
      .toBe('Title Compact body')
  })

  it('keeps unclosed <details> and inline prose mentions as literal text', () => {
    expect(markdownToPlainText('<details>\n<summary>Unclosed</summary>\n\nBody'))
      .toBe('<details> <summary>Unclosed</summary> Body')
    expect(markdownToPlainText('Use <details> and <summary> tags'))
      .toBe('Use <details> and <summary> tags')
    expect(markdownToPlainText('<details/>'))
      .toBe('<details/>')
  })

  it('handles nested <details>, blockquoted <details>, and partially closed nesting', () => {
    expect(markdownToPlainText('<details><summary>Outer</summary><details><summary>Inner</summary>Leaf</details></details>'))
      .toBe('Outer Inner Leaf')
    expect(markdownToPlainText('> <details><summary>Quoted</summary>Body</details>'))
      .toBe('Quoted Body')
    expect(markdownToPlainText('<details>\n<summary>Outer</summary>\n<details><summary>Inner</summary>Leaf</details>'))
      .toBe('<details> <summary>Outer</summary> Inner Leaf')
  })

  it('strips matched safe HTML tags, breaks, and images while keeping comments and unmatched tags literal', () => {
    expect(markdownToPlainText('Line 1<br>Line 2\n\n<hr>\n\nPress <kbd>Cmd</kbd>+<kbd>K</kbd>'))
      .toBe('Line 1 Line 2 Press Cmd+K')
    expect(markdownToPlainText('Inline <hr> stays literal'))
      .toBe('Inline <hr> stays literal')
    expect(markdownToPlainText('<div align="center"><b>Hello</b> <a href="https://example.com">docs</a></div>'))
      .toBe('Hello docs')
    expect(markdownToPlainText('<img src="./logo.png" alt="Logo"> and <img>'))
      .toBe('Logo and <img>')
    expect(markdownToPlainText('<table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>'))
      .toBe('A B 1 2')
    expect(markdownToPlainText('Visible <!-- comment --> <b>unclosed'))
      .toBe('Visible <!-- comment --> <b>unclosed')
    // Unclosed parent container keeps nested parent-restricted tags literal.
    expect(markdownToPlainText('<table><tr><td>Open</td></tr>'))
      .toBe('<table><tr><td>Open</td></tr>')
    // Bare `<a>` without href stays literal, `<wbr>` adds no space, hard break adds a space.
    expect(markdownToPlainText('Use <a>tags</a> and super<wbr>long'))
      .toBe('Use <a>tags</a> and superlong')
    expect(markdownToPlainText('first\\\nsecond'))
      .toBe('first second')
  })
})
