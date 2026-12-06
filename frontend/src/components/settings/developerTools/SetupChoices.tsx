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
import { formatProfileConfirmation, stateMeta } from './setupPresentation'
import { mayRepair } from './SetupReview'
import { effectiveChoice, effectiveDirect, fieldsFor, initialChoice, setOverride, sharedFields, shellLabels } from './sharedChoices'

export function StatusBadge(props: { meta: StatusMeta }) {
  return (
    <span
      class={props.meta.variant ? 'badge' : 'badge outline'}
      data-variant={props.meta.variant}
    >
      {props.meta.label}
    </span>
  )
}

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
    <Show when={props.hostsCount > 1 && props.mixed}>
      <span class="badge outline">{`Mixed · ${props.selectedCount} of ${props.eligibleCount}`}</span>
    </Show>
  )

  const undoButton = (
    <Show when={props.changed}>
      <button
        type="button"
        class="ghost"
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
        <div class={styles.listRowHeader}>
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
          <span class={styles.choiceCardBody}>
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
  return (
    <details>
      <summary class={styles.summaryTrigger}>Compare current settings</summary>
      <div class={styles.detailsPanel}>
        <For each={props.hosts}>
          {host => (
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
            </section>
          )}
        </For>
      </div>
    </details>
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
  onToolAction: (d: SetupDestination, tool: SetupTool, trigger: HTMLButtonElement) => void
  onVerify: (d: SetupDestination, resource: SetupResource) => void
  onRepair: (d: SetupDestination, resource: SetupResource, trigger: HTMLButtonElement) => void
}

function shellResourcesFor(host: InspectSetupResponse, shell: SetupShell): SetupResource[] {
  const profileIds = new Set(host.installedShells.filter(s => s.shell === shell).map(s => s.profileId))
  return host.resources.filter((r) => {
    const opt = r.key?.option
    if (opt?.case === 'completion' && opt.value === shell)
      return true
    if (opt?.case === 'startupProfileId' && profileIds.has(opt.value))
      return true
    if (profileIds.has(r.id))
      return true
    return r.qualifiers.some(q => q.option.case === 'completion' && q.option.value === shell)
  })
}

export function ShellCompletionList(props: DirectShellProps) {
  const singleDest = () => (props.destinations.length === 1
    ? props.destinations[0]
    : undefined)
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

  return (
    <>
      <Show when={toggleableShells().length > 1}>
        <div class={styles.subHeader}>
          <span class={styles.overlineLabel}>Detected shells</span>
          <button
            type="button"
            class={`ghost ${styles.quietLinkButton}`}
            disabled={props.busy}
            onClick={toggleAllShells}
          >
            Select all
          </button>
        </div>
      </Show>
      <Show
        when={families().length > 0}
        fallback={<p class={styles.metadata}>No supported shells detected.</p>}
      >
        <div class={styles.listCard}>
          <For each={families()}>
            {(shell) => {
              const completionId = `completion:${shell}`
              const completionRow = () => props.rows.get(completionId)
              const profileIds = () => completionIds().filter(id => props.rows.get(id)?.field.shell === shell)
              const profileRows = () => profileIds().map(id => props.rows.get(id)!)
              const [expanded, setExpanded] = createSignal(!!props.defaultOpenDetails)
              createEffect(() => {
                if (props.defaultOpenDetails)
                  setExpanded(true)
              })
              let shellInput: HTMLInputElement | undefined
              const focusShell = () => (shellInput?.isConnected && !shellInput.disabled
                ? shellInput
                : undefined)

              const installedEntries = () => completionRow()?.entries ?? []
              const eligibleShellEntries = () => completionRow()?.eligible ?? []
              const shellSelectedCount = () => installedEntries().filter(({ host, field }) => effectiveDirect(host, field, props.overrides)).length
              const shellMixed = () => shellSelectedCount() > 0 && shellSelectedCount() < installedEntries().length
              const shellAllChecked = () => installedEntries().length > 0 && shellSelectedCount() === installedEntries().length

              const isDefaultShell = () => props.hosts.some(h => h.installedShells.some(s => s.shell === shell && s.isDefault))
              const unresolvedShells = () => props.destinations.flatMap(d => (d.inventory?.installedShells ?? [])
                .filter(s => s.shell === shell && !s.profileResolved && s.shell !== SetupShellEnum.FISH)
                .map(s => ({ destination: d, shell: s })))

              const singleShellResources = () => {
                const d = singleDest()
                return d?.inventory
                  ? shellResourcesFor(d.inventory, shell)
                  : []
              }
              const verifiableProfiles = () => {
                const d = singleDest()
                if (!d?.inventory)
                  return [] as { shell: SetupShellInstallation, resource: SetupResource }[]
                const byId = new Map(d.inventory.resources.map(r => [r.id, r]))
                return d.inventory.installedShells
                  .filter(s => s.shell === shell && byId.has(s.profileId))
                  .map(s => ({
                    shell: s,
                    resource: byId.get(s.profileId)!,
                  }))
              }
              const shellBadge = (): StatusMeta | undefined => {
                const res = props.hosts.flatMap(h => shellResourcesFor(h, shell))
                const scripts = res.filter(r => r.key?.option.case === 'completion')
                const installedScripts = scripts.filter(r =>
                  r.state !== SetupState.ABSENT
                  && r.state !== SetupState.UNSPECIFIED
                  && r.state !== SetupState.UNAVAILABLE)
                if (res.some(r => r.state === SetupState.OWNED_BROKEN))
                  return { label: 'Needs repair', variant: 'danger' }
                if (res.some(r => r.state === SetupState.MODIFIED))
                  return { label: 'Local edit', variant: 'warning' }
                if (res.some(r => r.state === SetupState.UNMANAGED))
                  return { label: 'Unmanaged', variant: 'warning' }
                if (res.some(r => r.state === SetupState.OUTDATED))
                  return { label: 'Update available', variant: 'warning' }
                if (res.some(r => r.state === SetupState.NEEDS_REVIEW))
                  return { label: 'Needs review', variant: 'warning' }
                if (unresolvedShells().length > 0)
                  return { label: 'Needs profile', variant: 'warning' }
                if (res.some(r => r.state === SetupState.UNAVAILABLE) && !installedScripts.length)
                  return { label: 'Unavailable', variant: 'danger' }
                if (installedScripts.length > 0) {
                  const hostsWithShell = props.hosts.filter(h => h.resources.some(r =>
                    r.key?.option.case === 'completion'
                    && r.key.option.value === shell
                    && r.state !== SetupState.ABSENT
                    && r.state !== SetupState.UNSPECIFIED
                    && r.state !== SetupState.UNAVAILABLE))
                  let anyVerified = false
                  for (const host of hostsWithShell) {
                    const hostRes = shellResourcesFor(host, shell)
                    const hostScripts = hostRes.filter(r =>
                      r.key?.option.case === 'completion'
                      && r.state !== SetupState.ABSENT
                      && r.state !== SetupState.UNSPECIFIED
                      && r.state !== SetupState.UNAVAILABLE)
                    const profileIds = new Set(host.installedShells
                      .filter(s => s.shell === shell && s.profileId)
                      .map(s => s.profileId))
                    const verifyResources = hostRes.filter(r => profileIds.has(r.id))
                    if (verifyResources.length > 0) {
                      if (verifyResources.some(r => r.state === SetupState.UNVERIFIED))
                        return { label: 'Unverified', variant: 'warning' }
                      if (verifyResources.some(r => r.state === SetupState.VERIFIED))
                        anyVerified = true
                    }
                    else if (hostScripts.some(r => r.state === SetupState.UNVERIFIED)) {
                      return { label: 'Unverified', variant: 'warning' }
                    }
                    else if (hostRes.some(r => r.state === SetupState.VERIFIED)) {
                      anyVerified = true
                    }
                  }
                  if (anyVerified)
                    return { label: 'Verified', variant: 'success' }
                  return { label: 'Installed', variant: 'success' }
                }
                return undefined
              }
              const singleNeedsUpdateOrRepair = () => {
                const d = singleDest()
                if (!d?.inventory || eligibleShellEntries().length > 0)
                  return undefined
                const res = singleShellResources()
                if (res.some(r => r.state === SetupState.OWNED_BROKEN))
                  return 'Repair'
                if (res.some(r => r.state === SetupState.OUTDATED))
                  return 'Update'
                return undefined
              }

              const aggregateEligible = () => profileRows().flatMap(r => r.eligible)
              const aggregateSelected = () => aggregateEligible().filter(({ host, field }) => effectiveDirect(host, field, props.overrides)).length
              const aggregateMixed = () => aggregateSelected() > 0 && aggregateSelected() < aggregateEligible().length

              return (
                <div class={styles.listRow} role="group" aria-label={shellLabels[shell]}>
                  <Show when={completionRow()}>
                    {row => (
                      <OptionChoice
                        label={row().field.label}
                        checked={shellAllChecked()}
                        mixed={shellMixed()}
                        selectedCount={shellSelectedCount()}
                        eligibleCount={installedEntries().length}
                        hostsCount={props.hosts.length}
                        disabled={props.busy || eligibleShellEntries().length === 0}
                        changed={Object.hasOwn(props.overrides, completionId)}
                        badge={shellBadge()}
                        extraBadges={isDefaultShell()
                          ? <span class="badge outline">Default</span>
                          : undefined}
                        inputRef={(el) => { shellInput = el }}
                        onToggle={value => props.onToggle([completionId], value)}
                        trailing={(
                          <>
                            <Show when={singleNeedsUpdateOrRepair()}>
                              {actionLabel => (
                                <button
                                  type="button"
                                  class="outline"
                                  disabled={props.busy}
                                  data-setup-entry={`configure-${SetupTool.COMPLETION}`}
                                  onClick={e => props.onToolAction(singleDest()!, SetupTool.COMPLETION, e.currentTarget)}
                                >
                                  {actionLabel()}
                                </button>
                              )}
                            </Show>
                            <Show when={verifiableProfiles().length === 1}>
                              <button
                                type="button"
                                class="outline"
                                disabled={props.busy}
                                onClick={() => props.onVerify(singleDest()!, verifiableProfiles()[0]!.resource)}
                              >
                                Verify
                              </button>
                            </Show>
                            <Show when={singleShellResources().length > 0}>
                              <CollapsibleToggle
                                expanded={expanded()}
                                onToggle={() => setExpanded(v => !v)}
                                moreLabel="Details"
                                lessLabel="Hide details"
                              />
                            </Show>
                          </>
                        )}
                      />
                    )}
                  </Show>

                  <For each={[
                    ...(completionRow()?.reasons ?? []),
                  ]}
                  >
                    {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                  </For>

                  <Show when={profileIds().length > 0}>
                    <div class={styles.profileList}>
                      <OptionChoice
                        label={`Update ${shellLabels[shell]} startup file`}
                        checked={aggregateEligible().length > 0 && aggregateSelected() === aggregateEligible().length}
                        mixed={aggregateMixed()}
                        selectedCount={aggregateSelected()}
                        eligibleCount={aggregateEligible().length}
                        hostsCount={props.hosts.length}
                        disabled={props.busy || aggregateEligible().length === 0}
                        changed={profileIds().some(id => Object.hasOwn(props.overrides, id))}
                        focusFallback={focusShell}
                        onToggle={value => props.onToggle(
                          profileIds().filter(id => value === undefined || (props.rows.get(id)?.eligible.length ?? 0) > 0),
                          value,
                        )}
                      />
                      <details class={styles.technicalDetails}>
                        <summary class={styles.summaryTrigger}>
                          {`${shellLabels[shell]} startup profiles`}
                          <Show when={profileRows().some(r => r.reasons.size > 0)}>
                            <span class={styles.metadata}>{' · Needs review'}</span>
                          </Show>
                        </summary>
                        <div class={styles.detailsPanel}>
                          <For each={profileIds()}>
                            {(id) => {
                              const row = () => props.rows.get(id)!
                              const eligible = () => row().eligible
                              const selected = () => eligible().filter(({ host, field }) => effectiveDirect(host, field, props.overrides)).length
                              const mixed = () => selected() > 0 && selected() < eligible().length
                              const matchingVerifiable = () => {
                                if (verifiableProfiles().length <= 1)
                                  return undefined
                                const key = row().field.option.key?.option
                                if (key?.case !== 'startupProfileId')
                                  return undefined
                                return verifiableProfiles().find(v => v.shell.profileId === key.value)
                              }
                              return (
                                <div>
                                  <OptionChoice
                                    label={row().field.label}
                                    checked={eligible().length > 0 && selected() === eligible().length}
                                    mixed={mixed()}
                                    selectedCount={selected()}
                                    eligibleCount={eligible().length}
                                    hostsCount={props.hosts.length}
                                    disabled={props.busy || eligible().length === 0}
                                    changed={Object.hasOwn(props.overrides, id)}
                                    focusFallback={focusShell}
                                    onToggle={value => props.onToggle([id], value)}
                                    trailing={(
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
                                    )}
                                  />
                                  <For each={[
                                    ...row().reasons,
                                  ]}
                                  >
                                    {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                                  </For>
                                </div>
                              )
                            }}
                          </For>
                        </div>
                      </details>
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

                  <Show when={expanded() && singleDest() && singleShellResources().length > 0}>
                    <div class={styles.detailsPanel}>
                      <For each={singleShellResources()}>
                        {r => (
                          <div class={styles.fileRow}>
                            <div class={styles.fileRowHeader}>
                              <strong>{r.name}</strong>
                              <div class={styles.actions}>
                                <StatusBadge meta={stateMeta(r.state)} />
                                <Show when={mayRepair(r)}>
                                  <button
                                    type="button"
                                    class="outline"
                                    disabled={props.busy}
                                    data-setup-entry={`repair:${singleDest()!.route}:${r.id}`}
                                    onClick={e => props.onRepair(singleDest()!, r, e.currentTarget)}
                                  >
                                    Resolve conflict…
                                  </button>
                                </Show>
                              </div>
                            </div>
                            <Show when={r.path}><code class={styles.monoPath}>{r.path}</code></Show>
                            <Show when={r.reason}><p class={styles.metadata}>{r.reason}</p></Show>
                          </div>
                        )}
                      </For>
                    </div>
                  </Show>
                </div>
              )
            }}
          </For>
        </div>
      </Show>
    </>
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
            const info = () => props.getRow(id)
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
                  changed={info().changed}
                  onToggle={value => props.onToggle([id], value)}
                />
                <For each={info().reasons}>
                  {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                </For>
                <For each={info().warnings ?? []}>
                  {warning => <Alert variant="warning">{warning}</Alert>}
                </For>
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
            const info = () => props.getRow(id)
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
                  changed={info().changed}
                  badge={info().badge}
                  trailing={props.renderTrailing?.(id)}
                  onToggle={value => props.onToggle([id], value)}
                />
                <For each={info().reasons}>
                  {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                </For>
                <For each={info().warnings ?? []}>
                  {warning => <Alert variant="warning">{warning}</Alert>}
                </For>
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
      path: row.field.option.resolvedPaths[0],
      description: row.field.option.description,
      checked: row.eligible.length > 0 && selectedCount === row.eligible.length,
      mixed,
      selectedCount,
      eligibleCount: row.eligible.length,
      disabled: !row.eligible.length,
      changed: Object.hasOwn(props.overrides, id),
      reasons: [...row.reasons],
      warnings: [
        ...new Set(props.hosts.flatMap(host => host.options
          .filter(o => o.applicable && o.reason && o.key?.option.case === row.field.option.key?.option.case && o.key?.option.value === row.field.option.key?.option.value)
          .map(o => (props.hosts.length > 1
            ? `${host.account}@${host.hostname} · ${o.reason}`
            : o.reason)))),
      ],
    }
  }

  return (
    <div class={styles.dialogBody}>
      <p class={styles.sectionHelp}>
        {props.mode === SetupMode.UNINSTALL_SKILLS
          ? 'Select the installed skills and directories to remove.'
          : 'Select the installed shell completions and startup entries to remove.'}
      </p>

      <Show when={props.mode === SetupMode.UNINSTALL_COMPLETION}>
        <Show when={completionFamilies().map(s => `completion:${s}`).filter(id => (rows().get(id)?.eligible.length ?? 0) > 0).length > 1}>
          <div class={styles.subHeader}>
            <span class={styles.overlineLabel}>Shells</span>
            <button
              type="button"
              class={`ghost ${styles.quietLinkButton}`}
              disabled={props.disabled}
              onClick={() => toggleGroup(completionFamilies().map(s => `completion:${s}`))}
            >
              Select all
            </button>
          </div>
        </Show>
        <div class={styles.listCard}>
          <For each={completionFamilies()}>
            {(shell) => {
              const completionId = `completion:${shell}`
              const profileIds = () => ids().filter(id => rows().get(id)?.field.shell === shell)
              const members = () => profileIds().map(id => rows().get(id)!)
              let shellInput: HTMLInputElement | undefined
              const focusShell = () => (shellInput?.isConnected && !shellInput.disabled
                ? shellInput
                : undefined)
              const aggregateEligible = () => members().flatMap(m => m.eligible)
              const aggregateSelected = () => aggregateEligible().filter(f => effectiveChoice(f, effective())).length
              const aggregateMixed = () => aggregateSelected() > 0 && aggregateSelected() < aggregateEligible().length

              return (
                <div class={styles.listRow} role="group" aria-label={shellLabels[shell]}>
                  <Show when={rows().has(completionId)}>
                    {(() => {
                      const info = () => makeRowState(completionId)
                      return (
                        <div>
                          <OptionChoice
                            label={info().label}
                            checked={info().checked}
                            mixed={info().mixed}
                            selectedCount={info().selectedCount}
                            eligibleCount={info().eligibleCount}
                            hostsCount={props.hosts.length}
                            disabled={!!props.disabled || info().disabled}
                            changed={info().changed}
                            inputRef={(el) => { shellInput = el }}
                            onToggle={value => set([completionId], value)}
                          />
                          <For each={info().reasons}>
                            {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                          </For>
                        </div>
                      )
                    })()}
                  </Show>
                  <Show when={profileIds().length > 0}>
                    <div class={styles.profileList}>
                      <OptionChoice
                        label={`Update ${shellLabels[shell]} startup file`}
                        checked={aggregateEligible().length > 0 && aggregateSelected() === aggregateEligible().length}
                        mixed={aggregateMixed()}
                        selectedCount={aggregateSelected()}
                        eligibleCount={aggregateEligible().length}
                        hostsCount={props.hosts.length}
                        disabled={!!props.disabled || aggregateEligible().length === 0}
                        changed={profileIds().some(id => Object.hasOwn(props.overrides, id))}
                        focusFallback={focusShell}
                        onToggle={value => set(profileIds().filter(id => value === undefined || rows().get(id)!.eligible.length > 0), value)}
                      />
                      <details class={styles.technicalDetails}>
                        <summary class={styles.summaryTrigger}>
                          {`${shellLabels[shell]} startup profiles`}
                          <Show when={members().some(m => m.reasons.size > 0)}>
                            <span class={styles.metadata}>{' · Needs review'}</span>
                          </Show>
                        </summary>
                        <div class={styles.detailsPanel}>
                          <For each={profileIds()}>
                            {(id) => {
                              const info = () => makeRowState(id)
                              return (
                                <div>
                                  <OptionChoice
                                    label={info().label}
                                    checked={info().checked}
                                    mixed={info().mixed}
                                    selectedCount={info().selectedCount}
                                    eligibleCount={info().eligibleCount}
                                    hostsCount={props.hosts.length}
                                    disabled={!!props.disabled || info().disabled}
                                    changed={info().changed}
                                    focusFallback={focusShell}
                                    onToggle={value => set([id], value)}
                                  />
                                  <For each={info().reasons}>
                                    {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                                  </For>
                                </div>
                              )
                            }}
                          </For>
                        </div>
                      </details>
                    </div>
                  </Show>
                </div>
              )
            }}
          </For>
        </div>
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
