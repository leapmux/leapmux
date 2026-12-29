import type { Component, JSX } from 'solid-js'
import type { ShownLaunch } from './automationForm'
import type { AutomationForm } from './useAutomationForm'
import type { AgentLaunchChoices, LaunchPart } from '~/components/shell/AgentLaunchFields'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { NormalizedLaunchDefault } from '~/stores/accountStore.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show } from 'solid-js'
import { providerFor } from '~/components/chat/providers/registry'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { NoticeBox } from '~/components/common/NoticeBox'
import { textLabel } from '~/components/common/textParts.css'
import { AgentLaunchFields } from '~/components/shell/AgentLaunchFields'
import { GitMode } from '~/hooks/useGitModeState'
import { createSharedTicker } from '~/lib/createSharedTicker'
import { checkoutLabel } from '~/lib/gitRefs'
import { memory } from '~/stores/memory.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './automation.css'
import { exampleBranch, missingInLaunch, prefixFault, suggestedPrefix } from './automationForm'

/** The example has the time of this moment. */
const clock = createSharedTicker(30_000)

export interface AutomationLaunchFieldsProps {
  form: AutomationForm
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
  const isFolderKnown = () => choices()?.isFolderKnown() ?? false
  createEffect(() => props.stateRef({
    missing: () => missingInLaunch(launch(), { isComplete: choices()?.isComplete() ?? false, isFolderKnown: isFolderKnown() }),
    sync: () => choices()?.sync(),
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

  return (
    <div class={styles.group} role="group" aria-labelledby={labelId}>
      <div id={labelId} class={textLabel}>Each run starts</div>
      <AgentLaunchFields
        launch={form.launch}
        repoGitStore={props.repoGitStore}
        formTitle="Each run starts"
        resumable={false}
        hide={hidden()}
        workerLockedReason={props.isStored ? 'An Automation stays on its machine.' : undefined}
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
        scratchNote="Each run starts in a new folder on this Worker. LeapMux deletes the folder together with the run."
        gitOptions={{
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
        }}
        choicesRef={setChoices}
        beforeEditor={(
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
    </div>
  )
}
