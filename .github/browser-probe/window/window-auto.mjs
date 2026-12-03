// Window probe without user input (plan Item 3), for a CI runner. It starts a
// headful Chromium, then measures the screencast and requestAnimationFrame in
// a normal and a minimized window, with and without a viewer, and checks an
// agent click through Input.setIgnoreInputEvents lifted for each call.
// Usage: node window-auto.mjs <chrome executable> <scratch dir>
import { spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const [chromePath, scratch] = process.argv.slice(2)
const BASE = ['--no-first-run', '--no-default-browser-check', '--password-store=basic', '--use-mock-keychain',
  '--disable-background-networking', '--disable-component-update', '--disable-sync', '--disable-quic',
  '--proxy-server=socks5://127.0.0.1:1', '--disable-features=SearchEnginePreconnect2,AimServerRequestOnStartupEnabled', '--no-startup-window']
const ANTI = ['--disable-backgrounding-occluded-windows', '--disable-renderer-backgrounding', '--disable-background-timer-throttling']
const PAGE = 'data:text/html,' + encodeURIComponent(`<!doctype html><title>probe</title><button id=b style="font-size:28px">Click me</button>
<script>window.__raf=0;window.__clicks=0;(function t(){window.__raf++;document.body.style.background='hsl('+(window.__raf%360)+',50%,85%)';requestAnimationFrame(t)})();
document.getElementById('b').addEventListener('click',()=>window.__clicks++)</script>`)

async function run(anti) {
  const dir = mkdtempSync(join(scratch, 'profile-'))
  const chrome = spawn(chromePath, [...BASE, ...(anti ? ANTI : []), '--remote-debugging-port=0', `--user-data-dir=${dir}`], { stdio: 'ignore' })
  const portFile = join(dir, 'DevToolsActivePort')
  // Chromium writes the file in two steps, and Windows refuses a read while the
  // writer holds it (EBUSY), so read until both lines are there.
  let port, path
  for (let i = 0; i < 300 && !path; i++) {
    try { [port, path] = readFileSync(portFile, 'utf8').trim().split('\n') }
    catch {}
    if (!path) await sleep(100)
  }
  const ws = new WebSocket(`ws://127.0.0.1:${port}${path}`)
  await new Promise(r => ws.addEventListener('open', r, { once: true }))
  let id = 1; const pending = new Map(); let frames = 0; let s
  ws.addEventListener('message', (e) => {
    const m = JSON.parse(e.data)
    if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); return }
    if (m.method === 'Page.screencastFrame' && m.sessionId === s) { frames++; call('Page.screencastFrameAck', { sessionId: m.params.sessionId }, s).catch(() => {}) }
  })
  const call = (method, params = {}, sessionId) => { const i = id++; const msg = { id: i, method, params }; if (sessionId) msg.sessionId = sessionId; ws.send(JSON.stringify(msg)); return new Promise((res, rej) => pending.set(i, m => m.error ? rej(new Error(method + ': ' + m.error.message)) : res(m.result))) }
  const ev = async e => (await call('Runtime.evaluate', { expression: e, returnByValue: true }, s)).result.value
  const { browserContextId } = await call('Target.createBrowserContext', { disposeOnDetach: true })
  const { targetId } = await call('Target.createTarget', { url: PAGE, browserContextId, newWindow: true, left: 100, top: 100, width: 900, height: 700 })
  s = (await call('Target.attachToTarget', { targetId, flatten: true })).sessionId
  await call('Page.enable', {}, s); await call('Runtime.enable', {}, s)
  await call('Emulation.setFocusEmulationEnabled', { enabled: true }, s)
  const { windowId } = await call('Browser.getWindowForTarget', { targetId })
  await sleep(1000)
  const raf = async () => { const r0 = await ev('window.__raf'); const t0 = Date.now(); await sleep(3000); return +(((await ev('window.__raf')) - r0) / ((Date.now() - t0) / 1000)).toFixed(1) }
  const cast = async () => { frames = 0; const r0 = await ev('window.__raf'); await call('Page.startScreencast', { format: 'jpeg', quality: 70, maxWidth: 1280, maxHeight: 800 }, s); const t0 = Date.now(); await sleep(3000); await call('Page.stopScreencast', {}, s); const el = (Date.now() - t0) / 1000; return { screencastFps: +(frames / el).toFixed(1), rafFps: +(((await ev('window.__raf')) - r0) / el).toFixed(1) } }
  const out = { anti, version: (await call('Browser.getVersion')).product }
  out.normal = { noViewerRafFps: await raf(), ...(await cast()), visibility: await ev('document.visibilityState') }
  await call('Browser.setWindowBounds', { windowId, bounds: { windowState: 'minimized' } }); await sleep(1000)
  out.minimized = { state: (await call('Browser.getWindowBounds', { windowId })).bounds.windowState, noViewerRafFps: await raf(), ...(await cast()), visibility: await ev('document.visibilityState') }
  // A keep-alive screencast: one captured frame in 60, at 16x16, never sent anywhere.
  frames = 0
  await call('Page.startScreencast', { format: 'jpeg', quality: 10, maxWidth: 16, maxHeight: 16, everyNthFrame: 60 }, s)
  await sleep(500)
  const keepAliveRaf = await raf()
  const captured = frames
  await call('Page.stopScreencast', {}, s)
  out.minimizedKeepAlive = { rafFps: keepAliveRaf, capturedFrames: captured, noViewerRafFpsAfterStop: await raf() }
  // Off screen: a normal window moved far outside every display.
  await call('Browser.setWindowBounds', { windowId, bounds: { windowState: 'normal' } }); await sleep(500)
  await call('Browser.setWindowBounds', { windowId, bounds: { left: -32000, top: -32000 } }); await sleep(1000)
  out.offscreen = { bounds: (await call('Browser.getWindowBounds', { windowId })).bounds, noViewerRafFps: await raf(), ...(await cast()), visibility: await ev('document.visibilityState') }
  // Covered: a second window of the same browser on top, at the same bounds.
  await call('Browser.setWindowBounds', { windowId, bounds: { left: 100, top: 100, width: 900, height: 700 } }); await sleep(500)
  const cover = await call('Target.createTarget', { url: 'about:blank', browserContextId, newWindow: true, left: 100, top: 100, width: 900, height: 700 })
  await call('Target.activateTarget', { targetId: cover.targetId }); await sleep(1000)
  out.covered = { noViewerRafFps: await raf(), ...(await cast()), visibility: await ev('document.visibilityState') }
  await call('Target.closeTarget', { targetId: cover.targetId })
  // Minimized again, with the page's lifecycle state forced to active.
  await call('Browser.setWindowBounds', { windowId, bounds: { windowState: 'minimized' } }); await sleep(1000)
  await call('Page.setWebLifecycleState', { state: 'active' }, s).catch(() => {})
  out.minimizedLifecycleActive = { noViewerRafFps: await raf() }
  await call('Browser.setWindowBounds', { windowId, bounds: { windowState: 'normal' } }); await sleep(500)
  await call('Browser.setWindowBounds', { windowId, bounds: { windowState: 'minimized' } }); await sleep(1000)
  // An agent click with the ignore flag lifted for each call, in the minimized window.
  await call('Input.setIgnoreInputEvents', { ignore: true }, s)
  const box = await ev(`(()=>{const r=document.getElementById('b').getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()`)
  const ignored0 = await ev('window.__clicks')
  for (const type of ['mousePressed', 'mouseReleased']) await call('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 }, s)
  const ignored1 = await ev('window.__clicks')
  const ms = []
  for (const type of ['mousePressed', 'mouseReleased']) { const t0 = performance.now(); await call('Input.setIgnoreInputEvents', { ignore: false }, s); await call('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 }, s); await call('Input.setIgnoreInputEvents', { ignore: true }, s); ms.push(+(performance.now() - t0).toFixed(2)) }
  await sleep(200)
  out.ignoreFlag = { cdpClickWhileSet: ignored1 > ignored0, cdpClickWithLift: (await ev('window.__clicks')) > ignored1, liftDispatchSetMs: ms }
  await call('Browser.setWindowBounds', { windowId, bounds: { windowState: 'normal' } }); await sleep(500)
  out.restored = (await call('Browser.getWindowBounds', { windowId })).bounds
  ws.close(); chrome.kill(); await sleep(500); rmSync(dir, { recursive: true, force: true })
  return out
}

const results = []
for (const anti of [false, true]) {
  try { results.push(await run(anti)) } catch (e) { results.push({ anti, error: String(e.message || e) }) }
}
console.log(JSON.stringify(results, null, 1))
process.exit(0)
