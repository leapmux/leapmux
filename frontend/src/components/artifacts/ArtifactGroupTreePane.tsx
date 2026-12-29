import type { JSX } from 'solid-js'
import type { ArtifactGroupTreeProps } from './ArtifactGroupTree'
import Folder from 'lucide-solid/icons/folder'
import PanelLeft from 'lucide-solid/icons/panel-left'
import { Show } from 'solid-js'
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
  const drag = useWindowPointerDrag()
  const width = () => Math.min(props.width, props.widthLimit ?? MAX_TREE_WIDTH)
  const saveTreeWidth = (next: number) => void localStorageSet(KEY_ARTIFACT_GROUP_TREE_WIDTH, next)

  function startResize(event: PointerEvent) {
    event.preventDefault()
    const startX = event.clientX
    const startWidth = width()
    let latest = props.width
    drag.start({
      onMove: (move) => {
        if (props.widthLimit === undefined)
          return
        const next = clamp(startWidth + move.clientX - startX, MIN_TREE_WIDTH, props.widthLimit)
        if (next !== width()) {
          latest = next
          props.onWidthChange(next)
        }
      },
      onUp: () => saveTreeWidth(latest),
      coalesce: true,
    })
  }

  function resizeByKey(event: KeyboardEvent) {
    if (props.widthLimit === undefined)
      return
    const raw = {
      ArrowLeft: width() - TREE_WIDTH_STEP,
      ArrowRight: width() + TREE_WIDTH_STEP,
      Home: MIN_TREE_WIDTH,
      End: props.widthLimit,
    }[event.key]
    if (raw === undefined || event.altKey || event.ctrlKey || event.metaKey)
      return
    event.preventDefault()
    const next = clamp(raw, MIN_TREE_WIDTH, props.widthLimit)
    if (next !== width()) {
      props.onWidthChange(next)
      saveTreeWidth(next)
    }
  }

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
      <Show when={props.widthLimit !== undefined}>
        <div
          class={styles.treeResizer}
          role="separator"
          tabIndex={0}
          aria-orientation="vertical"
          aria-label="Width of the contents"
          aria-valuemin={MIN_TREE_WIDTH}
          aria-valuemax={props.widthLimit}
          aria-valuenow={Math.round(width())}
          onPointerDown={startResize}
          onKeyDown={resizeByKey}
        />
      </Show>
    </>
  )
}
