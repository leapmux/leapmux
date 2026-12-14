import type { Accessor } from 'solid-js'
import type { TabParentOptions } from './TabParentPicker'
import type { CheckoutLaunchBinding } from './useLauncher'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, createSignal, on, untrack } from 'solid-js'
import { gitModeStickyKey } from '~/components/workspace/workspaceStartPoint'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { createTitleState } from '~/hooks/createTitleState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { formatErrorMessage } from '~/lib/errors'
import { hasMeaningfulFormContent } from '~/stores/draftTabs.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { useLaunchLocation } from './LaunchDirectories'
import { useActionRef } from './launcherHelpers'
import { useLaunchParentDraft } from './TabParentPicker'
import { canSuggestLaunchDirectory } from './useLauncher'

export interface WorkerLaunchFieldStateOptions {
  launch: Accessor<CheckoutLaunchBinding>
  parentOptions: Accessor<TabParentOptions | undefined>
  blockedReason: Accessor<(() => string | undefined) | undefined>
  repoGitStore: Accessor<ReturnType<typeof createRepoGitStore>>
  fixedWorkerId?: Accessor<string | undefined>
  submitFallback: string
  randomTitle: () => string
  submitRef: Accessor<((submit: (() => void) | undefined) => void) | undefined>
  submitBackgroundRef: Accessor<((submit: (() => void) | undefined) => void) | undefined>
}

export interface BindWorkerLaunchSubmitOptions {
  submitDisabled: () => boolean
  canStickGitMode?: () => boolean
  submit: (
    background: boolean,
    createOpts: { background?: boolean, stickyGitKey?: string } | undefined,
  ) => Promise<boolean>
  onBackgroundStarted?: () => void
}

/**
 * Shared worker-targeted launch field state and submit lifecycle used by both
 * `AgentLaunchFields` and `TerminalLaunchFields`: worker dialog/location
 * wiring, directory tree state, title synchronization, `Create more` /
 * background launch coordination, sticky Git key computation, and keyboard
 * submit ref registration.
 */
export function useWorkerLaunchFieldState(opts: WorkerLaunchFieldStateOptions) {
  const launch = untrack(() => opts.launch())
  const { form } = launch
  const parentDraft = useLaunchParentDraft(launch, opts.parentOptions)
  const initialPathInfoSeed = launch.draft.origin.pathInfoSeed
    && form.workerId === launch.draft.origin.workerId
    && form.workingDir === launch.draft.origin.workingDir
    ? launch.draft.origin.pathInfoSeed
    : undefined
  const dialog = useWorkerDialog({
    submit: { fallback: opts.submitFallback },
    worker: {
      get exact() {
        return form.directoryChoice !== 'suggested'
          || !!launch.draft.origin.exact
          || hasMeaningfulFormContent(launch.draft.forms, launch.draft.origin, launch.mode)
      },
      suggestDefaultDir: () => canSuggestLaunchDirectory(launch),
      readSessionDir: wid => form.directoriesByWorker[wid]?.workingDir,
      ...(opts.fixedWorkerId
        ? { fixedWorkerId: opts.fixedWorkerId }
        : {}),
      preselectedWorkerId: form.workerId,
      defaultWorkingDir: form.workingDir,
    },
    ...(form.git
      ? {
          gitMode: { initialIntent: form.git },
        }
      : {}),
    ...(initialPathInfoSeed
      ? {
          pathInfo: { seed: initialPathInfoSeed },
        }
      : {}),
  })
  const { submit: { submitting, pending, error, setError, run }, gitMode, pathInfo } = dialog
  const worker = useLaunchLocation(launch, dialog)
  const tree = createDirectoryTreeState()

  const title = createTitleState(opts.randomTitle, form.generatedTitle !== undefined
    ? { value: form.title, generated: form.generatedTitle }
    : undefined)
  createEffect(on(title.value, (value, before) => launch.edit({
    title: value,
    generatedTitle: title.isPristine(),
  }, before !== undefined && !title.isPristine())))

  const canBackgroundLaunch = () => Boolean(launch.draft.workspaceId && !launch.draft.origin.forkId)
  const [createMore, setCreateMore] = createSignal(false)
  const [branchResetNonce, setBranchResetNonce] = createSignal(0)

  // One memo, two readers (submit gate + notice): `blockedReason` walks
  // the layout tree, and the submit computation re-runs on every field
  // keystroke — the memo keeps those walks to one per actual change.
  const blockedReason = createMemo(() => opts.blockedReason()?.())

  const baseOptionsOverrides = (): string[] => {
    const items: string[] = []
    if (opts.parentOptions() && parentDraft.placement() === 'child') {
      const parent = parentDraft.parent()
      items.push(parent
        ? `Child of ${tabDisplayLabel(parent)}`
        : 'Child tab')
    }
    if (!title.isPristine() && title.cleaned())
      items.push(`Title: ${title.cleaned()}`)
    return items
  }

  const bindSubmit = (submitOpts: BindWorkerLaunchSubmitOptions) => {
    const runSubmit = async (backgroundOverride?: boolean) => {
      const background = Boolean((backgroundOverride ?? createMore()) && canBackgroundLaunch())
      const allowSticky = submitOpts.canStickGitMode
        ? submitOpts.canStickGitMode()
        : true
      const stickyGitKey = allowSticky && pathInfo.showGitOptions() && worker.workerId() && worker.workingDir()
        ? gitModeStickyKey(worker.workerId(), worker.workingDir())
        : undefined
      const createOpts = background || stickyGitKey
        ? {
            ...(background
              ? { background: true }
              : {}),
            ...(stickyGitKey
              ? { stickyGitKey }
              : {}),
          }
        : undefined
      const started = await submitOpts.submit(background, createOpts)
      if (background && started) {
        title.regenerate()
        setBranchResetNonce(n => n + 1)
        submitOpts.onBackgroundStarted?.()
      }
    }

    const triggerSubmit = (backgroundOverride?: boolean) => {
      if (submitOpts.submitDisabled())
        return
      const isBackground = Boolean((backgroundOverride ?? createMore()) && canBackgroundLaunch())
      if (isBackground) {
        setError(null)
        void runSubmit(true).catch(err => setError(formatErrorMessage(err, opts.submitFallback)))
        return
      }
      void run(() => runSubmit(false))
    }

    const handleSubmit = (e: Event) => {
      e.preventDefault()
      triggerSubmit()
    }

    useActionRef(opts.submitRef, () => triggerSubmit())
    useActionRef(opts.submitBackgroundRef, () => triggerSubmit(true))

    return { triggerSubmit, handleSubmit }
  }

  let refreshGitOptions: (() => Promise<void>) | undefined
  const refreshGitOptionsRef = (fn: (() => Promise<void>) | undefined) => {
    refreshGitOptions = fn
  }

  const refreshCommon = async () => {
    const tasks: Promise<unknown>[] = [
      worker.refreshWorkers(),
    ]
    const wid = untrack(worker.workerId)
    const dir = untrack(worker.workingDir)
    if (wid)
      tasks.push(workerInfoStore.fetchWorkerInfo(wid, { force: true }))
    if (wid && dir) {
      tasks.push(pathInfo.refresh())
      tasks.push(opts.repoGitStore().refresh(wid, dir))
    }
    if (refreshGitOptions)
      tasks.push(refreshGitOptions())
    tree.refreshTree()
    await Promise.allSettled(tasks)
  }

  return {
    parentDraft,
    dialog,
    submitting,
    pending,
    error,
    setError,
    gitMode,
    pathInfo,
    worker,
    tree,
    title,
    canBackgroundLaunch,
    createMore,
    setCreateMore,
    branchResetNonce,
    blockedReason,
    baseOptionsOverrides,
    bindSubmit,
    refreshCommon,
    refreshGitOptionsRef,
  }
}
