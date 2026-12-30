import type { MessageInitShape } from '@bufbuild/protobuf'
import type { GitSetupSchema } from '../../../src/generated/proto/leapmux/v1/git_pb'
// ──────────────────────────────────────────────
// API helpers for setting up test prerequisites
// ──────────────────────────────────────────────

import type { ChannelManager } from '../../../src/lib/channel'
import type { ProviderWorkingDir } from './providerWorkingDir'
import { execFile } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { promisify } from 'node:util'
import { create, fromJson } from '@bufbuild/protobuf'
import { OPTION_ID_MODEL } from '../../../src/components/chat/settingsGroups'
import { SESSION_COOKIE_NAME } from '../../../src/generated/contracts/headers'
import { MAX_PAGE_LIMIT } from '../../../src/generated/contracts/pagination'
import { AgentForkSourceSchema, AgentProvider, PermissionPresetKind, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { TabInsertion } from '../../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerPrivateService } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { WorkerTabService } from '../../../src/generated/proto/leapmux/v1/worker_tab_pb'
import { DeleteWorkspaceResponseSchema } from '../../../src/generated/proto/leapmux/v1/workspace_pb'
import { isObject } from '../../../src/lib/jsonPick'
import { sleep } from '../../../src/lib/sleep'
import { generateId } from '../../../src/lib/sync/id'
import { solveCaptchaViaAPI } from './altcha'
import { finishCleanup } from './cleanup'
import { createTestChannelManager } from './e2e-channel'
import { authedHeaders, fetchHub } from './hubTransport'

/**
 * Poll interval for API readiness checks.
 * Each check makes an HTTP request. Agent checks also make an encrypted worker request.
 * These operations can take seconds. Polling every 25ms could add about 2,400 requests during a 30-second wait.
 * A 150ms interval reduces request volume while retaining less delay than the previous fixed waits of 200–500ms.
 */
export const API_POLL_INTERVAL_MS = 150

// ---- Encrypted channel cache ----
// Keep one ChannelManager for each hubUrl and cookie pair. Reuse it instead of repeating the handshake for every API call.

const channelManagers = new Map<string, Promise<ChannelManager>>()

export async function getTestChannel(hubUrl: string, cookie: string): Promise<ChannelManager> {
  const key = JSON.stringify([hubUrl, cookie])
  let pending = channelManagers.get(key)
  if (!pending) {
    pending = createTestChannelManager(hubUrl, cookie, () => getUserId(hubUrl, cookie)).catch((error: unknown) => {
      if (channelManagers.get(key) === pending)
        channelManagers.delete(key)
      throw error
    })
    channelManagers.set(key, pending)
  }
  return pending
}

/** Close this hub's cached channels, including an initialization that still runs. */
export async function closeTestChannels(hubUrl: string): Promise<void> {
  const pending = [
    ...channelManagers.entries(),
  ].filter(([key]) => JSON.parse(key)[0] === hubUrl)
  for (const [key] of pending)
    channelManagers.delete(key)
  await finishCleanup(pending.map(([, channel]) => channel.then(manager => manager.closeAll(), () => {})))
}

// ---- Test admin fixture credentials ----
// The E2E setup creates the first administrator. These credentials match testutil.TestAdminUsername and TestAdminPassword.

export const TEST_ADMIN_USERNAME = 'admin'
export const TEST_ADMIN_PASSWORD = 'admin123'
export const TEST_ADMIN_DISPLAY_NAME = 'Admin'
export const TEST_NEWUSER_PASSWORD = 'password123'

// ---- Cookie helpers ----

/**
 * Extract the session cookie value from a Set-Cookie header.
 */
function extractSessionCookie(setCookieHeader: string | null): string {
  if (!setCookieHeader) {
    throw new Error('No Set-Cookie header in response')
  }
  // Set-Cookie: leapmux-session=<value>; Path=/; HttpOnly; ...
  for (const part of setCookieHeader.split(';')) {
    const trimmed = part.trim()
    if (trimmed.startsWith(`${SESSION_COOKIE_NAME}=`)) {
      return trimmed
    }
  }
  throw new Error(`Session cookie ${SESSION_COOKIE_NAME} not found in Set-Cookie: ${setCookieHeader}`)
}

// ---- Hub requests ----

/**
 * One RPC of the hub, as `<Service>/<Method>` in the `leapmux.v1` package.
 */
export type HubMethod = `${string}Service/${string}`

export interface HubRequestOptions {
  /** The session cookie. An RPC that needs no session, such as Login, omits it. */
  cookie?: string
  redirect?: RequestRedirect
  /** Abort the request. A caller with an optional signal passes it through as it is. */
  signal?: AbortSignal | undefined
  /** The helper and its arguments, which a transport failure states. The RPC alone does not tell which call failed. */
  operation?: string
}

/**
 * Send one Connect JSON request to a hub RPC and return the response, whatever its status.
 * Use it where the test reads a refusal or a response header. Use `callHub` where the test needs a successful answer.
 *
 * A request that never gets a response throws with the operation, the RPC, and the chain of causes. Node's fetch
 * states only "fetch failed", and the reason is in its causes. A request that its caller aborted throws its own abort
 * error, so the caller can tell the abort apart.
 */
export async function hubRequest(hubUrl: string, method: HubMethod, body: unknown, options: HubRequestOptions = {}): Promise<Response> {
  try {
    return await fetchHub(`${hubUrl}/leapmux.v1.${method}`, {
      method: 'POST',
      headers: options.cookie === undefined
        ? { 'Content-Type': 'application/json' }
        : authedHeaders(options.cookie),
      body: JSON.stringify(body),
      ...(options.redirect
        ? { redirect: options.redirect }
        : {}),
      ...(options.signal
        ? { signal: options.signal }
        : {}),
    })
  }
  catch (error) {
    if (options.signal?.aborted)
      throw error
    throw new Error(`${options.operation ?? 'hubRequest'} could not reach the hub (${method}): ${describeTransportFailure(error)}`, { cause: error })
  }
}

/**
 * State each error of a transport failure and its causes: the name, the code, and the message. The HTTP parser of
 * undici keeps the bytes that it refused in `data`, and the description states them, because those bytes tell what
 * answered in place of the hub.
 */
function describeTransportFailure(error: unknown): string {
  const parts: string[] = []
  const seen = new Set<unknown>()
  for (let current: unknown = error; current !== undefined && !seen.has(current); current = isObject(current)
    ? current.cause
    : undefined) {
    seen.add(current)
    if (!(current instanceof Error)) {
      parts.push(String(current))
      continue
    }
    const code = isObject(current) && typeof current.code === 'string'
      ? ` ${current.code}`
      : ''
    const data = isObject(current) && typeof current.data === 'string'
      ? `; the refused bytes: ${JSON.stringify(current.data.slice(0, 200))}`
      : ''
    parts.push(`${current.name}${code}: ${current.message}${data}`)
  }
  return parts.join('; ')
}

/**
 * The error of a hub call that reached the hub and that the hub refused.
 * A caller that polls tells it apart from a request that never reached the hub.
 */
class HubCallRefusedError extends Error {
  override readonly name = 'HubCallRefusedError'

  responseHeaders: Headers
  constructor(message: string, responseHeaders: Headers) {
    super(message)
    this.responseHeaders = responseHeaders
  }
}

/**
 * Throw for a refused hub response. The message holds the operation, the RPC, the status, and the body, because the
 * body holds the hub's reason. A status alone does not tell which setup step failed.
 */
async function requireHubOk(res: Response, method: HubMethod, operation: string): Promise<void> {
  if (!res.ok)
    throw new HubCallRefusedError(`${operation} failed: ${method} returned HTTP ${res.status}: ${await res.text()}`, res.headers)
}

/**
 * Call a hub RPC and return its JSON answer. A refused call throws, and the message states the hub's reason.
 * `operation` gives the helper and its arguments, so a failure tells which call of a test failed.
 */
export async function callHub<T>(
  hubUrl: string,
  method: HubMethod,
  body: unknown,
  options: HubRequestOptions & { operation: string },
): Promise<T> {
  const res = await hubRequest(hubUrl, method, body, options)
  await requireHubOk(res, method, options.operation)
  return await res.json() as T
}

/** How {@link pollHub} reads the hub. */
export interface HubPollOptions {
  /** The limit of the wait. */
  timeoutMs: number
  /** The pause between two reads. The default is {@link API_POLL_INTERVAL_MS}. */
  intervalMs?: number
  /** What the wait expected, which the timeout error states, such as `waitForEmailEnabled: no email support`. */
  failure: string
  /** End the wait at once, also during a read. */
  signal?: AbortSignal | undefined
}

/**
 * Read the hub until `accept` returns a value that is not undefined, and return that value.
 *
 * A refused read does not end the wait, because the hub can refuse one read while it settles. The last refusal is the
 * cause of the timeout error, and the message states it, so a hub that refuses every read states its reason. A read
 * that cannot reach the hub ends the wait at once, because such a hub does not settle. An abort of `signal` ends the
 * wait at once, also during a read.
 */
export async function pollHub<Answer, Value>(
  read: (signal: AbortSignal | undefined) => Promise<Answer>,
  accept: (answer: Answer) => Value | undefined,
  options: HubPollOptions,
): Promise<Value> {
  const { signal } = options
  const deadline = Date.now() + options.timeoutMs
  let lastRefusal: HubCallRefusedError | undefined
  while (true) {
    signal?.throwIfAborted()
    try {
      const answer = await read(signal)
      signal?.throwIfAborted()
      const value = accept(answer)
      if (value !== undefined)
        return value
    }
    catch (error) {
      signal?.throwIfAborted()
      if (!(error instanceof HubCallRefusedError))
        throw error
      lastRefusal = error
    }
    if (Date.now() >= deadline) {
      const refusal = lastRefusal
        ? `; the last refused read: ${lastRefusal.message}`
        : ''
      throw new Error(`${options.failure} within ${options.timeoutMs}ms${refusal}`, { cause: lastRefusal })
    }
    await sleep(options.intervalMs ?? API_POLL_INTERVAL_MS, signal)
  }
}

/** The Connect error of a refused hub response: its code, such as `unauthenticated`, and its message. */
export interface HubRefusal {
  code: string
  message: string
}

/**
 * Read the Connect error of a refused hub response.
 * A successful response, or a refusal whose body is not a Connect error, throws: a test that expects a refusal must
 * not pass on another failure, such as a proxy error page.
 */
export async function hubRefusal(res: Response): Promise<HubRefusal> {
  const text = await res.text()
  if (res.ok)
    throw new Error(`The hub accepted the request (HTTP ${res.status}), but the test expects a refusal: ${text}`)
  let body: unknown
  try {
    body = JSON.parse(text)
  }
  catch {
    body = null
  }
  if (!isObject(body) || typeof body.code !== 'string')
    throw new Error(`The refused hub response (HTTP ${res.status}) holds no Connect error: ${text}`)
  return {
    code: body.code,
    message: typeof body.message === 'string'
      ? body.message
      : '',
  }
}

// ---- Hub API helpers (Auth, Admin, Worker management) ----

/**
 * Send one Login request with a solved captcha, and return the response, whatever its status.
 * A test that expects a refused sign-in reads the refusal with `hubRefusal`. The captcha fields make the refusal come
 * from the credentials: a request with no captcha fields can fail on the captcha alone, whatever the password.
 */
export async function attemptLoginViaAPI(hubUrl: string, username: string, password: string): Promise<Response> {
  const captcha = await solveCaptchaViaAPI(hubUrl)
  return hubRequest(hubUrl, 'AuthService/Login', {
    username,
    password,
    captcha,
  }, { redirect: 'manual' })
}

/**
 * Sign in through the Connect API. Return the session cookie for later requests, such as "leapmux-session=abc123".
 */
export async function loginViaAPI(hubUrl: string, username: string, password: string): Promise<string> {
  const res = await attemptLoginViaAPI(hubUrl, username, password)
  await requireHubOk(res, 'AuthService/Login', 'loginViaAPI')
  return extractSessionCookie(res.headers.get('set-cookie'))
}

/**
 * Sign in as the test administrator with a session of its own, which no earlier step elevated.
 *
 * The suite shares one administrator session (`adminToken`) across the tests of a Playwright worker, and the suite
 * fixture elevates it, for two hours. A test that needs an unelevated session, or that elevates one and must not
 * leave the shared session in a state of its own, signs in for itself.
 */
export async function freshAdminSessionViaAPI(hubUrl: string): Promise<string> {
  const cookie = await loginViaAPI(hubUrl, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD)
  await dropElevationViaAPI(hubUrl, cookie)
  return cookie
}

/**
 * Drop the step-up window on a session. After A10 a sign-in starts a
 * five-minute window; tests that expect the step-up prompt must drop it.
 */
export async function dropElevationViaAPI(hubUrl: string, cookie: string): Promise<void> {
  await callHub(hubUrl, 'UserService/DropElevation', {}, { cookie, operation: 'dropElevationViaAPI' })
}

/** A session of its own for the test administrator, elevated with the password. See `freshAdminSessionViaAPI`. */
export async function elevatedAdminSessionViaAPI(hubUrl: string): Promise<string> {
  const cookie = await loginViaAPI(hubUrl, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD)
  await elevateSessionViaAPI(hubUrl, cookie, TEST_ADMIN_PASSWORD)
  return cookie
}

/** End the session of `cookie` on the hub. A refused logout throws, so a later step cannot run on a live session. */
export async function logoutViaAPI(hubUrl: string, cookie: string): Promise<void> {
  await callHub(hubUrl, 'AuthService/Logout', {}, { cookie, operation: 'logoutViaAPI' })
}

export interface ApiUser {
  id: string
  username: string
  displayName: string
  isAdmin: boolean
  email: string
}

/**
 * Get the full current-user payload via the Connect API.
 */
export async function getCurrentUser(hubUrl: string, cookie: string): Promise<ApiUser> {
  const data = await callHub<{ sessionReport?: { user?: ApiUser } }>(hubUrl, 'AuthService/GetCurrentUser', {}, { cookie, operation: 'getCurrentUser' })
  const user = data.sessionReport?.user
  if (!user)
    throw new Error('getCurrentUser: the GetCurrentUser reply carries no user')
  return user
}

/**
 * Get the user ID for the supplied session cookie through the Connect API.
 * Administrator status belongs to that session. The endpoint has no separate administrator lookup.
 */
export async function getUserId(hubUrl: string, cookie: string): Promise<string> {
  const id = (await getCurrentUser(hubUrl, cookie)).id
  if (!id) {
    throw new Error('getUserId: no user id in GetCurrentUser response')
  }
  return id
}

/**
 * Sign up a new user via the Connect API. Returns the session cookie string.
 */
export async function signUpViaAPI(
  hubUrl: string,
  username: string,
  password: string,
  displayName = '',
  email = '',
): Promise<string> {
  const captcha = await solveCaptchaViaAPI(hubUrl)
  const res = await hubRequest(hubUrl, 'AuthService/SignUp', {
    username,
    password,
    displayName,
    email,
    captcha,
  }, { redirect: 'manual' })
  await requireHubOk(res, 'AuthService/SignUp', 'signUpViaAPI')
  return extractSessionCookie(res.headers.get('set-cookie'))
}

/** One registered worker, as ListWorkers reports it. */
export interface WorkerSummary {
  id: string
  online: boolean
}

/**
 * The pages one listing reads before it fails. A cursor that never ends is a hub fault, and a helper that followed it
 * would hang the spec instead of failing it.
 */
const WORKER_MAX_PAGES = 100

/**
 * List the workers that `cookie` can see, in the hub's order, across every page. The one reader of ListWorkers: a
 * worker with no ID throws, an absent `workers` field reads as no worker, and an absent `page` ends the listing. Each
 * read asks for the hub's largest page, so a listing of a few workers is one round trip.
 */
export async function listWorkersViaAPI(hubUrl: string, cookie: string, signal?: AbortSignal): Promise<WorkerSummary[]> {
  const workers: WorkerSummary[] = []
  let cursor = ''
  for (let read = 0; read < WORKER_MAX_PAGES; read++) {
    const data = await callHub<{ workers?: Array<{ id?: string, online?: boolean }>, page?: { nextCursor?: string } }>(
      hubUrl,
      'WorkerManagementService/ListWorkers',
      {
        page: { limit: MAX_PAGE_LIMIT, cursor },
      },
      { cookie, signal, operation: 'listWorkersViaAPI' },
    )
    for (const worker of data.workers ?? []) {
      if (!worker.id)
        throw new Error('listWorkersViaAPI received a worker with no ID.')
      workers.push({ id: worker.id, online: worker.online === true })
    }
    const next = data.page?.nextCursor ?? ''
    if (next === '')
      return workers
    if (next === cursor)
      throw new Error(`listWorkersViaAPI received the same cursor twice: ${next}`)
    cursor = next
  }
  throw new Error(`listWorkersViaAPI read ${WORKER_MAX_PAGES} pages and the hub still reported more.`)
}

/**
 * Wait until the first listed worker is online, and return its ID.
 * The database stores the Worker before its bidirectional stream connects, so the first read can show it offline.
 */
export async function getWorkerId(hubUrl: string, cookie: string): Promise<string> {
  const deadline = Date.now() + 30_000
  while (true) {
    const first = (await listWorkersViaAPI(hubUrl, cookie))[0]
    if (first?.online)
      return first.id
    if (Date.now() >= deadline)
      throw new Error('Worker never came online within 30s')
    await sleep(API_POLL_INTERVAL_MS)
  }
}

/**
 * Deregister a worker via the Connect API. The Hub refuses to remove the only copy of the workspace titles and the
 * shared memory of an account without `acceptLastCopy`.
 */
export async function deregisterWorkerViaAPI(
  hubUrl: string,
  cookie: string,
  workerId: string,
  { acceptLastCopy = false }: { acceptLastCopy?: boolean } = {},
): Promise<void> {
  await callHub(hubUrl, 'WorkerManagementService/DeregisterWorker', { workerId, acceptLastCopy }, { cookie, operation: `deregisterWorkerViaAPI(${workerId})` })
}

/**
 * Enable signup through an administrator session.
 * A standalone Hub disables signup by default. Store signup_enabled before a second account registers, or signup returns failed_precondition.
 * Dev mode defaults to open signup only while no explicit setting exists.
 * The first account is exempt. A hub without users accepts its signup and makes it an administrator.
 */
export async function enableSignupViaAPI(hubUrl: string, cookie: string): Promise<void> {
  await updateSettingViaAPI(hubUrl, cookie, 'signup_enabled', 'true')
}

/**
 * Write one hub setting through an elevated administrator session. Elevate the session before this call.
 * partialJson is the public half of one UpdateSettings write. A scalar uses a JSON value. A structured setting uses an object
 * with only the changed fields.
 */
export async function updateSettingViaAPI(
  hubUrl: string,
  cookie: string,
  key: string,
  partialJson: string,
): Promise<void> {
  await callHub(hubUrl, 'AdminSettingsService/UpdateSettings', {
    writes: [
      { key, partialJson },
    ],
  }, { cookie, operation: `updateSettingViaAPI(${key})` })
}

export interface SmtpCaptureTarget {
  host: string
  port: number
}

/**
 * Point the Hub at a loopback relay for Simple Mail Transfer Protocol (SMTP).
 * The Hub requires email verification when both host and from_address exist.
 */
export async function configureCaptureSmtpViaAPI(
  hubUrl: string,
  adminCookie: string,
  relay: SmtpCaptureTarget,
  fromAddress = 'hub@test.local',
): Promise<void> {
  await updateSettingViaAPI(hubUrl, adminCookie, 'smtp', JSON.stringify({
    host: relay.host,
    port: relay.port,
    from_address: fromAddress,
    tls_mode: 'none',
  }))
}

/**
 * Poll GetSystemInfo until emailEnabled reflects the staged SMTP block. A refused read does not end the wait, and the
 * timeout states the reason of the last one, as {@link pollHub} states.
 */
export async function waitForEmailEnabled(hubUrl: string, timeoutMs = 30_000): Promise<void> {
  await pollHub(
    () => callHub<{ emailEnabled?: boolean }>(hubUrl, 'SystemService/GetSystemInfo', {}, { operation: 'waitForEmailEnabled' }),
    data => data.emailEnabled === true
      ? true
      : undefined,
    { timeoutMs, failure: 'waitForEmailEnabled: the hub did not report emailEnabled=true' },
  )
}

export interface PasskeySummary {
  id: string
  friendlyName: string
}

/** List passkeys registered for the authenticated user. */
export async function listPasskeysViaAPI(hubUrl: string, cookie: string): Promise<PasskeySummary[]> {
  const data = await callHub<{ passkeys?: Array<{ id?: string, friendlyName?: string }> }>(
    hubUrl,
    'UserService/ListPasskeys',
    {},
    { cookie, operation: 'listPasskeysViaAPI' },
  )
  return (data.passkeys ?? []).map(pk => ({ id: pk.id ?? '', friendlyName: pk.friendlyName ?? '' }))
}

/**
 * Elevate a session with its account password.
 *
 * Elevate the session before each sensitive UserService call. The session retains elevation. A separate secret does not travel with each request.
 */
export async function elevateSessionViaAPI(
  hubUrl: string,
  cookie: string,
  currentPassword: string,
): Promise<void> {
  await callHub(hubUrl, 'UserService/ElevateSession', { currentPassword }, { cookie, operation: 'elevateSessionViaAPI' })
}

/** Delete one passkey. The session must already be elevated. */
export async function deletePasskeyViaAPI(
  hubUrl: string,
  cookie: string,
  passkeyId: string,
): Promise<void> {
  await requireHubOk(await deletePasskeyResponse(hubUrl, cookie, passkeyId), 'UserService/DeletePasskey', `deletePasskeyViaAPI(${passkeyId})`)
}

/**
 * Attempt a passkey delete and return the raw response, so a test can read
 * the refusal's headers as well as its status.
 */
export async function deletePasskeyResponse(
  hubUrl: string,
  cookie: string,
  passkeyId: string,
): Promise<Response> {
  return hubRequest(hubUrl, 'UserService/DeletePasskey', { id: passkeyId }, { cookie })
}

/**
 * An app credential for this account.
 * clientName identifies the registered app. installationName identifies the device or checkout that holds this credential.
 * One app can have multiple installations.
 */
export interface MyAPITokenSummary {
  id: string
  clientName: string
  installationName: string
  grantedScopes: string[]
  current: boolean
}

export async function listMyAPITokensViaAPI(hubUrl: string, cookie: string): Promise<MyAPITokenSummary[]> {
  const data = await callHub<{
    tokens?: Array<{
      id?: string
      clientName?: string
      installationName?: string
      grantedScopes?: string[]
      current?: boolean
    }>
  }>(hubUrl, 'UserService/ListMyAPITokens', {}, { cookie, operation: 'listMyAPITokensViaAPI' })
  return (data.tokens ?? []).map(t => ({
    id: t.id ?? '',
    clientName: t.clientName ?? '',
    installationName: t.installationName ?? '',
    grantedScopes: t.grantedScopes ?? [],
    current: t.current === true,
  }))
}

const execFileAsync = promisify(execFile)

/** The number of attempts of `runHubSql` while the hub holds the write lock. */
const HUB_SQL_ATTEMPTS = 8

/**
 * Quote `value` as a SQLite text literal.
 * The sqlite3 shell takes no bound parameter on its command line, so this quote is the one defense against a value
 * that holds a quote character.
 */
export function sqliteTextLiteral(value: string): string {
  if (value.includes('\0'))
    throw new Error('A SQLite text literal cannot hold a NUL character.')
  return `'${value.replaceAll('\'', '\'\'')}'`
}

/**
 * Run one SQL statement on the hub database with the sqlite3 shell, and return the shell's output.
 * The hub can hold its write lock for a moment, so the function tries again after SQLITE_BUSY, with a longer pause
 * each time. Any other failure throws at once.
 */
async function runHubSql(hubDataDir: string, sql: string): Promise<string> {
  const dbPath = join(hubDataDir, 'hub.db')
  let lastError: unknown
  for (let attempt = 0; attempt < HUB_SQL_ATTEMPTS; attempt++) {
    try {
      return (await execFileAsync('sqlite3', [dbPath, sql])).stdout
    }
    catch (error) {
      lastError = error
      const message = error instanceof Error
        ? error.message
        : String(error)
      if (!/database is locked|SQLITE_BUSY/i.test(message))
        throw error
      await sleep(50 * (attempt + 1))
    }
  }
  throw lastError
}

/**
 * Backdate the pending-email row so the ResendVerificationEmail cooldown ends.
 * Signup issues a code immediately. The Hub blocks another code for 60 seconds.
 */
export async function expirePendingEmailCooldown(hubDataDir: string, username: string): Promise<void> {
  // The cooldown compares pending_email_unblocked_at as text. Use the same strftime format as the hub.
  // SQLite datetime() puts a space where the stored format uses T. That format difference can pass the comparison regardless of elapsed time.
  // A test with mixed formats cannot prove that an expired cooldown permits resend.
  await runHubSql(hubDataDir, `UPDATE users SET pending_email_unblocked_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '-2 minutes') WHERE username = ${sqliteTextLiteral(username)} AND deleted_at IS NULL;`)
}

/** Verify the session user's pending email with a code from the captured inbox. */
export async function verifyEmailViaAPI(hubUrl: string, cookie: string, verificationToken: string): Promise<void> {
  const captcha = await solveCaptchaViaAPI(hubUrl)
  await callHub(hubUrl, 'UserService/VerifyEmail', {
    verificationToken,
    captcha,
  }, { cookie, operation: 'verifyEmailViaAPI' })
}

/**
 * Mint a registration key through an authenticated user session.
 * The Worker receives that key through --registration-key-stdin, as a script does. A person approves a code instead;
 * see worker-registration-cli.spec.ts. The Hub needs an elevated session for this call.
 */
export async function mintRegistrationKeyViaAPI(
  hubUrl: string,
  cookie: string,
): Promise<string> {
  const { registrationKey } = await callHub<{ registrationKey?: unknown }>(
    hubUrl,
    'WorkerManagementService/CreateRegistrationKey',
    {},
    { cookie, operation: 'mintRegistrationKeyViaAPI' },
  )
  // Match id.Generate before passing the Hub response to the Worker CLI.
  if (typeof registrationKey !== 'string' || !/^[A-Z0-9]{48}$/i.test(registrationKey))
    throw new Error('The Hub returned an invalid Worker registration key.')
  return registrationKey
}

/**
 * Poll ListWorkers until an online worker ID appears outside the supplied before set.
 * Return that new worker ID.
 *
 * The wait follows {@link pollHub}: a worker can register while the hub refuses one read, and a hub that does not
 * answer registers no worker. An abort of `signal` ends the wait at once, also during a read.
 */
export async function waitForNewOnlineWorkerViaAPI(
  hubUrl: string,
  cookie: string,
  before: Set<string>,
  timeoutMs = 30_000,
  signal?: AbortSignal,
): Promise<string> {
  return pollHub(
    readSignal => listWorkersViaAPI(hubUrl, cookie, readSignal),
    workers => workers.find(worker => worker.online && !before.has(worker.id))?.id,
    { timeoutMs, failure: 'waitForNewOnlineWorkerViaAPI: no new worker came online', signal },
  )
}

/**
 * List IDs of every currently-online worker visible to `cookie`.
 */
export async function listOnlineWorkerIDsViaAPI(
  hubUrl: string,
  cookie: string,
): Promise<string[]> {
  return (await listWorkersViaAPI(hubUrl, cookie)).filter(worker => worker.online).map(worker => worker.id)
}

// ---- Encrypted Worker helpers (Agent) ----

/** The hub and the Worker where a test opens an agent, and the session that opens it. */
export interface AgentServer {
  hubUrl: string
  /** The session cookie of the user who opens the agent. */
  adminToken: string
  workerId: string
}

/**
 * What a test states for one agent that {@link openAgentViaAPI} opens. Each field is optional: an absent field takes
 * the Worker default. `AgentOpenOptions` of `../agentSettings.ts` fits here, and supplies the pinned settings of a
 * provider.
 */
export interface OpenAgentOptions {
  /** The model ID. The open request carries it in the options map, the one place that a model comes from. */
  model?: string
  /** Existing directories in addition to the working directory. */
  additionalDirs?: string[]
  /** Reopen this exact native session rather than create a new session. */
  agentSessionId?: string
  /** Fork conversation history from this source agent tab rather than create a new session. */
  forkSource?: { sourceAgentId: string }
  /** Explicit tab ID for the new agent. Omit it to generate a random UUID. */
  tabId?: string
  /** The tile that receives the tab. Omit it for the first tile of the workspace. */
  tileId?: string
  /** Initial values for any provider option group. A model here fails: give it as `model`. */
  optionValues?: Record<string, string>
  /** The git setup that the Worker applies before the agent starts. Absent uses the directory as it is. */
  gitSetup?: MessageInitShape<typeof GitSetupSchema>
  /** The provider. Omit it for the Worker default, because an explicit `UNSPECIFIED` fails. */
  agentProvider?: AgentProvider
  /**
   * A standard permission preset, such as Bypass, that the Worker maps to the provider's own options.
   * The Worker refuses a preset that the provider does not offer, and one that contradicts `optionValues`.
   */
  permissionPreset?: PermissionPresetKind
  /**
   * Optional initial tab title. Browser opens use pickAgentTitle. This API helper defaults to an empty title.
   * Supply a title when the test requires visible text. A workspace move test can then detect title loss.
   */
  title?: string
}

/**
 * Refuse open options that would open another agent than the test states. Each check runs before the first request.
 * A top-level model and a model option once both reached the request, and the later spread won with no message.
 */
function assertOpenAgentOptions(options: OpenAgentOptions): void {
  if (options.agentSessionId !== undefined && options.forkSource !== undefined)
    throw new Error('openAgentViaAPI: agentSessionId and forkSource are mutually exclusive.')
  if (options.agentSessionId !== undefined && options.agentSessionId.trim() === '')
    throw new Error('The native session ID must be nonempty when a resume is requested.')
  if (options.forkSource !== undefined && options.forkSource.sourceAgentId.trim() === '')
    throw new Error('openAgentViaAPI: forkSource.sourceAgentId must be nonempty when a fork is requested.')
  if (options.tabId !== undefined && options.tabId.trim() === '')
    throw new Error('openAgentViaAPI: tabId must be nonempty when specified.')
  if (options.tileId !== undefined && options.tileId.trim() === '')
    throw new Error('openAgentViaAPI: tileId must be nonempty when specified.')
  if (options.model !== undefined && options.model.trim() === '')
    throw new Error('openAgentViaAPI: a model needs a model ID. Omit `model` for the Worker default.')
  if (options.optionValues && Object.hasOwn(options.optionValues, OPTION_ID_MODEL))
    throw new Error('openAgentViaAPI: give the model as `model`, not as an option value.')
  if (options.agentProvider === AgentProvider.UNSPECIFIED)
    throw new Error('openAgentViaAPI: an explicit provider must not be UNSPECIFIED. Omit `agentProvider` for the Worker default.')
}

/** The open options of an agent of the Worker default provider: every field of {@link OpenAgentOptions} but the provider. */
type WorkerDefaultAgentOptions = OpenAgentOptions & { agentProvider?: never }

/**
 * Open an agent through an encrypted channel to the Worker. Register its tab on the Hub and return the agent ID.
 *
 * An open of the Worker default provider takes any directory, or none for the Worker's default directory. An open
 * that states `agentProvider` requires a `ProviderWorkingDir` (`./providerWorkingDir.ts`): a directory that the rule
 * of the provider made, or a layout that `deliberateWorkingDir` states.
 */
export function openAgentViaAPI(server: AgentServer, workspaceId: string, workingDir?: string, options?: WorkerDefaultAgentOptions): Promise<string>
// The last signature states the parameters that `vi.mocked(openAgentViaAPI).mock.calls` holds, so it is the one that
// admits every option.
export function openAgentViaAPI(server: AgentServer, workspaceId: string, workingDir: ProviderWorkingDir, options?: OpenAgentOptions): Promise<string>
export async function openAgentViaAPI(
  server: AgentServer,
  workspaceId: string,
  workingDir?: string,
  options: OpenAgentOptions = {},
): Promise<string> {
  assertOpenAgentOptions(options)
  const { hubUrl, adminToken: cookie, workerId } = server
  const channel = await getTestChannel(hubUrl, cookie)
  // The options map holds the model and every option-group value.
  // A top-level model property would disappear during protobuf creation, and the agent would use the provider default.
  const initialOptions = {
    ...options.optionValues,
    ...(options.model === undefined
      ? {}
      : { [OPTION_ID_MODEL]: options.model }),
  }
  const sessionSource = options.agentSessionId !== undefined
    ? { case: 'resumeSessionId' as const, value: options.agentSessionId }
    : options.forkSource !== undefined
      ? {
          case: 'forkSource' as const,
          value: create(AgentForkSourceSchema, { sourceAgentId: options.forkSource.sourceAgentId }),
        }
      : undefined

  // Channels hold no workspace set. A workspace created after the handshake needs no announcement before a worker serves its tabs.
  const resp = await channel.callWorker(
    workerId,
    WorkerAgentService.method.openAgent,
    {
      creation: {
        tabId: options.tabId ?? randomUUID(),
        placement: {
          workspaceId,
          destination: options.tileId === undefined
            ? { case: 'firstLeaf', value: {} }
            : { case: 'tileId', value: options.tileId },
          insertion: TabInsertion.LAST,
        },
      },
      launch: {
        workingDir: workingDir ?? '',
        additionalDirs: options.additionalDirs ?? [],
        ...(Object.keys(initialOptions).length > 0
          ? { options: initialOptions }
          : {}),
        ...(options.agentProvider === undefined
          ? {}
          : { agentProvider: options.agentProvider }),
        ...(options.permissionPreset === undefined || options.permissionPreset === PermissionPresetKind.UNSPECIFIED
          ? {}
          : { permissionPreset: options.permissionPreset }),
        ...(options.gitSetup === undefined
          ? {}
          : { gitSetup: options.gitSetup }),
      },
      ...(sessionSource !== undefined
        ? { sessionSource }
        : {}),
      ...(options.title
        ? { title: options.title }
        : {}),
    },
  )
  if (!resp.agent) {
    throw new Error('openAgentViaAPI: no agent in response')
  }

  if (resp.publication?.tab?.tabId !== resp.agent.id || resp.publication.workspaceId !== workspaceId)
    throw new Error('openAgentViaAPI: invalid publication receipt')
  const { getUserEventsSubscription } = await import('./layoutSync')
  const userEvents = await getUserEventsSubscription(hubUrl, cookie)
  await userEvents.awaitRootNodeId(workspaceId)
  return resp.agent.id
}

/**
 * Open an agent with permission mode default.
 * Without an explicit mode, Claude requests Auto Mode. The installed command line interface decides whether Auto Mode is available.
 * Use this helper when a test requires an exact mode or a mode-change notification.
 * A test of the provider default must open the agent without this helper.
 * Read the offered modes to select expectations, as 044-agent-settings.spec.ts does.
 * Omit `workingDir` for the Worker's default directory.
 */
export async function openPinnedModeAgentViaAPI(
  server: AgentServer,
  workspaceId: string,
  workingDir?: string,
): Promise<string> {
  return openAgentViaAPI(server, workspaceId, workingDir, {
    optionValues: { permissionMode: 'default' },
  })
}

// ---- Hub API helpers (Workspace CRUD) ----
// These call the hub's WorkspaceService directly via HTTP.

/**
 * Create a workspace through WorkspaceService, give it its title, and return its ID.
 * The Hub never sees the title. An online Worker of the user takes it and brings it to the others. An account without
 * an online Worker gets a workspace without a title, as a user without a machine does.
 * Open the session subscription before creating the workspace, as the browser does.
 * The test then requires the hub to expand its subscription filter and broadcast the initial operations.
 * A subscription opened afterward would reload materialized state and hide lost operations for existing subscribers.
 */
export async function createWorkspaceViaAPI(
  hubUrl: string,
  cookie: string,
  title: string,
): Promise<string> {
  // Wait for the subscription before CreateWorkspace.
  // Its WebSocket must belong to the subscriber set before the hub broadcasts the workspace delta.
  const { getUserEventsSubscription } = await import('./layoutSync')
  await getUserEventsSubscription(hubUrl, cookie)

  const workspaceId = generateId()
  await callHub(
    hubUrl,
    'WorkspaceService/CreateWorkspace',
    { workspaceId },
    { cookie, operation: `createWorkspaceViaAPI(${JSON.stringify(title)})` },
  )
  const [workerId] = await listOnlineWorkerIDsViaAPI(hubUrl, cookie)
  if (workerId) {
    const channel = await getTestChannel(hubUrl, cookie)
    await channel.callWorker(workerId, WorkerPrivateService.method.setWorkspaceTitle, {
      workspaceId,
      title,
      changeId: generateId(),
      newWorkspace: true,
    })
  }
  return workspaceId
}

/** Delete a workspace and close the tabs that its online workers own. */
export async function deleteWorkspaceViaAPI(
  hubUrl: string,
  cookie: string,
  workspaceId: string,
): Promise<void> {
  const res = await hubRequest(hubUrl, 'WorkspaceService/DeleteWorkspace', { workspaceId }, { cookie })
  // Tests can delete a fixture workspace before fixture cleanup runs.
  if (res.status === 404)
    return
  // The failure names the workspace and holds the Hub's reason.
  // A failure that occurs only in the full suite must retain those diagnostics.
  await requireHubOk(res, 'WorkspaceService/DeleteWorkspace', `deleteWorkspaceViaAPI(${workspaceId})`)

  // The hub returns an atomic snapshot of owned tabs with the deletion.
  // A separate ListTabs request can miss tabs or arrive after the hub removes them.
  const { workerTabs } = fromJson(DeleteWorkspaceResponseSchema, await res.json())
  const groups = workerTabs.filter(worker => worker.tabs.length > 0)
  if (groups.length === 0)
    return
  for (const worker of groups) {
    if (!worker.workerId)
      throw new Error('Missing worker ID in workspace deletion response')
    for (const tab of worker.tabs) {
      if (!tab.tabId)
        throw new Error('Missing tab ID in workspace deletion response')
      if (tab.tabType === TabType.UNSPECIFIED || !Object.values(TabType).includes(tab.tabType))
        throw new Error(`Invalid tab type for ${tab.tabId} in workspace deletion response`)
    }
  }

  // Offline workers reconcile deleted workspaces when they reconnect.
  // Do not wait for a channel to a worker that the test deliberately stopped.
  const online = new Set(await listOnlineWorkerIDsViaAPI(hubUrl, cookie))
  const reachable = groups.filter(worker => online.has(worker.workerId))
  if (reachable.length === 0)
    return
  const channel = await getTestChannel(hubUrl, cookie)
  await finishCleanup(reachable.map(worker => channel.callWorker(
    worker.workerId,
    WorkerTabService.method.cleanupWorkspace,
    { tabs: worker.tabs },
  )))
}

/**
 * List all workspaces for the authenticated user via the hub's WorkspaceService.
 */
export async function listWorkspacesViaAPI(
  hubUrl: string,
  cookie: string,
): Promise<{ id: string }[]> {
  const data = await callHub<{ workspaces?: Array<{ id: string }> }>(
    hubUrl,
    'WorkspaceService/ListWorkspaces',
    {},
    { cookie, operation: 'listWorkspacesViaAPI' },
  )
  return data.workspaces ?? []
}

/**
 * Watch the workspaces of a user from now on, and list the ones that a test creates.
 * The Hub does not know a title, so a test cannot find its workspace by the title.
 */
export async function trackCreatedWorkspaces(hubUrl: string, cookie: string) {
  const known = new Set((await listWorkspacesViaAPI(hubUrl, cookie)).map(row => row.id))
  const created = async () => (await listWorkspacesViaAPI(hubUrl, cookie)).map(row => row.id).filter(id => !known.has(id))
  return {
    /** The IDs of the workspaces that exist now and did not exist at the start. */
    created,
    deleteAll: async () => finishCleanup((await created()).map(id => deleteWorkspaceViaAPI(hubUrl, cookie, id))),
  }
}

/** List the archived workspaces of the authenticated user, which `listWorkspacesViaAPI` leaves out. The Hub gives them in pages. */
async function listArchivedWorkspacesViaAPI(hubUrl: string, cookie: string): Promise<{ id: string }[]> {
  const archived: { id: string }[] = []
  let cursor = ''
  do {
    const answer: { workspaces?: Array<{ id: string }>, page?: { nextCursor?: string } } = await callHub(
      hubUrl,
      'WorkspaceService/ListArchivedWorkspaces',
      { page: { cursor } },
      { cookie, operation: 'listArchivedWorkspacesViaAPI' },
    )
    archived.push(...answer.workspaces ?? [])
    cursor = answer.page?.nextCursor ?? ''
  } while (cursor !== '')
  return archived
}

/**
 * Delete all workspaces of the authenticated user through the hub, also the archived ones.
 * The function starts every delete, waits for all of them, and then throws one `AggregateError` that holds each
 * failure. `deleteWorkspaceViaAPI` accepts a workspace that is already gone and skips an offline Worker, so a failure
 * that remains is a real fault. A workspace that the reset leaves behind changes the sidebar of a later test.
 */
export async function deleteAllWorkspacesViaAPI(
  hubUrl: string,
  cookie: string,
): Promise<void> {
  const workspaces = await Promise.all([listWorkspacesViaAPI(hubUrl, cookie), listArchivedWorkspacesViaAPI(hubUrl, cookie)])
  await finishCleanup(workspaces.flat().map(workspace => deleteWorkspaceViaAPI(hubUrl, cookie, workspace.id)))
}

/** One hub setting that holds a stored value, as `ListSettings` reports it. The hub redacts each secret in `valueJson`. */
export interface CustomizedHubSetting {
  key: string
  valueJson: string
}

/**
 * List the hub settings that hold a stored value. A setting at its code default is absent from the result.
 * When the Hub refuses with the elevation-required header and `password` is set, the helper elevates and retries.
 */
export async function listCustomizedHubSettingsViaAPI(hubUrl: string, cookie: string, password?: string): Promise<CustomizedHubSetting[]> {
  try {
    return await listCustomizedHubSettings(hubUrl, cookie)
  }
  catch (err) {
    if (password !== undefined && isElevationRequiredRefusal(err)) {
      await elevateSessionViaAPI(hubUrl, cookie, password)
      return await listCustomizedHubSettings(hubUrl, cookie)
    }
    throw err
  }
}

function isElevationRequiredRefusal(err: unknown): err is HubCallRefusedError {
  return err instanceof HubCallRefusedError
    && err.responseHeaders.get('Leapmux-Elevation-Required') !== null
}

async function listCustomizedHubSettings(hubUrl: string, cookie: string): Promise<CustomizedHubSetting[]> {
  const data = await callHub<{ values?: Array<{ key?: string, valueJson?: string, customized?: boolean }> }>(
    hubUrl,
    'AdminSettingsService/ListSettings',
    {},
    { cookie, operation: 'listCustomizedHubSettingsViaAPI' },
  )
  return (data.values ?? []).flatMap((value) => {
    if (!value.customized)
      return []
    if (!value.key)
      throw new Error('listCustomizedHubSettingsViaAPI received a customized setting with no key.')
    return [
      { key: value.key, valueJson: value.valueJson ?? '' },
    ]
  })
}

/**
 * Compare the customized hub settings with the baseline that the hub had when it started.
 * - `reset`: the keys that the baseline does not hold. A reset returns each one to its code default.
 * - `changedBaseline`: the baseline keys whose stored value differs, or that lost their stored value.
 */
export function hubSettingsDrift(
  current: readonly CustomizedHubSetting[],
  baseline: readonly CustomizedHubSetting[],
): { reset: string[], changedBaseline: string[] } {
  const baselineValues = new Map(baseline.map(setting => [setting.key, setting.valueJson]))
  const currentValues = new Map(current.map(setting => [setting.key, setting.valueJson]))
  return {
    reset: current.filter(setting => !baselineValues.has(setting.key)).map(setting => setting.key),
    changedBaseline: baseline.filter(setting => currentValues.get(setting.key) !== setting.valueJson).map(setting => setting.key),
  }
}

/**
 * Return each hub setting to the state that it had when the hub started.
 *
 * The suite shares one hub across all tests, so a setting survives its test and can change the result of the next one.
 * The hub stores some settings itself when it starts, such as the generated captcha key, and `baseline` lists them.
 * The function leaves a baseline setting alone, because a reset makes the hub generate a new value. It fails for a
 * baseline setting whose stored value differs, because it cannot restore a value that the hub generated.
 *
 * A write to a hub setting needs an elevated session, and a test can drop the elevation of the shared session. So the
 * function elevates the session before the reset. It resets all keys in one transaction, and it sends no write when no
 * key needs a reset.
 */
export async function resetHubSettingsViaAPI(
  hubUrl: string,
  cookie: string,
  options: { baseline: readonly CustomizedHubSetting[], password: string },
): Promise<void> {
  const { reset, changedBaseline } = hubSettingsDrift(await listCustomizedHubSettingsViaAPI(hubUrl, cookie, options.password), options.baseline)
  if (changedBaseline.length > 0) {
    throw new Error(`The hub settings ${changedBaseline.join(', ')} differ from their values at the start of the run. `
      + 'The reset cannot restore a value that the hub generated, so restore it in the test that changed it.')
  }
  if (reset.length === 0)
    return
  const resetSettings = () => callHub(hubUrl, 'AdminSettingsService/ResetSettings', { keys: reset }, {
    cookie,
    operation: `resetHubSettingsViaAPI(${reset.join(', ')})`,
  })
  try {
    await resetSettings()
  }
  catch (err) {
    if (!isElevationRequiredRefusal(err))
      throw err
    await elevateSessionViaAPI(hubUrl, cookie, options.password)
    await resetSettings()
  }
}

/**
 * Reset each customized account setting to its default.
 * The suite shares one account across all tests. A setting survives its test and can change the next test's result.
 * For example, a separate terminal palette enables the theme mode control that 196-pill-group expects to remain disabled.
 * Reset only the keys that customized identifies. A clean account then needs one request instead of one request for each setting.
 */
export async function resetAllUserSettingsViaAPI(
  hubUrl: string,
  cookie: string,
): Promise<void> {
  const data = await callHub<{ values?: Array<{ key?: string, customized?: boolean }> }>(
    hubUrl,
    'UserService/ListUserSettings',
    {},
    { cookie, operation: 'resetAllUserSettingsViaAPI' },
  )
  for (const value of data.values ?? []) {
    if (!value.customized || !value.key)
      continue
    await callHub(hubUrl, 'UserService/ResetUserSetting', { key: value.key }, { cookie, operation: `resetAllUserSettingsViaAPI(${value.key})` })
  }
}

/** Clear SMTP so EmailVerificationEffective turns off. */
export async function clearSmtpViaAPI(hubUrl: string, adminCookie: string): Promise<void> {
  await callHub(hubUrl, 'AdminSettingsService/ResetSettings', {
    keys: ['smtp'],
  }, { cookie: adminCookie, operation: 'clearSmtpViaAPI' })
}

/**
 * The SMTP relay that `configureBrokenSmtpViaAPI` sets: port 1 on loopback, where nothing listens, so every send fails.
 */
const UNREACHABLE_SMTP_RELAY: SmtpCaptureTarget = { host: '127.0.0.1', port: 1 }

/** Point SMTP at an unreachable host so verification sends fail closed. */
export async function configureBrokenSmtpViaAPI(
  hubUrl: string,
  adminCookie: string,
): Promise<void> {
  await configureCaptureSmtpViaAPI(hubUrl, adminCookie, UNREACHABLE_SMTP_RELAY)
}
