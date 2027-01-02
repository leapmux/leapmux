import type { Component, JSX } from 'solid-js'
import type { PaletteContent, PaletteEntry, PaletteSkill, PaletteSkillTarget } from './commandPalette'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AgentCommand } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentSettingsSnapshot, SettingEntry } from '~/lib/completion/agentSettings'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import FileIcon from 'lucide-solid/icons/file'
import GitBranch from 'lucide-solid/icons/git-branch'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import Search from 'lucide-solid/icons/search'
import SlidersHorizontal from 'lucide-solid/icons/sliders-horizontal'
import Sparkles from 'lucide-solid/icons/sparkles'
import Zap from 'lucide-solid/icons/zap'
import { batch, createEffect, createMemo, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
import { Dialog } from '~/components/common/Dialog'
import { TabRefIcons } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { Kbd } from '~/components/common/Kbd'
import { SelectMenuPanel } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { LEVEL_ICONS } from '~/components/memory/levelIcons'
import { DiffStatsBadge } from '~/components/tree/gitStatusUtils'
import { AgentCommandOrigin } from '~/generated/proto/leapmux/v1/agent_pb'
import { getSettingCommandNames, searchAgentSettings, settingCommandLabel } from '~/lib/completion/agentSettings'
import { fuzzyRank } from '~/lib/completion/fuzzyRank'
import { availablePickerCommands, loadAgentCommands, withoutSettingCommands } from '~/lib/completion/sources/skillSource'
import { ignoreRepeatsUntilRelease } from '~/lib/heldKey'
import { formatShortcut, getPrimaryShortcutHintText } from '~/lib/shortcuts/display'
import { matchesWords, searchWords } from '~/lib/wordSearch'
import { searchStore } from '~/stores/search.store'
import { tabTypeDisplayLabel } from '~/stores/tab.helpers'
import {
  agentCommandsToPaletteSkills,
  shownFiles,
  skillTargetToCompletionContext,
} from './commandPalette'
import * as styles from './CommandPaletteDialog.css'
import { historyFallbackIcon } from './NavigationHistoryPopover'

const COMMANDS = 'Commands'
const SEARCH_EVERYTHING_ID = '__search_everything__'
const SKILLS = 'Skills'
const SETTINGS = 'Agent Settings'

type PaletteMode = 'all' | 'skills' | 'commands' | 'places'

function parsePaletteQuery(raw: string): { mode: PaletteMode, effectiveQuery: string } {
  const trimmedStart = raw.trimStart()
  if (trimmedStart.startsWith('/'))
    return { mode: 'skills', effectiveQuery: trimmedStart.slice(1).trim() }
  if (trimmedStart.startsWith('>'))
    return { mode: 'commands', effectiveQuery: trimmedStart.slice(1).trim() }
  if (trimmedStart.startsWith('@'))
    return { mode: 'places', effectiveQuery: trimmedStart.slice(1).trim() }
  return { mode: 'all', effectiveQuery: trimmedStart.trim() }
}

export interface CommandPaletteDialogProps {
  content: PaletteContent
  /** Whether two quick taps of Shift open the palette, for the hint. */
  doubleTapShift: boolean
  /** Initial resolved skill target captured when the palette opened. */
  initialSkillTarget?: PaletteSkillTarget | undefined
  /** Candidate skill targets offered by the explicit Change… target picker. */
  availableSkillTargets?: readonly PaletteSkillTarget[] | undefined
  /** Optional prefetched commands for `initialSkillTarget`. */
  initialSkills?: readonly AgentCommand[] | undefined
  initialSkillOrigin?: AgentCommandOrigin | undefined
  /** Optional loader override (defaults to `loadAgentCommands`). */
  loadSkills?: ((target: PaletteSkillTarget, signal?: AbortSignal) => Promise<{ commands: readonly AgentCommand[], origin: AgentCommandOrigin }>) | undefined
  /** Called on `Enter` (or click) for a skill that does not take the fast-path immediate run. */
  onPrepareSkill?: ((skill: PaletteSkill, target: PaletteSkillTarget) => void) | undefined
  /** Called on `Mod+Enter`, clicking **Run**, or fast-path `Enter` for eligible built-ins. */
  onRunSkill?: ((skill: PaletteSkill, target: PaletteSkillTarget) => void) | undefined
  /** True only when `Enter` should fast-path immediate execution for this skill on this target. */
  canFastPathRunSkill?: ((skill: PaletteSkill, target: PaletteSkillTarget) => boolean) | undefined
  /** The live settings of a target. A target without an open agent or draft has none. */
  getTargetSettings?: ((target: PaletteSkillTarget) => AgentSettingsSnapshot | undefined) | undefined
  onOpenPreferences: () => void
  onSearchEverything?: ((query: string) => void) | undefined
  onClose: () => void
}

/** One search field for everything that the user can open: a prompt, a workspace, a tab, an entry of the memory, a file, a skill, or a command. */
export const CommandPaletteDialog: Component<CommandPaletteDialogProps> = (props) => {
  const [query, setQuery] = createSignal('')
  const [activeTarget, setActiveTarget] = createSignal<PaletteSkillTarget | undefined>(
    untrack(() => props.initialSkillTarget),
  )
  const [pickerOpen, setPickerOpen] = createSignal(false)
  const [catalog, setCatalog] = createSignal(untrack(() => ({
    commands: props.initialSkills ?? [],
    origin: props.initialSkillOrigin ?? AgentCommandOrigin.UNSPECIFIED,
  })))
  const [skillsLoading, setSkillsLoading] = createSignal(false)
  const [highlightedOption, setHighlightedOption] = createSignal<SelectMenuOption | undefined>(undefined)
  let search: HTMLInputElement | undefined
  let loadedTargetId: string | undefined = untrack(() => (props.initialSkills !== undefined ? props.initialSkillTarget?.id : undefined))
  let fetchedTargetId: string | undefined

  /** The setting whose options fill the list, such as `model`. */
  const [openSetting, setOpenSetting] = createSignal<string>()
  let queryBeforeSetting = ''

  // Inside a setting, the whole text is the search, so a leading `/` or `>` changes no mode.
  const parsedQuery = createMemo(() => openSetting() === undefined
    ? parsePaletteQuery(query())
    : { mode: 'all' as const, effectiveQuery: query().trim() })
  const inSkillMode = createMemo(() => parsedQuery().mode === 'skills')

  // Load skills for the active target on mount (when uncached), on target switch via Change…,
  // or once when entering `/` skill mode if only an empty prefetched list was provided.
  createEffect(() => {
    const target = activeTarget()
    if (!target) {
      setCatalog({ commands: [], origin: AgentCommandOrigin.UNSPECIFIED })
      setSkillsLoading(false)
      return
    }
    if (fetchedTargetId === target.id)
      return
    if (loadedTargetId === target.id) {
      if (untrack(catalog).commands.length > 0 || !inSkillMode())
        return
    }

    const abort = new AbortController()
    onCleanup(() => abort.abort())
    setSkillsLoading(true)
    const loader = props.loadSkills
      ?? ((t: PaletteSkillTarget, sig?: AbortSignal) => loadAgentCommands(skillTargetToCompletionContext(t), sig ? { signal: sig } : undefined))
    void loader(target, abort.signal).then(
      (res) => {
        if (abort.signal.aborted)
          return
        loadedTargetId = target.id
        fetchedTargetId = target.id
        setCatalog(res)
        setSkillsLoading(false)
      },
      () => {
        if (!abort.signal.aborted) {
          fetchedTargetId = target.id
          setSkillsLoading(false)
        }
      },
    )
  })

  // The reader keeps its target, because a setting applies after the dialog closed.
  const settingsReader = createMemo(() => {
    const staticTarget = activeTarget()
    const staticRead = props.getTargetSettings
    return () => staticTarget && staticRead?.(staticTarget)
  })
  const settingNames = createMemo<string[]>(() => getSettingCommandNames(settingsReader()()), [], {
    equals: (a, b) => a.join(',') === b.join(','),
  })
  const settingSearch = createMemo<{ command?: string, query: string }>(() => {
    const command = openSetting()
    const { mode, effectiveQuery } = parsedQuery()
    if (command !== undefined)
      return { command, query: effectiveQuery }
    if (mode === 'skills') {
      const [, name = '', argument = ''] = /^\s*\/(\S+)\s(.*)$/.exec(query()) ?? []
      if (settingNames().includes(name.toLowerCase()))
        return { command: name.toLowerCase(), query: argument.trim() }
    }
    return { query: effectiveQuery }
  })
  const settingEntries = createMemo<SettingEntry[]>(() => {
    const { command, query: text } = settingSearch()
    const { mode } = parsedQuery()
    if (!command && (mode === 'places' || (mode === 'all' && text === '')))
      return []
    return searchAgentSettings(settingsReader(), text, { command, descriptions: true })
  })
  const settingById = createMemo(() => new Map(settingEntries().map(entry => [entry.id, entry] as const)))

  const paletteSkills = createMemo(() => agentCommandsToPaletteSkills(withoutSettingCommands(catalog().commands, settingNames())))
  const skillById = createMemo(() => new Map(paletteSkills().map(s => [s.id, s] as const)))

  const option = (group: string, entry: PaletteEntry, extra: Partial<SelectMenuOption> = {}): SelectMenuOption => ({
    value: entry.id,
    label: entry.label,
    group,
    ...(entry.detail === undefined
      ? {}
      : { detail: { text: () => entry.detail! } }),
    ...extra,
  })
  const icon = (glyph: typeof FileIcon): (() => JSX.Element) => () => <Icon icon={glyph} size="sm" />

  // The options stay the same objects while the user types, so the rows of the list stay also.
  const all = createMemo(() => {
    const { approvals, history, workspaces, tabs, memory, files, commands } = props.content
    const places = `Workspaces and tabs (${tabs.length} open)`
    return {
      before: [
        ...approvals.map(entry => option('Needs attention', entry, { leading: icon(MessageCircleQuestionMark) })),
        ...history.map(entry => option('Navigation History', entry, {
          leading: entry.tab
            ? () => <TabRefIcons tab={entry.tab!} />
            : icon(historyFallbackIcon(entry.kind)),
        })),
        ...workspaces.map(entry => option(places, entry, { leading: icon(entry.isAutomation ? Zap : GitBranch) })),
        ...tabs.map(entry => option(places, entry, { leading: () => <TabRefIcons tab={entry.tab} />, searchText: tabTypeDisplayLabel(entry.tab.type) ?? '' })),
      ],
      memory: memory.map(entry => option('Memory', entry, { leading: icon(LEVEL_ICONS[entry.level]) })),
      fileEntries: files,
      files: new Map(files.map(entry => [entry.id, option('Changed branch files', entry, {
        leading: icon(FileIcon),
        detail: {
          text: () => '',
          render: () => <DiffStatsBadge stats={{ added: entry.linesAdded, deleted: entry.linesDeleted, untracked: 0 }} />,
        },
      })])),
      after: commands.map(entry => option(COMMANDS, entry)),
    }
  })

  const skillOptions = createMemo<SelectMenuOption[]>(() =>
    paletteSkills().map(skill => ({
      value: skill.id,
      label: skill.label,
      group: SKILLS,
      leading: icon(Sparkles),
      ...(skill.argumentHint ? { tag: skill.argumentHint } : {}),
      ...(skill.detail ? { detail: { text: () => skill.detail! } } : {}),
      ...(skill.disabled
        ? {
            disabled: true,
            ...(skill.disabledReason ? { tooltip: skill.disabledReason } : {}),
          }
        : {}),
      ...(skill.searchText ? { searchText: skill.searchText } : {}),
    })),
  )

  const settingOptions = createMemo<SelectMenuOption[]>(() => {
    const slash = inSkillMode()
    return settingEntries().map((entry) => {
      const isCommand = entry.id === `setting:${entry.command}`
      const detail = [
        entry.isCurrent && 'Current',
        entry.matchedId,
        entry.currentLabel && `Current: ${entry.currentLabel}`,
        slash && isCommand && entry.apply && entry.label,
      ].filter(Boolean).join(' · ')
      const tooltip = entry.disabledReason ?? (isCommand && !entry.apply ? undefined : entry.detail)
      return {
        value: entry.id,
        label: slash && isCommand ? `/${entry.command}` : entry.label,
        group: SETTINGS,
        leading: icon(SlidersHorizontal),
        ...(detail && { detail: { text: () => detail } }),
        ...(tooltip && { tooltip }),
        disabled: entry.disabledReason !== undefined,
      }
    })
  })

  /**
   * Put the settings first only when they match the query better than every other entry. Enter
   * applies a setting at once, so an equally good tab, skill, or command keeps the first place.
   */
  const withSettings = (others: SelectMenuOption[]): SelectMenuOption[] => {
    const settings = settingOptions()
    if (settings.length === 0)
      return others
    const q = settingSearch().query.toLowerCase()
    const labels = () => others.map(({ label }) => label.toLowerCase().replace(/^\//, ''))
    const has = (match: SettingEntry['match']) => settingEntries().some(entry => entry.match === match && entry.disabledReason === undefined)
    const first = (has('exact') && !labels().includes(q))
      || (has('text') && !labels().some(label => label.includes(q)))
    return first ? [...settings, ...others] : [...others, ...settings]
  }

  const options = createMemo(() => {
    if (settingSearch().command)
      return settingOptions()
    const { mode, effectiveQuery } = parsedQuery()
    if (mode === 'skills') {
      const target = activeTarget()
      // A picker acts on the current composer. Never offer it for a different agent or a new draft.
      if (!target || target.id !== props.initialSkillTarget?.id || skillsLoading()
        || (target.kind !== 'active-agent' && target.kind !== 'draft-tab')) {
        return withSettings(skillOptions())
      }
      const actions = availablePickerCommands(catalog().commands).flatMap((picker) => {
        const command = props.content.commands.find(entry => entry.id === `command:${picker.id}`)
        return command
          ? [option(SKILLS, { ...command, label: `/${picker.mode}`, detail: 'LeapMux' }, { leading: icon(Sparkles), searchText: picker.description })]
          : []
      })
      return withSettings([...actions, ...skillOptions()])
    }
    const current = all()
    if (mode === 'commands')
      return withSettings(current.after)
    if (mode === 'places') {
      return [
        ...current.before,
        ...current.memory,
        ...shownFiles(current.fileEntries, effectiveQuery || 'all').map(entry => current.files.get(entry.id)!),
      ]
    }
    return [
      ...withSettings([
        ...current.before,
        ...(effectiveQuery === ''
          ? []
          : current.memory),
        ...shownFiles(current.fileEntries, effectiveQuery).map(entry => current.files.get(entry.id)!),
        ...skillOptions(),
        ...current.after,
      ]),
      // A prefix such as `/` narrows the list, so only the plain search offers to continue in Global Search.
      ...(effectiveQuery === ''
        ? []
        : [{
            value: SEARCH_EVERYTHING_ID,
            label: `Search Everything for “${effectiveQuery}”`,
            leading: icon(Search),
            pinned: true,
            dividerBefore: true,
            testId: 'command-palette-search-everything',
          }]),
    ]
  })

  const runs = createMemo(() => new Map(
    Object.values(props.content).flatMap((entries: PaletteEntry[]) => entries.map(entry => [entry.id, entry.run] as const)),
  ))

  const rankOption = (opt: SelectMenuOption): number | null => {
    const setting = settingById().get(opt.value)
    // `/model ` has no argument yet. The present value then comes first, so Enter changes nothing.
    if (setting)
      return settingSearch().query === '' && setting.isCurrent ? 1 : setting.score
    const { effectiveQuery } = parsedQuery()
    if (effectiveQuery === '')
      return 1
    const labelMatch = fuzzyRank(effectiveQuery, opt.label)
    if (labelMatch)
      return labelMatch.score + 1000
    const secondary = [opt.detail?.text(), opt.searchText].filter(Boolean).join(' ')
    const secondaryMatch = fuzzyRank(effectiveQuery, secondary)
    if (secondaryMatch)
      return secondaryMatch.score
    return matchesWords(searchWords(effectiveQuery), opt.label, secondary) ? 0 : null
  }

  const canRunDirectly = (skill: PaletteSkill, target: PaletteSkillTarget | undefined): { allowed: boolean, reason?: string | undefined } => {
    if (!target)
      return { allowed: false, reason: 'No agent target available' }
    if (skill.disabled)
      return { allowed: false, reason: skill.disabledReason }
    if (target.kind === 'draft-tab' || target.kind === 'new-draft')
      return { allowed: false, reason: 'Prepare in the draft composer and launch the agent first' }
    return { allowed: true }
  }

  function invokeSkill(skill: PaletteSkill, mode: 'primary' | 'run') {
    const target = activeTarget()
    if (!target || skill.disabled)
      return
    const shouldRun = mode === 'run'
      || (skill.command.fastPathBuiltin === true && props.canFastPathRunSkill?.(skill, target) === true)
    if (shouldRun && !canRunDirectly(skill, target).allowed)
      return
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    props.onClose()
    if (shouldRun)
      props.onRunSkill?.(skill, target)
    else
      props.onPrepareSkill?.(skill, target)
  }

  function enterSetting(command: string) {
    queryBeforeSetting = query()
    // The list chooses its first highlight when the setting opens, so it must see the empty query then.
    batch(() => {
      setOpenSetting(command)
      setQuery('')
    })
    search?.focus()
  }

  function leaveSetting() {
    batch(() => {
      setOpenSetting(undefined)
      setQuery(queryBeforeSetting)
    })
    search?.focus()
  }

  function select(id: string) {
    if (id === SEARCH_EVERYTHING_ID) {
      const q = query().trim()
      ignoreRepeatsUntilRelease({ key: 'Enter' })
      props.onClose()
      if (props.onSearchEverything)
        props.onSearchEverything(q)
      else
        searchStore.openDialog(q)
      return
    }
    const setting = settingById().get(id)
    if (setting) {
      if (setting.disabledReason !== undefined)
        return
      ignoreRepeatsUntilRelease({ key: 'Enter' })
      if (!setting.apply) {
        enterSetting(setting.command)
        return
      }
      props.onClose()
      setting.apply()
      return
    }
    const skill = skillById().get(id)
    if (skill) {
      invokeSkill(skill, 'primary')
      return
    }
    const run = runs().get(id)
    if (!run)
      return
    // The key that selected the entry can still be down. The place that opens must not get its repeats.
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    // The open dialog keeps the focus from everything behind it, so close it first.
    props.onClose()
    run()
  }

  function secondarySelect(id: string) {
    const skill = skillById().get(id)
    if (skill) {
      invokeSkill(skill, 'run')
      return
    }
    select(id)
  }

  const highlightedSkill = createMemo<PaletteSkill | undefined>(() => {
    const opt = highlightedOption()
    return opt ? skillById().get(opt.value) : undefined
  })

  const openSettingLabel = createMemo(() => {
    const command = openSetting()
    return command === undefined ? undefined : settingCommandLabel(settingsReader()(), command) ?? command
  })

  const showTargetBar = createMemo(() => {
    const target = activeTarget()
    if (!target)
      return false
    return parsedQuery().mode === 'skills'
      || skillOptions().length > 0
      || settingNames().length > 0
      || (props.availableSkillTargets?.length ?? 0) > 1
  })

  const modEnterLabel = formatShortcut('$mod+Enter')

  return (
    <Dialog
      title="Command Palette"
      class={styles.palette}
      data-testid="command-palette"
      // Not `autoFocus` of the panel, which waits for the next frame: a fast user types before it.
      initialFocus={() => search}
      onClose={props.onClose}
    >
      <SelectMenuPanel
        ariaLabel="Command Palette"
        options={options()}
        value={settingSearch().command ? settingEntries().find(entry => entry.isCurrent)?.id ?? '' : ''}
        resetKey={openSetting}
        onEscape={openSetting() === undefined ? undefined : leaveSetting}
        onSelect={select}
        onSecondaryAction={secondarySelect}
        onHighlightChange={setHighlightedOption}
        rank={rankOption}
        filter
        filterRef={(el) => {
          search = el
          el.addEventListener('keydown', (event) => {
            if (event.key !== 'Backspace' || openSetting() === undefined || query() !== '')
              return
            event.preventDefault()
            leaveSetting()
          })
        }}
        query={query}
        setQuery={setQuery}
        highlightQuery={() => settingSearch().query}
        // Enter right after the palette opened must not run a command or skill without explicit navigation or search.
        canStartOn={({ group }) => group !== COMMANDS && group !== SKILLS && group !== SETTINGS}
        loadingLabel={parsedQuery().mode === 'skills' && skillsLoading() && skillOptions().length === 0 && settingOptions().length === 0
          ? 'Loading skills…'
          : undefined}
        emptyLabel={parsedQuery().mode === 'skills'
          ? (activeTarget() ? 'No skills available for this target' : 'No agent target available for skills')
          : 'No options'}
        filterPlaceholder={openSettingLabel() ? `Search ${openSettingLabel()} options…` : 'Search tabs, files, /skills, >commands, @places…'}
        filterAriaLabel="Search the command palette"
        filterTestId="command-palette-search"
        headerLeading={<Icon icon={Search} size="sm" class={styles.searchIcon} />}
        headerTrailing={<span class={styles.escape} aria-hidden="true"><Kbd>{formatShortcut('Escape')}</Kbd></span>}
        headerExtra={(
          <Show when={showTargetBar() && activeTarget()}>
            {target => (
              <div>
                <div class={styles.targetBar} data-testid="command-palette-skill-target">
                  <span class={styles.targetLabel}>
                    <Show when={openSettingLabel()} fallback={<span>Skills →</span>}>
                      {label => (
                        <Tooltip text="Back to All Results">
                          <button
                            type="button"
                            class={styles.settingBack}
                            data-testid="command-palette-setting-back"
                            onClick={leaveSetting}
                          >
                            <Icon icon={ChevronLeft} size="xs" />
                            {label()}
                          </button>
                        </Tooltip>
                      )}
                    </Show>
                    {' '}
                    <span class={styles.targetName}>{target().title}</span>
                    <Show when={catalog().origin === AgentCommandOrigin.PREDICTED}>
                      {' '}
                      <span>· More skills may appear after launch</span>
                    </Show>
                  </span>
                  <Show when={(props.availableSkillTargets?.length ?? 0) > 1}>
                    <button
                      type="button"
                      class={styles.targetChangeButton}
                      data-testid="command-palette-change-target"
                      aria-expanded={pickerOpen()}
                      onClick={() => setPickerOpen(open => !open)}
                    >
                      Change…
                    </button>
                  </Show>
                </div>
                <Show when={pickerOpen() && props.availableSkillTargets}>
                  {targets => (
                    <div class={styles.targetPickerList} role="group" aria-label="Choose skill target" data-testid="command-palette-target-picker">
                      <For each={targets()}>
                        {candidate => (
                          <button
                            type="button"
                            class={styles.targetPickerOption}
                            classList={{ [styles.targetPickerOptionActive]: candidate.id === target().id }}
                            data-testid={`command-palette-target-${candidate.id}`}
                            onClick={() => {
                              if (candidate.id !== target().id) {
                                loadedTargetId = undefined
                                fetchedTargetId = undefined
                                setCatalog({ commands: [], origin: AgentCommandOrigin.UNSPECIFIED })
                                if (openSetting() !== undefined)
                                  leaveSetting()
                                setActiveTarget(candidate)
                              }
                              setPickerOpen(false)
                              search?.focus()
                            }}
                          >
                            {candidate.title}
                          </button>
                        )}
                      </For>
                    </div>
                  )}
                </Show>
              </div>
            )}
          </Show>
        )}
        optionTestIdPrefix="command-palette-option"
        footer={(
          <div class={styles.footerStack}>
            <Show when={highlightedSkill()}>
              {(skill) => {
                const target = () => activeTarget()
                const runState = () => canRunDirectly(skill(), target())
                const isFastPath = () => Boolean(
                  target()
                  && skill().command.fastPathBuiltin === true
                  && props.canFastPathRunSkill?.(skill(), target()!) === true,
                )
                return (
                  <div class={styles.previewCard} data-testid="command-palette-skill-preview">
                    <div class={styles.previewBody}>
                      <div class={styles.previewTitleRow}>
                        <span class={styles.previewName}>{skill().label}</span>
                        <Show when={skill().argumentHint}>
                          {hint => <span class={styles.previewHint}>{hint()}</span>}
                        </Show>
                      </div>
                      <Show when={skill().description}>
                        {desc => <span class={styles.previewDesc}>{desc()}</span>}
                      </Show>
                    </div>
                    <div class={styles.previewActions}>
                      <span class={styles.previewKeyHint}>
                        <Kbd>{formatShortcut('Enter')}</Kbd>
                        <span>{isFastPath() ? 'Run' : 'Prepare'}</span>
                      </span>
                      <Show when={runState().allowed}>
                        <span class={styles.previewKeyHint} data-testid="command-palette-run-key-hint">
                          <Kbd>{modEnterLabel}</Kbd>
                          <span>Run</span>
                        </span>
                      </Show>
                      <Tooltip text={runState().allowed ? `Run immediately (${modEnterLabel})` : runState().reason}>
                        <button
                          type="button"
                          class={styles.runButton}
                          disabled={!runState().allowed}
                          data-testid="command-palette-run-skill"
                          onClick={() => invokeSkill(skill(), 'run')}
                        >
                          Run
                        </button>
                      </Tooltip>
                    </div>
                  </div>
                )
              }}
            </Show>
            <div class={styles.footer}>
              <span class={styles.hint}>
                Open with
                <Show when={props.doubleTapShift}>
                  <Kbd>{formatShortcut('Shift')}</Kbd>
                  <Kbd>{formatShortcut('Shift')}</Kbd>
                </Show>
                <Show when={getPrimaryShortcutHintText('app.commandPalette')}>
                  {keys => (
                    <>
                      {props.doubleTapShift
                        ? 'or'
                        : ''}
                      <Kbd>{keys()}</Kbd>
                    </>
                  )}
                </Show>
              </span>
              <button
                type="button"
                class={styles.preferences}
                data-testid="command-palette-preferences"
                onClick={() => {
                  props.onClose()
                  props.onOpenPreferences()
                }}
              >
                Preferences
              </button>
            </div>
          </div>
        )}
      />
    </Dialog>
  )
}
