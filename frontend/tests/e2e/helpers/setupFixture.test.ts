import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { ohMyPiAgentDirectory } from './ohMyPiEnvironment'
import { setupFixtureEnvironment, setupWorkerFixtureEnvironment } from './setupFixture'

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

  it.each(['home', 'data'])('rejects a %s directory that resolves to the shared root', (alias) => {
    const link = join(root, 'alias')
    symlinkSync(root, link, 'junction')
    const home = alias === 'home'
      ? link
      : join(root, 'fresh-home')
    const data = alias === 'data'
      ? link
      : join(root, 'data')
    expect(() => setupFixtureEnvironment(root, home, 'fixture', data, {})).toThrow('private directory')
    expect(existsSync(join(root, '.config'))).toBe(false)
    expect(existsSync(join(root, 'fresh-home'))).toBe(false)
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

describe('setupWorkerFixtureEnvironment', () => {
  it('copies only the Oh My Pi mock configuration and keeps Worker edits on restart', () => {
    const root = mkdtempSync(join(tmpdir(), 'setup-omp-'))
    try {
      const base = {
        HOME: join(root, 'suite'),
        OMP_PROFILE: 'test',
      }
      const source = ohMyPiAgentDirectory(base.HOME, base.OMP_PROFILE)
      mkdirSync(source, { recursive: true })
      const settings = ['models.yml', 'config.yml', 'mcp.json']
      for (const file of [...settings, 'auth.json'])
        writeFileSync(join(source, file), file)
      const data = join(root, 'worker')
      const worker = setupWorkerFixtureEnvironment(root, data, base)
      const target = ohMyPiAgentDirectory(worker.HOME!, base.OMP_PROFILE)
      for (const file of settings)
        expect(readFileSync(join(target, file), 'utf8')).toBe(file)
      expect(existsSync(join(target, 'auth.json'))).toBe(false)
      writeFileSync(join(target, 'config.yml'), 'worker')
      setupWorkerFixtureEnvironment(root, data, base)
      expect(readFileSync(join(target, 'config.yml'), 'utf8')).toBe('worker')
      expect(readFileSync(join(source, 'config.yml'), 'utf8')).toBe('config.yml')
      const outside = {
        ...base,
        HOME: tmpdir(),
      }
      expect(() => setupWorkerFixtureEnvironment(root, data, outside)).toThrow('private run')
    }
    finally {
      rmSync(root, { recursive: true, force: true })
    }
  })

  it('copies only the Muse Code settings and keeps Worker edits on restart', () => {
    const root = mkdtempSync(join(tmpdir(), 'setup-muse-'))
    try {
      const base = { XDG_CONFIG_HOME: join(root, 'suite', '.config') }
      const source = join(base.XDG_CONFIG_HOME, 'muse')
      mkdirSync(source, { recursive: true })
      for (const file of ['settings.json', 'auth.json'])
        writeFileSync(join(source, file), file)
      const data = join(root, 'worker')
      const target = join(setupWorkerFixtureEnvironment(root, data, base).XDG_CONFIG_HOME!, 'muse')
      expect(readFileSync(join(target, 'settings.json'), 'utf8')).toBe('settings.json')
      expect(existsSync(join(target, 'auth.json'))).toBe(false)
      writeFileSync(join(target, 'settings.json'), 'worker')
      setupWorkerFixtureEnvironment(root, data, base)
      expect(readFileSync(join(target, 'settings.json'), 'utf8')).toBe('worker')
      expect(() => setupWorkerFixtureEnvironment(root, data, { XDG_CONFIG_HOME: tmpdir() })).toThrow('private run')
    }
    finally {
      rmSync(root, { recursive: true, force: true })
    }
  })

  it('prevents the zsh first-run wizard and preserves the startup file on restart', () => {
    const root = mkdtempSync(join(tmpdir(), 'setup-zsh-'))
    try {
      const data = join(root, 'worker')
      const worker = setupWorkerFixtureEnvironment(root, data, {})
      const profile = join(worker.ZDOTDIR!, '.zshenv')
      expect(readFileSync(profile, 'utf8')).toBe('')
      writeFileSync(profile, 'export WORKER_MARKER=1\n')
      const restarted = setupWorkerFixtureEnvironment(root, data, {})
      expect(readFileSync(join(restarted.ZDOTDIR!, '.zshenv'), 'utf8')).toBe('export WORKER_MARKER=1\n')
    }
    finally {
      rmSync(root, { recursive: true, force: true })
    }
  })
})
