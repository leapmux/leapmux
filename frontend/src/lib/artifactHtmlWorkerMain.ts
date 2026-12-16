import type { ParsedArtifactHtml } from './artifactHtmlParser'
import type { PreviewRequest, PreviewRequestIdentity, PreviewResponse, ProjectionControlValue, ProjectionNode } from './artifactHtmlProtocol'
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { isObject } from '~/lib/jsonPick'
import { parseArtifactHtml } from './artifactHtmlParser'
import { HTML_PREVIEW_LIMITS, isControlProjectionTag, isProjectionNodeID, matchesPreviewIdentity } from './artifactHtmlProtocol'

type PreviewGuest = Awaited<ReturnType<typeof import('./artifactHtmlGuest')['createArtifactHtmlGuest']>>

function parseRequest(value: unknown): PreviewRequest | undefined {
  if (!isObject(value) || typeof value.previewId !== 'string' || value.previewId.length > 80
    || typeof value.runGeneration !== 'number' || !Number.isSafeInteger(value.runGeneration) || value.runGeneration < 1
    || typeof value.requestId !== 'number' || !Number.isSafeInteger(value.requestId) || value.requestId < 1) {
    return undefined
  }
  const identity = { previewId: value.previewId, runGeneration: value.runGeneration, requestId: value.requestId }
  switch (value.type) {
    case 'init':
      if (typeof value.markup === 'string' && value.markup.length <= MAX_ARTIFACT_MARKUP_BYTES && typeof value.reducedMotion === 'boolean') {
        return {
          ...identity,
          type: value.type,
          markup: value.markup,
          reducedMotion: value.reducedMotion,
        }
      }
      break
    case 'start':
    case 'dispose':
      return { ...identity, type: value.type }
    case 'input':
      if (isProjectionNodeID(value.nodeId) && (value.event === 'click' || value.event === 'input' || value.event === 'change')
        && (value.value === undefined || (typeof value.value === 'string' && value.value.length <= HTML_PREVIEW_LIMITS.stringLength))
        && (value.checked === undefined || typeof value.checked === 'boolean')) {
        return {
          ...identity,
          type: value.type,
          nodeId: value.nodeId,
          event: value.event,
          value: value.value,
          checked: value.checked,
        }
      }
      break
    case 'timer':
      if (typeof value.timerId === 'string' && /^[1-9]\d{0,9}$/u.test(value.timerId))
        return { ...identity, type: value.type, timerId: value.timerId }
      break
    case 'motion':
      if (typeof value.reducedMotion === 'boolean')
        return { ...identity, type: value.type, reducedMotion: value.reducedMotion }
      break
  }
  return undefined
}

function readProjectionControlValues(value: unknown, nodes: readonly ProjectionNode[]): Map<string, ProjectionControlValue> | undefined {
  if (!Array.isArray(value) || value.length > HTML_PREVIEW_LIMITS.nodes)
    return undefined

  const controlIds = new Set(nodes.filter(node => isControlProjectionTag(node.tag)).map(node => node.id))
  if (value.length !== controlIds.size)
    return undefined

  const controls = new Map<string, ProjectionControlValue>()
  for (const control of value) {
    if (!isObject(control) || !isProjectionNodeID(control.nodeId) || !controlIds.delete(control.nodeId)
      || typeof control.value !== 'string' || control.value.length > HTML_PREVIEW_LIMITS.stringLength
      || typeof control.checked !== 'boolean') {
      return undefined
    }
    controls.set(control.nodeId, { nodeId: control.nodeId, value: control.value, checked: control.checked })
  }
  return controls
}

function servePreview(port: MessagePort, connection: PreviewRequestIdentity) {
  let lastRequestId = 0
  let parsed: ParsedArtifactHtml | undefined
  let guest: PreviewGuest | undefined
  let processing = false
  let ended = false
  const post = (response: PreviewResponse) => port.postMessage(response)
  function dispose() {
    ended = true
    guest = undefined
    port.close()
    // This Worker owns the interpreter. A guest failure can leave QuickJS
    // cleanup unable to run, so release the whole Worker after sending its result.
    globalThis.close()
  }
  async function accept(message: MessageEvent<unknown>) {
    if (ended || processing)
      return
    if (matchesPreviewIdentity(message.data, connection) && message.data.type === 'prepare') {
      if (parsed === undefined || guest !== undefined)
        return
      processing = true
      try {
        if (parsed.diagnostics.length > 0)
          throw new Error('The document uses features outside the active preview profile.')
        const controls = readProjectionControlValues(message.data.controls, parsed.nodes)
        if (controls === undefined)
          throw new Error('The preview returned invalid control values.')
        const { createArtifactHtmlGuest } = await import('./artifactHtmlGuest')
        guest = await createArtifactHtmlGuest(parsed, { controls })
        port.postMessage({ ...connection, type: 'prepared' })
      }
      catch {
        port.postMessage({ ...connection, type: 'preparationFailed' })
        dispose()
      }
      finally {
        processing = false
      }
      return
    }
    const request = parseRequest(message.data)
    if (request === undefined)
      return
    const { previewId, runGeneration, requestId } = request
    if (previewId !== connection.previewId || runGeneration !== connection.runGeneration
      || requestId !== lastRequestId + 1 || (lastRequestId === 0 && request.type !== 'init')) {
      return
    }
    if (request.type === 'dispose') {
      dispose()
      return
    }
    const identity = { previewId, runGeneration, requestId }
    lastRequestId = requestId
    processing = true
    try {
      if (request.type === 'init' && parsed === undefined) {
        parsed = parseArtifactHtml(request.markup)
        post({
          ...identity,
          type: 'tree',
          nodes: parsed.nodes,
          style: parsed.style,
          keyframes: parsed.keyframes,
          scripts: parsed.scripts.length > 0,
          ...(parsed.diagnostics.length > 0
            ? { diagnostics: parsed.diagnostics }
            : {}),
          ...(parsed.omittedDiagnostics > 0
            ? { omittedDiagnostics: parsed.omittedDiagnostics }
            : {}),
        })
        post({ ...identity, type: 'done' })
        return
      }
      if (request.type === 'init' || parsed === undefined)
        throw new Error('Preview initialization failed.')
      if (guest !== undefined) {
        const responses = guest.run(request)
        for (const response of responses)
          post(response)
        if (responses.at(-1)?.type === 'failure')
          dispose()
      }
      else if (request.type === 'motion') {
        post({ ...identity, type: 'done' })
      }
      else {
        throw new Error('Run the preview before interacting with its script.')
      }
    }
    catch {
      post({ ...identity, type: 'failure', reason: 'The isolated preview could not run this operation.' })
      dispose()
    }
    finally {
      processing = false
    }
  }
  port.addEventListener('message', event => void accept(event))
  port.start()
}

globalThis.addEventListener('message', (event: MessageEvent<unknown>) => {
  const control = event.data
  const port = event.ports[0]
  if (!isObject(control) || control.type !== 'connect-artifact-preview' || typeof control.previewId !== 'string'
    || typeof control.runGeneration !== 'number' || !Number.isSafeInteger(control.runGeneration) || !port) {
    return
  }
  const connection = { previewId: control.previewId, runGeneration: control.runGeneration, requestId: 0 }
  servePreview(port, connection)
  port.postMessage({ ...connection, type: 'ready' })
}, { once: true })
