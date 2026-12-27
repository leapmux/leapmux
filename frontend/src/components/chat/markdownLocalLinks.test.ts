import type { MarkdownLocalLinkActivationSource } from './markdownLocalLinks'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { createMarkdownLocalLinkContext, createMarkdownLocalLinkWorkingDir, withMarkdownLocalLinkBeforeActivate } from './markdownLocalLinks'

describe('createMarkdownLocalLinkContext', () => {
  it('memoizes each scalar field so unrelated metadata changes do not notify subscribers', () => {
    const [tab, setTab] = createSignal({
      workerId: 'w-1',
      workingDir: '/repo',
      title: 'Initial title',
      status: 'idle',
    })
    const onActivate = vi.fn()
    let ctx!: ReturnType<typeof createMarkdownLocalLinkContext>
    let runs = 0

    const dispose = createRoot((d) => {
      ctx = createMarkdownLocalLinkContext({
        workerId: () => tab().workerId,
        baseDir: () => tab().workingDir,
        workingDir: () => tab().workingDir,
        homeDir: () => '/home/alice',
        workerOs: () => 'linux',
        getOnActivate: () => onActivate,
      })

      createEffect(() => {
        void ctx.workerId
        void ctx.baseDir
        void ctx.workingDir
        void ctx.homeDir
        void ctx.flavor
        runs++
      })
      return d
    })

    try {
      expect(runs).toBe(1)

      // Updating unrelated tab metadata must not re-run downstream effects.
      setTab(prev => ({ ...prev, title: 'Renamed', status: 'busy' }))
      expect(runs).toBe(1)

      // Updating workingDir propagates immediately.
      setTab(prev => ({ ...prev, workingDir: '/repo/sub' }))
      expect(runs).toBe(2)
      expect(ctx.baseDir).toBe('/repo/sub')
      expect(ctx.workingDir).toBe('/repo/sub')
    }
    finally {
      dispose()
    }
  })

  it('reactively toggles workerId when getOnActivate changes and snapshots current values on activate', () => {
    createRoot((dispose) => {
      try {
        const [handler, setHandler] = createSignal<
          ((rawHref: string, source: MarkdownLocalLinkActivationSource) => void) | undefined
        >(undefined)
        const [os, setOs] = createSignal<string | undefined>('linux')
        const activateSource = vi.fn()

        const ctx = createMarkdownLocalLinkContext({
          workerId: () => 'w-1',
          baseDir: flavor => (flavor === 'win32'
            ? 'C:\\repo\\docs'
            : '/repo/docs'),
          workingDir: () => '/repo',
          homeDir: () => '/home/alice',
          workerOs: () => os(),
          getOnActivate: () => handler(),
          activateSource,
        })

        // Without an activator, workerId stays empty so MarkdownText stays non-interactive.
        expect(ctx.workerId).toBe('')
        ctx.onActivate('./README.md')

        const spy = vi.fn()
        setHandler(() => spy)
        expect(ctx.workerId).toBe('w-1')
        expect(ctx.flavor).toBe('posix')
        expect(ctx.baseDir).toBe('/repo/docs')

        setOs('windows')
        expect(ctx.flavor).toBe('win32')
        expect(ctx.baseDir).toBe('C:\\repo\\docs')

        ctx.onActivate('./README.md')
        expect(spy).toHaveBeenCalledWith('./README.md', {
          workerId: 'w-1',
          baseDir: 'C:\\repo\\docs',
          workingDir: '/repo',
          homeDir: '/home/alice',
          flavor: 'win32',
          activateSource,
        })

        // Clearing the activator returns workerId to '' reactively.
        setHandler(undefined)
        expect(ctx.workerId).toBe('')
      }
      finally {
        dispose()
      }
    })
  })

  it('wraps a parent context with beforeActivate while preserving reactive getters', () => {
    expect(withMarkdownLocalLinkBeforeActivate(undefined, vi.fn())).toBeUndefined()

    createRoot((dispose) => {
      try {
        const [dir, setDir] = createSignal('/repo')
        const order: string[] = []
        const parent = createMarkdownLocalLinkContext({
          workerId: () => 'w-1',
          baseDir: () => dir(),
          workingDir: () => dir(),
          homeDir: () => '/home/alice',
          workerOs: () => 'linux',
          getOnActivate: () => (href) => { order.push(`activate:${href}`) },
        })
        const wrapped = withMarkdownLocalLinkBeforeActivate(parent, () => {
          order.push('before')
        })!

        expect(wrapped.workerId).toBe('w-1')
        expect(wrapped.baseDir).toBe('/repo')
        setDir('/repo/next')
        expect(wrapped.baseDir).toBe('/repo/next')

        wrapped.onActivate('./doc.md')
        expect(order).toEqual(['before', 'activate:./doc.md'])
      }
      finally {
        dispose()
      }
    })
  })
})

describe('createMarkdownLocalLinkWorkingDir', () => {
  function links(getWorkingDir: () => string) {
    const onActivate = vi.fn<(href: string, source: MarkdownLocalLinkActivationSource) => void>()
    const parent = createMarkdownLocalLinkContext({
      workerId: () => 'w-1',
      baseDir: () => '/fallback/docs',
      workingDir: () => '/fallback',
      homeDir: () => '/home/alice',
      workerOs: () => 'linux',
      getOnActivate: () => onActivate,
      canOpenChild: () => true,
    })
    return { onActivate, parent, wrapped: createMarkdownLocalLinkWorkingDir(parent, getWorkingDir)! }
  }

  it('resolves links and clicks against the current directory, and falls back to the parent', () => {
    createRoot((dispose) => {
      const [dir, setDir] = createSignal('/repo')
      const { onActivate, wrapped } = links(dir)
      expect([wrapped.baseDir, wrapped.workingDir, wrapped.workerId, wrapped.canOpenChild]).toEqual(['/repo', '/repo', 'w-1', true])
      wrapped.onActivate('a.md')
      expect(onActivate.mock.lastCall?.[1]).toMatchObject({ baseDir: '/repo', workingDir: '/repo', homeDir: '/home/alice' })
      expect(onActivate.mock.lastCall?.[1]).not.toHaveProperty('placement')

      setDir('')
      expect([wrapped.baseDir, wrapped.workingDir]).toEqual(['/fallback/docs', '/fallback'])
      wrapped.onActivate('a.md', { placement: 'child' })
      expect(onActivate.mock.lastCall?.[1]).toMatchObject({ baseDir: '/fallback/docs', workingDir: '/fallback', placement: 'child' })
      dispose()
    })
  })

  it('keeps its directory below another wrapper, and yields to a wrapper inside it', () => {
    createRoot((dispose) => {
      const { onActivate, wrapped } = links(() => '/repo')
      const before = vi.fn()
      withMarkdownLocalLinkBeforeActivate(wrapped, before)!.onActivate('a.md')
      expect(before).toHaveBeenCalledOnce()
      expect(onActivate.mock.lastCall?.[1]).toMatchObject({ workingDir: '/repo' })

      createMarkdownLocalLinkWorkingDir(withMarkdownLocalLinkBeforeActivate(wrapped, before), () => '/inner')!.onActivate('a.md')
      expect(onActivate.mock.lastCall?.[1]).toMatchObject({ workingDir: '/inner' })
      expect(createMarkdownLocalLinkWorkingDir(undefined, () => '/repo')).toBeUndefined()
      dispose()
    })
  })
})
