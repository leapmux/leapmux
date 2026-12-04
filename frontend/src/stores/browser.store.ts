import type { Message } from '@bufbuild/protobuf'
import type { Accessor, Setter } from 'solid-js'
import type { BrowserFrame, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import { createSignal } from 'solid-js'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'

/**
 * The live state of every Browser tab this client watches, keyed by tab id.
 *
 * It holds what the Worker's `WatchBrowser` stream states -- the newest
 * `BrowserState`, the metadata of the newest frame that a pane painted, and
 * the stream's own connection -- and nothing else. It holds no image bytes:
 * the pane decodes and draws each frame and keeps none of them, so a hidden
 * tab costs no memory for pixels.
 *
 * The tab's owner and bound agent are not here either. Their one source is
 * the tab's payload (`BrowserTab`), which the Worker publishes again on every
 * change.
 *
 * One signal per field of each tab, not one store over all of them: a
 * `BrowserState` is a protobuf message, and a Solid store would merge a new
 * message into the old one key by key, which keeps a field that the new
 * message leaves unset -- a dialog that the page already closed. A signal
 * replaces the whole message, and a frame (60 a second) notifies only the
 * readers of the frame, never a reader of the page title.
 */

/** Whether a pane's `WatchBrowser` stream runs. */
export type BrowserConnection = 'idle' | 'connecting' | 'open' | 'error'

/** A painted frame's metadata: `BrowserFrame` without its JPEG bytes. */
export type BrowserFrameInfo = Omit<BrowserFrame, keyof Message | 'jpeg'>

/** The metadata of `frame`, with no reference to its bytes. */
export function browserFrameInfo(frame: BrowserFrame): BrowserFrameInfo {
  return {
    seq: frame.seq,
    pageId: frame.pageId,
    deviceWidth: frame.deviceWidth,
    deviceHeight: frame.deviceHeight,
    pageScaleFactor: frame.pageScaleFactor,
    offsetTop: frame.offsetTop,
    scrollOffsetX: frame.scrollOffsetX,
    scrollOffsetY: frame.scrollOffsetY,
  }
}

/**
 * The right of one stream to write a tab's connection.
 *
 * A pane that remounts opens its new stream before Solid disposes the old
 * one, or after it -- the order is Solid's to choose. Each stream writes
 * through its own lease, and a lease that a newer one replaced writes
 * nothing, so the old stream's close cannot mark the new stream idle.
 */
export interface BrowserConnectionLease {
  set: (connection: Exclude<BrowserConnection, 'idle'>, error?: string) => void
  /** Mark the tab idle, unless a newer lease took over. */
  end: () => void
}

interface Entry {
  state: Accessor<BrowserState | undefined>
  setState: Setter<BrowserState | undefined>
  frame: Accessor<BrowserFrameInfo | undefined>
  setFrame: Setter<BrowserFrameInfo | undefined>
  connection: Accessor<{ status: BrowserConnection, error: string | undefined }>
  setConnection: Setter<{ status: BrowserConnection, error: string | undefined }>
  restartNotice: Accessor<boolean>
  setRestartNotice: Setter<boolean>
  /** The session reported SUSPENDED, and no READY has followed yet. */
  suspendedSinceReady: boolean
  /** The lease that may write `connection`; see `BrowserConnectionLease`. */
  lease: object | undefined
}

const IDLE = { status: 'idle', error: undefined } as const

function createEntry(): Entry {
  const [state, setState] = createSignal<BrowserState | undefined>(undefined, { equals: false })
  const [frame, setFrame] = createSignal<BrowserFrameInfo | undefined>(undefined, { equals: false })
  const [connection, setConnection] = createSignal<{ status: BrowserConnection, error: string | undefined }>(IDLE, {
    equals: (a, b) => a.status === b.status && a.error === b.error,
  })
  const [restartNotice, setRestartNotice] = createSignal(false)
  return {
    state,
    setState,
    frame,
    setFrame,
    connection,
    setConnection,
    restartNotice,
    setRestartNotice,
    suspendedSinceReady: false,
    lease: undefined,
  }
}

export function createBrowserStore() {
  const entries = new Map<string, Entry>()

  /**
   * The entry of a tab, created on first use. A reader that asks before any
   * stream wrote subscribes to the entry that the first write then fills.
   */
  const entry = (tabId: string): Entry => {
    let found = entries.get(tabId)
    if (!found) {
      found = createEntry()
      entries.set(tabId, found)
    }
    return found
  }

  /** Clear an entry's values, so a reader still subscribed to it sees nothing. */
  const clear = (found: Entry) => {
    found.setState(undefined)
    found.setFrame(undefined)
    found.setConnection(IDLE)
    found.setRestartNotice(false)
    found.suspendedSinceReady = false
    found.lease = undefined
  }

  const dropTabs = (tabIds: Iterable<string>) => {
    for (const tabId of tabIds) {
      const found = entries.get(tabId)
      if (!found)
        continue
      clear(found)
      entries.delete(tabId)
    }
  }

  return {
    /** The newest state that the Worker reported for the tab. */
    state(tabId: string): BrowserState | undefined {
      return entry(tabId).state()
    },

    /** The metadata of the newest frame that a pane painted for the tab. */
    frame(tabId: string): BrowserFrameInfo | undefined {
      return entry(tabId).frame()
    },

    connection(tabId: string): BrowserConnection {
      return entry(tabId).connection().status
    },

    /** Why the last stream of the tab failed; undefined unless the connection is `error`. */
    connectionError(tabId: string): string | undefined {
      return entry(tabId).connection().error
    },

    /**
     * The title of the tab's active page, or `''` when the Worker reported
     * none: no state yet, no active page, or a page with no title.
     */
    activePageTitle(tabId: string): string {
      const state = entry(tabId).state()
      if (!state)
        return ''
      return state.pages.find(page => page.pageId === state.activePageId)?.title ?? ''
    },

    /**
     * Whether the tab's session came back from SUSPENDED and the pane has not
     * told the user yet. The browser restarted, so the page was reloaded and
     * its sign-ins are gone; the pane says so once per restart.
     */
    restartNotice(tabId: string): boolean {
      return entry(tabId).restartNotice()
    },

    dismissRestartNotice(tabId: string): void {
      entries.get(tabId)?.setRestartNotice(false)
    },

    /** Store the state that the Worker reported, replacing the previous one. */
    applyState(tabId: string, state: BrowserState): void {
      const found = entry(tabId)
      switch (state.status) {
        case BrowserSessionStatus.SUSPENDED:
          found.suspendedSinceReady = true
          break
        case BrowserSessionStatus.READY:
          if (found.suspendedSinceReady)
            found.setRestartNotice(true)
          found.suspendedSinceReady = false
          break
        case BrowserSessionStatus.UNAVAILABLE:
          // An unavailable browser did not restart: nothing came back.
          found.suspendedSinceReady = false
          break
        default:
          // STARTING is the step between SUSPENDED and READY, and keeps the
          // flag; UNSPECIFIED states nothing.
          break
      }
      found.setState(state)
    },

    /** Record the metadata of a frame that a pane painted. */
    applyFrame(tabId: string, frame: BrowserFrameInfo): void {
      entry(tabId).setFrame(frame)
    },

    /** Take the right to write the tab's connection; see `BrowserConnectionLease`. */
    leaseConnection(tabId: string): BrowserConnectionLease {
      const found = entry(tabId)
      const token = {}
      found.lease = token
      return {
        set: (connection, error) => {
          if (found.lease === token) {
            found.setConnection({
              status: connection,
              error: connection === 'error'
                ? error
                : undefined,
            })
          }
        },
        end: () => {
          if (found.lease !== token)
            return
          found.lease = undefined
          found.setConnection(IDLE)
        },
      }
    },

    /**
     * Forget the tabs that closed. The shell calls this from the metadata
     * sweep, the edge that says a tab went away.
     */
    dropTabs,

    /** Forget every tab, as an account change requires. */
    reset(): void {
      dropTabs([
        ...entries.keys(),
      ])
    },
  }
}

export type BrowserStore = ReturnType<typeof createBrowserStore>

/**
 * Process-wide singleton: every pane writes it and the tab strip reads its
 * page titles. `createBrowserStore` is exported so a test can build an
 * isolated instance.
 */
export const browserStore: BrowserStore = createBrowserStore()

// The tabs belong to the account, so the next account must not see them. An
// in-tab account switch needs no reload; see `~/lib/browserStorage`.
onStorageAccountChange(() => browserStore.reset())
