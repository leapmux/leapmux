import assert from 'node:assert/strict'
import { Buffer } from 'node:buffer'
import { renameSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import process from 'node:process'
import { createInterface } from 'node:readline'

const logArgument = process.argv.find(arg => arg.startsWith('--log-file='))
assert(logArgument)
const logPath = logArgument.slice('--log-file='.length)
const receipt = process.env.AGY_SMART_TEST_RECEIPT
assert(receipt)
const autoAvailable = process.env.AGY_SMART_TEST_AUTO === 'true'

const probeId = 'auto-capability-session'
const cascadeId = 'native-cascade'
const observers = new Set()
let probeOpen = false
let probeSelected = false
let probeDeleted = false

/**
 * One frame of the agent state stream. agy states `fullyIdle` on an idle frame once no background work can start a
 * wakeup turn, and LeapMux holds the agent busy after an idle frame without it. This peer runs no background work, so
 * each of its idle frames is fully idle, as agy 1.5.32 states an idle cascade.
 */
function nativeStatusFrame(status) {
  const body = Buffer.from(JSON.stringify({
    update: status === 'CASCADE_RUN_STATUS_IDLE'
      ? { status, fullyIdle: true }
      : { status },
  }))
  const header = Buffer.alloc(5)
  header.writeUInt32BE(body.length, 1)
  return Buffer.concat([header, body])
}

const server = createServer(async (request, response) => {
  const token = process.env.ANTIGRAVITY_SERVER_CSRF_TOKEN
  if (!token || request.headers['x-antigravity-csrf-token'] !== token) {
    response.writeHead(401).end()
    return
  }
  const method = request.url?.split('/').at(-1)
  const chunks = []
  for await (const chunk of request)
    chunks.push(chunk)
  const bytes = Buffer.concat(chunks)
  if (method === 'StreamAgentStateUpdates') {
    const stream = JSON.parse(bytes.subarray(5).toString())
    assert.equal(stream.conversationId, cascadeId)
    response.writeHead(200, { 'Content-Type': 'application/connect+json' })
    observers.add(response)
    response.on('close', () => observers.delete(response))
    response.write(nativeStatusFrame('CASCADE_RUN_STATUS_IDLE'))
    return
  }

  const body = JSON.parse(bytes.toString())
  let result = {}
  switch (method) {
    case 'GetServerConfiguration':
      result = {
        config: {
          sandboxAvailable: true,
          appDataDir: 'antigravity-cli',
        },
      }
      break
    case 'DeleteCascadeTrajectory':
      assert.equal(body.cascadeId, probeId)
      assert.equal(probeSelected, autoAvailable)
      assert(!probeOpen)
      probeDeleted = true
      break
    case 'GetCascadeModelConfigData':
      result = {
        clientModelConfigs: [
          {
            modelId: 'gemini-3.8-flash-high',
            label: 'Gemini Flash',
            modelOrAlias: { model: 'MODEL_TEST' },
          },
        ],
      }
      break
    case 'StartCascade':
      assert(probeDeleted)
      result = { cascadeId }
      break
    case 'SendUserCascadeMessage':
      assert.equal(body.cascadeId, cascadeId)
      writeFileSync(`${receipt}.new`, JSON.stringify(body.cascadeConfig.plannerConfig.toolConfig))
      renameSync(`${receipt}.new`, receipt)
      for (const observer of observers) {
        observer.write(nativeStatusFrame('CASCADE_RUN_STATUS_RUNNING'))
        observer.write(nativeStatusFrame('CASCADE_RUN_STATUS_IDLE'))
      }
      break
    case 'RetrieveUserQuotaSummary':
      result = { response: {} }
      break
    case 'GetStatus':
    case 'GetSlashCommands':
    case 'ForceStopCascadeTree':
      break
    default:
      response.writeHead(404).end()
      return
  }
  response.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(result))
})

async function serveACP() {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  writeFileSync(logPath, `Language server listening on random port at ${server.address().port} for HTTP\n`)

  const lines = createInterface({ input: process.stdin })
  for await (const line of lines) {
    const { id, method, params } = JSON.parse(line)
    let result = {}
    switch (method) {
      case 'initialize':
        result = {
          agentInfo: { version: '1.5.24-test' },
        }
        break
      case 'session/list':
        result = { sessions: [] }
        break
      case 'session/new':
        assert(!probeOpen && !probeDeleted)
        probeOpen = true
        result = {
          sessionId: probeId,
          modes: {
            availableModes: [
              {
                id: autoAvailable ? 'auto' : 'default',
              },
            ],
          },
        }
        break
      case 'session/set_mode':
        assert(probeOpen)
        assert.deepEqual(params, { sessionId: probeId, modeId: 'auto' })
        probeSelected = true
        break
      case 'session/close':
        assert(probeOpen)
        assert.equal(params.sessionId, probeId)
        probeOpen = false
        break
      default:
        assert.fail(`Unexpected Antigravity ACP method ${method}`)
    }
    process.stdout.write(`${JSON.stringify({ jsonrpc: '2.0', id, result })}\n`)
  }
  server.closeAllConnections()
  server.close()
}

void serveACP()
