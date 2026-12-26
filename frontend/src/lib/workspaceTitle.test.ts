import type { WorkspaceTitle } from './workspaceTitle'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { DEFAULT_WORKSPACE_TITLE, searchableWorkspaceTitle, titleFromCheckout, titleFromLaunch, workspaceTitleText } from './workspaceTitle'

const everySource = {
  prompt: 'Fix the login',
  command: 'make test',
  newBranch: 'feat/pkce',
  workingDir: '/src/leapmux',
}

// `TestCheckoutTitle_Conformance` in Go reads the same cases.
describe('titleFromCheckout', () => {
  const path = resolve(dirname(fileURLToPath(import.meta.url)), '../../../testdata/checkout_title_conformance.json')
  const { cases } = JSON.parse(readFileSync(path, 'utf8')) as { cases: Array<Parameters<typeof titleFromCheckout>[0] & { name: string, title: string }> }

  it.each(cases)('gives $name the title $title', ({ title, ...sources }) => {
    expect(titleFromCheckout(sources)).toBe(title)
  })
})

describe('titleFromLaunch', () => {
  it('takes the first source that the launch has', () => {
    expect(titleFromLaunch(everySource)).toBe('Fix the login')
    expect(titleFromLaunch({ ...everySource, prompt: ' \n ' })).toBe('make test')
    expect(titleFromLaunch({ ...everySource, prompt: '', command: undefined })).toBe('feat/pkce')
    expect(titleFromLaunch({ workingDir: '/src/leapmux/' })).toBe('leapmux')
    expect(titleFromLaunch({})).toBe(DEFAULT_WORKSPACE_TITLE)
  })

  it.each([
    ['Add PKCE tests. Then rotate the token.', 'Add PKCE tests'],
    ['Why does it fail? It worked.', 'Why does it fail'],
    ['Fix the build, then push', 'Fix the build'],
    ['Fix main.go and v1.2.3 of the client', 'Fix main.go and v1.2.3 of the client'],
    ['first line\nsecond line', 'first line'],
    ['로그인 오류를 고쳐 줘。 그다음', '로그인 오류를 고쳐 줘'],
    ['... then what', '... then what'],
  ])('takes the first clause of the prompt %j', (prompt, title) => {
    expect(titleFromLaunch({ prompt })).toBe(title)
  })

  it('cuts a long prompt at a word, within 60 characters', () => {
    const title = titleFromLaunch({ prompt: 'word '.repeat(40) })
    expect(title).toBe(Array.from({ length: 12 }, () => 'word').join(' '))
    expect([...titleFromLaunch({ prompt: 'é'.repeat(200) })]).toHaveLength(60)
    expect(titleFromLaunch({ prompt: '語'.repeat(200) }), 'the limit of a name counts bytes').toBe('語'.repeat(42))
    expect([...titleFromLaunch({ prompt: '😀'.repeat(200) })].every(character => character === '😀')).toBe(true)
  })

  it.each([
    ['/', DEFAULT_WORKSPACE_TITLE],
    ['~', DEFAULT_WORKSPACE_TITLE],
    ['C:\\', DEFAULT_WORKSPACE_TITLE],
    ['C:\\src\\web app\\', 'web app'],
    ['~/src/api', 'api'],
  ])('reads the name of the folder %j', (workingDir, title) => {
    expect(titleFromLaunch({ workingDir })).toBe(title)
  })
})

describe('the text of a title', () => {
  it.each([
    [{ kind: 'known', title: 'Auth', changeId: 'x' }, 'Auth', 'Auth'],
    [{ kind: 'known', title: '', changeId: '' }, 'Untitled workspace', ''],
    [{ kind: 'loading' }, 'Loading title…', ''],
    [{ kind: 'unavailable' }, 'Title unavailable', ''],
  ] satisfies [WorkspaceTitle, string, string][])('%o', (title, text, searchable) => {
    expect(workspaceTitleText(title)).toBe(text)
    expect(searchableWorkspaceTitle(title)).toBe(searchable)
  })
})
