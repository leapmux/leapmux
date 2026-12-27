import type { JSX } from 'solid-js'
import type { ArtifactGroupTreeProps } from './ArtifactGroupTree'
import Folder from 'lucide-solid/icons/folder'
import PanelLeft from 'lucide-solid/icons/panel-left'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { useWindowPointerDrag } from '~/components/shell/windowPointerDrag'
import { KEY_ARTIFACT_GROUP_TREE_WIDTH, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { clamp } from '~/lib/clamp'
import { groupCountsLabel } from './artifactGroupData'
import * as styles from './artifactGroupTab.css'
import { ArtifactGroupTree } from './ArtifactGroupTree'
import { artifactGroupFolderIcon } from './artifacts.css'

const MIN_TREE_WIDTH = 180
const MAX_TREE_WIDTH = 480
const DEFAULT_TREE_WIDTH = 240
const TREE_WIDTH_STEP = 16

export function readArtifactGroupTreeWidth(): number {
  const saved = localStorageGet<unknown>(KEY_ARTIFACT_GROUP_TREE_WIDTH)
  return typeof saved === 'number' && Number.isFinite(saved)
    ? clamp(saved, MIN_TREE_WIDTH, MAX_TREE_WIDTH)
    : DEFAULT_TREE_WIDTH
}

export interface ArtifactGroupTreePaneProps extends ArtifactGroupTreeProps {
  width: number
  onWidthChange: (width: number) => void
  treeRef: (element: HTMLElement) => void
  onHide: () => void
}

/** Desktop left-hand contents pane and draggable width splitter of an Artifact Group tab. */
export function ArtifactGroupTreePane(props: ArtifactGroupTreePaneProps): JSX.Element {
  const drag = useWindowPointerDrag()
  const saveTreeWidth = (next: number) => void localStorageSet(KEY_ARTIFACT_GROUP_TREE_WIDTH, next)

  function startResize(event: PointerEvent) {
    event.preventDefault()
    const startX = event.clientX
    const startWidth = props.width
    let latest = startWidth
    drag.start({
      onMove: (move) => {
        latest = clamp(startWidth + move.clientX - startX, MIN_TREE_WIDTH, MAX_TREE_WIDTH)
        props.onWidthChange(latest)
      },
      onUp: () => saveTreeWidth(latest),
      coalesce: true,
    })
  }

  function resizeByKey(event: KeyboardEvent) {
    const raw = {
      ArrowLeft: props.width - TREE_WIDTH_STEP,
      ArrowRight: props.width + TREE_WIDTH_STEP,
      Home: MIN_TREE_WIDTH,
      End: MAX_TREE_WIDTH,
    }[event.key]
    if (raw === undefined || event.altKey || event.ctrlKey || event.metaKey)
      return
    event.preventDefault()
    const next = clamp(raw, MIN_TREE_WIDTH, MAX_TREE_WIDTH)
    props.onWidthChange(next)
    saveTreeWidth(next)
  }

  return (
    <>
      <div class={styles.treePane} style={{ width: `${props.width}px` }}>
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
      <div
        class={styles.treeResizer}
        role="separator"
        tabIndex={0}
        aria-orientation="vertical"
        aria-label="Width of the contents"
        aria-valuemin={MIN_TREE_WIDTH}
        aria-valuemax={MAX_TREE_WIDTH}
        aria-valuenow={Math.round(props.width)}
        onPointerDown={startResize}
        onKeyDown={resizeByKey}
      />
    </>
  )
}
