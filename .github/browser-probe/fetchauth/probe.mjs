// Probe (plan Items 2 and 57): a browser context whose proxy is an HTTP proxy
// that requires Basic credentials. Does Fetch.enable({patterns: [],
// handleAuthRequests: true}) answer the 407 through Fetch.authRequired while it
// pauses no request? Which targets need Fetch? What does it cost in load time?
// Usage: node probe.mjs <chrome> <scratch dir>
import { spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, existsSync, rmSync } from 'node:fs'
import { createServer, request as httpRequest } from 'node:http'
import { connect as netConnect } from 'node:net'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const [chromePath, scratch] = process.argv.slice(2)
const USER = 'leapmux', PASS = 's3cret'
const AUTH = 'Basic ' + Buffer.from(`${USER}:${PASS}`).toString('base64')

// Origin servers: the page on "localhost", a frame on "127.0.0.1" (another site).
function origin(handler) {
  const s = createServer(handler)
  return new Promise(r => s.listen(0, '127.0.0.1', () => r(s.address().port)))
}
let imgPort, framePort
const framePortP = origin((req, res) => { res.setHeader('content-type', 'text/html'); res.end('<p id=f>frame ok</p>') })
const imgPortP = origin((req, res) => {
  if (req.url.startsWith('/img')) { res.setHeader('content-type', 'image/svg+xml'); res.end('<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"/>'); return }
  if (req.url.startsWith('/api')) { res.setHeader('content-type', 'application/json'); res.end('{"ok":true}'); return }
  if (req.url.startsWith('/sw.js')) { res.setHeader('content-type', 'text/javascript'); res.end("self.addEventListener('install',e=>self.skipWaiting());self.addEventListener('activate',e=>e.waitUntil(clients.claim()));self.addEventListener('fetch',e=>{if(new URL(e.request.url).pathname==='/sw-api')e.respondWith(fetch('/api?sw=1'))})"); return }
  if (req.url.startsWith('/worker.js')) { res.setHeader('content-type', 'text/javascript'); res.end('fetch("/api?w=1").then(r=>r.json()).then(j=>postMessage(j.ok?"worker ok":"worker bad")).catch(e=>postMessage("worker err "+e))'); return }
  res.setHeader('content-type', 'text/html')
  const imgs = Array.from({ length: 20 }, (_, i) => `<img src="/img${i}.svg">`).join('')
  res.end(`<!doctype html><body>${imgs}<iframe src="http://127.0.0.1:${framePort}/"></iframe>
<script>window.SW=location.search.includes('sw');window.results={};fetch('/api').then(r=>r.json()).then(j=>window.results.fetch=j.ok);
const w=new Worker('/worker.js');w.onmessage=e=>window.results.worker=e.data;
if (window.SW) navigator.serviceWorker.register('/sw.js').then(()=>navigator.serviceWorker.ready).then(()=>navigator.serviceWorker.controller?0:new Promise(r=>navigator.serviceWorker.addEventListener('controllerchange',r))).then(()=>fetch('/sw-api')).then(r=>r.json()).then(j=>window.results.sw=j.ok).catch(e=>window.results.sw='err '+e);</script></body>`)
})
framePort = await framePortP
imgPort = await imgPortP

// An HTTP proxy that requires Basic credentials, for CONNECT and absolute-form requests.
const proxyLog = { challenges: 0, authed: 0, connects: 0 }
const proxy = createServer((req, res) => {
  if (req.headers['proxy-authorization'] !== AUTH) { proxyLog.challenges++; res.writeHead(407, { 'Proxy-Authenticate': 'Basic realm="leapmux"' }); res.end(); return }
  proxyLog.authed++
  const u = new URL(req.url)
  const headers = { ...req.headers }; delete headers['proxy-authorization']; delete headers['proxy-connection']
  const up = httpRequest({ host: u.hostname, port: u.port, path: u.pathname + u.search, method: req.method, headers }, (r) => { res.writeHead(r.statusCode, r.headers); r.pipe(res) })
  up.on('error', () => { res.writeHead(502); res.end() })
  req.pipe(up)
})
proxy.on('connect', (req, sock, head) => {
  proxyLog.connects++
  if (req.headers['proxy-authorization'] !== AUTH) { proxyLog.challenges++; sock.end('HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm="leapmux"\r\n\r\n'); return }
  proxyLog.authed++
  const [h, p] = req.url.split(':'); const up = netConnect(Number(p), h, () => { sock.write('HTTP/1.1 200 OK\r\n\r\n'); up.write(head); up.pipe(sock); sock.pipe(up) })
  up.on('error', () => sock.destroy())
})
const proxyPort = await new Promise(r => proxy.listen(0, '127.0.0.1', () => r(proxy.address().port)))

const userDataDir = mkdtempSync(join(scratch, 'profile-'))
const chrome = spawn(chromePath, ['--headless', '--remote-debugging-port=0', `--user-data-dir=${userDataDir}`, '--no-first-run',
  '--proxy-server=socks5://127.0.0.1:1', '--disable-features=SearchEnginePreconnect2,AimServerRequestOnStartupEnabled', 'about:blank'], { stdio: 'ignore' })
const portFile = join(userDataDir, 'DevToolsActivePort')
for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100)
const [port, path] = readFileSync(portFile, 'utf8').trim().split('\n')
const ws = new WebSocket(`ws://127.0.0.1:${port}${path}`)
await new Promise(r => ws.addEventListener('open', r, { once: true }))
let nextId = 1
const pending = new Map()
const counters = { authRequired: 0, requestPaused: 0, authBySession: {}, pausedBySession: {}, attached: [] }
let fetchParams
ws.addEventListener('message', async (e) => {
  const m = JSON.parse(e.data)
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); return }
  if (m.method === 'Target.attachedToTarget') {
    const sid = m.params.sessionId
    counters.attached.push(m.params.targetInfo.type)
    if (fetchParams) await call('Fetch.enable', fetchParams, sid).catch(() => {})
    await call('Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: true, flatten: true }, sid)
    await call('Runtime.runIfWaitingForDebugger', {}, sid)
  }
  if (m.method === 'Fetch.authRequired') {
    counters.authRequired++; counters.authBySession[m.sessionId] = (counters.authBySession[m.sessionId] || 0) + 1
    call('Fetch.continueWithAuth', { requestId: m.params.requestId, authChallengeResponse: m.params.authChallenge.source === 'Proxy' ? { response: 'ProvideCredentials', username: USER, password: PASS } : { response: 'CancelAuth' } }, m.sessionId)
  }
  if (m.method === 'Fetch.requestPaused') {
    counters.requestPaused++; counters.pausedBySession[m.sessionId] = (counters.pausedBySession[m.sessionId] || 0) + 1
    call('Fetch.continueRequest', { requestId: m.params.requestId }, m.sessionId)
  }
})
function call(method, params = {}, sessionId) {
  const id = nextId++
  const msg = { id, method, params }; if (sessionId) msg.sessionId = sessionId
  ws.send(JSON.stringify(msg))
  return new Promise((resolve, reject) => pending.set(id, m => m.error ? reject(new Error(method + ': ' + m.error.message)) : resolve(m.result)))
}

async function runCase(label, proxyServer, fp) {
  fetchParams = fp
  for (const k of ['authRequired', 'requestPaused']) counters[k] = 0
  counters.authBySession = {}; counters.pausedBySession = {}; counters.attached = []
  Object.assign(proxyLog, { challenges: 0, authed: 0, connects: 0 })
  const { browserContextId } = await call('Target.createBrowserContext', { proxyServer, proxyBypassList: '<-loopback>', disposeOnDetach: true })
  const { targetId } = await call('Target.createTarget', { url: 'about:blank', browserContextId })
  const { sessionId } = await call('Target.attachToTarget', { targetId, flatten: true })
  if (fp) await call('Fetch.enable', fp, sessionId)
  await call('Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: true, flatten: true }, sessionId)
  await call('Page.enable', {}, sessionId)
  const t0 = performance.now()
  await call('Page.navigate', { url: `http://localhost:${imgPort}/${SW_CASE ? '?sw' : ''}` }, sessionId)
  let state
  for (let i = 0; i < 100; i++) {
    const r = await call('Runtime.evaluate', { expression: `JSON.stringify({imgs:[...document.images].filter(i=>i.complete&&i.naturalWidth>0).length,results:window.results||{},ready:document.readyState})`, returnByValue: true }, sessionId)
    state = JSON.parse(r.result.value || '{}')
    if (state.imgs === 20 && state.results?.fetch && state.results?.worker && state.ready === 'complete' && (!SW_CASE || state.results?.sw)) break
    await sleep(50)
  }
  const ms = Math.round(performance.now() - t0)
  const frameOk = await call('Runtime.evaluate', { expression: `(()=>{try{return document.querySelector('iframe').contentDocument===null}catch(e){return 'cross-origin'}})()`, returnByValue: true }, sessionId)
  await call('Target.disposeBrowserContext', { browserContextId })
  return { label, loadMs: ms, page: state, iframeCrossOrigin: frameOk.result.value, cdp: { authRequired: counters.authRequired, requestPaused: counters.requestPaused, autoAttached: counters.attached, authSessions: Object.keys(counters.authBySession).length }, proxy: { ...proxyLog } }
}

const out = []
let SW_CASE = process.env.SW_CASE === '1'
if (SW_CASE) {
  await call('Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: true, flatten: true })
  out.push(await runCase('sw: patterns * + auth, browser auto-attach', `http://127.0.0.1:${proxyPort}`, { patterns: [{ urlPattern: '*' }], handleAuthRequests: true }))
  console.log(JSON.stringify(out, null, 1)); ws.close(); chrome.kill(); await sleep(300); rmSync(userDataDir, { recursive: true, force: true }); process.exit(0)
}
for (let rep = 0; rep < 3; rep++) {
  out.push(await runCase('http-proxy, no Fetch', `http://127.0.0.1:${proxyPort}`, undefined))
  for (const [label, fp] of [
    ['never-matching pattern + auth', { patterns: [{ urlPattern: 'leapmux-never:*' }], handleAuthRequests: true }],
    ['patterns * + auth', { patterns: [{ urlPattern: '*' }], handleAuthRequests: true }],
  ]) {
    try { out.push(await runCase(label, `http://127.0.0.1:${proxyPort}`, fp)) }
    catch (e) { out.push({ label, error: String(e.message || e), loadMs: -1, page: {}, cdp: {}, proxy: {} }) }
  }
}
console.log(JSON.stringify(out, null, 1))
ws.close(); chrome.kill(); await sleep(300); rmSync(userDataDir, { recursive: true, force: true }); process.exit(0)
