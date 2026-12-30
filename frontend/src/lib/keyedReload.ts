/** Loads one value for each key, and never two at a time for the same key. */
export interface KeyedReload<K> {
  /**
   * Load the key now, or once more after the load that runs. A load that started before a change
   * can miss that change, so one more load follows it. The promise settles after the last load.
   */
  request: (key: K) => Promise<void>
  /** Forget the key. A load that runs applies nothing any more. */
  drop: (key: K) => void
  /** Forget every key. */
  clear: () => void
}

interface KeyLoad {
  again: boolean
  done: Promise<void>
}

/**
 * `load` applies its own result, and it asks `current()` first, because the key can be forgotten
 * while the answer is on its way. It must not reject. At most `maximum` loads run at a time.
 */
export function createKeyedReload<K>(
  load: (key: K, current: () => boolean) => Promise<void>,
  maximum: number,
): KeyedReload<K> {
  const loads = new Map<K, KeyLoad>()
  const waiting: (() => void)[] = []
  let running = 0

  const acquire = async () => {
    if (running >= maximum) {
      // The load that ends passes its place on, so `running` stays as it is.
      await new Promise<void>(resolve => waiting.push(resolve))
      return
    }
    running++
  }
  const release = () => {
    const next = waiting.shift()
    if (next)
      next()
    else
      running--
  }

  const run = async (key: K, mine: KeyLoad) => {
    const current = () => loads.get(key) === mine
    do {
      await acquire()
      mine.again = false
      try {
        if (current())
          await load(key, current)
      }
      finally {
        release()
      }
    } while (mine.again && current())
    if (current())
      loads.delete(key)
  }

  return {
    request(key) {
      const active = loads.get(key)
      if (active) {
        active.again = true
        return active.done
      }
      const mine: KeyLoad = { again: false, done: Promise.resolve() }
      loads.set(key, mine)
      mine.done = run(key, mine)
      return mine.done
    },
    drop: key => void loads.delete(key),
    clear: () => loads.clear(),
  }
}
