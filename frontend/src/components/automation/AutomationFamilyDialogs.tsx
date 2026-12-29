import type { Component } from 'solid-js'
import type { FamilyReach } from './automationActions'
import type { AutomationRef } from './automationShell'
import { createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { NoticeBox } from '~/components/common/NoticeBox'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { AutomationChangeKind } from '~/generated/proto/leapmux/v1/automation_pb'
import * as styles from './automation.css'
import { changeState, failureText, familyReach, offlineNotes } from './automationActions'

const WORDS = {
  pause: {
    kind: AutomationChangeKind.PAUSE,
    verb: 'Pause',
    what: 'No event starts a run until you resume it. A run that works now goes on until it is done.',
  },
  resume: {
    kind: AutomationChangeKind.RESUME,
    verb: 'Resume',
    what: 'Times from the pause start nothing. A problem that is still there starts a run.',
  },
} as const

/** The checkbox for the members of a family that a change can reach, and a note for each machine that it does not reach. */
export const FamilyChoice: Component<{
  verb: 'Delete' | 'Pause' | 'Resume'
  reach: FamilyReach
  checked: boolean
  disabled: boolean
  onChange: (checked: boolean) => void
}> = props => (
  <>
    <Show when={props.reach.members.length > 0}>
      <label class={styles.familyChoice}>
        <input type="checkbox" checked={props.checked} disabled={props.disabled} onChange={event => props.onChange(event.currentTarget.checked)} />
        <span>{`${props.verb} the ${props.reach.members.length === 1 ? 'Automation' : `${props.reach.members.length} Automations`} that its runs created also`}</span>
      </label>
    </Show>
    <For each={offlineNotes(props.reach)}>
      {note => <NoticeBox class={styles.familyNote}>{note}</NoticeBox>}
    </For>
  </>
)

/** Pause or resume an Automation whose runs created others. The user says whether those change also. */
export const AutomationFamilyDialog: Component<{ automation: AutomationRef, change: 'pause' | 'resume', onClose: () => void }> = (props) => {
  const registry = useWorkerRegistry()
  // oxlint-disable-next-line solid/reactivity -- The host shows one dialog for one change.
  const { automation, change } = props
  const words = WORDS[change]
  const reach = createMemo(() => familyReach(automation.automationId, registry?.workers() ?? []))
  const [withFamily, setWithFamily] = createSignal(false)
  const [busy, setBusy] = createSignal(false)
  const [problem, setProblem] = createSignal<string>()
  let isClosed = false
  onCleanup(() => {
    isClosed = true
  })

  const confirm = async () => {
    const { onClose } = props
    setProblem(undefined)
    setBusy(true)
    try {
      await changeState(automation, words.kind, { members: withFamily() ? reach().members : [] })
      if (!isClosed)
        onClose()
    }
    catch (err) {
      setProblem(failureText(err, automation.workerId))
      setBusy(false)
    }
  }

  return (
    <ConfirmDialog
      title={`${words.verb} ${automation.name}`}
      confirmLabel={words.verb}
      busy={busy()}
      onConfirm={() => void confirm()}
      onCancel={() => props.onClose()}
      data-testid="automation-family-dialog"
    >
      <p>{words.what}</p>
      <FamilyChoice verb={words.verb} reach={reach()} checked={withFamily()} disabled={busy()} onChange={setWithFamily} />
      <Show when={problem()}>
        {text => <NoticeBox warning class={styles.familyNote}>{text()}</NoticeBox>}
      </Show>
    </ConfirmDialog>
  )
}
