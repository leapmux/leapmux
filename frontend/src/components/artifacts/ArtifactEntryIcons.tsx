import type { LucideIcon } from 'lucide-solid'
import type { ArtifactCatalogEntry } from './artifactCatalog'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { inlineFlex } from '~/styles/shared.css'
import { artifactGroupFolderIcon } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

export function ArtifactEntryIcons(props: {
  entry: ArtifactCatalogEntry
  icon: LucideIcon
  showWorker: boolean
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
          <span class={inlineFlex} role="img">
            <WorkerIcon workerId={props.entry.workerId} size="xs" />
          </span>
        </Tooltip>
      </Show>
    </span>
  )
}
