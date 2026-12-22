/**
 * End-to-end coverage of the terminal commands of `leapmux control` that a
 * real shell decides: startup commands, replacement and exit codes.
 *
 * Go tests cover the request, the readiness rule and the exit-code record with
 * a recording shell and fake Workers. This spec runs the CLI against the real
 * Hub, Worker and login shell, and observes the result in the CLI and in the
 * browser.
 *
 * Each `terminal wait` passes a `--timeout` below the 30-second limit of
 * `runCLI`, so a wait that does not end fails with the CLI's own message.
 */

import { spawnSync } from 'node:child_process'
import { mkdir, writeFile } from 'node:fs/promises'
import { basename, join } from 'node:path'
import { expect } from '@playwright/test'
import { TerminalStatus } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI, spawnCLILive } from './helpers/cli'
import { quotePosixShellArgument } from './helpers/shellArguments'
import { waitForTerminalText } from './helpers/terminal'
import { openAppAs, openTerminalLauncher, openWorkspace, reopenEmptyWorkspace, tabById, terminalTabs } from './helpers/ui'
import { waitForTerminalExitViaAPI } from './helpers/workerTabs'

/** The result of `terminal open`. */
interface OpenedTerminal {
  id: string
}

/** The result of `terminal wait`. */
interface TerminalWaitResult {
  id: string
  status: string
  reached: boolean
  exit_code?: number
  line?: string
}

/** The result of `terminal read`. */
interface RenderedScreen {
  lines: string[]
}

/** The result of `terminal get`. */
interface TerminalRecord {
  status: string
  exit_code?: number
}

test.describe('control CLI terminals', () => {
  test('attaches worker shell to a new tab, returns the shell exit code and closes the tab', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const tabs = terminalTabs(page)
    await expect(tabs).toHaveCount(0)
    const shell = spawnCLILive(cli, [
      'worker',
      'shell',
      leapmuxServer.workerId,
      '--workspace',
      authenticatedEmptyWorkspace.workspaceId,
      '--command',
      'echo WORKER_SHELL_READY',
    ])
    try {
      await expect(tabs).toHaveCount(1)
      await expect.poll(shell.stdout).toContain('WORKER_SHELL_READY')
      shell.child.stdin!.write('exit 7\r')
      const exit = await shell.finished
      expect(exit, shell.stderr()).toEqual({ code: 7, signal: null })
      await expect(tabs).toHaveCount(0)
    }
    finally {
      await shell.stop()
    }
  })

  test('lists installed Nushell and Elvish in the CLI and terminal picker', async ({ page, leapmuxServer }) => {
    const installed = [
      { name: 'nu', version: '--version' },
      { name: 'elvish', version: '-version' },
    ].filter(shell => spawnSync(shell.name, [shell.version], { stdio: 'ignore' }).status === 0).map(shell => shell.name)
    test.skip(installed.length === 0, 'Neither Nushell nor Elvish is installed on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const listed = await runCLI(cli, [
      'terminal',
      'shells',
      '--worker',
      leapmuxServer.workerId,
    ]) as { shells: string[], default_shell: string }
    const shellName = (path: string) => basename(path).replace(/\.exe$/i, '')
    const paths = listed.shells.filter(path => installed.includes(shellName(path)))
    expect(paths.map(shellName)).toEqual(expect.arrayContaining(installed))

    const openedWorkspace = await runCLI(cli, ['workspace', 'create', 'CLI shell picker']) as { id: string }
    await openAppAs(page, leapmuxServer.adminToken)
    await openWorkspace(page, openedWorkspace.id)
    await reopenEmptyWorkspace(page, openedWorkspace.id)
    await openTerminalLauncher(page)
    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    await dialog.getByTestId('shell-select-menu-trigger').click()
    for (const path of paths) {
      const label = path === listed.default_shell
        ? `${path} (default)`
        : path
      await expect(page.getByRole('menuitemradio', { name: label, exact: true })).toBeVisible()
    }
  })

  test('runs the initial command of a terminal that the CLI opens', async ({ page, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const workspace = await runCLI(cli, ['workspace', 'create', 'CLI initial terminal command']) as { id: string }
    await openAppAs(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspace.id)
    await reopenEmptyWorkspace(page, workspace.id)
    // The shell prints the product, which the command line does not hold, so
    // only a command that ran shows the line.
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspace.id,
      '--worker',
      leapmuxServer.workerId,
      '--command',
      'LEAPMUX_TEST_INITIAL_VALUE=$((6 * 7)); echo INITIAL_$LEAPMUX_TEST_INITIAL_VALUE',
    ]) as OpenedTerminal
    expect(opened.id).toBeTruthy()
    await expect(tabById(page, opened.id)).toBeVisible()

    const ran = await runCLI(cli, [
      'terminal',
      'wait',
      opened.id,
      '--regex',
      '^INITIAL_42$',
      '--timeout',
      '20s',
    ]) as TerminalWaitResult
    expect(ran).toMatchObject({ id: opened.id, reached: true, line: 'INITIAL_42' })

    // The next command reads state from the initial command in the same shell.
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      'echo AFTER_$LEAPMUX_TEST_INITIAL_VALUE',
    ])
    const after = await runCLI(cli, [
      'terminal',
      'wait',
      opened.id,
      '--regex',
      '^AFTER_42$',
      '--timeout',
      '20s',
    ]) as TerminalWaitResult
    expect(after).toMatchObject({ reached: true, line: 'AFTER_42' })
    const screen = await runCLI(cli, [
      'terminal',
      'read',
      opened.id,
      '--scrollback',
    ]) as RenderedScreen
    expect(screen.lines.filter(line => line === 'INITIAL_42'), 'the shell ran the initial command once').toHaveLength(1)

    // The browser shows the same output.
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'INITIAL_42')
  })

  test('runs startup commands after the environment selected by the login profile', async ({ page, authenticatedWorkspace, leapmuxServer }, testInfo) => {
    test.skip(process.platform === 'win32', 'The POSIX startup fixture requires a Unix Worker.')

    const home = testInfo.outputPath('posix-home')
    await mkdir(home, { recursive: true })
    const shell = join(home, 'sh')
    await Promise.all([
      writeFile(shell, `#!/bin/sh\nexport HOME=${quotePosixShellArgument(home)}\nexec /bin/sh "$@"\n`, { mode: 0o700 }),
      writeFile(join(home, '.profile'), 'leapmux_profile_state=login\nENV=\'$HOME/interactive profile\'\nexport ENV\n'),
      writeFile(join(home, 'interactive profile'), 'leapmux_profile_state="$leapmux_profile_state-env"\n'),
    ])

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      shell,
      '--command',
      'leapmux_retained=$leapmux_profile_state; printf \'POSIX_INITIAL_%s\\n\' "$leapmux_retained"',
    ]) as OpenedTerminal
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^POSIX_INITIAL_login-env$'])).toMatchObject({ reached: true })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      'printf \'POSIX_AFTER_%s\\n\' "$leapmux_retained"',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^POSIX_AFTER_login-env$'])).toMatchObject({ reached: true })
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'POSIX_AFTER_login-env')
  })

  test('keeps startup command state in the original KornShell 93 session', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The KornShell startup handoff requires a Unix Worker.')
    const version = spawnSync('ksh', ['--version'], { encoding: 'utf8' })
    test.skip(!/\b93u/.test(version.stderr ?? ''), 'KornShell 93 is unavailable on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      'ksh',
      '--command',
      'typeset -i leapmux_ksh_value=$((6 * 7)); function leapmux_ksh_show { printf \'KSH_STATE_%s\\n\' "$leapmux_ksh_value"; }; leapmux_ksh_show',
    ]) as OpenedTerminal
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^KSH_STATE_42$'])).toMatchObject({ reached: true })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      '((leapmux_ksh_value++)); leapmux_ksh_show',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^KSH_STATE_43$'])).toMatchObject({ reached: true })
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'KSH_STATE_43')
  })

  test('keeps startup command state in the original mksh session', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The mksh startup handoff requires a Unix Worker.')
    const version = spawnSync('mksh', ['-c', 'printf "%s" "$KSH_VERSION"'], { encoding: 'utf8' })
    test.skip(!version.stdout?.includes('MIRBSD KSH '), 'mksh is unavailable on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      'mksh',
      '--command',
      'typeset -i leapmux_mksh_value=$((6 * 7)); mksh_show() { printf \'MKSH_STATE_%s\\n\' "$leapmux_mksh_value"; }; mksh_show',
    ]) as OpenedTerminal
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^MKSH_STATE_42$'])).toMatchObject({ reached: true })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      '((leapmux_mksh_value++)); mksh_show',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^MKSH_STATE_43$'])).toMatchObject({ reached: true })
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'MKSH_STATE_43')

    expect(await runCLI(cli, [
      'terminal',
      'restart',
      opened.id,
      '--replace',
      '--command',
      'exit 19',
    ])).toMatchObject({ id: opened.id })
    expect(await runCLI(cli, [...wait, '--exit'])).toMatchObject({
      reached: true,
      status: 'exited',
      exit_code: 19,
    })
  })

  test('runs startup commands in the original Elvish shell', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The Elvish startup handoff requires a Unix Worker.')
    test.skip(spawnSync('elvish', ['-version'], { stdio: 'ignore' }).status !== 0, 'Elvish is unavailable on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      'elvish',
      '--command',
      'var leapmux-startup-test = (* 6 7); echo ELVISH_INITIAL_$leapmux-startup-test',
    ]) as OpenedTerminal
    await expect(tabById(page, opened.id)).toBeVisible()
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^ELVISH_INITIAL_42$'])).toMatchObject({
      reached: true,
      line: 'ELVISH_INITIAL_42',
    })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      'echo ELVISH_AFTER_$leapmux-startup-test',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^ELVISH_AFTER_42$'])).toMatchObject({
      reached: true,
      line: 'ELVISH_AFTER_42',
    })
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'ELVISH_AFTER_42')

    expect(await runCLI(cli, [
      'terminal',
      'restart',
      opened.id,
      '--replace',
      '--command',
      'exit 23',
    ])).toMatchObject({ id: opened.id })
    expect(await runCLI(cli, [...wait, '--exit'])).toMatchObject({
      reached: true,
      status: 'exited',
      exit_code: 23,
    })
  })

  test('keeps startup command state in the original Yash shell', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The Yash startup handoff requires a Unix Worker.')
    test.skip(spawnSync('yash', ['--version'], { stdio: 'ignore' }).status !== 0, 'Yash is unavailable on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      'yash',
      '--command',
      'leapmux_startup_value=$((6 * 7)); leapmux_startup_function() { printf "YASH_STATE_%s\\n" "$leapmux_startup_value"; }; leapmux_startup_function',
    ]) as OpenedTerminal
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^YASH_STATE_42$'])).toMatchObject({ reached: true, line: 'YASH_STATE_42' })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      'leapmux_startup_value=$((leapmux_startup_value + 1)); leapmux_startup_function',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^YASH_STATE_43$'])).toMatchObject({ reached: true, line: 'YASH_STATE_43' })
    await expect(tabById(page, opened.id)).toBeVisible()
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'YASH_STATE_43')
  })

  test('keeps startup command state in the original Xonsh shell', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The Xonsh startup handoff requires a Unix Worker.')
    test.skip(spawnSync('xonsh', ['--version'], { stdio: 'ignore' }).status !== 0, 'Xonsh is unavailable on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      'xonsh',
      '--command',
      'leapmux_value = 6 * 7\ndef leapmux_startup_function():\n    return leapmux_value\nprint("XONSH_STATE_" + str(leapmux_startup_function()))',
    ]) as OpenedTerminal
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^XONSH_STATE_42$'])).toMatchObject({ reached: true, line: 'XONSH_STATE_42' })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      'leapmux_value += 1; print("XONSH_STATE_" + str(leapmux_startup_function()))',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^XONSH_STATE_43$'])).toMatchObject({ reached: true, line: 'XONSH_STATE_43' })
    await expect(tabById(page, opened.id)).toBeVisible()
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'XONSH_STATE_43')
  })

  test('keeps startup command state in the original C shell', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The C shell startup handoff requires a Unix Worker.')
    test.skip(spawnSync('csh', ['-f', '-c', 'exit 0'], { stdio: 'ignore' }).status !== 0, 'C shell is unavailable on the test host.')

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--shell',
      'csh',
      '--command',
      '@ leapmux_startup_value = 6 * 7\nalias leapmux_startup_echo \'echo CSH_STATE_$leapmux_startup_value\'\nleapmux_startup_echo',
    ]) as OpenedTerminal
    const wait = [
      'terminal',
      'wait',
      opened.id,
      '--timeout',
      '20s',
    ]
    expect(await runCLI(cli, [...wait, '--regex', '^CSH_STATE_42$'])).toMatchObject({ reached: true, line: 'CSH_STATE_42' })
    await runCLI(cli, [
      'terminal',
      'run',
      opened.id,
      '@ leapmux_startup_value++; leapmux_startup_echo',
    ])
    expect(await runCLI(cli, [...wait, '--regex', '^CSH_STATE_43$'])).toMatchObject({ reached: true, line: 'CSH_STATE_43' })
    await expect(tabById(page, opened.id)).toBeVisible()
    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'CSH_STATE_43')

    expect(await runCLI(cli, [
      'terminal',
      'restart',
      opened.id,
      '--replace',
      '--command',
      'exec /bin/sh -c \'exit 23\'',
    ])).toMatchObject({ id: opened.id })
    expect(await runCLI(cli, [...wait, '--exit'])).toMatchObject({
      reached: true,
      status: 'exited',
      exit_code: 23,
    })
  })

  test('replaces the running shell in the same terminal tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--command',
      'export LEAPMUX_TEST_OLD_VALUE=$((6 * 7)); echo BEFORE_$LEAPMUX_TEST_OLD_VALUE',
    ]) as OpenedTerminal
    const waitForLine = async (regex: string) => {
      return await runCLI(cli, [
        'terminal',
        'wait',
        opened.id,
        '--regex',
        regex,
        '--timeout',
        '20s',
      ]) as TerminalWaitResult
    }
    expect(await waitForLine('^BEFORE_42$')).toMatchObject({ reached: true })
    await expect(runCLI(cli, ['terminal', 'restart', opened.id])).rejects.toThrow('terminal still running')

    expect(await runCLI(cli, [
      'terminal',
      'restart',
      opened.id,
      '--replace',
      '--command',
      'test -z "$LEAPMUX_TEST_OLD_VALUE" && LEAPMUX_TEST_NEW_VALUE=$((7 * 8)) && echo AFTER_$LEAPMUX_TEST_NEW_VALUE',
    ])).toMatchObject({ id: opened.id })
    expect(await waitForLine('^AFTER_56$')).toMatchObject({ reached: true })
    const screen = await runCLI(cli, [
      'terminal',
      'read',
      opened.id,
      '--scrollback',
    ]) as RenderedScreen
    expect(screen.lines.filter(line => line === 'BEFORE_42')).toHaveLength(1)
    expect(screen.lines.filter(line => line === 'AFTER_56')).toHaveLength(1)

    await tabById(page, opened.id).click()
    await waitForTerminalText(page, 'AFTER_56')
  })

  // The echo of the command line and the marker of the first run are both on the
  // screen when the second run starts, and neither may end its wait.
  test('waits for the marker of each run', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
    ]) as OpenedTerminal
    // The browser answers the queries of the shell, and shows the same output.
    await tabById(page, opened.id).click()

    for (const runs of [1, 2]) {
      expect(await runCLI(cli, [
        'terminal',
        'run',
        opened.id,
        'sleep 1; echo RUN_ENDED',
        '--wait',
        '--text',
        'RUN_ENDED',
        '--timeout',
        '20s',
      ])).toMatchObject({ id: opened.id, reached: true, line: 'RUN_ENDED' })
      const screen = await runCLI(cli, [
        'terminal',
        'read',
        opened.id,
        '--scrollback',
      ]) as RenderedScreen
      expect(screen.lines.filter(line => line === 'RUN_ENDED'), 'the wait ends after the command printed its marker').toHaveLength(runs)
    }
  })

  test('prints the exit code of a shell that ended before the wait', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--command',
      'exit 7',
    ]) as OpenedTerminal
    expect(opened.id).toBeTruthy()

    // The shell ends before the wait begins.
    await waitForTerminalExitViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, opened.id)
    await expect(tabById(page, opened.id), 'the tab knows that its shell exited').toHaveAttribute('data-terminal-status', String(TerminalStatus.EXITED))

    const waited = await runCLI(cli, [
      'terminal',
      'wait',
      opened.id,
      '--exit',
      '--timeout',
      '20s',
    ]) as TerminalWaitResult
    expect(waited).toEqual({
      id: opened.id,
      status: 'exited',
      reached: true,
      exit_code: 7,
    })

    const record = await runCLI(cli, ['terminal', 'get', opened.id]) as TerminalRecord
    expect(record).toMatchObject({ status: 'exited', exit_code: 7 })
  })
})
