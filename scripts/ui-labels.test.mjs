/* oxlint-disable no-template-curly-in-string -- `${}` is the text that stands for a hole of a label */
import { resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { actionCaseErrors, actionCaseErrorsBelow, collectUiLabels, isTitleCase, labelKey, spellingErrors, visibleStrings } from './ui-labels.mjs'

const APP = resolve(import.meta.dirname, '../frontend/src')

/** The keys of the labels that need two spellings, because one is an action and the other one is not. */
const TWO_SPELLINGS = new Set([
  // A menu item switches the setting of this name, and a setting is in sentence case.
  'expand agent thoughts',
  'run local worker on this device',
  'send and steer',
  'show hidden messages',
  // A section of Preferences, and the first setting in it.
  'developer tools',
  'keyboard shortcuts',
  // The button of a prompt, and the record of the answer in the chat.
  'allow always',
  'allow once',
  'reject always',
  // A choice of a plan approval, and the kind of a message in the queue.
  'clear context',
  // The menu item shows the box, and the other text is its placeholder.
  'filter workspaces',
  // The button without an application, and the start of "Open in Zed".
  'open in',
  // A command, and the title of a tool call of Claude Code.
  'enter plan mode',
  'exit plan mode',
  // A command, and the title of a tool call of Pi.
  'send message',
  // The Computer action and the description of a Codex tool call.
  'resume agent',
  // The menu item, and the title of a workspace whose launch says nothing about its work.
  'new workspace',
  // The field of a new branch, and the menu that chooses the base of a review.
  'base branch',
  // The menu item, and the row of the Preferences for the same setting.
  'compact indentation',
  // The menu item loads them, and the other text is the heading of their list.
  'earlier versions',
  // The fallback name of a gone level, and the title prefix of a notice card.
  'deleted role',
  // The menu item opens the list, and the stat label in Overview is in sentence case.
  'automation runs',
  // The field of the failover dialog, and the menu that chooses the recipient of review drafts.
  'target agent',
])

/** The texts that a button or a title shows and that are not the name of an action. */
const NOT_AN_ACTION = new Set([
  // Why a button is disabled.
  'No online Workers to refresh',
  'Unarchive this workspace to save artifacts',
  'Unarchive this workspace to save frames',
  // The value that a button shows.
  'Account default',
  'Parent tab, ${}',
  'This device',
  'ab',
  'p1',
  'vs Staged',
  'vs Working',
  // The exact slash command that the button opens.
  '/btw',
  // The header of a table column. Its button sorts the column.
  'Cache hit',
  'Est. cost',
  // The title of a dialog that names a thing or states what happened.
  'Build mismatch',
  'Cannot open the artifact link',
  'Edited drafts in this layout',
  'Mermaid diagram',
  'Session goal',
  'Worker public key changed',
])

describe('the labels of the app', () => {
  it('have one spelling, with the character "…"', () => {
    expect(spellingErrors(APP, TWO_SPELLINGS)).toEqual([])
  })

  it('are in title case on a button, in a menu, and in the title of a dialog that states an action', () => {
    expect(actionCaseErrorsBelow(APP, NOT_AN_ACTION)).toEqual([])
  })

  it('need each exception of this file', () => {
    const spelled = spellingErrors(APP).join('\n').toLowerCase()
    expect([...TWO_SPELLINGS].filter(key => !spelled.includes(`"${key}"`))).toEqual([])
    const cased = actionCaseErrorsBelow(APP).join('\n')
    expect([...NOT_AN_ACTION].filter(text => !cased.includes(JSON.stringify(text)))).toEqual([])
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
    expect(visibleStrings('const label = `View affected ${noun}s`')).toEqual(['View affected'])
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
      ...collectUiLabels(dir).values(),
    ].flatMap(set => [...set])).toEqual(['Close Tab'])
  })
})

describe('spellingErrors', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  /** Write the sources of a small app and return its directory. */
  function app(files) {
    const dir = scratch.create('ui-labels-')
    writeFiles(dir, files)
    return dir
  }

  it('reports two spellings of one label, with both places', () => {
    const dir = app({ 'a.tsx': '<b>Close Tab</b>', 'b/c.tsx': '\n<b>Close tab</b>' })
    expect(spellingErrors(dir)).toEqual(['write one spelling: "Close Tab" (a.tsx:1), "Close tab" (b/c.tsx:2)'])
    expect(spellingErrors(dir, new Set(['close tab']))).toEqual([])
  })

  it('accepts a label with and without its ellipsis, and a word in capital letters', () => {
    expect(spellingErrors(app({ 'a.tsx': 'const x = ["Custom", "Custom…", "Path", "PATH"]' }))).toEqual([])
  })

  it('reports three dots', () => {
    expect(spellingErrors(app({ 'a.tsx': 'const x = "Saving..."' })))
      .toEqual(['a.tsx:1: write the character "…", not three dots, in "Saving..."'])
  })
})

describe('isTitleCase', () => {
  it.each([
    'Close Tab',
    'Open in Browser',
    'Save as Version…',
    'Sign In with Passkey',
    'Download ${}',
    '${} Actions',
    'Actual Size (100%)',
    'Save & Connect',
    '⇧⌘E',
  ])('accepts %s', (label) => {
    expect(isTitleCase(label)).toBe(true)
  })

  it.each([
    'Close tab',
    'close Tab',
    'in Browser',
    'Refresh ${} models',
    'Actual size (100%)',
  ])('rejects %s', (label) => {
    expect(isTitleCase(label)).toBe(false)
  })
})

describe('actionCaseErrors', () => {
  it('reads the text of a button, the title of an icon button, and the title of a dialog', () => {
    const source = '<><button>Close tab</button>\n<IconButton title="New tab" />\n<Dialog title="Restart worker" /></>'
    expect(actionCaseErrors(source, 'a.tsx')).toEqual([
      'a.tsx:1: write the label "Close tab" in title case',
      'a.tsx:2: write the label "New tab" in title case',
      'a.tsx:3: write the label "Restart worker" in title case',
    ])
  })

  it('reads both results of a condition, and not the condition itself', () => {
    const source = '<button>{kind === "some kind" ? "Open file" : name ?? "Open Tab"}</button>'
    expect(actionCaseErrors(source, 'a.tsx')).toEqual(['a.tsx:1: write the label "Open file" in title case'])
  })

  it('reads the label of a shortcut hint', () => {
    expect(actionCaseErrors('<IconButton title={shortcutHint("New agent", "app.newAgent")} />', 'a.tsx')).toHaveLength(1)
  })

  it('accepts a question, a sentence, the progress of an action, and text outside an action', () => {
    const source = `<>
      <ConfirmDialog title="Sign out this session?" />
      <IconButton title="The agent works." />
      <button>{busy() ? "Loading more…" : "Load More"}</button>
      <button><span>two parts</span>Save ({count()} selected)</button>
      <p>Close tab</p>
      <button>{name()}</button>
    </>`
    expect(actionCaseErrors(source, 'a.tsx')).toEqual([])
  })

  it('accepts an allowed text', () => {
    expect(actionCaseErrors('<button>vs Working</button>', 'a.tsx', new Set(['vs Working']))).toEqual([])
  })
})
