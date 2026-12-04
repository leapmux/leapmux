function jsxDEV(type) { return new Error('react-stack-top-frame') }
export function SaveBar() {
  return jsxDEV('button')
}
// The page's React 19 metadata, attached as react19-module.js attaches it,
// with the module's source map in a file of its own, which the Worker
// fetches through the session's egress proxy.
const owner = { type: { name: 'SaveBar' }, _debugStack: SaveBar() }
const hostRoot = { tag: 3, return: null, child: null, sibling: null }
hostRoot.stateNode = { current: hostRoot }
const save = document.getElementById('save')
const saveFiber = { tag: 5, stateNode: save, return: hostRoot, child: null, sibling: null, _debugOwner: owner, _debugStack: SaveBar() }
hostRoot.child = saveFiber
save.__reactFiber$r19 = saveFiber
document.title = 'react19 external ready'
//# sourceMappingURL=react19-external-module.js.map
