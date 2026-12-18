import { expect } from '@playwright/test'
import { compactionIndicator, expectCompactionNoticeAfterReload, expectNoLiveCompaction } from '../helpers/compaction'
import { hermesTest } from '../hermes-fixtures'
import { exerciseAutomaticCompaction, exerciseHermesCompaction } from './compactionScenarios'

hermesTest('shows the completed native compaction boundary and keeps it after reload', async ({ native }) => {
  await exerciseHermesCompaction(native, {
    summaryGate: 'hermes-manual-summary',
    onHeld: async () => { await expect(compactionIndicator(native.page)).toBeVisible() },
  })
  await expectCompactionNoticeAfterReload(native.page, { count: 1, divider: true })
  await expectNoLiveCompaction(native.page)
})

for (const moment of ['before a turn', 'inside a turn'] as const) {
  hermesTest(`shows the compaction that Hermes starts by itself ${moment}`, async ({ native }) => {
    await exerciseAutomaticCompaction(native, moment)
    await expectCompactionNoticeAfterReload(native.page, { count: 1, divider: true })
    await expectNoLiveCompaction(native.page)
  })
}
