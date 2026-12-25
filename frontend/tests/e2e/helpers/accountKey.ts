import type { MetadataKey } from '../../../src/lib/metadataCrypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { create, fromJson, toJson } from '@bufbuild/protobuf'
import {
  AdvanceAccountKeyEpochRequestSchema,
  AdvanceAccountKeyEpochResponseSchema,
  GetAccountKeyHeadResponseSchema,
  PutWorkerSealedAccountKeysRequestSchema,
} from '../../../src/generated/proto/leapmux/v1/account_key_pb'
import { GetWorkerPublicKeysResponseSchema } from '../../../src/generated/proto/leapmux/v1/worker_pb'
import { WorkerPrivateService } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { formatRecoveryKey, keyFingerprint, newMetadataKey, sealKeyring, sealWorkspaceTitle } from '../../../src/lib/metadataCrypto'
import { sleep } from '../../../src/lib/sleep'
import { workerKeyBundleFromWire } from '../../../src/lib/workerKeyBundle'
import { API_POLL_INTERVAL_MS, callHub, getTestChannel, getUserId, listOnlineWorkerIDsViaAPI, listWorkersViaAPI } from './api'

// The suite is one more device of the user. It holds the key of the workspace titles, and it
// gives the key to each Worker, so a browser of the test gets it from a Worker as it does in
// production.

/** The keys of each account, by hub and user. */
const keyrings = new Map<string, MetadataKey[]>()

/**
 * The file that keeps the keys. Playwright starts a new process after a failed test, and the
 * new process then needs the keys again. An account without a Worker has no other holder.
 */
function keyFile(): string | undefined {
  return process.env.E2E_STATE_PATH && join(dirname(process.env.E2E_STATE_PATH), 'account-keys.json')
}

type StoredKeys = Record<string, Array<{ epoch: number, material: string }>>

function readKeyFile(): StoredKeys {
  const file = keyFile()
  return file && existsSync(file)
    ? JSON.parse(readFileSync(file, 'utf8')) as StoredKeys
    : {}
}

/** The time in which a Worker opens the envelope of a new key. */
const KEY_ARRIVAL_TIMEOUT_MS = 15_000

interface Account {
  hubUrl: string
  cookie: string
  userId: string
}

function keysOf({ hubUrl, userId }: Account): MetadataKey[] {
  const id = JSON.stringify([hubUrl, userId])
  const keys = keyrings.get(id)
    ?? (readKeyFile()[id] ?? []).map(({ epoch, material }) => ({ epoch, material: new Uint8Array(Buffer.from(material, 'base64')) }))
  keyrings.set(id, keys)
  return keys
}

function holdKey(account: Account, key: MetadataKey): void {
  const keys = keysOf(account)
  keys.push(key)
  const file = keyFile()
  if (!file)
    return
  const id = JSON.stringify([account.hubUrl, account.userId])
  const stored = keys.map(({ epoch, material }) => ({ epoch, material: Buffer.from(material).toString('base64') }))
  writeFileSync(file, JSON.stringify({ ...readKeyFile(), [id]: stored }), { mode: 0o600 })
}

async function readHead({ hubUrl, cookie }: Account) {
  return fromJson(GetAccountKeyHeadResponseSchema, await callHub(
    hubUrl,
    'AccountKeyService/GetAccountKeyHead',
    {},
    { cookie, operation: 'readHead' },
  ))
}

async function sealToWorkers(account: Account, workerIds: readonly string[], keys: readonly MetadataKey[]) {
  return Promise.all(workerIds.map(async (workerId) => {
    const { publicKeys } = fromJson(GetWorkerPublicKeysResponseSchema, await callHub(
      account.hubUrl,
      'WorkerManagementService/GetWorkerPublicKeys',
      { workerId },
      { cookie: account.cookie, operation: `sealToWorkers(${workerId})` },
    ))
    return { workerId, sealedKeyring: sealKeyring(keys, workerKeyBundleFromWire(workerId, publicKeys), workerId) }
  }))
}

/** Create the first key of an account, and give it to every Worker. */
async function createFirstKey(account: Account): Promise<MetadataKey> {
  const key = newMetadataKey(1)
  const workerIds = (await listWorkersViaAPI(account.hubUrl, account.cookie)).map(worker => worker.id)
  fromJson(AdvanceAccountKeyEpochResponseSchema, await callHub(
    account.hubUrl,
    'AccountKeyService/AdvanceAccountKeyEpoch',
    toJson(AdvanceAccountKeyEpochRequestSchema, create(AdvanceAccountKeyEpochRequestSchema, {
      keyFingerprint: keyFingerprint(key),
      workerKeys: await sealToWorkers(account, workerIds, [key]),
    })),
    { cookie: account.cookie, operation: 'createFirstKey' },
  ))
  return key
}

/** Add the keys of every online Worker to the ones that the suite holds. */
async function askWorkers(account: Account): Promise<void> {
  const channel = await getTestChannel(account.hubUrl, account.cookie)
  const held = keysOf(account)
  for (const workerId of await listOnlineWorkerIDsViaAPI(account.hubUrl, account.cookie)) {
    const { keyring } = await channel.callWorker(workerId, WorkerPrivateService.method.getAccountKeyring, {})
    for (const { epoch, keyMaterial } of keyring?.keys ?? []) {
      const key = { epoch, material: keyMaterial }
      if (!held.some(other => keyFingerprint(other) === keyFingerprint(key)))
        holdKey(account, key)
    }
  }
}

/** The current key of an account. The first call for an account without one creates it. */
async function currentKey(account: Account): Promise<MetadataKey> {
  const held = keysOf(account)
  const deadline = Date.now() + KEY_ARRIVAL_TIMEOUT_MS
  while (true) {
    const { head, workerIdsWithoutKey } = await readHead(account)
    if (!head) {
      holdKey(account, await createFirstKey(account))
      continue
    }
    const key = held.find(candidate => candidate.epoch === head.currentEpoch && keyFingerprint(candidate) === head.keyFingerprint)
    if (key) {
      if (workerIdsWithoutKey.length > 0) {
        await callHub(
          account.hubUrl,
          'AccountKeyService/PutWorkerSealedAccountKeys',
          toJson(PutWorkerSealedAccountKeysRequestSchema, create(PutWorkerSealedAccountKeysRequestSchema, {
            expectedEpoch: head.currentEpoch,
            expectedKeyFingerprint: head.keyFingerprint,
            workerKeys: await sealToWorkers(account, workerIdsWithoutKey, held.filter(candidate => candidate.epoch <= head.currentEpoch)),
          })),
          { cookie: account.cookie, operation: 'currentKey' },
        )
      }
      return key
    }
    if (Date.now() > deadline)
      throw new Error(`No online Worker has key ${head.currentEpoch} of the account within ${KEY_ARRIVAL_TIMEOUT_MS}ms.`)
    // A browser of the test created the key.
    await askWorkers(account)
    if (!held.some(candidate => keyFingerprint(candidate) === head.keyFingerprint))
      await sleep(API_POLL_INTERVAL_MS)
  }
}

/** Seal a workspace title as a device of the user does, and return it in the form of the Hub's JSON. */
export async function sealTitleViaAPI(hubUrl: string, cookie: string, workspaceId: string, title: string): Promise<string> {
  const userId = await getUserId(hubUrl, cookie)
  const key = await currentKey({ hubUrl, cookie, userId })
  return Buffer.from(sealWorkspaceTitle(key, userId, workspaceId, title)).toString('base64')
}

/** The Recovery Key of an account, for a browser that can reach no Worker. */
export async function recoveryKeyViaAPI(hubUrl: string, cookie: string): Promise<string> {
  const account = { hubUrl, cookie, userId: await getUserId(hubUrl, cookie) }
  const { epoch } = await currentKey(account)
  return formatRecoveryKey(keysOf(account).filter(key => key.epoch <= epoch))
}
