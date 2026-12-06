import type { HtmlPreviewAnchorHandle } from './ArtifactHtmlPreview'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { parseArtifactHtml } from '~/lib/artifactHtmlParser'
import { isTypingContext } from '~/lib/textInputBehavior'
import { ArtifactHtmlPreviewSurface } from './ArtifactHtmlPreviewSurface'

vi.mock('~/api/platformBridge', () => ({
  isTauriApp: () => false,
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
  port: MessagePort | undefined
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
        const tree = parseArtifactHtml(data.markup!)
        port.postMessage({
          ...data,
          ...tree,
          type: 'tree',
          scripts: tree.scripts.length > 0,
        })
        port.postMessage({ ...data, type: 'done' })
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
    vi.unstubAllGlobals()
  })

  it('keeps projected controls inert while startup reads their initial state', async () => {
    PreviewWorker.holdPreparation = true
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<input value="Initial"><script>console.log("Report ready")</script>')} visible />)
    const run = await screen.findByRole('button', { name: 'Run preview' })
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

  it('lets the user run and stop a standalone transition', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<p style="transition-property: opacity; transition-duration: 1s">Ready</p>')} visible />)

    await waitFor(() => expect(previewRoot().textContent).toContain('Ready'))
    const run = await screen.findByRole('button', { name: 'Run preview' })
    expect(previewRoot().textContent).toContain('transition: none !important')
    fireEvent.click(run)
    expect(previewRoot().textContent).not.toContain('transition: none !important')
    expect(PreviewWorker.instances[0]?.requests.map(request => request.type)).toEqual(['init'])

    fireEvent.click(screen.getByRole('button', { name: 'Stop preview' }))
    await waitFor(() => {
      expect(PreviewWorker.instances[0]?.terminate).toHaveBeenCalledOnce()
      expect(screen.getByRole('button', { name: 'Run preview' })).toBeInTheDocument()
      expect(previewRoot().textContent).toContain('transition: none !important')
    })
  })

  it('contains focus and rejects protected style changes and stale generation frames', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const encoder = new TextEncoder()
    const [bytes, setBytes] = createSignal(encoder.encode('<p id="result" style="color: teal">Static first</p><input type="text"><script>console.log("First source")</script>'))
    const [visible, setVisible] = createSignal(true)
    const view = render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible={visible()} />)
    let run = await screen.findByRole('button', { name: 'Run preview' })
    const input = previewRoot().querySelector('input')!
    input.focus()
    expect(previewRoot().activeElement).toBe(input)
    expect(isTypingContext()).toBe(true)
    fireEvent.input(input, {
      target: { value: 'Filter' },
    })
    expect(PreviewWorker.instances[0]?.requests.map(request => request.type)).toEqual(['init'])

    fireEvent.click(run)
    await screen.findByRole('button', { name: 'Stop preview' })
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
    run = await screen.findByRole('button', { name: 'Run preview' })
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
    await screen.findByRole('button', { name: 'Run preview' })
    const [, , third] = PreviewWorker.instances
    expect(previewRoot().querySelector('p')).toHaveTextContent('Static second')
    view.unmount()
    expect(third?.terminate).toHaveBeenCalledOnce()
  })

  it('keeps the static descendants when a text update targets their container', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode('<section id="report">Static <strong id="value">result</strong></section><input><script>console.log("Report")</script>')} visible />)
    fireEvent.click(await screen.findByRole('button', { name: 'Run preview' }))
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
    const run = await screen.findByRole('button', { name: 'Run preview' })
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
})
