import type { Page } from '@playwright/test'
import type { MockModelRequestRecord } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseNativeOptionSequence, exerciseNativePlanWithEffort, expectEffortHiddenForModel, expectSettingsOptionsOffered, waitForUnsetEffort } from './nativeSettings'

/**
 * The page, menu, and turn events of one scenario, in order, and the answers of its turns. `applied` holds the value
 * of each option group that a choice set, as the Worker reports it.
 */
const browser = vi.hoisted(() => ({
  events: [] as string[],
  answers: [] as string[],
  offered: [] as string[],
  applied: {} as Record<string, string>,
  mutable: true,
  modelLevels: {} as Record<string, string[] | null>,
  modelSettlements: {} as Record<string, string>,
  modelObserved: {} as Record<string, string>,
  workerStates: [] as Record<string, string>[],
  modelMenu: undefined as string[] | undefined,
  chipCount: undefined as number | undefined,
  agentReads: [] as Record<string, string>[],
}))

vi.mock('./retryUntilPass', () => ({
  retryUntilPass: async (attempt: () => unknown) => attempt(),
}))

vi.mock('./ui', () => ({
  waitForNativeSettingsHydrated: async () => {
    browser.events.push('hydrated')
  },
  chooseSettingsOption: async (_page: Page, testId: string) => {
    browser.events.push(`choose ${testId}`)
    // A test ID is `<group>-<value>`, and a value can hold a hyphen.
    const separator = testId.indexOf('-')
    const group = testId.slice(0, separator)
    const value = testId.slice(separator + 1)
    browser.applied[group] = value
    if (group === 'model' && browser.modelSettlements[value] !== undefined)
      browser.applied.effort = browser.modelSettlements[value]!
  },
  waitForSettingsIdle: async () => {
    browser.events.push('idle')
  },
  expectSettingsOptionChosen: async (_page: Page, testId: string) => {
    browser.events.push(`chosen ${testId}`)
  },
  expectNoSettingsOptionChosen: async (_page: Page, groupId: string) => {
    browser.events.push(`none chosen ${groupId}`)
  },
  expectSettingsChip: async (_page: Page, text: string) => {
    browser.events.push(`chip ${text}`)
  },
  offeredSettingsOptions: async () => [
    ...browser.modelMenu ?? browser.modelLevels[browser.applied.model ?? ''] ?? browser.offered,
  ],
  openPlusMenu: async () => { browser.events.push('plus') },
  closeComposerMenus: async () => { browser.events.push('close') },
  settingsGroupTrigger: () => ({
    count: async () => browser.modelLevels[browser.applied.model ?? ''] === null
      ? 0
      : 1,
  }),
}))

vi.mock('./nativeConversation', () => ({
  sendNativeAnswer: async (_context: unknown, prompt: string, answer: string) => {
    browser.events.push(`turn ${prompt}`)
    browser.answers.push(answer)
    return {
      stepIndex: browser.answers.length - 1,
      body: { answer },
    } as unknown as MockModelRequestRecord
  },
}))

vi.mock('./nativeScenario', async () => {
  const { AgentStatus } = await import('../../../src/generated/proto/leapmux/v1/agent_pb')
  return {
    expectNativeOptionValue: async (_context: unknown, groupId: string, value: string) => {
      browser.events.push(`worker ${groupId}=${value}`)
    },
    currentNativeAgent: async () => {
      browser.agentReads.push({ ...browser.applied })
      return {
        id: 'agent',
        optionGroups: Object.entries(browser.applied).map(([id, currentValue]) => ({ id, currentValue })),
      }
    },
    nativeAgentById: async (_context: unknown, id: string) => {
      browser.workerStates.push({ ...browser.applied })
      return { id, status: AgentStatus.ACTIVE, agentSessionId: 'session' }
    },
    nativeOptionGroup: (_agent: unknown, groupId: string) => {
      const levels = browser.modelLevels[browser.applied.model ?? '']
      if (groupId === 'effort' && levels === null)
        return undefined
      return {
        id: groupId,
        mutable: browser.mutable,
        options: (levels ?? ['low', 'high']).map(id => ({ id })),
        currentValue: browser.applied[groupId] ?? '',
        observedValue: browser.modelObserved[browser.applied.model ?? ''] ?? '',
      }
    },
    nativeOptionValue: (_agent: unknown, groupId: string) => browser.applied[groupId] ?? '',
  }
})

vi.mock('@playwright/test', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@playwright/test')>()
  return { ...actual, expect }
})

const reload = vi.fn(async () => {
  browser.events.push('reload')
})

const context = {
  page: {
    reload,
    locator: () => ({
      count: async () => browser.chipCount ?? (browser.modelLevels[browser.applied.model ?? ''] === null
        ? 0
        : 1),
    }),
  } as unknown as Page,
  modelScript: {} as never,
  provider: AgentProvider.CODEX,
  providerAgent: { provider: AgentProvider.CODEX, prefix: 'native-e2e' },
  leapmuxServer: { hubUrl: 'http://unused.invalid', adminToken: 'unused', workerId: 'unused' },
  workspaceId: 'workspace',
} satisfies ManagedNativeScenarioContext

beforeEach(() => {
  browser.events = []
  browser.answers = []
  browser.offered = []
  browser.applied = {}
  browser.mutable = true
  browser.modelLevels = {}
  browser.modelSettlements = {}
  browser.modelObserved = {}
  browser.workerStates = []
  browser.modelMenu = undefined
  browser.chipCount = undefined
  browser.agentReads = []
  reload.mockClear()
})

/** A prepare step that records its place among the page events. */
async function recordedPrepare(): Promise<void> {
  browser.events.push('prepare')
}

/** The events of the restore step that both option helpers end with. */
const RESTORED_LOW_EFFORT_EVENTS = [
  'reload',
  'hydrated',
  'chosen effort-low',
  'worker effort=low',
  'turn Reply once after restoring the selected native setting.',
]

describe('exerciseNativeOption', () => {
  // Before the agent runs, the Worker offers a read-only model group in place of the live one. A prepare step that
  // opens a settings menu on that catalog reads the wrong options, and an open menu keeps its list until it closes.
  it('waits for the live catalog before the prepare step, and again after it', async () => {
    await exerciseNativeOption(context, {
      groupId: 'effort',
      value: 'low',
      prepare: recordedPrepare,
      nativeProof: () => {},
    })
    expect(browser.events).toEqual([
      'hydrated',
      'prepare',
      'hydrated',
      'choose effort-low',
      'idle',
      'chosen effort-low',
      'turn Reply once with the selected native setting.',
      ...RESTORED_LOW_EFFORT_EVENTS,
    ])
  })

  it('waits for the live catalog once without a prepare step', async () => {
    await exerciseNativeOption(context, {
      groupId: 'effort',
      value: 'low',
      nativeProof: () => {},
    })
    expect(browser.events).toEqual([
      'hydrated',
      'choose effort-low',
      'idle',
      'chosen effort-low',
      'turn Reply once with the selected native setting.',
      ...RESTORED_LOW_EFFORT_EVENTS,
    ])
  })

  it('stops before any choice when the prepare step fails', async () => {
    await expect(exerciseNativeOption(context, {
      groupId: 'effort',
      value: 'low',
      prepare: async () => {
        browser.events.push('prepare')
        throw new Error('the prepare step found no proxy model')
      },
      nativeProof: () => {},
    })).rejects.toThrow('no proxy model')
    expect(browser.events).toEqual(['hydrated', 'prepare'])
  })

  it('refuses a group that the live catalog does not let the user change, before any choice', async () => {
    browser.mutable = false
    await expect(exerciseNativeOption(context, {
      groupId: 'effort',
      value: 'low',
      nativeProof: () => {},
    })).rejects.toThrow('the live catalog lets the user change effort')
    expect(browser.events).toEqual(['hydrated'])
  })

  it('gives the proof the request of each turn', async () => {
    const proofs: unknown[] = []
    await exerciseNativeOption(context, {
      groupId: 'effort',
      value: 'low',
      nativeProof: (request) => {
        proofs.push(request.stepIndex)
      },
    })
    expect(proofs).toEqual([0, 1])
  })
})

describe('exerciseModelSwitchKeepsOption', () => {
  it('waits for the live catalog before the prepare step, and again after it', async () => {
    await exerciseModelSwitchKeepsOption(context, {
      prepare: recordedPrepare,
      kept: { groupId: 'effort', value: 'low' },
      model: 'alt',
      nativeProof: () => {},
    })
    expect(browser.events).toEqual([
      'hydrated',
      'prepare',
      'hydrated',
      'choose effort-low',
      'idle',
      'chosen effort-low',
      'choose model-alt',
      'idle',
      'chosen model-alt',
      'chosen effort-low',
      'turn Reply once after the model switch.',
      ...RESTORED_LOW_EFFORT_EVENTS,
    ])
  })

  it('waits for the live catalog once without a prepare step', async () => {
    await exerciseModelSwitchKeepsOption(context, {
      kept: { groupId: 'effort', value: 'low' },
      model: 'alt',
      nativeProof: () => {},
    })
    expect(browser.events.slice(0, 2)).toEqual(['hydrated', 'choose effort-low'])
    expect(browser.events.filter(event => event === 'hydrated')).toHaveLength(2)
  })

  it('stops before any choice when the prepare step fails', async () => {
    await expect(exerciseModelSwitchKeepsOption(context, {
      prepare: async () => {
        browser.events.push('prepare')
        throw new Error('the prepare step chose no model')
      },
      kept: { groupId: 'effort', value: 'low' },
      model: 'alt',
      nativeProof: () => {},
    })).rejects.toThrow('chose no model')
    expect(browser.events).toEqual(['hydrated', 'prepare'])
  })
})

describe('exerciseNativeOptionSequence', () => {
  it('reaches each value through its own route, requires it as chosen, and proves its own turn', async () => {
    const proofs: string[] = []
    await exerciseNativeOptionSequence(context, {
      groupId: 'fastMode',
      steps: [
        { value: 'off', via: 'default' },
        { value: 'on', via: 'choose' },
        { value: 'on', via: 'reload' },
      ],
      nativeProof: (request, step, index) => {
        proofs.push(`${index} ${step.via} ${step.value} request ${request.stepIndex}`)
      },
    })
    expect(browser.events).toEqual([
      'hydrated',
      'chosen fastMode-off',
      'turn Reply once at fastMode step 0.',
      'choose fastMode-on',
      'idle',
      'chosen fastMode-on',
      'turn Reply once at fastMode step 1.',
      'reload',
      'hydrated',
      'chosen fastMode-on',
      'turn Reply once at fastMode step 2.',
    ])
    expect(proofs).toEqual(['0 default off request 0', '1 choose on request 1', '2 reload on request 2'])
  })

  it('gives each turn an answer that no other turn or sequence repeats', async () => {
    const steps = [
      { value: 'on', via: 'choose' as const },
      { value: 'on', via: 'reload' as const },
    ]
    await exerciseNativeOptionSequence(context, {
      groupId: 'swarmMode',
      steps,
      nativeProof: () => {},
    })
    await exerciseNativeOptionSequence(context, {
      groupId: 'swarmMode',
      steps,
      nativeProof: () => {},
    })
    expect(new Set(browser.answers).size).toBe(4)
  })

  it('stops at the first failed proof', async () => {
    await expect(exerciseNativeOptionSequence(context, {
      groupId: 'fastMode',
      steps: [
        { value: 'on', via: 'choose' },
        { value: 'off', via: 'choose' },
      ],
      nativeProof: () => {
        throw new Error('the native request states the wrong speed')
      },
    })).rejects.toThrow('the wrong speed')
    expect(browser.answers).toHaveLength(1)
  })

  it('refuses a sequence without a step', async () => {
    await expect(exerciseNativeOptionSequence(context, {
      groupId: 'fastMode',
      steps: [],
      nativeProof: () => {},
    })).rejects.toThrow('at least one step')
    expect(browser.events).toEqual([])
  })
})

describe('expectSettingsOptionsOffered', () => {
  it('accepts the stated values in any order', async () => {
    browser.offered = ['plan', 'build', 'edit', 'yolo']
    await expectSettingsOptionsOffered({} as Page, 'permissionMode', ['build', 'edit', 'plan', 'yolo'])
  })

  it('refuses a value that the menu adds', async () => {
    browser.offered = ['plan', 'build', 'auto']
    await expect(expectSettingsOptionsOffered({} as Page, 'permissionMode', ['plan', 'build'])).rejects.toThrow('permissionMode menu offers')
  })

  it('refuses a stated value that the menu lacks', async () => {
    browser.offered = ['plan']
    await expect(expectSettingsOptionsOffered({} as Page, 'permissionMode', ['plan', 'build'])).rejects.toThrow('permissionMode menu offers')
  })

  it('refuses an empty expectation', async () => {
    await expect(expectSettingsOptionsOffered({} as Page, 'permissionMode', [])).rejects.toThrow('at least one value')
  })
})

describe('exerciseNativePlanWithEffort', () => {
  it('answers the build turn and the Plan turn with different answers', async () => {
    const proofs: string[] = []
    await exerciseNativePlanWithEffort(context, {
      mode: { groupId: 'primaryAgent', value: 'plan' },
      effort: { groupId: 'effort', value: 'low' },
      restore: 'effort',
      nativeBuildProof: () => {
        proofs.push('build')
      },
      nativePlanProof: () => {
        proofs.push('plan')
      },
    })
    expect(proofs).toEqual(['build', 'plan', 'plan'])
    expect(new Set(browser.answers).size).toBe(browser.answers.length)
    expect(browser.answers).toHaveLength(3)
    expect(browser.events).toContain('worker effort=low')
    expect(browser.agentReads).toEqual([])
  })

  it('waits for the capture after the mode settles and before the first Plan turn', async () => {
    browser.applied = { primaryAgent: 'build', effort: 'medium' }
    let releaseCapture!: () => void
    const captureWait = new Promise<void>((resolve) => {
      releaseCapture = resolve
    })
    let markCaptureStarted!: () => void
    const captureStarted = new Promise<void>((resolve) => {
      markCaptureStarted = resolve
    })
    const run = exerciseNativePlanWithEffort(context, {
      mode: { groupId: 'primaryAgent', value: 'plan' },
      effort: { groupId: 'effort', value: 'low' },
      restore: 'mode',
      nativeBuildProof: () => {},
      nativePlanProof: () => {},
      afterModeSelected: async (ownerBefore) => {
        expect(ownerBefore.id).toBe('agent')
        expect(ownerBefore.optionGroups).toEqual([
          { id: 'primaryAgent', currentValue: 'build' },
          { id: 'effort', currentValue: 'medium' },
        ])
        browser.events.push('capture started')
        markCaptureStarted()
        await captureWait
        browser.events.push('capture completed')
      },
    })
    await captureStarted
    expect(browser.events).toEqual([
      'turn Reply once before the native Plan settings change.',
      'choose effort-low',
      'choose primaryAgent-plan',
      'idle',
      'chosen effort-low',
      'chosen primaryAgent-plan',
      'capture started',
    ])
    expect(browser.answers).toHaveLength(1)
    expect(browser.agentReads).toEqual([
      { primaryAgent: 'build', effort: 'medium' },
    ])
    releaseCapture()
    await run
    expect(browser.events.slice(6, 9)).toEqual([
      'capture started',
      'capture completed',
      'turn Reply once after the native Plan settings change.',
    ])
    expect(browser.answers).toHaveLength(3)
  })

  it('stops before the Plan turn and reload when the capture fails', async () => {
    const failure = new Error('The native mode notice is absent.')
    await expect(exerciseNativePlanWithEffort(context, {
      mode: { groupId: 'primaryAgent', value: 'plan' },
      effort: { groupId: 'effort', value: 'low' },
      restore: 'mode',
      nativeBuildProof: () => {},
      nativePlanProof: () => {},
      afterModeSelected: () => { throw failure },
    })).rejects.toBe(failure)
    expect(browser.events).toEqual([
      'turn Reply once before the native Plan settings change.',
      'choose effort-low',
      'choose primaryAgent-plan',
      'idle',
      'chosen effort-low',
      'chosen primaryAgent-plan',
    ])
    expect(browser.answers).toHaveLength(1)
  })
})

describe('expectEffortHiddenForModel', () => {
  it('requires the Worker model and the absent effort group before the menu and chip checks', async () => {
    browser.modelLevels.plain = null
    await expectEffortHiddenForModel(context, { model: 'plain', effortGroupId: 'effort' })
    expect(browser.workerStates).toEqual([
      { model: 'plain' },
    ])
    expect(browser.events).toEqual([
      'choose model-plain',
      'idle',
      'chosen model-plain',
      'plus',
      'close',
    ])
  })

  it('rejects a Worker catalog that still offers an effort', async () => {
    browser.modelLevels.plain = ['off']
    await expect(expectEffortHiddenForModel(context, { model: 'plain', effortGroupId: 'effort' })).rejects.toThrow('offers no effort level')
    expect(browser.events).not.toContain('plus')
  })

  it('rejects a remaining effort chip even when the native group and submenu are absent', async () => {
    browser.modelLevels.plain = null
    browser.chipCount = 1
    await expect(expectEffortHiddenForModel(context, { model: 'plain', effortGroupId: 'effort' })).rejects.toThrow('expected 1 to be +0')
  })
})

describe('exerciseEffortModelRoundTrip', () => {
  const options = {
    effortGroupId: 'effort',
    model: 'start',
    chosen: 'high',
    via: 'plain',
    viaEfforts: 'hidden',
    settled: 'off',
    nativeProof: vi.fn(),
  } as const

  it('compares the restored menu and proves the settled level in the next native request', async () => {
    browser.modelLevels = {
      start: ['high', 'low', 'off'],
      plain: null,
    }
    browser.modelSettlements.plain = 'off'
    const proof = vi.fn()
    await exerciseEffortModelRoundTrip(context, { ...options, nativeProof: proof })
    expect(browser.workerStates).toContainEqual({ model: 'plain', effort: 'off' })
    expect(browser.applied).toEqual({ model: 'start', effort: 'off' })
    expect(browser.events).toContain('chosen effort-off')
    expect(browser.events).not.toContain('none chosen effort')
    expect(browser.events.filter(event => event.startsWith('chip '))).toEqual([])
    expect(proof).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ stepIndex: 0 }))
    expect(browser.answers).toHaveLength(1)
  })

  it('checks the exact ladder of an intermediate model whose effort control remains', async () => {
    browser.modelLevels = {
      start: ['high', 'low', 'off'],
      plain: ['low', 'off'],
    }
    browser.modelSettlements.plain = 'off'
    await exerciseEffortModelRoundTrip(context, {
      ...options,
      viaEfforts: ['off', 'low'],
    })
    expect(browser.events).not.toContain('plus')
    expect(browser.applied.effort).toBe('off')
  })

  it('rejects a menu that disagrees with the Worker before it starts the trip', async () => {
    browser.modelLevels.start = ['high', 'low']
    browser.modelMenu = ['high']
    await expect(exerciseEffortModelRoundTrip(context, options)).rejects.toThrow('effort menu of start')
    expect(browser.events).not.toContain('choose model-plain')
    expect(browser.answers).toEqual([])
  })

  it('rejects an intermediate ladder that differs from the required levels', async () => {
    browser.modelLevels = {
      start: ['high', 'off'],
      plain: ['high', 'off'],
    }
    await expect(exerciseEffortModelRoundTrip(context, {
      ...options,
      viaEfforts: ['off'],
    })).rejects.toThrow('levels of plain')
    expect(browser.answers).toEqual([])
  })

  it('rejects a trip whose second model is the first model', async () => {
    await expect(exerciseEffortModelRoundTrip(context, { ...options, via: 'start' })).rejects.toThrow('second model')
    expect(browser.events).toEqual([])
  })

  it('rejects a second model that offers the chosen level', async () => {
    await expect(exerciseEffortModelRoundTrip(context, {
      ...options,
      viaEfforts: ['high', 'off'],
    })).rejects.toThrow('lack the chosen level high')
    expect(browser.events).toEqual([])
  })

  it('rejects an empty selection before any step', async () => {
    await expect(exerciseEffortModelRoundTrip(context, { ...options, settled: '' })).rejects.toThrow('State an effort that nobody chose as { observed }')
    expect(browser.events).toEqual([])
  })

  describe('with an observed outcome', () => {
    beforeEach(() => {
      browser.modelLevels = {
        start: ['high', 'low', 'off'],
        plain: null,
      }
      // The trip drops the chosen level, so the first model returns with no current value.
      browser.modelSettlements = { plain: '', start: '' }
      browser.modelObserved = { start: 'low' }
    })

    it('proves no selection, the observed level, the chip, and the next native request', async () => {
      const proof = vi.fn()
      await exerciseEffortModelRoundTrip(context, {
        ...options,
        settled: { observed: 'low', chip: 'Low (configured)' },
        nativeProof: proof,
      })
      expect(browser.applied).toEqual({ model: 'start', effort: '' })
      expect(browser.events).toContain('none chosen effort')
      expect(browser.events).toContain('chip Low (configured)')
      expect(browser.events.filter(event => event.startsWith('chosen effort-'))).toEqual(['chosen effort-high'])
      const turn = browser.events.indexOf('turn Reply once after the model round trip.')
      expect(browser.events.slice(turn - 2, turn), 'the menu and the chip checks come before the next turn').toEqual(['none chosen effort', 'chip Low (configured)'])
      expect(proof).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ stepIndex: 0 }))
    })

    it('accepts regular expressions for observed effort and chip text', async () => {
      await exerciseEffortModelRoundTrip(context, {
        ...options,
        settled: { observed: /^(?:low|high)$/, chip: /^(?:Low|High) \(configured\)$/ },
      })
      expect(browser.events).toContain('none chosen effort')
      expect(browser.events).toContain('chip /^(?:Low|High) \\(configured\\)$/')
    })

    it('checks no chip for a provider whose chip cannot name the level', async () => {
      await exerciseEffortModelRoundTrip(context, {
        ...options,
        settled: { observed: 'low' },
      })
      expect(browser.events).toContain('none chosen effort')
      expect(browser.events.some(event => event.startsWith('chip '))).toBe(false)
    })

    it('rejects a trip that leaves a selection', async () => {
      browser.modelSettlements.start = 'off'
      await expect(exerciseEffortModelRoundTrip(context, {
        ...options,
        settled: { observed: 'low' },
      }))
        .rejects
        .toThrow('the Worker stores no effort that nobody chose')
      expect(browser.answers).toEqual([])
    })

    it('rejects an observed level that differs from the expected level', async () => {
      await expect(exerciseEffortModelRoundTrip(context, {
        ...options,
        settled: { observed: 'high' },
      }))
        .rejects
        .toThrow('the Worker observes the effort level that runs')
      expect(browser.answers).toEqual([])
    })

    it('rejects an empty observed level before any step', async () => {
      await expect(exerciseEffortModelRoundTrip(context, {
        ...options,
        settled: { observed: '' },
      })).rejects.toThrow('needs the level that the agent runs')
      expect(browser.events).toEqual([])
    })
  })
})

describe('waitForUnsetEffort', () => {
  beforeEach(() => {
    browser.applied = { model: 'start' }
    browser.modelLevels.start = ['high', 'low', 'off']
  })

  it('returns the agent once the Worker stores no effort and observes the stated level', async () => {
    browser.modelObserved.start = 'low'
    await expect(waitForUnsetEffort(context, 'low')).resolves.toMatchObject({ id: 'agent' })
    expect(browser.workerStates).toEqual([
      { model: 'start' },
    ])
  })

  it('matches the observed level against a RegExp', async () => {
    browser.modelObserved.start = 'high'
    await expect(waitForUnsetEffort(context, /^(?:low|high)$/)).resolves.toMatchObject({ id: 'agent' })
    await expect(waitForUnsetEffort(context, /^low$/)).rejects.toThrow('the Worker observes the effort level that runs')
  })

  it('requires the absence of an observed level for an empty string', async () => {
    await expect(waitForUnsetEffort(context, '')).resolves.toMatchObject({ id: 'agent' })
    browser.modelObserved.start = 'low'
    await expect(waitForUnsetEffort(context, '')).rejects.toThrow('the Worker observes the effort level that runs')
  })

  it('rejects a stored effort, also beside the stated observed level', async () => {
    browser.applied.effort = 'low'
    browser.modelObserved.start = 'low'
    await expect(waitForUnsetEffort(context, 'low')).rejects.toThrow('the Worker stores no effort that nobody chose')
  })

  it('rejects a catalog without the effort group, also for an empty string', async () => {
    browser.modelLevels.start = null
    await expect(waitForUnsetEffort(context, '')).rejects.toThrow('has no effort group')
  })

  it('reads the effort group that the provider gives', async () => {
    browser.modelObserved.start = 'high'
    await expect(waitForUnsetEffort(context, 'high', 'effortLevel')).resolves.toMatchObject({ id: 'agent' })
    browser.applied.effortLevel = 'high'
    await expect(waitForUnsetEffort(context, 'high', 'effortLevel')).rejects.toThrow('the Worker stores no effortLevel that nobody chose')
  })
})
