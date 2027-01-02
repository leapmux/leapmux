import { IDBFactory, IDBKeyRange } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PUBLIC_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '~/generated/contracts/wire'
import {
  flushStorageWrites,
  installStorageFlushListeners,
  KEY_BROWSER_PREFS,
  KEY_CHANNEL_RELAY_SEQ,
  KEY_MEDIA_RELAY_SEQ,
  KEY_RELAY_SEQ_FLOORS,
  KEY_USER_EVENTS_RELAY_SEQ,
  localStorageSet,
  onBeforeStorageFlush,
  readKeyPinState,
  resetBrowserStorageForTests,
  resumeBrowserStorageAfterReset,
  sessionStorageClearForTests,
  sessionStorageGet,
  setStorageAccountForTests,
  suspendBrowserStorageForReset,
  updateKeyPinState,
} from '~/lib/browserStorage'
import {
  IDB_KV_DATABASE_NAME,
  IDB_RENDER_CACHE_DATABASE_NAME,
  IDB_TRUST_DATABASE_NAME,
} from '~/lib/idb'
import { _resetArtifactStoreForTest, putArtifact, setArtifactOwner } from '~/lib/renderArtifactStore'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import {
  formatResetLocalStorageError,
  installStorageResetListener,
  resetLocalStorage,
} from './resetLocalStorage'

const { tauriApp, getRelaySeqFloors } = vi.hoisted(() => ({
  tauriApp: { value: false },
  getRelaySeqFloors: vi.fn<() => Promise<{ channel: number, media: number, userEvents: number } | null>>(async () => null),
}))

vi.mock('~/api/platformBridge', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/platformBridge')>()
  return {
    ...actual,
    isTauriApp: () => tauriApp.value,
    platformBridge: {
      ...actual.platformBridge,
      getRelaySeqFloors,
    },
  }
})

async function listAllDbNames(): Promise<string[]> {
  return (await indexedDB.databases())
    .map(db => db.name ?? '')
    .filter(Boolean)
    .sort()
}

async function seedRawDatabase(name: string): Promise<void> {
  await new Promise<void>((resolve, reject) => {
    const req = indexedDB.open(name, 1)
    req.onupgradeneeded = () => {
      req.result.createObjectStore('rows', { keyPath: 'k' })
    }
    req.onsuccess = () => {
      req.result.close()
      resolve()
    }
    req.onerror = () => reject(req.error)
  })
}

const VALID_WORKER_KEY_HEX = 'ab'.repeat(P521_PUBLIC_KEY_SIZE + MLKEM_PUBLIC_KEY_SIZE + SLHDSA_PUBLIC_KEY_SIZE)

async function seedAllLeapMuxStores(): Promise<void> {
  localStorageSet(KEY_BROWSER_PREFS, { debugLogging: true })
  await flushStorageWrites()

  await setArtifactOwner(TEST_ACCOUNT)
  await putArtifact({ account: TEST_ACCOUNT, name: 'md' }, 'hello', { html: '<p>hello</p>' })

  await updateKeyPinState({
    kind: 'record',
    workerId: 'w-1',
    pin: { publicKeyHex: VALID_WORKER_KEY_HEX, firstSeen: 1_700_000_000_000 },
    expectRevision: 0,
    expectPin: null,
  })
}

beforeEach(() => {
  tauriApp.value = false
  getRelaySeqFloors.mockReset().mockResolvedValue(null)
  vi.stubGlobal('indexedDB', new IDBFactory())
  vi.stubGlobal('IDBKeyRange', IDBKeyRange)
  resetBrowserStorageForTests()
  sessionStorageClearForTests()
  _resetArtifactStoreForTest()
  setStorageAccountForTests(TEST_USER_ID)
})

afterEach(() => {
  resetBrowserStorageForTests()
  sessionStorageClearForTests()
  _resetArtifactStoreForTest()
  vi.unstubAllGlobals()
})

describe('resetLocalStorage', () => {
  it('deletes leapmux-kv, leapmux-render-cache, and extra leapmux databases while preserving leapmux-trust and unrelated databases', async () => {
    await seedAllLeapMuxStores()
    await seedRawDatabase('leapmux-legacy-cache')
    await seedRawDatabase('other-app-db')

    const reload = vi.fn()
    const result = await resetLocalStorage({
      includeTrust: false,
      peerSettleMs: 0,
      reload,
    })

    expect(result.ok).toBe(true)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(await listAllDbNames()).toEqual([IDB_TRUST_DATABASE_NAME, 'other-app-db'])

    // Verify trust rows are still intact.
    const pinState = await readKeyPinState()
    expect(pinState.pins['w-1']?.publicKeyHex).toBe(VALID_WORKER_KEY_HEX)
  })

  it('deletes leapmux-trust as well when includeTrust is true', async () => {
    await seedAllLeapMuxStores()
    await seedRawDatabase('other-app-db')

    const reload = vi.fn()
    const result = await resetLocalStorage({
      includeTrust: true,
      peerSettleMs: 0,
      reload,
    })

    expect(result.ok).toBe(true)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(await listAllDbNames()).toEqual(['other-app-db'])
  })

  it('captures Desktop relay sequence floors in sessionStorage before reloading', async () => {
    tauriApp.value = true
    getRelaySeqFloors.mockResolvedValue({
      channel: 9 * 4096 + 77,
      media: 6 * 4096 + 3,
      userEvents: 4 * 4096 + 12,
    })
    await seedAllLeapMuxStores()

    const reload = vi.fn()
    const result = await resetLocalStorage({
      includeTrust: false,
      peerSettleMs: 0,
      reload,
    })

    expect(result.ok).toBe(true)
    expect(getRelaySeqFloors).toHaveBeenCalledTimes(1)
    expect(sessionStorageGet<Record<string, number>>(KEY_RELAY_SEQ_FLOORS)).toEqual({
      [KEY_CHANNEL_RELAY_SEQ]: 9,
      [KEY_MEDIA_RELAY_SEQ]: 6,
      [KEY_USER_EVENTS_RELAY_SEQ]: 4,
    })
  })

  it('still deletes databases when reading Desktop relay floors fails', async () => {
    tauriApp.value = true
    getRelaySeqFloors.mockRejectedValue(new Error('IPC down'))
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    try {
      await seedAllLeapMuxStores()
      const reload = vi.fn()
      const result = await resetLocalStorage({
        includeTrust: false,
        peerSettleMs: 0,
        reload,
      })
      expect(result.ok).toBe(true)
      expect(reload).toHaveBeenCalledTimes(1)
    }
    finally {
      warn.mockRestore()
    }
  })

  it('suppresses pagehide unload flushes during reset so reload does not recreate leapmux-kv', async () => {
    await seedAllLeapMuxStores()
    const hookRan = vi.fn()
    const releaseFlush = installStorageFlushListeners()
    const releaseHook = onBeforeStorageFlush(() => {
      hookRan()
      localStorageSet(KEY_BROWSER_PREFS, { debugLogging: false })
    })
    try {
      const reload = vi.fn(() => {
        window.dispatchEvent(new Event('pagehide'))
      })
      const result = await resetLocalStorage({
        includeTrust: false,
        peerSettleMs: 0,
        reload,
      })

      expect(result.ok).toBe(true)
      expect(hookRan).not.toHaveBeenCalled()
      expect(await listAllDbNames()).toEqual([IDB_TRUST_DATABASE_NAME])
    }
    finally {
      releaseHook()
      releaseFlush()
    }
  })

  it('resumes storage without reloading when a database delete is blocked', async () => {
    await seedAllLeapMuxStores()
    const underlying = indexedDB
    vi.stubGlobal('indexedDB', new Proxy(underlying, {
      get(target, prop) {
        if (prop === 'deleteDatabase') {
          return (name: string) => {
            if (name === IDB_KV_DATABASE_NAME) {
              const req = Object.assign(new EventTarget(), {
                onsuccess: null as (() => void) | null,
                onerror: null as (() => void) | null,
                onblocked: null as (() => void) | null,
              })
              queueMicrotask(() => req.onblocked?.())
              return req as unknown as IDBOpenDBRequest
            }
            return target.deleteDatabase(name)
          }
        }
        const value: unknown = Reflect.get(target, prop, target)
        return typeof value === 'function'
          ? value.bind(target)
          : value
      },
    }))

    const reload = vi.fn()
    const result = await resetLocalStorage({
      includeTrust: false,
      peerSettleMs: 0,
      blockedGraceMs: 15,
      deleteTimeoutMs: 500,
      reload,
    })

    expect(result.ok).toBe(false)
    expect(reload).not.toHaveBeenCalled()
    expect(result.results.find(r => r.name === IDB_KV_DATABASE_NAME)?.outcome).toBe('blocked')

    // Storage writes work again after the failed reset resumes storage.
    const write = localStorageSet(KEY_BROWSER_PREFS, { debugLogging: false })
    await flushStorageWrites()
    expect(await write.durable).toBe(true)
  })

  it('notifies peer tabs to reload via BroadcastChannel', async () => {
    const peerReload = vi.fn()
    const stopPeer = installStorageResetListener({ reload: peerReload })
    const peerChannel = new BroadcastChannel('leapmux:storage-reset')
    const seenActions: string[] = []
    peerChannel.onmessage = (event: MessageEvent<{ action?: string }>) => {
      if (event.data?.action)
        seenActions.push(event.data.action)
    }
    try {
      const reload = vi.fn()
      const result = await resetLocalStorage({
        includeTrust: false,
        peerSettleMs: 0,
        reload,
      })

      expect(result.ok).toBe(true)
      await new Promise(resolve => setTimeout(resolve, 10))
      expect(seenActions).toEqual(['prepare', 'reload'])
      // Peer listener shares the same module instanceId in one test process, so
      // test peer-tab reload by posting a message from a distinct sender id.
      peerChannel.postMessage({ from: 'other-tab-id', action: 'reload' })
      await new Promise(resolve => setTimeout(resolve, 10))
      expect(peerReload).toHaveBeenCalledTimes(1)
    }
    finally {
      stopPeer()
      peerChannel.close()
    }
  })

  it('deduplicates concurrent resetLocalStorage calls into a single in-flight run', async () => {
    await seedAllLeapMuxStores()
    const deleteSpy = vi.spyOn(indexedDB, 'deleteDatabase')
    const reloadA = vi.fn()
    const reloadB = vi.fn()
    try {
      const [a, b] = await Promise.all([
        resetLocalStorage({ includeTrust: false, peerSettleMs: 10, reload: reloadA }),
        resetLocalStorage({ includeTrust: false, peerSettleMs: 10, reload: reloadB }),
      ])
      expect(a).toEqual(b)
      expect(a.ok).toBe(true)
      expect(reloadA).toHaveBeenCalledTimes(1)
      expect(reloadB).not.toHaveBeenCalled()
      expect(deleteSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      deleteSpy.mockRestore()
    }
  })

  it('suspends and resumes peer storage when receiving prepare and resume control messages', async () => {
    await seedAllLeapMuxStores()
    const stopPeer = installStorageResetListener({ reload: vi.fn() })
    const peerChannel = new BroadcastChannel('leapmux:storage-reset')
    try {
      peerChannel.postMessage({ from: 'other-tab-id', action: 'prepare', includeTrust: false })
      await new Promise(resolve => setTimeout(resolve, 15))

      // Writes to leapmux-kv are refused while suspended, while leapmux-trust remains readable.
      expect(await localStorageSet(KEY_BROWSER_PREFS, { debugLogging: false }).durable).toBe(false)
      expect((await readKeyPinState()).pins['w-1']?.publicKeyHex).toBe(VALID_WORKER_KEY_HEX)

      peerChannel.postMessage({ from: 'other-tab-id', action: 'resume' })
      await new Promise(resolve => setTimeout(resolve, 15))

      const resumedWrite = localStorageSet(KEY_BROWSER_PREFS, { debugLogging: false })
      await flushStorageWrites()
      expect(await resumedWrite.durable).toBe(true)
    }
    finally {
      resumeBrowserStorageAfterReset()
      stopPeer()
      peerChannel.close()
    }
  })

  it('refuses trust transactions while suspended with includeTrust true', async () => {
    await seedAllLeapMuxStores()
    await suspendBrowserStorageForReset({ includeTrust: true })
    try {
      await expect(readKeyPinState()).rejects.toThrow(/Trusted Worker key storage is resetting/)
    }
    finally {
      resumeBrowserStorageAfterReset()
    }
    expect((await readKeyPinState()).pins['w-1']?.publicKeyHex).toBe(VALID_WORKER_KEY_HEX)
  })
})

describe('formatResetLocalStorageError', () => {
  it('returns a fallback message when no failed result is present', () => {
    expect(formatResetLocalStorageError([])).toBe('Could not reset local storage.')
    expect(formatResetLocalStorageError([
      { name: IDB_KV_DATABASE_NAME, outcome: 'deleted' },
    ])).toBe('Could not reset local storage.')
  })

  it('explains blocked databases with close-tabs guidance', () => {
    const msg = formatResetLocalStorageError([
      { name: IDB_KV_DATABASE_NAME, outcome: 'blocked' },
      { name: IDB_RENDER_CACHE_DATABASE_NAME, outcome: 'deleted' },
    ])
    expect(msg).toContain(IDB_KV_DATABASE_NAME)
    expect(msg).toContain('Close other LeapMux tabs')
  })

  it('explains timed-out databases with restart guidance', () => {
    const msg = formatResetLocalStorageError([
      { name: IDB_KV_DATABASE_NAME, outcome: 'timed-out' },
    ])
    expect(msg).toContain(IDB_KV_DATABASE_NAME)
    expect(msg).toContain('Timed out')
  })

  it('includes error details for failed deletions and omits blank details', () => {
    const msg = formatResetLocalStorageError([
      { name: IDB_TRUST_DATABASE_NAME, outcome: 'error', error: 'I/O failure' },
    ])
    expect(msg).toContain(IDB_TRUST_DATABASE_NAME)
    expect(msg).toContain('I/O failure')

    expect(formatResetLocalStorageError([
      { name: IDB_KV_DATABASE_NAME, outcome: 'error' },
    ])).toBe(`Could not delete ${IDB_KV_DATABASE_NAME}.`)
  })
})
