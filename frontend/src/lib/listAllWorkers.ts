import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { workerClient } from '~/api/clients'
import { fetchAllPages } from '~/lib/fetchAllPages'

/**
 * Read every worker the user owns. The hub answers one page per call, so a
 * single `listWorkers` call hides each worker past the first page.
 */
export async function listAllWorkers(signal?: AbortSignal): Promise<Worker[]> {
  return fetchAllPages(async (page) => {
    const resp = signal
      ? await workerClient.listWorkers({ page }, { signal })
      : await workerClient.listWorkers({ page })
    return { items: resp.workers, page: resp.page }
  }, {
    keyOf: worker => worker.id,
  })
}
