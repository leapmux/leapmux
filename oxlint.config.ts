import type { OxlintConfig } from 'oxlint'
import {
  CATEGORIES,
  JS_PLUGINS,
  OPTIONS,
  PLUGINS,
  SHARED_RULES,
  TEST_CODE_RULES,
  TEST_RULES,
} from './frontend/oxlint/shared.ts'
import { WEB_APP_OVERRIDES } from './frontend/oxlint/webApp.ts'

// The lint configuration of the whole repository. `task lint-frontend` runs it on frontend/,
// and `task lint-scripts` runs it on every other directory with JavaScript.
//
// The repository has no package.json at its root on purpose: its JavaScript toolchain belongs
// to frontend/. The imported modules resolve each package from there.
//
// ONE FILE, not one for each directory. oxlint reads `options` from the root configuration
// only, and an editor that opens the repository finds this file for every source file.

const config: OxlintConfig = {
  categories: CATEGORIES,
  options: OPTIONS,
  plugins: PLUGINS,
  jsPlugins: JS_PLUGINS,
  settings: {
    // Solid keeps the DOM name of the attribute.
    'jsx-a11y': { attributes: { for: ['for'] } },
  },
  ignorePatterns: [
    'frontend/src/generated/**',
    'frontend/public/**',
    'backend/internal/hub/generated/**',
    // React modules and pages that the element picker reads as the project of a user.
    'backend/internal/worker/browser/testdata/pick/**',
    // One function expression, which the Worker wraps before it evaluates it.
    'backend/internal/worker/browser/pick_source.js',
    // A Hugo template, not a script yet.
    'site/assets/js/pagefind-search.js',
  ],
  rules: SHARED_RULES,
  overrides: [
    {
      // Plain JavaScript has no compiler that reports an unknown name.
      files: ['**/*.js', '**/*.mjs', '**/*.cjs'],
      rules: {
        'eslint/no-undef': 'error',
        // It also has no annotation. These rules ask for one, or they judge a value by a type
        // that TypeScript can only guess.
        'typescript/await-thenable': 'off',
        'typescript/no-base-to-string': 'off',
        'typescript/no-unsafe-unary-minus': 'off',
        'typescript/require-array-sort-compare': 'off',
        'typescript/restrict-template-expressions': 'off',
        'typescript/use-unknown-in-catch-callback-variable': 'off',
      },
    },
    {
      files: ['**/*.cjs'],
      rules: { 'typescript/no-require-imports': 'off' },
    },
    {
      // These run under Bun or Node, and their output IS their interface.
      files: ['scripts/**', 'desktop/**', '.github/**', 'backend/**/*.mjs', 'frontend/scripts/**'],
      env: { node: true, es2026: true },
      globals: { Bun: 'readonly' },
      rules: { 'eslint/no-console': 'off' },
    },
    {
      // The Worker writes these declarations above the script.
      files: ['backend/internal/worker/agent/providers/*/steer_identity.mjs'],
      globals: { configuration: 'readonly', directoryPolicy: 'readonly' },
    },
    {
      // These run in a page, and nothing compiles them.
      files: ['site/assets/**', 'backend/internal/worker/browser/*.js'],
      env: { browser: true, es2026: true },
      // The binding that the Worker adds to the isolated world.
      globals: { __leapmuxSelect: 'readonly' },
    },
    {
      files: ['**/*.test.mjs'],
      plugins: [...PLUGINS, 'vitest'],
      env: { node: true, browser: true, es2026: true },
      globals: { Bun: 'readonly' },
      rules: {
        ...TEST_CODE_RULES,
        ...TEST_RULES,
        'leapmux/no-bare-expect': 'error',
      },
    },
    ...WEB_APP_OVERRIDES,
  ],
}

export default config
