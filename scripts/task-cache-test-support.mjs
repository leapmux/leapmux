import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { expect } from 'bun:test'
import { ALL_ICON_FILES, COMPUTER_ICO, ICO_FILE, MACOS_ICONSET, TRAY_ICON_FILES } from '../desktop/rust/scripts/icon-set.mjs'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'

export const root = resolve(import.meta.dirname, '..')
export const scratch = join(root, '.tmp')
export const productionTaskfile = Bun.YAML.parse(readFileSync(join(root, 'Taskfile.yaml'), 'utf8'))
export const SQUARE_ICON = 'icons/leapmux-icon-square.svg'
export const APPLE_TOUCH_ICON = 'frontend/public/icons/leapmux-icon-square-apple-touch.png'
export const SITE_MERMAID_SOURCE = 'frontend/src/site/mermaidCard.ts'
export const SITE_MERMAID_BUNDLE = 'site/assets/js/generated/mermaid-card.js'

export const hostPlatform = {
  os: process.platform === 'win32'
    ? 'windows'
    : process.platform,
  arch: process.arch === 'x64'
    ? 'amd64'
    : process.arch,
}

export const platforms = [
  {
    os: 'darwin',
    arch: 'arm64',
    triple: 'aarch64-apple-darwin',
    bundleArch: 'arm64',
  },
  {
    os: 'darwin',
    arch: 'amd64',
    triple: 'x86_64-apple-darwin',
    bundleArch: 'x86_64',
  },
  {
    os: 'linux',
    arch: 'arm64',
    triple: 'aarch64-unknown-linux-gnu',
    bundleArch: 'aarch64',
  },
  {
    os: 'linux',
    arch: 'amd64',
    triple: 'x86_64-unknown-linux-gnu',
    bundleArch: 'x86_64',
  },
  {
    os: 'windows',
    arch: 'amd64',
    triple: 'x86_64-pc-windows-msvc',
    bundleArch: 'x64',
  },
]

// Substitute only Task's platform functions. Task still evaluates its templates and file patterns.
// The compiler commands are replaced below, so these cases need no foreign toolchains.
export function platformTemplates(value, platform) {
  if (typeof value === 'string') {
    return value.replace(/\{\{[\s\S]*?\}\}/g, template => template
      .replace(/\bOS\b/g, JSON.stringify(platform.os))
      .replace(/\bARCH\b/g, JSON.stringify(platform.arch)))
  }
  if (Array.isArray(value))
    return value.map(item => platformTemplates(item, platform))
  if (value && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([key, item]) => [
      key,
      platformTemplates(item, platform),
    ]))
  }
  return value
}

export function platformOutputs(platform) {
  const executable = platform.os === 'windows'
    ? '.exe'
    : ''
  const sidecar = `leapmux-desktop-service-${platform.triple}${executable}`
  switch (platform.os) {
    case 'darwin': return {
      sidecar,
      bundle: [
        'LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop',
        'LeapMux Desktop.app/Contents/Info.plist',
        `LeapMuxDesktop_1.0.0_${platform.bundleArch}.dmg`,
      ],
    }
    case 'linux': return {
      sidecar,
      bundle: [
        'leapmux-desktop',
        sidecar,
        `leapmux-desktop_1.0.0_${platform.arch}.deb`,
        `leapmux-desktop_1.0.0_${platform.bundleArch}.AppImage`,
      ],
    }
    case 'windows': return {
      sidecar,
      bundle: [
        `LeapMuxDesktop_1.0.0_${platform.bundleArch}.msi`,
        sidecar,
        'desktop/rust/target/release/LeapMuxDesktop.exe',
      ],
    }
    default: throw new Error(`Unsupported fixture platform: ${platform.os}`)
  }
}

export function write(dir, path, text = 'input') {
  const target = join(dir, path)
  mkdirSync(dirname(target), { recursive: true })
  writeFileSync(target, text)
}

export function runWithEnv(dir, extraEnv, ...args) {
  write(dir, 'executed', '')
  const result = spawnSync('task', args, {
    cwd: dir,
    encoding: 'utf8',
    env: {
      ...process.env,
      ...extraEnv,
      TASK_TEMP_DIR: join(dir, '.task'),
    },
  })
  expect(result.error).toBeUndefined()
  expect(result.status, result.stdout + result.stderr).toBe(0)
  return readFileSync(join(dir, 'executed'), 'utf8').trim().split('\n').filter(Boolean)
}

export function run(dir, ...args) {
  return runWithEnv(dir, {}, ...args)
}

// Execute the real Go command recipes. The compiler stub writes the path passed through -o.
export function useGoCommandRecipes(dir, platform) {
  const path = join(dir, 'Taskfile.yaml')
  const config = Bun.YAML.parse(readFileSync(path, 'utf8'))
  const production = platformTemplates(productionTaskfile, platform)
  for (const [target, compilerPath] of [
    ['build-backend', '../compiler.mjs'],
    ['build-desktop-sidecar', '../../compiler.mjs'],
  ]) {
    config.tasks[target].cmds = production.tasks[target].cmds.map(command =>
      typeof command === 'string'
        ? command.replace('go build', `bun ${compilerPath} ${target}`)
        : command,
    )
  }
  writeFileSync(path, Bun.YAML.stringify(config))
  write(dir, 'compiler.mjs', `
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
const [task, ...args] = process.argv.slice(2)
const index = args.indexOf('-o')
if (index < 0 || !args[index + 1]) throw new Error('The compiler needs an output path')
const output = resolve(args[index + 1])
appendFileSync(new URL('./executed', import.meta.url), task + '\\n')
mkdirSync(dirname(output), { recursive: true })
writeFileSync(output, 'compiled-' + task)
`)
}

export function createTaskCacheFixtures() {
  const dirs = []

  // Run the real dependency and fingerprint rules with inexpensive build commands.
  // The fixture outputs preserve the paths that downstream tasks read.
  function fixture(platform = hostPlatform) {
    mkdirSync(scratch, { recursive: true })
    const dir = mkdtempSync(join(scratch, 'task-cache-'))
    dirs.push(dir)
    const config = platformTemplates(productionTaskfile, platform)
    // Keep the baseline independent of the parent task's development environment.
    config.vars = {
      ...config.vars,
      VERSION: '1.0.0',
      COMMIT_HASH: 'abc123',
      COMMIT_TIME: 'commit-time',
      BUILD_TIME: '',
      BRANCH: 'main',
      COMPRESS_ASSETS: 'false',
      TEST_HOOKS: 'false',
      LEAPMUX_DEV: '',
      NODE_ENV: '',
      FRONTEND_INSTALL_IGNORE_SCRIPTS: '',
      SPINNERS_CACHE_DIR: join(dir, 'spinner-cache'),
      MODEL_CATALOG_CACHE_DIR: join(dir, 'model-catalog-cache'),
    }
    delete config.dotenv
    const outputs = {
      'install-frontend-deps': ['frontend/node_modules/package/index.js'],
      'install-site-deps': [
        'site/node_modules/.bin/pagefind',
        'site/node_modules/.bin/wrangler',
        'site/node_modules/asciinema-player/dist/bundle/asciinema-player.min.js',
      ],
      'generate-proto': ['backend/generated/proto/agent.pb.go', 'frontend/src/generated/proto/agent_pb.ts'],
      'generate-contracts': [
        'backend/generated/contracts/wire.go',
        'frontend/src/generated/contracts/wire.ts',
        'desktop/rust/src/generated/contracts.rs',
      ],
      'fetch-spinners': ['spinner-cache/spinners/default.json'],
      'generate-lucide-catalog': ['frontend/src/generated/lucide-catalog/index.ts'],
      'generate-unicode-data': [
        'frontend/src/generated/unicode/emojiData.ts',
        'frontend/src/generated/unicode/entityData.ts',
        'frontend/src/generated/unicode/unicodeNamesData.ts',
      ],
      'generate-spinners': ['frontend/src/spinners/default.json'],
      'fetch-model-catalog': [
        ...CATALOG_SOURCES.map(({ file }) => file),
        'metadata.json',
      ].map(file => `model-catalog-cache/sources/${file}`),
      'generate-model-catalog': ['backend/internal/worker/modelcatalog/generated/model_catalog.json.gz'],
      'generate-tips': ['frontend/src/generated/tips/tips.ts'],
      'generate-frontend-icons': [
        'frontend/public/icons/leapmux-icon.ico',
        'frontend/public/icons/leapmux-icon.svg',
        'frontend/public/icons/leapmux-icon-16.png',
        'frontend/public/icons/leapmux-icon-32.png',
        'frontend/public/icons/leapmux-icon-192.png',
        'frontend/public/icons/leapmux-icon-512.png',
        'frontend/public/icons/leapmux-icon-maskable-512.png',
        APPLE_TOUCH_ICON,
      ],
      'copy-frontend-notice': ['frontend/public/NOTICE.html'],
      'generate-sqlc-hub': [
        'backend/internal/hub/store/sqlite/generated/db/querier.go',
        'backend/internal/hub/store/postgres/generated/db/querier.go',
        'backend/internal/hub/store/mysql/generated/db/querier.go',
      ],
      'generate-sqlc-worker': ['backend/internal/worker/generated/db/querier.go'],
      'embed-frontend': [
        'backend/internal/hub/generated/frontend/embed.go',
        'backend/internal/hub/generated/frontend/public/index.html',
        'backend/internal/hub/generated/frontend/public/app.js',
      ],
      'ensure-frontend-embed-stub': [
        'backend/internal/hub/generated/frontend/embed.go',
        'backend/internal/hub/generated/frontend/public/.placeholder',
      ],
      'embed-skills': [
        'backend/internal/skills/generated/catalog/embed.go',
        'backend/internal/skills/generated/catalog/files/leapmux/SKILL.md',
      ],
      'build-cli-commands': [
        platform.os === 'windows'
          ? '.tmp/leapmux-commands.exe'
          : '.tmp/leapmux-commands',
      ],
      'build-backend': [
        platform.os === 'windows'
          ? 'leapmux.exe'
          : 'leapmux',
      ],
      'build-backend-docker': ['leapmux'],
      'fetch-recognition-models': ['computer/rust/models/lines.onnx'],
      'build-computer': [
        platform.os === 'windows'
          ? 'leapmux-computer-use.exe'
          : 'leapmux-computer-use',
      ],
      // The build also writes Nitro's server bundle inside node_modules, which install-frontend-deps must not claim.
      'build-frontend': [
        'frontend/.output/public/index.html',
        'frontend/.output/public/app.js',
        'frontend/node_modules/.nitro/vite/services/ssr/index.js',
      ],
      'prepare-site-diagrams': [
        SITE_MERMAID_BUNDLE,
        'site/assets/css/generated/diagram-palette.css',
        'site/data/generated/mermaid_diagrams.json',
      ],
      'site': ['site/public/index.html'],
      // The manifest of the newest releases. The production script reads GitHub, and the fixture
      // writes the release that FIXTURE_RELEASE states, so that a test can publish a new one.
      'generate-site-release-manifest': ['site/data/release.json'],
    }
    // These are producer outputs, independent of the Taskfile's expected-output patterns.
    // Desktop packaging creates only the selected platform's artifacts.
    const selected = platforms.find(entry => entry.os === platform.os && entry.arch === platform.arch)
    if (selected) {
      const { sidecar, bundle } = platformOutputs(selected)
      outputs['build-desktop-sidecar'] = [`desktop/go/bin/${sidecar}`]
      outputs[`build-desktop-${platform.os}`] = bundle
    }
    outputs['generate-desktop-icons'] = [
      ...ALL_ICON_FILES,
      COMPUTER_ICO,
      ...MACOS_ICONSET.map(file => `desktop.iconset/${file}`),
      ...MACOS_ICONSET.map(file => `computer.iconset/${file}`),
      ICO_FILE,
      ...TRAY_ICON_FILES.map(icon => icon.name),
    ]
      .map(file => `desktop/rust/icons/${file}`)
    outputs['prepare-dmg-tools'] = ['frontend/node_modules/macos-alias/build/Release/volume.node']
    for (const [name, task] of Object.entries(config.tasks)) {
      for (const key of [
        'BUF_CONTEXT',
        'GO_CONTEXT',
        'JS_CONTEXT',
        'RUST_CONTEXT',
        'SDK_CONTEXT',
      ]) {
        if (task.vars?.[key])
          task.vars[key] = `fixture-${key}`
      }
      const commands = task.cmds ?? []
      const isAction = cmd => typeof cmd === 'string'
        ? !cmd.includes('scripts/task-state.mjs')
        : !cmd.task
      const actions = commands.filter(isAction)
      const lastAction = actions.at(-1)
      task.cmds = commands.flatMap((cmd) => {
        if (!isAction(cmd))
          return [cmd]
        return cmd === lastAction
          ? [`bun fixture.mjs ${name}`]
          : []
      })
    }
    write(dir, 'Taskfile.yaml', Bun.YAML.stringify(config))
    // Resolve output paths before creating parent directories.
    // Bun 1.4 on Windows rejects recursive mkdir for "." and "..".
    write(dir, 'fixture.mjs', `
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
const outputs = ${JSON.stringify(outputs)}
const task = process.argv[2]
appendFileSync('executed', task + '\\n')
const release = task === 'generate-site-release-manifest' ? (process.env.FIXTURE_RELEASE ?? '') : ''
for (const path of outputs[task] ?? []) {
  const output = resolve(path)
  mkdirSync(dirname(output), { recursive: true })
  const icon = path === ${JSON.stringify(APPLE_TOUCH_ICON)} ? readFileSync(${JSON.stringify(SQUARE_ICON)}, 'utf8') : ''
  const diagram = path === ${JSON.stringify(SITE_MERMAID_BUNDLE)} ? readFileSync(${JSON.stringify(SITE_MERMAID_SOURCE)}, 'utf8') : ''
  writeFileSync(output, 'generated-' + task + release + icon + diagram)
}
`)
    // Keep the helper at the same relative location as the production task.
    mkdirSync(join(dir, 'scripts'), { recursive: true })
    // The tasks that fetch the model catalog and the recognition models ask their own scripts whether the files are complete.
    for (const script of [
      'task-state.mjs',
      'fetch-model-catalog.mjs',
      'model-catalog-sources.mjs',
      'fetch-recognition-models.mjs',
      'download.mjs',
      'http-retry.mjs',
    ])
      cpSync(join(root, 'scripts', script), join(dir, 'scripts', script))
    const model = 'generated-fetch-recognition-models'
    const digest = createHash('sha256').update(model).digest('hex')
    write(dir, 'computer/rust/models.sha256', `${digest}  ${model.length}  lines.onnx  https://example.test/lines.onnx\n`)
    for (const path of [
      'proto/leapmux/v1/agent.proto',
      'proto/leapmux/v1/scope.proto',
      'buf.yaml',
      'buf.gen.yaml',
      'contracts/wire.json',
      'NOTICE.html',
      'frontend/src/app.ts',
      SITE_MERMAID_SOURCE,
      'frontend/package.json',
      'frontend/bun.lock',
      'site/package.json',
      'site/bun.lock',
      'frontend/scripts/generate-icons.mjs',
      'icons/leapmux-icon.svg',
      SQUARE_ICON,
      'backend/main.go',
      'backend/go.mod',
      'backend/go.sum',
      'go.work',
      'backend/internal/hub/frontend.embed',
      'backend/internal/skills/catalog.embed',
      'skills/leapmux/SKILL.md',
      'backend/internal/hub/store/sqlite/db/migrations/001.sql',
      'backend/internal/worker/db/migrations/001.sql',
      'scripts/model-catalog-rules.json',
      'scripts/unicode-aliases.json',
      'scripts/data/DerivedName-16.0.0.txt.gz',
    ])
      write(dir, path)
    return dir
  }

  function track(dir) {
    dirs.push(dir)
    return dir
  }

  function cleanup() {
    for (const dir of dirs.splice(0))
      rmSync(dir, { recursive: true, force: true })
  }

  return { fixture, track, cleanup }
}
