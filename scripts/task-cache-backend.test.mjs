import { cpSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { createTaskCacheFixtures, hostPlatform, productionTaskfile, root, run, write } from './task-cache-test-support.mjs'

const { fixture, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

describe('task build cache backend', () => {
  it.each([
    'generate-sqlc-hub',
    'generate-sqlc-worker',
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

  it.each([
    'VERSION=2.0.0',
    'COMMIT_HASH=def456',
    'BRANCH=feature',
    'BUILD_TIME=explicit',
  ])('invalidates build-backend on changed build metadata: %s', (option) => {
    const dir = fixture()
    run(dir, 'build-backend')
    expect(run(dir, 'build-backend', option)).toContain('build-backend')
    expect(run(dir, 'build-backend', option)).toEqual([])
    expect(run(dir, 'build-backend')).toContain('build-backend')
  })

  it('rebuilds the backend after a migration changes but ignores a test-only edit', () => {
    const dir = fixture()
    expect(run(dir, 'build-backend')).toContain('build-backend')
    expect(run(dir, 'build-backend')).toEqual([])
    write(dir, 'backend/main_test.go', 'test edit')
    expect(run(dir, 'build-backend')).toEqual([])
    write(dir, 'backend/internal/hub/store/sqlite/db/migrations/001.sql', 'changed SQL')
    expect(run(dir, 'build-backend')).toEqual(['generate-sqlc-hub', 'build-backend'])
  })

  it('rechecks the host binary after a Docker build', () => {
    const dir = fixture()
    run(dir, 'build-backend')
    run(dir, 'build-backend-docker')
    expect(run(dir, 'build-backend')).toEqual(hostPlatform.os === 'windows'
      ? []
      : ['build-backend'])
  })

  it.each([
    'build-backend',
    'build-backend-docker',
    'lint-backend',
    'lint-backend-cross-os',
  ])('invalidates %s when a CLI embed changes', (target) => {
    const dir = fixture()
    const guide = 'backend/internal/cli/control/cmd/guide/agent-guide.md'
    const completion = 'backend/cmd/leapmux/completion_elvish.elv'
    const nushellCompletion = 'backend/cmd/leapmux/completion_nushell.nu'
    write(dir, guide, 'original guide')
    write(dir, completion, '# original completion')
    write(dir, nushellCompletion, '# original Nushell completion')
    expect(run(dir, target)).toContain(target)
    expect(run(dir, target)).toEqual([])
    write(dir, guide, 'revised guide')
    expect(run(dir, target)).toEqual([target])
    write(dir, completion, '# revised completion')
    expect(run(dir, target)).toEqual([target])
    write(dir, nushellCompletion, '# revised Nushell completion')
    expect(run(dir, target)).toEqual([target])
  })

  it.each([
    'build-backend',
    'build-backend-docker',
    'lint-backend',
    'lint-backend-cross-os',
    'build-desktop-sidecar',
  ])('re-embeds skills and invalidates %s when a skill source changes', (target) => {
    const dir = fixture()
    cpSync(join(root, 'scripts/sync-generated.mjs'), join(dir, 'scripts/sync-generated.mjs'))
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    config.tasks['embed-skills'].cmds = productionTaskfile.tasks['embed-skills'].cmds
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'versions.env', '')
    write(dir, 'backend/internal/skills/catalog.embed', 'package catalog\n\nimport "embed"\n\n//go:embed files\nvar FS embed.FS\n')
    write(dir, 'skills/leapmux/SKILL.md', '# original skill\n')
    expect(run(dir, target)).toContain(target)
    expect(readFileSync(join(dir, 'backend/internal/skills/generated/catalog/files/leapmux/SKILL.md'), 'utf8')).toBe('# original skill\n')
    expect(run(dir, target)).toEqual([])
    write(dir, 'skills/leapmux/SKILL.md', '# revised skill\n')
    expect(run(dir, target)).toEqual([target])
    expect(readFileSync(join(dir, 'backend/internal/skills/generated/catalog/files/leapmux/SKILL.md'), 'utf8')).toBe('# revised skill\n')
    expect(run(dir, target)).toEqual([])
    write(dir, 'backend/internal/skills/catalog.embed', 'package catalog\n\nimport "embed"\n\n// Revised comment\n//go:embed files\nvar FS embed.FS\n')
    expect(run(dir, target)).toEqual([target])
    expect(run(dir, target)).toEqual([])
  })

  it('exports the Docker target and CGO options to the Go compiler', () => {
    const dir = fixture()
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const dockerBuild = productionTaskfile.tasks['build-backend-docker'].cmds.find(cmd => typeof cmd === 'string' && cmd.includes('go build'))
    const task = config.tasks['build-backend-docker']
    task.cmds = task.cmds.map(cmd => cmd === 'bun fixture.mjs build-backend-docker'
      ? dockerBuild.replace('go build', 'bun record-env.mjs')
      : cmd)
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'backend/record-env.mjs', `
import { writeFileSync } from 'node:fs'
const { CGO_ENABLED, GOOS, GOARCH } = process.env
writeFileSync('observed.json', JSON.stringify({ CGO_ENABLED, GOOS, GOARCH }))
writeFileSync('../leapmux', 'docker')
`)
    run(dir, 'build-backend-docker')
    expect(JSON.parse(readFileSync(join(dir, 'backend/observed.json'), 'utf8'))).toEqual({ CGO_ENABLED: '0', GOOS: 'linux', GOARCH: 'amd64' })
  })

  it('passes build metadata as data through build-backend', () => {
    const dir = fixture()
    run(dir, 'build-backend')
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const command = productionTaskfile.tasks['build-backend'].cmds.find(cmd => typeof cmd === 'string' && cmd.includes('go build'))
    config.tasks['build-backend'].cmds = config.tasks['build-backend'].cmds.map(cmd =>
      cmd === 'bun fixture.mjs build-backend'
        ? command.replace('go build', 'bun metadata.mjs')
        : cmd,
    )
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'backend/metadata.mjs', `
import { writeFileSync } from 'node:fs'
writeFileSync('metadata-result', JSON.stringify({ args: process.argv.slice(2) }))
`)
    const branch = 'literal$((1+2))$(>injected)'
    run(dir, 'build-backend', `BRANCH=${branch}`)
    expect(existsSync(join(dir, 'backend', 'injected'))).toBe(false)
    const result = JSON.parse(readFileSync(join(dir, 'backend', 'metadata-result'), 'utf8'))
    expect(result.args.join(' ')).toContain(branch)
  })
})
