// Probe (plan Item 2): the memory and CPU of one Chromium process tree with
// 1, 4 and 16 browser contexts, each with one page of the built frontend,
// with the screencast off and on (1280x800, every page). Three repeats.
// Usage: node probe.mjs <chrome> <static dir> <scratch dir>
import { spawn, execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, existsSync, rmSync, statSync } from 'node:fs'
import { createServer } from 'node:http'
import { join, extname, normalize } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const [chromePath, staticDir, scratch] = process.argv.slice(2)
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.png': 'image/png', '.json': 'application/json', '.wasm': 'application/wasm' }
const server = createServer((req, res) => {
  let p = normalize(decodeURIComponent(new URL(req.url, 'http://x').pathname)).replace(/^\/+/, '')
  let f = join(staticDir, p)
  if (!f.startsWith(staticDir) || !existsSync(f) || statSync(f).isDirectory()) f = join(staticDir, 'index.html')
  res.setHeader('content-type', types[extname(f)] || 'application/octet-stream')
  res.end(readFileSync(f))
})
const port = await new Promise(r => server.listen(0, '127.0.0.1', () => r(server.address().port)))

function tree(rootPid) {
  const rows = execFileSync('ps', ['-A', '-o', 'pid=,ppid=,rss=,time='], { encoding: 'utf8' }).trim().split('\n').map(l => l.trim().split(/\s+/))
  const kids = new Map()
  for (const [pid, ppid] of rows) { if (!kids.has(ppid)) kids.set(ppid, []); kids.get(ppid).push(pid) }
  const want = new Set([String(rootPid)]); const stack = [String(rootPid)]
  while (stack.length) for (const k of kids.get(stack.pop()) || []) if (!want.has(k)) { want.add(k); stack.push(k) }
  let rss = 0, cpu = 0
  for (const [pid, , r, t] of rows) if (want.has(pid)) {
    rss += Number(r)
    const parts = t.split(':').map(Number) // [[hh:]mm:ss.ss]
    cpu += parts.reduce((a, v) => a * 60 + v, 0)
  }
  return { pids: [...want], rssMiB: rss / 1024, cpuSec: cpu }
}
function footprintMiB(pids) {
  try {
    const out = execFileSync('footprint', pids.flatMap(p => ['-p', p]).concat(['--summary']), { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] })
    const m = out.match(/Footprint:\s*([\d.]+)\s*(KB|MB|GB)/g)
    if (!m) return null
    // The last "Footprint:" line in --summary is the total.
    const [, v, u] = m[m.length - 1].match(/([\d.]+)\s*(KB|MB|GB)/)
    return Number(v) * (u === 'GB' ? 1024 : u === 'KB' ? 1 / 1024 : 1)
  } catch { return null }
}

const userDataDir = mkdtempSync(join(scratch, 'profile-'))
const chrome = spawn(chromePath, ['--headless', '--remote-debugging-port=0', `--user-data-dir=${userDataDir}`, '--no-first-run', '--no-default-browser-check',
  '--disable-background-networking', '--disable-component-update', '--disable-sync', '--password-store=basic', '--use-mock-keychain', '--disable-quic',
  '--proxy-server=socks5://127.0.0.1:1', '--disable-features=SearchEnginePreconnect2,AimServerRequestOnStartupEnabled', 'about:blank'], { stdio: 'ignore' })
const portFile = join(userDataDir, 'DevToolsActivePort')
for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100)
const [cdpPort, path] = readFileSync(portFile, 'utf8').trim().split('\n')
const ws = new WebSocket(`ws://127.0.0.1:${cdpPort}${path}`)
await new Promise(r => ws.addEventListener('open', r, { once: true }))
let nextId = 1; const pending = new Map()
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); return }
  if (m.method === 'Page.screencastFrame') call('Page.screencastFrameAck', { sessionId: m.params.sessionId }, m.sessionId).catch(() => {})
})
function call(method, params = {}, sessionId) {
  const id = nextId++; const msg = { id, method, params }; if (sessionId) msg.sessionId = sessionId
  ws.send(JSON.stringify(msg))
  return new Promise((resolve, reject) => pending.set(id, m => m.error ? reject(new Error(method + ': ' + m.error.message)) : resolve(m.result)))
}

async function measure(sec) {
  const a = tree(chrome.pid); const t0 = Date.now()
  await sleep(sec * 1000)
  const b = tree(chrome.pid)
  return { rssMiB: Math.round(b.rssMiB), footprintMiB: footprintMiB(b.pids), cpuPct: +((b.cpuSec - a.cpuSec) / ((Date.now() - t0) / 1000) * 100).toFixed(1), processes: b.pids.length }
}

const results = []
for (let rep = 1; rep <= 3; rep++) {
  for (const n of [1, 4, 16]) {
    const ctxs = []
    for (let i = 0; i < n; i++) {
      const { browserContextId } = await call('Target.createBrowserContext', { proxyServer: 'socks5://127.0.0.1:1', proxyBypassList: '<-loopback>', disposeOnDetach: true })
      const { targetId } = await call('Target.createTarget', { url: 'about:blank', browserContextId })
      const { sessionId } = await call('Target.attachToTarget', { targetId, flatten: true })
      await call('Page.enable', {}, sessionId)
      await call('Emulation.setDeviceMetricsOverride', { width: 1280, height: 800, deviceScaleFactor: 1, mobile: false }, sessionId)
      // The page loads directly from loopback: the proxy bypass is not under test here.
      await call('Page.navigate', { url: `http://127.0.0.1:${port}/` }, sessionId)
      ctxs.push({ browserContextId, sessionId })
    }
    await sleep(5000)
    const idle = await measure(10)
    for (const c of ctxs) await call('Page.startScreencast', { format: 'jpeg', quality: 70, maxWidth: 1280, maxHeight: 800 }, c.sessionId)
    const cast = await measure(10)
    for (const c of ctxs) await call('Page.stopScreencast', {}, c.sessionId).catch(() => {})
    for (const c of ctxs) await call('Target.disposeBrowserContext', { browserContextId: c.browserContextId }).catch(() => {})
    await sleep(2000)
    results.push({ rep, contexts: n, idle, screencast: cast })
    console.error(JSON.stringify(results[results.length - 1]))
  }
}
const base = await measure(5)
console.log(JSON.stringify({ version: (await call('Browser.getVersion')).product, emptyBrowser: base, results }, null, 1))
ws.close(); chrome.kill(); server.close(); await sleep(300); rmSync(userDataDir, { recursive: true, force: true }); process.exit(0)
