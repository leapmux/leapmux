import { describe, expect, it, vi } from 'vitest'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { readCheckoutRoots } from './fileTabCheckout'

const resolve = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({ workerGit: { resolveCheckoutRoots: resolve } }))

function found(workingDir: string) {
  return { workingDir, discovery: GitCheckoutDiscovery.WORKTREE_FOUND, checkoutRoot: '/repo' }
}

describe('readCheckoutRoots', () => {
  it('preserves exact paths and distinguishes plain and unresolved directories', async () => {
    resolve.mockReset().mockResolvedValueOnce({ results: [
      found('/a '),
      { workingDir: '/a', discovery: GitCheckoutDiscovery.NO_WORKTREE, checkoutRoot: '' },
      { workingDir: '/x', discovery: GitCheckoutDiscovery.INDETERMINATE, checkoutRoot: '' },
    ] })
    const { signal } = new AbortController()
    expect(await readCheckoutRoots('w', [], signal)).toEqual(new Map())
    const roots = await readCheckoutRoots('w', ['/a', '/a ', '/a', '/x'], signal)
    expect(resolve).toHaveBeenCalledExactlyOnceWith('w', { workingDirs: ['/a', '/a ', '/x'] }, { signal, timeoutMs: 45_000 })
    expect([...roots]).toEqual([['/a ', '/repo'], ['/a', '']])
  })

  it.each([
    [found('/a')],
    [found('/a'), found('/a')],
    [found('/a'), found('/c')],
    [found('/a'), { ...found('/b'), checkoutRoot: '' }],
    [found('/a'), { ...found('/b'), discovery: GitCheckoutDiscovery.NO_WORKTREE }],
    [found('/a'), { ...found('/b'), discovery: GitCheckoutDiscovery.INDETERMINATE }],
  ])('discards the whole malformed chunk %j', async (...results) => {
    resolve.mockResolvedValueOnce({ results })
    expect(await readCheckoutRoots('w', ['/a', '/b'], new AbortController().signal)).toEqual(new Map())
  })

  it('keeps later chunks after a transport failure and stops on abort', async () => {
    const dirs = Array.from({ length: 65 }, (_, i) => String(i))
    resolve.mockReset().mockRejectedValueOnce(new Error('unavailable')).mockResolvedValueOnce({ results: [found('64')] })
    const controller = new AbortController()
    expect([...(await readCheckoutRoots('w', dirs, controller.signal))]).toEqual([['64', '/repo']])
    resolve.mockReset().mockImplementationOnce(() => controller.abort())
    await expect(readCheckoutRoots('w', dirs, controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(resolve).toHaveBeenCalledOnce()
  })
})
