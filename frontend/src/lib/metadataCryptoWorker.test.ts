import { afterEach, describe, expect, it, vi } from 'vitest'
import { metadataCrypto } from './metadataCryptoClient'
import { answerMetadataCryptoRequest } from './metadataCryptoWorker'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('answerMetadataCryptoRequest', () => {
  it('answers under the ID of the request, also when the operation fails', () => {
    expect(answerMetadataCryptoRequest({ id: 7, kind: 'parseRecoveryKey', input: { text: '' } })).toEqual({
      id: 7,
      ok: false,
      error: expect.stringContaining('is not a LeapMux Recovery Key'),
    })
  })
})

describe('metadataCrypto', () => {
  it('seals a title in the worker, and opens it with the key that newKey created', async () => {
    const key = await metadataCrypto('newKey', { epoch: 1 })
    expect(key.fingerprint).toMatch(/^[0-9a-f]{64}$/)
    expect(await metadataCrypto('fingerprints', { keys: [key] })).toEqual([key.fingerprint])
    const sealedMeta = await metadataCrypto('sealTitle', { key, ownerUserId: 'user-1', workspaceId: 'workspace-1', title: 'Auth PKCE' })
    const other = await metadataCrypto('newKey', { epoch: 2 })
    expect(await metadataCrypto('openTitles', {
      keys: [other, key],
      ownerUserId: 'user-1',
      workspaces: [{ workspaceId: 'workspace-1', sealedMeta }, { workspaceId: 'workspace-2', sealedMeta }],
    })).toEqual(['Auth PKCE', null])
  })

  it('writes a Recovery Key and reads it with the same fingerprints', async () => {
    const key = await metadataCrypto('newKey', { epoch: 3 })
    const text = await metadataCrypto('formatRecoveryKey', { keys: [key] })
    expect(await metadataCrypto('parseRecoveryKey', { text })).toEqual([key])
  })

  it('rejects with the message of the operation', async () => {
    await expect(metadataCrypto('newKey', { epoch: 0 })).rejects.toThrow('has no epoch')
  })
})
