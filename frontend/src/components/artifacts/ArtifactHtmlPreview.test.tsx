import type { HtmlPreviewAnchorHandle } from './ArtifactHtmlPreview'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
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
    const run = await screen.findByRole('button', { name: 'Run preview' })
    expect(screen.queryByText(/static preview/iu)).toBeNull()
    fireEvent.click(run)
    await screen.findByText('Preview running.')
    expect(screen.getByRole('button', { name: 'Stop preview' })).toBeInTheDocument()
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
    render(() => (
      <UntrustedLinkConfirmProvider value={confirmLink}>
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
    render(() => (
      <UntrustedLinkConfirmProvider value={confirmLink}>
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
    const run = await screen.findByRole('button', { name: 'Run preview' })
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

  it('offers Open in offline Browser tab on diagnostic when callback is provided, and omits it when unset', async () => {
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
    expect(toggle).toHaveTextContent('(+2 more)')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).not.toHaveAttribute('aria-controls')
    expect(screen.queryByTestId('artifact-html-diagnostic-list')).toBeNull()

    fireEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(toggle).toHaveAttribute('aria-controls')
    expect(toggle).toHaveTextContent('Hide 2 more')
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
    expect(overflowToggle).toHaveTextContent(`(+${HTML_PREVIEW_LIMITS.maxDiagnostics + 2} more)`)
    fireEvent.click(overflowToggle)
    expect(screen.getByTestId('artifact-html-diagnostic-list')).toHaveTextContent('… and 3 more.')
  })

  it('enables Run preview when motion declarations live inside @media rules', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const markup = '<style>@media (prefers-reduced-motion: no-preference) { .box { transition: opacity 200ms ease; } }</style><div class="box">Box</div>'
    render(() => <ArtifactHtmlPreviewSurface bytes={new TextEncoder().encode(markup)} visible />)
    const run = await screen.findByRole('button', { name: 'Run preview' })
    expect(previewRoot().textContent).toContain('transition: none !important')
    fireEvent.click(run)
    expect(previewRoot().textContent).not.toContain('transition: none !important')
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

  it('allows motion with a style warning and blocks it when the same document requests a resource', async () => {
    vi.stubGlobal('Worker', PreviewWorker)
    const encoder = new TextEncoder()
    const markup = '<p style="transition: opacity 1s; backdrop-filter: blur(4px)">Hi</p>'
    const [bytes, setBytes] = createSignal(encoder.encode(markup))
    render(() => <ArtifactHtmlPreviewSurface bytes={bytes()} visible />)
    expect(await screen.findByTestId('artifact-html-diagnostic')).toHaveTextContent('Preview may look different')
    fireEvent.click(screen.getByRole('button', { name: 'Run preview' }))
    expect(previewRoot().textContent).not.toContain('transition: none !important')
    setBytes(encoder.encode(`${markup}<script src="remote.js"></script>`))
    await waitFor(() => expect(screen.getByTestId('artifact-html-diagnostic')).toHaveTextContent('Only inline'))
    expect(screen.queryByRole('button', { name: 'Run preview' })).toBeNull()
  })
})
