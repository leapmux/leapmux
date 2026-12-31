import type { Accessor, Component, JSX } from 'solid-js'
import type { StoredGitOptions } from './GitOptions'
import type { AdditionalDirectoryCapability } from './LaunchDirectories'
import type { TabParentOptions } from './TabParentPicker'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { PromptAccess } from './useMemoryTask'
import type { AgentCreationSubmission } from './useTabCreation'
import type { AvailableOptionGroup, PermissionPreset, PermissionPresetKind, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRoleView, RoleFile } from '~/generated/proto/leapmux/v1/memory_pb'
import type { AgentSettingsSnapshot, GetAgentSettings } from '~/lib/completion/agentSettings'
import type { CompletionConfig, CompletionTargetContext, CompletionTriggerKind } from '~/lib/completion/types'
import type { SendChord } from '~/lib/editor/keyboardPlugins'
import type { PickerMode } from '~/lib/shortcuts/commands'
import type { NormalizedLaunchDefault } from '~/stores/accountStore.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { clone, create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show, untrack } from 'solid-js'
import { AttachmentStrip } from '~/components/chat/AttachmentStrip'
import { composerAttachments } from '~/components/chat/AttachmentStrip.css'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { openAgentRequestOptions, pluginFor, providerFor } from '~/components/chat/providers/registry'
import { resolveStartupOptionValues } from '~/components/chat/providers/startupOptions'
import { PERMISSION_PRESET_SPECS, permissionPresetsFromProto } from '~/components/chat/providerSettings'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showInfoToast } from '~/components/common/Toast'
import { machineName } from '~/components/memory/memoryNames'
import { isRepositoryRole, isRoleGone, manageRoles, offersRoles } from '~/components/memory/roleMenu'
import { AgentStartupOptions } from '~/components/shell/AgentStartupOptions'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isAgentCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import { LauncherComposerFooter } from '~/components/shell/LauncherComposerFooter'
import { LauncherContextBar } from '~/components/shell/LauncherContextBar'
import { ResumeSessionField } from '~/components/shell/ResumeSessionField'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerLaunchPanel } from '~/components/shell/WorkerLaunchPanel'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { UsageLauncherBadge } from '~/components/usage/UsageLauncherBadge'
import { usePreferences } from '~/context/PreferencesContext'
import { AgentProvider, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { createSessionIdState } from '~/hooks/createSessionIdState'
import { useWorkerAgentProviderSelection } from '~/hooks/useAgentProviderSelection'
import { GitMode } from '~/hooks/useGitModeState'
import { loadAgentCommands } from '~/lib/completion/sources/skillSource'
import { formatErrorMessage } from '~/lib/errors'
import { resolveInstalledDefaultProvider } from '~/lib/launchDefaults'
import { touchRecentLauncherModel } from '~/lib/mruAgentProviders'
import { formatShortcut } from '~/lib/shortcuts/display'
import { randomAgentTitle } from '~/lib/tabTitles'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { defaultPermissionToPreset } from '~/stores/accountStore.store'
import { memory } from '~/stores/memory.store'
import { projectOptionGroups } from '~/stores/tab.helpers'
import { offeredModel } from './agentChoices'
import { canLaunchWithAdditionalDirs, LaunchDirectories } from './LaunchDirectories'
import { findFolderCancelButton, formatLauncherSendHint, PROMPT_MAX_HEIGHT_PX, PROMPT_MIN_HEIGHT_PX, useActionRef } from './launcherHelpers'
import { formatOptionsHint, LaunchOptionsPanel, LaunchOptionsToggle } from './LaunchOptionsDisclosure'
import { RoleChip } from './RoleChip'
import { agentAtNumber, firstThatStarts, missingModel, roleOptions, rolePermissions } from './roleLaunch'
import * as css from './TabLauncher.css'
import { TabParentPicker } from './TabParentPicker'
import { useDraftAttachments } from './useDraftAttachments'
import { useMemoryTask } from './useMemoryTask'
import { useWorkerLaunchFieldState } from './useWorkerLaunchFieldState'

function knownOptionGroupIds(baseGroups: AvailableOptionGroup[]): Set<string> {
  const ids = new Set(baseGroups.map(g => g.id))
  for (const option of optionGroup(baseGroups, OPTION_ID_MODEL)?.options ?? []) {
    for (const subGroup of option.subGroups)
      ids.add(subGroup.id)
  }
  return ids
}

/** Drop baseline-only options (e.g. launch-default or role effort) that are invalid for the active model. */
function filterCompatibleOptions(
  baseGroups: AvailableOptionGroup[],
  baseline: Readonly<Record<string, string>> | undefined,
  overrides: Readonly<Record<string, string>>,
): Record<string, string> | undefined {
  if (!baseline || baseGroups.length === 0)
    return baseline ? { ...baseline } : undefined
  const activeModel = OPTION_ID_MODEL in overrides
    ? overrides[OPTION_ID_MODEL]
    : baseline[OPTION_ID_MODEL]
  const projected = activeModel
    ? projectOptionGroups(baseGroups, { [OPTION_ID_MODEL]: activeModel })
    : baseGroups
  const byId = new Map(projected.map(g => [g.id, g]))
  const knownIds = knownOptionGroupIds(baseGroups)
  const filtered: Record<string, string> = {}
  for (const [id, val] of Object.entries(baseline)) {
    if (id === OPTION_ID_MODEL || !knownIds.has(id)) {
      filtered[id] = val
      continue
    }
    const group = byId.get(id)
    if (group && group.options.some(o => o.id === val))
      filtered[id] = val
  }
  return filtered
}

function mergeOptionValues(
  initial: Readonly<Record<string, string>> | undefined,
  overrides: Readonly<Record<string, string>>,
): Record<string, string> {
  const merged: Record<string, string> = { ...initial }
  for (const [id, val] of Object.entries(overrides)) {
    if (val === '')
      delete merged[id]
    else
      merged[id] = val
  }
  return merged
}

function applyOptionOverride(
  baseGroups: AvailableOptionGroup[],
  currentOverrides: Readonly<Record<string, string>>,
  baselineInitial: Readonly<Record<string, string>> | undefined,
  groupId: string,
  value: string,
): Record<string, string> {
  const next: Record<string, string> = { ...currentOverrides }
  // Resolve non-fork baselines without overlaying currentOverrides[id] onto
  // currentValue: model reads directly from baseGroups, while model-dependent
  // sub-groups project only the active model override so their catalog
  // currentValue stays untouched.
  const baselineFor = (id: string): string | undefined => {
    if (baselineInitial !== undefined)
      return baselineInitial[id]
    if (id === OPTION_ID_MODEL)
      return optionGroup(baseGroups, OPTION_ID_MODEL)?.currentValue
    const activeModel = next[OPTION_ID_MODEL]
    const baselineGroups = activeModel
      ? projectOptionGroups(baseGroups, { [OPTION_ID_MODEL]: activeModel })
      : baseGroups
    return optionGroup(baselineGroups, id)?.currentValue
  }
  const writeGroup = (id: string, val: string) => {
    const baseline = baselineFor(id)
    if (!val) {
      if (baselineInitial?.[id])
        next[id] = ''
      else
        delete next[id]
      return
    }
    if (baseline !== undefined && val === baseline)
      delete next[id]
    else
      next[id] = val
  }

  const beforeGroups = projectOptionGroups(
    baseGroups,
    mergeOptionValues(filterCompatibleOptions(baseGroups, baselineInitial, next), next),
  )
  writeGroup(groupId, value)

  const chosenGroup = optionGroup(beforeGroups, groupId)
  const chosenOption = chosenGroup?.options.find(o => o.id === value)
  for (const effect of chosenOption?.clears ?? [])
    writeGroup(effect.groupId, effect.value)

  if (groupId === OPTION_ID_MODEL) {
    // Prune incompatible non-empty user overrides for the newly chosen model while preserving
    // explicit user clears (`""`) and letting baseline compatibility filter dynamically at projection time.
    const compatibleBaseline = filterCompatibleOptions(baseGroups, baselineInitial, next)
    const afterGroups = projectOptionGroups(baseGroups, mergeOptionValues(compatibleBaseline, next))
    const byId = new Map(afterGroups.map(g => [g.id, g]))
    const knownIds = knownOptionGroupIds(baseGroups)
    for (const [id, val] of Object.entries(next)) {
      if (id === OPTION_ID_MODEL || val === '' || !knownIds.has(id))
        continue
      const group = byId.get(id)
      if (!group || !group.options.some(o => o.id === val))
        delete next[id]
    }
  }
  return next
}

function defaultModelEffortOptions(
  launchDefault: NormalizedLaunchDefault | undefined,
  provider: AgentProvider | undefined,
  catalog: { optionGroups: AvailableOptionGroup[] } | undefined,
  givenByRole: Readonly<Record<string, string>>,
  formOptions: Readonly<Record<string, string>>,
): Record<string, string> {
  if (!launchDefault || provider === undefined || launchDefault.provider === AgentProvider.UNSPECIFIED || launchDefault.provider !== provider)
    return {}
  const baseGroups = catalog?.optionGroups ?? []
  const out: Record<string, string> = {}
  const modelsGroup = optionGroup(baseGroups, OPTION_ID_MODEL)
  const models = modelsGroup?.options ?? []
  let defaultModelId = ''
  if (launchDefault.model) {
    if (models.length === 0) {
      defaultModelId = launchDefault.model
    }
    else {
      const matched = offeredModel(models, launchDefault.model)
      if (matched)
        defaultModelId = matched.id
    }
    if (defaultModelId && !(OPTION_ID_MODEL in givenByRole))
      out[OPTION_ID_MODEL] = defaultModelId
  }
  if (launchDefault.effort && !(OPTION_ID_EFFORT in givenByRole)) {
    const effortKey = pluginFor(provider)?.configuration?.effortGroupKey ?? OPTION_ID_EFFORT
    if (effortKey === OPTION_ID_EFFORT) {
      const effectiveModel = OPTION_ID_MODEL in formOptions
        ? (formOptions[OPTION_ID_MODEL] || modelsGroup?.currentValue || modelsGroup?.defaultValue || '')
        : (givenByRole[OPTION_ID_MODEL]
          || defaultModelId
          || modelsGroup?.currentValue
          || modelsGroup?.defaultValue
          || '')
      const projected = effectiveModel
        ? projectOptionGroups(baseGroups, { [OPTION_ID_MODEL]: effectiveModel })
        : baseGroups
      const effGroup = optionGroup(projected, OPTION_ID_EFFORT)
      if (effGroup && effGroup.options.length > 0) {
        if (effGroup.options.some(option => option.id === launchDefault.effort))
          out[OPTION_ID_EFFORT] = launchDefault.effort
      }
      else if (!effGroup && baseGroups.length === 0) {
        out[OPTION_ID_EFFORT] = launchDefault.effort
      }
    }
  }
  return out
}

/** The parts of the launcher that another host can leave out. */
export type LaunchPart
  /** The choice of the Worker. */
  = | 'worker'
  /** The panel in the place of the fields while no Worker is online. */
    | 'worker-setup'
    | 'title'
    | 'attachments'
  /** The choice to start without the memory of the workspace. */
    | 'workspace-memory'
  /** How much quota is left at this moment. */
    | 'usage'
  /** The button that opens the tab, with **Keep Draft** beside it. */
    | 'submit'

/** What the user chose, for a host that stores the launch and starts no tab. */
export interface AgentLaunchChoices {
  /** The program that the user sees, also when nobody chose it. */
  provider: Accessor<AgentProvider | undefined>
  /** The options that the user chose. The ones of the role, of the launch defaults, and of the program are not among them. */
  options: Accessor<Record<string, string>>
  /** Launch-default option keys explicitly cleared back to the provider's own default. */
  defaultOptions: Accessor<readonly string[]>
  /** The permission presets of the program, once the Worker listed them. */
  permissionPresets: Accessor<readonly PermissionPreset[]>
  /** Whether every choice is complete and possible on the Worker. */
  isComplete: Accessor<boolean>
  /** Whether the Worker said what the folder is. Until then, nobody knows whether it has a Git mode. */
  isFolderKnown: Accessor<boolean>
  /** Take the text of the editor over into the form at once, and not after its usual moment. */
  sync: () => void
}

export interface AgentLaunchFieldsProps {
  launch: LaunchBinding<'agent'>
  parentOptions?: TabParentOptions | undefined
  /** What stands above the launcher, such as the source of a fork. */
  header?: JSX.Element
  /** The accessible name of the launcher. */
  formTitle?: string | undefined
  /** The start whose support for additional folders counts. Without it, a new session or a resumed one. */
  directorySupport?: 'fork' | undefined
  /** The user can select a model, but no other program. */
  providerLocked?: boolean | undefined
  /** What the button for a refresh does in the menu of the models. Without it, it asks each program for its models. */
  onRefreshProviders?: ((refreshSelected: () => Promise<void>) => void) | undefined
  /** False when the launch cannot continue an old session. */
  resumable?: boolean | undefined
  hide?: ReadonlySet<LaunchPart> | undefined
  /** Why the user cannot select another Worker. */
  workerLockedReason?: string | undefined
  /** The accessible name of the editor. */
  editorLabel?: string | undefined
  editorPlaceholder?: string | undefined
  /** Whether somebody refused the text of the editor. */
  editorInvalid?: boolean | undefined
  /** The element that says something about the text. The editor reads this ID once. */
  editorDescribedBy?: string | undefined
  /** `new-line` is for a text that the user writes for later: Enter adds a line, and Cmd/Ctrl+Enter submits. */
  enterMode?: 'preference' | 'new-line' | undefined
  /** What stands between the fields and the editor. */
  beforeEditor?: JSX.Element
  /** False when a choice here must not change the recent models of the launcher. */
  remembersChoices?: boolean | undefined
  /** `'automation'` hides **Agents of …** in the role menu and prevents `only_worker` from switching machines. */
  roleMode?: 'launcher' | 'automation' | undefined
  /**
   * The account launch default (agent, model, effort, and permissions) used when neither the user
   * nor a role provides them. Undefined for forks and stored Automations.
   */
  launchDefault?: NormalizedLaunchDefault | undefined
  /** For a host that stores the choice of the Git mode. */
  gitOptions?: StoredGitOptions | undefined
  /** What happens with a scratch folder of this host. */
  scratchNote?: string | undefined
  choicesRef?: ((choices: AgentLaunchChoices | undefined) => void) | undefined
  editorDisabled?: boolean | undefined
  editorDisabledPlaceholder?: string | undefined
  suppressAutoFocus?: (() => boolean) | undefined
  /** Gets the reader of the draft's settings, and undefined when the form unmounts. */
  settingsRef?: ((settings: GetAgentSettings | undefined) => void) | undefined
  characterPickerRef?: ((open: ((mode: PickerMode) => void) | undefined) => void) | undefined
  focusPromptRef?: ((focus: (() => void) | undefined) => void) | undefined
  writePromptRef?: ((write: ((markdown: string) => boolean | void) | undefined, read?: () => string) => void) | undefined
  submitRef?: ((submit: (() => void) | undefined) => void) | undefined
  submitBackgroundRef?: ((submit: (() => void) | undefined) => void) | undefined
  refreshRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
  onPickerClose?: (() => void) | undefined
  fixedWorkerId?: Accessor<string | undefined>
  defaultAgentProvider?: AgentProvider | undefined
  initialOptions?: Readonly<Record<string, string>> | undefined
  /** The role of the source of a fork. Its options already stand in `initialOptions`. */
  initialRoleId?: string | undefined
  /** Whether the source of a fork started without the memory of its workspace. */
  initialWithoutWorkspaceMemory?: boolean | undefined
  /**
   * When this returns a string, no tab can be placed right now (no
   * workspace, or its tree has not arrived): submit is disabled and the
   * string is shown as the reason before creation is submitted.
   */
  blockedReason?: () => string | undefined
  /**
   * `seedGitFromActiveTab` says whether the caller may copy the active tab's
   * branch onto the new tab while the worker's own status is on its way.
   *
   * Only the plain "use this directory" mode may. Every other mode redirects
   * the agent -- a new or existing worktree, or a different branch -- so the
   * active tab's branch would be the wrong answer for the directory the agent
   * actually lands in. The launch form supplies the selected mode.
   */
  onCreate: (input: AgentCreationSubmission, validate: LaunchEligibilityCheck, options?: { background?: boolean, stickyGitKey?: string }) => Promise<boolean>
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const AgentLaunchFields: Component<AgentLaunchFieldsProps> = (props) => {
  const prefs = usePreferences()
  const enterSends = () => prefs.enterKeyMode() === 'enter-sends'
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const hides = (part: LaunchPart) => props.hide?.has(part) ?? false
  const isResumable = () => props.resumable !== false && !launch.draft.scratch
  const fieldState = useWorkerLaunchFieldState({
    launch: () => props.launch,
    parentOptions: () => props.parentOptions,
    blockedReason: () => props.blockedReason,
    repoGitStore: () => props.repoGitStore,
    fixedWorkerId: () => props.fixedWorkerId?.(),
    submitFallback: 'Failed to create agent',
    randomTitle: randomAgentTitle,
    submitRef: () => props.submitRef,
    submitBackgroundRef: () => props.submitBackgroundRef,
  })
  const {
    parentDraft,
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
    keepDraft,
    setKeepDraft,
    branchResetNonce,
    blockedReason,
    baseOptionsOverrides,
    bindSubmit,
    refreshCommon,
    refreshGitOptionsRef,
  } = fieldState

  const providerSelection = useWorkerAgentProviderSelection(worker.workerId)
  const { recordProviderUse, picker } = providerSelection

  // Folder-scoped roles from the target Worker (user roles with `allowedHere` for this Worker + repository roles).
  const [roleRefreshNonce, setRoleRefreshNonce] = createSignal(0)
  const [folderRolesState, setFolderRolesState] = createSignal<{
    workerId: string
    directory: string
    roles: readonly MemoryRoleView[]
    file: RoleFile | undefined
  } | undefined>()

  const roleDirectory = () => (launch.draft.scratch ? '' : worker.workingDir())
  createEffect(() => {
    const store = memory()
    const wId = worker.workerId()
    const online = worker.isWorkerOnline()
    const dir = roleDirectory()
    // Re-run when the memory store finishes loading or when the role menu opens.
    const statusKind = store?.status().kind
    roleRefreshNonce()
    if (!store || !wId || !online || typeof store.rolesOfFolder !== 'function') {
      setFolderRolesState(undefined)
      return
    }
    if (statusKind === 'loading')
      return
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    void untrack(() => store.rolesOfFolder(wId, dir, abort.signal)).then(
      (response) => {
        if (abort.signal.aborted)
          return
        setFolderRolesState({
          workerId: wId,
          directory: dir,
          roles: response.roles,
          file: response.file,
        })
      },
      () => {
        if (abort.signal.aborted)
          return
        setFolderRolesState(undefined)
      },
    )
  })

  const activeFolderRoles = createMemo(() => {
    const state = folderRolesState()
    return state && state.workerId === worker.workerId() && state.directory === roleDirectory()
      ? state
      : undefined
  })
  const userRoles = createMemo(() => {
    const fetched = activeFolderRoles()?.roles.filter(view => !isRepositoryRole(view.roleId))
    if (fetched)
      return fetched
    const store = memory()
    const fallback = store?.roles() ?? []
    const sourceWorkerId = typeof store?.workerId === 'function' ? store.workerId() : ''
    if (sourceWorkerId !== '' && sourceWorkerId === worker.workerId())
      return fallback
    return fallback.map(view => view.allowedHere.length > 0 ? { ...view, allowedHere: [] } : view)
  })
  const repositoryRoles = createMemo(() =>
    launch.draft.scratch
      ? []
      : (activeFolderRoles()?.roles.filter(view => isRepositoryRole(view.roleId)) ?? []),
  )
  const repositoryFile = createMemo(() => (launch.draft.scratch ? undefined : activeFolderRoles()?.file))
  const allRoles = createMemo(() => [...userRoles(), ...repositoryRoles()])
  const hasRoleListForWorker = () => activeFolderRoles() !== undefined || (memory()?.status().kind === 'loaded' && typeof memory()?.rolesOfFolder !== 'function')

  /** The role that the user sees and gets. A role that somebody deleted meanwhile is none. */
  const roleId = createMemo(() => {
    const id = form.roleId ?? props.initialRoleId ?? ''
    return id !== '' && isRoleGone(memory(), id) ? '' : id
  })
  /** The role whose choices count. The options of a fork come from its source until the user chooses a role. */
  const chosenRoleView = createMemo(() => (form.roleId ? allRoles().find(role => role.roleId === roleId()) : undefined))
  /** The active agent picked from the role's list, either by explicit click or by first-that-starts. */
  const pickedRoleAgent = createMemo(() => {
    const view = chosenRoleView()
    if (!view)
      return undefined
    if (form.roleAgentNumber !== undefined)
      return agentAtNumber(view, form.roleAgentNumber, picker.availableProviders)
    const explicitProvider = props.defaultAgentProvider ?? form.provider
    return firstThatStarts(view, picker.availableProviders, explicitProvider)
  })
  const activeRoleAgent = createMemo<RoleAgent | undefined>(() => pickedRoleAgent()?.agent)
  const roleAgentBlocked = createMemo(() => {
    const picked = pickedRoleAgent()
    return picked && !picked.canStart ? picked : undefined
  })
  const requestedProvider = () => props.defaultAgentProvider ?? form.provider ?? (activeRoleAgent()?.provider || undefined)
  const defaultProvider = createMemo(() =>
    resolveInstalledDefaultProvider(props.launchDefault?.provider, picker.availableProviders ?? []),
  )
  const agentProvider = createMemo(() => requestedProvider() ?? defaultProvider() ?? providerSelection.agentProvider())
  providerSelection.setAgentProvider(form.lastProvider)
  createEffect(on(worker.workerId, () => providerSelection.setAgentProvider(form.lastProvider), { defer: true }))
  const noProviders = () => {
    const provider = agentProvider()
    return provider === undefined || !providerSelection.available().includes(provider)
  }
  const unavailableProvider = () => {
    if (roleAgentBlocked()?.reason === 'not_for_machine')
      return undefined
    return picker.availableProviders !== undefined && noProviders()
      ? requestedProvider()
      : undefined
  }
  const roleNotForMachineNotice = createMemo(() => {
    const blocked = roleAgentBlocked()
    if (blocked?.reason !== 'not_for_machine')
      return undefined
    const provider = blocked.agent.provider || agentProvider()
    const who = provider ? agentProviderLabel(provider) : 'This agent'
    const machine = worker.workerId() ? machineName(worker.workerId()) : 'this Worker'
    return `${who} is not for ${machine}.`
  })
  const additionalDirectoryCapability = (): AdditionalDirectoryCapability => {
    const support = providerSelection.providerRecord(agentProvider())
    if (!support)
      return picker.loading ? 'checking' : 'unknown'
    const supported = props.directorySupport === 'fork'
      ? support.supportsAdditionalDirsOnFork
      : form.resume
        ? support.supportsAdditionalDirsOnResume
        : support.supportsAdditionalDirs
    if (!supported)
      return 'unsupported'
    return support.checksAdditionalDirsAtStart ? 'startup' : 'supported'
  }
  const startupGroups = createMemo(() => {
    const provider = agentProvider()
    return provider === undefined
      ? []
      : providerFor(provider)?.configuration?.startupOptionGroups ?? []
  })
  const startupValues = () => ({
    ...Object.fromEntries(startupGroups().flatMap((group) => {
      const value = props.initialOptions?.[group.id]
      return value !== undefined && group.options.some(option => option.value === value)
        ? [
            [group.id, value],
          ]
        : []
    })),
    ...form.startupOptions,
  })
  const setStartupValue = (id: string, value: string) => {
    const group = startupGroups().find(g => g.id === id)
    const baseline = props.initialOptions?.[id] ?? group?.defaultValue
    const next = { ...form.startupOptions }
    if (baseline !== undefined && value === baseline)
      delete next[id]
    else
      next[id] = value
    edit({ startupOptions: next })
  }

  const catalog = createMemo(() => providerSelection.providerCatalog(agentProvider()))
  const rawOptionGroups = createMemo(() => catalog()?.optionGroups ?? [])
  const permissionPresets = createMemo(() => catalog()?.permissionPresets ?? [])
  /** What a role agent sets for a program on this Worker. It follows the role, the Worker, and the catalog, so no draft keeps a copy. */
  const optionsOfRoleAgent = (agent: RoleAgent | undefined, provider: AgentProvider | undefined): Record<string, string> => provider === undefined
    ? {}
    : roleOptions(agent, provider, providerSelection.providerCatalog(provider))
  const presetOptionsFor = (presets: readonly PermissionPreset[], wanted: PermissionPresetKind | undefined) =>
    presets.find(({ kind }) => kind === wanted)?.options ?? {}
  const presetOptions = (wanted: PermissionPresetKind | undefined) => presetOptionsFor(permissionPresets(), wanted)

  /** Resolve role, launch-default permission, and launch-default model/effort option layers for any provider/role pair. */
  const resolveOptionLayers = (
    provider: AgentProvider | undefined,
    roleAgent: RoleAgent | undefined,
    nextOptions: Readonly<Record<string, string>>,
  ) => {
    const targetCatalog = providerSelection.providerCatalog(provider)
    const nextGivenByRole = optionsOfRoleAgent(roleAgent, provider)
    const nextPermsOfRole = rolePermissions(roleAgent, provider, targetCatalog)
    const nextDefaultPerms = !props.launchDefault || nextPermsOfRole
      ? {}
      : presetOptionsFor(targetCatalog?.permissionPresets ?? [], defaultPermissionToPreset(props.launchDefault.permission))
    const nextDefaultModelEffort = defaultModelEffortOptions(props.launchDefault, provider, targetCatalog, nextGivenByRole, nextOptions)
    const hasDefaults = Object.keys(nextGivenByRole).length
      + Object.keys(nextDefaultPerms).length
      + Object.keys(nextDefaultModelEffort).length > 0
    return {
      givenByRole: nextGivenByRole,
      permissionsOfRole: nextPermsOfRole,
      givenByDefaultPermissions: nextDefaultPerms,
      givenByDefaultModelEffort: nextDefaultModelEffort,
      initialOptions: hasDefaults
        ? { ...nextDefaultPerms, ...nextDefaultModelEffort, ...props.initialOptions, ...nextGivenByRole }
        : props.initialOptions,
    }
  }

  const optionLayers = createMemo(() => resolveOptionLayers(agentProvider(), activeRoleAgent(), form.options))
  const givenByRole = () => optionLayers().givenByRole
  const permissionsOfRole = () => optionLayers().permissionsOfRole
  const givenByDefaultPermissions = () => optionLayers().givenByDefaultPermissions
  const givenByDefaultModelEffort = () => optionLayers().givenByDefaultModelEffort
  const initialOptions = () => optionLayers().initialOptions
  /**
   * Whether the user changed a part of a preset. The Worker then gives up the whole preset, so the rest of it must stand
   * among the choices of the user, because the menus still show it.
   */
  const isBroken = (preset: Readonly<Record<string, string>>) => Object.keys(preset).some(id => id in form.options)
  const compatibleInitialOptions = createMemo(() =>
    filterCompatibleOptions(rawOptionGroups(), initialOptions(), form.options),
  )
  const effectiveOptionValues = createMemo<Record<string, string>>(() =>
    mergeOptionValues(compatibleInitialOptions(), form.options),
  )
  const projectedOptionGroups = createMemo(() =>
    projectOptionGroups(rawOptionGroups(), effectiveOptionValues()),
  )
  const shownProjectedOption = (id: string): string | undefined => {
    const group = optionGroup(projectedOptionGroups(), id)
    return group?.currentValue || group?.defaultValue || undefined
  }
  /** Launch-default model/effort keys explicitly cleared back to the provider's own default. */
  const requestedDefaultOptions = createMemo(() =>
    Object.keys(givenByDefaultModelEffort()).filter(id => form.options[id] === ''),
  )

  const baselineForChoice = (
    provider: AgentProvider | undefined,
    roleAgent: RoleAgent | undefined,
    nextOptions: Readonly<Record<string, string>>,
  ): Readonly<Record<string, string>> | undefined =>
    resolveOptionLayers(provider, roleAgent, nextOptions).initialOptions

  const handleSelectProviderModel = (provider: AgentProvider, modelId: string | undefined) => {
    if (modelId && props.remembersChoices !== false)
      touchRecentLauncherModel(provider, modelId)
    const switched = provider !== agentProvider()
    const clearRoleAgent = switched || roleAgentBlocked() !== undefined
    const targetBaseGroups = providerSelection.providerCatalog(provider)?.optionGroups ?? []
    const nextRoleAgent = clearRoleAgent && chosenRoleView()
      ? firstThatStarts(chosenRoleView(), picker.availableProviders, provider)?.agent
      : activeRoleAgent()
    let nextOptions: Record<string, string> = switched
      ? {}
      : { ...form.options }
    const targetOptions = modelId !== undefined
      ? { ...nextOptions, [OPTION_ID_MODEL]: modelId }
      : nextOptions
    const baselineInitial = baselineForChoice(provider, nextRoleAgent, targetOptions)
    if (modelId !== undefined)
      nextOptions = applyOptionOverride(targetBaseGroups, nextOptions, baselineInitial, OPTION_ID_MODEL, modelId)
    edit({
      provider,
      lastProvider: provider,
      ...(clearRoleAgent && { roleAgentNumber: undefined }),
      ...(switched
        ? { resume: '', startupOptions: {} }
        : {}),
      options: nextOptions,
    })
  }

  const handleOptionChange = (groupId: string, value: string) => {
    const baseline = groupId === OPTION_ID_MODEL
      ? baselineForChoice(agentProvider(), activeRoleAgent(), { ...form.options, [OPTION_ID_MODEL]: value })
      : initialOptions()
    edit({
      options: applyOptionOverride(rawOptionGroups(), form.options, baseline, groupId, value),
    })
  }

  const handleApplyPermissionPreset = (preset: PermissionPreset) => {
    let next: Record<string, string> = { ...form.options }
    for (const [id, val] of Object.entries(preset.options))
      next = applyOptionOverride(rawOptionGroups(), next, initialOptions(), id, val)
    edit({ options: next })
  }

  const handleSelectRole = (id: string) => {
    const view = allRoles().find(item => item.roleId === id)
    // A user role that allows only one machine selects it in the launcher (never in Automations or for repository roles).
    if (props.roleMode !== 'automation' && !props.fixedWorkerId?.() && !isRepositoryRole(id) && view?.onlyWorker) {
      const target = worker.workers().find(w => machineName(w.id) === view.onlyWorker)
      if (target && target.id !== worker.workerId())
        worker.setWorkerId(target.id)
    }
    const picked = firstThatStarts(view, picker.availableProviders, props.defaultAgentProvider)
    const roleProvider = picked?.agent.provider
    // A fork keeps the program of its source, and the role then gives only its instructions and its entries.
    const provider = props.defaultAgentProvider ?? (roleProvider || agentProvider())
    const switched = provider !== agentProvider()
    const given = optionsOfRoleAgent(picked?.agent, provider)
    const singleAgentRole = (view?.role?.agents.length ?? 0) <= 1
    edit({
      roleId: id,
      roleAgentNumber: undefined,
      // For a single-agent role, record its provider on the draft; for a multi-agent role, leave `provider` unset
      // so switching machines re-runs `firstThatStarts` automatically until the user explicitly picks a program.
      ...(props.defaultAgentProvider === undefined && {
        provider: roleProvider ? (singleAgentRole ? roleProvider : undefined) : form.provider,
        ...(roleProvider && { lastProvider: roleProvider }),
      }),
      ...(switched && { resume: '', startupOptions: {} }),
      // The choices of the role replace what the user selected before. Another model can have other options.
      options: switched || OPTION_ID_MODEL in given
        ? {}
        : Object.fromEntries(Object.entries(form.options).filter(([option]) => !(option in given))),
    })
  }

  const handleSelectRoleAgent = (agentNumber: number) => {
    const view = chosenRoleView()
    const picked = agentAtNumber(view, agentNumber, picker.availableProviders)
    if (!picked || !picked.canStart)
      return
    if (props.providerLocked && picked.agent.provider !== AgentProvider.UNSPECIFIED && picked.agent.provider !== agentProvider())
      return
    const roleProvider = picked.agent.provider
    const provider = props.defaultAgentProvider ?? (roleProvider || agentProvider())
    const switched = provider !== agentProvider()
    edit({
      roleAgentNumber: agentNumber,
      ...(props.defaultAgentProvider === undefined && {
        provider: undefined,
        ...(roleProvider && { lastProvider: roleProvider }),
      }),
      ...(switched && { resume: '', startupOptions: {} }),
      options: {},
    })
  }

  /**
   * The Worker fills a choice of the role or of launch defaults that the request leaves open, so the request
   * states what the user explicitly changed. Unbroken default permissions stay open so the Worker degrades
   * Smart permissions gracefully.
   */
  const requestedOptions = () => {
    const defaultPerms = givenByDefaultPermissions()
    const rawGiven = { ...(isBroken(defaultPerms) && defaultPerms), ...givenByRole() }
    const compatibleInitial = filterCompatibleOptions(rawOptionGroups(), { ...props.initialOptions, ...rawGiven }, form.options)
    const values = mergeOptionValues(compatibleInitial, form.options)
    const open = Object.keys(rawGiven).filter(id => !values[id]).flatMap((id) => {
      const shown = shownProjectedOption(id)
      return shown ? [[id, shown] as const] : []
    })
    return { ...values, ...Object.fromEntries(open) }
  }

  const unavailableModel = createMemo(() => missingModel(activeRoleAgent(), agentProvider(), catalog(), effectiveOptionValues()[OPTION_ID_MODEL]))
  /** A launcher without a workspace creates one, and that one has no memory yet. */
  const offersWithoutMemory = () => memory()?.settings()?.enabled === true && launch.draft.workspaceId !== '' && !hides('workspace-memory')
  const withoutMemory = () => form.withoutWorkspaceMemory ?? props.initialWithoutWorkspaceMemory ?? false
  /**
   * The role, its resolved `role_agent` snapshot, and the choice for the memory of the workspace, when the user chose
   * them or when the Worker would take other ones. For a field that is absent, the Worker takes the one of the source
   * of a fork with its history, and otherwise none. So a cleared choice is a field with an empty value.
   */
  const requestedMemory = () => {
    const takesSource = form.history
    const includeRole = form.roleId !== undefined || roleId() !== (takesSource ? props.initialRoleId ?? '' : '')
    const currentRoleId = roleId()
    return {
      ...(includeRole && { roleId: currentRoleId }),
      ...((form.withoutWorkspaceMemory !== undefined || withoutMemory() !== (takesSource && props.initialWithoutWorkspaceMemory === true)) && { withoutWorkspaceMemory: withoutMemory() }),
    }
  }
  const requestedRoleAgent = (): RoleAgent | undefined => {
    const takesSource = form.history
    const includeRole = form.roleId !== undefined || roleId() !== (takesSource ? props.initialRoleId ?? '' : '')
    const currentRoleId = roleId()
    if (!includeRole || currentRoleId === '')
      return undefined
    // A fork whose role nobody selected keeps the values of its source; an empty `role_agent` applies only instructions and memory.
    if (form.roleId === undefined)
      return create(RoleAgentSchema)
    if (!hasRoleListForWorker())
      return undefined
    const chosen = activeRoleAgent()
    return chosen ? clone(RoleAgentSchema, chosen) : create(RoleAgentSchema)
  }

  const sessionId = createSessionIdState(agentProvider)
  sessionId.setValue(form.resume)
  createEffect(on(sessionId.value, resume => edit({ resume }), { defer: true }))
  createEffect(on(() => form.resume, value => sessionId.setValue(value), { defer: true }))
  // Resume handles, startup options, and pre-launch overrides belong to the selected provider.
  createEffect(on(agentProvider, (provider) => {
    if (provider === undefined)
      return
    const previous = form.lastProvider
    edit({
      lastProvider: provider,
      ...(previous !== undefined && previous !== provider
        ? { resume: '', options: {}, startupOptions: {} }
        : {}),
    }, false)
  }))
  const draftAttachments = useDraftAttachments({
    draftId: () => launch.draft.id,
    provider: agentProvider,
    prompt: () => form.prompt,
    onMetadataChange: (attachments, user) => edit({ attachments }, user),
  })

  const formInvalid = () => {
    if (parentDraft.issue())
      return true
    if (draftAttachments.incompatibleAttachments().length > 0 || draftAttachments.payloadError())
      return true
    // Hoisted so the spread narrows; the state takes no explicit undefined.
    if (unavailableModel() !== undefined || roleAgentBlocked() !== undefined)
      return true
    const reason = blockedReason()
    return isAgentCreateDisabled({
      submitting: !worker.isWorkerOnline(),
      ...(reason !== undefined
        ? { blockedReason: reason }
        : {}),
      workerId: worker.workerId(),
      workingDir: worker.workingDir(),
      noProviders: noProviders(),
      scratch: launch.draft.scratch,
      invalidDirectories: form.additionalDirs.length > 0 && !canLaunchWithAdditionalDirs(additionalDirectoryCapability()),
      sessionIdError: sessionId.error(),
      titleError: title.error(),
      git: gitMode.currentIntent(),
    })
  }

  const [promptAccess, setPromptAccess] = createSignal<PromptAccess>()
  const memoryTask = useMemoryTask({
    form,
    edit: patch => edit(patch, false),
    workerId: worker.workerId,
    workingDir: worker.workingDir,
    isOnline: worker.isWorkerOnline,
    prompt: promptAccess,
  })

  const submitDisabled = () => pending() || submitting.loading() || formInvalid() || memoryTask.block() !== undefined

  const optionsHasError = () => Boolean(parentDraft.issue() || title.error() || sessionId.error())
  const optionsHint = createMemo(() => formatOptionsHint([
    props.parentOptions && 'parent',
    !hides('title') && 'title',
    startupGroups().length > 0 && 'startup',
    isResumable() && 'resume',
  ]))
  /** Without any field, the chip would open an empty box. */
  const hasOptions = () => Boolean(props.parentOptions) || !hides('title') || startupGroups().length > 0 || isResumable() || offersWithoutMemory()
  const optionsOverrides = createMemo(() => {
    const items = baseOptionsOverrides()
    const selected = startupValues()
    for (const group of startupGroups()) {
      const value = selected[group.id]
      if (value !== undefined && value !== group.defaultValue) {
        const optionLabel = group.options.find(option => option.value === value)?.label ?? value
        items.push(`${group.label}: ${optionLabel}`)
      }
    }
    if (isResumable() && sessionId.trimmed())
      items.push('Resuming session')
    if (offersWithoutMemory() && withoutMemory())
      items.push('Without workspace memory')
    return items
  })

  let composing = false
  let readPrompt: (() => string) | undefined
  let writePrompt: ((markdown: string) => void) | undefined
  let focusPrompt: (() => void) | undefined
  let refreshSessions: (() => Promise<void>) | undefined
  let refreshScratch: (() => Promise<void>) | undefined

  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const refreshProvidersAndSelectedCatalog = async () => {
    await picker.onRefresh()
    if (disposed)
      return
    const provider = untrack(agentProvider)
    if (provider !== undefined && untrack(() => providerSelection.providerRecord(provider)))
      await picker.onRefreshProviderCatalog(provider)
  }

  const refreshAll = async () => {
    const tasks: Promise<unknown>[] = [
      refreshCommon(),
      refreshProvidersAndSelectedCatalog(),
    ]
    if (refreshSessions)
      tasks.push(refreshSessions())
    if (refreshScratch)
      tasks.push(refreshScratch())
    await Promise.allSettled(tasks)
  }

  useActionRef(() => props.refreshRef, refreshAll)

  const syncPrompt = () => {
    if (!readPrompt || props.editorDisabled)
      return
    const text = readPrompt()
    if (text !== form.prompt)
      edit({ prompt: text })
  }

  const { triggerSubmit, handleSubmit } = bindSubmit({
    submitDisabled,
    canStickGitMode: () => !launch.draft.scratch && form.directoryChoice !== 'retained',
    submit: async (_background, createOpts) => {
      syncPrompt()
      const provider = agentProvider()
      // submitDisabled already guards on noProviders(), so reaching here
      // with provider===undefined would be a UI bug; throw explicitly so
      // an undefined value never silently rides the wire as proto enum 0.
      if (provider === undefined)
        throw new Error('No agent is available')
      const protoAttachments = draftAttachments.toProtoAttachments()
      const validateLocation = worker.captureValidation()
      return props.onCreate({
        parentTabId: parentDraft.parentTabId(),
        onParentInvalid: parentDraft.invalidate,
        workerId: worker.workerId(),
        seedGitFromActiveTab: gitMode.gitMode() === GitMode.Current,
        request: {
          launch: {
            agentProvider: provider,
            scratch: launch.draft.scratch,
            additionalDirs: [...form.additionalDirs],
            workingDir: worker.workingDir(),
            ...(form.checkoutPinId
              ? { checkoutPinId: form.checkoutPinId }
              : {}),
            options: {
              ...openAgentRequestOptions(provider).options,
              ...requestedOptions(),
              ...resolveStartupOptionValues(startupGroups(), startupValues()),
            },
            ...(requestedDefaultOptions().length > 0
              ? { defaultOptions: [...requestedDefaultOptions()] }
              : {}),
            gitSetup: gitMode.toGitSetup(),
            ...requestedMemory(),
          },
          ...(requestedRoleAgent() !== undefined
            ? { roleAgent: requestedRoleAgent()! }
            : {}),
          ...(form.prompt.trim()
            ? { initialMessage: form.prompt }
            : {}),
          ...(protoAttachments.length > 0
            ? { initialAttachments: protoAttachments }
            : {}),
          // The CLEANED title: the worker applies the same rule to whatever
          // arrives, so sending the raw text would show one title here and store
          // another until the next refresh replaced it. The default came from the
          // same pool the worker would have drawn from.
          title: title.cleaned(),
          // Whether the user kept that default. Only this side can answer it --
          // the pre-filled `Agent <Name>` is indistinguishable from a typed one on
          // the wire -- and the worker records it so plan-mode auto-rename
          // overwrites a suggestion and never a title somebody chose.
          titleAutoGenerated: title.isPristine(),
          ...(sessionId.trimmed()
            ? {
                sessionSource: {
                  case: 'resumeSessionId' as const,
                  value: sessionId.trimmed(),
                },
              }
            : {}),
        },
        onCommitted: () => recordProviderUse(provider),
        onError: error => setError(formatErrorMessage(error, 'Failed to create agent')),
      }, () => untrack(() => validateLocation() ?? parentDraft.issue() ?? blockedReason() ?? (
        formInvalid() || agentProvider() !== provider
          ? 'Review the Agent options before opening the tab.'
          : undefined
      )), createOpts)
    },
    onBackgroundStarted: () => {
      writePrompt?.('')
      draftAttachments.clear()
      queueMicrotask(() => focusPrompt?.())
    },
  })

  onCleanup(() => {
    composing = false
    syncPrompt()
    readPrompt = undefined
    writePrompt = undefined
    focusPrompt = undefined
    props.characterPickerRef?.(undefined)
    props.settingsRef?.(undefined)
    props.focusPromptRef?.(undefined)
    props.writePromptRef?.(undefined)
  })

  const handleEditorSend = (markdown: string, chord: SendChord) => {
    if (composing || findFolderCancelButton(document.body) || hasOpenMenuPopover())
      return false
    if (markdown !== form.prompt)
      edit({ prompt: markdown })
    const backgroundFromChord = chord === 'alternate' && prefs.enterKeyMode() === 'cmd-enter-sends'
    triggerSubmit(backgroundFromChord ? true : undefined)
    // Never let MarkdownEditor clear the prompt on foreground submit; failed
    // launches must leave the user's typed text intact.
    return false
  }

  const presetsOfUser = () => {
    const permissions = permissionsOfRole()
    const below = permissions?.case === 'permissionPreset'
      ? presetOptions(permissions.value)
      : givenByDefaultPermissions()
    return isBroken(below) ? below : {}
  }
  /** The options that the user chose (plus frozen launch-default model/effort for new Automations), each with a value. */
  const ownOptions = createMemo(() => {
    const defaultModelEffort = givenByDefaultModelEffort()
    const mergedDefaults = mergeOptionValues(defaultModelEffort, form.options)
    const otherUserOptions = Object.fromEntries(Object.entries(form.options).flatMap(([id, value]) => {
      if (id in defaultModelEffort)
        return []
      // An empty value hides the one of the role or of the launch default, so the user then sees the one of the program.
      const shown = value || shownProjectedOption(id)
      return shown ? [[id, shown] as const] : []
    }))
    return {
      ...presetsOfUser(),
      ...mergedDefaults,
      ...otherUserOptions,
      ...form.startupOptions,
    }
  })
  useActionRef(() => props.choicesRef, {
    provider: agentProvider,
    options: ownOptions,
    defaultOptions: requestedDefaultOptions,
    permissionPresets,
    isComplete: () => !formInvalid(),
    isFolderKnown: () => worker.isWorkerOnline() && !pathInfo.loading(),
    sync: syncPrompt,
  })

  const sendHint = () => formatShortcut(enterSends()
    ? 'Enter'
    : '$mod+Enter')
  const sendHintTooltip = () => formatLauncherSendHint(enterSends())

  const isAutomationSurface = () => props.enterMode === 'new-line' || props.roleMode === 'automation'

  const applyDraftSetting: AgentSettingsSnapshot['applySetting'] = ({ sets, permissionPreset }) => {
    const kind = PERMISSION_PRESET_SPECS.find(spec => spec.kind === permissionPreset)?.protoKind
    const preset = kind === undefined ? undefined : permissionPresets().find(candidate => candidate.kind === kind)
    if (preset) {
      handleApplyPermissionPreset(preset)
      return
    }
    const provider = agentProvider()
    for (const [id, value] of Object.entries(sets)) {
      // The model menu also records the recent model, so the same handler serves both.
      if (id === OPTION_ID_MODEL && provider !== undefined)
        handleSelectProviderModel(provider, value)
      else
        handleOptionChange(id, value)
    }
  }

  const draftSettings = (): AgentSettingsSnapshot => ({
    targetId: `draft:${launch.draft.id}`,
    provider: agentProvider(),
    optionGroups: projectedOptionGroups(),
    optionValues: effectiveOptionValues(),
    permissionPresets: permissionPresetsFromProto(permissionPresets()),
    disabledReason: submitting.loading() ? 'Launching agent…' : undefined,
    applySetting: applyDraftSetting,
    onFeedback: showInfoToast,
  })
  createEffect(() => {
    props.settingsRef?.(isAutomationSurface() ? undefined : draftSettings)
  })

  const launcherCompletionTarget = createMemo<CompletionTargetContext>(() => ({
    workerId: worker.workerId() || undefined,
    provider: agentProvider(),
    workingDir: launch.draft.scratch ? '' : (worker.workingDir() || undefined),
    additionalDirs: [...form.additionalDirs],
    workspaceId: launch.draft.workspaceId || undefined,
    workerOnline: worker.isWorkerOnline(),
    isDraft: true,
    allowClientBuiltins: false,
    supportsCharacterPicker: !isAutomationSurface() && !submitting.loading(),
    getAgentSettings: isAutomationSurface() ? undefined : draftSettings,
  }))

  const launcherCompletion = createMemo<CompletionConfig>(() => {
    const triggers: CompletionTriggerKind[] = isAutomationSurface()
      ? ['mention', 'emoji', 'character']
      : ['skill', 'mention', 'emoji', 'character']
    return {
      triggers,
      getTarget: launcherCompletionTarget,
      placement: isAutomationSurface() ? 'above' : 'below',
    }
  })

  // Prefetch draft skills on the launcher surface whenever target Worker, provider,
  // or directory changes so provider trigger prefixes (e.g., `$`) stay current.
  createEffect(() => {
    if (isAutomationSurface())
      return
    const target = launcherCompletionTarget()
    if (!target.workerId || target.workerOnline === false || target.provider === undefined)
      return
    const abort = new AbortController()
    onCleanup(() => abort.abort())
    void loadAgentCommands(target, { signal: abort.signal }).catch(() => {})
  })

  const optionsPanelId = createUniqueId()
  const memoryAdviceId = createUniqueId()
  const showSetupFallback = () => worker.workersLoaded() && worker.workers().length === 0

  return (
    <>
      {props.header}
      <WorkerLaunchPanel
        title={props.formTitle ?? 'New Agent'}
        hideSetup={hides('worker-setup')}
        worker={worker}
        submitting={submitting.loading()}
        error={error()}
        onSubmit={handleSubmit}
        setupNotice={<BlockedReasonNotice reason={blockedReason()} />}
      >
        <Show when={roleNotForMachineNotice()}>
          {notice => <p class={css.alertBanner} role="alert">{notice()}</p>}
        </Show>
        <Show when={!roleNotForMachineNotice() && unavailableProvider()}>
          {provider => <p class={css.alertBanner} role="alert">{`${agentProviderLabel(provider())} is unavailable on this Worker.`}</p>}
        </Show>
        <Show when={!roleNotForMachineNotice() && !unavailableProvider() && unavailableModel()}>
          {model => <p class={css.alertBanner} role="alert">{`${model()} is unavailable on this Worker.`}</p>}
        </Show>
        <BlockedReasonNotice reason={blockedReason()} />
        <Show
          when={memoryTask.failure()}
          fallback={<BlockedReasonNotice reason={memoryTask.block()} />}
        >
          {reason => (
            <div class={css.alertBanner} role="alert" data-testid="launcher-memory-task-failure">
              <span>{`The task for AGENTS.md did not arrive. ${reason()}`}</span>
              <button type="button" class={`outline ${css.compactActionButton}`} onClick={memoryTask.drop}>Remove the Task</button>
              <button type="button" class={`outline ${css.compactActionButton}`} onClick={memoryTask.retry}>Retry</button>
            </div>
          )}
        </Show>
        <LauncherContextBar>
          <Show when={!props.fixedWorkerId?.() && !hides('worker')}>
            <WorkerSelector
              state={worker}
              variant="chip"
              lockedReason={props.workerLockedReason}
              {...(props.onPickerClose
                ? { onClose: props.onPickerClose }
                : {})}
            />
          </Show>
          <LaunchDirectories
            binding={props.launch}
            location={worker}
            tree={tree}
            repoGitStore={props.repoGitStore}
            agent
            additionalDirectoryCapability={additionalDirectoryCapability()}
            retryProviderDiscovery={picker.onRefresh}
            refreshScratchRef={(fn) => { refreshScratch = fn }}
            scratchNote={props.scratchNote}
            {...(props.onPickerClose
              ? { onClose: props.onPickerClose }
              : {})}
          />
          <Show when={!launch.draft.scratch && form.directoryChoice !== 'retained' && worker.workingDir()}>
            <WorkerGitOptionsSection
              worker={worker}
              pathInfo={pathInfo}
              gitMode={gitMode}
              tree={tree}
              branchResetNonce={branchResetNonce}
              refreshRef={refreshGitOptionsRef}
              stored={props.gitOptions}
              {...(props.onPickerClose
                ? { onClose: props.onPickerClose }
                : {})}
            />
          </Show>
          <Show when={offersRoles(memory(), repositoryRoles()) || Boolean(repositoryFile()?.fault) || isRepositoryRole(roleId())}>
            <RoleChip
              roles={userRoles()}
              repositoryRoles={repositoryRoles()}
              repositoryFile={repositoryFile()}
              value={roleId()}
              selectedAgentNumber={pickedRoleAgent()?.canStart ? pickedRoleAgent()?.number : undefined}
              showAgents={props.roleMode !== 'automation'}
              installedProviders={picker.availableProviders}
              lockedProvider={props.providerLocked ? agentProvider() : undefined}
              workerName={worker.workerId() ? machineName(worker.workerId()) : undefined}
              catalogOf={providerSelection.providerCatalog}
              onSelect={handleSelectRole}
              onSelectAgent={handleSelectRoleAgent}
              onOpen={() => setRoleRefreshNonce(n => n + 1)}
              onManage={() => {
                const dir = roleDirectory()
                const wId = worker.workerId()
                const folder = repositoryFile() && wId && dir ? { workerId: wId, directory: dir } : undefined
                manageRoles(allRoles(), roleId(), folder)
              }}
              onClose={props.onPickerClose}
            />
          </Show>
          <Show when={hasOptions()}>
            <LaunchOptionsToggle
              open={form.optionsOpen}
              onOpenChange={open => edit({ optionsOpen: open }, false)}
              hasError={optionsHasError()}
              overrides={optionsOverrides()}
              defaultHint={optionsHint()}
              controlsId={optionsPanelId}
            />
          </Show>
          <Show when={!hides('usage')}>
            <UsageLauncherBadge
              provider={agentProvider()}
              workerId={worker.workerId() || undefined}
              onlyWhenConstrained
              variant="chip"
            />
          </Show>
        </LauncherContextBar>
      </WorkerLaunchPanel>
      {props.beforeEditor}
      <div
        class={css.composerField}
        onCompositionStart={() => { composing = true }}
        onCompositionEnd={() => { composing = false }}
      >
        <Show when={draftAttachments.incompatibleAttachments().length > 0}>
          <div class={css.alertBanner} role="alert" data-testid="launcher-incompatible-attachments">
            <span>
              {`${draftAttachments.incompatibleAttachments().length === 1
                ? '1 attached file is'
                : `${draftAttachments.incompatibleAttachments().length} attached files are`} unsupported by ${agentProvider() !== undefined
                ? agentProviderLabel(agentProvider()!)
                : 'the selected agent'}.`}
            </span>
            <button
              type="button"
              class={`outline ${css.compactActionButton}`}
              onClick={draftAttachments.removeUnsupported}
            >
              Remove Unsupported
            </button>
          </div>
        </Show>
        <Show when={draftAttachments.payloadError()}>
          {message => <p class={css.alertBanner} role="alert" data-testid="launcher-attachment-payload-error">{message()}</p>}
        </Show>
        <MarkdownEditor
          surface={props.enterMode === 'new-line' ? 'automation' : 'launcher'}
          completion={launcherCompletion()}
          ariaLabel={props.editorLabel ?? 'Agent prompt'}
          disabled={props.editorDisabled ?? false}
          ariaInvalid={props.editorInvalid ?? false}
          {...(props.editorDescribedBy !== undefined
            ? { ariaDescribedBy: props.editorDescribedBy }
            : {})}
          {...(props.editorDisabledPlaceholder !== undefined
            ? { disabledPlaceholder: props.editorDisabledPlaceholder }
            : {})}
          {...(props.suppressAutoFocus !== undefined
            ? { suppressAutoFocus: props.suppressAutoFocus }
            : {})}
          initialMarkdown={untrack(() => form.prompt)}
          minHeight={PROMPT_MIN_HEIGHT_PX}
          maxHeight={PROMPT_MAX_HEIGHT_PX}
          placeholder={props.editorPlaceholder ?? 'What would you like to do?'}
          allowEmptySend={!submitDisabled()}
          banner={hides('attachments')
            ? undefined
            : (
                <Show when={draftAttachments.attachments().length > 0}>
                  <div class={composerAttachments}>
                    <AttachmentStrip
                      attachments={draftAttachments.attachments}
                      onRemove={draftAttachments.removeAttachment}
                    />
                  </div>
                </Show>
              )}
          {...(hides('attachments')
            ? {}
            : {
                attachments: {
                  onPaste: files => void draftAttachments.addFiles(files, true),
                  onDrop: (dt: DataTransfer) => void draftAttachments.addDroppedDataTransfer(dt),
                },
              })}
          onDocChange={(hasText) => {
            if (hasText !== (form.prompt.trim().length > 0))
              syncPrompt()
          }}
          onMarkdownChange={(markdown) => {
            // Match the editor's synchronous read and send. The delayed
            // serializer includes a final newline even for a single line.
            const prompt = markdown.trim()
            if (!props.editorDisabled && prompt !== form.prompt)
              edit({ prompt })
          }}
          onSend={handleEditorSend}
          actions={{
            layout: 'fullWidth',
            node: () => (
              <LauncherComposerFooter
                provider={agentProvider}
                modelPicker={{
                  catalogs: providerSelection.allProviderCatalogs,
                  availableProviders: () => picker.availableProviders,
                  loading: () => picker.loading,
                  onRefresh: () => {
                    if (props.onRefreshProviders)
                      props.onRefreshProviders(refreshProvidersAndSelectedCatalog)
                    else
                      void picker.onRefreshWithCatalogs()
                  },
                  refreshingProvider: picker.refreshingProvider,
                  onRefreshProviderCatalog: provider => void picker.onRefreshProviderCatalog(provider),
                  disabled: props.providerLocked,
                  workerId: () => worker.workerId() || undefined,
                  onSelect: handleSelectProviderModel,
                }}
                optionGroups={projectedOptionGroups}
                optionValues={effectiveOptionValues}
                permissionPresets={permissionPresets}
                onOptionChange={handleOptionChange}
                onApplyPermissionPreset={handleApplyPermissionPreset}
                onAttachFiles={hides('attachments')
                  ? undefined
                  : files => void draftAttachments.addFiles(files)}
                attachAccept={draftAttachments.acceptAttribute()}
                attachDisabled={props.editorDisabled}
                showKeepDraft={canBackgroundLaunch() && !hides('submit')}
                keepDraft={keepDraft()}
                onKeepDraftChange={setKeepDraft}
                hasContent={form.prompt.trim() !== '' || draftAttachments.attachments().length > 0}
                submitDisabled={submitDisabled()}
                submitting={submitting.loading()}
                sendHint={sendHint()}
                sendHintTooltip={sendHintTooltip()}
                onSubmit={() => triggerSubmit()}
                hideSubmit={hides('submit')}
                onPickerClose={props.onPickerClose}
              />
            ),
          }}
          imperative={{
            characterPickerRef: open => props.characterPickerRef?.(open),
            contentRef: (get, set) => {
              readPrompt = get
              writePrompt = set
              setPromptAccess({
                read: get,
                write: (text) => {
                  set(text)
                  syncPrompt()
                },
              })
              props.writePromptRef?.(set, get)
            },
            focusRef: (focus) => {
              focusPrompt = focus
              props.focusPromptRef?.(focus)
            },
          }}
        />
      </div>
      <Show when={!showSetupFallback() && hasOptions()}>
        <form
          aria-label="Agent options"
          class={css.form}
          onSubmit={e => void handleSubmit(e)}
          aria-busy={submitting.loading()}
        >
          <LaunchOptionsPanel open={form.optionsOpen} id={optionsPanelId}>
            <Show when={props.parentOptions}><TabParentPicker draft={parentDraft} disabled={submitting.loading()} /></Show>
            <Show when={!hides('title')}><TitleInput state={title} /></Show>
            <AgentStartupOptions groups={startupGroups()} selected={startupValues()} onChange={setStartupValue} disabled={submitting.loading()} />
            <Show when={isResumable()}>
              <ResumeSessionField
                state={sessionId}
                workerId={worker.workerId()}
                workingDir={worker.workingDir()}
                agentProvider={agentProvider()}
                refreshRef={(fn) => { refreshSessions = fn }}
              />
            </Show>
            <Show when={offersWithoutMemory()}>
              <div>
                <label class={css.checkOption}>
                  <input
                    type="checkbox"
                    checked={withoutMemory()}
                    disabled={submitting.loading()}
                    aria-describedby={memoryAdviceId}
                    data-testid="launcher-without-workspace-memory"
                    onChange={e => edit({ withoutWorkspaceMemory: e.currentTarget.checked })}
                  />
                  Start without the memory of the workspace
                </label>
                <div id={memoryAdviceId} class={css.optionAdvice}>
                  The agent gets an independent view. It still gets your memory, the memory of the repository, and the one of its role.
                </div>
              </div>
            </Show>
          </LaunchOptionsPanel>
        </form>
      </Show>
    </>
  )
}
