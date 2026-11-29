import { appendFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { readTextIfPresent } from './fileText'

let directory: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  directory = mkdtempSync(join(scratch, 'file-text-test-'))
})

afterEach(() => rmSync(directory, { recursive: true, force: true }))

describe('readTextIfPresent', () => {
  it('returns an empty text for a file that does not exist', () => {
    expect(readTextIfPresent(join(directory, 'absent.out'))).toBe('')
  })

  it('returns the text of a file', () => {
    const path = join(directory, 'command.out')
    writeFileSync(path, 'listening on 127.0.0.1:5432\n')

    expect(readTextIfPresent(path)).toBe('listening on 127.0.0.1:5432\n')
  })

  // A spec polls the output file of a command that still writes to it.
  it('returns the text that a file holds at each read', () => {
    const path = join(directory, 'command.out')
    writeFileSync(path, 'first line\n')
    expect(readTextIfPresent(path)).toBe('first line\n')

    appendFileSync(path, 'second line\n')

    expect(readTextIfPresent(path)).toBe('first line\nsecond line\n')
  })
})
