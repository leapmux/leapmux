import type { WorkerRequest } from '@pierre/diffs/worker'
import { createHighlighter } from '@pierre/diffs'
import { describe, expect, it, vi } from 'vitest'
import { loadSyntaxTheme } from '~/lib/syntaxThemes'
import { createPierreDiffsWorkerHandler } from './pierreDiffsWorkerHandler'

async function resolvedThemePair(lightName: string, darkName: string) {
  const [light, dark] = await Promise.all([
    loadSyntaxTheme(lightName),
    loadSyntaxTheme(darkName),
  ])
  return [
    {
      name: lightName,
      type: 'light',
      colors: {},
      zed: light,
      fg: '#24292e',
      bg: '#ffffff',
    } as never,
    {
      name: darkName,
      type: 'dark',
      colors: {},
      zed: dark,
      fg: '#e1e4e8',
      bg: '#24292e',
    } as never,
  ]
}

describe('pierreDiffsWorkerHandler', () => {
  it('clears a failed highlighter creation promise so a later request retries cleanly', async () => {
    let attempts = 0
    const flakyCreate = vi.fn<typeof createHighlighter>(async (preferred) => {
      attempts++
      if (attempts === 1)
        throw new Error('transient init boom')
      return createHighlighter(preferred)
    })
    const handler = createPierreDiffsWorkerHandler({ createHighlighter: flakyCreate })
    const resolvedThemes = await resolvedThemePair('github-light', 'github-dark')
    const initRequest: WorkerRequest = {
      type: 'initialize',
      id: '1',
      preferredHighlighter: 'highlights',
      resolvedThemes,
      renderOptions: {
        theme: { light: 'github-light', dark: 'github-dark' },
        useTokenTransformer: false,
        tokenizeMaxLineLength: 1000,
        lineDiffType: 'word-alt',
        maxLineDiffLength: 1000,
      },
    }

    const first = await handler(initRequest)
    expect(first.type).toBe('error')

    const second = await handler({ ...initRequest, id: '2' })
    expect(second.type).toBe('success')
    expect(flakyCreate).toHaveBeenCalledTimes(2)
  })

  it('isolates renderOptions per worker instance instead of sharing module globals', async () => {
    const workerA = new Worker(new URL('~/lib/pierreDiffsWorker.ts', import.meta.url), { type: 'module' })
    const workerB = new Worker(new URL('~/lib/pierreDiffsWorker.ts', import.meta.url), { type: 'module' })

    const send = (worker: Worker, msg: WorkerRequest) => new Promise<Record<string, unknown>>((resolve) => {
      const onMessage = (event: MessageEvent) => {
        if ((event.data as { id?: string }).id === msg.id) {
          worker.removeEventListener('message', onMessage)
          resolve(event.data as Record<string, unknown>)
        }
      }
      worker.addEventListener('message', onMessage)
      worker.postMessage(msg)
    })

    const themesA = await resolvedThemePair('github-light', 'github-dark')
    const themesB = await resolvedThemePair('nord-light', 'nord')
    const themeA = { light: 'github-light', dark: 'github-dark' }
    const themeB = { light: 'nord-light', dark: 'nord' }
    await send(workerA, {
      type: 'initialize',
      id: '1',
      preferredHighlighter: 'highlights',
      resolvedThemes: themesA,
      renderOptions: {
        theme: themeA,
        useTokenTransformer: false,
        tokenizeMaxLineLength: 1000,
        lineDiffType: 'word-alt',
        maxLineDiffLength: 1000,
      },
    })
    await send(workerB, {
      type: 'initialize',
      id: '2',
      preferredHighlighter: 'highlights',
      resolvedThemes: themesB,
      renderOptions: {
        theme: themeB,
        useTokenTransformer: false,
        tokenizeMaxLineLength: 1000,
        lineDiffType: 'word-alt',
        maxLineDiffLength: 1000,
      },
    })

    const fileRes = await send(workerA, {
      type: 'file',
      id: '3',
      file: {
        name: 'a.txt',
        contents: 'plain\n',
        lang: 'text',
        cacheKey: 'a',
      },
    })
    expect(fileRes.type).toBe('success')
    expect((fileRes.options as { theme?: unknown })?.theme).toEqual(themeA)
    workerA.terminate()
    workerB.terminate()
  })
})
