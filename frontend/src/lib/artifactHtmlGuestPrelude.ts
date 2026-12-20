/** QuickJS runs this before the document scripts. The host retains the returned dispatch function. */
export const guestPrelude = String.raw`
(input, emit, schedule, cancel, config, bodyAttrs) => {
  'use strict'
  const nodes = new Map(input.map(node => [node.id, node]))
  const bodyNode = { id: config.bodyNodeId, parentId: null, tag: 'body', attributes: Array.isArray(bodyAttrs) ? bodyAttrs : [] }
  const elements = new Map()
  const byId = new Map()
  const listeners = new Map()
  const timers = new Map()
  let nextTimer = 0
  const boolAttrs = new Set(config.boolAttrs)
  const safeAttrNames = new Set(config.safeAttrNames)
  const controlTags = new Set(config.controlTags)
  const dataAttrRe = new RegExp(config.dataAttrRe.source, config.dataAttrRe.flags)
  const identRe = new RegExp(config.identRe.source, config.identRe.flags)
  const tagRe = new RegExp(config.tagRe.source, config.tagRe.flags)
  const attrSelRe = new RegExp(config.attrSelRe.source, config.attrSelRe.flags)
  const maxSelectorLength = config.maxSelectorLength
  const maxSelectorSegments = config.maxSelectorSegments
  const maxCompoundTokens = config.maxCompoundTokens
  const maxQueryMatches = config.maxQueryMatches
  const read = (node, name) => node.attributes.find(attr => attr.name === name)?.value
  const store = (node, name, value) => {
    const existing = node.attributes.find(attr => attr.name === name)
    if (existing) existing.value = value
    else node.attributes.push({ name, value })
  }
  const removeStored = (node, name) => {
    const idx = node.attributes.findIndex(attr => attr.name === name)
    if (idx !== -1) node.attributes.splice(idx, 1)
  }
  const write = (node, name, value) => {
    if (controlTags.has(node.tag) && name === 'value') {
      const applied = emit('input-value', node.id, name, value)
      if (typeof applied === 'string') (node.control ??= {}).value = applied
    } else if (emit('attribute', node.id, name, value)) {
      if (node.tag === 'input' && name === 'checked') (node.control ??= {}).checked = value
      else store(node, name, value)
    }
  }
  const removeAttr = (node, name) => {
    if (emit('remove-attribute', node.id, name, '')) {
      if (node.tag === 'input' && name === 'checked') (node.control ??= {}).checked = false
      else removeStored(node, name)
    }
  }
  const children = new Map()
  const elementChildren = new Map()
  const prevElementSibling = new Map()
  for (const node of input) {
    const siblings = children.get(node.parentId) || []
    siblings.push(node.id)
    children.set(node.parentId, siblings)
    if (node.tag !== '#text') {
      const elSiblings = elementChildren.get(node.parentId) || []
      if (elSiblings.length > 0) prevElementSibling.set(node.id, elSiblings[elSiblings.length - 1])
      elSiblings.push(node.id)
      elementChildren.set(node.parentId, elSiblings)
    }
  }
  function nodeText(id) {
    const node = nodes.get(id)
    if (node.text !== undefined) return node.text
    let result = ''
    for (const child of children.get(id) || []) result += nodeText(child)
    return result
  }
  function defaultSelectValue(selectId) {
    const options = []
    const visit = (parentId) => {
      for (const childId of elementChildren.get(parentId) || []) {
        const child = nodes.get(childId)
        if (!child) continue
        if (child.tag === 'option') options.push(child)
        else if (child.tag === 'optgroup') visit(child.id)
      }
    }
    visit(selectId)
    const valueOf = (opt) => {
      const attr = read(opt, 'value')
      return typeof attr === 'string' ? attr : nodeText(opt.id).trim().replace(/\s+/g, ' ')
    }
    let chosen = null
    for (const opt of options) {
      if (read(opt, 'selected')) chosen = opt
    }
    if (chosen) return valueOf(chosen)
    const firstEnabled = options.find(opt => !read(opt, 'disabled')) || options[0]
    return firstEnabled ? valueOf(firstEnabled) : ''
  }
  function parseCompound(segment) {
    const tokens = []
    let i = 0
    while (i < segment.length) {
      const ch = segment[i]
      if (ch === '.' || ch === '#') {
        let end = i + 1
        while (end < segment.length && /[\w-]/.test(segment[end])) end++
        if (end === i + 1) return null
        const name = segment.slice(i + 1, end)
        if (!identRe.test(name)) return null
        tokens.push({ kind: ch, name })
        i = end
      } else if (ch === '[') {
        const close = segment.indexOf(']', i + 1)
        if (close === -1) return null
        const raw = segment.slice(i, close + 1)
        const m = attrSelRe.exec(raw)
        if (!m) return null
        const attrName = m[1].toLowerCase()
        if (!safeAttrNames.has(attrName) && !dataAttrRe.test(attrName)) return null
        const hasVal = m[2] !== undefined || m[3] !== undefined || m[4] !== undefined
        const attrVal = m[2] ?? m[3] ?? m[4] ?? null
        tokens.push({ kind: '[', name: attrName, hasVal, val: attrVal })
        i = close + 1
      } else if (i === 0) {
        let end = i
        while (end < segment.length && (segment[end] === '*' || /[a-z0-9-]/i.test(segment[end]))) end++
        if (end === i) return null
        const tag = segment.slice(i, end)
        if (!tagRe.test(tag)) return null
        tokens.push({ kind: 'tag', name: tag.toLowerCase() })
        i = end
      } else {
        return null
      }
    }
    return tokens.length > 0 && tokens.length <= maxCompoundTokens ? tokens : null
  }
  function parseQuery(selector) {
    const raw = String(selector).trim().replace(/\s*([>+~])\s*/g, ' $1 ').replace(/\s+/g, ' ')
    if (!raw || raw.length > maxSelectorLength) throw new TypeError('Unsupported selector')
    const parts = []
    let current = ''
    let bracket = 0
    let quote = ''
    for (let i = 0; i < raw.length; i++) {
      const ch = raw[i]
      if (quote) {
        current += ch
        if (ch === quote) quote = ''
        continue
      }
      if (ch === '"' || ch === "'") { quote = ch; current += ch; continue }
      if (ch === '[') bracket++
      else if (ch === ']') bracket--
      if (bracket < 0) throw new TypeError('Unsupported selector')
      if (bracket === 0 && ch === ' ') {
        if (current) { parts.push(current); current = '' }
        continue
      }
      current += ch
    }
    if (quote || bracket !== 0) throw new TypeError('Unsupported selector')
    if (current) parts.push(current)
    const parsed = []
    let segments = 0
    let expectSegment = true
    for (const part of parts) {
      if (part === '>' || part === '+' || part === '~') {
        if (expectSegment) throw new TypeError('Unsupported selector')
        parsed.push(part)
        expectSegment = true
        continue
      }
      const compound = parseCompound(part)
      if (!compound) throw new TypeError('Unsupported selector')
      parsed.push(compound)
      segments++
      if (segments > maxSelectorSegments) throw new TypeError('Unsupported selector')
      expectSegment = false
    }
    if (expectSegment || segments === 0) throw new TypeError('Unsupported selector')
    return parsed
  }
  function matchesCompound(node, tokens) {
    for (const token of tokens) {
      if (token.kind === 'tag') {
        if (token.name !== '*' && node.tag.toLowerCase() !== token.name) return false
      } else if (token.kind === '#') {
        if (read(node, 'id') !== token.name) return false
      } else if (token.kind === '.') {
        if (!(read(node, 'class') || '').split(' ').includes(token.name)) return false
      } else if (token.kind === '[') {
        const current = token.name === 'checked' && node.tag === 'input'
          ? (node.control?.checked ?? !!read(node, 'checked'))
          : read(node, token.name)
        if (current === undefined || current === false) return false
        if (token.hasVal && String(current === true ? '' : current) !== token.val) return false
      }
    }
    return true
  }
  const parentOf = node => nodes.get(node.parentId)
  const prevSiblingOf = node => nodes.get(prevElementSibling.get(node.id))
  function createMatcher(parsed) {
    if (parsed.length === 1) {
      const only = parsed[0]
      return node => Boolean(node) && matchesCompound(node, only)
    }
    const stageMemo = Array.from({ length: parsed.length }, () => new Map())
    const ancestorMemo = Array.from({ length: parsed.length }, () => new Map())
    const siblingMemo = Array.from({ length: parsed.length }, () => new Map())
    function hasChainMatch(startNode, index, step, cache) {
      const trail = []
      let current = startNode
      let found = false
      while (current) {
        const cached = cache.get(current.id)
        if (cached !== undefined) { found = cached; break }
        if (matchStage(current, index)) { found = true; trail.push(current.id); break }
        trail.push(current.id)
        current = step(current)
      }
      for (const id of trail) cache.set(id, found)
      return found
    }
    function matchStage(node, index) {
      if (!node) return false
      const cache = stageMemo[index]
      const cached = cache.get(node.id)
      if (cached !== undefined) return cached
      let matched = false
      if (matchesCompound(node, parsed[index])) {
        if (index === 0) {
          matched = true
        } else {
          const prev = parsed[index - 1]
          if (prev === '>') matched = matchStage(parentOf(node), index - 2)
          else if (prev === '+') matched = matchStage(prevSiblingOf(node), index - 2)
          else if (prev === '~') matched = hasChainMatch(prevSiblingOf(node), index - 2, prevSiblingOf, siblingMemo[index - 2])
          else matched = hasChainMatch(parentOf(node), index - 1, parentOf, ancestorMemo[index - 1])
        }
      }
      cache.set(node.id, matched)
      return matched
    }
    const lastIndex = parsed.length - 1
    return node => matchStage(node, lastIndex)
  }
  function queryNodes(selector, scopeId, firstOnly) {
    const match = createMatcher(parseQuery(selector))
    const found = []
    // Visit descendants in document order. The matcher can still inspect
    // ancestors outside the query scope. The parser limits the tree depth.
    function visit(parentId) {
      const childIds = elementChildren.get(parentId)
      if (!childIds) return false
      for (const id of childIds) {
        const candidate = nodes.get(id)
        if (match(candidate)) {
          found.push(element(candidate))
          if (firstOnly || found.length >= maxQueryMatches) return true
        }
        if (visit(id)) return true
      }
      return false
    }
    visit(scopeId)
    return firstOnly ? (found[0] || null) : found
  }
  const eventNames = new Set(['click', 'input', 'change'])
  function addListener(targetKey, event, callback) {
    if (!eventNames.has(event) || typeof callback !== 'function') throw new TypeError('Unsupported event or listener')
    const key = targetKey + ':' + event
    const entries = listeners.get(key) || []
    if (entries.length >= 16) throw new RangeError('Too many listeners for the element')
    if (!entries.includes(callback)) entries.push(callback)
    listeners.set(key, entries)
  }
  function element(node) {
    if (!elements.has(node.id)) {
      const tokens = () => (read(node, 'class') || '').split(' ').filter(Boolean)
      const checkName = (name) => {
        if (typeof name !== 'string' || !identRe.test(name)) throw new TypeError('Invalid class name')
      }
      const classList = Object.freeze({
        add(...names) {
          names.forEach(checkName)
          write(node, 'class', Array.from(new Set([...tokens(), ...names])).join(' '))
        },
        remove(...names) {
          names.forEach(checkName)
          const drop = new Set(names)
          write(node, 'class', tokens().filter(token => !drop.has(token)).join(' '))
        },
        contains(name) { checkName(name); return tokens().includes(name) },
        toggle(name, force) {
          checkName(name)
          const included = tokens().includes(name)
          const next = force === undefined ? !included : !!force
          if (next !== included) {
            if (next) this.add(name)
            else this.remove(name)
          }
          return next
        },
      })
      const dom = Object.freeze({
        get id() { return read(node, 'id') || '' },
        get tagName() { return node.tag.toUpperCase() },
        get textContent() { return nodeText(node.id) },
        set textContent(value) {
          const text = String(value)
          if (emit('text', node.id, '', text)) node.text = text
        },
        get value() {
          if (node.control?.value !== undefined) return node.control.value
          if (node.tag === 'textarea') return nodeText(node.id)
          if (node.tag === 'select') return defaultSelectValue(node.id)
          return read(node, 'value') ?? ''
        },
        set value(value) { write(node, 'value', String(value)) },
        get checked() { return node.control?.checked ?? !!read(node, 'checked') },
        set checked(value) { write(node, 'checked', !!value) },
        get selected() { return !!read(node, 'selected') },
        set selected(value) { if (value) write(node, 'selected', true); else removeAttr(node, 'selected') },
        get hidden() { return !!read(node, 'hidden') },
        set hidden(value) { if (value) write(node, 'hidden', true); else removeAttr(node, 'hidden') },
        get disabled() { return !!read(node, 'disabled') },
        set disabled(value) { if (value) write(node, 'disabled', true); else removeAttr(node, 'disabled') },
        get open() { return !!read(node, 'open') },
        set open(value) { if (value) write(node, 'open', true); else removeAttr(node, 'open') },
        classList,
        getAttribute(name) {
          const val = read(node, String(name))
          return val === undefined || val === false ? null : (val === true ? '' : String(val))
        },
        hasAttribute(name) {
          const val = read(node, String(name))
          return val !== undefined && val !== false
        },
        setAttribute(name, value) {
          const key = String(name)
          if (boolAttrs.has(key)) write(node, key, true)
          else write(node, key, String(value))
        },
        removeAttribute(name) { removeAttr(node, String(name)) },
        matches(selector) { return createMatcher(parseQuery(selector))(node) },
        closest(selector) {
          const match = createMatcher(parseQuery(selector))
          let current = node
          while (current) {
            if (match(current)) return element(current)
            current = nodes.get(current.parentId)
          }
          return null
        },
        querySelector(selector) { return queryNodes(selector, node.id === bodyNode.id ? null : node.id, true) },
        querySelectorAll(selector) { return queryNodes(selector, node.id === bodyNode.id ? null : node.id, false) },
        addEventListener(event, callback) { addListener(node.id, event, callback) },
      })
      elements.set(node.id, dom)
    }
    return elements.get(node.id)
  }
  for (const node of input) {
    const id = read(node, 'id')
    if (typeof id === 'string') byId.set(id, node)
  }
  const document = Object.freeze({
    body: element(bodyNode),
    getElementById(id) { const node = byId.get(String(id)); return node ? element(node) : null },
    querySelector(selector) { return queryNodes(selector, null, true) },
    querySelectorAll(selector) { return queryNodes(selector, null, false) },
    addEventListener(event, callback) { addListener('document', event, callback) },
  })
  function request(callback, delay, frame, args) {
    if (typeof callback !== 'function') throw new TypeError('Timer callback must be a function')
    const timer = ++nextTimer
    schedule(String(timer), Number(delay), frame)
    timers.set(timer, { callback, args, frame })
    return timer
  }
  function clearTimer(timer) {
    if (!timers.delete(timer)) return
    cancel(String(timer))
  }
  function log(...values) { emit('log', '', '', values.map(String).join(' ').slice(0, 512)) }
  const api = {
    document,
    console: Object.freeze({ log, warn: log, info: log, error: log }),
    setTimeout: (callback, delay = 0, ...args) => request(callback, delay, false, args),
    clearTimeout: clearTimer,
    requestAnimationFrame: callback => request(callback, 0, true, []),
    cancelAnimationFrame: clearTimer,
  }
  for (const [name, value] of Object.entries(api)) Object.defineProperty(globalThis, name, { value })
  return (kind, value, event, field, checked) => {
    if (kind === 'timer') {
      const timerId = Number(value)
      const timer = timers.get(timerId)
      timers.delete(timerId)
      if (timer) timer.callback(...(timer.frame ? [event] : timer.args))
      return
    }
    const node = nodes.get(value)
    if (!node || !eventNames.has(event)) return
    if (controlTags.has(node.tag) && field !== undefined) (node.control ??= {}).value = field
    if (node.tag === 'input' && checked !== undefined) (node.control ??= {}).checked = checked
    const target = element(node)
    let stopped = false
    const stopPropagation = () => { stopped = true }
    for (let current = node; current && !stopped; current = nodes.get(current.parentId)) {
      const currentTarget = element(current)
      const message = Object.freeze({ type: event, target, currentTarget, stopPropagation })
      for (const listener of listeners.get(current.id + ':' + event) || []) listener.call(currentTarget, message)
    }
    if (!stopped) {
      const bodyTarget = element(bodyNode)
      const message = Object.freeze({ type: event, target, currentTarget: bodyTarget, stopPropagation })
      for (const listener of listeners.get(bodyNode.id + ':' + event) || []) listener.call(bodyTarget, message)
    }
    if (!stopped) {
      const message = Object.freeze({ type: event, target, currentTarget: document, stopPropagation })
      for (const listener of listeners.get('document:' + event) || []) listener.call(document, message)
    }
  }
}
`
