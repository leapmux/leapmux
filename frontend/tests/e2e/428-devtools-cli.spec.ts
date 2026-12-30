import { existsSync, lstatSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { elevatedAdminSessionViaAPI } from './helpers/api'
import { approveOAuthDeviceCode, mintCLITokenForAdmin, spawnCLILive } from './helpers/cli'
import { fixturePath, runDevtoolsCLI, startDevtoolsWorker, suiteDevtoolsHome } from './helpers/devtools'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { fetchHub } from './helpers/hubTransport'
import { createTestDirectory } from './helpers/runDirectory'

interface DevtoolsStatusJSON {
  destination_id?: string
  worker_id?: string
  home?: string
  backup_directory?: string
  terminal?: {
    state?: string
    cli_bin_dir?: string
    cli_commands?: Array<{ command: string, state: string }>
    shells?: Array<{ profile_path: string }>
    notes?: Array<{ id: string, kind: string }>
  }
  agents?: {
    state?: string
    skill_targets?: string[]
    skill_health?: { current?: number }
    total_skills?: number
    notes?: Array<{ id: string, kind: string }>
  }
}

interface SetupCLIEnvelope {
  destinations: Array<{
    worker_id?: string
    worker_name?: string
    offline?: boolean
    error?: string
    status?: { status?: DevtoolsStatusJSON }
    result?: {
      terminal_configured?: boolean
      status?: DevtoolsStatusJSON
      changes?: Array<{ summary?: string, paths?: string[], backup_path?: string }>
    }
  }>
  dry_run?: boolean
}

function result<T>(out: { stdout: string, stderr: string, exitCode: number }): T {
  expect(out.exitCode, out.stderr || out.stdout).toBe(0)
  return JSON.parse(out.stdout).data as T
}

test.describe('developer tools CLI', () => {
  test('previews, installs, inspects, turns off, and forces local setup', setupFixtureRequired, async () => {
    const home = join(createTestDirectory('devtools-local-'), 'home')

    const beforePreview = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, ['setup', 'status', '--json']))
    const before = beforePreview.destinations[0]!.status!.status!
    const terminal = before.terminal!
    expect(terminal.state).toBe('SETUP_CAPABILITY_STATE_OFF')
    expect(before.agents?.state).toBe('SETUP_CAPABILITY_STATE_OFF')
    const windows = process.platform === 'win32'
    const defaultProfile = fixturePath(windows
      ? join(home, 'Documents', 'PowerShell', 'profile.ps1')
      : join(home, '.zshrc'))
    const profilePaths = terminal.shells!.map(shell => fixturePath(shell.profile_path))
    expect(profilePaths).toContain(defaultProfile)
    mkdirSync(dirname(defaultProfile), { recursive: true })
    writeFileSync(defaultProfile, '# Existing user startup configuration\n')
    const readProfiles = () => profilePaths.map(path => lstatSync(path, { throwIfNoEntry: false })
      ? readFileSync(path)
      : undefined)
    const profiles = readProfiles()
    const commandPaths = ['leapmux', 'lmx'].map(command => fixturePath(join(terminal.cli_bin_dir!, windows
      ? `${command}.exe`
      : command)))
    const statePath = fixturePath(join(dirname(before.backup_directory!), 'state.json'))
    const skillPath = fixturePath(join(home, '.agents', 'skills', 'leapmux', 'SKILL.md'))

    const dry = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, ['setup', '--dry-run', '--json']))
    expect(dry.dry_run).toBe(true)
    expect(dry.destinations).toHaveLength(1)
    expect(dry.destinations[0]!.result?.terminal_configured).toBeFalsy()
    for (const path of [...commandPaths, statePath, skillPath])
      expect(lstatSync(path, { throwIfNoEntry: false }), path).toBeUndefined()
    expect(readProfiles()).toEqual(profiles)
    const afterPreview = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, ['setup', 'status', '--json']))
    expect(afterPreview.destinations[0]!.status?.status?.terminal?.state).toBe('SETUP_CAPABILITY_STATE_OFF')
    expect(afterPreview.destinations[0]!.status?.status?.agents?.state).toBe('SETUP_CAPABILITY_STATE_OFF')

    // Turn on both capabilities.
    const applied = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, ['setup', '--yes', '--json']))
    expect(applied.destinations[0]!.result?.status?.terminal?.state).toBe('SETUP_CAPABILITY_STATE_ON')
    expect(applied.destinations[0]!.result?.status?.agents?.state).toBe('SETUP_CAPABILITY_STATE_ON')
    expect(existsSync(skillPath)).toBe(true)

    // Inspect status.
    const status = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, ['setup', 'status', '--json']))
    expect(status.destinations).toHaveLength(1)
    expect(status.destinations[0]!.status?.status?.terminal?.state).toBe('SETUP_CAPABILITY_STATE_ON')
    expect(status.destinations[0]!.status?.status?.agents?.state).toBe('SETUP_CAPABILITY_STATE_ON')

    const inspected = status.destinations[0]!.status!.status!
    expect(inspected.terminal?.cli_commands?.map(c => c.command)).toEqual(['leapmux', 'lmx'])
    expect(inspected.terminal?.cli_commands?.every(c => c.state === 'SETUP_CLI_COMMAND_STATE_CURRENT')).toBe(true)
    const fixtureHome = fixturePath(realpathSync.native(home))
    const skillRoots = ['.agents', '.claude'].map(target => fixturePath(join(fixtureHome, target, 'skills')))
    expect(inspected.agents?.skill_targets?.map(fixturePath).sort()).toEqual(skillRoots)
    const totalSkills = inspected.agents!.total_skills!
    expect(totalSkills).toBeGreaterThan(0)
    expect(inspected.agents?.skill_health?.current).toBe(totalSkills * skillRoots.length)
    for (const root of skillRoots)
      expect(existsSync(fixturePath(join(root, 'leapmux', 'SKILL.md')))).toBe(true)
    expect(applied.destinations[0]!.result?.terminal_configured).toBe(true)
    writeFileSync(skillPath, 'local change')
    const repair = await runDevtoolsCLI(home, ['setup', 'agents', '--force', '--yes'])
    expect(repair.exitCode, repair.stderr).toBe(0)
    expect(repair.stdout).toContain('1 backup')
    expect(repair.stdout).not.toContain('Open a new terminal')

    // Turn off terminal only; agents remain on.
    const termOff = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, [
      'setup',
      'terminal',
      '--off',
      '--yes',
      '--json',
    ]))
    expect(termOff.destinations[0]!.result?.status?.terminal?.state).toBe('SETUP_CAPABILITY_STATE_OFF')
    expect(termOff.destinations[0]!.result?.status?.agents?.state).toBe('SETUP_CAPABILITY_STATE_ON')

    for (const path of commandPaths)
      expect(lstatSync(path, { throwIfNoEntry: false }), path).toBeUndefined()

    // Edit a bundled skill, verify --force restores it cleanly.
    const reviewSkill = fixturePath(join(home, '.agents', 'skills', 'leapmux-review', 'SKILL.md'))
    const bundled = readFileSync(reviewSkill, 'utf8')
    writeFileSync(reviewSkill, '# Locally modified\n', 'utf8')
    const forced = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, [
      'setup',
      'agents',
      '--force',
      '--yes',
      '--json',
    ]))
    expect(forced.destinations[0]!.result?.status?.agents?.state).toBe('SETUP_CAPABILITY_STATE_ON')
    expect(readFileSync(reviewSkill, 'utf8')).toBe(bundled)
    const saved = forced.destinations[0]!.result?.changes?.find(c => c.paths?.includes(reviewSkill))?.backup_path
    expect(saved).toBeTruthy()
    expect(readFileSync(fixturePath(join(saved!, 'SKILL.md')), 'utf8')).toBe('# Locally modified\n')
  })

  test('generates pure shell completion scripts for all six shells', setupFixtureRequired, async () => {
    const home = suiteDevtoolsHome()
    for (const shell of [
      'bash',
      'zsh',
      'fish',
      'powershell',
      'elvish',
      'nushell',
    ] as const) {
      const out = await runDevtoolsCLI(home, ['completion', shell])
      expect(out.exitCode, out.stderr).toBe(0)
      expect(out.stdout.length).toBeGreaterThan(20)
    }
  })

  test('requires explicit worker:setup scope in OAuth device-code login for remote setup', setupFixtureRequired, async ({ leapmuxServer }) => {
    const worker = await startDevtoolsWorker(leapmuxServer, 'devtools-scope-worker')
    try {
      const hub = leapmuxServer.hubUrl
      const home = suiteDevtoolsHome()
      const cookie = await elevatedAdminSessionViaAPI(hub)

      for (const requestSetup of [false, true]) {
        const configDir = createTestDirectory(`setup-oauth-${requestSetup ? 'with' : 'without'}-`)
        const env = { LEAPMUX_CONTROL_CONFIG_DIR: configDir }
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
          const state = requestSetup ? 'granted' : 'not-granted'
          const permission = html.match(/<li class="(granted|not-granted)">[^\n]*?<span class="scope-token">worker:setup<\/span>[^\n]*?<\/li>/)?.[0]
          expect(permission).toBeDefined()
          expect(permission).toContain(`<li class="${state}">`)
          await approveOAuthDeviceCode(hub, cookie, userCode)
          const finished = await proc.finished
          expect(finished.code, proc.stderr()).toBe(0)
          const grant = JSON.parse(proc.stdout()).data as { scope: string }
          expect(grant.scope.split(' ').includes('worker:setup')).toBe(requestSetup)
        }
        finally {
          await proc.stop()
        }

        const attempt = await runDevtoolsCLI(home, [
          'setup',
          'status',
          '--worker',
          worker.workerId,
          '--hub',
          hub,
          '--json',
        ], env)
        if (requestSetup) {
          const status = result<SetupCLIEnvelope>(attempt)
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

  test('configures remote Workers via --worker and --all-workers and runs skill diff/install/uninstall', setupFixtureRequired, async ({ leapmuxServer }) => {
    const one = await startDevtoolsWorker(leapmuxServer, 'devtools-cli-one')
    try {
      const two = await startDevtoolsWorker(leapmuxServer, 'devtools-cli-two')
      try {
        const cfg = await mintCLITokenForAdmin(leapmuxServer, {
          scopes: [
            'worker:setup',
            'worker:read',
            'file:read',
            'agent:write',
          ],
        })
        const home = suiteDevtoolsHome()
        const hub = ['--hub', cfg.hubURL, '--json']
        const env = { LEAPMUX_CONTROL_CONFIG_DIR: cfg.path }

        // Single --worker target.
        const single = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, [
          'setup',
          'agents',
          '--worker',
          one.workerId,
          '--yes',
          ...hub,
        ], env))
        expect(single.destinations).toHaveLength(1)
        expect(single.destinations[0]!.worker_id).toBe(one.workerId)
        expect(single.destinations[0]!.result?.status?.agents?.state).toBe('SETUP_CAPABILITY_STATE_ON')

        // --all-workers configures both owned Workers.
        const all = result<SetupCLIEnvelope>(await runDevtoolsCLI(home, [
          'setup',
          'agents',
          '--all-workers',
          '--yes',
          ...hub,
        ], env))
        const workerIds = all.destinations.map(d => d.worker_id)
        expect(workerIds).toContain(one.workerId)
        expect(workerIds).toContain(two.workerId)

        const name = 'leapmux-review'
        const copy = (dir: string) => fixturePath(join(dir, '.agents', 'skills', name, 'SKILL.md'))
        const bundle = readFileSync(copy(two.home), 'utf8')
        expect(readFileSync(copy(one.home), 'utf8')).toBe(bundle)

        // skill diff clean, then edited.
        const diffCommand = [
          'skill',
          'diff',
          name,
          '--worker',
          one.workerId,
          '--target',
          'agents',
        ]
        const clean = await runDevtoolsCLI(home, [...diffCommand, '--hub', cfg.hubURL], env)
        expect(clean.exitCode, clean.stderr).toBe(0)
        expect(clean.stdout).toContain('No differences on the selected Worker.')

        writeFileSync(copy(one.home), '# Edited on the first Worker\n', 'utf8')
        const diff = result<{ results: Array<{ files?: Array<{ unified_diff: string }> }> }>(
          await runDevtoolsCLI(home, [
            ...diffCommand,
            ...hub,
          ], env),
        )
        expect(diff.results[0]!.files?.some(f => f.unified_diff.includes('-# Edited on the first Worker'))).toBe(true)

        // skill install --force restores the skill on Worker 1, and skill uninstall --dry-run keeps Worker 2 untouched.
        result(await runDevtoolsCLI(home, [
          'skill',
          'install',
          name,
          '--worker',
          one.workerId,
          '--target',
          'agents',
          '--force',
          ...hub,
        ], env))
        expect(readFileSync(copy(one.home), 'utf8')).toBe(bundle)

        result(await runDevtoolsCLI(home, [
          'skill',
          'uninstall',
          name,
          '--worker',
          two.workerId,
          '--dry-run',
          ...hub,
        ], env))
        expect(readFileSync(copy(two.home), 'utf8')).toBe(bundle)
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
