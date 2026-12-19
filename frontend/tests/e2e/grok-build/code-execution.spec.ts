import { grokTest } from '../grok-fixtures'
import { exerciseNativeCodeExecution, nativeCodeExecutionSchema } from '../helpers/nativeCodeExecution'
import { expandNativeResultView } from '../helpers/nativeResultView'
import { toolCallRow } from '../helpers/ui'

/**
 * Grok Build 2.0 runs one JavaScript cell through its `Execute` tool, in the session's sandboxed realm. The result
 * states the verdict, the wall time, and what the cell printed, then its final value. A cell that throws fails the
 * call, and its result ends with the error, on the fifth line.
 */
grokTest('runs native JavaScript cells and keeps their computed output and their error after a reload', async ({ native }) => {
  await exerciseNativeCodeExecution(native, {
    // A result view shows its first rows only, and the error of a failed cell comes after them.
    prepareResultView: async (rowId) => {
      if (rowId.endsWith('-1'))
        await expandNativeResultView(toolCallRow(native.page, rowId))
    },
    scripts: marker => [
      {
        label: 'output',
        source: `console.log(${JSON.stringify(marker)} + (40 + 2))`,
        expected: `${marker}42`,
        failed: false,
      },
      {
        label: 'error',
        source: `throw new Error(${JSON.stringify(marker)} + (70 + 7))`,
        expected: `${marker}77`,
        failed: true,
      },
    ],
    catalogProof: (request) => { nativeCodeExecutionSchema(request, 'Execute', { code: 'string', background: 'boolean' }) },
  })
})
