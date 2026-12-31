import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { workerInfoStore } from '~/stores/workerInfo.store'

export interface NotificationWorkerOption {
  id: string
  name: string
  online: boolean
}

export function useNotificationWorkers(
  explicit: () => readonly NotificationWorkerOption[] | undefined,
): () => NotificationWorkerOption[] {
  const registry = useWorkerRegistry()
  const [fetched, setFetched] = createSignal<NotificationWorkerOption[]>([])

  createEffect(() => {
    if (explicit() !== undefined || registry !== undefined)
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    void listAllWorkers(controller.signal).then((list) => {
      if (controller.signal.aborted)
        return
      setFetched(list.map(w => ({
        id: w.id,
        name: workerInfoStore.getName(w.id) || w.id,
        online: w.online,
      })))
    }).catch(() => {})
  })

  return createMemo<NotificationWorkerOption[]>(() => {
    const provided = explicit()
    if (provided !== undefined)
      return [...provided]
    if (registry !== undefined) {
      return registry.workers().map(w => ({
        id: w.id,
        name: workerInfoStore.getName(w.id) || w.id,
        online: w.online,
      }))
    }
    return fetched()
  })
}
