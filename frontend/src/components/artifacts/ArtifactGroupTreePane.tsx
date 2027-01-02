import type { JSX } from 'solid-js'
import type { ArtifactGroupTreeProps } from './ArtifactGroupTree'
import Folder from 'lucide-solid/icons/folder'
import PanelLeft from 'lucide-solid/icons/panel-left'
import { Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PaneSplitter } from '~/components/common/PaneSplitter'
import { KEY_ARTIFACT_GROUP_TREE_WIDTH, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { clamp } from '~/lib/clamp'
import { groupCountsLabel } from './artifactGroupData'
import * as styles from './artifactGroupTab.css'
import { ArtifactGroupTree } from './ArtifactGroupTree'
import { artifactGroupFolderIcon } from './artifacts.css'

const MIN_TREE_WIDTH = 180
const MAX_TREE_WIDTH = 480
const DEFAULT_TREE_WIDTH = 240
const MIN_DETAIL_WIDTH = 320

/** Stack the contents above the viewer when the two panes cannot fit side by side. */
export function groupTreeWidthLimit(groupWidth: number): number | undefined {
  const available = groupWidth - MIN_DETAIL_WIDTH
  return available < MIN_TREE_WIDTH ? undefined : Math.min(MAX_TREE_WIDTH, available)
}

export function readArtifactGroupTreeWidth(): number {
  const saved = localStorageGet<unknown>(KEY_ARTIFACT_GROUP_TREE_WIDTH)
  return typeof saved === 'number' && Number.isFinite(saved)
    ? clamp(saved, MIN_TREE_WIDTH, MAX_TREE_WIDTH)
    : DEFAULT_TREE_WIDTH
}

export interface ArtifactGroupTreePaneProps extends ArtifactGroupTreeProps {
  width: number
  widthLimit: number | undefined
  onWidthChange: (width: number) => void
  treeRef: (element: HTMLElement) => void
  onHide: () => void
}

/** The contents pane and its width splitter when the viewer sits beside it. */
export function ArtifactGroupTreePane(props: ArtifactGroupTreePaneProps): JSX.Element {
  const width = () => Math.min(props.width, props.widthLimit ?? MAX_TREE_WIDTH)
  const saveTreeWidth = (next: number) => void localStorageSet(KEY_ARTIFACT_GROUP_TREE_WIDTH, next)

  return (
    <>
      <div class={styles.treePane} style={{ width: props.widthLimit === undefined ? '100%' : `${width()}px` }}>
        <div class={styles.treeHeader}>
          <span class={styles.treeTitle}>
            <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
            <ClippedText text={props.group.title} />
          </span>
          <IconButton icon={PanelLeft} size="md" title="Hide Contents" onClick={() => props.onHide()} />
        </div>
        <p class={styles.treeMeta}>{groupCountsLabel(props.group.itemCount, props.group.subgroupCount)}</p>
        <div ref={element => props.treeRef(element)} class={styles.treeBody}>
          <ArtifactGroupTree
            group={props.group}
            nodes={props.nodes}
            selection={props.selection}
            expanded={props.expanded}
            onExpandedChange={props.onExpandedChange}
            onSelectFolder={props.onSelectFolder}
            onSelectLeaf={props.onSelectLeaf}
            onOpenGroupInTab={props.onOpenGroupInTab}
          />
        </div>
      </div>
      <Show when={props.widthLimit}>
        {limit => (
          <PaneSplitter
            aria-label="Width of the contents"
            width={width()}
            min={MIN_TREE_WIDTH}
            max={limit()}
            onWidthChange={next => props.onWidthChange(next)}
            onCommit={saveTreeWidth}
          />
        )}
      </Show>
    </>
  )
}
