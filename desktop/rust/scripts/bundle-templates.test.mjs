import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { describe, expect, it } from 'bun:test'
import { scratchDirectories } from '../../../scripts/test-support.mjs'

const root = resolve(import.meta.dirname, '../../..')
const read = path => readFileSync(resolve(root, path), 'utf8')

describe('LeapMux Computer Use.app', () => {
  it('requires the macOS version that the binary and the Objective-C bridge are built for', () => {
    const plist = read('desktop/rust/macos/LeapMuxComputer-Info.plist')
    const required = /<key>LSMinimumSystemVersion<\/key>\s*<string>([^<]+)<\/string>/.exec(plist)?.[1]
    const bridge = /-mmacosx-version-min=([\d.]+)/.exec(read('computer/rust/build.rs'))?.[1]
    const task = Bun.YAML.parse(read('Taskfile.yaml')).tasks['build-computer']
    expect(required).toBe('14.0')
    expect(bridge).toBe(required)
    expect(task.vars.MACOS_MINIMUM_VERSION).toBe(required)
    expect(task.env.MACOSX_DEPLOYMENT_TARGET).toBe('{{.MACOS_MINIMUM_VERSION}}')
    // A binary of an older target must not stay in the build cache.
    expect(task.vars.CACHE_CONTEXT).toContain('{{.MACOS_MINIMUM_VERSION}}')
  })

  it('gets the icon that its Info.plist asks for', () => {
    const plist = read('desktop/rust/macos/LeapMuxComputer-Info.plist')
    const icon = /<key>CFBundleIconFile<\/key>\s*<string>([^<]+)<\/string>/.exec(plist)?.[1]
    expect(icon).toBe('icon.icns')
    const task = Bun.YAML.parse(read('Taskfile.yaml')).tasks['build-desktop-darwin']
    const commands = task.cmds.join('\n')
    const stage = commands.indexOf('install-macos-icons.sh')
    expect(stage).toBeGreaterThan(commands.indexOf('LeapMuxComputer-Info.plist'))
    expect(stage).toBeLessThan(commands.indexOf('sign-macos.sh'))
    expect(commands).toContain(`desktop "\${desktop_app}" computer "\${helper_app}"`)
    for (const app of ['desktop', 'computer']) {
      expect(task.sources).toContain(`icons/${app}/AppIcon.icon/**/*`)
      expect(task.sources).toContain(`desktop/rust/icons/${app}.iconset/*.png`)
    }
    expect(task.vars.CACHE_CONTEXT).toContain('{{.SDK_CONTEXT}}')
    const workflow = Bun.YAML.parse(read('.github/workflows/desktop-artifacts.yaml'))
    expect(workflow.jobs.macos.env.LEAPMUX_REQUIRE_MACOS_CATALOG).toBe('true')
  })
})

describe('macOS service package', () => {
  it.skipIf(process.platform === 'win32')('keeps a local signing build offline from notarization', () => {
    const scratch = scratchDirectories()
    const dir = scratch.create('sign-service')
    try {
      const calls = join(dir, 'calls')
      const runner = join(dir, 'sign-service.sh')
      writeFileSync(runner, read('desktop/rust/scripts/sign-service.sh'))
      for (const command of ['codesign', 'notarize-macos.sh', 'spctl', 'xcrun'])
        writeFileSync(join(dir, command), '#!/bin/sh\nprintf "%s %s\\n" "$0" "$*" >> "$CALLS"\n', { mode: 0o755 })
      execFileSync('bash', [runner, 'LeapMux Service.app'], {
        env: {
          PATH: `${dir}:${process.env.PATH}`,
          CALLS: calls,
          MACOS_CODESIGN_IDENTITY: 'test',
        },
      })
      const lines = readFileSync(calls, 'utf8').trim().split('\n')
      expect(lines).toHaveLength(4)
      expect(lines.every(line => line.includes('codesign '))).toBe(true)
      expect(lines[0]).toEndWith('LeapMux Service.app/Contents/Helpers/LeapMux Computer Use.app')
      expect(lines[2]).toEndWith('LeapMux Service.app')
    }
    finally {
      scratch.cleanup()
    }
  })

  it('ships the same nested helper in both signed products', () => {
    const tasks = Bun.YAML.parse(read('Taskfile.yaml')).tasks
    const cli = tasks['sign-and-notarize-darwin-cli'].cmds.join('\n')
    const desktop = tasks['build-desktop-darwin'].cmds.join('\n')
    expect(desktop).toContain('LeapMux Service.app/Contents/MacOS/leapmux')
    expect(desktop).toContain('helper_app="$service/Contents/Helpers/LeapMux Computer Use.app"')
    expect(desktop).toContain('desktop "$service"')
    expect(read('desktop/rust/macos/LeapMuxService-Info.plist')).toContain('<string>LeapMux Desktop.icns</string>')
    expect(read('desktop/rust/macos/LeapMuxService-Info.plist')).toContain('<string>dev.leapmux.service</string>')
    expect(read('desktop/rust/scripts/sign-macos.sh')).toContain('sign-service.sh')
    expect(desktop).not.toContain('--notarize')
    expect(tasks['sign-and-notarize-darwin-app'].cmds.join('\n')).toContain('--notarize')
    expect(cli).toContain('sign-service.sh')
    expect(cli).toContain('--notarize')
    expect(cli).toContain('ln -s {{.APP_PATH}}/Contents/MacOS/leapmux')
    const sign = read('desktop/rust/scripts/sign-service.sh')
    expect(sign).toContain('for app in "$service/Contents/Helpers/LeapMux Computer Use.app" "$service"')
    expect(sign).toContain('stapler validate')
    const identity = read('scripts/macos-helper-identity.sh')
    expect(identity).toContain('identifier "dev.leapmux.computer"')
    expect(identity).toContain('--extract-certificates')
    const jobs = Bun.YAML.parse(read('.github/workflows/desktop-artifacts.yaml')).jobs
    for (const job of ['macos-app-sign', 'macos-cli-sign'])
      expect(jobs[job].steps.find(step => step.id === 'identity').run).toContain('LeapMux Service.app/Contents/Helpers/LeapMux Computer Use.app')
    expect(jobs['compare-macos-helpers'].steps[0].run).toContain('test "$DESKTOP" = "$CLI"')
  })
})

describe('windows/main.wxs', () => {
  it('lists each LeapMux component and path variable among the changes to apply again after a Tauri update', () => {
    const template = read('desktop/rust/windows/main.wxs')
    const end = template.indexOf('-->')
    const header = template.slice(0, end)
    const body = template.slice(end)
    const variables = new Set(body.match(/\$\(env\.TAURI_LEAPMUX_\w+\)/g))
    const components = new Set([...body.matchAll(/<Component Id="(Leapmux\w+)"/g)].map(match => match[1]))
    expect(variables.size).toBeGreaterThanOrEqual(3)
    expect(components.size).toBeGreaterThanOrEqual(3)
    for (const name of [...variables, ...components])
      expect(header).toContain(name)
  })
})

describe('Linux Computer Use packages', () => {
  it('supplies the runtime libraries for the physical control indicator', () => {
    const config = JSON.parse(read('desktop/rust/tauri.linux.conf.json'))
    expect(config.bundle.linux.deb.depends).toContain('libpangocairo-1.0-0')
    const commands = Bun.YAML.parse(read('Taskfile.yaml')).tasks['build-desktop-linux'].cmds.join('\n')
    const stage = commands.indexOf('cp -f leapmux-computer-use')
    const repack = commands.indexOf('APPIMAGE_EXTRACT_AND_RUN=1')
    expect(stage).toBeGreaterThan(0)
    expect(repack).toBeGreaterThan(stage)
    const libraries = commands.slice(stage, repack)
    for (const soname of ['libpangocairo-1.0.so.0', 'libpango-1.0.so.0', 'libcairo.so.2'])
      expect(libraries).toContain(soname)
  })
})

describe('Ubuntu browser profile', () => {
  it('uses the CLI profile and the package hooks for installation, upgrades and removal', () => {
    const { deb } = JSON.parse(read('desktop/rust/tauri.linux.conf.json')).bundle.linux
    const policy = deb.files['/usr/share/leapmux/leapmux-browser.apparmor']
    expect(policy).toBe('../../backend/internal/worker/browser/leapmux-browser.apparmor')
    expect(read('backend/internal/worker/browser/setup_linux.go')).toContain('//go:embed leapmux-browser.apparmor')
    const tasks = Bun.YAML.parse(read('Taskfile.yaml')).tasks
    for (const task of ['build-cli-commands', 'build-backend', 'build-backend-docker', 'build-desktop-sidecar', 'build-desktop-linux'])
      expect(tasks[task].sources).toContain('backend/internal/worker/browser/leapmux-browser.apparmor')
    expect(deb.preRemoveScript).toBe(deb.postInstallScript)
    const hook = read(`desktop/rust/${deb.postInstallScript}`)
    expect(hook).toContain('apparmor_parser -Q')
    expect(hook).toContain('apparmor_parser -r')
    expect(hook).toContain('apparmor_parser -R')
  })

  it.skipIf(process.platform === 'win32')('updates and removes only profiles marked by LeapMux', () => {
    const scratch = scratchDirectories()
    try {
      const dir = scratch.create('browser-policy')
      const policy = read('backend/internal/worker/browser/leapmux-browser.apparmor')
      const source = join(dir, 'package')
      const target = join(dir, 'leapmux-browser')
      const calls = join(dir, 'calls')
      const hook = read('desktop/rust/scripts/browser-profile.sh')
        .replace('/usr/share/leapmux/leapmux-browser.apparmor', './package')
        .replaceAll('/etc/apparmor.d', '.')
        .replaceAll('/sys/module/apparmor/parameters/enabled', './enabled')
        .replace('/.dockerenv', './docker')
        .replace('/run/.containerenv', './container')
      writeFileSync(source, policy)
      writeFileSync(join(dir, 'enabled'), 'Y\n')
      writeFileSync(join(dir, 'systemd-detect-virt'), '#!/bin/sh\nexit 1\n', { mode: 0o755 })
      writeFileSync(join(dir, 'apparmor_parser'), '#!/bin/sh\necho "$1" >> "$CALLS"\n', { mode: 0o755 })
      const marker = '# Managed by LeapMux. Put your changes in local/leapmux-browser.'
      const older = `${marker}\n# Older version\n`
      for (const action of ['configure', 'remove']) {
        for (const current of [older, policy, `# Local policy\n${marker}\n`]) {
          writeFileSync(target, current)
          writeFileSync(calls, '')
          execFileSync('sh', ['-s', '--', action], {
            cwd: dir,
            input: hook,
            env: { PATH: `${dir}:${process.env.PATH}`, CALLS: calls },
          })
          const managed = current === older || current === policy
          const removed = managed && action === 'remove'
          expect(existsSync(target)).toBe(!removed)
          if (!removed)
            expect(readFileSync(target, 'utf8')).toBe(managed ? policy : current)
          const operations = readFileSync(calls, 'utf8').split('\n').filter(arg => arg === '-r' || arg === '-R')
          expect(operations).toEqual(managed ? [removed ? '-R' : '-r'] : [])
        }
      }
      expect(policy.startsWith(`${marker}\n`)).toBe(true)
      expect(policy).toContain('include if exists <local/leapmux-browser>')
    }
    finally {
      scratch.cleanup()
    }
  })
})
