/**
 * A read that runs one call at a time. A request while a call runs asks for one
 * more call after it, so a burst of changes costs at most two calls, and the last
 * call reads the newest state. An older answer can then never replace a newer one.
 *
 * `read` reports its own failure.
 */
export function createSerialRead(read: () => Promise<void>, isDisposed: () => boolean): () => void {
  let running = false
  let again = false
  const run = async () => {
    running = true
    try {
      while (!isDisposed()) {
        again = false
        await read()
        if (!again)
          break
      }
    }
    finally {
      running = false
    }
  }
  return () => {
    if (isDisposed())
      return
    if (running) {
      again = true
      return
    }
    void run().catch(() => {})
  }
}
