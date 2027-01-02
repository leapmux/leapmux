import { spawnSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { delimiter, resolve } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { afterEach, describe, expect, it } from 'bun:test'
import { GO_TOOL_MODULES } from './go-tools.mjs'
import { renovateModule } from './renovate-engine.mjs'
import { securityCompanions } from './renovate-prepare.mjs'
import { CLAIMS } from './sync-versions.mjs'
import { scratchDirectories } from './test-support.mjs'

const { init: initializeRenovateLogger } = await renovateModule('logger/index.js')
await initializeRenovateLogger()

const root = resolve(import.meta.dirname, '..')
const scratch = scratchDirectories()
// The native manager graph and preset planners are an integration workload.
// Match the subprocess and enclosing budgets used by goExportData.test.mjs.
const nativePresetSubprocessTimeout = 120_000
const nativePresetTestTimeout = 180_000
afterEach(scratch.cleanup)
function fixtureDirectory(packageRules = []) {
  const dir = scratch.create('renovate-config')
  mkdirSync(resolve(dir, '.tmp'))
  writeFileSync(resolve(dir, 'renovate.json'), readFileSync(resolve(root, 'renovate.json')))
  writeFileSync(resolve(dir, '.tmp/renovate-prepared.json'), JSON.stringify({
    packageRules,
    importFiles: ['backend/cmd/example/main.go', 'desktop/go/example.go'],
  }))
  return dir
}
function loadConfig(dir, env = {}) {
  // A shim directory of the caller's own run must not reach the fixture.
  const inherited = { ...process.env }
  delete inherited.LEAPMUX_TOOL_SHIMS
  return spawnSync('node', [
    '-e',
    'require(process.argv[1])().then(config => process.stdout.write(JSON.stringify(config)))',
    resolve(root, '.github/renovate-config.cjs'),
  ], {
    encoding: 'utf8',
    env: {
      ...inherited,
      RENOVATE_TRUSTED_ROOT: dir,
      ...env,
    },
  })
}
function fixtureConfig(packageRules = [], env = {}) {
  const result = loadConfig(fixtureDirectory(packageRules), env)
  expect(result.status, result.stderr).toBe(0)
  return JSON.parse(result.stdout)
}

describe('trusted Renovate configuration', () => {
  it('keeps repository groups authoritative after native global and repository preset resolution', () => {
    const directory = fixtureDirectory()
    const source = `
      const root=process.argv[1]; console.error('phase: importing native Renovate modules');
      const {pathToFileURL}=await import('node:url'); const {resolve}=await import('node:path');
      const engine=p=>import(pathToFileURL(resolve(root,'.github/renovate/node_modules/renovate/dist',p)).href);
      await (await engine('logger/index.js')).init();
      const {parseConfigs}=await engine('workers/global/config/parse/index.js');
      const {GlobalConfig}=await engine('config/global.js');
      const {mergeRenovateConfig}=await engine('workers/repository/init/merge.js');
      const {branchifyUpgrades}=await engine('workers/repository/updates/branchify.js');
      console.error('phase: resolving global presets');
      const parsedGlobal=await parseConfigs({RENOVATE_CONFIG_FILE:resolve(root,'.github/renovate-config.cjs'),RENOVATE_DRY_RUN:'full'},['node','renovate']);
      console.error('phase: resolving repository presets');
      const config=await mergeRenovateConfig({...GlobalConfig.set(parsedGlobal),repository:'leapmux/leapmux',errors:[],warnings:[]});
      const dep=(depName,sourceUrl)=>({depName,packageName:depName,sourceUrl,depType:'dependencies',currentValue:'1.0.0',updates:[{updateType:'minor',newValue:'1.1.0',newVersion:'1.1.0'}]});
      console.error('phase: grouping main updates');
      const {branches}=await branchifyUpgrades({...config,repoIsOnboarded:true},{bun:[{packageFile:'frontend/package.json',deps:[dep('@tauri-apps/api','https://github.com/tauri-apps/tauri'),dep('@xterm/xterm','https://github.com/xtermjs/xterm.js')]}],cargo:[{packageFile:'desktop/rust/Cargo.toml',deps:[dep('tauri','https://github.com/tauri-apps/tauri')]}]});
      // Branchify each gtk update alone: one branch keeps one update of a dependency, so a
      // shared run would hide a minor update behind the patch.
      const gtk={};
      for (const update of [{updateType:'patch',newValue:'0.18',newVersion:'0.18.3'},{updateType:'minor',newValue:'0.19',newVersion:'0.19.0'},{updateType:'major',newValue:'1.0',newVersion:'1.0.0'}]) {
        console.error('phase: grouping gtk '+update.updateType);
        const result=await branchifyUpgrades({...config,repoIsOnboarded:true},{cargo:[{packageFile:'desktop/rust/Cargo.toml',deps:[{depName:'gtk',packageName:'gtk',sourceUrl:'https://github.com/gtk-rs/gtk3-rs',depType:'dependencies',currentValue:'0.18',currentVersion:'0.18.2',isSingleVersion:true,updates:[update]}]}]});
        gtk[update.updateType]=result.branches.filter(branch=>!branch.isLockFileMaintenance).map(branch=>({name:branch.branchName,title:branch.prTitle}));
      }
      console.log(JSON.stringify({dryRun:GlobalConfig.get('dryRun'),schedule:config.schedule,gtk,groups:branches.filter(branch=>!branch.isLockFileMaintenance).map(branch=>({group:branch.groupName,deps:branch.upgrades.map(upgrade=>upgrade.depName).sort()})).sort((a,b)=>a.group.localeCompare(b.group)),titles:branches.map(branch=>branch.prTitle)}));
    `
    // Poison the inherited escape hatches so the native result also proves
    // that another Renovate invocation cannot alter this fixture.
    const inherited = {
      ...process.env,
      RENOVATE_X_STATIC_REPO_CONFIG_FILE: resolve(directory, 'inherited-config-must-not-be-read.json'),
      LEAPMUX_TOOL_SHIMS: resolve(directory, 'inherited-shims-must-not-be-used'),
    }
    for (const key of Object.keys(inherited)) {
      if (key.startsWith('RENOVATE_') || key === 'LEAPMUX_TOOL_SHIMS')
        delete inherited[key]
    }
    const result = spawnSync('node', [
      '--input-type=module',
      '-e',
      source,
      root,
    ], {
      encoding: 'utf8',
      timeout: nativePresetSubprocessTimeout,
      killSignal: 'SIGKILL',
      env: {
        ...inherited,
        RENOVATE_TRUSTED_ROOT: directory,
        LOG_LEVEL: 'fatal',
        LOG_FORMAT: 'json',
      },
    })
    const diagnostics = JSON.stringify({ error: result.error?.message, signal: result.signal, stderr: result.stderr })
    expect(result.error, diagnostics).toBeUndefined()
    expect(result.status, diagnostics).toBe(0)
    const { titles, ...configuration } = JSON.parse(result.stdout)
    expect(configuration).toEqual({
      dryRun: 'full',
      schedule: ['at any time'],
      // The Tauri planner owns the gtk requirement, so only an update inside it remains.
      gtk: {
        patch: [
          { name: 'renovate/rust', title: 'chore(deps): Update gtk to v0.18.3' },
        ],
        minor: [],
        major: [],
      },
      groups: [
        {
          group: 'frontend',
          deps: ['@xterm/xterm'],
        },
        {
          group: 'Tauri',
          deps: ['@tauri-apps/api', 'tauri'],
        },
      ],
    })
    for (const title of titles) {
      expect(title).toMatch(/^chore\(deps\): Update /)
      expect(title.length).toBeLessThan(72)
    }
  }, nativePresetTestTimeout)
  it('passes dry-run flags and no schedule override to the actual Task command', () => {
    const directory = scratch.create('renovate-task-env')
    mkdirSync(resolve(directory, 'scripts'))
    const tasks = Bun.YAML.parse(readFileSync(resolve(root, 'Taskfile.yaml'), 'utf8')).tasks
    writeFileSync(resolve(directory, 'Taskfile.yaml'), Bun.YAML.stringify({
      version: '3',
      tasks: { 'renovate': tasks.renovate, 'renovate-dry-run': tasks['renovate-dry-run'] },
    }))
    writeFileSync(resolve(directory, 'scripts/run-renovate.mjs'), `import {writeFileSync} from 'node:fs'; writeFileSync('environment.json',JSON.stringify({dryRun:process.env.RENOVATE_DRY_RUN??null,force:process.env.RENOVATE_FORCE??null,config:process.env.RENOVATE_CONFIG_FILE,format:process.env.LOG_FORMAT,trusted:process.env.RENOVATE_TRUSTED_ROOT??null,level:process.env.LOG_LEVEL??null}));`)
    const env = { ...process.env }
    for (const key of [
      'RENOVATE_DRY_RUN',
      'RENOVATE_FORCE',
      'RENOVATE_TRUSTED_ROOT',
      'LOG_LEVEL',
    ])
      delete env[key]
    for (const target of ['renovate-dry-run', 'renovate']) {
      const result = spawnSync('task', [target], { cwd: directory, env, encoding: 'utf8' })
      expect(result.status, result.stderr).toBe(0)
      const captured = JSON.parse(readFileSync(resolve(directory, 'environment.json'), 'utf8'))
      expect(captured.config).toBe('.github/renovate-config.cjs')
      expect(captured.format).toBe('json')
      expect(captured.trusted).toBe(directory)
      expect(captured.level).toBe('debug')
      expect(captured.dryRun).toBe(target === 'renovate-dry-run'
        ? 'full'
        : null)
      expect(captured.force).toBeNull()
    }
  })
  // Renovate runs only on Linux, and install-renovate skips the RE2 build on Windows.
  it.skipIf(process.platform === 'win32')('loads the compiled RE2 engine instead of the JavaScript RegExp fallback', () => {
    const regex = resolve(root, '.github/renovate/node_modules/renovate/dist/util/regex.js')
    const source = `const {regexEngineStatus}=await import(${JSON.stringify(pathToFileURL(regex).href)}); console.log(JSON.stringify(regexEngineStatus))`
    const env = { ...process.env }
    delete env.RENOVATE_X_IGNORE_RE2
    const result = spawnSync(process.env.RENOVATE_NODE ?? 'node', ['--input-type=module', '-e', source], { encoding: 'utf8', env })
    expect(result.status, result.stderr).toBe(0)
    expect(JSON.parse(result.stdout)).toEqual({ type: 'available' })
  })
  it('keeps a Bun process away from the Node RE2 addon and restores the switch for child processes', () => {
    const engine = new URL('./renovate-engine.mjs', import.meta.url).href
    const source = `const {renovateModule}=await import(${JSON.stringify(engine)}); const [{regexEngineStatus}]=await Promise.all([renovateModule('util/regex.js'),renovateModule('logger/index.js')]); console.log(JSON.stringify({status:regexEngineStatus,env:process.env.RENOVATE_X_IGNORE_RE2??null}))`
    for (const previous of [undefined, 'custom']) {
      const env = { ...process.env }
      delete env.RENOVATE_X_IGNORE_RE2
      if (previous !== undefined)
        env.RENOVATE_X_IGNORE_RE2 = previous
      const result = spawnSync(process.execPath, ['-e', source], { encoding: 'utf8', env })
      expect(result.status, result.stderr).toBe(0)
      expect(JSON.parse(result.stdout)).toEqual({
        status: { type: 'ignored' },
        env: previous ?? null,
      })
    }
  })
  it('loads the pinned engine through the shared resolver under Node', () => {
    const source = `const {renovateModule}=await import(${JSON.stringify(new URL('./renovate-engine.mjs', import.meta.url).href)}); const {api}=await renovateModule('modules/versioning/cargo/index.js'); console.log(JSON.stringify(api.matches('2.11.3','2.11.0')))`
    const result = spawnSync('node', ['--input-type=module', '-e', source], { encoding: 'utf8' })
    expect(result.status, result.stderr).toBe(0)
    expect(JSON.parse(result.stdout)).toBe(true)
  })
  it('fails the run with an error-specific code when a repository run ends in a host or lockfile error', async () => {
    const config = fixtureConfig()
    expect(config.exitCodeForErrors).toBe(true)
    const { processResult } = await renovateModule('workers/repository/result.js')
    for (const result of ['external-host-error', 'lockfile-error'])
      expect(processResult({ repoIsOnboarded: true }, result).exitCode, result).toBe(7)
    expect(processResult({ repoIsOnboarded: true }, 'done').exitCode).toBe(0)
    const { validateConfig } = await renovateModule('config/validation.js')
    const validation = await validateConfig('global', config)
    expect(validation.errors).toEqual([])
    expect(validation.warnings).toEqual([])
  })
  it('validates a nonempty security configuration with the pinned global validator', async () => {
    const policy = JSON.parse(readFileSync(resolve(root, 'renovate.json'), 'utf8'))
    const config = fixtureConfig(securityCompanions({ '@tauri-apps/api': '3.0.0', 'tauri': '3.0.1' }, policy.vulnerabilityAlerts))
    const { validateConfig } = await renovateModule('config/validation.js')
    const result = await validateConfig('global', config)
    expect(result.errors).toEqual([])
    expect(result.warnings).toEqual([])
  })
  it('covers every version claim and import path while excluding generated code and work sums', () => {
    const config = fixtureConfig()
    // Renovate upgrades no key that renovate.json disables, so the sync after
    // an upgrade never rewrites the files of those claims. The runner claims
    // live in the workflows, which the filters keep out: a post-upgrade commit
    // must not reach a workflow.
    const policy = JSON.parse(readFileSync(resolve(root, 'renovate.json'), 'utf8'))
    const frozen = new Set(policy.packageRules
      .filter(rule => rule.enabled === false && rule.matchManagers?.includes('custom.regex'))
      .flatMap(rule => rule.matchDepTypes ?? []))
    expect(frozen).toEqual(new Set(['UBUNTU_RUNNER', 'MACOS_RUNNER', 'WINDOWS_RUNNER']))
    const upgradable = CLAIMS.filter(claim => !frozen.has(claim.key))
    const frozenFiles = new Set(CLAIMS.filter(claim => frozen.has(claim.key)).map(claim => claim.file))
    for (const file of frozenFiles) {
      expect(file.startsWith('.github/workflows/'), file).toBe(true)
      expect(config.postUpgradeTasks.fileFilters.some(pattern => new Bun.Glob(pattern).match(file)), file).toBe(false)
    }
    for (const path of [
      ...new Set(upgradable.map(claim => claim.file)),
      'buf.gen.yaml',
      'backend/internal/worker/browser/chrome-for-testing.sha256',
      'backend/go.sum',
      'desktop/go/go.sum',
      'site/go.sum',
      ...GO_TOOL_MODULES.map(file => file.replace('go.mod', 'go.sum')),
      'site/hugo.yaml',
      'backend/cmd/example/main.go',
      'desktop/go/example.go',
    ])
      expect(config.postUpgradeTasks.fileFilters).toContain(path)
    // Renovate's managers commit these manifests and lockfiles as their own artifacts. No
    // post-upgrade task writes them, so the post-upgrade tasks must not commit them either.
    for (const path of [
      'computer/rust/Cargo.toml',
      'computer/rust/Cargo.lock',
      '.github/renovate/package.json',
      '.github/renovate/bun.lock',
      'site/package.json',
      'site/bun.lock',
      'go.work.sum',
      'backend/generated/example.go',
      'backend/internal/hub/generated/frontend/embed.go',
      'backend/internal/skills/generated/catalog/embed.go',
      'frontend/.output/index.html',
      'desktop/rust/target/example',
    ])
      expect(config.postUpgradeTasks.fileFilters.some(pattern => new Bun.Glob(pattern).match(path))).toBe(false)
    expect(config.allowScripts).toBe(false)
    expect(config.exposeAllEnv).toBe(false)
    expect(config.customEnvVariables.GOTOOLCHAIN).toBe('local')
    // Without the shims of run-renovate.mjs, as for the validator, the child PATH stays as it is.
    expect(config.customEnvVariables.PATH).toBeUndefined()
    expect(config.requireConfig).toBe('ignored')
    expect(config.dependencyDashboard).toEqual({
      enabled: true,
      labels: ['dependencies'],
      footer: '{{{leapmuxSkippedDependencies}}}',
    })
  })
  it('includes the regenerated Chrome checksum in Renovate branch output', () => {
    const trusted = fixtureDirectory()
    const localDir = resolve(trusted, 'checkout')
    const origin = resolve(trusted, 'origin')
    const checksum = 'backend/internal/worker/browser/chrome-for-testing.sha256'
    mkdirSync(resolve(origin, 'backend/internal/worker/browser'), { recursive: true })
    mkdirSync(resolve(trusted, 'scripts'))
    mkdirSync(localDir)
    const hooks = resolve(trusted, 'empty-hooks')
    mkdirSync(hooks)
    writeFileSync(resolve(origin, checksum), 'old chrome checksum')
    writeFileSync(resolve(origin, 'versions.env'), 'CHROME_FOR_TESTING_VERSION=158.0.8127.106')
    const git = (args) => {
      const result = spawnSync('git', args, { cwd: origin, encoding: 'utf8' })
      expect(result.status, result.stderr).toBe(0)
    }
    git(['init', '--initial-branch=main'])
    for (const [key, value] of Object.entries({ 'core.fsmonitor': 'false', 'gc.auto': '0', 'maintenance.auto': 'false' }))
      git(['config', key, value])
    git(['config', 'core.hooksPath', hooks])
    git(['add', 'versions.env', checksum])
    git([
      '-c',
      'user.name=Fixture',
      '-c',
      'user.email=fixture@example.invalid',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '-m',
      'Add fixture pins',
    ])

    // Use the real post-upgrade dispatcher. Its sync command writes fixture
    // bytes so this test downloads no Chrome archives.
    writeFileSync(resolve(trusted, 'scripts/renovate-post-upgrade.mjs'), [
      'import { readFileSync, writeFileSync } from "node:fs"',
      `import { postUpgrade } from ${JSON.stringify(pathToFileURL(resolve(root, 'scripts/renovate-post-upgrade.mjs')).href)}`,
      'const upgrades = JSON.parse(readFileSync(process.env.RENOVATE_POST_UPGRADE_COMMAND_DATA_FILE, "utf8"))',
      'await postUpgrade(upgrades, { run: (cmd, [task]) => {',
      '  if (cmd !== "task") throw new Error("Unexpected command " + cmd)',
      `  if (task === "sync-chrome-for-testing") writeFileSync(${JSON.stringify(checksum)}, "new chrome checksum")`,
      '  else if (task !== "sync-versions") throw new Error("Unexpected task " + task)',
      '} })',
    ].join('\n'))

    const source = `
      const { resolve } = await import('node:path');
      const { pathToFileURL } = await import('node:url');
      const [root, trusted, origin, localDir] = process.argv.slice(1);
      const { renovateModule: engine } = await import(pathToFileURL(resolve(root, 'scripts/renovate-engine.mjs')));
      await (await engine('logger/index.js')).init();
      const { default: load } = await import(pathToFileURL(resolve(root, '.github/renovate-config.cjs')));
      const config = await load();
      const { GlobalConfig } = await engine('config/global.js');
      GlobalConfig.set({ ...config, localDir, cacheDir: resolve(trusted, 'cache') });
      const git = await engine('util/git/index.js');
      await git.initRepo({ url: pathToFileURL(origin).href, defaultBranch: 'main', fullClone: true });
      await git.getRepoStatus();
      const { default: executePostUpgradeCommands } = await engine('workers/repository/update/branch/execute-post-upgrade-commands.js');
      const result = await executePostUpgradeCommands({
        ...config,
        manager: 'regex',
        branchName: 'renovate/chrome-for-testing',
        upgrades: [{
          manager: 'regex', packageFile: 'versions.env', depName: 'chrome-for-testing',
          depType: 'CHROME_FOR_TESTING_VERSION', newValue: '158.0.8127.107',
        }],
        updatedPackageFiles: [{ type: 'addition', path: 'versions.env', contents: 'CHROME_FOR_TESTING_VERSION=158.0.8127.107' }],
      });
      console.log(JSON.stringify({
        errors: result.artifactErrors,
        files: result.updatedArtifacts.map(file => ({ path: file.path, contents: file.contents.toString('utf8') })),
      }));
    `
    const result = spawnSync(process.env.RENOVATE_NODE ?? 'node', [
      '--input-type=module',
      '-e',
      source,
      root,
      trusted,
      origin,
      localDir,
    ], {
      encoding: 'utf8',
      env: { ...process.env, RENOVATE_TRUSTED_ROOT: trusted, LOG_LEVEL: 'fatal' },
    })
    expect(result.status, result.stderr).toBe(0)
    const branch = JSON.parse(result.stdout)
    expect(branch.errors).toEqual([])
    expect(branch.files).toContainEqual({ path: checksum, contents: 'new chrome checksum' })
  })

  it('puts the shims that run-renovate.mjs wrote first on the child PATH, and rejects a directory without them', () => {
    const shims = resolve(fixtureDirectory(), '.tmp/renovate-shims/bin')
    mkdirSync(shims, { recursive: true })
    writeFileSync(resolve(shims, 'bun'), '')
    const missing = loadConfig(fixtureDirectory(), { LEAPMUX_TOOL_SHIMS: shims })
    expect(missing.status).not.toBe(0)
    expect(missing.stderr).toContain('LEAPMUX_TOOL_SHIMS must give a directory that holds the bun and cargo shims')
    writeFileSync(resolve(shims, 'cargo'), '')
    const config = fixtureConfig([], { LEAPMUX_TOOL_SHIMS: shims })
    // The shims lead the PATH of every child process, ahead of the inherited entries.
    const [first, ...inherited] = config.customEnvVariables.PATH.split(delimiter)
    expect(first).toBe(shims)
    expect(inherited.join(delimiter)).toBe(process.env.PATH)
    expect(loadConfig(fixtureDirectory(), { LEAPMUX_TOOL_SHIMS: 'relative/bin' }).status).not.toBe(0)
  })
  it('keeps the log remaps and the dashboard footer of the repository policy', () => {
    const dir = fixtureDirectory()
    const policy = JSON.parse(readFileSync(resolve(dir, 'renovate.json'), 'utf8'))
    writeFileSync(resolve(dir, 'renovate.json'), JSON.stringify({
      ...policy,
      logLevelRemap: [
        { matchMessage: 'Repository remap', newLogLevel: 'info' },
      ],
      dependencyDashboard: { ...policy.dependencyDashboard, title: 'Dependency updates', footer: 'Repository footer' },
    }))
    const result = loadConfig(dir)
    expect(result.status, result.stderr).toBe(0)
    const config = JSON.parse(result.stdout)
    expect(config.logLevelRemap.map(remap => remap.matchMessage)).toEqual([
      'Could not re-extract the packageFile after updating it',
      'Repository remap',
    ])
    expect(config.dependencyDashboard).toEqual({
      enabled: true,
      labels: ['dependencies'],
      title: 'Dependency updates',
      footer: 'Repository footer\n\n{{{leapmuxSkippedDependencies}}}',
    })
  })
  it('renders the Skipped Dependencies footer with the alerts of the prepared file', () => {
    const dir = fixtureDirectory()
    writeFileSync(resolve(dir, '.tmp/renovate-prepared.json'), JSON.stringify({
      packageRules: [],
      importFiles: [],
      alerts: [
        {
          state: 'open',
          dependency: { manifest_path: 'desktop/rust/Cargo.lock' },
          security_advisory: { ghsa_id: 'GHSA-wrw7-89jp-8q8g' },
          security_vulnerability: {
            package: { name: 'glib', ecosystem: 'rust' },
            vulnerable_version_range: '>= 0.15.0, < 0.20.0',
            first_patched_version: { identifier: '0.20.0' },
          },
        },
      ],
    }))
    const source = `
      const [root,file]=process.argv.slice(1);
      const {createRequire}=await import('node:module'); const {pathToFileURL}=await import('node:url'); const {resolve}=await import('node:path');
      const engine=p=>import(pathToFileURL(resolve(root,'.github/renovate/node_modules/renovate/dist',p)).href);
      await (await engine('logger/index.js')).init();
      const config=await createRequire(file)(file)();
      const {PackageFiles}=await engine('workers/repository/package-files.js');
      const {compile}=await engine('util/template/index.js');
      PackageFiles.add('main',{cargo:[{packageFile:'desktop/rust/Cargo.toml',deps:[]}]});
      console.log(JSON.stringify(compile(config.dependencyDashboard.footer,config)));
    `
    const result = spawnSync('node', [
      '--input-type=module',
      '-e',
      source,
      root,
      resolve(root, '.github/renovate-config.cjs'),
    ], {
      encoding: 'utf8',
      env: { ...process.env, RENOVATE_TRUSTED_ROOT: dir, LOG_LEVEL: 'fatal' },
    })
    expect(result.status, result.stderr).toBe(0)
    expect(JSON.parse(result.stdout)).toStartWith('## Skipped Dependencies\n\n<details><summary>Security alerts without a proposed fix (1)</summary>\n\n- `glib` in `desktop/rust/Cargo.lock`')
  })
  it('lowers the Bun re-extraction warning, which the shims and the release-age check replace', async () => {
    const config = fixtureConfig()
    const { getRemappedLevel, resetGlobalLogLevelRemaps, setGlobalLogLevelRemaps } = await renovateModule('logger/remap.js')
    try {
      setGlobalLogLevelRemaps(config.logLevelRemap)
      expect(getRemappedLevel('Could not re-extract the packageFile after updating it')).toBe('debug')
      expect(getRemappedLevel('Could not re-extract the packageFile')).toBeNull()
    }
    finally {
      resetGlobalLogLevelRemaps()
    }
  })
  it('allows only the exact trusted command and renders structured metadata with the pinned engine', async () => {
    const config = fixtureConfig()
    const command = config.postUpgradeTasks.commands[0]
    const allowed = new RegExp(config.allowedCommands[0])
    expect(allowed.test(command)).toBe(true)
    for (const other of [
      `${command}; false`,
      `false; ${command}`,
      command.replace('.mjs', 'Xmjs'),
      'task renovate-post-upgrade',
    ])
      expect(allowed.test(other)).toBe(false)
    const { compile } = await renovateModule('util/template/index.js')
    const upgrades = [
      {
        manager: 'gomod',
        packageFile: 'backend/go.mod',
        depName: 'example.com/a/v7',
        newValue: 'v8.0.0',
        newVersion: 'v8.0.0',
        updateType: 'major',
        depType: 'require',
        isVulnerabilityAlert: true,
      },
      { manager: 'bun', packageFile: 'frontend/package.json', updateType: 'lockFileMaintenance' },
    ]
    expect(JSON.parse(compile(config.postUpgradeTasks.dataFileTemplate, { upgrades }))).toEqual(upgrades)
  })
})
