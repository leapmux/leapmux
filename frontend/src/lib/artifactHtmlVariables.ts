import type { AllowedDeclaration, PreviewTreePayload } from './artifactHtmlProtocol'

type Styles = Pick<PreviewTreePayload, 'style' | 'keyframes' | 'bodyDeclarations' | 'nodes'>

const maxDependencyDepth = 8
const maxExpansionCost = 2048

interface Definition {
  declaration: AllowedDeclaration
  inputs: string[]
}

function expansionCost({ declaration, inputs }: Definition, costs: Map<string, number>): number {
  return inputs.reduce((cost, input) => cost + (costs.get(input) ?? Infinity), declaration.value.length)
}

function* declarationLists(tree: Styles) {
  for (const rule of tree.style)
    yield rule.declarations
  for (const frame of tree.keyframes) {
    for (const step of frame.steps)
      yield step.declarations
  }
  if (tree.bodyDeclarations)
    yield tree.bodyDeclarations
  for (const node of tree.nodes)
    yield node.declarations
}

/**
 * Check every possible cascade before handing variables to the browser. For a
 * property with several definitions, charge the largest one. Charge repeated
 * substitutions separately without ever building the expanded string.
 */
export function invalidVariableDefinitions(tree: Styles): Map<AllowedDeclaration, string> {
  const pending = new Map<string, Definition[]>()
  let hasDependencies = false
  for (const list of declarationLists(tree)) {
    for (const declaration of list) {
      if (!declaration.property.startsWith('--'))
        continue
      // The value grammar already checked each var() and forbids nested fallbacks.
      const inputs = declaration.value.includes('var(')
        ? Array.from(declaration.value.matchAll(/var\(\s*(--[a-z0-9-]+)/gu), match => match[1]!)
        : []
      if (inputs.length)
        hasDependencies = true
      const definitions = pending.get(declaration.property)
      if (definitions)
        definitions.push({ declaration, inputs })
      else
        pending.set(declaration.property, [{ declaration, inputs }])
    }
  }

  const invalid = new Map<AllowedDeclaration, string>()
  if (!hasDependencies)
    return invalid

  // Round zero resolves literals. Each subsequent round follows one more edge.
  const costs = new Map<string, number>()
  for (let depth = 0; depth <= maxDependencyDepth && pending.size; depth++) {
    const ready = new Map<string, number>()
    for (const [name, definitions] of pending) {
      let maxCost = 0
      for (const definition of definitions)
        maxCost = Math.max(maxCost, expansionCost(definition, costs))
      if (maxCost <= maxExpansionCost)
        ready.set(name, maxCost)
    }
    if (ready.size === 0)
      break
    for (const [name, cost] of ready) {
      pending.delete(name)
      costs.set(name, cost)
    }
  }

  for (const [name, definitions] of pending) {
    for (const definition of definitions) {
      const { declaration, inputs } = definition
      if (inputs.length === 0)
        continue
      const missing = inputs.find(input => !pending.has(input) && !costs.has(input))
      if (missing)
        invalid.set(declaration, `Variable "${name}" uses undefined variable "${missing}".`)
      else if (inputs.some(input => pending.has(input)))
        invalid.set(declaration, `Variable "${name}" has a cycle or depends on another invalid variable.`)
      else if (expansionCost(definition, costs) > maxExpansionCost)
        invalid.set(declaration, `Variable "${name}" exceeds the expansion limit.`)
      else
        invalid.set(declaration, `Variable "${name}" exceeds the dependency limit of ${maxDependencyDepth} levels.`)
    }
  }
  return invalid
}

export function discardVariableDefinitions(tree: Styles, invalid: Map<AllowedDeclaration, string>) {
  for (const list of declarationLists(tree)) {
    for (let index = list.length - 1; index >= 0; index--) {
      if (invalid.has(list[index]!))
        list.splice(index, 1)
    }
  }
}
