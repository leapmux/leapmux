import { describe, expect, it } from 'vitest'
import { resolveStampedBranch } from './branchStamp'

describe('resolveStampedBranch', () => {
  it.each([
    ['refs/heads/main', 'main'],
    ['refs/heads/feature/auth', 'feature/auth'],
    ['refs/heads/team/feature/auth', 'team/feature/auth'],
    ['refs/heads/origin/foo', 'origin/foo'],
    ['refs/remotes/group/origin/foo:refs/heads/foo', 'foo'],
    ['refs/remotes/mirror/auth:refs/heads/feature/auth', 'feature/auth'],
    ['refs/heads/refs/remotes/origin/foo', 'refs/remotes/origin/foo'],
  ])('derives the checked out branch from %s without consulting a newer inventory', (ref, expected) => {
    expect(resolveStampedBranch(ref)).toBe(expected)
  })
})
