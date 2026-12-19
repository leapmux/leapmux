import { devinTest } from '../devin-fixtures'
import { exerciseLiveChildTranscript } from '../helpers/liveChildTranscript'
import { expectRowBecomesFinal } from '../helpers/subagentRegistry'
import { allowDevinSubagents, DEVIN_CHILD } from './childScenario'

const TASK = 'Read the assigned file for the live Devin child, then report its marker.'

// Devin sends the updates of a subagent on the session of the main agent, with the subagent that owns each one.
devinTest('shows the child tool result before its final answer', async ({ native, authenticatedDevinWorkspace }) => {
  await allowDevinSubagents(native)
  const child = await exerciseLiveChildTranscript(native, {
    childWhen: DEVIN_CHILD.childTask(TASK),
    childTask: TASK,
    parentTask: 'Start one subagent that reads the child note.',
    toolProof: {
      read: { workingDir: authenticatedDevinWorkspace.workingDir },
    },
  })
  await expectRowBecomesFinal(native.page, child.row)
})
