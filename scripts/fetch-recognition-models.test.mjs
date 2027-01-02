import { createHash } from 'node:crypto'
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { rootActivePath } from './cache-policy.mjs'
import { defaultCacheDir, fetchModels, missingModels, parsePins, PINS_FILE } from './fetch-recognition-models.mjs'
import { scratchDirectories } from './test-support.mjs'

const scratch = scratchDirectories()
afterEach(scratch.cleanup)

const sha256 = content => createHash('sha256').update(content).digest('hex')

/** Two hosts with the models `a.onnx` and `b.yml`, and the calls that they got. */
function hosts(answers = {}) {
  const models = { 'a.onnx': 'the first model', 'b.yml': 'the second model' }
  const calls = []
  return {
    calls,
    models,
    pins: Object.entries(models).map(([file, content]) => ({
      sha256: sha256(content),
      size: content.length,
      file,
      urls: [`https://one.test/${file}`, `https://two.test/${file}`],
    })),
    download: async (url, destination) => {
      calls.push(url)
      const answer = answers[url] ?? models[url.split('/').pop()]
      if (answer instanceof Error)
        throw answer
      writeFileSync(destination, answer)
    },
  }
}

function directories() {
  const root = scratch.create('recognition-models')
  return { directory: join(root, 'models'), cacheDir: join(root, 'cache') }
}

const contents = directory => Object.fromEntries(readdirSync(directory).map(file => [file, readFileSync(join(directory, file), 'utf8')]))

describe('parsePins', () => {
  it('reads the pins of the companion, each with two hosts', () => {
    const pins = parsePins(readFileSync(PINS_FILE, 'utf8'))
    expect(pins.map(pin => pin.file)).toEqual(['lines.onnx', 'general.onnx', 'general.yml', 'korean.onnx', 'korean.yml'])
    for (const { file, urls } of pins) {
      // A branch or a tag can move, and the digest then refuses the file.
      expect(urls[0], file).toMatch(/^https:\/\/huggingface\.co\/PaddlePaddle\/[\w.-]+\/resolve\/[0-9a-f]{40}\/inference\.(?:onnx|yml)$/)
      expect(urls[1], file).toMatch(/^https:\/\/www\.modelscope\.cn\/models\/PaddlePaddle\/[\w.-]+\/resolve\/[0-9a-f]{40}\/inference\.(?:onnx|yml)$/)
      expect(urls).toHaveLength(2)
    }
  })

  it('refuses a line that it cannot use', () => {
    const digest = 'a'.repeat(64)
    for (const line of [
      '',
      '# only a comment',
      `${digest}  12  a.onnx`,
      `${digest}  12  a.onnx  http://one.test/a`,
      `${digest}  12  ../a.onnx  https://one.test/a`,
      `${digest}  0  a.onnx  https://one.test/a`,
      `${digest.slice(1)}  12  a.onnx  https://one.test/a`,
    ])
      expect(() => parsePins(line), line).toThrow('models.sha256')
  })
})

describe('fetchModels', () => {
  it('downloads each absent model once, and keeps it for the next worktree', async () => {
    const { pins, download, calls, models } = hosts()
    const { directory, cacheDir } = directories()
    expect(missingModels(pins, directory)).toHaveLength(2)
    expect(await fetchModels({ pins, directory, cacheDir, download })).toEqual(['a.onnx', 'b.yml'])
    expect(contents(directory)).toEqual(models)
    expect(missingModels(pins, directory)).toEqual([])
    expect(await fetchModels({ pins, directory, cacheDir, download })).toEqual([])

    const second = join(directory, '..', 'second')
    expect(await fetchModels({ pins, directory: second, cacheDir, download })).toEqual(['a.onnx', 'b.yml'])
    expect(contents(second)).toEqual(models)
    expect(calls).toEqual(['https://one.test/a.onnx', 'https://one.test/b.yml'])
  })

  it('replaces a file that differs, in the crate and in the cache', async () => {
    const { pins, download, calls, models } = hosts()
    const { directory, cacheDir } = directories()
    await fetchModels({ pins, directory, cacheDir, download })
    // The same size, so only the digest differs.
    writeFileSync(join(directory, 'a.onnx'), 'the first MODEL')
    writeFileSync(join(cacheDir, pins[0].sha256), 'the first MODEL')
    calls.length = 0
    expect(await fetchModels({ pins, directory, cacheDir, download })).toEqual(['a.onnx'])
    expect(contents(directory)).toEqual(models)
    expect(calls).toEqual(['https://one.test/a.onnx'])
  })

  it('uses the second host when the first one fails or has another file', async () => {
    const { pins, download, calls, models } = hosts({
      'https://one.test/a.onnx': new Error('HTTP 404'),
      'https://one.test/b.yml': 'a page that says sorry',
    })
    const { directory, cacheDir } = directories()
    await fetchModels({ pins, directory, cacheDir, download })
    expect(contents(directory)).toEqual(models)
    expect(calls).toEqual(['https://one.test/a.onnx', 'https://two.test/a.onnx', 'https://one.test/b.yml', 'https://two.test/b.yml'])
  })

  it('gives the reason of each host, and leaves no file, when no host has the model', async () => {
    const { pins, download } = hosts({
      'https://one.test/a.onnx': new Error('HTTP 404'),
      'https://two.test/a.onnx': 'another model',
    })
    const { directory, cacheDir } = directories()
    const failure = await fetchModels({ pins, directory, cacheDir, download }).catch(error => error)
    expect(failure.message).toContain('a.onnx')
    expect(failure.message).toContain('- HTTP 404')
    expect(failure.message).toContain('- https://two.test/a.onnx gave another file than the pinned one.')
    expect(readdirSync(cacheDir)).toEqual([])
    expect(existsSync(join(directory, 'a.onnx'))).toBe(false)
  })
})

describe('defaultCacheDir', () => {
  it('is the directory that the CI snapshot restores', () => {
    for (const [os, home] of [['Linux', '/home/fixture'], ['macOS', '/Users/fixture']])
      expect(rootActivePath('recognition-models', 'files', { RUNNER_OS: os, HOME: home }, '/work')).toBe(defaultCacheDir(home))
    expect(rootActivePath('recognition-models', 'files', { RUNNER_OS: 'Windows', USERPROFILE: '/c/fixture' }, '/work')).toBe(defaultCacheDir('/c/fixture'))
  })
})
