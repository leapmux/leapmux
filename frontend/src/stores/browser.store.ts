import type { Accessor, Setter } from 'solid-js'
import type { BrowserMediaFrame, BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { ConnectionLease, LeasedConnection, StreamConnection } from '~/lib/connectionLease'
import { createSignal, untrack } from 'solid-js'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { createLeasedConnection } from '~/lib/connectionLease'
import { createReaderCountedMap } from '~/lib/readerCountedMap'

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

/** A painted frame's metadata: `BrowserMediaFrame` without its packet bytes. */
export interface BrowserFrameInfo {
  seq: bigint
  pageId: string
  deviceWidth: number
  deviceHeight: number
  pageScaleFactor: number
  offsetTop: number
  scrollOffsetX: number
  scrollOffsetY: number
}

/** Extract the packet sequence number of a `BrowserMediaFrame`. */
export function browserFrameSeq(frame: BrowserMediaFrame): bigint {
  const pkt = frame.packet?.packet
  if (pkt?.case === 'video')
    return pkt.value.seq
  if (pkt?.case === 'stillPatch')
    return pkt.value.seq
  return 0n
}

/** The metadata of `frame`, with no reference to its bytes. */
export function browserFrameInfo(frame: BrowserMediaFrame): BrowserFrameInfo {
  return {
    seq: browserFrameSeq(frame),
    pageId: frame.pageId,
    deviceWidth: frame.deviceWidth,
    deviceHeight: frame.deviceHeight,
    pageScaleFactor: frame.pageScaleFactor,
    offsetTop: frame.offsetTop,
    scrollOffsetX: frame.scrollOffsetX,
    scrollOffsetY: frame.scrollOffsetY,
  }
}

/** Whether a pane's `WatchBrowser` stream runs. */
export type BrowserConnection = StreamConnection

interface Entry {
  state: Accessor<BrowserState | undefined>
  setState: Setter<BrowserState | undefined>
  connection: LeasedConnection
  restartNotice: Accessor<string | undefined>
  setRestartNotice: Setter<string | undefined>
  /** The restart whose ready state the store most recently reported. */
  lastRestartId: string | undefined
}

function createEntry(): Entry {
  const [state, setState] = createSignal<BrowserState | undefined>(undefined, { equals: false })
  const [restartNotice, setRestartNotice] = createSignal<string | undefined>()
  return {
    state,
    setState,
    connection: createLeasedConnection(),
    restartNotice,
    setRestartNotice,
    lastRestartId: undefined,
  }
}

/** Clear an entry's values, so a reader still subscribed to it sees nothing. */
function clearEntry(entry: Entry): void {
  entry.setState(undefined)
  entry.connection.clear()
  entry.setRestartNotice(undefined)
  entry.lastRestartId = undefined
}

export function createBrowserStore() {
  const tabs = createReaderCountedMap(createEntry, clearEntry)

  return {
    /** The newest state that the Worker reported for the tab. */
    state(tabId: string): BrowserState | undefined {
      return tabs.read(tabId)?.state()
    },

    connection(tabId: string): BrowserConnection {
      return tabs.read(tabId)?.connection.status() ?? 'idle'
    },

    /** Why the last stream of the tab failed; undefined unless the connection is `error` or `refused`. */
    connectionError(tabId: string): string | undefined {
      return tabs.read(tabId)?.connection.error()
    },

    /**
     * The id of the most recent ready restart that the pane still needs to show.
     */
    restartNotice(tabId: string): string | undefined {
      return tabs.read(tabId)?.restartNotice()
    },

    dismissRestartNotice(tabId: string, restartId: string): void {
      const found = untrack(() => tabs.read(tabId))
      if (found?.restartNotice() === restartId)
        found.setRestartNotice(undefined)
    },

    /** Store the state that the Worker reported, replacing the previous one. */
    applyState(tabId: string, state: BrowserState): void {
      const found = tabs.write(tabId)
      const restartId = state.restartId
      if (state.status === BrowserSessionStatus.READY && restartId && restartId !== found.lastRestartId) {
        found.lastRestartId = restartId
        found.setRestartNotice(restartId)
      }
      found.setState(state)
    },

    /** Take the right to write the tab's connection; see `ConnectionLease`. */
    leaseConnection(tabId: string): ConnectionLease {
      return tabs.write(tabId).connection.lease()
    },

    /**
     * Forget the tabs that closed. The shell calls this from the metadata
     * sweep, the edge that says a tab went away.
     */
    dropTabs: tabs.drop,

    /** Forget every tab, as an account change requires. */
    reset: tabs.dropAll,

    /** Test helper: current number of entries held in the backing map. */
    _entryCountForTests(): number {
      return tabs.size()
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
