import { describe, expect, it } from 'vitest'
import { branchRef, checkoutLabel, refLabel } from './gitRefs'

describe('branchRef', () => {
  it('gives a local and a remote branch of the same name different refs', () => {
    expect(branchRef({ name: 'origin/main', isRemote: false })).toBe('refs/heads/origin/main')
    expect(branchRef({ name: 'origin/main', isRemote: true })).toBe('refs/remotes/origin/main')
  })
})

describe('refLabel', () => {
  it('drops the prefix of a branch, and nothing else', () => {
    expect(refLabel('refs/heads/release/1.4')).toBe('release/1.4')
    expect(refLabel('refs/remotes/origin/main')).toBe('origin/main')
    expect(refLabel('refs/heads/refs/heads/x')).toBe('refs/heads/x')
    expect(refLabel('refs/tags/v1')).toBe('refs/tags/v1')
    expect(refLabel('main')).toBe('main')
    expect(refLabel('')).toBe('')
  })
})

describe('checkoutLabel', () => {
  it('gives the local branch that the folder has after a checkout', () => {
    expect(checkoutLabel('refs/heads/release/1.4')).toBe('release/1.4')
    expect(checkoutLabel('refs/remotes/origin/feature:refs/heads/feature')).toBe('feature')
    expect(checkoutLabel('main')).toBe('main')
    expect(checkoutLabel('')).toBe('')
  })
})
