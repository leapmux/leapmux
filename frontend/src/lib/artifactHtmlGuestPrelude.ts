/** QuickJS runs this before the document scripts. The host retains the returned dispatch function. */
export const guestPrelude = String.raw`
(input, emit, schedule, cancel, selectorSource) => {
  'use strict'
  const nodes = new Map(input.map(node => [node.id, node]))
  const elements = new Map()
  const byId = new Map()
  const listeners = new Map()
  const timers = new Map()
  let nextTimer = 0
  const read = (node, name) => node.attributes.find(attr => attr.name === name)?.value
  const store = (node, name, value) => {
    const existing = node.attributes.find(attr => attr.name === name)
    if (existing) existing.value = value
    else node.attributes.push({ name, value })
  }
  const write = (node, name, value) => {
    if (node.tag === 'input' && name === 'value') {
      const applied = emit('input-value', node.id, name, value)
      if (typeof applied === 'string') (node.control ??= {}).value = applied
    } else if (emit('attribute', node.id, name, value)) {
      if (node.tag === 'input' && name === 'checked') (node.control ??= {}).checked = value
      else store(node, name, value)
    }
  }
  const children = new Map()
  for (const node of input) {
    const siblings = children.get(node.parentId) || []
    siblings.push(node.id)
    children.set(node.parentId, siblings)
  }
  function nodeText(id) {
    const node = nodes.get(id)
    if (node.text !== undefined) return node.text
    let result = ''
    for (const child of children.get(id) || []) result += nodeText(child)
    return result
  }
  const eventNames = new Set(['click', 'input', 'change'])
  function element(node) {
    if (!elements.has(node.id)) {
      const tokens = () => (read(node, 'class') || '').split(' ').filter(Boolean)
      const checkName = (name) => {
        if (typeof name !== 'string' || !/^[a-z_][\w-]{0,63}$/i.test(name)) throw new TypeError('Invalid class name')
      }
      const classList = Object.freeze({
        add(name) { checkName(name); write(node, 'class', Array.from(new Set([...tokens(), name])).join(' ')) },
        remove(name) { checkName(name); write(node, 'class', tokens().filter(token => token !== name).join(' ')) },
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
        get textContent() { return nodeText(node.id) },
        set textContent(value) {
          const text = String(value)
          if (emit('text', node.id, '', text)) node.text = text
        },
        get value() { return node.control?.value ?? read(node, 'value') ?? '' },
        set value(value) { write(node, 'value', String(value)) },
        get checked() { return node.control?.checked ?? !!read(node, 'checked') },
        set checked(value) { write(node, 'checked', !!value) },
        classList,
        getAttribute(name) { return read(node, String(name)) ?? null },
        setAttribute(name, value) { write(node, String(name), String(value)) },
        addEventListener(event, callback) {
          if (!eventNames.has(event) || typeof callback !== 'function') throw new TypeError('Unsupported event or listener')
          const key = node.id + ':' + event
          const entries = listeners.get(key) || []
          if (entries.length >= 16) throw new RangeError('Too many listeners for the element')
          if (!entries.includes(callback)) entries.push(callback)
          listeners.set(key, entries)
        },
      })
      elements.set(node.id, dom)
    }
    return elements.get(node.id)
  }
  for (const node of input) {
    const id = read(node, 'id')
    if (typeof id === 'string') byId.set(id, node)
  }
  const selectorPattern = new RegExp(selectorSource, 'iu')
  function matchesSegment(node, segment) {
    const atoms = segment.match(/(?:[.#][a-z_][\w-]{0,63}|[a-z][a-z0-9-]*)/gi) || []
    return atoms.every(atom => atom[0] === '#' ? read(node, 'id') === atom.slice(1)
      : atom[0] === '.' ? (read(node, 'class') || '').split(' ').includes(atom.slice(1)) : node.tag.toLowerCase() === atom.toLowerCase())
  }
  function matches(node, chunks, index = chunks.length - 1) {
    if (!node || !matchesSegment(node, chunks[index])) return false
    if (index === 0) return true
    let parent = nodes.get(node.parentId)
    if (chunks[index - 1] === '>') return matches(parent, chunks, index - 2)
    while (parent) {
      if (matches(parent, chunks, index - 1)) return true
      parent = nodes.get(parent.parentId)
    }
    return false
  }
  const document = Object.freeze({
    getElementById(id) { const node = byId.get(String(id)); return node ? element(node) : null },
    querySelector(selector) {
      const checked = String(selector).trim().replace(/\s*>\s*/g, ' > ').replace(/\s+/g, ' ')
      if (checked.length > 160 || !selectorPattern.test(checked)) throw new TypeError('Unsupported selector')
      const chunks = checked.split(' ')
      const node = input.find(candidate => candidate.tag !== '#text' && matches(candidate, chunks))
      return node ? element(node) : null
    },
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
    for (const [name, change] of [['value', field], ['checked', checked]]) {
      if (node.tag === 'input' && change !== undefined) (node.control ??= {})[name] = change
    }
    const target = element(node)
    for (let current = node; current; current = nodes.get(current.parentId)) {
      const currentTarget = element(current)
      const message = Object.freeze({ type: event, target, currentTarget })
      for (const listener of listeners.get(current.id + ':' + event) || []) listener.call(currentTarget, message)
    }
  }
}
`
