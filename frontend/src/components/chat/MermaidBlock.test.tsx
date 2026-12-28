import type { UntrustedLinkConfirm } from '~/lib/untrustedLinks'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as platformBridge from '~/api/platformBridge'
import { dismissActiveTooltip, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { UntrustedLinkConfirmProvider } from '~/components/common/untrustedLinkConfirm'
import * as clipboard from '~/lib/clipboard'
import { setDiagramFonts } from '~/lib/diagramFontStore'
import { DEFAULT_MONO_FONT_FAMILY } from '~/lib/fontStack'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'
import { resolveSvgCssVariables } from '~/lib/mermaidSvgExport'
import { _resetMermaidCache, requestMermaidSvg } from '~/lib/renderMermaid'
import { motion } from '~/styles/tokens'
import { spyOnBlobDownloads } from '~/test-support/blobDownload'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { makeLocalLinkContext } from '~/test-support/markdownTestHelpers'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { MarkdownLocalLinkProvider } from './markdownLocalLinks'
import { MermaidBlock } from './MermaidBlock'
import * as mermaidExport from './mermaidExport'
import { createRenderReadinessScope } from './renderReadiness'

const FLOWCHART_SOURCE = [
  'flowchart LR',
  '  A[Docs] --> B[Guide]',
  '  click A "https://example.com/docs"',
  '  click B "./docs/guide.md"',
].join('\n')

const FLOWCHART_SOURCE_HTML = `<pre class="highlights"><code>${FLOWCHART_SOURCE}</code></pre>`

describe('resolveSvgCssVariables', () => {
  it('resolves --pele-* and --_* variables, prepends a viewBox backdrop rect, and strips interactive link attributes', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.setAttribute('viewBox', '0 0 200 100')
    svg.setAttribute('role', 'graphics-document document')
    svg.setAttribute('style', '--pele-bg:#121316;--pele-accent:#3366ff;--_bg:var(--pele-bg);background:var(--_bg)')

    const group = document.createElementNS('http://www.w3.org/2000/svg', 'g')
    group.setAttribute(DIAGRAM_LINK_ATTRIBUTE, 'https://example.com')
    group.setAttribute('role', 'link')
    group.setAttribute('tabindex', '0')

    const localGroup = document.createElementNS('http://www.w3.org/2000/svg', 'g')
    localGroup.setAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE, './guide.md')
    localGroup.setAttribute('role', 'link')
    localGroup.setAttribute('tabindex', '0')

    const rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
    rect.setAttribute('width', '50')
    rect.setAttribute('height', '20')
    rect.setAttribute('fill', 'var(--pele-accent)')
    group.appendChild(rect)
    svg.appendChild(group)
    svg.appendChild(localGroup)
    document.body.appendChild(svg)

    try {
      const exported = resolveSvgCssVariables(svg)
      expect(exported.match(/xmlns="http:\/\/www\.w3\.org\/2000\/svg"/g)).toHaveLength(1)
      expect(exported).toContain('role="graphics-document document"')
      expect(exported).toContain('<rect x="0" y="0" width="200" height="100" fill="#121316"')
      expect(exported).toContain('fill="#3366ff"')
      expect(exported).not.toContain('var(--pele-')
      expect(exported).not.toContain('var(--_')
      expect(exported).not.toContain(DIAGRAM_LINK_ATTRIBUTE)
      expect(exported).not.toContain(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
      expect(exported).not.toContain('role="link"')
      expect(exported).not.toContain('tabindex="0"')
    }
    finally {
      svg.remove()
    }
  })

  it('resolves font-weight and other presentation attributes using var(--_*) while leaving aria-label text untouched', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.setAttribute('viewBox', '0 0 240 120')
    svg.setAttribute('aria-label', 'Diagram explaining var(--_hw)')
    svg.setAttribute(
      'style',
      [
        '--pele-bg:#121316',
        '--pele-heading-weight:600',
        '--_hw:var(--pele-heading-weight,bold)',
        '--_tw:var(--pele-title-weight,bold)',
        '--_w:var(--pele-bold-weight,700)',
        '--_sw:2',
      ].join(';'),
    )

    const heading = document.createElementNS('http://www.w3.org/2000/svg', 'text')
    heading.setAttribute('font-weight', 'var(--_hw)')
    heading.textContent = 'Animal'

    const title = document.createElementNS('http://www.w3.org/2000/svg', 'text')
    title.setAttribute('font-weight', 'var(--_tw)')
    title.textContent = 'Pets'

    const boldLabel = document.createElementNS('http://www.w3.org/2000/svg', 'text')
    boldLabel.setAttribute('font-weight', 'var(--_w)')
    boldLabel.textContent = 'Bold'

    const path = document.createElementNS('http://www.w3.org/2000/svg', 'path')
    path.setAttribute('d', 'M0,0L10,10')
    path.setAttribute('stroke-width', 'var(--_sw)')

    svg.append(heading, title, boldLabel, path)
    document.body.appendChild(svg)

    try {
      const exported = resolveSvgCssVariables(svg)
      expect(exported).toContain('font-weight="600"')
      expect(exported).toContain('font-weight="bold"')
      expect(exported).toContain('font-weight="700"')
      expect(exported).toContain('stroke-width="2"')
      expect(exported).toContain('aria-label="Diagram explaining var(--_hw)"')
      expect(exported).not.toContain('font-weight="var(')
      expect(exported).not.toContain('stroke-width="var(')
      expect(exported).not.toContain('--_hw:')
      expect(exported).not.toContain('--_tw:')
      expect(exported).not.toContain('--_w:')
    }
    finally {
      svg.remove()
    }
  })

  it('resolves direct color-mix presentation attributes via computed styles even without var()', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.setAttribute('viewBox', '0 0 100 100')
    const rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
    rect.setAttribute('fill', 'color-mix(in srgb, red 50%, blue)')
    svg.appendChild(rect)
    document.body.appendChild(svg)

    const origGetComputedStyle = window.getComputedStyle
    const spy = vi.spyOn(window, 'getComputedStyle').mockImplementation((el: Element) => {
      const style = origGetComputedStyle.call(window, el)
      if (el === rect) {
        return {
          getPropertyValue: (prop: string) => (prop === 'fill'
            ? 'rgb(128, 0, 128)'
            : style.getPropertyValue(prop)),
        } as CSSStyleDeclaration
      }
      return style
    })
    try {
      const exported = resolveSvgCssVariables(svg)
      expect(exported).toContain('fill="rgb(128, 0, 128)"')
      expect(exported).not.toContain('color-mix(')
    }
    finally {
      spy.mockRestore()
      svg.remove()
    }
  })

  it('converts Chromium CSS Color 4 and space-slash rgb outputs into standalone sRGB colors', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    svg.setAttribute('viewBox', '0 0 100 100')

    const halo = document.createElementNS('http://www.w3.org/2000/svg', 'text')
    halo.setAttribute('stroke', 'color-mix(in srgb, var(--_a) 50%, var(--_bg))')

    const mixBox = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
    mixBox.setAttribute('style', 'fill:color-mix(in oklab, #ff0000 50%, #0000ff)')

    const oklchBox = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
    oklchBox.setAttribute('fill', 'oklch(0.7 0.15 150)')
    oklchBox.setAttribute('stroke', 'color(srgb 1 0 0 / 0.5)')

    const slashBox = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
    slashBox.setAttribute('fill', 'rgb(255 0 0 / 50%)')

    svg.append(halo, mixBox, oklchBox, slashBox)
    document.body.appendChild(svg)

    const origGetComputedStyle = window.getComputedStyle
    const spy = vi.spyOn(window, 'getComputedStyle').mockImplementation((el: Element) => {
      const style = origGetComputedStyle.call(window, el)
      if (el === halo) {
        return {
          getPropertyValue: (prop: string) => (prop === 'stroke'
            ? 'color(srgb 0.964706 0.958824 0.947059)'
            : style.getPropertyValue(prop)),
        } as CSSStyleDeclaration
      }
      if (el === mixBox) {
        return {
          getPropertyValue: (prop: string) => (prop === 'fill'
            ? 'oklab(0.539974 0.0962086 -0.0928316)'
            : style.getPropertyValue(prop)),
        } as CSSStyleDeclaration
      }
      return style
    })
    try {
      const exported = resolveSvgCssVariables(svg)
      expect(exported).toContain('stroke="#f6f5f2"')
      expect(exported).toContain('fill:#8c53a2')
      expect(exported).toContain('fill="#4cb86a"')
      expect(exported).toContain('stroke="rgba(255, 0, 0, 0.5)"')
      expect(exported).toContain('fill="rgba(255, 0, 0, 0.5)"')
      expect(exported).not.toMatch(/(?:color\(srgb|oklab\(|oklch\()/i)
    }
    finally {
      spy.mockRestore()
      svg.remove()
    }
  })
})

describe('richMarkdownCard.css', () => {
  it('sizes header minHeight from compactControlHeight so premeasure matches visible PillGroup height', () => {
    const cssSource = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), 'richMarkdownCard.css.ts'),
      'utf8',
    )
    const block = extractStyleCallBlock(cssSource, 'header')
    expect(block).toContain('compactControlHeight')
    expect(block).toMatch(/padding:\s*'var\(--space-2\)'/)
    expect(block).toMatch(/minHeight:\s*`calc\(\$\{compactControlHeight\}\s*\+\s*var\(--space-2\)\s*\*\s*2\s*\+\s*1px\)`/)
  })
})

describe('MermaidBlock', () => {
  beforeEach(() => {
    _resetMermaidCache()
    setDiagramFonts(undefined, DEFAULT_MONO_FONT_FAMILY)
  })

  afterEach(() => {
    dismissActiveTooltip()
    window.getSelection()?.removeAllRanges()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('shows streaming source without dispatching the Mermaid worker while open === true, then transitions via replacing readiness on close', async () => {
    const requests = recordWorkerRequests('lib/mermaidWorker.ts')
    const [open, setOpen] = createSignal(true)
    const { readiness, dispose } = createRoot(disposeRoot => ({
      readiness: createRenderReadinessScope(),
      dispose: disposeRoot,
    }))

    try {
      const { container } = render(() => (
        <MermaidBlock
          source={FLOWCHART_SOURCE}
          sourceHtml={FLOWCHART_SOURCE_HTML}
          open={open()}
          blockKey="m:0"
          context={{ readiness }}
        />
      ))

      expect(requests).toHaveLength(0)
      expect(readiness.pending()).toBe(false)
      expect(readiness.replacing()).toBe(false)
      expect(container.querySelector('[data-no-code-copy] pre')).not.toBeNull()

      const hold = holdWorkerReplies('lib/mermaidWorker.ts')
      setOpen(false)
      await settleWorkerReplies()

      // Closing a streaming fence must NOT flip pending back to true; it reports replacing instead.
      expect(readiness.pending()).toBe(false)
      expect(readiness.replacing()).toBe(true)
      expect(container.querySelector('[data-no-code-copy] pre')).not.toBeNull()

      await hold.release()
      expect(readiness.pending()).toBe(false)
      expect(readiness.replacing()).toBe(false)
      expect(container.querySelector('[data-mermaid-block] svg')).not.toBeNull()
    }
    finally {
      dispose()
    }
  })

  it('reports pending before first paint in a readiness scope, shows SkeletonLines outside one, and uses replacing readiness on font changes', async () => {
    const hold = holdWorkerReplies('lib/mermaidWorker.ts')
    const { readiness, dispose } = createRoot(disposeRoot => ({
      readiness: createRenderReadinessScope(),
      dispose: disposeRoot,
    }))

    try {
      const inRow = render(() => (
        <MermaidBlock
          source={FLOWCHART_SOURCE}
          sourceHtml={FLOWCHART_SOURCE_HTML}
          open={false}
          blockKey="m:row"
          context={{ readiness }}
        />
      ))
      const standalone = render(() => (
        <MermaidBlock
          source={FLOWCHART_SOURCE}
          sourceHtml={FLOWCHART_SOURCE_HTML}
          open={false}
          blockKey="m:standalone"
        />
      ))

      expect(readiness.pending()).toBe(true)
      expect(inRow.container.querySelector('[data-testid="mermaid-pending"]')).toBeNull()
      expect(standalone.container.querySelector('[data-testid="mermaid-pending"]')).not.toBeNull()

      await hold.release()
      expect(readiness.pending()).toBe(false)
      const svgBefore = inRow.container.querySelector('[data-mermaid-block] svg')
      expect(svgBefore).not.toBeNull()

      // Font change clears cache: retains prior SVG visibly and reports replacing (never pending).
      const fontHold = holdWorkerReplies('lib/mermaidWorker.ts')
      setDiagramFonts('"Inter"', DEFAULT_MONO_FONT_FAMILY)
      await settleWorkerReplies()

      expect(readiness.pending()).toBe(false)
      expect(readiness.replacing()).toBe(true)
      expect(inRow.container.querySelector('[data-mermaid-block] svg')).not.toBeNull()

      await fontHold.release()
      expect(readiness.replacing()).toBe(false)
      inRow.unmount()
      standalone.unmount()
    }
    finally {
      dispose()
    }
  })

  it('skips worker dispatch when defer() is true on cache miss, and serves getCachedMermaidSvg hits when cached', async () => {
    const requests = recordWorkerRequests('lib/mermaidWorker.ts')
    const [deferred, setDeferred] = createSignal(true)

    const { container } = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:defer"
        defer={deferred}
      />
    ))
    await settleWorkerReplies()
    expect(requests).toHaveLength(0)
    expect(container.querySelector('[data-mermaid-block] svg')).toBeNull()

    // Pre-populate the cache externally, then mount a deferred block: cache hit renders without dispatching.
    requestMermaidSvg(FLOWCHART_SOURCE)
    await settleWorkerReplies()
    const countAfterWarm = requests.length

    const cachedView = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:defer-hit"
        defer={() => true}
      />
    ))
    expect(requests).toHaveLength(countAfterWarm)
    expect(cachedView.container.querySelector('[data-mermaid-block] svg')).not.toBeNull()

    setDeferred(false)
    await settleWorkerReplies()
    expect(container.querySelector('[data-mermaid-block] svg')).not.toBeNull()
  })

  it('toggles Diagram and Source via PillGroup with persisted block UI state, supports Copy and Download SVG, and shows alert banner on syntax errors', async () => {
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    const createUrlSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:export-svg')
    const revokeUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const setBlockUiState = vi.fn()
    const [storedMode, setStoredMode] = createSignal<string | undefined>(undefined)

    const { container } = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:toggle"
        context={{
          getBlockUiState: () => storedMode(),
          setBlockUiState: (key, val) => {
            setBlockUiState(key, val)
            setStoredMode(val)
          },
        }}
      />
    ))
    await settleWorkerReplies()

    expect(container.querySelector('[data-mermaid-block] svg')).not.toBeNull()
    expect(container.querySelector('[title]')).toBeNull()

    // Copy source button.
    fireEvent.click(container.querySelector('button[aria-label="Copy Source"]')!)
    expect(copySpy).toHaveBeenCalledWith(FLOWCHART_SOURCE)

    // Download SVG button exports a resolved SVG blob.
    const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    vi.useFakeTimers()
    try {
      fireEvent.click(container.querySelector('button[aria-label="Download SVG"]')!)
      expect(createUrlSpy).toHaveBeenCalledOnce()
      expect(anchorClickSpy).toHaveBeenCalledOnce()
      const blob = createUrlSpy.mock.calls[0]?.[0] as Blob
      expect(blob.type).toBe('image/svg+xml;charset=utf-8')
      vi.advanceTimersByTime(1000)
      expect(revokeUrlSpy).toHaveBeenCalledWith('blob:export-svg')
    }
    finally {
      vi.useRealTimers()
    }

    // Toggle Diagram -> Source -> Diagram via PillGroup with persisted block UI state.
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(setBlockUiState).toHaveBeenCalledWith('m:toggle', 'source')
    expect(container.querySelector('[data-no-code-copy] pre')).not.toBeNull()
    expect(container.querySelector('[data-mermaid-block] svg')).toBeNull()

    // Download SVG while in Source view resolves from cached markup off-screen.
    let sourceBlob: Blob
    vi.useFakeTimers()
    try {
      fireEvent.click(container.querySelector('button[aria-label="Download SVG"]')!)
      expect(createUrlSpy).toHaveBeenCalledTimes(2)
      expect(anchorClickSpy).toHaveBeenCalledTimes(2)
      sourceBlob = createUrlSpy.mock.calls[1]?.[0] as Blob
      expect(sourceBlob.type).toBe('image/svg+xml;charset=utf-8')
      vi.advanceTimersByTime(1000)
    }
    finally {
      vi.useRealTimers()
    }
    expect(await sourceBlob.text()).toContain('<svg')

    fireEvent.click(screen.getByRole('radio', { name: 'Diagram' }))
    expect(setBlockUiState).toHaveBeenCalledWith('m:toggle', 'diagram')
    expect(container.querySelector('[data-mermaid-block] svg')).not.toBeNull()
    expect(container.querySelector('[data-no-code-copy] pre')).toBeNull()

    // Standalone render without context toggles Diagram <-> Source via local signal fallback.
    const standalone = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:standalone-toggle"
      />
    ))
    await settleWorkerReplies()
    expect(standalone.container.querySelector('[data-mermaid-block] svg')).not.toBeNull()
    expect(standalone.container.querySelector('[data-no-code-copy] pre')).toBeNull()

    fireEvent.click(standalone.getByRole('radio', { name: 'Source' }))
    expect(standalone.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true')
    expect(standalone.container.querySelector('[data-no-code-copy] pre')).not.toBeNull()
    expect(standalone.container.querySelector('[data-mermaid-block] svg')).toBeNull()

    fireEvent.click(standalone.getByRole('radio', { name: 'Diagram' }))
    expect(standalone.getByRole('radio', { name: 'Diagram' })).toHaveAttribute('aria-checked', 'true')
    expect(standalone.container.querySelector('[data-mermaid-block] svg')).not.toBeNull()
    expect(standalone.container.querySelector('[data-no-code-copy] pre')).toBeNull()
    standalone.unmount()

    // Syntax error renders role="alert" banner above source and marks Diagram radio unavailable.
    const badView = render(() => (
      <MermaidBlock
        source={'flowchart\n  -->'}
        sourceHtml="<pre><code>flowchart\n  --&gt;</code></pre>"
        open={false}
        blockKey="m:bad"
      />
    ))
    await settleWorkerReplies()
    const alert = badView.container.querySelector('[role="alert"]')
    expect(alert).not.toBeNull()
    expect(alert?.textContent).toContain('Mermaid diagram failed to render')
    expect(badView.container.querySelector('[data-no-code-copy] pre')).not.toBeNull()
    const disabledDiagram = badView.container.querySelector('[role="radio"][aria-disabled="true"]')
    expect(disabledDiagram?.textContent).toBe('Diagram')
  })

  it('activates external and local diagram links with confirmation, middle-click, keyboard, selection guard, tooltips, and fail-closed default', async () => {
    const openExternalSpy = vi.spyOn(platformBridge, 'openExternalUrl').mockResolvedValue()
    const confirmLink = vi.fn<UntrustedLinkConfirm>(async () => true)
    const onLocalActivate = vi.fn()
    const localCtx = makeLocalLinkContext({ onActivate: onLocalActivate })

    // Fail-closed without UntrustedLinkConfirmProvider and inert local links without MarkdownLocalLinkProvider.
    const isolated = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:isolated"
      />
    ))
    await settleWorkerReplies()
    const isoExt = isolated.container.querySelector(`[${DIAGRAM_LINK_ATTRIBUTE}]`)!
    const isoLocal = isolated.container.querySelector(`[${DIAGRAM_LOCAL_LINK_ATTRIBUTE}]`)!
    expect(isoLocal.getAttribute('role')).toBeNull()
    fireEvent.click(isoExt)
    await Promise.resolve()
    await Promise.resolve()
    expect(openExternalSpy).not.toHaveBeenCalled()
    isolated.unmount()

    // With both providers mounted.
    let linkPolicy = { confirm: true, trustedDomains: [] as string[] }
    const { container } = render(() => (
      <UntrustedLinkConfirmProvider value={{ confirm: confirmLink, policy: () => linkPolicy }}>
        <MarkdownLocalLinkProvider value={localCtx}>
          <MermaidBlock
            source={FLOWCHART_SOURCE}
            sourceHtml={FLOWCHART_SOURCE_HTML}
            open={false}
            blockKey="m:links"
          />
        </MarkdownLocalLinkProvider>
      </UntrustedLinkConfirmProvider>
    ))
    await settleWorkerReplies()

    const stage = container.querySelector('[data-mermaid-block]') as HTMLElement
    const extNode = stage.querySelector(`[${DIAGRAM_LINK_ATTRIBUTE}="https://example.com/docs"]`)!
    const localNode = stage.querySelector(`[${DIAGRAM_LOCAL_LINK_ATTRIBUTE}="./docs/guide.md"]`)!
    expect(extNode.getAttribute('role')).toBe('link')
    expect(extNode.getAttribute('tabindex')).toBe('0')
    expect(localNode.getAttribute('role')).toBe('link')
    expect(localNode.getAttribute('tabindex')).toBe('0')

    // Delegated hover tooltip on SVG <g> link.
    vi.useFakeTimers()
    extNode.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: stage }))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('https://example.com/docs')
    vi.useRealTimers()
    dismissActiveTooltip()

    // Primary click on external link invokes confirmLink then openExternalUrl.
    fireEvent.click(extNode)
    await vi.waitFor(() => expect(confirmLink).toHaveBeenCalledTimes(1))
    expect(openExternalSpy).toHaveBeenCalledWith('https://example.com/docs')

    // Middle click (auxclick) activates external link too.
    extNode.dispatchEvent(new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))
    await vi.waitFor(() => expect(confirmLink).toHaveBeenCalledTimes(2))

    // Trusted domain opens directly without prompting.
    linkPolicy = { confirm: true, trustedDomains: ['example.com'] }
    openExternalSpy.mockClear()
    fireEvent.click(extNode)
    await vi.waitFor(() => expect(openExternalSpy).toHaveBeenCalledWith('https://example.com/docs'))
    expect(confirmLink).toHaveBeenCalledTimes(2)
    linkPolicy = { confirm: true, trustedDomains: [] }

    // Keyboard Enter and Space activate local link.
    fireEvent.keyDown(localNode, { key: 'Enter' })
    fireEvent.keyDown(localNode, { key: ' ' })
    expect(onLocalActivate).toHaveBeenCalledTimes(2)
    expect(onLocalActivate).toHaveBeenLastCalledWith('./docs/guide.md')

    // Active selection inside stage suppresses click activation.
    const textNode = localNode.querySelector('text')?.firstChild
    expect(textNode).not.toBeNull()
    const range = document.createRange()
    range.setStart(textNode!, 0)
    range.setEnd(textNode!, Math.min(2, textNode!.textContent?.length ?? 0))
    const sel = window.getSelection()!
    sel.removeAllRanges()
    sel.addRange(range)
    fireEvent.click(localNode)
    expect(onLocalActivate).toHaveBeenCalledTimes(2)
    sel.removeAllRanges()
  })

  it('respects premeasureMode, nonInteractive, disableLinkTooltips, and opens Expand Dialog inside a Portal dismissing on local link click', async () => {
    const onLocalActivate = vi.fn()
    const localCtx = makeLocalLinkContext({ onActivate: onLocalActivate })
    requestMermaidSvg(FLOWCHART_SOURCE)
    await settleWorkerReplies()

    // premeasureMode keeps an inert header with zero buttons and suppresses tooltips.
    const pre = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MermaidBlock
          source={FLOWCHART_SOURCE}
          sourceHtml={FLOWCHART_SOURCE_HTML}
          open={false}
          blockKey="m:pre"
          context={{ premeasureMode: true }}
        />
      </MarkdownLocalLinkProvider>
    ))
    expect(pre.container.querySelectorAll('button')).toHaveLength(0)
    expect(pre.container.querySelector('[tabindex]')).toBeNull()
    const preStage = pre.container.querySelector('[data-mermaid-block]') as HTMLElement
    const preExtNode = preStage.querySelector(`[${DIAGRAM_LINK_ATTRIBUTE}]`)!
    vi.useFakeTimers()
    preExtNode.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: preStage }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    vi.useRealTimers()
    pre.unmount()

    // nonInteractive omits header toolbar completely.
    const nonInt = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:nonint"
        nonInteractive
      />
    ))
    expect(nonInt.container.querySelector('[role="radiogroup"]')).toBeNull()
    expect(nonInt.container.querySelectorAll('button')).toHaveLength(0)
    nonInt.unmount()

    // disableLinkTooltips suppresses tooltips on hover while Expand opens Portal dialog.
    const { container } = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MermaidBlock
          source={FLOWCHART_SOURCE}
          sourceHtml={FLOWCHART_SOURCE_HTML}
          open={false}
          blockKey="m:expand"
          disableLinkTooltips
        />
      </MarkdownLocalLinkProvider>
    ))
    const stage = container.querySelector('[data-mermaid-block]') as HTMLElement
    const extNode = stage.querySelector(`[${DIAGRAM_LINK_ATTRIBUTE}]`)!
    vi.useFakeTimers()
    extNode.dispatchEvent(new PointerEvent('pointerover', { bubbles: true, pointerType: 'mouse', relatedTarget: stage }))
    vi.advanceTimersByTime(SHOW_DELAY_MS + 100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    vi.useRealTimers()

    // Open Expand dialog (mounted into document.body via <Portal>, outside `container`).
    fireEvent.click(container.querySelector('button[aria-label="Expand Diagram"]')!)
    const dialog = screen.getByTestId('mermaid-expand-dialog')
    expect(container.contains(dialog)).toBe(false)
    expect(dialog.querySelector('[data-panzoom-surface] [data-mermaid-block] svg')).not.toBeNull()

    // Clicking a local link inside the expanded dialog dismisses the dialog and activates the link.
    const dialogLocal = dialog.querySelector(`[${DIAGRAM_LOCAL_LINK_ATTRIBUTE}="./docs/guide.md"]`)!
    fireEvent.click(dialogLocal)
    expect(onLocalActivate).toHaveBeenCalledWith('./docs/guide.md')
    expect(screen.queryByTestId('mermaid-expand-dialog')).toBeNull()
  })

  it('resets expanded dialog state when okResult disappears and omits data-local-links-active when nonInteractive', async () => {
    const localCtx = makeLocalLinkContext()
    requestMermaidSvg(FLOWCHART_SOURCE)
    await settleWorkerReplies()

    // WRAPPERS-13: nonInteractive omits data-local-links-active on MermaidSvgStage.
    const nonInt = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <MermaidBlock
          source={FLOWCHART_SOURCE}
          sourceHtml={FLOWCHART_SOURCE_HTML}
          open={false}
          blockKey="m:nonint-links"
          nonInteractive
        />
      </MarkdownLocalLinkProvider>
    ))
    expect(nonInt.container.querySelector('[data-local-links-active]')).toBeNull()
    nonInt.unmount()

    // SCAN-16: opening Expand, transitioning to open=true (clearing okResult), and returning to open=false must NOT auto-reopen modal.
    const [open, setOpen] = createSignal(false)
    const { container } = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={open()}
        blockKey="m:reset-expand"
      />
    ))
    fireEvent.click(container.querySelector('button[aria-label="Expand Diagram"]')!)
    expect(screen.getByTestId('mermaid-expand-dialog')).not.toBeNull()

    setOpen(true)
    expect(screen.queryByTestId('mermaid-expand-dialog')).toBeNull()

    setOpen(false)
    expect(screen.queryByTestId('mermaid-expand-dialog')).toBeNull()
  })

  it('downloads from dialogSvgEl while expanded and falls back to inlineSvgEl after closing the dialog', async () => {
    const blobSpy = spyOnBlobDownloads('blob:mermaid-dialog-export-')
    const downloadSpy = vi.spyOn(mermaidExport, 'downloadMermaidSvg')

    const { container } = render(() => (
      <MermaidBlock
        source={FLOWCHART_SOURCE}
        sourceHtml={FLOWCHART_SOURCE_HTML}
        open={false}
        blockKey="m:dialog-download"
      />
    ))
    await settleWorkerReplies()

    const inlineSvg = container.querySelector('[data-mermaid-block] svg') as SVGSVGElement
    expect(inlineSvg).not.toBeNull()

    fireEvent.click(container.querySelector('button[aria-label="Expand Diagram"]')!)
    const dialog = screen.getByTestId('mermaid-expand-dialog')
    const dialogSvg = dialog.querySelector('[data-panzoom-surface] [data-mermaid-block] svg') as SVGSVGElement
    expect(dialogSvg).not.toBeNull()
    expect(dialogSvg).not.toBe(inlineSvg)

    vi.useFakeTimers()
    try {
      fireEvent.click(dialog.querySelector('button[aria-label="Download SVG"]')!)
      expect(downloadSpy).toHaveBeenCalledTimes(1)
      expect(downloadSpy.mock.calls[0]![0].svgEl).toBe(dialogSvg)
      expect(blobSpy.blobs).toHaveLength(1)
      expect(blobSpy.blobs[0]!.type).toBe('image/svg+xml;charset=utf-8')
      vi.advanceTimersByTime(1000)
    }
    finally {
      vi.useRealTimers()
    }
    expect(await blobSpy.blobs[0]!.text()).toContain('<svg')

    vi.useFakeTimers()
    try {
      fireEvent.click(dialog.querySelector('button[aria-label="Close"]')!)
      vi.advanceTimersByTime(motion.fast)
    }
    finally {
      vi.useRealTimers()
    }
    expect(screen.queryByTestId('mermaid-expand-dialog')).toBeNull()

    vi.useFakeTimers()
    try {
      fireEvent.click(container.querySelector('button[aria-label="Download SVG"]')!)
      expect(downloadSpy).toHaveBeenCalledTimes(2)
      expect(downloadSpy.mock.calls[1]![0].svgEl).toBe(inlineSvg)
      expect(blobSpy.blobs).toHaveLength(2)
      vi.advanceTimersByTime(1000)
    }
    finally {
      vi.useRealTimers()
    }
    expect(await blobSpy.blobs[1]!.text()).toContain('<svg')
  })

  it('scales tall inline diagrams to fit MAX_RICH_BLOCK_HEIGHT_PX without creating an inner scrollbar', async () => {
    const directory = dirname(fileURLToPath(import.meta.url))
    const cssSource = readFileSync(join(directory, 'MermaidBlock.css.ts'), 'utf8')
    const stageBlock = extractStyleCallBlock(cssSource, 'stage')
    expect(stageBlock).toContain(`overflow: 'hidden'`)
    expect(stageBlock).not.toContain(`overflow: 'auto'`)
    expect(stageBlock).toContain(`backgroundColor: 'var(--pele-bg)'`)

    const sharedStyles = readFileSync(join(directory, 'richMarkdownCard.css.ts'), 'utf8')
    const expandedBodyBlock = extractStyleCallBlock(sharedStyles, 'expandedBody')
    expect(expandedBodyBlock).toContain(`backgroundColor: 'var(--pele-bg)'`)

    const tallSource = [
      'flowchart TD',
      ...Array.from({ length: 14 }, (_, i) => `  N${i}[Step ${i}] --> N${i + 1}[Step ${i + 1}]`),
    ].join('\n')
    const { container } = render(() => (
      <MermaidBlock
        source={tallSource}
        sourceHtml={`<pre><code>${tallSource}</code></pre>`}
        open={false}
        blockKey="m:tall-fit"
      />
    ))
    await settleWorkerReplies()

    const svgEl = container.querySelector('[data-mermaid-block] svg') as SVGSVGElement
    expect(svgEl).not.toBeNull()
    expect(Number.parseFloat(svgEl.style.width)).toBeGreaterThan(0)
    expect(svgEl.style.height).toBe('auto')
    expect(svgEl.style.maxWidth).toBe('100%')
  })
})
