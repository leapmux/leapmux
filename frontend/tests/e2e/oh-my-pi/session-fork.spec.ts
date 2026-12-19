import { forkTests } from '../helpers/forkDirectory'
import { ohMyPiTest } from '../ohmypi-fixtures'

for (const { title, run } of forkTests('oh-my-pi')) {
  ohMyPiTest(title, async ({ native }) => run(native))
}
