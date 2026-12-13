import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'vitest'
import { expectPDFBytes } from '../helpers/pdfPathProof'
import { readJuniePDFToolResult } from './pdfToolResult'

describe('readJuniePDFToolResult', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'
  const textBlock = (text: string) => [
    { type: 'text', text },
  ]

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

  it('checks Junie command status and removes only its native metadata', async () => {
    const text = `Command finished with exit code 0.\nCommand output:\n${output}\n\n`
      + '<terminal_status>\nCurrent directory: /repo\nScratch directory for temporary files, wiped at session end: /tmp/junie\n</terminal_status>\n\n'
      + '<language_detection>\nUser\'s language detected: en.\n## RESPONSE FORMAT (additional instructions):\n'
      + '  - All assistant free-form text, such as thoughts, analysis, planning, questions, or answers must be written in [en] language.\n</language_detection>\n'
    const outcome = await readJuniePDFToolResult(chatRequest(textBlock(text)), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const change of [
      text.replace('exit code 0', 'exit code 7'),
      text.replace('<terminal_status>', 'unexpected metadata'),
      `${text}unexpected trailing content\n`,
      `${text}\n`,
    ]) {
      expect(() => readJuniePDFToolResult(chatRequest(textBlock(change)), callId)).toThrow('one complete command result')
    }
    expect(() => readJuniePDFToolResult(chatRequest([
      ...textBlock(text),
      ...textBlock(text),
    ]), callId)).toThrow('one complete command result')
  })
})
