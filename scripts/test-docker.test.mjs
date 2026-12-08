import { spawnSync } from 'node:child_process'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'
import { scratchDirectories } from './test-support.mjs'

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

const root = resolve(import.meta.dirname, '..')
const yaml = path => Bun.YAML.parse(readFileSync(join(root, path), 'utf8'))
const actionSteps = path => yaml(path).runs.steps
const expression = body => `\${{ ${body} }}`

/** The image tasks, with the stage, the base image, and the default tag of each. */
const imageTasks = {
  'docker-build-alpine': { target: 'runtime', base: 'alpine-fixture', tag: 'leapmux:latest' },
  'docker-build-ubuntu': { target: 'runtime', base: 'ubuntu-fixture', tag: 'leapmux:ubuntu' },
  'docker-build-alpine-browser': { target: 'runtime-browser', base: 'alpine-fixture', tag: 'leapmux:browser' },
  'docker-build-ubuntu-browser': { target: 'runtime-browser', base: 'ubuntu-fixture', tag: 'leapmux:ubuntu-browser' },
}

/**
 * Writes a Taskfile with the image tasks of the real one, whose build only
 * records its arguments, one JSON line per build, in `recorded`.
 */
function writeImageTaskfile(dir) {
  const source = yaml('Taskfile.yaml')
  const tasks = Object.fromEntries([
    'docker-build',
    ...Object.keys(imageTasks),
  ].map(name => [name, source.tasks[name]]))
  tasks['docker-build-image'] = {
    ...source.tasks['docker-build-image'],
    cmds: source.tasks['docker-build-image'].cmds.map(command => command.replace('docker buildx build', 'bun record.mjs buildx build')),
  }
  const vars = Object.fromEntries([
    'BUF_VERSION',
    'TASK_VERSION',
    'S6_OVERLAY_VERSION',
    'BUN_VERSION',
    'NODE_VERSION',
    'GOLANG_VERSION',
    'VERSION',
    'COMMIT_HASH',
    'COMMIT_TIME',
  ].map(key => [key, 'fixture']))
  writeFileSync(join(dir, 'Taskfile.json'), JSON.stringify({
    version: '3',
    // The real Taskfile runs each task once unless the task says otherwise.
    run: source.run,
    vars: { ...vars, ALPINE_IMAGE: 'alpine-fixture', UBUNTU_IMAGE: 'ubuntu-fixture' },
    tasks,
  }))
  writeFileSync(join(dir, 'record.mjs'), 'import {appendFileSync} from \'node:fs\';appendFileSync(\'recorded\',JSON.stringify(process.argv.slice(2))+\'\\n\')\n')
}

function runImageTask(dir, name, assignments = []) {
  return spawnSync('task', [
    '--taskfile',
    join(dir, 'Taskfile.json'),
    name,
    ...assignments,
  ], {
    cwd: dir,
    encoding: 'utf8',
    env: {
      ...process.env,
      PLATFORM: '',
      LOAD: '',
      TAG: '',
    },
  })
}

function recordedBuilds(dir) {
  return readFileSync(join(dir, 'recorded'), 'utf8').trim().split('\n').map(line => JSON.parse(line))
}

const argument = (args, flag) => args[args.indexOf(flag) + 1]

describe('docker image tests', () => {
  it('evaluates Task defaults, load selection, and multi-platform refusal', () => {
    const cases = [
      {
        platform: 'linux/arm64',
        load: 'true',
        ok: true,
        loaded: true,
      },
      { platform: 'linux/amd64,linux/arm64', load: 'true', ok: false },
      {
        platform: 'linux/amd64,linux/arm64',
        load: 'false',
        ok: true,
        loaded: false,
      },
      { platform: 'linux/arm64', ok: true, loaded: false },
      { ok: true, loaded: false },
    ]
    for (const [name, image] of Object.entries(imageTasks)) {
      for (const scenario of cases) {
        const dir = scratch.create('docker-task-load')
        writeImageTaskfile(dir)
        const result = runImageTask(dir, name, [
          ...(scenario.platform
            ? [`PLATFORM=${scenario.platform}`]
            : []),
          ...(scenario.load
            ? [`LOAD=${scenario.load}`]
            : []),
        ])
        expect(result.status === 0, result.stdout + result.stderr).toBe(scenario.ok)
        expect(existsSync(join(dir, 'recorded'))).toBe(scenario.ok)
        if (scenario.ok) {
          const [args] = recordedBuilds(dir)
          expect(argument(args, '--platform')).toBe(scenario.platform ?? 'linux/amd64,linux/arm64')
          expect(args.includes('--load')).toBe(scenario.loaded)
          // Without --target, Buildx builds the last stage, the browser image.
          expect(argument(args, '--target')).toBe(image.target)
          expect(args).toContain(`BASE_IMAGE=${image.base}`)
          expect(argument(args, '-t')).toBe(image.tag)
        }
      }
    }
  })

  it('builds every image variant once for docker-build, and each takes TAG', () => {
    const dir = scratch.create('docker-task-all')
    writeImageTaskfile(dir)
    const result = runImageTask(dir, 'docker-build')
    expect(result.status, result.stdout + result.stderr).toBe(0)
    expect(recordedBuilds(dir).map(args => [
      argument(args, '--target'),
      argument(args, '-t'),
    ]))
      .toEqual(Object.values(imageTasks).map(image => [image.target, image.tag]))

    const tagged = scratch.create('docker-task-tag')
    writeImageTaskfile(tagged)
    expect(runImageTask(tagged, 'docker-build-ubuntu-browser', ['TAG=leapmux:mine']).status).toBe(0)
    expect(argument(recordedBuilds(tagged)[0], '-t')).toBe('leapmux:mine')
  })

  it('requires runtime tests for every published variant and architecture', () => {
    const steps = actionSteps('.github/actions/build-docker-image/action.yaml')
    const buildIndex = steps.findIndex(step => step.id === 'image')
    const browserBuildIndex = steps.findIndex(step => step.id === 'browser-image')
    const checkIndex = steps.findIndex(step => step.name === 'Test the image')
    const browserCheckIndex = steps.findIndex(step => step.name === 'Test the browser image')
    expect(steps[buildIndex].with.target).toBe('runtime')
    expect(steps[buildIndex].with.load).toBe(true)
    expect(steps[browserBuildIndex].with.target).toBe('runtime-browser')
    expect(steps[browserBuildIndex].with.load).toBe(true)
    expect(browserBuildIndex).toBeGreaterThan(buildIndex)
    expect(checkIndex).toBeGreaterThan(browserBuildIndex)
    expect(browserCheckIndex).toBeGreaterThan(checkIndex)
    expect(steps[checkIndex].run).toBe('node scripts/run-test-suite.mjs docker-image task test-docker IMAGE="$IMAGE"')
    expect(steps[browserCheckIndex].run).toBe('node scripts/run-test-suite.mjs docker-image-browser task test-docker IMAGE="$IMAGE"')
    const upload = steps.findIndex(step => step.uses === './.github/actions/upload-test-results')
    expect(upload).toBeGreaterThan(browserCheckIndex)
    expect(steps[upload].if).toBe('always()')
    expect(steps[checkIndex].env.IMAGE).toBe(expression('steps.image.outputs.imageid'))
    expect(steps[browserCheckIndex].env.IMAGE).toBe(expression('steps.browser-image.outputs.imageid'))
    for (const idx of [checkIndex, browserCheckIndex]) {
      expect(steps[idx].if).toBeUndefined()
      expect(steps[idx]['continue-on-error']).toBeUndefined()
    }
    const job = yaml('.github/workflows/publish-container.yaml').jobs.build
    const build = job.steps.findIndex(step => step.uses === './.github/actions/build-docker-image')
    const digestIndices = job.steps
      .map((step, index) => (step.uses === './.github/actions/upload-docker-digest'
        ? index
        : -1))
      .filter(index => index >= 0)
    expect(digestIndices).toHaveLength(2)
    for (const digest of digestIndices) {
      expect(digest).toBeGreaterThan(build)
      expect(job.steps[digest].if).toBeUndefined()
    }
    expect(job.strategy.matrix.variant).toEqual([
      'alpine',
      'ubuntu',
    ])
    expect(job.strategy.matrix.arch).toEqual(['amd64', 'arm64'])
  })

  it('runs cleanup once after every variant publishes and serializes the two publishers', () => {
    const workflowPath = '.github/workflows/publish-container.yaml'
    const snapshot = yaml('.github/workflows/docker.yaml').jobs.publish
    const release = yaml('.github/workflows/release.yaml').jobs
    for (const caller of [snapshot, release.docker]) {
      expect(caller.uses).toBe(`./${workflowPath}`)
      expect(caller.concurrency).toEqual({ 'group': 'publish-container', 'cancel-in-progress': false, 'queue': 'max' })
      expect(caller.permissions.packages).toBe('write')
    }
    expect(release.docker.with.version).toBe(expression('inputs.version'))
    expect(release['publish-release'].needs).toContain('docker')
    const { build, merge, prune } = yaml(workflowPath).jobs
    expect(build.steps[0].with.ref).toContain('refs/tags/v{0}')
    expect(merge.needs).toBe('build')
    expect(merge.strategy.matrix.include).toEqual([
      { variant: 'alpine', suffix: '' },
      { variant: 'ubuntu', suffix: '-ubuntu' },
      { variant: 'alpine-browser', suffix: '-browser' },
      { variant: 'ubuntu-browser', suffix: '-ubuntu-browser' },
    ])
    // A pattern such as digest-alpine-* would also take the digests of
    // alpine-browser, whose files have the same names.
    const downloads = merge.steps.filter(step => String(step.uses).startsWith('actions/download-artifact@'))
    expect(downloads.map(step => step.with)).toEqual(['amd64', 'arm64'].map(arch => ({
      name: `digest-${expression('matrix.variant')}-${arch}`,
      path: `${expression('runner.temp')}/digests/${expression('matrix.variant')}`,
    })))
    expect(prune.needs).toBe('merge')
    expect(prune.if).toBe('github.repository == \'leapmux/leapmux\'')
    expect(prune.strategy).toBeUndefined()
    expect(prune.permissions).toEqual({ contents: 'read', packages: 'write' })
    const cleanup = prune.steps.find(step => step.run === 'node scripts/prune-container-versions.mjs')
    expect(cleanup.env.GH_TOKEN).toBe(expression('github.token'))
    expect(cleanup['continue-on-error']).toBe(true)
  })

  it('publishes dev and release tags only when both architecture digests are valid', () => {
    const { merge } = yaml('.github/workflows/publish-container.yaml').jobs
    const publish = merge.steps.find(step => step.name === 'Publish multi-architecture image')
    const image = 'ghcr.io/leapmux/leapmux'
    const amd64 = `sha256:${'a'.repeat(64)}`
    const arm64 = `sha256:${'b'.repeat(64)}`
    const directory = scratch.create('docker-publish-digests')
    const run = (version, suffix) => spawnSync('bash', [
      '-eo',
      'pipefail',
      '-c',
      `docker() { printf '%s\\n' "$@"; }\n${publish.run}`,
    ], {
      cwd: directory,
      encoding: 'utf8',
      env: {
        ...process.env,
        REGISTRY: 'ghcr.io',
        IMAGE_NAME: 'leapmux/leapmux',
        DIGEST_DIR: '.',
        VERSION: version,
        SUFFIX: suffix,
      },
    })
    writeFileSync(join(directory, 'amd64'), amd64)
    expect(run('', '').status).not.toBe(0)
    writeFileSync(join(directory, 'arm64'), 'invalid')
    expect(run('1.2.3', '').status).not.toBe(0)
    writeFileSync(join(directory, 'arm64'), arm64)
    for (const [version, suffix, tags] of [
      [
        '',
        '',
        ['dev'],
      ],
      [
        '',
        '-ubuntu',
        ['dev-ubuntu'],
      ],
      [
        '1.2.3',
        '',
        ['1.2.3', '1', 'latest'],
      ],
      [
        '1.2.3',
        '-ubuntu',
        ['1.2.3-ubuntu', '1-ubuntu', 'latest-ubuntu'],
      ],
      [
        '',
        '-browser',
        ['dev-browser'],
      ],
      [
        '1.2.3',
        '-browser',
        ['1.2.3-browser', '1-browser', 'latest-browser'],
      ],
      [
        '',
        '-ubuntu-browser',
        ['dev-ubuntu-browser'],
      ],
      [
        '1.2.3',
        '-ubuntu-browser',
        ['1.2.3-ubuntu-browser', '1-ubuntu-browser', 'latest-ubuntu-browser'],
      ],
    ]) {
      const result = run(version, suffix)
      expect(result.status, result.stderr).toBe(0)
      expect(result.stdout.trim().split('\n')).toEqual([
        'buildx',
        'imagetools',
        'create',
        ...tags.flatMap(tag => ['-t', `${image}:${tag}`]),
        `${image}@${amd64}`,
        `${image}@${arm64}`,
      ])
    }
  })

  for (const [scenario, args] of [
    ['missing image', []],
    [
      'empty image',
      [''],
    ],
    [
      'option instead of an image',
      ['--help'],
    ],
    [
      'extra argument',
      ['image', 'extra'],
    ],
  ]) {
    it(`rejects ${scenario} before calling Docker`, () => {
      const result = spawnSync(process.execPath, [
        join(root, 'scripts/test-docker.mjs'),
        ...args,
      ], { encoding: 'utf8' })
      expect(result.status).not.toBe(0)
      expect(result.stderr).toContain('Usage: test-docker.mjs <image>')
      expect(result.stdout).not.toContain('Testing ')
    })
  }
})
