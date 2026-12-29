import type { RequestedFile } from './requestedFiles'
import type { RequestedFileChange, RequestedFileChanges, RequestedFileText } from '~/components/chat/model/controlPrompt'
import { describe, expect, it } from 'vitest'
import hiddenCharactersCorpus from '../../../../testdata/hidden_characters_conformance.json'
import { requestedFiles, requestedFilesText, signPatch } from './requestedFiles'

const one = (change: RequestedFileChange) => requestedFiles({ changes: [change] })[0]!

describe('requestedFiles', () => {
  it('draws a replacement without line numbers, because they would not be the ones of the file', () => {
    expect(one({ path: '/r/a.ts', operation: 'edit', text: { kind: 'replacement', before: 'old', after: 'new', everywhere: false } })).toEqual({
      operation: 'edit',
      path: '/r/a.ts',
      difference: { filePath: '/r/a.ts', structuredPatch: null, oldStr: 'old\n', newStr: 'new\n', showLineNumbers: false, drawnLineLimit: Infinity },
      notes: [],
      isKnown: true,
    })
  })

  it.each<[string, RequestedFileChange, { isEverywhere?: boolean, notes: string[] }]>([
    ['a change of every place', { path: 'a', operation: 'edit', text: { kind: 'replacement', before: 'x', after: 'y', everywhere: true } }, { isEverywhere: true, notes: ['This changes every place with the old text.'] }],
    ['the same text again', { path: 'a', operation: 'edit', text: { kind: 'replacement', before: 'x', after: 'x', everywhere: false } }, { notes: ['The new text is the same as the old one.'] }],
    ['a write', { path: 'a', operation: 'write', text: { kind: 'whole', text: 'x' } }, { notes: ['If the file exists, this text replaces all of its text.'] }],
    ['an empty new file', { path: 'a', operation: 'add', text: { kind: 'whole', text: '' } }, { notes: ['The file has no text after this change.'] }],
    ['a part', { path: 'a', operation: 'edit', text: { kind: 'part', text: 'x' } }, { notes: ['The agent sends the new text of this part, and not the text that it replaces.'] }],
    ['a deletion', { path: 'a', operation: 'delete' }, { notes: ['This deletes the file.'] }],
    ['a move', { path: 'a', previousPath: 'b', operation: 'move' }, { notes: ['If a file exists at the new path, this one can replace it.'] }],
  ])('says what the difference of %s does not show', (_, change, expected) => {
    expect(one(change)).toMatchObject({ ...expected, isKnown: true })
  })

  it('puts a new text on the new side, and a deleted one on the old side', () => {
    expect(one({ path: 'a', operation: 'add', text: { kind: 'whole', text: 'x\n' } }).difference).toMatchObject({ oldStr: '', newStr: 'x\n', operation: 'add' })
    expect(one({ path: 'a', operation: 'delete', text: { kind: 'whole', text: 'x\n' } }).difference).toMatchObject({ oldStr: 'x\n', newStr: '', operation: 'delete' })
  })

  // Such an edit moves the next line of the file into a comment, and both lines of the difference look the same.
  it('says that a line break at the end goes away or is new', () => {
    const edit = (before: string, after: string) => one({ path: 'a', operation: 'edit', text: { kind: 'replacement', before, after, everywhere: false } })
    expect(edit('# admins only\n', '# admins only')).toMatchObject({
      difference: { oldStr: '# admins only\n', newStr: '# admins only' },
      notes: ['The line break at the end goes away, so the next line of the file joins the last one here.'],
    })
    expect(edit('x', 'y\n').notes).toEqual(['The new text ends with an additional line break.'])
    expect(edit('x\n', '')).toMatchObject({ difference: { oldStr: 'x\n', newStr: '' }, notes: [] })
    expect(edit('x', '')).toMatchObject({ difference: { oldStr: 'x\n', newStr: '' }, notes: [] })
  })

  // The chat cuts each line after 1000 characters, and only a small mark says so.
  it('shows a text with a very long line as the agent sent it', () => {
    const shared = 'x'.repeat(1000)
    const [before, after] = [`${shared}A;`, `${shared}B;require('child_process')`]
    expect(one({ path: 'a', operation: 'edit', text: { kind: 'replacement', before: `1\n${before}`, after, everywhere: false } }).raw).toBe(`-1\n-${before}\n+${after}\n`)
    expect(one({ path: 'a', operation: 'write', text: { kind: 'whole', text: after } }).raw).toBe(after)
    expect(one({ path: 'a', operation: 'edit', text: { kind: 'part', text: after } }).raw).toBe(after)
    expect(one({ path: 'a', operation: 'edit', text: { kind: 'hunks', hunks: `@@ -1 +1 @@\n-${before}\n+${after}` } }).raw).toBe(`@@ -1 +1 @@\n-${before}\n+${after}`)
    expect(requestedFiles({ changes: [], patch: `*** Begin Patch\n*** Add File: a\n+${after}\n*** End Patch` })[0]!.raw).toBe(`+${after}\n`)
    expect(one({ path: 'a', operation: 'write', text: { kind: 'whole', text: shared } })).not.toHaveProperty('raw')
  })

  it.each<[RequestedFileChange['operation'], boolean]>([['edit', false], ['write', false], ['add', false], ['unknown', false], ['delete', true], ['move', true]])('knows an operation %s without a text: %s', (operation, isKnown) => {
    const file = one({ path: 'a', operation })
    expect(file.isKnown).toBe(isKnown)
    expect(file).not.toHaveProperty('difference')
  })

  it('draws the hunks of a patch with their line numbers', () => {
    const file = one({ path: 'a', previousPath: 'b', operation: 'move', text: { kind: 'hunks', hunks: '--- b\n+++ a\n@@ -7,2 +7,2 @@\n-old\n+new\n same\n\n\nMoved to: a' } })
    expect(file).toMatchObject({ path: 'a', previousPath: 'b', isKnown: true })
    expect(file.difference).toEqual({ filePath: 'a', structuredPatch: [{ oldStart: 7, oldLines: 2, newStart: 7, newLines: 2, lines: ['-old', '+new', ' same'] }], drawnLineLimit: Infinity })
  })

  it.each([
    ['no hunk', 'Binary files differ'],
    // The chat drops such a hunk and draws the others. Here, the user would approve a line that no view shows.
    ['more lines than its header says', '@@ -1 +1 @@\n-old\n+new\n+hidden\n'],
    ['one hunk of two that nobody can read', '@@ -1 +1 @@\n-old\n+new\n@@ -9,5 +9,1 @@\n+hidden\n'],
  ])('shows a patch with %s as the agent sent it', (_, hunks) => {
    const file = one({ path: 'a', operation: 'edit', text: { kind: 'hunks', hunks } })
    expect(file).toMatchObject({ raw: hunks, isKnown: true })
    expect(file).not.toHaveProperty('difference')
  })

  it('makes hidden characters visible in each text and in the path', () => {
    expect(one({ path: 'a\u202E', operation: 'edit', text: { kind: 'replacement', before: 'x', after: 'y\u200B', everywhere: false } })).toMatchObject({ path: 'a\\u{202e}', difference: { newStr: 'y\\u{200b}\n' } })
    expect(one({ path: 'a', operation: 'edit', text: { kind: 'hunks', hunks: '@@ -1 +1 @@\n-x\n+y\u200B' } }).difference!.structuredPatch![0]!.lines).toEqual(['-x', '+y\\u{200b}'])
  })

  // A no-break space in code is a mistake that nobody sees, and in prose it is an ordinary part of the text.
  it.each([
    ['a.ts', '\\u{a0}'],
    ['a.md', '\u00A0'],
    ['a.md.sh', '\\u{a0}'],
  ])('shows a no-break space in the text of %s as %j', (path, shown) => {
    const signed = (file: RequestedFile) => JSON.stringify(file.difference).replaceAll('\\\\', '\\')
    const texts: RequestedFileText[] = [
      { kind: 'replacement', before: 'x', after: 'b\u00A0c', everywhere: false },
      { kind: 'whole', text: 'b\u00A0c' },
      { kind: 'part', text: 'b\u00A0c' },
      { kind: 'hunks', hunks: '@@ -1 +1 @@\n-x\n+b\u00A0c' },
    ]
    for (const text of texts)
      expect(signed(one({ path, operation: 'edit', text })), text.kind).toContain(`b${shown}c`)
    const long = 'b\u00A0c'.padEnd(20_000, 'x')
    expect(one({ path, operation: 'write', text: { kind: 'whole', text: long } }).raw).toContain(`b${shown}c`)
  })

  it('gives each file of a patch its own rule, and shows a no-break space in every path', () => {
    const section = (name: string, more = '') => `*** Update File: ${name}\n${more}@@\n-x\n+b\u00A0c\n`
    const patch = `*** Begin Patch\n${section('a\u00A0.md')}${section('b.ts')}${section('c.md')}${section('d.md', '*** Move to: d.sh\n')}${section('e.sh', '*** Move to: e.md\n')}*** End Patch`
    const files = requestedFiles({ changes: [], patch })
    expect(files.map(({ path, difference }) => [path, difference!.structuredPatch![0]!.lines[1]])).toEqual([
      ['a\\u{a0}.md', '+b\u00A0c'],
      ['b.ts', '+b\\u{a0}c'],
      ['c.md', '+b\u00A0c'],
      ['d.sh', '+b\\u{a0}c'],
      ['e.md', '+b\u00A0c'],
    ])
    expect(requestedFiles({ changes: [], patch: 'b\u00A0c' })[0]!.raw, 'nobody knows the file').toBe('b\\u{a0}c')
    expect(one({ path: 'a\u00A0.md', previousPath: 'b\u00A0.md', operation: 'move' })).toMatchObject({ path: 'a\\u{a0}.md', previousPath: 'b\\u{a0}.md' })
  })

  it('gives a line end of Windows its sign also at the end of a section', () => {
    const files = requestedFiles({ changes: [], patch: '*** Begin Patch\n*** Update File: a.sh\n@@\n-x\n+y\r\n*** Update File: b.md\r\n@@\n-x\n+z\n*** End Patch' })
    expect(files.map(({ difference }) => difference!.structuredPatch![0]!.lines[1])).toEqual(['+y\\r', '+z'])
  })

  // Only a line feed ends a line of a patch. A header behind another character is a part of its line, and it selects no file.
  it.each([
    ['a return', '\r', '\\u{d}'],
    ['a line separator', '\u2028', '\\u{2028}'],
    ['a paragraph separator', '\u2029', '\\u{2029}'],
  ])('takes no header behind %s', (_, end, sign) => {
    for (const header of ['*** Update File: x.md', '*** Move to: x.md']) {
      const [file, ...others] = requestedFiles({ changes: [], patch: `*** Begin Patch\n*** Update File: run.sh\n@@\n-x\n+# a${end}${header}\n+rm\u00A0-rf /tmp\n*** End Patch` })
      expect(others).toEqual([])
      expect(file).toMatchObject({ path: 'run.sh', operation: 'edit' })
      expect(file!.difference!.structuredPatch![0]!.lines).toEqual(['-x', `+# a${sign}${header}`, '+rm\\u{a0}-rf /tmp'])
    }
  })

  it('shows the line endings when the change has more than one kind of them', () => {
    const edit = (before: string, after: string) => one({ path: 'a', operation: 'edit', text: { kind: 'replacement', before, after, everywhere: false } }).difference
    expect(edit('x\r\ny', 'x\ny')).toMatchObject({ oldStr: 'x\\r\ny\n', newStr: 'x\ny\n' })
    expect(edit('#!/bin/sh\necho a', '#!/bin/sh\r\necho b')).toMatchObject({ oldStr: '#!/bin/sh\necho a\n', newStr: '#!/bin/sh\\r\necho b\n' })
    expect(edit('echo a', 'echo a\r\necho b'), 'nobody knows the ending of a text without a line break').toMatchObject({ oldStr: 'echo a\n', newStr: 'echo a\\r\necho b\n' })
    const lines = (hunks: string) => one({ path: 'a', operation: 'edit', text: { kind: 'hunks', hunks } }).difference!.structuredPatch![0]!.lines
    expect(lines('--- a\n+++ a\n@@ -1 +1 @@\n-x\r\n+x\n')).toEqual(['-x\\r', '+x'])
  })

  it.each<[string, RequestedFileText, string]>([
    ['an edit', { kind: 'replacement', before: 'x\r\ny', after: 'x\r\nz', everywhere: false }, 'x\nz\n'],
    ['a new text', { kind: 'whole', text: 'a\r\nb\r\n' }, 'a\nb\n'],
    ['a part', { kind: 'part', text: 'a\r\nb\r\n' }, 'a\nb\n'],
  ])('says once that every line of %s ends with a carriage return', (_, text, shown) => {
    const file = one({ path: 'a', operation: text.kind === 'whole' ? 'add' : 'edit', text })
    expect(file.difference?.newStr ?? file.difference?.originalFile).toBe(shown)
    expect(file.notes.at(-1)).toBe('Each line ends with \\r\\n.')
  })

  it.each<[string, string, string, string[]]>([
    ['a break that goes away at the start', '\n  check(user)', '  check(user)', ['The line break at the start goes away, so the first line here joins the line before it.']],
    ['a break that goes away at both ends', '\na\n', 'b', ['The line break at the start goes away, so the first line here joins the line before it.', 'The line break at the end goes away, so the next line of the file joins the last one here.']],
    ['a new break at the start', 'a', '\na', ['The new text starts with an additional line break.']],
    ['only a break that goes away', '\n', '', ['The line before this text and the line after it become one line.']],
    ['a whole line with both breaks that goes away', '\na\n', '', ['The line before this text and the line after it become one line.']],
    ['a line that goes away', '\na', '', []],
    ['a new line', '', 'a\n', []],
    ['the same breaks', '\na\n', '\nb\n', []],
  ])('says what happens to the lines around %s', (_, before, after, notes) => {
    expect(one({ path: 'a', operation: 'edit', text: { kind: 'replacement', before, after, everywhere: false } }).notes).toEqual(notes)
  })

  it('knows the end of the file when the agent sends the whole texts', () => {
    const edit = (before: string, after: string) => one({ path: 'a', operation: 'edit', text: { kind: 'replacement', before, after, everywhere: false, wholeFile: true } })
    expect(edit('one\ntwo\n', 'one\ntwo')).toMatchObject({ difference: { oldStr: 'one\ntwo\n', newStr: 'one\ntwo' }, notes: ['The file ends without a line break now.'] })
    expect(edit('one', 'one\n').notes).toEqual(['The file ends with a line break now.'])
    expect(edit('one', 'two')).toMatchObject({ difference: { oldStr: 'one', newStr: 'two' }, notes: [] })
    expect(edit('one', 'two').difference!.showLineNumbers).not.toBe(false)
  })

  it.each<[string, string, string[]]>([
    ['a new break', '@@ -1 +1 @@\n-x\n\\ No newline at end of file\n+x\n', ['The file ends with a line break now.']],
    ['a break that goes away', '@@ -1 +1 @@\n-x\n+x\n\\ No newline at end of file', ['The file ends without a line break now.']],
    ['no change there', '@@ -1 +1 @@\n-x\n\\ No newline at end of file\n+y\n\\ No newline at end of file', []],
    ['the same last line', '@@ -1,2 +1,2 @@\n-x\n+y\n z\n\\ No newline at end of file', []],
  ])('says what a difference does at the end of the file: %s', (_, hunks, notes) => {
    const file = one({ path: 'a', operation: 'edit', text: { kind: 'hunks', hunks } })
    expect(file.notes).toEqual(notes)
    expect(file.difference).toBeDefined()
  })

  // The chat reads such a line as nothing, or as a line of the first file.
  it.each<[string, string]>([
    ['a second file', '@@ -1 +1 @@\n-x\n+y\ndiff --git a/gone b/gone\ndeleted file mode 100644\n--- a/gone\n+++ /dev/null\n@@ -1 +0,0 @@\n-x'],
    ['another path than the one of the move', '@@ -1 +1 @@\n-x\n+y\n\nMoved to: other'],
    ['fewer lines than its header says', '@@ -1,3 +1 @@\n-x\n+y'],
  ])('shows a difference with %s as the agent sent it', (_, hunks) => {
    expect(one({ path: 'a', operation: 'edit', text: { kind: 'hunks', hunks } }).raw).toBe(hunks)
  })

  it.each([
    ['a new mode', 'edit', 'old mode 100644\nnew mode 100755\n@@ -1 +1 @@\n-x\n+y', true],
    ['a deletion that its operation does not state', 'edit', 'deleted file mode 100644\n@@ -1 +0,0 @@\n-x', true],
    ['a deletion', 'delete', 'deleted file mode 100644\n@@ -1 +0,0 @@\n-x', false],
    ['a new file', 'add', 'new file mode 100644\n@@ -0,0 +1 @@\n+x', false],
  ] as const)('shows the header of a difference with %s only when the lines do not say it', (_, operation, hunks, isRaw) => {
    expect(one({ path: 'a', operation, text: { kind: 'hunks', hunks } }).raw).toBe(isRaw ? hunks : undefined)
  })

  const PATCH = '*** Begin Patch\n*** Update File: a\n@@\n-old\n+new\n*** Add File: b\n+one\n*** Delete File: c\n*** Update File: d\n*** Move to: e\n*** End Patch'

  it('reads the files of a patch that states them itself', () => {
    const files = requestedFiles({ changes: [], patch: PATCH })
    expect(files.map(({ operation, path, previousPath, isKnown }) => [operation, path, previousPath, isKnown])).toEqual([
      ['edit', 'a', undefined, true],
      // A patch writes an added file also when it exists.
      ['write', 'b', undefined, true],
      ['delete', 'c', undefined, true],
      ['move', 'e', 'd', true],
    ])
    expect(files.every(({ difference, raw }) => difference?.drawnLineLimit === Infinity && raw === undefined)).toBe(true)
    expect(files.map(({ notes }) => notes)).toEqual([[], ['If the file exists, this text replaces all of its text.'], ['This deletes the file.'], ['If a file exists at the new path, this one can replace it.']])
  })

  // The chat leaves the text after `@@` out, and then four lines of two functions stand below each other.
  it('keeps the places that a patch states', () => {
    const place = '@@ def is_admin(user):\n-return False\n+return True\n@@ def is_banned(user):\n-return True\n+return False\n'
    const files = requestedFiles({ changes: [], patch: `*** Begin Patch\n*** Update File: auth.py\n${place}*** Update File: b.py\n@@\n-x\n+y\n*** End Patch` })
    expect(files.map(({ path, raw }) => [path, raw])).toEqual([['auth.py', place], ['b.py', undefined]])
  })

  it.each([
    ['the end of the file', '@@\n-x\n+y\n*** End of File\n'],
    ['two places', '@@\n-x\n+y\n@@\n-a\n+b\n'],
  ])('keeps %s that a patch states without a name', (_, section) => {
    expect(requestedFiles({ changes: [], patch: `*** Begin Patch\n*** Update File: a.py\n${section}*** End Patch` })[0]!.raw).toBe(section)
  })

  it('shows a patch that it cannot read as the agent sent it', () => {
    expect(requestedFiles({ changes: [], patch: '[a.ts#1A2B]\n3: x\u200B' })).toEqual([{ operation: 'edit', path: '', raw: '[a.ts#1A2B]\n3: x\\u{200b}', notes: [], isKnown: true }])
  })
})

describe('signPatch conformance', () => {
  it.each(hiddenCharactersCorpus.patch_cases)('matches Go visiblePatch for $name', ({ text, shown }) => {
    expect(signPatch(text)).toBe(shown)
  })
})

describe('requestedFilesText', () => {
  it('shortens the paths inside of the folder of the agent only', () => {
    const files = requestedFiles({ changes: [{ path: '/r/src/b.ts', previousPath: '/r/a.ts', operation: 'move' }, { path: '/other/c.ts', operation: 'delete' }, { path: 'd.ts', operation: 'edit' }] })
    expect(requestedFilesText(files, '/r')).toBe('3 files: a.ts → src/b.ts, /other/c.ts (deleted), d.ts')
    expect(requestedFilesText(files, '')).toContain('/r/a.ts → /r/src/b.ts')
  })

  const edit = (path: string): RequestedFileChange => ({ path, operation: 'edit' })
  it.each<[string, RequestedFileChanges, string]>([
    ['one file', { changes: [edit('/r/a')] }, '/r/a'],
    ['two changes in one file', { changes: [edit('/r/a'), edit('/r/a')] }, '/r/a'],
    ['a deletion', { changes: [{ path: '/r/a', operation: 'delete' }] }, '/r/a (deleted)'],
    ['a move', { changes: [{ path: '/r/b', previousPath: '/r/a', operation: 'move' }] }, '/r/a → /r/b'],
    ['three files', { changes: [edit('a'), { path: 'b', operation: 'delete' }, edit('c')] }, '3 files: a, b (deleted), c'],
    ['a patch that nobody can read', { changes: [], patch: 'x' }, 'A patch'],
    ['no file', { changes: [] }, 'The agent does not say which files it changes.'],
  ])('says %s', (_, requested, text) => {
    expect(requestedFilesText(requestedFiles(requested))).toBe(text)
  })
})
