import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'vitest'
import { expectPDFBytes } from '../helpers/pdfPathProof'
import { readClinePDFToolResult } from './pdfToolResult'

describe('readClinePDFToolResult', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'
  const command = `node -e '…' '/repo/doc.pdf'`

  function chatRequest(content: unknown, fields = {}): MockModelRequestRecord {
    return {
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      body: {
        messages: [
          {
            role: 'assistant',
            tool_calls: [
              {
                id: callId,
                type: 'function',
                function: {
                  name: 'execute_command',
                  arguments: JSON.stringify({
                    commands: [command],
                  }),
                },
              },
            ],
          },
          {
            role: 'tool',
            tool_call_id: callId,
            content,
            ...fields,
          },
        ],
      },
    }
  }

  it('requires one successful Cline result and checks the outer tool record', async () => {
    const result = { query: command, result: `${output}\n`, success: true }
    const request = chatRequest(JSON.stringify([result]))
    expect(expectPDFBytes(read, {
      callId,
      ...await readClinePDFToolResult(request, callId),
    })).toEqual(read.bytes)
    for (const results of [
      [
        { ...result, success: false },
      ],
      [
        { query: command, result: output },
      ],
      [
        { ...result, error: 'Command exited with code 3' },
      ],
      [result, result],
    ]) {
      expect(() => readClinePDFToolResult(chatRequest(JSON.stringify(results)), callId)).toThrow('one successful command result')
    }
    expect(() => readClinePDFToolResult(chatRequest(JSON.stringify([result]), { truncated: true }), callId)).toThrow('truncated result')
  })
})
