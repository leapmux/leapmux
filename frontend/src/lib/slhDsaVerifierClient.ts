import type { SlhDsaVerifyCommand, SlhDsaVerifyResult } from './slhDsaVerifierProtocol'
import type { SlhDsaVerify } from './slhDsaVerifyHere'
import { ownedBytes } from './bytes'
import { formatErrorMessage } from './errors'
import verifierWorkerUrl from './slhDsaVerifierWorker.ts?worker&url'

export const MAX_PENDING_SLH_DSA_VERIFICATIONS = 8

export interface SlhDsaVerifierHandlers {
  message: (result: SlhDsaVerifyResult) => void
  failure: (message: string) => void
}

export interface SlhDsaVerifierPort {
  postMessage: (command: SlhDsaVerifyCommand, transfer: Transferable[]) => void
  connect: (handlers: SlhDsaVerifierHandlers) => void
  terminate: () => void
}

export function spawnSlhDsaVerifierWorker(): SlhDsaVerifierPort {
  const script = new URL(verifierWorkerUrl, globalThis.location.href)
  // WebView2 fails to load a nested worker directly from Tauri's asset
  // host, but a module worker can import the same script from there.
  const bootstrap = script.hostname === 'tauri.localhost'
    ? URL.createObjectURL(new Blob([`import ${JSON.stringify(script.href)}`], { type: 'text/javascript' }))
    : undefined
  let worker: Worker
  try {
    worker = new Worker(bootstrap ?? script, { type: 'module' })
  }
  catch (error) {
    if (bootstrap)
      URL.revokeObjectURL(bootstrap)
    throw error
  }
  return {
    postMessage: (command, transfer) => worker.postMessage(command, transfer),
    connect: (handlers) => {
      worker.onmessage = (event: MessageEvent<SlhDsaVerifyResult>) => handlers.message(event.data)
      worker.onerror = (event: ErrorEvent) => handlers.failure(event.message || 'the verifier worker failed')
      worker.onmessageerror = () => handlers.failure('a verifier-worker message could not be read')
    },
    terminate: () => {
      if (bootstrap)
        URL.revokeObjectURL(bootstrap)
      worker.terminate()
    },
  }
}

interface PendingVerification {
  resolve: (valid: boolean) => void
  reject: (error: Error) => void
}

interface LiveVerifier {
  port: SlhDsaVerifierPort
  pending: Map<number, PendingVerification>
  retired: boolean
}

export interface SlhDsaVerifierClient {
  verify: SlhDsaVerify
  close: () => void
}

export function createSlhDsaVerifierClient(
  spawn: () => SlhDsaVerifierPort = spawnSlhDsaVerifierWorker,
): SlhDsaVerifierClient {
  let live: LiveVerifier | null = null
  let nextRequestId = 1
  let closed = false

  const retire = (worker: LiveVerifier, message: string): void => {
    if (worker.retired)
      return
    worker.retired = true
    if (live === worker)
      live = null
    try {
      worker.port.terminate()
    }
    catch {
      // The verification failure remains the useful cause for every caller.
    }
    const error = new Error(message)
    for (const pending of worker.pending.values())
      pending.reject(error)
    worker.pending.clear()
  }

  const liveWorker = (): LiveVerifier => {
    if (closed)
      throw new Error('the SLH-DSA verifier is closed')
    if (live !== null)
      return live
    const port = spawn()
    const worker: LiveVerifier = {
      port,
      pending: new Map(),
      retired: false,
    }
    live = worker
    try {
      port.connect({
        message: (result) => {
          if (worker.retired)
            return
          const pending = worker.pending.get(result.requestId)
          if (pending === undefined)
            return
          worker.pending.delete(result.requestId)
          if ('error' in result)
            pending.reject(new Error(result.error))
          else
            pending.resolve(result.valid)
        },
        failure: message => retire(worker, `SLH-DSA verifier failed: ${message}`),
      })
    }
    catch (err) {
      live = null
      try {
        port.terminate()
      }
      catch {
        // Preserve the connection failure below.
      }
      throw new Error(`connect the SLH-DSA verifier: ${formatErrorMessage(err)}`, { cause: err })
    }
    return worker
  }

  return {
    verify(signature, message, publicKey) {
      let worker: LiveVerifier
      try {
        worker = liveWorker()
      }
      catch (err) {
        return Promise.reject(err)
      }
      if (worker.pending.size >= MAX_PENDING_SLH_DSA_VERIFICATIONS)
        return Promise.reject(new Error('SLH-DSA verification capacity exhausted'))
      const requestId = nextRequestId++
      const command: SlhDsaVerifyCommand = {
        requestId,
        signature: ownedBytes(signature),
        message: ownedBytes(message),
        publicKey: ownedBytes(publicKey),
      }
      return new Promise<boolean>((resolve, reject) => {
        worker.pending.set(requestId, { resolve, reject })
        try {
          worker.port.postMessage(command, [command.signature.buffer, command.message.buffer, command.publicKey.buffer])
        }
        catch (err) {
          worker.pending.delete(requestId)
          reject(new Error(`post SLH-DSA verification: ${formatErrorMessage(err)}`))
        }
      })
    },
    close() {
      if (closed)
        return
      closed = true
      if (live !== null)
        retire(live, 'the SLH-DSA verifier closed')
    },
  }
}
