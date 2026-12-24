import type { ESTree, Rule, Visitor } from '@oxlint/plugins'
import { definePlugin, defineRule } from '@oxlint/plugins'

/**
 * The rules that hold for LeapMux alone: each one refuses a form that compiles, passes
 * review, and then fails for a user.
 *
 * EACH BAN IS ITS OWN RULE, never a selector in a shared option list. A linter replaces the
 * options of a rule and never merges them, so a config block that adds one selector for
 * one tree deletes every other selector there, and nothing reports it. A rule with
 * its own name cannot lose to another one.
 */

/** A rule that refuses every node that one of `selectors` matches. */
function refuse(description: string, message: string, selectors: readonly string[]): Rule {
  return defineRule({
    meta: {
      type: 'problem',
      docs: { description },
      schema: [],
      messages: { refused: message },
    },
    create(context): Visitor {
      const report = (node: ESTree.Node): void => context.report({ node, messageId: 'refused' })
      return Object.fromEntries(selectors.map(selector => [selector, report]))
    },
  })
}

/**
 * A bare `title` on a DOM element renders the OS tooltip, which ignores the theme, waits a
 * delay that the browser controls, and never appears on touch. On a control with no
 * `aria-label`, it also BECOMES the accessible name: a screen reader then announces a long
 * reason where "Add passkey" belongs, and every lookup by name stops matching.
 *
 * The rule matches a LOWERCASE element name only. `title` on a component is a prop of that
 * component: `<Dialog title>` is a heading, and `<IconButton title>` is a tooltip. A
 * component that SPREADS its props onto a DOM node must omit `title` from its prop type,
 * as `IconButton` and `ConfirmButton` do.
 */
const noDomTitle = refuse(
  'Refuse the native `title` tooltip.',
  'Do not put `title` on a DOM element: it renders the unthemed OS tooltip, and it silently becomes the element\'s accessible name. Wrap the element in <Tooltip text={...}> instead -- it works on a disabled control too.',
  ['JSXOpeningElement[name.type="JSXIdentifier"][name.name=/^[a-z]/] > JSXAttribute[name.name="title"]'],
)

/**
 * `\s` also matches a line terminator. So at each line start where the rest of the pattern
 * fails, the whitespace run rescans every blank line below it, and a scan takes time
 * quadratic in a run of blank lines.
 *
 * The rule reads a regex LITERAL. It cannot see a pattern that `new RegExp(...)` builds
 * from a string.
 */
const noLineStartWhitespaceRun = refuse(
  'Refuse `^\\s*` and `^\\s+` under the `m` flag.',
  '`^\\s*` or `^\\s+` under the m flag takes time quadratic in a run of blank lines, because `\\s` also matches a line terminator. Wrap the rest of the pattern in afterLineIndent from ~/lib/regexp, which matches the indentation of one line only.',
  [String.raw`Literal[regex.flags=/m/][regex.pattern=/^\^(\(\?:)?\\s[*+]/]`],
)

/**
 * LAYER 1 DRAWS NOTHING. A provider plugin reads the wire format of one agent and returns
 * the provider-neutral model, and `../results/` turns that model into markup. A plugin
 * that renders puts the shapes of one provider behind a module that the other providers
 * also reach. `chat-pipeline/layer-imports` stops a plugin from importing `../results/`.
 * This rule stops it from writing the markup inline.
 */
const noProviderMarkup = refuse(
  'Keep markup out of the provider plugins.',
  'Layer 1 draws nothing. A provider plugin returns the provider-neutral model from `../model/`, and `../results/` renders it. A control request needs no markup here either: the Worker reads it into the neutral prompt that `../controls/` draws.',
  ['JSXElement', 'JSXFragment'],
)

/**
 * A NATIVE AGENT OPENS BY THE RULE OF ITS PROVIDER. Each open of an agent of a stated
 * provider requires a `ProviderWorkingDir`, and only `tests/e2e/helpers/providerWorkingDir.ts`
 * makes one. A cast makes the brand from any string, so a spec could open the agent in a
 * directory that it made by hand, which the brand exists to refuse. The first selector
 * reads every spelling of the type: a bare name, a qualified name, an `import()` type, and
 * a wrapper.
 *
 * A unit test opens no agent and takes the brand of a fixed path from
 * `~/test-support/unitWorkingDir`. The second selector keeps that module out of every
 * file that opens a real agent.
 */
const noHandmadeWorkingDir = refuse(
  'Make the working directory of a native agent by the rule of its provider.',
  'Make the directory by the rule of the provider (`newProviderWorkingDir`, `newNativeWorkingDir`), or state a deliberate layout with `deliberateWorkingDir` and its reason (`tests/e2e/helpers/providerWorkingDir.ts`). A cast to `ProviderWorkingDir` accepts any string, and `unitWorkingDir` is for a unit test, which opens no agent.',
  [
    ':matches(TSAsExpression, TSTypeAssertion) > .typeAnnotation Identifier[name="ProviderWorkingDir"]',
    'ImportDeclaration[source.value=/(?:^|\\/)test-support\\/unitWorkingDir$/]',
  ],
)

/**
 * `expect(value)` with no matcher passes for every value. The name of the rule says it: the
 * statement ends at the call of `expect`, or at the call of one of its variants.
 */
const noBareExpect = refuse(
  'Require a matcher after `expect`.',
  'This `expect` has no matcher, so it passes for every value. Call a matcher, such as `.toBe(...)`.',
  [
    'ExpressionStatement > CallExpression[callee.name="expect"]',
    'ExpressionStatement > AwaitExpression > CallExpression[callee.name="expect"]',
    'ExpressionStatement > CallExpression[callee.object.name="expect"][callee.property.name=/^(?:poll|soft)$/]',
    'ExpressionStatement > AwaitExpression > CallExpression[callee.object.name="expect"][callee.property.name=/^(?:poll|soft)$/]',
  ],
)

/** The exports of each module that suspend a mounted view, and the replacement. */
const SUSPENDING_EXPORTS: ReadonlyMap<string, { names: ReadonlySet<string>, advice: string }> = new Map([
  ['solid-js', {
    names: new Set(['createResource', 'lazy', 'Suspense', 'SuspenseList']),
    advice: 'Use signal-backed loading. Keep module loading outside the mounted view.',
  }],
  ['@solidjs/router', {
    names: new Set(['createAsync', 'createAsyncStore']),
    advice: 'Use signal-backed loading for route data.',
  }],
  ['solid-js/web', {
    names: new Set(['Suspense', 'SuspenseList']),
    advice: 'Keep module loading outside the mounted view.',
  }],
])

/** The module that an `import()` states, when the source is one constant string. */
function constantSource(source: ESTree.Expression): string | null {
  if (source.type === 'Literal' && typeof source.value === 'string')
    return source.value
  return source.type === 'TemplateLiteral' && source.expressions.length === 0
    ? source.quasis[0]!.value.cooked
    : null
}

/**
 * Production code uses plain state for loading. The route module loader owns the startup
 * fallback and never suspends a mounted view.
 *
 * A namespace import, a re-export of everything, and a dynamic import each expose the
 * whole module, so the rule refuses them without a name.
 */
const noSuspendingImport = defineRule({
  meta: {
    type: 'problem',
    docs: { description: 'Refuse the Solid primitives that suspend a mounted view.' },
    schema: [],
    messages: { suspends: '`{{name}}` of `{{module}}` suspends a mounted view. {{advice}}' },
  },
  create(context) {
    const report = (node: ESTree.Node, module: string, name: string): void => {
      const advice = SUSPENDING_EXPORTS.get(module)!.advice
      context.report({
        node,
        messageId: 'suspends',
        data: { module, name, advice },
      })
    }
    return {
      ImportDeclaration(node) {
        const suspending = SUSPENDING_EXPORTS.get(node.source.value)
        if (suspending === undefined || node.importKind === 'type')
          return
        for (const specifier of node.specifiers) {
          if (specifier.type === 'ImportNamespaceSpecifier') {
            report(specifier, node.source.value, '*')
            continue
          }
          if (specifier.type !== 'ImportSpecifier' || specifier.importKind === 'type')
            continue
          const name = specifier.imported.type === 'Identifier' ? specifier.imported.name : specifier.imported.value
          if (suspending.names.has(name))
            report(specifier, node.source.value, name)
        }
      },
      ExportNamedDeclaration(node) {
        const suspending = node.source === null ? undefined : SUSPENDING_EXPORTS.get(node.source.value)
        if (suspending === undefined || node.exportKind === 'type')
          return
        for (const specifier of node.specifiers) {
          const name = specifier.local.type === 'Literal' ? specifier.local.value : specifier.local.name
          if (specifier.exportKind !== 'type' && suspending.names.has(name))
            report(specifier, node.source!.value, name)
        }
      },
      ExportAllDeclaration(node) {
        if (node.exportKind !== 'type' && SUSPENDING_EXPORTS.has(node.source.value))
          report(node, node.source.value, '*')
      },
      ImportExpression(node) {
        const module = constantSource(node.source)
        if (module !== null && SUSPENDING_EXPORTS.has(module))
          report(node, module, '*')
      },
    }
  },
})

export default definePlugin({
  meta: { name: 'leapmux' },
  rules: {
    'no-bare-expect': noBareExpect,
    'no-dom-title': noDomTitle,
    'no-handmade-working-dir': noHandmadeWorkingDir,
    'no-line-start-whitespace-run': noLineStartWhitespaceRun,
    'no-provider-markup': noProviderMarkup,
    'no-suspending-import': noSuspendingImport,
  },
})
