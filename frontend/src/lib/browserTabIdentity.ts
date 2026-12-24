import { createSignal } from 'solid-js'
import { tryCreateBroadcastChannel } from '~/lib/broadcastChannel'
import { KEY_BROWSER_TAB_ID, sessionStorageGet, sessionStorageSet } from '~/lib/browserStorage'
import { randomUUID } from '~/lib/idGenerator'
import { createLogger } from '~/lib/logger'

const log = createLogger('browserTabIdentity')

// The identity of one browser tab that SURVIVES A RELOAD. The Worker stores it as the owner of a
// queue edit lock, so a reloaded page recognizes the edit that it opened before.
//
// `getTabInstanceId` in ~/lib/sync/clientId is a different identity on purpose. It identifies one
// page load, because two live pages with the same ID would share the acknowledged sequence numbers
// of the sync lanes. It must never be stored.
//
// The ID lives in sessionStorage, and a browser COPIES sessionStorage into a duplicated tab. Two
// live tabs would then own the same lock. Use the Web Locks API to establish
// ownership before queue editing can read the ID. In browsers without Web
// Locks, the BroadcastChannel handshake detects duplicates asynchronously:
//
//   - Every page announces a `claim` for its ID, with an instance token that it makes in memory.
//     The copy of sessionStorage therefore cannot carry the token.
//   - A page that uses the claimed ID answers `held` to that claimant.
//   - Only the claimant acts on the answer: it makes a new ID and claims that one.
//
// The first page keeps its ID, because it already listens when the duplicate loads. The answer has
// an ADDRESS because more than one page can answer. Without it, the first page would read the answer
// of one duplicate to another duplicate as an answer to itself, and give up its own ID.
//
// Without BroadcastChannel, the stored ID stands, and a duplicated tab shares it.

const CHANNEL_NAME = 'leapmux:browser-tab-id'

interface ClaimMessage {
  type: 'claim' | 'held'
  /** The ID that the sender claims or holds. */
  tabId: string
  /** The page load that sent the message. */
  instance: string
  /** On a `held`, the `instance` of the claimant that it answers. */
  replyTo?: string
}

export interface BrowserTabIdentity {
  /** The ID of this browser tab. A signal, because a duplicated tab changes it once. */
  tabId: () => string
  /** Stop answering the claims of other tabs. Idempotent. */
  dispose: () => void
}

function makeTabId(): string {
  const tabId = randomUUID()
  sessionStorageSet(KEY_BROWSER_TAB_ID, tabId)
  return tabId
}

/** Read or make the ID of this browser tab, and defend it against a duplicated tab. */
export function createBrowserTabIdentity(): BrowserTabIdentity {
  if (navigator.locks)
    return lockTabIdentity(navigator.locks)
  return claimTabIdentity()
}

function lockTabIdentity(locks: LockManager): BrowserTabIdentity {
  const [tabId, setTabId] = createSignal('')
  let disposed = false
  let release: (() => void) | undefined
  const claim = async (id: string): Promise<void> => {
    await locks.request(`leapmux:browser-tab-id:${id}`, { ifAvailable: true }, async (lock) => {
      if (disposed)
        return
      if (!lock)
        return claim(makeTabId())
      await new Promise<void>((resolve) => {
        release = resolve
        setTabId(id)
      })
    })
  }
  void claim(sessionStorageGet<string>(KEY_BROWSER_TAB_ID) || makeTabId()).catch((error: unknown) => {
    if (!disposed) {
      log.warn('Could not claim the stored browser tab ID', error)
      setTabId(makeTabId())
    }
  })
  return {
    tabId,
    dispose: () => {
      disposed = true
      release?.()
    },
  }
}

function claimTabIdentity(): BrowserTabIdentity {
  const [tabId, setTabId] = createSignal(sessionStorageGet<string>(KEY_BROWSER_TAB_ID) || makeTabId())
  const instance = randomUUID()
  let channel = tryCreateBroadcastChannel(CHANNEL_NAME)

  const post = (message: Pick<ClaimMessage, 'type' | 'replyTo'>): void => {
    channel?.postMessage({
      ...message,
      tabId: tabId(),
      instance,
    } satisfies ClaimMessage)
  }

  if (channel) {
    channel.onmessage = (event: MessageEvent<ClaimMessage>) => {
      const message = event.data
      if (message.tabId !== tabId())
        return
      if (message.type === 'claim') {
        post({ type: 'held', replyTo: message.instance })
        return
      }
      if (message.replyTo !== instance)
        return
      log.info('another browser tab holds this ID; this tab makes a new one')
      setTabId(makeTabId())
      post({ type: 'claim' })
    }
    post({ type: 'claim' })
  }

  return {
    tabId,
    dispose: () => {
      channel?.close()
      channel = null
    },
  }
}
