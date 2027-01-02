import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Component } from 'solid-js'
import type { AutomationFault } from './automationForm'
import type { AutomationFormOptions } from './useAutomationForm'
import type { AskedTime } from './useNextStart'
import type { AutomationCommandOutcome, AutomationSpec, PreviewAutomationTimeResponse, TestAutomationCommandRequestSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import type { GetMemoryTidyStatusResponse } from '~/generated/proto/leapmux/v1/memory_pb'
import type { NormalizedLaunchDefault } from '~/stores/accountStore.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, createSignal, createUniqueId, For, Match, onCleanup, Show, Switch, untrack } from 'solid-js'
import { workerMemory } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ClippedText } from '~/components/common/ClippedText'
import { Dialog } from '~/components/common/Dialog'
import { DiscardDialog } from '~/components/common/DiscardDialog'
import { createDiscardGuard } from '~/components/common/discardGuard'
import { NoticeBox } from '~/components/common/NoticeBox'
import { Spinner } from '~/components/common/Spinner'
import { textLabel } from '~/components/common/textParts.css'
import { showInfoToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { useActionRef } from '~/components/shell/launcherHelpers'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { formatErrorMessage } from '~/lib/errors'
import { showHiddenInCode } from '~/lib/hiddenCharacters'
import { generateId } from '~/lib/sync/id'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { TIDY_RIGHTS_SENTENCES } from './automationContent'
import { AutomationEvents } from './AutomationEvents'
import { changesText, draftOf, missingText, newDraft, runOptionsText } from './automationForm'
import { AutomationLaunchFields } from './AutomationLaunchFields'
import { AutomationOptionsDialog, RunOptionFields } from './AutomationOptionsDialog'
import { firstFault } from './faultFocus'
import { onSaveKey } from './saveKey'
import { useAutomationForm } from './useAutomationForm'

/** A machine of the account. */
export interface AutomationMachine {
  id: string
  name: string
  online: boolean
  os?: string | undefined
}

/** An Automation as its machine has it now. */
export interface PresentAutomation {
  spec: AutomationSpec
  revision: bigint
}

/** The Automation to edit. Its spec stands only on its machine, so it arrives later. */
export interface EditedAutomation {
  automationId: string
  name: string
  workerId: string
  workspaceId: string
  stored:
    | { kind: 'loading' }
    | { kind: 'failed', reason: string, onRetry: () => void }
    | { kind: 'loaded' } & PresentAutomation
}

export interface AutomationSave {
  /** A new Automation keeps its ID when the user saves again after a lost answer. */
  automationId: string
  workerId: string
  spec: AutomationSpec
  /** The version that the user saw. 0 for a new Automation. */
  expectedRevision: bigint
}

export type AutomationSaveResult
  = | { kind: 'saved' }
    /** Some values are wrong. */
    | { kind: 'refused', faults: readonly AutomationFault[] }
    /** Somebody changed the Automation since `expectedRevision`. */
    | { kind: 'conflict', present: PresentAutomation }

export interface AutomationTest {
  workerId: string
  request: MessageInitShape<typeof TestAutomationCommandRequestSchema>
  signal: AbortSignal
}

export interface AutomationPreview {
  workerId: string
  time: AskedTime
  signal: AbortSignal
}

export interface ConfigurationTab {
  visible: boolean
  unavailable: string | undefined
  handleRef: (handle: ConfigurationHandle | undefined) => void
}

export interface ConfigurationHandle {
  isChanged: () => boolean
  saving: () => boolean
}

export interface AutomationDialogProps {
  tab?: ConfigurationTab | undefined
  edited?: EditedAutomation | undefined
  /** Where a new Automation starts: a folder, or complete values that somebody prepared. */
  start?: { workerId?: string, workingDir?: string, spec?: AutomationSpec } | undefined
  machines: readonly AutomationMachine[]
  /** The launch default of a new Automation while neither the user nor the role says something. */
  launchDefault: NormalizedLaunchDefault | undefined
  repoGitStore: ReturnType<typeof createRepoGitStore>
  /** An error means that nobody knows whether the machine saved it. */
  onSave: (save: AutomationSave) => Promise<AutomationSaveResult>
  /** Run a command once, without a change of anything. */
  onTest: (test: AutomationTest) => Promise<AutomationCommandOutcome>
  /** Calculate the next run of a schedule that is not saved yet. */
  onPreview: (preview: AutomationPreview) => Promise<PreviewAutomationTimeResponse>
  onClose: () => void
}

/** One open form. Another version of the Automation opens another form. */
interface OpenForm extends AutomationFormOptions {
  revision: bigint
}

interface Conflict {
  theirs: PresentAutomation
  mine: AutomationSpec
}

/** What the dialog around a form needs from it. */
interface FormHandle {
  isChanged: () => boolean
}

function theirVersion({ theirs }: Conflict, before: AutomationSpec): string {
  const changes = changesText(theirs.spec, before)
  return changes === ''
    ? 'Their version has the same values.'
    : `Their version: ${changes}.`
}

interface FormProps extends AutomationDialogProps {
  automationId: string
  open: OpenForm
  onOpen: (open: OpenForm) => void
  /** Get the function that removes the offer to undo. */
  onUndo: (dismiss: () => void) => void
  saving: boolean
  onSaving: (saving: boolean) => void
  conflict: Conflict | undefined
  onConflict: (conflict: Conflict | undefined) => void
  isOffline: boolean
  offlineNotice: () => ReturnType<Component>
  machineOf: (workerId: string) => AutomationMachine | undefined
  onCancel: () => void
  handleRef: (handle: FormHandle | undefined) => void
}

/** The fields and the buttons of one open form. */
const Form: Component<FormProps> = (props) => {
  const id = createUniqueId()
  // oxlint-disable-next-line solid/reactivity -- Another version opens another form.
  const { revision, ...options } = props.open
  let section!: HTMLElement
  const form = useAutomationForm(options, () => !props.tab || (props.tab.visible && section.contains(document.activeElement)))
  const [launcher, setLauncher] = createSignal<{ missing: () => string | undefined, sync: () => void }>()
  const [optionsOpen, setOptionsOpen] = createSignal(false)
  const [problem, setProblem] = createSignal<string>()
  const [tidyStatus, setTidyStatus] = createSignal<GetMemoryTidyStatusResponse>()
  const single = form.state.events.length === 1 ? form.state.events[0]!.key : undefined
  const [openEvents, setOpenEvents] = createSignal<ReadonlySet<string>>(new Set(single === undefined ? [] : [single]))
  let isAlive = true
  onCleanup(() => {
    isAlive = false
  })

  const isChanged = () => {
    launcher()?.sync()
    return form.isChanged()
  }
  useActionRef(() => props.handleRef, { isChanged })

  const isStored = () => props.edited !== undefined
  const workerId = createMemo(() => form.launchDraft().workerId)
  let tidyFetchToken = 0
  createEffect(() => {
    const id = workerId()
    const tidies = form.state.tidiesMemory
    const machine = props.machineOf(id)
    const token = ++tidyFetchToken
    setTidyStatus(undefined)
    if (!tidies || !id || machine?.online === false)
      return
    void workerMemory.getMemoryTidyStatus(id, {}).then(
      (resp) => {
        if (isAlive && token === tidyFetchToken)
          setTidyStatus(resp)
      },
      () => {
        // When this call fails, the numbers do not show and the other fields stay.
        if (isAlive && token === tidyFetchToken)
          setTidyStatus(undefined)
      },
    )
  })
  const tidyNotice = (provider: AgentProvider | undefined): string | undefined => {
    if (!form.state.tidiesMemory)
      return undefined
    const machine = props.machineOf(workerId())
    const machineName = machine?.name || workerInfoStore.getName(workerId()) || workerId()
    const machineOs = (machine?.os ?? workerInfoStore.getOs(workerId()) ?? '').toLowerCase()
    const status = tidyStatus()
    const parts = [TIDY_RIGHTS_SENTENCES]
    if (status && status.repositories > 0 && machineName)
      parts.push(`${machineName} has a folder of ${status.repositoriesWithFolder} of your ${status.repositories} repositories.`)
    if (provider === AgentProvider.COMMAND_CODE)
      parts.push('Command Code can change the memory only with Bypass permissions.')
    if (machineOs === 'windows')
      parts.push('On Windows, the agent asks before each command, except with Bypass permissions.')
    return parts.join(' ')
  }
  const place = () => {
    const { scratch, workingDir } = form.launchDraft()
    return [workerId(), scratch, workingDir].join('\n')
  }
  const hasCheck = createMemo(() => form.state.events.some(({ kind }) => kind === 'check'))
  // One list for all commands of the form. The options show the shell of a condition at once.
  const shells = useAvailableShells(workerId, () => !!props.tab || form.state.runType === 'terminal' || hasCheck() || form.state.condition.command !== '' || optionsOpen())
  const test = (command: AutomationTest['request']['command'], signal: AbortSignal) =>
    props.onTest({ workerId: workerId(), request: { command: command!, launch: form.spec().launch! }, signal })

  /** Why the main button is off. A value that is too long says it at its control, so the button repeats the text. */
  const blocked = createMemo(() => {
    if (props.isOffline)
      return undefined
    const machine = props.machineOf(workerId())
    return (machine?.online === false ? `${machine.name} is offline.` : undefined)
      ?? missingText(form.spec(), launcher()?.missing())
      ?? form.limits()[0]?.text
  })
  const canSave = () => !props.saving && !props.isOffline && blocked() === undefined

  const refuse = (faults: readonly AutomationFault[]) => {
    form.refuse(faults)
    const wrong = form.state.events.filter(({ key }) => form.faults().some(({ field }) => field === key || field.startsWith(`${key}.`)))
    if (wrong.length > 0)
      setOpenEvents(new Set(wrong.map(({ key }) => key)))
    // The fields are on again after this step.
    queueMicrotask(() => {
      if (!isAlive || untrack(() => props.tab && !props.tab.visible))
        return
      const first = firstFault(section)
      first?.scrollIntoView({ block: 'center' })
      // The dialog above this one takes the focus to the field.
      if (first?.dataset.fault === 'run-options')
        setOptionsOpen(true)
      else
        first?.focus({ preventScroll: true })
    })
  }

  const save = async (spec: AutomationSpec, expectedRevision: bigint) => {
    props.onSaving(true)
    setProblem(undefined)
    let result: AutomationSaveResult
    try {
      result = await props.onSave({ automationId: props.automationId, workerId: workerId(), spec, expectedRevision })
    }
    catch (error) {
      if (isAlive) {
        props.onSaving(false)
        setProblem(formatErrorMessage(error, 'LeapMux did not save the Automation.'))
      }
      return
    }
    if (!isAlive)
      return
    props.onSaving(false)
    switch (result.kind) {
      case 'saved':
        props.onClose()
        break
      case 'refused':
        props.onConflict(undefined)
        refuse(result.faults)
        break
      case 'conflict':
        props.onConflict({ theirs: result.present, mine: spec })
        break
    }
  }
  const saveNow = () => {
    launcher()?.sync()
    if (!canSave())
      return
    if (isStored() && !form.isChanged())
      props.onClose()
    else
      void save(form.spec(), revision)
  }

  const showTheirs = ({ theirs }: Conflict) => {
    const mine: OpenForm = { ...options, ...form.snapshot(), revision }
    const { onOpen, onUndo } = props
    props.onConflict(undefined)
    onOpen({ draft: draftOf(theirs.spec, workerId()), base: theirs.spec, workspaceId: options.workspaceId, revision: theirs.revision })
    onUndo(showInfoToast('The form shows their version now.', { label: 'Undo', run: () => onOpen(mine) }))
  }

  const condition = () => {
    const lines = form.state.condition.command.split('\n').filter(line => line.trim() !== '')
    return lines.length === 0
      ? undefined
      : { start: showHiddenInCode(lines.length === 1 ? lines[0]! : `${lines[0]} …`), whole: showHiddenInCode(form.state.condition.command) }
  }
  const optionFaults = () => ['only_if', 'only_if_shell', 'stop_after'].flatMap(field => form.faultAt(field) ?? [])
  /** Faults of values that this form does not show. Each other one stands below its control. */
  const otherFaults = () => form.faults().filter(({ field }) => !/^(?:name|events|instruction|only_if|only_if_shell|stop_after|terminal(?:\..*)?|agent(?:\..*)?)$/.test(field)
    && !form.state.events.some(({ key }) => field === key || field.startsWith(`${key}.`)))

  return (
    <>
      <section ref={section} class={styles.form} hidden={props.conflict !== undefined} onKeyDown={e => onSaveKey(e, saveNow)}>
        {props.offlineNotice()}
        <fieldset class={styles.fields} disabled={props.saving || props.isOffline}>
          <div>
            <label class={textLabel} for={`${id}-name`}>Name</label>
            <input
              id={`${id}-name`}
              type="text"
              class={styles.textField}
              value={form.state.name}
              aria-invalid={form.faultAt('name') !== undefined}
              aria-describedby={form.faultAt('name') === undefined ? undefined : `${id}-name-fault`}
              onInput={e => form.edit({ name: e.currentTarget.value })}
            />
            <Show when={form.faultAt('name')}>
              {text => <div id={`${id}-name-fault`} role="alert" class={errorText}>{text()}</div>}
            </Show>
          </div>
          <AutomationEvents
            automationId={props.edited?.automationId}
            form={form}
            open={openEvents()}
            onOpen={key => setOpenEvents(new Set([key]))}
            shells={shells}
            place={place()}
            workerId={workerId()}
            onPreview={(time, signal) => props.onPreview({ workerId: workerId(), time, signal })}
            onTest={({ command, intervalSeconds, shell }, signal) => test({ case: 'check', value: { command, intervalSeconds, shell } }, signal)}
            tidiesMemory={form.state.tidiesMemory}
            tidyStatus={tidyStatus()}
          />
          <AutomationLaunchFields
            shells={shells}
            form={form}
            isStored={isStored()}
            hasSeveralMachines={props.machines.length > 1}
            disabled={props.saving || props.isOffline}
            launchDefault={props.launchDefault}
            repoGitStore={props.repoGitStore}
            onSave={saveNow}
            stateRef={setLauncher}
            tidyNotice={tidyNotice}
          />
          <Show
            when={props.tab}
            fallback={(
              <div class={styles.runOptions}>
                <Show when={condition()}>
                  {command => (
                    <div class={styles.conditionLine} data-testid="automation-condition">
                      <span class={styles.conditionLabel}>Only if</span>
                      <ClippedText text={command().whole} class={styles.conditionCommand} showWhen="always">{command().start}</ClippedText>
                    </div>
                  )}
                </Show>
                <div class={styles.runOptionsLine}>
                  <span class={styles.note} data-testid="automation-run-options">{runOptionsText(form.state)}</span>
                  <button type="button" class="outline small" onClick={() => setOptionsOpen(true)}>Change…</button>
                </div>
                <For each={optionFaults()}>{text => <div role="alert" tabIndex={-1} data-fault="run-options" class={errorText}>{text}</div>}</For>
              </div>
            )}
          >
            <div class={styles.runOptions} role="group" aria-label="Run Options">
              <div class={textLabel}>Options for each run</div>
              <RunOptionFields
                options={form.state}
                shells={shells}
                faultAt={form.faultAt}
                place={place()}
                onTest={(value, signal) => test({ case: 'onlyIf', value }, signal)}
                onChange={form.edit}
              />
            </div>
          </Show>
        </fieldset>
      </section>
      <Show when={props.conflict}>
        {now => (
          <section>
            <div class={styles.group}>
              <NoticeBox warning>Somebody changed this Automation while you edited it.</NoticeBox>
              <NoticeBox>{theirVersion(now(), options.base!)}</NoticeBox>
            </div>
          </section>
        )}
      </Show>
      <Show when={problem() ?? otherFaults()[0]}>
        <div class={styles.notices}>
          <Show when={problem()}>{text => <NoticeBox warning>{text()}</NoticeBox>}</Show>
          <For each={otherFaults()}>{({ text }) => <NoticeBox warning>{text}</NoticeBox>}</For>
        </div>
      </Show>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={props.saving} onClick={() => props.onCancel()}>Cancel</button>
        <Switch>
          <Match when={props.conflict}>
            {now => (
              <>
                <button type="button" class="outline" disabled={props.saving} onClick={() => showTheirs(now())}>Show Their Version</button>
                <button type="button" disabled={props.saving || props.isOffline} onClick={() => void save(now().mine, now().theirs.revision)}>
                  <Show when={props.saving}><Spinner /></Show>
                  Save Mine
                </button>
              </>
            )}
          </Match>
          <Match when={!props.conflict}>
            <Tooltip text={props.saving ? undefined : blocked()}>
              <button type="button" disabled={!canSave()} data-testid="automation-save" onClick={saveNow}>
                <Show when={props.saving}><Spinner /></Show>
                {isStored() ? 'Save' : 'Create Automation'}
              </button>
            </Tooltip>
          </Match>
        </Switch>
      </footer>
      <Show when={optionsOpen()}>
        <AutomationOptionsDialog
          options={{ condition: { ...form.state.condition }, runLimitMs: form.state.runLimitMs, notifyWhenDone: form.state.notifyWhenDone }}
          shells={shells}
          faultAt={form.faultAt}
          place={place()}
          onTest={(value, signal) => test({ case: 'onlyIf', value }, signal)}
          onDone={form.edit}
          onClose={() => setOptionsOpen(false)}
        />
      </Show>
    </>
  )
}

/** Create an Automation, or change one. */
export const AutomationDialog: Component<AutomationDialogProps> = (props) => {
  /** The form for the first version that arrives. A later one never replaces what the user sees. */
  const firstForm = (): OpenForm | undefined => {
    const { edited, start } = props
    if (!edited) {
      const at = { workerId: start?.workerId ?? '', workingDir: start?.workingDir ?? '' }
      return { draft: start?.spec ? draftOf(start.spec, at.workerId) : newDraft(at), base: undefined, workspaceId: '', revision: 0n }
    }
    if (edited.stored.kind !== 'loaded')
      return undefined
    const { spec, revision } = edited.stored
    return { draft: draftOf(spec, edited.workerId), base: spec, workspaceId: edited.workspaceId, revision }
  }
  const [open, setOpen] = createSignal(untrack(firstForm))
  const [saving, setSaving] = createSignal(false)
  const [conflict, setConflict] = createSignal<Conflict>()
  const [handle, setHandle] = createSignal<FormHandle>()
  const automationId = untrack(() => props.edited?.automationId) ?? generateId()
  let dismissUndo: (() => void) | undefined
  onCleanup(() => dismissUndo?.())

  createEffect(() => {
    if (!open())
      setOpen(firstForm())
  })

  const isChanged = () => conflict() !== undefined || (handle()?.isChanged() ?? false)
  useActionRef(() => props.tab?.handleRef, { isChanged, saving })
  const guard = createDiscardGuard({ isChanged })
  const close = () => guard.leave(props.onClose)
  const machineOf = (workerId: string) => props.machines.find(({ id }) => id === workerId)
  const unavailable = () => {
    const machine = props.edited && machineOf(props.edited.workerId)
    if (machine?.online === false)
      return `${machine.name} is offline. You can change this Automation when it is back.`
    return props.tab?.unavailable
  }
  const offlineNotice = () => (
    <Show when={unavailable()}>
      {text => <NoticeBox warning class={styles.topNotice}>{text()}</NoticeBox>}
    </Show>
  )
  const failure = () => {
    const stored = props.edited?.stored
    return stored?.kind === 'failed' ? stored : undefined
  }

  const content = () => (
    <>
      <Show
        when={open()}
        keyed
        fallback={(
          <>
            <section>
              <Show when={!unavailable()} fallback={offlineNotice()}>
                <Show
                  when={failure()}
                  fallback={(
                    <NoticeBox>
                      <Spinner />
                      {' Reading the Automation…'}
                    </NoticeBox>
                  )}
                >
                  {now => <NoticeBox warning actions={<button type="button" class="outline small" onClick={() => now().onRetry()}>Retry</button>}>{now().reason}</NoticeBox>}
                </Show>
              </Show>
            </section>
            <footer class={actionsFooter}>
              <button type="button" class="outline" onClick={close}>Cancel</button>
              <button type="button" disabled>Save</button>
            </footer>
          </>
        )}
      >
        {current => (
          <Form
            {...props}
            automationId={automationId}
            open={current}
            onOpen={setOpen}
            onUndo={(dismiss) => { dismissUndo = dismiss }}
            saving={saving()}
            onSaving={setSaving}
            conflict={conflict()}
            onConflict={setConflict}
            isOffline={unavailable() !== undefined}
            offlineNotice={offlineNotice}
            machineOf={machineOf}
            onCancel={close}
            handleRef={setHandle}
          />
        )}
      </Show>
      <DiscardDialog guard={guard} what="Changes" />
    </>
  )

  return (
    <Show
      when={props.tab}
      fallback={(
        <Dialog
          title={props.edited ? `Edit ${props.edited.name}` : 'New Automation'}
          huge={conflict() === undefined && open() !== undefined}
          class={conflict() || !open() ? styles.smallDialog : styles.dialog}
          busy={saving()}
          onClose={close}
          data-testid="automation-dialog"
        >
          {content()}
        </Dialog>
      )}
    >
      {content()}
    </Show>
  )
}
