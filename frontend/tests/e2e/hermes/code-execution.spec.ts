import { HERMES_TOOL } from '../../../src/generated/contracts/hermes-protocol'
import { exerciseNativeCodeExecution, nativeCodeExecutionSchema } from '../helpers/nativeCodeExecution'
import { expandNativeResultView } from '../helpers/nativeResultView'
import { toolCallRow } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('runs actual native Python source and keeps its computed output and failure after reload', async ({ native }) => {
  await exerciseNativeCodeExecution(native, {
    // A failure prints a Python traceback, and its message is the last line. A result view shows its first rows only.
    prepareResultView: async (rowId) => {
      if (rowId.endsWith('-1'))
        await expandNativeResultView(toolCallRow(native.page, rowId))
    },
    scripts: marker => [
      {
        label: 'computed',
        source: `print(${JSON.stringify(marker)} + str(21 * 2))`,
        expected: `${marker}42`,
        failed: false,
      },
      {
        label: 'failed',
        source: `raise ValueError(${JSON.stringify(marker)} + str(4 + 3))`,
        expected: `${marker}7`,
        failed: true,
      },
    ],
    catalogProof: (request) => { nativeCodeExecutionSchema(request, HERMES_TOOL.ExecuteCode, { code: 'string' }) },
  })
})
