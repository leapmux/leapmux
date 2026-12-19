import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, statSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { writeExecutable } from './writeExecutable'

let directory: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  directory = mkdtempSync(join(scratch, 'write-executable-test-'))
})

afterEach(() => rmSync(directory, { recursive: true, force: true }))

describe('writeExecutable', () => {
  it('writes a program that a later spawn can start immediately', () => {
    const path = join(directory, 'probe')
    writeExecutable(path, '#!/bin/sh\nprintf \'started\\n\'\n')
    expect(readFileSync(path, 'utf8')).toBe('#!/bin/sh\nprintf \'started\\n\'\n')
    if (process.platform === 'win32')
      return
    expect(statSync(path).mode & 0o777).toBe(0o755)
    const result = spawnSync(path, [], { encoding: 'utf8' })
    expect(result.error).toBeUndefined()
    expect(result.status).toBe(0)
    expect(result.stdout).toBe('started\n')
  })

  it('replaces a program that already exists', () => {
    const path = join(directory, 'probe')
    writeExecutable(path, '#!/bin/sh\nprintf \'first\\n\'\n')
    writeExecutable(path, '#!/bin/sh\nprintf \'second\\n\'\n', 0o700)
    expect(readFileSync(path, 'utf8')).toBe('#!/bin/sh\nprintf \'second\\n\'\n')
    if (process.platform === 'win32')
      return
    expect(statSync(path).mode & 0o777).toBe(0o700)
    const result = spawnSync(path, [], { encoding: 'utf8' })
    expect(result.error).toBeUndefined()
    expect(result.stdout).toBe('second\n')
  })
})
