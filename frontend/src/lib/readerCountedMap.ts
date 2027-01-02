import { getListener, onCleanup } from 'solid-js'
import { getOrCreate } from './getOrCreate'

export interface ReaderCountedMap<T> {
  /** The value of a key for a write, created when absent. The map keeps it until `drop`. */
  write: (key: string) => T
  /** The value of a key for a read. Only a reactive read creates an absent one. */
  read: (key: string) => T | undefined
  /** Clear the values of some keys, so a reader that is still subscribed sees nothing. */
  drop: (keys: Iterable<string>) => void
  /** Clear the values of all keys. */
  dropAll: () => void
  /** The number of values that the map holds, also without data. */
  size: () => number
}

/**
 * Values with reactive fields by key, for a store that a component can read before the first write.
 *
 * A reactive read of an absent key must subscribe to something, so it creates the value. The map
 * counts such readers, and it deletes a value without data when the last one goes away. A read
 * outside a reactive scope creates nothing. So the map keeps no value for a key that nobody wrote.
 */
export function createReaderCountedMap<T>(create: () => T, clear: (value: T) => void): ReaderCountedMap<T> {
  interface Entry {
    value: T
    /** Whether a write came after the last `drop`. */
    hasData: boolean
    readers: number
  }
  const entries = new Map<string, Entry>()
  const entry = (key: string) => getOrCreate(entries, key, (): Entry => ({ value: create(), hasData: false, readers: 0 }))

  const forgetIfUnused = (key: string, found: Entry) => {
    if (!found.hasData && found.readers === 0 && entries.get(key) === found)
      entries.delete(key)
  }

  const drop = (keys: Iterable<string>) => {
    for (const key of keys) {
      const found = entries.get(key)
      if (!found)
        continue
      found.hasData = false
      clear(found.value)
      forgetIfUnused(key, found)
    }
  }

  return {
    write(key) {
      const found = entry(key)
      found.hasData = true
      return found.value
    },
    read(key) {
      if (getListener() === null)
        return entries.get(key)?.value
      const found = entry(key)
      found.readers += 1
      onCleanup(() => {
        found.readers -= 1
        forgetIfUnused(key, found)
      })
      return found.value
    },
    drop,
    dropAll: () => drop([...entries.keys()]),
    size: () => entries.size,
  }
}
