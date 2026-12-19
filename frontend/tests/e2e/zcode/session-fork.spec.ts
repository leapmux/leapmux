import { forkTests } from '../helpers/forkDirectory'
import { zcodeTest } from '../zcode-fixtures'

for (const { title, run } of forkTests('zcode')) {
  zcodeTest(title, async ({ native }) => run(native))
}
