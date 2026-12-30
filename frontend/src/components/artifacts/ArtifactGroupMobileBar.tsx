import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode } from './artifactGroupData'
import type { ArtifactGroupSelection } from './artifactGroupTreeState'
import type { ArtifactStepping } from './ArtifactStepping'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { ArtifactGroupNode, ArtifactGroupSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Folder from 'lucide-solid/icons/folder'
import { createMemo, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import * as viewerStyles from '~/components/common/ViewerHeader.css'
import { fieldTriggerChevron, fullWidthFieldTrigger } from '~/styles/shared.css'
import { groupEntryName, isArtifactGroupFolder, isArtifactGroupLeaf } from './artifactGroupData'
import * as styles from './artifactGroupTab.css'
import {
  findLeaf,
  folderNodeKey,
  leafArtifactId,
  leafNodeKey,
  parseArtifactGroupNodeKey,
  selectionNodeKey,
} from './artifactGroupTreeState'
import { artifactKindIcon } from './artifactKind'
import { artifactActionOutline, artifactGroupFolderIcon } from './artifacts.css'

export interface ArtifactGroupHeaderAction {
  label: string
  /** Short visible label rendered beside the icon on desktop headers, matching `ArtifactTabView`. */
  textLabel?: string
  icon: LucideIcon
  visible: () => boolean
  busy?: () => boolean
  onClick: () => void
}

export interface ArtifactGroupMobileBarProps {
  group: ArtifactGroupSummary
  nodes: readonly ArtifactGroupNode[]
  selection: ArtifactGroupSelection
  shownFolders: readonly ArtifactGroupFolderNode[] | undefined
  stepping: ArtifactStepping | undefined
  actions: readonly ArtifactGroupHeaderAction[]
  onSelectFolder: (groupId: string) => void
  onSelectLeaf: (leaf: ArtifactGroupLeafNode) => void
}

/** Compact top bar and flat entry picker shown instead of the desktop contents tree on narrow screens. */
export function ArtifactGroupMobileBar(props: ArtifactGroupMobileBarProps): JSX.Element {
  /** The path below the group of this tab, such as "desktop / step-1.png". */
  const pathLabel = (relativePath: string) => {
    const own = props.group.relativePath
    return (own
      ? relativePath.slice(own.length + 1)
      : relativePath).split('/').join(' / ')
  }

  const pickerOptions = createMemo<SelectMenuOption[]>(() => {
    const options: SelectMenuOption[] = [{
      value: folderNodeKey(props.group.groupId),
      label: 'Overview',
      leading: () => <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />,
      detail: { text: () => String(props.group.itemCount) },
    }]
    const add = (entries: readonly ArtifactGroupNode[]) => {
      for (const node of entries) {
        if (isArtifactGroupFolder(node)) {
          options.push({
            value: folderNodeKey(node.entry.value.groupId),
            label: pathLabel(node.relativePath),
            leading: () => <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />,
            detail: { text: () => String(node.entry.value.itemCount) },
          })
          add(node.children)
        }
        else if (isArtifactGroupLeaf(node)) {
          const revision = node.entry.value.latest?.revision
          options.push({
            value: leafNodeKey(leafArtifactId(node)),
            label: pathLabel(node.relativePath),
            leading: () => <Icon icon={artifactKindIcon(revision?.kind ?? 0)} size="sm" class={styles.entryIcon} />,
            detail: { text: () => `v${revision?.ordinal ?? 0}` },
          })
        }
      }
    }
    add(props.nodes)
    return options
  })

  function pick(value: string) {
    const parsed = parseArtifactGroupNodeKey(value)
    if (!parsed)
      return
    if (parsed.kind === 'folder') {
      props.onSelectFolder(parsed.groupId)
      return
    }
    const leaf = findLeaf(props.nodes, parsed.artifactId)
    if (leaf)
      props.onSelectLeaf(leaf)
  }

  const mobilePosition = () => {
    const place = props.stepping
    const path = [props.group.title, ...(props.shownFolders ?? []).map(folder => groupEntryName(folder.relativePath))].join(' › ')
    return place
      ? `${path} (${place.index + 1} of ${place.total})`
      : path
  }

  return (
    <div class={styles.mobileBar}>
      <SelectMenu
        variant="field"
        ariaLabel="Contents"
        value={selectionNodeKey(props.selection)}
        options={pickerOptions()}
        emptyLabel="This group has no artifacts."
        onChange={pick}
        data-testid="artifact-group-picker"
        trigger={trigger => (
          <button type="button" class={fullWidthFieldTrigger} {...trigger}>
            <span class={styles.mobileTrigger}>
              <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
              <ClippedText text={props.shownFolders !== undefined
                ? pathLabel(props.selection.relativePath)
                : 'Overview'}
              />
            </span>
            <Icon icon={ChevronDown} size="xs" class={fieldTriggerChevron} aria-hidden="true" />
          </button>
        )}
      />
      <div class={styles.mobileBarRow}>
        <ClippedText text={mobilePosition()} />
        <Show
          when={props.stepping}
          fallback={(
            <span class={viewerStyles.controls}>
              <For each={props.actions}>
                {action => (
                  <Show when={action.visible()}>
                    <IconButton
                      icon={action.icon}
                      size="lg"
                      title={action.label}
                      state={action.busy?.()
                        ? IconButtonState.Loading
                        : IconButtonState.Enabled}
                      onClick={action.onClick}
                    />
                  </Show>
                )}
              </For>
            </span>
          )}
        >
          {place => (
            <span class={viewerStyles.controls}>
              <Tooltip text="Previous Item" ariaLabel>
                <button type="button" class={artifactActionOutline} disabled={!place().hasPrev} onClick={() => place().onSelect(place().index - 1)}>Prev</button>
              </Tooltip>
              <Tooltip text="Next Item" ariaLabel>
                <button type="button" class={artifactActionOutline} disabled={!place().hasNext} onClick={() => place().onSelect(place().index + 1)}>Next</button>
              </Tooltip>
            </span>
          )}
        </Show>
      </div>
    </div>
  )
}
