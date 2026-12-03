import type { Overrides } from './sharedChoices'
import type { InspectSetupResponse } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, createMemo, For, Show } from 'solid-js'
import { SetupMode, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'
import { effectiveChoice, fieldsFor, initialChoice, setOverride, sharedFields, toolLabels } from './sharedChoices'

export function SetupChoices(props: { task?: Overrides, mode?: SetupMode, hosts: InspectSetupResponse[], overrides: Overrides, onChange: (next: Overrides) => void }) {
  const effective = createMemo(() => ({
    ...props.task,
    ...props.overrides,
  }))
  const rows = createMemo(() => sharedFields(props.hosts, effective()))
  function set(id: string, value?: boolean) {
    const row = rows().get(id)
    if (row)
      props.onChange(setOverride(props.overrides, id, value, row.eligible, props.task))
  }
  function toggleGroup(ids: string[]) {
    const select = ids.some(id => rows().get(id)!.eligible.some(f => !effectiveChoice(f, effective())))
    let values = props.overrides
    for (const id of ids)
      values = setOverride(values, id, select, rows().get(id)!.eligible, props.task)
    props.onChange(values)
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
          const ids = () => [
            ...rows(),
          ].filter(([, r]) => r.field.group === group).map(([id]) => id)
          const toggles = (kind: string) => ids().filter(id => rows().get(id)?.field.option.key?.option.case === kind && rows().get(id)!.eligible.length)
          return (
            <section class={styles.card}>
              <h3>{toolLabels[group]}</h3>
              <For each={ids()}>
                {(id) => {
                  const row = () => rows().get(id)!
                  const on = () => row().eligible.filter(f => effectiveChoice(f, effective())).length
                  const mixed = () => on() > 0 && on() < row().eligible.length
                  let input!: HTMLInputElement
                  createEffect(() => {
                    input.indeterminate = mixed()
                  })
                  return (
                    <div>
                      <div class={styles.actions}>
                        <label class={styles.choice}>
                          <input ref={input} type="checkbox" checked={on() > 0 && !mixed()} disabled={!row().eligible.length} onChange={e => set(id, e.currentTarget.checked)} />
                          {row().field.label}
                          <Show when={mixed()}><strong>Mixed</strong></Show>
                          <span class={styles.metadata}>
                            {row().field.option.key?.option.case === 'completion'
                              ? `Installed on ${row().installed}`
                              : row().machines.size}
                            {' '}
                            of
                            {' '}
                            {props.hosts.length}
                            {' '}
                            machines
                          </span>
                        </label>
                        <Show when={Object.hasOwn(props.overrides, id)}>
                          <button
                            type="button"
                            class="ghost"
                            onClick={() => {
                              set(id)
                              input.focus()
                            }}
                          >
                            Undo
                          </button>
                        </Show>
                      </div>
                      <For each={[
                        ...row().reasons,
                      ]}
                      >
                        {reason => (
                          <p class={styles.metadata}>
                            Needs review ·
                            {reason}
                          </p>
                        )}
                      </For>
                    </div>
                  )
                }}
              </For>
              <For each={[
                ['completion', 'All detected shells'],
                ['skillTarget', 'All skill directories'],
                ['cliDirectory', 'All CLI directories'],
              ]}
              >
                {pair => (
                  <Show when={toggles(pair[0]!).length > 1}>
                    <button type="button" class="outline" onClick={() => toggleGroup(toggles(pair[0]!))}>{pair[1]}</button>
                  </Show>
                )}
              </For>
              <Show when={group === SetupTool.SKILLS}><p class={styles.metadata}>Removing a skill or directory from startup updates keeps its installed copies.</p></Show>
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
                      {field.label}
                      {' '}
                      ·
                      {' '}
                      {field.option.applicable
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
