import type { TokenizeRequest, TokenizeResponse } from '~/lib/highlightWorker'
import type { CapturingWorker } from '~/test-support/fakeWorker'
import { render } from '@solidjs/testing-library'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { installCapturingWorkers, settleWorkerReplies } from '~/test-support/fakeWorker'
import { CommandHighlightHtml } from './syntaxHighlight'

// ---------------------------------------------------------------------------
// The answer of the highlight worker for code that it cannot tokenize
// ---------------------------------------------------------------------------

let spawned: CapturingWorker<TokenizeRequest>[] = []

beforeAll(() => {
  spawned = installCapturingWorkers<TokenizeRequest>()
})

afterAll(() => {
  vi.unstubAllGlobals()
})

describe('CommandHighlightHtml', () => {
  it('renders raw text when the worker answers null tokens (unknown or failed grammar)', async () => {
    const { container } = render(() => <CommandHighlightHtml code="echo hi" />)

    expect(spawned).toHaveLength(1)
    const worker = spawned[0]!
    expect(worker.messages.map(({ lang, code }) => [lang, code])).toEqual([
      ['bash', 'echo hi'],
    ])
    worker.reply({
      type: 'tokenize-result',
      id: worker.messages[0]!.id,
      tokens: null,
    } satisfies TokenizeResponse)
    await settleWorkerReplies()

    expect(container.querySelector('[data-syntax-token]')).toBeNull()
    expect(container.textContent).toBe('echo hi')
  })
})
