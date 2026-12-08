// LeapMux's reader of a picked element's source location. It runs in the
// page's MAIN world, through Runtime.callFunctionOn with the element as
// `this`, because a framework keeps its metadata as expando properties on DOM
// nodes, which an isolated world cannot see. Everything here can be the
// page's own data, so the Worker treats the result as untrusted and checks
// every path that it returns.
//
// It returns one of:
//   {file, line, column, component, framework, projectPath}
//   {url, line, column, component, framework}   (a React 19 stack frame)
//   null
// Lines and columns are 1-based where the framework gives them; a missing
// one is 0.
function () {
  const node = this
  const sliceSafe = (s, max) => {
    if (s.length <= max)
      return s
    const end = (s.charCodeAt(max - 1) & 0xFC00) === 0xD800 ? max - 1 : max
    return s.slice(0, end)
  }
  const str = (v, max = 4096) => (typeof v === 'string' ? sliceSafe(v, max) : '')
  const parentEl = (el) => el.parentElement || (el.getRootNode && el.getRootNode().host) || null
  const num = (v) => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.floor(v) : 0)
  const own = (obj, key) => {
    try {
      return obj != null && Object.prototype.hasOwnProperty.call(obj, key) ? obj[key] : undefined
    }
    catch {
      return undefined
    }
  }
  const baseName = (path) => str(path).split(/[\\/]/).pop().replace(/\.[^.]+$/, '')

  const react = () => {
    let fiberKey = null
    for (const key of Object.keys(node)) {
      if (key.startsWith('__reactFiber$')) {
        fiberKey = key
        break
      }
    }
    if (!fiberKey)
      return null
    const onNode = node[fiberKey]
    // The fiber on the node can be the stale alternate: find the committed
    // one from the root's current tree, checking the node and its alternate
    // before falling back to a tree walk.
    const rootOf = (f) => {
      let cur = f
      for (let i = 0; cur && i < 10000 && cur.tag !== 3; i++)
        cur = cur.return
      return cur
    }
    let committed = onNode
    const root = rootOf(onNode)
    const current = root && root.stateNode && root.stateNode.current
    if (current && root !== current) {
      const alt = onNode && onNode.alternate
      if (alt && rootOf(alt) === current) {
        committed = alt
      }
      else {
        const stack = [current]
        for (let seen = 0; stack.length && seen < 200000; seen++) {
          const fiber = stack.pop()
          if (fiber.stateNode === node) {
            committed = fiber
            break
          }
          if (fiber.sibling)
            stack.push(fiber.sibling)
          if (fiber.child)
            stack.push(fiber.child)
        }
      }
    }
    const owner = committed._debugOwner
    const component = owner && owner.type ? str(owner.type.displayName || owner.type.name, 200) : ''
    const source = committed._debugSource
    if (source && typeof source.fileName === 'string') {
      return { file: str(source.fileName), line: num(source.lineNumber), column: num(source.columnNumber), component, framework: 'react' }
    }
    const fromStack = (holder) => {
      const error = holder && holder._debugStack
      if (!error)
        return null
      let text = ''
      const saved = Error.prepareStackTrace
      try {
        Error.prepareStackTrace = undefined
        text = str(error.stack, 65536)
      }
      catch {
        return null
      }
      finally {
        Error.prepareStackTrace = saved
      }
      const lines = text.split('\n')
      const at = lines.findIndex(l => /\bjsxDEV\b/.test(l))
      if (at < 0 || at + 1 >= lines.length)
        return null
      const frame = lines[at + 1].trim()
      if (frame.includes('react_stack_bottom_frame'))
        return null
      const m = /(?:\(((?:https?:)\/\/\S+):(\d+):(\d+)\)|((?:https?:)\/\/\S+):(\d+):(\d+))\s*$/.exec(frame)
      if (!m)
        return null
      const rawUrl = m[1] || m[4]
      const lineStr = m[2] || m[5]
      const colStr = m[3] || m[6]
      let url
      try {
        url = new URL(rawUrl)
      }
      catch {
        return null
      }
      if (url.origin !== location.origin || url.pathname.includes('/node_modules/') || url.pathname.startsWith('/@'))
        return null
      return { url: url.href, line: num(Number(lineStr)), column: num(Number(colStr)), framework: 'react' }
    }
    const frame = fromStack(committed) || fromStack(owner)
    if (frame) {
      frame.component = component
      return frame
    }
    return null
  }

  const vue = () => {
    const vnode = own(node, '__vnode')
    const type = vnode && vnode.ctx && vnode.ctx.type
    const file = type ? str(type.__file) : ''
    if (!file)
      return null
    let line = 0
    let column = 0
    const inspector = vnode.props && str(vnode.props.__v_inspector, 4096)
    if (inspector) {
      const m = /:(\d+):(\d+)$/.exec(inspector)
      if (m) {
        line = num(Number(m[1]))
        column = num(Number(m[2]))
      }
    }
    return { file, line, column, component: str(type.__name, 200) || baseName(file), framework: 'vue' }
  }

  const svelte = () => {
    const meta = own(node, '__svelte_meta')
    const loc = meta && meta.loc
    const file = loc ? str(loc.file) : ''
    if (!file)
      return null
    // Svelte's column is 0-based.
    const column = typeof loc.column === 'number' && Number.isFinite(loc.column) && loc.column >= 0 ? Math.floor(loc.column) + 1 : 0
    return { file, line: num(loc.line), column, component: baseName(file), framework: 'svelte' }
  }

  const attribute = () => {
    for (let el = node; el && el.nodeType === 1; el = parentEl(el)) {
      const candidates = []
      const locVal = el.getAttribute('data-source-loc')
      if (locVal != null)
        candidates.push(['data-source-loc', locVal])
      for (const attr of el.attributes) {
        if (attr.name !== 'data-source-loc' && attr.name.startsWith('data-source-'))
          candidates.push([attr.name, attr.value])
      }
      for (const [name, value] of candidates) {
        const m = /^(.*?):(\d+)(?::(\d+))?$/.exec(str(value))
        if (!m)
          continue
        const project = typeof window.$sdt_projectPath === 'string' ? str(window.$sdt_projectPath) : ''
        const solid = name === 'data-source-loc' && project !== ''
        let column = m[3] ? num(Number(m[3])) : 0
        // solid-devtools' column is one past the "<".
        if (solid && column > 1)
          column -= 1
        return { file: m[1], line: num(Number(m[2])), column, component: baseName(m[1]), framework: solid ? 'solid' : 'attribute', projectPath: project }
      }
    }
    return null
  }

  for (const read of [react, vue, svelte, attribute]) {
    try {
      const found = read()
      if (found)
        return found
    }
    catch {}
  }
  return null
}
