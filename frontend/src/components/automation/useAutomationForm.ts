import type { AutomationDraft, AutomationFault, CheckDraft, EventDraft, LaunchDraft, ShownLaunch, TimeDraft, WebhookDraft } from './automationForm'
import type { GitPlace, StoredGitOptions } from '~/components/shell/GitOptions'
import type { LaunchBinding } from '~/components/shell/useLauncher'
import type { AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { AgentDraftForm } from '~/stores/draftTabs.store'
import { batch, createMemo, createSignal, untrack } from 'solid-js'
import { createStore, produce, unwrap } from 'solid-js/store'
import { PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { faultSentence, isChanged, limitFaults, newCheck, newTime, newWebhook, specOf } from './automationForm'

type OwnFields = Pick<AutomationDraft, 'runType' | 'terminal' | 'condition' | 'events' | 'name' | 'notifyWhenDone' | 'runLimitMs' | 'tidiesMemory'>
/** The values of one event that a control changes. */
export type EventPatch = Partial<Pick<TimeDraft, 'controls' | 'randomDelaySeconds' | 'runAfterAbsence' | 'zone'> & Pick<CheckDraft, 'command' | 'intervalSeconds' | 'shell'> & Omit<WebhookDraft, 'kind'>> & { title?: string }

const draftForKind = { time: newTime, check: newCheck, webhook: newWebhook }

/** The name of each value in the file, and so in a fault. */
const FILE_KEYS: Record<keyof Required<EventPatch>, string> = {
  title: 'title',
  controls: 'time',
  zone: 'zone',
  randomDelaySeconds: 'random_delay',
  runAfterAbsence: 'missed',
  command: 'check',
  shell: 'shell',
  intervalSeconds: 'every',
  mode: 'webhook.mode',
  signatureHeader: 'webhook.signature_header',
  maxRunsPerHour: 'webhook.max_runs_per_hour',
  dedupWindowSeconds: 'webhook.dedup_window_seconds',
}
const OWN_KEYS: Record<keyof OwnFields, readonly string[]> = {
  runType: ['terminal', 'terminal.shell', 'terminal.command', 'instruction', 'agent'],
  terminal: ['terminal', 'terminal.command', 'terminal.shell'],
  name: ['name'],
  events: ['events'],
  condition: ['only_if', 'only_if_shell'],
  runLimitMs: ['stop_after'],
  notifyWhenDone: ['notify_when_done'],
  tidiesMemory: ['tidies_memory'],
}

const NOTHING_SHOWN: ShownLaunch = { provider: undefined, options: {}, defaultOptions: [], presets: [] }

const placeKey = ({ workerId, path }: GitPlace) => `${workerId}\n${path}`

function launchFields(form: Partial<AgentDraftForm>): Partial<LaunchDraft> {
  const { additionalDirs, git, options, prompt, provider, roleId, startupOptions, withoutWorkspaceMemory, workerId, workingDir } = form
  const all = { additionalDirs, git, options, prompt, provider, roleId, startupOptions, withoutWorkspaceMemory, workerId, workingDir }
  return Object.fromEntries(Object.entries(all).filter(([field]) => field in form))
}

export interface AutomationFormOptions {
  draft: AutomationDraft
  /** The values at the start, when they differ from the ones of `draft`, as after an undo. */
  start?: AutomationDraft | undefined
  /** The spec that the values came from. Undefined for a new Automation. */
  base: AutomationSpec | undefined
  /** The workspace of a stored Automation. Empty for a new one. */
  workspaceId: string
}

/** The state of one open form. The launcher edits its part through `launch`, as it edits the draft of a tab. */
export function useAutomationForm(options: AutomationFormOptions, shortcutsActive = () => true) {
  const { draft, base } = options
  const { launch: launchAtStart, ...own } = draft
  const [state, setState] = createStore<OwnFields>(structuredClone(own))
  const [start, setStart] = createSignal(structuredClone(options.start ?? draft))
  const [storedPreset, setStoredPreset] = createSignal(launchAtStart.storedPreset)
  const [shown, setShown] = createSignal(NOTHING_SHOWN)
  const [refused, setRefused] = createSignal<readonly AutomationFault[]>([])

  // ---- The launcher ----

  const store = createDraftTabStore()
  const { workerId, workingDir, scratch } = launchAtStart
  const tab = store.openDraft({ workspaceId: options.workspaceId, tileId: 'automation', workerId, workingDir, mode: 'agent', exact: base !== undefined || workingDir !== '' })
  store.editForm(tab.id, 'agent', { ...launchFields(structuredClone(launchAtStart)), lastProvider: launchAtStart.provider }, false)
  store.update(tab.id, { scratch })
  const form = tab.forms.agent

  /** The choices of the user for each folder. The launcher forgets the one of a folder when the user selects another folder. */
  const chosenGit = new Map<string, GitModeIntent>()
  const gitPlace = (): GitPlace => ({ workerId: form.workerId, path: form.workingDir })
  const storedPlace = placeKey({ workerId, path: workingDir })
  const gitAtStart = launchAtStart.git

  /** What the launcher fills in by itself belongs to the start, so it is no change of the user. */
  const moveStart = (patch: Partial<LaunchDraft>) => setStart(prev => ({ ...prev, launch: { ...prev.launch, ...structuredClone(patch) } }))
  const launch: LaunchBinding<'agent'> = {
    mode: 'agent',
    draft: tab,
    form,
    isEditing: () => true,
    shortcutsActive,
    edit: (patch, user = true) => batch(() => {
      store.editForm(tab.id, 'agent', patch, user)
      if (user) {
        const isInstruction = Object.keys(patch).every(field => field === 'prompt')
        clearRefused(field => isInstruction ? field === 'instruction' : field === 'agent' || field.startsWith('agent.'))
        return
      }
      const { git, ...rest } = launchFields(unwrap(patch))
      moveStart(chosenGit.has(placeKey(untrack(gitPlace))) || !('git' in patch) ? rest : { ...rest, git })
    }),
    setScratch: (isScratch, user = true) => batch(() => {
      store.update(tab.id, { scratch: isScratch })
      if (user) {
        clearRefused(field => field === 'agent' || field.startsWith('agent.'))
        return
      }
      moveStart({ scratch: isScratch })
    }),
    pins: [],
    recent: [],
  }
  const launchDraft = createMemo((): LaunchDraft => ({
    ...launchFields(form) as Omit<LaunchDraft, 'scratch' | 'storedPreset'>,
    scratch: tab.scratch,
    storedPreset: storedPreset(),
  }))
  const gitOptions: StoredGitOptions = {
    storedChoice: place => chosenGit.get(placeKey(place)) ?? (placeKey(place) === storedPlace ? gitAtStart : undefined),
    // Each run gets a folder of its own, so runs at the same time do not disturb each other.
    defaultMode: GitMode.CreateWorktree,
    onChoice: (intent, place) => {
      chosenGit.set(placeKey(place), intent)
      clearRefused(field => field === 'agent.worktree' || field === 'agent.new_branch')
    },
    showWarnings: false,
  }

  // ---- The values and the spec ----

  const now = (): AutomationDraft => ({ ...state, launch: launchDraft() })
  const all = () => ({ now: now(), start: start(), base })
  const spec = createMemo(() => specOf(all(), shown()))

  const edit = (patch: Partial<OwnFields>) => batch(() => {
    setState(patch)
    clearRefused(field => Object.keys(patch).some(key => OWN_KEYS[key as keyof OwnFields].includes(field)))
  })
  const editEvent = (key: string, patch: EventPatch) => batch(() => {
    setState('events', event => event.key === key, patch as Partial<EventDraft>)
    clearRefused(field => Object.keys(patch).some(name => field === `${key}.${FILE_KEYS[name as keyof EventPatch]}`))
  })
  const addEvent = (kind: EventDraft['kind']): string => {
    const event = draftForKind[kind]()
    edit({ events: [...unwrap(state.events), event] })
    return event.key
  }
  const changeEventKind = (key: string, kind: EventDraft['kind']) => {
    edit({ events: unwrap(state.events).map(event => event.key === key && event.kind !== kind ? { ...draftForKind[kind](), key, title: event.title } : event) })
    clearRefused(field => field === key || field.startsWith(`${key}.`))
  }
  const removeEvent = (key: string) => batch(() => {
    setState(produce((fields) => {
      fields.events = fields.events.filter(event => event.key !== key)
    }))
    clearRefused(field => field === 'events' || field === key || field.startsWith(`${key}.`))
  })

  // ---- The faults ----

  /** A fault of an event stays at this event when the user removes another one, so it has the key of the event. */
  const withEventKeys = (faults: readonly AutomationFault[]) => faults.map(({ field, text }) => ({
    text,
    field: field.replace(/^terminal\.(?!command$|shell$)/, 'agent.').replace(/^events\[(\d+)\]/, (_, i: string) => state.events[Number(i)]?.key ?? 'events'),
  }))
  function clearRefused(isOver: (field: string) => boolean) {
    setRefused(faults => faults.some(({ field }) => isOver(field)) ? faults.filter(({ field }) => !isOver(field)) : faults)
  }
  /** The values that are too long or that stand twice. The user must correct them before a save. */
  const limits = createMemo(() => withEventKeys(limitFaults(spec())))
  const faults = createMemo(() => [...limits(), ...refused()])

  return {
    state,
    launch,
    launchDraft,
    gitOptions,
    spec,
    base,
    edit,
    editEvent,
    addEvent,
    changeEventKind,
    removeEvent,
    limits,
    faults,
    /** The text below the control of a field, such as `name`, or `<key of the event>.title`. */
    faultAt: (field: string): string | undefined => faults().find(fault => fault.field === field)?.text,
    /** Show the values that the Worker refused. */
    refuse: (list: readonly AutomationFault[]) => setRefused(withEventKeys(list).map(({ field, text }) => ({ field, text: faultSentence(text) }))),
    isChanged: () => isChanged(all(), shown()),
    /** What the launcher shows for choices that nobody made. */
    showLaunch: setShown,
    /** The launcher knows the options of the stored preset now, and it shows them as the ones of the user. */
    takeStoredPreset: (presets: ShownLaunch['presets']) => {
      const preset = presets.find(({ kind }) => kind === storedPreset())
      if (!preset || storedPreset() === PermissionPresetKind.UNSPECIFIED)
        return
      batch(() => {
        setStoredPreset(PermissionPresetKind.UNSPECIFIED)
        moveStart({ storedPreset: PermissionPresetKind.UNSPECIFIED })
        launch.edit({ options: { ...preset.options, ...unwrap(form.options) } }, false)
      })
    },
    /** All values, for another form that shows them again. */
    snapshot: () => structuredClone({ draft: { ...unwrap(state), launch: unwrap(launchDraft()) }, start: start() }),
  }
}

export type AutomationForm = ReturnType<typeof useAutomationForm>
