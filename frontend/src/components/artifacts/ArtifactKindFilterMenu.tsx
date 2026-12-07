import type { JSX } from 'solid-js'
import type { ArtifactCatalogWorkerTarget } from './artifactCatalog'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { For } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ARTIFACT_FILTER_KINDS, artifactKindLabel } from './artifactCatalog'
import * as styles from './artifactsLibrary.css'

interface ArtifactFilterOption<T> {
  value: T
  label: string
}

function ArtifactFilterMenu<T>(props: {
  ariaLabel: string
  currentLabel: string
  allLabel: string
  allValue: T
  options: readonly ArtifactFilterOption<T>[]
  value: T
  onChange: (value: T) => void
}): JSX.Element {
  return (
    <DropdownMenu
      trigger={trigger => (
        <button
          type="button"
          class={styles.librarySelect}
          aria-label={props.ariaLabel}
          {...trigger}
        >
          <span>{props.currentLabel}</span>
          <Icon icon={ChevronDown} size="xs" aria-hidden="true" />
        </button>
      )}
    >
      <DropdownMenuCheckableItem
        kind="radio"
        label={props.allLabel}
        checked={props.value === props.allValue}
        onSelect={() => props.onChange(props.allValue)}
      />
      <For each={props.options}>
        {option => (
          <DropdownMenuCheckableItem
            kind="radio"
            label={option.label}
            checked={props.value === option.value}
            onSelect={() => props.onChange(option.value)}
          />
        )}
      </For>
    </DropdownMenu>
  )
}

const KIND_OPTIONS: readonly ArtifactFilterOption<ArtifactKind>[] = ARTIFACT_FILTER_KINDS.map(kind => ({
  value: kind,
  label: artifactKindLabel(kind),
}))

export interface ArtifactKindFilterMenuProps {
  value: ArtifactKind
  onChange: (kind: ArtifactKind) => void
}

export function ArtifactKindFilterMenu(props: ArtifactKindFilterMenuProps): JSX.Element {
  const currentLabel = () => props.value === ArtifactKind.UNSPECIFIED
    ? 'All kinds'
    : artifactKindLabel(props.value)

  return (
    <ArtifactFilterMenu
      ariaLabel="Filter by kind"
      currentLabel={currentLabel()}
      allLabel="All kinds"
      allValue={ArtifactKind.UNSPECIFIED}
      options={KIND_OPTIONS}
      value={props.value}
      onChange={props.onChange}
    />
  )
}

export interface ArtifactWorkerFilterMenuProps {
  workers: readonly ArtifactCatalogWorkerTarget[]
  value: string
  onChange: (workerId: string) => void
}

export function ArtifactWorkerFilterMenu(props: ArtifactWorkerFilterMenuProps): JSX.Element {
  const currentLabel = () => {
    if (!props.value)
      return 'All workers'
    const match = props.workers.find(w => w.workerId === props.value)
    return match?.workerName || props.value
  }
  const options = () => props.workers.map(worker => ({
    value: worker.workerId,
    label: worker.workerName || worker.workerId,
  }))

  return (
    <ArtifactFilterMenu
      ariaLabel="Filter by worker"
      currentLabel={currentLabel()}
      allLabel="All workers"
      allValue=""
      options={options()}
      value={props.value}
      onChange={props.onChange}
    />
  )
}
