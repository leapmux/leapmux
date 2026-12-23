import type { Nodes } from 'mdast'
import { describe, expect, it } from 'vitest'
import { createMarkdownParser } from './markdownParse'

const parser = createMarkdownParser()

/** The text of `node`, with `b`, `i`, and `s` around its formats. */
function outlineOf(node: Nodes): string {
  const content = 'children' in node
    ? node.children.map(outlineOf).join('')
    : 'value' in node
      ? node.value
      : ''
  switch (node.type) {
    case 'strong': return `b(${content})`
    case 'emphasis': return `i(${content})`
    case 'delete': return `s(${content})`
    default: return content
  }
}

const read = (markdown: string) => outlineOf(parser.parse(markdown))

describe('createMarkdownParser', () => {
  it.each([
    // Korean
    ['**굵게(bold)**은 좋다', 'b(굵게(bold))은 좋다'],
    ['**"인용"**이라고 했다', 'b("인용")이라고 했다'],
    ['이것은**(중요)**합니다', '이것은b((중요))합니다'],
    ['**`코드`**를 실행', 'b(코드)를 실행'],
    ['*강조(x)*는', 'i(강조(x))는'],
    ['***둘 다(x)***는', 'i(b(둘 다(x)))는'],
    ['~~취소(x)~~는', 's(취소(x))는'],
    ['이것은~~(취소)~~합니다', '이것은s((취소))합니다'],
    // Japanese
    ['**この文。**次の文', 'b(この文。)次の文'],
    ['日本**太字（ふとじ）**です', '日本b(太字（ふとじ）)です'],
    ['**「引用」**です', 'b(「引用」)です'],
    ['~~削除。~~次', 's(削除。)次'],
    // Chinese
    ['**“注意”**这一点', 'b(“注意”)这一点'],
    ['请看**《手册》**第一章', '请看b(《手册》)第一章'],
    // An emoji is a sign.
    ['**완료 ✅**입니다', 'b(완료 ✅)입니다'],
    ['**완료 🎉**입니다', 'b(완료 🎉)입니다'],
  ])('closes a format between a sign and a letter of a script without spaces: %s', (markdown, outline) => {
    expect(read(markdown)).toBe(outline)
  })

  it.each([
    // A Latin letter after the sign: CommonMark closes nothing, and neither does this parser.
    ['**a)**b', '**a)**b'],
    ['~~a)~~b', '~~a)~~b'],
    ['*(a)*b', '*(a)*b'],
    ['a**"b"**c', 'a**"b"**c'],
    ['**done ✅**b', '**done ✅**b'],
    ['**done 🎉**b', '**done 🎉**b'],
    ['**done 🎉** b', 'b(done 🎉) b'],
    // The formats of plain text.
    ['a**b**c', 'ab(b)c'],
    ['한글**굵게** 씀', '한글b(굵게) 씀'],
    // An operator and an identifier.
    ['2 * 3 * 4', '2 * 3 * 4'],
    ['가 * 나 * 다', '가 * 나 * 다'],
    ['가 ** 나 ** 다', '가 ** 나 ** 다'],
    ['snake_case_이름_x', 'snake_case_이름_x'],
    ['_강조(x)_는 __굵게(b)__은', '_강조(x)_는 __굵게(b)__은'],
    // Signs that nothing closes.
    ['**굵게(b)은, 가 **** 나, 가 ~~~~ 나', '**굵게(b)은, 가 **** 나, 가 ~~~~ 나'],
    ['cp ~/가(1) ~/나', 'cp ~/가(1) ~/나'],
    ['~~gone~~ b', 's(gone) b'],
    // An escape and code.
    ['\\*\\*굵게(bold)\\*\\*은', '**굵게(bold)**은'],
    ['`**굵게(bold)**은`', '**굵게(bold)**은'],
  ])('reads other text as standard Markdown does: %s', (markdown, outline) => {
    expect(read(markdown)).toBe(outline)
  })

  it.each([
    '3~5분, 약 10~15분 걸린다',
    '10~20명이고 30~40명',
    'takes ~5 to ~6 minutes',
    '-v ~/a:~/b',
    '~word~ b',
    '~강조(x)~는',
    '~~a~ b',
    '~a~~ b',
  ])('takes a single tilde for a character: %s', (markdown) => {
    expect(read(markdown)).toBe(markdown)
  })
})
