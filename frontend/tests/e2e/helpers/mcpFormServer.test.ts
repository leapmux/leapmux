import type { McpSecretForm } from './mcpFormServer'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { holdsMcpSecretMarker, MCP_FORM_SERVER_NAME, MCP_INPUT_RESULT_REVISION, MCP_SECRET_FIELD, MCP_SECRET_FIELD_TITLE, MCP_SECRET_FORM_MESSAGE, mcpSecretFieldSchema, withMcpFormServerVariant, writeMcpConfirmationServer, writeMcpFormServer } from './mcpFormServer'
import { mcpCallArguments, readMcpServerReceipt } from './mcpServerReceipt'

const expectedEchoArguments = { query: 'probe', limit: 0, tail: 'END_MCP_ARGUMENTS' }

function echoResult(args: unknown, configureExpected = true): string | undefined {
  const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
  mkdirSync(scratch, { recursive: true })
  const directory = mkdtempSync(join(scratch, 'mcp-form-server-'))
  try {
    const options = configureExpected
      ? { expectedEchoArguments }
      : {}
    const { script } = writeMcpFormServer(directory, 'server.mjs', options)
    const request = {
      jsonrpc: '2.0',
      id: 1,
      method: 'tools/call',
      params: { name: 'echo', arguments: args },
    }
    const output = execFileSync(process.execPath, [script], {
      input: `${JSON.stringify(request)}\n`,
      encoding: 'utf8',
      timeout: 30000,
    })
    const reply = JSON.parse(output) as { result?: { content?: Array<{ text?: string }> } }
    return reply.result?.content?.[0]?.text
  }
  finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

function formRoundTrip(reply: Record<string, unknown>, options: { concurrent?: boolean, initialize?: boolean, secret?: McpSecretForm } = {}) {
  const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
  mkdirSync(scratch, { recursive: true })
  const directory = mkdtempSync(join(scratch, 'mcp-form-receipt-'))
  try {
    const receiptLog = join(directory, 'receipt.json')
    const { script } = writeMcpFormServer(directory, 'server.mjs', {
      receiptLog,
      ...(options.secret
        ? { secret: options.secret }
        : {}),
    })
    const requests = [
      ...(options.initialize === false
        ? []
        : [
            {
              jsonrpc: '2.0',
              id: 0,
              method: 'initialize',
              params: {
                protocolVersion: '2025-03-26',
                capabilities: {
                  roots: { listChanged: false },
                },
              },
            },
          ]),
      {
        jsonrpc: '2.0',
        id: 'catalog',
        method: 'tools/list',
        params: {},
      },
      {
        jsonrpc: '2.0',
        id: 2,
        method: 'tools/call',
        params: { name: 'ask', arguments: {} },
      },
      ...(options.concurrent
        ? [
            {
              jsonrpc: '2.0',
              id: 3,
              method: 'tools/call',
              params: { name: 'ask', arguments: {} },
            },
            {
              jsonrpc: '2.0',
              id: 'probe-form-2',
              result: { action: 'decline' },
            },
          ]
        : []),
      { jsonrpc: '2.0', id: 'probe-form', ...reply },
    ]
    const output = execFileSync(process.execPath, [script], { input: `${requests.map(request => JSON.stringify(request)).join('\n')}\n`, encoding: 'utf8', timeout: 30000 })
    return {
      replies: output.trim().split('\n').map(line => JSON.parse(line) as { id?: string | number, method?: string, result?: { content?: Array<{ text?: string }>, isError?: boolean } }),
      receipt: readMcpServerReceipt(receiptLog),
    }
  }
  finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

describe('writeMcpFormServer', () => {
  it('keeps a native elicitation error distinct from a malformed accepted result', () => {
    const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
    mkdirSync(scratch, { recursive: true })
    const directory = mkdtempSync(join(scratch, 'mcp-form-refusal-'))
    try {
      const { script } = writeMcpFormServer(directory, 'server.mjs')
      const requests = [
        {
          jsonrpc: '2.0',
          id: 1,
          method: 'initialize',
          params: { protocolVersion: '2025-03-26', capabilities: {} },
        },
        {
          jsonrpc: '2.0',
          id: 2,
          method: 'tools/call',
          params: { name: 'ask', arguments: {} },
        },
        {
          jsonrpc: '2.0',
          id: 'probe-form',
          error: { code: -32601, message: 'Method not found' },
        },
      ]
      const output = execFileSync(process.execPath, [script], { input: `${requests.map(request => JSON.stringify(request)).join('\n')}\n`, encoding: 'utf8', timeout: 30000 })
      const replies = output.trim().split('\n').map(line => JSON.parse(line))
      const result = replies.find(reply => reply.id === 2)
      expect(result.result.content[0].text).toBe('FORM_ROUND_TRIP_REFUSED: -32601 Method not found')
    }
    finally {
      rmSync(directory, { recursive: true, force: true })
    }
  })

  it('reports the name that it returns in its launch shape', () => {
    const { replies } = formRoundTrip({
      result: { action: 'decline' },
    })
    const initialized = replies.find(reply => reply.id === 0) as { result?: { serverInfo?: { name?: string } } } | undefined
    expect(initialized?.result?.serverInfo?.name).toBe(MCP_FORM_SERVER_NAME)
  })

  it('returns a launch through the Node.js runtime of the test process', () => {
    const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
    mkdirSync(scratch, { recursive: true })
    const directory = mkdtempSync(join(scratch, 'mcp-form-launch-'))
    try {
      const server = writeMcpFormServer(directory, 'server.mjs')
      expect(server).toEqual({
        name: MCP_FORM_SERVER_NAME,
        script: join(directory, 'server.mjs'),
        command: process.execPath,
        args: [
          join(directory, 'server.mjs'),
        ],
      })
    }
    finally {
      rmSync(directory, { recursive: true, force: true })
    }
  })

  it('records the raw exchange of each received and sent message in order', () => {
    const { receipt } = formRoundTrip({
      result: { action: 'decline' },
    })
    const directions = receipt.exchange.map(entry => 'received' in entry
      ? `received ${String(entry.received.id)}`
      : `sent ${String(entry.sent.id)}`)
    expect(directions).toEqual([
      'received 0',
      'sent 0',
      'received catalog',
      'sent catalog',
      'received 2',
      'sent probe-form',
      'received probe-form',
      'sent 2',
    ])
    expect(mcpCallArguments(receipt)).toEqual([
      { name: 'ask', arguments: {} },
    ])
  })

  it('records actual initialization, catalog, and accepted zero and false form values', () => {
    const { replies, receipt } = formRoundTrip({
      result: {
        action: 'accept',
        content: { count: 0, enabled: false, color: 'b' },
      },
    })
    expect(replies.find(reply => reply.id === 2)?.result).toEqual({
      content: [
        { type: 'text', text: 'FORM_ROUND_TRIP_OK' },
      ],
    })
    expect(receipt.initializeCapabilities).toEqual({
      roots: { listChanged: false },
    })
    expect(receipt.toolCatalogs).toMatchObject([
      {
        id: 'catalog',
        tools: [
          {
            name: 'ask',
            inputSchema: { type: 'object' },
          },
          { name: 'echo' },
        ],
      },
    ])
    expect(receipt.elicitationRequests).toMatchObject([
      {
        id: 'probe-form',
        toolRequestId: 2,
        params: { mode: 'form' },
      },
    ])
    expect(receipt.elicitationReplies).toEqual([
      {
        id: 'probe-form',
        kind: 'result',
        result: {
          action: 'accept',
          content: { count: 0, enabled: false, color: 'b' },
        },
      },
    ])
    expect(receipt.toolResults).toEqual([
      {
        id: 2,
        tool: 'ask',
        text: 'FORM_ROUND_TRIP_OK',
        isError: false,
      },
    ])
  })

  it.each([
    { action: 'decline', expected: 'FORM_ROUND_TRIP_DECLINED' },
    { action: 'cancel', expected: 'FORM_ROUND_TRIP_CANCELLED' },
  ])('keeps an actual $action outcome separate from an error', ({ action, expected }) => {
    const { receipt } = formRoundTrip({
      result: { action },
    })
    expect(receipt.elicitationReplies).toEqual([
      {
        id: 'probe-form',
        kind: 'result',
        result: { action },
      },
    ])
    expect(receipt.toolResults).toEqual([
      {
        id: 2,
        tool: 'ask',
        text: expected,
        isError: false,
      },
    ])
  })

  it('records the exact native refusal code, message, data, and originating tool result', () => {
    const error = {
      code: -32601,
      message: 'Server does not support elicitation/create',
      data: { supported: false },
    }
    const { receipt } = formRoundTrip({ error })
    expect(receipt.elicitationReplies).toEqual([
      { id: 'probe-form', kind: 'error', error },
    ])
    expect(receipt.toolResults).toEqual([
      {
        id: 2,
        tool: 'ask',
        text: `FORM_ROUND_TRIP_REFUSED: ${error.code} ${error.message}`,
        isError: true,
      },
    ])
  })

  it('correlates concurrent form replies that arrive in reverse order', () => {
    const { receipt } = formRoundTrip({
      result: {
        action: 'accept',
        content: { count: 0, enabled: false, color: 'b' },
      },
    }, { concurrent: true })
    expect(receipt.elicitationRequests.map(request => [request.id, request.toolRequestId])).toEqual([
      ['probe-form', 2],
      ['probe-form-2', 3],
    ])
    expect(receipt.toolResults).toEqual([
      {
        id: 3,
        tool: 'ask',
        text: 'FORM_ROUND_TRIP_DECLINED',
        isError: false,
      },
      {
        id: 2,
        tool: 'ask',
        text: 'FORM_ROUND_TRIP_OK',
        isError: false,
      },
    ])
  })

  it('does not finish a pending tool from a reply with a different ID', () => {
    const { replies, receipt } = formRoundTrip({
      id: 'unrelated',
      error: { code: -32601, message: 'Method not found' },
    })
    expect(receipt.elicitationRequests).toHaveLength(1)
    expect(receipt.elicitationReplies).toEqual([])
    expect(receipt.toolResults).toEqual([])
    expect(replies.some(reply => reply.id === 2)).toBe(false)
  })

  it('keeps absent initialization distinct from empty capabilities', () => {
    expect(formRoundTrip({
      result: { action: 'decline' },
    }, { initialize: false }).receipt.initializeCapabilities).toBeNull()
  })

  it.each([
    { count: 1, enabled: false, color: 'b' },
    { count: -1, enabled: false, color: 'b' },
    { count: 1000000, enabled: false, color: 'b' },
    { count: 0, enabled: true, color: 'b' },
    { count: 0, enabled: false, color: 'r' },
    { count: 0, color: 'b' },
  ])('rejects invalid accepted content $count $enabled $color', (content) => {
    expect(formRoundTrip({
      result: { action: 'accept', content },
    }).receipt.toolResults).toEqual([
      {
        id: 2,
        tool: 'ask',
        text: 'FORM_ROUND_TRIP_FAILED',
        isError: true,
      },
    ])
  })

  it('accepts the exact echo arguments', () => {
    expect(echoResult(expectedEchoArguments)).toBe('PERMISSION_ACCEPTED')
  })

  it.each([
    {
      label: 'a missing query',
      args: { limit: 0, tail: 'END_MCP_ARGUMENTS' },
    },
    {
      label: 'a changed query',
      args: { ...expectedEchoArguments, query: 'different' },
    },
    {
      label: 'a changed limit',
      args: { ...expectedEchoArguments, limit: 1 },
    },
    {
      label: 'a changed tail',
      args: { ...expectedEchoArguments, tail: 'different' },
    },
    {
      label: 'an extra field',
      args: { ...expectedEchoArguments, extra: true },
    },
    { label: 'null arguments', args: null },
  ])('rejects $label', ({ args }) => {
    expect(echoResult(args)).toBe('PERMISSION_ARGUMENTS_FAILED')
  })

  it('rejects an echo call without configured expected arguments', () => {
    expect(echoResult(expectedEchoArguments, false)).toBe('PERMISSION_ARGUMENTS_FAILED')
  })
})

describe('writeMcpFormServer with a secret form', () => {
  const secret = 'sk-e2e-form-server-secret'

  it.each([
    {
      marker: 'password',
      mark: { format: 'password' },
    },
    {
      marker: 'write-only',
      mark: { writeOnly: true },
    },
  ] as const)('asks for one required text field that the $marker marker marks as a secret', ({ marker, mark }) => {
    const { receipt } = formRoundTrip({
      result: { action: 'decline' },
    }, {
      secret: { value: secret, marker },
    })
    expect(receipt.elicitationRequests).toEqual([
      {
        id: 'probe-form',
        toolRequestId: 2,
        params: {
          mode: 'form',
          message: MCP_SECRET_FORM_MESSAGE,
          requestedSchema: {
            type: 'object',
            required: [MCP_SECRET_FIELD],
            properties: {
              [MCP_SECRET_FIELD]: {
                type: 'string',
                title: MCP_SECRET_FIELD_TITLE,
                description: 'The key that the probe service needs.',
                ...mark,
              },
            },
          },
        },
      },
    ])
  })

  it('accepts the exact secret and never repeats it in the tool result', () => {
    const { replies, receipt } = formRoundTrip({
      result: {
        action: 'accept',
        content: { [MCP_SECRET_FIELD]: secret },
      },
    }, {
      secret: { value: secret, marker: 'password' },
    })
    expect(receipt.toolResults).toEqual([
      {
        id: 2,
        tool: 'ask',
        text: 'FORM_ROUND_TRIP_OK',
        isError: false,
      },
    ])
    expect(JSON.stringify(replies.find(reply => reply.id === 2))).not.toContain(secret)
    expect(receipt.elicitationReplies).toEqual([
      {
        id: 'probe-form',
        kind: 'result',
        result: {
          action: 'accept',
          content: { [MCP_SECRET_FIELD]: secret },
        },
      },
    ])
  })

  it.each([
    {
      label: 'another value',
      content: { [MCP_SECRET_FIELD]: 'sk-e2e-other' },
    },
    {
      label: 'the placeholder of a stored answer',
      content: { [MCP_SECRET_FIELD]: '[secret not stored]' },
    },
    {
      label: 'an empty value',
      content: { [MCP_SECRET_FIELD]: '' },
    },
    { label: 'no value', content: {} },
    {
      label: 'the secret beside another field',
      content: { [MCP_SECRET_FIELD]: secret, extra: 'value' },
    },
    {
      label: 'the answers of the probe settings',
      content: { count: 0, enabled: false, color: 'b' },
    },
  ])('refuses $label', ({ content }) => {
    const { receipt } = formRoundTrip({
      result: { action: 'accept', content },
    }, {
      secret: { value: secret, marker: 'write-only' },
    })
    expect(receipt.toolResults).toEqual([
      {
        id: 2,
        tool: 'ask',
        text: 'FORM_ROUND_TRIP_FAILED',
        isError: true,
      },
    ])
  })

  it.each([
    {
      reply: {
        result: { action: 'decline' },
      },
      text: 'FORM_ROUND_TRIP_DECLINED',
      isError: false,
    },
    {
      reply: {
        result: { action: 'cancel' },
      },
      text: 'FORM_ROUND_TRIP_CANCELLED',
      isError: false,
    },
    {
      reply: {
        error: { code: -32601, message: 'Method not found' },
      },
      text: 'FORM_ROUND_TRIP_REFUSED: -32601 Method not found',
      isError: true,
    },
  ])('returns the outcome $text of the probe form', ({ reply, text, isError }) => {
    const { receipt } = formRoundTrip(reply, {
      secret: { value: secret, marker: 'password' },
    })
    expect(receipt.toolResults).toEqual([
      { id: 2, tool: 'ask', text, isError },
    ])
  })

  it.each([
    { label: 'an empty secret', value: '' },
    { label: 'a secret of only whitespace', value: '  ' },
    { label: 'a secret of two lines', value: 'sk-e2e\nsecond' },
  ])('refuses $label before it writes a script', ({ value }) => {
    const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
    mkdirSync(scratch, { recursive: true })
    const directory = mkdtempSync(join(scratch, 'mcp-form-secret-'))
    try {
      expect(() => writeMcpFormServer(directory, 'server.mjs', {
        secret: { value, marker: 'password' },
      })).toThrow('one line')
      expect(existsSync(join(directory, 'server.mjs'))).toBe(false)
    }
    finally {
      rmSync(directory, { recursive: true, force: true })
    }
  })

  it('refuses a secret form that is also a confirmation', () => {
    expect(() => writeMcpFormServer('/nonexistent', 'server.mjs', {
      confirmationOnly: true,
      secret: { value: secret, marker: 'password' },
    })).toThrow('not for both')
  })
})

describe('holdsMcpSecretMarker', () => {
  it.each([
    {
      label: 'the password format of a field',
      value: {
        properties: {
          key: { type: 'string', format: 'password' },
        },
      },
    },
    {
      label: 'a write-only field',
      value: {
        properties: {
          key: { type: 'string', writeOnly: true },
        },
      },
    },
    {
      label: 'a marker inside a list',
      value: [
        {
          requested_schema: {
            properties: {
              key: { format: 'password' },
            },
          },
        },
      ],
    },
    {
      label: 'the secret form of the server',
      value: mcpSecretFieldSchema('write-only'),
    },
  ])('finds $label', ({ value }) => {
    expect(holdsMcpSecretMarker(value)).toBe(true)
  })

  it.each([
    {
      label: 'a plain text field',
      value: {
        properties: {
          key: { type: 'string', title: 'API key' },
        },
      },
    },
    {
      label: 'another format',
      value: { format: 'email' },
    },
    {
      label: 'a write-only member that states false',
      value: { writeOnly: false },
    },
    {
      label: 'the word password as text',
      value: { title: 'password', description: 'format: password' },
    },
    { label: 'null', value: null },
    { label: 'a string', value: 'writeOnly' },
    { label: 'an empty list', value: [] },
  ])('finds no marker in $label', ({ value }) => {
    expect(holdsMcpSecretMarker(value)).toBe(false)
  })
})

describe('withMcpFormServerVariant', () => {
  function withScratch(run: (directory: string) => Promise<void>): Promise<void> {
    const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
    mkdirSync(scratch, { recursive: true })
    const directory = mkdtempSync(join(scratch, 'mcp-form-variant-'))
    return run(directory).finally(() => rmSync(directory, { recursive: true, force: true }))
  }

  it('runs the variant in place of the script and restores the exact earlier bytes', () => withScratch(async (directory) => {
    const script = join(directory, 'server.mjs')
    writeFileSync(script, 'the configured script')
    const result = await withMcpFormServerVariant(directory, 'server.mjs', {
      secret: { value: 'sk-e2e-variant', marker: 'password' },
    }, async (server) => {
      expect(server).toMatchObject({ name: MCP_FORM_SERVER_NAME, script })
      expect(readFileSync(script, 'utf8')).toContain('sk-e2e-variant')
      return 'used'
    })
    expect(result).toBe('used')
    expect(readFileSync(script, 'utf8')).toBe('the configured script')
  }))

  it('restores the earlier bytes when the use fails', () => withScratch(async (directory) => {
    const script = join(directory, 'server.mjs')
    writeFileSync(script, 'the configured script')
    await expect(withMcpFormServerVariant(directory, 'server.mjs', {}, async () => {
      throw new Error('the use failed')
    })).rejects.toThrow('the use failed')
    expect(readFileSync(script, 'utf8')).toBe('the configured script')
  }))

  it('refuses a script that the run did not write', () => withScratch(async (directory) => {
    await expect(withMcpFormServerVariant(directory, 'absent.mjs', {}, async () => 'used')).rejects.toThrow('ENOENT')
    expect(existsSync(join(directory, 'absent.mjs'))).toBe(false)
  }))
})

/** Send `requests` to a server that asks for input through the result of the call. */
function executeInputResult(requests: unknown[]) {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  const directory = mkdtempSync(join(scratch, 'mcp-form-result-'))
  try {
    const receiptLog = join(directory, 'receipt.json')
    const { script } = writeMcpFormServer(directory, 'server.mjs', { receiptLog, input: 'result' })
    const output = execFileSync(process.execPath, [script], { input: `${requests.map(request => JSON.stringify(request)).join('\n')}\n`, encoding: 'utf8', timeout: 30000 })
    return {
      replies: output.trim().split('\n').map(line => JSON.parse(line)),
      receipt: readMcpServerReceipt(receiptLog),
    }
  }
  finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

describe('writeMcpFormServer with the input in the result', () => {
  const call = (id: number, extra: Record<string, unknown> = {}) => ({
    jsonrpc: '2.0',
    id,
    method: 'tools/call',
    params: { name: 'ask', arguments: {}, ...extra },
  })

  it('offers its revision through discovery and refuses an earlier handshake', () => {
    const { replies, receipt } = executeInputResult([
      {
        jsonrpc: '2.0',
        id: 0,
        method: 'server/discover',
        params: {
          _meta: {
            'io.modelcontextprotocol/clientCapabilities': {
              elicitation: { form: {} },
            },
          },
        },
      },
      {
        jsonrpc: '2.0',
        id: 1,
        method: 'initialize',
        params: {},
      },
    ])
    expect(replies[0].result).toMatchObject({
      resultType: 'complete',
      supportedVersions: [MCP_INPUT_RESULT_REVISION],
      serverInfo: { name: MCP_FORM_SERVER_NAME },
    })
    expect(replies[1].error.code).toBe(-32601)
    expect(receipt.initializeCapabilities).toEqual({
      elicitation: { form: {} },
    })
  })

  it('asks in the first result and reads the answers from the second call', () => {
    const { replies, receipt } = executeInputResult([
      call(1),
      call(2, {
        requestState: 'probe-form',
        inputResponses: {
          'probe-form': {
            action: 'accept',
            content: { count: 0, enabled: false, color: 'b' },
          },
        },
      }),
    ])
    expect(replies[0].result).toMatchObject({
      resultType: 'input_required',
      requestState: 'probe-form',
      inputRequests: {
        'probe-form': { method: 'elicitation/create' },
      },
    })
    expect(replies[1].result).toEqual({
      resultType: 'complete',
      content: [
        { type: 'text', text: 'FORM_ROUND_TRIP_OK' },
      ],
    })
    expect(receipt.elicitationRequests.map(request => [request.id, request.toolRequestId])).toEqual([
      ['probe-form', 1],
    ])
    expect(receipt.toolResults).toMatchObject([
      { id: 2, text: 'FORM_ROUND_TRIP_OK', isError: false },
    ])
  })

  it.each([
    { action: 'decline', expected: 'FORM_ROUND_TRIP_DECLINED', isError: false },
    { action: 'cancel', expected: 'FORM_ROUND_TRIP_CANCELLED', isError: false },
    { action: 'other', expected: 'FORM_ROUND_TRIP_FAILED', isError: true },
  ])('returns the outcome of the action $action', ({ action, expected, isError }) => {
    const { receipt } = executeInputResult([
      call(1),
      call(2, {
        requestState: 'probe-form',
        inputResponses: {
          'probe-form': { action },
        },
      }),
    ])
    expect(receipt.toolResults).toMatchObject([
      { id: 2, text: expected, isError },
    ])
  })

  it('refuses answers under another key', () => {
    const { receipt } = executeInputResult([
      call(1),
      call(2, { requestState: 'probe-form', inputResponses: {} }),
    ])
    expect(receipt.elicitationReplies).toEqual([])
    expect(receipt.toolResults).toMatchObject([
      { id: 2, text: 'FORM_ROUND_TRIP_FAILED', isError: true },
    ])
  })
})

function executeConfirmation(requests: unknown[]) {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  const directory = mkdtempSync(join(scratch, 'mcp-confirmation-unit-'))
  try {
    const server = writeMcpConfirmationServer(directory)
    const output = execFileSync(server.command, [...server.args], { input: `${requests.map(request => JSON.stringify(request)).join('\n')}\n`, encoding: 'utf8', timeout: 30000 })
    return output.trim().split('\n').map(line => JSON.parse(line))
  }
  finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

describe('writeMcpConfirmationServer', () => {
  it('reports the name of the form server that it runs', () => {
    const [reply] = executeConfirmation([
      {
        jsonrpc: '2.0',
        id: 0,
        method: 'initialize',
        params: { protocolVersion: '2025-03-26', capabilities: {} },
      },
    ])
    expect(reply.result.serverInfo.name).toBe(MCP_FORM_SERVER_NAME)
  })

  it.each([
    {},
    { action: 'typo' },
    { action: 0 },
  ])('refuses a malformed confirmation action: %j', (result) => {
    const replies = executeConfirmation([
      {
        jsonrpc: '2.0',
        id: 0,
        method: 'tools/call',
        params: { name: 'ask', arguments: {} },
      },
      { jsonrpc: '2.0', id: 'probe-confirm', result },
    ])
    const completed = replies.find(reply => reply.result)
    expect(completed?.result.isError).toBe(true)
    expect(completed?.result.content[0].text).toBe('FORM_ROUND_TRIP_FAILED')
  })

  it('keeps a cancelled confirmation distinct from a declined confirmation', () => {
    const replies = executeConfirmation([
      {
        jsonrpc: '2.0',
        id: 0,
        method: 'tools/call',
        params: { name: 'ask', arguments: {} },
      },
      {
        jsonrpc: '2.0',
        id: 'probe-confirm',
        result: { action: 'cancel' },
      },
    ])
    expect(replies.find(reply => reply.result)?.result.content[0].text).toBe('MCP_CONFIRM_CANCELLED')
  })

  it('correlates two concurrent confirmations that return in reverse order', () => {
    const replies = executeConfirmation([
      {
        jsonrpc: '2.0',
        id: 0,
        method: 'tools/call',
        params: { name: 'ask', arguments: {} },
      },
      {
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: { name: 'ask', arguments: {} },
      },
      {
        jsonrpc: '2.0',
        id: 'probe-confirm-2',
        result: { action: 'decline' },
      },
      {
        jsonrpc: '2.0',
        id: 'probe-confirm',
        result: { action: 'accept' },
      },
    ])
    expect(replies.filter(reply => reply.method === 'elicitation/create').map(reply => reply.id)).toEqual(['probe-confirm', 'probe-confirm-2'])
    expect(replies.filter(reply => reply.result).map(reply => ({ id: reply.id, text: reply.result.content[0].text }))).toEqual([
      { id: 1, text: 'MCP_CONFIRM_DECLINED' },
      { id: 0, text: 'MCP_CONFIRM_ACCEPTED' },
    ])
  })

  it('does not complete a tool for an absent or repeated confirmation ID', () => {
    const replies = executeConfirmation([
      {
        jsonrpc: '2.0',
        id: 'unknown',
        result: { action: 'accept' },
      },
      {
        jsonrpc: '2.0',
        id: 0,
        method: 'tools/call',
        params: { name: 'ask', arguments: {} },
      },
      {
        jsonrpc: '2.0',
        id: 'probe-confirm',
        result: { action: 'accept' },
      },
      {
        jsonrpc: '2.0',
        id: 'probe-confirm',
        result: { action: 'accept' },
      },
    ])
    expect(replies.filter(reply => reply.result)).toHaveLength(1)
    expect(replies.find(reply => reply.result)?.id).toBe(0)
  })
})
