import type { OxlintOverride } from 'oxlint'
import {
  AMBIENT_GLOBALS,
  PLUGINS,
  TEST_CODE_RULES,
  TEST_RULES,
  UNUSED_VARS_OPTIONS,
} from './shared.ts'

// The rules of the web app and of its tests. `oxlint.config.ts` at the repository root adds
// these overrides to the rules that every file obeys. A pattern is relative to that file.

const TESTS = ['frontend/**/*.test.ts', 'frontend/**/*.test.tsx']

/** The tests, and the modules that only tests import. */
const TEST_SUPPORT = [...TESTS, 'frontend/src/test-support/**', 'frontend/**/*.test-support.ts', 'frontend/**/*.test-support.tsx', 'frontend/**/*.testkit.ts']

const STORAGE_MESSAGE = 'Route browser storage through ~/lib/browserStorage.'
const INDEXED_DB_MESSAGE = 'Open IndexedDB through ~/lib/idb (createIdbConnection).'

/**
 * The storage globals, and the module that owns each one.
 *
 * Every access to browser storage goes through `~/lib/browserStorage`, which composes the
 * key of the account and the `{ v, e }` envelope. A direct call skips both: a second
 * account on the browser can read the value, and the next page-load sweep deletes it, so
 * the feature works once and then silently forgets its state on every reload.
 *
 * `indexedDB` is confined the same way, one layer down: a raw `indexedDB.open` skips the
 * schema check that deletes and rebuilds a drifted database, so the store opens in the
 * wrong shape and fails at the first cursor.
 *
 * The rules match a reference to the global, not one spelling of it: `localStorage['k'] = v`
 * and `const s = sessionStorage` write the same broken entry.
 */
const STORAGE_GLOBALS = [
  { name: 'localStorage', message: STORAGE_MESSAGE },
  { name: 'sessionStorage', message: STORAGE_MESSAGE },
  { name: 'indexedDB', message: INDEXED_DB_MESSAGE },
]

/** Globals of Node. A build replaces some of them, and a browser has none of them. */
const NODE_GLOBALS = [
  { name: 'process', message: 'A browser has no `process`. Read a build constant from `import.meta.env`, or import `node:process` in a script.' },
  { name: 'Buffer', message: 'A browser has no `Buffer`. Use `Uint8Array`, or import `node:buffer` in a script.' },
]

/**
 * The rules of the React plugin that a category turns on and that describe the React
 * runtime: hooks, keys, class components, and the React Compiler. Solid has none of them.
 * The plugin is on for its few rules about HTML.
 */
const REACT_RUNTIME_RULES = [
  'capitalized-calls',
  'error-boundaries',
  'exhaustive-deps',
  'exhaustive-effect-dependencies',
  'forward-ref-uses-ref',
  'globals',
  'hooks',
  'immutability',
  'incompatible-library',
  'jsx-key',
  'jsx-no-constructed-context-values',
  'jsx-no-undef',
  'memo-dependencies',
  'no-array-index-key',
  'no-children-prop',
  'no-deriving-state-in-effects',
  'no-namespace',
  'no-object-type-as-default-prop',
  'no-render-return-value',
  'no-unstable-nested-components',
  'preserve-manual-memoization',
  'purity',
  'react-in-jsx-scope',
  'refs',
  'set-state-in-effect',
  'set-state-in-render',
  'static-components',
  'style-prop-object',
  'use-memo',
  'void-use-memo',
]

/** The overrides for `frontend/`. A later entry wins over an earlier one. */
export const WEB_APP_OVERRIDES: OxlintOverride[] = [
  {
    files: ['frontend/**/*.tsx'],
    plugins: [...PLUGINS, 'jsx-a11y'],
    rules: {
      // A composite widget keeps the focus on its container and moves a marker through its
      // rows, so a row has a click handler and neither a role nor a tab stop of its own.
      'jsx-a11y/click-events-have-key-events': 'off',
      'jsx-a11y/interactive-supports-focus': 'off',
      'jsx-a11y/no-interactive-element-to-noninteractive-role': 'off',
      'jsx-a11y/no-noninteractive-element-interactions': 'off',
      'jsx-a11y/no-noninteractive-element-to-interactive-role': 'off',
      'jsx-a11y/no-noninteractive-tabindex': 'off',
      'jsx-a11y/no-static-element-interactions': 'off',
      // A scroll container and a table keep their role after a style sheet changes `display`.
      'jsx-a11y/no-redundant-roles': 'off',
      'jsx-a11y/prefer-tag-over-role': 'off',
      // A dialog and a filter field take the focus when the user opens them.
      'jsx-a11y/no-autofocus': 'off',
      // Reports an empty table cell, and a button that takes its label from a component.
      'jsx-a11y/control-has-associated-label': 'off',
      // The text of a label can sit inside the elements that lay it out.
      'jsx-a11y/label-has-associated-control': ['error', { depth: 4 }],
      // A native checkbox with `role="switch"` states `aria-checked` through its own state.
      'jsx-a11y/role-has-required-aria-props': 'off',
      // Rejects `aria-description`, which ARIA 1.3 permits on every role.
      'jsx-a11y/role-supports-aria-props': 'off',
    },
  },
  {
    files: ['frontend/**/*.tsx'],
    rules: {
      // `ref={element}` assigns the variable, and the rule does not see it.
      'eslint/no-unassigned-vars': 'off',
      'solid/components-return-once': 'error',
      'solid/event-handlers': 'error',
      'solid/imports': 'error',
      'solid/jsx-no-duplicate-props': 'error',
      'solid/jsx-no-script-url': 'error',
      'solid/no-destructure': 'error',
      'solid/no-innerhtml': ['error', { allowStatic: true }],
      'solid/no-react-deps': 'error',
      'solid/no-react-specific-props': 'error',
      'solid/prefer-for': 'error',
      // `run` and `formHandler` of `useDialogSubmit` call their callback synchronously
      // inside an event handler, so the callback reads the props before the next update.
      'solid/reactivity': ['error', { customReactiveFunctions: ['run', 'formHandler'] }],
      'solid/self-closing-comp': 'error',
      'solid/style-prop': 'error',
    },
  },
  {
    // The markup that ships. A fixture button of a test stands in no form.
    files: ['frontend/**/*.tsx'],
    excludeFiles: TESTS,
    plugins: [...PLUGINS, 'react'],
    rules: {
      ...Object.fromEntries(REACT_RUNTIME_RULES.map(rule => [`react/${rule}`, 'off'])),
      // A button without a type submits the form around it.
      'react/button-has-type': 'error',
      'react/iframe-missing-sandbox': 'error',
      'react/jsx-no-comment-textnodes': 'error',
      'react/jsx-no-target-blank': 'error',
      'react/void-dom-elements-no-children': 'error',
    },
  },
  {
    // The code that ships.
    files: ['frontend/src/**/*.ts', 'frontend/src/**/*.tsx'],
    excludeFiles: TEST_SUPPORT,
    rules: {
      'typescript/no-explicit-any': 'error',
      // A module that waits at its top level delays every module that imports it.
      'antfu/no-top-level-await': 'error',
      'chat-pipeline/no-forbidden-assertion': 'error',
    },
  },
  {
    files: ['frontend/src/**/*.ts', 'frontend/src/**/*.tsx'],
    excludeFiles: TESTS,
    rules: {
      'leapmux/no-suspending-import': 'error',
      'eslint/no-restricted-globals': ['error', ...AMBIENT_GLOBALS, ...STORAGE_GLOBALS, ...NODE_GLOBALS],
      'eslint/no-restricted-properties': ['error', ...['window', 'globalThis'].flatMap(object =>
        STORAGE_GLOBALS.map(({ name, message }) => ({ object, property: name, message })))],
      // Every store declares a schema and takes a connection from the scaffold. A type
      // cannot open a database, so a store may still import `Table` to type its rows.
      'eslint/no-restricted-imports': ['error', {
        paths: [{ name: 'dexie', message: INDEXED_DB_MESSAGE, allowTypeImports: true }],
      }],
    },
  },
  {
    // These modules ARE the storage layer, so they spell the raw globals.
    files: ['frontend/src/lib/browserStorage.ts', 'frontend/src/lib/browserStorageDb.ts', 'frontend/src/lib/idb.ts'],
    rules: {
      'eslint/no-restricted-globals': ['error', ...AMBIENT_GLOBALS, ...NODE_GLOBALS],
      'eslint/no-restricted-properties': 'off',
    },
  },
  {
    // The one module that constructs a Dexie, paired with the check of its shape.
    files: ['frontend/src/lib/idb.ts'],
    rules: { 'eslint/no-restricted-imports': 'off' },
  },
  {
    // The architecture of the chat pipeline. These rules read types.
    files: ['frontend/src/components/chat/**/*.ts', 'frontend/src/components/chat/**/*.tsx'],
    excludeFiles: TESTS,
    rules: {
      'chat-pipeline/layer-imports': 'error',
      'chat-pipeline/no-provider-decision': 'error',
      'chat-pipeline/plugin-registration-only': 'error',
    },
  },
  {
    files: ['frontend/src/components/chat/providers/**/*.tsx'],
    excludeFiles: [
      ...TESTS,
      // These helpers render a component for the tests of one provider.
      'frontend/src/components/chat/providers/acp/testUtils.tsx',
      'frontend/src/components/chat/providers/zcode/testUtils.tsx',
    ],
    rules: { 'leapmux/no-provider-markup': 'error' },
  },
  {
    files: ['frontend/tests/e2e/**/*.ts'],
    excludeFiles: [...TESTS, 'frontend/tests/e2e/helpers/providerWorkingDir.ts'],
    rules: { 'leapmux/no-handmade-working-dir': 'error' },
  },
  {
    // Playwright reads the parameter pattern of a test and of a fixture. A name in the
    // pattern starts that fixture although the body never reads it, and a fixture that
    // needs no other one states an empty pattern.
    files: ['frontend/tests/e2e/**/*.ts'],
    excludeFiles: TESTS,
    rules: {
      'leapmux/no-bare-expect': 'error',
      'eslint/no-empty-pattern': ['error', { allowObjectPatternsAsParameters: true }],
      'eslint/no-unused-vars': ['error', {
        ...UNUSED_VARS_OPTIONS,
        argsIgnorePattern: '^(?:_.*|authenticatedWorkspace|workspace|leapmuxServer|separateHubWorker)$',
      }],
    },
  },
  {
    files: [...TEST_SUPPORT, 'frontend/tests/**', 'frontend/src/**/*.fixtures.ts', 'frontend/vitest.*.ts'],
    rules: TEST_CODE_RULES,
  },
  {
    files: TESTS,
    plugins: [...PLUGINS, 'vitest'],
    rules: {
      ...TEST_RULES,
      'leapmux/no-bare-expect': 'error',
      // `await fireEvent.click(button)` waits one microtask, and the assertion needs it.
      'typescript/await-thenable': 'off',
    },
  },
  {
    // A script reports on the console, and it reads the environment.
    files: ['frontend/scripts/**', 'frontend/tests/**', 'frontend/*.ts', 'frontend/oxlint/**'],
    rules: { 'eslint/no-console': 'off' },
  },
]
