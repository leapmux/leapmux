import { spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'
import process from 'node:process'
import { describe, expect, it, setSystemTime } from 'bun:test'
import { SECURITY_BRANCHES } from './check-dependency-age.mjs'
import { renovateModule as engine } from './renovate-engine.mjs'
import { postUpgrade } from './renovate-post-upgrade.mjs'
import { prepareTauriAlignedRules, prepareTauriSecurity, securityCompanions } from './renovate-prepare.mjs'
import { securityReleaseAgeMs } from './renovate-release-age.mjs'
import { TEST_IMAGE_KEYS } from './reverse-proxy-examples.mjs'
import { crateIndexResponse, isCrateIndexRead } from './test-support.mjs'

const requireRenovate = createRequire(new URL('../.github/renovate/package.json', import.meta.url))
const { init: initializeRenovateLogger } = await engine('logger/index.js')
await initializeRenovateLogger()
const { DateTime } = requireRenovate('luxon')
const { getConfig } = await engine('config/defaults.js')
const { getManagerConfig } = await engine('config/index.js')
const { mergeChildConfig } = await engine('config/utils.js')
const { extractPackageFile } = await engine('modules/manager/gomod/extract.js')
const { extractPackageFile: extractPins } = await engine('modules/manager/custom/regex/index.js')
const { get } = await engine('modules/versioning/index.js')
const { applyPackageRules } = await engine('util/package-rules/index.js')
const { compile } = await engine('util/template/index.js')
const { filterInternalChecks } = await engine('workers/repository/process/lookup/filter-checks.js')
const { fetchUpdates } = await engine('workers/repository/process/fetch.js')
const { PackageFiles } = await engine('workers/repository/package-files.js')
const { getWarnings } = await engine('workers/repository/errors-warnings.js')
const { smartTruncate } = await engine('modules/platform/utils/pr-body.js')
const { cronMatches, isScheduledNow } = await engine('workers/repository/update/branch/schedule.js')
const { computeInternalChecksStatus } = await engine('workers/repository/update/branch/status-checks.js')
const { generateBranchConfig } = await engine('workers/repository/updates/generate.js')
const { branchifyUpgrades } = await engine('workers/repository/updates/branchify.js')

const root = resolve(import.meta.dirname, '..')
const policy = JSON.parse(readFileSync(resolve(root, 'renovate.json'), 'utf8'))
const config = () => mergeChildConfig(getConfig(), policy)
function rule(dep) {
  return applyPackageRules({
    ...config(),
    packageName: dep.depName,
    ...dep,
  })
}

describe('renovate policy with the pinned engine', () => {
  it('creates one maintenance branch for all Bun lockfiles and Cargo', async () => {
    const files = {
      bun: ['frontend', '.github/renovate', 'site'].map(directory => ({
        packageFile: `${directory}/package.json`,
        lockFiles: [`${directory}/bun.lock`],
        deps: [],
      })),
      cargo: [
        {
          packageFile: 'desktop/rust/Cargo.toml',
          lockFiles: ['desktop/rust/Cargo.lock'],
          deps: [],
        },
      ],
    }
    const { branches } = await branchifyUpgrades({
      ...config(),
      errors: [],
      warnings: [],
      repoIsOnboarded: true,
    }, files)
    expect(branches).toHaveLength(1)
    const [branch] = branches
    expect(branch.upgrades.map(upgrade => upgrade.packageFile).sort()).toEqual([
      '.github/renovate/package.json',
      'desktop/rust/Cargo.toml',
      'frontend/package.json',
      'site/package.json',
    ])
    expect(branch.upgrades.every(upgrade => upgrade.updateType === 'lockFileMaintenance' && upgrade.isLockFileMaintenance)).toBe(true)
    expect(branch.skipArtifactsUpdate).toBe(false)
    expect(branch.prTitle).toBe('chore(deps): Update lockfiles')
    expect(await computeInternalChecksStatus(branch)).toMatchObject({ stabilityStatus: 'green' })
  })
  it('uses crate names for single Cargo updates and the prost pair', async () => {
    const cargoUpdate = (depName, currentValue, lockedVersion, newVersion) => ({
      depName,
      packageName: depName,
      datasource: 'crate',
      currentValue,
      lockedVersion,
      isSingleVersion: true,
      updates: [
        {
          updateType: 'patch',
          newValue: currentValue,
          newVersion,
          isLockfileUpdate: true,
        },
      ],
    })
    const prost = cargoUpdate('prost', '0.14', '0.14.4', '0.14.6')
    const prostBuild = cargoUpdate('prost-build', '0.14', '0.14.4', '0.14.6')
    const quote = cargoUpdate('quote', '1', '1.0.45', '1.0.46')
    const serde = cargoUpdate('serde', '1', '1.0.229', '1.0.230')
    const branchFor = async (deps) => {
      const { branches } = await branchifyUpgrades({
        ...config(),
        errors: [],
        warnings: [],
        repoIsOnboarded: true,
      }, {
        cargo: [
          { packageFile: 'desktop/rust/Cargo.toml', deps },
        ],
      })
      const updates = branches.filter(branch => !branch.isLockFileMaintenance)
      expect(updates).toHaveLength(1)
      return updates[0]
    }
    const single = await branchFor([quote])
    expect(single.branchName).toBe('renovate/rust')
    expect(single.prTitle).toBe('chore(deps): Update quote to v1.0.46')
    const prostGroup = await branchFor([prost, prostBuild])
    expect(prostGroup.branchName).toBe('renovate/prost')
    expect(prostGroup.prTitle).toBe('chore(deps): Update prost to v0.14.6')
    const rustGroup = await branchFor([quote, serde])
    expect(rustGroup.branchName).toBe('renovate/rust')
    expect(rustGroup.prTitle).toBe('chore(deps): Update Rust dependencies')
  })
  it('keeps Go security artifacts skipped while Bun and Cargo security companions remain together', async () => {
    const security = { isVulnerabilityAlert: true, force: policy.vulnerabilityAlerts }
    const dependency = (depName, datasource, currentValue, newVersion) => ({
      ...security,
      depName,
      packageName: depName,
      datasource,
      currentValue,
      updates: [
        { updateType: 'minor', newValue: newVersion, newVersion },
      ],
    })
    const packageFiles = {
      gomod: [
        {
          packageFile: 'backend/go.mod',
          deps: [
            dependency('example.com/module', 'go', 'v1.0.0', 'v1.1.0'),
          ],
        },
      ],
      bun: [
        {
          packageFile: 'frontend/package.json',
          deps: [
            dependency('@tauri-apps/api', 'npm', '2.11.0', '2.12.0'),
          ],
        },
      ],
      cargo: [
        {
          packageFile: 'desktop/rust/Cargo.toml',
          deps: [
            dependency('tauri', 'crate', '2.11.0', '2.12.0'),
          ],
        },
      ],
    }
    const result = await branchifyUpgrades({
      ...config(),
      errors: [],
      warnings: [],
      semanticCommits: 'enabled',
      repoIsOnboarded: true,
    }, packageFiles)
    const branches = result.branches.filter(branch => branch.isVulnerabilityAlert)
    expect(branches).toHaveLength(2)
    const go = branches.find(branch => branch.upgrades.every(upgrade => upgrade.manager === 'gomod'))
    const tauri = branches.find(branch => branch.upgrades.some(upgrade => upgrade.manager === 'bun'))
    expect(go.skipArtifactsUpdate).toBe(true)
    expect(go.branchName).toBe('renovate/go-security')
    // check-dependency-age exempts authorized fixes only on these branches.
    expect(branches.map(branch => branch.branchName).sort()).toEqual([...SECURITY_BRANCHES].sort())
    expect(tauri.upgrades.map(upgrade => upgrade.manager).sort()).toEqual(['bun', 'cargo'])
    expect(tauri.skipArtifactsUpdate).toBe(false)
    for (const branch of branches) {
      expect(branch.schedule).toEqual([])
      expect(branch.dependencyDashboardApproval).toBe(false)
      expect(branch.minimumReleaseAge).toBe('2 hours')
      expect(branch.minimumReleaseAgeBehaviour).toBe('timestamp-optional')
      expect(branch.labels).toContain('security')
    }
  })
  it('groups an update of the locked site tools with the other site dependencies', async () => {
    expect((await rule({ manager: 'bun', packageFile: 'site/package.json', depName: 'wrangler' })).groupName).toBe('site')
    expect((await rule({ manager: 'gomod', packageFile: 'site/go.mod', depName: 'github.com/imfing/hextra' })).groupName).toBe('site')
    expect((await rule({ manager: 'bun', packageFile: 'frontend/package.json', depName: 'node-gyp' })).groupName).toBe('frontend')
  })
  it('keeps every pin that a Dependabot alert can match out of versions.env, so that a lockfile check covers each such dependency', async () => {
    // An alert rule forces vulnerabilityAlerts over every packageRule, so Renovate takes a
    // security fix of such a pin at the age of a security fix, and the dependency-age job checks no
    // pin in versions.env. Such a dependency belongs in a lockfile.
    const { githubEcosystemToDatasource } = await engine('util/vulnerability/ecosystem.js')
    const alertable = new Set(Object.values(githubEcosystemToDatasource).flat())
    const manager = policy.customManagers.find(entry => entry.managerFilePatterns.includes('/^versions\\.env$/'))
    const alertablePins = text => [
      ...text.matchAll(new RegExp(manager.matchStrings[0], 'g')),
    ].filter(match => alertable.has(match.groups.datasource)).map(match => `${match.groups.depType} (${match.groups.datasource})`)
    expect(alertablePins('# renovate: datasource=npm depName=node-gyp\nNODE_GYP_VERSION=13.0.2\n')).toEqual(['NODE_GYP_VERSION (npm)'])
    const text = readFileSync(resolve(root, 'versions.env'), 'utf8')
    expect(text).toMatch(/datasource=/)
    expect(alertablePins(text)).toEqual([])
  })
  it('extracts every tool and image pin, including digits in s6-overlay, with unchanged values', () => {
    const text = readFileSync(resolve(root, 'versions.env'), 'utf8')
    const expected = new Map([
      ...text.matchAll(/^([A-Z_][A-Z0-9_]*)=(.+)$/gm),
    ].map(match => [match[1], match[2]]))
    expected.delete('VERSION')
    const extracted = extractPins(text, 'versions.env', policy.customManagers[0]).deps
    expect(extracted).toHaveLength(expected.size)
    for (const dep of extracted) {
      expect(dep.datasource === 'docker'
        ? `${dep.depName}:${dep.currentValue}`
        : dep.currentValue).toBe(expected.get(dep.depType))
    }
    const bun = extracted.find(dep => dep.depType === 'BUN_VERSION')
    expect(new RegExp(bun.extractVersion).exec('bun-v1.4.1').groups.version).toBe('1.4.1')
    expect(extracted.find(dep => dep.depType === 'S6_OVERLAY_VERSION').versioning).toBe('loose')
    expect(get('loose').getNewValue({ currentValue: '3.2.3.2', currentVersion: 'v3.2.3.2', newVersion: 'v3.2.3.3' })).toBe('3.2.3.3')
  })
  it('extracts the runner images and proposes no update for them', async () => {
    const extracted = extractPins(readFileSync(resolve(root, 'versions.env'), 'utf8'), 'versions.env', policy.customManagers[0]).deps
    const manager = getManagerConfig(config(), 'regex').manager
    const runners = extracted.filter(dep => dep.datasource === 'github-runners')
    expect(runners.map(dep => dep.depType).sort()).toEqual(['MACOS_RUNNER', 'UBUNTU_RUNNER', 'WINDOWS_RUNNER'])
    for (const dep of runners)
      expect((await rule({ ...dep, manager, packageFile: 'versions.env' })).enabled, dep.depType).toBe(false)
    const bun = extracted.find(dep => dep.depType === 'BUN_VERSION')
    expect((await rule({ ...bun, manager, packageFile: 'versions.env' })).enabled, 'an ordinary pin stays enabled').not.toBe(false)
  })
  it('groups exactly the reverse proxy test images, keeps their -alpine variant, and runs no toolchain step for them', async () => {
    const extracted = extractPins(readFileSync(resolve(root, 'versions.env'), 'utf8'), 'versions.env', policy.customManagers[0]).deps
    const manager = getManagerConfig(config(), 'regex').manager
    const grouped = []
    for (const dep of extracted) {
      const applied = await rule({ ...dep, manager, packageFile: 'versions.env' })
      if (applied.groupName === 'reverse proxy test images')
        grouped.push(dep.depType)
    }
    expect(grouped.toSorted()).toEqual([...TEST_IMAGE_KEYS].toSorted())

    const nginx = extracted.find(dep => dep.depType === 'NGINX_IMAGE')
    expect(nginx.currentValue).toEndWith('-alpine')
    const { allowedVersions } = await rule({ ...nginx, manager, packageFile: 'versions.env' })
    const allowed = new RegExp(allowedVersions.slice(1, -1))
    expect(['1.30.0-alpine', '1.30-alpine', '3.7.18'].filter(version => !allowed.test(version))).toEqual([])
    expect([
      '1.30.0-alpine-slim',
      '1.30.0-perl',
      'latest',
      'v3.7.18',
    ].filter(version => allowed.test(version))).toEqual([])
    // Docker versioning proposes only a tag of the current variant, so the pin cannot move to the Debian build.
    expect(get('docker').isCompatible('1.31.0-alpine', nginx.currentValue)).toBe(true)
    expect(get('docker').isCompatible('1.31.0', nginx.currentValue)).toBe(false)

    const calls = []
    await postUpgrade(TEST_IMAGE_KEYS.map(depType => ({
      ...extracted.find(dep => dep.depType === depType),
      manager,
      packageFile: 'versions.env',
      newValue: extracted.find(dep => dep.depType === depType).currentValue.replace(/^(\d+)/, major => String(Number(major) + 1)),
    })), {
      trusted: '/trusted',
      run: (command, args) => {
        calls.push([command, args])
        return 'versions.env\0'
      },
    })
    expect(calls.map(([command, args]) => [command, args[0]])).toEqual([
      ['git', 'diff'],
    ])
  })
  it('accepts the pinned engine custom-manager metadata and synchronizes only the toolchain claims', async () => {
    const extraction = extractPins(readFileSync(resolve(root, 'versions.env'), 'utf8'), 'versions.env', policy.customManagers[0])
    const dependency = extraction.deps.find(dep => dep.depType === 'BUN_VERSION')
    const manager = getManagerConfig(config(), 'regex').manager
    const calls = []
    await postUpgrade([
      {
        ...dependency,
        manager,
        packageFile: 'versions.env',
        newValue: '1.4.2',
      },
    ], {
      run: (command, args) => calls.push([command, args]),
    })
    expect(calls).toEqual([
      [
        'task',
        ['sync-versions'],
      ],
    ])
  })
  it('retains indirect Go defaults while enabling tools and Hextra', async () => {
    const extraction = extractPackageFile('module example.com/app\nrequire (\n example.com/direct v1.0.0\n example.com/indirect v1.0.0 // indirect\n example.com/tool v1.0.0 // indirect\n)\ntool example.com/tool/cmd/tool\n')
    expect(extraction.deps.find(dep => dep.depName === 'example.com/indirect').enabled).toBe(false)
    expect(extraction.deps.find(dep => dep.depName === 'example.com/tool').enabled).toBeUndefined()
    const hextra = await rule({
      manager: 'gomod',
      packageFile: 'site/go.mod',
      depName: 'github.com/imfing/hextra',
      enabled: false,
      depType: 'indirect',
    })
    expect(hextra.enabled).toBe(true)
    const indirect = await rule({
      manager: 'gomod',
      packageFile: 'backend/go.mod',
      depName: 'example.com/indirect',
      enabled: false,
      depType: 'indirect',
    })
    expect(indirect.enabled).toBe(false)
    const security = mergeChildConfig(indirect, { isVulnerabilityAlert: true, force: config().vulnerabilityAlerts })
    expect(security.enabled).toBe(true)
    expect((await rule({ manager: 'gomod', packageFile: 'desktop/go/go.mod', depName: 'github.com/leapmux/leapmux' })).ignoreDeps).toContain('github.com/leapmux/leapmux')
  })
  it('keeps the dependency-import utility library eligible for routine Go updates', () => {
    const extraction = extractPackageFile(readFileSync(resolve(root, 'backend/go.mod'), 'utf8'))
    const dependency = extraction.deps.find(dep => dep.depName === 'golang.org/x/mod')
    expect(dependency.depType).toBe('require')
    expect(dependency.enabled).not.toBe(false)
  })
  it('requires dashboard approval for routine majors and preserves security overrides after major settings', async () => {
    const normal = mergeChildConfig(config(), config().major)
    expect(normal.dependencyDashboardApproval).toBe(true)
    const security = mergeChildConfig(mergeChildConfig(config(), { force: config().vulnerabilityAlerts }), config().major)
    expect(security.dependencyDashboardApproval).toBe(false)
    expect(security.schedule).toEqual([])
    expect(security.minimumReleaseAge).toBe('2 hours')
    expect(security.minimumReleaseAgeBehaviour).toBe('timestamp-optional')
    expect(security.internalChecksFilter).toBe('strict')
    expect(security.automerge).toBe(false)
    expect(security.autoApprove).toBe(false)
    expect(security.platformAutomerge).toBe(false)
    expect(security.commitMessageSuffix).toBe('')
    expect(security.vulnerabilityFixStrategy).toBe('lowest')
    expect(security.labels).toContain('security')
  })
  it('keeps the locally replaced self dependency ignored under forced security configuration', async () => {
    const dep = await applyPackageRules({
      ...config(),
      manager: 'gomod',
      packageFile: 'desktop/go/go.mod',
      depName: 'github.com/leapmux/leapmux',
      packageName: 'github.com/leapmux/leapmux',
      force: config().vulnerabilityAlerts,
    })
    expect(dep.ignoreDeps).toContain('github.com/leapmux/leapmux')
    for (const security of [false, true]) {
      const packageFiles = {
        gomod: [
          {
            packageFile: 'desktop/go/go.mod',
            deps: [
              {
                depName: 'github.com/leapmux/leapmux',
                packageName: 'github.com/leapmux/leapmux',
                currentValue: 'v0.0.0',
                datasource: 'go',
              },
            ],
          },
        ],
      }
      await fetchUpdates(mergeChildConfig(config(), security
        ? { isVulnerabilityAlert: true, force: config().vulnerabilityAlerts }
        : {}), packageFiles)
      expect(packageFiles.gomod[0].deps[0].skipReason).toBe('ignored')
      expect(packageFiles.gomod[0].deps[0].updates).toEqual([])
    }
    PackageFiles.clear()
  })
  it('keeps unrelated Tauri majors subject to approval and preserves exact security companion targets', async () => {
    const base = config()
    const targets = { '@tauri-apps/plugin-opener': '2.6.0', 'tauri-plugin-opener': '2.6.1' }
    const packageRules = [
      ...base.packageRules,
      ...securityCompanions(targets, base.vulnerabilityAlerts),
    ]
    const unrelated = await applyPackageRules({
      ...base,
      packageRules,
      manager: 'cargo',
      packageFile: 'desktop/rust/Cargo.toml',
      depName: 'tauri',
      packageName: 'tauri',
    })
    expect(mergeChildConfig(unrelated, unrelated.major).dependencyDashboardApproval).toBe(true)
    expect(unrelated.isVulnerabilityAlert).not.toBe(true)
    const nativeAlertRule = {
      matchPackageNames: ['tauri-plugin-opener'],
      isVulnerabilityAlert: true,
      force: base.vulnerabilityAlerts,
    }
    const affected = await applyPackageRules({
      ...base,
      packageRules: [...packageRules, nativeAlertRule],
      manager: 'cargo',
      packageFile: 'desktop/rust/Cargo.toml',
      depName: 'tauri-plugin-opener',
      packageName: 'tauri-plugin-opener',
    })
    expect(mergeChildConfig(affected, affected.major).dependencyDashboardApproval).toBe(false)
    expect(affected.allowedVersions).toBe('=2.6.1')
    expect(affected.rangeStrategy).toBe('pin')
  })
  it('preserves the safe exact constraint through the real native vulnerability rule in an isolated process', async () => {
    const packageInfo = { name: 'tauri', ecosystem: 'rust' }
    const primary = {
      package: packageInfo,
      severity: 'high',
      vulnerable_version_range: '>= 2.11.0, < 2.12.0',
      first_patched_version: { identifier: '2.12.0' },
    }
    const alerts = [
      {
        state: 'open',
        dependency: { manifest_path: 'desktop/rust/Cargo.lock' },
        security_vulnerability: primary,
        security_advisory: {
          summary: 'Fixture advisory',
          description: 'Fixture description',
          severity: 'high',
          identifiers: [
            { value: 'GHSA-fixture-code-test' },
          ],
          vulnerabilities: [
            primary,
            {
              ...primary,
              vulnerable_version_range: '>= 2.13.0, < 2.13.2',
              first_patched_version: { identifier: '2.13.2' },
            },
          ],
        },
      },
    ]
    const targets = await prepareTauriSecurity(alerts, policy, {
      npm: { '@tauri-apps/api': '2.11.1' },
      cargo: { tauri: '2.11.3' },
    }, {
      now: Date.parse('2026-10-28T00:00:00Z'),
      request: async url => isCrateIndexRead(url)
        ? crateIndexResponse(['2.12.0', '2.13.0', '2.13.2'].map(vers => ({
            name: 'tauri',
            vers,
            yanked: false,
            pubtime: '2026-10-20T00:00:00Z',
          })))
        : Response.json(url.includes('/dependencies')
            ? { dependencies: [] }
            : {
                time: { '2.13.0': '2026-10-20T00:00:00Z' },
              }),
    })
    const source = String.raw`
      const root=process.argv[1];
      const {pathToFileURL}=await import('node:url');
      const {resolve}=await import('node:path');
      const engine=p=>import(pathToFileURL(resolve(root,'.github/renovate/node_modules/renovate/dist',p)).href);
      const {init}=await engine('logger/index.js'); await init();
      const {policy,rules,alerts}=JSON.parse(process.argv[2]);
      const {default:api}=await engine('modules/platform/api.js');
      const {setPlatformApi}=await engine('modules/platform/index.js');
      api.set('github',{...api.get('github'),getVulnerabilityAlerts:async()=>alerts}); setPlatformApi('github');
      const {getConfig}=await engine('config/defaults.js');
      const {mergeChildConfig}=await engine('config/utils.js');
      const {detectVulnerabilityAlerts}=await engine('workers/repository/init/vulnerability.js');
      const {applyPackageRules}=await engine('util/package-rules/index.js');
      const {api:cargo}=await engine('modules/versioning/cargo/index.js');
      const config=mergeChildConfig(getConfig(),policy); config.packageRules.push(...rules);
      const native=await detectVulnerabilityAlerts(config);
      const dep=await applyPackageRules({...native,manager:'cargo',datasource:'crate',packageFile:'desktop/rust/Cargo.toml',packageName:'tauri',depName:'tauri',currentVersion:'2.11.3',currentValue:'2'});
      const major=mergeChildConfig(dep,dep.major);
      const {compile}=await engine('util/template/index.js');
      const routine=await applyPackageRules({...config,manager:'cargo',datasource:'crate',packageFile:'desktop/rust/Cargo.toml',packageName:'serde',depName:'serde',currentVersion:'1.0.0',currentValue:'1'});
      const render=upgrade=>(upgrade.prBodyNotes??[]).map(note=>compile(note,upgrade).trim()).filter(Boolean);
      console.log(JSON.stringify({constraint:dep.allowedVersions,firstFixed:dep.vulnerabilityFixVersion,safe:cargo.matches('2.13.2',dep.allowedVersions),unsafe:cargo.matches('2.13.0',dep.allowedVersions),later:cargo.matches('2.13.3',dep.allowedVersions),approval:major.dependencyDashboardApproval,age:major.minimumReleaseAge??null,schedule:major.schedule,notes:render(dep),routineNotes:render(routine)}));
    `
    const result = spawnSync('node', [
      '--input-type=module',
      '-e',
      source,
      root,
      JSON.stringify({
        policy,
        alerts,
        rules: securityCompanions(targets, policy.vulnerabilityAlerts),
      }),
    ], {
      encoding: 'utf8',
      env: { ...process.env, LOG_LEVEL: 'fatal', LOG_FORMAT: 'json' },
    })
    expect(result.status, result.stderr).toBe(0)
    const { notes, routineNotes, ...rule } = JSON.parse(result.stdout)
    expect(rule).toEqual({
      constraint: '=2.13.2',
      firstFixed: '2.12.0',
      safe: true,
      unsafe: false,
      later: false,
      approval: false,
      age: '2 hours',
      schedule: [],
    })
    // The repository note joins the advisory notes. It must not replace them.
    expect(notes.some(note => note.includes('Fixture advisory') && note.includes('GHSA-fixture-code-test')), JSON.stringify(notes)).toBe(true)
    expect(notes.filter(note => note.startsWith('Renovate proposes this security fix once the patched version is two hours old.'))).toHaveLength(1)
    expect(routineNotes).toEqual([])
  })
  it('proposes a security fix once it is two hours old, or without a timestamp, while routine updates still wait', async () => {
    const settings = {
      currentVersion: '1.0.0',
      depName: 'fixture',
      packageName: 'fixture',
      datasource: 'npm',
    }
    const hoursAgo = hours => new Date(Date.now() - hours * 3600000).toISOString()
    const young = {
      version: '2.0.0',
      releaseTimestamp: hoursAgo(1),
    }
    const aged = {
      version: '2.0.1',
      releaseTimestamp: hoursAgo(3),
    }
    const missing = { version: '2.0.2' }
    const security = mergeChildConfig(mergeChildConfig(config(), { isVulnerabilityAlert: true, force: config().vulnerabilityAlerts }), settings)
    const routine = mergeChildConfig(config(), settings)
    expect((await filterInternalChecks(security, get('semver'), 'major', [young])).pendingChecks).toBe(true)
    for (const candidate of [aged, missing]) {
      const proposed = await filterInternalChecks(security, get('semver'), 'major', [candidate])
      expect(proposed.pendingChecks, candidate.version).toBe(false)
      expect(proposed.release.version).toBe(candidate.version)
    }
    for (const candidate of [young, aged, missing]) {
      const waiting = await filterInternalChecks(routine, get('semver'), 'major', [candidate])
      expect(waiting.pendingChecks, candidate.version).toBe(true)
    }
  })
  it('holds a security fix to at least the age under which Renovate aborts the run on failed artifacts', () => {
    // Renovate throws a lockfile error, which ends the whole run, when the artifacts of a
    // new branch fail and its release is younger than these two hours. No option changes it.
    const branch = readFileSync(resolve(root, '.github/renovate/node_modules/renovate/dist/workers/repository/update/branch/index.js'), 'utf8')
    const abort = /plus\(\{ hours: (\d+) \}\)[\s\S]{0,400}throw new Error\(MANAGER_LOCKFILE_ERROR\)/.exec(branch)
    expect(abort, 'Renovate moved the lockfile-error abort of a young branch').not.toBeNull()
    expect(securityReleaseAgeMs(policy)).toBeGreaterThanOrEqual(Number(abort[1]) * 3600000)
  })
  it('filters pending releases even when no older candidate exists', async () => {
    const settings = {
      ...config(),
      currentVersion: '1.0.0',
      depName: 'fixture',
      packageName: 'fixture',
      datasource: 'npm',
    }
    const young = {
      version: '2.0.0',
      releaseTimestamp: new Date(Date.now() - 6 * 86400000).toISOString(),
    }
    const missing = { version: '2.0.1' }
    for (const candidate of [young, missing]) {
      const result = await filterInternalChecks(settings, get('semver'), 'major', [candidate])
      expect(result.pendingChecks).toBe(true)
    }
    const older = {
      version: '2.0.0',
      releaseTimestamp: new Date(Date.now() - 8 * 86400000).toISOString(),
    }
    const result = await filterInternalChecks(settings, get('semver'), 'major', [
      older,
      { ...young, version: '2.1.0' },
    ])
    expect(result.release.version).toBe('2.0.0')
    expect(result.pendingChecks).toBe(false)
  })
  it('allows routine and lockfile branches whenever the workflow runs', () => {
    const maintenance = mergeChildConfig(config(), config().lockFileMaintenance)
    // GitHub starts the 03:17 Seoul trigger about four hours late. In Seoul these
    // instants are Monday 07:20, Thursday 07:45, and Saturday 15:00. Each one
    // falls outside the old Monday 02:00 through 06:00 window.
    try {
      for (const iso of ['2026-11-01T22:20:00Z', '2026-10-28T22:45:57Z', '2026-10-31T06:00:00Z']) {
        setSystemTime(new Date(iso))
        expect(isScheduledNow(config()), iso).toBe(true)
        expect(isScheduledNow(maintenance, 'schedule'), iso).toBe(true)
      }
    }
    finally {
      setSystemTime()
    }
    // A rule with its own window would hide its branches from the dry run that measures the
    // queue, so no rule and no manager may set one.
    for (const [index, packageRule] of policy.packageRules.entries())
      expect(packageRule.schedule, `packageRules[${index}]`).toBeUndefined()
    for (const manager of policy.enabledManagers)
      expect(policy[manager]?.schedule, manager).toBeUndefined()
  })
  it('schedules one run a week at 03:17 on Friday in Seoul', () => {
    const workflow = Bun.YAML.parse(readFileSync(resolve(root, '.github/workflows/renovate.yaml'), 'utf8'))
    expect(workflow.on.schedule).toHaveLength(1)
    const [{ cron, timezone = 'UTC' }] = workflow.on.schedule
    const friday = DateTime.fromISO('2026-11-27T03:17:00+09:00', { setZone: true })
    expect(cronMatches(cron, friday, timezone)).toBe(true)
    for (let days = 1; days < 7; days++)
      expect(cronMatches(cron, friday.plus({ days }), timezone)).toBe(false)
  })
  it('renders capitalized dependency titles shorter than 72 characters', async () => {
    for (const [manager, packageFile, depName] of [
      ['gomod', 'backend/go.mod', 'github.com/cenkalti/backoff/v7'],
      ['gomod', 'site/go.mod', 'github.com/imfing/hextra'],
      ['bun', 'frontend/package.json', '@bufbuild/protobuf'],
      ['cargo', 'desktop/rust/Cargo.toml', 'tauri-plugin-notification'],
      ['github-actions', '.github/workflows/ci.yaml', 'actions/checkout'],
      ['regex', 'versions.env', 'node'],
    ]) {
      const dep = await rule({
        manager,
        packageFile,
        depName,
        currentValue: '1.0.0',
        newValue: '2.0.0',
        newVersion: '2.0.0',
        newMajor: 2,
        updateType: 'major',
        branchName: 'renovate/fixture',
        depType: 'require',
      })
      const branch = generateBranchConfig([dep])
      expect(branch.prTitle).toMatch(/^chore\(deps\): Update /)
      expect(branch.prTitle.length).toBeLessThan(72)
    }
  })
  it('labels routine updates as dependencies and GitHub Actions updates with github_actions and area:ci-build', async () => {
    const goDep = await rule({
      manager: 'gomod',
      packageFile: 'backend/go.mod',
      depName: 'github.com/cenkalti/backoff/v7',
    })
    expect(goDep.labels).toContain('dependencies')
    expect(goDep.addLabels ?? []).not.toContain('github_actions')

    const actionDep = await rule({
      manager: 'github-actions',
      packageFile: '.github/workflows/ci.yaml',
      depName: 'actions/checkout',
    })
    expect(actionDep.labels).toContain('dependencies')
    expect(actionDep.addLabels).toEqual(expect.arrayContaining(['github_actions', 'area:ci-build']))
    expect(policy.dependencyDashboard.labels).toEqual(['dependencies'])
  })
  it('omits the commit body and the PR footer', () => {
    expect(policy.commitBody).toBe('')
    expect(policy.commitTrailers).toEqual([])
    expect(policy.commitBodyTable).toBe(false)
    expect(policy.prFooter).toBe('')
  })
  it('renders only the dependency table even when upstream details exceed the platform limit', () => {
    const table = '| Package | Change |\n|---|---|\n| prost | 0.14.5 → 0.14.6 |'
    const warnings = getWarnings({
      warnings: [
        { topic: 'fixture', message: 'Artifact generation failed.' },
      ],
    })
    const details = 'Upstream security and release details.\n'.repeat(1600)
    expect(details.length).toBeGreaterThan(58000)
    const body = compile(policy.prBodyTemplate, {
      table,
      warnings,
      notes: details,
      changelogs: details,
    }, false)
    expect(body).toBe(table)
    expect(smartTruncate(body, 58000)).toBe(table)
  })
  it('groups prepared gtk updates into renovate/tauri for routine bumps and renovate/security for security bumps', async () => {
    const cargoManifestText = '[dependencies]\ntauri = "=2.12.7"\n\n[target.\'cfg(target_os = "linux")\'.dependencies]\ngtk = "0.18"\n'
    const baseline = {
      npm: { '@tauri-apps/api': '2.12.5' },
      cargo: { tauri: '2.12.7' },
    }
    const request = async url => isCrateIndexRead(url)
      ? crateIndexResponse([
          { vers: '2.12.7', pubtime: '2026-01-01T00:00:00Z' },
          { vers: '2.13.0', pubtime: '2026-01-01T00:00:00Z' },
        ])
      : Response.json({
          dependencies: [
            {
              crate_id: 'gtk',
              req: '^0.19',
              kind: 'normal',
              optional: false,
              target: 'cfg(target_os = "linux")',
            },
          ],
        })
    const routineRules = await prepareTauriAlignedRules({
      baseline,
      cargoManifestText,
      policy,
      now: Date.parse('2026-02-01T00:00:00Z'),
      request,
    })
    const routineConfig = mergeChildConfig(getConfig(), {
      ...policy,
      packageRules: [
        ...policy.packageRules,
        ...routineRules,
      ],
    })
    const routine = await branchifyUpgrades({
      ...routineConfig,
      errors: [],
      warnings: [],
      repoIsOnboarded: true,
    }, {
      bun: [
        {
          packageFile: 'frontend/package.json',
          deps: [
            {
              depName: '@tauri-apps/api',
              packageName: '@tauri-apps/api',
              datasource: 'npm',
              currentValue: '2.12.5',
              updates: [
                { updateType: 'minor', newValue: '2.13.0', newVersion: '2.13.0' },
              ],
            },
          ],
        },
      ],
      cargo: [
        {
          packageFile: 'desktop/rust/Cargo.toml',
          deps: [
            {
              depName: 'tauri',
              packageName: 'tauri',
              datasource: 'crate',
              currentValue: '=2.12.7',
              updates: [
                { updateType: 'minor', newValue: '=2.13.0', newVersion: '2.13.0' },
              ],
            },
            {
              depName: 'gtk',
              packageName: 'gtk',
              datasource: 'crate',
              currentValue: '0.18',
              currentVersion: '0.18.2',
              isSingleVersion: true,
              updates: [
                { updateType: 'minor', newValue: '0.19', newVersion: '0.19.0' },
              ],
            },
          ],
        },
      ],
    })
    const routineBranches = routine.branches.filter(branch => !branch.isLockFileMaintenance)
    expect(routineBranches).toHaveLength(1)
    expect(routineBranches[0].branchName).toBe('renovate/tauri')
    expect(routineBranches[0].prTitle).toBe('chore(deps): Update Tauri')
    expect(routineBranches[0].upgrades.map(upgrade => upgrade.depName).sort()).toEqual([
      '@tauri-apps/api',
      'gtk',
      'tauri',
    ])

    const securityTargets = { '@tauri-apps/api': '2.13.0', 'tauri': '2.13.0' }
    const securityRules = [
      ...securityCompanions(securityTargets, policy.vulnerabilityAlerts),
      ...(await prepareTauriAlignedRules({
        baseline,
        cargoManifestText,
        securityTargets,
        policy,
        now: Date.parse('2026-02-01T00:00:00Z'),
        request,
      })),
    ]
    const securityConfig = mergeChildConfig(getConfig(), {
      ...policy,
      packageRules: [
        ...policy.packageRules,
        ...securityRules,
      ],
    })
    const security = await branchifyUpgrades({
      ...securityConfig,
      errors: [],
      warnings: [],
      repoIsOnboarded: true,
    }, {
      bun: [
        {
          packageFile: 'frontend/package.json',
          deps: [
            {
              depName: '@tauri-apps/api',
              packageName: '@tauri-apps/api',
              datasource: 'npm',
              currentValue: '2.12.5',
              updates: [
                { updateType: 'minor', newValue: '2.13.0', newVersion: '2.13.0' },
              ],
            },
          ],
        },
      ],
      cargo: [
        {
          packageFile: 'desktop/rust/Cargo.toml',
          deps: [
            {
              depName: 'tauri',
              packageName: 'tauri',
              datasource: 'crate',
              currentValue: '=2.12.7',
              updates: [
                { updateType: 'minor', newValue: '=2.13.0', newVersion: '2.13.0' },
              ],
            },
            {
              depName: 'gtk',
              packageName: 'gtk',
              datasource: 'crate',
              currentValue: '0.18',
              currentVersion: '0.18.2',
              isSingleVersion: true,
              updates: [
                { updateType: 'minor', newValue: '0.19', newVersion: '0.19.0' },
              ],
            },
          ],
        },
      ],
    })
    const securityBranches = security.branches.filter(branch => !branch.isLockFileMaintenance)
    expect(securityBranches).toHaveLength(1)
    expect(securityBranches[0].branchName).toBe('renovate/security')
    expect(securityBranches[0].upgrades.map(upgrade => upgrade.depName).sort()).toEqual([
      '@tauri-apps/api',
      'gtk',
      'tauri',
    ])
  })
})
