import type { RepoRef } from '~/stores/tab.helpers'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { isDisconnectError } from '~/api/workerErrors'
import { workerGit } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { showDeletionToast } from './deletionToast'

interface PendingDeletion extends RepoRef {
  operationId: string
  controller?: AbortController
  timer?: ReturnType<typeof setTimeout>
}

// The shell owns these reads so closing the dialog cannot discard a late
// result. A status request never repeats the mutation.
export function createBranchDeletionRecovery(
  online: (workerId: string) => boolean,
  refresh: (workerId: string, path: string) => Promise<unknown>,
) {
  const [pending, setPending] = createSignal<PendingDeletion[]>([])
  let disposed = false

  const stop = (job: PendingDeletion) => {
    clearTimeout(job.timer)
    delete job.timer
    job.controller?.abort()
    delete job.controller
  }

  const finish = (job: PendingDeletion) => {
    stop(job)
    setPending(jobs => jobs.filter(other => other !== job))
    void refresh(job.workerId, job.gitToplevel).catch((err: unknown) => showWarnToast('Failed to refresh Git status', err))
  }

  const check = async (job: PendingDeletion) => {
    const { workerId, operationId } = job
    const controller = new AbortController()
    job.controller = controller
    try {
      const { outcome } = await workerGit.getBranchDeletionStatus(workerId, { operationId }, { signal: controller.signal })
      if (controller.signal.aborted)
        return
      if (outcome.case !== 'pending') {
        finish(job)
        if (outcome.case === 'result' && !outcome.value.deletionError)
          showDeletionToast(`Branch deleted in ${job.gitToplevel}`, { holder: 'branch', id: outcome.value.deletedCommit })
        else if (outcome.case === 'result')
          showWarnToast(outcome.value.deletionError)
        else if (outcome.case === 'refusal')
          showWarnToast(outcome.value)
        else
          showWarnToast(`The Worker has no record of the deletion in ${job.gitToplevel}. Verify the branch before retrying.`)
        return
      }
    }
    catch (err) {
      if (controller.signal.aborted)
        return
      if (!isDisconnectError(err)) {
        finish(job)
        showWarnToast('Could not verify the branch deletion', err)
        return
      }
    }
    delete job.controller
    job.timer = setTimeout(() => {
      delete job.timer
      void check(job)
    }, 2000)
  }

  createEffect(() => {
    for (const job of pending()) {
      if (!online(job.workerId))
        stop(job)
      else if (!job.controller && job.timer === undefined)
        void check(job)
    }
  })
  onCleanup(() => {
    disposed = true
    for (const job of pending())
      stop(job)
  })

  return ({ workerId, gitToplevel }: RepoRef, operationId: string) => {
    if (!disposed) {
      setPending(jobs => jobs.some(job => job.workerId === workerId && job.operationId === operationId)
        ? jobs
        : [
            ...jobs,
            { workerId, gitToplevel, operationId },
          ])
    }
  }
}
