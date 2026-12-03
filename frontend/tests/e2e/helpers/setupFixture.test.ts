import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { setupFixtureEnvironment } from './setupFixture'

describe('setupFixtureEnvironment', () => {
  let root: string
  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'setup-fixture-'))
  })
  afterEach(() => rmSync(root, { recursive: true, force: true }))

  it('keeps separate OS accounts and tool locations for two workers', () => {
    const one = setupFixtureEnvironment(root, join(root, 'one'), 'one', join(root, 'data-one'), {})
    const two = setupFixtureEnvironment(root, join(root, 'two'), 'two', join(root, 'data-two'), {})
    expect(one.LEAPMUX_SETUP_TEST_ACCOUNT).toBe('one')
    expect(two.LEAPMUX_SETUP_TEST_ACCOUNT).toBe('two')
    expect(one.LEAPMUX_SETUP_TEST_ROOT).toBe(two.LEAPMUX_SETUP_TEST_ROOT)
    expect(one.HOME).not.toBe(two.HOME)
    expect(one.CLAUDE_CONFIG_DIR).toBe(join(one.HOME!, '.claude'))
    expect(one.ZDOTDIR).toBe(one.HOME)
  })

  it('refuses a harness configuration outside the run before creating it', () => {
    const other = mkdtempSync(join(tmpdir(), 'setup-foreign-'))
    try {
      mkdirSync(join(root, 'home'))
      expect(() => setupFixtureEnvironment(root, join(root, 'home'), 'one', join(root, 'data'), {
        CLAUDE_CONFIG_DIR: join(other, 'claude'),
      })).toThrow('outside')
    }
    finally {
      rmSync(other, { recursive: true, force: true })
    }
  })
})
