import { describe, expect, it, vi } from 'vitest'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { createCheckoutDiscovery, readCheckoutRoots } from '~/lib/checkoutDiscovery'
import { deferred, settle } from '~/test-support/async'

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

describe('createCheckoutDiscovery', () => {
  it('shares an outstanding read between consumers and keeps their cancellation independent', async () => {
    const response = deferred<{ results: ReturnType<typeof found>[] }>()
    resolve.mockReset().mockReturnValueOnce(response.promise)
    const discovery = createCheckoutDiscovery()
    const agent = new AbortController()
    const file = new AbortController()
    const pendingAgent = discovery.read('w', ['/same'], agent.signal)
    await settle()
    const pendingFile = discovery.read('w', ['/same'], file.signal)
    const pendingPin = discovery.read('w', ['/same', '/other'], file.signal)
    resolve.mockResolvedValueOnce({ results: [found('/other')] })
    agent.abort()
    await expect(pendingAgent).rejects.toMatchObject({ name: 'AbortError' })
    response.resolve({ results: [found('/same')] })
    expect(await pendingFile).toEqual(new Map([['/same', '/repo']]))
    expect(await pendingPin).toEqual(new Map([['/same', '/repo'], ['/other', '/repo']]))
    expect(resolve.mock.calls.map(([, request]) => request.workingDirs)).toEqual([['/same'], ['/other']])
  })

  it('discards results from an invalidated Worker session and reads again', async () => {
    const earlier = deferred<{ results: ReturnType<typeof found>[] }>()
    resolve.mockReset().mockReturnValueOnce(earlier.promise).mockResolvedValueOnce({ results: [found('/same')] })
    const discovery = createCheckoutDiscovery()
    const { signal } = new AbortController()
    const stale = discovery.read('w', ['/same'], signal)
    await settle()
    discovery.invalidate('w')
    await expect(stale).rejects.toMatchObject({ name: 'AbortError' })
    expect(await discovery.read('w', ['/same'], signal)).toEqual(new Map([['/same', '/repo']]))
    earlier.resolve({ results: [{ ...found('/same'), checkoutRoot: '/obsolete' }] })
    await settle()
    expect(resolve).toHaveBeenCalledTimes(2)
  })
})
