import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'vitest'
import { expectPDFBytes } from '../helpers/pdfPathProof'
import { readMusePDFToolResult } from './pdfToolResult'

describe('readMusePDFToolResult', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'

  function responsesRequest(value: unknown): MockModelRequestRecord {
    return {
      protocol: 'openai-responses',
      path: '/responses',
      body: {
        input: [
          { type: 'function_call_output', call_id: callId, output: value },
        ],
      },
    }
  }

  it('requires completed, untruncated Muse output and removes its exact Node color warning', async () => {
    const warning = '(node:42743) Warning: The \'NO_COLOR\' env is ignored due to the \'FORCE_COLOR\' env being set.\n'
      + '(Use `node --trace-warnings ...` to show where the warning was created)\n'
    const result = {
      exit_code: 0,
      terminal_status: 'completed',
      truncated: false,
      output: `${output}\n${warning}`,
    }
    const outcome = await readMusePDFToolResult(responsesRequest(JSON.stringify(result)), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const change of [
      { exit_code: 5 },
      { terminal_status: 'running' },
      { truncated: true },
      { truncated: undefined },
    ]) {
      const response = responsesRequest(JSON.stringify({
        ...result,
        ...change,
      }))
      expect(() => readMusePDFToolResult(response, callId)).toThrow('complete with exit code zero')
    }
    const response = responsesRequest(JSON.stringify({ ...result, output: `${output}\nunknown stderr\n` }))
    const unexpected = await readMusePDFToolResult(response, callId)
    expect(() => expectPDFBytes(read, { callId, ...unexpected })).toThrow('one complete canonical PDF payload')
  })
})
