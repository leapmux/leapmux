import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { compactionNoticeRows, expectCompactionNoticeAfterReload } from '../helpers/compaction'
import { chatScrollContainer, waitForAgentIdle } from '../helpers/ui'
import { exerciseDevinCompaction, exerciseFailedDevinCompaction } from './compactionScenario'

devinTest('retains the completed native compaction status after reload', async ({ native }) => {
  await exerciseDevinCompaction(native)
  await expectCompactionNoticeAfterReload(native.page)
})

devinTest('states a failed native compaction after reload', async ({ native }) => {
  await exerciseFailedDevinCompaction(native)
  for (const reload of [false, true]) {
    if (reload) {
      await native.page.reload()
      await waitForAgentIdle(native.page)
    }
    await expect(chatScrollContainer(native.page).getByText(/compaction failed/i).filter({ visible: true }).first()).toBeVisible()
    await expect(compactionNoticeRows(native.page)).toHaveCount(0)
  }
})
