import type { Component, JSX } from 'solid-js'
import type { ShownLaunch } from './automationForm'
import type { AvailableShells } from './CommandFields'
import type { AutomationForm } from './useAutomationForm'
import type { AgentLaunchChoices, LaunchPart } from '~/components/shell/AgentLaunchFields'
import type { StoredGitOptions } from '~/components/shell/GitOptions'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { NormalizedLaunchDefault } from '~/stores/accountStore.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import Sparkles from 'lucide-solid/icons/sparkles'
import Terminal from 'lucide-solid/icons/terminal'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show } from 'solid-js'
import { providerFor } from '~/components/chat/providers/registry'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { NoticeBox } from '~/components/common/NoticeBox'
import { PillGroup } from '~/components/common/PillGroup'
import { textLabel } from '~/components/common/textParts.css'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { isTerminalCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import { LaunchDirectories } from '~/components/shell/LaunchDirectories'
import { LauncherContextBar } from '~/components/shell/LauncherContextBar'
import { ShellSelector } from '~/components/shell/ShellSelector'
import { TerminalCommandInput } from '~/components/shell/TerminalCommandInput'
import { useWorkerLaunchFieldState } from '~/components/shell/useWorkerLaunchFieldState'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { GitMode } from '~/hooks/useGitModeState'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { checkoutLabel } from '~/lib/gitRefs'
import { isShellCommandIncomplete } from '~/lib/shellCommand'
import { randomTerminalTitle } from '~/lib/tabTitles'
import { memory } from '~/stores/memory.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { exampleBranch, missingInLaunch, prefixFault, suggestedPrefix } from './automationForm'

/** The example has the time of this moment. */
const clock = createSharedTicker(30_000)

export interface AutomationLaunchFieldsProps {
  form: AutomationForm
  shells: AvailableShells
  /** False for a new Automation. A stored one stays on its machine. */
  isStored: boolean
  /** Whether the account has more than one machine. */
  hasSeveralMachines: boolean
  disabled: boolean
  /** The launch default of a new Automation while neither the user nor the role says something about them. */
  launchDefault: NormalizedLaunchDefault | undefined
  repoGitStore: ReturnType<typeof createRepoGitStore>
  /** The user pressed Cmd/Ctrl+Enter in the instruction. */
  onSave: () => void
  /** Why the launch is not complete, and how the form gets the text of the editor at once. */
  stateRef: (state: { missing: () => string | undefined, sync: () => void } | undefined) => void
  /** Rights and machine notes for a shared-memory tidying Automation, evaluated for the shown provider. */
  tidyNotice?: ((provider: AgentProvider | undefined) => string | undefined) | undefined
}

/** What each run starts: the launcher without the parts that belong to a tab, and what a run does with the folder. */
export const AutomationLaunchFields: Component<AutomationLaunchFieldsProps> = (props) => {
  const labelId = createUniqueId()
  const instructionNotesId = createUniqueId()
  // oxlint-disable-next-line solid/reactivity -- The form lives as long as this component.
  const form = props.form
  const launch = form.launchDraft
  const [choices, setChoices] = createSignal<AgentLaunchChoices>()
  clock.subscribe()

  const shown = createMemo((): ShownLaunch => ({
    provider: choices()?.provider(),
    options: choices()?.options() ?? {},
    defaultOptions: choices()?.defaultOptions() ?? [],
    presets: choices()?.permissionPresets() ?? [],
  }))
  createEffect(() => form.showLaunch(shown()))
  createEffect(() => form.takeStoredPreset(choices()?.permissionPresets() ?? []))
  const stored = form.base?.launch
  const [terminalState, setTerminalState] = createSignal<{ isComplete: () => boolean, isFolderKnown: () => boolean }>()
  const active = () => form.state.runType === 'terminal' ? terminalState() : choices()
  const isFolderKnown = () => active()?.isFolderKnown() ?? false
  createEffect(() => props.stateRef({
    missing: () => missingInLaunch(launch(), { isComplete: active()?.isComplete() ?? false, isFolderKnown: isFolderKnown() }),
    sync: () => {
      if (form.state.runType === 'agent')
        choices()?.sync()
    },
  }))
  onCleanup(() => props.stateRef(undefined))

  const hidden = (): ReadonlySet<LaunchPart> => new Set<LaunchPart>([
    'title',
    'attachments',
    'usage',
    'submit',
    ...(props.hasSeveralMachines ? [] : ['worker'] as const),
    // Only a file sets it for an Automation. The form shows it then, so that nothing is hidden.
    ...(stored?.withoutWorkspaceMemory ? [] : ['workspace-memory'] as const),
    // The dialog says that the machine is offline, and it keeps the fields.
    ...(props.isStored ? ['worker-setup'] as const : []),
  ])
  const git = () => launch().scratch ? undefined : launch().git
  const sharedFolderWarning = (): JSX.Element => {
    const intent = git()
    switch (intent?.mode) {
      case GitMode.CreateBranch:
        return 'Each run creates a branch and switches this folder to it, also while you work there. '
      case GitMode.SwitchBranch:
        return intent.checkoutBranch && (
          <>
            {'Each run switches this folder to '}
            <span class={styles.branch}>{checkoutLabel(intent.checkoutBranch)}</span>
            {', also while you work there. '}
          </>
        )
      default:
        return undefined
    }
  }
  const sharesFolder = () => isFolderKnown() && !launch().scratch && launch().workingDir !== '' && git()?.mode !== GitMode.CreateWorktree
  const neverAsks = () => {
    const provider = choices()?.provider()
    return provider !== undefined && providerFor(provider)?.configuration?.neverAsksForPermission
      ? provider
      : undefined
  }
  /** The prefix has its fault below the field. */
  const faults = () => form.faults().filter(({ field }) => /^agent(?:\.(?!worktree$|new_branch$)|$)/.test(field))

  const gitOptions = (): StoredGitOptions => ({
    ...form.gitOptions,
    branchPrefix: {
      suggestion: () => suggestedPrefix(form.state.name),
      fault: prefixFault,
      refusal: () => form.faultAt('agent.worktree') ?? form.faultAt('agent.new_branch'),
      example: (prefix) => {
        clock.tick()
        return (
          <>
            {'Each run gets its own branch, such as '}
            <span class={styles.branch}>{exampleBranch(prefix, new Date())}</span>
            .
          </>
        )
      },
    },
  })
  const folderNotes = () => (
    <>
      <Show when={git()?.mode === GitMode.CreateWorktree}>
        <p class={styles.note}>LeapMux deletes the worktrees of old runs. Files that Git ignores go with them.</p>
      </Show>
      <Show when={sharesFolder()}>
        <NoticeBox warning>
          {sharedFolderWarning()}
          Runs change your files directly. LeapMux cannot undo that. Only one run works at a time.
        </NoticeBox>
      </Show>
    </>
  )
  const scratchNote = 'Each run starts in a new folder on this Worker. LeapMux deletes the folder together with the run.'
  const lockedReason = () => props.isStored ? 'An Automation stays on its machine.' : undefined
  const TerminalFields = () => {
    const { worker, tree, pathInfo, gitMode, branchResetNonce, refreshGitOptionsRef } = useWorkerLaunchFieldState({
      launch: () => form.launch,
      parentOptions: () => undefined,
      blockedReason: () => undefined,
      repoGitStore: () => props.repoGitStore,
      submitFallback: 'Failed to create terminal',
      randomTitle: randomTerminalTitle,
      submitRef: () => undefined,
      submitBackgroundRef: () => undefined,
    })
    const shell = () => form.state.terminal.shell || props.shells.defaultShell()
    const edit = (patch: Partial<typeof form.state.terminal>) => form.edit({ terminal: { ...form.state.terminal, ...patch } })
    const commandFault = () => form.faultAt('terminal.command')
    setTerminalState({
      isFolderKnown: () => worker.isWorkerOnline() && !pathInfo.loading(),
      isComplete: () => {
        const intent = gitMode.currentIntent()
        return !isTerminalCreateDisabled({
          submitting: !worker.isWorkerOnline(),
          workerId: worker.workerId(),
          workingDir: worker.workingDir(),
          shell: shell(),
          scratch: launch().scratch,
          titleError: null,
          ...(intent ? { git: intent } : {}),
        })
      },
    })
    onCleanup(() => setTerminalState(undefined))
    return (
      <>
        <LauncherContextBar>
          <Show when={props.hasSeveralMachines}>
            <WorkerSelector state={worker} variant="chip" lockedReason={lockedReason()} />
          </Show>
          <ShellSelector variant="chip" state={{ ...props.shells, shell, setShell: value => edit({ shell: value ?? '' }) }} />
          <LaunchDirectories binding={form.launch} location={worker} tree={tree} repoGitStore={props.repoGitStore} scratchNote={scratchNote} />
          <Show when={!launch().scratch && worker.workingDir()}>
            <WorkerGitOptionsSection
              worker={worker}
              pathInfo={pathInfo}
              gitMode={gitMode}
              tree={tree}
              branchResetNonce={branchResetNonce}
              refreshRef={refreshGitOptionsRef}
              stored={gitOptions()}
            />
          </Show>
        </LauncherContextBar>
        {folderNotes()}
        <For each={faults()}>{({ text }) => <div role="alert" class={errorText}>{text}</div>}</For>
        <Show when={form.faultAt('terminal.shell') ?? form.faultAt('terminal')}>
          {text => <div role="alert" class={errorText}>{text()}</div>}
        </Show>
        <div>
          <div class={textLabel} aria-hidden="true">Command</div>
          <TerminalCommandInput
            value={form.state.terminal.command}
            shell={shell()}
            label="Command"
            placeholder="Enter a command for each run"
            disabled={props.disabled}
            maxHeight={320}
            ariaDescribedBy={instructionNotesId}
            ariaInvalid={commandFault() !== undefined}
            onInput={command => edit({ command })}
          />
        </div>
        <div id={instructionNotesId}>
          <Show when={commandFault()}>{text => <div role="alert" class={errorText}>{text()}</div>}</Show>
          <Show when={isShellCommandIncomplete(form.state.terminal.command, shell())}>
            <NoticeBox warning>The command has an open quote. Check it before you save.</NoticeBox>
          </Show>
          <p class={styles.note}>Each run opens a terminal. When the command exits, the run ends and the output stays in the tab.</p>
        </div>
      </>
    )
  }

  return (
    <div class={styles.group} role="group" aria-labelledby={labelId}>
      <div id={labelId} class={textLabel}>Each run starts</div>
      <Show when={!form.state.tidiesMemory}>
        <PillGroup<'agent' | 'terminal'>
          label="Run type"
          options={[
            { key: 'agent', label: 'Agent', icon: Sparkles, showLabel: true },
            { key: 'terminal', label: 'Terminal', icon: Terminal, showLabel: true },
          ]}
          selectedKey={form.state.runType}
          disabled={props.disabled}
          onSelect={(runType) => {
            if (form.state.runType === 'agent')
              choices()?.sync()
            form.edit({ runType })
          }}
        />
      </Show>
      <Show when={form.state.runType === 'agent'} fallback={<TerminalFields />}>
        <AgentLaunchFields
          launch={form.launch}
          repoGitStore={props.repoGitStore}
          formTitle="Each run starts"
          resumable={false}
          hide={hidden()}
          workerLockedReason={lockedReason()}
          remembersChoices={false}
          roleMode="automation"
          launchDefault={props.isStored ? undefined : props.launchDefault}
          enterMode="new-line"
          editorLabel="Instruction"
          editorPlaceholder="What should the agent do in each run?"
          editorInvalid={form.faultAt('instruction') !== undefined}
          editorDescribedBy={instructionNotesId}
          editorDisabled={props.disabled}
          editorDisabledPlaceholder=""
          suppressAutoFocus={() => true}
          scratchNote={scratchNote}
          gitOptions={gitOptions()}
          choicesRef={setChoices}
          beforeEditor={(
            <>
              {folderNotes()}
              <Show when={memory()?.settings()?.enabled === false && !form.state.tidiesMemory}>
                <p class={styles.note}>Each run starts without the notes of the earlier ones.</p>
              </Show>
              <Show when={props.tidyNotice?.(choices()?.provider())}>
                {text => <NoticeBox data-testid="automation-tidy-rights">{text()}</NoticeBox>}
              </Show>
              <Show when={neverAsks()}>
                {provider => <NoticeBox warning>{`${agentProviderLabel(provider())} never asks for a permission. Its runs work as with Bypass.`}</NoticeBox>}
              </Show>
              <For each={faults()}>{({ text }) => <div role="alert" tabIndex={-1} data-fault class={errorText}>{text}</div>}</For>
            </>
          )}
          onCreate={() => {
            props.onSave()
            return Promise.resolve(false)
          }}
        />
        <div id={instructionNotesId} class={styles.instructionNotes}>
          <Show when={/^\s*\//.test(launch().prompt)}>
            <p class={styles.note}>A slash command does not run here. The agent reads it as text, and it can use the skill by itself.</p>
          </Show>
          <Show when={form.faultAt('instruction')}>
            {text => <div role="alert" class={errorText}>{text()}</div>}
          </Show>
        </div>
      </Show>
    </div>
  )
}
