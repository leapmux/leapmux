/**
 * A completed native Muse compaction draws a notice row that survives a reload.
 *
 * The private settings declare a config model catalog with context limits, so
 * the host's compaction thresholds resolve: /compact starts the native
 * summarizer, whose generate_summary answer becomes the compacted context.
 */
import { expectCompactionNoticeAfterReload } from '../helpers/compaction'
import { exerciseNativeCompaction } from '../helpers/manualCompaction'
import { museTest } from '../muse-fixtures'
import { museCompactionSummaryStep, museSummarizerMatcher } from './compactionScenario.muse'

museTest('draws and keeps the native notice after a manual compaction', async ({ native }) => {
  // The seed responses report the default usage, which stays below the soft threshold.
  // Manual compaction runs without an earlier automatic summary (compactionScenario.muse.ts).
  await exerciseNativeCompaction(native, {
    summary: {
      route: 'rule',
      when: museSummarizerMatcher,
      respond: museCompactionSummaryStep(),
    },
  })
  await expectCompactionNoticeAfterReload(native.page)
})
