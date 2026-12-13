import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'vitest'
import { expectPDFBytes } from '../helpers/pdfPathProof'
import { readDiracPDFToolResult } from './pdfToolResult'

describe('readDiracPDFToolResult', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'
  const command = `node -e '…' '/repo/doc.pdf'`

  function chatRequest(content: unknown): MockModelRequestRecord {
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
          },
        ],
      },
    }
  }

  it('checks the exact Dirac command and its success line before extracting the output', async () => {
    const header = `--- Output for '${command}' ---\nCommand executed successfully (exit code 0).\nOutput:\n`
    const outcome = await readDiracPDFToolResult(chatRequest(header + output), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const change of [
      header.replace('exit code 0', 'exit code 7'),
      header.replace(command, 'different command'),
      `unexpected preface\n${header}`,
      '',
    ]) {
      expect(() => readDiracPDFToolResult(chatRequest(change + output), callId)).toThrow('exact command with exit code zero')
    }
  })
})
