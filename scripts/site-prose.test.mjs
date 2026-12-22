import { readFileSync } from 'node:fs'
import { relative, resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'
import { walkFilesByExtension } from './built-site.mjs'
import { blankMarkdownCode, REJECTED_WORDS, rejectedWordErrors, uiLabelErrors } from './site-prose.mjs'
import { collectUiLabels, labelKey } from './ui-labels.mjs'

const ROOT = resolve(import.meta.dirname, '..')

// The Go command tree generates these pages (see "One fact, one owner" in site/WRITING.md).
const GENERATED_PAGES = 'site/content/docs/reference/commands/'

/** The Markdown files that people write, with their paths from the root of the repository. */
function documents(dirs) {
  return dirs
    .flatMap(dir => walkFilesByExtension(resolve(ROOT, dir), '.md'))
    .map(file => ({
      rel: relative(ROOT, file).replace(/\\/g, '/'),
      text: readFileSync(file, 'utf8'),
    }))
    .filter(({ rel }) => !rel.startsWith(GENERATED_PAGES))
}

describe('the text of the documentation', () => {
  it('uses no word that site/WRITING.md rejects', () => {
    const errors = documents([
      'site/content',
      'skills',
      'site/static',
    ])
      .flatMap(({ rel, text }) => rejectedWordErrors(text, rel))
    expect(errors).toEqual([])
  })

  it('rejects no word that the app shows', () => {
    const shown = [
      ...collectUiLabels(resolve(ROOT, 'frontend/src')).values(),
    ].flatMap(spellings => [...spellings])
    expect(shown.filter(text => REJECTED_WORDS.some(({ pattern }) => pattern.test(text)))).toEqual([])
  })

  it('spells each UI label as the app does', () => {
    const labels = collectUiLabels(resolve(ROOT, 'frontend/src'))
    const errors = documents(['site/content/docs']).flatMap(({ rel, text }) => uiLabelErrors(text, rel, labels))
    expect(errors).toEqual([])
  })
})

describe('blankMarkdownCode', () => {
  it('blanks fences and code spans and keeps every offset', () => {
    const markdown = 'a `tab kind` b\n```sh\nplaybook\n```\nend'
    const blanked = blankMarkdownCode(markdown)
    expect(blanked).toHaveLength(markdown.length)
    expect(blanked).not.toContain('tab kind')
    expect(blanked).not.toContain('playbook')
    expect(blanked.endsWith('\nend')).toBe(true)
  })

  it('keeps a longer fence open until its own marker closes it', () => {
    expect(blankMarkdownCode('````md\n```\nplaybook\n```\n````\nafter').trim()).toBe('after')
  })
})

describe('rejectedWordErrors', () => {
  it('states the line, the word, and what to write', () => {
    expect(rejectedWordErrors('One.\n\nThis Playbook helps.', 'a.md'))
      .toEqual(['a.md:3: write "instructions", or what the text holds, not "Playbook"'])
  })

  it('reports each use, and reads neither code nor the target of a link', () => {
    expect(rejectedWordErrors('`sidecar` [x](/docs/sidecar/)', 'a.md')).toEqual([])
    expect(rejectedWordErrors('A tab kind, and two tab kinds.', 'a.md')).toHaveLength(2)
  })
})

describe('uiLabelErrors', () => {
  const labels = new Map([
    [
      labelKey('Create New Worktree'),
      new Set(['Create New Worktree']),
    ],
    [
      labelKey('Terminal'),
      new Set(['Terminal', 'Terminal…']),
    ],
    [
      labelKey('Preferences…'),
      new Set(['Preferences', 'Preferences…']),
    ],
    [
      labelKey('Desktop'),
      new Set(['Desktop']),
    ],
  ])

  it('reports a label in another letter case, with its line and the text of the app', () => {
    expect(uiLabelErrors('x\nChoose **Create new worktree**.', 'a.md', labels))
      .toEqual(['a.md:2: the app shows **Create New Worktree**, not **Create new worktree**'])
  })

  it('accepts a label with or without its ellipsis, and rejects three dots', () => {
    expect(uiLabelErrors('**Create New Worktree…** **Preferences**', 'a.md', labels)).toEqual([])
    expect(uiLabelErrors('**Create New Worktree...**', 'a.md', labels)).toHaveLength(1)
  })

  it('checks each step of a menu path', () => {
    expect(uiLabelErrors('**Preferences → desktop**', 'a.md', labels)).toEqual(['a.md:1: the app shows **Desktop**, not **desktop**'])
  })

  it('accepts an exact label, a lead-in, an emphasized word, and a phrase that the app does not show', () => {
    expect(uiLabelErrors('**Create New Worktree** **Terminal:** **desktop** **Main path**', 'a.md', labels)).toEqual([])
  })
})
