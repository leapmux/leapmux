import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'vitest'
import { expectPDFBytes } from '../helpers/pdfPathProof'
import { readKimiPDFToolResult } from './pdfToolResult'

describe('readKimiPDFToolResult', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'

  function chatRequest(content: unknown): MockModelRequestRecord {
    return {
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      body: {
        messages: [
          {
            role: 'tool',
            tool_call_id: callId,
            content,
          },
        ],
      },
    }
  }

  it('allows the Kimi elapsed-time header and rejects native failure text', async () => {
    const header = 'Wall time: 0.134 seconds\n'
    const outcome = await readKimiPDFToolResult(chatRequest(`${header}${output}\n`), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    const failure = await readKimiPDFToolResult(chatRequest(`${header}<system>ERROR: Tool execution failed.</system>\n${output}`), callId)
    expect(() => expectPDFBytes(read, { callId, ...failure })).toThrow('one complete canonical PDF payload')
  })
})
