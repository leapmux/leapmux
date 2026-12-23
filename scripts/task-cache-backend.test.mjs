import { cpSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { createTaskCacheFixtures, hostPlatform, platformTemplates, productionTaskfile, root, run, runWithEnv, write } from './task-cache-test-support.mjs'

const { fixture, cleanup } = createTaskCacheFixtures()
afterEach(cleanup)

describe('task build cache backend', () => {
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

  it('keeps lint-backend, lint-backend-cross-os, and build-cli-commands independent of frontend builds', () => {
    const dir = fixture()
    for (const target of ['lint-backend', 'lint-backend-cross-os', 'build-cli-commands']) {
      const first = run(dir, target)
      expect(first).toContain(target)
      expect(first).not.toContain('build-frontend')
      expect(first).not.toContain('embed-frontend')
    }
    write(dir, 'frontend/src/app.ts', 'frontend edit')
    for (const target of ['lint-backend', 'lint-backend-cross-os', 'build-cli-commands'])
      expect(run(dir, target)).toEqual([])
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
    const completion = 'backend/cmd/leapmux/completion_elvish.elv'
    const nushellCompletion = 'backend/cmd/leapmux/completion_nushell.nu'
    write(dir, completion, '# original completion')
    write(dir, nushellCompletion, '# original Nushell completion')
    expect(run(dir, target)).toContain(target)
    expect(run(dir, target)).toEqual([])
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

  // The environment turns cgo on, so the Linux recipe must override it. The
  // other systems have no glibc, and their recipes leave the choice alone.
  it.each([
    ['linux', '0'],
    ['darwin', '1'],
    ['windows', '1'],
  ])('builds the CLI for %s with CGO_ENABLED=%s', (os, expected) => {
    const platform = { ...hostPlatform, os }
    const dir = fixture(platform)
    const file = join(dir, 'Taskfile.yaml')
    const config = Bun.YAML.parse(readFileSync(file, 'utf8'))
    const command = platformTemplates(productionTaskfile, platform).tasks['build-backend'].cmds.find(cmd => typeof cmd === 'string' && cmd.includes('go build'))
    const task = config.tasks['build-backend']
    task.cmds = task.cmds.map(cmd => cmd === 'bun fixture.mjs build-backend'
      ? command.replace('go build', 'bun record-cgo.mjs')
      : cmd)
    writeFileSync(file, Bun.YAML.stringify(config))
    write(dir, 'backend/record-cgo.mjs', `
import { writeFileSync } from 'node:fs'
writeFileSync('observed-cgo', process.env.CGO_ENABLED ?? '')
writeFileSync(process.argv[process.argv.indexOf('-o') + 1], 'cli')
`)
    runWithEnv(dir, { CGO_ENABLED: '1' }, 'build-backend')
    expect(readFileSync(join(dir, 'backend/observed-cgo'), 'utf8')).toBe(expected)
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
