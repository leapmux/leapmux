import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { Buffer } from 'node:buffer'
import { describe, expect, it } from 'vitest'
import { expectPDFBytes } from '../helpers/pdfPathProof'
import { OMP_FORK_STATE_LOST_NOTICE, readOhMyPiPDFToolResult } from './pdfToolResult'

describe('readOhMyPiPDFToolResult', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!\n'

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

  async function bytesOf(content: string) {
    const outcome = await readOhMyPiPDFToolResult(chatRequest(content), callId)
    return expectPDFBytes(read, { callId, ...outcome })
  }

  it('reads the output of a call in the session shell', async () => {
    expect(await bytesOf(output)).toEqual(read.bytes)
  })

  it('removes the notice of a call that ran in a fork of the busy shell', async () => {
    expect(await bytesOf(`${output}${OMP_FORK_STATE_LOST_NOTICE}`)).toEqual(read.bytes)
  })

  it('keeps any other text after the output', async () => {
    await expect(bytesOf(`${output}\n\n[jobs invisible to later calls]`)).rejects.toThrow('one complete canonical PDF payload')
    await expect(bytesOf(`${output}${OMP_FORK_STATE_LOST_NOTICE}\nmore`)).rejects.toThrow('one complete canonical PDF payload')
  })

  it('removes the notice once', async () => {
    await expect(bytesOf(`${output}${OMP_FORK_STATE_LOST_NOTICE}${OMP_FORK_STATE_LOST_NOTICE}`)).rejects.toThrow('one complete canonical PDF payload')
  })
})
