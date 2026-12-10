import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { createTaskCacheFixtures, run, write } from './task-cache-test-support.mjs'

const { fixture, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

describe('task build cache workspace manifests', () => {
  it.each([
    'generate-sqlc-hub',
    'generate-sqlc-worker',
    'build-cli-commands',
    'build-backend',
    'build-backend-docker',
    'build-desktop-sidecar',
    'lint-backend',
    'lint-backend-cross-os',
    'lint-desktop',
    'lint-desktop-cross-os',
  ])('checks every Go workspace manifest for %s', (target) => {
    const dir = fixture()
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const task = config.tasks[target]
    // Isolate this task's input check from its prerequisite producers.
    task.deps = []
    task.generates = []
    task.vars = { ...task.vars, RUST_CONTEXT: 'rust-test', OUTPUTS: [] }
    writeFileSync(file, Bun.YAML.stringify(config))
    expect(run(dir, target)).toEqual([target])
    expect(run(dir, target)).toEqual([])
    for (const input of [
      'go.work',
      'go.work.sum',
      'backend/go.mod',
      'backend/go.sum',
      'desktop/go/go.mod',
      'desktop/go/go.sum',
      ...GO_TOOL_MODULES.flatMap(file => [
        file,
        file.replace('go.mod', 'go.sum'),
      ]),
      'scripts/go-tools.mjs',
      'scripts/run-go-tool.mjs',
    ]) {
      write(dir, input, 'changed workspace manifest')
      expect(run(dir, target), input).toEqual([target])
    }
  })
})
