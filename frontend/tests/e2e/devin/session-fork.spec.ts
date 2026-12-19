import { devinTest } from '../devin-fixtures'
import { forkTests } from '../helpers/forkDirectory'

for (const { title, run } of forkTests('devin')) {
  devinTest(title, async ({ native }) => run(native))
}
