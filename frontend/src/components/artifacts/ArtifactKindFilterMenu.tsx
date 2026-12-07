import type { JSX } from 'solid-js'
import type { ArtifactCatalogWorkerTarget } from './artifactCatalog'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { For } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ARTIFACT_FILTER_KINDS, artifactKindLabel } from './artifactCatalog'
import * as styles from './artifactsLibrary.css'

export interface ArtifactKindFilterMenuProps {
  value: ArtifactKind
  onChange: (kind: ArtifactKind) => void
}

export function ArtifactKindFilterMenu(props: ArtifactKindFilterMenuProps): JSX.Element {
  const currentLabel = () => props.value === ArtifactKind.UNSPECIFIED
    ? 'All kinds'
    : artifactKindLabel(props.value)

  return (
    <DropdownMenu
      trigger={trigger => (
        <button
          type="button"
          class={styles.librarySelect}
          aria-label="Filter by kind"
          {...trigger}
        >
          <span>{currentLabel()}</span>
          <Icon icon={ChevronDown} size="xs" aria-hidden="true" />
        </button>
      )}
    >
      <DropdownMenuCheckableItem
        kind="radio"
        label="All kinds"
        checked={props.value === ArtifactKind.UNSPECIFIED}
        onSelect={() => props.onChange(ArtifactKind.UNSPECIFIED)}
      />
      <For each={ARTIFACT_FILTER_KINDS}>
        {kind => (
          <DropdownMenuCheckableItem
            kind="radio"
            label={artifactKindLabel(kind)}
            checked={props.value === kind}
            onSelect={() => props.onChange(kind)}
          />
        )}
      </For>
    </DropdownMenu>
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

  return (
    <DropdownMenu
      trigger={trigger => (
        <button
          type="button"
          class={styles.librarySelect}
          aria-label="Filter by worker"
          {...trigger}
        >
          <span>{currentLabel()}</span>
          <Icon icon={ChevronDown} size="xs" aria-hidden="true" />
        </button>
      )}
    >
      <DropdownMenuCheckableItem
        kind="radio"
        label="All workers"
        checked={props.value === ''}
        onSelect={() => props.onChange('')}
      />
      <For each={props.workers}>
        {worker => (
          <DropdownMenuCheckableItem
            kind="radio"
            label={worker.workerName || worker.workerId}
            checked={props.value === worker.workerId}
            onSelect={() => props.onChange(worker.workerId)}
          />
        )}
      </For>
    </DropdownMenu>
  )
}
