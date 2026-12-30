import type { RenderTree, WorkspaceProjection } from '~/lib/layout'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'

export function tabDestinations(workspace: WorkspaceProjection, sourceId: string, title: (id: string) => string | undefined) {
  const targets: { tileId: string, label: string, detail: string }[] = []
  function visit(tree: RenderTree, prefix: string) {
    if (tree.kind === NodeKind.LEAF) {
      if (tree.nodeId !== sourceId)
        targets.push({ tileId: tree.nodeId, label: prefix || 'Main tile', detail: title(tree.nodeId) || 'Empty' })
      return
    }
    const verticalDivider = tree.direction === SplitDirection.VERTICAL
    tree.children.forEach((child, index) => {
      const part = tree.kind === NodeKind.GRID
        ? `Row ${Math.floor(index / tree.cols) + 1}, column ${index % tree.cols + 1}`
        : tree.children.length !== 2
          ? `Tile ${index + 1}`
          : verticalDivider
            ? index ? 'Right tile' : 'Left tile'
            : index ? 'Bottom tile' : 'Top tile'
      visit(child, prefix ? `${prefix} · ${part}` : part)
    })
  }
  visit(workspace.mainTree, '')
  workspace.floatingWindows.forEach((window, i) => visit(window.innerTree, `Floating window ${i + 1}`))
  return targets
}
