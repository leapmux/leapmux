import type { Accessor, Component } from 'solid-js'
import type { LaunchBinding } from './useLauncher'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { ComputerAvailability } from '~/generated/proto/leapmux/v1/computer_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { workerComputer } from '~/api/workerRpc'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { computerSetup } from '~/components/computer/computerCommands'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { ComputerPolicyMode, ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { resetOnlinePrefetch, shouldPrefetchOnline, workerInfoStore } from '~/stores/workerInfo.store'
import { COMPUTER_SESSION_MODE_LABELS, computerHostIssue, computerSessionMode } from './computerLaunch'
import { useActionRef } from './launcherHelpers'
import * as css from './TabLauncher.css'

const MODE_OPTIONS = [
  { key: ComputerSessionMode.PHYSICAL, label: COMPUTER_SESSION_MODE_LABELS[ComputerSessionMode.PHYSICAL] },
  { key: ComputerSessionMode.VIRTUAL, label: COMPUTER_SESSION_MODE_LABELS[ComputerSessionMode.VIRTUAL] },
] as const

export interface ComputerLaunchFieldsProps {
  launch: LaunchBinding<'computer'>
  /** The online Workers of the account, which the menu offers. */
  workers: Accessor<readonly Worker[]>
  blocked: boolean
  selected: boolean
  submitRef: (submit: (() => void) | undefined) => void
  refreshRef: (refresh: (() => Promise<void>) | undefined) => void
  onPickerClose: () => void
  /** Open the tab with the fields of the form. */
  onOpen: () => void
}

/** The Computer fields: the Worker whose desktop the tab shows, and the kind of the desktop session. */
export const ComputerLaunchFields: Component<ComputerLaunchFieldsProps> = (props) => {
  const registry = useWorkerRegistry()
  // The keyed launcher binds each instance to one local draft.
  const { form, edit, draft } = untrack(() => props.launch)

  // The first Worker can come from the tab on screen. When that Worker is offline, start without a
  // Worker, as the launcher of an empty tile does.
  let checkedInheritedWorker = false
  createEffect(() => {
    if (checkedInheritedWorker || !registry?.loaded())
      return
    checkedInheritedWorker = true
    const workerId = untrack(() => form.workerId)
    const inherited = !draft.origin.exact && workerId === draft.origin.workerId
    if (workerId && inherited && computerHostIssue(untrack(props.workers), workerId))
      edit({ workerId: '' }, false)
  })
  // With several online Workers, the user selects the desktop to control.
  createEffect(() => {
    const [only, ...others] = props.workers()
    if (!form.workerId && only && others.length === 0)
      edit({ workerId: only.id }, false)
  })
  // The operating system of the Worker decides the default session mode.
  createEffect(on(() => form.workerId, (workerId) => {
    if (workerId)
      void workerInfoStore.fetchWorkerInfo(workerId)
  }))

  // The Worker refuses to create the first tab while Computer Use is off.
  // Show the same opt-in command here that a previously open tab offers.
  const [disabledHost, setDisabledHost] = createSignal<ComputerAvailability>()
  const [revision, refresh] = createSignal(0)
  const selectedHost = () => props.selected && !computerHostIssue(props.workers(), form.workerId) ? form.workerId : undefined
  createEffect(on([selectedHost, revision], ([workerId]) => {
    setDisabledHost(undefined)
    if (!workerId)
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    void workerComputer.getComputerAvailability(workerId, {}, { signal: controller.signal }).then((host) => {
      if (!controller.signal.aborted && host.effectivePolicy === ComputerPolicyMode.OFF && host.enableCommand)
        setDisabledHost(host)
    }).catch(() => {
      // The Worker checks the policy again on open even if this hint is unavailable.
    })
  }))

  const options = createMemo((): SelectMenuOption[] => props.workers().map(worker => ({
    value: worker.id,
    label: workerInfoStore.getName(worker.id) || worker.id,
    leading: () => <WorkerIcon workerId={worker.id} size="xs" />,
  })))
  const prefetchNames = () => {
    for (const worker of props.workers()) {
      if (shouldPrefetchOnline(worker.id))
        void workerInfoStore.fetchWorkerInfo(worker.id)
    }
  }
  const submitDisabled = () => props.blocked || computerHostIssue(props.workers(), form.workerId) !== undefined
  const submit = () => {
    if (!submitDisabled())
      props.onOpen()
  }

  useActionRef(() => props.submitRef, submit)
  useActionRef(() => props.refreshRef, async () => {
    refresh(value => value + 1)
    resetOnlinePrefetch()
    const workerId = untrack(() => form.workerId)
    await Promise.allSettled([
      registry?.refetch(),
      workerId
        ? workerInfoStore.fetchWorkerInfo(workerId, { force: true })
        : undefined,
    ])
  })

  return (
    <form
      aria-label="Open Computer"
      class={css.form}
      onSubmit={(event) => {
        event.preventDefault()
        submit()
      }}
    >
      <div class={css.card} data-testid="computer-launch-fields">
        <LabeledField label="Host Worker">
          <SelectMenu
            ariaLabel="Host Worker"
            value={form.workerId}
            onChange={workerId => edit({ workerId })}
            emptyLabel="No Workers online"
            placeholder="Select a Worker"
            options={options()}
            onOpen={prefetchNames}
            onClose={() => props.onPickerClose()}
            data-testid="computer-launch-worker"
          />
        </LabeledField>
        <LabeledField label="Session mode">
          <PillGroup
            label="Session mode"
            small
            options={MODE_OPTIONS}
            selectedKey={computerSessionMode(form)}
            onSelect={mode => edit({ mode })}
          />
        </LabeledField>
        <Show when={disabledHost()}>
          {host => (
            <div data-command-context>
              <p>Computer Use is off. Run this command to let agents see and control the screen.</p>
              <CommandSnippet
                {...computerSetup(host(), props.blocked || !draft.workspaceId
                  ? undefined
                  : {
                      workerId: form.workerId,
                      launcher: { workspaceId: draft.workspaceId, tileId: draft.tileId },
                      title: 'Computer Setup',
                    }, '--mode control')}
                testId="computer-launch-enable"
                onSettled={() => refresh(value => value + 1)}
              />
            </div>
          )}
        </Show>
        <div class={css.actions}>
          <button type="submit" data-testid="computer-launch-action" disabled={submitDisabled()}>
            Open Computer
          </button>
        </div>
      </div>
    </form>
  )
}
