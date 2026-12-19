import { devinTest } from '../devin-fixtures'
import { exerciseChildInterrupt, HELD_CHILD_TASK } from '../helpers/subagentRegistry'
import { allowDevinSubagents, DEVIN_CHILD } from './childScenario'

devinTest('interrupts the native subagent without stopping its parent', async ({ native }) => {
  await allowDevinSubagents(native)
  await exerciseChildInterrupt(native, {
    childTurn: DEVIN_CHILD.childTask(HELD_CHILD_TASK),
  })
})
