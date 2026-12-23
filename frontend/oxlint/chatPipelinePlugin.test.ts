import { resolve } from 'node:path'
import { RuleTester } from 'oxlint/plugins-dev'
import { describe, it } from 'vitest'
import plugin from './chatPipelinePlugin'

RuleTester.describe = describe
RuleTester.it = it

/** A module of the chat model, as the importing file. The rule reads its path alone. */
const MODEL_FILE = resolve(import.meta.dirname, '../src/components/chat/model/probe.ts')

function modelImport(specifier: string): { name: string, code: string, filename: string } {
  return { name: specifier, code: `import { probe } from '${specifier}'\nvoid probe\n`, filename: MODEL_FILE }
}

// The model may import three pure modules of `../diff/` and no other. The rule matches the
// module path after it resolves the specifier, so each spelling of an allowed module passes,
// and a path that only resembles one fails.
//
// `src/test-support/lintRulesCoverTheirTrees.test.ts` covers the other rules through the real
// configuration, because they read types.
new RuleTester({ languageOptions: { parserOptions: { lang: 'ts' } } }).run('chat-pipeline/layer-imports', plugin.rules['layer-imports']!, {
  valid: [
    '../diff/diffBuilder',
    '../diff/diffTypes',
    '../diff/unifiedDiffParser',
    '../diff/diffBuilder.ts',
    '~/components/chat/diff/unifiedDiffParser',
    './toolCall',
  ].map(modelImport),
  invalid: [
    // The barrel re-exports `DiffViewer`, which draws.
    '../diff',
    '../diff/index',
    '../diff/DiffViewer',
    '../diff/diffWorkerClient',
    // A name that only starts with the name of an allowed module.
    '../diff/diffBuilderCache',
    // An allowed name in another directory.
    '../diff/legacy/diffBuilder',
    '~/components/common/diffTypes',
  ].map(specifier => ({
    ...modelImport(specifier),
    errors: [{ messageId: 'forbiddenImport', data: { specifier } }],
  })),
})
