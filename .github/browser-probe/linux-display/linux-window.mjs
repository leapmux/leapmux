// Linux display probe (plan Item 3). Runs inside a container that already has a
// display server: X11 (Xvfb + a window manager) or a headless Wayland
// compositor. Env:
//   CHROME   the browser executable
//   OZONE    "x11" or "wayland" (--ozone-platform)
//   INJECT   "xdotool" to send real X input; anything else skips the input checks
//   LABEL    a name for the report
// Prints one JSON object.
import { spawn, execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const { CHROME, OZONE, INJECT = '', LABEL = '' } = process.env
const FLAGS = ['--no-first-run', '--no-default-browser-check', '--password-store=basic', '--use-mock-keychain',
  '--disable-background-networking', '--disable-component-update', '--disable-sync', '--disable-quic',
  '--proxy-server=socks5://127.0.0.1:1', '--disable-features=SearchEnginePreconnect2,AimServerRequestOnStartupEnabled',
  '--no-startup-window', '--no-sandbox', `--ozone-platform=${OZONE}`]
// Big targets, so that a click lands even when the window frame is a few
// pixels off from the computed position.
const PAGE = 'data:text/html,' + encodeURIComponent(`<!doctype html><title>LeapMux linux probe</title>
<style>body{margin:0;font:20px sans-serif}#b{position:absolute;left:20px;top:20px;width:500px;height:220px;font-size:32px}
#i{position:absolute;left:20px;top:280px;width:500px;height:120px;font-size:32px}</style>
<button id=b>Click me</button><input id=i>
<script>window.__raf=0;window.__log=[];(function t(){window.__raf++;document.body.style.background='hsl('+(window.__raf%360)+',50%,85%)';requestAnimationFrame(t)})();
for(const t of ['mousedown','click','keydown'])addEventListener(t,e=>window.__log.push({t,trusted:e.isTrusted,key:e.key||'',target:(e.target&&e.target.id)||''}),true)</script>`)

const out = { label: LABEL, ozone: OZONE, display: process.env.DISPLAY || '', wayland: process.env.WAYLAND_DISPLAY || '' }
const dir = mkdtempSync(join(process.cwd(), 'profile-'))
const chrome = spawn(CHROME, [...FLAGS, '--remote-debugging-port=0', `--user-data-dir=${dir}`], { stdio: ['ignore', 'ignore', 'pipe'] })
let stderr = ''
chrome.stderr.on('data', d => { stderr = (stderr + d).slice(-4000) })
let port, path
for (let i = 0; i < 300 && !path; i++) {
  try { [port, path] = readFileSync(join(dir, 'DevToolsActivePort'), 'utf8').trim().split('\n') } catch {}
  if (!path) await sleep(100)
}
if (!path) { out.error = 'no DevToolsActivePort'; out.stderr = stderr; console.log(JSON.stringify(out, null, 1)); chrome.kill(); process.exit(0) }
const ws = new WebSocket(`ws://127.0.0.1:${port}${path}`)
await new Promise(r => ws.addEventListener('open', r, { once: true }))
let id = 1; const pending = new Map(); const frames = {}
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data)
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); return }
  if (m.method === 'Page.screencastFrame') { frames[m.sessionId] = (frames[m.sessionId] || 0) + 1; call('Page.screencastFrameAck', { sessionId: m.params.sessionId }, m.sessionId).catch(() => {}) }
})
const call = (method, params = {}, sessionId) => { const i = id++; const msg = { id: i, method, params }; if (sessionId) msg.sessionId = sessionId; ws.send(JSON.stringify(msg)); return new Promise((res, rej) => pending.set(i, m => m.error ? rej(new Error(method + ': ' + m.error.message)) : res(m.result))) }
const attempt = async (f) => { try { return await f() } catch (e) { return { error: String(e.message || e) } } }

out.version = (await call('Browser.getVersion')).product
const { browserContextId } = await call('Target.createBrowserContext', { disposeOnDetach: true })
async function openPage(left, top) {
  const { targetId } = await call('Target.createTarget', { url: PAGE, browserContextId, newWindow: true, left, top, width: 700, height: 600 })
  const { sessionId } = await call('Target.attachToTarget', { targetId, flatten: true })
  await call('Page.enable', {}, sessionId); await call('Runtime.enable', {}, sessionId)
  await call('Emulation.setFocusEmulationEnabled', { enabled: true }, sessionId)
  const { windowId } = await call('Browser.getWindowForTarget', { targetId })
  await sleep(1500)
  return { targetId, sessionId, windowId }
}
const main = await openPage(50, 50)
const ev = async (p, e) => (await call('Runtime.evaluate', { expression: e, returnByValue: true }, p.sessionId)).result.value
const raf = async (p) => { const r0 = await ev(p, 'window.__raf'); const t0 = Date.now(); await sleep(2500); return +(((await ev(p, 'window.__raf')) - r0) / ((Date.now() - t0) / 1000)).toFixed(1) }
const cast = async (p) => { frames[p.sessionId] = 0; await call('Page.startScreencast', { format: 'jpeg', quality: 70 }, p.sessionId); const t0 = Date.now(); await sleep(2500); await call('Page.stopScreencast', {}, p.sessionId); return +(frames[p.sessionId] / ((Date.now() - t0) / 1000)).toFixed(1) }
const bounds = async (p) => (await call('Browser.getWindowBounds', { windowId: p.windowId })).bounds
const setBounds = (p, b) => call('Browser.setWindowBounds', { windowId: p.windowId, bounds: b })
const state = async (p) => ({ bounds: await attempt(() => bounds(p)), noViewerRafFps: await raf(p), screencastFps: await cast(p), visibility: await ev(p, 'document.visibilityState') })
const xHidden = () => {
  if (OZONE !== 'x11') return undefined
  try {
    const wid = execFileSync('xdotool', ['search', '--name', 'LeapMux linux probe'], { encoding: 'utf8' }).trim().split('\n')
    return wid.map(w => execFileSync('xprop', ['-id', w, '_NET_WM_STATE', 'WM_STATE'], { encoding: 'utf8' }).replace(/\s+/g, ' ').trim())
  } catch (e) { return 'xprop failed: ' + String(e.message).slice(0, 120) }
}

out.normal = await state(main)
out.minimize = await attempt(async () => { await setBounds(main, { windowState: 'minimized' }); await sleep(1500); return { ...(await state(main)), x11: xHidden() } })
// A keep-alive screencast: one captured frame in 60, at 16x16, never sent anywhere.
out.minimizedKeepAlive = await attempt(async () => {
  frames[main.sessionId] = 0
  await call('Page.startScreencast', { format: 'jpeg', quality: 10, maxWidth: 16, maxHeight: 16, everyNthFrame: 60 }, main.sessionId)
  await sleep(500)
  const r = await raf(main)
  const captured = frames[main.sessionId]
  await call('Page.stopScreencast', {}, main.sessionId)
  return { rafFps: r, capturedFrames: captured, noViewerRafFpsAfterStop: await raf(main) }
})
out.restore = await attempt(async () => { await setBounds(main, { windowState: 'normal' }); await call('Target.activateTarget', { targetId: main.targetId }); await sleep(1500); return { ...(await state(main)), x11: xHidden() } })
out.offscreen = await attempt(async () => { await setBounds(main, { left: -32000, top: -32000 }); await sleep(1500); return await state(main) })
out.backOnScreen = await attempt(async () => { await setBounds(main, { left: 50, top: 50, width: 700, height: 600 }); await sleep(1500); return await state(main) })
out.covered = await attempt(async () => {
  const cover = await openPage(50, 50)
  await call('Target.activateTarget', { targetId: cover.targetId }); await sleep(1500)
  const r = await state(main)
  await call('Target.closeTarget', { targetId: cover.targetId }); await sleep(500)
  return r
})

// Real X input through xdotool: a calibration click with the flag off, then
// the same input with the flag on, then a read after the flag is lifted.
if (INJECT === 'xdotool') {
  out.input = await attempt(async () => {
    await setBounds(main, { windowState: 'normal' }); await setBounds(main, { left: 50, top: 50, width: 700, height: 600 })
    await call('Target.activateTarget', { targetId: main.targetId }); await sleep(1000)
    const geo = async (p) => ev(p, `(()=>{const ox=window.screenX+(outerWidth-innerWidth)/2, oy=window.screenY+(outerHeight-innerHeight);const b=document.getElementById('b').getBoundingClientRect(), i=document.getElementById('i').getBoundingClientRect();return {b:[Math.round(ox+b.x+b.width/2),Math.round(oy+b.y+b.height/2)], i:[Math.round(ox+i.x+i.width/2),Math.round(oy+i.y+i.height/2)]}})()`)
    const xclick = ([x, y]) => execFileSync('xdotool', ['mousemove', '--sync', String(x), String(y), 'click', '1'])
    const xtype = (s) => execFileSync('xdotool', ['type', '--delay', '50', s])
    const take = async (p) => { const l = await ev(p, 'window.__log'); await ev(p, 'window.__log=[]'); return l }
    const g = await geo(main)
    await take(main)
    xclick(g.b); await sleep(300)
    const calibration = await take(main)
    await call('Input.setIgnoreInputEvents', { ignore: true }, main.sessionId)
    xclick(g.b); xclick(g.b); xclick(g.i); xtype('abc'); await sleep(500)
    const whileSet = await take(main)
    await call('Input.setIgnoreInputEvents', { ignore: false }, main.sessionId); await sleep(1500)
    const afterLift = await take(main)
    // Per target: the flag on the first window only, real input to a second one.
    await call('Input.setIgnoreInputEvents', { ignore: true }, main.sessionId)
    const pop = await openPage(800, 50)
    await call('Target.activateTarget', { targetId: pop.targetId }); await sleep(800)
    const gp = await geo(pop)
    await take(pop)
    xclick(gp.b); xclick(gp.i); xtype('xyz'); await sleep(500)
    const popup = await take(pop)
    // An agent click with the flag lifted for each call.
    const box = await ev(main, `(()=>{const r=document.getElementById('b').getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()`)
    await take(main)
    for (const type of ['mousePressed', 'mouseReleased']) { await call('Input.setIgnoreInputEvents', { ignore: false }, main.sessionId); await call('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 }, main.sessionId); await call('Input.setIgnoreInputEvents', { ignore: true }, main.sessionId) }
    await sleep(300)
    const agent = await take(main)
    const brief = l => l.map(e => `${e.t}${e.key ? ':' + e.key : ''}@${e.target}${e.trusted ? '' : '(untrusted)'}`)
    return { geometry: g, calibration: brief(calibration), whileSet: brief(whileSet), afterLift: brief(afterLift), popupWithoutFlag: brief(popup), agentClickWithLift: brief(agent) }
  })
}
out.stderrTail = stderr.split('\n').filter(l => /ERROR|FATAL|wayland|ozone/i.test(l)).slice(-6)
console.log(JSON.stringify(out, null, 1))
ws.close(); chrome.kill(); await sleep(500); rmSync(dir, { recursive: true, force: true }); process.exit(0)
