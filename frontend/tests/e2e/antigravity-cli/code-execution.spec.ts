import { antigravityTest } from '../antigravity-fixtures'
import { exerciseNativeCodeExecution, nativeCodeExecutionSchema } from '../helpers/nativeCodeExecution'
import { bypassToolRequests } from './scenarios'

/**
 * Antigravity runs a Python script that the model writes through run_workflow, and returns what the script prints, or
 * the error that stopped it. Bypass answers the permission that a workflow script asks for to run unsandboxed.
 *
 * A collapsed result row shows the output, so the spec does not expand the row. For a script that prints one line,
 * agy 1.5.32 returns three lines: the verdict, `Output:`, and the printed line. The error of a failed script is the
 * first line of its result.
 */
antigravityTest('runs a native Python workflow script and keeps its output and its error after a reload', async ({ native }) => {
  await exerciseNativeCodeExecution(native, {
    prepare: () => bypassToolRequests(native),
    scripts: marker => [
      {
        label: 'output',
        source: `print(${JSON.stringify(marker)} + str(40 + 2))`,
        expected: `${marker}42`,
        failed: false,
      },
      {
        label: 'failure',
        source: `raise RuntimeError(${JSON.stringify(marker)} + str(70 + 7))`,
        expected: `${marker}77`,
        failed: true,
      },
    ],
    catalogProof: (request) => { nativeCodeExecutionSchema(request, 'run_workflow', { Script: 'string' }) },
  })
})
