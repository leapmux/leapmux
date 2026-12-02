import { antigravityTest } from '../antigravity-fixtures'
import { exerciseNativeCodeExecution, nativeCodeExecutionSchema } from '../helpers/nativeCodeExecution'
import { expandNativeResultView } from '../helpers/nativeResultView'
import { chooseSettingsOption, toolCallRow, waitForSettingsIdle } from '../helpers/ui'

/**
 * Antigravity runs a Python script that the model writes through run_workflow, and returns what the script prints, or
 * the error that stopped it. Bypass answers the permission that a workflow script asks for to run unsandboxed.
 */
antigravityTest('runs a native Python workflow script and keeps its output and its error after a reload', async ({ native }) => {
  await exerciseNativeCodeExecution(native, {
    prepare: async () => {
      await chooseSettingsOption(native.page, 'permissionMode-bypass')
      await waitForSettingsIdle(native.page)
    },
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
    // The result states its start, its end and its verdict before the output, so the output is past the lines that a
    // collapsed row shows.
    prepareResultView: rowId => expandNativeResultView(toolCallRow(native.page, rowId)),
  })
})
