import type { SlhDsaVerifierHandlers, SlhDsaVerifierPort } from './slhDsaVerifierClient'
import type { SlhDsaVerifyCommand } from './slhDsaVerifierProtocol'
import { describe, expect, it, vi } from 'vitest'
import { createSlhDsaVerifierClient, MAX_PENDING_SLH_DSA_VERIFICATIONS } from './slhDsaVerifierClient'

interface FakeVerifier extends SlhDsaVerifierPort {
  commands: SlhDsaVerifyCommand[]
  handlers: SlhDsaVerifierHandlers | undefined
  terminated: boolean
}

function fakeVerifier(): FakeVerifier {
  return {
    commands: [],
    handlers: undefined,
    terminated: false,
    postMessage(command) {
      this.commands.push(command)
    },
    connect(handlers) {
      this.handlers = handlers
    },
    terminate() {
      this.terminated = true
    },
  }
}

const bytes = () => new Uint8Array([1, 2, 3])

describe('createSlhDsaVerifierClient', () => {
  it('caps pending verification work and admits another request after a reply', async () => {
    const port = fakeVerifier()
    const client = createSlhDsaVerifierClient(() => port)
    const pending = Array.from({ length: MAX_PENDING_SLH_DSA_VERIFICATIONS }, () => client.verify(bytes(), bytes(), bytes()))
    await expect(client.verify(bytes(), bytes(), bytes())).rejects.toThrow('capacity exhausted')

    const first = port.commands[0]!
    port.handlers!.message({ requestId: first.requestId, valid: true })
    await expect(pending[0]).resolves.toBe(true)
    const admitted = client.verify(bytes(), bytes(), bytes())
    expect(port.commands).toHaveLength(MAX_PENDING_SLH_DSA_VERIFICATIONS + 1)

    for (const command of port.commands.slice(1))
      port.handlers!.message({ requestId: command.requestId, valid: false })
    await expect(Promise.all(pending.slice(1))).resolves.toEqual(
      Array.from({ length: MAX_PENDING_SLH_DSA_VERIFICATIONS - 1 }).fill(false),
    )
    await expect(admitted).resolves.toBe(false)
    client.close()
  })

  it('fails affected requests, respawns after worker loss, and ignores late replies', async () => {
    const ports = [
      fakeVerifier(),
      fakeVerifier(),
    ]
    const spawn = vi.fn(() => ports.shift()!)
    const client = createSlhDsaVerifierClient(spawn)
    const first = client.verify(bytes(), bytes(), bytes())
    const retired = spawn.mock.results[0]!.value as FakeVerifier
    const oldRequest = retired.commands[0]!
    retired.handlers!.failure('module load failed')
    await expect(first).rejects.toThrow('module load failed')
    expect(retired.terminated).toBe(true)
    retired.handlers!.message({ requestId: oldRequest.requestId, valid: true })

    const second = client.verify(bytes(), bytes(), bytes())
    const live = spawn.mock.results[1]!.value as FakeVerifier
    live.handlers!.message({ requestId: live.commands[0]!.requestId, valid: true })
    await expect(second).resolves.toBe(true)
    client.close()
    expect(live.terminated).toBe(true)
  })

  it('rejects pending and future work after close', async () => {
    const port = fakeVerifier()
    const client = createSlhDsaVerifierClient(() => port)
    const pending = client.verify(bytes(), bytes(), bytes())
    client.close()
    await expect(pending).rejects.toThrow('verifier closed')
    await expect(client.verify(bytes(), bytes(), bytes())).rejects.toThrow('verifier is closed')
  })

  it('terminates a port whose handler connection fails', async () => {
    const port = fakeVerifier()
    port.connect = () => {
      throw new Error('cannot attach handlers')
    }
    const client = createSlhDsaVerifierClient(() => port)
    await expect(client.verify(bytes(), bytes(), bytes())).rejects.toThrow('cannot attach handlers')
    expect(port.terminated).toBe(true)
  })
})
