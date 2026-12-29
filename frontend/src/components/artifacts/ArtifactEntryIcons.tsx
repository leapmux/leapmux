import type { LucideIcon } from 'lucide-solid'
import type { ArtifactCatalogEntry } from './artifactCatalog'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { artifactGroupFolderIcon } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

export function ArtifactEntryIcons(props: {
  entry: ArtifactCatalogEntry
  icon: LucideIcon
  showWorker: boolean
  focusableWorker?: boolean
}) {
  return (
    <span class={styles.entryIcons}>
      <Icon
        icon={props.icon}
        size="sm"
        aria-hidden="true"
        class={props.entry.kind === 'group' ? artifactGroupFolderIcon : ''}
      />
      <Show when={props.showWorker}>
        <Tooltip text={props.entry.workerName || props.entry.workerId} ariaLabel>
          <span
            class={styles.entryWorkerIcon}
            role="img"
            tabIndex={props.focusableWorker ? 0 : undefined}
            data-artifact-row-action={props.focusableWorker ? 'worker' : undefined}
          >
            <WorkerIcon workerId={props.entry.workerId} size="xs" />
          </span>
        </Tooltip>
      </Show>
    </span>
  )
}
