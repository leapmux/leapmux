import type { MessageInitShape } from '@bufbuild/protobuf'
import type { WebAuthnChallenge, WebAuthnCredentialSchema } from '~/generated/proto/leapmux/v1/auth_pb'
import type { PasskeyBlocker } from '~/lib/systemInfo'
import {
  startAuthentication as browserStartAuthentication,
  startRegistration as browserStartRegistration,
} from '@simplewebauthn/browser'
import { arrayBufferToBase64 } from '~/lib/base64'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'

const log = createLogger('webauthn')

type RegistrationOptionsJSON = Parameters<typeof browserStartRegistration>[0]['optionsJSON']
type AuthenticationOptionsJSON = Parameters<typeof browserStartAuthentication>[0]['optionsJSON']

/**
 * go-webauthn serializes `CredentialCreation` / `CredentialAssertion` as
 * `{ publicKey: … }`. @simplewebauthn/browser expects the inner options
 * object directly.
 */
export function parseWebAuthnOptionsJSON<T>(optionsJson: string): T {
  const parsed = JSON.parse(optionsJson) as T | { publicKey?: T }
  if (parsed && typeof parsed === 'object' && 'publicKey' in parsed && parsed.publicKey)
    return parsed.publicKey
  return parsed as T
}

/**
 * A ceremony the user dismissed, or that the browser ended without an
 * error the user caused. Callers treat it as a no-op instead of an error
 * banner: dismissing the OS passkey sheet is not a failure to report.
 *
 * `isPasskeyCeremonyCancelled` is the test; the raw SimpleWebAuthn error
 * stays as the `cause` for the log.
 */
export class PasskeyCeremonyCancelledError extends Error {
  constructor(cause: unknown) {
    super('Passkey prompt dismissed', { cause })
    this.name = 'PasskeyCeremonyCancelledError'
  }
}

/** True when a rejected ceremony was a dismissal, not a real failure. */
export function isPasskeyCeremonyCancelled(err: unknown): boolean {
  return err instanceof PasskeyCeremonyCancelledError
}

/**
 * The banner text for a rejected passkey action, or null when the user
 * dismissed the prompt and there is nothing to report. Every surface that
 * runs a ceremony routes its catch through here, so "cancel is not an
 * error" is one rule rather than seven.
 */
export function passkeyErrorMessage(err: unknown, fallback: string): string | null {
  if (isPasskeyCeremonyCancelled(err))
    return null
  return formatErrorMessage(err, fallback)
}

/**
 * Why a passkey surface is unavailable, in one sentence the reader can act
 * on. `passkeyBlocker` decides the state; this states it.
 *
 * ONE text for each blocker, beside `passkeyErrorMessage`, because two
 * surfaces already say it and they must say the same thing: the account
 * panel disables Add Passkey, and the step-up form explains a passkey-only
 * account it cannot verify. Each sentence identifies the party that has to act,
 * because the three remedies go to three different people -- the reader
 * moves to a secure address, the reader changes browser, or an
 * administrator publishes the address.
 */
export function passkeyBlockerMessage(blocker: PasskeyBlocker): string {
  switch (blocker) {
    case 'needs-browser':
      return 'Passkeys work in your browser, not in this app.'
    case 'insecure-context':
      return 'A browser runs a passkey only on a secure page. '
        + 'Open the Hub over HTTPS, or at a localhost address.'
    case 'no-webauthn':
      return 'This browser does not support passkeys. Use a browser with WebAuthn support.'
    case 'origin-not-allowed':
      return 'This Hub accepts no passkey at this address. '
        + 'Open the Hub through its configured URL, or ask an administrator to publish '
        + 'the address you reach it by.'
  }
}

/**
 * What a person reads for a registration that the authenticator refuses, by the
 * library's code. The library's own texts are for a developer, and these failures
 * have a remedy.
 *
 * The library reports a missing PIN, fingerprint or face check under the second code
 * too, because the hub requires that check and a stored passkey. So the text gives both.
 */
const REFUSED_REGISTRATION_TEXT: Record<string, string> = {
  ERROR_AUTHENTICATOR_PREVIOUSLY_REGISTERED:
    'This device or security key already has a passkey for your account. '
    + 'To create it again, remove that passkey first.',
  ERROR_AUTHENTICATOR_MISSING_DISCOVERABLE_CREDENTIAL_SUPPORT:
    'This device or security key cannot create the passkey. '
    + 'It must store the passkey, and ask for a PIN, a fingerprint, or your face. Use another one.',
}

/**
 * Classify a rejected ceremony at the ONE boundary that knows the
 * SimpleWebAuthn error shape.
 *
 * Every call site used to fall through to `formatErrorMessage`, which
 * returns `err.message` for any `Error` -- and SimpleWebAuthn passes the
 * browser's raw DOMException text through verbatim. A user who simply
 * dismissed the OS sheet read "The operation either timed out or was not
 * allowed. See: https://www.w3.org/TR/webauthn-2/..." in a red banner.
 *
 * The library's own `code` carries the distinction, so the mapping lives
 * here once instead of as seven ad-hoc fallback strings.
 */
function classifyCeremonyError(err: unknown): never {
  const code = (err as { code?: string } | null)?.code
  const causeName = (err as { cause?: { name?: string } } | null)?.cause?.name
  if (code === 'ERROR_CEREMONY_ABORTED'
    || causeName === 'AbortError'
    || causeName === 'NotAllowedError') {
    throw new PasskeyCeremonyCancelledError(err)
  }
  const refusal = code && REFUSED_REGISTRATION_TEXT[code]
  if (refusal)
    throw new Error(refusal, { cause: err })
  throw err
}

/** Begin a WebAuthn registration ceremony from server JSON options. */
export async function startRegistration(optionsJson: string): Promise<string> {
  const optionsJSON = parseWebAuthnOptionsJSON<RegistrationOptionsJSON>(optionsJson)
  const credential = await browserStartRegistration({ optionsJSON }).catch(classifyCeremonyError)
  return JSON.stringify(credential)
}

/** Begin a WebAuthn authentication ceremony from server JSON options. */
export async function startAuthentication(optionsJson: string): Promise<string> {
  const optionsJSON = parseWebAuthnOptionsJSON<AuthenticationOptionsJSON>(optionsJson)
  const credential = await browserStartAuthentication({ optionsJSON }).catch(classifyCeremonyError)
  return JSON.stringify(credential)
}

/** The credential a ceremony's Finish request carries. */
export type WebAuthnCredentialInit = MessageInitShape<typeof WebAuthnCredentialSchema>

/**
 * The challenge a Begin response carries, refusing an absent one. The hub
 * always answers a successful Begin with a challenge, so an absent one is a
 * response the client cannot use, and the browser prompt must not open.
 *
 * The refusal's message reaches a person through `passkeyErrorMessage` on
 * every passkey surface: sign-in, step-up, sign-up, account recovery and Add
 * passkey. So it states the fault in plain words, and the next step it
 * offers suits every one of those surfaces.
 */
function requireChallenge(challenge: WebAuthnChallenge | undefined): WebAuthnChallenge {
  if (!challenge)
    throw new Error('The Hub could not start the passkey prompt. Try again.')
  return challenge
}

/**
 * Run the browser half of a REGISTRATION ceremony for a Begin response's
 * challenge, and return the credential its Finish request carries. One
 * helper, so no caller can pair one challenge's session with another's
 * credential.
 */
export async function registerForChallenge(challenge: WebAuthnChallenge | undefined): Promise<WebAuthnCredentialInit> {
  const { sessionId, optionsJson } = requireChallenge(challenge)
  return { sessionId, credentialJson: await startRegistration(optionsJson) }
}

/** Run the browser half of an AUTHENTICATION ceremony; see `registerForChallenge`. */
export async function authenticateForChallenge(challenge: WebAuthnChallenge | undefined): Promise<WebAuthnCredentialInit> {
  const { sessionId, optionsJson } = requireChallenge(challenge)
  return { sessionId, credentialJson: await startAuthentication(optionsJson) }
}

interface SignalUnknownCredential {
  rpId: string
  credentialId: string
}

interface SignalAllAcceptedCredentials {
  rpId: string
  userId: string
  allAcceptedCredentialIds: string[]
}

type PublicKeyCredentialSignal = typeof PublicKeyCredential & {
  signalUnknownCredential?: (options: SignalUnknownCredential) => Promise<void>
  signalAllAcceptedCredentials?: (options: SignalAllAcceptedCredentials) => Promise<void>
}

function publicKeyCredentialSignal(): PublicKeyCredentialSignal | undefined {
  return globalThis.PublicKeyCredential as PublicKeyCredentialSignal | undefined
}

/**
 * Encode a LeapMux user ID as the WebAuthn Signal API userId.
 * The user handle of the hub is the bytes of that ID, and the API takes them as base64url.
 */
export function encodeWebAuthnUserId(userId: string): string {
  return arrayBufferToBase64(userId).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/** Tell the browser a passkey was removed (best-effort; no-op when unsupported). */
export function signalPasskeyRemoved(rpId: string, credentialId: string): void {
  if (!credentialId)
    return
  // The Signal API can reject (unknown RP, malformed credential id); it is
  // a best-effort hint, so this handler logs a rejection and discards it --
  // an unhandled rejection would fire right after the success toast.
  publicKeyCredentialSignal()?.signalUnknownCredential?.({ rpId, credentialId }).catch((err: unknown) => {
    log.warn('signalUnknownCredential rejected', {
      error: String(err),
    })
  })
}

/** Tell the browser which passkeys remain valid for a user (best-effort). */
export function signalAcceptedPasskeys(rpId: string, userId: string, allAcceptedCredentialIds: string[]): void {
  if (allAcceptedCredentialIds.length === 0)
    return
  publicKeyCredentialSignal()?.signalAllAcceptedCredentials?.({
    rpId,
    userId: encodeWebAuthnUserId(userId),
    allAcceptedCredentialIds,
  }).catch((err: unknown) => {
    log.warn('signalAllAcceptedCredentials rejected', {
      error: String(err),
    })
  })
}
