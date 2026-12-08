import type { Message } from '@bufbuild/protobuf'
import type { Accessor, Setter } from 'solid-js'
import type { BrowserFrame, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import { createSignal, getListener, onCleanup } from 'solid-js'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { getOrCreate } from '~/lib/getOrCreate'

/**
 * The live state of every Browser tab this client watches, keyed by tab id.
 *
 * It holds what the Worker's `WatchBrowser` stream states -- the newest
 * `BrowserState`, the pending restart notice, and the stream's own connection
 * -- and nothing else. It holds no image bytes or per-frame signals: the pane
 * decodes and draws each frame directly and keeps none of them, so a hidden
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
 * replaces the whole message.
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
  connection: Accessor<{ status: BrowserConnection, error: string | undefined }>
  setConnection: Setter<{ status: BrowserConnection, error: string | undefined }>
  restartNotice: Accessor<string | undefined>
  setRestartNotice: Setter<string | undefined>
  /** The restart whose ready state the store most recently reported. */
  lastRestartId: string | undefined
  /** The lease that may write `connection`; see `BrowserConnectionLease`. */
  lease: object | undefined
  /** Whether the store holds live state or lease data for this tab. */
  hasData: boolean
  /** Active reactive readers subscribed to this entry. */
  readers: number
}

const IDLE = { status: 'idle', error: undefined } as const

function createEntry(): Entry {
  const [state, setState] = createSignal<BrowserState | undefined>(undefined, { equals: false })
  const [connection, setConnection] = createSignal<{ status: BrowserConnection, error: string | undefined }>(IDLE, {
    equals: (a, b) => a.status === b.status && a.error === b.error,
  })
  const [restartNotice, setRestartNotice] = createSignal<string | undefined>()
  return {
    state,
    setState,
    connection,
    setConnection,
    restartNotice,
    setRestartNotice,
    lastRestartId: undefined,
    lease: undefined,
    hasData: false,
    readers: 0,
  }
}

export function createBrowserStore() {
  const entries = new Map<string, Entry>()

  /**
   * The entry of a tab, created on first write or reactive read.
   */
  const entry = (tabId: string): Entry => getOrCreate(entries, tabId, createEntry)

  const forgetIfUnused = (tabId: string, found: Entry) => {
    if (!found.hasData && found.readers === 0 && entries.get(tabId) === found)
      entries.delete(tabId)
  }

  /**
   * Read an entry without leaking ghost map entries: non-reactive reads never
   * allocate an entry for an absent tab, and reactive reads refcount via
   * `onCleanup` so dropped tabs disappear once their readers unmount.
   */
  const readEntry = (tabId: string): Entry | undefined => {
    if (getListener() === null)
      return entries.get(tabId)
    const found = entry(tabId)
    found.readers += 1
    onCleanup(() => {
      found.readers -= 1
      forgetIfUnused(tabId, found)
    })
    return found
  }

  /** Clear an entry's values, so a reader still subscribed to it sees nothing. */
  const clear = (found: Entry) => {
    found.hasData = false
    found.setState(undefined)
    found.setConnection(IDLE)
    found.setRestartNotice(undefined)
    found.lastRestartId = undefined
    found.lease = undefined
  }

  const dropTabs = (tabIds: Iterable<string>) => {
    for (const tabId of tabIds) {
      const found = entries.get(tabId)
      if (!found)
        continue
      clear(found)
      forgetIfUnused(tabId, found)
    }
  }

  return {
    /** The newest state that the Worker reported for the tab. */
    state(tabId: string): BrowserState | undefined {
      return readEntry(tabId)?.state()
    },

    connection(tabId: string): BrowserConnection {
      return readEntry(tabId)?.connection().status ?? 'idle'
    },

    /** Why the last stream of the tab failed; undefined unless the connection is `error`. */
    connectionError(tabId: string): string | undefined {
      return readEntry(tabId)?.connection().error
    },

    /**
     * The id of the most recent ready restart that the pane still needs to show.
     */
    restartNotice(tabId: string): string | undefined {
      return readEntry(tabId)?.restartNotice()
    },

    dismissRestartNotice(tabId: string, restartId: string): void {
      const found = entries.get(tabId)
      if (found?.restartNotice() === restartId)
        found.setRestartNotice(undefined)
    },

    /** Store the state that the Worker reported, replacing the previous one. */
    applyState(tabId: string, state: BrowserState): void {
      const found = entry(tabId)
      found.hasData = true
      const restartId = state.restartId
      if (state.status === BrowserSessionStatus.READY && restartId && restartId !== found.lastRestartId) {
        found.lastRestartId = restartId
        found.setRestartNotice(restartId)
      }
      found.setState(state)
    },

    /** Take the right to write the tab's connection; see `BrowserConnectionLease`. */
    leaseConnection(tabId: string): BrowserConnectionLease {
      const found = entry(tabId)
      found.hasData = true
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

    /** Test helper: current number of entries held in the backing map. */
    _entryCountForTests(): number {
      return entries.size
    },
  }
}

export type BrowserStore = ReturnType<typeof createBrowserStore>

/**
 * Process-wide singleton: each pane writes its stream state and reads it back
 * reactively. `createBrowserStore` is exported so a test can build an isolated
 * instance.
 */
export const browserStore: BrowserStore = createBrowserStore()

// The tabs belong to the account, so the next account must not see them. An
// in-tab account switch needs no reload; see `~/lib/browserStorage`.
onStorageAccountChange(() => browserStore.reset())
