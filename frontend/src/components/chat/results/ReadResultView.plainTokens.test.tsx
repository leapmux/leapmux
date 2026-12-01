import type { CapturingWorker } from '~/test-support/fakeWorker'
import { render, waitFor } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { installCapturingWorkers } from '~/test-support/fakeWorker'
import { composedTextContent, queryComposed } from '~/test-support/shadowDomQueries'
import { ReadResultView } from './ReadResultView'

interface PierreWorkerMessage {
  type: string
  id: string
}

afterEach(() => {
  resetPierreWorkerPoolForTests()
  vi.unstubAllGlobals()
})

describe('ReadResultView worker error fallback', () => {
  it('degrades to plain readable numbered lines when the Pierre worker returns an error response', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => unhandled.push(reason)
    process.on('unhandledRejection', onUnhandled)
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      const spawned: CapturingWorker<PierreWorkerMessage>[] = installCapturingWorkers<PierreWorkerMessage>()
      const { container } = render(() => (
        <ReadResultView
          lines={[
            { num: 1, text: 'const x = 1' },
            { num: 2, text: 'export default x' },
          ]}
          filePath="example.ts"
        />
      ))

      await waitFor(() => {
        expect(spawned).toHaveLength(1)
        expect(spawned[0]!.messages.some(m => m.type === 'initialize')).toBe(true)
      })
      const worker = spawned[0]!
      const initReq = worker.messages.find(m => m.type === 'initialize')!
      worker.reply({
        type: 'success',
        requestType: 'initialize',
        id: initReq.id,
        sentAt: Date.now(),
      })

      await waitFor(() => {
        expect(worker.messages.some(m => m.type === 'file')).toBe(true)
      })
      const fileReq = worker.messages.find(m => m.type === 'file')!
      worker.reply({
        type: 'error',
        id: fileReq.id,
        error: 'Simulated Pierre worker failure',
      })

      await waitFor(() => {
        expect(composedTextContent(container)).toContain('const x = 1')
        expect(composedTextContent(container)).toContain('export default x')
      })
      expect(queryComposed(container, '[data-error-wrapper]')).toBeNull()
      expect(container.querySelector('diffs-container')?.getAttribute('data-pierre-highlighted')).toBeNull()
      expect(unhandled).toEqual([])
    }
    finally {
      consoleError.mockRestore()
      process.off('unhandledRejection', onUnhandled)
    }
  })
})
