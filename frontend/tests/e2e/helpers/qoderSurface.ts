import type { IncomingMessage, ServerResponse } from 'node:http'
import type { MockModelScriptHost, MockSurface } from './mockModelRequest'
import { isObject } from '../../../src/lib/jsonPick'
import { readJSONBody, writeMockJSON, writeResponseHeaders } from './mockHttp'
import { createScenarioQuota } from './scenarioQuota'

/** The public API hosts that Qoder can use before endpoint election finishes. */
export const QODER_BOOTSTRAP_HOSTS = ['openapi.qoder.sh', 'api2.qoder.sh', 'api.qoder.sh'] as const

export interface QoderSurfaceOptions {
  origin: () => string
  identityToken: string
}

/** The account quota service that Qoder's `get_usage_info` control request reads. */
export const QODER_QUOTA_PATH = '/api/v2/quota/usage'

/** The control route that sets the quota answer of the active scenario. See ./scenarioQuota. */
export const QODER_QUOTA_CONTROL_PREFIX = '/__e2e/qoder/quota/'

/**
 * Serve Qoder's native account services, and the account quota that one model scenario owns.
 * The quota service accepts only the mocked account's own credential.
 */
export function createQoderSurface(host: Pick<MockModelScriptHost, 'hasScenario'>, options: QoderSurfaceOptions): MockSurface {
  const quota = createScenarioQuota<Record<string, never>>(host, QODER_QUOTA_CONTROL_PREFIX, 'Qoder account')
  return {
    async handleHttp(request, response, url) {
      if (await quota.handleControl(request, response, url))
        return true
      if (request.method === 'GET' && url.pathname === QODER_QUOTA_PATH) {
        const authorized = !!options.identityToken && request.headers.authorization === `Bearer ${options.identityToken}`
        quota.answer(response, authorized, {}, 'The Qoder quota credential does not belong to this test.')
        return true
      }
      return handleQoderHttp(request, response, url, options)
    },
    clearScenario(scenarioId) {
      quota.clearScenario(scenarioId)
    },
  }
}

const CONFIG_NAMESPACE = 'qodercli-feature-gates'
const CONFIG_NAMESPACES = [CONFIG_NAMESPACE, 'enterprise-governance'] as const
const CONFIG_ETAG = 'leapmux-e2e-qoder-config'

/** Admit the complete namespace set of Qoder's configuration client, once each. */
function hasQoderNamespaces(value: unknown): boolean {
  return Array.isArray(value) && value.length === CONFIG_NAMESPACES.length
    && new Set(value).size === CONFIG_NAMESPACES.length
    && CONFIG_NAMESPACES.every(namespace => value.includes(namespace))
}

async function handleQoderConfiguration(request: IncomingMessage, response: ServerResponse, url: URL, options: QoderSurfaceOptions): Promise<boolean> {
  if (!options.identityToken || request.headers.authorization !== `Bearer ${options.identityToken}`) {
    writeMockJSON(response, 401, { error: 'The Qoder config credential does not belong to this test.' })
    return true
  }
  if (url.pathname.endsWith('/stream')) {
    if (request.method !== 'GET') {
      writeMockJSON(response, 405, { error: 'The Qoder config stream requires GET.' })
      return true
    }
    const namespaceParameters = url.searchParams.getAll('ns')
    const namespaces = namespaceParameters.length === 1
      ? namespaceParameters[0]!.split(',')
      : []
    if (!hasQoderNamespaces(namespaces)) {
      writeMockJSON(response, 400, { error: 'The Qoder config stream requires its native namespace.' })
      return true
    }
    writeResponseHeaders(response, 200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' })
    response.write('event: connected\ndata: {}\n\n')
    return true
  }
  if (request.method !== 'POST') {
    writeMockJSON(response, 405, { error: 'The Qoder config resolver requires POST.' })
    return true
  }
  let body: unknown
  try {
    body = await readJSONBody(request)
  }
  catch (error) {
    writeMockJSON(response, 400, {
      error: error instanceof Error
        ? error.message
        : 'The Qoder config request is invalid.',
    })
    return true
  }
  if (!isObject(body) || !hasQoderNamespaces(body.namespaces)
    || !Array.isArray(body.keys) || body.keys.length !== 0 || !isObject(body.context)
    || body.context.clientType !== 'qodercli' || typeof body.context.clientVersion !== 'string' || !body.context.clientVersion.trim()
    || typeof body.context.platform !== 'string' || !body.context.platform.trim()) {
    writeMockJSON(response, 400, { error: 'The Qoder config request does not match the native client and namespace.' })
    return true
  }
  const etag = `"${CONFIG_ETAG}"`
  if (request.headers['if-none-match'] === etag) {
    writeResponseHeaders(response, 304, { etag })
    response.end()
    return true
  }
  // Keep the native hardcoded policy. The fixture enables no extra feature.
  writeMockJSON(response, 200, {
    configs: {
      'enterprise-governance': {},
      [CONFIG_NAMESPACE]: {
        prompt_policy: {
          value: {
            sectionGates: { 'behavior.act_dont_rederive': 'disable' },
          },
          ruleId: -1,
          scope: 'default',
        },
      },
    },
    etag: CONFIG_ETAG,
  }, { etag })
  return true
}

/** Serve Qoder's native authentication, discovery, and catalog endpoints. */
export function handleQoderHttp(request: IncomingMessage, response: ServerResponse, url: URL, options: QoderSurfaceOptions): boolean | Promise<boolean> {
  if (request.method === 'GET' && url.pathname === '/algo/api/v1/ping') {
    response.writeHead(200).end()
    return true
  }
  if (url.pathname === '/api/v1/qcs/config/resolve' || url.pathname === '/api/v1/qcs/config/stream')
    return handleQoderConfiguration(request, response, url, options)
  if (url.pathname === '/algo/api/v3/service/region/endpoints' || url.pathname === '/algo/api/v5/service/region/endpoints') {
    const origin = options.origin()
    const legacySync = request.headers['cosy-machineid'] !== undefined
    const node = url.pathname.includes('/v5/') && !legacySync
      ? { url: origin }
      : origin
    const body = {
      centerNodes: [node],
      inferNodes: [node],
      security: [node],
      openapiNodes: [node],
    }
    console.error('[qoder-auth] The mock returned the region endpoints:', JSON.stringify(body))
    writeMockJSON(response, 200, body)
    return true
  }
  if (request.method === 'POST' && (url.pathname === '/api/v1/jobToken/exchange' || url.pathname === '/api/v1/jobToken/refresh')) {
    writeMockJSON(response, 200, {
      token: options.identityToken,
      access_token: options.identityToken,
      refresh_token: options.identityToken,
      expires_at: Date.now() + 86_400_000,
      refresh_token_expires_at: Date.now() + 86_400_000 * 30,
    })
    return true
  }
  if (request.method === 'GET' && url.pathname === '/api/v1/userinfo') {
    writeMockJSON(response, 200, {
      id: 'leapmux-e2e',
      uid: 'leapmux-e2e',
      username: 'leapmux-e2e',
      name: 'LeapMux E2E',
      email: 'e2e@leapmux.test',
    })
    return true
  }
  if (url.pathname === '/api/v3/user/status') {
    writeMockJSON(response, 200, {
      code: 0,
      success: true,
      data: {},
      featureSwitches: { allow_byok: 2 },
    })
    return true
  }
  if (url.pathname === '/algo/api/v2/model/list' || url.pathname === '/api/v2/user/plan' || url.pathname === '/ide-text/latest') {
    writeMockJSON(response, 200, { code: 0, success: true, data: {} })
    return true
  }
  return false
}
