import type { WorkspaceTitle } from './accountKeyring.store'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { HybridPrivateKeys, MetadataKey } from '~/lib/metadataCrypto'
import type { WorkerKeyBundle } from '~/lib/workerKeyBundle'
import { create, fromBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { hexToBytes } from '@noble/hashes/utils.js'
import { IDBObjectStore } from 'fake-indexeddb'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountMetadataKeyringSchema } from '~/generated/proto/leapmux/v1/account_key_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { readAccountKeyring, storageAccountFor, updateAccountKeyring } from '~/lib/browserStorage'
import { formatRecoveryKey, keyFingerprint, newMetadataKey, openHybrid, openWorkspaceTitle, parseRecoveryKey, PURPOSE_ACCOUNT_KEYRING, sealWorkspaceTitle } from '~/lib/metadataCrypto'
import { readNoiseVectors } from '~/test-support/noiseVectors'
import { rehydrateTestStorageAccount, useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_HUB, TEST_USER_ID } from '~/test-support/testAccount'
import { createAccountKeyringStore } from './accountKeyring.store'

interface VectorKeys {
  workerPrivate: { p521_scalar_hex: string, mlkemSeedHex: string }
  workerPublic: { p521_hex: string, mlkemHex: string, slhdsaHex: string }
}

const VECTOR = readNoiseVectors<{ vectors: VectorKeys[] }>('hybrid_seal_vectors.json').vectors[0]!
const WORKER_KEYS: WorkerKeyBundle = {
  p521PublicKey: hexToBytes(VECTOR.workerPublic.p521_hex),
  mlkemPublicKey: hexToBytes(VECTOR.workerPublic.mlkemHex),
  slhdsaPublicKey: hexToBytes(VECTOR.workerPublic.slhdsaHex),
}
const WORKER_PRIVATE: HybridPrivateKeys = {
  p521Scalar: hexToBytes(VECTOR.workerPrivate.p521_scalar_hex),
  mlkemSeed: hexToBytes(VECTOR.workerPrivate.mlkemSeedHex),
}

interface FakeWorkerState {
  online: boolean
  held: MetadataKey[]
  syncing: boolean
  /** The keyring of each envelope that the Hub holds for the Worker, newest last. */
  envelopes: MetadataKey[][]
  envelopeEpochs: Set<number>
  /** Replaces the public keys that the Hub states. */
  keys: WorkerKeyBundle
  asked: number
}

/** The Hub and the Workers of one account, with the rules of `store/account_keys.go`. */
class FakeHub {
  head: { epoch: number, fingerprint: string, rotationRequired: boolean } | null = null
  readonly workers = new Map<string, FakeWorkerState>()
  advances: { epoch: number, fingerprint: string, workerIds: string[], startOver: boolean }[] = []
  puts: string[][] = []
  /** Runs in place of the next advance. `commit` applies it. */
  nextAdvance: ((commit: () => void) => void | Promise<void>) | undefined
  /** Runs before the answer of a Worker. */
  beforeAnswer: ((workerId: string) => Promise<void>) | undefined

  addWorker(id: string, state: Partial<FakeWorkerState> = {}): FakeWorkerState {
    const worker = { online: true, held: [], syncing: false, envelopes: [], envelopeEpochs: new Set<number>(), keys: WORKER_KEYS, asked: 0, ...state }
    this.workers.set(id, worker)
    return worker
  }

  removeWorker(id: string): void {
    this.workers.delete(id)
    if (this.head)
      this.head.rotationRequired = true
  }

  /** Another device makes `key` current. Its Workers get the keys that it holds. */
  setHead(key: MetadataKey, workerIds: string[] = []): void {
    this.head = { epoch: key.epoch, fingerprint: keyFingerprint(key), rotationRequired: false }
    for (const id of workerIds)
      this.workers.get(id)!.envelopeEpochs.add(key.epoch)
  }

  private store(sealed: { workerId: string, sealedKeyring: Uint8Array }[], epoch: number): void {
    for (const { workerId, sealedKeyring } of sealed) {
      const worker = this.workers.get(workerId)
      if (!worker)
        throw new ConnectError('worker not found', Code.NotFound)
      const plaintext = openHybrid(WORKER_PRIVATE, worker.keys, workerId, PURPOSE_ACCOUNT_KEYRING, sealedKeyring)
      const keyring = fromBinary(AccountMetadataKeyringSchema, plaintext)
      worker.envelopes.push(keyring.keys.map(key => ({ epoch: key.epoch, material: key.keyMaterial })))
      worker.envelopeEpochs.add(epoch)
    }
  }

  private headMessage() {
    return this.head
      ? { currentEpoch: this.head.epoch, keyFingerprint: this.head.fingerprint, rotationRequired: this.head.rotationRequired }
      : undefined
  }

  getAccountKeyHead = vi.fn(async () => ({
    head: this.headMessage(),
    workerIdsWithoutKey: this.head
      ? [...this.workers].filter(([, worker]) => !worker.envelopeEpochs.has(this.head!.epoch)).map(([id]) => id)
      : [],
  }))

  advanceAccountKeyEpoch = vi.fn(async (request: {
    expectedEpoch: number
    expectedKeyFingerprint: string
    keyFingerprint: string
    workerKeys: { workerId: string, sealedKeyring: Uint8Array }[]
    startOver: boolean
  }) => {
    const epoch = request.expectedEpoch + 1
    this.advances.push({ epoch, fingerprint: request.keyFingerprint, workerIds: request.workerKeys.map(key => key.workerId), startOver: request.startOver })
    const commit = () => {
      if ((this.head?.epoch ?? 0) !== request.expectedEpoch || (this.head?.fingerprint ?? '') !== request.expectedKeyFingerprint)
        throw new ConnectError('the key changed', Code.Aborted)
      if (this.head && !request.startOver && request.workerKeys.length === 0)
        throw new ConnectError('no Worker gets the key', Code.InvalidArgument)
      this.store(request.workerKeys, epoch)
      this.head = { epoch, fingerprint: request.keyFingerprint, rotationRequired: false }
    }
    const next = this.nextAdvance
    this.nextAdvance = undefined
    if (next)
      await next(commit)
    else
      commit()
    return { head: this.headMessage() }
  })

  putWorkerSealedAccountKeys = vi.fn(async (request: { expectedEpoch: number, expectedKeyFingerprint: string, workerKeys: { workerId: string, sealedKeyring: Uint8Array }[] }) => {
    if (this.head?.epoch !== request.expectedEpoch || this.head.fingerprint !== request.expectedKeyFingerprint)
      throw new ConnectError('the key changed', Code.Aborted)
    this.puts.push(request.workerKeys.map(key => key.workerId))
    this.store(request.workerKeys, request.expectedEpoch)
    return {}
  })

  getWorkerPublicKeys = vi.fn(async ({ workerId }: { workerId: string }) => {
    const { keys } = this.workers.get(workerId)!
    return { publicKeys: { p521: keys.p521PublicKey, mlkem: keys.mlkemPublicKey, slhdsa: keys.slhdsaPublicKey } }
  })

  getAccountKeyring = vi.fn(async (workerId: string) => {
    const worker = this.workers.get(workerId)!
    worker.asked++
    await this.beforeAnswer?.(workerId)
    return {
      syncing: worker.syncing,
      keyring: worker.held.length === 0
        ? undefined
        : { keys: worker.held.map(key => ({ epoch: key.epoch, keyMaterial: key.material })) },
    }
  })
}

const mocks = vi.hoisted(() => ({ hub: undefined as unknown }))
const hubOf = () => mocks.hub as FakeHub

vi.mock('~/api/clients', () => ({
  accountKeyClient: {
    getAccountKeyHead: () => hubOf().getAccountKeyHead(),
    advanceAccountKeyEpoch: (request: never) => hubOf().advanceAccountKeyEpoch(request),
    putWorkerSealedAccountKeys: (request: never) => hubOf().putWorkerSealedAccountKeys(request),
  },
  workerClient: {
    getWorkerPublicKeys: (request: never) => hubOf().getWorkerPublicKeys(request),
  },
}))
vi.mock('~/api/workerRpc', () => ({
  workerPrivate: {
    getAccountKeyring: (workerId: string) => hubOf().getAccountKeyring(workerId),
  },
}))

useTestStorage()

let hub: FakeHub
let disposers: (() => void)[] = []

beforeEach(() => {
  hub = new FakeHub()
  mocks.hub = hub
})

afterEach(() => {
  for (const dispose of disposers)
    dispose()
  disposers = []
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function workspace(id: string, key: MetadataKey, title: string, revision = 1n): Workspace {
  return create(WorkspaceSchema, { id, createdBy: TEST_USER_ID, sealedMeta: sealWorkspaceTitle(key, TEST_USER_ID, id, title), revision })
}

/** One browser tab that is signed in to the account. */
function openTab(options: { workspaces?: Workspace[], workersLoaded?: boolean } = {}) {
  return createRoot((dispose) => {
    disposers.push(dispose)
    const workerRows = (): Worker[] => [...hub.workers].map(([id, { online }]) => create(WorkerSchema, { id, online }))
    const [account, setAccount] = createSignal<StorageAccount | null>(TEST_ACCOUNT)
    const [workers, setWorkers] = createSignal(workerRows())
    const [workersLoaded, setWorkersLoaded] = createSignal(options.workersLoaded ?? true)
    const [workspaces, setWorkspaces] = createSignal(options.workspaces ?? [])
    const store = createAccountKeyringStore({ storageAccount: account, userId: () => TEST_USER_ID, workers, workersLoaded, workspaces })
    return {
      store,
      setAccount,
      setWorkspaces,
      setWorkersLoaded,
      /** The Hub sends the Worker list. */
      syncWorkers: () => setWorkers(workerRows()),
      titles: () => Object.fromEntries(workspaces().map(item => [item.id, shown(store.titleOf(item))])),
      close: dispose,
    }
  })
}

function shown(title: WorkspaceTitle): string {
  return title.kind === 'open'
    ? title.title
    : `(${title.kind})`
}

async function storedFingerprints(): Promise<string[]> {
  return (await readAccountKeyring(TEST_ACCOUNT)).keys.map(keyFingerprint)
}

async function storeKeys(...keys: MetadataKey[]): Promise<void> {
  await updateAccountKeyring(TEST_ACCOUNT, row => ({ ...row, keys: [...row.keys, ...keys] }))
}

function fingerprints(...keys: MetadataKey[]): string[] {
  return keys.map(keyFingerprint)
}

/** No request for a new epoch reaches the Hub from now on. */
function loseAdvances(): void {
  hub.nextAdvance = () => {
    loseAdvances()
    throw new ConnectError('lost', Code.Unavailable)
  }
}

/** Fake the timers of the backoff alone. fake-indexeddb needs a real `setImmediate`. */
function useBackoffClock(): void {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
}

/** Let the pending work finish, without the passing of time. */
async function idle(): Promise<void> {
  for (let i = 0; i < 60; i++)
    await new Promise(resolve => setImmediate(resolve))
}

/** Run the timers of the backoff one after another, each with the longest wait. */
async function runBackoffTimers(count: number): Promise<void> {
  for (let i = 0; i < count; i++) {
    await vi.advanceTimersByTimeAsync(30_000)
    await idle()
  }
}

describe('the first key of an account', () => {
  it('creates epoch 1 with the first title, and gives it to every Worker', async () => {
    const online = hub.addWorker('online')
    const offline = hub.addWorker('offline', { online: false })
    const tab = openTab()
    await tab.store.refresh()
    expect(tab.store.access()).toBe('none')
    expect(tab.store.canSeal()).toBe(true)
    expect(hub.advances).toEqual([])

    const sealedMeta = await tab.store.sealTitle('ws-1', 'First title')
    expect(tab.store.access()).toBe('current')
    expect(hub.head?.epoch).toBe(1)
    expect(await storedFingerprints()).toEqual([hub.head!.fingerprint])
    for (const worker of [online, offline])
      expect(worker.envelopes.map(keys => fingerprints(...keys))).toEqual([[hub.head!.fingerprint]])

    const other = openTab({ workspaces: [create(WorkspaceSchema, { id: 'ws-1', createdBy: TEST_USER_ID, sealedMeta, revision: 1n })] })
    await vi.waitFor(() => expect(other.titles()).toEqual({ 'ws-1': 'First title' }))
    await other.store.sealTitle('ws-2', 'Second title')
    expect(hub.advances).toHaveLength(1)
  })

  it('works without navigator.locks', async () => {
    // A page over plain HTTP, such as http://192.168.1.20:4327, has no lock manager.
    Object.defineProperty(navigator, 'locks', { value: undefined, configurable: true })
    disposers.push(() => Reflect.deleteProperty(navigator, 'locks'))
    const tab = openTab()
    await tab.store.sealTitle('ws-1', 'Title')
    expect(hub.head?.epoch).toBe(1)
  })

  it('takes the key of the winner when another device was faster', async () => {
    const winner = newMetadataKey(1)
    hub.addWorker('worker', { held: [winner] })
    hub.nextAdvance = (commit) => {
      hub.setHead(winner, ['worker'])
      commit()
    }
    const tab = openTab()
    await tab.store.sealTitle('ws-1', 'Title')
    expect(hub.head?.fingerprint).toBe(keyFingerprint(winner))
    expect(tab.store.access()).toBe('current')
    expect(await storedFingerprints()).toContain(keyFingerprint(winner))
    expect(hub.advances).toHaveLength(1)
  })

  it('does not call the Hub when the browser cannot store the key', async () => {
    const tab = openTab()
    await tab.store.refresh()
    vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(() => {
      throw new DOMException('no space', 'QuotaExceededError')
    })
    await expect(tab.store.sealTitle('ws-1', 'Title')).rejects.toThrow('no space')
    expect(hub.advances).toEqual([])
  })

  it('keeps the key when the answer is lost after the commit', async () => {
    hub.nextAdvance = (commit) => {
      commit()
      throw new ConnectError('lost', Code.Unavailable)
    }
    const tab = openTab()
    await tab.store.sealTitle('ws-1', 'Title')
    expect(hub.head?.epoch).toBe(1)
    expect(await storedFingerprints()).toEqual([hub.head!.fingerprint])
    expect(hub.advances).toHaveLength(1)
  })

  it('holds the key when the Hub commits after the browser read the head', async () => {
    let commitLater = () => {}
    hub.nextAdvance = (commit) => {
      commitLater = commit
      throw new ConnectError('lost', Code.Unavailable)
    }
    const tab = openTab()
    await expect(tab.store.sealTitle('ws-1', 'Title')).rejects.toThrow('lost')
    commitLater()
    await tab.store.refresh()
    expect(tab.store.access()).toBe('current')
    await tab.store.sealTitle('ws-1', 'Title')
    expect(hub.advances).toHaveLength(1)
  })

  // The Hub answers the other question before it commits, so that answer has no key.
  it('uses the new key when another question about the head overlaps', async () => {
    const tab = openTab()
    await tab.store.refresh()
    hub.nextAdvance = async (commit) => {
      await tab.store.refresh()
      commit()
    }
    await tab.store.sealTitle('ws-1', 'Title')
    expect(tab.store.access()).toBe('current')
    expect(hub.advances).toHaveLength(1)
  })

  it('keeps the new key when the answer to an earlier question arrives last', async () => {
    const tab = openTab()
    await tab.store.refresh()
    let answer = () => {}
    let pass = Promise.resolve()
    hub.nextAdvance = async (commit) => {
      const before = await hub.getAccountKeyHead()
      hub.getAccountKeyHead.mockImplementationOnce(() => new Promise(resolve => answer = () => resolve(before)))
      pass = tab.store.refresh()
      await idle()
      commit()
    }
    await tab.store.sealTitle('ws-1', 'Title')
    expect(tab.store.access()).toBe('current')
    answer()
    await pass
    expect(tab.store.access()).toBe('current')
  })

  it('reports an error when the Hub never got the request, and the next title creates the key', async () => {
    hub.nextAdvance = () => {
      throw new ConnectError('lost', Code.Unavailable)
    }
    const tab = openTab()
    await expect(tab.store.sealTitle('ws-1', 'Title')).rejects.toThrow('lost')
    expect(hub.head).toBeNull()
    expect(hub.advances).toHaveLength(1)

    await tab.store.sealTitle('ws-1', 'Title')
    expect(hub.advances).toHaveLength(2)
    expect(hub.advances[1]!.fingerprint).not.toBe(hub.advances[0]!.fingerprint)
  })

  it('does not depend on a key that a closed tab left behind', async () => {
    await storeKeys(newMetadataKey(1))
    const tab = openTab()
    await tab.store.sealTitle('ws-1', 'Title')
    expect(hub.head?.epoch).toBe(1)
    expect(await storedFingerprints()).toHaveLength(2)
  })
})

describe('a browser without the current key', () => {
  it('gets the key from an online Worker and opens the titles', async () => {
    const key = newMetadataKey(1)
    hub.setHead(key, [])
    const silent = hub.addWorker('silent')
    const holder = hub.addWorker('holder', { held: [key] })
    const offline = hub.addWorker('offline', { online: false, held: [key] })
    hub.beforeAnswer = async (id) => {
      if (id === 'silent')
        throw new Error('no answer')
    }
    const tab = openTab({ workspaces: [workspace('ws-1', key, 'Title')] })
    expect(tab.titles()).toEqual({ 'ws-1': '(opening)' })
    await vi.waitFor(() => expect(tab.titles()).toEqual({ 'ws-1': 'Title' }))
    await tab.store.refresh()
    expect(tab.store.access()).toBe('current')
    expect([silent.asked, holder.asked, offline.asked]).toEqual([1, 1, 0])
    expect(await storedFingerprints()).toEqual(fingerprints(key))
  })

  it('locks the titles only after the online Workers answered', async () => {
    const key = newMetadataKey(1)
    hub.addWorker('worker')
    hub.setHead(key)
    let answer = () => {}
    hub.beforeAnswer = () => new Promise(resolve => answer = resolve)
    const tab = openTab({ workspaces: [workspace('ws-1', key, 'Title')], workersLoaded: false })
    await vi.waitFor(() => expect(hub.workers.get('worker')!.asked).toBe(1))
    expect(tab.store.access()).toBe('unknown')
    expect(tab.titles()).toEqual({ 'ws-1': '(opening)' })
    tab.setWorkersLoaded(true)
    expect(tab.store.access()).toBe('unknown')
    hub.beforeAnswer = undefined
    answer()
    await vi.waitFor(() => expect(tab.store.access()).toBe('locked'))
    expect(tab.titles()).toEqual({ 'ws-1': '(locked)' })
    expect(tab.store.canSeal()).toBe(false)
    await expect(tab.store.sealTitle('ws-1', 'Other')).rejects.toThrow('does not have the current key')
    await expect(tab.store.exportRecoveryKey()).rejects.toThrow('does not have the current key')
    expect(hub.advances).toEqual([])
  })

  it('opens the titles with an imported Recovery Key, and gives the key to the Workers', async () => {
    const key = newMetadataKey(1)
    const worker = hub.addWorker('worker')
    hub.setHead(key)
    const tab = openTab({ workspaces: [workspace('ws-1', key, 'Title')] })
    await vi.waitFor(() => expect(tab.store.access()).toBe('locked'))
    await expect(tab.store.importRecoveryKey('LMXR1-WRONG')).rejects.toThrow('The Recovery Key is not complete')
    expect(await tab.store.importRecoveryKey(` ${formatRecoveryKey([key])}\n`)).toEqual({ older: false })
    await vi.waitFor(() => expect(tab.titles()).toEqual({ 'ws-1': 'Title' }))
    expect(tab.store.canSeal()).toBe(true)
    expect(worker.envelopes.map(keys => fingerprints(...keys))).toEqual([fingerprints(key)])
  })

  it('opens the old titles alone with an older Recovery Key', async () => {
    const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
    hub.addWorker('worker')
    hub.setHead(second)
    const tab = openTab({ workspaces: [workspace('old', first, 'Old'), workspace('new', second, 'New')] })
    await vi.waitFor(() => expect(tab.store.access()).toBe('locked'))
    expect(await tab.store.importRecoveryKey(formatRecoveryKey([first]))).toEqual({ older: true })
    await vi.waitFor(() => expect(tab.titles()).toEqual({ old: 'Old', new: '(locked)' }))
    expect(tab.store.access()).toBe('older')
    expect(tab.store.canSeal()).toBe(false)
    expect(hub.puts).toEqual([])
  })

  it('asks again while the Worker still gets its keys', async () => {
    useBackoffClock()
    const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
    const worker = hub.addWorker('worker', { held: [first] })
    hub.setHead(first, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    expect(tab.store.access()).toBe('current')

    // Another device rotates. The Worker answers before it opened its new envelope.
    hub.setHead(second, ['worker'])
    tab.setWorkspaces([workspace('ws-1', second, 'New title')])
    await tab.store.refresh()
    expect(tab.store.access()).toBe('older')
    const asked = worker.asked
    worker.held = [first, second]
    await vi.advanceTimersByTimeAsync(2000)
    await idle()
    expect(worker.asked).toBe(asked + 1)
    expect(tab.store.access()).toBe('current')
    expect(tab.titles()).toEqual({ 'ws-1': 'New title' })
    await vi.advanceTimersByTimeAsync(120_000)
    await idle()
    expect(worker.asked, 'nothing is missing any more').toBe(asked + 1)
  })

  it('waits for the answer of the Workers after another device created a new key', async () => {
    const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(first)
    const worker = hub.addWorker('worker', { held: [first, second] })
    hub.setHead(first, ['worker'])
    const tab = openTab({ workspaces: [workspace('ws-1', first, 'Title')] })
    await tab.store.refresh()
    expect(tab.store.access()).toBe('current')

    hub.setHead(second, ['worker'])
    tab.setWorkspaces([workspace('ws-1', first, 'Title'), workspace('ws-2', second, 'New title')])
    let during: unknown
    hub.beforeAnswer = async () => {
      await idle()
      during ??= [tab.store.access(), tab.store.canSeal(), tab.titles()]
    }
    await tab.store.refresh()
    expect(during).toEqual(['unknown', true, { 'ws-1': 'Title', 'ws-2': '(opening)' }])
    expect(tab.store.access()).toBe('current')
    expect(tab.titles()).toEqual({ 'ws-1': 'Title', 'ws-2': 'New title' })

    // No Worker answers with the third key, so the browser has an older one.
    worker.held = []
    hub.setHead(newMetadataKey(3))
    await expect(tab.store.sealTitle('ws-1', 'Other')).rejects.toThrow('does not have the current key')
    await vi.waitFor(() => expect(tab.store.access()).toBe('older'))
  })

  it('stays locked while another device creates a new key', async () => {
    hub.addWorker('worker')
    hub.setHead(newMetadataKey(1))
    const tab = openTab()
    await tab.store.refresh()
    expect(tab.store.access()).toBe('locked')
    const seen = new Set<string>()
    hub.setHead(newMetadataKey(2))
    hub.beforeAnswer = async () => void seen.add(tab.store.access())
    await tab.store.refresh()
    expect([...seen]).toEqual(['locked'])
  })

  it('does not repeat the question to a Worker that cannot have the key', async () => {
    useBackoffClock()
    const worker = hub.addWorker('worker')
    hub.setHead(newMetadataKey(1))
    const tab = openTab()
    await tab.store.refresh()
    const asked = worker.asked
    expect(asked).toBeGreaterThan(0)
    await vi.advanceTimersByTimeAsync(120_000)
    await idle()
    expect(worker.asked).toBe(asked)
  })

  it('opens the title of a workspace that no list holds yet, and says when no key does', async () => {
    const [key, other] = [newMetadataKey(1), newMetadataKey(1)]
    await storeKeys(key)
    hub.setHead(key)
    const { store } = openTab()
    await vi.waitFor(() => expect(store.access()).toBe('current'))
    expect(await store.openTitle(workspace('ws-new', key, 'Title'))).toBe('Title')
    expect(await store.openTitle(workspace('ws-new', other, 'Title'))).toBeNull()
  })

  it('reports an error when the Hub answers without the new key', async () => {
    hub.addWorker('w-1')
    const { store } = openTab()
    await store.refresh()
    hub.advanceAccountKeyEpoch.mockResolvedValueOnce({ head: undefined })
    await expect(store.sealTitle('ws-1', 'Title')).rejects.toThrow('The Hub did not confirm the new key.')
    await store.sealTitle('ws-1', 'Title')
    expect(hub.head?.epoch).toBe(1)
  })

  it('forgets everything when the account changes', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.setHead(key)
    const tab = openTab({ workspaces: [workspace('ws-1', key, 'Title')] })
    await vi.waitFor(() => expect(tab.titles()).toEqual({ 'ws-1': 'Title' }))
    let answer = () => {}
    hub.getAccountKeyHead.mockImplementationOnce(() => new Promise(resolve => answer = () => resolve({ head: undefined, workerIdsWithoutKey: [] })))
    const late = tab.store.refresh()
    const other = storageAccountFor(TEST_HUB, 'other')
    tab.setAccount(other)
    expect(tab.store.access()).toBe('unknown')
    expect(tab.titles()).toEqual({ 'ws-1': '(opening)' })
    answer()
    await late
    await tab.store.refresh()
    expect((await readAccountKeyring(other)).keys).toEqual([])
    expect(await storedFingerprints()).toEqual(fingerprints(key))
    tab.setAccount(null)
    await expect(tab.store.sealTitle('ws-1', 'Title')).rejects.toThrow('Sign in')
  })
})

describe('a rotation', () => {
  it('creates a new key without an envelope for the removed Worker', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    const kept = hub.addWorker('kept')
    hub.addWorker('removed')
    hub.setHead(key, ['kept', 'removed'])
    const tab = openTab()
    await tab.store.refresh()
    expect(hub.advances).toEqual([])

    hub.removeWorker('removed')
    tab.syncWorkers()
    await vi.waitFor(() => expect(hub.head?.epoch).toBe(2))
    await tab.store.refresh()
    expect(hub.advances).toEqual([{ epoch: 2, fingerprint: hub.head!.fingerprint, workerIds: ['kept'], startOver: false }])
    expect(fingerprints(...kept.envelopes.at(-1)!)).toEqual([keyFingerprint(key), hub.head!.fingerprint])
    expect(tab.store.access()).toBe('current')
  })

  it.each([
    ['only an older key', () => {
      const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
      return { held: first, head: second }
    }],
    ['another key of the same number', () => ({ held: newMetadataKey(1), head: newMetadataKey(1) })],
  ])('waits in a browser with %s', async (_name, keysOf) => {
    const { held, head } = keysOf()
    await storeKeys(held)
    hub.addWorker('worker')
    hub.setHead(head, ['worker'])
    hub.head!.rotationRequired = true
    const tab = openTab()
    await tab.store.refresh()
    expect(hub.advances).toEqual([])
    expect(await storedFingerprints()).toEqual(fingerprints(held))
  })

  it('waits without a Worker that can receive the key', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.setHead(key)
    hub.head!.rotationRequired = true
    const tab = openTab()
    await tab.store.refresh()
    expect(hub.advances).toEqual([])
    expect(await storedFingerprints()).toHaveLength(1)
  })

  it('never uses a key that the keyring already holds for the new number', async () => {
    const [key, unused] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(key, unused)
    hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    hub.head!.rotationRequired = true
    const tab = openTab()
    await tab.store.refresh()
    expect(hub.head!.epoch).toBe(2)
    expect(hub.head!.fingerprint).not.toBe(keyFingerprint(unused))
    expect(tab.store.access()).toBe('current')
  })

  it('happens after a reconnect when a Worker was removed while the browser was offline', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    await tab.store.refresh() // The bootstrap after the reconnect.
    expect(hub.head!.epoch).toBe(2)
    const sealed = await tab.store.sealTitle('ws-1', 'Title')
    expect(new DataView(sealed.buffer, sealed.byteOffset).getUint32(5), 'the epoch in the header').toBe(2)
  })

  it('seals a title with the key of another device that rotated while the browser was offline', async () => {
    const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(first)
    const worker = hub.addWorker('worker', { held: [first] })
    hub.setHead(first, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    // No event arrives, because the socket is closed. The title asks the Hub itself.
    hub.setHead(second, ['worker'])
    worker.held = [first, second]
    const sealedMeta = await tab.store.sealTitle('ws-1', 'Title')
    expect(openWorkspaceTitle(second, TEST_USER_ID, 'ws-1', sealedMeta)).toBe('Title')
    expect(hub.advances).toEqual([])
  })

  it('does not repeat a rotation that failed until the next event', async () => {
    useBackoffClock()
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    hub.nextAdvance = () => {
      throw new ConnectError('lost', Code.Unavailable)
    }
    await tab.store.refresh()
    await vi.advanceTimersByTimeAsync(120_000)
    await idle()
    expect(hub.advances).toHaveLength(1)
    expect(tab.store.canSeal(), 'the key of the head still works').toBe(true)

    await tab.store.refresh()
    expect(hub.advances).toHaveLength(2)
    expect(hub.head!.epoch).toBe(2)
  })

  // Start Over leaves such a title, and its Worker can still send the old key.
  it('does not repeat a rotation that failed while a Worker still gets its keys', async () => {
    useBackoffClock()
    const [old, key] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(key)
    const worker = hub.addWorker('worker', { syncing: true })
    hub.setHead(key, ['worker'])
    const tab = openTab({ workspaces: [workspace('ws-1', old, 'Title')] })
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    loseAdvances()
    await tab.store.refresh()
    expect(hub.advances).toHaveLength(1)

    const asked = worker.asked
    await runBackoffTimers(6)
    expect(worker.asked, 'the browser still asks for the old key').toBeGreaterThan(asked)
    expect(hub.advances).toHaveLength(1)
    expect(await storedFingerprints(), 'each attempt stores one key').toHaveLength(2)

    await tab.store.refresh()
    expect(hub.advances).toHaveLength(2)
  })

  it('waits for the head of a new event, and rotates once when a repeated read brings it', async () => {
    useBackoffClock()
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    loseAdvances()
    await tab.store.refresh()
    expect(hub.advances).toHaveLength(1)

    hub.getAccountKeyHead.mockRejectedValueOnce(new ConnectError('lost', Code.Unavailable))
    await tab.store.refresh()
    expect(hub.advances, 'the browser does not know the present head').toHaveLength(1)
    await runBackoffTimers(1)
    expect(hub.advances).toHaveLength(2)
    await runBackoffTimers(6)
    expect(hub.advances).toHaveLength(2)
  })

  it('begins once when a repeated question brings the key of the head', async () => {
    useBackoffClock()
    const key = newMetadataKey(1)
    const worker = hub.addWorker('worker', { syncing: true })
    hub.setHead(key, ['worker'])
    hub.head!.rotationRequired = true
    loseAdvances()
    const tab = openTab({ workspaces: [workspace('ws-1', newMetadataKey(1), 'Title')] })
    await tab.store.refresh()
    expect(hub.advances).toEqual([])
    worker.held = [key]
    await runBackoffTimers(1)
    expect(tab.store.access()).toBe('current')
    expect(hub.advances).toHaveLength(1)
    await runBackoffTimers(6)
    expect(hub.advances).toHaveLength(1)
  })

  it('does not repeat a rotation that failed for a title that arrives later', async () => {
    const [old, key] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(key)
    const worker = hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    loseAdvances()
    await tab.store.refresh()
    const asked = worker.asked
    tab.setWorkspaces([workspace('ws-1', old, 'Title')])
    await idle()
    expect(worker.asked).toBe(asked + 1)
    expect(hub.advances).toHaveLength(1)
  })

  it('begins again for an event that arrives while a rotation fails', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    let next = Promise.resolve()
    hub.nextAdvance = () => {
      next = tab.store.refresh()
      throw new ConnectError('lost', Code.Unavailable)
    }
    await tab.store.refresh()
    await next
    expect(hub.advances).toHaveLength(2)
    expect(hub.head!.epoch).toBe(2)
  })

  describe('that fails', () => {
    const ADVANCE_ERROR = new ConnectError('the new epoch is lost', Code.Unavailable)

    /** A browser with the key of the head. At its next event, a Worker lacks that key, and the rotation fails. */
    async function openTabBeforeFailure() {
      const key = newMetadataKey(1)
      await storeKeys(key)
      hub.addWorker('ready')
      hub.setHead(key, ['ready'])
      const tab = openTab()
      await tab.store.refresh()
      const fresh = hub.addWorker('fresh')
      hub.head!.rotationRequired = true
      hub.nextAdvance = () => {
        throw ADVANCE_ERROR
      }
      return { key, fresh, tab }
    }

    /** What the store reports at the level `warn`. */
    function reports() {
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      return () => warn.mock.calls.map(([, message, error]) => [message, error])
    }

    it('still gives the present key to the Workers that lack it', async () => {
      const reported = reports()
      const { key, fresh, tab } = await openTabBeforeFailure()
      await tab.store.refresh()
      expect(hub.advances).toHaveLength(1)
      expect(hub.puts).toEqual([['fresh']])
      expect(fingerprints(...fresh.envelopes.at(-1)!), 'the key that never won stays here').toEqual([keyFingerprint(key)])
      expect(reported()).toEqual([['the account keyring is not up to date', ADVANCE_ERROR]])
    })

    it('reports its own error when the Workers get no key either', async () => {
      const reported = reports()
      const { tab } = await openTabBeforeFailure()
      hub.putWorkerSealedAccountKeys.mockRejectedValueOnce(new ConnectError('the envelopes are lost', Code.Unavailable))
      await tab.store.refresh()
      expect(hub.putWorkerSealedAccountKeys).toHaveBeenCalledOnce()
      expect(reported()).toEqual([['the account keyring is not up to date', ADVANCE_ERROR]])

      await tab.store.refresh()
      expect(hub.head!.epoch, 'the next event begins again').toBe(2)
    })

    // The store then holds the head and the keys of the next account.
    it('contacts no Worker for an account that the user left', async () => {
      const reported = reports()
      const { key, fresh, tab } = await openTabBeforeFailure()
      const next = storageAccountFor(TEST_HUB, 'next')
      await updateAccountKeyring(next, row => ({ ...row, keys: [key] }))
      hub.nextAdvance = async () => {
        hub.head!.rotationRequired = false
        fresh.envelopeEpochs.add(key.epoch)
        tab.setAccount(next)
        await tab.store.refresh()
        expect(tab.store.access()).toBe('current')
        hub.getWorkerPublicKeys.mockClear()
        throw ADVANCE_ERROR
      }
      await tab.store.refresh()
      expect(hub.advances).toHaveLength(1)
      expect(hub.getWorkerPublicKeys).not.toHaveBeenCalled()
      expect(hub.puts).toEqual([])
      expect(reported()).toEqual([])
    })
  })

  it('gets the key of the device that was faster', async () => {
    const [key, winner] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(key)
    const worker = hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tab = openTab()
    await tab.store.refresh()
    hub.head!.rotationRequired = true
    hub.nextAdvance = (commit) => {
      hub.setHead(winner, ['worker'])
      worker.held = [key, winner]
      commit()
    }
    await tab.store.refresh()
    expect(hub.head!.fingerprint).toBe(keyFingerprint(winner))
    expect(tab.store.access()).toBe('current')
  })

  it('creates one epoch when two tabs rotate at once, and both hold its key', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    hub.addWorker('worker')
    hub.setHead(key, ['worker'])
    const tabs = [openTab(), openTab()]
    await Promise.all(tabs.map(tab => tab.store.refresh()))
    hub.head!.rotationRequired = true
    await Promise.all(tabs.map(tab => tab.store.refresh()))
    expect(hub.head!.epoch).toBe(2)
    for (const tab of tabs) {
      await tab.store.refresh()
      expect(tab.store.access()).toBe('current')
    }
    expect(hub.head!.epoch).toBe(2)
  })

  it('creates a new key for a number that the Hub lost in a restore', async () => {
    const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(first, second)
    hub.addWorker('worker')
    hub.setHead(first, ['worker'])
    hub.head!.rotationRequired = true
    const tab = openTab({ workspaces: [workspace('one', first, 'One'), workspace('two', second, 'Two')] })
    await tab.store.refresh()
    expect(hub.head!.epoch).toBe(2)
    expect(hub.head!.fingerprint).not.toBe(keyFingerprint(second))
    const sealedMeta = await tab.store.sealTitle('three', 'Three')
    tab.setWorkspaces([workspace('one', first, 'One'), workspace('two', second, 'Two'), create(WorkspaceSchema, { id: 'three', sealedMeta, revision: 1n })])
    await vi.waitFor(() => expect(tab.titles()).toEqual({ one: 'One', two: 'Two', three: 'Three' }))
  })
})

describe('what leaves the browser', () => {
  it('never includes a key above the head', async () => {
    const [key, unused] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(key, unused)
    const worker = hub.addWorker('worker')
    hub.setHead(key)
    const tab = openTab()
    await tab.store.refresh()
    expect(worker.envelopes.map(keys => fingerprints(...keys))).toEqual([fingerprints(key)])
    expect(fingerprints(...parseRecoveryKey(await tab.store.exportRecoveryKey()))).toEqual(fingerprints(key))
  })

  it('never goes to a Worker whose key differs from its pin', async () => {
    const key = newMetadataKey(1)
    await storeKeys(key)
    const worker = hub.addWorker('worker')
    hub.setHead(key)
    const tab = openTab()
    await tab.store.refresh()
    expect(worker.envelopes, 'the first contact stores the pin').toHaveLength(1)

    worker.keys = { ...WORKER_KEYS, slhdsaPublicKey: WORKER_KEYS.slhdsaPublicKey.map(byte => byte ^ 1) }
    worker.envelopeEpochs.clear()
    hub.addWorker('second')
    await tab.store.refresh()
    expect(worker.envelopes).toHaveLength(1)
    expect(hub.puts.at(-1)).toEqual(['second'])
    hub.removeWorker('second')
    tab.syncWorkers()
    await tab.store.refresh()
    expect(hub.advances, 'no Worker can receive a new key').toEqual([])
  })

  it('refuses the answer of a Worker after another tab deleted the data of the account', async () => {
    await rehydrateTestStorageAccount(TEST_ACCOUNT)
    const key = newMetadataKey(1)
    hub.addWorker('worker', { held: [key] })
    hub.setHead(key, ['worker'])
    let answer = () => {}
    hub.beforeAnswer = () => new Promise(resolve => answer = resolve)
    const tab = openTab()
    await vi.waitFor(() => expect(hub.workers.get('worker')!.asked).toBe(1))

    vi.resetModules()
    const otherTab = await import('~/lib/browserStorage')
    await otherTab.hydrateStorageAccount(TEST_ACCOUNT)
    otherTab.setStorageAccount(TEST_ACCOUNT)
    expect(await otherTab.deleteAccountData(TEST_ACCOUNT)).toBe(true)
    hub.beforeAnswer = undefined
    answer()
    await tab.store.refresh()
    await otherTab.hydrateStorageAccount(TEST_ACCOUNT)
    otherTab.setStorageAccount(TEST_ACCOUNT, { newSession: true })
    expect((await otherTab.readAccountKeyring(TEST_ACCOUNT)).keys).toEqual([])
    otherTab.resetBrowserStorageForTests()
  })
})

describe('start over', () => {
  it('begins a new line of keys and keeps the old ones that the browser has', async () => {
    const [first, second] = [newMetadataKey(1), newMetadataKey(2)]
    const worker = hub.addWorker('worker')
    hub.setHead(second)
    const tab = openTab({ workspaces: [workspace('old', first, 'Old'), workspace('lost', second, 'Lost')] })
    await vi.waitFor(() => expect(tab.store.access()).toBe('locked'))
    await tab.store.importRecoveryKey(formatRecoveryKey([first]))
    expect(hub.advances, 'only the user starts over').toEqual([])

    await tab.store.startOver()
    expect(hub.advances).toEqual([{ epoch: 3, fingerprint: hub.head!.fingerprint, workerIds: ['worker'], startOver: true }])
    expect(tab.store.access()).toBe('current')
    expect(fingerprints(...worker.envelopes.at(-1)!)).toEqual([keyFingerprint(first), hub.head!.fingerprint])
    await vi.waitFor(() => expect(tab.titles()).toEqual({ old: 'Old', lost: '(locked)' }))

    hub.addWorker('third')
    hub.removeWorker('third')
    tab.syncWorkers()
    await tab.store.refresh()
    expect(hub.head!.epoch, 'the browser can rotate the new line').toBe(4)
  })

  it('works without a Worker, and after an attempt that failed', async () => {
    hub.setHead(newMetadataKey(1))
    hub.nextAdvance = () => {
      throw new ConnectError('lost', Code.Unavailable)
    }
    const tab = openTab()
    await tab.store.refresh()
    await expect(tab.store.startOver()).rejects.toThrow('lost')
    await tab.store.startOver()
    expect(hub.head!.epoch).toBe(2)
    expect(tab.store.access()).toBe('current')
  })

  it('makes the old titles readable when a Worker with the old keys returns', async () => {
    useBackoffClock()
    const old = newMetadataKey(1)
    const worker = hub.addWorker('worker', { online: false, held: [] })
    hub.setHead(old, ['worker'])
    const tab = openTab({ workspaces: [workspace('ws-1', old, 'Old title')] })
    await tab.store.refresh()
    await tab.store.startOver()
    expect(tab.titles()).toEqual({ 'ws-1': '(locked)' })

    // The first answer comes before the Worker opened its envelopes.
    worker.online = true
    worker.syncing = true
    tab.syncWorkers()
    await idle()
    expect(worker.asked).toBeGreaterThan(0)
    worker.held = [old]
    worker.syncing = false
    await vi.advanceTimersByTimeAsync(2000)
    await idle()
    expect(tab.titles()).toEqual({ 'ws-1': 'Old title' })
  })

  it('passes an old Recovery Key on, so that another browser opens the old titles', async () => {
    const [old, current] = [newMetadataKey(1), newMetadataKey(2)]
    await storeKeys(current)
    const online = hub.addWorker('online')
    const offline = hub.addWorker('offline', { online: false })
    hub.setHead(current, ['online', 'offline'])
    const tab = openTab({ workspaces: [workspace('ws-1', old, 'Old title')] })
    await tab.store.refresh()
    expect(hub.puts).toEqual([])
    expect(await tab.store.importRecoveryKey(formatRecoveryKey([old]))).toEqual({ older: false })
    expect(hub.puts).toEqual([['online', 'offline']])
    for (const worker of [online, offline])
      expect(fingerprints(...worker.envelopes.at(-1)!)).toEqual(fingerprints(old, current))
    await tab.store.importRecoveryKey(formatRecoveryKey([old]))
    expect(hub.puts, 'a repeated import adds nothing').toHaveLength(1)

    // Another browser has no key, and it gets both from a Worker.
    tab.close()
    await updateAccountKeyring(TEST_ACCOUNT, row => ({ ...row, keys: [] }))
    online.held = online.envelopes.at(-1)!
    const other = openTab({ workspaces: [workspace('ws-1', old, 'Old title'), workspace('ws-2', current, 'New title')] })
    await vi.waitFor(() => expect(other.titles()).toEqual({ 'ws-1': 'Old title', 'ws-2': 'New title' }))
  })
})

describe('an older key that the Workers lack', () => {
  const [old, current] = [newMetadataKey(1), newMetadataKey(2)]

  async function openWithWorkers(...ids: string[]) {
    await storeKeys(current)
    for (const id of ids)
      hub.addWorker(id)
    hub.setHead(current, ids)
    const tab = openTab()
    await tab.store.refresh()
    return tab
  }

  it('goes to them at the next event when the Hub did not answer', async () => {
    const tab = await openWithWorkers('worker')
    hub.putWorkerSealedAccountKeys.mockRejectedValueOnce(new ConnectError('lost', Code.Unavailable))
    await tab.store.importRecoveryKey(formatRecoveryKey([old]))
    expect(hub.puts).toEqual([])
    await tab.store.refresh()
    expect(hub.puts).toEqual([['worker']])
    expect(fingerprints(...hub.workers.get('worker')!.envelopes.at(-1)!)).toEqual(fingerprints(old, current))
    await tab.store.refresh()
    expect(hub.puts, 'nothing is missing any more').toHaveLength(1)
  })

  it('goes at the next event to a Worker whose public keys did not arrive', async () => {
    const tab = await openWithWorkers('ready', 'late')
    const publicKeys = hub.getWorkerPublicKeys.getMockImplementation()!
    let fails = true
    hub.getWorkerPublicKeys.mockImplementation(async (request) => {
      if (fails && request.workerId === 'late')
        throw new ConnectError('lost', Code.Unavailable)
      return publicKeys(request)
    })
    await tab.store.importRecoveryKey(formatRecoveryKey([old]))
    expect(hub.puts).toEqual([['ready']])
    await tab.store.refresh()
    expect(hub.puts, 'the Worker still has no public keys').toEqual([['ready']])
    fails = false
    await tab.store.refresh()
    expect(hub.puts).toEqual([['ready'], ['late']])
    await tab.store.refresh()
    expect(hub.puts).toHaveLength(2)
  })
})

describe('the download of the Recovery Key', () => {
  it('is out of date after a rotation, also when the Hub uses the same number again', async () => {
    hub.addWorker('worker')
    const tab = openTab()
    await expect(tab.store.exportRecoveryKey()).rejects.toThrow('first workspace')
    await tab.store.sealTitle('ws-1', 'Title')
    expect(tab.store.recoveryKeyOutdated(), 'the user never downloaded one').toBe(false)
    await tab.store.exportRecoveryKey()
    expect(tab.store.recoveryKeyOutdated()).toBe(false)

    const first = (await readAccountKeyring(TEST_ACCOUNT)).keys[0]!
    hub.head!.rotationRequired = true
    await tab.store.refresh()
    expect(tab.store.recoveryKeyOutdated()).toBe(true)
    await tab.store.exportRecoveryKey()
    expect(tab.store.recoveryKeyOutdated()).toBe(false)

    hub.setHead(first, ['worker'])
    hub.head!.rotationRequired = true
    await tab.store.refresh()
    expect(hub.head!.epoch).toBe(2)
    expect(tab.store.recoveryKeyOutdated(), 'epoch 2 has another key now').toBe(true)
    const reloaded = openTab()
    await reloaded.store.refresh()
    expect(reloaded.store.recoveryKeyOutdated()).toBe(true)
  })
})
