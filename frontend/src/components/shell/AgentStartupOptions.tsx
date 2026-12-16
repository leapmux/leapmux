import type { StartupOptionGroup } from '../chat/providers/capabilities'
import { For, Show } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { isPillOptions } from '~/components/common/pillOptions'
import { SelectMenu } from '~/components/common/SelectMenu'
import { resolveStartupOptionValues } from '../chat/providers/startupOptions'

export function AgentStartupOptions(props: {
  groups: readonly StartupOptionGroup[]
  selected: Readonly<Record<string, string>>
  onChange: (id: string, value: string) => void
  disabled?: boolean
}) {
  const selected = () => resolveStartupOptionValues(props.groups, props.selected)
  const pills = (group: StartupOptionGroup) => {
    const options = group.options.map(option => ({ key: option.value, label: option.label }))
    return isPillOptions(options)
      ? options
      : undefined
  }
  return (
    <For each={props.groups}>
      {group => (
        <LabeledField label={group.label}>
          <Show
            when={pills(group)}
            fallback={(
              <SelectMenu
                variant="field"
                ariaLabel={group.label}
                value={selected()[group.id] ?? group.defaultValue}
                options={group.options.map(option => ({ value: option.value, label: option.label }))}
                emptyLabel="No options"
                {...(props.disabled !== undefined
                  ? { disabled: props.disabled }
                  : {})}
                onChange={value => props.onChange(group.id, value)}
              />
            )}
          >
            {options => <PillGroup label={group.label} options={options()} selectedKey={selected()[group.id] ?? group.defaultValue} onSelect={value => props.onChange(group.id, value)} disabled={props.disabled === true} small />}
          </Show>
        </LabeledField>
      )}
    </For>
  )
}
