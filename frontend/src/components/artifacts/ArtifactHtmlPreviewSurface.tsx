import type { HtmlPreviewAnchorHandle, HtmlPreviewProps } from './ArtifactHtmlPreview'
import type { PreviewDiagnostic } from '~/lib/artifactHtmlProtocol'
import type { readPreviewTree } from '~/lib/artifactHtmlValidation'
import { batch, createEffect, createSignal, For, onCleanup, Show, untrack } from 'solid-js'
import { useMarkdownLocalLinks } from '~/components/chat/markdownLocalLinks'
import { useRenderReadiness } from '~/components/chat/renderReadiness'
import { useUntrustedLinkConfirm } from '~/components/common/untrustedLinkConfirm'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { hasBlockingDiagnostic } from '~/lib/artifactHtmlProtocol'
import { createArtifactHtmlWorkerClient } from '~/lib/artifactHtmlWorkerClient'
import { escapeCssSelector, scrollElementIntoViewWithClearance } from '~/lib/linkFragments'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { FAILED_HTML_PREVIEW_ANCHOR_HANDLE, LOADING_HTML_PREVIEW_ANCHOR_HANDLE } from './ArtifactHtmlPreview'
import { diagnosticList, diagnosticOverflow, diagnosticPanel, diagnosticText, diagnosticToggle, previewRegion } from './artifactHtmlPreview.css'
import { mountArtifactHtmlProjection } from './artifactHtmlProjection'
import { artifactActionOutline, artifactActionPrimary, artifactScroll, artifactStack, artifactToolbar } from './artifacts.css'

type Tree = NonNullable<ReturnType<typeof readPreviewTree>>

interface DiagnosticState {
  items: readonly PreviewDiagnostic[]
  omitted: number
  expanded: boolean
}

const emptyDiagnosticState: DiagnosticState = { items: [], omitted: 0, expanded: false }

let nextPreviewId = 0

function formatDiagnostic(problem: PreviewDiagnostic): string {
  return `${problem.line === undefined
    ? ''
    : `Line ${problem.line}: `}${problem.reason}`
}

export function ArtifactHtmlPreviewSurface(props: HtmlPreviewProps) {
  const [mount, setMount] = createSignal<HTMLDivElement>()
  const [tree, setTree] = createSignal<Tree>()
  const [diagnosticState, setDiagnosticState] = createSignal<DiagnosticState>(emptyDiagnosticState)
  const [logs, setLogs] = createSignal<string[]>([])
  const [phase, setPhase] = createSignal<'initializing' | 'static' | 'starting' | 'running' | 'stopped'>('initializing')
  const [imageUnavailable, setImageUnavailable] = createSignal(false)
  const [imageLayoutPending, setImageLayoutPending] = createSignal(false)
  useRenderReadiness(() => ({ readiness: props.readiness }), imageLayoutPending)
  const [restart, setRestart] = createSignal(0)
  const localLinks = useMarkdownLocalLinks()
  const confirmLink = useUntrustedLinkConfirm()
  const identity = `artifact-preview-${++nextPreviewId}`
  const diagnosticListId = `${identity}-diagnostics`
  const resetDiagnostics = (items: readonly PreviewDiagnostic[] = [], omitted = 0) => {
    setDiagnosticState(items.length === 0
      ? emptyDiagnosticState
      : {
          items: items.toSorted((a, b) => Number(!!a.warning) - Number(!!b.warning)),
          omitted,
          expanded: false,
        })
  }
  let generation = 0
  let client: ReturnType<typeof createArtifactHtmlWorkerClient> | undefined
  let projection: ReturnType<typeof mountArtifactHtmlProjection> | undefined

  // Read `props.onAnchorHandle` untracked so callback reference changes never tear down the worker.
  const emitAnchorHandle = (handle: HtmlPreviewAnchorHandle) => {
    untrack(() => props.onAnchorHandle)?.(handle)
  }

  let clearImageLayout: (() => void) | undefined
  const disposeProjection = () => {
    clearImageLayout?.()
    clearImageLayout = undefined
    projection?.dispose()
    projection = undefined
  }

  onCleanup(() => {
    disposeProjection()
    emitAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
  })

  createEffect(() => {
    const bytes = props.bytes
    const element = mount()
    restart()
    setTree(undefined)
    resetDiagnostics()
    setLogs([])
    setImageUnavailable(false)
    setPhase('initializing')
    emitAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
    if (!props.visible || element === undefined) {
      disposeProjection()
      return
    }
    if (bytes.length > MAX_ARTIFACT_MARKUP_BYTES) {
      disposeProjection()
      resetDiagnostics([
        { reason: 'This document exceeds the HTML preview size limit. Open Source or download the original.' },
      ])
      emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    const filePreview = props.filePreview
    let markup: string
    try {
      markup = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
    }
    catch {
      disposeProjection()
      resetDiagnostics([
        { reason: 'HTML preview requires UTF-8 text.' },
      ])
      emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    const shadow = element.shadowRoot ?? element.attachShadow({ mode: 'open' })
    const query = globalThis.matchMedia?.('(prefers-reduced-motion: reduce)')
    const isReducedMotion = () => query?.matches ?? prefersReducedMotion()
    function showTree(value: Tree) {
      disposeProjection()
      projection = mountArtifactHtmlProjection(
        shadow,
        value,
        `${identity}-${generation}`,
        (id, event, input, checked) => client?.input(id, event, input, checked),
        {
          confirmExternal: confirmLink,
          localLinks: untrack(() => localLinks),
          reducedMotion: isReducedMotion(),
          onFragmentNavigation: () => props.onFragmentNavigation?.(),
        },
      )
      setImageUnavailable(projection.imageUnavailable)
      const notify = untrack(() => props.onStaticMount)
      if (!notify && !untrack(() => props.readiness))
        return
      const images = new Set(shadow.querySelectorAll<HTMLImageElement>('img[src]'))
      const listeners = new AbortController()
      const settled = (event: Event) => {
        if (!images.delete(event.currentTarget as HTMLImageElement) || images.size)
          return
        listeners.abort()
        setImageLayoutPending(false)
        notify?.(element)
      }
      clearImageLayout = () => {
        listeners.abort()
        setImageLayoutPending(false)
        notify?.(undefined)
      }
      for (const image of images) {
        image.addEventListener('load', settled, { signal: listeners.signal })
        image.addEventListener('error', settled, { signal: listeners.signal })
        if (image.complete)
          images.delete(image)
      }
      setImageLayoutPending(images.size > 0)
      if (!images.size) {
        listeners.abort()
        notify?.(element)
      }
    }
    if (filePreview?.retired) {
      if (filePreview.staticTree)
        showTree(filePreview.staticTree)
      else
        disposeProjection()
      return
    }
    try {
      client = createArtifactHtmlWorkerClient(identity, ++generation, markup, isReducedMotion(), {
        onTree(value) {
          if (filePreview)
            filePreview.staticTree = value
          batch(() => {
            showTree(value)
            setTree(value)
            resetDiagnostics(value.diagnostics?.items ?? [], value.diagnostics?.omitted ?? 0)
          })
          emitAnchorHandle({
            status: 'ready',
            scrollToId(fragment: string, clearancePx = 0): boolean {
              if (!fragment)
                return false
              const el = shadow.querySelector<HTMLElement>(`[id="${escapeCssSelector(fragment)}"]`)
              if (!el || !el.isConnected)
                return false
              scrollElementIntoViewWithClearance(el, clearancePx)
              return true
            },
          })
        },
        onPatches: patches => projection?.patch(patches),
        onLog: lines => setLogs(existing => [
          ...existing,
          ...lines,
        ].slice(-16)),
        onReady: () => setPhase('static'),
        onStarted() {
          projection?.setPreparing(false)
          setPhase('running')
          projection?.setRunning(true)
        },
        onFailure(problem) {
          batch(() => {
            const previous = tree()
            if (previous) {
              showTree(previous)
            }
            else {
              disposeProjection()
              emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
            }
            resetDiagnostics([problem])
            setPhase('stopped')
          })
        },
      })
    }
    catch {
      disposeProjection()
      batch(() => {
        resetDiagnostics([
          { reason: 'The isolated preview is unavailable on this surface.' },
        ])
        setPhase('stopped')
      })
      emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
    }
    const updateMotion = () => {
      const reduced = isReducedMotion()
      projection?.setReducedMotion(reduced)
      client?.motion(reduced)
    }
    query?.addEventListener('change', updateMotion)
    onCleanup(() => {
      query?.removeEventListener('change', updateMotion)
      client?.dispose()
      client = undefined
    })
  })

  createEffect(() => {
    void tree()
    void localLinks?.workerId
    void localLinks?.baseDir
    void localLinks?.workingDir
    void localLinks?.homeDir
    void localLinks?.flavor
    projection?.syncLocalLinks(localLinks)
  })

  const firstDiagnostic = () => diagnosticState().items[0]
  const extraDiagnosticCount = () => Math.max(0, diagnosticState().items.length - 1 + diagnosticState().omitted)

  const canRun = () => !props.filePreview?.retired && phase() === 'static' && tree()?.scripts === true && !hasBlockingDiagnostic(diagnosticState().items)
  const run = () => {
    if (!canRun() || !client || !projection)
      return
    setPhase('starting')
    projection.setPreparing(true)
    client.start(projection.controlValues())
  }
  const canControl = () => phase() === 'starting' || phase() === 'running' || phase() === 'stopped'
    || canRun()
  const actionLabel = () => {
    switch (phase()) {
      case 'starting':
      case 'running':
        return 'Stop preview'
      case 'stopped':
        return 'Reset preview'
      default:
        return 'Run preview'
    }
  }
  const changePreview = () => {
    if (phase() === 'static')
      run()
    else
      setRestart(value => value + 1)
  }

  return (
    <div class={artifactStack}>
      <Show when={canControl() || phase() === 'starting' || phase() === 'running'}>
        <div class={artifactToolbar}>
          <Show when={canControl()}>
            <button
              type="button"
              class={phase() === 'static'
                ? artifactActionPrimary
                : artifactActionOutline}
              onClick={changePreview}
            >
              {actionLabel()}
            </button>
          </Show>
          <Show when={phase() === 'starting'}><span role="status">Starting isolated preview…</span></Show>
          <Show when={phase() === 'running'}><span role="status">Preview running.</span></Show>
        </div>
      </Show>
      <Show when={firstDiagnostic()}>
        {problem => (
          <div class={diagnosticPanel} data-testid="artifact-html-diagnostic">
            <div class={artifactToolbar}>
              <span class={diagnosticText} role="status">
                {problem().warning && 'Preview may look different. '}
                {formatDiagnostic(problem())}
              </span>
              <Show when={extraDiagnosticCount() > 0}>
                <button
                  type="button"
                  class={diagnosticToggle}
                  data-testid="artifact-html-diagnostic-toggle"
                  aria-expanded={diagnosticState().expanded}
                  aria-controls={diagnosticState().expanded
                    ? diagnosticListId
                    : undefined}
                  onClick={() => setDiagnosticState(state => ({ ...state, expanded: !state.expanded }))}
                >
                  {diagnosticState().expanded
                    ? `Hide ${extraDiagnosticCount()} more`
                    : `(+${extraDiagnosticCount()} more)`}
                </button>
              </Show>
              <Show when={props.onOpenInOfflineBrowserTab}>
                {open => (
                  <button
                    type="button"
                    class={artifactActionOutline}
                    data-testid="artifact-html-open-offline-browser"
                    onClick={() => open()()}
                  >
                    Open in offline Browser tab
                  </button>
                )}
              </Show>
            </div>
            <Show when={diagnosticState().expanded && extraDiagnosticCount() > 0}>
              <ul id={diagnosticListId} class={diagnosticList} data-testid="artifact-html-diagnostic-list">
                <For each={diagnosticState().items.slice(1)}>
                  {item => (
                    <li class={diagnosticText}>
                      {item.warning && 'Warning. '}
                      {formatDiagnostic(item)}
                    </li>
                  )}
                </For>
                <Show when={diagnosticState().omitted > 0}>
                  <li class={diagnosticOverflow}>
                    {`… and ${diagnosticState().omitted} more.`}
                  </li>
                </Show>
              </ul>
            </Show>
          </div>
        )}
      </Show>
      <Show when={imageUnavailable()}><p role="status">An embedded image exceeds the preview limits or could not be verified.</p></Show>
      <div ref={setMount} class={previewRegion} role="region" aria-label="HTML preview" tabIndex={0} />
      <Show when={logs().length > 0}>
        <details>
          <summary>Preview output</summary>
          <pre class={artifactScroll}>{logs().join('\n')}</pre>
        </details>
      </Show>
    </div>
  )
}
