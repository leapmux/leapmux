import { globSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { CLIP_KEYS } from './siteClipSelection'
import {
  ALL_SCREENSHOT_NAMES,
  CLIP_MEDIA_NAMES,
  formatMediaTargetList,
  normalizeMediaTarget,
  parseMediaSelection,
} from './siteMediaSelection'

describe('normalizeMediaTarget', () => {
  it('normalizes paths, extensions, 2x suffixes, theme suffixes, and poster suffixes', () => {
    expect(normalizeMediaTarget('hero-workspace')).toBe('hero-workspace')
    expect(normalizeMediaTarget('site/static/images/docs/hero-workspace-dark.png')).toBe('hero-workspace')
    expect(normalizeMediaTarget('transcript-navigation-light-2x.mp4')).toBe('transcript-navigation')
    expect(normalizeMediaTarget('site/static/images/docs/agent-team-poster-light.png')).toBe('agent-team')
    expect(normalizeMediaTarget('NAVIGATION')).toBe('navigation')
  })
})

describe('parseMediaSelection', () => {
  it.each([
    'launcher-model-picker',
    'launcher-git-options',
    'checkout-pins',
    'agent-directories',
  ])('selects only the %s screenshot in the dialogs group', (name) => {
    const plan = parseMediaSelection([name])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      throw new Error('A screenshot target must select a run.')
    expect([...plan.screenshots]).toEqual([name])
    expect([...plan.groups]).toEqual(['dialogs'])
    expect(plan.clips).toEqual([])
  })

  it('selects every screenshot and clip when invoked without arguments', () => {
    const plan = parseMediaSelection([])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect(plan.isFiltered).toBe(false)
    expect(plan.screenshots.size).toBe(ALL_SCREENSHOT_NAMES.length)
    expect(plan.clips).toEqual([...CLIP_KEYS])
    expect(plan.needsMainWorkspace).toBe(true)
    expect(plan.needsVideoBrowser).toBe(true)
  })

  it('captures Preferences without a terminal or an agent transcript', () => {
    const plan = parseMediaSelection(['preferences-agent-skills', 'preferences-admin', 'preferences-dialog'])
    expect(plan.mode).toBe('run')
    if (plan.mode === 'run')
      expect(plan.needsMainWorkspace).toBe(false)
  })

  it('captures the Quick Start without the main workspace, because its first form needs an account with no workspace', () => {
    const plan = parseMediaSelection(['quick-start-launcher', 'site/static/images/docs/quick-start-split-dark.png'])
    expect(plan).toMatchObject({
      mode: 'run',
      clips: [],
      needsMainWorkspace: false,
      needsSshFixture: false,
      needsVideoBrowser: false,
    })
    if (plan.mode !== 'run')
      throw new Error('A screenshot target must select a run.')
    expect([...plan.screenshots].toSorted()).toEqual(['quick-start-launcher', 'quick-start-split'])
    expect([...plan.groups]).toEqual(['quick-start'])
  })

  it('supports --list and --help flags', () => {
    expect(parseMediaSelection(['--list'])).toEqual({ mode: 'list' })
    expect(parseMediaSelection(['-l'])).toEqual({ mode: 'list' })
    expect(parseMediaSelection(['--help'])).toEqual({ mode: 'help' })
    expect(parseMediaSelection(['-h'])).toEqual({ mode: 'help' })
    expect(formatMediaTargetList()).toContain('transcript-navigation')
    expect(formatMediaTargetList()).toContain('transcript-scroll-rail-lens')
  })

  it('selects self-contained screenshots without requiring main workspace or videoBrowser', () => {
    const plan = parseMediaSelection([
      'transcript-scroll-rail-lens',
      'site/static/images/docs/login-page-dark.png',
      'ssh-host-dialog',
    ])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect(plan.isFiltered).toBe(true)
    expect([...plan.screenshots].toSorted()).toEqual([
      'login-page',
      'ssh-host-dialog',
      'transcript-scroll-rail-lens',
    ])
    expect([...plan.groups].toSorted()).toEqual([
      'login',
      'ssh-hosts',
      'transcript-nav-views',
    ])
    expect(plan.clips).toEqual([])
    expect(plan.needsMainWorkspace).toBe(false)
    expect(plan.needsSshFixture).toBe(true)
    expect(plan.needsVideoBrowser).toBe(false)
  })

  it('selects worker-appearance-dialog in the ssh-hosts group without main workspace or video browser', () => {
    const plan = parseMediaSelection(['worker-appearance-dialog'])
    expect(plan).toMatchObject({
      mode: 'run',
      clips: [],
      needsMainWorkspace: false,
      needsSshFixture: true,
      needsVideoBrowser: false,
    })
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots]).toEqual(['worker-appearance-dialog'])
    expect([...plan.groups]).toEqual(['ssh-hosts'])
  })

  it('captures the Browser tab screenshots in a workspace of their own, with no SSH fixture and no video browser', () => {
    const plan = parseMediaSelection(['browser-tab-agent-control', 'site/static/images/docs/browser-pick-popover-dark.png'])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots].toSorted()).toEqual(['browser-pick-popover', 'browser-tab-agent-control'])
    expect([...plan.groups]).toEqual(['browser-tab'])
    expect(plan.needsMainWorkspace).toBe(false)
    expect(plan.needsSshFixture).toBe(false)
    expect(plan.needsVideoBrowser).toBe(false)
  })

  it('captures role, launch-defaults, and branch-review screenshots without the main workspace, SSH fixture, or video browser', () => {
    const plan = parseMediaSelection([
      'role-approval-dialog',
      'site/static/images/docs/launch-defaults-approval-dialog-dark.png',
      'branch-review-comments',
    ])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots].toSorted()).toEqual([
      'branch-review-comments',
      'launch-defaults-approval-dialog',
      'role-approval-dialog',
    ])
    expect([...plan.groups].toSorted()).toEqual(['branch-review', 'memory-proposals'])
    expect(plan.clips).toEqual([])
    expect(plan.needsMainWorkspace).toBe(false)
    expect(plan.needsSshFixture).toBe(false)
    expect(plan.needsVideoBrowser).toBe(false)
  })

  it('captures attention screenshots without the main workspace or SSH', () => {
    const plan = parseMediaSelection(['attention-list', 'attention-snooze', 'attention-sound'])
    if (plan.mode !== 'run')
      throw new Error('Screenshot targets must select a run.')
    expect([...plan.groups]).toEqual(['attention'])
    expect(plan.needsMainWorkspace).toBe(false)
    expect(plan.needsSshFixture).toBe(false)
    expect(plan.needsVideoBrowser).toBe(false)
  })

  it('selects Usage View screenshots in the usage group using the main workspace', () => {
    const plan = parseMediaSelection(['usage-overview', 'site/static/images/docs/usage-quick-popover-dark.png'])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots].toSorted()).toEqual(['usage-overview', 'usage-quick-popover'])
    expect([...plan.groups]).toEqual(['usage'])
    expect(plan.needsMainWorkspace).toBe(true)
    expect(plan.needsSshFixture).toBe(false)
    expect(plan.needsVideoBrowser).toBe(false)
  })

  it('selects the Usage dashboard clip using the main workspace', () => {
    const plan = parseMediaSelection(['usage-dashboard', 'site/static/videos/docs/usage-dashboard-dark-2x.mp4'])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect(plan.clips).toEqual(['usage'])
    expect(plan.screenshots.size).toBe(0)
    expect(plan.needsMainWorkspace).toBe(true)
    expect(plan.needsSshFixture).toBe(false)
    expect(plan.needsVideoBrowser).toBe(true)
  })

  it('selects clips by canonical name, short key, or filename and preserves canonical order', () => {
    const plan = parseMediaSelection(['transcript-navigation-dark-2x.mp4', 'team'])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect(plan.isFiltered).toBe(true)
    expect(plan.screenshots.size).toBe(0)
    expect(plan.clips).toEqual(['team', 'navigation'])
    expect(plan.needsMainWorkspace).toBe(false)
    expect(plan.needsVideoBrowser).toBe(true)
  })

  it('records the remote-workers clip against the Docker SSH host, without sshtestd', () => {
    const plan = parseMediaSelection(['workers'])
    expect(plan).toMatchObject({
      mode: 'run',
      clips: ['workers'],
      needsMainWorkspace: true,
      needsSshFixture: false,
      needsVideoBrowser: true,
    })
    const withScreenshots = parseMediaSelection(['workers', 'ssh-host-dialog'])
    expect(withScreenshots).toMatchObject({
      clips: ['workers'],
      needsSshFixture: true,
    })
  })

  it('selects the Browser tab clip without the main workspace or SSH fixture', () => {
    const plan = parseMediaSelection(['browser', 'site/static/videos/docs/browser-tab-workflow-dark-2x.mp4'])
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect(plan.clips).toEqual(['browser'])
    expect(plan.screenshots.size).toBe(0)
    expect(plan.needsMainWorkspace).toBe(false)
    expect(plan.needsSshFixture).toBe(false)
    expect(plan.needsVideoBrowser).toBe(true)
  })

  it('records the Browser tab clip without building the main workspace or taking screenshots', () => {
    const plan = parseMediaSelection(['browser', 'browser-tab-workflow-dark-2x.mp4'])
    expect(plan).toMatchObject({
      mode: 'run',
      clips: ['browser'],
      screenshots: new Set(),
      needsMainWorkspace: false,
      needsSshFixture: false,
      needsVideoBrowser: true,
    })
  })

  it('records the queue clip in a workspace of its own, without the main workspace', () => {
    // Each take stacks its own queue, so the clip shares no queue with the input-queue screenshots.
    expect(parseMediaSelection(['input-queue-steering'])).toMatchObject({
      mode: 'run',
      clips: ['queue'],
      needsMainWorkspace: false,
    })
    expect(parseMediaSelection(['input-queue,input-queue-steering'])).toMatchObject({
      mode: 'run',
      clips: ['queue'],
      needsMainWorkspace: true,
    })
  })

  it('preserves DOCS_CLIPS_ONLY and DOCS_CLIPS_FILTER compatibility when no CLI args are given', () => {
    const plan = parseMediaSelection([], {
      DOCS_CLIPS_ONLY: '1',
      DOCS_CLIPS_FILTER: 'workers,navigation',
    })
    expect(plan.mode).toBe('run')
    if (plan.mode !== 'run')
      return
    expect(plan.isFiltered).toBe(true)
    expect(plan.screenshots.size).toBe(0)
    expect(plan.clips).toEqual(['workers', 'navigation'])
    expect(plan.needsMainWorkspace).toBe(true)
  })

  it('selects Part B phase3 screenshots without the main workspace, SSH fixture, or video browser', () => {
    const plan = parseMediaSelection([
      'browser-profiles',
      'site/static/images/docs/automation-webhook-dark.png',
      'preferences-notifications',
    ])
    expect(plan).toMatchObject({
      mode: 'run',
      clips: [],
      needsMainWorkspace: false,
      needsSshFixture: false,
      needsVideoBrowser: false,
    })
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots].toSorted()).toEqual([
      'automation-webhook',
      'browser-profiles',
      'preferences-notifications',
    ])
    expect([...plan.groups]).toEqual(['phase3'])
  })

  it('selects the Computer tab screenshots without the main workspace, SSH fixture, or video browser', () => {
    const plan = parseMediaSelection([
      'computer-agent-control',
      'site/static/images/docs/computer-recording-player-dark.png',
    ])
    expect(plan).toMatchObject({ mode: 'run', clips: [], needsMainWorkspace: false, needsSshFixture: false, needsVideoBrowser: false })
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots].toSorted()).toEqual(['computer-agent-control', 'computer-recording-player'])
    expect([...plan.groups]).toEqual(['computer-tab'])
  })

  it('selects navigation history screenshots without the main workspace, SSH fixture, or video browser', () => {
    const plan = parseMediaSelection([
      'navigation-history-popover',
      'site/static/images/docs/command-palette-navigation-history-dark.png',
    ])
    expect(plan).toMatchObject({
      mode: 'run',
      clips: [],
      needsMainWorkspace: false,
      needsSshFixture: false,
      needsVideoBrowser: false,
    })
    if (plan.mode !== 'run')
      return
    expect([...plan.screenshots].toSorted()).toEqual([
      'command-palette-navigation-history',
      'navigation-history-popover',
    ])
    expect([...plan.groups]).toEqual(['navigation-history'])
  })

  it('rejects unknown targets and unknown flags clearly', () => {
    expect(() => parseMediaSelection(['not-a-real-screenshot'])).toThrow(/Unknown site media target/)
    expect(() => parseMediaSelection(['--bogus'])).toThrow(/Unknown flag/)
  })

  it('stays in exact sync with every snap() and clipOutputs() call in the generator', () => {
    const scriptsDir = import.meta.dirname
    const generatorSrc = readFileSync(resolve(scriptsDir, 'generate-site-media.ts'), 'utf8')
    const clipsSrc = readFileSync(resolve(scriptsDir, 'siteClips.ts'), 'utf8')
    const captureSources = globSync('site-media/**/*.ts', { cwd: scriptsDir })
      .map(path => readFileSync(resolve(scriptsDir, path), 'utf8'))
    const combined = [generatorSrc, clipsSrc, ...captureSources].join('\n')

    const actualScreenshots = [
      ...new Set([
        ...combined.matchAll(/\bsnap\(\s*\w+,\s*'([^']+)'/g),
      ].map(m => m[1]!)),
    ].toSorted()
    const actualClips = [
      ...new Set([
        ...combined.matchAll(/\bclipOutputs\(\s*'([^']+)'/g),
      ].map(m => m[1]!)),
    ].toSorted()

    expect([...ALL_SCREENSHOT_NAMES].toSorted()).toEqual(actualScreenshots)
    expect(Object.values(CLIP_MEDIA_NAMES).toSorted()).toEqual(actualClips)
  })
})
