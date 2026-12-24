import type { Rule } from '@oxlint/plugins'
import { definePlugin } from '@oxlint/plugins'
import { JSDOC_PLUGIN_RULES } from './shared.ts'

/**
 * The rules of `eslint-plugin-jsdoc` that `JSDOC_PLUGIN_RULES` lists, without the entry of the
 * package.
 *
 * The entry loads every rule, and one of them, the deprecated `check-examples`, imports
 * `eslint`. This repository does not install `eslint`, so the entry fails to load. The other
 * rules need no `eslint`, so this module loads the file of each rule by its path. A path is
 * necessary, because the package exports its entry only.
 *
 * A Bun patch could remove the import also, but its key holds an exact version, so each update
 * of the package would need a new patch.
 */
const entry = import.meta.resolve('eslint-plugin-jsdoc')

/** `check-param-names` is in `rules/checkParamNames.js`. */
function ruleFile(name: string): string {
  return new URL(`rules/${name.replaceAll(/-([a-z])/g, (_, letter: string) => letter.toUpperCase())}.js`, entry).href
}

type JsdocRule = Extract<Rule, { create: unknown }>

/** Runs the rule only on a file that contains `tag`. Few files do, and the rule parses each comment. */
function onlyWithTag(rule: JsdocRule, tag: string): JsdocRule {
  return {
    ...rule,
    create: context => context.sourceCode.text.includes(tag) ? rule.create(context) : {},
  }
}

const rules = await Promise.all(Object.entries(JSDOC_PLUGIN_RULES).map(async ([name, tag]) => {
  const module = await import(ruleFile(name)) as { default: JsdocRule }
  return [name, onlyWithTag(module.default, tag)] as const
}))

export default definePlugin({
  // oxlint implements some rules of the package itself, and it keeps the name `jsdoc` for them.
  meta: { name: 'jsdoc-js' },
  rules: Object.fromEntries(rules),
})
