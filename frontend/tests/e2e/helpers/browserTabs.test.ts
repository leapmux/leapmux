import type { Locator, Page } from '@playwright/test'
import type { CLIConfigDir } from './cli'
import type { LocatorCheck, LocatorCheckAnswer } from '~/test-support/fakeLocator'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeLocator } from '~/test-support/fakeLocator'
import { browserCLI, browserElementText, browserEval, browserFrameSeq, browserPane, browserPaneIds, browserRef, browserTabs, clickPageElement, handBack, openBlankBrowserTabViaUI, openBrowserPageViaUI, openBrowserTabViaUI, openNewBrowserTabMenu, pageElementBoxOnScreen, pageFrameOnScreen, pickPageElement, screenBoxCenter, startElementPicker, takeControl, waitForBrowserFrame, waitForNewBrowserPaneId } from './browserTabs'
import { CLIError, runCLI } from './cli'
import { tabIdSelector } from './tabSelectors'

// A failed wait fails at this limit, not at the 30 s of a real run.
vi.mock('@playwright/test', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@playwright/test')>()
  return {
    ...actual,
    expect: actual.expect.configure({ timeout: 500 }),
  }
})

vi.mock('./cli', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./cli')>()
  return {
    ...actual,
    runCLI: vi.fn(),
  }
})

afterEach(() => {
  vi.clearAllMocks()
})

/** The selector that waitForActiveTabContext waits for, as the log of the fake page spells it. */
const ACTIVE_TAB_CONTEXT = 'page >> [data-working-dir]:not([data-working-dir=""]).first'

/** The new-tab menu triggers, as the log spells the first visible one. */
const NEW_TAB_MENU = 'page >> [data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible, [data-testid="collapsed-overflow-button"]:visible.first'

/** The Browser item of the open new-tab menu, as the log spells it. */
const CONFIRM_BROWSER = 'page >> [data-testid="tab-launcher"]:visible button[type="submit"]'
const MENU_NEW_BROWSER = 'page >> menu[popover]:visible [data-testid="menu-new-browser"]'

/** The path of the pane of `tabId`, as the log spells it. */
function panePath(tabId: string): string {
  return `page >> [data-testid="browser-pane"]${tabIdSelector(tabId)}`
}

/** The state of the app behind the fake page. */
interface FakeApp {
  /** Each step that the helper took, and each check that it made, with the path of its locator. */
  log: string[]
  /** The tab ID of each mounted Browser pane, in order. */
  panes: string[]
  /** The pane that a click on the menu's Browser item mounts, or undefined when the click opens nothing. */
  nextPane?: string
  /** The panes that the same click mounts before `nextPane`, such as a pane that states no tab ID yet. */
  panesBeforeNext?: string[]
  /** Whether the toolbar enables Reload: the Worker reported the page, and the user controls the tab. */
  pageShown: boolean
  /** The URL field of each pane. */
  addresses: Map<string, string>
  /** Whether Enter in the URL field navigates, after which the field shows the typed URL. */
  navigates: boolean
  /** Who controls each pane's tab, as its banner states. */
  controllers: Map<string, string>
  /** Whether the Worker refuses each change of the controller, so the banner keeps its state after a click. */
  refusesControl: boolean
  /** The values that successive reads of each viewport's `data-frame-seq` return. The last one repeats. */
  frameSeqs: Map<string, Array<string | null>>
  /** The box of every viewport on the host page, or null for a viewport that is not laid out. */
  viewportBox: { x: number, y: number, width: number, height: number } | null
  /** Whether each pane's picker runs, as its Select Element button states in `aria-pressed`. */
  pickers: Map<string, boolean>
  /** Whether a click on Select Element starts the picker. */
  startsPicker: boolean
  /** Whether a mouse click while a picker runs makes a pick, whose popover then shows. */
  picks: boolean
  /** Whether the popover of a pick shows. */
  popoverShown: boolean
  /** Each mouse click on the host page, in viewport CSS px. */
  mouseClicks: Array<{ x: number, y: number }>
}

function fakeApp(overrides: Partial<FakeApp> = {}): FakeApp {
  return {
    log: [],
    panes: [],
    pageShown: true,
    addresses: new Map(),
    navigates: true,
    controllers: new Map(),
    refusesControl: false,
    frameSeqs: new Map(),
    viewportBox: {
      x: 100,
      y: 50,
      width: 1000,
      height: 600,
    },
    pickers: new Map(),
    startsPicker: true,
    picks: true,
    popoverShown: false,
    mouseClicks: [],
    ...overrides,
  }
}

/** The tab ID that a pane's locator path selects. */
function paneIdOf(path: string): string {
  return /\[data-tab-id="([^"]*)"\]/.exec(path)?.[1] ?? ''
}

/** Decide one check of the locator at `path` from the state of the app. */
function answer(app: FakeApp, check: LocatorCheck, path: string): LocatorCheckAnswer {
  const id = paneIdOf(path)
  const expected = check.expectedText?.[0]?.string
  if (path.endsWith('testid=browser-reload') && check.expression === 'to.be.enabled')
    return app.pageShown
  if (path.endsWith('testid=browser-url') && check.expression === 'to.have.value') {
    const value = app.addresses.get(id) ?? ''
    return { matches: value === expected, received: value }
  }
  if (path.endsWith('testid=browser-control-banner') && check.expression === 'to.have.attribute.value') {
    const controller = check.expressionArg === 'data-controller'
      ? app.controllers.get(id)
      : undefined
    return { matches: controller === expected, received: controller ?? null }
  }
  if (path === panePath(id) && check.expression === 'to.be.visible')
    return app.panes.includes(id)
  if (path.endsWith('testid=browser-pick') && check.expression === 'to.have.attribute.value' && check.expressionArg === 'aria-pressed') {
    const pressed = String(app.pickers.get(id) ?? false)
    return { matches: pressed === expected, received: pressed }
  }
  if (path.endsWith('testid=browser-pick-popover') && check.expression === 'to.be.visible')
    return app.popoverShown
  throw new Error(`The fake page has no answer for ${check.expression} on ${path}`)
}

/** A page whose locators act on `app`, and log each step and each check. */
function fakePage(app: FakeApp): Page {
  const typed = new Map<string, string>()
  const node = (path: string): Locator => fakeLocator((check) => {
    app.log.push(`${check.expression} ${path}`)
    return answer(app, check, path)
  }, {
    path,
    locator: (selector: string) => node(`${path} >> ${selector}`),
    getByTestId: (testId: string) => node(`${path} >> testid=${testId}`),
    first: () => node(`${path}.first`),
    waitFor: async (options?: { state?: string }) => {
      app.log.push(`waitFor ${options?.state ?? 'visible'} ${path}`)
    },
    click: async () => {
      app.log.push(`click ${path}`)
      if (path === CONFIRM_BROWSER && app.nextPane !== undefined)
        app.panes.push(...app.panesBeforeNext ?? [], app.nextPane)
      if (path.endsWith('testid=browser-take-control') && !app.refusesControl)
        app.controllers.set(paneIdOf(path), 'user')
      if (path.endsWith('testid=browser-hand-back') && !app.refusesControl)
        app.controllers.set(paneIdOf(path), 'agent')
      if (path.endsWith('testid=browser-pick') && app.startsPicker)
        app.pickers.set(paneIdOf(path), true)
    },
    boundingBox: async () => {
      app.log.push(`boundingBox ${path}`)
      return path.endsWith('testid=browser-viewport')
        ? app.viewportBox
        : null
    },
    fill: async (value: string) => {
      app.log.push(`fill ${path} with ${value}`)
      typed.set(paneIdOf(path), value)
    },
    press: async (key: string) => {
      app.log.push(`press ${key} ${path}`)
      if (key === 'Enter' && app.navigates)
        app.addresses.set(paneIdOf(path), typed.get(paneIdOf(path)) ?? '')
    },
    evaluateAll: async <R>(read: (elements: Element[]) => R) => {
      app.log.push(`evaluateAll ${path}`)
      const panes = app.panes.map(id => ({
        getAttribute: (name: string) => name === 'data-tab-id'
          ? id
          : null,
      }))
      return read(panes as unknown as Element[])
    },
    getAttribute: async (name: string) => {
      const reads = app.frameSeqs.get(paneIdOf(path)) ?? [null]
      const value = reads.length > 1
        ? reads.shift()!
        : reads[0]!
      app.log.push(`read ${name} ${path} = ${String(value)}`)
      return value
    },
  })
  return Object.assign(node('page'), {
    mouse: {
      click: async (x: number, y: number) => {
        app.log.push(`mouse.click ${x},${y}`)
        app.mouseClicks.push({ x, y })
        if (app.picks && [
          ...app.pickers.values(),
        ].includes(true)) {
          app.popoverShown = true
        }
      },
    },
  }) as unknown as Page
}

/** The log entries of the steps, without the reads of the polls, whose count depends on timing. */
function steps(app: FakeApp): string[] {
  return app.log.filter(entry => !entry.startsWith('evaluateAll ') && !entry.startsWith('read '))
}

describe('browserTabs', () => {
  it('selects the visible Browser tabs of the active workspace tab strips by the wire token of the tab type', () => {
    const tabs = browserTabs(fakePage(fakeApp())) as unknown as { path: string }
    expect(tabs.path).toBe('page >> [data-testid="tab"][data-tab-type="browser"]:visible')
  })
})

describe('browserPaneIds', () => {
  it('excludes panes inside hidden warm workspace layers', async () => {
    const page = {
      locator: () => ({
        evaluateAll: async <R>(read: (elements: Element[]) => R) => read([
          {
            getAttribute: (name: string) => (name === 'data-tab-id' ? 'active-pane' : null),
            closest: () => null,
          },
          {
            getAttribute: (name: string) => (name === 'data-tab-id' ? 'hidden-warm-pane' : null),
            closest: (selector: string) => (selector === '[data-workspace-active="false"]' ? {} : null),
          },
        ] as unknown as Element[]),
      }),
    } as unknown as Page
    await expect(browserPaneIds(page)).resolves.toEqual(['active-pane'])
  })
})

describe('browserPane', () => {
  it('selects the pane of one tab', () => {
    const pane = browserPane(fakePage(fakeApp()), 'tab-1') as unknown as { path: string }
    expect(pane.path).toBe('page >> [data-testid="browser-pane"][data-tab-id="tab-1"]')
  })

  it('escapes the tab ID, so an ID with a quote selects its own pane only', () => {
    const pane = browserPane(fakePage(fakeApp()), 'tab"1') as unknown as { path: string }
    expect(pane.path).toBe(panePath('tab"1'))
    expect(pane.path).not.toContain('"tab"1"')
  })
})

describe('openBrowserTabViaUI', () => {
  const url = 'http://127.0.0.1:4100/form.html'

  it('opens a Browser tab from the new-tab menu, types the URL, and returns the ID once the page navigated', async () => {
    const app = fakeApp({
      panes: ['old-tab'],
      nextPane: 'new-tab',
    })

    await expect(openBrowserTabViaUI(fakePage(app), url)).resolves.toBe('new-tab')

    const pane = panePath('new-tab')
    expect(steps(app)).toEqual([
      `waitFor attached ${ACTIVE_TAB_CONTEXT}`,
      `click ${NEW_TAB_MENU}`,
      `click ${MENU_NEW_BROWSER}`,
      `click ${CONFIRM_BROWSER}`,
      `to.be.visible ${pane}`,
      `to.be.enabled ${pane} >> testid=browser-reload`,
      `to.have.value ${pane} >> testid=browser-url`,
      `fill ${pane} >> testid=browser-url with ${url}`,
      `press Enter ${pane} >> testid=browser-url`,
      `to.have.value ${pane} >> testid=browser-url`,
    ])
    expect(app.addresses.get('new-tab')).toBe(url)
  })

  it('types the normalized URL, which the field shows after the navigation', async () => {
    const app = fakeApp({ nextPane: 'tab-1' })

    await openBrowserTabViaUI(fakePage(app), 'http://LOCALHOST:4100')

    expect(app.addresses.get('tab-1')).toBe('http://localhost:4100/')
  })

  it('fails when the menu opens no Browser tab', async () => {
    const app = fakeApp({
      panes: ['old-tab'],
    })

    await expect(openBrowserTabViaUI(fakePage(app), url)).rejects.toThrow('the menu opens a Browser tab')
    expect(steps(app)).not.toContainEqual(expect.stringMatching(/^fill /))
  })

  it('does not type while the Worker has not reported the page under the user\'s control', async () => {
    const app = fakeApp({ nextPane: 'tab-1', pageShown: false })

    await expect(openBrowserTabViaUI(fakePage(app), url)).rejects.toThrow('the new Browser tab shows its page under the user\'s control')
    expect(steps(app)).not.toContainEqual(expect.stringMatching(/^fill /))
  })

  it('fails when the new Browser tab does not open at about:blank', async () => {
    const app = fakeApp({
      nextPane: 'tab-1',
      addresses: new Map([
        ['tab-1', 'http://127.0.0.1:4100/select.html'],
      ]),
    })

    await expect(openBrowserTabViaUI(fakePage(app), url)).rejects.toThrow('the new Browser tab opens at about:blank')
  })

  it('fails when the page does not navigate', async () => {
    const app = fakeApp({ nextPane: 'tab-1', navigates: false })

    await expect(openBrowserTabViaUI(fakePage(app), url)).rejects.toThrow(`the Browser tab navigates to ${url}`)
  })

  it.each([
    ['about:blank', 'must use http or https'],
    ['file:///etc/hosts', 'must use http or https'],
    ['form.html', 'Invalid URL'],
  ])('refuses %s before it touches the page', async (target, message) => {
    const app = fakeApp({ nextPane: 'tab-1' })

    await expect(openBrowserTabViaUI(fakePage(app), target)).rejects.toThrow(message)
    expect(app.log).toEqual([])
  })
})

describe('takeControl', () => {
  it('presses Take control in the pane, and waits until the user controls the tab', async () => {
    const app = fakeApp({
      controllers: new Map([
        ['tab-1', 'agent'],
      ]),
    })

    await takeControl(fakePage(app), 'tab-1')

    expect(app.log).toEqual([
      `click ${panePath('tab-1')} >> testid=browser-take-control`,
      `to.have.attribute.value ${panePath('tab-1')} >> testid=browser-control-banner`,
    ])
    expect(app.controllers.get('tab-1')).toBe('user')
  })

  it('fails when the banner keeps the agent in control', async () => {
    const app = fakeApp({
      controllers: new Map([
        ['tab-1', 'agent'],
      ]),
      refusesControl: true,
    })

    await expect(takeControl(fakePage(app), 'tab-1')).rejects.toThrow('the user controls the Browser tab tab-1')
  })
})

describe('handBack', () => {
  it('presses Hand back in the pane, and waits until an agent controls the tab', async () => {
    const app = fakeApp({
      controllers: new Map([
        ['tab-1', 'user'],
      ]),
    })

    await handBack(fakePage(app), 'tab-1')

    expect(app.log).toEqual([
      `click ${panePath('tab-1')} >> testid=browser-hand-back`,
      `to.have.attribute.value ${panePath('tab-1')} >> testid=browser-control-banner`,
    ])
    expect(app.controllers.get('tab-1')).toBe('agent')
  })

  it('fails when the banner keeps the user in control', async () => {
    const app = fakeApp({
      controllers: new Map([
        ['tab-1', 'user'],
      ]),
      refusesControl: true,
    })

    await expect(handBack(fakePage(app), 'tab-1')).rejects.toThrow('the agent controls the Browser tab tab-1')
  })
})

describe('waitForBrowserFrame', () => {
  it('returns the first seq above the given one, after the viewport draws it', async () => {
    const app = fakeApp({
      frameSeqs: new Map([
        [
          'tab-1',
          [null, '2', '5'],
        ],
      ]),
    })

    await expect(waitForBrowserFrame(fakePage(app), 'tab-1', 2)).resolves.toBe(5)
    expect(app.log.at(-1)).toBe(`read data-frame-seq ${panePath('tab-1')} >> testid=browser-viewport = 5`)
  })

  it('takes any drawn frame after 0, and counts a viewport with no frame as 0', async () => {
    const app = fakeApp({
      frameSeqs: new Map([
        [
          'tab-1',
          [null, '1'],
        ],
      ]),
    })

    await expect(waitForBrowserFrame(fakePage(app), 'tab-1', 0)).resolves.toBe(1)
  })

  it('fails when no newer frame arrives', async () => {
    const app = fakeApp({
      frameSeqs: new Map([
        [
          'tab-1',
          ['3'],
        ],
      ]),
    })

    await expect(waitForBrowserFrame(fakePage(app), 'tab-1', 3)).rejects.toThrow('the Browser tab tab-1 draws a frame after frame 3')
  })

  it('fails at once when the viewport states a seq that no frame has', async () => {
    const app = fakeApp({
      frameSeqs: new Map([
        [
          'tab-1',
          ['seven'],
        ],
      ]),
    })

    await expect(waitForBrowserFrame(fakePage(app), 'tab-1', 0)).rejects.toThrow('"seven", which is not a decimal seq')
  })

  it.each([
    -1,
    1.5,
    Number.NaN,
    Number.MAX_SAFE_INTEGER + 1,
  ])('refuses %s as the seq to wait past, before it reads the page', async (afterSeq) => {
    const app = fakeApp()

    await expect(waitForBrowserFrame(fakePage(app), 'tab-1', afterSeq)).rejects.toThrow('afterSeq must be a non-negative integer')
    expect(app.log).toEqual([])
  })
})

describe('browserFrameSeq', () => {
  it.each([
    [null, 0],
    ['0', 0],
    ['1', 1],
    ['007', 7],
    [
      String(Number.MAX_SAFE_INTEGER),
      Number.MAX_SAFE_INTEGER,
    ],
  ])('reads %j as %d', (attribute, seq) => {
    expect(browserFrameSeq(attribute)).toBe(seq)
  })

  it.each([
    '',
    '-1',
    '1.5',
    '1e3',
    ' 1',
    '0x10',
    '9007199254740993',
  ])('refuses %j, which is not a seq that a frame has', (attribute) => {
    expect(() => browserFrameSeq(attribute)).toThrow('which is not a decimal seq')
  })
})

describe('browserCLI', () => {
  const cli: CLIConfigDir = {
    path: '/tmp/cli',
    hubURL: 'http://hub.test',
    bearer: 'bearer',
    userID: 'admin-id',
  }

  it('runs the leaf below `leapmux browser` with the given credential', async () => {
    vi.mocked(runCLI).mockResolvedValue({ value: 'ada@example.com' })

    await expect(browserCLI(cli, ['get', 'value', 'e3', '--tab', 'tab-1'])).resolves.toEqual({ value: 'ada@example.com' })
    expect(runCLI).toHaveBeenCalledExactlyOnceWith(cli, [
      'browser',
      'get',
      'value',
      'e3',
      '--tab',
      'tab-1',
    ])
  })

  it('passes on the refusal of the CLI', async () => {
    const refusal = new CLIError(['browser', 'click', 'e5'], 'browser_refused', 'the user controls this browser tab')
    vi.mocked(runCLI).mockRejectedValue(refusal)

    await expect(browserCLI(cli, ['click', 'e5'])).rejects.toBe(refusal)
  })
})

describe('openBlankBrowserTabViaUI', () => {
  it('opens a Browser tab from the new-tab menu, and returns its ID at about:blank without typing', async () => {
    const app = fakeApp({ nextPane: 'new-tab' })

    await expect(openBlankBrowserTabViaUI(fakePage(app))).resolves.toBe('new-tab')

    expect(steps(app)).not.toContainEqual(expect.stringMatching(/^(fill|press) /))
    expect(steps(app).at(-1)).toBe(`to.have.value ${panePath('new-tab')} >> testid=browser-url`)
  })

  it('passes over a new pane that states no tab ID yet, and returns the pane that does', async () => {
    const app = fakeApp({
      panesBeforeNext: [''],
      nextPane: 'new-tab',
    })

    await expect(openBlankBrowserTabViaUI(fakePage(app))).resolves.toBe('new-tab')
    expect(steps(app)).toContain(`to.be.visible ${panePath('new-tab')}`)
  })
})

describe('screenBoxCenter', () => {
  it('returns the middle of the box', () => {
    expect(screenBoxCenter({ x: 10, y: 20, width: 30, height: 40 })).toEqual({ x: 25, y: 40 })
  })
})

/** The CLI credential of the geometry and read tests. */
const GEOMETRY_CLI: CLIConfigDir = {
  path: '/tmp/cli',
  hubURL: 'http://hub.test',
  bearer: 'bearer',
  userID: 'admin-id',
}

/** Answer each `leapmux browser eval` with `geometry`, as the page would. */
function evalAnswers(geometry: unknown) {
  vi.mocked(runCLI).mockResolvedValue({ eval: geometry })
}

describe('pageElementBoxOnScreen', () => {
  it('maps the box one to one when the page viewport fills the pane, moved by the pane\'s place', async () => {
    evalAnswers({
      x: 10,
      y: 20,
      width: 80,
      height: 30,
      viewportWidth: 1000,
      viewportHeight: 600,
    })
    const app = fakeApp()

    await expect(pageElementBoxOnScreen(fakePage(app), GEOMETRY_CLI, 'tab-1', 'css=#save')).resolves.toEqual({ x: 110, y: 70, width: 80, height: 30 })
    const [, args] = vi.mocked(runCLI).mock.calls[0]!
    expect(args.slice(0, 2)).toEqual(['browser', 'eval'])
    expect(args.slice(3)).toEqual(['--on', 'css=#save', '--tab', 'tab-1'])
    expect(app.log).toContain(`boundingBox ${panePath('tab-1')} >> testid=browser-viewport`)
  })

  it('scales and centers the box of a page whose viewport differs from the pane\'s shape', async () => {
    // A 390x844 page in a 1000x600 pane: scale 600/844, drawn 277.25 px wide, centered across.
    evalAnswers({
      x: 0,
      y: 0,
      width: 390,
      height: 844,
      viewportWidth: 390,
      viewportHeight: 844,
    })
    const box = await pageElementBoxOnScreen(fakePage(fakeApp()), GEOMETRY_CLI, 'tab-1', 'css=body')
    const scale = 600 / 844
    expect(box.x).toBeCloseTo(100 + (1000 - 390 * scale) / 2, 6)
    expect(box.y).toBeCloseTo(50, 6)
    expect(box.width).toBeCloseTo(390 * scale, 6)
    expect(box.height).toBeCloseTo(600, 6)
  })

  it('refuses an element whose center is outside the drawn frame', async () => {
    evalAnswers({
      x: 10,
      y: 900,
      width: 80,
      height: 30,
      viewportWidth: 1000,
      viewportHeight: 600,
    })

    await expect(pageElementBoxOnScreen(fakePage(fakeApp()), GEOMETRY_CLI, 'tab-1', 'css=#below')).rejects.toThrow('scroll it into view first')
  })

  it('maps an element whose center sits on the top-left edge of the frame, unclipped', async () => {
    evalAnswers({
      x: -10,
      y: -10,
      width: 20,
      height: 20,
      viewportWidth: 1000,
      viewportHeight: 600,
    })

    await expect(pageElementBoxOnScreen(fakePage(fakeApp()), GEOMETRY_CLI, 'tab-1', 'css=#corner')).resolves.toEqual({ x: 90, y: 40, width: 20, height: 20 })
  })

  it.each([
    [
      'on the right edge',
      { x: 990, y: 100 },
    ],
    [
      'on the bottom edge',
      { x: 100, y: 590 },
    ],
    [
      'left of the frame',
      { x: -30, y: 100 },
    ],
    [
      'above the frame',
      { x: 100, y: -30 },
    ],
  ])('refuses an element whose center is %s of the frame, which reaches no page element', async (_label, place) => {
    evalAnswers({
      ...place,
      width: 20,
      height: 20,
      viewportWidth: 1000,
      viewportHeight: 600,
    })
    const app = fakeApp()

    await expect(pageElementBoxOnScreen(fakePage(app), GEOMETRY_CLI, 'tab-1', 'css=#edge')).rejects.toThrow('scroll it into view first')
    expect(app.mouseClicks).toEqual([])
  })

  it.each([
    ['no result', undefined],
    ['null', null],
    ['a string', 'box'],
    [
      'an infinite field',
      {
        x: 1,
        y: 2,
        width: Number.POSITIVE_INFINITY,
        height: 4,
        viewportWidth: 4,
        viewportHeight: 5,
      },
    ],
    [
      'a viewport of a negative height',
      {
        x: 1,
        y: 2,
        width: 3,
        height: 4,
        viewportWidth: 4,
        viewportHeight: -5,
      },
    ],
    [
      'a field that is a numeric string',
      {
        x: '1',
        y: 2,
        width: 3,
        height: 4,
        viewportWidth: 4,
        viewportHeight: 5,
      },
    ],
    [
      'a missing field',
      {
        x: 1,
        y: 2,
        width: 3,
        viewportWidth: 4,
        viewportHeight: 5,
      },
    ],
    [
      'an empty viewport',
      {
        x: 1,
        y: 2,
        width: 3,
        height: 4,
        viewportWidth: 0,
        viewportHeight: 5,
      },
    ],
    [
      'a field that is not finite',
      {
        x: Number.NaN,
        y: 2,
        width: 3,
        height: 4,
        viewportWidth: 4,
        viewportHeight: 5,
      },
    ],
  ])('refuses %s from the page', async (_label, geometry) => {
    evalAnswers(geometry)

    await expect(pageElementBoxOnScreen(fakePage(fakeApp()), GEOMETRY_CLI, 'tab-1', 'css=#x')).rejects.toThrow('The page states no box for css=#x')
  })

  it('refuses a pane with no viewport on screen', async () => {
    evalAnswers({
      x: 10,
      y: 20,
      width: 80,
      height: 30,
      viewportWidth: 1000,
      viewportHeight: 600,
    })

    await expect(pageElementBoxOnScreen(fakePage(fakeApp({ viewportBox: null })), GEOMETRY_CLI, 'tab-1', 'css=#x')).rejects.toThrow('shows no viewport')
  })
})

describe('pageFrameOnScreen', () => {
  it('returns the drawn frame without the letterbox', async () => {
    evalAnswers({
      x: 0,
      y: 0,
      width: 1280,
      height: 800,
      viewportWidth: 1280,
      viewportHeight: 800,
    })

    const frame = await pageFrameOnScreen(fakePage(fakeApp()), GEOMETRY_CLI, 'tab-1')
    // A 1280x800 page in a 1000x600 pane: scale 600/800, drawn 960 px wide, centered across.
    expect(frame).toEqual({
      x: 120,
      y: 50,
      width: 960,
      height: 600,
    })
    const [, args] = vi.mocked(runCLI).mock.calls[0]!
    expect(args).not.toContain('--on')
  })
})

describe('clickPageElement', () => {
  it('clicks the center of the element on the host page', async () => {
    evalAnswers({
      x: 10,
      y: 20,
      width: 80,
      height: 30,
      viewportWidth: 1000,
      viewportHeight: 600,
    })
    const app = fakeApp()

    await clickPageElement(fakePage(app), GEOMETRY_CLI, 'tab-1', 'css=#save')

    expect(app.mouseClicks).toEqual([
      { x: 150, y: 85 },
    ])
  })
})

describe('browserRef', () => {
  const snapshot = [
    '- page "Settings" url=http://127.0.0.1:5173/',
    '  - searchbox "Email" [ref=e1]',
    '  - textbox "Email" [ref=e2]: ada@example.com',
    '  - button "Save (draft)" [ref=e3]',
    '  - region "Status" [ref=e4]',
  ].join('\n')

  it('returns the ref of the element of the role and the name', async () => {
    vi.mocked(runCLI).mockResolvedValue({ snapshot })

    await expect(browserRef(GEOMETRY_CLI, 'tab-1', 'textbox', 'Email')).resolves.toBe('e2')
    expect(runCLI).toHaveBeenCalledExactlyOnceWith(GEOMETRY_CLI, [
      'browser',
      'snapshot',
      '--tab',
      'tab-1',
    ])
  })

  it('matches a name with regular expression characters literally', async () => {
    vi.mocked(runCLI).mockResolvedValue({ snapshot })

    await expect(browserRef(GEOMETRY_CLI, 'tab-1', 'button', 'Save (draft)')).resolves.toBe('e3')
  })

  it('fails with the snapshot when no element has the role and the name', async () => {
    vi.mocked(runCLI).mockResolvedValue({ snapshot })

    await expect(browserRef(GEOMETRY_CLI, 'tab-1', 'button', 'Save')).rejects.toThrow('lists no button "Save"')
    await expect(browserRef(GEOMETRY_CLI, 'tab-1', 'box', 'Email')).rejects.toThrow(snapshot)
  })
})

describe('browserElementText', () => {
  it('reads the text of the element through its ref', async () => {
    vi.mocked(runCLI)
      .mockResolvedValueOnce({ snapshot: '  - region "Status" [ref=e4]' })
      .mockResolvedValueOnce({ value: 'Saved' })

    await expect(browserElementText(GEOMETRY_CLI, 'tab-1', 'region', 'Status')).resolves.toBe('Saved')
    expect(vi.mocked(runCLI).mock.calls[1]).toEqual([
      GEOMETRY_CLI,
      [
        'browser',
        'get',
        'text',
        'e4',
        '--tab',
        'tab-1',
      ],
    ])
  })
})

describe('startElementPicker', () => {
  it('presses Select Element, and waits until the picker runs', async () => {
    const app = fakeApp()

    await startElementPicker(fakePage(app), 'tab-1')

    expect(steps(app)).toEqual([
      `click ${panePath('tab-1')} >> testid=browser-pick`,
      `to.have.attribute.value ${panePath('tab-1')} >> testid=browser-pick`,
    ])
  })

  it('fails when the picker does not start', async () => {
    await expect(startElementPicker(fakePage(fakeApp({ startsPicker: false })), 'tab-1')).rejects.toThrow('the picker of the Browser tab tab-1 is on')
  })
})

describe('pickPageElement', () => {
  it('starts the picker, clicks the element, and returns the popover of the pick', async () => {
    evalAnswers({
      x: 10,
      y: 20,
      width: 80,
      height: 30,
      viewportWidth: 1000,
      viewportHeight: 600,
    })
    const app = fakeApp()

    const popover = await pickPageElement(fakePage(app), GEOMETRY_CLI, 'tab-1', 'css=#save') as unknown as { path: string }

    expect(popover.path).toBe(`${panePath('tab-1')} >> testid=browser-pick-popover`)
    expect(app.mouseClicks).toEqual([
      { x: 150, y: 85 },
    ])
    const started = steps(app).indexOf(`to.have.attribute.value ${panePath('tab-1')} >> testid=browser-pick`)
    expect(started, 'the picker runs before the click').toBeLessThan(steps(app).indexOf('mouse.click 150,85'))
  })

  it('fails when the click makes no pick', async () => {
    evalAnswers({
      x: 10,
      y: 20,
      width: 80,
      height: 30,
      viewportWidth: 1000,
      viewportHeight: 600,
    })

    await expect(pickPageElement(fakePage(fakeApp({ picks: false })), GEOMETRY_CLI, 'tab-1', 'css=#save')).rejects.toThrow('the pick of css=#save opens its popover')
  })
})

describe('browserEval', () => {
  it('runs browser eval on the tab and returns the eval field', async () => {
    vi.mocked(runCLI).mockResolvedValueOnce({ eval: 'Test form' })
    const cli = { configDir: '/tmp/cli', env: {} } as unknown as CLIConfigDir

    await expect(browserEval<string>(cli, 'tab-1', 'document.title')).resolves.toBe('Test form')
    expect(runCLI).toHaveBeenCalledWith(cli, [
      'browser',
      'eval',
      'document.title',
      '--tab',
      'tab-1',
    ])
  })
})

describe('openBrowserPageViaUI', () => {
  it('opens a Browser tab at the URL and waits for its first frame', async () => {
    const app = fakeApp({
      nextPane: 'new-tab',
      frameSeqs: new Map([
        [
          'new-tab',
          [null, '1'],
        ],
      ]),
    })

    await expect(openBrowserPageViaUI(fakePage(app), 'http://127.0.0.1:4100/form.html')).resolves.toBe('new-tab')
    expect(app.addresses.get('new-tab')).toBe('http://127.0.0.1:4100/form.html')
  })
})

describe('browserPaneIds and waitForNewBrowserPaneId', () => {
  it('opens the new-tab menu and returns the newly mounted pane ID', async () => {
    const app = fakeApp({
      panes: ['tab-1'],
      nextPane: 'tab-2',
    })
    const page = fakePage(app)

    const before = new Set(await browserPaneIds(page))
    expect([...before]).toEqual(['tab-1'])
    await openNewBrowserTabMenu(page)
    expect(await browserPaneIds(page)).toEqual(['tab-1'])
    await page.locator('[data-testid="tab-launcher"]:visible button[type="submit"]').click()
    await expect(waitForNewBrowserPaneId(page, before, 'custom open message')).resolves.toBe('tab-2')
  })
})
