import type { ServerInfo } from '../fixtures'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { readFile, rm } from 'node:fs/promises'
import { createServer } from 'node:http'
import { join } from 'node:path'
import process from 'node:process'
import { isObject } from '../../../src/lib/jsonPick'
import { deferred } from '../../../src/test-support/async'
import { withCleanup } from './cleanup'

const instance = 'LEAPMUX_E2E_HERMES_INSTANCE'
const endpoint = 'LEAPMUX_E2E_HERMES_GATEWAY_URL'
const token = 'LEAPMUX_E2E_HERMES_GATEWAY_TOKEN'

export const gatewayCommand = 'env -u LEAPMUX_E2E_HERMES_INSTANCE -u LEAPMUX_E2E_HERMES_GATEWAY_URL -u LEAPMUX_E2E_HERMES_GATEWAY_TOKEN LEAPMUX_E2E_HERMES_FIXTURE=1 task test-e2e -- --workers=1 tests/e2e/hermes-gateway-restart.spec.ts tests/e2e/179-mobile-tabs-touch.spec.ts'

export function hasIsolatedGatewaySuite(env: NodeJS.ProcessEnv = process.env) {
  return env.LEAPMUX_E2E_HERMES_FIXTURE === '1' && [instance, endpoint, token].every(key => !(key in env))
}

type Refusal = 'STALE' | 'BUSY' | 'UNVERIFIED' | 'UNSUPPORTED' | 'UNCONFIRMED'
export interface FixtureService {
  id: string
  review: 'REVIEWED_SYSTEMD_SHARED' | 'REVIEWED_SYSTEMD_PRIVATE' | 'REVIEWED_LAUNCH_AGENT' | Refusal
  restart: 'READY' | Refusal
  pending?: Promise<void>
}

export function fixtureService(review: FixtureService['review'] = 'REVIEWED_SYSTEMD_SHARED'): FixtureService {
  return {
    id: randomBytes(16).toString('hex'),
    review,
    restart: 'READY',
  }
}

export interface FixtureRoute {
  name: string
  service: FixtureService
  reviews: number
  restarts: number
}

export async function gatewayController() {
  const routes = new Map<string, FixtureRoute>()
  const disposed = deferred<void>()
  const server = createServer((req, res) => {
    const route = routes.get(req.headers.authorization ?? '')
    if (!route || req.method !== 'POST' || (req.url !== '/review' && req.url !== '/restart')
      || req.headers['transfer-encoding'] || Number(req.headers['content-length'] ?? 0) !== 0) {
      res.writeHead(403).end()
      return
    }
    res.setHeader('Content-Type', 'text/plain')
    if (req.url === '/review') {
      route.reviews++
      res.end(route.service.review)
      return
    }
    route.restarts++
    const pending = route.service.pending ?? Promise.resolve()
    void Promise.race([pending, disposed.promise]).then(() => res.end(route.service.restart), () => res.destroy())
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const address = server.address()
  if (!address || typeof address === 'string')
    throw new Error('The gateway fixture needs a loopback listener.')
  return {
    register(name: string, service: FixtureService) {
      const secret = randomBytes(32).toString('hex')
      const route = {
        name,
        service,
        reviews: 0,
        restarts: 0,
      }
      routes.set(`Bearer ${secret}`, route)
      return {
        route,
        env: {
          LEAPMUX_E2E_HERMES_FIXTURE: '1',
          [endpoint]: `http://127.0.0.1:${address.port}`,
          [token]: secret,
          [instance]: service.id,
        },
      }
    },
    async dispose() {
      disposed.resolve()
      routes.clear()
      const closing = once(server, 'close')
      server.close()
      server.closeAllConnections()
      await closing
    },
  }
}

export interface GatewayWorker extends FixtureRoute {
  workerId: string
  dataDir: string
  stop?: () => Promise<void>
}

// A registered Worker can exit before the Hub reports it online. Read only
// the identity from the private fixture registration to deregister it.
async function readFixtureWorkerID(dataDir: string, hubUrl: string): Promise<string | undefined> {
  let record: unknown
  try {
    record = JSON.parse(await readFile(join(dataDir, 'credentials.json'), 'utf8'))
  }
  catch (error) {
    if (isObject(error) && error.code === 'ENOENT')
      return
    throw error
  }
  if (!isObject(record) || record.hub_url !== hubUrl || typeof record.worker_id !== 'string' || !record.worker_id)
    throw new Error('The isolated Worker registration has an invalid identity.')
  return record.worker_id
}

export async function withHermesGatewayFixture(server: ServerInfo, workers: { name: string, service: FixtureService, disconnect?: boolean }[], use: (fleet: GatewayWorker[]) => Promise<void>) {
  if (!hasIsolatedGatewaySuite())
    throw new Error(gatewayCommand)
  const { getGlobalState, hubSpawnEnv } = await import('./server')
  const { verifyFixtureRoots } = await import('./setupFixture')
  const state = getGlobalState()
  if (!state.setupEnv?.HOME)
    throw new Error('The isolated setup binary is required.')
  await verifyFixtureRoots(state.binaryPath, state.runRoot, hubSpawnEnv(state.setupEnv))
  const { withNativeWorker, spawnRegisteredWorker } = await import('./nativeWorker')
  const { getTestChannel, deregisterWorkerViaAPI } = await import('./api')
  const { AgentProvider, WorkerAgentService } = await import('../../../src/generated/proto/leapmux/v1/agent_pb')
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const verify = async (id: string, expected: boolean) => {
    const list = await channel.callWorker(id, WorkerAgentService.method.listAvailableProviders, {})
    if (list.providers.some(entry => entry.provider === AgentProvider.HERMES) !== expected)
      throw new Error('The Worker does not have the required isolated Hermes registration.')
  }
  await verify(server.workerId, false)
  const controller = await gatewayController()
  const fleet: GatewayWorker[] = []
  const start = async (): Promise<void> => {
    const spec = workers[fleet.length]
    if (!spec) {
      await use(fleet)
      return
    }
    const { route, env } = controller.register(spec.name, spec.service)
    if (!spec.disconnect) {
      await withNativeWorker(server, { workerName: spec.name, dataDirPrefix: 'hermes-fixture', env }, async ({ workerId, dataDir }) => {
        await verify(workerId, true)
        fleet.push(Object.assign(route, { workerId, dataDir }))
        await start()
      })
      return
    }
    const { createTestDirectory } = await import('./runDirectory')
    const { createServerOutput } = await import('./serverOutput')
    const { stopProcess } = await import('./process')
    const dataDir = createTestDirectory('hermes-isolated-')
    let registered: Awaited<ReturnType<typeof spawnRegisteredWorker>> | undefined
    let stopping: Promise<void> | undefined
    const stop = async () => {
      if (registered)
        await (stopping ??= stopProcess(registered.proc))
    }
    await withCleanup(async () => {
      registered = await spawnRegisteredWorker(server, {
        dataDir,
        name: spec.name,
        env: {
          ...server.agentEnv,
          ...env,
        },
        output: createServerOutput(),
      })
      const { setupEnv, workerId } = registered
      if (!setupEnv?.HOME)
        throw new Error('Missing isolated Worker home.')
      await verify(workerId, true)
      fleet.push(Object.assign(route, { dataDir, workerId, stop }))
      await start()
    }, async () => {
      await stop()
      await withCleanup(async () => {
        const workerId = registered?.workerId ?? await readFixtureWorkerID(dataDir, server.hubUrl)
        if (workerId)
          await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, workerId)
      }, () => rm(dataDir, { recursive: true, force: true }))
    })
  }
  await withCleanup(start, controller.dispose)
}
