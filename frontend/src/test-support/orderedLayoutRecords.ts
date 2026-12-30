import { create } from '@bufbuild/protobuf'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { LayoutRecordsSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'

export function orderedLayoutRecords(order: readonly number[], moveTab = false) {
  const x = { tab: { tabId: 'x', tabType: TabType.FILE }, position: 'nb', createdRev: 9007199254740993n, displayMode: 0 }
  const y = { tab: { tabId: 'y', tabType: TabType.FILE }, position: 'nc', createdRev: 9007199254740995n, displayMode: 0 }
  const groups = [{
    workspaceId: 'workspace',
    tileId: 'left',
    workerId: 'worker-1',
    sharedPrefixLengths: moveTab ? [0] : [0, 1],
    tabs: moveTab ? [x] : [x, { ...y, position: 'c' }],
  }]
  if (moveTab) {
    groups.push({
      workspaceId: 'workspace',
      tileId: 'right',
      workerId: 'worker-1',
      sharedPrefixLengths: [0],
      tabs: [y],
    })
  }
  return create(LayoutRecordsSchema, {
    workspaces: [{
      workspaceId: 'workspace',
      rootNodeId: 'root',
      locationsArranged: true,
      locationRanks: order.map(id => ({ workerId: `worker-${id}`, locationId: new Uint8Array(32).fill(id) })),
    }],
    nodes: [
      { nodeId: 'root', workspaceId: 'workspace', kind: NodeKind.SPLIT, direction: SplitDirection.HORIZONTAL, ratios: [0.5, 0.5] },
      { nodeId: 'left', workspaceId: 'workspace', kind: NodeKind.LEAF, parentId: 'root', position: 'a' },
      { nodeId: 'right', workspaceId: 'workspace', kind: NodeKind.LEAF, parentId: 'root', position: 'b' },
    ],
    groups,
  })
}
