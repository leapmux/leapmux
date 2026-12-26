import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { createTaskCacheFixtures, run, write } from './task-cache-test-support.mjs'

const { fixture, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

const GO_WORKSPACE_TARGETS = [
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
]

/** A fixture that isolates the input check of `target` from its prerequisite producers. */
function isolatedFixture(target) {
  const dir = fixture()
  const file = join(dir, 'Taskfile.yaml')
  const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
  const task = config.tasks[target]
  task.deps = []
  task.generates = []
  task.vars = { ...task.vars, RUST_CONTEXT: 'rust-test', OUTPUTS: [] }
  writeFileSync(file, Bun.YAML.stringify(config))
  return dir
}

describe('task build cache workspace manifests', () => {
  it.each(GO_WORKSPACE_TARGETS)('checks every Go workspace manifest for %s', (target) => {
    const dir = isolatedFixture(target)
    expect(run(dir, target)).toEqual([target])
    expect(run(dir, target)).toEqual([])
    for (const input of [
      'go.work',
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

  // The go command writes go.work.sum while a build runs, and Git ignores the
  // file. As a source, it would make a build change its own input, so the next
  // unchanged build would run again.
  it.each(GO_WORKSPACE_TARGETS)('ignores the go.work.sum that a Go command writes for %s', (target) => {
    const dir = isolatedFixture(target)
    expect(run(dir, target)).toEqual([target])
    for (const contents of ['created checksums', 'changed checksums']) {
      write(dir, 'go.work.sum', contents)
      expect(run(dir, target), contents).toEqual([])
    }
  })
})
