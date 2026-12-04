import type { DescMethod, JsonValue } from '@bufbuild/protobuf'
import type { ChannelTransport } from '../../../src/lib/channel'
import { create, fromJson } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ELEVATION_REQUIRED_HEADER, SESSION_COOKIE_NAME } from '~/generated/contracts/headers'
import { MAX_PAGE_LIMIT } from '~/generated/contracts/pagination'
import { AdminSettingsService } from '~/generated/proto/leapmux/v1/admin_pb'
import { AgentProvider, OpenAgentRequestSchema, WorkerAgentService } from '~/generated/proto/leapmux/v1/agent_pb'
import { AuthService } from '~/generated/proto/leapmux/v1/auth_pb'
import { WorkerBrowserService } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SystemService } from '~/generated/proto/leapmux/v1/system_pb'
import { UserService } from '~/generated/proto/leapmux/v1/user_pb'
import { WorkerManagementService } from '~/generated/proto/leapmux/v1/worker_pb'
import { WorkerBrowserAgentPolicy, WorkerSystemService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { WorkerTabService } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { procedureOf } from '~/lib/rpcProcedure'
import { unitWorkingDir } from '~/test-support/unitWorkingDir'
import { ChannelManager } from '../../../src/lib/channel'
import {
  API_POLL_INTERVAL_MS,
  attemptLoginViaAPI,
  callHub,
  clearSmtpViaAPI,
  closeTestChannels,
  configureBrokenSmtpViaAPI,
  deleteAllBrowserProfilesViaAPI,
  deleteAllWorkspacesViaAPI,
  deletePasskeyViaAPI,
  deleteWorkspaceViaAPI,
  elevatedAdminSessionViaAPI,
  freshAdminSessionViaAPI,
  getCurrentUser,
  getTestChannel,
  getWorkerId,
  hubRefusal,
  hubSettingsDrift,
  listCustomizedHubSettingsViaAPI,
  listOnlineWorkerIDsViaAPI,
  listWorkersViaAPI,
  loginViaAPI,
  logoutViaAPI,
  openAgentViaAPI,
  resetHubSettingsViaAPI,
  setWorkerBrowserPolicyViaAPI,
  signUpViaAPI,
  sqliteTextLiteral,
  TEST_ADMIN_PASSWORD,
  TEST_ADMIN_USERNAME,
  verifyEmailViaAPI,
  waitForEmailEnabled,
  waitForNewOnlineWorkerViaAPI,
} from './api'
import { createTestChannelManager } from './e2e-channel'

vi.mock('./e2e-channel', () => ({
  createTestChannelManager: vi.fn(),
}))
vi.mock('./altcha', () => ({
  solveCaptchaViaAPI: vi.fn(async () => ({ payload: 'solved-captcha', honeypot: '' })),
}))

let hubNumber = 0
let hubUrl: string
const callWorker = vi.fn<(...args: unknown[]) => Promise<unknown>>(async () => undefined)
const closeAll = vi.fn()
/** Create a dormant real manager. Reject unexpected transport calls. */
function controlledChannelManager(closeHandler = closeAll) {
  const transport: ChannelTransport = {
    getWorkerHandshakeParams: async () => { throw new Error('The controlled manager must not start a handshake.') },
    openChannel: async () => { throw new Error('The controlled manager must not open a channel.') },
    closeChannel: async () => { throw new Error('The controlled manager must not close a transport channel.') },
    createWebSocket: () => { throw new Error('The controlled manager must not open a WebSocket.') },
  }
  return Object.assign(new ChannelManager(transport, {
    installWakeListener: false,
    spawnSessionWorker: () => {
      throw new Error('The controlled manager must not start a channel session.')
    },
  }), { callWorker, closeAll: closeHandler })
}
const channel = controlledChannelManager()

beforeEach(() => {
  hubUrl = `http://fixture-${hubNumber++}.test`
  callWorker.mockReset()
  callWorker.mockResolvedValue(undefined)
  closeAll.mockReset()
  vi.mocked(createTestChannelManager).mockReset()
  vi.mocked(createTestChannelManager).mockResolvedValue(channel)
})

afterEach(async () => {
  await closeTestChannels(hubUrl)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function deletionResponses(workerTabs: unknown[], onlineWorkers = ['worker-a', 'worker-b']) {
  const fetch = vi.fn(async (input: string | URL | Request) => {
    const url = String(input)
    if (url.endsWith('/DeleteWorkspace'))
      return Response.json({ workerTabs })
    if (url.endsWith('/ListWorkers')) {
      return Response.json({
        workers: onlineWorkers.map(id => ({ id, online: true })),
      })
    }
    throw new Error(`Unexpected request: ${url}`)
  })
  vi.stubGlobal('fetch', fetch)
  return fetch
}

describe('callHub loopback transport', () => {
  it('connects to the IPv4 listener and preserves the session cookie', async () => {
    const transport = vi.fn(async (_url: string, _init?: RequestInit) => Response.json({}))
    vi.stubGlobal('fetch', transport)
    await callHub('http://localhost:43210', 'WorkspaceService/ListWorkspaces', {}, {
      cookie: 'private-session',
      operation: 'Read the private workspace list',
    })
    expect(transport).toHaveBeenCalledOnce()
    const [url, init] = transport.mock.calls[0]!
    expect(url).toBe('http://127.0.0.1:43210/leapmux.v1.WorkspaceService/ListWorkspaces')
    const headers = new Headers(init?.headers)
    expect(headers.get('Cookie')).toBe('private-session')
    expect(init?.method).toBe('POST')
    expect(init?.body).toBe('{}')
  })
})

describe('openAgentViaAPI', () => {
  const server = () => ({ hubUrl, adminToken: 'session', workerId: 'worker-a' })

  /** Stop the Worker request, so the test reads the request that the helper sent. */
  function stopWorkerRequest(): Error {
    const stopped = new Error('The controlled Worker request stopped before tab registration.')
    callWorker.mockRejectedValue(stopped)
    return stopped
  }

  it.each(['', '   ', '\n\t'])('rejects an empty requested native session before it opens a channel: %j', async (agentSessionId) => {
    await expect(openAgentViaAPI(server(), 'workspace', '/project', { agentSessionId }))
      .rejects
      .toThrow('The native session ID must be nonempty')
    expect(createTestChannelManager).not.toHaveBeenCalled()
    expect(callWorker).not.toHaveBeenCalled()
  })

  it('sends the requested native session ID through sessionSource.resumeSessionId', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace', '/project', { agentSessionId: 'native-conversation-42' })).rejects.toBe(stopped)
    expect(callWorker).toHaveBeenCalledTimes(1)
    expect(callWorker.mock.calls[0]?.[0]).toBe('worker-a')
    expect(callWorker.mock.calls[0]?.[1]).toBe(WorkerAgentService.method.openAgent)
    const requestInit = callWorker.mock.calls[0]?.[2] as Parameters<typeof create<typeof OpenAgentRequestSchema>>[1]
    expect(requestInit).toMatchObject({
      workingDir: '/project',
      sessionSource: {
        case: 'resumeSessionId',
        value: 'native-conversation-42',
      },
    })
    const decoded = create(OpenAgentRequestSchema, requestInit)
    expect(decoded.sessionSource).toEqual({
      case: 'resumeSessionId',
      value: 'native-conversation-42',
    })
    // The routing argument specifies the Worker; the request body does not repeat it.
    expect(requestInit).not.toHaveProperty('workerId')
  })

  it('sends forkSource through sessionSource.forkSource and propagates an explicit tabId', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace', unitWorkingDir('/project'), {
      agentProvider: AgentProvider.CODEX,
      tabId: 'explicit-fork-tab',
      title: 'Forked',
      forkSource: { sourceAgentId: 'source-agent-9' },
    })).rejects.toBe(stopped)
    expect(callWorker).toHaveBeenCalledTimes(1)
    const requestInit = callWorker.mock.calls[0]?.[2] as Parameters<typeof create<typeof OpenAgentRequestSchema>>[1]
    expect(requestInit).toMatchObject({
      creation: { tabId: 'explicit-fork-tab' },
      workingDir: '/project',
      agentProvider: AgentProvider.CODEX,
      title: 'Forked',
      sessionSource: {
        case: 'forkSource',
        value: { sourceAgentId: 'source-agent-9' },
      },
    })
    const decoded = create(OpenAgentRequestSchema, requestInit)
    expect(decoded.creation?.tabId).toBe('explicit-fork-tab')
    expect(decoded.sessionSource.case).toBe('forkSource')
    if (decoded.sessionSource.case === 'forkSource')
      expect(decoded.sessionSource.value.sourceAgentId).toBe('source-agent-9')
  })

  it('places the tab in the first tile by default, and in the stated tile when one is given', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace', '/project')).rejects.toBe(stopped)
    await expect(openAgentViaAPI(server(), 'workspace', '/project', { tileId: 'tile-right' })).rejects.toBe(stopped)
    const placements = callWorker.mock.calls.map((call) => {
      const requestInit = call[2] as Parameters<typeof create<typeof OpenAgentRequestSchema>>[1]
      return create(OpenAgentRequestSchema, requestInit).creation?.placement
    })
    expect(placements[0]?.workspaceId).toBe('workspace')
    expect(placements[0]?.destination).toEqual({
      case: 'firstLeaf',
      value: expect.anything(),
    })
    expect(placements[1]?.workspaceId).toBe('workspace')
    expect(placements[1]?.destination).toEqual({ case: 'tileId', value: 'tile-right' })
  })

  it('sends the stated git setup unchanged', async () => {
    const stopped = stopWorkerRequest()
    const gitSetup = {
      mode: {
        case: 'createWorktree' as const,
        value: { branch: 'feature', baseBranch: 'main' },
      },
    }
    await expect(openAgentViaAPI(server(), 'workspace', '/project', { gitSetup })).rejects.toBe(stopped)
    expect(callWorker.mock.calls[0]?.[2]).toMatchObject({ gitSetup })
  })

  it('sends no git setup when none is stated, so the Worker uses the directory as it is', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace', '/project')).rejects.toBe(stopped)
    expect(callWorker.mock.calls[0]?.[2]).not.toHaveProperty('gitSetup')
  })

  it('keeps session creation when no session source is supplied', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace', '/project')).rejects.toBe(stopped)
    expect(callWorker.mock.calls[0]?.[2]).not.toHaveProperty('sessionSource')
  })

  it('sends the model in the options map beside the option values, and the provider', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace', unitWorkingDir('/project'), {
      agentProvider: AgentProvider.CODEX,
      model: 'gpt-mock',
      optionValues: { effort: 'high' },
    })).rejects.toBe(stopped)
    expect(callWorker.mock.calls[0]?.[2]).toMatchObject({
      workingDir: '/project',
      agentProvider: AgentProvider.CODEX,
      options: { effort: 'high', model: 'gpt-mock' },
    })
  })

  it('sends no options map, no provider, and no title for the Worker default', async () => {
    const stopped = stopWorkerRequest()
    await expect(openAgentViaAPI(server(), 'workspace')).rejects.toBe(stopped)
    const request = callWorker.mock.calls[0]?.[2]
    expect(request).toMatchObject({ workingDir: '' })
    expect(request).not.toHaveProperty('options')
    expect(request).not.toHaveProperty('agentProvider')
    expect(request).not.toHaveProperty('title')
  })

  it.each([
    {
      label: 'simultaneous agentSessionId and forkSource',
      options: {
        agentSessionId: 'native-conversation-42',
        forkSource: { sourceAgentId: 'source-agent-9' },
      },
      message: 'agentSessionId and forkSource are mutually exclusive',
    },
    {
      label: 'an empty forkSource.sourceAgentId',
      options: {
        forkSource: { sourceAgentId: '' },
      },
      message: 'forkSource.sourceAgentId must be nonempty',
    },
    {
      label: 'a blank forkSource.sourceAgentId',
      options: {
        forkSource: { sourceAgentId: '   ' },
      },
      message: 'forkSource.sourceAgentId must be nonempty',
    },
    {
      label: 'an empty tabId',
      options: {
        tabId: '',
      },
      message: 'tabId must be nonempty',
    },
    {
      label: 'a blank tabId',
      options: {
        tabId: '  \t ',
      },
      message: 'tabId must be nonempty',
    },
    {
      label: 'an empty tileId',
      options: {
        tileId: '',
      },
      message: 'tileId must be nonempty',
    },
    {
      label: 'a blank tileId',
      options: {
        tileId: ' \n ',
      },
      message: 'tileId must be nonempty',
    },
    {
      label: 'a model given as an option value',
      options: {
        optionValues: { model: 'another-model' },
      },
      message: 'give the model as `model`',
    },
    {
      label: 'a model given twice',
      options: {
        model: 'gpt-mock',
        optionValues: { model: 'another-model' },
      },
      message: 'give the model as `model`',
    },
    {
      label: 'an empty model',
      options: { model: '' },
      message: 'a model needs a model ID',
    },
    {
      label: 'a blank model',
      options: { model: '  ' },
      message: 'a model needs a model ID',
    },
    {
      label: 'an explicit unspecified provider',
      options: { agentProvider: AgentProvider.UNSPECIFIED },
      message: 'must not be UNSPECIFIED',
    },
  ])('refuses $label before it opens a channel', async ({ options, message }) => {
    await expect(openAgentViaAPI(server(), 'workspace', unitWorkingDir('/project'), options)).rejects.toThrow(message)
    expect(createTestChannelManager).not.toHaveBeenCalled()
    expect(callWorker).not.toHaveBeenCalled()
  })
})

describe('workspace deletion cleanup', () => {
  it('closes the tabs from the atomic delete response on every owning worker', async () => {
    const fetch = deletionResponses([
      {
        workerId: 'worker-a',
        tabs: [
          { tabType: 'TAB_TYPE_AGENT', tabId: 'agent-a' },
        ],
      },
      {
        workerId: 'worker-b',
        tabs: [
          { tabType: 'TAB_TYPE_TERMINAL', tabId: 'terminal-b' },
          { tabType: 'TAB_TYPE_IMAGE', tabId: 'image-b' },
          { tabType: 'TAB_TYPE_FILE', tabId: 'file-b' },
        ],
      },
    ])
    await deleteWorkspaceViaAPI(hubUrl, 'session', 'workspace')
    expect(fetch.mock.calls.map(([url]) => String(url).split('/').at(-1)))
      .toEqual(['DeleteWorkspace', 'ListWorkers'])
    expect(callWorker).toHaveBeenCalledTimes(2)
    expect(callWorker.mock.calls.map(call => call[0])).toEqual(['worker-a', 'worker-b'])
    expect(callWorker.mock.calls.map(call => call[1])).toEqual([WorkerTabService.method.cleanupWorkspace, WorkerTabService.method.cleanupWorkspace])
    expect(callWorker.mock.calls[0]?.[2]).toMatchObject({
      tabs: [
        { tabType: TabType.AGENT, tabId: 'agent-a' },
      ],
    })
    expect(callWorker.mock.calls[1]?.[2]).toMatchObject({
      tabs: [
        { tabType: TabType.TERMINAL, tabId: 'terminal-b' },
        { tabType: TabType.IMAGE, tabId: 'image-b' },
        { tabType: TabType.FILE, tabId: 'file-b' },
      ],
    })
  })

  it('does no channel or worker lookup for an empty workspace', async () => {
    const fetch = deletionResponses([])
    await deleteWorkspaceViaAPI(hubUrl, 'session', 'workspace')
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(createTestChannelManager).not.toHaveBeenCalled()
  })

  it('does not wait for an offline worker during cleanup', async () => {
    deletionResponses([
      {
        workerId: 'worker-a',
        tabs: [
          { tabType: 'TAB_TYPE_AGENT', tabId: 'agent-a' },
        ],
      },
    ], [])
    await deleteWorkspaceViaAPI(hubUrl, 'session', 'workspace')
    expect(createTestChannelManager).not.toHaveBeenCalled()
  })

  it('accepts a workspace that the test already deleted', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('', { status: 404 })))
    await expect(deleteWorkspaceViaAPI(hubUrl, 'session', 'workspace')).resolves.toBeUndefined()
    expect(createTestChannelManager).not.toHaveBeenCalled()
  })

  it('reports malformed tab data instead of skipping worker cleanup', async () => {
    deletionResponses([
      {
        workerId: 'worker-a',
        tabs: [
          { tabType: 'TAB_TYPE_UNKNOWN', tabId: 'agent-a' },
        ],
      },
    ])
    await expect(deleteWorkspaceViaAPI(hubUrl, 'session', 'workspace')).rejects.toThrow('cannot decode enum leapmux.v1.TabType from JSON: "TAB_TYPE_UNKNOWN"')
    expect(callWorker).not.toHaveBeenCalled()
  })

  it('attempts every worker cleanup before reporting a failure', async () => {
    deletionResponses([
      {
        workerId: 'worker-a',
        tabs: [
          { tabType: 'TAB_TYPE_AGENT', tabId: 'agent-a' },
        ],
      },
      {
        workerId: 'worker-b',
        tabs: [
          { tabType: 'TAB_TYPE_AGENT', tabId: 'agent-b' },
        ],
      },
    ])
    callWorker.mockRejectedValueOnce(new Error('worker-a failed'))
    await expect(deleteWorkspaceViaAPI(hubUrl, 'session', 'workspace')).rejects.toBeInstanceOf(AggregateError)
    expect(callWorker).toHaveBeenCalledTimes(2)
  })
})

describe('deleteAllWorkspacesViaAPI', () => {
  /** Answer ListWorkspaces with `ids`, and answer each DeleteWorkspace with the status that `statuses` gives its ID. */
  function workspaceResponses(ids: string[], statuses: Record<string, number> = {}) {
    const deleted: string[] = []
    const fetch = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/ListWorkspaces')) {
        return Response.json({
          workspaces: ids.map(id => ({ id })),
        })
      }
      if (url.endsWith('/DeleteWorkspace')) {
        const { workspaceId } = JSON.parse(String(init?.body)) as { workspaceId: string }
        deleted.push(workspaceId)
        const status = statuses[workspaceId] ?? 200
        return status === 200
          ? Response.json({ workerTabs: [] })
          : new Response(`refused ${workspaceId}`, { status })
      }
      throw new Error(`Unexpected request: ${url}`)
    })
    vi.stubGlobal('fetch', fetch)
    return { fetch, deleted }
  }

  it('deletes every workspace of the account', async () => {
    const { deleted } = workspaceResponses(['ws-1', 'ws-2', 'ws-3'])
    await deleteAllWorkspacesViaAPI(hubUrl, 'session')
    expect(deleted.toSorted()).toEqual(['ws-1', 'ws-2', 'ws-3'])
  })

  it('sends no delete for an account with no workspace', async () => {
    const { fetch } = workspaceResponses([])
    await deleteAllWorkspacesViaAPI(hubUrl, 'session')
    expect(fetch).toHaveBeenCalledTimes(1)
  })

  it('tries every delete when one fails, and reports each failure with its cause', async () => {
    const { deleted } = workspaceResponses(['ws-1', 'ws-2', 'ws-3'], { 'ws-1': 500, 'ws-3': 503 })
    const failure = await deleteAllWorkspacesViaAPI(hubUrl, 'session').then(() => null, (error: unknown) => error)
    expect(deleted.toSorted()).toEqual(['ws-1', 'ws-2', 'ws-3'])
    expect(failure).toBeInstanceOf(AggregateError)
    const messages = (failure as AggregateError).errors.map(error => (error as Error).message)
    expect(messages).toEqual([
      'deleteWorkspaceViaAPI(ws-1) failed: WorkspaceService/DeleteWorkspace returned HTTP 500: refused ws-1',
      'deleteWorkspaceViaAPI(ws-3) failed: WorkspaceService/DeleteWorkspace returned HTTP 503: refused ws-3',
    ])
  })

  it('accepts a workspace that is already gone', async () => {
    workspaceResponses(['ws-1'], { 'ws-1': 404 })
    await expect(deleteAllWorkspacesViaAPI(hubUrl, 'session')).resolves.toBeUndefined()
  })
})

describe('hubSettingsDrift', () => {
  const altcha = { key: 'captcha.altcha', valueJson: '{"hmac_key":"<redacted>"}' }

  it('resets only the customized keys that the baseline does not hold', () => {
    const current = [
      altcha,
      { key: 'smtp', valueJson: '{"host":"127.0.0.1"}' },
      { key: 'open_app_registration', valueJson: 'true' },
    ]
    expect(hubSettingsDrift(current, [altcha])).toEqual({
      reset: ['smtp', 'open_app_registration'],
      changedBaseline: [],
    })
  })

  it('reports nothing for a hub at its baseline', () => {
    expect(hubSettingsDrift([altcha], [altcha])).toEqual({ reset: [], changedBaseline: [] })
    expect(hubSettingsDrift([], [])).toEqual({ reset: [], changedBaseline: [] })
  })

  it('reports a baseline key whose stored value changed', () => {
    const changed = { key: 'captcha.altcha', valueJson: '{"hmac_key":"<redacted>","max_number":10}' }
    expect(hubSettingsDrift([changed], [altcha])).toEqual({
      reset: [],
      changedBaseline: ['captcha.altcha'],
    })
  })

  it('reports a baseline key that lost its stored value', () => {
    expect(hubSettingsDrift([], [altcha])).toEqual({
      reset: [],
      changedBaseline: ['captcha.altcha'],
    })
  })
})

describe('resetHubSettingsViaAPI', () => {
  const altcha = { key: 'captcha.altcha', valueJson: '{"hmac_key":"<redacted>"}' }

  /** Answer ListSettings with `values`, and record each later request with its body. */
  function settingsResponses(values: Array<{ key: string, valueJson?: string, customized: boolean }>, failures: Record<string, number> = {}) {
    const requests: Array<{ method: string, body: unknown }> = []
    const fetch = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
      const method = String(input).split('/').at(-1) ?? ''
      requests.push({
        method,
        body: JSON.parse(String(init?.body)),
      })
      const status = failures[method]
      if (status !== undefined)
        return new Response(`refused ${method}`, { status })
      if (method === 'ListSettings')
        return Response.json({ values })
      if (method === 'ElevateSession' || method === 'ResetSettings')
        return Response.json({})
      throw new Error(`Unexpected request: ${method}`)
    })
    vi.stubGlobal('fetch', fetch)
    return requests
  }

  it('resets every customized key outside the baseline in one request', async () => {
    const requests = settingsResponses([
      { ...altcha, customized: true },
      { key: 'smtp', valueJson: '{"host":"127.0.0.1"}', customized: true },
      { key: 'open_app_registration', valueJson: 'true', customized: true },
      { key: 'signup_enabled', customized: false },
    ])
    await resetHubSettingsViaAPI(hubUrl, 'session', {
      baseline: [altcha],
      password: 'secret',
    })
    expect(requests).toEqual([
      { method: 'ListSettings', body: {} },
      {
        method: 'ResetSettings',
        body: {
          keys: ['smtp', 'open_app_registration'],
        },
      },
    ])
  })

  it('elevates once and retries a reset refused for an expired window', async () => {
    let resetCalls = 0
    const requests = recordedRequests((method) => {
      if (method === 'AdminSettingsService/ListSettings') {
        return Response.json({
          values: [
            { key: 'smtp', valueJson: '{}', customized: true },
          ],
        })
      }
      if (method === 'AdminSettingsService/ResetSettings' && resetCalls++ === 0) {
        return new Response('window ended', {
          status: 403,
          headers: { 'Leapmux-Elevation-Required': '1' },
        })
      }
      return Response.json({})
    })

    await resetHubSettingsViaAPI(hubUrl, 'session', { baseline: [], password: 'secret' })

    expect(requests.map(request => request.method)).toEqual([
      'AdminSettingsService/ListSettings',
      'AdminSettingsService/ResetSettings',
      'UserService/ElevateSession',
      'AdminSettingsService/ResetSettings',
    ])
  })

  it('sends no write for a hub at its baseline', async () => {
    const requests = settingsResponses([
      { ...altcha, customized: true },
      { key: 'smtp', customized: false },
    ])
    await resetHubSettingsViaAPI(hubUrl, 'session', {
      baseline: [altcha],
      password: 'secret',
    })
    expect(requests.map(request => request.method)).toEqual(['ListSettings'])
  })

  it('fails for a changed baseline setting before it writes anything', async () => {
    const requests = settingsResponses([
      { key: 'captcha.altcha', valueJson: '{"hmac_key":"<redacted>","max_number":10}', customized: true },
      { key: 'smtp', valueJson: '{}', customized: true },
    ])
    await expect(resetHubSettingsViaAPI(hubUrl, 'session', {
      baseline: [altcha],
      password: 'secret',
    }))
      .rejects
      .toThrow('The hub settings captcha.altcha differ from their values at the start of the run.')
    expect(requests.map(request => request.method)).toEqual(['ListSettings'])
  })

  it('refuses a customized setting with no key', async () => {
    settingsResponses([
      { key: '', valueJson: '{}', customized: true },
    ])
    await expect(resetHubSettingsViaAPI(hubUrl, 'session', { baseline: [], password: 'secret' }))
      .rejects
      .toThrow('customized setting with no key')
  })

  it.each([
    { method: 'ListSettings', message: 'listCustomizedHubSettingsViaAPI failed: AdminSettingsService/ListSettings returned HTTP 403: refused ListSettings' },
    { method: 'ResetSettings', message: 'resetHubSettingsViaAPI(smtp) failed: AdminSettingsService/ResetSettings returned HTTP 403: refused ResetSettings' },
  ])('reports a refused $method with its status and body', async ({ method, message }) => {
    settingsResponses([
      { key: 'smtp', valueJson: '{}', customized: true },
    ], { [method]: 403 })
    await expect(resetHubSettingsViaAPI(hubUrl, 'session', { baseline: [], password: 'secret' })).rejects.toThrow(message)
  })
})

describe('listCustomizedHubSettingsViaAPI', () => {
  it('lists the customized settings through one request when the hub accepts', async () => {
    const requests = recordedRequests(() => Response.json({
      values: [
        { key: 'smtp', valueJson: '{"host":"127.0.0.1"}', customized: true },
        { key: 'signup_enabled', valueJson: 'true', customized: false },
      ],
    }))
    await expect(listCustomizedHubSettingsViaAPI(hubUrl, 'session', 'secret')).resolves.toEqual([
      { key: 'smtp', valueJson: '{"host":"127.0.0.1"}' },
    ])
    expect(requests.map(request => request.method)).toEqual([
      'AdminSettingsService/ListSettings',
    ])
  })

  // A write needs an elevated session, and so does a read after the step-up
  // rule landed. The helper elevates on the MARKER alone, then lists once
  // more: its session is shared with every later cleanup call, so a password
  // check on each run would cost the whole suite.
  it('elevates and lists once more when the hub refuses with the elevation marker', async () => {
    let listCalls = 0
    const requests = recordedRequests((method) => {
      if (method !== 'AdminSettingsService/ListSettings')
        return Response.json({})
      listCalls++
      if (listCalls > 1) {
        return Response.json({
          values: [
            { key: 'smtp', valueJson: '{"host":"127.0.0.1"}', customized: true },
          ],
        })
      }
      return new Response('{"code":"failed_precondition"}', {
        status: 403,
        headers: { [ELEVATION_REQUIRED_HEADER]: '1' },
      })
    })
    await expect(listCustomizedHubSettingsViaAPI(hubUrl, 'session', 'secret')).resolves.toEqual([
      { key: 'smtp', valueJson: '{"host":"127.0.0.1"}' },
    ])
    expect(requests.map(request => request.method)).toEqual([
      'AdminSettingsService/ListSettings',
      'UserService/ElevateSession',
      'AdminSettingsService/ListSettings',
    ])
    expect(requests[1]!.body).toEqual({ currentPassword: 'secret' })
  })
})

describe('test channel initialization', () => {
  it('closes only the selected hub and creates a fresh manager on reuse', async () => {
    const otherClose = vi.fn()
    const other = controlledChannelManager(otherClose)
    await getTestChannel(hubUrl, 'session')
    vi.mocked(createTestChannelManager).mockResolvedValueOnce(other)
    await getTestChannel('http://other.test', 'session')
    try {
      await closeTestChannels(hubUrl)
      expect(closeAll).toHaveBeenCalledOnce()
      expect(otherClose).not.toHaveBeenCalled()
      await getTestChannel(hubUrl, 'session')
      expect(createTestChannelManager).toHaveBeenCalledTimes(3)
    }
    finally {
      await closeTestChannels('http://other.test')
    }
  })

  it('waits for pending initialization before closing its manager', async () => {
    let ready!: (channel: ChannelManager) => void
    vi.mocked(createTestChannelManager).mockReturnValueOnce(new Promise((resolve) => {
      ready = resolve
    }))
    const opened = getTestChannel(hubUrl, 'session')
    let finished = false
    const closed = closeTestChannels(hubUrl).then(() => {
      finished = true
    })
    await Promise.resolve()
    expect(finished).toBe(false)
    ready(channel)
    await Promise.all([opened, closed])
    expect(closeAll).toHaveBeenCalledOnce()
  })

  it('keeps a replacement when a removed initialization rejects', async () => {
    let fail!: (error: Error) => void
    vi.mocked(createTestChannelManager).mockReturnValueOnce(new Promise((_resolve, reject) => {
      fail = reject
    }))
    const first = getTestChannel(hubUrl, 'session').catch(error => error)
    const closing = closeTestChannels(hubUrl)
    await getTestChannel(hubUrl, 'session')
    fail(new Error('old initialization failed'))
    await Promise.all([first, closing])
    await getTestChannel(hubUrl, 'session')
    expect(createTestChannelManager).toHaveBeenCalledTimes(2)
  })

  it('shares an in-flight connection attempt', async () => {
    await Promise.all([
      getTestChannel(hubUrl, 'session'),
      getTestChannel(hubUrl, 'session'),
    ])
    await getTestChannel(hubUrl, 'session')
    expect(createTestChannelManager).toHaveBeenCalledTimes(1)
  })

  it('permits a new connection after an initialization failure', async () => {
    const error = new Error('hub unavailable')
    vi.mocked(createTestChannelManager).mockRejectedValueOnce(error)
    await expect(getTestChannel(hubUrl, 'session')).rejects.toBe(error)
    await expect(getTestChannel(hubUrl, 'session')).resolves.toBe(channel)
    expect(createTestChannelManager).toHaveBeenCalledTimes(2)
  })
})

describe('waitForNewOnlineWorkerViaAPI', () => {
  it('returns the actual new online identity and excludes old or offline Workers', async () => {
    const fetch = vi.fn(async () => Response.json({
      workers: [
        { id: 'old-worker', online: true },
        { id: 'offline-worker', online: false },
        { id: 'new-worker', online: true },
      ],
    }))
    vi.stubGlobal('fetch', fetch)
    await expect(waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set(['old-worker']))).resolves.toBe('new-worker')
    expect(fetch).toHaveBeenCalledOnce()
  })

  it('rejects an aborted online wait before any HTTP request', async () => {
    const abort = new AbortController()
    const reason = new Error('The Worker already stopped.')
    abort.abort(reason)
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    await expect(waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set(), undefined, abort.signal)).rejects.toBe(reason)
    expect(fetch).not.toHaveBeenCalled()
  })

  it('cancels the actual in-flight HTTP request', async () => {
    const abort = new AbortController()
    const reason = new Error('The Worker failed during registration.')
    let entered!: () => void
    const requested = new Promise<void>((resolve) => {
      entered = resolve
    })
    const fetch = vi.fn((_url: string, init: RequestInit) => {
      const signal = init.signal
      if (!signal)
        throw new Error('The online HTTP request received no AbortSignal.')
      entered()
      return new Promise<Response>((_, reject) => {
        signal.addEventListener('abort', () => reject(signal.reason), { once: true })
      })
    })
    vi.stubGlobal('fetch', fetch)
    const waiting = waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set(), undefined, abort.signal)
    await requested
    const rejected = expect(waiting).rejects.toBe(reason)
    abort.abort(reason)
    await rejected
    expect(fetch).toHaveBeenCalledOnce()
  })

  it('cancels the polling interval without another request or retained timer', async () => {
    vi.useFakeTimers()
    const abort = new AbortController()
    const reason = new Error('The Worker stopped before it reached online state.')
    const fetch = vi.fn(async () => Response.json({ workers: [] }))
    vi.stubGlobal('fetch', fetch)
    const waiting = waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set(), undefined, abort.signal)
    await vi.advanceTimersByTimeAsync(0)
    expect(vi.getTimerCount()).toBe(1)
    const rejected = expect(waiting).rejects.toBe(reason)
    abort.abort(reason)
    await rejected
    expect(vi.getTimerCount()).toBe(0)
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS)
    expect(fetch).toHaveBeenCalledOnce()
  })

  it('rejects an identity if cancellation arrives while the HTTP body decodes', async () => {
    const abort = new AbortController()
    const reason = new Error('The Worker stopped while its identity decoded.')
    let entered!: () => void
    let finishBody!: (value: unknown) => void
    const decoding = new Promise<void>((resolve) => {
      entered = resolve
    })
    const response = Response.json({})
    vi.spyOn(response, 'json').mockImplementation(() => {
      entered()
      return new Promise((resolve) => {
        finishBody = resolve
      })
    })
    vi.stubGlobal('fetch', vi.fn(async () => response))
    const waiting = waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set(), undefined, abort.signal)
    await decoding
    const rejected = expect(waiting).rejects.toBe(reason)
    abort.abort(reason)
    finishBody({
      workers: [
        { id: 'stopped-worker', online: true },
      ],
    })
    await rejected
  })

  it('keeps polling through a failed read and gives the last failure as the cause of the timeout', async () => {
    vi.useFakeTimers()
    const fetch = vi.fn(async () => new Response('worker table locked', { status: 503 }))
    vi.stubGlobal('fetch', fetch)
    const waiting = waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set(), API_POLL_INTERVAL_MS * 2)
    const outcome = waiting.then(() => null, (error: unknown) => error)
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS * 3)
    const failure = await outcome
    expect(failure).toBeInstanceOf(Error)
    expect((failure as Error).message).toContain('no new worker came online')
    expect(((failure as Error).cause as Error).message)
      .toBe('listWorkersViaAPI failed: WorkerManagementService/ListWorkers returned HTTP 503: worker table locked')
    expect(fetch.mock.calls.length).toBeGreaterThanOrEqual(2)
  })

  it('fails at once when a read cannot reach the hub', async () => {
    const unreachable = new TypeError('fetch failed')
    const fetch = vi.fn(async () => {
      throw unreachable
    })
    vi.stubGlobal('fetch', fetch)
    await expect(waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set())).rejects.toMatchObject({
      message: 'listWorkersViaAPI could not reach the hub (WorkerManagementService/ListWorkers): TypeError: fetch failed',
      cause: unreachable,
    })
    expect(fetch).toHaveBeenCalledOnce()
  })

  it('returns a worker that comes online after a failed read', async () => {
    vi.useFakeTimers()
    const fetch = vi.fn<() => Promise<Response>>()
      .mockResolvedValueOnce(new Response('restarting', { status: 503 }))
      .mockImplementation(async () => Response.json({
        workers: [
          { id: 'late-worker', online: true },
        ],
      }))
    vi.stubGlobal('fetch', fetch)
    const waiting = waitForNewOnlineWorkerViaAPI(hubUrl, 'private-token', new Set())
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS)
    await expect(waiting).resolves.toBe('late-worker')
    expect(fetch).toHaveBeenCalledTimes(2)
  })
})

describe('waitForEmailEnabled', () => {
  it('reads again until the hub reports email enabled', async () => {
    vi.useFakeTimers()
    const fetch = vi.fn<() => Promise<Response>>()
      .mockResolvedValueOnce(Response.json({ emailEnabled: false }))
      .mockImplementation(async () => Response.json({ emailEnabled: true }))
    vi.stubGlobal('fetch', fetch)
    const waiting = waitForEmailEnabled(hubUrl)
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS)
    await expect(waiting).resolves.toBeUndefined()
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(fetch).toHaveBeenCalledWith(`${hubUrl}${procedureOf(SystemService.method.getSystemInfo)}`, expect.anything())
  })

  it('reads again after a refused read', async () => {
    vi.useFakeTimers()
    const fetch = vi.fn<() => Promise<Response>>()
      .mockResolvedValueOnce(new Response('settings reload', { status: 503 }))
      .mockImplementation(async () => Response.json({ emailEnabled: true }))
    vi.stubGlobal('fetch', fetch)
    const waiting = waitForEmailEnabled(hubUrl)
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS)
    await expect(waiting).resolves.toBeUndefined()
  })

  it('states the hub reason of the last refused read when email never becomes enabled', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"code":"unavailable","message":"settings store closed"}', { status: 503 })))
    const outcome = waitForEmailEnabled(hubUrl, API_POLL_INTERVAL_MS * 2).then(() => null, (error: unknown) => error)
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS * 3)
    const failure = await outcome
    expect(failure).toBeInstanceOf(Error)
    expect((failure as Error).message).toContain('settings store closed')
  })

  it('fails at once when a read cannot reach the hub', async () => {
    const fetch = vi.fn(async () => {
      throw new TypeError('fetch failed')
    })
    vi.stubGlobal('fetch', fetch)
    await expect(waitForEmailEnabled(hubUrl)).rejects.toThrow('could not reach the hub (SystemService/GetSystemInfo)')
    expect(fetch).toHaveBeenCalledOnce()
  })
})

/** Record each request that reaches `fetch`, and answer it with `answer`. */
function recordedRequests(answer: (method: string) => Response) {
  const requests: Array<{ url: string, method: string, headers: Record<string, string>, body: unknown, redirect?: RequestRedirect }> = []
  vi.stubGlobal('fetch', vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input)
    const method = url.split('.v1.').at(-1) ?? ''
    requests.push({
      url,
      method,
      headers: init?.headers as Record<string, string>,
      body: JSON.parse(String(init?.body)),
      ...(init?.redirect
        ? { redirect: init.redirect }
        : {}),
    })
    return answer(method)
  }))
  return requests
}

/**
 * Require that a recorded hub request travels to the procedure of `method`, and that its JSON body decodes as the
 * input of `method`. The decode refuses an unknown field, so a body field that the proto no longer declares fails here.
 */
function expectHubRequest(request: { url: string, body: unknown } | undefined, method: DescMethod) {
  expect(request?.url).toBe(`${hubUrl}${procedureOf(method)}`)
  expect(() => fromJson(method.input, request?.body as JsonValue)).not.toThrow()
}

/** Answer with `json` after it decodes as the output of `method`, so the fixture holds only a shape that the hub sends. */
function hubAnswer(method: DescMethod, json: JsonValue): Response {
  fromJson(method.output, json)
  return Response.json(json)
}

describe('callHub', () => {
  it('posts the JSON body with the session cookie and returns the JSON answer', async () => {
    const requests = recordedRequests(() => Response.json({ workspaceId: 'ws-9' }))
    await expect(callHub(hubUrl, 'WorkspaceService/CreateWorkspace', { title: 'Docs' }, { cookie: `${SESSION_COOKIE_NAME}=s1`, operation: 'unit' }))
      .resolves
      .toEqual({ workspaceId: 'ws-9' })
    expect(requests).toEqual([
      {
        url: `${hubUrl}/leapmux.v1.WorkspaceService/CreateWorkspace`,
        method: 'WorkspaceService/CreateWorkspace',
        headers: { 'Content-Type': 'application/json', 'Cookie': `${SESSION_COOKIE_NAME}=s1` },
        body: { title: 'Docs' },
      },
    ])
  })

  it('sends no cookie for an RPC that needs no session', async () => {
    const requests = recordedRequests(() => Response.json({}))
    await callHub(hubUrl, 'SystemService/GetSystemInfo', {}, { operation: 'unit' })
    expect(requests[0]?.headers).toEqual({ 'Content-Type': 'application/json' })
  })

  it('states the operation, the RPC, the status, and the hub reason of a refusal', async () => {
    recordedRequests(() => new Response('{"code":"permission_denied","message":"admin only"}', { status: 403 }))
    await expect(callHub(hubUrl, 'AdminSettingsService/ListSettings', {}, { cookie: 'c', operation: 'listSettings(unit)' }))
      .rejects
      .toThrow('listSettings(unit) failed: AdminSettingsService/ListSettings returned HTTP 403: {"code":"permission_denied","message":"admin only"}')
  })

  // Node's fetch reports a transport failure as a bare "fetch failed". Its cause holds the reason, and the HTTP parser
  // of undici keeps the bytes that it refused in `data`.
  it('states the operation and the bytes that the HTTP parser refused when the request fails in transport', async () => {
    const parserError = Object.assign(new Error('Response does not match the HTTP/1.1 protocol (Expected HTTP/, RTSP/ or ICE/)'), {
      name: 'HTTPParserError',
      code: 'HPE_INVALID_CONSTANT',
      data: '\u0000\u0000\u0012\u0004',
    })
    const failure = new TypeError('fetch failed', { cause: parserError })
    vi.stubGlobal('fetch', vi.fn(async () => {
      throw failure
    }))
    const call = callHub(hubUrl, 'UserService/ElevateSession', {}, { cookie: 'c', operation: 'elevateSessionViaAPI' })
    await expect(call).rejects.toThrow('elevateSessionViaAPI could not reach the hub (UserService/ElevateSession): '
      + 'TypeError: fetch failed; HTTPParserError HPE_INVALID_CONSTANT: Response does not match the HTTP/1.1 protocol '
      + '(Expected HTTP/, RTSP/ or ICE/); the refused bytes: "\\u0000\\u0000\\u0012\\u0004"')
    await expect(call).rejects.toMatchObject({ cause: failure })
  })

  it('keeps the error of a request that its caller aborted', async () => {
    const controller = new AbortController()
    controller.abort()
    const aborted = new DOMException('This operation was aborted', 'AbortError')
    vi.stubGlobal('fetch', vi.fn(async () => {
      throw aborted
    }))
    await expect(callHub(hubUrl, 'WorkerManagementService/ListWorkers', {}, { cookie: 'c', signal: controller.signal, operation: 'unit' }))
      .rejects
      .toBe(aborted)
  })
})

describe('hubRefusal', () => {
  it('reads the code and the message of a Connect error', async () => {
    const res = new Response('{"code":"unauthenticated","message":"invalid credentials"}', { status: 401 })
    await expect(hubRefusal(res)).resolves.toEqual({ code: 'unauthenticated', message: 'invalid credentials' })
  })

  it('reads an absent message as empty', async () => {
    await expect(hubRefusal(new Response('{"code":"not_found"}', { status: 404 }))).resolves.toEqual({ code: 'not_found', message: '' })
  })

  it('throws for a successful response, so an expected refusal cannot pass on an accepted request', async () => {
    await expect(hubRefusal(Response.json({ user: {} }))).rejects.toThrow('the test expects a refusal')
  })

  it.each([
    { label: 'a body that is not JSON', body: '<html>Bad gateway</html>' },
    { label: 'a JSON body with no code', body: '{"message":"no code"}' },
    { label: 'a JSON body whose code is not text', body: '{"code":16}' },
  ])('throws for $label', async ({ body }) => {
    await expect(hubRefusal(new Response(body, { status: 502 }))).rejects.toThrow('holds no Connect error')
  })
})

describe('attemptLoginViaAPI', () => {
  it('sends the solved captcha fields with the credentials and returns a refusal as it is', async () => {
    const requests = recordedRequests(() => new Response('{"code":"unauthenticated","message":"invalid credentials"}', { status: 401 }))
    const res = await attemptLoginViaAPI(hubUrl, 'alice', 'old-password')
    expect(res.status).toBe(401)
    expect(requests).toEqual([
      {
        url: `${hubUrl}/leapmux.v1.AuthService/Login`,
        method: 'AuthService/Login',
        headers: { 'Content-Type': 'application/json' },
        body: {
          username: 'alice',
          password: 'old-password',
          captcha: { payload: 'solved-captcha', honeypot: '' },
        },
        redirect: 'manual',
      },
    ])
    expectHubRequest(requests[0], AuthService.method.login)
  })
})

describe('loginViaAPI', () => {
  it('returns the session cookie of an accepted sign-in', async () => {
    recordedRequests(() => new Response('{}', {
      headers: { 'Set-Cookie': `${SESSION_COOKIE_NAME}=abc; Path=/; HttpOnly` },
    }))
    await expect(loginViaAPI(hubUrl, 'alice', 'secret')).resolves.toBe(`${SESSION_COOKIE_NAME}=abc`)
  })

  it('states the hub reason of a refused sign-in', async () => {
    recordedRequests(() => new Response('{"code":"unauthenticated","message":"invalid credentials"}', { status: 401 }))
    await expect(loginViaAPI(hubUrl, 'alice', 'wrong')).rejects.toThrow('loginViaAPI failed: AuthService/Login returned HTTP 401: {"code":"unauthenticated","message":"invalid credentials"}')
  })
})

describe('freshAdminSessionViaAPI', () => {
  it('signs in as the test administrator and drops the sign-in window', async () => {
    const requests = recordedRequests(() => new Response('{}', {
      headers: { 'Set-Cookie': `${SESSION_COOKIE_NAME}=fresh; Path=/` },
    }))
    await expect(freshAdminSessionViaAPI(hubUrl)).resolves.toBe(`${SESSION_COOKIE_NAME}=fresh`)
    expect(requests.map(request => [request.method, request.body])).toEqual([
      [
        'AuthService/Login',
        {
          username: TEST_ADMIN_USERNAME,
          password: TEST_ADMIN_PASSWORD,
          captcha: { payload: 'solved-captcha', honeypot: '' },
        },
      ],
      [
        'UserService/DropElevation',
        {},
      ],
    ])
  })
})

describe('elevatedAdminSessionViaAPI', () => {
  it('signs in as the test administrator, then elevates that new session with the password', async () => {
    const requests = recordedRequests(method => method === 'AuthService/Login'
      ? new Response('{}', {
          headers: { 'Set-Cookie': `${SESSION_COOKIE_NAME}=own; Path=/` },
        })
      : Response.json({}))
    await expect(elevatedAdminSessionViaAPI(hubUrl)).resolves.toBe(`${SESSION_COOKIE_NAME}=own`)
    expect(requests.map(request => [request.method, request.headers.Cookie, request.body])).toEqual([
      [
        'AuthService/Login',
        undefined,
        {
          username: TEST_ADMIN_USERNAME,
          password: TEST_ADMIN_PASSWORD,
          captcha: { payload: 'solved-captcha', honeypot: '' },
        },
      ],
      [
        'UserService/ElevateSession',
        `${SESSION_COOKIE_NAME}=own`,
        { currentPassword: TEST_ADMIN_PASSWORD },
      ],
    ])
  })

  it('returns no session when the elevation is refused', async () => {
    recordedRequests(method => method === 'AuthService/Login'
      ? new Response('{}', {
          headers: { 'Set-Cookie': `${SESSION_COOKIE_NAME}=own; Path=/` },
        })
      : new Response('{"code":"permission_denied"}', { status: 403 }))
    await expect(elevatedAdminSessionViaAPI(hubUrl)).rejects.toThrow('elevateSessionViaAPI failed')
  })
})

describe('logoutViaAPI', () => {
  it('ends the session of the cookie', async () => {
    const requests = recordedRequests(() => Response.json({}))
    await logoutViaAPI(hubUrl, `${SESSION_COOKIE_NAME}=s2`)
    expect(requests.map(request => [request.method, request.headers.Cookie])).toEqual([
      ['AuthService/Logout', `${SESSION_COOKIE_NAME}=s2`],
    ])
  })

  it('throws for a refused logout', async () => {
    recordedRequests(() => new Response('gone', { status: 500 }))
    await expect(logoutViaAPI(hubUrl, `${SESSION_COOKIE_NAME}=s2`)).rejects.toThrow('logoutViaAPI failed: AuthService/Logout returned HTTP 500: gone')
  })
})

describe('getCurrentUser', () => {
  const user = {
    id: 'u-1',
    username: 'alice',
    displayName: 'Alice',
    isAdmin: true,
    email: 'alice@test.local',
  }

  it('reads the user from the session report of the reply', async () => {
    const requests = recordedRequests(() => hubAnswer(AuthService.method.getCurrentUser, {
      sessionReport: { user },
    }))
    await expect(getCurrentUser(hubUrl, `${SESSION_COOKIE_NAME}=s1`)).resolves.toEqual(user)
    expectHubRequest(requests[0], AuthService.method.getCurrentUser)
    expect(requests[0]?.headers.Cookie).toBe(`${SESSION_COOKIE_NAME}=s1`)
  })

  it.each([
    { label: 'no session report', answer: {} },
    {
      label: 'a session report with no user',
      answer: {
        sessionReport: {
          emailVerification: { verificationRequired: true },
        },
      },
    },
  ])('refuses a reply with $label', async ({ answer }) => {
    recordedRequests(() => hubAnswer(AuthService.method.getCurrentUser, answer))
    await expect(getCurrentUser(hubUrl, 'c')).rejects.toThrow('getCurrentUser: the GetCurrentUser reply carries no user')
  })
})

describe('signUpViaAPI', () => {
  it('sends the solved captcha as one proof beside the account fields, and returns the session cookie', async () => {
    const requests = recordedRequests(() => new Response('{}', {
      headers: { 'Set-Cookie': `${SESSION_COOKIE_NAME}=new; Path=/; HttpOnly` },
    }))
    await expect(signUpViaAPI(hubUrl, 'bob', 'secret', 'Bob', 'bob@test.local')).resolves.toBe(`${SESSION_COOKIE_NAME}=new`)
    expect(requests).toHaveLength(1)
    expectHubRequest(requests[0], AuthService.method.signUp)
    expect(requests[0]?.body).toEqual({
      username: 'bob',
      password: 'secret',
      displayName: 'Bob',
      email: 'bob@test.local',
      captcha: { payload: 'solved-captcha', honeypot: '' },
    })
    expect(requests[0]?.redirect).toBe('manual')
  })
})

describe('verifyEmailViaAPI', () => {
  it('sends the verification token and the solved captcha proof with the session cookie', async () => {
    const requests = recordedRequests(() => Response.json({}))
    await verifyEmailViaAPI(hubUrl, `${SESSION_COOKIE_NAME}=s3`, 'token-1')
    expect(requests).toHaveLength(1)
    expectHubRequest(requests[0], UserService.method.verifyEmail)
    expect(requests[0]?.body).toEqual({
      verificationToken: 'token-1',
      captcha: { payload: 'solved-captcha', honeypot: '' },
    })
    expect(requests[0]?.headers.Cookie).toBe(`${SESSION_COOKIE_NAME}=s3`)
  })
})

describe('listWorkersViaAPI', () => {
  it('reads each worker with its online state, and an absent state as offline', async () => {
    recordedRequests(() => Response.json({
      workers: [
        { id: 'w-1', online: true },
        { id: 'w-2' },
      ],
    }))
    await expect(listWorkersViaAPI(hubUrl, 'c')).resolves.toEqual([
      { id: 'w-1', online: true },
      { id: 'w-2', online: false },
    ])
  })

  it('reads an absent workers field as no worker', async () => {
    recordedRequests(() => Response.json({}))
    await expect(listWorkersViaAPI(hubUrl, 'c')).resolves.toEqual([])
  })

  it('reads every page through the previous page\'s cursor', async () => {
    let call = 0
    const requests = recordedRequests(() => {
      call++
      return call === 1
        ? hubAnswer(WorkerManagementService.method.listWorkers, {
            workers: [
              { id: 'w-1', online: true },
            ],
            page: { nextCursor: 'c1' },
          })
        : hubAnswer(WorkerManagementService.method.listWorkers, {
            workers: [
              { id: 'w-2', online: true },
            ],
            page: { nextCursor: '' },
          })
    })
    await expect(listWorkersViaAPI(hubUrl, 'c')).resolves.toEqual([
      { id: 'w-1', online: true },
      { id: 'w-2', online: true },
    ])
    expect(requests.map(r => r.body)).toEqual([
      {
        page: { limit: MAX_PAGE_LIMIT, cursor: '' },
      },
      {
        page: { limit: MAX_PAGE_LIMIT, cursor: 'c1' },
      },
    ])
    for (const request of requests)
      expectHubRequest(request, WorkerManagementService.method.listWorkers)
  })

  it('fails after its page limit when the hub reports a new cursor on every page', async () => {
    let page = 0
    const requests = recordedRequests(() => {
      page++
      return hubAnswer(WorkerManagementService.method.listWorkers, {
        workers: [
          { id: `w-${page}`, online: true },
        ],
        page: { nextCursor: `c${page}` },
      })
    })
    await expect(listWorkersViaAPI(hubUrl, 'c')).rejects.toThrow('listWorkersViaAPI read 100 pages and the hub still reported more.')
    expect(requests).toHaveLength(100)
    expect(requests.at(-1)?.body).toEqual({
      page: { limit: MAX_PAGE_LIMIT, cursor: 'c99' },
    })
  })

  it('fails when the hub repeats a cursor instead of looping', async () => {
    recordedRequests(() => Response.json({
      workers: [
        { id: 'w-1' },
      ],
      page: { nextCursor: 'stuck' },
    }))
    await expect(listWorkersViaAPI(hubUrl, 'c')).rejects.toThrow('the same cursor twice: stuck')
  })

  it('refuses a worker with no ID', async () => {
    recordedRequests(() => Response.json({
      workers: [
        { online: true },
      ],
    }))
    await expect(listWorkersViaAPI(hubUrl, 'c')).rejects.toThrow('a worker with no ID')
  })
})

describe('listOnlineWorkerIDsViaAPI', () => {
  it('returns only the online workers', async () => {
    recordedRequests(() => Response.json({
      workers: [
        { id: 'on', online: true },
        { id: 'off', online: false },
      ],
    }))
    await expect(listOnlineWorkerIDsViaAPI(hubUrl, 'c')).resolves.toEqual(['on'])
  })
})

describe('getWorkerId', () => {
  it('waits until the first worker is online and returns its ID', async () => {
    vi.useFakeTimers()
    const fetch = vi.fn<() => Promise<Response>>()
      .mockResolvedValueOnce(Response.json({
        workers: [
          { id: 'w-1', online: false },
        ],
      }))
      .mockImplementation(async () => Response.json({
        workers: [
          { id: 'w-1', online: true },
        ],
      }))
    vi.stubGlobal('fetch', fetch)
    const waiting = getWorkerId(hubUrl, 'c')
    await vi.advanceTimersByTimeAsync(API_POLL_INTERVAL_MS)
    await expect(waiting).resolves.toBe('w-1')
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('throws a refused read at once', async () => {
    recordedRequests(() => new Response('admin only', { status: 403 }))
    await expect(getWorkerId(hubUrl, 'c')).rejects.toThrow('listWorkersViaAPI failed: WorkerManagementService/ListWorkers returned HTTP 403: admin only')
  })
})

describe('configureBrokenSmtpViaAPI', () => {
  it('writes an SMTP relay on loopback port 1, where nothing listens', async () => {
    const requests = recordedRequests(() => Response.json({}))
    await configureBrokenSmtpViaAPI(hubUrl, 'admin-cookie')
    expect(requests).toHaveLength(1)
    expectHubRequest(requests[0], AdminSettingsService.method.updateSettings)
    const body = requests[0]?.body as { writes: Array<{ key: string, partialJson: string }> }
    expect(body.writes).toHaveLength(1)
    expect(body.writes[0]?.key).toBe('smtp')
    expect(JSON.parse(body.writes[0]?.partialJson ?? '')).toEqual({
      host: '127.0.0.1',
      port: 1,
      from_address: 'hub@test.local',
      tls_mode: 'none',
    })
  })
})

describe('clearSmtpViaAPI', () => {
  it('resets the SMTP setting in one ResetSettings request', async () => {
    const requests = recordedRequests(() => Response.json({}))
    await clearSmtpViaAPI(hubUrl, 'admin-cookie')
    expect(requests).toHaveLength(1)
    expectHubRequest(requests[0], AdminSettingsService.method.resetSettings)
    expect(requests[0]?.body).toEqual({
      keys: ['smtp'],
    })
    expect(requests[0]?.headers.Cookie).toBe('admin-cookie')
  })
})

describe('deletePasskeyViaAPI', () => {
  it('states the passkey and the hub reason of a refused delete', async () => {
    recordedRequests(() => new Response('{"code":"failed_precondition"}', { status: 400 }))
    await expect(deletePasskeyViaAPI(hubUrl, 'c', 'pk-1')).rejects.toThrow('deletePasskeyViaAPI(pk-1) failed: UserService/DeletePasskey returned HTTP 400: {"code":"failed_precondition"}')
  })
})

describe('sqliteTextLiteral', () => {
  it('quotes a plain value', () => {
    expect(sqliteTextLiteral('alice')).toBe('\'alice\'')
  })

  it('doubles each quote character, so the value cannot end the literal', () => {
    expect(sqliteTextLiteral('o\'brien\'; DROP TABLE users; --')).toBe('\'o\'\'brien\'\'; DROP TABLE users; --\'')
  })

  it('quotes an empty value', () => {
    expect(sqliteTextLiteral('')).toBe('\'\'')
  })

  it('refuses a NUL character, which the sqlite3 command line cannot carry', () => {
    expect(() => sqliteTextLiteral('a\0b')).toThrow('NUL')
  })
})

describe('setWorkerBrowserPolicyViaAPI', () => {
  const server = () => ({ hubUrl, adminToken: 'session', workerId: 'worker-a' })

  it.each([
    { name: 'OFF', policy: WorkerBrowserAgentPolicy.OFF },
    { name: 'ASK', policy: WorkerBrowserAgentPolicy.ASK },
    { name: 'ON', policy: WorkerBrowserAgentPolicy.ON },
  ])('sets the agent policy $name on the Worker through the channel of the admin session', async ({ policy }) => {
    await setWorkerBrowserPolicyViaAPI(server(), policy)

    expect(createTestChannelManager).toHaveBeenCalledExactlyOnceWith(hubUrl, 'session')
    expect(callWorker).toHaveBeenCalledExactlyOnceWith('worker-a', WorkerSystemService.method.updateWorkerBrowserPolicy, { agentPolicy: policy })
  })

  it('refuses UNSPECIFIED before it opens a channel', async () => {
    await expect(setWorkerBrowserPolicyViaAPI(server(), WorkerBrowserAgentPolicy.UNSPECIFIED)).rejects.toThrow('give OFF, ASK, or ON, not UNSPECIFIED')
    expect(createTestChannelManager).not.toHaveBeenCalled()
    expect(callWorker).not.toHaveBeenCalled()
  })

  it('passes on a refusal of the Worker', async () => {
    const refusal = new Error('the Worker refused the policy')
    callWorker.mockRejectedValueOnce(refusal)

    await expect(setWorkerBrowserPolicyViaAPI(server(), WorkerBrowserAgentPolicy.ON)).rejects.toBe(refusal)
  })
})

describe('deleteAllBrowserProfilesViaAPI', () => {
  const server = () => ({ hubUrl, adminToken: 'session', workerId: 'worker-a' })

  /** Answer ListBrowserProfiles with `profiles`, and every other call with nothing. */
  function profilesAnswer(profiles: string[]) {
    callWorker.mockImplementation(async (_workerId, method) => method === WorkerBrowserService.method.listBrowserProfiles
      ? { profiles }
      : undefined)
  }

  it('lists the profiles of the Worker, then deletes each one in order', async () => {
    profilesAnswer(['qa', 'work'])

    await deleteAllBrowserProfilesViaAPI(server())

    expect(createTestChannelManager).toHaveBeenCalledExactlyOnceWith(hubUrl, 'session')
    expect(callWorker.mock.calls).toEqual([
      ['worker-a', WorkerBrowserService.method.listBrowserProfiles, {}],
      [
        'worker-a',
        WorkerBrowserService.method.deleteBrowserProfile,
        { profile: 'qa' },
      ],
      [
        'worker-a',
        WorkerBrowserService.method.deleteBrowserProfile,
        { profile: 'work' },
      ],
    ])
  })

  it('deletes nothing for a Worker that has no profile', async () => {
    profilesAnswer([])

    await deleteAllBrowserProfilesViaAPI(server())

    expect(callWorker.mock.calls.map(call => call[1])).toEqual([WorkerBrowserService.method.listBrowserProfiles])
  })

  it('deletes every other profile when one delete is refused, and then reports the refusal', async () => {
    const refusal = new Error('the profile qa is in use')
    callWorker.mockImplementation(async (_workerId, method, request) => {
      if (method === WorkerBrowserService.method.listBrowserProfiles) {
        return {
          profiles: ['qa', 'e2e'],
        }
      }
      if ((request as { profile?: string }).profile === 'qa')
        throw refusal
      return {}
    })

    const failure = await deleteAllBrowserProfilesViaAPI(server()).then(() => undefined, (error: unknown) => error)
    expect(failure).toBeInstanceOf(AggregateError)
    expect((failure as AggregateError).errors).toEqual([refusal])
    expect(callWorker.mock.calls.slice(1).map(call => call[2])).toEqual([
      { profile: 'qa' },
      { profile: 'e2e' },
    ])
  })

  it('passes on a failure to list the profiles, and deletes nothing', async () => {
    const failure = new Error('the Worker is offline')
    callWorker.mockRejectedValueOnce(failure)

    await expect(deleteAllBrowserProfilesViaAPI(server())).rejects.toBe(failure)
    expect(callWorker).toHaveBeenCalledOnce()
  })
})
