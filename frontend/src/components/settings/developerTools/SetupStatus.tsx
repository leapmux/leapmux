import type { JSX } from 'solid-js'
import type { SetupDestination } from '~/api/developerTools'
import type { SetupResource, SetupShellInstallation } from '~/generated/proto/leapmux/v1/setup_pb'
import { createMemo, For, Show } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { SetupMode, SetupShell, SetupState, SetupSuggestion, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'
import { mayRepair } from './SetupReview'
import { fieldsFor, initialChoice, shellLabels, toolLabels } from './sharedChoices'

const states: Record<SetupState, string> = {
  [SetupState.UNSPECIFIED]: 'Unknown',
  [SetupState.ABSENT]: 'Not installed',
  [SetupState.CURRENT]: 'Installed',
  [SetupState.OUTDATED]: 'Update available',
  [SetupState.MODIFIED]: 'Local edit',
  [SetupState.UNMANAGED]: 'Unmanaged',
  [SetupState.OWNED_BROKEN]: 'Needs repair',
  [SetupState.SHADOWED]: 'Shadowed on PATH',
  [SetupState.PACKAGE_MANAGED]: 'Package managed',
  [SetupState.UNVERIFIED]: 'Loading unverified',
  [SetupState.VERIFIED]: 'Verified',
  [SetupState.NEEDS_REVIEW]: 'Needs review',
  [SetupState.UNAVAILABLE]: 'Unavailable',
}
function resourceGroup(r: SetupResource) {
  switch (r.key?.option.case) {
    case 'cliDirectory': return SetupTool.COMMANDS
    case 'skillName': case 'skillTarget': return SetupTool.SKILLS
    default: return SetupTool.COMPLETION
  }
}
function profileConfirmation(shell: SetupShellInstallation) {
  const family = shellLabels[shell.shell].toLowerCase()
  let id = shell.profileId
  if (!/^\w[\w-]*$/.test(id)) {
    if (shell.shell === SetupShell.POWERSHELL)
      id = `'${id.replaceAll('\'', '\'\'')}'`
    else if (shell.shell === SetupShell.NUSHELL)
      id = `"${id.replaceAll('\\', '\\\\').replaceAll('"', '\\"')}"`
    else
      id = `'${id.replaceAll('\'', '\'\\\'\'')}'`
  }
  const profile = shell.shell === SetupShell.POWERSHELL
    ? '$PROFILE.CurrentUserAllHosts'
    : shell.shell === SetupShell.NUSHELL
      ? '$nu.config-path'
      : 'PATH_TO_PROFILE'
  return `leapmux setup resolve-profile --shell ${family} --profile-id ${id} --profile-path ${profile}`
}
export function SetupStatus(props: {
  selected: SetupDestination[]
  openTool?: SetupTool | undefined
  discovering?: boolean
  busy: boolean
  refresh: () => void
  history: () => void
  backToBatch?: (() => void) | undefined
  edit: (trigger: HTMLButtonElement, tool?: SetupTool, mode?: SetupMode) => void
  repair: (d: SetupDestination, r: SetupResource, trigger: HTMLButtonElement) => void
  verify: (d: SetupDestination, r: SetupResource) => void
  suggestions: (d: SetupDestination, value: SetupSuggestion, trigger: HTMLButtonElement) => void
  startupUpdates: (d: SetupDestination, selected: boolean, trigger: HTMLButtonElement) => void
}) {
  function summary(resources: SetupResource[]) {
    const counts = new Map<SetupState, number>()
    for (const r of resources)
      counts.set(r.state, (counts.get(r.state) ?? 0) + 1)
    return [...counts].map(([state, count]) => `${count} ${states[state].toLowerCase()}`).join(', ') || 'No resources detected'
  }
  function file(d: SetupDestination, r: SetupResource) {
    return (
      <div class={styles.item}>
        <strong>{r.name}</strong>
        {' '}
        ·
        {' '}
        {states[r.state]}
        <div><code>{r.path}</code></div>
        <Show when={r.resolvedPath && r.path !== r.resolvedPath}>
          <div>
            Resolves to
            <code>{r.resolvedPath}</code>
          </div>
        </Show>
        <Show when={r.owner}>
          <div>
            Owner ·
            {r.owner}
          </div>
        </Show>
        <Show when={r.reason}><p>{r.reason}</p></Show>
        <Show when={props.selected.length === 1 && mayRepair(r)}><button type="button" class="outline" disabled={props.busy} data-setup-entry={`repair:${d.route}:${r.id}`} onClick={event => props.repair(d, r, event.currentTarget)}>Review local file</button></Show>
        <Show when={props.selected.length === 1 && d.inventory!.installedShells.some(shell => shell.profileId === r.id)}><button type="button" class="outline" disabled={props.busy} onClick={() => props.verify(d, r)}>Verify both commands</button></Show>
      </div>
    )
  }
  return (
    <>
      <Show when={props.selected.length} fallback={<p>Select a destination to see its current setup.</p>}>
        <For each={props.selected}>
          {d => (
            <article class={styles.card}>
              <h3>{d.label}</h3>
              <Show
                when={d.inventory && !d.error}
                fallback={(
                  <p>
                    {d.error ?? (props.discovering && d.online
                      ? 'Inspecting current setup…'
                      : 'Worker offline. Connect this Worker to inspect its files.')}
                  </p>
                )}
              >
                <p class={styles.metadata}>
                  {d.inventory!.os}
                  {' '}
                  ·
                  {' '}
                  <code>{d.inventory!.home}</code>
                </p>
                <For each={[SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS]}>
                  {(tool) => {
                    const resources = () => d.inventory!.resources.filter(r => resourceGroup(r) === tool)
                    return (
                      <details open={props.openTool === tool}>
                        <summary>
                          {toolLabels[tool]}
                          {' '}
                          ·
                          {' '}
                          {summary(resources())}
                        </summary>
                        <Show when={props.selected.length === 1}>
                          <div class={styles.actions}>
                            <button type="button" class="outline" data-setup-entry={`configure-${tool}`} disabled={props.busy} onClick={event => props.edit(event.currentTarget, tool)}>
                              {tool === SetupTool.SKILLS
                                ? 'Install Agent Skills'
                                : `Configure ${toolLabels[tool]}`}
                            </button>
                            <Show when={tool !== SetupTool.COMMANDS}>
                              <button
                                type="button"
                                class="outline"
                                disabled={props.busy}
                                data-setup-entry={`uninstall-${tool}`}
                                onClick={event => props.edit(event.currentTarget, tool, tool === SetupTool.SKILLS
                                  ? SetupMode.UNINSTALL_SKILLS
                                  : SetupMode.UNINSTALL_COMPLETION)}
                              >
                                Review uninstall
                              </button>
                            </Show>
                          </div>
                        </Show>
                        <Show when={tool === SetupTool.SKILLS}>
                          <For each={fieldsFor(d.inventory!).filter(f => f.option.key?.option.case === 'startupUpdates')}>
                            {field => (
                              <div class={styles.actions}>
                                <p>
                                  {`Worker startup updates · ${initialChoice(field.option)
                                    ? 'Enabled'
                                    : 'Off'}`}
                                </p>
                                <Show when={props.selected.length === 1 && field.option.applicable}>
                                  <button type="button" class="outline" data-setup-entry="startup-updates" disabled={props.busy} onClick={event => props.startupUpdates(d, !initialChoice(field.option), event.currentTarget)}>
                                    {initialChoice(field.option)
                                      ? 'Review turning off startup updates'
                                      : 'Review enabling startup updates'}
                                  </button>
                                </Show>
                              </div>
                            )}
                          </For>
                        </Show>
                        <Show when={tool === SetupTool.COMPLETION}>
                          <For each={d.inventory!.installedShells.filter(s => !s.profileResolved && s.shell !== SetupShell.FISH)}>
                            {shell => (
                              <div class={styles.item}>
                                <strong>
                                  {shellLabels[shell.shell]}
                                  {' '}
                                  startup file · Needs review
                                </strong>
                                <p>
                                  Open the interactive shell on
                                  {d.label}
                                  {' '}
                                  to confirm its profile.
                                </p>
                                <p>
                                  {shell.edition}
                                  {' '}
                                  ·
                                  {' '}
                                  {shell.profileScope}
                                </p>
                                <code>{shell.executable}</code>
                                <pre class={styles.pre}>{profileConfirmation(shell)}</pre>
                              </div>
                            )}
                          </For>
                        </Show>
                        <Show when={tool === SetupTool.SKILLS} fallback={<For each={resources()}>{r => file(d, r)}</For>}>
                          <SkillStatus resources={resources()} showFile={r => file(d, r)} />
                        </Show>
                      </details>
                    )
                  }}
                </For>
                <Show when={!d.workerId && props.selected.length === 1}>
                  <div class={actionsFooter}>
                    <button
                      type="button"
                      class="outline"
                      data-setup-entry="suggestions"
                      disabled={props.busy}
                      onClick={event => props.suggestions(d, d.inventory!.suggestions === SetupSuggestion.AVAILABLE
                        ? SetupSuggestion.MUTED
                        : SetupSuggestion.AVAILABLE, event.currentTarget)}
                    >
                      {d.inventory!.suggestions === SetupSuggestion.AVAILABLE
                        ? 'Mute workspace setup suggestions'
                        : 'Allow workspace setup suggestions'}
                    </button>
                  </div>
                </Show>
              </Show>
            </article>
          )}
        </For>
      </Show>
      <Show when={!isTauriApp()}>
        <p class={styles.metadata}>
          For the computer running this browser, run
          <code>leapmux setup</code>
          {' '}
          in a terminal.
        </p>
      </Show>
      <div class={actionsFooter}>
        <Show when={props.backToBatch}>{back => <button type="button" class="outline" onClick={back()}>All destination results</button>}</Show>
        <button type="button" class="outline" disabled={props.busy} onClick={() => props.refresh()}>Refresh status</button>
        <button type="button" class="outline" disabled={props.busy} onClick={() => props.history()}>Earlier results</button>
        <Show when={props.selected.length}>
          <button type="button" data-setup-entry="review" disabled={props.busy || !props.selected.some(d => d.inventory && !d.error)} onClick={event => props.edit(event.currentTarget)}>Review setup</button>
        </Show>
      </div>
    </>
  )
}

function SkillStatus(props: { resources: SetupResource[], showFile: (resource: SetupResource) => JSX.Element }) {
  const skills = createMemo(() => {
    const bySkill = new Map<string, Map<string, SetupResource[]>>()
    for (const resource of props.resources) {
      const key = resource.key?.option
      if (key?.case !== 'skillName')
        continue
      const target = resource.qualifiers.find(qualifier => qualifier.option.case === 'skillTarget')?.option.value
      const targets = bySkill.get(key.value) ?? new Map<string, SetupResource[]>()
      const label = typeof target === 'string'
        ? target
        : 'Unknown directory'
      targets.set(label, [
        ...targets.get(label) ?? [],
        resource,
      ])
      bySkill.set(key.value, targets)
    }
    return bySkill
  })
  return (
    <>
      <For each={[
        ...skills(),
      ]}
      >
        {([skill, targets]) => (
          <section class={styles.item} aria-label={skill}>
            <strong>{skill}</strong>
            <For each={[...targets]}>
              {([target, files]) => (
                <details>
                  <summary>
                    {target}
                    {' '}
                    ·
                    {' '}
                    {[
                      ...new Set(files.map(r => states[r.state])),
                    ].join(', ')}
                  </summary>
                  <For each={files}>{props.showFile}</For>
                </details>
              )}
            </For>
          </section>
        )}
      </For>
      <For each={props.resources.filter(r => r.key?.option.case !== 'skillName')}>{props.showFile}</For>
    </>
  )
}
