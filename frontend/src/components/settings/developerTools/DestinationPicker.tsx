import type { SetupDestination } from '~/api/developerTools'
import { For, Show } from 'solid-js'
import * as styles from './DeveloperTools.css'

export function DestinationPicker(props: { choices: SetupDestination[], selected: string[], onChange: (ids: string[]) => void }) {
  const eligible = () => props.choices.filter(d => d.inventory && !d.error).map(d => d.route)
  const all = () => eligible().length > 0 && eligible().every(id => props.selected.includes(id))
  return (
    <fieldset class={styles.card}>
      <legend>Destinations</legend>
      <label class={styles.choice}>
        <input
          type="checkbox"
          checked={all()}
          disabled={eligible().length === 0}
          onChange={e => props.onChange(e.currentTarget.checked
            ? [
                ...new Set([
                  ...props.selected,
                  ...eligible(),
                ]),
              ]
            : props.selected.filter(id => !eligible().includes(id)))}
        />
        Select all available
      </label>
      <For each={props.choices}>
        {d => (
          <label class={styles.choice}>
            <input
              type="checkbox"
              data-testid={`setup-destination-${d.route}`}
              checked={props.selected.includes(d.route)}
              onChange={e => props.onChange(e.currentTarget.checked
                ? [...props.selected, d.route]
                : props.selected.filter(id => id !== d.route))}
            />
            <span>{d.label}</span>
            <Show when={d.workerId && d.inventory}><code class={styles.metadata}>{d.workerId}</code></Show>
            <span class={styles.metadata}>
              {d.online
                ? d.inventory?.os ?? 'Unknown'
                : 'Offline'}
            </span>
            <Show when={d.error}><span>{d.error}</span></Show>
          </label>
        )}
      </For>
    </fieldset>
  )
}
