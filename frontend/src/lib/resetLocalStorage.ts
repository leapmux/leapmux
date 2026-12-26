import type { IdbDeleteResult } from './idb'
import { isTauriApp, platformBridge } from '~/api/platformBridge'
import { tryCreateBroadcastChannel } from './broadcastChannel'
import {
  resumeBrowserStorageAfterReset,
  suspendBrowserStorageForReset,
} from './browserStorage'
import {
  deleteIdbDatabase,
  IDB_KV_DATABASE_NAME,
  IDB_RENDER_CACHE_DATABASE_NAME,
  IDB_TRUST_DATABASE_NAME,
  listLeapMuxDatabases,
} from './idb'
import { randomUUID } from './idGenerator'
import { createLogger } from './logger'
import { saveRelaySeqFloorsForReload } from './persistedSeq'
import {
  resumeRenderArtifactStoreAfterReset,
  suspendRenderArtifactStoreForReset,
} from './renderArtifactStore'

const log = createLogger('resetLocalStorage')

const RESET_CHANNEL_NAME = 'leapmux:storage-reset'
const DEFAULT_PEER_SETTLE_MS = 50
const DEFAULT_CLOSE_TIMEOUT_MS = 2_000
const DEFAULT_DISCOVERY_TIMEOUT_MS = 3_000
const DEFAULT_DELETE_TIMEOUT_MS = 10_000
const DEFAULT_BLOCKED_GRACE_MS = 1_500

type ResetControlMessage
  = | { readonly from: string, readonly action: 'prepare', readonly includeTrust: boolean }
    | { readonly from: string, readonly action: 'resume' }
    | { readonly from: string, readonly action: 'reload' }

export interface ResetLocalStorageOptions {
  /** Also delete `leapmux-trust` (trusted Worker public-key pins). */
  includeTrust: boolean
  /** Wait after broadcasting `prepare` for peer tabs to close handles (milliseconds). */
  peerSettleMs?: number
  /** Timeout for closing local database handles (milliseconds). */
  closeTimeoutMs?: number
  /** Timeout for discovering extra LeapMux databases (milliseconds). */
  discoveryTimeoutMs?: number
  /** Overall per-database delete timeout (milliseconds). */
  deleteTimeoutMs?: number
  /** Grace wait after `onblocked` while peer connections close (milliseconds). */
  blockedGraceMs?: number
  /** Reload action invoked after every requested database is deleted. */
  reload?: () => void
}

export interface ResetLocalStorageResult {
  ok: boolean
  results: IdbDeleteResult[]
}

const instanceId = randomUUID()
let inFlightReset: Promise<ResetLocalStorageResult> | null = null

function defaultReload(): void {
  if (typeof window !== 'undefined')
    window.location.reload()
}

function postResetControl(channel: BroadcastChannel | null, message: ResetControlMessage): void {
  try {
    channel?.postMessage(message)
  }
  catch (err) {
    log.warn('failed to broadcast storage reset coordination message', err)
  }
}

function waitMs(ms: number): Promise<void> {
  if (ms <= 0)
    return Promise.resolve()
  return new Promise(resolve => setTimeout(resolve, ms))
}

/**
 * Listen for storage-reset coordination messages from sibling tabs so peer
 * tabs freeze writes, close open database handles before deletion, and reload
 * once deletion succeeds.
 */
export function installStorageResetListener(opts: { reload?: () => void } = {}): () => void {
  const channel = tryCreateBroadcastChannel(
    RESET_CHANNEL_NAME,
    (reason, err) => log.debug(`${reason}; peer tabs will not coordinate storage reset`, err),
  )
  if (channel === null)
    return () => {}

  const reload = opts.reload ?? defaultReload
  channel.onmessage = (event: MessageEvent<ResetControlMessage>) => {
    const message = event.data
    if (!message || message.from === instanceId)
      return
    if (message.action === 'prepare') {
      void Promise.all([
        suspendBrowserStorageForReset({
          includeTrust: message.includeTrust,
          closeTimeoutMs: DEFAULT_CLOSE_TIMEOUT_MS,
        }),
        suspendRenderArtifactStoreForReset(DEFAULT_CLOSE_TIMEOUT_MS),
      ])
      return
    }
    if (message.action === 'resume') {
      resumeBrowserStorageAfterReset()
      resumeRenderArtifactStoreAfterReset()
      return
    }
    if (message.action === 'reload')
      reload()
  }

  return () => {
    try {
      channel.close()
    }
    catch { /* ignore close errors */ }
  }
}

/**
 * Delete LeapMux IndexedDB databases and reload the window on success.
 *
 * By default, `leapmux-trust` (TOFU Worker public-key pins) is preserved. Set
 * `includeTrust: true` to delete it as well.
 *
 * In LeapMux Desktop, queries the Rust shell's current relay ID high-water
 * marks and stores them in `sessionStorage` before reloading so the reloaded
 * webview allocates relay IDs strictly above the sidecar and shell fences.
 */
export function resetLocalStorage(opts: ResetLocalStorageOptions): Promise<ResetLocalStorageResult> {
  if (inFlightReset !== null)
    return inFlightReset
  const run = runResetLocalStorage(opts).finally(() => {
    if (inFlightReset === run)
      inFlightReset = null
  })
  inFlightReset = run
  return run
}

async function runResetLocalStorage(opts: ResetLocalStorageOptions): Promise<ResetLocalStorageResult> {
  const peerSettleMs = opts.peerSettleMs ?? DEFAULT_PEER_SETTLE_MS
  const closeTimeoutMs = opts.closeTimeoutMs ?? DEFAULT_CLOSE_TIMEOUT_MS
  const discoveryTimeoutMs = opts.discoveryTimeoutMs ?? DEFAULT_DISCOVERY_TIMEOUT_MS
  const deleteTimeoutMs = opts.deleteTimeoutMs ?? DEFAULT_DELETE_TIMEOUT_MS
  const blockedGraceMs = opts.blockedGraceMs ?? DEFAULT_BLOCKED_GRACE_MS
  const reload = opts.reload ?? defaultReload

  // Preserve the Desktop relay sequence floors before reloading so the fresh
  // webview allocates strictly above the live Rust shell and Go sidecar fences.
  if (isTauriApp()) {
    try {
      const floors = await platformBridge.getRelaySeqFloors()
      if (floors !== null)
        saveRelaySeqFloorsForReload(floors)
    }
    catch (err) {
      log.warn('could not read Desktop relay sequence floors before storage reset', err)
    }
  }

  const channel = tryCreateBroadcastChannel(
    RESET_CHANNEL_NAME,
    (reason, err) => log.debug(`${reason}; peer tabs will not be notified of storage reset`, err),
  )

  try {
    // Tell peer tabs to freeze writes and close handles, then do the same locally.
    postResetControl(channel, {
      from: instanceId,
      action: 'prepare',
      includeTrust: opts.includeTrust,
    })

    await Promise.all([
      suspendBrowserStorageForReset({
        includeTrust: opts.includeTrust,
        closeTimeoutMs,
      }),
      suspendRenderArtifactStoreForReset(closeTimeoutMs),
      waitMs(peerSettleMs),
    ])

    // Discover any additional LeapMux databases alongside the known ones.
    const targets = new Set<string>([
      IDB_KV_DATABASE_NAME,
      IDB_RENDER_CACHE_DATABASE_NAME,
    ])
    if (opts.includeTrust)
      targets.add(IDB_TRUST_DATABASE_NAME)

    const discovered = await listLeapMuxDatabases(discoveryTimeoutMs)
    for (const name of discovered) {
      if (!opts.includeTrust && name === IDB_TRUST_DATABASE_NAME)
        continue
      targets.add(name)
    }

    const results = await Promise.all(
      [...targets].map(name => deleteIdbDatabase(name, {
        timeoutMs: deleteTimeoutMs,
        blockedGraceMs,
      })),
    )

    const ok = results.every(result => result.outcome === 'deleted')
    if (ok) {
      postResetControl(channel, { from: instanceId, action: 'reload' })
      reload()
      return { ok: true, results }
    }

    resumeBrowserStorageAfterReset()
    resumeRenderArtifactStoreAfterReset()
    postResetControl(channel, { from: instanceId, action: 'resume' })
    return { ok: false, results }
  }
  catch (err) {
    resumeBrowserStorageAfterReset()
    resumeRenderArtifactStoreAfterReset()
    postResetControl(channel, { from: instanceId, action: 'resume' })
    return {
      ok: false,
      results: [
        {
          name: IDB_KV_DATABASE_NAME,
          outcome: 'error',
          error: err instanceof Error
            ? err.message
            : String(err),
        },
      ],
    }
  }
  finally {
    try {
      channel?.close()
    }
    catch { /* ignore close errors */ }
  }
}

/** Build a clear user-facing error message from failed database delete outcomes. */
export function formatResetLocalStorageError(results: readonly IdbDeleteResult[]): string {
  const failed = results.filter(result => result.outcome !== 'deleted')
  if (failed.length === 0)
    return 'Could not reset local storage.'

  const names = failed.map(result => result.name).join(', ')
  if (failed.some(result => result.outcome === 'blocked'))
    return `Could not delete ${names} because another LeapMux tab or window is holding it open. Close other LeapMux tabs and try again.`
  if (failed.some(result => result.outcome === 'timed-out'))
    return `Timed out while deleting ${names}. Quit and reopen the application or browser, then try again.`

  const detail = failed.find(result => result.error)?.error
  return detail
    ? `Could not delete ${names}: ${detail}`
    : `Could not delete ${names}.`
}
