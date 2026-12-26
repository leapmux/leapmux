import type { FilePreviewState, HtmlPreviewAnchorHandle } from './ArtifactHtmlPreview'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { batch, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { UntrustedLinkConfirmProvider } from '~/components/common/untrustedLinkConfirm'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { parseArtifactHtml, toPreviewTreePayload } from '~/lib/artifactHtmlParser'
import { HTML_PREVIEW_LIMITS, isControlProjectionTag } from '~/lib/artifactHtmlProtocol'
import { LOCAL_LINK_ATTRIBUTE } from '~/lib/localLinks'
import { isTypingContext } from '~/lib/textInputBehavior'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import { animatedPng } from '~/test-support/imageBytes'
import { ArtifactHtmlPreview } from './ArtifactHtmlPreview'
import { ArtifactHtmlPreviewSurface } from './ArtifactHtmlPreviewSurface'

const openExternalUrl = vi.hoisted(() => vi.fn(async (_url: string) => {}))
const isTauriAppMock = vi.hoisted(() => vi.fn(() => false))

vi.mock('~/api/platformBridge', () => ({
  isTauriApp: isTauriAppMock,
  openExternalUrl,
}))

interface PreviewFrame {
  type: string
  previewId: string
  runGeneration: number
  requestId: number
  markup?: string
}

class PreviewWorker {
  static instances: PreviewWorker[] = []
  static holdPreparation = false
  static holdInit = false
  port: MessagePort | undefined
  finishInit?: () => void
  finishPreparation?: () => void
  requests: PreviewFrame[] = []
  inputRequests: PreviewFrame[] = []
  terminate = vi.fn(() => this.port?.close())

  constructor() {
    PreviewWorker.instances.push(this)
  }

  postMessage(connection: Omit<PreviewFrame, 'requestId'>, [port]: [MessagePort]) {
    this.port = port
    port.onmessage = ({ data }: MessageEvent<PreviewFrame>) => {
      this.requests.push(data)
      if (data.type === 'init') {
        const sendInit = () => {
          const tree = parseArtifactHtml(data.markup!)
          port.postMessage({
            ...data,
            ...toPreviewTreePayload(tree),
            type: 'tree',
          })
          port.postMessage({ ...data, type: 'done' })
        }
        this.finishInit = sendInit
        if (!PreviewWorker.holdInit)
          sendInit()
      }
      else if (data.type === 'prepare') {
        this.finishPreparation = () => port.postMessage({ ...data, type: 'prepared' })
        if (!PreviewWorker.holdPreparation)
          this.finishPreparation()
      }
      else if (data.type === 'start') {
        port.postMessage({ ...data, type: 'done' })
      }
      else if (data.type === 'input') {
        this.inputRequests.push(data)
      }
    }
    port.postMessage({ ...connection, requestId: 0, type: 'ready' })
  }
}

function previewRoot(): ShadowRoot {
  return screen.getByRole('region', { name: 'HTML preview' }).shadowRoot!
}

describe('ArtifactHtmlPreview', () => {
  afterEach(() => {
    PreviewWorker.instances = []
    PreviewWorker.holdPreparation = false
    PreviewWorker.holdInit = false
    openExternalUrl.mockClear()
    isTauriAppMock.mockReturnValue(false)
    vi.unstubAllGlobals()
  })

  it('runs active previews on Tauri Desktop without showing a static-only banner', async () => {
    isTauriAppMock.mockReturnValue(true)
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<p id="out">Idle</p><script>console.log("Desktop ready")</script>')} visible />)
    const run = await screen.findByRole('button', { name: 'Run Preview' })
    expect(screen.queryByText(/static preview/iu)).toBeNull()
    fireEvent.click(run)
    await screen.findByText('Preview running.')
    expect(screen.getByRole('button', { name: 'Stop Preview' })).toBeInTheDocument()
  })

  it.each(['running', 'starting', 'initializing'])('retires a %s file without restarting its scripts', async (phase) => {
    vi.stubGlobal('Worker', PreviewWorker)
    PreviewWorker.holdInit = phase === 'initializing'
    PreviewWorker.holdPreparation = phase === 'starting'
    const [retired, retire] = createSignal(false)
    const [visible, show] = createSignal(true)
    const state: FilePreviewState = {
      get retired() { return retired() },
    }
    const bytes = new TextEncoder().encode('<p>Original</p><input type="text"><script>console.log(1)</script>')
    render(() => <ArtifactHtmlPreview bytes={bytes} filePreview={state} visible={visible()} />)
    await waitFor(() => expect(PreviewWorker.instances[0]?.finishInit).toBeDefined())
    const worker = PreviewWorker.instances[0]!
    if (phase !== 'initializing') {
      fireEvent.click(await screen.findByRole('button', { name: 'Run Preview' }))
      if (phase === 'running') {
        await screen.findByText('Preview running.')
        fireEvent.input(previewRoot().querySelector('input')!, {
          target: { value: 'x' },
        })
        await waitFor(() => expect(worker.inputRequests).toHaveLength(1))
        worker.port!.postMessage({
          ...worker.inputRequests[0],
          type: 'patch',
          ops: [
            { nodeId: 'n0', text: 'Patched' },
          ],
        })
        worker.port!.postMessage({ ...worker.inputRequests[0], type: 'done' })
        await waitFor(() => expect(previewRoot().textContent).toContain('Patched'))
      }
    }
    retire(true)
    expect(worker.terminate).toHaveBeenCalledOnce()
    worker.finishInit?.()
    worker.finishPreparation?.()
    show(false)
    show(true)
    expect(PreviewWorker.instances).toHaveLength(1)
    expect(screen.queryByRole('button', { name: /preview/iu })).toBeNull()
    expect(previewRoot().textContent).not.toContain('Patched')
    if (phase !== 'initializing')
      expect(previewRoot().textContent).toContain('Original')
    else
      expect(previewRoot().querySelector('p')).toBeNull()
  })

  it('recovers a scriptable file in static Preview and waits for an explicit Run', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const html = (label: string) => new TextEncoder().encode(`<p>${label}</p><script>console.log('preview')</script>`)
    const [bytes, setBytes] = createSignal(html('Old'))
    const [retired, retire] = createSignal(false)
    const [filePreview, setFilePreview] = createSignal<FilePreviewState>({
      get retired() { return retired() },
    })
    render(() => <ArtifactHtmlPreview bytes={bytes()} filePreview={filePreview()} visible />)
    fireEvent.click(await screen.findByRole('button', { name: 'Run Preview' }))
    await screen.findByText('Preview running.')
    retire(true)
    expect(PreviewWorker.instances[0]!.terminate).toHaveBeenCalledOnce()

    batch(() => {
      setBytes(html('Recovered'))
      setFilePreview({ retired: false })
    })
    const run = await screen.findByRole('button', { name: 'Run Preview' })
    const recovery = PreviewWorker.instances[1]!
    expect(previewRoot().querySelector('p')).toHaveTextContent('Recovered')
    expect(recovery.requests.map(request => request.type)).toEqual(['init'])
    expect(screen.queryByText('Preview running.')).toBeNull()
    fireEvent.click(run)
    await screen.findByText('Preview running.')
    expect(recovery.requests.map(request => request.type)).toEqual(['init', 'prepare', 'start'])
  })

  it('waits for static geometry across pending, failed and retired images', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:local')
    const complete = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(false)
    const mounted = vi.fn()
    const [retired, retire] = createSignal(false)
    const filePreview = {
      get retired() { return retired() },
    }
    const src = btoa(String.fromCharCode(...animatedPng(2)))
    const bytes = new TextEncoder().encode(`<img src="data:image/png;base64,${src}">`.repeat(2))
    const view = render(() => <ArtifactHtmlPreview bytes={bytes} visible filePreview={filePreview} onStaticMount={mounted} />)
    await waitFor(() => expect(previewRoot().querySelectorAll('img')).toHaveLength(2))
    const images = previewRoot().querySelectorAll('img')
    fireEvent.load(images[0]!)
    expect(mounted).not.toHaveBeenCalled()
    retire(true)
    expect(mounted).toHaveBeenLastCalledWith(undefined)
    mounted.mockClear()
    fireEvent.load(images[0]!)
    fireEvent.error(images[1]!)
    expect(mounted).not.toHaveBeenCalled()
    const retiredImages = previewRoot().querySelectorAll('img')
    fireEvent.load(retiredImages[1]!)
    expect(mounted).not.toHaveBeenCalled()
    fireEvent.error(retiredImages[0]!)
    expect(mounted).toHaveBeenCalledExactlyOnceWith(previewRoot().host)
    view.unmount()
    mounted.mockClear()
    fireEvent.load(retiredImages[0]!)
    fireEvent.error(retiredImages[1]!)
    expect(mounted).not.toHaveBeenCalled()
    complete.mockRestore()
  })

  it.each(['file', 'saved'] as const)('accepts cached embedded images in a %s preview', async (kind) => {
    vi.stubGlobal('Worker', PreviewWorker)
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:local')
    const complete = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(true)
    const mounted = vi.fn()
    const scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
    const src = btoa(String.fromCharCode(...animatedPng(2)))
    const bytes = new TextEncoder().encode(`<img src="data:image/png;base64,${src}">`)
    render(() => (
      <ArtifactHtmlPreview
        bytes={bytes}
        visible
        readiness={scope}
        filePreview={kind === 'file'
          ? { retired: false }
          : undefined}
        onStaticMount={mounted}
      />
    ))
    await waitFor(() => expect(previewRoot().querySelector('img')).not.toBeNull())
    expect(scope.measurable()).toBe(true)
    expect(mounted).toHaveBeenCalledExactlyOnceWith(previewRoot().host)
    expect(complete).toHaveBeenCalled()
    complete.mockRestore()
  })

  it('notifies the viewer before scrolling to a projected fragment on Enter', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const onFragmentNavigation = vi.fn()
    const bytes = new TextEncoder().encode('<a href="#missing">Missing</a><a href="#target">Target</a><h2 id="target">Destination</h2>')
    render(() => <ArtifactHtmlPreview bytes={bytes} visible onFragmentNavigation={onFragmentNavigation} />)
    await waitFor(() => expect(previewRoot().querySelectorAll('a')).toHaveLength(2))
    const [missing, link] = previewRoot().querySelectorAll('a')
    const target = previewRoot().querySelector('h2')!
    const scrollToFragment = vi.spyOn(target, 'scrollIntoView').mockImplementation(() => {
      expect(onFragmentNavigation).toHaveBeenCalledOnce()
    })

    fireEvent.keyDown(missing!, { key: 'Enter' })
    expect(onFragmentNavigation).not.toHaveBeenCalled()
    fireEvent.keyDown(link!, { key: 'Enter' })
    expect(scrollToFragment).toHaveBeenCalledOnce()
  })

  it('keeps saved HTML unmeasurable until images settle while anchor navigation is ready', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:local')
    const complete = vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(false)
    const onAnchorHandle = vi.fn<(handle: HtmlPreviewAnchorHandle) => void>()
    const mounted = vi.fn()
    const scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
    const src = btoa(String.fromCharCode(...animatedPng(2)))
    const bytes = new TextEncoder().encode(`<h2 id="section">Section</h2><img src="data:image/png;base64,${src}">`)
    render(() => (
      <ArtifactHtmlPreview bytes={bytes} visible readiness={scope} onAnchorHandle={onAnchorHandle} onStaticMount={mounted} />
    ))
    await waitFor(() => expect(onAnchorHandle.mock.lastCall?.[0].status).toBe('ready'))
    const image = previewRoot().querySelector('img')!
    expect(mounted).not.toHaveBeenCalled()
    fireEvent.error(image)
    expect(mounted).toHaveBeenCalledExactlyOnceWith(previewRoot().host)
    expect(scope.measurable()).toBe(true)
    complete.mockRestore()
  })

  it('reports static geometry on a fresh and a retired projection', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const mounted = vi.fn()
    const [retired, retire] = createSignal(false)
    const filePreview = {
      get retired() { return retired() },
    }
    const bytes = new TextEncoder().encode('<p>Report</p>')
    const view = render(() => <ArtifactHtmlPreview bytes={bytes} visible filePreview={filePreview} onStaticMount={mounted} />)
    await waitFor(() => expect(previewRoot().textContent).toContain('Report'))
    expect(mounted).toHaveBeenCalledWith(previewRoot().host)
    retire(true)
    expect(mounted.mock.calls.filter(([el]) => el)).toHaveLength(2)
    view.unmount()
    expect(mounted).toHaveBeenLastCalledWith(undefined)
  })

  it('keeps projected controls inert while startup reads their initial state', async () => {
    PreviewWorker.holdPreparation = true
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<input value="Initial"><script>console.log("Report ready")</script>')} visible />)
    const run = await screen.findByRole('button', { name: 'Run Preview' })
    const input = previewRoot().querySelector('input')!
    expect(input.closest('[inert]')).toBeNull()

    fireEvent.click(run)
    await screen.findByText('Starting isolated preview…')
    await waitFor(() => expect(PreviewWorker.instances[0]?.finishPreparation).toBeDefined())
    expect(input.closest('[inert]')).not.toBeNull()
    PreviewWorker.instances[0]!.finishPreparation!()
    await screen.findByText('Preview running.')
    expect(input.closest('[inert]')).toBeNull()
  })

  it('plays standalone CSS transitions immediately without Run preview and pauses them under prefers-reduced-motion', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    let matchesReduced = false
    const listeners = new Set<() => void>()
    vi.stubGlobal('matchMedia', vi.fn(() => ({
      get matches() {
        return matchesReduced
      },
      addEventListener: (_type: string, fn: () => void) => listeners.add(fn),
      removeEventListener: (_type: string, fn: () => void) => listeners.delete(fn),
    })))
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<p style="transition-property: opacity; transition-duration: 1s">Ready</p>')} visible />)

    await waitFor(() => expect(previewRoot().textContent).toContain('Ready'))
    expect(screen.queryByRole('button', { name: 'Run Preview' })).toBeNull()
    expect(previewRoot().textContent).not.toContain('transition: none !important')
    expect(PreviewWorker.instances[0]?.requests.map(request => request.type)).toEqual(['init'])

    matchesReduced = true
    for (const listener of listeners)
      listener()
    expect(previewRoot().textContent).toContain('transition: none !important')

    matchesReduced = false
    for (const listener of listeners)
      listener()
    expect(previewRoot().textContent).not.toContain('transition: none !important')
  })

  it('contains focus and rejects protected style changes and stale generation frames', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const encoder = new TextEncoder()
    const [bytes, setBytes] = createSignal(encoder.encode('<p id="result" style="color: teal">Static first</p><input type="text"><script>console.log("First source")</script>'))
    const [visible, setVisible] = createSignal(true)
    const view = render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible={visible()} />)
    let run = await screen.findByRole('button', { name: 'Run Preview' })
    const input = previewRoot().querySelector('input')!
    input.focus()
    expect(previewRoot().activeElement).toBe(input)
    expect(isTypingContext()).toBe(true)
    fireEvent.input(input, {
      target: { value: 'Filter' },
    })
    expect(PreviewWorker.instances[0]?.requests.map(request => request.type)).toEqual(['init'])

    fireEvent.click(run)
    await screen.findByRole('button', { name: 'Stop Preview' })
    await screen.findByText('Preview running.')
    fireEvent.input(input, {
      target: { value: 'Filter again' },
    })
    const [first] = PreviewWorker.instances
    await waitFor(() => expect(first?.inputRequests).toHaveLength(1))
    first!.port!.postMessage({
      ...first!.inputRequests[0],
      type: 'patch',
      ops: [
        { nodeId: 'n0', attribute: 'style', value: 'color: maroon' },
      ],
    })
    await screen.findByText('The preview returned an invalid update.')
    expect(first?.terminate).toHaveBeenCalledOnce()
    expect(previewRoot().querySelector('p')?.style.color).toBe('teal')
    expect(previewRoot().querySelector('p')).toHaveTextContent('Static first')

    setBytes(encoder.encode('<p id="result">Static second</p><input type="text"><script>console.log("Second source")</script>'))
    run = await screen.findByRole('button', { name: 'Run Preview' })
    expect(previewRoot().querySelector('p')).toHaveTextContent('Static second')
    fireEvent.click(run)
    await screen.findByText('Preview running.')
    fireEvent.input(previewRoot().querySelector('input')!, {
      target: { value: 'New filter' },
    })
    const [, second] = PreviewWorker.instances
    await waitFor(() => expect(second?.inputRequests).toHaveLength(1))
    const active = second!.inputRequests[0]!
    second!.port!.postMessage({
      ...active,
      runGeneration: active.runGeneration - 1,
      type: 'patch',
      ops: [
        { nodeId: 'n0', text: 'stale result' },
      ],
    })
    second!.port!.postMessage({
      ...active,
      type: 'patch',
      ops: [
        { nodeId: 'n0', text: 'current result' },
      ],
    })
    second!.port!.postMessage({ ...active, type: 'done' })
    await waitFor(() => expect(previewRoot().querySelector('p')).toHaveTextContent('current result'))
    expect(previewRoot().textContent).not.toContain('stale result')

    setVisible(false)
    expect(second?.terminate).toHaveBeenCalledOnce()
    expect(previewRoot().childNodes).toHaveLength(0)
    setVisible(true)
    await screen.findByRole('button', { name: 'Run Preview' })
    const [, , third] = PreviewWorker.instances
    expect(previewRoot().querySelector('p')).toHaveTextContent('Static second')
    view.unmount()
    expect(third?.terminate).toHaveBeenCalledOnce()
  })

  it('keeps the static descendants when a text update targets their container', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<section id="report">Static <strong id="value">result</strong></section><input><script>console.log("Report")</script>')} visible />)
    fireEvent.click(await screen.findByRole('button', { name: 'Run Preview' }))
    await screen.findByText('Preview running.')
    fireEvent.input(previewRoot().querySelector('input')!, {
      target: { value: 'Sample' },
    })
    const [worker] = PreviewWorker.instances
    await waitFor(() => expect(worker?.inputRequests).toHaveLength(1))
    const request = worker!.inputRequests[0]!
    worker!.port!.postMessage({
      ...request,
      type: 'patch',
      ops: [
        { nodeId: 'n0', text: 'Changed report' },
      ],
    })
    worker!.port!.postMessage({ ...request, type: 'done' })
    await screen.findByText('The preview returned an invalid update.')
    expect(worker?.terminate).toHaveBeenCalledOnce()
    expect(previewRoot().querySelector('section > strong')).toHaveTextContent('result')
    expect(previewRoot().querySelector('section')).toHaveTextContent('Static result')
  })

  it('initializes control constraints before the values and sends the browser values to the guest', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const markup = `
      <input value="114" type="range" min="100" max="120" step="2">
      <input max="20" min="10" type="range">
      <input value="12" type="number" min="10" max="20">
      <input type="number"><input type="text" value="report"><input type="text">
      <input type="checkbox" checked>
      <script>console.log("Report controls")</script>
    `
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />)
    const run = await screen.findByRole('button', { name: 'Run Preview' })
    const values = [
      '114',
      '15',
      '12',
      '',
      'report',
      '',
      'on',
    ]
    const inputs = [
      ...previewRoot().querySelectorAll('input'),
    ]
    expect(inputs.map(input => input.value)).toEqual(values)
    expect(inputs.at(-1)?.checked).toBe(true)
    fireEvent.click(run)
    await screen.findByText('Preview running.')
    const inputNodes = parseArtifactHtml(markup).nodes.filter(node => node.tag === 'input')
    expect(PreviewWorker.instances[0]?.requests.find(frame => frame.type === 'prepare')).toMatchObject({
      controls: inputNodes.map((node, index) => ({
        nodeId: node.id,
        value: values[index],
        checked: index === values.length - 1,
      })),
    })
  })
  it('emits onAnchorHandle lifecycle states and scrolls matching Shadow DOM ids with clearance', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const scroller = document.createElement('div')
    scroller.style.overflowY = 'auto'
    Object.defineProperty(scroller, 'scrollHeight', { value: 1600, configurable: true })
    Object.defineProperty(scroller, 'clientHeight', { value: 300, configurable: true })
    scroller.getBoundingClientRect = () => new DOMRect(0, 0, 400, 300)
    document.body.appendChild(scroller)

    try {
      const encoder = new TextEncoder()
      const [bytes, setBytes] = createSignal(encoder.encode('<section id="summary">Summary body</section>'))
      const [visible, setVisible] = createSignal(true)
      const statuses: Array<HtmlPreviewAnchorHandle['status']> = []
      let latestHandle: HtmlPreviewAnchorHandle | undefined

      const view = render(() => (
        <ArtifactHtmlPreviewSurface
          bytes={bytes()}
          visible={visible()}
          onAnchorHandle={(handle) => {
            statuses.push(handle.status)
            latestHandle = handle
          }}
        />
      ), { container: scroller })

      await waitFor(() => {
        expect(latestHandle?.status).toBe('ready')
      })
      expect(statuses[0]).toBe('loading')

      const summary = previewRoot().querySelector<HTMLElement>('#summary')!
      summary.getBoundingClientRect = () => new DOMRect(0, 420, 300, 30)
      scroller.scrollTop = 0

      expect(latestHandle?.status).toBe('ready')
      if (latestHandle?.status === 'ready') {
        expect(latestHandle.scrollToId('summary', 48)).toBe(true)
        expect(scroller.scrollTop).toBe(372)
        expect(latestHandle.scrollToId('missing', 48)).toBe(false)
        // Already-decoded fragments starting with `#` or `%XX` must not be double-stripped or double-decoded.
        expect(latestHandle.scrollToId('#summary', 48)).toBe(false)
      }

      // Hiding resets the handle back to loading.
      setVisible(false)
      expect(latestHandle?.status).toBe('loading')

      // Re-showing with oversize bytes emits failed.
      setBytes(new Uint8Array(MAX_ARTIFACT_MARKUP_BYTES + 1))
      setVisible(true)
      await waitFor(() => {
        expect(latestHandle?.status).toBe('failed')
      })

      // Invalid UTF-8 also emits failed.
      setBytes(new Uint8Array([
        0xFF,
        0xFE,
      ]))
      await waitFor(() => {
        expect(latestHandle?.status).toBe('failed')
      })

      // Unmount resets to loading.
      view.unmount()
      expect(latestHandle?.status).toBe('loading')
    }
    finally {
      scroller.remove()
    }
  })

  it('hardens external links, routes local file links through MarkdownLocalLinkProvider, and scrolls fragment links', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const confirmLink = vi.fn(async () => true)
    const onActivateLocal = vi.fn()
    const markup = `
      <nav>
        <a id="ext" href="https://example.test/docs">Read docs</a>
        <a id="rel" href="./src/app.ts#L42">src/app.ts</a>
        <a id="abs" href="/repo/main.go">main.go</a>
        <a id="frag" href="#details">Details</a>
      </nav>
      <section id="details">Details body</section>
    `
    const linkPolicy = { confirm: true, trustedDomains: [] as string[] }
    render(() => (
      <UntrustedLinkConfirmProvider value={{ confirm: confirmLink, policy: () => linkPolicy }}>
        <MarkdownLocalLinkProvider value={{
          workerId: 'w-1',
          baseDir: '/repo',
          workingDir: '/repo',
          homeDir: '/home/dev',
          flavor: 'posix',
          onActivate: onActivateLocal,
        }}
        >
          <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />
        </MarkdownLocalLinkProvider>
      </UntrustedLinkConfirmProvider>
    ))
    await waitFor(() => expect(previewRoot().querySelector('#ext')).not.toBeNull())

    const ext = previewRoot().querySelector<HTMLAnchorElement>('#ext')!
    expect(ext.getAttribute('href')).toBe('https://example.test/docs')
    expect(ext.getAttribute('target')).toBe('_blank')
    expect(ext.getAttribute('rel')).toBe('noopener noreferrer nofollow')
    expect(ext.hasAttribute(UNTRUSTED_LINK_ATTRIBUTE)).toBe(true)

    fireEvent.click(ext)
    await waitFor(() => expect(confirmLink).toHaveBeenCalledOnce())
    expect(confirmLink).toHaveBeenCalledWith(expect.objectContaining({
      uri: 'https://example.test/docs',
      label: 'Read docs',
      labelMismatch: true,
    }))
    await waitFor(() => expect(openExternalUrl).toHaveBeenCalledWith('https://example.test/docs'))

    const rel = previewRoot().querySelector<HTMLAnchorElement>('#rel')!
    const abs = previewRoot().querySelector<HTMLAnchorElement>('#abs')!
    expect(rel.hasAttribute('href')).toBe(false)
    expect(rel.getAttribute(LOCAL_LINK_ATTRIBUTE)).toBe('./src/app.ts#L42')
    expect(rel.getAttribute('role')).toBe('link')
    expect(rel.getAttribute('tabindex')).toBe('0')
    expect(rel.getAttribute('title')).toBe('/repo/src/app.ts#L42')

    fireEvent.click(rel)
    fireEvent.keyDown(abs, { key: 'Enter' })
    expect(onActivateLocal).toHaveBeenNthCalledWith(1, './src/app.ts#L42')
    expect(onActivateLocal).toHaveBeenNthCalledWith(2, '/repo/main.go')

    const details = previewRoot().querySelector<HTMLElement>('#details')!
    const scrollSpy = vi.fn()
    details.scrollIntoView = scrollSpy
    const frag = previewRoot().querySelector<HTMLAnchorElement>('#frag')!
    expect(frag.hasAttribute('href')).toBe(false)
    fireEvent.click(frag)
    expect(scrollSpy).toHaveBeenCalledWith({ block: 'nearest' })
  })

  it('keeps local links inert outside a MarkdownLocalLinkProvider and fails closed on unconfirmed external links', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => (
      <ArtifactHtmlPreviewSurface
        bytes={new TextEncoder().encode('<a id="ext" href="https://evil.test/x">Click here</a><a id="loc" href="./README.md">README</a>')}
        visible
      />
    ))
    await waitFor(() => expect(previewRoot().querySelector('#loc')).not.toBeNull())
    const loc = previewRoot().querySelector<HTMLAnchorElement>('#loc')!
    expect(loc.hasAttribute('href')).toBe(false)
    expect(loc.hasAttribute('role')).toBe(false)
    expect(loc.hasAttribute('tabindex')).toBe(false)

    const ext = previewRoot().querySelector<HTMLAnchorElement>('#ext')!
    fireEvent.click(ext)
    await Promise.resolve()
    expect(openExternalUrl).not.toHaveBeenCalled()
  })

  it('handles middle-click confirmation, declined prompts, honest URLs, local link keyboard/title/reactive sync, and missing fragments', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const confirmLink = vi.fn(async () => false)
    const onActivateLocal = vi.fn()
    const [workerId, setWorkerId] = createSignal('')
    const markup = `
      <a id="honest" href="https://example.test/docs">https://example.test/docs</a>
      <a id="deceptive" href="https://evil.test/phish">https://good.test</a>
      <a id="custom-tip" href="./README.md" title="Project README">README</a>
      <a id="missing-frag" href="#does-not-exist">Missing</a>
    `
    let linkPolicy = { confirm: true, trustedDomains: [] as string[] }
    render(() => (
      <UntrustedLinkConfirmProvider value={{ confirm: confirmLink, policy: () => linkPolicy }}>
        <MarkdownLocalLinkProvider value={{
          get workerId() { return workerId() },
          baseDir: '/repo',
          workingDir: '/repo',
          homeDir: '/home/dev',
          flavor: 'posix',
          onActivate: onActivateLocal,
        }}
        >
          <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />
        </MarkdownLocalLinkProvider>
      </UntrustedLinkConfirmProvider>
    ))
    await waitFor(() => expect(previewRoot().querySelector('#honest')).not.toBeNull())

    // Honest link whose visible text matches the URL does not prompt.
    const honest = previewRoot().querySelector<HTMLAnchorElement>('#honest')!
    // Observe the result after the preview handles the click, then stop happy-dom from fetching the test URL.
    let preventedByPreview: boolean | undefined
    previewRoot().addEventListener('click', (event) => {
      preventedByPreview = event.defaultPrevented
      event.preventDefault()
    }, { once: true })
    honest.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }))
    expect(preventedByPreview).toBe(false)
    expect(confirmLink).not.toHaveBeenCalled()

    // Middle-click (auxclick button 1) on a deceptive link prompts; right-click (button 2) does not.
    const deceptive = previewRoot().querySelector<HTMLAnchorElement>('#deceptive')!
    fireEvent(deceptive, new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 2 }))
    expect(confirmLink).not.toHaveBeenCalled()
    fireEvent(deceptive, new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))
    await waitFor(() => expect(confirmLink).toHaveBeenCalledOnce())
    expect(openExternalUrl).not.toHaveBeenCalled()

    // Pre-prevented click (e.g. already handled by document-level capture listener) does not double-prompt.
    const prePrevented = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
    prePrevented.preventDefault()
    deceptive.dispatchEvent(prePrevented)
    await Promise.resolve()
    expect(confirmLink).toHaveBeenCalledOnce()

    // Trusted domain in policy leaves the click unintercepted with no prompt.
    linkPolicy = { confirm: true, trustedDomains: ['evil.test'] }
    let trustedPrevented: boolean | undefined
    previewRoot().addEventListener('click', (event) => {
      trustedPrevented = event.defaultPrevented
      event.preventDefault()
    }, { once: true })
    deceptive.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }))
    expect(trustedPrevented).toBe(false)
    expect(confirmLink).toHaveBeenCalledOnce()

    // Reactive local-link activation preserves authored title and updates role/tabindex without restarting worker.
    const customTip = previewRoot().querySelector<HTMLAnchorElement>('#custom-tip')!
    expect(customTip.hasAttribute('role')).toBe(false)
    expect(customTip.getAttribute('title')).toBe('Project README')
    setWorkerId('w-1')
    await waitFor(() => expect(customTip.getAttribute('role')).toBe('link'))
    expect(customTip.getAttribute('tabindex')).toBe('0')
    expect(customTip.getAttribute('title')).toBe('Project README')
    expect(PreviewWorker.instances).toHaveLength(1)

    // Space activates local link; Shift+Space and Ctrl+Enter do not.
    fireEvent.keyDown(customTip, { key: ' ', shiftKey: true })
    fireEvent.keyDown(customTip, { key: 'Enter', ctrlKey: true })
    expect(onActivateLocal).not.toHaveBeenCalled()
    fireEvent.keyDown(customTip, { key: ' ' })
    expect(onActivateLocal).toHaveBeenCalledExactlyOnceWith('./README.md')

    // Missing fragment target does not throw.
    const missingFrag = previewRoot().querySelector<HTMLAnchorElement>('#missing-frag')!
    expect(() => fireEvent.click(missingFrag)).not.toThrow()
    expect(() => fireEvent.keyDown(missingFrag, { key: 'Enter' })).not.toThrow()
  })

  it('synchronizes textarea and select values during preparation, input events, and patches', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const markup = `
      <select id="env">
        <optgroup label="Targets">
          <option value="staging">Staging</option>
          <option value="prod" selected>Production</option>
        </optgroup>
      </select>
      <textarea id="notes" rows="3">Initial note</textarea>
      <script>console.log("Form controls")</script>
    `
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />)
    const run = await screen.findByRole('button', { name: 'Run Preview' })
    const select = previewRoot().querySelector<HTMLSelectElement>('#env')!
    const textarea = previewRoot().querySelector<HTMLTextAreaElement>('#notes')!
    expect(select.value).toBe('prod')
    expect(textarea.value).toBe('Initial note')

    fireEvent.click(run)
    await screen.findByText('Preview running.')
    const controlNodes = parseArtifactHtml(markup).nodes.filter(node => isControlProjectionTag(node.tag))
    expect(PreviewWorker.instances[0]?.requests.find(frame => frame.type === 'prepare')).toMatchObject({
      controls: [
        { nodeId: controlNodes[0]!.id, value: 'prod', checked: false },
        { nodeId: controlNodes[1]!.id, value: 'Initial note', checked: false },
      ],
    })

    const [worker] = PreviewWorker.instances
    select.value = 'staging'
    fireEvent.change(select)
    await waitFor(() => expect(worker?.inputRequests).toHaveLength(1))
    expect(worker!.inputRequests[0]).toMatchObject({ nodeId: controlNodes[0]!.id, event: 'change', value: 'staging' })
    worker!.port!.postMessage({ ...worker!.inputRequests[0]!, type: 'done' })

    textarea.value = 'Updated\nnote'
    fireEvent.input(textarea)
    await waitFor(() => expect(worker?.inputRequests).toHaveLength(2))
    expect(worker!.inputRequests[1]).toMatchObject({ nodeId: controlNodes[1]!.id, event: 'input', value: 'Updated\nnote' })

    worker!.port!.postMessage({
      ...worker!.inputRequests[1]!,
      type: 'patch',
      ops: [
        { nodeId: controlNodes[0]!.id, attribute: 'value', value: 'prod' },
        { nodeId: controlNodes[1]!.id, attribute: 'value', value: 'Patched\nvalue' },
      ],
    })
    worker!.port!.postMessage({ ...worker!.inputRequests[1]!, type: 'done' })
    await waitFor(() => expect(select.value).toBe('prod'))
    expect(textarea.value).toBe('Patched\nvalue')
  })

  it('suppresses trailing link clicks when a composed ShadowRoot selection spans text inside the preview', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const onActivateLocal = vi.fn()
    render(() => (
      <MarkdownLocalLinkProvider
        value={{
          workerId: 'w1',
          baseDir: '/repo',
          workingDir: '/repo',
          homeDir: '/home/dev',
          flavor: 'posix',
          onActivate: onActivateLocal,
        }}
      >
        <ArtifactHtmlPreviewSurface
          bytes={new TextEncoder().encode('<p><a id="doc-link" href="./README.md">Read documentation</a></p>')}
          visible
        />
      </MarkdownLocalLinkProvider>
    ))

    await waitFor(() => expect(previewRoot().querySelector('#doc-link')).not.toBeNull())
    const link = previewRoot().querySelector<HTMLAnchorElement>('#doc-link')!
    const textNode = link.firstChild!

    const mockSelection = {
      isCollapsed: true,
      anchorNode: null,
      focusNode: null,
      getComposedRanges: vi.fn((_opts?: { shadowRoots?: ShadowRoot[] }) => [
        {
          collapsed: false,
          startContainer: textNode,
          startOffset: 0,
          endContainer: textNode,
          endOffset: 4,
        },
      ]),
    } as unknown as Selection
    const getSelectionSpy = vi.spyOn(globalThis, 'getSelection').mockReturnValue(mockSelection)
    try {
      fireEvent.click(link)
      expect(onActivateLocal).not.toHaveBeenCalled()
    }
    finally {
      getSelectionSpy.mockRestore()
    }

    // Without an active selection, clicking activates the local link normally.
    fireEvent.click(link)
    expect(onActivateLocal).toHaveBeenCalledExactlyOnceWith('./README.md')
  })

  it('projects body child combinators across the Shadow DOM surface wrapper', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const markup = `
      <style>
        html > body { color: rgb(10, 20, 30); }
        body > .card { border-radius: 6px; }
        html.dark .card { background: rgb(0, 0, 0); }
      </style>
      <div class="card">Projected card</div>
    `
    render(() => (
      <ArtifactHtmlPreviewSurface
        bytes={new TextEncoder().encode(markup)}
        visible
      />
    ))

    await waitFor(() => expect(previewRoot().querySelector('.card')).not.toBeNull())
    const stylesheet = previewRoot().querySelector('style')?.textContent ?? ''
    expect(stylesheet).toContain(':host{color:rgb(10, 20, 30)}')
    expect(stylesheet).toContain(':host > div > .card{border-radius:6px}')
    expect(stylesheet).not.toContain('html.dark')

    const surface = Array.from(previewRoot().children).find(el => el.tagName === 'DIV')
    expect(surface?.firstElementChild?.className).toBe('card')
  })

  it('forwards body class and data-* attributes onto the Shadow DOM surface container and updates them from patches', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const markup = `
      <!doctype html>
      <html lang="en">
      <head>
        <style>
          body.dark .card { color: rgb(240, 240, 240); }
          body[data-layout="compact"] > .card { padding: 4px; }
        </style>
      </head>
      <body class="show-guide" data-layout="compact">
        <div class="card">Body surface</div>
        <button id="toggle">Toggle</button>
        <script>void 0</script>
      </body>
      </html>
    `
    render(() => (
      <ArtifactHtmlPreviewSurface
        bytes={new TextEncoder().encode(markup)}
        visible
      />
    ))

    await waitFor(() => expect(previewRoot().querySelector('.card')).not.toBeNull())
    expect(screen.queryByTestId('artifact-html-diagnostic')).toBeNull()
    const surface = Array.from(previewRoot().children).find(el => el.tagName === 'DIV')
    expect(surface?.className).toBe('show-guide')
    expect(surface?.getAttribute('data-layout')).toBe('compact')
    const stylesheet = previewRoot().querySelector('style')?.textContent ?? ''
    expect(stylesheet).toContain(':host > div.dark .card{color:rgb(240, 240, 240)}')
    expect(stylesheet).toContain(':host > div[data-layout="compact"] > .card{padding:4px}')

    fireEvent.click(await screen.findByRole('button', { name: 'Run Preview' }))
    await screen.findByText('Preview running.')
    fireEvent.click(previewRoot().querySelector('button')!)

    const active = PreviewWorker.instances.at(-1)!
    await waitFor(() => expect(active.inputRequests).toHaveLength(1))
    const req = active.inputRequests[0]!
    active.port!.postMessage({
      ...req,
      type: 'patch',
      ops: [
        { nodeId: 'body', attribute: 'class', value: 'show-guide dark' },
        { nodeId: 'body', attribute: 'data-layout', value: null },
      ],
    })
    active.port!.postMessage({ ...req, type: 'done' })
    await waitFor(() => expect(surface?.className).toBe('show-guide dark'))
    expect(surface?.hasAttribute('data-layout')).toBe(false)
  })

  it('offers Open in Offline Browser Tab on diagnostic when callback is provided, and omits it when unset', async () => {
    const onOpenInOfflineBrowserTab = vi.fn()
    // Invalid UTF-8 bytes trigger an immediate diagnostic without starting a worker.
    const invalidUtf8 = new Uint8Array([0xFF, 0xFE, 0x00])
    const first = render(() => (
      <ArtifactHtmlPreviewSurface
        bytes={invalidUtf8}
        visible
        onOpenInOfflineBrowserTab={onOpenInOfflineBrowserTab}
      />
    ))
    const openBtn = await screen.findByTestId('artifact-html-open-offline-browser')
    fireEvent.click(openBtn)
    expect(onOpenInOfflineBrowserTab).toHaveBeenCalledOnce()
    first.unmount()

    render(() => (
      <ArtifactHtmlPreviewSurface
        bytes={invalidUtf8}
        visible
      />
    ))
    await screen.findByTestId('artifact-html-diagnostic')
    expect(screen.queryByTestId('artifact-html-open-offline-browser')).toBeNull()
  })

  it('reports pending readiness until the isolated HTML surface finishes mounting', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
    const onReady = vi.fn()
    const [visible, setVisible] = createSignal(true)
    const view = render(() => {
      scope.onMeasurable(onReady)
      return (
        <ArtifactHtmlPreview
          bytes={new TextEncoder().encode('<p id="ready">Loaded</p>')}
          visible={visible()}
          readiness={scope}
        />
      )
    })

    expect(scope.measurable()).toBe(false)
    await waitFor(() => expect(scope.measurable()).toBe(true))
    expect(previewRoot().textContent).toContain('Loaded')

    setVisible(false)
    expect(scope.measurable()).toBe(true)
    setVisible(true)
    await waitFor(() => expect(scope.measurable()).toBe(true))
    expect(onReady).toHaveBeenCalled()
    view.unmount()
  })
  it('projects !important non-motion declarations and @media rules into the shadow stylesheet', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const markup = `
      <style>
        .panel { display: flex; }
        [hidden] { display: none !important; }
        @media (max-width: 768px) {
          .panel { flex-direction: column; }
          .item { width: 100%; }
        }
        .divider { height: 1px; }
        @media (max-width: 768px) {
          .divider { height: 2px; }
        }
      </style>
      <div class="panel" style="color: teal !important"><span class="item">Visible</span></div>
    `
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />)
    await waitFor(() => expect(previewRoot().querySelector('.panel')).not.toBeNull())
    expect(screen.queryByTestId('artifact-html-diagnostic')).toBeNull()
    const stylesheet = previewRoot().querySelector('style')?.textContent ?? ''
    expect(stylesheet).toContain('[hidden]{display:none !important}')
    const firstMediaIdx = stylesheet.indexOf('@media (max-width:768px){.panel{flex-direction:column}.item{width:100%}}')
    const dividerIdx = stylesheet.indexOf('.divider{height:1px}')
    const secondMediaIdx = stylesheet.indexOf('@media (max-width:768px){.divider{height:2px}}')
    expect(firstMediaIdx).toBeGreaterThan(-1)
    expect(dividerIdx).toBeGreaterThan(firstMediaIdx)
    expect(secondMediaIdx).toBeGreaterThan(dividerIdx)
    const panel = previewRoot().querySelector<HTMLElement>('.panel')!
    expect(panel.style.getPropertyValue('color')).toBe('teal')
    expect(panel.style.getPropertyPriority('color')).toBe('important')
  })

  it('shows exact line and expandable (+N more) diagnostics list when multiple issues occur', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const encoder = new TextEncoder()
    const multiMarkup = [
      '<!doctype html>',
      '<style>',
      '.a { backdrop-filter: blur(8px); }',
      '.b { position: fixed; }',
      '.c::before { color: red; }',
      '</style>',
      '<p>Preview body</p>',
    ].join('\n')
    const singleMarkup = '<style>.a { position: fixed; }</style><p>Single</p>'
    const [bytes, setBytes] = createSignal(encoder.encode(multiMarkup))
    render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible />)

    const banner = await screen.findByTestId('artifact-html-diagnostic')
    expect(banner).toHaveTextContent('Line 4: Unsupported value for "position": "fixed".')
    const toggle = screen.getByTestId('artifact-html-diagnostic-toggle')
    expect(toggle).toHaveTextContent('(+2 More)')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).not.toHaveAttribute('aria-controls')
    expect(screen.queryByTestId('artifact-html-diagnostic-list')).toBeNull()

    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(toggle).toHaveAttribute('aria-controls')
    expect(toggle).toHaveTextContent('Hide 2 More')
    const list = screen.getByTestId('artifact-html-diagnostic-list')
    expect(list.closest('[role="status"]')).toBeNull()
    expect(list).toHaveTextContent('Line 3: Unsupported style property "backdrop-filter".')
    expect(list).toHaveTextContent('Line 5: Unsupported CSS selector ".c::before".')

    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByTestId('artifact-html-diagnostic-list')).toBeNull()

    // Single diagnostic renders without an expand toggle.
    setBytes(encoder.encode(singleMarkup))
    await waitFor(() => {
      expect(screen.getByTestId('artifact-html-diagnostic')).toHaveTextContent('Line 1: Unsupported value for "position": "fixed".')
    })
    expect(screen.queryByTestId('artifact-html-diagnostic-toggle')).toBeNull()

    // Overflow beyond the diagnostic cap displays the total extra count and overflow footer.
    const overflowLines = Array.from(
      { length: HTML_PREVIEW_LIMITS.maxDiagnostics + 3 },
      (_, idx) => `.r${idx} { backdrop-filter: blur(${idx}px); }`,
    ).join('\n')
    setBytes(encoder.encode(`<style>\n${overflowLines}\n</style><p>Overflow</p>`))
    const overflowToggle = await screen.findByTestId('artifact-html-diagnostic-toggle')
    expect(overflowToggle).toHaveTextContent(`(+${HTML_PREVIEW_LIMITS.maxDiagnostics + 2} More)`)
    fireEvent.click(overflowToggle)
    expect(screen.getByTestId('artifact-html-diagnostic-list')).toHaveTextContent('… and 3 more.')
  })

  it('plays CSS motion inside @media rules immediately without Run preview and respects initial reduced motion', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    vi.stubGlobal('matchMedia', vi.fn(() => ({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    })))
    const markup = '<style>@media (prefers-reduced-motion: no-preference) { .box { transition: opacity 200ms ease; } }</style><div class="box">Box</div>'
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />)
    await waitFor(() => expect(previewRoot().querySelector('.box')).not.toBeNull())
    expect(screen.queryByRole('button', { name: 'Run Preview' })).toBeNull()
    expect(previewRoot().textContent).toContain('transition: none !important')
  })

  it('keeps the previous shadow DOM mounted while the next HTML revision worker initializes', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const encoder = new TextEncoder()
    const [bytes, setBytes] = createSignal(encoder.encode('<p id="rev">Revision one</p>'))
    const view = render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible />)

    await waitFor(() => expect(previewRoot().textContent).toContain('Revision one'))

    PreviewWorker.holdInit = true
    setBytes(encoder.encode('<p id="rev">Revision two</p>'))
    await waitFor(() => expect(PreviewWorker.instances[1]?.finishInit).toBeDefined())
    // Previous shadow DOM stays mounted instead of blanking while worker 2 prepares the tree.
    expect(previewRoot().textContent).toContain('Revision one')

    PreviewWorker.instances[1]!.finishInit!()
    await waitFor(() => expect(previewRoot().textContent).toContain('Revision two'))
    expect(previewRoot().textContent).not.toContain('Revision one')

    // Switching to invalid UTF-8 disposes the stale shadow DOM so old markup never remains under the diagnostic.
    setBytes(new Uint8Array([0xFF, 0xFE]))
    await screen.findByTestId('artifact-html-diagnostic')
    expect(previewRoot().childNodes).toHaveLength(0)
    view.unmount()
  })

  it('allows scripts with a style warning and blocks Run preview when the same document requests a resource', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const encoder = new TextEncoder()
    const markup = '<p style="transition: opacity 1s; backdrop-filter: blur(4px)">Hi</p><script>console.log("ok")</script>'
    const [bytes, setBytes] = createSignal(encoder.encode(markup))
    render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible />)
    expect(await screen.findByTestId('artifact-html-diagnostic')).toHaveTextContent('Preview may look different')
    expect(previewRoot().textContent).not.toContain('transition: none !important')
    fireEvent.click(screen.getByRole('button', { name: 'Run Preview' }))
    await screen.findByText('Preview running.')
    setBytes(encoder.encode(`${markup}<script src="remote.js"></script>`))
    await waitFor(() => expect(screen.getByTestId('artifact-html-diagnostic')).toHaveTextContent('Only inline'))
    expect(screen.queryByRole('button', { name: 'Run Preview' })).toBeNull()
  })

  it('projects static and animated PNG, GIF, and WebP data URIs as blob URLs and rejects malformed containers', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    let urlIndex = 0
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:raster-${++urlIndex}`)
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const toDataUrl = (mime: string, bytes: Iterable<number>) => `data:${mime};base64,${btoa(String.fromCharCode(...bytes))}`

    // Minimal valid 1x1 lossless static WebP (VP8L, RIFF size = 18).
    const staticVp8l = toDataUrl('image/webp', [
      0x52,
      0x49,
      0x46,
      0x46,
      18,
      0,
      0,
      0,
      0x57,
      0x45,
      0x42,
      0x50,
      0x56,
      0x50,
      0x38,
      0x4C,
      6,
      0,
      0,
      0,
      0x2F,
      0,
      0,
      0,
      0,
      0,
    ])
    // Valid animated WebP: VP8X (anim flag 0x02) + 24-byte ANMF chunk (16-byte header + 8-byte payload).
    const animatedWebp = toDataUrl('image/webp', [
      0x52,
      0x49,
      0x46,
      0x46,
      54,
      0,
      0,
      0,
      0x57,
      0x45,
      0x42,
      0x50,
      0x56,
      0x50,
      0x38,
      0x58,
      10,
      0,
      0,
      0,
      0x02,
      0,
      0,
      0,
      0,
      0,
      0,
      0,
      0,
      0,
      0x41,
      0x4E,
      0x4D,
      0x46,
      24,
      0,
      0,
      0,
      ...new Uint8Array(24),
    ])
    // Valid 2-frame animated PNG (APNG).
    const validApng = toDataUrl('image/png', animatedPng(2))
    // Valid 2-frame animated GIF (GIF89a, 1x1, two image descriptors, trailer 0x3B).
    const animatedGif = toDataUrl('image/gif', [
      0x47,
      0x49,
      0x46,
      0x38,
      0x39,
      0x61,
      1,
      0,
      1,
      0,
      0,
      0,
      0,
      0x2C,
      0,
      0,
      0,
      0,
      1,
      0,
      1,
      0,
      0,
      2,
      0,
      0x2C,
      0,
      0,
      0,
      0,
      1,
      0,
      1,
      0,
      0,
      2,
      0,
      0x3B,
    ])
    // Inconsistent APNG (declares 2 frames but holds only 1 fcTL) and malformed WebP (bad RIFF length).
    const inconsistentApng = toDataUrl('image/png', animatedPng(1, 2))
    const malformedWebp = toDataUrl('image/webp', [
      0x52,
      0x49,
      0x46,
      0x46,
      99,
      0,
      0,
      0,
      0x57,
      0x45,
      0x42,
      0x50,
      0x56,
      0x50,
      0x38,
      0x4C,
      6,
      0,
      0,
      0,
      0x2F,
      0,
      0,
      0,
      0,
      0,
    ])

    const encoder = new TextEncoder()
    const [bytes, setBytes] = createSignal(encoder.encode(`<img alt="static-vp8l" src="${staticVp8l}" />`))
    const view = render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible />)

    await waitFor(() => expect(previewRoot().querySelector('img')?.getAttribute('src')).toBe('blob:raster-1'))
    expect(screen.queryByTestId('artifact-html-diagnostic')).toBeNull()

    setBytes(encoder.encode(`<img alt="animated-webp" src="${animatedWebp}" />`))
    await waitFor(() => expect(previewRoot().querySelector('img')?.getAttribute('src')).toBe('blob:raster-2'))

    setBytes(encoder.encode(`<img alt="valid-apng" src="${validApng}" />`))
    await waitFor(() => expect(previewRoot().querySelector('img')?.getAttribute('src')).toBe('blob:raster-3'))

    setBytes(encoder.encode(`<img alt="animated-gif" src="${animatedGif}" />`))
    await waitFor(() => expect(previewRoot().querySelector('img')?.getAttribute('src')).toBe('blob:raster-4'))
    expect(createObjectURL).toHaveBeenCalledTimes(4)

    setBytes(encoder.encode(`<img alt="inconsistent-apng" src="${inconsistentApng}" />`))
    await waitFor(() => expect(previewRoot().querySelector('img')?.getAttribute('alt')).toBe('inconsistent-apng'))
    expect(previewRoot().querySelector('img')?.hasAttribute('src')).toBe(false)

    setBytes(encoder.encode(`<img alt="malformed-webp" src="${malformedWebp}" />`))
    await waitFor(() => expect(previewRoot().querySelector('img')?.getAttribute('alt')).toBe('malformed-webp'))
    expect(previewRoot().querySelector('img')?.hasAttribute('src')).toBe(false)
    expect(createObjectURL).toHaveBeenCalledTimes(4)

    view.unmount()
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:raster-1')
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:raster-2')
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:raster-3')
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:raster-4')
  })
})
