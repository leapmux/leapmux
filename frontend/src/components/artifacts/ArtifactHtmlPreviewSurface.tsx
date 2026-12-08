import type { HtmlPreviewAnchorHandle, HtmlPreviewProps } from './ArtifactHtmlPreview'
import type { PreviewDiagnostic } from '~/lib/artifactHtmlProtocol'
import type { readPreviewTree } from '~/lib/artifactHtmlValidation'
import { createEffect, createMemo, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { useMarkdownLocalLinks } from '~/components/chat/markdownLocalLinks'
import { useUntrustedLinkConfirm } from '~/components/common/untrustedLinkConfirm'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { createArtifactHtmlWorkerClient } from '~/lib/artifactHtmlWorkerClient'
import { escapeCssSelector, scrollElementIntoViewWithClearance } from '~/lib/linkFragments'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { FAILED_HTML_PREVIEW_ANCHOR_HANDLE, LOADING_HTML_PREVIEW_ANCHOR_HANDLE } from './ArtifactHtmlPreview'
import { previewRegion } from './artifactHtmlPreview.css'
import { mountArtifactHtmlProjection } from './artifactHtmlProjection'
import { artifactActionOutline, artifactActionPrimary, artifactScroll, artifactStack, artifactToolbar } from './artifacts.css'

type Tree = NonNullable<ReturnType<typeof readPreviewTree>>

let nextPreviewId = 0

export function ArtifactHtmlPreviewSurface(props: HtmlPreviewProps) {
  const [mount, setMount] = createSignal<HTMLDivElement>()
  const [tree, setTree] = createSignal<Tree>()
  const [diagnostic, setDiagnostic] = createSignal<PreviewDiagnostic>()
  const [logs, setLogs] = createSignal<string[]>([])
  const [phase, setPhase] = createSignal<'initializing' | 'static' | 'starting' | 'running' | 'stopped'>('initializing')
  const [imageUnavailable, setImageUnavailable] = createSignal(false)
  const [restart, setRestart] = createSignal(0)
  const localLinks = useMarkdownLocalLinks()
  const confirmLink = useUntrustedLinkConfirm()
  const identity = `artifact-preview-${++nextPreviewId}`
  let generation = 0
  let client: ReturnType<typeof createArtifactHtmlWorkerClient> | undefined
  let projection: ReturnType<typeof mountArtifactHtmlProjection> | undefined

  // Read `props.onAnchorHandle` untracked so callback reference changes never tear down the worker.
  const emitAnchorHandle = (handle: HtmlPreviewAnchorHandle) => {
    untrack(() => props.onAnchorHandle)?.(handle)
  }

  onCleanup(() => {
    emitAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
  })

  createEffect(() => {
    const bytes = props.bytes
    const element = mount()
    restart()
    setTree(undefined)
    setDiagnostic(undefined)
    setLogs([])
    setImageUnavailable(false)
    setPhase('initializing')
    emitAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
    if (!props.visible || element === undefined)
      return
    if (bytes.length > MAX_ARTIFACT_MARKUP_BYTES) {
      setDiagnostic({ reason: 'This document exceeds the HTML preview size limit. Open Source or download the original.' })
      emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    let markup: string
    try {
      markup = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
    }
    catch {
      setDiagnostic({ reason: 'HTML preview requires UTF-8 text.' })
      emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
      return
    }
    const shadow = element.shadowRoot ?? element.attachShadow({ mode: 'open' })
    function showTree(value: Tree) {
      projection?.dispose()
      projection = mountArtifactHtmlProjection(
        shadow,
        value,
        `${identity}-${generation}`,
        (id, event, input, checked) => client?.input(id, event, input, checked),
        {
          confirmExternal: confirmLink,
          localLinks: untrack(() => localLinks),
        },
      )
      setImageUnavailable(projection.imageUnavailable)
    }
    try {
      client = createArtifactHtmlWorkerClient(identity, ++generation, markup, prefersReducedMotion(), {
        onTree(value) {
          setTree(value)
          setDiagnostic(value.diagnostic)
          showTree(value)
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
          projection?.setMotion(true, prefersReducedMotion())
        },
        onFailure(problem) {
          const previous = tree()
          if (previous)
            showTree(previous)
          else
            emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
          setDiagnostic(problem)
          setPhase('stopped')
        },
      })
    }
    catch {
      setDiagnostic({ reason: 'The isolated preview is unavailable on this surface.' })
      setPhase('stopped')
      emitAnchorHandle(FAILED_HTML_PREVIEW_ANCHOR_HANDLE)
    }
    const query = globalThis.matchMedia?.('(prefers-reduced-motion: reduce)')
    const updateMotion = () => {
      const reduced = query?.matches ?? prefersReducedMotion()
      projection?.setMotion(phase() === 'running', reduced)
      client?.motion(reduced)
    }
    query?.addEventListener('change', updateMotion)
    onCleanup(() => {
      query?.removeEventListener('change', updateMotion)
      client?.dispose()
      client = undefined
      projection?.dispose()
      projection = undefined
      emitAnchorHandle(LOADING_HTML_PREVIEW_ANCHOR_HANDLE)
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

  const hasMotionOrScripts = createMemo(() => {
    const document = tree()
    const isMotion = (property: string) => property === 'transition'
      || property.startsWith('transition-')
      || property === 'animation'
      || property.startsWith('animation-')
    return document !== undefined && (document.scripts || document.keyframes.length > 0
      || document.style.some(rule => rule.declarations.some(declaration => isMotion(declaration.property)))
      || document.nodes.some(node => node.declarations.some(declaration => isMotion(declaration.property))))
  })

  const run = () => {
    const document = tree()
    if (phase() !== 'static' || !client || !projection || !document || diagnostic())
      return
    if (document.scripts) {
      setPhase('starting')
      projection.setPreparing(true)
      client.start(projection.controlValues())
    }
    else if (hasMotionOrScripts()) {
      setPhase('running')
      projection?.setMotion(true, prefersReducedMotion())
    }
  }
  const canControl = () => phase() === 'starting' || phase() === 'running' || phase() === 'stopped'
    || (phase() === 'static' && !diagnostic() && hasMotionOrScripts())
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
      <Show when={diagnostic()}>
        {problem => (
          <div class={artifactToolbar} role="status" data-testid="artifact-html-diagnostic">
            <span>
              {`${problem().line === undefined
                ? ''
                : `Line ${problem().line}: `}${problem().reason}`}
            </span>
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
