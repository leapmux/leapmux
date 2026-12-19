import { exerciseLiveChildTranscript } from '../helpers/liveChildTranscript'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { hermesTest } from '../hermes-fixtures'
import { answerChildReports, waitForChildReports } from './childScenario'

hermesTest('shows a real child file result while its native model reply remains open', async ({ native }) => {
  const childTask = 'HERMESLIVECHILD read the supplied live file.'
  await answerChildReports(native)
  await exerciseLiveChildTranscript(native, {
    childWhen: { user: childTask },
    childTask,
    parentTask: 'Create the scripted live native child.',
    toolProof: {
      read: { workingDir: (await currentNativeAgent(native)).workingDir },
    },
    afterComplete: () => waitForChildReports(native),
  })
})
