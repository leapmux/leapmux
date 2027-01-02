import type { Download, Locator, Page } from '@playwright/test'
import type { Buffer } from 'node:buffer'
import type { CLIConfigDir } from './helpers/cli'
import type { WorkspaceFixture } from './helpers/workspace'
import { mkdir, readFile, rename, rm, stat, utimes, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { fromBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { CORRELATION_ID_BYTES, MAX_CHUNK_SIZE, WS_CHANNEL_ROUTE } from '~/generated/contracts/wire'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { ChannelMessageSchema, ChannelService, OpenChannelRequestSchema, OpenChannelResponseSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { HTML_PREVIEW_LIMITS } from '~/lib/artifactHtmlProtocol'
import { unframeBytes } from '~/lib/channelFraming'
import { procedureOf } from '~/lib/rpcProcedure'
import { excludedCssLiterals, previewCssLiterals } from '~/test-support/artifactCssCases'
import { test as base } from './fixtures'
import { browserEval, browserPane, browserPaneIds, waitForBrowserFrame, waitForNewBrowserPaneId } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { requestMessage, responseMessage } from './helpers/connectCodec'
import { settleFrames } from './helpers/frames'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { withNativeWorker } from './helpers/nativeWorker'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn } from './helpers/scriptedTurn'
import { expectToastRecorded } from './helpers/toast'
import { solidPngBytes } from './helpers/toolImages'
import { agentTabs, assistantBubbles, loginViaToken, openWorkspace, selectedTabRow, sendMessage, tabById, visibleOnly, waitForAgentIdle } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'
import { commitFile, git, initGitRepo } from './helpers/worktree'

const interactiveSource = `<!doctype html>
<style>
  .motion { opacity: 0.7; animation-name: fade; animation-duration: 2s; animation-iteration-count: infinite }
  @keyframes fade { from { opacity: 0.4 } to { opacity: 1 } }
</style>
<h1>Queue simulation</h1>
<p id="status">Static result</p>
<svg viewBox="0 0 100 40" width="100" height="40"><circle id="dot" class="motion" cx="20" cy="20" r="5" fill="teal"></circle></svg>
<button id="next"><span>Advance queue</span></button>
<label>Queue target <input id="target" value="112" type="range" min="100" max="120" step="2"></label>
<label>Queue volume <input id="volume" max="9" min="1" type="range"></label>
<label>Queue size <input id="size" value="12" type="number" min="10" max="20"></label>
<label>Queue name <input id="name" type="text"></label>
<p id="defaults">Waiting for control values</p>
<button id="clamp">Set the target above its range</button>
<button id="profile">Check available features</button>
<button id="schedule">Schedule a status update</button>
<button id="unsupported">Apply unsupported formatting</button>
<script>
  const status = document.getElementById('status');
  const dot = document.getElementById('dot');
  status.textContent = 'Isolated script is ready';
  const values = ['target', 'volume', 'size', 'name'].map(id => document.getElementById(id).value);
  document.getElementById('defaults').textContent = 'Initial values [' + values.join(', ') + ']';
  document.getElementById('next').addEventListener('click', () => {
    Promise.resolve().then(() => {
      dot.setAttribute('cx', '75');
      status.textContent = 'Queue advanced';
    });
  });
  const target = document.getElementById('target');
  target.addEventListener('input', () => { status.textContent = 'Queue target ' + target.value; });
  document.getElementById('clamp').addEventListener('click', () => {
    target.value = '200';
    status.textContent = 'Normalized queue target ' + target.value + ' from ' + target.getAttribute('value');
  });
  document.getElementById('profile').addEventListener('click', () => {
    const unavailable = [typeof fetch, typeof location, typeof localStorage, typeof Worker,
      typeof navigator, typeof clipboard, typeof target.ownerDocument].every(value => value === 'undefined');
    status.textContent = unavailable ? 'Only preview features are available' : 'Unexpected feature';
  });
  document.getElementById('schedule').addEventListener('click', () => {
    status.textContent = 'Status update queued';
    setTimeout(() => { status.textContent = 'Scheduled status delivered'; }, 20);
  });
  document.getElementById('unsupported').addEventListener('click', () => {
    setTimeout(() => { dot.setAttribute('style', 'opacity: 1'); }, 10);
  });
</script>
`

const unsupportedSource = '<h1>Static summary</h1>\n<link rel="stylesheet" href="https://preview-test.invalid/theme.css">\n<p style="backdrop-filter: blur(4px)">Source is available.</p><script>console.log(1)</script>\n'

function gitPage(label: string, size: number) {
  const heading = `<h1>${label}</h1>\r\n`
  const padding = ' '.repeat(size - heading.length - '<!-- -->'.length)
  return `<!-- ${padding}-->${heading}`
}
const headSource = gitPage('Committed copy', 300 * 1024)
const stagedSource = gitPage('Indexed copy', 300 * 1024)
const workingSource = gitPage('Working copy', 300 * 1024)
const largerSource = gitPage('Large committed copy', 600 * 1024)

const runtimeCases = [
  [
    'Samples',
    'new ArrayBuffer(size).byteLength',
    1024 * 1024,
    HTML_PREVIEW_LIMITS.heapBytes,
    'failed in the isolated preview',
  ],
  [
    'Path depth',
    'depth(size)',
    16,
    4096,
    // The browser can report its WebAssembly stack failure before QuickJS reports its own.
    /failed in the isolated preview|isolated preview could not run this operation/u,
  ],
  [
    'Timers',
    'queueTimers(size)',
    HTML_PREVIEW_LIMITS.timers,
    HTML_PREVIEW_LIMITS.timers + 1,
    'timer limit',
  ],
  [
    'Updates',
    'updateRows(size)',
    HTML_PREVIEW_LIMITS.maxPatches,
    HTML_PREVIEW_LIMITS.maxPatches + 1,
    'update limit',
  ],
  [
    'Jobs',
    'queueRows(size)',
    HTML_PREVIEW_LIMITS.pendingJobs,
    HTML_PREVIEW_LIMITS.pendingJobs + 1,
    'pending job limit',
  ],
] as const

const limitsSource = `<p id="result">Static report</p>${
  runtimeCases.flatMap(([label], index) => [
    `<button id="normal_${index}">Review ${label}</button>`,
    `<button id="limit_${index}">Review extra ${label}</button>`,
  ]).join('')
}<script>
    const result = document.getElementById('result');
    const depth = steps => steps === 0 ? 0 : 1 + depth(steps - 1);
    const queueTimers = count => {
      for (let index = 0; index < count; index++) setTimeout(() => {}, 60_000);
      return count;
    };
    const updateRows = count => {
      for (let index = 1; index <= count; index++) result.textContent = String(index);
    };
    const queueRows = count => {
      for (let index = 1; index <= count; index++) Promise.resolve().then(() => { result.textContent = String(index); });
    };
    ${runtimeCases.map(([label, expression, normal, limit], index) => {
      const bind = (id: string, size: number) => `document.getElementById('${id}').addEventListener('click', () => {
        const size = ${size};
        const value = ${expression};
        if (value !== undefined) result.textContent = '${label}: ' + value;
      });`
      return bind(`normal_${index}`, normal) + bind(`limit_${index}`, limit)
    }).join('\n')}
  </script>`

const scheduledSource = `<p id="result">Static report</p>
<button id="normal">Calculate a sample</button>
<button id="longer">Calculate the extended sample</button>
<button id="updates">Show progress for all samples</button>
<script>
  const result = document.getElementById('result');
  function calculate(count) {
    let sample = 1;
    for (let index = 0; index < count; index++) sample = (Math.imul(sample, 31) + index) >>> 0;
    result.textContent = 'Sample complete: ' + sample;
  }
  document.getElementById('normal').addEventListener('click', () => setTimeout(() => calculate(16), 0));
  document.getElementById('longer').addEventListener('click', () => setTimeout(() => calculate(512), 0));
  document.getElementById('updates').addEventListener('click', () => {
    for (let row = 1; row <= ${HTML_PREVIEW_LIMITS.timers}; row++)
      setTimeout(() => { result.textContent = 'Sample ' + row; }, 0);
  });
</script>`

const packedWorkerURL = (url: string) => url.includes('artifactHtmlWorker')

function channelMessage(message: Buffer | string) {
  if (typeof message === 'string')
    return undefined
  const frame = unframeBytes(message)
  return frame.ok
    ? fromBinary(ChannelMessageSchema, frame.payload)
    : undefined
}

function reportDirectory(workspace: { workingDir?: string }) {
  if (!workspace.workingDir)
    throw new Error('The HTML preview test needs its own Working directory.')
  return workspace.workingDir
}

async function downloadFile(page: Page) {
  await visibleOnly(page.getByTestId('file-actions-trigger')).click()
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    visibleOnly(page.getByTestId('file-actions-download-button')).click(),
  ])
  return download.path()
}

async function runQueue(page: Page, reader: Locator) {
  const preview = reader.getByRole('region', { name: 'HTML preview' })
  await expect(preview.getByText('Static result')).toBeVisible()
  await expect(preview.getByRole('slider', { name: 'Queue target' })).toHaveValue('112')
  await expect(preview.getByRole('slider', { name: 'Queue volume' })).toHaveValue('5')
  await expect(preview.getByRole('spinbutton', { name: 'Queue size' })).toHaveValue('12')
  await expect(preview.getByRole('textbox', { name: 'Queue name' })).toHaveValue('')
  await reader.getByRole('button', { name: 'Run Preview' }).click()
  await expect(preview.getByText('Isolated script is ready')).toBeVisible()
  await expect(preview.getByText('Initial values [112, 5, 12, ]')).toBeVisible()
  await expect(preview.locator('circle')).toHaveCSS('animation-play-state', 'running')
  await preview.getByRole('slider', { name: 'Queue target' }).press('End')
  await expect(preview.getByText('Queue target 120')).toBeVisible()
  await preview.getByRole('button', { name: 'Advance queue' }).locator('span').click()
  await expect(preview.getByText('Queue advanced')).toBeVisible()
  await expect(preview.locator('circle')).toHaveAttribute('cx', '75')
  await preview.getByRole('button', { name: 'Set the target above its range' }).click()
  await expect(preview.getByRole('slider', { name: 'Queue target' })).toHaveValue('120')
  await expect(preview.getByText('Normalized queue target 120 from 112')).toBeVisible()

  const outsideRequests: string[] = []
  await page.route('https://preview-test.invalid/**', async (route) => {
    outsideRequests.push(route.request().url())
    await route.fulfill({ status: 204 })
  })
  const url = page.url()
  await preview.getByRole('button', { name: 'Check available features' }).click()
  await expect(preview.getByText('Only preview features are available')).toBeVisible()
  expect(page.url()).toBe(url)
  expect(outsideRequests).toEqual([])
  return { preview, outsideRequests }
}

const test = base.extend({
  agentWorkingDir: async ({}, use) => {
    const directory = createTestDirectory('html-preview-')
    initGitRepo(directory)
    git(directory, ['config', 'core.autocrlf', 'false'])
    commitFile(directory, 'versions.html', headSource, 'Commit the report snapshot')
    commitFile(directory, 'large.html', largerSource, 'Commit the full report source')
    await writeFile(join(directory, 'versions.html'), stagedSource)
    git(directory, ['add', '--', 'versions.html'])
    await writeFile(join(directory, 'versions.html'), workingSource)
    await writeFile(join(directory, 'queue.html'), interactiveSource)
    await writeFile(join(directory, 'fallback.htm'), unsupportedSource)
    await writeFile(join(directory, 'limits.html'), limitsSource)
    await writeFile(join(directory, 'scheduled.html'), scheduledSource)
    await writeFile(join(directory, 'nodes.html'), '<br>'.repeat(HTML_PREVIEW_LIMITS.staticNodes))
    await writeFile(join(directory, 'extra-node.html'), '<br>'.repeat(HTML_PREVIEW_LIMITS.staticNodes + 1))
    await use(directory)
  },
})

test('preserves the browser interpretation of supported CSS in an interactive preview', async ({ page, authenticatedWorkspace, modelScript }) => {
  const rules = previewCssLiterals.map(([property, value], index) => `.sample-${index} { ${property}: ${value} }`).join('\n')
  await writeFile(join(reportDirectory(authenticatedWorkspace), 'styles.html'), `
    <style>${rules}</style>
    <p id="state">Static styles</p>
    <script>document.getElementById('state').textContent = 'Interactive styles'</script>`)
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the style samples.',
    answer: 'Open the [style samples](./styles.html).',
  })
  await assistantBubbles(page).filter({ hasText: 'style samples' }).getByRole('button', { name: 'style samples' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const preview = file.getByRole('region', { name: 'HTML preview' })
  await expect(preview.getByText('Static styles')).toBeVisible()
  await expect(file.getByTestId('artifact-html-diagnostic')).toHaveCount(0)
  const differences = await preview.evaluate((region, { supported, excluded }) => {
    const sheet = region.shadowRoot!.querySelector('style')!.sheet!
    const projected = new Map(Array.from(sheet.cssRules)
      .filter((rule): rule is CSSStyleRule => rule instanceof CSSStyleRule)
      .map(rule => [rule.selectorText, rule.style.cssText]))
    const issues: string[] = []
    for (const [index, [property, value]] of supported.entries()) {
      const original = document.createElement('div').style
      original.setProperty(property, value)
      const actual = projected.get(`.sample-${index}`)
      if (!original.length || actual !== original.cssText)
        issues.push(`${property} expected "${original.cssText}" and received "${actual}"`)
    }
    for (const [property, value] of excluded) {
      if (!CSS.supports(property, value))
        issues.push(`Expected valid CSS for the excluded declaration ${property}: ${value}`)
    }
    return issues
  }, { supported: previewCssLiterals, excluded: excludedCssLiterals })
  expect(differences).toEqual([])
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(preview.getByText('Interactive styles')).toBeVisible()
})

test('renders a responsive menu with scoped decorations before and after starting its script', async ({ page, authenticatedWorkspace, modelScript }) => {
  const tokens = Array.from({ length: 45 }, (_, i) => `--space-${i}: ${i}px;`).join('')
  await writeFile(join(reportDirectory(authenticatedWorkspace), 'menu.html'), `
    <style>
      :root { ${tokens} --weight: 600; --accent: teal; --mix: 50% }
      .menu { container-type: inline-size; width: 200px }
      .wide { width: 340px }
      .item { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; line-height: 20px; font-weight: var(--weight) }
      .item::before { content: ""; display: inline-block; width: var(--space-40); background: color-mix(in srgb, var(--accent) var(--mix), transparent) }
      @container (max-width: 240px) { .item { color: red } }
      @container (min-width: 320px) { .item { color: teal } }
    </style>
    <body style="max-width: 400px">
    <button aria-haspopup="menu" id="resize">Resize menu</button>
    <div id="menu" class="menu" role="menu"><div role="menuitemradio" aria-disabled="true" class="item">First<br>Second<br>Third</div></div>
    <script>
      document.getElementById('resize').addEventListener('click', () => document.getElementById('menu').classList.toggle('wide'))
    </script>`)
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the menu.',
    answer: 'Open the [responsive menu](./menu.html).',
  })
  await assistantBubbles(page).getByRole('button', { name: 'responsive menu' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const preview = file.getByRole('region', { name: 'HTML preview' })
  const item = preview.getByRole('menuitemradio')
  await expect(item).toBeVisible()
  await expect(file.getByTestId('artifact-html-diagnostic')).toHaveCount(0)
  await expect(item).toHaveAttribute('aria-disabled', 'true')
  await expect(item).toHaveCSS('font-weight', '600')
  await expect(item).toHaveCSS('height', '40px')
  await expect(item).toHaveCSS('color', 'rgb(255, 0, 0)')
  expect(await item.evaluate(el => getComputedStyle(el, '::before').width)).toBe('40px')
  expect(await preview.evaluate(el => getComputedStyle(el.shadowRoot!.querySelector('div')!).maxWidth)).toBe('400px')
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(file.getByText('Preview running.')).toBeVisible()
  await preview.getByRole('button', { name: 'Resize menu' }).click()
  await expect(item).toHaveCSS('color', 'rgb(0, 128, 128)')
})

test('paints local SVG gradients and recalculates dependent colors on a theme change', async ({ page, authenticatedWorkspace, modelScript }) => {
  await writeFile(join(reportDirectory(authenticatedWorkspace), 'colors.html'), `
    <style>
      .panel {
        --soft: rgb(from var(--ink) r g b / .5);
        --edge: var(--shadow), inset 0 1px 0 #fff;
        --shadow: 0 2px 6px rgb(from var(--ink) r g b / 0.14);
        --ink: var(--accent);
        --accent: red;
        background: var(--soft);
        box-shadow: var(--edge);
        width: 80px;
        height: 40px;
      }
      .panel.alternate { --accent: blue }
    </style>
    <div class="panel" id="panel"></div>
    <svg width="160" height="80" viewBox="0 0 160 80">
      <rect width="80" height="80" fill="url(#line)"/>
      <rect x="80" width="80" height="80" fill="url(#spot)"/>
      <defs>
        <linearGradient id="line" x1="0" x2="80" gradientUnits="userSpaceOnUse">
          <stop stop-color="red"/><stop offset="1" stop-color="blue"/>
        </linearGradient>
        <radialGradient id="spot">
          <stop stop-color="red"/><stop offset="100%" stop-color="blue"/>
        </radialGradient>
      </defs>
    </svg>
    <button id="theme">Change theme</button>
    <script>
      document.getElementById('theme').addEventListener('click', () => document.getElementById('panel').classList.toggle('alternate'))
    </script>`)
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the gradients.',
    answer: 'Open the [color samples](./colors.html).',
  })
  await assistantBubbles(page).getByRole('button', { name: 'color samples' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const preview = file.getByRole('region', { name: 'HTML preview' })
  const svg = preview.locator('svg')
  await expect(svg).toBeVisible()
  await expect(file.getByTestId('artifact-html-diagnostic')).toHaveCount(0)
  const ids = await svg.locator('defs > *').evaluateAll(elements => elements.map(el => el.id))
  expect(ids).toHaveLength(2)
  expect(ids).not.toContain('line')
  expect(ids).not.toContain('spot')
  for (const [i, id] of ids.entries())
    await expect(svg.locator('rect').nth(i)).toHaveAttribute('fill', `url(#${id})`)

  // Sample the rendered colors, including a forward reference to each gradient.
  const pixels = await page.evaluate(async (png) => {
    const bytes = Uint8Array.from(atob(png), ch => ch.charCodeAt(0))
    const image = await createImageBitmap(new Blob([bytes], { type: 'image/png' }))
    const ctx = new OffscreenCanvas(160, 80).getContext('2d')!
    ctx.drawImage(image, 0, 0, 160, 80)
    image.close()
    return [8, 72, 120, 156].map((x) => {
      const data = ctx.getImageData(x, 40, 1, 1).data
      return data[0]! - data[2]!
    })
  }, (await svg.screenshot()).toString('base64'))
  expect(pixels[0]).toBeGreaterThan(150)
  expect(pixels[1]).toBeLessThan(-150)
  expect(pixels[2]).toBeGreaterThan(150)
  expect(pixels[3]).toBeLessThan(-150)

  const panel = preview.locator('.panel')
  const panelColor = () => panel.evaluate((el) => {
    const ctx = new OffscreenCanvas(1, 1).getContext('2d')!
    ctx.fillStyle = getComputedStyle(el).backgroundColor
    ctx.fillRect(0, 0, 1, 1)
    return Array.from(ctx.getImageData(0, 0, 1, 1).data)
  })
  expect(await panelColor()).toEqual([255, 0, 0, 128])
  await expect(panel).toHaveCSS('box-shadow', /inset/u)
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(file.getByText('Preview running.')).toBeVisible()
  await preview.getByRole('button', { name: 'Change theme' }).click()
  await expect.poll(panelColor).toEqual([0, 0, 255, 128])
})

test('runs a watch size toggle after dropping an unsupported presentation hint', async ({ page, authenticatedWorkspace, modelScript }) => {
  const path = Array.from({ length: 320 }, (_, i) => `M${i % 25} ${Math.floor(i / 25)}h1v1h-1z`).join('')
  expect(path.length).toBeGreaterThan(HTML_PREVIEW_LIMITS.stringLength)
  await writeFile(join(reportDirectory(authenticatedWorkspace), 'watch.html'), `
    <style>
      body { -webkit-font-smoothing: auto }
      .watch { font-size: 24px; width: 14em; overflow: auto; scrollbar-width: none; backdrop-filter: blur(2px) }
      .actual .watch { font-size: 16px }
      button { font: inherit }
    </style>
    <div id="gallery"><div class="watch">
      <button id="zoom" aria-pressed="false">Toggle actual size</button>
      <svg shape-rendering="crispEdges" viewBox="0 0 25 25"><path d="${path}"/></svg>
    </div></div>
    <script>
      const gallery = document.getElementById('gallery')
      const toggle = document.getElementById('zoom')
      toggle.addEventListener('click', () => {
        const actual = gallery.classList.toggle('actual')
        toggle.setAttribute('aria-pressed', actual ? 'true' : 'false')
      })
    </script>`)
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the watch mockup.',
    answer: 'Open the [watch mockup](./watch.html).',
  })
  await assistantBubbles(page).filter({ hasText: 'watch mockup' }).getByRole('button', { name: 'watch mockup' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const preview = file.getByRole('region', { name: 'HTML preview' })
  const toggle = preview.getByRole('button', { name: 'Toggle actual size' })
  await expect(file.getByTestId('artifact-html-diagnostic')).toContainText('Preview may look different.')
  await expect(file.getByTestId('artifact-html-diagnostic-toggle')).toHaveCount(0)
  await expect(preview.locator('.watch')).toHaveCSS('backdrop-filter', 'none')
  await expect(preview.locator('.watch')).toHaveCSS('scrollbar-width', 'none')
  await expect(preview.locator('path')).toHaveAttribute('d', path)
  await expect(preview.locator('path')).toHaveCSS('shape-rendering', /^crispEdges$/iu)
  await expect(toggle).toHaveCSS('font-size', '24px')
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(file.getByText('Preview running.')).toBeVisible()
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-pressed', 'true')
  await expect(toggle).toHaveCSS('font-size', '16px')
  await toggle.press('Enter')
  await expect(toggle).toHaveAttribute('aria-pressed', 'false')
  await expect(toggle).toHaveCSS('font-size', '24px')
})

test('updates only the selected sidebar row in an interactive preview', async ({ page, authenticatedWorkspace, modelScript }) => {
  const rows = Array.from({ length: 32 }, (_, i) => `
    <div class="row">
      <button aria-expanded="true"><span>Toggle row ${i}</span></button>
      <div><span class="label">Workspace ${i}</span></div>
    </div>`).join('')
  await writeFile(join(reportDirectory(authenticatedWorkspace), 'sidebar.html'), `
    <section class="sidebar">${rows}</section>
    <script>
      for (const row of document.querySelectorAll('.sidebar .row')) {
        const button = row.querySelector('button')
        button.addEventListener('click', () => {
          const label = row.querySelector('.sidebar .label')
          label.hidden = !label.hidden
          button.setAttribute('aria-expanded', String(!label.hidden))
        })
      }
    </script>`)
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the sidebar.',
    answer: 'Open the [sidebar mockup](./sidebar.html).',
  })
  await assistantBubbles(page).getByRole('button', { name: 'sidebar mockup' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const preview = file.getByRole('region', { name: 'HTML preview' })
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(file.getByText('Preview running.')).toBeVisible()
  const toggle = preview.getByRole('button', { name: 'Toggle row 31' })
  const label = preview.getByText('Workspace 31', { exact: true })
  await expect(label).toBeVisible()
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await expect(label).toBeHidden()
  await expect(preview.locator('.label:visible')).toHaveCount(31)
  await toggle.click()
  await expect(label).toBeVisible()
})

test('runs a local HTML preview only on request and retires a timer after a refused update', async ({ page, authenticatedWorkspace, modelScript }) => {
  const directory = reportDirectory(authenticatedWorkspace)
  const queuePath = join(directory, 'queue.html')
  const sourceTime = new Date('2025-01-03T12:30:00Z')
  await utimes(queuePath, sourceTime, sourceTime)
  const sourceFile = await stat(queuePath)
  const wasmRequests: string[] = []
  page.on('request', (request) => {
    const url = request.url()
    if (url.includes('emscripten') || url.includes('artifactHtmlGuest'))
      wasmRequests.push(url)
  })
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the HTML files.',
    answer: 'Read the [queue demo](./queue.html) and [fallback report](./fallback.htm).',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'queue demo' }).first()
  const tabLists = page.getByTestId('tab-list').and(page.locator(':visible'))
  const initialTiles = await tabLists.count()
  await bubble.locator('[data-local-link="./queue.html"]').click()
  const file = page.getByTestId('file-viewer-content').and(page.locator(':visible'))
  await expect(file.getByRole('radio', { name: 'Preview', exact: true })).toHaveAttribute('aria-checked', 'true')
  const preview = file.getByRole('region', { name: 'HTML preview' })
  await expect(preview.getByText('Static result')).toBeVisible()
  expect(wasmRequests).toHaveLength(0)
  const { outsideRequests } = await runQueue(page, file)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await expect(preview.locator('circle')).toHaveCSS('animation-play-state', 'paused')
  await preview.getByRole('button', { name: 'Schedule a status update' }).click()
  await expect(preview.getByText('Status update queued')).toBeVisible()
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await expect(preview.getByText('Scheduled status delivered')).toBeVisible()
  await preview.getByRole('button', { name: 'Apply unsupported formatting' }).click()
  await expect(file.getByRole('status').filter({ hasText: 'outside the preview profile' })).toBeVisible()
  await expect(preview.getByText('Static result')).toBeVisible()
  await expect(preview.locator('circle')).toHaveAttribute('cx', '20')
  expect(await tabLists.count()).toBe(initialTiles)

  const replacementWorker = page.waitForEvent('worker', worker => packedWorkerURL(worker.url()))
  await file.getByRole('button', { name: 'Reset Preview' }).click()
  const replaced = await replacementWorker
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(preview.getByText('Isolated script is ready')).toBeVisible()
  const closedAfterReplacement = replaced.waitForEvent('close')
  const replacementPath = join(directory, 'queue-next.html')
  await writeFile(replacementPath, '<h1>Replacement report</h1>'.padEnd(sourceFile.size, ' '))
  await utimes(replacementPath, sourceTime, sourceTime)
  await rename(replacementPath, queuePath)
  const replacement = await stat(queuePath)
  expect(replacement.size).toBe(sourceFile.size)
  expect(replacement.mtimeMs).toBe(sourceFile.mtimeMs)
  await closedAfterReplacement
  await expect(file.getByRole('radio', { name: 'Preview', exact: true })).toHaveAttribute('aria-checked', 'true')
  await expect(preview.getByRole('heading', { name: 'Replacement report' })).toBeVisible()
  await agentTabs(page).first().click()
  await bubble.locator('[data-local-link="./fallback.htm"]').click()
  await expect(file.getByRole('radio', { name: 'Preview', exact: true })).toHaveAttribute('aria-checked', 'true')
  await expect(preview.getByRole('heading', { name: 'Static summary' })).toBeVisible()
  await expect(file.getByRole('status').filter({ hasText: 'Line 2' })).toBeVisible()
  await expect(file.getByRole('button', { name: 'Run Preview' })).toHaveCount(0)
  expect(outsideRequests).toEqual([])
  expect(await readFile(await downloadFile(page), 'utf8')).toBe(unsupportedSource)
})

test('runs the published artifact through the same preview and disposes it when the tab closes', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const artifactTitle = 'Queue simulation artifact'
  const executable = process.platform === 'win32'
    ? 'leapmux.exe'
    : 'leapmux'
  const step = await modelScript.queue(
    {
      toolCalls: [
        bashToolCall(AgentProvider.CLAUDE_CODE, 'publish-queue', `${executable} artifact publish --kind html --request-id queue-fixture --title "Queue simulation artifact" --file-name queue.html --input queue.html`),
      ],
    },
    { text: 'The queue artifact is available.' },
  )
  await sendMessage(page, modelScript.prompt('Publish the saved queue simulation from this workspace.'))
  await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= step + 2)
  await modelScript.waitForSteps(step + 2)
  await waitForAgentIdle(page)

  const card = visibleOnly(page.getByRole('region', { name: artifactTitle, exact: true }))
  const hiddenWorkerReady = page.waitForEvent('worker', worker => packedWorkerURL(worker.url()))
  await card.getByRole('button', { name: 'Open Interactive Preview' }).click()
  const hiddenWorker = await hiddenWorkerReady
  const reader = card.filter({
    has: page.getByRole('heading', { name: artifactTitle, exact: true }),
  })
  const width = page.viewportSize()
  if (!width)
    throw new Error('The HTML preview test requires a viewport.')
  const { preview } = await runQueue(page, reader)
  const beforeResize = await preview.boundingBox()
  expect(beforeResize).not.toBeNull()
  await page.setViewportSize({
    width: Math.min(900, width.width - 200),
    height: width.height,
  })
  await expect.poll(async () => {
    const box = await preview.boundingBox()
    return box === null
      ? 0
      : Math.abs(box.width - beforeResize!.width)
  }).toBeGreaterThan(10)
  const [region, pane] = await Promise.all([
    preview.boundingBox(),
    reader.boundingBox(),
  ])
  expect(region!.x).toBeGreaterThanOrEqual(pane!.x)
  expect(region!.x + region!.width).toBeLessThanOrEqual(pane!.x + pane!.width + 1)
  await expect(preview).toHaveCSS('contain', /^(?:content|layout (?:paint style|style paint))$/u)
  await expect(preview.locator('circle')).toHaveCSS('animation-play-state', 'running')
  await preview.getByRole('slider', { name: 'Queue target' }).press('Home')
  await expect(preview.getByText('Queue target 100')).toBeVisible()
  const closedOnHide = hiddenWorker.waitForEvent('close')
  await agentTabs(page).first().click()
  await closedOnHide
  await expect(preview).toHaveCount(0)
  await card.getByRole('button', { name: 'Open Interactive Preview' }).click()
  await expect(preview.getByText('Static result')).toBeVisible()
  const download = page.waitForEvent('download')
  await reader.getByRole('button', { name: 'Download HTML Source' }).click()
  expect(await readFile(await (await download).path(), 'utf8')).toBe(interactiveSource)

  await reader.getByRole('radio', { name: 'Source', exact: true }).click()
  await expect(reader.locator('pre')).toHaveText(interactiveSource)
  await reader.getByRole('radio', { name: 'Preview', exact: true }).click()
  await reader.getByRole('button', { name: 'Run Preview' }).click()
  await expect(preview.getByText('Isolated script is ready')).toBeVisible()
  const selectedTab = selectedTabRow(page, artifactTitle)
  const tabId = await selectedTab.getAttribute('data-tab-id')
  if (tabId === null)
    throw new Error('The selected artifact tab has no ID.')
  const tab = tabById(page, tabId)
  await tab.hover()
  // Each run of the preview replaces its worker, so take the one that runs now.
  const [closingWorker, ...otherWorkers] = page.workers().filter(worker => packedWorkerURL(worker.url()))
  expect(closingWorker, 'the open preview runs in a worker').toBeDefined()
  expect(otherWorkers, 'each replaced worker is closed').toEqual([])
  await Promise.all([
    closingWorker!.waitForEvent('close'),
    tab.getByTestId('tab-close').click(),
  ])
  await expect(tab).toHaveCount(0)
  await expect(preview).toHaveCount(0)
})

function htmlFileOpener(page: Page, cli: CLIConfigDir, workspace: WorkspaceFixture, workerId: string) {
  const directory = reportDirectory(workspace)
  return async (path: string, view: 'working' | 'head' | 'staged') => {
    const { id } = await runCLI(cli, [
      'file',
      'open',
      join(directory, path),
      '--worker',
      workerId,
      '--workspace',
      workspace.workspaceId,
      '--dir',
      directory,
      '--view-mode',
      view,
    ]) as { id: string }
    const tab = tabById(page, id)
    await tab.click()
    await expect(tab).toHaveAttribute('aria-selected', 'true')
    return id
  }
}

test('opens the displayed HTML file offline from Source and a preview diagnostic without publishing it', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const directory = reportDirectory(authenticatedWorkspace)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const artifacts = async () => ((await runCLI(cli, ['artifact', 'list']) as { artifacts?: unknown[] }).artifacts ?? [])
  const before = await artifacts()
  const openOffline = async (button: Locator, heading: string) => {
    const panes = new Set(await browserPaneIds(page))
    await button.click()
    const id = await waitForNewBrowserPaneId(page, panes, 'the file opens in a new Browser tab')
    await expect(browserPane(page, id).getByTestId('browser-offline-badge')).toBeVisible()
    await waitForBrowserFrame(page, id, 0)
    await expect.poll(() => browserEval(cli, id, 'document.querySelector("h1")?.textContent')).toBe(heading)
  }
  const open = htmlFileOpener(page, cli, authenticatedWorkspace, leapmuxServer.workerId)
  await open('versions.html', 'staged')
  await expect(file.getByRole('heading', { name: 'Indexed copy' })).toBeVisible()
  await file.getByRole('radio', { name: 'Source' }).click()
  // Move the index after the viewer loads. Reading the path or the index
  // again would open a different document from the one on screen.
  git(directory, ['add', '--', 'versions.html'])
  await openOffline(file.getByRole('button', { name: 'Open in Offline Browser Tab' }), 'Indexed copy')

  await writeFile(join(directory, 'canvas.htm'), `<h1>Static summary</h1><canvas></canvas>
    <script>
      const context = document.querySelector('canvas').getContext('2d')
      context.fillRect(0, 0, 1, 1)
      document.querySelector('h1').textContent = 'Canvas alpha ' + context.getImageData(0, 0, 1, 1).data[3]
    </script>`)
  await open('canvas.htm', 'working')
  await openOffline(file.getByTestId('artifact-html-open-offline-browser'), 'Canvas alpha 255')
  expect(await artifacts()).toEqual(before)
})

test('reads and downloads exact Working, HEAD, and Staged bytes from Git', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const directory = reportDirectory(authenticatedWorkspace)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const mode = (name: string) => file.getByRole('radio', { name, exact: true })
  const preview = file.getByRole('region', { name: 'HTML preview' })
  const open = htmlFileOpener(page, cli, authenticatedWorkspace, leapmuxServer.workerId)
  const report = await open('versions.html', 'working')
  let stagedDownload: string | undefined
  for (const [version, label, bytes] of [
    ['working', 'Working copy', workingSource],
    ['head', 'Committed copy', headSource],
    ['staged', 'Indexed copy', stagedSource],
  ] as const) {
    if (version !== 'working') {
      await runCLI(cli, [
        'file',
        'set',
        report,
        '--view-mode',
        version,
      ])
    }
    await expect(mode('Preview')).toHaveAttribute('aria-checked', 'true')
    await expect(preview.getByRole('heading', { name: label, exact: true })).toBeVisible()
    const downloadedPath = await downloadFile(page)
    expect(await readFile(downloadedPath, 'utf8')).toBe(bytes)
    if (version === 'staged')
      stagedDownload = downloadedPath
  }
  if (stagedDownload === undefined)
    throw new Error('The browser did not download the staged version.')

  const movedStage = stagedSource.replace('Indexed copy', 'Updated copy')
  await writeFile(join(directory, 'versions.html'), movedStage)
  git(directory, ['add', '--', 'versions.html'])
  await expect(preview.getByRole('heading', { name: 'Updated copy' })).toBeVisible()
  expect(await readFile(await downloadFile(page), 'utf8')).toBe(movedStage)
  expect(await readFile(stagedDownload, 'utf8')).toBe(stagedSource)

  await runCLI(cli, [
    'file',
    'set',
    report,
    '--view-mode',
    'working',
  ])
  await expect(mode('Preview')).toHaveAttribute('aria-checked', 'true')
  expect(await readFile(await downloadFile(page), 'utf8')).toBe(movedStage)

  await open('large.html', 'head')
  await expect(mode('Preview')).toHaveAttribute('aria-checked', 'true')
  await expect(preview.getByRole('heading', { name: 'Large committed copy', exact: true })).toBeVisible()
  expect(await readFile(await downloadFile(page), 'utf8')).toBe(largerSource)

  commitFile(directory, 'oversize.html', '<p>Large report</p>'.padEnd(MAX_ARTIFACT_SOURCE_BYTES + 1, ' '), 'Add oversize report')
  await open('oversize.html', 'head')
  await expect(file.getByRole('status')).toHaveText('HTML preview requires a complete file of 10.0 MiB or less.')
  await expect(mode('Preview')).toBeDisabled()
  const unexpectedDownloads: string[] = []
  page.on('download', download => unexpectedDownloads.push(download.suggestedFilename()))
  await visibleOnly(page.getByTestId('file-actions-trigger')).click()
  await visibleOnly(page.getByTestId('file-actions-download-button')).click()
  await expectToastRecorded(page, /selected git file exceeds the 10\.0 MiB size limit/iu)
  expect(unexpectedDownloads).toEqual([])
})

test('enforces packaged preview limits while processing report controls', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  const pageErrors: string[] = []
  page.on('pageerror', error => pageErrors.push(error.message))
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the three report samples.',
    answer: '[Report operations](./limits.html), [Full page](./nodes.html), and [Full page plus one](./extra-node.html).',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'Report operations' }).first()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const preview = file.getByRole('region', { name: 'HTML preview' })
  const open = async (link: string) => {
    await agentTabs(page).first().click()
    await bubble.getByRole('button', { name: link, exact: true }).click()
    await expect(file.getByRole('radio', { name: 'Preview', exact: true })).toHaveAttribute('aria-checked', 'true')
  }

  await open('Report operations')
  for (const [label, , accepted, , refusal] of runtimeCases) {
    await file.getByRole('button', { name: 'Run Preview' }).click()
    await expect(file.getByText('Preview running.')).toBeVisible()
    await preview.getByRole('button', { name: `Review ${label}`, exact: true }).click()
    const result = label === 'Updates' || label === 'Jobs'
      ? String(accepted)
      : `${label}: ${accepted}`
    await expect(preview.getByText(result, { exact: true })).toBeVisible()
    await preview.getByRole('button', { name: `Review extra ${label}`, exact: true }).click()
    await expect(file.getByRole('status').filter({ hasText: refusal })).toBeVisible()
    await expect(preview.getByText('Static report', { exact: true })).toBeVisible()
    await file.getByRole('button', { name: 'Reset Preview' }).click()
  }

  await open('Full page')
  await expect(preview.locator('br')).toHaveCount(HTML_PREVIEW_LIMITS.staticNodes)
  await expect(file.getByRole('status')).toHaveCount(0)
  await open('Full page plus one')
  await expect(preview.locator('br')).toHaveCount(HTML_PREVIEW_LIMITS.staticNodes)
  await expect(file.getByRole('status')).toContainText('preview structure limit')
  expect(pageErrors).toEqual([])
})

for (const timing of ['before', 'after']) {
  test(`refuses a moved Git ref ${timing} the first downloaded page at the negotiated minimum`, async ({ page, leapmuxServer, agentWorkingDir }) => {
    if (agentWorkingDir === undefined)
      throw new Error('The transfer test requires a private repository.')
    const path = join(agentWorkingDir, 'large.html')
    const original = largerSource.replace('Large committed copy', 'Large staged copy')
    await writeFile(path, original)
    git(agentWorkingDir, ['add', '--', 'large.html'])
    // The Working read stays small while the selected index blob needs several pages.
    await writeFile(path, '<h1>Working draft</h1>')

    let watchFirstPage = false
    let selectedChannelId: string | undefined
    let observedPage: { bytes: number } | undefined
    let holdFirstRequest = false
    const held: Array<() => void> = []
    await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (browser) => {
      const worker = browser.connectToServer()
      worker.onMessage((message) => {
        const outer = watchFirstPage
          ? channelMessage(message)
          : undefined
        if (outer && outer.channelId === selectedChannelId && outer.ciphertext.length > MAX_CHUNK_SIZE / 2) {
          observedPage = { bytes: outer.ciphertext.length }
          watchFirstPage = false
        }
        browser.send(message)
      })
      browser.onMessage((message) => {
        const outer = channelMessage(message)
        // Keep the channel in order while the index changes. The browser asks for the
        // next page only after it accepted the first one.
        if (outer && outer.channelId === selectedChannelId && (holdFirstRequest || held.length || observedPage)) {
          held.push(() => worker.send(message))
          return
        }
        worker.send(message)
      })
    })
    await withNativeWorker(leapmuxServer, {
      dataDirPrefix: 'html-low-budget',
      workerName: 'HTML paging Worker',
      env: {
        LEAPMUX_WORKER_MAX_MESSAGE_SIZE: String(MAX_CHUNK_SIZE),
      },
    }, async ({ workerId, server }) => {
      await withTestWorkspace(server, 'HTML transfer', async ({ workspaceId }) => {
        const cli = await mintCLITokenForAdmin(leapmuxServer)
        const { id } = await runCLI(cli, [
          'file',
          'open',
          path,
          '--worker',
          workerId,
          '--workspace',
          workspaceId,
          '--dir',
          agentWorkingDir,
          '--view-mode',
          'staged',
        ]) as { id: string }
        const channelOpening = page.waitForResponse(response =>
          response.ok() && new URL(response.url()).pathname === procedureOf(ChannelService.method.openChannel)
          && requestMessage(OpenChannelRequestSchema, response.request()).workerId === workerId)
        await loginViaToken(page, server.adminToken)
        await openWorkspace(page, workspaceId)
        const tab = tabById(page, id)
        await tab.click()
        const openResponse = await responseMessage(OpenChannelResponseSchema, await channelOpening)
        expect(openResponse.maxMessageSize).toBe(BigInt(MAX_CHUNK_SIZE))
        selectedChannelId = openResponse.channelId
        const file = visibleOnly(page.getByTestId('file-viewer-content'))
        await expect(file.getByRole('radio', { name: 'Preview', exact: true })).toBeEnabled()
        const originalDownload = await downloadFile(page)
        expect(await readFile(originalDownload, 'utf8')).toBe(original)

        const unexpectedDownloads: string[] = []
        const recordDownload = (download: Download) => unexpectedDownloads.push(download.suggestedFilename())
        page.on('download', recordDownload)
        try {
          await visibleOnly(page.getByTestId('file-actions-trigger')).click()
          holdFirstRequest = timing === 'before'
          watchFirstPage = timing === 'after'
          await visibleOnly(page.getByTestId('file-actions-download-button')).click()
          await expect.poll(() => held.length).toBeGreaterThan(0)
          if (timing === 'after')
            expect(observedPage!.bytes).toBeLessThanOrEqual(CORRELATION_ID_BYTES + MAX_CHUNK_SIZE + 16)
          const changed = largerSource.replace('Large committed copy', 'Updated staged copy')
          await writeFile(path, changed)
          git(agentWorkingDir, ['add', '--', 'large.html'])
          await writeFile(path, '<h1>Working draft</h1>')
          holdFirstRequest = false
          observedPage = undefined
          for (const send of held.splice(0))
            send()
          await expectToastRecorded(page, /selected git file changed/iu)
          expect(unexpectedDownloads).toEqual([])
          expect(await readFile(originalDownload, 'utf8')).toBe(original)
          await expect(file.getByRole('heading', { name: 'Updated staged copy', exact: true })).toBeVisible()
          await runCLI(cli, [
            'file',
            'set',
            id,
            '--view-mode',
            'working',
          ])
          await expect(file).toContainText('Working draft')
          await runCLI(cli, [
            'file',
            'set',
            id,
            '--view-mode',
            'staged',
          ])
          await expect(file).not.toContainText('Working draft')
          await expect(file.getByRole('radio', { name: 'Preview', exact: true })).toHaveAttribute('aria-checked', 'true')
          await expect(file.getByRole('region', { name: 'HTML preview' }).getByRole('heading', { name: 'Updated staged copy', exact: true })).toBeVisible()
          expect(await readFile(await downloadFile(page), 'utf8')).toBe(changed)
        }
        finally {
          page.off('download', recordDownload)
        }
      })
    })
  })
}

test('interrupts the shipped Worker when a timer calculation exceeds the time limit', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show the calculation report.',
    answer: 'Open the [calculation report](./scheduled.html).',
  })
  const waitingWorker = page.waitForEvent('worker', worker => packedWorkerURL(worker.url()))
  await assistantBubbles(page).filter({ hasText: 'calculation report' }).getByRole('button', { name: 'calculation report' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  const worker = await waitingWorker
  const preview = file.getByRole('region', { name: 'HTML preview' })
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(file.getByText('Preview running.')).toBeVisible()
  await preview.getByRole('button', { name: 'Calculate a sample', exact: true }).click()
  await expect(preview.getByText(/^Sample complete: \d+$/u)).toBeVisible()
  await worker.evaluate((elapsed) => {
    const realNow = performance.now.bind(performance)
    const postMessage = MessagePort.prototype.postMessage
    let scheduled = false
    let startTimerSlice = false
    let sliceStart: number | undefined
    MessagePort.prototype.postMessage = function (this: MessagePort, message: unknown, options?: Transferable[] | StructuredSerializeOptions) {
      const frame = message as { type?: string } | undefined
      if (frame?.type === 'timerScheduled')
        scheduled = true
      if (scheduled && frame?.type === 'done')
        startTimerSlice = true
      Reflect.apply(postMessage, this, options === undefined
        ? [message]
        : [message, options])
    }
    // Expire the next timer's slice without making the calculation depend on CPU speed.
    Object.defineProperty(performance, 'now', {
      value: () => {
        if (!startTimerSlice)
          return realNow()
        if (sliceStart !== undefined)
          return sliceStart + elapsed
        sliceStart = realNow()
        return sliceStart
      },
    })
  }, HTML_PREVIEW_LIMITS.sliceMs + 1)
  const closed = worker.waitForEvent('close')
  await preview.getByRole('button', { name: 'Calculate the extended sample', exact: true }).click()
  await expect(file.getByRole('status')).toHaveText('The script exceeded its execution time limit.')
  await closed
  await expect(preview.getByText('Static report', { exact: true })).toBeVisible()
  await file.getByRole('radio', { name: 'Source', exact: true }).click()
  await expect(file.getByRole('radio', { name: 'Source', exact: true })).toHaveAttribute('aria-checked', 'true')
})

test('paces consecutive timer batches from the shipped preview Worker', async ({ page, authenticatedWorkspace, modelScript }) => {
  void authenticatedWorkspace
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Show progress across the report samples.',
    answer: 'Open the [progress report](./scheduled.html).',
  })
  await assistantBubbles(page).filter({ hasText: 'progress report' }).getByRole('button', { name: 'progress report' }).click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  await file.getByRole('button', { name: 'Run Preview' }).click()
  await expect(file.getByText('Preview running.')).toBeVisible()
  const preview = file.getByRole('region', { name: 'HTML preview' })
  const batches = await preview.evaluate(async (region, total) => {
    const result = region.shadowRoot!.getElementById('result')!
    const action = region.shadowRoot!.getElementById('updates')!
    const delivered: { text: string, at: number }[] = []
    return new Promise<typeof delivered>((resolve) => {
      const observer = new MutationObserver(() => {
        const text = result.textContent ?? ''
        delivered.push({
          text,
          at: performance.now(),
        })
        if (text === `Sample ${total}`) {
          observer.disconnect()
          resolve(delivered)
        }
      })
      observer.observe(result, { subtree: true, childList: true, characterData: true })
      action.click()
    })
  }, HTML_PREVIEW_LIMITS.timers)
  expect(batches.map(batch => batch.text)).toEqual(Array.from({ length: HTML_PREVIEW_LIMITS.timers }, (_, index) => `Sample ${index + 1}`))
  expect(batches.at(-1)!.at - batches[0]!.at).toBeGreaterThanOrEqual(1000)
})

async function selectReportMode(file: Locator, name: 'Source' | 'Preview') {
  // PillGroup focuses the button before changing mode. Prevent that focus
  // from scrolling the report to the toolbar before the viewer saves it.
  await file.getByRole('radio', { name, exact: true }).evaluate((button) => {
    if (!(button instanceof HTMLButtonElement))
      throw new TypeError('The mode control must be a button.')
    button.focus({ preventScroll: true })
    button.click()
  })
}

function tallReport(label: string, image = '') {
  return `<h1 id="label">Static ${label}</h1>\n<pre>${'W'.repeat(300)}</pre>\n${
    image || '<p>Long report</p>\n'.repeat(160)
  }<script>document.getElementById("label").textContent = "Running ${label}"</script>`
}

async function reportPosition(file: Locator, set?: { top: number, left: number }) {
  return file.evaluate((el, desired) => {
    const region = el.querySelector('[role="region"]')!
    if (desired) {
      el.scrollTop = desired.top
      region.scrollLeft = desired.left
    }
    return {
      top: el.scrollTop,
      left: region.scrollLeft,
      maxTop: el.scrollHeight - el.clientHeight,
      maxLeft: region.scrollWidth - region.clientWidth,
    }
  }, set)
}

async function expectReportPosition(file: Locator, expected: { top: number, left: number }) {
  await settleFrames(file.page())
  const actual = await reportPosition(file)
  await test.info().attach('Report position', {
    body: JSON.stringify({ expected, actual }),
    contentType: 'application/json',
  })
  expect(actual.maxTop).toBeGreaterThanOrEqual(expected.top)
  expect(actual.maxLeft).toBeGreaterThanOrEqual(expected.left)
  expect(Math.abs(actual.top - expected.top)).toBeLessThanOrEqual(1)
  expect(Math.abs(actual.left - expected.left)).toBeLessThanOrEqual(1)
}

for (const view of ['working', 'staged'] as const) {
  test(`preserves viewer position in a running ${view} HTML file`, async ({ page, leapmuxServer, authenticatedWorkspace }) => {
    const directory = reportDirectory(authenticatedWorkspace)
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const name = view === 'working'
      ? 'reports/example.htm'
      : 'reports/example.html'
    const path = join(directory, name)
    const replace = async (label: string) => {
      await writeFile(path, tallReport(label))
      await utimes(path, 1700000000, 1700000000)
      if (view === 'staged') {
        // With identical sizes and mtimes Git can reuse the index stat
        // entry for writes in the same second. Stage the exact blob.
        const oid = git(directory, ['hash-object', '-w', '--', name]).trim()
        git(directory, [
          'update-index',
          '--add',
          '--cacheinfo',
          `100644,${oid},${name}`,
        ])
        expect(git(directory, ['show', `:${name}`])).toBe(tallReport(label))
      }
    }
    await mkdir(join(directory, 'reports'))
    await replace('one')
    await htmlFileOpener(page, cli, authenticatedWorkspace, leapmuxServer.workerId)(name, view)
    const file = visibleOnly(page.getByTestId('file-viewer-content'))
    const run = file.getByRole('button', { name: 'Run Preview' })
    await run.click()
    await expect(file.getByText('Running one')).toBeVisible()
    const closed = page.workers().find(w => packedWorkerURL(w.url()))!.waitForEvent('close')
    const position = { top: 1350, left: 135 }
    await reportPosition(file, position)
    await expectReportPosition(file, position)
    await replace('two')
    await Promise.all([
      closed,
      expect(file.getByText('Static two')).toBeVisible(),
    ])
    await expect(run).toBeEnabled()
    await expectReportPosition(file, position)
    await selectReportMode(file, 'Source')
    await expect(file.locator('[data-line-num="105"]').first()).toBeVisible()
    await settleFrames(page)
    await file.evaluate((el) => {
      el.scrollTop = 780
    })
    await expect.poll(() => file.evaluate(el => el.scrollTop)).toBe(780)
    await replace('six')
    await expect(file.getByText('Static six', { exact: false }).first()).toBeVisible()
    await expect(file.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true')
    await settleFrames(page)
    expect(await file.evaluate(el => el.scrollTop)).toBe(780)
    await selectReportMode(file, 'Preview')
    await expect(file.getByRole('region', { name: 'HTML preview' }).getByText('Static six')).toBeVisible()
    await expect(run).toBeEnabled()
    await expectReportPosition(file, position)
    if (view === 'working') {
      await run.click()
      await expect(file.getByText('Running six')).toBeVisible()
      const parent = join(directory, 'reports')
      await rm(parent, { recursive: true })
      await writeFile(parent, 'obstruction')
      await expect(file).toContainText(/file not found/iu)
      await expect.poll(() => page.workers().filter(w => packedWorkerURL(w.url())).length).toBe(0)
      await rm(parent)
      await mkdir(parent)
      await replace('new')
      await expect(file.getByText('Static new')).toBeVisible()
    }
    const panes = new Set(await browserPaneIds(page))
    await file.getByRole('button', { name: 'Open in Offline Browser Tab' }).click()
    const id = await waitForNewBrowserPaneId(page, panes, 'Latest report')
    await waitForBrowserFrame(page, id, 0)
    await expect.poll(() => browserEval(cli, id, 'document.querySelector("h1")?.textContent')).toBe(view === 'working'
      ? 'Running new'
      : 'Running six')
  })
}

test('preserves viewer position while a retired report waits for replacement images', async ({ page, leapmuxServer, agentWorkingDir }) => {
  const path = join(agentWorkingDir!, 'held.html')
  const image = `<img src="data:image/png;base64,${solidPngBytes(160, 1500).toString('base64')}"><br>`
  const report = (label: string) => `${tallReport(label, image.repeat(2))}<!--${' '.repeat(600 * 1024)}-->`
  await writeFile(path, report('one'))
  let hold = false
  let channel = ''
  const buffered: Array<() => void> = []
  await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (browser) => {
    const worker = browser.connectToServer()
    worker.onMessage((message) => {
      const outer = hold
        ? channelMessage(message)
        : undefined
      if (outer && outer.channelId === channel && (buffered.length || outer.ciphertext.length > MAX_CHUNK_SIZE / 2))
        buffered.push(() => browser.send(message))
      else
        browser.send(message)
    })
  })
  await withNativeWorker(leapmuxServer, {
    dataDirPrefix: 'html-retired',
    workerName: 'Report Worker',
    env: {
      LEAPMUX_WORKER_MAX_MESSAGE_SIZE: String(MAX_CHUNK_SIZE),
    },
  }, async ({ workerId, server }) => {
    await withTestWorkspace(server, 'Held report', async ({ workspaceId }) => {
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      const { id } = await runCLI(cli, [
        'file',
        'open',
        path,
        '--worker',
        workerId,
        '--workspace',
        workspaceId,
        '--dir',
        agentWorkingDir!,
        '--view-mode',
        'working',
      ]) as { id: string }
      const opening = page.waitForResponse(response => response.ok()
        && new URL(response.url()).pathname === procedureOf(ChannelService.method.openChannel)
        && requestMessage(OpenChannelRequestSchema, response.request()).workerId === workerId)
      await loginViaToken(page, server.adminToken)
      await openWorkspace(page, workspaceId)
      await tabById(page, id).click()
      channel = (await responseMessage(OpenChannelResponseSchema, await opening)).channelId
      const file = visibleOnly(page.getByTestId('file-viewer-content'))
      const run = file.getByRole('button', { name: 'Run Preview' })
      const ready = async () => {
        const images = file.getByRole('region', { name: 'HTML preview' }).locator('img')
        await expect.poll(() => images.evaluateAll(nodes => nodes.map(el => (el as HTMLImageElement).naturalHeight))).toEqual([1500, 1500])
        await settleFrames(page)
      }
      await run.click()
      await expect(file.getByText('Running one')).toBeVisible()
      await ready()
      const position = { top: 1750, left: 100 }
      await reportPosition(file, position)
      await expectReportPosition(file, position)
      const closed = page.workers().find(w => packedWorkerURL(w.url()))!.waitForEvent('close')
      hold = true
      try {
        await writeFile(path, report('two'))
        await expect.poll(() => buffered.length).toBeGreaterThan(0)
        await closed
        await selectReportMode(file, 'Source')
        await selectReportMode(file, 'Preview')
        await expect(file.getByText('Static one')).toBeVisible()
        await expect(run).toHaveCount(0)
        await ready()
        expect(page.workers().filter(w => packedWorkerURL(w.url()))).toHaveLength(0)
        await expectReportPosition(file, position)
      }
      finally {
        hold = false
        for (const release of buffered)
          release()
      }
      await expect(file.getByText('Static two')).toBeVisible()
      await ready()
      await expectReportPosition(file, position)
    })
  })
})
