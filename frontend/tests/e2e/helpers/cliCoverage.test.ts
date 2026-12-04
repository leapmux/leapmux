import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { auditE2ECLICoverage, extractCoveredCommandsFromSource, leapmuxCommandsInShellLine } from './cliCoverage'

const HELPERS_DIR = fileURLToPath(new URL('.', import.meta.url))
const E2E_DIR = resolve(HELPERS_DIR, '..')
const REPO_ROOT = resolve(E2E_DIR, '..', '..', '..')

describe('CLI E2E command coverage', () => {
  it('extracts static, loop, and helper-parameterized CLI commands from TypeScript AST', () => {
    const known = new Set([
      'admin user create',
      'daemon hub enable',
      'daemon hub start',
      'events',
    ])
    const sample = `
      async function runVerbs(mode: 'hub') {
        for (const verb of ['enable', 'start'] as const) {
          await runCLILocal(['daemon', mode, verb, '--data-dir', '/tmp/x'])
        }
      }
      await runVerbs('hub')
      await runCLI(cli, ['admin', 'user', 'create', 'alice'])
      startControlEventStream(cli, [])
    `
    const found = extractCoveredCommandsFromSource(sample, 'sample.spec.ts', known)
    expect([...found].sort()).toEqual([
      'admin user create',
      'daemon hub enable',
      'daemon hub start',
      'events',
    ])
  })

  it('counts only the argument array passed to the developer tools fixture runner', () => {
    const commands = new Set(['setup status', 'setup result', 'setup retire'])
    const source = `
      const resultArgs = ['setup', 'result', operation]
      await runDeveloperToolsCLI(home, resultArgs)
      await runDeveloperToolsCLI(home, ['setup', 'status', '--json'], env)
      await unrelatedHelper(home, ['setup', 'retire', operation])
    `
    expect([
      ...extractCoveredCommandsFromSource(source, 'fixture.spec.ts', commands),
    ].sort())
      .toEqual(['setup result', 'setup status'])
  })

  it('puts the command path of a prefixing runner before its arguments', () => {
    const known = new Set([
      'browser get value',
      'browser list',
      'browser page list',
      'get value',
      'list',
    ])
    const sample = `
      await browserCLI(cli, ['get', 'value', ref, '--tab', tabId])
      await browserCLI(cli, ['list'])
      const pages = ['page', 'list', '--tab', tabId]
      await browserCLI(cli, pages)
    `
    const found = extractCoveredCommandsFromSource(sample, 'sample.spec.ts', known)
    // "get value" and "list" are leaves too, but the calls run them below "browser".
    expect([...found].sort()).toEqual([
      'browser get value',
      'browser list',
      'browser page list',
    ])
  })

  it('counts the leapmux commands of a scripted agent\'s shell tool call', () => {
    const known = new Set([
      'browser click',
      'browser console',
      'browser open',
      'browser snapshot',
      'browser wait',
      'agent send',
    ])
    const sample = `
      bashToolCall(AgentProvider.CLAUDE_CODE, 'open', \`leapmux browser open \${url}\`)
      bashToolCall(AgentProvider.CLAUDE_CODE, 'look', 'leapmux browser snapshot -i')
      bashToolCall(AgentProvider.CLAUDE_CODE, 'act', 'leapmux browser click {{save}} 2>&1; echo "EXIT=$?"')
      bashToolCall(AgentProvider.CLAUDE_CODE, 'wait', 'leapmux browser wait --agent-control&&leapmux browser console|cat')
    `
    const found = extractCoveredCommandsFromSource(sample, 'sample.spec.ts', known)
    expect([...found].sort()).toEqual([
      'browser click',
      'browser console',
      'browser open',
      'browser snapshot',
      'browser wait',
    ])
  })

  it('reads a command that follows a substitution of the line', () => {
    const known = new Set(['browser list', 'browser open'])
    const sample = `
      bashToolCall(AgentProvider.CLAUDE_CODE, 'cd', \`cd \${dir} && leapmux browser list\`)
      bashToolCall(AgentProvider.CLAUDE_CODE, 'open', \`\${prefix} leapmux browser open \${url}\`)
    `
    expect([
      ...extractCoveredCommandsFromSource(sample, 'sample.spec.ts', known),
    ].sort()).toEqual(['browser list', 'browser open'])
  })

  it('ignores a shell line that the audit cannot read', () => {
    const known = new Set(['browser click', 'agent send'])
    const sample = `
      bashToolCall(AgentProvider.CLAUDE_CODE, 'computed', command)
      bashToolCall(AgentProvider.CLAUDE_CODE, 'substituted', \`leapmux \${verb} click\`)
      bashToolCall(AgentProvider.CLAUDE_CODE, 'no-command')
      otherToolCall(AgentProvider.CLAUDE_CODE, 'other', 'leapmux browser click e1')
    `
    expect([
      ...extractCoveredCommandsFromSource(sample, 'sample.spec.ts', known),
    ]).toEqual([])
  })

  it('exercises every runnable leaf command of the leapmux binary in Playwright E2E specs', () => {
    const { leafCommands, uncovered } = auditE2ECLICoverage(REPO_ROOT, E2E_DIR)
    expect(leafCommands.length).toBeGreaterThan(250)
    expect(uncovered, `Uncovered CLI leaf commands (${uncovered.length}):\n${uncovered.join('\n')}`).toEqual([])
  })
})

describe('leapmuxCommandsInShellLine', () => {
  it('returns nothing for a line without leapmux', () => {
    expect(leapmuxCommandsInShellLine('')).toEqual([])
    expect(leapmuxCommandsInShellLine('echo leapmux-browser; ls')).toEqual([])
  })

  it('returns each command of a compound line, without its flags', () => {
    expect(leapmuxCommandsInShellLine('leapmux browser fill e1 ada --tab t1 && leapmux browser click e2 >out.txt 2>&1; echo $(leapmux browser list -q)')).toEqual([
      ['browser', 'fill', 'e1', 'ada', 't1'],
      ['browser', 'click', 'e2'],
      ['browser', 'list'],
    ])
  })

  it('ends a command at an or-list, at an input redirection, and at a redirection of a numbered stream', () => {
    expect(leapmuxCommandsInShellLine('leapmux browser click e1||leapmux browser list <in.txt')).toEqual([
      ['browser', 'click', 'e1'],
      ['browser', 'list'],
    ])
    expect(leapmuxCommandsInShellLine('leapmux browser console 2>/dev/null')).toEqual([
      ['browser', 'console'],
    ])
  })

  it('ends a command at a subshell', () => {
    expect(leapmuxCommandsInShellLine('(leapmux browser list)')).toEqual([
      ['browser', 'list'],
    ])
  })

  it('ends a command at a substitution and returns a bare leapmux as empty', () => {
    expect(leapmuxCommandsInShellLine('leapmux browser open \u0000 x')).toEqual([
      ['browser', 'open'],
    ])
    expect(leapmuxCommandsInShellLine('leapmux')).toEqual([[]])
  })
})
