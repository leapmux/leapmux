import type { ChannelOpenScope, PooledChannel } from './channelPool'
import { describe, expect, it, vi } from 'vitest'
import { ChannelClass } from '~/generated/proto/leapmux/v1/channel_pb'
import { deferred } from '~/test-support/async'
import { storageAccountFor, TEST_HUB } from './browserStorage'
import { ChannelPool } from './channelPool'

function openScope(userId?: string, signal = new AbortController().signal): ChannelOpenScope {
  return {
    identity: userId === undefined
      ? undefined
      : {
          userId,
          storageAccount: storageAccountFor(TEST_HUB, userId),
          generation: 1,
          signal,
        },
    accountId: userId === undefined
      ? null
      : storageAccountFor(TEST_HUB, userId),
    poolGeneration: 0,
    channelClass: ChannelClass.CONTROL,
    signal,
    assertCurrent: () => signal.throwIfAborted(),
  }
}

const defaultScope = openScope()

function ch(partial: Partial<PooledChannel> & Pick<PooledChannel, 'channelId' | 'workerId'>): PooledChannel {
  return {
    userId: 'user-a',
    state: 'verified',
    scope: defaultScope,
    channelClass: ChannelClass.CONTROL,
    ...partial,
  }
}

describe('channelPool', () => {
  it('serializes distinct pinned expectations with ordinary opens', async () => {
    const pool = new ChannelPool()
    const first = deferred<string>()
    const order: string[] = []
    const pending = pool.dedupeOpen('w', defaultScope, () => first.promise)
    const open = (id: string) => pool.dedupeOpen('w', defaultScope, async () => {
      order.push(id)
      return id
    }, 'pinned', false)
    const a = open('a')
    const b = open('b')
    expect(order).toEqual([])
    first.resolve('ordinary')
    expect(await Promise.all([pending, a, b])).toEqual(['ordinary', 'a', 'b'])
    expect(order).toEqual(['a', 'b'])
  })

  it('treats undefined expected as no check and empty as mismatch in identityMismatch', () => {
    const pool = new ChannelPool()
    expect(pool.identityMismatch(undefined, 'u1')).toBe(false)
    expect(pool.identityMismatch('u1', 'u1')).toBe(false)
    expect(pool.identityMismatch('u1', 'u2')).toBe(true)
    expect(pool.identityMismatch('', 'u1')).toBe(true)
  })

  it('skips opening channels and channels from another identity lifetime', () => {
    const pool = new ChannelPool()
    const scope = openScope('user-a')
    pool.set('c1', ch({
      channelId: 'c1',
      workerId: 'w1',
      state: 'opening',
      scope,
    }))
    expect(pool.hasOpenChannel('w1', scope)).toBe(false)

    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1', scope }))
    expect(pool.hasOpenChannel('w1', scope)).toBe(true)
    expect(pool.hasOpenChannel('w1', openScope('user-a'))).toBe(false)
    expect(pool.hasOpenChannel('w1', openScope('user-b'))).toBe(false)
  })

  it('uses only ready verified channels for passive checks', async () => {
    const pool = new ChannelPool()
    const ensureReady = vi.fn(async () => {})
    const check = () => pool.getExistingChannel('w1', defaultScope, ensureReady)
    await expect(check()).rejects.toThrow('No verified Worker connection is available.')
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    await expect(check()).resolves.toBe('c1')
    ensureReady.mockRejectedValueOnce(new Error('expired'))
    await expect(check()).rejects.toThrow('expired')
  })

  it('tries remaining verified channels for a passive check when an earlier one fails readiness', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    pool.set('c2', ch({ channelId: 'c2', workerId: 'w1' }))
    const ensureReady = vi.fn(async (channel: PooledChannel) => {
      if (channel.channelId === 'c1')
        throw new Error('expired')
    })
    const id = await pool.getExistingChannel('w1', defaultScope, ensureReady)
    expect(id).toBe('c2')
    expect(ensureReady).toHaveBeenCalledTimes(2)
  })

  it('reuses a verified channel in getOrOpenChannel', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    const openChannel = vi.fn(async () => 'new')
    const id = await pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async () => {},
      ensureReady: async () => {},
    })
    expect(id).toBe('c1')
    expect(openChannel).not.toHaveBeenCalled()
  })

  it('keeps a passive check separate from an ordinary open in progress', async () => {
    const pool = new ChannelPool()
    const opening = deferred<string>()
    const deps = {
      openChannel: vi.fn(() => opening.promise),
      closeChannel: vi.fn(async () => {}),
      ensureReady: vi.fn(async () => {}),
    }
    const ordinary = pool.getOrOpenChannel('w1', defaultScope, deps)
    expect(deps.openChannel).toHaveBeenCalledOnce()
    const passive = pool.getExistingChannel('w1', defaultScope, deps.ensureReady)
    opening.resolve('ready')
    await expect(passive).rejects.toMatchObject({ source: 'client' })
    await expect(ordinary).resolves.toBe('ready')
    expect(deps.openChannel).toHaveBeenCalledOnce()
    expect(deps.closeChannel).not.toHaveBeenCalled()
    expect(deps.ensureReady).not.toHaveBeenCalled()
  })

  it('skips opening channels and dedups via openChannel in getOrOpenChannel', async () => {
    const pool = new ChannelPool()
    pool.set('c-open', ch({ channelId: 'c-open', workerId: 'w1', state: 'opening' }))
    let resolveOpen!: (id: string) => void
    const openPromise = new Promise<string>((resolve) => {
      resolveOpen = resolve
    })
    const openChannel = vi.fn(() => openPromise)

    const a = pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async () => {},
      ensureReady: async () => {},
    })
    const b = pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async () => {},
      ensureReady: async () => {},
    })
    expect(openChannel).toHaveBeenCalledOnce()
    resolveOpen('c-new')
    expect(await a).toBe('c-new')
    expect(await b).toBe('c-new')
  })

  it('closes and reopens on identity drift in getOrOpenChannel', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1', userId: 'user-a' }))
    const closeChannel = vi.fn(async () => {
      pool.delete('c1')
    })
    const scope = openScope('user-b')
    const openChannel = vi.fn(async () => {
      pool.set('c2', ch({
        channelId: 'c2',
        workerId: 'w1',
        userId: 'user-b',
        scope,
      }))
      return 'c2'
    })
    const id = await pool.getOrOpenChannel('w1', scope, {
      openChannel,
      closeChannel,
      ensureReady: async () => {},
    })
    expect(closeChannel).toHaveBeenCalledWith('c1')
    expect(openChannel).toHaveBeenCalledOnce()
    expect(id).toBe('c2')
  })

  // Past the hard ceiling the session worker ends the session, which closes the
  // channel, before it answers.
  it('reopens in getOrOpenChannel when ensureReady rejects because the session ended', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    const closeChannel = vi.fn(async () => {})
    const openChannel = vi.fn(async () => 'c2')
    const id = await pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel,
      ensureReady: async () => {
        pool.delete('c1')
        throw new Error('session key past hard ceiling')
      },
    })
    expect(closeChannel).not.toHaveBeenCalled()
    expect(openChannel).toHaveBeenCalledOnce()
    expect(id).toBe('c2')
  })

  it('closes a channel that ensureReady rejected but left in the pool, so the rescan cannot ask it again', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    const closeChannel = vi.fn(async (id: string) => {
      pool.delete(id)
    })
    const ensureReady = vi.fn(async () => {
      throw new Error('channel session worker is not running')
    })
    const openChannel = vi.fn(async () => 'c2')
    const id = await pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel,
      ensureReady,
    })
    expect(ensureReady).toHaveBeenCalledOnce()
    expect(closeChannel).toHaveBeenCalledExactlyOnceWith('c1')
    expect(id).toBe('c2')
  })

  it('falls through to reopen in getOrOpenChannel when ensureReady rejects after a rekey timeout', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    const openChannel = vi.fn(async () => 'c2')
    const id = await pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async (id) => { pool.delete(id) },
      ensureReady: async () => {
        pool.delete('c1')
        throw new Error('rekey timeout')
      },
    })
    expect(openChannel).toHaveBeenCalledOnce()
    expect(id).toBe('c2')
  })

  it('reopens in getOrOpenChannel when ensureReady leaves the channel unverified', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    const openChannel = vi.fn(async () => 'c2')
    const id = await pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async () => {},
      ensureReady: async () => {
        // Soft close without throwing: still must not hand out a dead channel.
        pool.set('c1', ch({ channelId: 'c1', workerId: 'w1', state: 'closed' }))
      },
    })
    expect(openChannel).toHaveBeenCalledOnce()
    expect(id).toBe('c2')
  })

  it('drops in-flight dedup in clearOpening so a later open may dial again', async () => {
    const pool = new ChannelPool()
    let resolveOpen!: (id: string) => void
    const openPromise = new Promise<string>((resolve) => {
      resolveOpen = resolve
    })
    const openChannel = vi.fn(() => openPromise)

    const first = pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async () => {},
      ensureReady: async () => {},
    })
    expect(openChannel).toHaveBeenCalledOnce()

    pool.clearOpening()
    resolveOpen('c-stale')
    await expect(first).resolves.toBe('c-stale')

    const openChannel2 = vi.fn(async () => 'c-fresh')
    const second = await pool.getOrOpenChannel('w1', defaultScope, {
      openChannel: openChannel2,
      closeChannel: async () => {},
      ensureReady: async () => {},
    })
    expect(openChannel2).toHaveBeenCalledOnce()
    expect(second).toBe('c-fresh')
  })

  it('increments the fence through bumpCloseGeneration', () => {
    const pool = new ChannelPool()
    expect(pool.closeGenerationFor(ChannelClass.CONTROL)).toBe(0)
    expect(pool.closeGenerationFor(ChannelClass.MEDIA)).toBe(0)
    expect(pool.bumpCloseGeneration()).toBe(1)
    expect(pool.closeGenerationFor(ChannelClass.CONTROL)).toBe(1)
    expect(pool.closeGenerationFor(ChannelClass.MEDIA)).toBe(1)
  })

  it('keeps the control fence as it is when only the media class closes', () => {
    const pool = new ChannelPool()
    const controlSignal = pool.closeSignalFor(ChannelClass.CONTROL)
    const mediaSignal = pool.closeSignalFor(ChannelClass.MEDIA)

    expect(pool.bumpCloseGeneration(undefined, ChannelClass.MEDIA)).toBe(1)

    expect(mediaSignal.aborted).toBe(true)
    expect(controlSignal.aborted).toBe(false)
    expect(pool.closeGenerationFor(ChannelClass.CONTROL)).toBe(0)
    expect(pool.closeSignalFor(ChannelClass.CONTROL)).toBe(controlSignal)
  })

  it('re-scans after close in getOrOpenChannel so a concurrent verified channel is reused', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1', userId: 'user-a' }))
    let releaseClose!: () => void
    const closeGate = new Promise<void>((resolve) => {
      releaseClose = resolve
    })
    const scope = openScope('user-b')
    const openChannel = vi.fn(async () => 'c3')
    const pending = pool.getOrOpenChannel('w1', scope, {
      openChannel,
      closeChannel: async (id) => {
        await closeGate
        pool.delete(id)
      },
      ensureReady: async () => {},
    })
    await Promise.resolve()
    pool.delete('c1')
    pool.set('c2', ch({
      channelId: 'c2',
      workerId: 'w1',
      userId: 'user-b',
      scope,
    }))
    releaseClose()
    await expect(pending).resolves.toBe('c2')
    expect(openChannel).not.toHaveBeenCalled()
  })

  it('re-scans after ensureReady in getOrOpenChannel so a concurrent verified channel is reused', async () => {
    const pool = new ChannelPool()
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    let releaseRekey!: () => void
    const rekeyGate = new Promise<void>((resolve) => {
      releaseRekey = resolve
    })
    const openChannel = vi.fn(async () => 'c3')
    const pending = pool.getOrOpenChannel('w1', defaultScope, {
      openChannel,
      closeChannel: async () => {},
      ensureReady: async (channel) => {
        if (channel.channelId !== 'c1')
          return
        await rekeyGate
        // Concurrent open replaced c1 while we were parked on rekey.
        pool.delete('c1')
        pool.set('c2', ch({ channelId: 'c2', workerId: 'w1' }))
      },
    })
    await Promise.resolve()
    releaseRekey()
    await expect(pending).resolves.toBe('c2')
    expect(openChannel).not.toHaveBeenCalled()
  })

  it.each(['close', 'readiness'] as const)('refuses a retired scope after a held %s', async (held) => {
    const pool = new ChannelPool()
    const controller = new AbortController()
    const scope = openScope('user-a', controller.signal)
    const existingScope = held === 'close'
      ? openScope('user-a')
      : scope
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1', scope: existingScope }))
    const started = deferred<void>()
    const release = deferred<void>()
    const wait = async () => {
      started.resolve()
      await release.promise
    }
    const openChannel = vi.fn(async () => 'c2')
    const pending = pool.getOrOpenChannel('w1', scope, {
      openChannel,
      closeChannel: async () => {
        await wait()
        pool.delete('c1')
      },
      ensureReady: wait,
    })
    const cancelled = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    await started.promise
    controller.abort()
    release.resolve()
    await cancelled
    expect(openChannel).not.toHaveBeenCalled()
  })

  it('single-flights without consulting the verified cache in dedupeOpen', async () => {
    const pool = new ChannelPool()
    pool.set('existing', ch({ channelId: 'existing', workerId: 'w1', state: 'verified' }))
    let resolveOpen!: (id: string) => void
    const openPromise = new Promise<string>((resolve) => {
      resolveOpen = resolve
    })
    const factory = vi.fn(() => openPromise)

    const a = pool.dedupeOpen('w1', defaultScope, factory)
    const b = pool.dedupeOpen('w1', defaultScope, factory)
    expect(factory).toHaveBeenCalledOnce()
    resolveOpen('forced')
    await expect(Promise.all([a, b])).resolves.toEqual(['forced', 'forced'])
    // Verified cache entry is untouched — force-open is the caller's job to replace.
    expect(pool.get('existing')?.channelId).toBe('existing')
  })

  it('does not share a non-shareable same-mode review with a later caller', async () => {
    const pool = new ChannelPool()
    const first = deferred<string>()
    const firstFactory = vi.fn(() => first.promise)
    const secondFactory = vi.fn(async () => 'second')

    const a = pool.dedupeOpen('w1', defaultScope, firstFactory, 'review', false)
    const b = pool.dedupeOpen('w1', defaultScope, secondFactory, 'review')
    expect(firstFactory).toHaveBeenCalledOnce()
    expect(secondFactory).not.toHaveBeenCalled()

    first.resolve('first')
    await expect(a).resolves.toBe('first')
    await expect(b).resolves.toBe('second')
    expect(secondFactory).toHaveBeenCalledOnce()
  })

  it('reflects the map state in isOpen', () => {
    const pool = new ChannelPool()
    expect(pool.isOpen('c1')).toBe(false)
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1' }))
    expect(pool.isOpen('c1')).toBe(true)
    expect(pool.get('c1')?.workerId).toBe('w1')
    pool.set('c1', ch({ channelId: 'c1', workerId: 'w1', state: 'closed' }))
    expect(pool.isOpen('c1')).toBe(false)
  })
})
