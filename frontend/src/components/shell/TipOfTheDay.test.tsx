import { render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it } from 'vitest'
import { SITE_TIPS } from '~/generated/tips/tips'
import { resetContext, setContext } from '~/lib/shortcuts/context'
import { CORE_KEYBINDINGS, WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { activateBindings, mergeKeybindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { resolveTipSegments, shuffleTips, TipOfTheDay } from './TipOfTheDay'

afterEach(() => {
  unbindAll()
  resetContext()
})

describe('TipOfTheDay', () => {
  it('shows the Scratch tip with a link to the folder instructions', () => {
    const url = 'https://leapmux.dev/docs/agents/start-an-agent/#work-without-a-project'
    const tip = SITE_TIPS.find(candidate => candidate.url === url)
    expect(tip).toBeDefined()
    render(() => <TipOfTheDay tip={tip} />)
    expect(screen.getByTestId('launcher-tip')).toHaveTextContent('Choose Use Scratch Folder in the folder list to give an agent a new folder for a quick experiment.')
    expect(screen.getByTestId('launcher-tip-link')).toHaveAttribute('href', url)
  })

  it('shuffles tips without mutating the input and preserves order when random returns 0', () => {
    const tips = [
      { text: 'First tip.', url: 'https://leapmux.dev/docs/a/#one', section: 'One' },
      { text: 'Second tip.', url: 'https://leapmux.dev/docs/b/#two', section: 'Two' },
      { text: 'Third tip.', url: 'https://leapmux.dev/docs/c/#three', section: 'Three' },
    ]
    expect(shuffleTips([])).toEqual([])
    expect(shuffleTips(tips, () => 0)).toEqual(tips)
    expect(shuffleTips(tips, () => 0.999)).toEqual([tips[2], tips[0], tips[1]])
    expect(tips.map(t => t.section)).toEqual(['One', 'Two', 'Three'])
  })

  it('splits inline code spans and resolves command and key placeholders per platform', () => {
    const lookup = (id: string) => ({
      'terminal.toggleQuake': 'Control+grave',
      'app.splitTileVertical': '$mod+Shift+Backslash',
    })[id]

    expect(resolveTipSegments('Run `leapmux agent` or `` `raw` ``.', {
      platform: 'mac',
      isDesktop: true,
      getCommandBinding: lookup,
    })).toEqual([
      { code: false, value: 'Run ' },
      { code: true, value: 'leapmux agent' },
      { code: false, value: ' or ' },
      { code: true, value: '`raw`' },
      { code: false, value: '.' },
    ])

    expect(resolveTipSegments('Toggle Quake with [[cmd:terminal.toggleQuake]], split with [[cmd:app.splitTileVertical]], send with [[key:$mod+Enter]].', {
      platform: 'mac',
      isDesktop: true,
      getCommandBinding: lookup,
    })).toEqual([
      { code: false, value: 'Toggle Quake with ' },
      { code: true, value: '⌃`' },
      { code: false, value: ', split with ' },
      { code: true, value: '⇧⌘\\' },
      { code: false, value: ', send with ' },
      { code: true, value: '⌘⏎' },
      { code: false, value: '.' },
    ])

    expect(resolveTipSegments('Toggle Quake with [[cmd:terminal.toggleQuake]], split with [[cmd:app.splitTileVertical]], send with [[key:$mod+Enter]].', {
      platform: 'linux',
      isDesktop: true,
      getCommandBinding: lookup,
    })).toEqual([
      { code: false, value: 'Toggle Quake with ' },
      { code: true, value: 'Ctrl+`' },
      { code: false, value: ', split with ' },
      { code: true, value: 'Ctrl+Shift+\\' },
      { code: false, value: ', send with ' },
      { code: true, value: 'Ctrl+⏎' },
      { code: false, value: '.' },
    ])
  })

  it('returns undefined when any listed command has no assigned keybinding', () => {
    expect(resolveTipSegments('Toggle Quake with [[cmd:terminal.toggleQuake]].', {
      platform: 'mac',
      isDesktop: true,
      getCommandBinding: () => undefined,
    })).toBeUndefined()

    expect(resolveTipSegments('Use [[cmd:app.newAgent]] or [[cmd:app.newTerminal]].', {
      platform: 'mac',
      isDesktop: true,
      getCommandBinding: id => (id === 'app.newAgent'
        ? '$mod+n'
        : undefined),
    })).toBeUndefined()
  })

  it('sources shortcuts from live keybindings and updates when the user rebinds a command', () => {
    setContext('platform', 'mac')
    setContext('isDesktop', true)
    activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')

    render(() => (
      <TipOfTheDay
        tip={{
          text: 'Slide open a persistent Quake shell with [[cmd:terminal.toggleQuake]].',
          url: 'https://leapmux.dev/docs/workspace/terminals/#quake-mode-terminal',
          section: 'Quake-mode terminal',
        }}
      />
    ))

    const note = screen.getByTestId('launcher-tip')
    expect(note).toHaveTextContent('Slide open a persistent Quake shell with ⌃`.')
    expect(note.querySelector('code')?.textContent).toBe('⌃`')

    const link = screen.getByTestId('launcher-tip-link')
    expect(link).toHaveAttribute('href', 'https://leapmux.dev/docs/workspace/terminals/#quake-mode-terminal')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(link).toHaveTextContent('Quake-mode terminal')

    // Rebind terminal.toggleQuake to $mod+j and confirm live reactive update.
    activateBindings(
      mergeKeybindings(
        WORKSPACE_KEYBINDINGS,
        [
          { key: '$mod+j', command: 'terminal.toggleQuake' },
        ],
      ),
      'workspace',
    )
    expect(note.querySelector('code')?.textContent).toBe('⌘J')
  })

  it('skips a tip whose command is unbound and shows another eligible tip instead', () => {
    setContext('platform', 'linux')
    setContext('isDesktop', false)
    activateBindings(
      mergeKeybindings(
        WORKSPACE_KEYBINDINGS,
        [
          { key: '', command: 'terminal.toggleQuake' },
        ],
      ),
      'workspace',
    )

    const quakeTip = {
      text: 'Slide open a persistent Quake shell with [[cmd:terminal.toggleQuake]].',
      url: 'https://leapmux.dev/docs/workspace/terminals/#quake-mode-terminal',
      section: 'Quake-mode terminal',
    }
    const splitTip = {
      text: 'Press [[cmd:app.splitTileVertical]] to split vertically.',
      url: 'https://leapmux.dev/docs/workspace/tabs/#tiling-splits-and-grids',
      section: 'Tiling: splits and grids',
    }
    const plainTip = {
      text: 'Double-click empty space on any tab bar to open a new tab.',
      url: 'https://leapmux.dev/docs/workspace/tabs/#tabs',
      section: 'Tabs',
    }

    render(() => <TipOfTheDay tips={[quakeTip, splitTip, plainTip]} random={() => 0} />)

    // quakeTip is unbound, so TipOfTheDay skips it and shows splitTip.
    const note = screen.getByTestId('launcher-tip')
    expect(note).toHaveTextContent('Press Ctrl+Shift+\\ to split vertically.')
    expect(screen.getByTestId('launcher-tip-link')).toHaveTextContent('Tiling: splits and grids')

    // Unbinding splitTip too causes TipOfTheDay to fall through to plainTip.
    activateBindings(
      mergeKeybindings(WORKSPACE_KEYBINDINGS, [
        { key: '', command: 'terminal.toggleQuake' },
        { key: '', command: 'app.splitTileVertical' },
      ]),
      'workspace',
    )
    expect(screen.getByTestId('launcher-tip')).toHaveTextContent('Double-click empty space on any tab bar to open a new tab.')
    expect(screen.getByTestId('launcher-tip-link')).toHaveTextContent('Tabs')
  })

  it('skips macOS-only and Desktop-only shortcut tips when the environment cannot satisfy their when-clause', () => {
    setContext('platform', 'linux')
    setContext('isDesktop', false)
    activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')

    const macOnlyTip = {
      text: 'In macOS terminals, [[cmd:terminal.lineStart]] jumps to line start.',
      url: 'https://leapmux.dev/docs/preferences/keyboard-shortcuts/#terminal',
      section: 'Terminal',
    }
    const desktopOnlyTip = {
      text: 'Press [[cmd:app.openInExternalApp]] to open in your editor.',
      url: 'https://leapmux.dev/docs/preferences/settings/#files--applications',
      section: 'Files & Applications',
    }
    const universalTip = {
      text: 'Press [[cmd:app.openPreferences]] to open Preferences.',
      url: 'https://leapmux.dev/docs/preferences/settings/#navigating-and-scope-tiers',
      section: 'Navigating and scope tiers',
    }

    render(() => <TipOfTheDay tips={[macOnlyTip, desktopOnlyTip, universalTip]} random={() => 0} />)

    expect(screen.getByTestId('launcher-tip')).toHaveTextContent('Press Ctrl+, to open Preferences.')
  })

  it('keeps every generated SITE_TIPS command placeholder bound in defaults with no hardcoded modifier glyphs', () => {
    const knownCommands = new Set([
      ...CORE_KEYBINDINGS.map(b => b.command),
      ...WORKSPACE_KEYBINDINGS.map(b => b.command),
    ])

    setContext('platform', 'mac')
    setContext('isDesktop', true)
    activateBindings(CORE_KEYBINDINGS, 'core')
    activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')

    for (const tip of SITE_TIPS) {
      expect(tip.text, `hardcoded modifier glyph in ${tip.url}`).not.toMatch(/[⌘⇧⌥⌃]|Ctrl\+/)
      for (const match of tip.text.matchAll(/\[\[cmd:([^\]]+)\]\]/g)) {
        const commandId = match[1] ?? ''
        expect(knownCommands.has(commandId), `unknown command "${commandId}" in ${tip.url}`).toBe(true)
      }
      const segments = resolveTipSegments(tip.text, { platform: 'mac', isDesktop: true })
      expect(segments, `unresolved tip ${tip.url}`).toBeDefined()
      const rendered = (segments ?? []).map(s => s.value).join('')
      expect(rendered, `unexpanded placeholder in ${tip.url}`).not.toContain('[[')
      expect(rendered, `unexpanded placeholder in ${tip.url}`).not.toContain(']]')
    }
  })
})
