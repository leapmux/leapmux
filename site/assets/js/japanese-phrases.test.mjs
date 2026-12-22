// Tests the script that marks the phrases of Japanese headings (site/assets/js/japanese-phrases.js).

import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

// jsdom is a dependency of the frontend, as for site-media.test.mjs.
const require = createRequire(new URL('../../../frontend/package.json', import.meta.url))
const { JSDOM } = require('jsdom')

const SCRIPT = readFileSync(resolve(import.meta.dirname, 'japanese-phrases.js'), 'utf8')

/** The body of a page after the script ran, with "|" for each place where a line can break. */
function marked(body, { autoPhrase = false } = {}) {
  const { window } = new JSDOM(`<body>${body}</body>`, { runScripts: 'outside-only' })
  window.CSS = {
    supports: () => autoPhrase,
  }
  window.Intl.Segmenter = Intl.Segmenter
  window.eval(SCRIPT)
  return window.document.body
}
const lines = (text, options) => marked(`<h2>${text}</h2>`, options).querySelector('h2').innerHTML.replaceAll('<wbr>', '|')

describe('japanese-phrases.js', () => {
  it('keeps a word and its particles together', () => {
    expect(lines('スマートフォンからエージェントに応答する')).toBe('スマートフォンから|エージェントに|応答する')
    expect(lines('長い会話履歴から目的の内容を見つける')).toBe('長い|会話履歴から|目的の|内容を|見つける')
  })

  it('starts a phrase after a comma, and none before it', () => {
    expect(lines('すべてのマシンのクォータ、残高、支出を把握する')).toBe('すべての|マシンの|クォータ、|残高、|支出を|把握する')
    expect(lines('エージェントと、すべてのセル')).toBe('エージェントと、|すべての|セル')
  })

  it('lets a long compound break in the middle', () => {
    expect(lines('Tile、フローティングウィンドウ、ドロップダウンターミナル')).toBe('Tile、|フローティング|ウィンドウ、|ドロップダウン|ターミナル')
  })

  it('keeps a number with its counter, also across elements', () => {
    expect(lines('ほか<span>12</span>種類のエージェント')).toBe('ほか<span>|12</span>種類の|エージェント')
  })

  it('leaves the spaces and the brackets of a text alone', () => {
    expect(lines('LeapMuxでClaude Codeを使う')).toBe('LeapMuxで|Claude Codeを|使う')
    expect(lines('ソースアベイラブル（source-available）')).not.toContain('（|')
  })

  it('changes nothing in a browser that finds the phrases itself, and no running text', () => {
    expect(lines('スマートフォンから応答する', { autoPhrase: true })).toBe('スマートフォンから応答する')
    expect(marked('<p>スマートフォンから応答する</p>').innerHTML).toBe('<p>スマートフォンから応答する</p>')
  })
})
