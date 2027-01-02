import type { Accessor, Setter } from 'solid-js'
import type { ComputerAvailability, ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { ConnectionLease, LeasedConnection, StreamConnection } from '~/lib/connectionLease'
import { createSignal } from 'solid-js'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { createLeasedConnection } from '~/lib/connectionLease'
import { getOrCreate } from '~/lib/getOrCreate'
import { randomUUID } from '~/lib/idGenerator'
import { createReaderCountedMap } from '~/lib/readerCountedMap'

/**
 * The live state of every Computer tab this client watches, keyed by tab id,
 * plus cached per-Worker `ComputerAvailability` preflight snapshots.
 *
 * Mirrors `browser.store.ts`: one signal per tab field so each new protobuf
 * `ComputerState` replaces the previous message cleanly without merging stale
 * fields, and holds no frame bytes.
 */

/** Whether a pane's `WatchComputer` stream runs. */
export type ComputerConnection = StreamConnection

interface Entry {
  state: Accessor<ComputerState | undefined>
  setState: Setter<ComputerState | undefined>
  connection: LeasedConnection
}

interface AvailabilityEntry {
  value: Accessor<ComputerAvailability | undefined>
  setValue: Setter<ComputerAvailability | undefined>
}

function createEntry(): Entry {
  const [state, setState] = createSignal<ComputerState | undefined>(undefined, { equals: false })
  return { state, setState, connection: createLeasedConnection() }
}

function clearEntry(entry: Entry): void {
  entry.setState(undefined)
  entry.connection.clear()
}

function createAvailabilityEntry(): AvailabilityEntry {
  const [value, setValue] = createSignal<ComputerAvailability | undefined>(undefined, { equals: false })
  return { value, setValue }
}

export function createComputerStore() {
  const tabs = createReaderCountedMap(createEntry, clearEntry)
  const availabilities = createReaderCountedMap(createAvailabilityEntry, entry => entry.setValue(undefined))
  const viewerIds = new Map<string, string>()

  return {
    state(tabId: string): ComputerState | undefined {
      return tabs.read(tabId)?.state()
    },

    connection(tabId: string): ComputerConnection {
      return tabs.read(tabId)?.connection.status() ?? 'idle'
    },

    connectionError(tabId: string): string | undefined {
      return tabs.read(tabId)?.connection.error()
    },

    /**
     * The ID of this window as a viewer of a tab. It stays the same when the pane mounts again, such as after
     * a change between the desktop and the phone layout, because the Worker keeps the control for a viewer
     * that returns.
     */
    viewerId(tabId: string): string {
      return getOrCreate(viewerIds, tabId, randomUUID)
    },

    availability(workerId: string): ComputerAvailability | undefined {
      return workerId
        ? availabilities.read(workerId)?.value()
        : undefined
    },

    setAvailability(workerId: string, value: ComputerAvailability): void {
      if (workerId)
        availabilities.write(workerId).setValue(value)
    },

    /**
     * Replace the state of a tab. Only the stream of the tab calls it: a reply to a
     * request can arrive after a newer state, and would then hide a pause.
     */
    applyState(tabId: string, state: ComputerState): void {
      tabs.write(tabId).setState(state)
    },

    /** Take the right to write the tab's connection; see `ConnectionLease`. */
    leaseConnection(tabId: string): ConnectionLease {
      return tabs.write(tabId).connection.lease()
    },

    dropTabs(tabIds: Iterable<string>): void {
      const dropped = [...tabIds]
      tabs.drop(dropped)
      for (const tabId of dropped)
        viewerIds.delete(tabId)
    },

    reset(): void {
      tabs.dropAll()
      viewerIds.clear()
      availabilities.dropAll()
    },

    _entryCountForTests(): number {
      return tabs.size()
    },
  }
}

export type ComputerStore = ReturnType<typeof createComputerStore>

export const computerStore: ComputerStore = createComputerStore()

onStorageAccountChange(() => computerStore.reset())
