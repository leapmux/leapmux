import type { StatusMeta } from './setupPresentation'
import type { DirectHostField } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import { For, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import * as styles from './DeveloperTools.css'
import { mayRepair, stateMeta } from './setupPresentation'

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

export function SetupErrorAlert(props: {
  historyError?: string | undefined
  error?: string | undefined
}) {
  return (
    <Show when={props.historyError || props.error}>
      {message => <Alert variant="error">{message()}</Alert>}
    </Show>
  )
}

export function formatApplicableWarnings(
  entries: readonly DirectHostField[],
  multiHost: boolean,
): string[] {
  return [
    ...new Set(entries.flatMap(({ host, field }) => (field.option.applicable && field.option.reason
      ? [
          multiHost
            ? `${host.account}@${host.hostname} · ${field.option.reason}`
            : field.option.reason,
        ]
      : []))),
  ]
}

export function sharedResolvedPath(
  entries: readonly DirectHostField[],
  multiHost: boolean,
): string | undefined {
  const first = entries[0]?.field.option.resolvedPaths[0]
  if (!first)
    return undefined
  if (!multiHost)
    return first
  return entries.every(({ field }) => field.option.resolvedPaths[0] === first)
    ? first
    : undefined
}

export function OptionWarnings(props: {
  reasons?: readonly string[] | undefined
  warnings?: readonly string[] | undefined
}) {
  return (
    <>
      <For each={props.reasons ?? []}>
        {reason => <p class={styles.metadata}>{`Needs review · ${reason}`}</p>}
      </For>
      <For each={props.warnings ?? []}>
        {warning => <Alert variant="warning">{warning}</Alert>}
      </For>
    </>
  )
}

export function SetupResourceRow(props: {
  label: string
  strongLabel?: boolean | undefined
  resource: SetupResource
  destination?: SetupDestination | undefined
  busy: boolean
  onRepair?: ((d: SetupDestination, resource: SetupResource, trigger: HTMLButtonElement) => void) | undefined
}) {
  return (
    <div class={styles.fileRow}>
      <div class={styles.rowBetween}>
        <Show when={props.strongLabel} fallback={<span>{props.label}</span>}>
          <strong>{props.label}</strong>
        </Show>
        <div class={styles.actions}>
          <StatusBadge meta={stateMeta(props.resource.state)} />
          <Show when={props.destination && props.onRepair && mayRepair(props.resource)}>
            <button
              type="button"
              class="outline"
              disabled={props.busy}
              data-setup-entry={`repair:${props.destination!.route}:${props.resource.id}`}
              onClick={e => props.onRepair?.(props.destination!, props.resource, e.currentTarget)}
            >
              Resolve conflict…
            </button>
          </Show>
        </div>
      </div>
      <Show when={props.resource.path}><code class={styles.monoPath}>{props.resource.path}</code></Show>
      <Show when={props.resource.reason}><p class={styles.metadata}>{props.resource.reason}</p></Show>
    </div>
  )
}
