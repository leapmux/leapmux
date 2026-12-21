import type { ChildProcess } from 'node:child_process'
import { EventEmitter } from 'node:events'
import { describe, expect, it } from 'vitest'
import { withPrivateInput } from './privateInput'

function fakeChild(onEnd: (stdin: EventEmitter, data: string) => void): ChildProcess {
  const stdin = Object.assign(new EventEmitter(), {
    end(data: string) {
      onEnd(stdin, data)
    },
  })
  return { stdin } as unknown as ChildProcess
}

describe('withPrivateInput', () => {
  it('delivers the secret on stdin and resolves with the child completion', async () => {
    let written = ''
    const child = fakeChild((_stdin, data) => {
      written = data
    })
    await expect(withPrivateInput(child, 'top-secret', Promise.resolve('ok'))).resolves.toBe('ok')
    expect(written).toBe('top-secret')
  })

  it('lets completion report the real exit outcome when stdin hits EPIPE', async () => {
    const child = fakeChild((stdin) => {
      const epipe = Object.assign(new Error('write EPIPE'), { code: 'EPIPE' })
      queueMicrotask(() => stdin.emit('error', epipe))
    })
    const failure = new Promise<never>((_resolve, reject) => {
      setTimeout(() => reject(new Error('invalid CLI flag')), 10)
    })
    await expect(withPrivateInput(child, 'top-secret', failure)).rejects.toThrow('invalid CLI flag')
  })

  it('rejects immediately on non-EPIPE stdin errors', async () => {
    const child = fakeChild((stdin) => {
      const err = Object.assign(new Error('write EBADF'), { code: 'EBADF' })
      queueMicrotask(() => stdin.emit('error', err))
    })
    const neverSettled = new Promise<void>(() => {})
    await expect(withPrivateInput(child, 'top-secret', neverSettled)).rejects.toThrow('write EBADF')
  })

  it('rejects when the child has no stdin pipe', async () => {
    const child = { stdin: null } as unknown as ChildProcess
    await expect(withPrivateInput(child, 'top-secret', Promise.resolve('ok'))).rejects.toThrow('The fixture requires a private input pipe.')
  })
})
