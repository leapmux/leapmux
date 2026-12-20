import type { GrantableScope } from '~/generated/contracts/scopes'
import type { Scope } from '~/generated/proto/leapmux/v1/scope_pb'
import { SCOPE_CATEGORIES as GENERATED_CATEGORIES, IMPLIED_BY, isGrantableScope, SCOPE_DESCRIPTIONS } from '~/generated/contracts/scopes'

/**
 * The grantable vocabulary as a person reads it: grouped the way scope.proto's
 * section comments group it, each scope with the sentence its contract states.
 *
 * The vocabulary itself -- families, sentences, and the implied-by graph --
 * is generated from contracts/scopes.json, the same file the hub's authscope
 * and OAuth consent pages are generated from: one source, both languages, and
 * a scope added to the proto fails `task generate-contracts` until somebody
 * writes its entry there. This module keeps only the FORM layer: the entry
 * shape the Preferences dialog renders and the closure math the register form
 * submits with.
 */
export interface ScopeEntry {
  scope: GrantableScope
  description: string
}

/** One proto section: "Account", "Workspace", ... */
export interface ScopeCategory {
  label: string
  entries: ScopeEntry[]
}

export const SCOPE_CATEGORIES: readonly ScopeCategory[] = GENERATED_CATEGORIES.map(category => ({
  label: category.label,
  entries: category.scopes.map(scope => ({ scope, description: SCOPE_DESCRIPTIONS[scope] })),
}))

/**
 * A required checkbox stays locked even if the user had already selected it,
 * or the form opened with a saved grant that includes all implied scopes.
 * Explicit choices remain selected when their last dependency disappears.
 */
export function impliedScopes(selected: readonly Scope[]): Set<Scope> {
  const implied = new Set<Scope>()
  function includeDependencies(scope: Scope) {
    if (!isGrantableScope(scope))
      return
    for (const dependency of IMPLIED_BY[scope] ?? [])
      implied.add(dependency)
  }
  for (const scope of selected)
    includeDependencies(scope)
  // Set iteration also visits newly added dependencies, matching ScopeSet.Close.
  for (const scope of implied)
    includeDependencies(scope)
  return implied
}

/** Submit the same set the Hub stores, in canonical enum order. */
export function closeScopes(selected: readonly Scope[]): Scope[] {
  const closed = impliedScopes(selected)
  for (const scope of selected)
    closed.add(scope)
  return [...closed].sort((a, b) => a - b)
}
