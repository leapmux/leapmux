import type { QuickJSHandle, QuickJSRuntime } from 'quickjs-emscripten'
import type { ParsedArtifactHtml } from './artifactHtmlParser'
import type { PreviewDiagnostic, PreviewRequest, PreviewRequestIdentity, PreviewResponse, ProjectionControlValue, ProjectionNode, ProjectionPatch } from './artifactHtmlProtocol'
import { getQuickJS } from 'quickjs-emscripten'
import { guestPrelude } from './artifactHtmlGuestPrelude'
import { allowBodyPatch, allowProjectionPatch, GUEST_PROTOCOL_CONFIG, HTML_PREVIEW_LIMITS, isControlProjectionTag, isGeometryAttribute, projectionUpdateTargets } from './artifactHtmlProtocol'

const timerIdPattern = /^[1-9]\d{0,9}$/u
const cleanDiagnostic = (value: string) => value.replaceAll(/[\r\n]+/gu, ' ').slice(0, HTML_PREVIEW_LIMITS.maxDiagnosticLength)
const inputNumber = /^-?(?:\d+(?:\.\d+)?|\.\d+)(?:e[+-]?\d+)?$/iu

function controlNumber(value: string | undefined): number | undefined {
  if (value === undefined || !inputNumber.test(value))
    return undefined
  const number = Number(value)
  return Number.isFinite(number)
    ? number
    : undefined
}

function fractionalDigits(value: number): number {
  const [mantissa = '', exponent = '0'] = String(value).split('e')
  const fraction = mantissa.split('.')[1] ?? ''
  return Math.max(0, fraction.length - Number(exponent))
}

function normalizeInputValue(node: ProjectionNode, raw: string): string {
  const attribute = (name: string) => node.attributes.find(item => item.name === name)?.value
  const numberAttribute = (name: string) => {
    const value = attribute(name)
    return typeof value === 'string'
      ? controlNumber(value.trim())
      : undefined
  }
  const type = attribute('type')
  if (type === 'number') {
    return controlNumber(raw) === undefined
      ? ''
      : raw
  }
  if (type !== 'range') {
    return type === 'checkbox'
      ? raw
      : raw.replaceAll(/[\r\n]/gu, '')
  }

  const minimum = numberAttribute('min')
  const min = minimum ?? 0
  const max = Math.max(min, numberAttribute('max') ?? 100)
  const desired = Math.max(min, Math.min(max, controlNumber(raw) ?? (min / 2 + max / 2)))
  const stepAttribute = attribute('step')
  if (typeof stepAttribute === 'string' && stepAttribute.toLowerCase() === 'any')
    return String(desired)

  const stepValue = numberAttribute('step') ?? 1
  const step = stepValue > 0
    ? stepValue
    : 1
  const base = minimum ?? numberAttribute('value') ?? 0
  const position = (desired - base) / step
  if (!Number.isFinite(position))
    return String(desired)
  const precision = Math.min(100, Math.max(fractionalDigits(step), fractionalDigits(base)))
  const atStep = (count: number) => Number((base + step * count).toFixed(precision))
  let nearest = atStep(Math.round(position))
  if (nearest > max)
    nearest = atStep(Math.floor(position))
  else if (nearest < min)
    nearest = atStep(Math.ceil(position))
  return String(nearest >= min && nearest <= max
    ? nearest
    : desired)
}

function collectSelectOptionValues(selectId: string, nodes: readonly ProjectionNode[]): Set<string> {
  const childrenByParent = new Map<string | null, ProjectionNode[]>()
  for (const node of nodes) {
    const siblings = childrenByParent.get(node.parentId) ?? []
    siblings.push(node)
    childrenByParent.set(node.parentId, siblings)
  }
  const textOf = (id: string): string => {
    let text = ''
    for (const child of childrenByParent.get(id) ?? []) {
      text += child.tag === '#text'
        ? (child.text ?? '')
        : textOf(child.id)
    }
    return text
  }
  const values = new Set<string>()
  const visit = (parentId: string) => {
    for (const child of childrenByParent.get(parentId) ?? []) {
      if (child.tag === 'option') {
        const attr = child.attributes.find(item => item.name === 'value')?.value
        values.add(typeof attr === 'string'
          ? attr
          : textOf(child.id).trim().replaceAll(/\s+/gu, ' '))
      }
      else if (child.tag === 'optgroup') {
        visit(child.id)
      }
    }
  }
  visit(selectId)
  return values
}

function normalizeControlValue(
  node: ProjectionNode,
  raw: string,
  selectOptionValues: ReadonlyMap<string, ReadonlySet<string>>,
): string {
  if (node.tag === 'textarea')
    return raw.replaceAll('\r\n', '\n').replaceAll('\r', '\n')
  if (node.tag === 'select') {
    const allowed = selectOptionValues.get(node.id)
    return allowed?.has(raw)
      ? raw
      : ''
  }
  return normalizeInputValue(node, raw)
}

type GuestRequest = Extract<PreviewRequest, { type: 'start' | 'input' | 'timer' | 'motion' }>

export async function createArtifactHtmlGuest(
  parsed: ParsedArtifactHtml,
  { now = () => performance.now(), controls = new Map() }: {
    now?: () => number
    controls?: ReadonlyMap<string, ProjectionControlValue>
  } = {},
) {
  const wasm = await getQuickJS()
  const runtime = wasm.newRuntime()
  runtime.setMemoryLimit(HTML_PREVIEW_LIMITS.heapBytes)
  runtime.setMaxStackSize(HTML_PREVIEW_LIMITS.stackBytes)
  let deadline = Infinity
  runtime.setInterruptHandler(() => now() > deadline)
  const vm = runtime.newContext()
  const { elements, geometry } = projectionUpdateTargets(parsed.nodes)
  const controlNodes = new Map(parsed.nodes.filter(node => isControlProjectionTag(node.tag)).map(node => [node.id, node]))
  const selectOptionValues = new Map(
    parsed.nodes
      .filter(node => node.tag === 'select')
      .map(node => [
        node.id,
        collectSelectOptionValues(node.id, parsed.nodes),
      ]),
  )
  const waitingTimers = new Set<string>()
  let operation: PreviewRequestIdentity | undefined
  let patches: ProjectionPatch[] = []
  let events: PreviewResponse[] = []
  let failure: PreviewDiagnostic | undefined
  let sourceLine: number | undefined
  let dispatch: QuickJSHandle | undefined
  let hasStarted = false
  let frameOrigin = 0

  function diagnostic(reason: string): void {
    failure ??= sourceLine === undefined
      ? { reason }
      : { line: sourceLine, reason }
  }

  function readGuestString(value: QuickJSHandle, maxLength: number): string | undefined {
    if (vm.typeof(value) !== 'string')
      return undefined
    // QuickJS holds the heap limit. The host caps the string before retaining it.
    const text = vm.getString(value)
    return text.length <= maxLength
      ? text
      : undefined
  }

  function output(frame: PreviewResponse): void {
    if (events.length >= HTML_PREVIEW_LIMITS.maxPatches) {
      diagnostic('The script produced too many updates in one operation.')
      return
    }
    events.push(frame)
  }

  const emit = vm.newFunction('emit', (op, id, attr, value) => {
    if (failure || !operation)
      return vm.false
    const kind = readGuestString(op, 16)
    if (kind === 'log') {
      const text = readGuestString(value, 512)
      if (text !== undefined)
        output({ ...operation, type: 'log', text })
      return vm.false
    }
    const nodeId = readGuestString(id, 8)
    const target = nodeId === undefined
      ? undefined
      : elements.get(nodeId)
    if (nodeId === undefined || target === undefined || patches.length >= HTML_PREVIEW_LIMITS.maxPatches) {
      diagnostic('The script exceeded the update limit or tried to update an unknown element.')
      return vm.false
    }
    if (kind === 'text') {
      const text = readGuestString(value, HTML_PREVIEW_LIMITS.stringLength)
      if (target.acceptsText && text !== undefined) {
        patches.push({ nodeId, text })
        return vm.true
      }
    }
    if (kind === 'input-value') {
      const controlNode = controlNodes.get(nodeId)
      const raw = readGuestString(value, HTML_PREVIEW_LIMITS.stringLength)
      if (controlNode !== undefined && raw !== undefined) {
        const normalized = normalizeControlValue(controlNode, raw, selectOptionValues)
        if (allowProjectionPatch(target.tag, 'value', normalized)) {
          patches.push({ nodeId, attribute: 'value', value: normalized })
          return vm.newString(normalized)
        }
      }
    }
    if (kind === 'attribute' || kind === 'remove-attribute') {
      const attribute = readGuestString(attr, 56)
      const maxLength = isGeometryAttribute(attribute)
        ? HTML_PREVIEW_LIMITS.svgGeometryLength
        : HTML_PREVIEW_LIMITS.stringLength
      const finalValue = kind === 'remove-attribute'
        ? null
        : vm.typeof(value) === 'boolean'
          ? vm.eq(value, vm.true)
          : readGuestString(value, maxLength)
      const allowed = target.isBody
        ? allowBodyPatch(attribute ?? '', finalValue ?? null)
        : allowProjectionPatch(target.tag, attribute ?? '', finalValue ?? null)
      if (attribute !== undefined && finalValue !== undefined && allowed) {
        if (!geometry.tryApply(nodeId, attribute, finalValue)) {
          diagnostic('The script exceeded the SVG geometry limit.')
          return vm.false
        }
        patches.push({ nodeId, attribute, value: finalValue })
        return vm.true
      }
    }
    diagnostic('The script requested a change outside the preview profile.')
    return vm.false
  })

  const schedule = vm.newFunction('schedule', (id, delay, animationFrame) => {
    if (failure || !operation)
      return
    const timerId = readGuestString(id, 10)
    const millis = vm.getNumber(delay)
    if (timerId === undefined || !timerIdPattern.test(timerId) || !Number.isFinite(millis) || waitingTimers.has(timerId)
      || waitingTimers.size >= HTML_PREVIEW_LIMITS.timers) {
      diagnostic('The script exceeded the timer limit or used an invalid delay.')
      return
    }
    const frame = vm.eq(animationFrame, vm.true)
    waitingTimers.add(timerId)
    output({
      ...operation,
      type: 'timerScheduled',
      timerId,
      delayMs: Math.min(60000, Math.max(0, Math.floor(millis))),
      frame,
    })
  })

  const cancel = vm.newFunction('cancel', (id) => {
    if (!operation)
      return
    const timerId = readGuestString(id, 10)
    if (timerId !== undefined && waitingTimers.delete(timerId))
      output({ ...operation, type: 'timerCancelled', timerId })
  })

  function disposition(error: QuickJSHandle): void {
    error.dispose()
    diagnostic(now() > deadline
      ? 'The script exceeded its execution time limit.'
      : 'The script failed in the isolated preview.')
  }

  function sendToGuest(argumentsList: readonly (string | number | boolean | undefined)[]) {
    if (!dispatch || failure)
      return
    const handles = argumentsList.map((argument) => {
      switch (typeof argument) {
        case 'number':
          return vm.newNumber(argument)
        case 'string':
          return vm.newString(argument)
        case 'boolean':
          return argument ? vm.true : vm.false
        default:
          return vm.undefined
      }
    })
    try {
      const answer = vm.callFunction(dispatch, vm.undefined, handles)
      if (answer.error)
        disposition(answer.error)
      else
        answer.value.dispose()
    }
    finally {
      for (const handle of handles)
        handle.dispose()
    }
  }

  function startGuest() {
    // The projection descriptor is JSON data. Guest source is evaluated by a
    // separate call after the host keeps the dispatch handle private.
    const setup = vm.evalCode(guestPrelude, 'preview-runtime.js', { type: 'global' })
    if (setup.error) {
      disposition(setup.error)
      return
    }
    const input = parsed.nodes.map(({ id, parentId, tag, attributes, text }) => ({
      id,
      parentId,
      tag,
      text,
      control: controls.get(id),
      attributes: attributes.filter(attribute => attribute.name !== 'src'),
    }))
    // Construct the JSON value through the realm's own JSON parser before any
    // the document script can replace it. The guest receives plain JSON values.
    const json = vm.evalCode(`JSON.parse(${JSON.stringify(JSON.stringify(input))})`, 'preview-projection.js', { type: 'global' })
    if (json.error) {
      setup.value.dispose()
      disposition(json.error)
      return
    }
    const guestConfig = vm.evalCode(`JSON.parse(${JSON.stringify(JSON.stringify(GUEST_PROTOCOL_CONFIG))})`, 'preview-protocol.js', { type: 'global' })
    if (guestConfig.error) {
      setup.value.dispose()
      json.value.dispose()
      disposition(guestConfig.error)
      return
    }
    const bodyAttrs = vm.evalCode(`JSON.parse(${JSON.stringify(JSON.stringify(parsed.bodyAttributes))})`, 'preview-body.js', { type: 'global' })
    if (bodyAttrs.error) {
      setup.value.dispose()
      json.value.dispose()
      guestConfig.value.dispose()
      disposition(bodyAttrs.error)
      return
    }
    const prepared = vm.callFunction(setup.value, vm.undefined, [
      json.value,
      emit,
      schedule,
      cancel,
      guestConfig.value,
      bodyAttrs.value,
    ])
    bodyAttrs.value.dispose()
    guestConfig.value.dispose()
    setup.value.dispose()
    json.value.dispose()
    if (prepared.error) {
      disposition(prepared.error)
      return
    }
    dispatch = prepared.value
    frameOrigin = now()
    deadline = frameOrigin + HTML_PREVIEW_LIMITS.sliceMs
    for (const script of parsed.scripts) {
      if (failure)
        break
      sourceLine = script.line
      const result = vm.evalCode(script.source, `artifact-line-${script.line}.js`, { type: 'global' })
      if (result.error)
        disposition(result.error)
      else
        result.value.dispose()
    }
  }

  function completeJobs(runtime: QuickJSRuntime) {
    if (failure)
      return
    const completed = runtime.executePendingJobs(HTML_PREVIEW_LIMITS.pendingJobs)
    if (completed.error) {
      disposition(completed.error)
      return
    }
    if (now() > deadline)
      diagnostic('The script exceeded its execution time limit.')
    else if (runtime.hasPendingJob())
      diagnostic('The script exceeded the pending job limit.')
  }

  function run(request: GuestRequest): PreviewResponse[] {
    operation = { previewId: request.previewId, runGeneration: request.runGeneration, requestId: request.requestId }
    geometry.beginBatch()
    patches = []
    events = []
    failure = undefined
    sourceLine = undefined
    // The host watchdog also covers initialization of the virtual document.
    // Charge scripts from the document and their jobs to the evaluation slice.
    deadline = request.type === 'start'
      ? Infinity
      : now() + HTML_PREVIEW_LIMITS.sliceMs
    switch (request.type) {
      case 'start':
        if (hasStarted) {
          diagnostic('Start a new preview to run the document again.')
        }
        else {
          hasStarted = true
          startGuest()
        }
        break
      case 'input':
        if (hasStarted) {
          sendToGuest([
            'input',
            request.nodeId,
            request.event,
            request.value,
            request.checked,
          ])
        }
        break
      case 'timer':
        if (hasStarted && waitingTimers.delete(request.timerId))
          sendToGuest(['timer', request.timerId, now() - frameOrigin])
        break
      case 'motion':
        // The host pauses timer dispatch without changing the guest timer queue.
        break
    }
    completeJobs(runtime)
    const problem = failure as PreviewDiagnostic | undefined
    const identity = operation
    operation = undefined
    deadline = Infinity
    if (problem) {
      return [
        {
          ...identity,
          type: 'failure',
          ...problem,
          reason: cleanDiagnostic(problem.reason),
        },
      ]
    }
    return [
      ...events,
      ...(patches.length === 0
        ? []
        : [
            { ...identity, type: 'patch' as const, ops: patches },
          ]),
      { ...identity, type: 'done' },
    ]
  }

  return {
    run,
    dispose() {
      dispatch?.dispose()
      cancel.dispose()
      schedule.dispose()
      emit.dispose()
      vm.dispose()
      runtime.dispose()
    },
  }
}
