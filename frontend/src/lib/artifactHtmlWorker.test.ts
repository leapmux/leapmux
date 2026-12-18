import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const registeredMessageListeners: EventListenerOrEventListenerObject[] = []
const realAddEventListener = globalThis.addEventListener.bind(globalThis)

beforeEach(() => {
  vi.spyOn(globalThis, 'addEventListener').mockImplementation((
    type: string,
    listener: EventListenerOrEventListenerObject,
    options?: boolean | AddEventListenerOptions,
  ) => {
    if (type === 'message')
      registeredMessageListeners.push(listener)
    realAddEventListener(type, listener, options)
  })
})

afterEach(() => {
  for (const listener of registeredMessageListeners.splice(0))
    globalThis.removeEventListener('message', listener)
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('artifactHtmlWorker', () => {
  it.each([
    { scenario: 'serves init', markup: '<p>Hello preview</p>', blocked: false },
    {
      scenario: 'refuses direct preparation after a style warning and a blocked resource',
      markup: '<p style="backdrop-filter: blur(4px)">Text</p><script src="remote.js"></script><script>console.log(1)</script>',
      blocked: true,
    },
  ])('replays the initial connection and $scenario', async ({ markup, blocked }) => {
    vi.stubGlobal('close', vi.fn())
    vi.resetModules()
    await import('./artifactHtmlWorker')

    const channel = new MessageChannel()
    const replies: unknown[] = []
    channel.port1.onmessage = (event: MessageEvent<unknown>) => {
      replies.push(event.data)
    }

    try {
      globalThis.dispatchEvent(new MessageEvent('message', {
        data: {
          type: 'connect-artifact-preview',
          previewId: 'preview-1',
          runGeneration: 1,
        },
        ports: [channel.port2],
      }))

      await vi.waitFor(() => {
        expect(replies).toContainEqual({
          previewId: 'preview-1',
          runGeneration: 1,
          requestId: 0,
          type: 'ready',
        })
      })

      channel.port1.postMessage({
        type: 'init',
        previewId: 'preview-1',
        runGeneration: 1,
        requestId: 1,
        markup,
        reducedMotion: false,
      })

      await vi.waitFor(() => {
        expect(replies.some(r => typeof r === 'object' && r !== null && (r as { type?: unknown }).type === 'done')).toBe(true)
      })

      expect(replies.some(r => typeof r === 'object' && r !== null && (r as { type?: unknown }).type === 'tree')).toBe(true)

      if (blocked) {
        const identity = { previewId: 'preview-1', runGeneration: 1, requestId: 0 }
        channel.port1.postMessage({ ...identity, type: 'prepare', controls: [] })
        await vi.waitFor(() => expect(replies).toContainEqual({ ...identity, type: 'preparationFailed' }))
        return
      }
      channel.port1.postMessage({
        type: 'dispose',
        previewId: 'preview-1',
        runGeneration: 1,
        requestId: 2,
      })
    }
    finally {
      channel.port1.close()
      channel.port2.close()
    }
  })
})
