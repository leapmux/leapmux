import type { OxlintConfig, OxlintOverride } from 'oxlint'
import { fileURLToPath } from 'node:url'
import stylistic from '@stylistic/eslint-plugin'

/**
 * The rules that every JavaScript and TypeScript file of the repository obeys.
 *
 * `oxlint.config.ts` at the repository root builds the one configuration from this module,
 * from `./webApp.ts`, and from the overrides for the scripts outside `frontend/`.
 *
 * How a rule gets in:
 *
 * - It catches a MISTAKE, by a person or by a coding agent: code that does not do what it
 *   says, a failure that nothing reports, a check that cannot fail, or a type that lies.
 * - Or it settles a question of FORMAT that a review would otherwise discuss.
 *
 * The `correctness`, `suspicious` and `perf` categories are on as a whole, so an update of
 * oxlint brings its new rules with it. A rule of those categories that does not fit this
 * code is off below, with the reason. A rule of another category is on by name.
 *
 * Every rule is an error. A warning that no run fails on is a rule that nobody obeys.
 */

/** A package of `frontend/node_modules`, resolved from here because the root has no packages. */
function packagePath(specifier: string): string {
  return fileURLToPath(import.meta.resolve(specifier))
}

/** A plugin of this directory. Node and Bun load the TypeScript source themselves. */
function localPlugin(name: string, file: string): { name: string, specifier: string } {
  return { name, specifier: fileURLToPath(new URL(file, import.meta.url)) }
}

/** The JavaScript plugins that hold rules which oxlint does not implement itself. */
export const JS_PLUGINS: NonNullable<OxlintConfig['jsPlugins']> = [
  { name: '@stylistic', specifier: packagePath('@stylistic/eslint-plugin') },
  { name: 'antfu', specifier: packagePath('eslint-plugin-antfu') },
  { name: 'perfectionist', specifier: packagePath('eslint-plugin-perfectionist') },
  { name: 'regexp', specifier: packagePath('eslint-plugin-regexp') },
  { name: 'solid', specifier: packagePath('eslint-plugin-solid') },
  localPlugin('jsdoc-js', 'jsdocPlugin.ts'),
  localPlugin('leapmux', 'leapmuxPlugin.ts'),
  localPlugin('chat-pipeline', 'chatPipelinePlugin.ts'),
]

/** The plugins that oxlint implements itself. */
export const PLUGINS: NonNullable<OxlintConfig['plugins']> = ['typescript', 'unicorn', 'oxc', 'import', 'jsdoc', 'node', 'promise']

/** Global names that exist in one runtime only, or that a reader cannot trace to an import. */
export const AMBIENT_GLOBALS = [
  { name: 'global', message: 'Use `globalThis`, which every runtime has.' },
  { name: 'self', message: 'Use `globalThis`, which every runtime has.' },
]

/** A name that starts with `_` states that the code receives a value and does not need it. */
export const UNUSED_VARS_OPTIONS = {
  args: 'after-used',
  argsIgnorePattern: '^_',
  varsIgnorePattern: '^_',
  ignoreRestSiblings: true,
} as const

/** The layout of the source text. `task lint-fix` applies every one of these rules. */
const FORMAT_RULES: OxlintConfig['rules'] = {
  ...stylistic.configs.customize({
    indent: 2,
    quotes: 'single',
    semi: false,
    jsx: true,
  }).rules as OxlintConfig['rules'],
  '@stylistic/no-extra-parens': ['error', 'functions'],
  // `= | First` keeps a union aligned when each member has a doc comment. With `=` at the
  // end of the line, `indent` and `indent-binary-ops` disagree about those comments.
  '@stylistic/operator-linebreak': ['error', 'before', { overrides: { '=': 'before' } }],
  // `antfu/consistent-list-newline` places the lines of a call. This rule would pull the
  // closing parenthesis of a hanging callback up to the last line of its body.
  '@stylistic/list-style': ['error', { overrides: { '()': 'off' } }],
  // A body on its own line, and braces only where the statement spans lines. Together with
  // `indent`, a body that looks guarded IS guarded.
  'antfu/curly': 'error',
  'antfu/if-newline': 'error',
  'antfu/consistent-list-newline': 'error',
  'antfu/consistent-chaining': 'error',
  'antfu/top-level-function': 'error',
  'import/first': 'error',
  'import/newline-after-import': 'error',
  'import/consistent-type-specifier-style': ['error', 'prefer-top-level'],
  // One order for imports and exports, so that two branches which add one line each merge.
  'perfectionist/sort-imports': ['error', {
    groups: [
      'type-import',
      ['type-parent', 'type-sibling', 'type-index', 'type-internal'],
      'value-builtin',
      ['bun', 'value-external'],
      'value-internal',
      ['value-parent', 'value-sibling', 'value-index'],
      'side-effect',
      'ts-equals-import',
      'unknown',
    ],
    // Bun counts `bun:test` among its builtins, and Node does not. Without a group of its own,
    // the order would depend on the runtime of the linter.
    customGroups: [{ groupName: 'bun', elementNamePattern: '^bun:' }],
    newlinesBetween: 'ignore',
    newlinesInside: 'ignore',
    order: 'asc',
    type: 'natural',
  }],
  'perfectionist/sort-named-imports': ['error', { order: 'asc', type: 'natural' }],
  'perfectionist/sort-exports': ['error', { order: 'asc', type: 'natural' }],
  'perfectionist/sort-named-exports': ['error', { order: 'asc', type: 'natural' }],
}

/** Rules of the enabled categories that report correct code here. */
const REJECTED_RULES: OxlintConfig['rules'] = {
  // A nested `error`, `request` or `resolve` is the natural name in its scope.
  'eslint/no-shadow': 'off',
  // `__name` marks a hook that a test or an injected page script reads.
  'eslint/no-underscore-dangle': 'off',
  // An ordered sequence of awaits is what most loops here need.
  'eslint/no-await-in-loop': 'off',
  // A copy in `map` protects a value that a signal or a store still holds.
  'oxc/no-map-spread': 'off',
  // A style sheet and a polyfill are imported for their effect.
  'import/no-unassigned-import': 'off',
  // `import type {} from './registry'` loads a module augmentation and nothing else.
  'import/no-empty-named-blocks': 'off',
  'unicorn/require-module-specifiers': 'off',
  // No rule asks for a tag. A sentence describes what a generator yields.
  'jsdoc/require-yields': 'off',
  // TypeScript resolves every import and reports a missing export itself.
  'import/default': 'off',
  'import/namespace': 'off',
  'import/no-named-as-default': 'off',
  'import/no-named-as-default-member': 'off',
  // A helper beside its one caller reads better than one at the top of the module.
  'unicorn/consistent-function-scoping': 'off',
  // Both report `[...items].sort()`, which already sorts a copy.
  'unicorn/no-array-sort': 'off',
  'unicorn/no-array-reverse': 'off',
  // `[...waiters]` copies a collection that the loop then changes. The fix removes the copy.
  'unicorn/no-useless-spread': 'off',
  // A Worker, an IndexedDB request and a script element own one handler each.
  'unicorn/prefer-add-event-listener': 'off',
  // Only `Window#postMessage` takes an origin. Every call here is on a Worker or a channel.
  'unicorn/require-post-message-target-origin': 'off',
  // The fix leaves the declared array type in place, and a short list needs no index.
  'unicorn/prefer-set-has': 'off',
  // The parts of a split text. See `no-unnecessary-template-expression`.
  'eslint/no-useless-concat': 'off',
  // The type-aware promise rules answer these questions from the types, not from names.
  'promise/always-return': 'off',
  'promise/no-callback-in-promise': 'off',
  'promise/no-promise-in-callback': 'off',
}

/** Mistakes that only the types reveal. */
const TYPED_RULES: OxlintConfig['rules'] = {
  // A rejection that nobody handles, and an `await` that is missing.
  'typescript/no-floating-promises': 'error',
  // `if (promise)` is always true. A callback that returns a promise to a caller which
  // ignores it is the normal form of a Solid event handler, so only the conditions count.
  'typescript/no-misused-promises': ['error', { checksVoidReturn: false }],
  // `return promise` inside `try` skips the `catch` that the reader sees around it.
  'typescript/return-await': ['error', 'error-handling-correctness-only'],
  // A new member of a union must reach every switch over that union.
  'typescript/switch-exhaustiveness-check': ['error', { considerDefaultExhaustiveForUnions: true }],
  // `[10, 9, 1].sort()` sorts by text.
  'typescript/require-array-sort-compare': ['error', { ignoreStringArrays: true }],
  'typescript/no-misused-spread': ['error', { allow: [{ from: 'lib', name: 'string' }] }],
  'typescript/restrict-plus-operands': 'error',
  'typescript/no-deprecated': 'error',
  'typescript/use-unknown-in-catch-callback-variable': 'error',
  'typescript/dot-notation': 'error',
  'typescript/related-getter-setter-pairs': 'error',
  // `strict` and `noImplicitReturns` report a missing return with fewer false reports.
  'typescript/consistent-return': 'off',
  // A store returns closures, which need no `this`.
  'typescript/unbound-method': 'off',
  // Reports `{} as Record<string, Row>` because the receiver accepts `{}`, although the
  // assertion is what gives a signal, a store or a hoisted mock its type.
  'typescript/no-unnecessary-type-assertion': 'off',
  // `window.isSecureContext === false` keeps an unknown answer apart from a refusal. The DOM
  // types state `boolean` for a property that an older browser and a test DOM lack.
  'typescript/no-unnecessary-boolean-literal-compare': 'off',
  // `Equal<ToolCall<ToolKind>, ToolCall>` proves the default of a type parameter.
  'typescript/no-unnecessary-type-arguments': 'off',
  // `${''}` and `'$' + '{'` split a text that another tool would read as its own syntax.
  'typescript/no-unnecessary-template-expression': 'off',
  // `localStorageGet<Draft>(key)` states at the call what a reader of untyped data returns.
  'typescript/no-unnecessary-type-parameters': 'off',
  // `String(kind)` guards a value that comes from a wire frame, whatever its type promises.
  'typescript/no-unnecessary-type-conversion': 'off',
  // Hundreds of boundaries read a decoded frame. A guard at the boundary owns that check.
  'typescript/no-unsafe-type-assertion': 'off',
  // An RPC error carries its code as a number, by the type of the library.
  'typescript/no-unsafe-enum-comparison': 'off',
  'typescript/no-unsafe-enum-assignment': 'off',
  'typescript/no-unsafe-class-instance-assignment': 'off',
  // `void fixture` marks a value that a test takes for its effect.
  'typescript/no-meaningless-void-operator': 'off',
}

/** Mistakes that the syntax reveals, from categories that are not on as a whole. */
const SYNTAX_RULES: OxlintConfig['rules'] = {
  // Comparison and control flow.
  'eslint/eqeqeq': ['error', 'always', { null: 'ignore' }],
  'eslint/accessor-pairs': 'error',
  'eslint/array-callback-return': 'error',
  'eslint/default-case-last': 'error',
  'eslint/no-constructor-return': 'error',
  'eslint/no-fallthrough': 'error',
  'eslint/no-case-declarations': 'error',
  'eslint/no-self-compare': 'error',
  'eslint/no-sequences': 'error',
  'eslint/no-unreachable-loop': 'error',
  'eslint/no-useless-assignment': 'error',
  'eslint/no-useless-return': 'error',
  'eslint/no-labels': 'error',
  'eslint/no-lone-blocks': 'error',
  'eslint/no-template-curly-in-string': 'error',
  'eslint/guard-for-in': 'error',
  'eslint/radix': 'error',
  'eslint/no-use-before-define': ['error', { classes: false, functions: false, variables: true }],
  'eslint/no-unused-vars': ['error', UNUSED_VARS_OPTIONS],
  // A swallowed failure needs a comment that states why. An empty `catch` states it by its form.
  'eslint/no-empty': ['error', { allowEmptyCatch: true }],
  // Debug output and dialogs that reach a user.
  'eslint/no-console': ['error', { allow: ['warn', 'error'] }],
  'eslint/no-alert': 'error',
  // Language features that hide what the code does.
  'eslint/no-proto': 'error',
  'eslint/no-prototype-builtins': 'error',
  'eslint/no-new-wrappers': 'error',
  'eslint/no-object-constructor': 'error',
  'eslint/no-array-constructor': 'error',
  'eslint/no-var': 'error',
  'eslint/new-cap': ['error', { capIsNew: false, newIsCap: true, properties: true }],
  'eslint/no-regex-spaces': 'error',
  'eslint/symbol-description': 'error',
  'eslint/no-restricted-globals': ['error', ...AMBIENT_GLOBALS],
  'typescript/no-implied-eval': 'error',
  'typescript/no-require-imports': 'error',
  'typescript/no-namespace': 'error',
  'typescript/no-unsafe-function-type': 'error',
  'typescript/no-empty-object-type': ['error', { allowInterfaces: 'always' }],
  'typescript/no-import-type-side-effects': 'error',
  'typescript/no-mixed-enums': 'error',
  'typescript/prefer-literal-enum-member': 'error',
  'typescript/ban-ts-comment': ['error', { 'ts-expect-error': 'allow-with-description' }],
  // A `const enum` disappears at compile time, and Vite compiles one file at a time.
  'oxc/no-const-enum': 'error',
  'oxc/bad-bitwise-operator': 'error',
  // Modules.
  'import/no-cycle': ['error', { ignoreTypes: true }],
  'import/no-duplicates': 'error',
  'import/no-mutable-exports': 'error',
  // No compiler reads the plain JavaScript, so a wrong name there fails only when the script runs.
  'import/named': 'error',
  'import/no-named-default': 'error',
  'antfu/import-dedupe': 'error',
  'antfu/no-import-dist': 'error',
  'antfu/no-import-node-modules-by-path': 'error',
  'node/handle-callback-err': ['error', '^(err|error)$'],
  'node/no-new-require': 'error',
  'node/no-path-concat': 'error',
  // Errors. A thrown string has no stack. The typed forms of these two rules report
  // `if (failure !== undefined) throw failure`, where the comparison narrows `unknown`.
  'eslint/no-throw-literal': 'error',
  'eslint/prefer-promise-reject-errors': 'error',
  'unicorn/error-message': 'error',
  'unicorn/throw-new-error': 'error',
  'unicorn/custom-error-definition': 'error',
  'unicorn/no-instanceof-array': 'error',
  'unicorn/no-negation-in-equality-check': 'error',
  'unicorn/no-unreadable-iife': 'error',
  'unicorn/no-useless-promise-resolve-reject': 'error',
  'unicorn/no-new-buffer': 'error',
  'unicorn/no-document-cookie': 'error',
  'unicorn/new-for-builtins': 'error',
  'unicorn/require-number-to-fixed-digits-argument': 'error',
  'unicorn/require-array-join-separator': 'error',
  'unicorn/no-abusive-eslint-disable': 'error',
  'promise/no-return-in-finally': 'error',
}

/** One spelling for each idea, so that a search finds it and a diff shows only a change. */
const IDIOM_RULES: OxlintConfig['rules'] = {
  'eslint/prefer-const': ['error', { destructuring: 'all', ignoreReadBeforeAssign: true }],
  'eslint/one-var': ['error', { initialized: 'never' }],
  'eslint/object-shorthand': ['error', 'always', { avoidQuotes: true, ignoreConstructors: false }],
  'eslint/prefer-arrow-callback': 'error',
  'eslint/prefer-template': 'error',
  'eslint/prefer-rest-params': 'error',
  'eslint/prefer-spread': 'error',
  'eslint/prefer-exponentiation-operator': 'error',
  'eslint/prefer-object-has-own': 'error',
  'eslint/prefer-regex-literals': ['error', { disallowRedundantWrapping: true }],
  'eslint/no-useless-computed-key': 'error',
  'eslint/no-multi-str': 'error',
  'eslint/yoda': 'error',
  'typescript/consistent-type-imports': ['error', {
    disallowTypeAnnotations: false,
    fixStyle: 'separate-type-imports',
    prefer: 'type-imports',
  }],
  'typescript/consistent-type-definitions': ['error', 'interface'],
  'typescript/method-signature-style': ['error', 'property'],
  'typescript/prefer-find': 'error',
  'typescript/prefer-function-type': 'error',
  'unicorn/consistent-empty-array-spread': 'error',
  'unicorn/escape-case': 'error',
  'unicorn/no-length-as-slice-end': 'error',
  'unicorn/no-unnecessary-slice-end': 'error',
  'unicorn/number-literal-case': 'error',
  'unicorn/prefer-array-flat': 'error',
  'unicorn/prefer-array-some': 'error',
  'unicorn/prefer-classlist-toggle': 'error',
  'unicorn/prefer-date-now': 'error',
  'unicorn/prefer-dom-node-text-content': 'error',
  'unicorn/prefer-includes': 'error',
  'unicorn/prefer-keyboard-event-key': 'error',
  'unicorn/prefer-node-protocol': 'error',
  'unicorn/prefer-optional-catch-binding': 'error',
  'unicorn/prefer-number-properties': ['error', { checkInfinity: false, checkNaN: false }],
  'unicorn/prefer-regexp-test': 'error',
}

/**
 * Mistakes inside a regular expression. A pattern that backtracks without a limit hangs the
 * page on a long line, and a pattern that matches less than it shows passes its tests.
 */
const REGEX_RULES: OxlintConfig['rules'] = Object.fromEntries([
  'confusing-quantifier',
  'control-character-escape',
  'no-contradiction-with-assertion',
  'no-dupe-characters-character-class',
  'no-dupe-disjunctions',
  'no-empty-alternative',
  'no-empty-capturing-group',
  'no-empty-group',
  'no-empty-lookarounds-assertion',
  'no-empty-string-literal',
  'no-escape-backspace',
  'no-extra-lookaround-assertions',
  'no-invisible-character',
  'no-lazy-ends',
  'no-legacy-features',
  'no-misleading-capturing-group',
  'no-misleading-unicode-character',
  'no-missing-g-flag',
  'no-non-standard-flag',
  'no-obscure-range',
  'no-optional-assertion',
  'no-potentially-useless-backreference',
  'no-super-linear-backtracking',
  'no-unused-capturing-group',
  'no-useless-assertions',
  'no-useless-dollar-replacements',
  'no-useless-escape',
  'no-useless-flag',
  'no-useless-lazy',
  'no-useless-quantifier',
  'no-useless-set-operand',
  'optimal-lookaround-quantifier',
  'optimal-quantifier-concatenation',
  'strict',
].map(rule => [`regexp/${rule}`, 'error']))

/**
 * The rules of `eslint-plugin-jsdoc` that `./jsdocPlugin.ts` loads, each with the text of the
 * tag that it checks. oxlint does not implement these rules itself.
 *
 * Do not add `check-alignment`, `check-types`, `multiline-blocks` or `no-multi-asterisks`.
 * Each one visits every node of a file, and the four add about five seconds to a lint of 18.
 */
export const JSDOC_PLUGIN_RULES = {
  'check-param-names': '@param',
  'require-returns-check': '@return',
  'require-yields-check': '@yield',
}

/**
 * Mistakes inside a JSDoc comment. No compiler compares a tag with the code, so a tag survives
 * a rename of the parameter that it describes, and the reader then trusts a sentence about
 * nothing. The `correctness` category turns on more rules of the `jsdoc` plugin.
 *
 * No rule asks for a comment. A comment with one `@param` needs one for each parameter.
 */
const JSDOC_RULES: OxlintConfig['rules'] = {
  'jsdoc/check-access': 'error',
  // Reports a misspelled tag, such as `@parm`, which every other rule skips.
  'jsdoc/check-tag-names': ['error', { definedTags: ['vitest-environment'] }],
  'jsdoc/empty-tags': 'error',
  // Reports `/* @param`, which has one star, so every other JSDoc rule skips it.
  'jsdoc/no-bad-blocks': 'error',
  'jsdoc/require-param-name': 'error',
  'jsdoc/require-returns-description': 'error',
  ...Object.fromEntries(Object.keys(JSDOC_PLUGIN_RULES).map(rule => [`jsdoc-js/${rule}`, 'error'])),
}

/** The rules of this repository that hold for every file. `./leapmuxPlugin.ts` gives the reasons. */
const LEAPMUX_RULES: OxlintConfig['rules'] = {
  'leapmux/no-dom-title': 'error',
  'leapmux/no-line-start-whitespace-run': 'error',
}

/** Every rule that holds for every file. */
export const SHARED_RULES: NonNullable<OxlintConfig['rules']> = {
  ...REJECTED_RULES,
  ...SYNTAX_RULES,
  ...TYPED_RULES,
  ...IDIOM_RULES,
  ...REGEX_RULES,
  ...JSDOC_RULES,
  ...LEAPMUX_RULES,
  ...FORMAT_RULES,
}

/** The categories that are on as a whole. */
export const CATEGORIES: NonNullable<OxlintConfig['categories']> = {
  correctness: 'error',
  suspicious: 'error',
  perf: 'error',
}

/** The options that every run obeys, so that no command line has to repeat them. */
export const OPTIONS: NonNullable<OxlintConfig['options']> = {
  typeAware: true,
  denyWarnings: true,
  // A comment that disables nothing hides the next mistake on its line.
  reportUnusedDisableDirectives: 'error',
  // Only `oxlint-disable` works. A comment for the former linter must not stay in effect.
  respectEslintDisableDirectives: false,
}

/** The rules of a test under Vitest or `bun test`. The names of the rules say `vitest` for both. */
export const TEST_RULES: NonNullable<OxlintOverride['rules']> = {
  // A focused test turns off every other test, and the run stays green.
  'vitest/no-focused-tests': 'error',
  'vitest/no-identical-title': 'error',
  'vitest/no-duplicate-hooks': 'error',
  'vitest/no-import-node-test': 'error',
  'vitest/no-interpolation-in-snapshots': 'error',
  'vitest/no-mocks-import': 'error',
  'vitest/no-test-return-statement': 'error',
  'vitest/no-unneeded-async-expect-function': 'error',
  'vitest/prefer-hooks-in-order': 'error',
  // A specific matcher prints the value that failed. `expect(list.length).toBe(3)` prints
  // two numbers, and `expect(list).toHaveLength(3)` prints the list. After `--fix`, put back
  // the message of `expect(value, message)`, because the fix deletes it.
  'vitest/no-alias-methods': 'error',
  'vitest/prefer-equality-matcher': 'error',
  'vitest/prefer-to-be': 'error',
  'vitest/prefer-to-contain': 'error',
  'vitest/prefer-to-have-been-called-times': 'error',
  'vitest/prefer-to-have-length': 'error',
  'vitest/consistent-test-it': ['error', { fn: 'it', withinDescribe: 'it' }],
  // `it` continues the sentence of its title. A `describe` gives the SYMBOL under test, so
  // it keeps the capitals: `describe('DirectoryTree')`.
  // `src/test-support/noMangledTestTitles.test.ts` holds the other half: a title must not
  // spell a known name with its capitals removed.
  'vitest/prefer-lowercase-title': ['error', { ignore: ['describe'] }],
  // Reports `const rejected = expect(open).rejects.toThrow()`, which a test awaits later on
  // purpose. `no-floating-promises` reports a lost assertion, and `leapmux/no-bare-expect`
  // reports an `expect` without a matcher.
  'vitest/valid-expect': 'off',
  // Reports `expect(next > previous)` for two strings, such as the ranks of `lexorank`, and
  // `toBeGreaterThan` accepts numbers only.
  'vitest/prefer-comparison-matcher': 'off',
  'vitest/valid-title': ['error', { ignoreTypeOfDescribeName: true, ignoreTypeOfTestName: true }],
  // Reports `expect.objectContaining` and an assertion inside a helper callback.
  'vitest/no-conditional-expect': 'off',
  'vitest/no-standalone-expect': 'off',
  // Reads the word `it` at the start of a comment line as a test.
  'vitest/no-commented-out-tests': 'off',
  // `vi.fn()` takes its type from the property that receives it.
  'vitest/require-mock-type-parameters': 'off',
}

/**
 * The rules that relax for the code of tests: the tests, their helpers, and their fixtures.
 *
 * A test supplies a value that its subject must survive, so it breaks a rule about good
 * values on purpose. No rule about a promise, an assertion or a comparison relaxes here: a
 * mistake of that kind makes a test pass.
 */
export const TEST_CODE_RULES: NonNullable<OxlintOverride['rules']> = {
  // A double reads a `Request` as text, spreads a DOM object, and names no error class.
  'typescript/no-base-to-string': 'off',
  'typescript/no-misused-spread': 'off',
  'typescript/restrict-template-expressions': 'off',
  'unicorn/custom-error-definition': 'off',
  // Both sides of a comparison sort the same way, so the order itself does not matter.
  'typescript/require-array-sort-compare': 'off',
  // A test drives the legacy form of an API that the code still supports.
  'typescript/no-deprecated': 'off',
  // An empty class is a double that only its identity matters for.
  'typescript/no-extraneous-class': 'off',
}
