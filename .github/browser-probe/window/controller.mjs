// Window probe controller (plan Item 3). Holds one headful Chromium and one CDP
// connection, and answers commands on http://127.0.0.1:<port>/<command>.
// Usage: node controller.mjs <chrome executable> <scratch dir>
import { spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, existsSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const [chromePath, scratch] = process.argv.slice(2)
const BASE_FLAGS = [
  '--no-first-run', '--no-default-browser-check', '--password-store=basic', '--use-mock-keychain',
  '--disable-background-networking', '--disable-component-update', '--disable-sync', '--disable-quic',
  '--proxy-server=socks5://127.0.0.1:1',
  '--disable-features=SearchEnginePreconnect2,AimServerRequestOnStartupEnabled',
]
const ANTI_THROTTLE = ['--disable-backgrounding-occluded-windows', '--disable-renderer-backgrounding', '--disable-background-timer-throttling']

const PAGE = `<!doctype html><title>LeapMux window probe</title>
<style>body{font:20px system-ui;margin:24px}button{font-size:28px;padding:20px 40px}input{font-size:24px;width:300px}#c{font:48px monospace}</style>
<div id=c>0</div><p><button id=b>Click me</button></p><p><input id=i placeholder="type here"></p><pre id=l></pre>
<script>
window.__log=[];window.__raf=0;
function tick(){window.__raf++;document.getElementById('c').textContent=window.__raf;document.body.style.background='hsl('+(window.__raf%360)+',50%,85%)';requestAnimationFrame(tick)}
requestAnimationFrame(tick);
for (const t of ['pointerdown','mousedown','click','keydown','input']) addEventListener(t,e=>{window.__log.push({t,trusted:e.isTrusted,at:Math.round(performance.now()),key:e.key||'',target:(e.target&&e.target.id)||''});document.getElementById('l').textContent=window.__log.slice(-8).map(x=>x.t+' '+x.key+' '+x.target).join('\\n')},true);
</script>`
const PAGE_URL = 'data:text/html,' + encodeURIComponent(PAGE)

let chrome, ws, userDataDir, nextId = 1
const pending = new Map()
const listeners = new Set()
const sessions = {} // name -> { sessionId, targetId, windowId }

function call(method, params = {}, sessionId) {
  const id = nextId++
  const msg = { id, method, params }
  if (sessionId) msg.sessionId = sessionId
  ws.send(JSON.stringify(msg))
  return new Promise((resolve, reject) => pending.set(id, m => m.error ? reject(new Error(method + ': ' + m.error.message)) : resolve(m.result)))
}

async function launch(antiThrottle) {
  await quit()
  userDataDir = mkdtempSync(join(scratch, 'profile-'))
  const args = [...BASE_FLAGS, ...(antiThrottle ? ANTI_THROTTLE : []), '--remote-debugging-port=0', `--user-data-dir=${userDataDir}`, '--no-startup-window']
  chrome = spawn(chromePath, args, { stdio: 'ignore' })
  const portFile = join(userDataDir, 'DevToolsActivePort')
  for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100)
  const [port, path] = readFileSync(portFile, 'utf8').trim().split('\n')
  ws = new WebSocket(`ws://127.0.0.1:${port}${path}`)
  await new Promise(r => ws.addEventListener('open', r, { once: true }))
  ws.addEventListener('message', (e) => {
    const m = JSON.parse(e.data)
    if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); return }
    for (const l of listeners) l(m)
  })
  await call('Target.setDiscoverTargets', { discover: true })
  const { browserContextId } = await call('Target.createBrowserContext', { disposeOnDetach: true })
  sessions.ctx = browserContextId
  await openPage('main', { left: 120, top: 120, width: 900, height: 700 })
  return { args }
}

async function openPage(name, bounds) {
  const { targetId } = await call('Target.createTarget', { url: PAGE_URL, browserContextId: sessions.ctx, newWindow: true, ...bounds })
  const { sessionId } = await call('Target.attachToTarget', { targetId, flatten: true })
  await call('Page.enable', {}, sessionId)
  await call('Runtime.enable', {}, sessionId)
  await call('Emulation.setFocusEmulationEnabled', { enabled: true }, sessionId)
  const { windowId } = await call('Browser.getWindowForTarget', { targetId })
  sessions[name] = { sessionId, targetId, windowId }
  await sleep(500)
  return sessions[name]
}

async function evalIn(name, expression) {
  const r = await call('Runtime.evaluate', { expression, returnByValue: true }, sessions[name].sessionId)
  return r.result.value
}

async function measure(name, seconds = 3) {
  const s = sessions[name]
  let frames = 0
  const onFrame = (m) => {
    if (m.method === 'Page.screencastFrame' && m.sessionId === s.sessionId) {
      frames++
      call('Page.screencastFrameAck', { sessionId: m.params.sessionId }, s.sessionId).catch(() => {})
    }
  }
  listeners.add(onFrame)
  const raf0 = await evalIn(name, 'window.__raf')
  await call('Page.startScreencast', { format: 'jpeg', quality: 70, maxWidth: 1280, maxHeight: 800 }, s.sessionId)
  const t0 = Date.now()
  await sleep(seconds * 1000)
  await call('Page.stopScreencast', {}, s.sessionId)
  listeners.delete(onFrame)
  const elapsed = (Date.now() - t0) / 1000
  const raf1 = await evalIn(name, 'window.__raf')
  return { screencastFps: +(frames / elapsed).toFixed(1), rafFps: +((raf1 - raf0) / elapsed).toFixed(1) }
}

async function setState(name, state) {
  const s = sessions[name]
  if (state === 'minimized') await call('Browser.setWindowBounds', { windowId: s.windowId, bounds: { windowState: 'minimized' } })
  else {
    await call('Browser.setWindowBounds', { windowId: s.windowId, bounds: { windowState: 'normal' } })
    if (state === 'offscreen') await call('Browser.setWindowBounds', { windowId: s.windowId, bounds: { left: -32000, top: -32000 } })
    if (state === 'normal') {
      await call('Browser.setWindowBounds', { windowId: s.windowId, bounds: { left: 120, top: 120, width: 900, height: 700 } })
      await call('Target.activateTarget', { targetId: s.targetId })
    }
  }
  await sleep(1000)
  return (await call('Browser.getWindowBounds', { windowId: s.windowId })).bounds
}

async function agentClick(name, lift) {
  const s = sessions[name]
  const box = await evalIn(name, `(()=>{const r=document.getElementById('b').getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()`)
  const before = await evalIn(name, `window.__log.filter(e=>e.t==='click').length`)
  const timings = []
  for (const type of ['mousePressed', 'mouseReleased']) {
    const t0 = performance.now()
    if (lift) await call('Input.setIgnoreInputEvents', { ignore: false }, s.sessionId)
    await call('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 }, s.sessionId)
    if (lift) await call('Input.setIgnoreInputEvents', { ignore: true }, s.sessionId)
    timings.push(+(performance.now() - t0).toFixed(2))
  }
  await sleep(200)
  const after = await evalIn(name, `window.__log.filter(e=>e.t==='click').length`)
  return { clicked: after > before, liftDispatchSetMs: timings }
}

async function quit() {
  try { ws?.close() } catch {}
  if (chrome) { chrome.kill(); await sleep(500) }
  if (userDataDir) rmSync(userDataDir, { recursive: true, force: true })
  chrome = undefined; ws = undefined; userDataDir = undefined
}

const handlers = {
  async launch(q) { return launch(q.get('anti') === '1') },
  async state(q) { return { bounds: await setState(q.get('page') || 'main', q.get('s')) } },
  async measure(q) { return measure(q.get('page') || 'main', Number(q.get('sec') || 3)) },
  async cover() {
    const m = sessions.main
    const b = (await call('Browser.getWindowBounds', { windowId: m.windowId })).bounds
    const c = await openPage('cover', { left: b.left, top: b.top, width: b.width, height: b.height })
    await call('Target.activateTarget', { targetId: c.targetId })
    await sleep(1000)
    return { coverBounds: (await call('Browser.getWindowBounds', { windowId: c.windowId })).bounds }
  },
  async uncover() { await call('Target.closeTarget', { targetId: sessions.cover.targetId }); delete sessions.cover; return {} },
  async ignore(q) { await call('Input.setIgnoreInputEvents', { ignore: q.get('on') === '1' }, sessions[q.get('page') || 'main'].sessionId); return { ignore: q.get('on') === '1' } },
  async log(q) { const name = q.get('page') || 'main'; const l = await evalIn(name, 'window.__log'); await evalIn(name, 'window.__log=[]'); return { events: l } },
  async click(q) { return agentClick(q.get('page') || 'main', q.get('lift') === '1') },
  async popup() { return { popup: await openPage('popup', { left: 1080, top: 120, width: 600, height: 500 }) } },
  async targets() { return (await call('Target.getTargets')).targetInfos.filter(t => t.type === 'page').map(t => ({ id: t.targetId.slice(0, 8), url: t.url.slice(0, 40), attached: t.attached })) },
  async raf(q) {
    const name = q.get('page') || 'main'
    const sec = Number(q.get('sec') || 3)
    const r0 = await evalIn(name, 'window.__raf'); const t0 = Date.now()
    await sleep(sec * 1000)
    const r1 = await evalIn(name, 'window.__raf')
    return { rafFps: +((r1 - r0) / ((Date.now() - t0) / 1000)).toFixed(1), visibility: await evalIn(name, 'document.visibilityState'), hasFocus: await evalIn(name, 'document.hasFocus()') }
  },
  async quit() { await quit(); setTimeout(() => process.exit(0), 100); return {} },
}

const server = createServer(async (req, res) => {
  const u = new URL(req.url, 'http://x')
  const h = handlers[u.pathname.slice(1)]
  let body
  try { body = h ? await h(u.searchParams) : { error: 'unknown command' } }
  catch (e) { body = { error: String(e.message || e) } }
  res.setHeader('content-type', 'application/json')
  res.end(JSON.stringify(body, null, 1) + '\n')
})
server.listen(0, '127.0.0.1', () => {
  const port = server.address().port
  writeFileSync(join(scratch, 'controller.port'), String(port))
  console.log('controller on', port)
})
