import type { JSX } from 'solid-js'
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
