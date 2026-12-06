import type { DirectOverrides, Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { InspectSetupResponse, SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import Blocks from 'lucide-solid/icons/blocks'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Terminal from 'lucide-solid/icons/terminal'
import { createEffect, createMemo, createSignal, For, on, Show } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { Alert } from '~/components/common/Alert'
import { CollapsibleToggle } from '~/components/common/CollapsibleToggle'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { SetupDirectory, SetupMode, SetupState, SetupSuggestion, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { pluralize } from '~/lib/plural'
import { statusDotDanger, statusDotMuted, statusDotSuccess, statusDotWarning } from '~/styles/statusDot.css'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { CompareSettingsDisclosure, OptionChoice, ShellCompletionList, SkillList, SkillTargetGrid } from './SetupChoices'
import { aggregateSkillBadge, hasRecommendedSetup, mayRepair, skillNameFromId, stateMeta, summarizeCliDirectory, summarizeCommands, summarizeCompletionsForHosts, summarizeSkills } from './setupPresentation'
import { formatApplicableWarnings, OptionWarnings, SetupResourceRow, sharedResolvedPath, StatusBadge } from './SetupPrimitives'
import { applyDirectOverrides, directFields, effectiveDirect, pendingChangeCount, skillTargetMeta } from './sharedChoices'

function resourceDot(state: SetupState): { class: string, label: string } {
  const meta = stateMeta(state)
  if (meta.variant === 'success')
    return { class: statusDotSuccess, label: meta.label }
  if (meta.variant === 'danger')
    return { class: statusDotDanger, label: meta.label }
  if (meta.variant === 'warning')
    return { class: statusDotWarning, label: meta.label }
  return { class: statusDotMuted, label: meta.label }
}

function directoryLabel(dir: SetupDirectory): string {
  return dir === SetupDirectory.USER
    ? 'User'
    : 'System'
}

export function SetupStatus(props: {
  selected: SetupDestination[]
  overrides: DirectOverrides
  hasScopedDecisions?: boolean | undefined
  openTool?: SetupTool | undefined
  discovering?: boolean | undefined
  busy: boolean
  suggestionsBusy?: boolean | undefined
  backToBatch?: (() => void) | undefined
  onChangeOverrides: (next: DirectOverrides) => void
  onDiscard: () => void
  onReviewDirect: (trigger: HTMLButtonElement) => void
  onReviewRecommended: (task: Overrides, trigger: HTMLButtonElement) => void
  onToolAction: (d: SetupDestination, tool: SetupTool, trigger: HTMLButtonElement, overrides?: Overrides) => void
  onUninstall: (tool: SetupTool, mode: SetupMode, trigger: HTMLButtonElement) => void
  onRepair: (d: SetupDestination, r: SetupResource, trigger: HTMLButtonElement) => void
  onVerify: (d: SetupDestination, r: SetupResource) => void
  onToggleSuggestions: (d: SetupDestination, value: SetupSuggestion, input: HTMLInputElement) => void
}) {
  const readyDestinations = createMemo(() => props.selected.filter((d): d is SetupDestination & { inventory: InspectSetupResponse } => !!d.inventory && !d.error))
  const unavailableDestinations = createMemo(() => props.selected.filter(d => !d.inventory || !!d.error))
  const inventories = createMemo(() => readyDestinations().map(d => d.inventory))
  const singleDest = createMemo(() => (readyDestinations().length === 1
    ? readyDestinations()[0]
    : undefined))

  const overrideValues = () => props.overrides.values
  const rows = createMemo(() => directFields(inventories(), overrideValues()))
  const pendingCount = createMemo(() => pendingChangeCount(inventories(), overrideValues(), rows()))
  const recommended = createMemo(() => hasRecommendedSetup(inventories()))

  function toggleDirect(ids: string[], value?: boolean) {
    if (props.busy)
      return
    props.onChangeOverrides(applyDirectOverrides(inventories(), props.overrides, ids, value))
  }

  function selectAllInGroup(ids: string[]) {
    const toggleable = ids.filter(id => (rows().get(id)?.eligible.length ?? 0) > 0)
    const shouldEnable = toggleable.some(id => rows().get(id)!.eligible.some(({ host, field }) => !effectiveDirect(host, field, overrideValues())))
    toggleDirect(toggleable, shouldEnable)
  }

  // Command-line tools
  const cliIds = createMemo(() => [
    ...rows().keys(),
  ].filter(id => rows().get(id)?.field.option.key?.option.case === 'cliDirectory'))
  const allCliResources = createMemo(() => inventories().flatMap(h => h.resources.filter(r => r.key?.option.case === 'cliDirectory')))
  const commandsBadge = createMemo(() => summarizeCommands(allCliResources()))

  // Shell completions
  const completionsBadge = createMemo(() => summarizeCompletionsForHosts(inventories()))

  const toolReasons = (tool: SetupTool) => [
    ...new Set(inventories().flatMap(h => h.options
      .filter(o => o.key?.option.case === 'tool' && o.key.option.value === tool && o.reason)
      .map(o => (inventories().length > 1
        ? `${h.account}@${h.hostname} · ${o.reason}`
        : o.reason)))),
  ]

  // Agent Skills
  const allSkillResources = createMemo(() => inventories().flatMap(h => h.resources.filter(r => r.key?.option.case === 'skillName' || r.key?.option.case === 'skillTarget')))
  const allOptions = createMemo(() => inventories().flatMap(h => h.options))
  const skillsBadge = createMemo(() => summarizeSkills(allSkillResources(), allOptions()))
  const skillTargetIds = createMemo(() => [
    ...rows().keys(),
  ].filter(id => rows().get(id)?.field.option.key?.option.case === 'skillTarget'))
  const inventorySkillIds = createMemo(() => {
    const ids: string[] = []
    const seen = new Set<string>()
    for (const h of inventories()) {
      for (const o of h.options) {
        if (o.key?.option.case !== 'skillName')
          continue
        const id = `skillName:${o.key.option.value}`
        if (!seen.has(id)) {
          seen.add(id)
          ids.push(id)
        }
      }
    }
    for (const r of allSkillResources()) {
      if (r.key?.option.case !== 'skillName')
        continue
      const id = `skillName:${r.key.option.value}`
      if (!seen.has(id)) {
        seen.add(id)
        ids.push(id)
      }
    }
    return ids
  })
  const singleSkillResourcesByName = createMemo(() => {
    const single = singleDest()
    const byName = new Map<string, SetupResource[]>()
    if (!single)
      return byName
    for (const r of single.inventory.resources) {
      if (r.key?.option.case !== 'skillName')
        continue
      const name = r.key.option.value
      const list = byName.get(name) ?? []
      list.push(r)
      byName.set(name, list)
    }
    return byName
  })
  const startupUpdatesRow = createMemo(() => rows().get('startupUpdates:'))

  const [expandedSkills, setExpandedSkills] = createSignal<Record<string, boolean>>({})
  createEffect(on(() => [
    props.openTool,
    inventorySkillIds(),
  ] as const, ([openTool, ids]) => {
    if (openTool === SetupTool.SKILLS) {
      const next: Record<string, boolean> = {}
      for (const id of ids)
        next[id] = true
      setExpandedSkills(next)
    }
  }))

  const canUninstallCompletions = createMemo(() => inventories().some(h => h.resources.some(r =>
    r.key?.option.case === 'completion'
    && r.state !== SetupState.ABSENT
    && r.state !== SetupState.UNAVAILABLE
    && r.state !== SetupState.UNSPECIFIED)))

  const canUninstallSkills = createMemo(() => inventories().some(h =>
    h.resources.some(r =>
      r.key?.option.case === 'skillName'
      && r.state !== SetupState.ABSENT
      && r.state !== SetupState.UNAVAILABLE
      && r.state !== SetupState.UNSPECIFIED)
    || h.options.some(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS && o.savedChoice === true)))

  const desktopSingle = createMemo(() => {
    const d = singleDest()
    return d && !d.workerId
      ? d
      : undefined
  })

  return (
    <>
      <Show when={props.backToBatch}>
        {back => (
          <div class={styles.actions}>
            <button type="button" class="outline" disabled={props.busy} onClick={() => back()()}>
              All machine results
            </button>
          </div>
        )}
      </Show>

      <Show when={props.selected.length === 0}>
        <Show
          when={!isTauriApp()}
          fallback={<p class={styles.metadata}>Select a machine to view and edit its developer tools.</p>}
        >
          <section class={styles.changeCard}>
            <strong class={styles.sectionTitle}>Set up this computer</strong>
            <p class={styles.sectionHelp}>
              Connect a Worker to configure remote machines here, or run the setup command in a terminal on this computer:
            </p>
            <CommandSnippet command="leapmux setup" />
          </section>
        </Show>
      </Show>

      <For each={unavailableDestinations()}>
        {d => (
          <Show
            when={d.error}
            fallback={(
              <Show
                when={props.discovering && d.online}
                fallback={(
                  <Alert variant="warning" label={d.label}>
                    Worker offline. Connect this Worker to inspect its files.
                  </Alert>
                )}
              >
                <p role="status" class={styles.metadata}>
                  <Spinner size="xs" />
                  {' '}
                  {`Inspecting ${d.label}…`}
                </p>
              </Show>
            )}
          >
            {message => <Alert variant="error" label={d.label}>{message()}</Alert>}
          </Show>
        )}
      </For>

      <Show when={inventories().length > 0}>
        <Show when={pendingCount() === 0 && !props.hasScopedDecisions && recommended().ready}>
          <div class={styles.calloutCard}>
            <span>{recommended().summary}</span>
            <button
              type="button"
              class="outline"
              data-setup-entry="review"
              disabled={props.busy}
              onClick={e => props.onReviewRecommended(recommended().task, e.currentTarget)}
            >
              {recommended().kind === 'update'
                ? 'Review updates…'
                : 'Review recommended setup…'}
            </button>
          </div>
        </Show>

        {/* Command-line tools */}
        <section class={styles.section} aria-label="Command-line tools">
          <div class={styles.rowBetween}>
            <div class={styles.sectionTitleGroup}>
              <Icon icon={Terminal} size="sm" aria-hidden="true" />
              <h3 class={styles.sectionTitle}>Command-line tools</h3>
            </div>
            <StatusBadge meta={commandsBadge()} />
          </div>
          <p class={styles.sectionHelp}>Install the leapmux CLI and its lmx shortcut on your PATH.</p>
          <For each={toolReasons(SetupTool.COMMANDS)}>
            {reason => <Alert variant="warning">{reason}</Alert>}
          </For>

          <Show when={cliIds().length > 0}>
            <div class={styles.choiceGrid}>
              <For each={cliIds()}>
                {(id) => {
                  const row = () => rows().get(id)!
                  const dir = () => {
                    const opt = row().field.option.key?.option
                    return opt?.case === 'cliDirectory'
                      ? opt.value
                      : SetupDirectory.USER
                  }
                  const activeEntries = () => row().activeEntries
                  const eligible = () => row().eligible
                  const selectedCount = () => activeEntries().filter(({ host, field }) => effectiveDirect(host, field, overrideValues())).length
                  const mixed = () => selectedCount() > 0 && selectedCount() < activeEntries().length
                  const checked = () => activeEntries().length > 0 && selectedCount() === activeEntries().length
                  const pathHint = () => sharedResolvedPath(row().entries, inventories().length > 1)
                  const dirResources = () => allCliResources().filter(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === dir())
                  const dirBadge = () => summarizeCliDirectory(dirResources(), eligible().length === 0 && checked())
                  const singleAction = () => {
                    const d = singleDest()
                    if (!d || eligible().length > 0)
                      return undefined
                    if (dirResources().some(r => r.state === SetupState.OWNED_BROKEN))
                      return 'Repair'
                    if (dirResources().some(r => r.state === SetupState.OUTDATED))
                      return 'Update'
                    return undefined
                  }

                  return (
                    <div>
                      <OptionChoice
                        card
                        label={directoryLabel(dir())}
                        subtitle={pathHint()}
                        checked={checked()}
                        mixed={mixed()}
                        selectedCount={selectedCount()}
                        eligibleCount={activeEntries().length}
                        hostsCount={inventories().length}
                        disabled={props.busy || eligible().length === 0}
                        busy={props.busy}
                        changed={Object.hasOwn(overrideValues(), id)}
                        badge={dirBadge()}
                        onToggle={value => toggleDirect([id], value)}
                        trailing={(
                          <Show when={singleAction()}>
                            {actionLabel => (
                              <button
                                type="button"
                                class="outline"
                                disabled={props.busy}
                                data-setup-entry={`configure-${SetupTool.COMMANDS}-${dir()}`}
                                onClick={e => props.onToolAction(singleDest()!, SetupTool.COMMANDS, e.currentTarget, { [id]: true })}
                              >
                                {actionLabel()}
                              </button>
                            )}
                          </Show>
                        )}
                      />
                      <OptionWarnings
                        reasons={[
                          ...row().reasons,
                        ]}
                        warnings={formatApplicableWarnings(row().entries, inventories().length > 1)}
                      />
                    </div>
                  )
                }}
              </For>
            </div>
          </Show>

          <Show when={singleDest()}>
            {(dest) => {
              const cliFiles = () => dest().inventory.resources.filter(r => r.key?.option.case === 'cliDirectory')
              const visibleFiles = () => {
                const files = cliFiles()
                const presentDirs = new Set(files
                  .filter(r => r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
                  .flatMap(r => r.key?.option.case === 'cliDirectory'
                    ? [r.key.option.value]
                    : []))
                if (presentDirs.size === 0)
                  return files
                return files.filter(r =>
                  (r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
                  || (r.key?.option.case === 'cliDirectory' && presentDirs.has(r.key.option.value))
                  || !!r.owner
                  || !!r.resolvedPath
                  || !!r.reason)
              }
              return (
                <Show when={visibleFiles().length > 0}>
                  <div class={styles.listCard}>
                    <For each={visibleFiles()}>
                      {(r) => {
                        const dot = () => resourceDot(r.state)
                        return (
                          <div class={styles.listRow}>
                            <div class={styles.rowBetween}>
                              <span class={styles.inlineCheckRow}>
                                <StatusDot class={dot().class} label={dot().label} />
                                <strong>{r.name}</strong>
                                <Show when={r.path}><code class={styles.monoPath}>{r.path}</code></Show>
                              </span>
                              <div class={styles.actions}>
                                <StatusBadge meta={stateMeta(r.state)} />
                                <Show when={mayRepair(r)}>
                                  <button
                                    type="button"
                                    class="outline"
                                    disabled={props.busy}
                                    data-setup-entry={`repair:${dest().route}:${r.id}`}
                                    onClick={e => props.onRepair(dest(), r, e.currentTarget)}
                                  >
                                    Resolve conflict…
                                  </button>
                                </Show>
                              </div>
                            </div>
                            <Show when={r.resolvedPath && r.path !== r.resolvedPath}>
                              <span class={styles.metadata}>
                                {'Resolves to '}
                                <code class={styles.monoPath}>{r.resolvedPath}</code>
                              </span>
                            </Show>
                            <Show when={r.owner}>
                              <span class={styles.metadata}>{`Owner · ${r.owner}`}</span>
                            </Show>
                            <Show when={r.state === SetupState.SHADOWED || r.state === SetupState.UNAVAILABLE || !!r.reason}>
                              <Alert variant="warning">
                                {r.reason || (r.pathWinner
                                  ? `Shadowed by ${r.pathWinner} on PATH.`
                                  : 'Check your PATH ordering.')}
                              </Alert>
                            </Show>
                          </div>
                        )
                      }}
                    </For>
                  </div>
                </Show>
              )
            }}
          </Show>
        </section>

        {/* Shell completion */}
        <section class={styles.section} aria-label="Shell completion">
          <div class={styles.rowBetween}>
            <div class={styles.sectionTitleGroup}>
              <Icon icon={ChevronRight} size="sm" aria-hidden="true" />
              <h3 class={styles.sectionTitle}>Shell completion</h3>
            </div>
            <StatusBadge meta={completionsBadge()} />
          </div>
          <p class={styles.sectionHelp}>Tab completion for leapmux and lmx in detected shells.</p>
          <For each={toolReasons(SetupTool.COMPLETION)}>
            {reason => <Alert variant="warning">{reason}</Alert>}
          </For>

          <ShellCompletionList
            destinations={readyDestinations()}
            hosts={inventories()}
            rows={rows()}
            overrides={overrideValues()}
            busy={props.busy}
            defaultOpenDetails={props.openTool === SetupTool.COMPLETION}
            onToggle={toggleDirect}
            onToolAction={props.onToolAction}
            onVerify={props.onVerify}
            onRepair={props.onRepair}
          />
        </section>

        {/* Agent Skills */}
        <section class={styles.section} aria-label="Agent Skills">
          <div class={styles.rowBetween}>
            <div class={styles.sectionTitleGroup}>
              <Icon icon={Blocks} size="sm" aria-hidden="true" />
              <h3 class={styles.sectionTitle}>Agent Skills</h3>
            </div>
            <StatusBadge meta={skillsBadge()} />
          </div>
          <p class={styles.sectionHelp}>
            Install bundled LeapMux skills for coding agents. Unchecking a skill or directory keeps installed copies on disk; use Uninstall skills… below to remove them.
          </p>
          <For each={toolReasons(SetupTool.SKILLS)}>
            {reason => <Alert variant="warning">{reason}</Alert>}
          </For>

          <SkillTargetGrid
            hosts={inventories()}
            ids={skillTargetIds()}
            busy={props.busy}
            onToggle={toggleDirect}
            onSelectAll={() => selectAllInGroup(skillTargetIds())}
            showSelectAll={skillTargetIds().filter(id => (rows().get(id)?.eligible.length ?? 0) > 0).length > 1}
            getRow={(id) => {
              const row = rows().get(id)!
              const selectedCount = row.eligible.filter(({ host, field }) => effectiveDirect(host, field, overrideValues())).length
              const mixed = selectedCount > 0 && selectedCount < row.eligible.length
              return {
                label: row.field.label,
                path: sharedResolvedPath(row.entries, inventories().length > 1),
                checked: row.eligible.length > 0 && selectedCount === row.eligible.length,
                mixed,
                selectedCount,
                eligibleCount: row.eligible.length,
                disabled: !row.eligible.length,
                changed: Object.hasOwn(overrideValues(), id),
                reasons: [...row.reasons],
                warnings: formatApplicableWarnings(row.entries, inventories().length > 1),
              }
            }}
          />

          <SkillList
            hosts={inventories()}
            ids={inventorySkillIds()}
            busy={props.busy}
            onToggle={toggleDirect}
            onSelectAll={() => selectAllInGroup(inventorySkillIds())}
            showSelectAll={inventorySkillIds().filter(id => (rows().get(id)?.eligible.length ?? 0) > 0).length > 1}
            getRow={(id) => {
              const row = rows().get(id)
              const skillName = row
                ? row.field.label
                : skillNameFromId(id)
              const eligible = row?.eligible ?? []
              const selectedCount = eligible.filter(({ host, field }) => effectiveDirect(host, field, overrideValues())).length
              const mixed = selectedCount > 0 && selectedCount < eligible.length
              const skillRes = allSkillResources().filter(r => r.key?.option.case === 'skillName' && r.key.option.value === skillName)
              return {
                label: skillName,
                description: row?.field.option.description,
                checked: eligible.length > 0 && selectedCount === eligible.length,
                mixed,
                selectedCount,
                eligibleCount: eligible.length,
                disabled: !eligible.length,
                changed: Object.hasOwn(overrideValues(), id),
                badge: aggregateSkillBadge(skillRes),
                reasons: row
                  ? [...row.reasons]
                  : [],
                warnings: row
                  ? formatApplicableWarnings(row.entries, inventories().length > 1)
                  : [],
              }
            }}
            renderTrailing={(id) => {
              const skillName = skillNameFromId(id)
              const singleSkillRes = () => singleSkillResourcesByName().get(skillName) ?? []
              const firstConflict = () => singleSkillRes().find(mayRepair)
              const isExpanded = () => !!expandedSkills()[id]
              return (
                <>
                  <Show when={!isExpanded() && singleDest() && firstConflict()}>
                    <button
                      type="button"
                      class="outline"
                      disabled={props.busy}
                      data-setup-entry={`repair:${singleDest()!.route}:${firstConflict()!.id}`}
                      onClick={e => props.onRepair(singleDest()!, firstConflict()!, e.currentTarget)}
                    >
                      Resolve conflict…
                    </button>
                  </Show>
                  <Show when={singleDest() && singleSkillRes().length > 0}>
                    <CollapsibleToggle
                      expanded={isExpanded()}
                      onToggle={() => setExpandedSkills(prev => ({ ...prev, [id]: !prev[id] }))}
                      moreLabel="Details"
                      lessLabel="Hide details"
                    />
                  </Show>
                </>
              )
            }}
            renderDetails={(id) => {
              const skillName = skillNameFromId(id)
              const singleSkillRes = () => singleSkillResourcesByName().get(skillName) ?? []
              const isExpanded = () => !!expandedSkills()[id]
              return (
                <Show when={singleDest() && isExpanded() && singleSkillRes().length > 0}>
                  <div class={styles.detailsPanel}>
                    <For each={singleSkillRes()}>
                      {(r) => {
                        const target = r.qualifiers.find(q => q.option.case === 'skillTarget')?.option.value
                        const targetLabel = typeof target === 'string'
                          ? skillTargetMeta(target).label
                          : 'Unknown directory'
                        return (
                          <SetupResourceRow
                            label={targetLabel}
                            resource={r}
                            destination={singleDest()!}
                            busy={props.busy}
                            onRepair={props.onRepair}
                          />
                        )
                      }}
                    </For>
                  </div>
                </Show>
              )
            }}
          />

          <Show when={startupUpdatesRow()}>
            {(row) => {
              const eligible = () => row().eligible
              const selectedCount = () => eligible().filter(({ host, field }) => effectiveDirect(host, field, overrideValues())).length
              const mixed = () => selectedCount() > 0 && selectedCount() < eligible().length
              const checked = () => eligible().length > 0 && selectedCount() === eligible().length
              return (
                <>
                  <Show
                    when={inventories().length === 1}
                    fallback={(
                      <div class={styles.switchRow}>
                        <OptionChoice
                          label="Keep skills updated when Worker starts"
                          description="Refreshes managed copies of selected skills on startup."
                          checked={checked()}
                          mixed={mixed()}
                          selectedCount={selectedCount()}
                          eligibleCount={eligible().length}
                          hostsCount={inventories().length}
                          disabled={props.busy || eligible().length === 0}
                          busy={props.busy}
                          changed={Object.hasOwn(overrideValues(), 'startupUpdates:')}
                          onToggle={value => toggleDirect(['startupUpdates:'], value)}
                        />
                      </div>
                    )}
                  >
                    <label class={styles.switchRow}>
                      <span class={styles.stackedMeta}>
                        <strong>Keep skills updated when Worker starts</strong>
                        <span class={styles.metadata}>Refreshes managed copies of selected skills on startup.</span>
                      </span>
                      <input
                        type="checkbox"
                        role="switch"
                        data-setup-entry="startup-updates"
                        checked={checked()}
                        disabled={props.busy || eligible().length === 0}
                        onChange={e => toggleDirect(['startupUpdates:'], e.currentTarget.checked)}
                      />
                    </label>
                  </Show>
                  <For each={[
                    ...new Set([
                      ...row().reasons,
                      ...formatApplicableWarnings(row().entries, inventories().length > 1),
                    ]),
                  ]}
                  >
                    {reason => <Alert variant="warning">{reason}</Alert>}
                  </For>
                </>
              )
            }}
          </Show>
        </section>

        {/* Maintenance & preferences */}
        <Show when={desktopSingle() || canUninstallCompletions() || canUninstallSkills() || inventories().length > 1}>
          <section class={styles.section} aria-label="Maintenance and preferences">
            <div class={styles.rowBetween}>
              <h3 class={styles.sectionTitle}>Maintenance &amp; preferences</h3>
            </div>

            <Show when={desktopSingle()}>
              {dest => (
                <label class={styles.switchRow}>
                  <span class={styles.stackedMeta}>
                    <span class={styles.inlineCheckRow}>
                      <strong>Workspace setup invitation</strong>
                      <Show when={props.suggestionsBusy}><Spinner size="xs" /></Show>
                    </span>
                    <span class={styles.metadata}>
                      Show the setup strip once the next time you open a workspace while tools need attention.
                    </span>
                  </span>
                  <input
                    type="checkbox"
                    role="switch"
                    data-setup-entry="suggestions"
                    checked={dest().inventory.suggestions === SetupSuggestion.AVAILABLE}
                    disabled={props.busy || props.suggestionsBusy}
                    onChange={e => props.onToggleSuggestions(
                      dest(),
                      e.currentTarget.checked ? SetupSuggestion.AVAILABLE : SetupSuggestion.MUTED,
                      e.currentTarget,
                    )}
                  />
                </label>
              )}
            </Show>

            <Show when={canUninstallCompletions() || canUninstallSkills()}>
              <div class={styles.switchRow}>
                <span class={styles.stackedMeta}>
                  <strong>Uninstall installed items</strong>
                  <span class={styles.metadata}>Remove managed completion files or bundled skills.</span>
                </span>
                <div class={styles.actions}>
                  <Show when={canUninstallCompletions()}>
                    <button
                      type="button"
                      class="outline"
                      disabled={props.busy}
                      data-setup-entry={`uninstall-${SetupTool.COMPLETION}`}
                      onClick={e => props.onUninstall(SetupTool.COMPLETION, SetupMode.UNINSTALL_COMPLETION, e.currentTarget)}
                    >
                      Uninstall completions…
                    </button>
                  </Show>
                  <Show when={canUninstallSkills()}>
                    <button
                      type="button"
                      class="outline"
                      disabled={props.busy}
                      data-setup-entry={`uninstall-${SetupTool.SKILLS}`}
                      onClick={e => props.onUninstall(SetupTool.SKILLS, SetupMode.UNINSTALL_SKILLS, e.currentTarget)}
                    >
                      Uninstall skills…
                    </button>
                  </Show>
                </div>
              </div>
            </Show>

            <Show when={inventories().length > 1}>
              <CompareSettingsDisclosure hosts={inventories()} />
            </Show>
          </section>
        </Show>

        <Show when={!isTauriApp()}>
          <p class={styles.metadata}>
            {'For the computer running this browser, run '}
            <code>leapmux setup</code>
            {' in a terminal.'}
          </p>
        </Show>

        <Show when={pendingCount() > 0 || props.hasScopedDecisions}>
          <div class={styles.stickyBar} role="region" aria-label="Pending changes">
            <strong>
              {pendingCount() > 0
                ? pluralize(pendingCount(), 'pending change')
                : 'Scoped changes ready'}
            </strong>
            <div class={styles.actions}>
              <button
                type="button"
                class="outline"
                disabled={props.busy}
                onClick={() => props.onDiscard()}
              >
                Discard
              </button>
              <button
                type="button"
                data-setup-entry="review-changes"
                disabled={props.busy || !inventories().length}
                onClick={e => props.onReviewDirect(e.currentTarget)}
              >
                Review &amp; Apply…
              </button>
            </div>
          </div>
        </Show>
      </Show>
    </>
  )
}
