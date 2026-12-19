import { chmodSync, existsSync, mkdirSync, mkdtempSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { removeTree } from './removeTree'

let root: string

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), 'remove-tree-'))
})

afterEach(() => {
  removeTree(root)
})

/** A directory tree whose two inner directories lost the write permission, as a Codewhale plugin snapshot does. */
function readOnlyTree(): string {
  const tree = join(root, 'tree')
  const inner = join(tree, 'snapshot', 'assets')
  mkdirSync(inner, { recursive: true })
  writeFileSync(join(inner, 'picture.png'), 'bytes', { mode: 0o400 })
  chmodSync(inner, 0o500)
  chmodSync(join(tree, 'snapshot'), 0o500)
  return tree
}

describe('removeTree', () => {
  it('deletes a tree and accepts an absent one', () => {
    const tree = join(root, 'tree')
    mkdirSync(join(tree, 'child'), { recursive: true })
    writeFileSync(join(tree, 'child', 'file'), 'text')
    removeTree(tree)
    expect(existsSync(tree)).toBe(false)
    expect(() => removeTree(tree)).not.toThrow()
  })

  it.skipIf(process.platform === 'win32' || process.getuid?.() === 0)('deletes a tree whose directories have no write permission', () => {
    const tree = readOnlyTree()
    expect(() => rmSync(tree, { recursive: true, force: true })).toThrow(/EACCES|EPERM|ENOTEMPTY/)
    removeTree(tree)
    expect(existsSync(tree)).toBe(false)
  })

  it.skipIf(process.platform === 'win32' || process.getuid?.() === 0)('changes nothing that a symbolic link in the tree points at', () => {
    const outside = join(root, 'outside')
    mkdirSync(outside)
    writeFileSync(join(outside, 'kept'), 'text')
    chmodSync(outside, 0o500)
    const tree = readOnlyTree()
    symlinkSync(outside, join(tree, 'link'))
    removeTree(tree)
    expect(existsSync(tree)).toBe(false)
    expect(existsSync(join(outside, 'kept'))).toBe(true)
    expect(statSync(outside).mode & 0o777).toBe(0o500)
  })
})
