import type { AccountKeyHead } from '~/generated/proto/leapmux/v1/account_key_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { AccountKeyringRow, StorageAccount, StoredAccountKey } from '~/lib/browserStorage'
import type { FingerprintedKey, KeyringRecipient } from '~/lib/metadataCryptoWorker'
import { batch, createComputed, createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { createStore, produce, reconcile } from 'solid-js/store'
import { accountKeyClient, workerClient } from '~/api/clients'
import { workerPrivate } from '~/api/workerRpc'
import { METADATA_SEAL_KEY_SIZE } from '~/generated/contracts/wire'
import { readAccountKeyring, updateAccountKeyring } from '~/lib/browserStorage'
import { ownedBytes } from '~/lib/bytes'
import { KeyPinStore } from '~/lib/keyPinStore'
import { createLogger } from '~/lib/logger'
import { metadataCrypto } from '~/lib/metadataCryptoClient'
import { createExponentialBackoff } from '~/lib/retry'
import { workerKeyBundleFromWire } from '~/lib/workerKeyBundle'

const log = createLogger('accountKeyring')

// ---------------------------------------------------------------------------
// The account metadata keys of this browser
//
// The Hub stores only sealed workspace titles. This store holds the keys that seal and
// open them, and it opens the titles for every surface that shows one.
//
// The Hub states which key is current, in its HEAD: an epoch and a fingerprint. Nothing
// else has a state of its own:
//
// - A keyring only grows. The epoch and the fingerprint together identify a key, so an
//   unused key and a key that lost a race do no harm.
// - Any key of an epoch opens a title. Only the key of the head seals one.
// - A new key is on disk before the Hub hears of it. So this browser holds each key that
//   the Hub can have accepted, whatever happens to the answer.
//
// The CLI follows the same rules in `backend/internal/cli/control/accountkey.go`.
// ---------------------------------------------------------------------------

/** One question to a Worker. A Worker that hangs must not hold back the locked state for long. */
const ASK_TIMEOUT_MS = 10_000

/** The backoff of the Worker streams, for a Worker that will have the key soon. */
const ASK_BACKOFF = { initialMs: 1000, maxMs: 30_000 }

/** The Hub did not answer. Its next event reads the head again also, so this gives up at some point. */
const HEAD_BACKOFF = { initialMs: 1000, maxMs: 30_000, maxAttempts: 8 }

/** The title of a workspace as this browser can show it. */
export type WorkspaceTitle
  = | { readonly kind: 'open', readonly title: string }
    /** The browser opens the title now, or a Worker can still send the key. */
    | { readonly kind: 'opening' }
    /** No key of this browser opens the title. */
    | { readonly kind: 'locked' }

const NO_WORKERS: ReadonlySet<string> = new Set()

const OPENING: WorkspaceTitle = { kind: 'opening' }
const LOCKED: WorkspaceTitle = { kind: 'locked' }

/**
 * What this browser can do with the titles.
 *
 * - `unknown`: the Hub or the online Workers did not answer yet.
 * - `none`: the account has no key. The first title creates it.
 * - `current`: the browser has the key of the head, so it opens and seals titles.
 * - `older`: the browser has only older keys. It opens old titles and seals none.
 * - `locked`: the browser has no key.
 */
export type KeyringAccess = 'unknown' | 'none' | 'current' | 'older' | 'locked'

export class LockedKeyringError extends Error {
  constructor() {
    super('This device does not have the current key of your workspace titles. Start one of your Workers, or import your Recovery Key.')
    this.name = 'LockedKeyringError'
  }
}

interface TitleEntry {
  /** The envelope that this entry answers for. */
  sealedMeta: Uint8Array
  /** Null when no key opened the envelope. */
  title: string | null
  /** How many keys the browser tried. More keys are a reason to try again. */
  keyCount: number
}

/** Everything that belongs to one signed-in account. A change of the account ends it. */
interface Session {
  readonly account: StorageAccount
  readonly userId: string
  ended: boolean
  /** The Workers without an envelope of the head, as the Hub listed them. */
  workersWithoutKey: ReadonlySet<string>
  /** Orders the answers about the head by the start of their requests, so an older one cannot replace a newer one. */
  headReads: number
  appliedHeadRead: number
  /**
   * The Workers that can lack an older key, although they have the key of the head. The Hub
   * does not know it, because an envelope states only the epoch of its newest key.
   */
  workersWithoutOlderKey: ReadonlySet<string> | 'all'
  /** Counts the events that call `refresh`. */
  events: number
  /** The last event that the head of the Hub answered. A repeated read can answer it later. */
  answeredEvent: number
  /**
   * The last event whose rotation began, or found no Worker for the key. An event begins at most
   * one rotation, because each attempt stores a new key.
   */
  rotationEvent: number
  running: Promise<void> | undefined
  again: boolean
  opening: Promise<void>
  /** The locked envelopes for which the browser asked the online Workers. */
  readonly askedEnvelopes: Set<string>
  readonly askBackoff: ReturnType<typeof createExponentialBackoff<string>>
  readonly headBackoff: ReturnType<typeof createExponentialBackoff<string>>
}

export interface AccountKeyringDeps {
  /** The storage account of the signed-in user, or null. */
  storageAccount: () => StorageAccount | null
  userId: () => string | null | undefined
  /** The active Workers of the user. */
  workers: () => readonly Worker[]
  workersLoaded: () => boolean
  /** The loaded workspaces, whose titles this store opens. */
  workspaces: () => readonly Workspace[]
}

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a === b || (a.length === b.length && a.every((byte, i) => byte === b[i]))
}

function sameKey(a: StoredAccountKey, b: StoredAccountKey): boolean {
  return a.epoch === b.epoch && sameBytes(a.material, b.material)
}

function isUsableKey(key: StoredAccountKey): boolean {
  return key.epoch > 0 && key.material.length === METADATA_SEAL_KEY_SIZE
}

function isKeyOf(head: AccountKeyHead, key: FingerprintedKey): boolean {
  return key.epoch === head.currentEpoch && key.fingerprint === head.keyFingerprint
}

/** The keys that may leave this browser. A key above the head never won, and a later rotation could otherwise reuse it. */
function keysUpTo(keys: readonly FingerprintedKey[], epoch: number): StoredAccountKey[] {
  return keys.filter(key => key.epoch <= epoch).map(({ epoch, material }) => ({ epoch, material }))
}

export function createAccountKeyringStore(deps: AccountKeyringDeps) {
  /** Undefined until the Hub answered. Null when the account has no key yet. */
  const [head, setHead] = createSignal<AccountKeyHead | null | undefined>()
  /** Undefined until the browser read its own keys. */
  const [keys, setKeys] = createSignal<readonly FingerprintedKey[] | undefined>()
  const [downloadedFingerprint, setDownloadedFingerprint] = createSignal<string | undefined>()
  /** Whether the online Workers had their first chance to send the key that this browser lacks. */
  const [answered, setAnswered] = createSignal(false)
  const [titles, setTitles] = createStore<Record<string, TitleEntry>>({})

  // A store of its own, which refuses a changed Worker key without a prompt. The envelope
  // can wait: the user reviews the changed key when the app opens a channel to the Worker.
  const pins = new KeyPinStore({ confirmKeyPin: () => Promise.resolve('reject') })

  let session: Session | undefined

  const currentKey = createMemo(() => {
    const current = head()
    return current
      ? keys()?.find(key => isKeyOf(current, key))
      : undefined
  })

  const access = createMemo<KeyringAccess>(() => {
    const current = head()
    const held = keys()
    if (current === undefined || held === undefined)
      return 'unknown'
    if (current === null)
      return 'none'
    if (currentKey())
      return 'current'
    if (!answered())
      return 'unknown'
    return held.some(key => key.epoch <= current.currentEpoch)
      ? 'older'
      : 'locked'
  })

  function requireSession(): Session {
    if (!session)
      throw new Error('Sign in before you change a workspace title.')
    return session
  }

  function assertLive(s: Session): void {
    if (s.ended)
      throw new Error('The account changed.')
  }

  // ---- The keyring of the browser ----

  /** Show the keys of a row. A row that arrives late cannot remove a newer key, because a keyring only grows. */
  async function adoptRow(s: Session, row: AccountKeyringRow): Promise<void> {
    const known = untrack(keys) ?? []
    const added = row.keys.filter(key => !known.some(other => sameKey(key, other)))
    const fingerprints = added.length === 0
      ? []
      : await metadataCrypto('fingerprints', { keys: added })
    assertLive(s)
    batch(() => {
      setKeys((previous = []) => {
        const next = added
          .map((key, i) => ({ epoch: key.epoch, material: key.material, fingerprint: fingerprints[i]! }))
          .filter(key => !previous.some(other => other.epoch === key.epoch && other.fingerprint === key.fingerprint))
        return next.length === 0
          ? previous
          : [...previous, ...next].sort((a, b) => a.epoch - b.epoch)
      })
      setDownloadedFingerprint(row.downloadedFingerprint)
    })
  }

  async function loadRow(s: Session): Promise<void> {
    await adoptRow(s, await readAccountKeyring(s.account))
  }

  /** Store the keys that the browser lacks, and report whether there was one. */
  async function mergeKeys(s: Session, found: readonly StoredAccountKey[]): Promise<boolean> {
    const usable = found.filter(isUsableKey).map(key => ({ epoch: key.epoch, material: ownedBytes(key.material) }))
    if (usable.length === 0)
      return false
    const hadCurrentKey = untrack(currentKey) !== undefined
    let added: StoredAccountKey[] = []
    const row = await updateAccountKeyring(s.account, (stored) => {
      added = []
      for (const key of usable) {
        if (![...stored.keys, ...added].some(other => sameKey(key, other)))
          added.push(key)
      }
      return added.length === 0
        ? stored
        : { ...stored, keys: [...stored.keys, ...added].sort((a, b) => a.epoch - b.epoch) }
    })
    await adoptRow(s, row)
    const current = untrack(head)
    // The Workers have the key of the head, but not this older one. The CLI, the agents, and
    // the other devices read the old titles only when a Worker passes it on.
    if (hadCurrentKey && current && added.some(key => key.epoch <= current.currentEpoch))
      s.workersWithoutOlderKey = 'all'
    return added.length > 0
  }

  // ---- The head ----

  function showHead(next: AccountKeyHead | null): void {
    const hadCurrentKey = untrack(currentKey) !== undefined
    batch(() => {
      setHead(next)
      // Another device created this key, so the Workers get a new chance to send it. A browser
      // that lacked the earlier key also stays locked in the meantime.
      if (hadCurrentKey && lacksCurrentKey())
        setAnswered(false)
    })
  }

  async function readHead(s: Session): Promise<AccountKeyHead | null> {
    const read = ++s.headReads
    const response = await accountKeyClient.getAccountKeyHead({})
    assertLive(s)
    if (read >= s.appliedHeadRead) {
      s.appliedHeadRead = read
      s.workersWithoutKey = new Set(response.workerIdsWithoutKey)
      showHead(response.head ?? null)
    }
    return response.head ?? null
  }

  /** The head that this browser created. The Hub can have answered a question before it, or already have a later one. */
  function applyCreatedHead(s: Session, created: AccountKeyHead, recipients: readonly KeyringRecipient[]): void {
    // Every question that started before this answer can have an answer from before the commit.
    s.appliedHeadRead = ++s.headReads
    const present = untrack(head)
    if (present && present.currentEpoch > created.currentEpoch)
      return
    s.workersWithoutKey = new Set(activeWorkerIds().filter(id => !recipients.some(recipient => recipient.workerId === id)))
    showHead(created)
  }

  // ---- Questions to the Workers ----

  function onlineWorkerIds(): string[] {
    return untrack(deps.workers).filter(worker => worker.online).map(worker => worker.id)
  }

  function lacksCurrentKey(): boolean {
    return Boolean(untrack(head)) && untrack(currentKey) === undefined
  }

  async function lacksAnyKey(s: Session): Promise<boolean> {
    if (lacksCurrentKey())
      return true
    await openTitles(s)
    return untrack(deps.workspaces).some(workspace => titles[workspace.id]?.title === null)
  }

  /** Ask one Worker for its keyring, and ask again later when it can have a key soon. */
  async function askWorker(s: Session, workerId: string): Promise<void> {
    let syncing = false
    try {
      const response = await workerPrivate.getAccountKeyring(workerId, {}, { timeoutMs: ASK_TIMEOUT_MS })
      assertLive(s)
      syncing = response.syncing
      await mergeKeys(s, (response.keyring?.keys ?? []).map(key => ({ epoch: key.epoch, material: key.keyMaterial })))
    }
    catch (error) {
      if (s.ended)
        return
      log.debug('a Worker returned no account keys', { workerId, error })
    }
    const comesSoon = syncing || (lacksCurrentKey() && !s.workersWithoutKey.has(workerId))
    if (!comesSoon || !await lacksAnyKey(s)) {
      s.askBackoff.reset(workerId)
      return
    }
    if (!s.ended)
      s.askBackoff.schedule(workerId, () => void askAgain(s, workerId))
  }

  async function askAgain(s: Session, workerId: string): Promise<void> {
    try {
      if (s.ended || !onlineWorkerIds().includes(workerId) || !await lacksAnyKey(s)) {
        s.askBackoff.reset(workerId)
        return
      }
      await askWorker(s, workerId)
      await passKeysOn(s)
    }
    catch (error) {
      if (!s.ended)
        log.debug('a repeated question for the account keys failed', { workerId, error })
    }
  }

  // ---- Sealing the keyring to Workers ----

  /** The public keys of a Worker when they match its pin. The first contact stores the pin. */
  async function trustedRecipient(s: Session, workerId: string): Promise<KeyringRecipient | undefined> {
    try {
      const { publicKeys } = await workerClient.getWorkerPublicKeys({ workerId })
      const recipientKeys = workerKeyBundleFromWire(workerId, publicKeys)
      const pin = await pins.resolve(workerId, recipientKeys, { accountId: s.account })
      await pin.commit()
      return {
        workerId,
        keys: {
          p521PublicKey: ownedBytes(recipientKeys.p521PublicKey),
          mlkemPublicKey: ownedBytes(recipientKeys.mlkemPublicKey),
          slhdsaPublicKey: ownedBytes(recipientKeys.slhdsaPublicKey),
        },
      }
    }
    catch (error) {
      log.debug('the account keyring skips a Worker', { workerId, error })
      return undefined
    }
  }

  async function trustedRecipients(s: Session, workerIds: Iterable<string>): Promise<KeyringRecipient[]> {
    const recipients = await Promise.all([...workerIds].map(id => trustedRecipient(s, id)))
    assertLive(s)
    return recipients.filter(recipient => recipient !== undefined)
  }

  function activeWorkerIds(): string[] {
    return untrack(deps.workers).map(worker => worker.id)
  }

  /** Seal the keyring to each Worker that lacks a key of it. Only a browser with the key of the head can do it. */
  async function sealKeyringToWorkers(s: Session): Promise<void> {
    const current = untrack(head)
    if (!current || !untrack(currentKey))
      return
    const marked = s.workersWithoutOlderKey
    const withoutOlderKey = marked === 'all'
      ? activeWorkerIds()
      : [...marked]
    const workerIds = new Set([...s.workersWithoutKey, ...withoutOlderKey])
    if (workerIds.size === 0)
      return
    // A key that arrives during this call marks the Workers again.
    s.workersWithoutOlderKey = NO_WORKERS
    let stillMarked = marked
    try {
      const recipients = await trustedRecipients(s, workerIds)
      if (recipients.length === 0)
        return
      const envelopes = await metadataCrypto('sealKeyring', { keys: keysUpTo(untrack(keys) ?? [], current.currentEpoch), recipients })
      assertLive(s)
      await accountKeyClient.putWorkerSealedAccountKeys({
        expectedEpoch: current.currentEpoch,
        expectedKeyFingerprint: current.keyFingerprint,
        workerKeys: envelopes,
      })
      assertLive(s)
      const reached = new Set(recipients.map(recipient => recipient.workerId))
      s.workersWithoutKey = new Set([...s.workersWithoutKey].filter(id => !reached.has(id)))
      // Before the browser has the Worker list, "all" can mean more Workers than these.
      if (marked !== 'all' || untrack(deps.workersLoaded))
        stillMarked = new Set(withoutOlderKey.filter(id => !reached.has(id)))
    }
    finally {
      if (s.workersWithoutOlderKey === NO_WORKERS)
        s.workersWithoutOlderKey = stillMarked
    }
  }

  /**
   * Create the next epoch when the Hub asks for it, which it does after somebody removed a
   * Worker. Without a Worker that can receive the new key, no other device could get it, so
   * the rotation then waits for the next event. It also waits after a failure, because a timer
   * that repeats it would store one more key each time.
   */
  async function rotateIfRequired(s: Session): Promise<void> {
    const current = untrack(head)
    if (!current?.rotationRequired || !untrack(currentKey) || s.rotationEvent === s.answeredEvent)
      return
    s.rotationEvent = s.answeredEvent
    const recipients = await trustedRecipients(s, activeWorkerIds())
    if (recipients.length > 0)
      await advance(s, current, recipients)
  }

  /**
   * Rotate when the Hub asks for it, and give the keyring to the Workers that lack a key of it.
   * After a failed rotation, the present key still works, so the Workers get it. The error of
   * the rotation goes to the caller.
   */
  async function passKeysOn(s: Session): Promise<void> {
    try {
      await rotateIfRequired(s)
    }
    catch (error) {
      if (!s.ended) {
        await sealKeyringToWorkers(s).catch((sealError: unknown) =>
          log.debug('the Workers did not get the account keyring after a failed rotation', { error: sealError }))
      }
      throw error
    }
    await sealKeyringToWorkers(s)
  }

  /**
   * Create the epoch after `expected`, and resolve the head that the Hub has then. The key is
   * on disk before the Hub hears of it. After a refusal or a lost answer, the head decides:
   * whoever created the new epoch, its key works. Nothing here repeats a call, because each
   * attempt stores a new key.
   */
  async function advance(
    s: Session,
    expected: AccountKeyHead | null,
    recipients: readonly KeyringRecipient[],
    startOver = false,
  ): Promise<AccountKeyHead> {
    const epoch = (expected?.currentEpoch ?? 0) + 1
    const created = await metadataCrypto('newKey', { epoch })
    await mergeKeys(s, [created])
    const envelopes = recipients.length === 0
      ? []
      : await metadataCrypto('sealKeyring', { keys: keysUpTo(untrack(keys) ?? [], epoch), recipients })
    assertLive(s)
    try {
      const response = await accountKeyClient.advanceAccountKeyEpoch({
        expectedEpoch: expected?.currentEpoch ?? 0,
        expectedKeyFingerprint: expected?.keyFingerprint ?? '',
        keyFingerprint: created.fingerprint,
        workerKeys: envelopes,
        startOver,
      })
      assertLive(s)
      if (!response.head)
        throw new Error('The Hub did not confirm the new key.')
      applyCreatedHead(s, response.head, recipients)
      // The new envelopes hold every older key, and `workersWithoutKey` lists the other Workers.
      s.workersWithoutOlderKey = NO_WORKERS
      return response.head
    }
    catch (error) {
      assertLive(s)
      const now = await readHead(s).catch(() => undefined)
      if (now && (now.currentEpoch !== expected?.currentEpoch || now.keyFingerprint !== expected.keyFingerprint)) {
        // Another tab can have created it, and its key is in the shared row.
        await loadRow(s)
        if (lacksCurrentKey())
          void update()
        return now
      }
      throw error
    }
  }

  // ---- The events ----

  async function runPass(s: Session): Promise<void> {
    // An event that arrives during the read starts another pass, whose head is newer.
    const event = s.events
    try {
      await readHead(s)
      s.answeredEvent = event
      s.headBackoff.reset('')
    }
    catch (error) {
      if (!s.ended) {
        log.debug('cannot read the state of the account key', { error })
        s.headBackoff.schedule('', () => void update())
      }
    }
    assertLive(s)
    await loadRow(s)
    if (await lacksAnyKey(s)) {
      const locked = lockedEnvelopes()
      await Promise.all(onlineWorkerIds().map(id => askWorker(s, id)))
      for (const envelope of locked)
        s.askedEnvelopes.add(envelope)
    }
    assertLive(s)
    if (untrack(deps.workersLoaded))
      setAnswered(true)
    await passKeysOn(s)
  }

  /**
   * Read the head, get the keys that this browser lacks, and give the Workers the keys that
   * they lack. A call during a pass starts one more pass after it.
   */
  function update(): Promise<void> {
    const s = session
    if (!s)
      return Promise.resolve()
    if (s.running) {
      s.again = true
      return s.running
    }
    s.running = (async () => {
      do {
        s.again = false
        try {
          await runPass(s)
        }
        catch (error) {
          if (s.ended)
            break
          log.warn('the account keyring is not up to date', error)
          // Storage that does not answer gives no key. The titles are then locked, and not
          // on their way.
          batch(() => {
            setKeys((held = []) => held)
            if (untrack(deps.workersLoaded))
              setAnswered(true)
          })
        }
      } while (s.again && !s.ended)
      s.running = undefined
    })()
    return s.running
  }

  /**
   * Bring the keyring up to date after an event that can change the head or a Worker: the start
   * of the app, each bootstrap of the user events, each change of the Worker list, and each
   * change of the keyring that the Hub announces. Only these events begin a rotation, so every
   * other reason for a pass calls `update`.
   */
  function refresh(): Promise<void> {
    if (session)
      session.events++
    return update()
  }

  // ---- The titles ----

  /** Open each loaded title that the browser did not try with its present keys. */
  async function openPendingTitles(s: Session): Promise<void> {
    const held = untrack(keys)
    if (s.ended || held === undefined)
      return
    const pending = untrack(deps.workspaces).filter((workspace) => {
      const entry = titles[workspace.id]
      return entry === undefined
        || !sameBytes(entry.sealedMeta, workspace.sealedMeta)
        || (entry.title === null && entry.keyCount !== held.length)
    }).map(workspace => ({ workspaceId: workspace.id, sealedMeta: ownedBytes(workspace.sealedMeta) }))
    if (pending.length === 0)
      return
    let opened: (string | null)[]
    try {
      opened = await metadataCrypto('openTitles', {
        keys: held.map(({ epoch, material }) => ({ epoch, material })),
        ownerUserId: s.userId,
        workspaces: pending,
      })
    }
    catch (error) {
      log.warn('cannot open the workspace titles', error)
      opened = pending.map(() => null)
    }
    if (s.ended)
      return
    setTitles(produce((entries) => {
      pending.forEach(({ workspaceId, sealedMeta }, i) => {
        entries[workspaceId] = { sealedMeta, title: opened[i] ?? null, keyCount: held.length }
      })
    }))
  }

  /** One request at a time, so a later answer always has at least the keys of an earlier one. */
  function openTitles(s: Session): Promise<void> {
    s.opening = s.opening.then(() => openPendingTitles(s))
    return s.opening
  }

  /** The loaded titles that no key opens. The revision changes with the envelope. */
  function lockedEnvelopes(): string[] {
    return untrack(() => deps.workspaces()
      .filter(workspace => titles[workspace.id]?.title === null)
      .map(workspace => `${workspace.id}:${workspace.revision}`))
  }

  function titleOf(workspace: Pick<Workspace, 'id' | 'sealedMeta'>): WorkspaceTitle {
    const entry = titles[workspace.id]
    if (entry === undefined)
      return OPENING
    // A new title of another device replaces the old one when it is open.
    if (entry.title !== null)
      return { kind: 'open', title: entry.title }
    return answered() && sameBytes(entry.sealedMeta, workspace.sealedMeta)
      ? LOCKED
      : OPENING
  }

  // ---- What the user does ----

  /** The key of the head, or the error that says how to get it. */
  function requireCurrentKey(): FingerprintedKey {
    const key = untrack(currentKey)
    if (!key) {
      // The question to the Hub can have shown a new key, which a pass then gets from the Workers.
      void update()
      throw new LockedKeyringError()
    }
    return key
  }

  async function ensureKeyring(s: Session): Promise<FingerprintedKey> {
    const now = await readHead(s)
    await loadRow(s)
    if (now === null)
      await advance(s, null, await trustedRecipients(s, activeWorkerIds()))
    if (!untrack(currentKey))
      await Promise.all(onlineWorkerIds().map(id => askWorker(s, id)))
    assertLive(s)
    return requireCurrentKey()
  }

  /**
   * Seal a title with the key of the head. The first title of an account creates its key.
   * It rejects with a LockedKeyringError when this browser cannot get the current key.
   */
  async function sealTitle(workspaceId: string, title: string): Promise<Uint8Array> {
    const s = requireSession()
    const key = await ensureKeyring(s)
    const sealedMeta = await metadataCrypto('sealTitle', {
      key: { epoch: key.epoch, material: key.material },
      ownerUserId: s.userId,
      workspaceId,
      title,
    })
    assertLive(s)
    return sealedMeta
  }

  /** The title of a workspace that the lists do not hold yet, or null when no key opens it. */
  async function openTitle(workspace: Pick<Workspace, 'id' | 'sealedMeta'>): Promise<string | null> {
    const s = requireSession()
    const [title] = await metadataCrypto('openTitles', {
      keys: (untrack(keys) ?? []).map(({ epoch, material }) => ({ epoch, material })),
      ownerUserId: s.userId,
      workspaces: [{ workspaceId: workspace.id, sealedMeta: ownedBytes(workspace.sealedMeta) }],
    })
    assertLive(s)
    return title ?? null
  }

  /** Show `title` for a workspace whose envelope this browser sealed itself. */
  function rememberTitle(workspaceId: string, sealedMeta: Uint8Array, title: string): void {
    setTitles(workspaceId, { sealedMeta, title, keyCount: untrack(keys)?.length ?? 0 })
  }

  /** The Recovery Key, which holds every key up to the head. */
  async function exportRecoveryKey(): Promise<string> {
    const s = requireSession()
    const now = await readHead(s)
    await loadRow(s)
    if (now === null)
      throw new Error('Your account gets its Recovery Key with its first workspace.')
    requireCurrentKey()
    const text = await metadataCrypto('formatRecoveryKey', { keys: keysUpTo(untrack(keys) ?? [], now.currentEpoch) })
    assertLive(s)
    await adoptRow(s, await updateAccountKeyring(s.account, stored => ({ ...stored, downloadedFingerprint: now.keyFingerprint })))
    return text
  }

  /**
   * Add the keys of a Recovery Key. `older` is true when the browser still lacks the key of
   * the head, so it opens only the titles that an older key sealed.
   */
  async function importRecoveryKey(text: string): Promise<{ older: boolean }> {
    const s = requireSession()
    const found = await metadataCrypto('parseRecoveryKey', { text })
    assertLive(s)
    await mergeKeys(s, found)
    await update()
    assertLive(s)
    return { older: lacksCurrentKey() }
  }

  /** Create a new line of keys, although this browser cannot open the titles of the old one. */
  async function startOver(): Promise<void> {
    const s = requireSession()
    const now = await readHead(s)
    await loadRow(s)
    await advance(s, now, await trustedRecipients(s, activeWorkerIds()), now !== null)
    requireCurrentKey()
  }

  // ---- The account ----

  function endSession(): void {
    if (!session)
      return
    session.ended = true
    session.askBackoff.cancelAll()
    session.headBackoff.cancelAll()
    session = undefined
  }
  onCleanup(endSession)

  createComputed(() => {
    const account = deps.storageAccount()
    const userId = deps.userId()
    endSession()
    batch(() => {
      setHead(undefined)
      setKeys(undefined)
      setDownloadedFingerprint(undefined)
      setAnswered(false)
      setTitles(reconcile({}))
    })
    if (!account || !userId)
      return
    session = {
      account,
      userId,
      ended: false,
      workersWithoutKey: new Set(),
      headReads: 0,
      appliedHeadRead: 0,
      workersWithoutOlderKey: NO_WORKERS,
      events: 0,
      answeredEvent: 0,
      rotationEvent: 0,
      running: undefined,
      again: false,
      opening: Promise.resolve(),
      askedEnvelopes: new Set(),
      askBackoff: createExponentialBackoff<string>(ASK_BACKOFF),
      headBackoff: createExponentialBackoff<string>(HEAD_BACKOFF),
    }
    void refresh()
  })

  // A change of the Worker list, and not of anything else that a Worker row holds.
  const workerListKey = createMemo(() => deps.workers()
    .map(worker => `${worker.id}:${worker.online}`)
    .sort()
    .join('\n') + String(deps.workersLoaded()))
  createEffect(on(workerListKey, () => void refresh(), { defer: true }))

  createEffect(() => {
    const held = keys()
    const envelopes = deps.workspaces().map(workspace => workspace.sealedMeta)
    const s = session
    if (!s || held === undefined || envelopes.length === 0)
      return
    void openTitles(s).then(() => {
      // A title that arrives after the last event, for example from the archive, can need a
      // key that nobody asked for yet.
      if (!s.ended && lockedEnvelopes().some(envelope => !s.askedEnvelopes.has(envelope)))
        void update()
    })
  })

  return {
    access,
    /** Whether a new workspace and a rename can seal a title. An unknown state lets the user try. */
    canSeal: () => access() !== 'locked' && access() !== 'older',
    /** Whether the Recovery Key that the user downloaded lacks the current key. */
    recoveryKeyOutdated: () => {
      const current = head()
      const downloaded = downloadedFingerprint()
      return Boolean(current) && downloaded !== undefined && downloaded !== current?.keyFingerprint
    },
    titleOf,
    refresh,
    sealTitle,
    openTitle,
    rememberTitle,
    exportRecoveryKey,
    importRecoveryKey,
    startOver,
  }
}

export type AccountKeyringStore = ReturnType<typeof createAccountKeyringStore>

const [providedKeyring, setProvidedKeyring] = createSignal<AccountKeyringStore>()

/** The store of the open app shell. The settings dialog renders outside the shell, so a context cannot reach it. */
export const accountKeyring = providedKeyring

/** Make `store` the one that `accountKeyring` returns, until the owner of this call ends. */
export function provideAccountKeyring(store: AccountKeyringStore): void {
  setProvidedKeyring(store)
  onCleanup(() => setProvidedKeyring(present => (present === store
    ? undefined
    : present)))
}

/** What the lists and the commands of the workspaces need of the store. */
export type WorkspaceTitles = Pick<AccountKeyringStore, 'access' | 'canSeal' | 'titleOf' | 'sealTitle' | 'openTitle' | 'rememberTitle'>
