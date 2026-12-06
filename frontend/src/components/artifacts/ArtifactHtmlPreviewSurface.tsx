import type { HtmlPreviewAnchorHandle, HtmlPreviewProps } from './ArtifactHtmlPreview'
import type { PreviewDiagnostic } from '~/lib/artifactHtmlProtocol'
import type { readPreviewTree } from '~/lib/artifactHtmlValidation'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { createArtifactHtmlWorkerClient } from '~/lib/artifactHtmlWorkerClient'
import { decodeFragment, escapeCssSelector, scrollElementIntoViewWithClearance } from '~/lib/linkFragments'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { previewRegion } from './artifactHtmlPreview.css'
import { mountArtifactHtmlProjection } from './artifactHtmlProjection'
import { artifactScroll, artifactStack, artifactToolbar } from './artifacts.css'

type Tree = NonNullable<ReturnType<typeof readPreviewTree>>

let nextPreviewId = 0

const LOADING_ANCHOR_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'loading',
  scrollToId: () => false,
}

const FAILED_ANCHOR_HANDLE: HtmlPreviewAnchorHandle = {
  status: 'failed',
  scrollToId: () => false,
}

export function ArtifactHtmlPreviewSurface(props: HtmlPreviewProps) {
  const [mount, setMount] = createSignal<HTMLDivElement>()
  const [tree, setTree] = createSignal<Tree>()
  const [diagnostic, setDiagnostic] = createSignal<PreviewDiagnostic>()
  const [logs, setLogs] = createSignal<string[]>([])
  const [phase, setPhase] = createSignal<'initializing' | 'static' | 'starting' | 'running' | 'stopped'>('initializing')
  const [imageUnavailable, setImageUnavailable] = createSignal(false)
  const [restart, setRestart] = createSignal(0)
  const supportsActivePreview = !isTauriApp()
  const identity = `artifact-preview-${++nextPreviewId}`
  let generation = 0
  let client: ReturnType<typeof createArtifactHtmlWorkerClient> | undefined
  let projection: ReturnType<typeof mountArtifactHtmlProjection> | undefined

  onCleanup(() => {
    props.onAnchorHandle?.(LOADING_ANCHOR_HANDLE)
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
    props.onAnchorHandle?.(LOADING_ANCHOR_HANDLE)
    if (!props.visible || element === undefined)
      return
    if (bytes.length > MAX_ARTIFACT_MARKUP_BYTES) {
      setDiagnostic({ reason: 'This document exceeds the HTML preview size limit. Open Source or download the original.' })
      props.onAnchorHandle?.(FAILED_ANCHOR_HANDLE)
      return
    }
    let markup: string
    try {
      markup = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
    }
    catch {
      setDiagnostic({ reason: 'HTML preview requires UTF-8 text.' })
      props.onAnchorHandle?.(FAILED_ANCHOR_HANDLE)
      return
    }
    const shadow = element.shadowRoot ?? element.attachShadow({ mode: 'open' })
    function showTree(value: Tree) {
      projection?.dispose()
      projection = mountArtifactHtmlProjection(shadow, value, `${identity}-${generation}`, (id, event, input, checked) => client?.input(id, event, input, checked))
      setImageUnavailable(projection.imageUnavailable)
    }
    try {
      client = createArtifactHtmlWorkerClient(identity, ++generation, markup, prefersReducedMotion(), {
        onTree(value) {
          setTree(value)
          setDiagnostic(value.diagnostic)
          showTree(value)
          props.onAnchorHandle?.({
            status: 'ready',
            scrollToId(fragment: string, clearancePx = 0): boolean {
              const decoded = decodeFragment(fragment)
              if (!decoded)
                return false
              const el = shadow.querySelector<HTMLElement>(`[id="${escapeCssSelector(decoded)}"]`)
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
            props.onAnchorHandle?.(FAILED_ANCHOR_HANDLE)
          setDiagnostic(problem)
          setPhase('stopped')
        },
      })
    }
    catch {
      setDiagnostic({ reason: 'The isolated preview is unavailable on this surface.' })
      setPhase('stopped')
      props.onAnchorHandle?.(FAILED_ANCHOR_HANDLE)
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
      props.onAnchorHandle?.(LOADING_ANCHOR_HANDLE)
    })
  })

  const hasMotionOrScripts = createMemo(() => {
    const document = tree()
    return document !== undefined && (document.scripts || document.keyframes.length > 0
      || document.style.some(rule => rule.declarations.some(declaration => declaration.property.startsWith('transition-')))
      || document.nodes.some(node => node.declarations.some(declaration => declaration.property.startsWith('transition-'))))
  })

  const run = () => {
    const document = tree()
    if (!supportsActivePreview || phase() !== 'static' || !client || !projection || !document || diagnostic())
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
    || (supportsActivePreview && phase() === 'static' && !diagnostic() && hasMotionOrScripts())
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
      <div class={artifactToolbar}>
        <Show when={canControl()}>
          <button type="button" onClick={changePreview}>{actionLabel()}</button>
        </Show>
        <Show when={phase() === 'starting'}><span role="status">Starting isolated preview…</span></Show>
        <Show when={phase() === 'running'}><span role="status">Preview running.</span></Show>
      </div>
      <Show when={diagnostic()}>
        {problem => (
          <p role="status">
            {`${problem().line === undefined
              ? ''
              : `Line ${problem().line}: `}${problem().reason}`}
          </p>
        )}
      </Show>
      <Show when={imageUnavailable()}><p role="status">An embedded image exceeds the preview limits or could not be verified.</p></Show>
      <Show when={!supportsActivePreview && !diagnostic() && hasMotionOrScripts()}>
        <p role="status">This desktop build shows a static preview. Open the file in LeapMux in a supported browser to run it.</p>
      </Show>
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
