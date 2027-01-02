import type { Component } from 'solid-js'
import type { ConfigurationTab, EditedAutomation, PresentAutomation } from './AutomationDialog'
import type { AutomationFormTarget } from './automationShell'
import type { LaunchLocation } from '~/components/shell/launchContext'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { formatErrorMessage } from '~/lib/errors'
import { accountStore } from '~/stores/accountStore.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { previewAutomationTime, readAutomation, saveAutomation, testAutomationCommand } from './automationCalls'
import { AutomationDialog } from './AutomationDialog'
import { automationFormTarget, closeAutomationForm } from './automationShell'

export interface AutomationFormHostProps {
  /** The machine and the folder of the tab on screen. A new Automation starts there while this machine is online. */
  shown: () => LaunchLocation
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

/** The Automation to edit, as its machine gives it. A machine that comes back gets another call. */
function useStoredAutomation({ workerId, automationId }: Pick<EditedAutomation, 'automationId' | 'workerId'>, isOnline: () => boolean) {
  const [stored, setStored] = createSignal<EditedAutomation['stored']>({ kind: 'loading' })
  const { run } = createGuardedFetch<void, PresentAutomation>({
    fetch: (_, signal) => readAutomation(workerId, automationId, signal),
    applySuccess: present => setStored({ kind: 'loaded', ...present }),
    onError: err => setStored({ kind: 'failed', reason: formatErrorMessage(err, 'The machine did not answer.'), onRetry: read }),
  })
  function read(): void {
    setStored({ kind: 'loading' })
    void run()
  }
  createEffect(() => {
    if (isOnline() && untrack(stored).kind !== 'loaded')
      read()
  })
  return stored
}

/** The form with the machines of the account. */
export const ConnectedForm: Component<{
  target: AutomationFormTarget
  repoGitStore: AutomationFormHostProps['repoGitStore']
  shown?: AutomationFormHostProps['shown']
  tab?: ConfigurationTab
  onClose: () => void
}> = (props) => {
  const registry = useWorkerRegistry()
  const machines = createMemo(() => (registry?.workers() ?? []).map(({ id, online }) => ({
    id,
    online,
    name: workerInfoStore.getName(id) || id,
    os: workerInfoStore.getOs(id),
  })))
  const isOnline = (workerId: string) => machines().some(({ id, online }) => id === workerId && online)

  // oxlint-disable-next-line solid/reactivity -- Another target opens another form.
  const { target } = props
  const stored = target.kind === 'edit' ? useStoredAutomation(target, () => isOnline(target.workerId)) : undefined
  const shown = untrack(() => props.shown?.())
  const start = target.kind === 'new'
    ? target.prepared ?? (shown && untrack(() => isOnline(shown.workerId)) ? shown : undefined)
    : undefined

  return (
    <AutomationDialog
      tab={props.tab}
      edited={target.kind === 'edit' && stored ? { ...target, stored: stored() } : undefined}
      start={start}
      machines={machines()}
      // The Worker starts a new Automation with the user's launch defaults when nobody states them.
      launchDefault={accountStore.launchDefaultForNewAutomation()}
      repoGitStore={props.repoGitStore}
      onSave={saveAutomation}
      onTest={testAutomationCommand}
      onPreview={previewAutomationTime}
      onClose={props.onClose}
    />
  )
}

/** The form that a menu or the palette asked for. Mount it once in the shell. */
export const AutomationFormHost: Component<AutomationFormHostProps> = (props) => {
  onCleanup(closeAutomationForm)
  return (
    <Show when={automationFormTarget()} keyed>
      {target => <ConnectedForm {...props} target={target} onClose={closeAutomationForm} />}
    </Show>
  )
}
