import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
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
      const toString = () => 'fixture label'
      toString()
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
      await runDevtoolsCLI(home, resultArgs)
      await runDevtoolsCLI(home, ['setup', 'status', '--json'], env)
      await unrelatedHelper(home, ['setup', 'retire', operation])
    `
    expect([
      ...extractCoveredCommandsFromSource(source, 'fixture.spec.ts', commands),
    ].sort())
      .toEqual(['setup result', 'setup status'])
  })

  it('counts binary CLI calls and ignores unrelated helpers', () => {
    const commands = new Set(['file put', 'worker exec', 'file get'])
    const source = `
      await runCLIBinary(cli, ['file', 'put', ...flags, '-', path], input)
      await runCLIBinary(cli, ['worker', 'exec', worker], input)
      await unrelatedHelper(cli, ['file', 'get'], input)
    `
    const found = extractCoveredCommandsFromSource(source, 'binary.spec.ts', commands)
    expect([...found].sort()).toEqual(['file put', 'worker exec'])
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

  it('exercises every runnable command of the leapmux binary in Playwright E2E specs', () => {
    const { runnableCommands, uncovered } = auditE2ECLICoverage(REPO_ROOT, E2E_DIR)
    expect(runnableCommands.length).toBeGreaterThan(250)
    expect(uncovered, `Uncovered CLI commands (${uncovered.length}):\n${uncovered.join('\n')}`).toEqual([])
  })

  it('audits browser network separately from browser network show', () => {
    const scratch = join(REPO_ROOT, '.tmp')
    mkdirSync(scratch, { recursive: true })
    const e2eDir = mkdtempSync(join(scratch, 'cli-coverage-'))
    try {
      const spec = join(e2eDir, 'network.spec.ts')
      const show = 'await browserCLI(cli, [\'network\', \'show\', \'request-id\'])'
      const list = 'await browserCLI(cli, [\'network\', \'--failed\'])'
      writeFileSync(spec, `${list}\n${show}\n`)
      const both = auditE2ECLICoverage(REPO_ROOT, e2eDir)
      expect(both.runnableCommands).not.toContain('browser')
      expect(both.covered.get('browser network')).toEqual(['network.spec.ts'])
      expect(both.covered.get('browser network show')).toEqual(['network.spec.ts'])

      writeFileSync(spec, `${show}\n`)
      const onlyShow = auditE2ECLICoverage(REPO_ROOT, e2eDir)
      expect(onlyShow.uncovered).toContain('browser network')
      expect(onlyShow.uncovered).not.toContain('browser network show')
    }
    finally {
      rmSync(e2eDir, { recursive: true, force: true })
    }
  })
})

describe('leapmuxCommandsInShellLine', () => {
  it('returns nothing for a line without leapmux', () => {
    expect(leapmuxCommandsInShellLine('')).toEqual([])
    expect(leapmuxCommandsInShellLine('echo leapmux-browser; ls')).toEqual([])
  })

  it('returns each command of a compound line, stopping at flags', () => {
    expect(leapmuxCommandsInShellLine('leapmux browser fill e1 ada --tab t1 && leapmux browser click e2 >out.txt 2>&1; echo $(leapmux browser list -q)')).toEqual([
      ['browser', 'fill', 'e1', 'ada'],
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

  it('does not treat a flag value argument as a subcommand token', () => {
    expect(leapmuxCommandsInShellLine('leapmux browser network --tab show')).toEqual([
      ['browser', 'network'],
    ])
    const known = new Set(['browser network', 'browser network show'])
    const shellSample = `bashToolCall(AgentProvider.CLAUDE_CODE, 'net', 'leapmux browser network --tab show')`
    expect([
      ...extractCoveredCommandsFromSource(shellSample, 'sample.spec.ts', known),
    ]).toEqual(['browser network'])
    const runnerSample = `await browserCLI(cli, ['network', '--tab', 'show'])`
    expect([
      ...extractCoveredCommandsFromSource(runnerSample, 'sample.spec.ts', known),
    ]).toEqual(['browser network'])
  })

  it('keeps quoted arguments intact and ignores leapmux inside quotes', () => {
    expect(leapmuxCommandsInShellLine('echo "leapmux browser close" && leapmux browser handoff "Sign in && hand back" --wait')).toEqual([
      ['browser', 'handoff', 'Sign in && hand back'],
    ])
  })
})
