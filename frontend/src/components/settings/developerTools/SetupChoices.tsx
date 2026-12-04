import type { Field, Overrides } from './sharedChoices'
import type { InspectSetupResponse } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, createMemo, createUniqueId, For, Show } from 'solid-js'
import { SetupMode, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { label as settingLabel, row as settingRow } from '../SettingRow.css'
import * as styles from './DeveloperTools.css'
import { effectiveChoice, fieldsFor, initialChoice, setOverride, sharedFields, shellLabels, toolLabels } from './sharedChoices'

function Choice(props: {
  label: string
  headingId?: string | undefined
  description?: string
  count: string | number
  hosts: number
  eligible: Field[]
  values: Overrides
  changed: boolean
  onToggle: (value?: boolean) => void
  inputRef?: ((input: HTMLInputElement) => void) | undefined
  focusFallback?: () => HTMLInputElement | undefined
}) {
  const selected = () => props.eligible.filter(field => effectiveChoice(field, props.values)).length
  const mixed = () => selected() > 0 && selected() < props.eligible.length
  const descriptionId = createUniqueId()
  let input!: HTMLInputElement
  createEffect(() => {
    input.indeterminate = mixed()
  })
  const label = (
    <label class={styles.choice}>
      <input
        ref={(element) => {
          input = element
          props.inputRef?.(element)
        }}
        type="checkbox"
        checked={selected() > 0 && !mixed()}
        disabled={!props.eligible.length}
        aria-describedby={props.description ? descriptionId : undefined}
        onChange={event => props.onToggle(event.currentTarget.checked)}
      />
      <span id={props.headingId} class={props.headingId ? settingLabel : undefined}>{props.label}</span>
      {' '}
      <Show when={mixed()}><strong>Mixed</strong></Show>
      <span class={styles.metadata}>
        {props.count}
        {' of '}
        {props.hosts}
        {' machines'}
      </span>
    </label>
  )
  return (
    <div class={styles.actions}>
      <Show when={props.headingId} fallback={label}>{id => <h3 aria-labelledby={id()}>{label}</h3>}</Show>
      <Show when={props.description}><p id={descriptionId} class={styles.metadata}>{props.description}</p></Show>
      <Show when={props.changed}>
        <button
          type="button"
          class="ghost"
          aria-label={`Undo ${props.label}`}
          onClick={() => {
            props.onToggle()
            if (input.disabled)
              props.focusFallback?.()?.focus()
            else
              input.focus()
          }}
        >
          Undo
        </button>
      </Show>
    </div>
  )
}

export function SetupChoices(props: { task?: Overrides, mode?: SetupMode, hosts: InspectSetupResponse[], overrides: Overrides, onChange: (next: Overrides) => void }) {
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
    for (const id of ids)
      values = setOverride(values, id, value, rows().get(id)!.eligible, props.task)
    props.onChange(values)
  }
  function toggleGroup(ids: string[]) {
    set(ids, ids.some(id => rows().get(id)!.eligible.some(f => !effectiveChoice(f, effective()))))
  }
  return (
    <>
      <For each={props.mode === SetupMode.UNINSTALL_SKILLS
        ? [SetupTool.SKILLS]
        : props.mode === SetupMode.UNINSTALL_COMPLETION
          ? [SetupTool.COMPLETION]
          : [SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS]}
      >
        {(group) => {
          const titleId = createUniqueId()
          let groupInput: HTMLInputElement | undefined
          const focusGroup = () => groupInput
          const ids = () => [
            ...rows(),
          ].filter(([, r]) => r.field.group === group).map(([id]) => id)
          const toggles = (kind: string) => ids().filter(id => rows().get(id)?.field.option.key?.option.case === kind && rows().get(id)!.eligible.length)
          const families = () => [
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
          ].sort((left, right) => left - right)
          const showField = (id: string, focusFallback = focusGroup, inputRef?: (input: HTMLInputElement) => void, headingId?: string) => {
            const row = () => rows().get(id)!
            return (
              <div>
                <Choice
                  headingId={headingId}
                  label={row().field.label}
                  description={row().field.option.description}
                  count={row().field.option.key?.option.case === 'completion'
                    ? `Installed on ${row().installed}`
                    : row().machines.size}
                  hosts={props.hosts.length}
                  eligible={row().eligible}
                  values={effective()}
                  changed={Object.hasOwn(props.overrides, id)}
                  onToggle={value => set([id], value)}
                  inputRef={inputRef}
                  focusFallback={focusFallback}
                />
                <For each={[
                  ...row().reasons,
                ]}
                >
                  {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
                </For>
              </div>
            )
          }
          return (
            <section role="group" aria-labelledby={titleId} class={settingRow}>
              <Show when={rows().has(`tool:${group}`)} fallback={<h3 id={titleId} class={settingLabel}>{toolLabels[group]}</h3>}>
                {showField(`tool:${group}`, undefined, input => groupInput = input, titleId)}
              </Show>
              <For each={[
                ['completion', 'All detected shells'],
                ['skillTarget', 'All skill directories'],
                ['cliDirectory', 'All CLI directories'],
              ]}
              >
                {pair => (
                  <Show when={toggles(pair[0]!).length > 1}>
                    <button type="button" class={`outline ${styles.inlineAction}`} onClick={() => toggleGroup(toggles(pair[0]!))}>{pair[1]}</button>
                  </Show>
                )}
              </For>
              <Show
                when={group === SetupTool.COMPLETION}
                fallback={(
                  <For each={ids().filter(id => rows().get(id)!.field.option.key?.option.case !== 'tool')}>{id => showField(id)}</For>
                )}
              >
                <For each={families()}>
                  {(shell) => {
                    const profiles = () => ids().filter(id => rows().get(id)!.field.shell === shell)
                    const members = () => profiles().map(id => rows().get(id)!)
                    const completionId = `completion:${shell}`
                    let shellInput: HTMLInputElement | undefined
                    const focusShell = () => shellInput?.isConnected && !shellInput.disabled
                      ? shellInput
                      : groupInput
                    return (
                      <div class={styles.shellFamily} role="group" aria-label={shellLabels[shell]}>
                        <Show when={rows().has(completionId)}>
                          {showField(completionId, focusGroup, input => shellInput = input)}
                        </Show>
                        <Show when={profiles().length > 0}>
                          <Choice
                            label={`Update ${shellLabels[shell]} startup file`}
                            count={new Set(members().flatMap(member => [...member.machines])).size}
                            hosts={props.hosts.length}
                            eligible={members().flatMap(member => member.eligible)}
                            values={effective()}
                            changed={profiles().some(id => Object.hasOwn(props.overrides, id))}
                            focusFallback={focusShell}
                            onToggle={value => set(profiles().filter(id => value === undefined || rows().get(id)!.eligible.length), value)}
                          />
                          <details class={styles.profileList}>
                            <summary>
                              {`${shellLabels[shell]} startup profiles`}
                              <Show when={members().some(member => member.reasons.size)}>
                                <span class={styles.metadata}>{' · Needs review'}</span>
                              </Show>
                            </summary>
                            <For each={profiles()}>{id => showField(id, focusShell)}</For>
                          </details>
                        </Show>
                      </div>
                    )
                  }}
                </For>
              </Show>
              <Show when={group === SetupTool.SKILLS && props.mode !== SetupMode.UNINSTALL_SKILLS}><p class={styles.metadata}>Removing a skill or directory from startup updates keeps its installed copies.</p></Show>
            </section>
          )
        }}
      </For>
      <details>
        <summary>Compare current settings</summary>
        <For each={props.hosts}>
          {host => (
            <section class={styles.item}>
              <h4>
                {host.account}
                @
                {host.hostname}
              </h4>
              <ul>
                <For each={fieldsFor(host)}>
                  {field => (
                    <li>
                      {field.shell === undefined
                        ? field.label
                        : `${shellLabels[field.shell]} · ${field.label}`}
                      {' '}
                      ·
                      {' '}
                      {field.problem
                        ? 'Needs review'
                        : field.option.applicable
                          ? initialChoice(field.option)
                            ? 'Selected'
                            : 'Off'
                          : 'Unavailable'}
                      {' '}
                      {field.option.resolvedPaths.join(', ')}
                    </li>
                  )}
                </For>
              </ul>
            </section>
          )}
        </For>
      </details>
    </>
  )
}
