import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { isProseFile, showHiddenCharacters, showHiddenInCode, trimBlanks } from './hiddenCharacters'

interface Case {
  name: string
  text: string
  shown: string
}

// The tests of `agent_requests_visible.go` in Go read the same cases.
const path = resolve(dirname(fileURLToPath(import.meta.url)), '../../../testdata/hidden_characters_conformance.json')
const { cases, code_cases: codeCases, prose_files: proseFiles, code_files: codeFiles } = JSON.parse(readFileSync(path, 'utf8')) as {
  cases: Case[]
  code_cases: Case[]
  prose_files: string[]
  code_files: string[]
}

describe('showHiddenCharacters', () => {
  it.each(cases)('shows $name', ({ text, shown }) => {
    expect(showHiddenCharacters(text)).toBe(shown)
    expect(showHiddenCharacters(shown), 'a text that has its signs stays the same').toBe(shown)
  })

  // A text in Go is UTF-8, which has no such character.
  it('shows half of a pair', () => {
    expect(showHiddenCharacters('a\uD800b')).toBe('a\\u{d800}b')
  })
})

describe('showHiddenInCode', () => {
  it.each([...cases, ...codeCases])('shows $name', ({ text, shown }) => {
    expect(showHiddenInCode(text)).toBe(shown)
    expect(showHiddenInCode(shown), 'a text that has its signs stays the same').toBe(shown)
  })

  it.each(codeCases.filter(({ name }) => name.includes('space') && !name.includes('hidden')))('differs from prose only by the sign for $name', ({ text }) => {
    expect(showHiddenCharacters(text)).toBe(text)
  })
})

describe('isProseFile', () => {
  it.each(proseFiles)('takes %j for prose', (path) => {
    expect(isProseFile(path)).toBe(true)
  })

  it.each(codeFiles)('takes %j for code', (path) => {
    expect(isProseFile(path)).toBe(false)
  })
})

describe('trimBlanks', () => {
  it.each([
    ['spaces, tabs, and line feeds', ' \t\nnpm test\n \t', 'npm test'],
    ['nothing between two words', 'npm  test', 'npm  test'],
    ['no character that needs a sign', '\uFEFF ls \u2028', '\uFEFF ls \u2028'],
    ['no return, which can be a part of the last word', 'ls\r\n', 'ls\r'],
    ['a text with only blanks', ' \n\t', ''],
    ['an empty text', '', ''],
  ])('removes %s', (_, text, trimmed) => {
    expect(trimBlanks(text)).toBe(trimmed)
  })
})
