import type { JSX } from 'solid-js'
import type { StatusMeta } from './setupPresentation'
import type { DirectField, Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { InspectSetupResponse, SetupResource, SetupShell, SetupShellInstallation } from '~/generated/proto/leapmux/v1/setup_pb'
import Undo2 from 'lucide-solid/icons/undo-2'
import { createEffect, createMemo, createSignal, createUniqueId, For, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { CollapsibleToggle } from '~/components/common/CollapsibleToggle'
import { Icon } from '~/components/common/Icon'
import { SetupMode, SetupShell as SetupShellEnum, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { formatProfileConfirmation, shellResourcesFor, stateMeta, summarizeShellCompletion } from './setupPresentation'
import { formatApplicableWarnings, OptionWarnings, SetupResourceRow, sharedResolvedPath, StatusBadge } from './SetupPrimitives'
import { effectiveChoice, effectiveDirect, fieldsFor, initialChoice, setOverride, sharedFields, shellLabels } from './sharedChoices'

export function OptionChoice(props: {
  label: string
  subtitle?: string | undefined
  description?: string | undefined
  checked: boolean
  mixed?: boolean | undefined
  selectedCount: number
  eligibleCount: number
  hostsCount: number
  disabled: boolean
  busy?: boolean | undefined
  changed: boolean
  card?: boolean | undefined
  badge?: StatusMeta | undefined
  extraBadges?: JSX.Element | undefined
  trailing?: JSX.Element | undefined
  onToggle: (value?: boolean) => void
  inputRef?: ((input: HTMLInputElement) => void) | undefined
  focusFallback?: (() => HTMLInputElement | undefined) | undefined
}) {
  const descriptionId = createUniqueId()
  let input!: HTMLInputElement
  createEffect(() => {
    input.indeterminate = !!props.mixed
  })

  const checkbox = (
    <input
      ref={(element) => {
        input = element
        props.inputRef?.(element)
      }}
      type="checkbox"
      checked={props.checked && !props.mixed}
      disabled={props.disabled}
      aria-describedby={props.description ? descriptionId : undefined}
      onChange={event => props.onToggle(event.currentTarget.checked)}
    />
  )

  const mixedBadge = (
    <Show when={props.mixed && (props.hostsCount > 1 || props.eligibleCount > 1)}>
      <span class="badge outline">{`Mixed · ${props.selectedCount} of ${props.eligibleCount}`}</span>
    </Show>
  )

  const undoButton = (
    <Show when={props.changed}>
      <button
        type="button"
        class="ghost"
        disabled={!!props.busy}
        aria-label={`Undo ${props.label}`}
        onClick={() => {
          props.onToggle(undefined)
          if (input.disabled)
            props.focusFallback?.()?.focus()
          else
            input.focus()
        }}
      >
        <Icon icon={Undo2} size="xs" aria-hidden="true" />
        {' '}
        Undo
      </button>
    </Show>
  )

  return (
    <Show
      when={props.card}
      fallback={(
        <div class={styles.rowBetween}>
          <div class={styles.inlineCheckRow} style={{ flex: 1 }}>
            <label class={styles.choice}>
              {checkbox}
              <span>{props.label}</span>
              {mixedBadge}
              <Show when={props.badge}>{badge => <StatusBadge meta={badge()} />}</Show>
              {props.extraBadges}
            </label>
            <Show when={props.subtitle}><code class={styles.monoPath}>{props.subtitle}</code></Show>
          </div>
          <div class={styles.actions}>
            {undoButton}
            {props.trailing}
          </div>
          <Show when={props.description}>
            <p id={descriptionId} class={styles.metadata} style={{ 'flex-basis': '100%' }}>{props.description}</p>
          </Show>
        </div>
      )}
    >
      <div class={props.checked && !props.mixed
        ? `${styles.choiceCard} ${styles.choiceCardActive}`
        : styles.choiceCard}
      >
        <label class={styles.choice} style={{ flex: 1 }}>
          {checkbox}
          <span class={styles.stackedMeta}>
            <span class={styles.inlineCheckRow}>
              <strong>{props.label}</strong>
              {mixedBadge}
              <Show when={props.badge}>{badge => <StatusBadge meta={badge()} />}</Show>
              {props.extraBadges}
            </span>
            <Show when={props.subtitle}><code class={styles.monoPath}>{props.subtitle}</code></Show>
            <Show when={props.description}><span id={descriptionId} class={styles.metadata}>{props.description}</span></Show>
          </span>
        </label>
        {undoButton}
        {props.trailing}
      </div>
    </Show>
  )
}

export function CompareSettingsDisclosure(props: { hosts: InspectSetupResponse[] }) {
  const [open, setOpen] = createSignal(false)
  return (
    <details
      open={open()}
      onToggle={(e) => { setOpen(e.currentTarget.open) }}
    >
      <summary class={styles.summaryTrigger}>Compare current settings</summary>
      <Show when={open()}>
        <div class={styles.detailsPanel}>
          <For each={props.hosts}>
            {(host) => {
              const diagnostics = createMemo(() => host.resources.filter(r =>
                (r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
                || !!r.reason
                || !!r.owner
                || !!r.resolvedPath
                || !!r.pathWinner))
              return (
                <section class={styles.fileRow}>
                  <strong>{`${host.account}@${host.hostname}`}</strong>
                  <ul>
                    <For each={fieldsFor(host)}>
                      {field => (
                        <li>
                          {field.shell === undefined
                            ? field.label
                            : `${shellLabels[field.shell]} · ${field.label}`}
                          {' · '}
                          {field.problem
                            ? 'Needs review'
                            : field.option.applicable
                              ? initialChoice(field.option)
                                ? 'Selected'
                                : 'Off'
                              : 'Unavailable'}
                          <Show when={field.option.resolvedPaths.length}>
                            {' '}
                            {field.option.resolvedPaths.join(', ')}
                          </Show>
                        </li>
                      )}
                    </For>
                  </ul>
                  <Show when={diagnostics().length > 0}>
                    <ul>
                      <For each={diagnostics()}>
                        {r => (
                          <li class={styles.metadata}>
                            {`${r.name || r.id} · ${stateMeta(r.state).label}`}
                            <Show when={r.path}>{` · ${r.path}`}</Show>
                            <Show when={r.resolvedPath && r.path !== r.resolvedPath}>{` → ${r.resolvedPath}`}</Show>
                            <Show when={r.owner}>{` · Owner: ${r.owner}`}</Show>
                            <Show when={r.pathWinner}>{` · Shadowed by ${r.pathWinner}`}</Show>
                            <Show when={r.reason}>{` · ${r.reason}`}</Show>
                          </li>
                        )}
                      </For>
                    </ul>
                  </Show>
                </section>
              )
            }}
          </For>
        </div>
      </Show>
    </details>
  )
}

interface ShellProfileRowState {
  label: string
  checked: boolean
  mixed: boolean
  selectedCount: number
  eligibleCount: number
  disabled: boolean
  changed: boolean
  reasons: string[]
  warnings: string[]
}

interface ShellFamilyCallbacks {
  hasCompletionRow: (shell: SetupShell) => boolean
  getCompletionRow: (shell: SetupShell) => ShellProfileRowState | undefined
  getProfileIds: (shell: SetupShell) => string[]
  profileHasReasons: (shell: SetupShell) => boolean
  getAggregate: (shell: SetupShell) => {
    checked: boolean
    mixed: boolean
    selectedCount: number
    eligibleCount: number
    disabled: boolean
    changed: boolean
  }
  getProfileRow: (id: string) => ShellProfileRowState
  onToggleCompletion: (shell: SetupShell, value?: boolean) => void
  onToggleAggregate: (shell: SetupShell, value?: boolean) => void
  onToggleProfile: (id: string, value?: boolean) => void
}

function CompletionFamilyChecklist(props: {
  hostsCount: number
  headingLabel: string
  emptyLabel?: string | undefined
  shells: SetupShell[]
  callbacks: ShellFamilyCallbacks
  showSelectAll: boolean
  onSelectAll: () => void
  busy: boolean
  renderShellBadge?: ((shell: SetupShell) => StatusMeta | undefined) | undefined
  renderShellExtraBadges?: ((shell: SetupShell) => JSX.Element | undefined) | undefined
  renderShellTrailing?: ((shell: SetupShell) => JSX.Element | undefined) | undefined
  renderProfileTrailing?: ((shell: SetupShell, profileId: string) => JSX.Element | undefined) | undefined
  renderShellAfter?: ((shell: SetupShell) => JSX.Element | undefined) | undefined
}) {
  return (
    <>
      <Show when={props.showSelectAll}>
        <div class={styles.subHeader}>
          <span class={styles.overlineLabel}>{props.headingLabel}</span>
          <button
            type="button"
            class={`ghost ${styles.quietLinkButton}`}
            disabled={props.busy}
            onClick={() => props.onSelectAll()}
          >
            Select all
          </button>
        </div>
      </Show>
      <Show
        when={props.shells.length > 0}
        fallback={props.emptyLabel
          ? <p class={styles.metadata}>{props.emptyLabel}</p>
          : undefined}
      >
        <div class={styles.listCard}>
          <For each={props.shells}>
            {(shell) => {
              let shellInput: HTMLInputElement | undefined
              const focusShell = () => (shellInput?.isConnected && !shellInput.disabled
                ? shellInput
                : undefined)
              const completionInfo = createMemo(() => props.callbacks.getCompletionRow(shell))
              const profileIds = createMemo(() => props.callbacks.getProfileIds(shell))
              const aggregateInfo = createMemo(() => props.callbacks.getAggregate(shell))

              return (
                <div class={styles.listRow} role="group" aria-label={shellLabels[shell]}>
                  <Show when={props.callbacks.hasCompletionRow(shell)}>
                    <Show when={completionInfo()}>
                      {info => (
                        <div>
                          <OptionChoice
                            label={info().label}
                            checked={info().checked}
                            mixed={info().mixed}
                            selectedCount={info().selectedCount}
                            eligibleCount={info().eligibleCount}
                            hostsCount={props.hostsCount}
                            disabled={props.busy || info().disabled}
                            busy={props.busy}
                            changed={info().changed}
                            badge={props.renderShellBadge?.(shell)}
                            extraBadges={props.renderShellExtraBadges?.(shell)}
                            inputRef={(el) => { shellInput = el }}
                            onToggle={value => props.callbacks.onToggleCompletion(shell, value)}
                            trailing={props.renderShellTrailing?.(shell)}
                          />
                          <OptionWarnings reasons={info().reasons} warnings={info().warnings} />
                        </div>
                      )}
                    </Show>
                  </Show>

                  <Show when={profileIds().length > 0}>
                    <div class={styles.profileList}>
                      <OptionChoice
                        label={`Update ${shellLabels[shell]} startup file`}
                        checked={aggregateInfo().checked}
                        mixed={aggregateInfo().mixed}
                        selectedCount={aggregateInfo().selectedCount}
                        eligibleCount={aggregateInfo().eligibleCount}
                        hostsCount={props.hostsCount}
                        disabled={props.busy || aggregateInfo().disabled}
                        busy={props.busy}
                        changed={aggregateInfo().changed}
                        focusFallback={focusShell}
                        onToggle={value => props.callbacks.onToggleAggregate(shell, value)}
                      />
                      <details class={styles.technicalDetails}>
                        <summary class={styles.summaryTrigger}>
                          {`${shellLabels[shell]} startup profiles`}
                          <Show when={props.callbacks.profileHasReasons(shell)}>
                            <span class={styles.metadata}>{' · Needs review'}</span>
                          </Show>
                        </summary>
                        <div class={styles.detailsPanel}>
                          <For each={profileIds()}>
                            {(id) => {
                              const info = createMemo(() => props.callbacks.getProfileRow(id))
                              return (
                                <div>
                                  <OptionChoice
                                    label={info().label}
                                    checked={info().checked}
                                    mixed={info().mixed}
                                    selectedCount={info().selectedCount}
                                    eligibleCount={info().eligibleCount}
                                    hostsCount={props.hostsCount}
                                    disabled={props.busy || info().disabled}
                                    busy={props.busy}
                                    changed={info().changed}
                                    focusFallback={focusShell}
                                    onToggle={value => props.callbacks.onToggleProfile(id, value)}
                                    trailing={props.renderProfileTrailing?.(shell, id)}
                                  />
                                  <OptionWarnings reasons={info().reasons} warnings={info().warnings} />
                                </div>
                              )
                            }}
                          </For>
                        </div>
                      </details>
                    </div>
                  </Show>

                  {props.renderShellAfter?.(shell)}
                </div>
              )
            }}
          </For>
        </div>
      </Show>
    </>
  )
}

export interface DirectShellProps {
  destinations: SetupDestination[]
  hosts: InspectSetupResponse[]
  rows: Map<string, DirectField>
  overrides: Overrides
  busy: boolean
  defaultOpenDetails?: boolean
  onToggle: (ids: string[], value?: boolean) => void
  onToolAction: (d: SetupDestination, tool: SetupTool, trigger: HTMLButtonElement, overrides?: Overrides) => void
  onVerify: (d: SetupDestination, resource: SetupResource) => void
  onRepair: (d: SetupDestination, resource: SetupResource, trigger: HTMLButtonElement) => void
}

export function ShellCompletionList(props: DirectShellProps) {
  const singleDest = createMemo(() => (props.destinations.length === 1
    ? props.destinations[0]
    : undefined))
  const completionIds = createMemo(() => [
    ...props.rows.keys(),
  ].filter(id => props.rows.get(id)?.field.group === SetupTool.COMPLETION))

  const families = createMemo(() => [
    ...new Set([
      ...completionIds().flatMap((id) => {
        const field = props.rows.get(id)!.field
        const key = field.option.key?.option
        const shell = key?.case === 'completion'
          ? key.value
          : field.shell
        return shell === undefined
          ? []
          : [shell]
      }),
      ...props.hosts.flatMap(h => h.installedShells
        .filter(s => !s.profileResolved && s.shell !== SetupShellEnum.FISH)
        .map(s => s.shell)),
    ]),
  ].sort((left, right) => left - right))

  const toggleableShells = createMemo(() => families()
    .map(shell => `completion:${shell}`)
    .filter(id => (props.rows.get(id)?.eligible.length ?? 0) > 0))

  function toggleAllShells() {
    const ids = toggleableShells()
    const shouldEnable = ids.some(id => props.rows.get(id)!.eligible.some(({ host, field }) => !effectiveDirect(host, field, props.overrides)))
    props.onToggle(ids, shouldEnable)
  }

  const [expandedByShell, setExpandedByShell] = createSignal<Partial<Record<SetupShell, boolean>>>({})
  createEffect(() => {
    if (props.defaultOpenDetails) {
      const next: Partial<Record<SetupShell, boolean>> = {}
      for (const sh of families())
        next[sh] = true
      setExpandedByShell(next)
    }
  })

  const singleResourcesByShell = createMemo(() => {
    const d = singleDest()
    const map = new Map<SetupShell, SetupResource[]>()
    if (!d?.inventory)
      return map
    for (const sh of families())
      map.set(sh, shellResourcesFor(d.inventory, sh))
    return map
  })

  const verifiableByShell = createMemo(() => {
    const d = singleDest()
    const map = new Map<SetupShell, { shell: SetupShellInstallation, resource: SetupResource }[]>()
    if (!d?.inventory)
      return map
    const byId = new Map(d.inventory.resources.map(r => [r.id, r]))
    for (const sh of families()) {
      map.set(sh, d.inventory.installedShells
        .filter(s => s.shell === sh && byId.has(s.profileId))
        .map(s => ({
          shell: s,
          resource: byId.get(s.profileId)!,
        })))
    }
    return map
  })

  const profileIdsFor = (shell: SetupShell) => completionIds().filter(id => props.rows.get(id)?.field.shell === shell)

  const callbacks: ShellFamilyCallbacks = {
    hasCompletionRow: shell => props.rows.has(`completion:${shell}`),
    getCompletionRow: (shell) => {
      const completionId = `completion:${shell}`
      const row = props.rows.get(completionId)
      if (!row)
        return undefined
      const activeEntries = row.activeEntries
      const selectedCount = activeEntries.filter(({ host, field }) => effectiveDirect(host, field, props.overrides)).length
      const mixed = selectedCount > 0 && selectedCount < activeEntries.length
      return {
        label: row.field.label,
        checked: activeEntries.length > 0 && selectedCount === activeEntries.length,
        mixed,
        selectedCount,
        eligibleCount: activeEntries.length,
        disabled: row.eligible.length === 0,
        changed: Object.hasOwn(props.overrides, completionId),
        reasons: [...row.reasons],
        warnings: formatApplicableWarnings(row.entries, props.hosts.length > 1),
      }
    },
    getProfileIds: profileIdsFor,
    profileHasReasons: shell => profileIdsFor(shell).some(id => (props.rows.get(id)?.reasons.size ?? 0) > 0),
    getAggregate: (shell) => {
      const profileIds = profileIdsFor(shell)
      const eligible = profileIds.flatMap(id => props.rows.get(id)?.eligible ?? [])
      const selectedCount = eligible.filter(({ host, field }) => effectiveDirect(host, field, props.overrides)).length
      const mixed = selectedCount > 0 && selectedCount < eligible.length
      return {
        checked: eligible.length > 0 && selectedCount === eligible.length,
        mixed,
        selectedCount,
        eligibleCount: eligible.length,
        disabled: eligible.length === 0,
        changed: profileIds.some(id => Object.hasOwn(props.overrides, id)),
      }
    },
    getProfileRow: (id) => {
      const row = props.rows.get(id)!
      const eligible = row.eligible
      const selectedCount = eligible.filter(({ host, field }) => effectiveDirect(host, field, props.overrides)).length
      const mixed = selectedCount > 0 && selectedCount < eligible.length
      return {
        label: row.field.label,
        checked: eligible.length > 0 && selectedCount === eligible.length,
        mixed,
        selectedCount,
        eligibleCount: eligible.length,
        disabled: eligible.length === 0,
        changed: Object.hasOwn(props.overrides, id),
        reasons: [...row.reasons],
        warnings: formatApplicableWarnings(row.entries, props.hosts.length > 1),
      }
    },
    onToggleCompletion: (shell, value) => props.onToggle([`completion:${shell}`], value),
    onToggleAggregate: (shell, value) => props.onToggle(
      profileIdsFor(shell).filter(id => value === undefined || (props.rows.get(id)?.eligible.length ?? 0) > 0),
      value,
    ),
    onToggleProfile: (id, value) => props.onToggle([id], value),
  }

  return (
    <CompletionFamilyChecklist
      hostsCount={props.hosts.length}
      headingLabel="Detected shells"
      emptyLabel="No supported shells detected."
      shells={families()}
      callbacks={callbacks}
      showSelectAll={toggleableShells().length > 1}
      onSelectAll={toggleAllShells}
      busy={props.busy}
      renderShellBadge={shell => summarizeShellCompletion(props.hosts, shell)}
      renderShellExtraBadges={shell => (props.hosts.some(h => h.installedShells.some(s => s.shell === shell && s.isDefault))
        ? <span class="badge outline">Default</span>
        : undefined)}
      renderShellTrailing={(shell) => {
        const completionId = `completion:${shell}`
        const singleRes = () => singleResourcesByShell().get(shell) ?? []
        const verifiable = () => verifiableByShell().get(shell) ?? []
        const singleNeedsUpdateOrRepair = createMemo(() => {
          const d = singleDest()
          if (!d?.inventory || (props.rows.get(completionId)?.eligible.length ?? 0) > 0)
            return undefined
          const res = singleRes()
          if (res.some(r => r.state === SetupState.OWNED_BROKEN))
            return 'Repair'
          if (res.some(r => r.state === SetupState.OUTDATED))
            return 'Update'
          return undefined
        })
        const isExpanded = () => !!expandedByShell()[shell]
        return (
          <>
            <Show when={singleNeedsUpdateOrRepair()}>
              {actionLabel => (
                <button
                  type="button"
                  class="outline"
                  disabled={props.busy}
                  data-setup-entry={`configure-${SetupTool.COMPLETION}-${shell}`}
                  onClick={e => props.onToolAction(singleDest()!, SetupTool.COMPLETION, e.currentTarget, { [completionId]: true })}
                >
                  {actionLabel()}
                </button>
              )}
            </Show>
            <Show when={verifiable().length === 1}>
              <button
                type="button"
                class="outline"
                disabled={props.busy}
                onClick={() => props.onVerify(singleDest()!, verifiable()[0]!.resource)}
              >
                Verify
              </button>
            </Show>
            <Show when={singleRes().length > 0}>
              <CollapsibleToggle
                expanded={isExpanded()}
                onToggle={() => setExpandedByShell(prev => ({ ...prev, [shell]: !prev[shell] }))}
                moreLabel="Details"
                lessLabel="Hide details"
              />
            </Show>
          </>
        )
      }}
      renderProfileTrailing={(shell, profileId) => {
        const verifiable = () => verifiableByShell().get(shell) ?? []
        const matchingVerifiable = createMemo(() => {
          if (verifiable().length <= 1)
            return undefined
          const key = props.rows.get(profileId)?.field.option.key?.option
          if (key?.case !== 'startupProfileId')
            return undefined
          return verifiable().find(v => v.shell.profileId === key.value)
        })
        return (
          <Show when={matchingVerifiable()}>
            {item => (
              <button
                type="button"
                class="outline"
                disabled={props.busy}
                onClick={() => props.onVerify(singleDest()!, item().resource)}
              >
                Verify
              </button>
            )}
          </Show>
        )
      }}
      renderShellAfter={(shell) => {
        const unresolvedShells = createMemo(() => props.destinations.flatMap(d => (d.inventory?.installedShells ?? [])
          .filter(s => s.shell === shell && !s.profileResolved && s.shell !== SetupShellEnum.FISH)
          .map(s => ({ destination: d, shell: s }))))
        const verifiable = () => verifiableByShell().get(shell) ?? []
        const hasStartupProfiles = () => completionIds().some(id => props.rows.get(id)?.field.shell === shell)
        const standaloneVerifiable = createMemo(() => (verifiable().length > 1 && !hasStartupProfiles()
          ? verifiable()
          : []))
        const singleRes = () => singleResourcesByShell().get(shell) ?? []
        const isExpanded = () => !!expandedByShell()[shell]
        return (
          <>
            <Show when={standaloneVerifiable().length > 0 && singleDest()}>
              <div class={styles.profileList}>
                <For each={standaloneVerifiable()}>
                  {item => (
                    <div class={styles.rowBetween}>
                      <span class={styles.metadata}>
                        {[item.shell.edition, item.shell.profileScope, item.shell.executable].filter(Boolean).join(' · ') || item.resource.name}
                      </span>
                      <button
                        type="button"
                        class="outline"
                        disabled={props.busy}
                        onClick={() => props.onVerify(singleDest()!, item.resource)}
                      >
                        Verify
                      </button>
                    </div>
                  )}
                </For>
              </div>
            </Show>
            <For each={unresolvedShells()}>
              {({ destination, shell: unresolved }) => (
                <Alert
                  variant="warning"
                  label={props.destinations.length > 1
                    ? `${destination.label} · ${shellLabels[unresolved.shell]} startup file`
                    : `${shellLabels[unresolved.shell]} startup file`}
                >
                  <div class={styles.dialogBody}>
                    <span>{`Open the interactive shell on ${destination.label} to confirm its profile.`}</span>
                    <span class={styles.metadata}>
                      {[unresolved.edition, unresolved.profileScope].filter(Boolean).join(' · ')}
                    </span>
                    <Show when={unresolved.executable}>
                      <code class={styles.monoPath}>{unresolved.executable}</code>
                    </Show>
                    <CommandSnippet command={formatProfileConfirmation(unresolved)} />
                  </div>
                </Alert>
              )}
            </For>
            <Show when={isExpanded() && singleDest() && singleRes().length > 0}>
              <div class={styles.detailsPanel}>
                <For each={singleRes()}>
                  {r => (
                    <SetupResourceRow
                      label={r.name}
                      strongLabel
                      resource={r}
                      destination={singleDest()!}
                      busy={props.busy}
                      onRepair={props.onRepair}
                    />
                  )}
                </For>
              </div>
            </Show>
          </>
        )
      }}
    />
  )
}

export function SkillTargetGrid(props: {
  hosts: InspectSetupResponse[]
  ids: string[]
  getRow: (id: string) => {
    label: string
    path?: string | undefined
    checked: boolean
    mixed: boolean
    selectedCount: number
    eligibleCount: number
    disabled: boolean
    changed: boolean
    reasons: string[]
    warnings?: string[] | undefined
  }
  busy: boolean
  onToggle: (ids: string[], value?: boolean) => void
  onSelectAll: () => void
  showSelectAll: boolean
}) {
  return (
    <Show when={props.ids.length > 0}>
      <div class={styles.subHeader}>
        <span class={styles.overlineLabel}>Install to</span>
        <Show when={props.showSelectAll}>
          <button
            type="button"
            class={`ghost ${styles.quietLinkButton}`}
            disabled={props.busy}
            onClick={() => props.onSelectAll()}
          >
            Select all
          </button>
        </Show>
      </div>
      <div class={styles.choiceGrid}>
        <For each={props.ids}>
          {(id) => {
            const info = createMemo(() => props.getRow(id))
            return (
              <div>
                <OptionChoice
                  card
                  label={info().label}
                  subtitle={info().path}
                  checked={info().checked}
                  mixed={info().mixed}
                  selectedCount={info().selectedCount}
                  eligibleCount={info().eligibleCount}
                  hostsCount={props.hosts.length}
                  disabled={props.busy || info().disabled}
                  busy={props.busy}
                  changed={info().changed}
                  onToggle={value => props.onToggle([id], value)}
                />
                <OptionWarnings reasons={info().reasons} warnings={info().warnings} />
              </div>
            )
          }}
        </For>
      </div>
    </Show>
  )
}

export function SkillList(props: {
  hosts: InspectSetupResponse[]
  ids: string[]
  getRow: (id: string) => {
    label: string
    description?: string | undefined
    checked: boolean
    mixed: boolean
    selectedCount: number
    eligibleCount: number
    disabled: boolean
    changed: boolean
    badge?: StatusMeta | undefined
    reasons: string[]
    warnings?: string[] | undefined
  }
  renderTrailing?: ((id: string) => JSX.Element) | undefined
  renderDetails?: ((id: string) => JSX.Element) | undefined
  busy: boolean
  onToggle: (ids: string[], value?: boolean) => void
  onSelectAll: () => void
  showSelectAll: boolean
}) {
  return (
    <Show when={props.ids.length > 0}>
      <div class={styles.subHeader}>
        <span class={styles.overlineLabel}>Skills</span>
        <Show when={props.showSelectAll}>
          <button
            type="button"
            class={`ghost ${styles.quietLinkButton}`}
            disabled={props.busy}
            onClick={() => props.onSelectAll()}
          >
            Select all
          </button>
        </Show>
      </div>
      <div class={styles.listCard}>
        <For each={props.ids}>
          {(id) => {
            const info = createMemo(() => props.getRow(id))
            return (
              <div class={styles.listRow} role="region" aria-label={info().label}>
                <OptionChoice
                  label={info().label}
                  description={info().description}
                  checked={info().checked}
                  mixed={info().mixed}
                  selectedCount={info().selectedCount}
                  eligibleCount={info().eligibleCount}
                  hostsCount={props.hosts.length}
                  disabled={props.busy || info().disabled}
                  busy={props.busy}
                  changed={info().changed}
                  badge={info().badge}
                  trailing={props.renderTrailing?.(id)}
                  onToggle={value => props.onToggle([id], value)}
                />
                <OptionWarnings reasons={info().reasons} warnings={info().warnings} />
                {props.renderDetails?.(id)}
              </div>
            )
          }}
        </For>
      </div>
    </Show>
  )
}

/** Uninstall checklist rendered inside `SetupActionDialog` for `UNINSTALL_COMPLETION` / `UNINSTALL_SKILLS`. */
export function SetupChoices(props: {
  task?: Overrides | undefined
  mode: SetupMode
  hosts: InspectSetupResponse[]
  overrides: Overrides
  disabled?: boolean | undefined
  onChange: (next: Overrides) => void
}) {
  const effective = createMemo(() => ({
    ...props.task,
    ...props.overrides,
  }))
  const rows = createMemo(() => {
    const fields = sharedFields(props.hosts, effective())
    if (props.mode === SetupMode.UNINSTALL_SKILLS) {
      for (const [id, row] of fields) {
        if (row.field.option.key?.option.case === 'startupUpdates')
          fields.delete(id)
      }
    }
    return fields
  })

  function set(ids: string[], value?: boolean) {
    if (props.disabled)
      return
    let values = props.overrides
    for (const id of ids) {
      const row = rows().get(id)
      if (row)
        values = setOverride(values, id, value, row.eligible, props.task)
    }
    props.onChange(values)
  }

  function toggleGroup(ids: string[]) {
    const toggleable = ids.filter(id => (rows().get(id)?.eligible.length ?? 0) > 0)
    const shouldEnable = toggleable.some(id => rows().get(id)!.eligible.some(f => !effectiveChoice(f, effective())))
    set(toggleable, shouldEnable)
  }

  const group = () => (props.mode === SetupMode.UNINSTALL_SKILLS
    ? SetupTool.SKILLS
    : SetupTool.COMPLETION)
  const ids = createMemo(() => [
    ...rows(),
  ].filter(([, r]) => r.field.group === group()).map(([id]) => id))

  const completionFamilies = createMemo(() => [
    ...new Set(ids().flatMap((id) => {
      const field = rows().get(id)!.field
      const key = field.option.key?.option
      const shell = key?.case === 'completion'
        ? key.value
        : field.shell
      return shell === undefined
        ? []
        : [shell]
    })),
  ].sort((left, right) => left - right))

  const skillTargetIds = createMemo(() => ids().filter(id => rows().get(id)?.field.option.key?.option.case === 'skillTarget'))
  const skillNameIds = createMemo(() => ids().filter(id => rows().get(id)?.field.option.key?.option.case === 'skillName'))

  const makeRowState = (id: string) => {
    const row = rows().get(id)!
    const selectedCount = row.eligible.filter(f => effectiveChoice(f, effective())).length
    const mixed = selectedCount > 0 && selectedCount < row.eligible.length
    return {
      label: row.field.label,
      path: sharedResolvedPath(row.entries, props.hosts.length > 1),
      description: row.field.option.description,
      checked: row.eligible.length > 0 && selectedCount === row.eligible.length,
      mixed,
      selectedCount,
      eligibleCount: row.eligible.length,
      disabled: !row.eligible.length,
      changed: Object.hasOwn(props.overrides, id),
      reasons: [...row.reasons],
      warnings: formatApplicableWarnings(row.entries, props.hosts.length > 1),
    }
  }

  const uninstallProfileIdsFor = (shell: SetupShell) => ids().filter(id => rows().get(id)?.field.shell === shell)

  const uninstallCompletionCallbacks: ShellFamilyCallbacks = {
    hasCompletionRow: shell => rows().has(`completion:${shell}`),
    getCompletionRow: (shell) => {
      const completionId = `completion:${shell}`
      return rows().has(completionId)
        ? makeRowState(completionId)
        : undefined
    },
    getProfileIds: uninstallProfileIdsFor,
    profileHasReasons: shell => uninstallProfileIdsFor(shell).some(id => (rows().get(id)?.reasons.size ?? 0) > 0),
    getAggregate: (shell) => {
      const profileIds = uninstallProfileIdsFor(shell)
      const eligible = profileIds.flatMap(id => rows().get(id)?.eligible ?? [])
      const selectedCount = eligible.filter(f => effectiveChoice(f, effective())).length
      const mixed = selectedCount > 0 && selectedCount < eligible.length
      return {
        checked: eligible.length > 0 && selectedCount === eligible.length,
        mixed,
        selectedCount,
        eligibleCount: eligible.length,
        disabled: eligible.length === 0,
        changed: profileIds.some(id => Object.hasOwn(props.overrides, id)),
      }
    },
    getProfileRow: id => makeRowState(id),
    onToggleCompletion: (shell, value) => set([`completion:${shell}`], value),
    onToggleAggregate: (shell, value) => set(uninstallProfileIdsFor(shell).filter(id => value === undefined || (rows().get(id)?.eligible.length ?? 0) > 0), value),
    onToggleProfile: (id, value) => set([id], value),
  }

  return (
    <div class={styles.dialogBody}>
      <p class={styles.sectionHelp}>
        {props.mode === SetupMode.UNINSTALL_SKILLS
          ? 'Select the installed skills and directories to remove.'
          : 'Select the installed shell completions and startup entries to remove.'}
      </p>

      <Show when={props.mode === SetupMode.UNINSTALL_COMPLETION}>
        <CompletionFamilyChecklist
          hostsCount={props.hosts.length}
          headingLabel="Shells"
          shells={completionFamilies()}
          callbacks={uninstallCompletionCallbacks}
          showSelectAll={completionFamilies().map(s => `completion:${s}`).filter(id => (rows().get(id)?.eligible.length ?? 0) > 0).length > 1}
          onSelectAll={() => toggleGroup(completionFamilies().map(s => `completion:${s}`))}
          busy={!!props.disabled}
        />
      </Show>

      <Show when={props.mode === SetupMode.UNINSTALL_SKILLS}>
        <SkillTargetGrid
          hosts={props.hosts}
          ids={skillTargetIds()}
          getRow={makeRowState}
          busy={!!props.disabled}
          onToggle={set}
          onSelectAll={() => toggleGroup(skillTargetIds())}
          showSelectAll={skillTargetIds().filter(id => (rows().get(id)?.eligible.length ?? 0) > 0).length > 1}
        />
        <SkillList
          hosts={props.hosts}
          ids={skillNameIds()}
          getRow={makeRowState}
          busy={!!props.disabled}
          onToggle={set}
          onSelectAll={() => toggleGroup(skillNameIds())}
          showSelectAll={skillNameIds().filter(id => (rows().get(id)?.eligible.length ?? 0) > 0).length > 1}
        />
      </Show>

      <Show when={props.hosts.length > 1}>
        <CompareSettingsDisclosure hosts={props.hosts} />
      </Show>
    </div>
  )
}
