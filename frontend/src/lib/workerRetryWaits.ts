import { createStore } from 'solid-js/store'

/** Keep each sidebar row subscribed only to its own stream wait. */
export function createWorkerRetryWaits() {
  const [waiting, setWaiting] = createStore<Record<string, true | undefined>>({})
  return {
    isWaiting: (id: string) => waiting[`worker:${id}`] === true,
    setWaiting: (id: string, pending: boolean) => setWaiting(`worker:${id}`, pending ? true : undefined),
  }
}
