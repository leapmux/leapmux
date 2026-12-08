import type { OpBatch } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabRecordSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { installTestBridge } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { commitTabTopology } from './tabCloseTopology'

const mockShowWarnToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({
  showInfoToast: vi.fn(),
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
}))

describe('commitTabTopology', () => {
  // The local cleanup of a native view runs after the Hub committed the close.
  // Nothing awaits its promise but the caller that reads `results`, so a throw
  // there must become the warning that an ordinary close's failure shows, not
  // an unhandled rejection.
  it('warns, and resolves undefined, when the local cleanup of a native view throws', async () => {
    await createRoot(async (dispose) => {
      try {
        const harness = installTestBridge({ rootTileId: 'tile-1' })
        const stores = createTestTabStores(harness.workspaceId)
        getCRDTBridge()!.commit = vi.fn(async (_batch: OpBatch) => ({ kind: 'committed' as const }))
        const failure = new Error('the agent store is gone')
        const tab = {
          type: TabType.AGENT,
          id: 'native-1',
          workspaceId: harness.workspaceId,
          tileId: 'tile-1',
          title: 'Native view',
        } as Tab
        const unhandled = vi.fn()
        process.on('unhandledRejection', unhandled)
        try {
          const outcome = await commitTabTopology({
            view: stores.view,
            layoutStore: stores.layoutStore,
            retireAgentTabLocally: () => {
              throw failure
            },
            ownerWorkspaceFor: () => harness.workspaceId,
            migrateFocusAfterTabClose: vi.fn(),
            closeTabWithAction: vi.fn(),
          }, {
            ordinary: [],
            native: [
              create(TabRecordSchema, { tabId: 'native-1', tabType: TabType.AGENT }),
            ],
            plans: [],
          }, [tab])

          expect(outcome.status).toBe('committed')
          if (outcome.status !== 'committed')
            return
          await expect(outcome.results.get('native-1')).resolves.toBeUndefined()
          expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Closed Native view, but cleanup could not finish.', failure)
          await new Promise(resolve => setTimeout(resolve, 0))
          expect(unhandled).not.toHaveBeenCalled()
        }
        finally {
          process.off('unhandledRejection', unhandled)
        }
      }
      finally {
        dispose()
      }
    })
  })
})
