import { exerciseChildInterrupt } from '../helpers/subagentRegistry'
import { applyPermissionPreset } from '../helpers/ui'
import { ohMyPiTest } from '../ohmypi-fixtures'
import { ohMyPiHeldChild } from './childScenario'

// omp 19.6.0 runs each child of the bundled task agent as a background job, so the `task` call returns at once and the
// parent answers before the stop. The notice of the stopped child then runs the parent's last turn.
ohMyPiTest('interrupts the native child without stopping its parent', async ({ native }) => {
  await applyPermissionPreset(native.page, 'bypass')
  await exerciseChildInterrupt(native, {
    ...ohMyPiHeldChild(),
    finalStatus: 'stopped',
    rootTurnsBeforeStop: [
      { text: 'The subagent counts in the background.' },
    ],
  })
})
