import { mkdirSync, mkdtempSync, readFileSync, rmSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createClaudeEnvironment } from './claudeEnvironment'

let homeDir: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  homeDir = mkdtempSync(join(scratch, 'claude-environment-test-'))
})

afterEach(() => rmSync(homeDir, { recursive: true, force: true }))

describe('createClaudeEnvironment', () => {
  it('points Claude Code at the given endpoint and key, and creates its configuration directory', () => {
    const env = createClaudeEnvironment({ homeDir, modelURL: 'http://127.0.0.1:4567', modelKey: 'unit-key' })
    expect(env).toEqual({
      ANTHROPIC_API_KEY: 'unit-key',
      ANTHROPIC_BASE_URL: 'http://127.0.0.1:4567',
      CLAUDE_CONFIG_DIR: join(homeDir, '.claude'),
      DISABLE_AUTOUPDATER: '1',
      CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
      DISABLE_TELEMETRY: '1',
    })
    expect(statSync(env.CLAUDE_CONFIG_DIR!).isDirectory()).toBe(true)
  })

  // Claude Code reads CLAUDE.md from each directory above its working directory, up to the root, and a git repository
  // does not stop it. Its built-in AGENTS.md plugin reads AGENTS.md and .claude/AGENTS.md from the same directories,
  // through the same loader. A spec that opens Claude Code under the run root would read the sentinel files there.
  it('excludes every Claude Code memory file and every AGENTS.md, so the agent reads no instruction file above it', () => {
    const env = createClaudeEnvironment({ homeDir, modelURL: 'http://127.0.0.1:4567', modelKey: 'unit-key' })
    const settings = JSON.parse(readFileSync(join(env.CLAUDE_CONFIG_DIR!, 'settings.json'), 'utf8'))
    expect(settings).toEqual({
      claudeMdExcludes: [
        '**/CLAUDE.md',
        '**/CLAUDE.local.md',
        '**/.claude/CLAUDE.md',
        '**/.claude/rules/**',
        '**/AGENTS.md',
        '**/.claude/AGENTS.md',
      ],
    })
  })
})
