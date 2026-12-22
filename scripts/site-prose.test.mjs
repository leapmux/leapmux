import { readFileSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { walkFilesByExtension } from './built-site.mjs'
import { blankMarkdownCode, collectUiLabels, labelKey, rejectedWordErrors, uiLabelErrors, visibleStrings } from './site-prose.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'

const ROOT = resolve(import.meta.dirname, '..')

// The Go command tree generates these pages (see "One fact, one owner" in site/WRITING.md).
const GENERATED_PAGES = 'site/content/docs/reference/commands/'

/**
 * Bold phrases that match a string of the app by chance and that are not its label. Add an entry only with a reason.
 */
const NOT_A_LABEL = new Set([
  // AgentRestartDialog.tsx builds this label at run time. The restart dialog of a Worker has "View Affected Tabs".
  'View affected tabs',
])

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
      'backend/internal/cli/control/cmd/guide',
    ])
      .flatMap(({ rel, text }) => rejectedWordErrors(text, rel))
    expect(errors).toEqual([])
  })

  it('spells each UI label as the app does', () => {
    const labels = collectUiLabels(resolve(ROOT, 'frontend/src'))
    const errors = documents(['site/content/docs']).flatMap(({ rel, text }) => uiLabelErrors(text, rel, labels, NOT_A_LABEL))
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

describe('labelKey', () => {
  it('gives one key to the spellings that differ in letter case and in the ellipsis', () => {
    expect(labelKey('Restart agent...')).toBe(labelKey('Restart Agent…'))
    expect(labelKey('Restart Agent')).toBe(labelKey('Restart Agent…'))
    expect(labelKey('Don’t Ask')).toBe(labelKey('Don\'t ask'))
  })
})

describe('visibleStrings', () => {
  it('reads string literals and JSX text that start with a capital letter', () => {
    const source = `const id = 'close-tab'\nconst label = "Close Tab"\nreturn <Button title={'Pop Out…'}>\n  Create New Worktree\n</Button>`
    expect(visibleStrings(source)).toEqual(['Close Tab', 'Pop Out…', 'Create New Worktree'])
  })
})

describe('visibleStrings of a source with comments and templates', () => {
  it('reads no comment, and an apostrophe in a comment hides no label', () => {
    const source = '// The user\'s "Branch name" is `here\nconst label = \'Branch Name\'\n/* \'Old Label\' */'
    expect(visibleStrings(source)).toEqual(['Branch Name'])
  })

  it('reads the fixed start of a template literal', () => {
    // eslint-disable-next-line no-template-curly-in-string
    expect(visibleStrings('const label = `View affected ${noun}s`')).toEqual(['View affected'])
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

  it('accepts an exact label, a lead-in, an emphasized word, a phrase that the app does not show, and an allowed phrase', () => {
    expect(uiLabelErrors('**Create New Worktree** **Terminal:** **desktop** **Main path** **DESKTOP**', 'a.md', labels, new Set(['DESKTOP']))).toEqual([])
  })
})

describe('collectUiLabels', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  it('reads the sources of the app and skips tests, styles, and generated files', () => {
    const dir = scratch.create('site-prose-')
    writeFiles(dir, {
      'shell/Tab.tsx': '<b>Close Tab</b>',
      'shell/Tab.test.tsx': '<b>Test Only</b>',
      'shell/Tab.css.ts': 'const x = \'Style Only\'',
      'generated/tips.ts': 'const x = \'Generated Only\'',
    })
    expect([
      ...collectUiLabels(join(dir)).values(),
    ].flatMap(set => [...set])).toEqual(['Close Tab'])
  })
})
