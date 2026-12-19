import { IncomingMessage, ServerResponse } from 'node:http'
import { Socket } from 'node:net'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MOCK_IDENTITY_TOKEN } from './mockAgentEnvironment'
import { registerMockModelScenario, removeMockModelScenario } from './mockModelScenario'
import { createMockModelServer } from './mockModelServer'
import { createOpenCodeConsoleSurface, OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX, OPENCODE_CONSOLE_PATH, OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX, OPENCODE_CONSOLE_WORKSPACE, openCodeConsoleBudgets, openCodeGoUsage } from './openCodeConsoleSurface'

const meter = { status: 'ok' as const, percent: 42, resetsAt: '2026-12-17T13:00:00.000Z' }
const usageBody = { rolling: meter, weekly: meter, monthly: meter }
const consoleHeaders = { 'authorization': `Bearer ${MOCK_IDENTITY_TOKEN}`, 'x-org-id': OPENCODE_CONSOLE_WORKSPACE.id }
const goHeaders = { 'authorization': `Bearer ${MOCK_IDENTITY_TOKEN}`, 'x-opencode-org-id': OPENCODE_CONSOLE_WORKSPACE.id }

describe('createOpenCodeConsoleSurface', () => {
  const servers: Awaited<ReturnType<typeof createMockModelServer>>[] = []
  afterEach(async () => {
    await Promise.all(servers.splice(0).map(server => server.close()))
  })

  async function consoleServer(scenarioId: string) {
    const server = await createMockModelServer({
      models: ['opencode-console-test'],
    })
    servers.push(server)
    await registerMockModelScenario(server.url, scenarioId, { steps: [] })
    const control = new URL(`${OPENCODE_CONSOLE_USAGE_CONTROL_PREFIX}${scenarioId}`, server.url)
    const configure = () => fetch(control, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(openCodeGoUsage(usageBody)),
    })
    return {
      server,
      control,
      configure,
      go: new URL('/zen/go/v1/usage', server.url),
      budgets: new URL(`${OPENCODE_CONSOLE_PATH}/api/policies/current-budgets`, server.url),
      config: new URL(`${OPENCODE_CONSOLE_PATH}/api/v2/config`, server.url),
    }
  }

  it('answers the scenario Go usage only to the mocked sign-in and its workspace, and records each request', async () => {
    const { control, configure, go } = await consoleServer('opencode-console-usage')
    expect((await fetch(go, { headers: goHeaders })).status, 'no answer is configured yet').toBe(404)
    expect((await configure()).status).toBe(200)
    expect((await fetch(go)).status).toBe(401)
    expect((await fetch(go, {
      headers: { ...goHeaders, 'x-opencode-org-id': 'wrk_other' },
    })).status).toBe(401)
    expect((await fetch(go, { method: 'POST', headers: goHeaders })).status).toBe(405)
    const answered = await fetch(go, { headers: goHeaders })
    expect(answered.status).toBe(200)
    expect(await answered.json()).toEqual({ usage: usageBody })
    const state = await (await fetch(control)).json()
    expect(state.receipts.map((receipt: { status: number, authorized: boolean }) => [receipt.status, receipt.authorized])).toEqual([
      [401, false],
      [401, false],
      [200, true],
    ])
    expect(JSON.stringify(state)).not.toContain(MOCK_IDENTITY_TOKEN)
  })

  it('answers empty budgets and no account configuration to the mocked sign-in alone', async () => {
    const { budgets, config } = await consoleServer('opencode-console-budgets')
    const read = await fetch(budgets, { headers: consoleHeaders })
    expect(read.status).toBe(200)
    expect(await read.json()).toEqual([])
    expect((await fetch(config, { headers: consoleHeaders })).status).toBe(404)
    expect((await fetch(budgets)).status).toBe(401)
    expect((await fetch(budgets, {
      headers: { ...consoleHeaders, 'x-org-id': 'wrk_other' },
    })).status).toBe(401)
  })

  it('answers the scenario budgets only to the mocked sign-in and its workspace', async () => {
    const { server, budgets } = await consoleServer('opencode-console-scenario-budgets')
    const budget = {
      ruleID: 'rule_all',
      limitDollars: 50,
      spentDollars: 12.4,
      scope: 'each' as const,
      per: 'set' as const,
      coverage: 'all' as const,
      models: [],
      vendors: [],
      picked: false,
      shared: false,
      resetsAt: '2026-12-31T00:00:00.000Z',
    }
    const control = new URL(`${OPENCODE_CONSOLE_BUDGETS_CONTROL_PREFIX}opencode-console-scenario-budgets`, server.url)
    expect((await fetch(control, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(openCodeConsoleBudgets([budget])),
    })).status).toBe(200)
    expect((await fetch(budgets)).status).toBe(401)
    const answered = await fetch(budgets, { headers: consoleHeaders })
    expect(answered.status).toBe(200)
    expect(await answered.json()).toEqual([budget])
    const state = await (await fetch(control)).json()
    expect(state.receipts.map((receipt: { status: number, authorized: boolean }) => [receipt.status, receipt.authorized])).toEqual([
      [401, false],
      [200, true],
    ])
    await removeMockModelScenario(server.url, 'opencode-console-scenario-budgets')
    expect(await (await fetch(budgets, { headers: consoleHeaders })).json(), 'a removed scenario leaves no budget').toEqual([])
  })

  it('forgets the Go usage of a removed scenario', async () => {
    const { server, control, configure, go } = await consoleServer('opencode-console-removed')
    expect((await configure()).status).toBe(200)
    await removeMockModelScenario(server.url, 'opencode-console-removed')
    expect((await fetch(control)).status).toBe(404)
    expect((await fetch(go, { headers: goHeaders })).status).toBe(404)
  })

  it('leaves every other path to the other surfaces', async () => {
    const surface = createOpenCodeConsoleSurface({
      hasScenario: () => false,
    }, { key: MOCK_IDENTITY_TOKEN })
    for (const path of [
      '/api/policies/current-budgets',
      `${OPENCODE_CONSOLE_PATH}/api/other`,
      '/zen/go/v1/other',
      '/v1/chat/completions',
    ]) {
      const request = new IncomingMessage(new Socket())
      request.method = 'GET'
      const response = new ServerResponse(request)
      const end = vi.spyOn(response, 'end').mockImplementation(() => response)
      expect(await surface.handleHttp(request, response, new URL(path, 'http://mock.invalid')), path).toBe(false)
      expect(end).not.toHaveBeenCalled()
    }
  })
})
