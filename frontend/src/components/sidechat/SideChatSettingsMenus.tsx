import type { JSX } from 'solid-js'
import type { SideChatSettings } from '~/components/shell/sideChatTarget'
import type { useAvailableProviders } from '~/hooks/useAvailableProviders'
import { createMemo, Show } from 'solid-js'
import { OptionAxisChip } from '~/components/chat/composer/OptionAxisChip'
import { groupHasOptions, OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { modelLabel, offeredModel } from '~/components/shell/agentChoices'
import { LauncherModelPicker } from '~/components/shell/LauncherModelPicker'
import { effortOptionId } from '~/components/shell/sideChatTarget'

/** What a Worker offers, as `useAvailableProviders` reads it. */
export type SideChatMachine = ReturnType<typeof useAvailableProviders>

/** The providers of a Worker that can answer. Undefined until the Worker listed them. */
export function sideChatCatalogs(machine: Pick<SideChatMachine, 'records'>) {
  return machine.records()?.filter(record => record.supportsSideQuestion)
}

function catalogOf(machine: Pick<SideChatMachine, 'records'>, settings: SideChatSettings) {
  return machine.records()?.find(record => record.provider === settings.provider)
}

/** The options of a provider for the model of `settings`, because each model has its own effort levels. */
function groupsOf(machine: Pick<SideChatMachine, 'records'>, settings: SideChatSettings) {
  const groups = catalogOf(machine, settings)?.optionGroups ?? []
  const models = optionGroup(groups, OPTION_ID_MODEL)
  const wanted = settings.options[OPTION_ID_MODEL] || models?.currentValue || models?.defaultValue
  const model = wanted ? offeredModel(models?.options ?? [], wanted) : undefined
  // The groups of the model win. A catalog can leave them out of its own list for the model that it starts with.
  const own = new Set(model?.subGroups.map(({ id }) => id))
  return model ? [...groups.filter(({ id }) => !own.has(id)), ...model.subGroups] : groups
}

/** The name of the model and of the effort, as the menus show them. */
export function sideChatSettingsLabels(machine: Pick<SideChatMachine, 'records'>, settings: SideChatSettings): { model: string, effort: string } {
  const effortId = effortOptionId(settings.provider)
  const effort = settings.options[effortId] ?? ''
  // A model without listed levels, such as the default of an account, can still answer with one of another model.
  const levels = [groupsOf(machine, settings), ...(optionGroup(catalogOf(machine, settings)?.optionGroups, OPTION_ID_MODEL)?.options.map(({ subGroups }) => subGroups) ?? [])]
  return {
    model: modelLabel(catalogOf(machine, settings), settings.options[OPTION_ID_MODEL] ?? ''),
    effort: levels.flatMap(groups => optionGroup(groups, effortId)?.options ?? []).find(({ id }) => id === effort)?.name || effort,
  }
}

/** Why the chosen provider cannot answer. Undefined also while nobody knows. */
export function sideChatSettingsRefusal(machine: Pick<SideChatMachine, 'records'>, settings: SideChatSettings): string | undefined {
  const catalogs = sideChatCatalogs(machine)
  return catalogs === undefined || catalogs.some(record => record.provider === settings.provider)
    ? undefined
    : `${agentProviderLabel(settings.provider)} cannot answer on this Worker.`
}

/** The model that answers, and its effort. The permissions are no choice, because the helper only reads. */
export function SideChatSettingsMenus(props: {
  machine: SideChatMachine
  workerId: string | undefined
  settings: SideChatSettings | undefined
  onChange: (settings: SideChatSettings) => void
}): JSX.Element {
  const catalogs = createMemo(() => sideChatCatalogs(props.machine))
  const groups = createMemo(() => (props.settings ? groupsOf(props.machine, props.settings) : []))
  const effortId = () => (props.settings ? effortOptionId(props.settings.provider) : '')

  const chooseModel = (provider: SideChatSettings['provider'], model: string | undefined) => {
    const current = props.settings
    const sameProvider = current?.provider === provider
    const next: SideChatSettings = { provider, options: { ...(sameProvider ? current.options : {}), ...(model ? { [OPTION_ID_MODEL]: model } : {}) } }
    const id = effortOptionId(provider)
    const effort = next.options[id]
    if (effort && !optionGroup(groupsOf(props.machine, next), id)?.options.some(option => option.id === effort)) {
      const { [id]: _, ...options } = next.options
      props.onChange({ provider, options })
      return
    }
    props.onChange(next)
  }

  return (
    <>
      <LauncherModelPicker
        provider={() => props.settings?.provider}
        modelId={() => props.settings?.options[OPTION_ID_MODEL] ?? ''}
        catalogs={() => catalogs() ?? []}
        availableProviders={() => catalogs()?.map(record => record.provider)}
        loading={props.machine.loading()}
        onRefresh={() => void props.machine.refreshWithCatalogs()}
        refreshingProvider={props.machine.refreshingProvider}
        onRefreshProviderCatalog={provider => void props.machine.refreshProviderCatalog(provider)}
        workerId={() => props.workerId}
        modelOnly
        onSelect={chooseModel}
      />
      <Show when={groupHasOptions(groups(), effortId())}>
        <OptionAxisChip
          groupId={effortId()}
          optionGroups={groups()}
          optionValues={{ ...props.settings?.options }}
          size="bar"
          testIdPrefix="side-chat-effort"
          onChange={({ sets }) => {
            if (props.settings)
              props.onChange({ ...props.settings, options: { ...props.settings.options, ...sets } })
          }}
        />
      </Show>
    </>
  )
}
