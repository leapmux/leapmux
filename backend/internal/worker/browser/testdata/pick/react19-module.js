function jsxDEV(type) { return new Error('react-stack-top-frame') }
export function SaveBar() {
  return jsxDEV('button')
}
// The page's React 19 metadata, attached by hand in the shape that React's
// development build gives a host fiber: a _debugStack whose frame under
// jsxDEV is the component's JSX, and an owner with its own stack.
const owner = { type: { name: 'SaveBar' }, _debugStack: SaveBar() }
const hostRoot = { tag: 3, return: null, child: null, sibling: null }
hostRoot.stateNode = { current: hostRoot }
const fiberOf = (node, debugStack) => ({ tag: 5, stateNode: node, return: hostRoot, child: null, sibling: null, _debugOwner: owner, _debugStack: debugStack })
const save = document.getElementById('save')
const library = document.getElementById('library')
const saveFiber = fiberOf(save, SaveBar())
// A stack whose first frame under jsxDEV lies in node_modules: the owner's
// stack stands in for it.
const libraryFiber = fiberOf(library, { stack: 'Error: react-stack-top-frame\n    at jsxDEV (' + location.origin + '/node_modules/react/jsx-dev-runtime.js:1:1)\n    at Lib (' + location.origin + '/node_modules/lib/index.js:5:3)' })
hostRoot.child = saveFiber
saveFiber.sibling = libraryFiber
save.__reactFiber$r19 = saveFiber
library.__reactFiber$r19 = libraryFiber
document.title = 'react19 ready'
//# sourceMappingURL=data:application/json;base64,eyJ2ZXJzaW9uIjozLCJmaWxlIjoicmVhY3QxOS1tb2R1bGUuanMiLCJzb3VyY2VzIjpbIi9zcmMvU2F2ZUJhci50c3giXSwibmFtZXMiOltdLCJtYXBwaW5ncyI6Ijs7QUFPTSxTQUFBIn0=
