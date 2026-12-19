import type { McpProbeServer } from './mcpProbeServer'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { isObject } from '../../../src/lib/jsonPick'
import { withCleanup } from './cleanup'
import { mcpProbeServer } from './mcpProbeServer'
import { writeMcpReceiptRuntime } from './mcpReceiptRuntime'
import { writeMcpStdioRuntime } from './mcpStdioRuntime'

/** The name that the form server reports, and the name that each configuration gives it. */
export const MCP_FORM_SERVER_NAME = 'form_probe'

/**
 * How the server asks for the form, by the revision of the protocol:
 *
 * - `request`: the server sends an `elicitation/create` request of its own while the tool call waits. This is the default.
 * - `result`: the server of revision 2026-07-28. It answers the tool call with `resultType: "input_required"`, and the
 *   client calls the tool again with the answers. Such a server has no `initialize`: the client calls `server/discover`.
 */
export type McpFormInput = 'request' | 'result'

/** The first protocol revision in which a server asks for input through the result of a call. */
export const MCP_INPUT_RESULT_REVISION = '2026-07-28'

/**
 * The word of JSON Schema that marks the field of the secret form as a secret. LeapMux masks a text field that states
 * either one:
 *
 * - `password`: the field states `format: "password"`.
 * - `write-only`: the field states `writeOnly: true`.
 */
export type McpSecretMarker = 'password' | 'write-only'

/** The key of the one field of the secret form. */
export const MCP_SECRET_FIELD = 'key'

/** The title of the one field of the secret form. */
export const MCP_SECRET_FIELD_TITLE = 'API key'

/** The message of the secret form. */
export const MCP_SECRET_FORM_MESSAGE = 'Paste the key of the probe service.'

/**
 * The secret form, which the `ask` tool requests in place of the probe settings. It has one required text field,
 * `MCP_SECRET_FIELD`, which `marker` marks as a secret. The server accepts only a reply that holds exactly `value` in
 * that field, and its tool result never repeats the value.
 */
export interface McpSecretForm {
  /** The secret that the reader types: a unique test marker, never a real credential. */
  value: string
  marker: McpSecretMarker
}

/** The JSON Schema of the one field of the secret form. */
export function mcpSecretFieldSchema(marker: McpSecretMarker): Record<string, unknown> {
  return {
    type: 'string',
    title: MCP_SECRET_FIELD_TITLE,
    description: 'The key that the probe service needs.',
    ...(marker === 'password'
      ? { format: 'password' }
      : { writeOnly: true }),
  }
}

/**
 * Whether `value` states a secret marker of JSON Schema at any depth: `writeOnly: true`, or the format `password`. A
 * proof reads it on the request that the server sends, and on each copy of the form that an agent passes on.
 */
export function holdsMcpSecretMarker(value: unknown): boolean {
  if (Array.isArray(value))
    return value.some(holdsMcpSecretMarker)
  if (!isObject(value))
    return false
  return value.writeOnly === true || value.format === 'password' || Object.values(value).some(holdsMcpSecretMarker)
}

interface McpFormServerOptions {
  receiptLog?: string
  input?: McpFormInput
  confirmationOnly?: boolean
  secret?: McpSecretForm
  expectedEchoArguments?: { query: string, limit: number, tail: string }
}

/** The form that the `ask` tool requests: the probe settings, an empty confirmation, or the secret form. */
function askedForm(options: McpFormServerOptions): Record<string, unknown> {
  if (options.confirmationOnly) {
    return {
      mode: 'form',
      message: 'Allow the probe action?',
      requestedSchema: { type: 'object', properties: {} },
    }
  }
  if (options.secret) {
    return {
      mode: 'form',
      message: MCP_SECRET_FORM_MESSAGE,
      requestedSchema: {
        type: 'object',
        required: [MCP_SECRET_FIELD],
        properties: {
          [MCP_SECRET_FIELD]: mcpSecretFieldSchema(options.secret.marker),
        },
      },
    }
  }
  return {
    mode: 'form',
    message: 'Choose the probe settings.',
    requestedSchema: {
      type: 'object',
      required: ['count', 'enabled', 'color'],
      properties: {
        count: {
          type: 'integer',
          title: 'Count',
          minimum: 0,
          maximum: 3,
        },
        enabled: { type: 'boolean', title: 'Enabled' },
        color: {
          type: 'string',
          title: 'Color',
          oneOf: [
            { const: 'b', title: 'Blue' },
            { const: 'r', title: 'Red' },
          ],
        },
      },
    },
  }
}

function serverScript(options: McpFormServerOptions, runtimePath: string, stdioPath: string): string {
  return `
import { readMcpMessages, sendMcpMessage } from ${JSON.stringify(pathToFileURL(stdioPath).href)};
import { createMcpServerReceipt } from ${JSON.stringify(pathToFileURL(runtimePath).href)};
const receiptLog = ${JSON.stringify(options.receiptLog ?? null)};
const expectedEchoArguments = ${JSON.stringify(options.expectedEchoArguments ?? null)};
const receipt = createMcpServerReceipt(receiptLog);
const send = message => {
  receipt.sent(message);
  sendMcpMessage(message);
};
const confirmationOnly = ${JSON.stringify(options.confirmationOnly ?? false)};
const elicitation = ${JSON.stringify(askedForm(options))};
const secret = ${JSON.stringify(options.secret?.value ?? null)};
const secretField = ${JSON.stringify(MCP_SECRET_FIELD)};
const asksByResult = ${JSON.stringify(options.input === 'result')};
const revision = ${JSON.stringify(MCP_INPUT_RESULT_REVISION)};
const serverInfo = { name: ${JSON.stringify(MCP_FORM_SERVER_NAME)}, version: '1' };
// Each result of revision 2026-07-28 states its type.
const typed = result => asksByResult ? { resultType: 'complete', ...result } : result;
const pending = new Map();
let sequence = 0;
const object = value => typeof value === 'object' && value !== null && !Array.isArray(value);
const toolResult = (id, tool, text, isError = false) => {
  receipt.completed(id, tool, text, isError);
  send({ jsonrpc: '2.0', id, result: typed({ content: [{ type: 'text', text }], ...(isError ? { isError: true } : {}) }) });
};
// The secret form accepts only its one field with the exact secret.
const acceptedContent = content => secret === null
  ? content.count === 0 && content.enabled === false && content.color === 'b'
  : Object.keys(content).length === 1 && content[secretField] === secret;
const replyText = reply => {
  const valid = reply.action === 'accept' && object(reply.content) && acceptedContent(reply.content);
  if (confirmationOnly) {
    switch (reply.action) {
      case 'accept': return 'MCP_CONFIRM_ACCEPTED';
      case 'decline': return 'MCP_CONFIRM_DECLINED';
      case 'cancel': return 'MCP_CONFIRM_CANCELLED';
      default: return 'FORM_ROUND_TRIP_FAILED';
    }
  }
  return valid ? 'FORM_ROUND_TRIP_OK'
    : reply.action === 'decline' ? 'FORM_ROUND_TRIP_DECLINED'
      : reply.action === 'cancel' ? 'FORM_ROUND_TRIP_CANCELLED' : 'FORM_ROUND_TRIP_FAILED';
};
for await (const request of readMcpMessages()) {
  receipt.received(request);
  if (request.method === undefined) {
    const tool = pending.get(request.id);
    if (!tool) continue;
    let text;
    let isError = false;
    if (object(request.error) && Number.isSafeInteger(request.error.code) && typeof request.error.message === 'string') {
      const error = { code: request.error.code, message: request.error.message, ...('data' in request.error ? { data: request.error.data } : {}) };
      receipt.replied({ id: request.id, kind: 'error', error });
      text = 'FORM_ROUND_TRIP_REFUSED: ' + error.code + ' ' + error.message;
      isError = true;
    }
    else if (object(request.result)) {
      const reply = request.result;
      receipt.replied({ id: request.id, kind: 'result', result: reply });
      text = replyText(reply);
      isError = text === 'FORM_ROUND_TRIP_FAILED';
    }
    else { text = 'FORM_ROUND_TRIP_FAILED'; isError = true; }
    pending.delete(request.id);
    toolResult(tool.id, tool.name, text, isError);
    continue;
  }
  const params = object(request.params) ? request.params : {};
  switch (request.method) {
    case 'server/discover': {
      if (!asksByResult) {
        send({ jsonrpc: '2.0', id: request.id, error: { code: -32601, message: 'Method not supported.' } });
        break;
      }
      const meta = object(params._meta) ? params._meta : {};
      const capabilities = meta['io.modelcontextprotocol/clientCapabilities'];
      receipt.initialized(object(capabilities) ? capabilities : {});
      send({ jsonrpc: '2.0', id: request.id, result: typed({
        supportedVersions: [revision], capabilities: { tools: {} }, serverInfo, ttlMs: 0, cacheScope: 'private',
      }) });
      break;
    }
    case 'initialize': {
      if (asksByResult) {
        send({ jsonrpc: '2.0', id: request.id, error: { code: -32601, message: 'This server supports only ' + revision + '.' } });
        break;
      }
      receipt.initialized(object(params.capabilities) ? params.capabilities : {});
      send({ jsonrpc: '2.0', id: request.id, result: {
        protocolVersion: typeof params.protocolVersion === 'string' ? params.protocolVersion : '2025-03-26',
        capabilities: { tools: {} }, serverInfo,
      } });
      break;
    }
    case 'tools/list': {
      const tools = [
        { name: 'ask', description: 'Request the disposable probe form. Call once with no arguments.', inputSchema: { type: 'object', properties: {}, additionalProperties: false } },
        { name: 'echo', description: 'Echo approved arguments.', inputSchema: { type: 'object', properties: { query: { type: 'string' }, limit: { type: 'integer' }, tail: { type: 'string' } }, required: ['query', 'limit', 'tail'], additionalProperties: false } },
      ];
      receipt.listed(request.id, tools);
      send({ jsonrpc: '2.0', id: request.id, result: typed({ tools, ...(asksByResult ? { ttlMs: 0, cacheScope: 'private' } : {}) }) });
      break;
    }
    case 'tools/call': {
      if (params.name === 'echo') {
        const args = params.arguments;
        const valid = expectedEchoArguments !== null && object(args) && Object.keys(args).length === 3
          && args.query === expectedEchoArguments.query && args.limit === expectedEchoArguments.limit && args.tail === expectedEchoArguments.tail;
        toolResult(request.id, 'echo', valid ? 'PERMISSION_ACCEPTED' : 'PERMISSION_ARGUMENTS_FAILED', !valid);
        break;
      }
      if (params.name !== 'ask' || params.arguments !== undefined && (!object(params.arguments) || Object.keys(params.arguments).length !== 0)) {
        send({ jsonrpc: '2.0', id: request.id, error: { code: -32602, message: 'The probe tool or its arguments are invalid.' } });
        break;
      }
      if (asksByResult && object(params.inputResponses)) {
        // The client repeats the call with the answers, under the key and the state that the first result gave.
        const key = params.requestState;
        const reply = params.inputResponses[key];
        if (!object(reply)) {
          toolResult(request.id, 'ask', 'FORM_ROUND_TRIP_FAILED', true);
          break;
        }
        receipt.replied({ id: key, kind: 'result', result: reply });
        const text = replyText(reply);
        toolResult(request.id, 'ask', text, text === 'FORM_ROUND_TRIP_FAILED');
        break;
      }
      const prefix = confirmationOnly ? 'probe-confirm' : 'probe-form';
      const id = sequence++ === 0 ? prefix : prefix + '-' + sequence;
      receipt.requested(id, request.id, elicitation);
      if (asksByResult) {
        send({ jsonrpc: '2.0', id: request.id, result: {
          resultType: 'input_required', inputRequests: { [id]: { method: 'elicitation/create', params: elicitation } }, requestState: id,
        } });
        break;
      }
      pending.set(id, { id: request.id, name: 'ask' });
      send({ jsonrpc: '2.0', id, method: 'elicitation/create', params: elicitation });
      break;
    }
    case 'ping':
      send({ jsonrpc: '2.0', id: request.id, result: {} });
      break;
    default:
      send({ jsonrpc: '2.0', id: request.id, error: { code: -32601, message: 'Method not supported.' } });
  }
}
`
}

/** Write a disposable MCP server that asks for the probe form, or for the secret form with `options.secret`. */
export function writeMcpFormServer(directory: string, filename: string, options: McpFormServerOptions = {}): McpProbeServer {
  if (options.secret && options.confirmationOnly)
    throw new Error('The form server asks for a secret or for a confirmation, not for both.')
  // A secret takes one line, and a secret of only whitespace states no value.
  if (options.secret && (!options.secret.value.trim() || /[\r\n]/.test(options.secret.value)))
    throw new Error('The secret form needs a secret of one line.')
  const script = join(directory, filename)
  writeFileSync(script, serverScript(options, writeMcpReceiptRuntime(directory), writeMcpStdioRuntime(directory)))
  return mcpProbeServer(MCP_FORM_SERVER_NAME, script)
}

/**
 * Write the form server of `options` over the form server `filename` in `directory`, which a native configuration of
 * the run starts, and run `use`. An agent that opens after the write starts the new script. The script returns to its
 * exact earlier bytes after `use` ends, whether `use` passes or fails.
 */
export async function withMcpFormServerVariant<T>(
  directory: string,
  filename: string,
  options: McpFormServerOptions,
  use: (server: McpProbeServer) => Promise<T>,
): Promise<T> {
  const script = join(directory, filename)
  const original = readFileSync(script)
  return withCleanup(
    async () => use(writeMcpFormServer(directory, filename, options)),
    async () => writeFileSync(script, original),
  )
}

/** Write a local MCP tool that asks for an empty confirmation form. The server reports the form server's name. */
export function writeMcpConfirmationServer(directory: string): McpProbeServer {
  return writeMcpFormServer(directory, 'mcp-confirmation.mjs', { confirmationOnly: true })
}
