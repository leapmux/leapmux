import { Buffer } from 'node:buffer'
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { elevateSessionViaAPI, TEST_ADMIN_PASSWORD } from './helpers/api'
import { approveOAuthDeviceCode, mintCLITokenForAdmin, spawnCLILive } from './helpers/cli'
import { runDeveloperToolsCLI, startDeveloperToolsWorker, suiteDeveloperToolsHome } from './helpers/developerTools'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { fetchHub } from './helpers/hubTransport'
import { createTestDirectory } from './helpers/runDirectory'
import { isInsideDirectory } from './helpers/runRoot'

interface CLIReview {
  destinations: Array<{
    destination_id: string
    worker_id?: string
    operation_id?: string
    review?: { changes?: Array<{ paths?: string[], actionable?: boolean, action?: string }> }
    status?: {
      installed_shells?: Array<{ shell: string, executable: string, profile_id: string, interactive_profile?: string }>
      resources?: Array<{ id: string, revision: string, path: string, state: string }>
    }
    receipt?: {
      operation_id: string
      state: string
      items: Array<{ paths?: string[], action: string, outcome: string, resource_id?: string, backup_path?: string, next_action?: string }>
    }
  }>
}

function result<T>(out: { stdout: string, stderr: string, exitCode: number }): T {
  expect(out.exitCode, out.stderr || out.stdout).toBe(0)
  return JSON.parse(out.stdout).data as T
}

test.describe('developer tools CLI', () => {
  test('previews, installs, inspects and removes local completion', setupFixtureRequired, async () => {
    const home = suiteDeveloperToolsHome()
    const status = result<CLIReview>(await runDeveloperToolsCLI(home, ['setup', 'status', '--json']))
    expect(status.destinations).toHaveLength(1)
    const available = status.destinations[0]!.status!.installed_shells ?? []
    const shell = available.find(s => s.shell === 'SETUP_SHELL_BASH')?.shell ?? available[0]!.shell
    const family = shell.replace('SETUP_SHELL_', '').toLowerCase()

    const dry = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'completion',
      'install',
      family,
      '--no-startup-file',
      family,
      '--dry-run',
      '--json',
    ]))
    const paths = dry.destinations[0]!.review!.changes!.filter(c => c.actionable && c.action === 'SETUP_ACTION_WRITE_COMPLETION').flatMap(c => c.paths ?? [])
    expect(paths.length).toBeGreaterThan(0)
    for (const path of paths) {
      expect(path.startsWith(home)).toBe(true)
      expect(existsSync(path)).toBe(false)
    }

    const applied = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'completion',
      'install',
      family,
      '--no-startup-file',
      family,
      '--yes',
      '--json',
    ]))
    expect(applied.destinations[0]!.receipt!.operation_id).toBe(applied.destinations[0]!.operation_id)
    for (const path of paths)
      expect(readFileSync(path, 'utf8')).toContain('leapmux')

    const installed = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'completion',
      'status',
      family,
      '--json',
    ]))
    const inventory = installed.destinations[0]!.status!
    expect(new Set(inventory.installed_shells!.map(s => s.shell))).toEqual(new Set([shell]))
    for (const path of paths) {
      expect(inventory.resources).toContainEqual(expect.objectContaining({
        path,
        state: 'SETUP_STATE_UNVERIFIED',
      }))
    }
    result(await runDeveloperToolsCLI(home, [
      'completion',
      'uninstall',
      family,
      '--yes',
      '--json',
    ]))
    for (const path of paths)
      expect(existsSync(path)).toBe(false)
  })

  test('removes the managed startup block twice without changing the surrounding profile', setupFixtureRequired, async () => {
    const home = join(createTestDirectory('developer-tools-uninstall-'), 'home')
    const status = result<CLIReview>(await runDeveloperToolsCLI(home, ['setup', 'status', '--json']))
    const shells = status.destinations[0]!.status!.installed_shells ?? []
    const preferred = process.platform === 'win32'
      ? 'SETUP_SHELL_POWERSHELL'
      : 'SETUP_SHELL_BASH'
    const shell = shells.find(s => s.shell === preferred)
      ?? shells.find(s => s.shell !== 'SETUP_SHELL_FISH' && s.interactive_profile)
    expect(shell, 'the fixture needs a shell that loads a startup file').toBeDefined()
    const family = shell!.shell.replace('SETUP_SHELL_', '').toLowerCase()
    const candidate = shell!.interactive_profile
    const profile = candidate && isInsideDirectory(candidate, home, { allowEqual: false })
      ? candidate
      : join(home, family === 'powershell'
          ? 'fixture-profile.ps1'
          : 'fixture-profile')
    mkdirSync(dirname(profile), { recursive: true })
    const before = Buffer.from('# User profile\n# Keep the first setting.\n')
    writeFileSync(profile, before)
    if (profile !== candidate) {
      result(await runDeveloperToolsCLI(home, [
        'setup',
        'resolve-profile',
        '--shell',
        family,
        '--profile-id',
        shell!.profile_id,
        '--profile-path',
        profile,
        '--json',
      ]))
    }
    const applied = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'completion',
      'install',
      family,
      '--startup-file',
      family,
      '--yes',
      '--json',
    ]))
    expect(applied.destinations[0]!.receipt!.items).toContainEqual(expect.objectContaining({
      action: 'SETUP_ACTION_EDIT_PROFILE',
      outcome: 'SETUP_OUTCOME_APPLIED',
      paths: [profile],
    }))
    expect(readFileSync(profile, 'utf8')).toContain('>>> LeapMux completion >>>')
    const after = Buffer.from('# Keep the later setting.\n')
    writeFileSync(profile, after, { flag: 'a' })
    const expected = Buffer.concat([before, after])

    for (let run = 0; run < 2; run++) {
      result(await runDeveloperToolsCLI(home, [
        'completion',
        'uninstall',
        family,
        '--yes',
        '--json',
      ]))
      expect(readFileSync(profile)).toEqual(expected)
    }
  })

  test('preserves an admitted operation on recovery and backs up one reviewed skill edit', setupFixtureRequired, async () => {
    const home = join(createTestDirectory('developer-tools-repair-'), 'home')
    const applied = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'setup',
      '--skills',
      '--target',
      'agents',
      '--yes',
      '--json',
    ]))
    const original = applied.destinations[0]!.receipt!
    expect(original.state).toBe('SETUP_RUN_STATE_COMPLETE')
    const file = join(home, '.agents', 'skills', 'leapmux-review', 'SKILL.md')
    const sibling = join(home, '.agents', 'skills', 'leapmux', 'SKILL.md')
    const marker = join(dirname(file), '.leapmux-skill.json')
    const siblingMarker = join(dirname(sibling), '.leapmux-skill.json')
    const fileIdentity = () => (JSON.parse(readFileSync(marker, 'utf8')) as { file_identities: Record<string, string> }).file_identities['SKILL.md']
    const originalIdentity = fileIdentity()
    expect(originalIdentity).toBeTruthy()
    const originalSiblingMarker = readFileSync(siblingMarker, 'utf8')
    const bundled = readFileSync(file, 'utf8')
    const edited = '# Keep this local edit until exact repair\n'
    const otherEdit = '# Preserve this other local edit\n'
    writeFileSync(file, edited)
    writeFileSync(sibling, otherEdit)

    const resumed = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'setup',
      'resume',
      original.operation_id,
      '--yes',
      '--json',
    ]))
    expect(resumed.destinations[0]!.receipt).toEqual(original)
    expect(readFileSync(file, 'utf8')).toBe(edited)
    const retired = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'setup',
      'retire',
      original.operation_id,
      '--yes',
      '--json',
    ]))
    expect(retired.destinations[0]!.receipt).toEqual(original)
    expect(readFileSync(sibling, 'utf8')).toBe(otherEdit)

    const current = result<CLIReview>(await runDeveloperToolsCLI(home, ['setup', 'status', '--json']))
    const resource = current.destinations[0]!.status!.resources!.find(r => r.path === file)!
    expect(resource.state).toBe('SETUP_STATE_MODIFIED')
    const scope = [
      '--resource',
      resource.id,
      '--revision',
      resource.revision,
    ]
    const review = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'setup',
      'repair',
      ...scope,
      '--force',
      '--dry-run',
      '--json',
    ]))
    const actionablePaths = review.destinations[0]!.review!.changes!.filter(c => c.actionable).flatMap(c => c.paths ?? [])
    expect(actionablePaths).toEqual([file, marker])
    expect(fileIdentity()).toBe(originalIdentity)
    expect(readFileSync(file, 'utf8')).toBe(edited)
    const repair = result<CLIReview>(await runDeveloperToolsCLI(home, [
      'setup',
      'repair',
      ...scope,
      '--force',
      '--yes',
      '--json',
    ]))
    const item = repair.destinations[0]!.receipt!.items.find(i => i.resource_id === resource.id)!
    expect(item.outcome).toBe('SETUP_OUTCOME_APPLIED')
    expect(readFileSync(item.backup_path!, 'utf8')).toBe(edited)
    expect(readFileSync(file, 'utf8')).toBe(bundled)
    expect(fileIdentity()).toBeTruthy()
    expect(fileIdentity()).not.toBe(originalIdentity)
    expect(readFileSync(siblingMarker, 'utf8')).toBe(originalSiblingMarker)
    expect(readFileSync(sibling, 'utf8')).toBe(otherEdit)
    const inventory = result<{ units: unknown[] }>(await runDeveloperToolsCLI(home, ['setup', 'reconcile-local', '--json']))
    expect(inventory.units).toEqual([])
  })

  test('confirms a literal profile path and records a failed verification on an empty command path', setupFixtureRequired, async () => {
    const home = join(createTestDirectory('developer-tools-profile-'), 'home')
    const env = { PATH: home }
    const current = result<CLIReview>(await runDeveloperToolsCLI(home, ['setup', 'status', '--json'], env))
    const status = current.destinations[0]!.status!
    const shell = status.installed_shells!.find(s => s.shell === 'SETUP_SHELL_BASH') ?? status.installed_shells![0]!
    const family = shell.shell.replace('SETUP_SHELL_', '').toLowerCase()
    const profile = join(home, 'chosen profile with spaces')
    const content = '# Preserve the existing profile contents\n'
    writeFileSync(profile, content, { mode: 0o600 })
    const binding = result<{ Path: string, ProfileID: string, Executable: string }>(await runDeveloperToolsCLI(home, [
      'setup',
      'resolve-profile',
      '--shell',
      family,
      '--profile-id',
      shell.profile_id,
      '--profile-path',
      profile,
      '--yes',
      '--json',
    ], env))
    expect(binding.Path).toBe(profile)
    expect(binding.ProfileID).toBe(shell.profile_id)
    expect(binding.Executable).toBe(shell.executable)
    expect(readFileSync(profile, 'utf8')).toBe(content)

    const verification = await runDeveloperToolsCLI(home, [
      'setup',
      'verify',
      '--resource',
      shell.profile_id,
      '--json',
    ], env)
    expect(verification.exitCode).toBe(1)
    const receipt = (JSON.parse(verification.stdout).data as CLIReview).destinations[0]!.receipt!
    expect(receipt.items).toHaveLength(1)
    expect(receipt.items[0]).toMatchObject({
      action: 'SETUP_ACTION_VERIFY_SHELL',
      resource_id: shell.profile_id,
      outcome: 'SETUP_OUTCOME_FAILED',
      next_action: 'SETUP_RECOVERY_VERIFY',
    })
    const saved = await runDeveloperToolsCLI(home, [
      'setup',
      'result',
      receipt.operation_id,
      '--json',
    ], env)
    expect(saved.exitCode).toBe(1)
    expect((JSON.parse(saved.stdout).data as CLIReview).destinations[0]!.receipt).toEqual(receipt)
    expect(readFileSync(profile, 'utf8')).toBe(content)
  })

  test('requires explicit setup consent on a built-in CLI login', setupFixtureRequired, async ({ leapmuxServer }) => {
    const worker = await startDeveloperToolsWorker(leapmuxServer, 'developer-tools-oauth')
    try {
      const config = createTestDirectory('developer-tools-oauth-')
      const env = { LEAPMUX_CONTROL_CONFIG_DIR: config }
      const home = suiteDeveloperToolsHome()
      const hub = leapmuxServer.hubUrl
      const cookie = leapmuxServer.adminToken
      await elevateSessionViaAPI(hub, cookie, TEST_ADMIN_PASSWORD)

      for (const requestSetup of [false, true]) {
        const login = [
          'auth',
          'login',
          '--hub',
          hub,
          '--device-code',
          '--json',
        ]
        if (requestSetup)
          login.push('--scope', 'worker:setup')
        const proc = spawnCLILive(null, login, { env })
        try {
          const code = () => /user_code=([A-Z0-9-]+)/.exec(proc.stderr())?.[1]
          await expect.poll(code).toBeTruthy()
          const userCode = code()!
          const consent = await fetchHub(`${hub}/oauth/device?user_code=${encodeURIComponent(userCode)}`, {
            headers: { Cookie: cookie },
          })
          expect(consent.status).toBe(200)
          const html = await consent.text()
          const description = 'Inspect and update command-line tools, shell startup files and agent skills on your workers.'
          const state = requestSetup ? 'granted' : 'not-granted'
          const permission = html.match(/<li class="(granted|not-granted)">[^\n]*?<span class="scope-token">worker:setup<\/span>[^\n]*?<\/li>/)?.[0]
          expect(permission).toBeDefined()
          expect(permission).toContain(`<li class="${state}">`)
          expect(permission).toContain(description)
          await approveOAuthDeviceCode(hub, cookie, userCode)
          const finished = await proc.finished
          expect(finished.code, proc.stderr()).toBe(0)
          const grant = JSON.parse(proc.stdout()).data as { scope: string }
          expect(grant.scope.split(' ').includes('worker:setup')).toBe(requestSetup)
        }
        finally {
          await proc.stop()
        }

        const attempt = await runDeveloperToolsCLI(home, [
          'setup',
          'status',
          '--worker',
          worker.workerId,
          '--hub',
          hub,
          '--json',
        ], env)
        if (requestSetup) {
          const status = result<CLIReview>(attempt)
          expect(status.destinations[0]!.worker_id).toBe(worker.workerId)
          expect(status.destinations[0]!.status).toBeDefined()
        }
        else {
          expect(attempt.exitCode).not.toBe(0)
          const dest = JSON.parse(attempt.stdout).data.destinations[0] as { worker_id: string, error: string }
          expect(dest.worker_id).toBe(worker.workerId)
          expect(dest.error).toMatch(/permission|scope/i)
        }
      }
    }
    finally {
      await worker.dispose()
    }
  })

  test('applies one review to two persistent Workers and compares the remote skill with the bundle', setupFixtureRequired, async ({ leapmuxServer }) => {
    const one = await startDeveloperToolsWorker(leapmuxServer, 'developer-tools-cli-one')
    try {
      const two = await startDeveloperToolsWorker(leapmuxServer, 'developer-tools-cli-two')
      try {
        const cfg = await mintCLITokenForAdmin(leapmuxServer, {
          scopes: [
            'worker:setup',
            'worker:read',
            'file:read',
            'agent:write',
          ],
        })
        const home = suiteDeveloperToolsHome()
        const hub = ['--hub', cfg.hubURL, '--json']
        const env = { LEAPMUX_CONTROL_CONFIG_DIR: cfg.path }
        const selected = [
          '--worker',
          one.workerId,
          '--worker',
          two.workerId,
        ]
        const raw = await runDeveloperToolsCLI(home, [
          'setup',
          '--skills',
          '--target',
          'agents',
          '--yes',
          ...selected,
          ...hub,
        ], env)
        const applied = result<CLIReview>(raw)
        expect(applied.destinations.map(d => d.worker_id)).toEqual([one.workerId, two.workerId])
        const recovered = result<CLIReview>(await runDeveloperToolsCLI(home, [
          'setup',
          'result',
          applied.destinations[1]!.operation_id!,
          ...hub,
        ], env))
        expect(recovered.destinations[0]!.worker_id).toBe(two.workerId)
        const name = 'leapmux-review'
        const copy = (dir: string) => join(dir, '.agents', 'skills', name, 'SKILL.md')
        const bundle = readFileSync(copy(two.home), 'utf8')
        expect(readFileSync(copy(one.home), 'utf8')).toBe(bundle)

        const diffCommand = [
          'skill',
          'diff',
          name,
          '--worker',
          one.workerId,
          '--target',
          'agents',
        ]
        const clean = await runDeveloperToolsCLI(home, [...diffCommand, '--hub', cfg.hubURL], env)
        expect(clean.exitCode, clean.stderr).toBe(0)
        expect(clean.stdout).toContain('No differences on the selected Worker.')

        renameSync(copy(one.home), join(one.home, 'original-skill-file'))
        writeFileSync(copy(one.home), bundle)
        const ownership = await runDeveloperToolsCLI(home, [...diffCommand, '--hub', cfg.hubURL], env)
        expect(ownership.exitCode, ownership.stderr).toBe(0)
        expect(ownership.stdout).toContain(`${copy(one.home)} (modified)`)
        interface SkillDiff {
          results: Array<{
            target: string
            path: string
            state: string
            files?: Array<{ unified_diff: string }>
          }>
        }
        const machineDiffCommand = [
          ...diffCommand,
          ...hub,
        ]
        const ownershipJSON = result<SkillDiff>(await runDeveloperToolsCLI(home, machineDiffCommand, env))
        expect(ownershipJSON.results).toHaveLength(1)
        const row = ownershipJSON.results[0]!
        expect(row).toMatchObject({
          target: 'agents',
          path: copy(one.home),
          state: 'modified',
        })
        expect(row.files ?? []).toHaveLength(0)

        writeFileSync(copy(one.home), '# Edited on the first Worker\n')
        const diff = result<SkillDiff>(await runDeveloperToolsCLI(home, machineDiffCommand, env))
        expect(diff.results[0]!.files?.some(f => f.unified_diff.includes('-# Edited on the first Worker'))).toBe(true)

        result(await runDeveloperToolsCLI(home, [
          'skill',
          'uninstall',
          name,
          '--worker',
          two.workerId,
          '--dry-run',
          ...hub,
        ], env))
        expect(readFileSync(copy(two.home), 'utf8')).toBe(bundle)
        expect(readFileSync(copy(one.home), 'utf8')).toBe('# Edited on the first Worker\n')
        const history = result<{ outgoing: Array<{ destinations: Array<{ admission: string }> }> }>(await runDeveloperToolsCLI(home, [
          'setup',
          'history',
          ...selected,
          ...hub,
        ], env))
        expect(history.outgoing.some(b => b.destinations.length === 2 && b.destinations.every(d => d.admission === 'admitted'))).toBe(true)
      }
      finally {
        await two.dispose()
      }
    }
    finally {
      await one.dispose()
    }
  })
})
