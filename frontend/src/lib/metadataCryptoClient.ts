import type { MetadataCryptoKind, MetadataCryptoOperations, MetadataCryptoRequest, MetadataCryptoResponse } from './metadataCryptoWorker'
import { createWorkerClient } from './workerClient'

// ---------------------------------------------------------------------------
// Metadata crypto worker client
//
// The one way for the main thread to use an account metadata key. The client
// copies each key to the worker with the request, so the caller keeps its own.
// ---------------------------------------------------------------------------

const client = createWorkerClient<MetadataCryptoRequest, MetadataCryptoResponse | undefined>({
  spawn: () => new Worker(new URL('./metadataCryptoWorker.ts', import.meta.url), { type: 'module' }),
  extract: (data: MetadataCryptoResponse) => ({ id: data.id, value: data }),
  failureValue: undefined,
})

/**
 * Run one operation in the metadata crypto worker. Rejects with the message of the
 * operation when it fails, and with one sentence when the worker cannot run.
 */
export async function metadataCrypto<K extends MetadataCryptoKind>(
  kind: K,
  input: MetadataCryptoOperations[K]['input'],
): Promise<MetadataCryptoOperations[K]['output']> {
  const response = await client.request(id => ({ id, kind, input }) as MetadataCryptoRequest)
  if (response === undefined)
    throw new Error('The browser could not start the encryption of the workspace titles. Reload the page and try again.')
  if (!response.ok)
    throw new Error(response.error)
  return response.output as MetadataCryptoOperations[K]['output']
}
