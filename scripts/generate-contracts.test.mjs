// `task test-scripts` runs these tests for generate-contracts.mjs.
//
// Pure checks and emitters make each failure testable without staging or buf.
// Three areas carry risk:
//   - Incorrect arithmetic silently changes each derived wire limit.
//   - An incorrect name table can make one side omit a shared constant.
//   - Non-deterministic output defeats publication that preserves modification
//     times. Vite then refreshes after each `task generate` command.
// `generate()` uses the real contracts directory in its integration test.
// validate-json.test.mjs tests its rule table against the real tree too.

import { execFileSync, spawnSync } from 'node:child_process'
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

import {
  bufDescriptor,
  checkArtifactKinds,
  checkAutomations,
  checkBackgroundTaskRoles,
  checkBrowserActivity,
  checkBrowserFiles,
  checkBrowserViewport,
  checkChatHistory,
  checkDesignTokens,
  checkDesktop,
  checkExternalApps,
  checkFileRead,
  checkGenerationTrace,
  checkHeaders,
  checkListen,
  checkMemory,
  checkMentions,
  checkPagination,
  checkProviderProtocol,
  checkProviderProtocolDependencies,
  checkProviders,
  checkProviderStructs,
  checkRetry,
  checkScopes,
  checkSessionInfo,
  checkSideChat,
  checkTabClose,
  checkTabNames,
  checkTerminal,
  checkTheme,
  checkTrustedLinks,
  checkTrustedProxies,
  checkUserSettings,
  checkValidate,
  checkWire,
  checkWordSlugs,
  checkWorkerAppearance,
  checkWorkerVocab,
  ContractError,
  deriveWire,
  DESKTOP_GO_BEHAVIOR_NAMES,
  DESKTOP_RS_BEHAVIOR_NAMES,
  DESKTOP_RS_MACOS_ONLY_EVENTS,
  DESKTOP_TS_BEHAVIOR_NAMES,
  emitGoArtifactKinds,
  emitGoArtifacts,
  emitGoAutomations,
  emitGoBackgroundTaskRoles,
  emitGoBrowserActivity,
  emitGoBrowserFiles,
  emitGoBrowserViewport,
  emitGoChatHistory,
  emitGoDesignTokens,
  emitGoDesktop,
  emitGoExternalApps,
  emitGoFileRead,
  emitGoGenerationTrace,
  emitGoHeaders,
  emitGoListen,
  emitGoMemory,
  emitGoMentions,
  emitGoPagination,
  emitGoProviderProtocol,
  emitGoProviders,
  emitGoRetry,
  emitGoSessionInfo,
  emitGoSideChat,
  emitGoTabClose,
  emitGoTerminal,
  emitGoTheme,
  emitGoTrustedLinks,
  emitGoTrustedProxies,
  emitGoValidate,
  emitGoWire,
  emitGoWorkerVocab,
  emitRsDesktop,
  emitTsArtifactKinds,
  emitTsArtifacts,
  emitTsAutomations,
  emitTsBackgroundTaskRoles,
  emitTsBrowserActivity,
  emitTsBrowserFiles,
  emitTsBrowserViewport,
  emitTsChatHistory,
  emitTsDesignTokens,
  emitTsDesktop,
  emitTsExternalApps,
  emitTsFileRead,
  emitTsGenerationTrace,
  emitTsHeaders,
  emitTsListen,
  emitTsMemory,
  emitTsMentions,
  emitTsPagination,
  emitTsProviderFrameKinds,
  emitTsProviderProtocol,
  emitTsProviders,
  emitTsRetry,
  emitTsSessionInfo,
  emitTsSideChat,
  emitTsTabClose,
  emitTsTerminal,
  emitTsTheme,
  emitTsTrustedLinks,
  emitTsTrustedProxies,
  emitTsValidate,
  emitTsWire,
  emitTsWorkerVocab,
  enumValues,
  generate,
  HEADERS_GO_NAMES,
  HEADERS_TS_NAMES,
  nameStripClass,
  PROVIDER_PROTOCOLS,
  RETRY_GO_NAMES,
  RETRY_TS_NAMES,
  SESSION_INFO_TABLES,
  unreadKeys,
  usernameConstName,
  WIRE_GO_NAMES,
  WIRE_TS_NAMES,
} from './generate-contracts.mjs'
import { buildAjv } from './validate-json.mjs'

const ROOT = resolve(import.meta.dirname, '..')

function contractScratchDirectory(prefix) {
  const directory = join(ROOT, '.tmp')
  mkdirSync(directory, { recursive: true })
  return mkdtempSync(join(directory, prefix))
}

/** Build one buf descriptor for the suite. The descriptor and ROOT stay unchanged. */
const DESCRIPTOR = bufDescriptor(ROOT)
const { providerGroups } = JSON.parse(readFileSync(join(ROOT, 'frontend/tests/e2e/feature-matrix/checklist.json'), 'utf8'))

/**
 * The gofmt of the Go toolchain that builds the backend. `go env GOROOT` finds it
 * when PATH holds a `go` shim alone, and it follows the toolchain that
 * backend/go.mod selects.
 */
function gofmtCommand() {
  const goroot = execFileSync('go', ['env', 'GOROOT'], {
    cwd: join(ROOT, 'backend'),
    encoding: 'utf8',
  }).trim()
  const program = process.platform === 'win32'
    ? 'gofmt.exe'
    : 'gofmt'
  return join(goroot, 'bin', program)
}

const readContract = name => JSON.parse(readFileSync(join(ROOT, 'contracts', `${name}.json`), 'utf8'))

function museTodoContract() {
  const contract = readContract('muse-protocol')
  contract.methods.TodoListChanged = 'session/todoListChanged'
  contract.todoStatuses = {
    Pending: 'pending',
    InProgress: 'inProgress',
    Completed: 'completed',
    Cancelled: 'cancelled',
  }
  return contract
}

const WIRE = readContract('wire')
const HEADERS = readContract('headers')
const RETRY = readContract('retry')
const CHAT_HISTORY = readContract('chat-history')
const PAGINATION = readContract('pagination')
const FILE_READ = readContract('file-read')
const SIDE_CHAT = readContract('side-chat')
const BROWSER_FILES = readContract('browser-files')
const TERMINAL = readContract('terminal')
const TAB_CLOSE = readContract('tab-close')
const TRUSTED_LINKS = readContract('trusted-links')
const TRUSTED_PROXIES = readContract('trusted-proxies')
const USER_SETTINGS = readContract('user-settings')
const DESKTOP_FOR_SETTINGS = readContract('desktop')

function expectContractError(fn, fragment) {
  try {
    fn()
  }
  catch (err) {
    expect(err).toBeInstanceOf(ContractError)
    expect(err.message).toContain(fragment)
    return
  }
  throw new Error(`expected a ContractError mentioning ${JSON.stringify(fragment)}`)
}

describe('deriveWire', () => {
  it('computes the chunk, reassembly, and ceiling derivations', () => {
    const d = deriveWire(WIRE)
    expect(d.maxFramePlaintextBytes).toBe(65535 - 16)
    expect(d.maxPlaintextPerChunkBytes).toBe(65535 - 16 - 8)
    expect(d.maxReassembledMessageSizeBytes).toBe(WIRE.maxMessageSizeBytes + WIRE.innerEnvelopeHeadroomBytes)
    expect(d.sessionKeyHardCeilingMs).toBe(WIRE.sessionKey.maxAgeMs + WIRE.sessionKey.hardCeilingOverrunMs)
  })

  it('matches the values both sides shipped before contracts existed', () => {
    // Freeze the values from the Go and TypeScript sources before the contract. The
    // chunk is 8 bytes shorter, because each frame also holds its correlation id.
    // A migration that changes one value must also update this assertion.
    const d = deriveWire(WIRE)
    expect(d.maxFramePlaintextBytes).toBe(65519)
    expect(d.maxPlaintextPerChunkBytes).toBe(65511)
    expect(d.maxReassembledMessageSizeBytes).toBe(16842752)
    expect(d.sessionKeyHardCeilingMs).toBe(4200000)
  })
})

describe('checkWire', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkWire(WIRE)).not.toThrow()
  })

  it('rejects zero checkout capacity and invalid layout query keys', () => {
    expectContractError(() => checkWire({ ...WIRE, maxCheckoutRootPaths: 0 }), 'maxCheckoutRootPaths')
    const queryParams = { ...WIRE.ws.queryParams, layoutSync: 'invalid-key' }
    expectContractError(() => checkWire({ ...WIRE, ws: { ...WIRE.ws, queryParams } }), 'layoutSync')
  })

  it('rejects a tag size that consumes the whole ciphertext', () => {
    expectContractError(
      () => checkWire({ ...WIRE, noiseAeadTagSizeBytes: WIRE.maxCiphertextForChunkBytes }),
      'must stay positive',
    )
  })

  it('rejects a message budget smaller than one chunk', () => {
    expectContractError(
      () => checkWire({ ...WIRE, maxMessageSizeBytes: 1 }),
      'at least one chunk',
    )
  })

  it('rejects a configurable ceiling below the default message size', () => {
    expectContractError(
      () => checkWire({ ...WIRE, maxConfigurableMessageSizeBytes: WIRE.maxMessageSizeBytes - 1 }),
      '>= maxMessageSizeBytes',
    )
  })

  it('rejects a rekey interval longer than the key lifetime', () => {
    expectContractError(
      () => checkWire({
        ...WIRE,
        sessionKey: { ...WIRE.sessionKey, minRekeyIntervalMs: WIRE.sessionKey.maxAgeMs + 1 },
      }),
      '<= sessionKey.maxAgeMs',
    )
  })

  it('rejects a framing width other than the uint32 both framers write', () => {
    expectContractError(
      () => checkWire({
        ...WIRE,
        framing: { ...WIRE.framing, lengthPrefixBytes: 8 },
      }),
      'must be 4',
    )
  })

  it('rejects a correlation id other than the uint64 both ends write', () => {
    expectContractError(
      () => checkWire({
        ...WIRE,
        framing: { ...WIRE.framing, correlationIdBytes: 4 },
      }),
      'must be 8',
    )
  })

  it('rejects a name-table key flattenWire does not provide', () => {
    // A table key that is absent from the flat object emits `undefined`.
    // The coverage check returns a ContractError that identifies the key.
    expectContractError(
      () => checkWire({ ...WIRE, maxIncompleteChunked: undefined }),
      'name table',
    )
  })

  it('rejects a hard nonce limit at or below the soft limit', () => {
    // The soft trigger must run before the wrap limit. Otherwise, the session
    // rekeys after it passes the refusal point.
    expectContractError(
      () => checkWire({
        ...WIRE,
        noise: { softNonceLimit: WIRE.noise.softNonceLimit, hardNonceLimit: WIRE.noise.softNonceLimit },
      }),
      '< noise.hardNonceLimit',
    )
    expectContractError(
      () => checkWire({
        ...WIRE,
        noise: { ...WIRE.noise, hardNonceLimit: 2 ** 32 },
      }),
      'uint32 nonce space',
    )
  })

  it.each([
    [
      { p521PrivateKeySizeBytes: undefined },
      'P-521 scalar and shared x-coordinate',
    ],
    [
      { p521SharedSecretSizeBytes: 32 },
      'P-521 scalar and shared x-coordinate',
    ],
    [
      { p521PublicKeySizeBytes: 67 },
      'noise.p521PublicKeySizeBytes',
    ],
    [
      { handshakeModeSizeBytes: 2 },
      'noise.handshakeModeSizeBytes',
    ],
    [
      { postQuantumProtocolName: 'Noise_NK_25519_ChaChaPoly_BLAKE2b' },
      'noise.postQuantumProtocolName',
    ],
  ])('refuses invalid or missing cryptography fields %j', (noise, expected) => {
    expectContractError(() => checkWire({
      ...WIRE,
      noise: {
        ...WIRE.noise,
        ...noise,
      },
    }), expected)
  })

  it('rejects equal handshake labels', () => {
    expectContractError(
      () => checkWire({
        ...WIRE,
        noise: { ...WIRE.noise, handshakeSignatureLabel: WIRE.noise.handshakeContextLabel },
      }),
      'noise domain labels must be present and distinct',
    )
  })
})

describe('checkHeaders / checkRetry', () => {
  it('accepts the shipped contracts', () => {
    expect(() => checkHeaders(HEADERS)).not.toThrow()
    expect(() => checkRetry(RETRY)).not.toThrow()
  })

  it('rejects an un-namespaced header', () => {
    expectContractError(
      () => checkHeaders({ ...HEADERS, elevationRequired: 'X-Elevation' }),
      'Leapmux-Namespaced-Header',
    )
  })

  it('rejects a header with no name-table entry instead of emitting nothing', () => {
    // The emitters iterate the name tables. A JSON key without an entry would
    // pass the checks but reach neither output.
    expectContractError(
      () => checkHeaders({ ...HEADERS, elevationFoo: 'Leapmux-Elevation-Foo' }),
      'has no HEADERS_GO_NAMES entry',
    )
  })

  it('rejects a contract with no session cookies', () => {
    const { sessionCookies: _, ...withoutCookies } = HEADERS
    expectContractError(() => checkHeaders(withoutCookies), 'sessionCookies must be an object')
  })

  it('rejects a session cookie with no name-table entry instead of emitting nothing', () => {
    expectContractError(
      () => checkHeaders({
        ...HEADERS,
        sessionCookies: { ...HEADERS.sessionCookies, legacy: 'old-session' },
      }),
      'has no SESSION_COOKIE_GO_NAMES entry',
    )
  })

  it('rejects a secure cookie that is not the __Host- form of the plain name', () => {
    for (const secure of ['__Host-other-session', '__Secure-leapmux-session', 'leapmux-session']) {
      expectContractError(
        () => checkHeaders({
          ...HEADERS,
          sessionCookies: { ...HEADERS.sessionCookies, secure },
        }),
        'sessionCookies.secure must be "__Host-" plus sessionCookies.plain',
      )
    }
  })

  it('rejects jitter at or above 1 on any policy', () => {
    expectContractError(
      () => checkRetry({
        policies: {
          eventsRejection: {
            initialMs: 1,
            maxMs: 2,
            multiplier: 2,
            jitterFactor: 1,
            maxAttempts: 1,
          },
        },
      }),
      'jitterFactor',
    )
  })

  it('rejects a ceiling below the initial delay', () => {
    expectContractError(
      () => checkRetry({
        policies: {
          eventsRejection: {
            initialMs: 5,
            maxMs: 2,
            multiplier: 2,
            jitterFactor: 0,
            maxAttempts: 1,
          },
        },
      }),
      '>= initialMs',
    )
  })

  it('rejects a policy with no name-table entry instead of emitting "undefined"', () => {
    // An unknown policy would emit `undefinedInitial` in Go and `undefined` in
    // TypeScript. Both outputs compile. The bijection makes generation fail.
    expectContractError(
      () => checkRetry({
        policies: {
          connect: {
            initialMs: 1,
            maxMs: 2,
            multiplier: 2,
            jitterFactor: 0,
            maxAttempts: 1,
          },
        },
      }),
      'has no RETRY_GO_NAMES entry',
    )
  })

  it('rejects a name-table entry with no policy', () => {
    expectContractError(
      () => checkRetry({ policies: {} }),
      'matches no policies key',
    )
  })
})

describe('checkPagination', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkPagination(PAGINATION)).not.toThrow()
  })

  it('rejects a non-positive default page limit', () => {
    expectContractError(
      () => checkPagination({ ...PAGINATION, defaultPageLimit: 0 }),
      'defaultPageLimit must be a positive safe integer',
    )
    expectContractError(
      () => checkPagination({ ...PAGINATION, defaultPageLimit: -1 }),
      'defaultPageLimit must be a positive safe integer',
    )
  })

  it('rejects a maximum below the default', () => {
    expectContractError(
      () => checkPagination({ ...PAGINATION, maxPageLimit: PAGINATION.defaultPageLimit - 1 }),
      'maxPageLimit must be >= defaultPageLimit',
    )
  })

  it('accepts a maximum equal to the default', () => {
    expect(() => checkPagination({ ...PAGINATION, maxPageLimit: PAGINATION.defaultPageLimit })).not.toThrow()
  })

  it('rejects a maximum that PageRequest.limit, an int32, cannot carry', () => {
    expectContractError(
      () => checkPagination({ ...PAGINATION, maxPageLimit: 2 ** 31 }),
      'PageRequest.limit is an int32',
    )
    expect(() => checkPagination({ ...PAGINATION, maxPageLimit: 2 ** 31 - 1 })).not.toThrow()
  })

  it('rejects fractional limits', () => {
    expectContractError(
      () => checkPagination({ ...PAGINATION, defaultPageLimit: 1.5 }),
      'defaultPageLimit must be a positive safe integer',
    )
    expectContractError(
      () => checkPagination({ ...PAGINATION, maxPageLimit: 500.5 }),
      'maxPageLimit must be a safe integer',
    )
  })
})

describe('checkTerminal', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkTerminal(TERMINAL)).not.toThrow()
  })

  it('accepts a scrollback of zero lines, which keeps no line above the screen', () => {
    expect(() => checkTerminal({ ...TERMINAL, scrollbackLines: 0 })).not.toThrow()
  })

  it('rejects a negative, fractional, unsafe or non-numeric scrollback', () => {
    const invalid = [
      -1,
      1.5,
      2 ** 53,
      '1000',
      null,
      undefined,
    ]
    for (const scrollbackLines of invalid) {
      expectContractError(
        () => checkTerminal({ ...TERMINAL, scrollbackLines }),
        'scrollbackLines must be a non-negative safe integer',
      )
    }
  })
})

describe('checkBrowserFiles', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkBrowserFiles(BROWSER_FILES, WIRE)).not.toThrow()
  })

  it('rejects a limit that is not a positive safe integer', () => {
    for (const value of [0, -1, 1.5, 2 ** 53, undefined, '8']) {
      expectContractError(
        () => checkBrowserFiles({ ...BROWSER_FILES, providedFilesMax: value }, WIRE),
        'providedFilesMax must be a positive safe integer',
      )
      expectContractError(
        () => checkBrowserFiles({ ...BROWSER_FILES, providedBytesMax: value }, WIRE),
        'providedBytesMax must be a positive safe integer',
      )
    }
  })

  it('rejects a byte limit that is no whole number of MiB', () => {
    expectContractError(
      () => checkBrowserFiles({ ...BROWSER_FILES, providedBytesMax: BROWSER_FILES.providedBytesMax - 1 }, WIRE),
      'providedBytesMax must be a whole number of MiB',
    )
  })

  it('rejects a byte limit that leaves no room for the envelope in the default payload budget', () => {
    const room = WIRE.maxMessageSizeBytes - (1 << 20)
    expect(() => checkBrowserFiles({ ...BROWSER_FILES, providedBytesMax: room }, WIRE)).not.toThrow()
    expectContractError(
      () => checkBrowserFiles({ ...BROWSER_FILES, providedBytesMax: room + (1 << 20) }, WIRE),
      'providedBytesMax must leave 1048576 bytes of maxMessageSizeBytes in wire.json',
    )
  })
})

describe('checkMemory', () => {
  const MEMORY = readContract('memory')
  const PROVIDERS = readContract('providers')
  const agentEnum = enumValues(DESCRIPTOR, 'leapmux/v1/agent.proto', 'AgentProvider')
  const check = memory => checkMemory(memory, agentEnum, PROVIDERS, WIRE)
  const withLimits = limits => ({ ...MEMORY, limits: { ...MEMORY.limits, ...limits } })

  it('accepts the shipped contract', () => {
    expect(() => check(MEMORY)).not.toThrow()
  })

  it('rejects a limit that is no positive integer', () => {
    for (const value of [0, -1, 1.5, 2 ** 53, '200', null]) {
      for (const key of Object.keys(MEMORY.limits))
        expectContractError(() => check(withLimits({ [key]: value })), `limits.${key} must be a positive safe integer`)
    }
  })

  it('rejects limits that contradict each other', () => {
    expectContractError(() => check(withLimits({ startEntriesMinBytes: MEMORY.limits.startTextMaxBytes })), 'startEntriesMinBytes must be less than startTextMaxBytes')
    const entry = MEMORY.limits.entryTitleMaxBytes + MEMORY.limits.entryTextMaxBytes
    expectContractError(() => check(withLimits({ updateBlockMaxBytes: entry })), 'limits.updateBlockMaxBytes must hold one entry')
    expect(() => check(withLimits({ updateBlockMaxBytes: entry + 1 }))).not.toThrow()
    expectContractError(() => check(withLimits({ entrySummaryMaxBytes: MEMORY.limits.entryInlineMaxBytes })), 'limits.entrySummaryMaxBytes must be less than entryInlineMaxBytes')
    expectContractError(() => check(withLimits({ entryInlineMaxBytes: MEMORY.limits.entryTextMaxBytes })), 'limits.entryInlineMaxBytes must be less than entryTextMaxBytes')
    expectContractError(() => check(withLimits({ importFileMaxBytes: WIRE.maxMessageSizeBytes })), 'limits.importFileMaxBytes must leave')
  })

  it('rejects a program that is unknown, listed twice, or without a label', () => {
    for (const list of ['ownMemoryPrograms', 'importPrograms']) {
      expectContractError(() => check({ ...MEMORY, [list]: [] }), `${list} must hold at least one program`)
      expectContractError(() => check({ ...MEMORY, [list]: ['AGENT_PROVIDER_CODEX', 'AGENT_PROVIDER_CODEX'] }), `${list} holds one program twice`)
      for (const name of ['AGENT_PROVIDER_UNSPECIFIED', 'AGENT_PROVIDER_ABSENT'])
        expectContractError(() => check({ ...MEMORY, [list]: [name] }), `${list} holds ${name}, which is no AgentProvider value of an agent`)
    }
    const { AGENT_PROVIDER_CODEX: _codex, ...others } = PROVIDERS.providers
    expectContractError(() => checkMemory(MEMORY, agentEnum, { ...PROVIDERS, providers: others }, WIRE), 'holds AGENT_PROVIDER_CODEX, which has no label')
  })

  it('rejects a text at the switch without exactly one place for the programs', () => {
    for (const switchText of ['No programs.', '{programs} and {programs}'])
      expectContractError(() => check({ ...MEMORY, switchText }), 'switchText must hold {programs} exactly once')
  })

  it('emits the limits, the lists and the texts for both languages', () => {
    const go = emitGoMemory(MEMORY, PROVIDERS)
    const ts = emitTsMemory(MEMORY, PROVIDERS)
    expect(go).toMatch(/MemoryLimitsEntryTextMaxBytes +=\s4096\n/)
    expect(ts).toContain('  entryTextMaxBytes: 4096,\n')
    expect(go).toContain('leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE,\n}')
    expect(ts).toContain('AgentProvider.MUSE_CODE,\n]')
    const text = 'While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux.'
    expect(go).toContain(text)
    expect(ts).toContain(text)
    expect(go).toContain('const MemoryNoImportPrograms = ""\n')
    expect(ts).toContain('export const MEMORY_NO_IMPORT_PROGRAMS: string = ""\n')
  })

  it('emits the no-import label when an own-memory program has no import', () => {
    const memory = { ...MEMORY, ownMemoryPrograms: [...MEMORY.ownMemoryPrograms, 'AGENT_PROVIDER_GITHUB_COPILOT'] }
    expect(emitGoMemory(memory, PROVIDERS)).toContain('const MemoryNoImportPrograms = "GitHub Copilot"\n')
    expect(emitTsMemory(memory, PROVIDERS)).toContain('export const MEMORY_NO_IMPORT_PROGRAMS: string = "GitHub Copilot"\n')
  })
})

describe('checkAutomations', () => {
  const AUTOMATIONS = readContract('automations')
  const within = (group, values) => ({ ...AUTOMATIONS, [group]: { ...AUTOMATIONS[group], ...values } })

  it('accepts the shipped contract', () => {
    expect(() => checkAutomations(AUTOMATIONS)).not.toThrow()
  })

  it('rejects a number that is no positive integer, also in a group', () => {
    for (const value of [0, -1, 1.5, 2 ** 53]) {
      expectContractError(() => checkAutomations({ ...AUTOMATIONS, eventsMax: value }), 'eventsMax must be a safe integer of at least 1')
      expectContractError(() => checkAutomations(within('check', { timeoutSeconds: value })), 'check.timeoutSeconds must be a safe integer of at least 1')
    }
  })

  it('rejects a default outside of its limits', () => {
    const { run, keepRuns, check } = AUTOMATIONS
    for (const defaultMs of [run.minMs - 1, run.maxMs + 1])
      expectContractError(() => checkAutomations(within('run', { defaultMs })), 'run.defaultMs must lie between minMs and maxMs')
    expectContractError(() => checkAutomations(within('keepRuns', { min: keepRuns.default + 1 })), 'keepRuns.default must lie between min and max')
    for (const defaultIntervalSeconds of [check.minIntervalSeconds - 1, check.maxIntervalSeconds + 1])
      expectContractError(() => checkAutomations(within('check', { defaultIntervalSeconds })), 'check.defaultIntervalSeconds must lie between')
  })

  it('rejects limits that contradict each other', () => {
    const { check, run } = AUTOMATIONS
    expectContractError(() => checkAutomations({ ...AUTOMATIONS, commandStartBytes: check.commandMaxBytes + 1 }), 'commandStartBytes must be at most')
    for (const key of ['settleSeconds', 'limitStepMaxSeconds'])
      expectContractError(() => checkAutomations({ ...AUTOMATIONS, [key]: run.minMs / 1000 }), 'settleSeconds and limitStepMaxSeconds must be shorter than run.minMs')
    expectContractError(() => checkAutomations({ ...AUTOMATIONS, shellsWithoutMissingProgram: ['nu', 'nu'] }), 'shellsWithoutMissingProgram holds one shell twice')
  })

  it('emits each value for both languages', () => {
    const go = emitGoAutomations(AUTOMATIONS)
    const ts = emitTsAutomations(AUTOMATIONS)
    expect(go).toMatch(/AutomationCheckTimeoutSeconds +=\s60\n/)
    expect(go).toMatch(/AutomationWaitAfterRunSeconds +=\s1800\n/)
    expect(go).toMatch(/AutomationKeepRunsDefault +=\s10\n/)
    expect(go).toContain('var AutomationShellsWithoutMissingProgram = []string{\n\t"tcsh",\n')
    expect(ts).toContain('    timeoutSeconds: 60,\n')
    expect(ts).not.toContain('_readme')
  })
})

describe('checkTabClose', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkTabClose(TAB_CLOSE)).not.toThrow()
  })

  it('rejects a client wait that does not exceed the close budget', () => {
    for (const clientWaitSeconds of [TAB_CLOSE.closeBudgetSeconds, TAB_CLOSE.closeBudgetSeconds - 1]) {
      expectContractError(
        () => checkTabClose({ ...TAB_CLOSE, clientWaitSeconds }),
        'clientWaitSeconds must be greater than closeBudgetSeconds and less than outcomeLifetimeSeconds',
      )
    }
  })

  it('rejects a client wait that is not below the outcome lifetime', () => {
    for (const clientWaitSeconds of [TAB_CLOSE.outcomeLifetimeSeconds, TAB_CLOSE.outcomeLifetimeSeconds + 1]) {
      expectContractError(
        () => checkTabClose({ ...TAB_CLOSE, clientWaitSeconds }),
        'clientWaitSeconds must be greater than closeBudgetSeconds and less than outcomeLifetimeSeconds',
      )
    }
  })

  it('rejects a zero, negative, fractional, unsafe or non-numeric time', () => {
    const invalid = [
      0,
      -1,
      1.5,
      2 ** 53,
      '60',
      null,
      undefined,
    ]
    for (const key of ['closeBudgetSeconds', 'outcomeLifetimeSeconds', 'clientWaitSeconds']) {
      for (const value of invalid) {
        expectContractError(
          () => checkTabClose({ ...TAB_CLOSE, [key]: value }),
          `${key} must be a positive safe integer`,
        )
      }
    }
  })
})

describe('checkFileRead', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkFileRead(FILE_READ, WIRE)).not.toThrow()
  })

  it('rejects a read limit that is not a positive safe integer', () => {
    for (const readLimitBytes of [
      0,
      -1024,
      1.5,
      2 ** 53,
      undefined,
      '262144',
    ]) {
      expectContractError(
        () => checkFileRead({ ...FILE_READ, readLimitBytes }, WIRE),
        'readLimitBytes must be a positive safe integer',
      )
    }
  })

  it('rejects a read limit above the default payload budget', () => {
    expectContractError(
      () => checkFileRead({ ...FILE_READ, readLimitBytes: WIRE.maxMessageSizeBytes + 1024 }, WIRE),
      'readLimitBytes must be <= maxMessageSizeBytes in wire.json',
    )
    expect(() => checkFileRead({ ...FILE_READ, readLimitBytes: WIRE.maxMessageSizeBytes }, WIRE)).not.toThrow()
  })

  it('rejects a read limit that is no whole number of KiB', () => {
    expectContractError(
      () => checkFileRead({ ...FILE_READ, readLimitBytes: 1000 }, WIRE),
      'readLimitBytes must be a whole number of KiB',
    )
    expect(() => checkFileRead({ ...FILE_READ, readLimitBytes: 1024 }, WIRE)).not.toThrow()
  })
})

describe('checkSideChat', () => {
  it('accepts the shipped contract', () => {
    expect(() => checkSideChat(SIDE_CHAT)).not.toThrow()
  })

  it('rejects an excerpt limit that is not a positive safe integer', () => {
    for (const excerptMaxBytes of [0, -1024, 1.5, 2 ** 53, undefined, '65536']) {
      expectContractError(
        () => checkSideChat({ ...SIDE_CHAT, excerptMaxBytes }),
        'excerptMaxBytes must be a positive safe integer',
      )
    }
  })

  it('rejects an excerpt limit that the card cannot state in KiB', () => {
    expectContractError(
      () => checkSideChat({ ...SIDE_CHAT, excerptMaxBytes: 1000 }),
      'excerptMaxBytes must be a whole number of KiB',
    )
    expect(() => checkSideChat({ ...SIDE_CHAT, excerptMaxBytes: 1024 })).not.toThrow()
  })
})

describe('checkChatHistory', () => {
  const checkHistory = (history, wire = WIRE) => checkChatHistory(history, wire)

  it('accepts the shipped contract', () => {
    expect(() => checkHistory(CHAT_HISTORY)).not.toThrow()
  })

  it('rejects a non-positive message page limit', () => {
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, messagePageLimit: 0 }),
      'messagePageLimit must be a positive safe integer',
    )
  })

  it('rejects a catch-up gap below one page', () => {
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, catchUpGapLimit: CHAT_HISTORY.messagePageLimit - 1 }),
      'catchUpGapLimit must be a safe integer >= messagePageLimit',
    )
  })

  it('accepts a catch-up gap equal to one page', () => {
    expect(() => checkHistory({
      ...CHAT_HISTORY,
      catchUpGapLimit: CHAT_HISTORY.messagePageLimit,
    })).not.toThrow()
  })

  it('rejects a catch-up gap above two pages', () => {
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, catchUpGapLimit: 2 * CHAT_HISTORY.messagePageLimit + 1 }),
      'catchUpGapLimit must fit in two message pages',
    )
  })

  it('rejects a retained window smaller than one history page', () => {
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, retainedMessageLimit: CHAT_HISTORY.messagePageLimit - 1 }),
      'retainedMessageLimit must leave room for a page beyond the live tail',
    )
  })

  it('leaves refill headroom above a full live-tail window', () => {
    const limits = CHAT_HISTORY
    expectContractError(
      () => checkHistory({ ...limits, retainedMessageLimit: 200 }),
      'retainedMessageLimit must leave room for a page beyond the live tail',
    )
    expect(() => checkHistory({ ...limits, retainedMessageLimit: 201 })).not.toThrow()
  })

  it('rejects a retained window whose comparison exceeds the minimum payload budget', () => {
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, retainedMessageLimit: 32765 }),
      'retainedMessageLimit must fit the minimum channel payload',
    )
  })

  it('reserves a SQLite parameter for the agent ID', () => {
    const wideWire = { ...WIRE, maxCiphertextForChunkBytes: 1_000_000 }
    expect(() => checkHistory({ ...CHAT_HISTORY, retainedMessageLimit: 32765 }, wideWire)).not.toThrow()
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, retainedMessageLimit: 32766 }, wideWire),
      'leave a SQLite parameter for the agent ID',
    )
  })

  it('rejects fractional limits', () => {
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, messagePageLimit: 1.5 }),
      'messagePageLimit must be a positive safe integer',
    )
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, catchUpGapLimit: CHAT_HISTORY.catchUpGapLimit + 0.5 }),
      'catchUpGapLimit must be a safe integer >= messagePageLimit',
    )
  })

  it('rejects unsafe integers, which would emit an invalid TypeScript bigint literal', () => {
    // 1e21 stringifies as '1e+21', so an emitted `CATCH_UP_GAP_LIMIT = 1e+21n`
    // would not parse; values past 2^53 - 1 silently round.
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, catchUpGapLimit: 1e21 }),
      'catchUpGapLimit must be a safe integer >= messagePageLimit',
    )
    expectContractError(
      () => checkHistory({ ...CHAT_HISTORY, messagePageLimit: 2 ** 53 }),
      'messagePageLimit must be a positive safe integer',
    )
  })
})

describe('name tables', () => {
  it('maps every emitted wire value to distinct Go and TS names', () => {
    expect(new Set(Object.values(WIRE_GO_NAMES)).size).toBe(Object.keys(WIRE_GO_NAMES).length)
    expect(new Set(Object.values(WIRE_TS_NAMES)).size).toBe(Object.keys(WIRE_TS_NAMES).length)
  })

  it('maps every emitted header to distinct Go and TS names', () => {
    expect(new Set(Object.values(HEADERS_GO_NAMES)).size).toBe(Object.keys(HEADERS_GO_NAMES).length)
    expect(new Set(Object.values(HEADERS_TS_NAMES)).size).toBe(Object.keys(HEADERS_TS_NAMES).length)
  })

  it('identifies a retry policy for every TS object it emits', () => {
    expect(Object.keys(RETRY_GO_NAMES)).toEqual(Object.keys(RETRY_TS_NAMES))
  })
})

describe('emitters', () => {
  it('produces gofmt-stable const blocks (aligned pads)', () => {
    const go = emitGoWire(WIRE, deriveWire(WIRE))
    // gofmt aligns consecutive constants with padding. A misaligned block
    // makes `gofmt -l` report the generated file after each publication.
    expect(go).toContain('NoiseAEADAuthTagSize             = 16')
    expect(go).toContain('DefaultMaxReassembledMessageSize = 16842752')
  })

  it('emits the checkout limit and layout query key in both languages', () => {
    const go = emitGoWire(WIRE, deriveWire(WIRE))
    const ts = emitTsWire(WIRE, deriveWire(WIRE))
    expect(go).toMatch(/MaxCheckoutRootPaths += 64/u)
    expect(go).toMatch(/WSParamLayoutSync += "layout_sync"/u)
    expect(ts).toContain('export const MAX_CHECKOUT_ROOT_PATHS = 64 as const')
    expect(ts).toContain('export const WS_PARAM_LAYOUT_SYNC = "layout_sync" as const')
  })

  it('emits the ws vocabulary and the noise/framing constants', () => {
    const go = emitGoWire(WIRE, deriveWire(WIRE))
    expect(go).toContain('WSRouteUserEvents              = "/ws/userevents"')
    expect(go).toContain('WSRouteChannelMedia            = "/ws/channel-media"')
    expect(go).toContain('WSSubprotocolChannelRelay      = "channel-relay"')
    expect(go).toContain('WSSubprotocolChannelMediaRelay = "channel-media-relay"')
    expect(go).toContain('WSParamWorkspaceIDs            = "workspace_ids"')
    expect(go).toContain('WSParamClientID                = "client_id"')
    expect(go).toContain('const SoftNonceLimit = uint64(2147483647)')
    expect(go).toContain('const LengthPrefixBytes = 4')
    const ts = emitTsWire(WIRE, deriveWire(WIRE))
    expect(ts).toContain('export const WS_CHANNEL_MEDIA_ROUTE = "/ws/channel-media" as const')
    expect(ts).toContain('export const WS_SUBPROTOCOL_CHANNEL_MEDIA_RELAY = "channel-media-relay" as const')
    expect(ts).toContain('export const WS_PARAM_CLIENT_ID = "client_id" as const')
  })

  it('emits both Noise nonce limits, driven by the name tables', () => {
    // The hard limit was the last manual mirror in the Noise limit family.
    // Both languages now read one wire.json value. The emitters use the shared
    // Go and TypeScript name tables.
    const go = emitGoWire(WIRE, deriveWire(WIRE))
    expect(go).toContain('const HardNonceLimit = uint64(4294967295)')
    const ts = emitTsWire(WIRE, deriveWire(WIRE))
    expect(ts).toContain('export const SOFT_NONCE_LIMIT = 2147483647 as const')
    expect(ts).toContain('export const HARD_NONCE_LIMIT = 4294967295 as const')
  })

  it('emits the Noise sizes for both languages, driven by the name tables', () => {
    const go = emitGoWire(WIRE, deriveWire(WIRE))
    expect(go).toContain('P521PublicKeySize = 133')
    expect(go).toContain('P521PrivateKeySize = 66')
    expect(go).toContain('P521SharedSecretSize = 66')
    expect(go).toContain('HandshakeModeSize = 4')
    expect(go).toContain('MlkemPublicKeySize = 1568')
    expect(go).toContain('SlhdsaPublicKeySize = 64')
    expect(go).toContain('SlhdsaSignatureSize = 49856')
    const ts = emitTsWire(WIRE, deriveWire(WIRE))
    expect(ts).toContain('export const P521_PUBLIC_KEY_SIZE = 133 as const')
    expect(ts).toContain('export const P521_PRIVATE_KEY_SIZE = 66 as const')
    expect(ts).toContain('export const P521_SHARED_SECRET_SIZE = 66 as const')
    expect(ts).toContain('export const HANDSHAKE_MODE_SIZE = 4 as const')
    expect(ts).toContain('export const MLKEM_PUBLIC_KEY_SIZE = 1568 as const')
    expect(ts).toContain('export const SLHDSA_PUBLIC_KEY_SIZE = 64 as const')
    expect(ts).toContain('export const SLHDSA_SIG_SIZE = 49856 as const')
    expect(ts).toContain('export const AEAD_TAG_SIZE = 16 as const')
  })

  it('emits every Tauri event the shell and webview spell, including the log and menu events', () => {
    // Both sides once stated `sidecar:log` and the two menu events manually.
    // A change on one side could disable a listener. Both emitters now use
    // the desktop contract.
    const d = readContract('desktop')
    const rs = emitRsDesktop(d)
    expect(rs).toContain('pub const EVENT_SIDECAR_LOG: &str = "sidecar:log"')
    expect(rs).toContain('pub const EVENT_MENU_SHOW_ABOUT: &str = "menu:show-about"')
    expect(rs).toContain('pub const IPC_HEADER_RELAY_ID: &str = "relay-id"')
    const ts = emitTsDesktop(d)
    expect(ts).toContain('TAURI_EVENT_SIDECAR_LOG = "sidecar:log"')
    expect(ts).toContain('TAURI_EVENT_MENU_SHOW_PREFERENCES = "menu:show-preferences"')
    expect(ts).toContain('TAURI_EVENT_MENU_SHOW_DEVELOPER_TOOLS = "menu:show-developer-tools"')
    expect(ts).toContain('TAURI_EVENT_MENU_SHOW_TROUBLESHOOTING = "menu:show-troubleshooting"')
    expect(ts).toContain('TAURI_IPC_HEADER_REQUEST_ID = "request-id"')
  })

  it('shields the macOS-only menu consts from dead_code off macOS', () => {
    // Only macOS code emits the menu events. Linux and Windows render the menu
    // in the webview. Their CI jobs therefore see these constants as unused.
    // Use `allow`, because `expect(dead_code)` would warn on macOS.
    const d = readContract('desktop')
    const rs = emitRsDesktop(d)
    expect(rs).toContain('#[cfg_attr(not(target_os = "macos"), allow(dead_code, reason = "only the macOS menu emits this event"))]\npub const EVENT_MENU_SHOW_ABOUT: &str = "menu:show-about"')
    expect(rs).toContain('#[cfg_attr(not(target_os = "macos"), allow(dead_code, reason = "only the macOS menu emits this event"))]\npub const EVENT_MENU_SHOW_PREFERENCES: &str = "menu:show-preferences"')
    expect(rs).toContain('#[cfg_attr(not(target_os = "macos"), allow(dead_code, reason = "only the macOS menu emits this event"))]\npub const EVENT_MENU_SHOW_DEVELOPER_TOOLS: &str = "menu:show-developer-tools"')
    expect(rs).toContain('#[cfg_attr(not(target_os = "macos"), allow(dead_code, reason = "only the macOS menu emits this event"))]\npub const EVENT_MENU_SHOW_TROUBLESHOOTING: &str = "menu:show-troubleshooting"')
    expect(rs).not.toContain('#[cfg_attr(not(target_os = "macos"), allow(dead_code, reason = "only the macOS menu emits this event"))]\npub const EVENT_BROWSER_AUTH_RESULT')
  })

  it('emits durations as const expressions, not runtime values', () => {
    const go = emitGoWire(WIRE, deriveWire(WIRE))
    expect(go).toContain('SessionKeyMaxAge      = time.Duration(3600000) * time.Millisecond')
    // This output must remain a constant. desktop/go/frame.go uses the channel
    // limits in the constant expression for maxFrameSize.
    expect(go).not.toMatch(/^var /m)
  })

  it('emits the Hub session-cookie names to Go and TS', () => {
    expect(HEADERS.sessionCookies).toEqual({
      plain: 'leapmux-session',
      secure: '__Host-leapmux-session',
    })
    expect(emitGoHeaders(HEADERS)).toMatch(/SessionCookieName += "leapmux-session"/)
    expect(emitGoHeaders(HEADERS)).toMatch(/SecureSessionCookieName += "__Host-leapmux-session"/)
    expect(emitTsHeaders(HEADERS)).toContain('export const SESSION_COOKIE_NAME = "leapmux-session" as const')
    expect(emitTsHeaders(HEADERS)).toContain('export const SECURE_SESSION_COOKIE_NAME = "__Host-leapmux-session" as const')
  })

  it('quotes strings as Go and TS both accept', () => {
    expect(emitGoHeaders(HEADERS)).toContain('"Leapmux-Elevation-Required"')
    // The TypeScript emitter uses JSON.stringify, which writes double quotes. The lint ignores
    // the generated files.
    expect(emitTsHeaders(HEADERS)).toContain('"Leapmux-Elevation-Required"')
  })

  it('emits the retry policy as a spreadable TS object and Go consts', () => {
    const ts = emitTsRetry(RETRY)
    expect(ts).toContain('initialMs: 500')
    expect(ts).toContain('maxAttempts: 8')
    const go = emitGoRetry(RETRY)
    expect(go).toContain('EventsRejectionRetryInitial     = time.Duration(500) * time.Millisecond')
    expect(go).toContain('EventsRejectionRetryMaxAttempts = 8')
  })

  it('emits the page limits for Go and TypeScript', () => {
    const go = emitGoPagination(PAGINATION)
    expect(go).toContain('DefaultPageLimit = 50')
    expect(go).toContain('MaxPageLimit     = 500')
    const ts = emitTsPagination(PAGINATION)
    expect(ts).toContain('DEFAULT_PAGE_LIMIT = 50 as const')
    expect(ts).toContain('MAX_PAGE_LIMIT = 500 as const')
  })

  it('emits the browser file limits for Go and TypeScript', () => {
    // Values other than the shipped ones, so each value comes from its own field.
    const limits = { ...BROWSER_FILES, providedFilesMax: 3, providedBytesMax: 5 << 20 }
    const go = emitGoBrowserFiles(limits)
    expect(go).toContain('\tBrowserProvidedFilesMax = 3\n')
    expect(go).toContain('\tBrowserProvidedBytesMax = 5242880\n')
    const ts = emitTsBrowserFiles(limits)
    expect(ts).toContain('export const BROWSER_PROVIDED_FILES_MAX = 3 as const\n')
    expect(ts).toContain('export const BROWSER_PROVIDED_BYTES_MAX = 5242880 as const\n')
  })

  it('emits the terminal scrollback for Go and TypeScript', () => {
    expect(emitGoTerminal({ ...TERMINAL, scrollbackLines: 1234 })).toContain('const TerminalScrollbackLines = 1234\n')
    expect(emitTsTerminal({ ...TERMINAL, scrollbackLines: 1234 })).toContain('export const TERMINAL_SCROLLBACK_LINES = 1234 as const\n')
  })

  it('emits the tab close times for Go and TypeScript', () => {
    const go = emitGoTabClose({
      ...TAB_CLOSE,
      closeBudgetSeconds: 61,
      outcomeLifetimeSeconds: 601,
      clientWaitSeconds: 121,
    })
    expect(go).toContain('import "time"\n')
    expect(go).toContain('TabCloseBudget          = 61 * time.Second\n')
    expect(go).toContain('TabCloseOutcomeLifetime = 601 * time.Second\n')
    expect(go).toContain('TabCloseClientWait      = 121 * time.Second\n')
    expect(emitTsTabClose({ ...TAB_CLOSE, clientWaitSeconds: 121 })).toContain('export const TAB_CLOSE_CLIENT_WAIT_MS = 121000 as const\n')
  })

  it('emits the file read limit for Go and TypeScript', () => {
    expect(emitGoFileRead(FILE_READ)).toContain('const FileReadLimitBytes = 1048576')
    expect(emitTsFileRead(FILE_READ)).toContain('export const FILE_READ_LIMIT_BYTES = 1048576 as const')
  })

  it('emits the excerpt limit of a side chat for Go and TypeScript', () => {
    expect(emitGoSideChat(SIDE_CHAT)).toContain('const SideChatExcerptMaxBytes = 65536')
    expect(emitTsSideChat(SIDE_CHAT)).toContain('export const SIDE_CHAT_EXCERPT_MAX_BYTES = 65536 as const')
  })

  it('emits the chat history limits for Go and TypeScript', () => {
    const go = emitGoChatHistory(CHAT_HISTORY)
    expect(go).toMatch(/^[ \t]*MessagePageLimit += 50$/mu)
    expect(go).toMatch(/^[ \t]*CatchUpGapLimit += 100$/mu)
    expect(go).toMatch(/^[ \t]*RetainedMessageLimit += 1200$/mu)
    const ts = emitTsChatHistory(CHAT_HISTORY)
    expect(ts).toContain('MESSAGE_PAGE_LIMIT = 50 as const')
    expect(ts).toContain('CATCH_UP_GAP_LIMIT = 100n')
    expect(ts).toContain('LIVE_TAIL_MESSAGE_LIMIT = 150 as const')
    expect(ts).toContain('RETAINED_MESSAGE_LIMIT = 1200 as const')
  })

  it('emits the multiplier on the Go side too, so both sides can consume it', () => {
    // Go once contained a fixed backoff multiplier. The contract must now send
    // the multiplier to Go and the browser.
    const go = emitGoRetry(RETRY)
    expect(go).toContain('EventsRejectionRetryMultiplier  = 2')
  })

  function emittedProviders(ts, list) {
    const declaration = `export const ${list}: readonly AgentProvider[] = [\n`
    expect(ts).toContain(declaration)
    const entries = ts.split(declaration)[1].split('\n]')[0]
    return entries.split('\n').map(line => line.trim().replace(/^AgentProvider\.(\w+),$/, 'AGENT_PROVIDER_$1'))
  }

  it('follows the website groups for the provider icons and rejects an incomplete or repeated list', () => {
    const p = readContract('providers')
    const agentEnum = enumValues(DESCRIPTOR, 'leapmux/v1/agent.proto', 'AgentProvider')
    const groups = providerGroups.toReversed()
    const ts = emitTsProviders(p, agentEnum, groups)
    const keys = emittedProviders(ts, 'PROVIDER_DISPLAY_ORDER')
    expect(keys.map(key => p.providers[key].displayName)).toEqual(groups.flat().map(provider => provider.label))
    const [, ...rest] = groups.flat()
    const unknown = [
      { label: 'Unknown' },
    ]
    const duplicate = [rest[0]]
    expectContractError(() => emitTsProviders(p, agentEnum, [rest]), 'missing')
    expectContractError(() => emitTsProviders(p, agentEnum, [duplicate, rest]), 'duplicate')
    expectContractError(() => emitTsProviders(p, agentEnum, [unknown, rest]), 'Unknown')
  })

  it('emits the session refused-control table and the TS provider list', () => {
    const v = readContract('validate')
    expect(emitGoValidate(v)).toContain('var SessionRefusedControl = &unicode.RangeTable{')
    const p = readContract('providers')
    const agentEnum = enumValues(DESCRIPTOR, 'leapmux/v1/agent.proto', 'AgentProvider')
    const ts = emitTsProviders(p, agentEnum, providerGroups)
    expect(emittedProviders(ts, 'ALL_PROVIDERS')).toEqual(agentEnum.filter(key => key !== 'AGENT_PROVIDER_UNSPECIFIED'))
    // The browser does not parse provider strings. The command-line interface
    // and admin remote procedure calls use the Go table. Do not emit an unused
    // TypeScript parse table.
    expect(ts).not.toContain('PROVIDER_PARSE_ALIASES')
    // The CLI prints this alias, and the E2E specs compare its output with the table.
    expect(ts).toContain('export const PROVIDER_CLI_ALIAS: Readonly<Record<Exclude<AgentProvider, AgentProvider.UNSPECIFIED>, string>> = {')
    expect(ts).toContain('[AgentProvider.CLAUDE_CODE]: "claude-code",')
    expect(ts).toContain('[AgentProvider.CODEX]: "codex",')
  })

  it('is deterministic across runs', () => {
    const d = deriveWire(WIRE)
    for (const [again, once] of [
      [
        emitGoWire(WIRE, d),
        emitGoWire(WIRE, d),
      ],
      [
        emitTsWire(WIRE, d),
        emitTsWire(WIRE, d),
      ],
      [
        emitGoRetry(RETRY),
        emitGoRetry(RETRY),
      ],
      [
        emitTsRetry(RETRY),
        emitTsRetry(RETRY),
      ],
    ]) {
      expect(once).toBe(again)
    }
  })
})

// The provider-protocol domains define the wire vocabulary for two languages.
// Both languages dispatch on these literals. These checks prevent a table from
// reaching only one language. They also reject indistinguishable wire cases.
describe('checkProviderProtocol', () => {
  const spec = {
    name: 'test-protocol',
    tables: [
      { key: 'events' },
      { key: 'modes' },
    ],
  }
  const ok = () => ({
    events: { A: 'a' },
    modes: { Plan: 'plan', Build: 'build' },
    defaultMode: 'Build',
  })

  it('accepts a complete contract', () => {
    expect(checkProviderProtocol(spec, ok())).toEqual({})
  })

  it('permits equal numeric limits while retaining unique string dispatch words', () => {
    const limitsSpec = {
      ...spec,
      tables: [
        ...spec.tables,
        { key: 'mediaRules' },
      ],
    }
    const limits = { CurrentVersion: 1, MaxWidth: 8192, MaxHeight: 8192 }
    expect(checkProviderProtocol(limitsSpec, {
      ...ok(),
      mediaRules: limits,
    })).toEqual({})
    expectContractError(() => checkProviderProtocol(limitsSpec, {
      ...ok(),
      events: { A: 'repeated', B: 'repeated' },
      mediaRules: limits,
    }), 'repeats the literal')
  })

  it('rejects a declared table that is missing or empty', () => {
    const missing = ok()
    delete missing.events
    expectContractError(() => checkProviderProtocol(spec, missing), 'events is missing or empty')
    expectContractError(() => checkProviderProtocol(spec, {
      ...ok(),
      events: {},
    }), 'events is missing or empty')
  })

  // A JSON table outside PROVIDER_PROTOCOLS emits nothing. One language could
  // then read vocabulary that the other language lacks.
  it('rejects a table the spec does not declare', () => {
    expectContractError(
      () => checkProviderProtocol(spec, {
        ...ok(),
        decisions: { Allow: 'allow' },
      }),
      'table decisions is not declared',
    )
  })

  // Two keys with one literal make two dispatch cases identical on the wire.
  it('rejects a repeated literal inside one table', () => {
    expectContractError(
      () => checkProviderProtocol(spec, {
        ...ok(),
        events: { A: 'a', B: 'a' },
      }),
      'repeats the literal',
    )
  })

  it('allows the same literal in two DIFFERENT tables', () => {
    // `error` is both a tool-update kind and a stream kind in ZCode's own protocol.
    expect(checkProviderProtocol(spec, {
      ...ok(),
      events: { A: 'plan' },
    })).toEqual({})
  })

  // A DEFAULTS table states one starting value for each axis of its target table.
  // Two axes can use the same default. Repeated defaults are valid here.
  describe('defaultsFor', () => {
    const withDefaults = {
      name: 'test-protocol',
      tables: [
        { key: 'events' },
        { key: 'modes' },
        { key: 'options' },
        { key: 'optionDefaults', defaultsFor: 'options' },
      ],
    }
    const complete = () => ({
      ...ok(),
      options: { Mode: 'mode', Tier: 'tier' },
      optionDefaults: { Mode: 'default', Tier: 'default' },
    })

    it('accepts one default for each axis, repeated literals included', () => {
      expect(checkProviderProtocol(withDefaults, complete())).toEqual({})
    })

    it('rejects an axis that states no default', () => {
      const missing = complete()
      delete missing.optionDefaults.Tier
      expectContractError(() => checkProviderProtocol(withDefaults, missing), 'options.Tier has no entry in optionDefaults')
    })

    it('rejects a default that supplies no axis', () => {
      const extra = complete()
      extra.optionDefaults.Ghost = 'nobody'
      expectContractError(() => checkProviderProtocol(withDefaults, extra), 'optionDefaults.Ghost supplies a default for no key of options')
    })

    it('rejects a defaultsFor that points at no declared table', () => {
      const dangling = {
        name: 'test-protocol',
        tables: [
          { key: 'events' },
          { key: 'modes' },
          { key: 'optionDefaults', defaultsFor: 'options' },
        ],
      }
      expectContractError(
        () => checkProviderProtocol(dangling, {
          ...ok(),
          optionDefaults: { Mode: 'default' },
        }),
        'states defaultsFor "options", which is not a declared table',
      )
    })
  })

  it('rejects a defaultMode that specifies no mode', () => {
    expectContractError(
      () => checkProviderProtocol(spec, {
        ...ok(),
        defaultMode: 'Nope',
      }),
      'defaultMode "Nope" is not a key of modes',
    )
  })

  // Compare readers as a set. Duplicate entries do not add a language side.
  // Both ['ts', 'ts'] and ['go', 'go'] must fail before the readersWhy check.
  it('rejects a table that lists one reader twice', () => {
    const repeated = {
      ...spec,
      tables: [
        {
          key: 'events',
          readers: ['ts', 'ts'],
        },
        { key: 'modes' },
      ],
    }
    expectContractError(() => checkProviderProtocol(repeated, ok()), 'lists a reader twice')
  })

  it('still demands readersWhy from a one-sided table', () => {
    const oneSided = {
      ...spec,
      tables: [
        {
          key: 'events',
          readers: ['ts'],
        },
        { key: 'modes' },
      ],
    }
    expectContractError(() => checkProviderProtocol(oneSided, ok()), 'must say why in readersWhy')
  })

  // A goSlice table emits var <Prefix><Table>Keys beside its constants.
  // A Keys entry collides with that variable. Reject it before the generated package fails to compile.
  it('rejects a key called Keys on a goSlice table', () => {
    const sliced = {
      ...spec,
      goPrefix: 'Test',
      tables: [
        { key: 'events', goTable: 'Event', goSlice: true },
        { key: 'modes', goTable: 'Mode' },
      ],
    }
    expectContractError(
      () => checkProviderProtocol(sliced, {
        ...ok(),
        events: { A: 'a', Keys: 'keys' },
      }),
      'collides with the ordered key slice TestEventKeys',
    )
  })

  it('accepts a key called Keys on a table that is not a goSlice one', () => {
    expect(checkProviderProtocol(spec, {
      ...ok(),
      events: { A: 'a', Keys: 'keys' },
    })).toEqual({})
  })

  it('rejects a goTagPin on a table with no go reader', () => {
    const pinned = {
      ...spec,
      tables: [
        {
          key: 'events',
          readers: ['ts'],
          readersWhy: 'the browser alone reads this vocabulary',
          goTagPin: 'x_test.go',
        },
        { key: 'modes' },
      ],
    }
    expectContractError(() => checkProviderProtocol(pinned, ok()), 'does not list go as a reader')
  })

  it('rejects a goTagPin that is not the path of a Go test', () => {
    const pinned = {
      ...spec,
      tables: [
        { key: 'events', goTagPin: 'backend/x.go' },
        { key: 'modes' },
      ],
    }
    expectContractError(() => checkProviderProtocol(pinned, ok()), 'must give goTagPin as the path')
  })

  it('accepts each frameKind value', () => {
    const marked = {
      ...spec,
      tables: [
        { key: 'events', frameKind: 'name' },
        { key: 'modes', frameKind: 'prefix' },
      ],
    }
    expect(checkProviderProtocol(marked, ok())).toEqual({})
  })

  // The collector reads only `name` and `prefix`. A misspelled mark would take the
  // table out of the lint with no message.
  it.each(['names', 'Name', '', true])('rejects the frameKind %j', (frameKind) => {
    const marked = {
      ...spec,
      tables: [
        { key: 'events', frameKind },
        { key: 'modes' },
      ],
    }
    expectContractError(() => checkProviderProtocol(marked, ok()), 'which is not one of name, prefix')
  })
})

describe('subsetOf tables', () => {
  const parent = {
    key: 'events',
    goTable: 'Event',
    tsTable: 'EVENT',
    tsType: 'ProbeEvent',
    doc: 'events',
    frameKind: 'name',
  }
  const subset = {
    key: 'notifications',
    subsetOf: 'events',
    goTable: 'NotificationEvent',
    tsTable: 'NOTIFICATION_EVENT',
    doc: 'notification events',
  }
  const spec = {
    name: 'probe-protocol',
    title: 'Probe',
    goPrefix: 'Probe',
    tsPrefix: 'PROBE',
    tables: [parent, subset],
  }
  const data = () => ({
    events: { A: 'a', B: 'b' },
    notifications: ['B'],
  })

  it('accepts a subset of a declared table', () => {
    expect(checkProviderProtocol(spec, data())).toEqual({})
  })

  it('refuses an unknown parent', () => {
    expectContractError(() => checkProviderProtocol({
      ...spec,
      tables: [
        parent,
        { ...subset, subsetOf: 'missing' },
      ],
    }, data()), 'parent table')
  })

  it('refuses a key the parent lacks', () => {
    expectContractError(() => checkProviderProtocol(spec, {
      ...data(),
      notifications: ['Missing'],
    }), 'not a key of events')
  })

  it('refuses a repeated key', () => {
    expectContractError(() => checkProviderProtocol(spec, {
      ...data(),
      notifications: ['B', 'B'],
    }), 'repeats key B')
  })

  it('refuses an empty subset', () => {
    expectContractError(() => checkProviderProtocol(spec, {
      ...data(),
      notifications: [],
    }), 'empty')
  })

  it('refuses a subset of a subset', () => {
    const nested = {
      ...spec,
      tables: [
        ...spec.tables,
        { ...subset, key: 'nested', subsetOf: 'notifications' },
      ],
    }
    expectContractError(() => checkProviderProtocol(nested, {
      ...data(),
      nested: ['B'],
    }), 'subset of a subset')
  })

  it.each([
    'frameKind',
    'goSlice',
    'defaultsFor',
    'tsType',
    'goType',
  ])('refuses %s on a subset', (field) => {
    const marked = {
      ...spec,
      tables: [
        parent,
        {
          ...subset,
          [field]: field === 'frameKind'
            ? 'name'
            : true,
        },
      ],
    }
    expectContractError(() => checkProviderProtocol(marked, data()), `cannot state ${field}`)
  })

  it('refuses a non-array subset and a non-string member', () => {
    expectContractError(() => checkProviderProtocol(spec, {
      ...data(),
      notifications: { B: 'b' },
    }), 'array')
    expectContractError(() => checkProviderProtocol(spec, {
      ...data(),
      notifications: [1],
    }), 'string key')
  })

  it('refuses a numeric member value because the Go slice holds strings', () => {
    expectContractError(() => checkProviderProtocol(spec, {
      ...data(),
      events: { B: 1 },
    }), 'string value')
  })

  it('refuses a generated Members name that a parent constant uses', () => {
    const collision = {
      ...spec,
      tables: [
        parent,
        { ...subset, goTable: 'Event' },
      ],
    }
    expectContractError(() => checkProviderProtocol(collision, {
      ...data(),
      events: { B: 'b', Members: 'members' },
    }), 'collides')
  })

  it('emits a Go slice of the parent constants', () => {
    expect(emitGoProviderProtocol(spec, data())).toContain('var ProbeNotificationEventMembers = []string{\n\tProbeEventB,\n}')
  })

  it('emits a TS set of the parent values', () => {
    const emitted = emitTsProviderProtocol(spec, data())
    expect(emitted).toContain('export const PROBE_NOTIFICATION_EVENT: ReadonlySet<string> = new Set([PROBE_EVENT.B])')
    expect(emitted).not.toContain('export type undefined')
  })

  it('emits the parent before a subset that precedes it in the descriptor', () => {
    const emitted = emitTsProviderProtocol({
      ...spec,
      tables: [subset, parent],
    }, data())
    expect(emitted.indexOf('export const PROBE_EVENT =')).toBeLessThan(emitted.indexOf('export const PROBE_NOTIFICATION_EVENT'))
  })

  it('retains the declared reader checks for a subset', () => {
    const oneSide = {
      ...spec,
      tables: [
        parent,
        {
          ...subset,
          readers: ['go'],
        },
      ],
    }
    expectContractError(() => checkProviderProtocol(oneSide, data()), 'readersWhy')
  })
})

describe('cross-contract subsets', () => {
  const subset = {
    key: 'selectedKinds',
    subsetOf: 'attachment-media.kinds',
    goTable: 'SelectedKind',
    tsTable: 'SELECTED_KIND',
    doc: 'selected attachment kinds',
  }
  const spec = {
    name: 'consumer-protocol',
    title: 'Consumer',
    goPrefix: 'Consumer',
    tsPrefix: 'CONSUMER',
    tables: [subset],
  }
  const data = () => ({
    selectedKinds: ['Audio', 'Pdf'],
  })
  const parent = () => JSON.parse(readFileSync(new URL('../contracts/attachment-media.json', import.meta.url), 'utf8'))
  const read = name => name === 'attachment-media'
    ? parent()
    : undefined

  it('validates membership against a registered foreign contract', () => {
    expect(checkProviderProtocol(spec, data(), read)).toEqual({})
  })

  it('keeps the parent Go type and constant namespace', () => {
    const output = emitGoProviderProtocol(spec, data())
    expect(output).toContain('var ConsumerSelectedKindMembers = []AttachmentMediaKind{\n\tAttachmentMediaKindAudio,\n\tAttachmentMediaKindPdf,\n}')
    expect(output).not.toContain('[]ConsumerKind')
  })

  it('imports and uses the foreign TypeScript table', () => {
    const output = emitTsProviderProtocol(spec, data())
    expect(output).toContain('import { ATTACHMENT_MEDIA_KIND } from \'./attachment-media\'')
    expect(output).toContain('new Set([ATTACHMENT_MEDIA_KIND.Audio, ATTACHMENT_MEDIA_KIND.Pdf])')
  })

  it('deduplicates imports and retains multiple tables from one contract', () => {
    const descriptor = {
      ...spec,
      tables: [
        subset,
        {
          ...subset,
          key: 'otherKinds',
          goTable: 'OtherKind',
          tsTable: 'OTHER_KIND',
        },
        {
          ...subset,
          key: 'documents',
          subsetOf: 'attachment-media.documentMimeTypes',
          goTable: 'DocumentMIME',
          tsTable: 'DOCUMENT_MIME',
        },
      ],
    }
    const values = {
      ...data(),
      otherKinds: ['Text'],
      documents: ['Pdf'],
    }
    expect(checkProviderProtocol(descriptor, values, read)).toEqual({})
    const output = emitTsProviderProtocol(descriptor, values)
    expect(output.match(/from '\.\/attachment-media'/g)).toHaveLength(1)
    expect(output).toContain('import { ATTACHMENT_MEDIA_KIND, ATTACHMENT_MEDIA_DOCUMENT_MIME }')
    expect(output).toContain('new Set([ATTACHMENT_MEDIA_KIND.Text])')
    expect(output).toContain('new Set([ATTACHMENT_MEDIA_DOCUMENT_MIME.Pdf])')
  })

  it('treats a qualified local parent as local', () => {
    const descriptor = {
      ...spec,
      tables: [
        {
          key: 'values',
          goTable: 'Value',
          tsTable: 'VALUE',
          tsType: 'ConsumerValue',
          doc: 'local values',
        },
        { ...subset, subsetOf: 'consumer-protocol.values' },
      ],
    }
    const values = {
      values: { Audio: 'audio', Pdf: 'pdf' },
      ...data(),
    }
    expect(checkProviderProtocol(descriptor, values)).toEqual({})
    const output = emitTsProviderProtocol(descriptor, values)
    expect(output).not.toContain('from \'./consumer-protocol\'')
    expect(output).toContain('new Set([CONSUMER_VALUE.Audio, CONSUMER_VALUE.Pdf])')
  })

  it('requires a reader and available foreign parent data', () => {
    expectContractError(() => checkProviderProtocol(spec, data()), 'reader')
    expectContractError(() => checkProviderProtocol(spec, data(), () => undefined), 'parent data')
    expectContractError(() => checkProviderProtocol(spec, data(), () => ({})), 'parent table')
  })

  it('rejects unknown contracts, tables and malformed qualifications', () => {
    for (const reference of ['missing.kinds', 'attachment-media.missing', 'attachment-media.kinds.extra']) {
      const descriptor = {
        ...spec,
        tables: [
          { ...subset, subsetOf: reference },
        ],
      }
      expect(() => checkProviderProtocol(descriptor, data(), read)).toThrow(ContractError)
    }
  })

  it('rejects invalid foreign membership and non-string parent values', () => {
    expectContractError(() => checkProviderProtocol(spec, {
      selectedKinds: ['Missing'],
    }, read), 'not a key')
    expectContractError(() => checkProviderProtocol(spec, {
      selectedKinds: ['Audio', 'Audio'],
    }, read), 'repeats key')
    expectContractError(() => checkProviderProtocol(spec, data(), () => ({
      ...parent(),
      kinds: { Audio: 1, Pdf: 'pdf' },
    })), 'string value')
  })

  it('rejects a foreign parent that is itself a subset', () => {
    const descriptor = {
      ...spec,
      tables: [
        { ...subset, subsetOf: 'commandcode-protocol.notificationEvents' },
      ],
    }
    expectContractError(() => checkProviderProtocol(descriptor, data(), () => ({
      notificationEvents: ['Audio'],
    })), 'subset of a subset')
  })

  it('rejects a foreign import that collides with a local declaration', () => {
    const descriptor = {
      ...spec,
      tsPrefix: 'ATTACHMENT_MEDIA',
      tables: [
        {
          key: 'local',
          goTable: 'Local',
          tsTable: 'KIND',
          tsType: 'ConsumerLocal',
          doc: 'local values',
        },
        subset,
      ],
    }
    expectContractError(() => checkProviderProtocol(descriptor, {
      ...data(),
      local: { Local: 'local' },
    }, read), 'collides')
  })

  it('rejects equal imported symbols from different contracts', () => {
    const foreign = {
      name: 'foreign-probe',
      title: 'Foreign',
      goPrefix: 'Foreign',
      tsPrefix: 'ATTACHMENT_MEDIA',
      tables: [
        {
          key: 'kinds',
          goTable: 'Kind',
          tsTable: 'KIND',
          tsType: 'ForeignKind',
          doc: 'foreign kinds',
        },
      ],
    }
    PROVIDER_PROTOCOLS.push(foreign)
    try {
      const descriptor = {
        ...spec,
        tables: [
          subset,
          {
            ...subset,
            key: 'others',
            subsetOf: 'foreign-probe.kinds',
            goTable: 'OtherKind',
            tsTable: 'OTHER_KIND',
          },
        ],
      }
      expectContractError(() => checkProviderProtocol(descriptor, {
        ...data(),
        others: ['Other'],
      }, name => name === foreign.name
        ? {
            kinds: { Other: 'other' },
          }
        : read(name)), 'collides')
    }
    finally {
      PROVIDER_PROTOCOLS.pop()
    }
  })
})

describe('checkProviderProtocolDependencies', () => {
  const values = {
    key: 'values',
    goTable: 'Value',
    tsTable: 'VALUE',
    tsType: 'Value',
    doc: 'values',
  }
  const descriptor = (name, dependency) => ({
    name,
    title: name,
    goPrefix: name,
    tsPrefix: name.toUpperCase(),
    tables: [
      values,
      ...(dependency
        ? [
            {
              key: 'selection',
              subsetOf: `${dependency}.values`,
              goTable: 'Selection',
              tsTable: 'SELECTION',
              doc: 'selected values',
            },
          ]
        : []),
    ],
  })

  it('accepts an acyclic dependency graph', () => {
    expect(() => checkProviderProtocolDependencies([
      descriptor('first', 'second'),
      descriptor('second'),
    ])).not.toThrow()
  })

  it('rejects a cycle between module imports with its dependency path', () => {
    expectContractError(() => checkProviderProtocolDependencies([
      descriptor('first', 'second'),
      descriptor('second', 'first'),
    ]), 'first -> second -> first')
  })

  it('keeps qualified local references out of the import graph', () => {
    expect(() => checkProviderProtocolDependencies([
      descriptor('first', 'first'),
    ])).not.toThrow()
  })
})

describe('muse native to-do vocabulary', () => {
  const spec = PROVIDER_PROTOCOLS.find(spec => spec.name === 'muse-protocol')

  it('admits the exact native list method and its separate status table', () => {
    expect(checkProviderProtocol(spec, museTodoContract())).toEqual({})
  })

  it('requires the native status table before either language emits it', () => {
    const contract = museTodoContract()
    delete contract.todoStatuses
    expectContractError(() => checkProviderProtocol(spec, contract), 'todoStatuses is missing or empty')
  })

  it('emits all four native event statuses in both languages', () => {
    const contract = museTodoContract()
    const go = emitGoProviderProtocol(spec, contract)
    const ts = emitTsProviderProtocol(spec, contract)
    for (const [key, value] of Object.entries(contract.todoStatuses)) {
      expect(go).toMatch(new RegExp(`MuseTodoStatus${key}\\s+=\\s+"${value}"`))
      expect(ts).toContain(`${key}: "${value}"`)
    }
    expect(go).toMatch(/MuseMethodTodoListChanged\s+=\s+"session\/todoListChanged"/)
    expect(ts).toContain('export const MUSE_TODO_STATUS = {')
    expect(ts).not.toContain('InProgress: "in_progress"')
  })

  it('rejects duplicate native event status values', () => {
    const contract = museTodoContract()
    contract.todoStatuses.Cancelled = contract.todoStatuses.Completed
    expectContractError(() => checkProviderProtocol(spec, contract), 'repeats the literal')
  })

  it('requires the native status table in the stored contract schema', () => {
    const schema = readContract('muse-protocol.schema')
    const validate = buildAjv().compile(schema)
    const contract = museTodoContract()
    expect(validate(contract)).toBe(true)
    delete contract.todoStatuses
    expect(validate(contract)).toBe(false)
  })
})

describe('muse native question selection vocabulary', () => {
  const spec = PROVIDER_PROTOCOLS.find(spec => spec.name === 'muse-protocol')
  const selectionModes = { Single: 'single', Multiple: 'multiple' }
  const valid = () => ({
    ...readContract('muse-protocol'),
    questionSelectionModes: { ...selectionModes },
  })

  it('stores the exact closed native selection vocabulary', () => {
    expect(readContract('muse-protocol').questionSelectionModes).toEqual(selectionModes)
  })

  it('admits the native selection table before generation', () => {
    expect(checkProviderProtocol(spec, valid())).toEqual({})
  })

  it('emits both native selection modes for each language', () => {
    const contract = valid()
    const go = emitGoProviderProtocol(spec, contract)
    const ts = emitTsProviderProtocol(spec, contract)
    for (const [key, value] of Object.entries(selectionModes)) {
      expect(go).toMatch(new RegExp(`MuseQuestionSelectionMode${key}\\s+=\\s+"${value}"`))
      expect(ts).toContain(`${key}: "${value}"`)
    }
    expect(ts).toContain('export const MUSE_QUESTION_SELECTION_MODE = {')
  })

  it('requires the selection table before generation', () => {
    const contract = valid()
    delete contract.questionSelectionModes
    expectContractError(() => checkProviderProtocol(spec, contract), 'questionSelectionModes is missing or empty')
  })

  it('refuses duplicate native selection words', () => {
    const contract = valid()
    contract.questionSelectionModes.Multiple = contract.questionSelectionModes.Single
    expectContractError(() => checkProviderProtocol(spec, contract), 'repeats the literal')
  })

  it('requires the native selection table in the stored schema', () => {
    const validate = buildAjv().compile(readContract('muse-protocol.schema'))
    const contract = valid()
    expect(validate(contract)).toBe(true)
    delete contract.questionSelectionModes
    expect(validate(contract)).toBe(false)
  })
})

describe('emitTsProviderFrameKinds', () => {
  const first = {
    spec: {
      name: 'first-protocol',
      tables: [
        { key: 'events', frameKind: 'name' },
        { key: 'modes' },
        { key: 'families', frameKind: 'prefix' },
      ],
    },
    p: {
      events: { Started: 'turn.started', Ended: 'turn.ended' },
      modes: { Plan: 'plan' },
      families: { Hook: 'hook.' },
    },
  }
  const second = {
    spec: {
      name: 'second-protocol',
      tables: [
        { key: 'methods', frameKind: 'name' },
      ],
    },
    p: {
      methods: { Ended: 'turn.ended', Quoted: 'say "hi"' },
    },
  }

  it('emits each literal of each marked table, in the order of the domains, the tables and the keys', () => {
    const ts = emitTsProviderFrameKinds([first, second])
    const rows = ts.split('\n').filter(line => line.startsWith('  { literal:'))
    expect(rows).toEqual([
      '  { literal: "turn.started", match: "name", source: "first-protocol events" },',
      '  { literal: "turn.ended", match: "name", source: "first-protocol events" },',
      '  { literal: "hook.", match: "prefix", source: "first-protocol families" },',
      '  { literal: "turn.ended", match: "name", source: "second-protocol methods" },',
      '  { literal: "say \\"hi\\"", match: "name", source: "second-protocol methods" },',
    ])
  })

  it('leaves out a table that states no frameKind', () => {
    expect(emitTsProviderFrameKinds([first])).not.toContain('"plan"')
  })

  it('emits an empty list when no table is marked', () => {
    const unmarked = {
      spec: {
        name: 'bare-protocol',
        tables: [
          { key: 'modes' },
        ],
      },
      p: {
        modes: { Plan: 'plan' },
      },
    }
    expect(emitTsProviderFrameKinds([unmarked])).toContain('export const PROVIDER_FRAME_KINDS: readonly ProviderFrameKind[] = [\n]\n')
  })

  it('gives the same output for the same input', () => {
    expect(emitTsProviderFrameKinds([first, second])).toBe(emitTsProviderFrameKinds([first, second]))
  })
})

describe('_unread exemptions', () => {
  const spec = {
    name: 'test-protocol',
    tables: [
      { key: 'events' },
      {
        key: 'modes',
        readers: ['ts'],
        readersWhy: 'the browser alone words these modes',
      },
    ],
  }
  const ok = over => ({
    events: { A: 'a' },
    modes: { Plan: 'plan', Build: 'build' },
    defaultMode: 'Build',
    ...over,
  })
  const why = 'the worker matches the row before it reads this key, so the browser never compares it'

  it('accepts an exemption that points at a real key and a declared side', () => {
    expect(checkProviderProtocol(spec, ok({
      _unread: {
        events: {
          A: {
            sides: ['go'],
            why,
          },
        },
      },
    }))).toEqual({})
  })

  it('rejects an exemption for a table the spec does not declare', () => {
    expectContractError(
      () => checkProviderProtocol(spec, ok({
        _unread: {
          absent: {
            A: {
              sides: ['go'],
              why,
            },
          },
        },
      })),
      '_unread.absent is not a declared table',
    )
  })

  // An exemption requires an existing key. Reject an exemption after its key disappears.
  it('rejects an exemption for a key the table no longer carries', () => {
    expectContractError(
      () => checkProviderProtocol(spec, ok({
        _unread: {
          events: {
            Gone: {
              sides: ['go'],
              why,
            },
          },
        },
      })),
      '_unread.events.Gone is not a key of the events table',
    )
  })

  it('rejects an exemption for a side the table does not declare as a reader', () => {
    expectContractError(
      () => checkProviderProtocol(spec, ok({
        _unread: {
          modes: {
            Plan: {
              sides: ['go'],
              why,
            },
          },
        },
      })),
      'which the modes table does not declare as a reader at all',
    )
  })

  it('rejects an exemption with no reason worth reading', () => {
    expectContractError(
      () => checkProviderProtocol(spec, ok({
        _unread: {
          events: {
            A: {
              sides: ['go'],
              why: 'because',
            },
          },
        },
      })),
      '_unread.events.A.why must say what reads the key instead',
    )
  })

  it('rejects an exemption that excuses no side', () => {
    expectContractError(
      () => checkProviderProtocol(spec, ok({
        _unread: {
          events: {
            A: { sides: [], why },
          },
        },
      })),
      'must list at least one side',
    )
  })

  it('reads every exemption back as the set of sides that skip the key', () => {
    const contract = ok({
      _unread: {
        events: {
          A: {
            sides: ['go'],
            why,
          },
        },
      },
    })
    expect(unreadKeys(contract).get('events.A')).toEqual(new Set(['go']))
    expect(unreadKeys(ok()).size).toBe(0)
  })
})

// The worker and browser dialogs both use this pool for tab titles. The schema
// holds each title shape but cannot express these two relations.
describe('checkTabNames', () => {
  const ok = () => ({
    titlePrefixes: { agent: 'Agent', terminal: 'Terminal' },
    names: ['Ada', 'Bella', 'Gabe', 'Tim'],
  })

  it('accepts the shipped contract', () => {
    expect(checkTabNames(readContract('tab-names'))).toEqual({})
  })

  it('covers the alphabet without letting any initial dominate the pool', () => {
    const { names } = readContract('tab-names')
    const byInitial = Object.groupBy(names, name => name[0])
    expect(Object.keys(byInitial)).toHaveLength(26)
    for (const [initial, group] of Object.entries(byInitial))
      expect(group.length / names.length, initial).toBeLessThanOrEqual(0.055)
  })

  it('keeps names distinct when readers miss a repeated letter or confuse similar glyphs', () => {
    const { names } = readContract('tab-names')
    // Check each misreading separately. Combining them also merges distinct names.
    const misreadings = [
      name => name.replace(/(.)\1+/g, '$1'),
      name => name.replaceAll('l', 'i'),
      name => name.replaceAll('b', 'd'),
      name => name.replace(/^Il/, 'I'),
    ]
    for (const misread of misreadings) {
      const groups = Object.values(Object.groupBy(names, misread))
      expect(groups.filter(group => group.length > 1)).toEqual([])
    }
  })

  it('accepts a well-formed contract', () => {
    expect(checkTabNames(ok())).toEqual({})
  })

  // Equal prefixes collapse "Agent Gabe" and "Terminal Gabe" into one title.
  it('rejects equal title prefixes', () => {
    expectContractError(
      () => checkTabNames({
        ...ok(),
        titlePrefixes: { agent: 'Tab', terminal: 'Tab' },
      }),
      'title prefixes must differ',
    )
  })

  // The schema uses uniqueItems to find an exact repeat. Sorting also makes a
  // near-repeat visible during review.
  it('rejects an unsorted list', () => {
    expectContractError(
      () => checkTabNames({
        ...ok(),
        names: ['Ada', 'Gabe', 'Bella', 'Tim'],
      }),
      'names must be sorted',
    )
  })

  it('rejects a repeated name, which sorting also surfaces', () => {
    expectContractError(
      () => checkTabNames({
        ...ok(),
        names: ['Ada', 'Gabe', 'Gabe', 'Tim'],
      }),
      'names must be sorted',
    )
  })
})

describe('checkWordSlugs', () => {
  const ok = () => ({
    adverbs: ['boldly', 'calmly', 'keenly'],
    adjectives: ['amber', 'bold', 'calm'],
    nouns: ['acorn', 'birch', 'cedar'],
  })

  it('accepts the shipped contract', () => {
    expect(checkWordSlugs(readContract('word-slugs'))).toEqual({})
  })

  it('accepts a well-formed contract', () => {
    expect(checkWordSlugs(ok())).toEqual({})
  })

  it('rejects an unsorted adverbs list', () => {
    expectContractError(
      () => checkWordSlugs({
        ...ok(),
        adverbs: ['calmly', 'boldly', 'keenly'],
      }),
      'adverbs must be sorted',
    )
  })

  it('rejects an unsorted adjectives list', () => {
    expectContractError(
      () => checkWordSlugs({
        ...ok(),
        adjectives: ['bold', 'amber', 'calm'],
      }),
      'adjectives must be sorted',
    )
  })

  it('rejects a repeated noun', () => {
    expectContractError(
      () => checkWordSlugs({
        ...ok(),
        nouns: ['acorn', 'cedar', 'cedar'],
      }),
      'nouns must be sorted',
    )
  })

  it('rejects a word shared across pools', () => {
    expectContractError(
      () => checkWordSlugs({
        ...ok(),
        nouns: ['acorn', 'amber', 'cedar'],
      }),
      'nouns duplicates adjectives entry "amber"',
    )
  })
})

describe('checkListen', () => {
  const ok = () => ({
    _readme: 'x',
    anyHost: '*',
    maxExtraAddresses: 8,
    addressSources: { listen: 'a', extra: 'b', merged: 'c' },
  })

  it('accepts the shipped shape', () => {
    expect(checkListen(ok())).toEqual({})
  })

  // listenset.Parse checks the wildcard token before an address or host name.
  // A sentinel that resembles a host would hide that host.
  it('rejects an anyHost spelled like a host', () => {
    expectContractError(() => checkListen({
      ...ok(),
      anyHost: '0.0.0.0',
    }), 'is spelled like a host')
    expectContractError(() => checkListen({
      ...ok(),
      anyHost: '::',
    }), 'is spelled like a host')
    expectContractError(() => checkListen({
      ...ok(),
      anyHost: 'any',
    }), 'is spelled like a host')
    expectContractError(() => checkListen({
      ...ok(),
      anyHost: 'fe80::1%en0',
    }), 'is spelled like a host')
  })

  it('rejects a cap that is not a positive integer', () => {
    expectContractError(() => checkListen({
      ...ok(),
      maxExtraAddresses: 0,
    }), 'integer >= 1')
    expectContractError(() => checkListen({
      ...ok(),
      maxExtraAddresses: 2.5,
    }), 'integer >= 1')
  })

  // A token without a name-table entry emits nothing. One side could compile
  // against a constant that the other side lacks.
  it('rejects a source token no name table renders', () => {
    expectContractError(
      () => checkListen({
        ...ok(),
        addressSources: {
          ...ok().addressSources,
          proxied: 'd',
        },
      }),
      'has no LISTEN_SOURCE_GO_NAMES entry',
    )
  })

  it('rejects a name-table entry with no token', () => {
    expectContractError(
      () => checkListen({
        ...ok(),
        addressSources: { listen: 'a', extra: 'b' },
      }),
      'matches no addressSources key',
    )
  })
})

describe('emitGoListen and emitTsListen', () => {
  const l = {
    _readme: 'x',
    anyHost: '*',
    maxExtraAddresses: 8,
    addressSources: { listen: 'a', extra: 'b', merged: 'c' },
  }

  it('emits the cap and the wildcard on both sides', () => {
    const go = emitGoListen(l)
    expect(go).toContain('ListenAnyHost = "*"')
    expect(go).toContain('MaxExtraListenAddresses = 8')
    expect(go).toContain('AddressSourceMerged = "merged"')

    const ts = emitTsListen(l)
    expect(ts).toContain('export const LISTEN_ANY_HOST = "*" as const')
    expect(ts).toContain('export const MAX_EXTRA_LISTEN_ADDRESSES = 8')
    expect(ts).toContain('export const ADDRESS_SOURCE_MERGED = "merged" as const')
  })

  it('is deterministic', () => {
    expect(emitGoListen(l)).toBe(emitGoListen(l))
    expect(emitTsListen(l)).toBe(emitTsListen(l))
  })
})

describe('trusted proxy contract', () => {
  it('accepts the shipped provider catalogue', () => {
    expect(checkTrustedProxies(TRUSTED_PROXIES)).toEqual({})
  })

  it('rejects a provider token that differs from its key', () => {
    expectContractError(
      () => checkTrustedProxies({
        ...TRUSTED_PROXIES,
        providers: {
          ...TRUSTED_PROXIES.providers,
          cloudflare: { ...TRUSTED_PROXIES.providers.cloudflare, token: 'other' },
        },
      }),
      'token must equal',
    )
  })

  it('emits the cap and provider metadata for both languages', () => {
    const go = emitGoTrustedProxies(TRUSTED_PROXIES)
    expect(go).toContain('const MaxTrustedProxySelectors = 32')
    expect(go).toContain('TrustedProxyProviderCloudflare = "cloudflare"')
    expect(go).toContain('{Token: "cloudfront", Label: "AWS CloudFront"')
    const ts = emitTsTrustedProxies(TRUSTED_PROXIES)
    expect(ts).toContain('MAX_TRUSTED_PROXY_SELECTORS = 32')
    expect(ts).toContain('{ token: "cloudflare", label: "Cloudflare"')
  })
})

describe('trusted link contract', () => {
  it('accepts the shipped trusted link rules', () => {
    expect(checkTrustedLinks(TRUSTED_LINKS)).toEqual({})
  })

  it('rejects invalid caps, uppercase or duplicate domains, and single-label wildcard suffixes', () => {
    expectContractError(
      () => checkTrustedLinks({ ...TRUSTED_LINKS, maxDomains: 0 }),
      'maxDomains must be an integer >= 1',
    )
    expectContractError(
      () => checkTrustedLinks({ ...TRUSTED_LINKS, maxDomainLength: 254 }),
      'maxDomainLength must be an integer in 1..253',
    )
    expectContractError(
      () => checkTrustedLinks({ ...TRUSTED_LINKS, defaultDomains: ['GitHub.com'] }),
      'must be trimmed and lowercase',
    )
    expectContractError(
      () => checkTrustedLinks({ ...TRUSTED_LINKS, defaultDomains: ['github.com', 'github.com'] }),
      'duplicate',
    )
    expectContractError(
      () => checkTrustedLinks({ ...TRUSTED_LINKS, disallowedWildcardSuffixes: ['com'] }),
      'at least two valid ASCII labels',
    )
  })

  it('emits caps, defaults, and disallowed wildcard suffixes for both languages', () => {
    const go = emitGoTrustedLinks(TRUSTED_LINKS)
    expect(go).toContain(`MaxTrustedLinkDomains = ${TRUSTED_LINKS.maxDomains}`)
    expect(go).toContain(`MaxTrustedLinkDomainLength = ${TRUSTED_LINKS.maxDomainLength}`)
    expect(go).toContain('"github.com",')
    expect(go).toContain('"co.uk",')
    expect(go).toContain('"github.io",')

    const ts = emitTsTrustedLinks(TRUSTED_LINKS)
    expect(ts).toContain(`MAX_TRUSTED_LINK_DOMAINS = ${TRUSTED_LINKS.maxDomains}`)
    expect(ts).toContain(`MAX_TRUSTED_LINK_DOMAIN_LENGTH = ${TRUSTED_LINKS.maxDomainLength}`)
    expect(ts).toContain('"github.com",')
    expect(ts).toContain('"co.uk",')
    expect(ts).toContain('"github.io",')
  })
})

describe('usernameConstName', () => {
  // The schema admits a hyphen and no language admits one in an identifier.
  it('folds a hyphen the identifier cannot carry', () => {
    expect(usernameConstName('solo')).toBe('USERNAME_SOLO')
    expect(usernameConstName('read-only')).toBe('USERNAME_READ_ONLY')
  })
})

describe('generate', () => {
  it('emits the shipped domains from the real contracts dir', () => {
    const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)
    expect(Object.keys(files).sort()).toEqual([
      'backend/generated/contracts/acp-protocol.go',
      'backend/generated/contracts/agent-input.go',
      'backend/generated/contracts/antigravity-protocol.go',
      'backend/generated/contracts/artifact-kinds.go',
      'backend/generated/contracts/artifacts.go',
      'backend/generated/contracts/attachment-media.go',
      'backend/generated/contracts/automations.go',
      'backend/generated/contracts/background-task-roles.go',
      'backend/generated/contracts/browser-activity.go',
      'backend/generated/contracts/browser-documents.go',
      'backend/generated/contracts/browser-files.go',
      'backend/generated/contracts/browser-pick.go',
      'backend/generated/contracts/browser-viewport.go',
      'backend/generated/contracts/captcha.go',
      'backend/generated/contracts/chat-history.go',
      'backend/generated/contracts/claude-protocol.go',
      'backend/generated/contracts/codex-protocol.go',
      'backend/generated/contracts/commandcode-protocol.go',
      'backend/generated/contracts/control-answer.go',
      'backend/generated/contracts/copilot-protocol.go',
      'backend/generated/contracts/deepseek-harness-protocol.go',
      'backend/generated/contracts/design-tokens.go',
      'backend/generated/contracts/desktop.go',
      'backend/generated/contracts/devin-protocol.go',
      'backend/generated/contracts/external-apps.go',
      'backend/generated/contracts/file-read.go',
      'backend/generated/contracts/generation-trace.go',
      'backend/generated/contracts/grok-protocol.go',
      'backend/generated/contracts/headers.go',
      'backend/generated/contracts/hermes-protocol.go',
      'backend/generated/contracts/listen.go',
      'backend/generated/contracts/mcp-elicitation.go',
      'backend/generated/contracts/memory.go',
      'backend/generated/contracts/mentions.go',
      'backend/generated/contracts/muse-protocol.go',
      'backend/generated/contracts/ohmypi-protocol.go',
      'backend/generated/contracts/opencode-native-protocol.go',
      'backend/generated/contracts/pagination.go',
      'backend/generated/contracts/pi-protocol.go',
      'backend/generated/contracts/providers.go',
      'backend/generated/contracts/qoder-protocol.go',
      'backend/generated/contracts/retry.go',
      'backend/generated/contracts/scopes.go',
      'backend/generated/contracts/search.go',
      'backend/generated/contracts/session-info.go',
      'backend/generated/contracts/side-chat.go',
      'backend/generated/contracts/tab-close.go',
      'backend/generated/contracts/tab-names.go',
      'backend/generated/contracts/tab-types.go',
      'backend/generated/contracts/terminal.go',
      'backend/generated/contracts/theme.go',
      'backend/generated/contracts/tool-kinds.go',
      'backend/generated/contracts/trusted-links.go',
      'backend/generated/contracts/trusted-proxies.go',
      'backend/generated/contracts/user-settings.go',
      'backend/generated/contracts/validate.go',
      'backend/generated/contracts/wire.go',
      'backend/generated/contracts/worker-appearance.go',
      'backend/generated/contracts/worker-vocab.go',
      'backend/generated/contracts/workspace-trust.go',
      'backend/generated/contracts/zcode-protocol.go',
      'desktop/rust/src/generated/contracts.rs',
      'frontend/src/generated/contracts/acp-protocol.ts',
      'frontend/src/generated/contracts/agent-input.ts',
      'frontend/src/generated/contracts/antigravity-protocol.ts',
      'frontend/src/generated/contracts/artifact-kinds.ts',
      'frontend/src/generated/contracts/artifacts.ts',
      'frontend/src/generated/contracts/attachment-media.ts',
      'frontend/src/generated/contracts/automations.ts',
      'frontend/src/generated/contracts/background-task-roles.ts',
      'frontend/src/generated/contracts/browser-activity.ts',
      'frontend/src/generated/contracts/browser-documents.ts',
      'frontend/src/generated/contracts/browser-files.ts',
      'frontend/src/generated/contracts/browser-pick.ts',
      'frontend/src/generated/contracts/browser-viewport.ts',
      'frontend/src/generated/contracts/captcha.ts',
      'frontend/src/generated/contracts/chat-history.ts',
      'frontend/src/generated/contracts/claude-protocol.ts',
      'frontend/src/generated/contracts/codex-protocol.ts',
      'frontend/src/generated/contracts/commandcode-protocol.ts',
      'frontend/src/generated/contracts/control-answer.ts',
      'frontend/src/generated/contracts/copilot-protocol.ts',
      'frontend/src/generated/contracts/deepseek-harness-protocol.ts',
      'frontend/src/generated/contracts/design-tokens.ts',
      'frontend/src/generated/contracts/desktop.ts',
      'frontend/src/generated/contracts/devin-protocol.ts',
      'frontend/src/generated/contracts/external-apps.ts',
      'frontend/src/generated/contracts/file-read.ts',
      'frontend/src/generated/contracts/generation-trace.ts',
      'frontend/src/generated/contracts/grok-protocol.ts',
      'frontend/src/generated/contracts/headers.ts',
      'frontend/src/generated/contracts/hermes-protocol.ts',
      'frontend/src/generated/contracts/listen.ts',
      'frontend/src/generated/contracts/mcp-elicitation.ts',
      'frontend/src/generated/contracts/memory.ts',
      'frontend/src/generated/contracts/mentions.ts',
      'frontend/src/generated/contracts/muse-protocol.ts',
      'frontend/src/generated/contracts/ohmypi-protocol.ts',
      'frontend/src/generated/contracts/opencode-native-protocol.ts',
      'frontend/src/generated/contracts/pagination.ts',
      'frontend/src/generated/contracts/pi-protocol.ts',
      'frontend/src/generated/contracts/provider-frame-kinds.ts',
      'frontend/src/generated/contracts/providers.ts',
      'frontend/src/generated/contracts/qoder-protocol.ts',
      'frontend/src/generated/contracts/retry.ts',
      'frontend/src/generated/contracts/scopes.ts',
      'frontend/src/generated/contracts/search.ts',
      'frontend/src/generated/contracts/session-info.ts',
      'frontend/src/generated/contracts/side-chat.ts',
      'frontend/src/generated/contracts/tab-close.ts',
      'frontend/src/generated/contracts/tab-names.ts',
      'frontend/src/generated/contracts/tab-types.ts',
      'frontend/src/generated/contracts/terminal.ts',
      'frontend/src/generated/contracts/theme-default.ts',
      'frontend/src/generated/contracts/tool-kinds.ts',
      'frontend/src/generated/contracts/trusted-links.ts',
      'frontend/src/generated/contracts/trusted-proxies.ts',
      'frontend/src/generated/contracts/user-settings.ts',
      'frontend/src/generated/contracts/validate.ts',
      'frontend/src/generated/contracts/wire.ts',
      'frontend/src/generated/contracts/word-slugs.ts',
      'frontend/src/generated/contracts/worker-appearance.ts',
      'frontend/src/generated/contracts/worker-vocab.ts',
      'frontend/src/generated/contracts/workspace-trust.ts',
      'frontend/src/generated/contracts/zcode-protocol.ts',
    ])
  })

  it('emits each artifact limit once in both languages', () => {
    const contract = JSON.parse(readFileSync(new URL('../contracts/artifacts.json', import.meta.url), 'utf8'))
    const schema = JSON.parse(readFileSync(new URL('../contracts/artifacts.schema.json', import.meta.url), 'utf8'))
    expect(Object.keys(contract).sort()).toEqual([...schema.required].sort())
    expect(Object.keys(schema.properties).sort()).toEqual([...schema.required].sort())
    expect(schema.additionalProperties).toBe(false)

    const go = emitGoArtifacts(contract)
    const ts = emitTsArtifacts(contract)
    const limits = Object.entries(contract).filter(([key]) => key !== '_readme').sort()
    const goLimits = Array.from(go.matchAll(/^const ([A-Z]\w+) = (\d+)$/gm), ([, name, value]) => [
      name[0].toLowerCase() + name.slice(1),
      Number(value),
    ])
    const tsLimits = Array.from(ts.matchAll(/^export const ([A-Z][A-Z0-9_]+) = (\d+) as const$/gm), ([, name, value]) => [
      name.toLowerCase().replace(/_([a-z])/g, (_, letter) => letter.toUpperCase()),
      Number(value),
    ])
    expect(go.match(/^const /gm)).toHaveLength(limits.length)
    expect(ts.match(/^export const /gm)).toHaveLength(limits.length)
    expect(goLimits.sort()).toEqual(limits)
    expect(tsLimits.sort()).toEqual(limits)
  })

  it('reports invalid browser-viewport limits as a ContractError', () => {
    const dir = contractScratchDirectory('browser-viewport-invalid')
    try {
      cpSync(join(ROOT, 'contracts'), dir, { recursive: true })
      const viewportPath = join(dir, 'browser-viewport.json')
      const viewport = JSON.parse(readFileSync(viewportPath, 'utf8'))
      viewport.minSizePx = viewport.maxSizePx + 1
      writeFileSync(viewportPath, JSON.stringify(viewport, null, 2))
      expect(() => generate(dir, DESCRIPTOR)).toThrow(ContractError)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('validates and emits browser-activity and browser-viewport contracts', () => {
    const activity = JSON.parse(readFileSync(new URL('../contracts/browser-activity.json', import.meta.url), 'utf8'))
    const viewport = JSON.parse(readFileSync(new URL('../contracts/browser-viewport.json', import.meta.url), 'utf8'))
    expect(() => checkBrowserActivity(activity)).not.toThrow()
    expect(() => checkBrowserActivity({ maxEntries: 0 })).toThrow(ContractError)
    expect(() => checkBrowserActivity({ maxEntries: 1.5 })).toThrow(ContractError)
    expect(emitGoBrowserActivity(activity)).toContain(`const BrowserActivityMaxEntries = ${activity.maxEntries}`)
    expect(emitTsBrowserActivity(activity)).toContain(`export const BROWSER_ACTIVITY_MAX_ENTRIES = ${activity.maxEntries} as const`)

    expect(() => checkBrowserViewport(viewport)).not.toThrow()
    expect(() => checkBrowserViewport({ ...viewport, minSizePx: 0 })).toThrow(ContractError)
    expect(() => checkBrowserViewport({ ...viewport, maxSizePx: 0 })).toThrow(ContractError)
    expect(() => checkBrowserViewport({ ...viewport, minSizePx: viewport.maxSizePx + 1 })).toThrow(ContractError)
    expect(() => checkBrowserViewport({ ...viewport, maxDeviceScaleFactor: 0 })).toThrow(ContractError)
    expect(emitGoBrowserViewport(viewport)).toContain(`\tBrowserViewportMinSizePx            = ${viewport.minSizePx}\n\tBrowserViewportMaxSizePx            = ${viewport.maxSizePx}\n\tBrowserViewportMaxDeviceScaleFactor = ${viewport.maxDeviceScaleFactor}`)
    expect(emitTsBrowserViewport(viewport)).toContain(`export const BROWSER_VIEWPORT_MAX_DEVICE_SCALE_FACTOR = ${viewport.maxDeviceScaleFactor} as const`)
  })

  it('validates artifact-kinds enum coverage, defaults, unique extensions, and emitters', () => {
    const contract = JSON.parse(readFileSync(new URL('../contracts/artifact-kinds.json', import.meta.url), 'utf8'))
    const kinds = Object.keys(contract.artifactKinds)
    expect(() => checkArtifactKinds(contract, kinds)).not.toThrow()
    expect(() => checkArtifactKinds(contract, [...kinds, 'ARTIFACT_KIND_EXTRA'])).toThrow(ContractError)

    const removedFromProto = structuredClone(contract)
    removedFromProto.artifactKinds.ARTIFACT_KIND_REMOVED = { inferExtensions: [], defaultExtension: '.x' }
    expect(() => checkArtifactKinds(removedFromProto, kinds)).toThrow('matches no ArtifactKind enum value')

    const nonEmptyUnspecified = structuredClone(contract)
    nonEmptyUnspecified.artifactKinds.ARTIFACT_KIND_UNSPECIFIED.defaultExtension = '.bin'
    expect(() => checkArtifactKinds(nonEmptyUnspecified, kinds)).toThrow('ARTIFACT_KIND_UNSPECIFIED must carry an empty defaultExtension')

    const unspecifiedWithExt = structuredClone(contract)
    unspecifiedWithExt.artifactKinds.ARTIFACT_KIND_UNSPECIFIED.inferExtensions = ['.foo']
    expect(() => checkArtifactKinds(unspecifiedWithExt, kinds)).toThrow('ARTIFACT_KIND_UNSPECIFIED must carry an empty defaultExtension')

    const missingDefault = structuredClone(contract)
    missingDefault.artifactKinds.ARTIFACT_KIND_MARKDOWN.defaultExtension = ''
    expect(() => checkArtifactKinds(missingDefault, kinds)).toThrow('must carry a non-empty defaultExtension')

    const duplicateExt = structuredClone(contract)
    duplicateExt.artifactKinds.ARTIFACT_KIND_PDF.inferExtensions.push('.md')
    expect(() => checkArtifactKinds(duplicateExt, kinds)).toThrow('claimed by both')

    const goCode = emitGoArtifactKinds(contract, kinds)
    expect(goCode).toContain('ArtifactKindByExtension')
    expect(goCode).toContain('".md":')
    expect(goCode).toContain('ArtifactKindDefaultExtension')
    const tsCode = emitTsArtifactKinds(contract, kinds)
    expect(tsCode).toContain('ARTIFACT_KIND_BY_EXTENSION')
    expect(tsCode).toContain('".md": ArtifactKind.MARKDOWN')
    expect(tsCode).toContain('ARTIFACT_KIND_DEFAULT_EXTENSION')
  })

  it('preserves the canonical supplement type of each provider', () => {
    const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)
    const types = {
      'deepseek-harness-protocol': 'DeepseekHarnessSupplement',
      'acp-protocol': 'ACPSupplementField',
      'codex-protocol': 'CodexSupplementField',
      'pi-protocol': 'PiSupplementField',
      'ohmypi-protocol': 'OhMyPiSupplementField',
      'devin-protocol': 'DevinSupplementField',
    }
    for (const [domain, type] of Object.entries(types)) {
      const output = files[`frontend/src/generated/contracts/${domain}.ts`]
      expect(output).toContain(`export type ${type} =`)
      expect(output).not.toContain('export type ZCodeSupplementField =')
    }
  })

  // These two domains use the shared PROVIDER_PROTOCOLS path. These assertions
  // verify the output that their old custom emitters did not supply.
  it('emits the shared provider-protocol shape for the newest domains', () => {
    const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)

    // Emit one TypeScript union for each table. The old Copilot emitter omitted it.
    const copilotTs = files['frontend/src/generated/contracts/copilot-protocol.ts']
    expect(copilotTs).toContain('export type CopilotPermissionMode =')
    expect(copilotTs).toContain('export type CopilotApprovalScope =')
    // Preserve the identifiers that both languages import.
    expect(copilotTs).toContain('export const COPILOT_PERMISSION_MODE = {')
    expect(files['backend/generated/contracts/copilot-protocol.go'])
      .toContain('CopilotPermissionModeAllowAll = "allow-all"')
    // LeapMux owns some of the Copilot identifiers. The domain therefore overrides
    // the shared header instead of assigning every value to the vendor.
    expect(files['backend/generated/contracts/copilot-protocol.go'])
      .not
      .toContain('vendor owns\n// the values')

    // Claude modes were the last manual permission vocabulary in both languages.
    // The plugin and worker now read this table.
    expect(files['backend/generated/contracts/claude-protocol.go'])
      .toContain('ClaudeModeBypassPermissions = "bypassPermissions"')
    expect(files['frontend/src/generated/contracts/claude-protocol.ts'])
      .toContain('export const CLAUDE_DEFAULT_MODE = CLAUDE_MODE.Default')
  })

  // hiddenSystemSubtypes is a goSlice table: its MEMBERSHIP crosses the boundary.
  // providers/claude/output.go iterates the ordered Go slice to skip the subtypes
  // it never persists, and the claude plugin derives the same set with
  // Object.values(). A member that reaches one side alone leaves the worker
  // persisting rows the browser hides, with no failure on either side.
  it('emits the hidden system subtypes as one membership in both languages', () => {
    const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)
    const go = files['backend/generated/contracts/claude-protocol.go']
    const ts = files['frontend/src/generated/contracts/claude-protocol.ts']
    const subtypes = readContract('claude-protocol').hiddenSystemSubtypes
    // The slice lists every table key under the name its Go reader iterates.
    const slice = /var ClaudeHiddenSystemSubtypeKeys = \[\]string\{\n([\s\S]*?)\n\}/.exec(go)?.[1] ?? ''
    const listed = slice.split('\n').map(line => line.trim()).filter(line => line !== '')
    expect(listed).toEqual(Object.keys(subtypes).map(key => `ClaudeHiddenSystemSubtype${key},`))
    // providers/claude/output.go parses the permission-check frame by this name,
    // although it never persists the row.
    expect(go).toMatch(/ClaudeHiddenSystemSubtypePermissionCheckStatus\s+=\s+"permission_check_status"/)
    // The TS table carries the same membership and spellings for the browser's set.
    const rows = Object.entries(subtypes).map(([key, token]) => `  ${key}: ${JSON.stringify(token)},`).join('\n')
    expect(ts).toContain(`export const CLAUDE_HIDDEN_SYSTEM_SUBTYPE = {\n${rows}\n} as const`)
  })

  // The zcode provider and its plugin dispatch on these words: the goal lifecycle
  // in providers/zcode/goal.go, the side-query and lifecycle classification in
  // its output.go and provider.go, and the browser rows in the zcode extractors.
  // Pin the generated names those readers import, so a wrong table registration
  // fails here instead of at a Go or TypeScript build.
  it('emits the zcode dispatch vocabulary under the names its readers import', () => {
    const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)
    const go = files['backend/generated/contracts/zcode-protocol.go']
    const ts = files['frontend/src/generated/contracts/zcode-protocol.ts']
    for (const [name, token] of [
      ['ZCodeQuerySourceMainTurn', 'main_turn'],
      ['ZCodeStopReasonToolInternal', 'tool_internal'],
      ['ZCodeCompactionStatusInterrupted', 'interrupted'],
      ['ZCodeGoalVerificationStatusFailedClosed', 'failed_closed'],
      ['ZCodeGoalActionCleared', 'cleared'],
      ['ZCodeNetworkStatusRetryScheduled', 'model_retry_scheduled'],
      ['ZCodeHookRunOutcomeBlocked', 'blocked'],
      ['ZCodeModelSelectionOriginRegistryFallback', 'registryFallback'],
    ]) {
      expect(go).toMatch(new RegExp(`\\b${name}\\s+=\\s+${JSON.stringify(token)}`))
    }
    for (const symbol of [
      'ZCODE_QUERY_SOURCE',
      'ZCODE_STOP_REASON',
      'ZCODE_COMPACTION_STATUS',
      'ZCODE_GOAL_VERIFICATION_STATUS',
      'ZCODE_NETWORK_STATUS',
      'ZCODE_HOOK_RUN_OUTCOME',
      'ZCODE_MODEL_SELECTION_ORIGIN',
    ]) {
      expect(ts).toContain(`export const ${symbol} = {`)
    }
    expect(ts).toContain('MainTurn: "main_turn",')
    expect(ts).toContain('FailedClosed: "failed_closed",')
  })

  // The lint reads this list, so each marked table of the real contracts must reach it.
  it('collects the frame kinds of the real contracts', () => {
    const kinds = generate(join(ROOT, 'contracts'), DESCRIPTOR)['frontend/src/generated/contracts/provider-frame-kinds.ts']
    expect(kinds).toContain('{ literal: "session.idle", match: "name", source: "copilot-protocol events" },')
    expect(kinds).toContain('{ literal: "session.canvas.", match: "prefix", source: "copilot-protocol eventPrefixes" },')
    expect(kinds).toContain('{ literal: "compact_boundary", match: "name", source: "claude-protocol systemSubtypes" },')
    // A tool name is not a frame kind, so the Copilot tool table stays out.
    expect(kinds).not.toContain('source: "copilot-protocol tools"')
  })

  it('fails loudly when a registered domain is missing its contract file', () => {
    // An incorrect contracts/<name>.json path once skipped its emitter.
    // sync-generated then removed the outputs as orphans. The compiler reported
    // the generated code instead of the missing contract. Report the contract
    // path during generation.
    const partial = contractScratchDirectory('contracts-partial-')
    try {
      cpSync(join(ROOT, 'contracts'), partial, { recursive: true })
      rmSync(join(partial, 'desktop.json'))
      expectContractError(() => generate(partial, DESCRIPTOR), 'desktop.json')
    }
    finally {
      rmSync(partial, { recursive: true, force: true })
    }
  })

  it('fails loudly when a contract file no domain reads is added', () => {
    // Schema validation alone accepts an unregistered contract.
    // A contract without a DOMAINS entry emits nothing. Require registration before validation can report success.
    const extra = contractScratchDirectory('contracts-extra-')
    try {
      cpSync(join(ROOT, 'contracts'), extra, { recursive: true })
      writeFileSync(join(extra, 'not-registered.json'), '{"_readme":"x"}')
      expectContractError(() => generate(extra, DESCRIPTOR), 'not-registered.json')
    }
    finally {
      rmSync(extra, { recursive: true, force: true })
    }
  })

  it('reads the real contracts dir with no unregistered file', () => {
    expect(() => generate(join(ROOT, 'contracts'), DESCRIPTOR)).not.toThrow()
  })

  // golangci-lint skips a generated file, and the generator does not format its
  // output. An emitter that indents with spaces, or that pads one column by hand,
  // therefore ships a file that `gofmt -l` reports, and no other check fails. The
  // check reads the real contracts, because their keys and values set the widths
  // that gofmt aligns.
  it('emits Go that gofmt leaves unchanged', () => {
    const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)
    const goPaths = Object.keys(files).filter(path => path.endsWith('.go'))
    expect(goPaths.length).toBeGreaterThan(0)
    const directory = contractScratchDirectory('contracts-gofmt-')
    try {
      for (const path of goPaths) {
        const target = join(directory, path)
        mkdirSync(dirname(target), { recursive: true })
        writeFileSync(target, files[path])
      }
      const gofmt = gofmtCommand()
      const listed = spawnSync(gofmt, ['-l', directory], { encoding: 'utf8' })
      expect(listed.error).toBeUndefined()
      // gofmt exits with 2 when it cannot parse a file, and it identifies the file on stderr.
      expect(listed.status, listed.stderr).toBe(0)
      const unformatted = listed.stdout.split('\n')
        .filter(line => line !== '')
        .map(line => relative(directory, line).replaceAll('\\', '/'))
      const diff = unformatted.length === 0
        ? ''
        : spawnSync(gofmt, ['-d', directory], { encoding: 'utf8' }).stdout
      expect(unformatted, diff).toEqual([])
    }
    finally {
      rmSync(directory, { recursive: true, force: true })
    }
  })

  it('rejects a repeated provider protocol registration before reading its tables', () => {
    const first = PROVIDER_PROTOCOLS[0]
    const second = PROVIDER_PROTOCOLS[1]
    const originalName = second.name
    try {
      second.name = first.name
      expectContractError(() => generate(join(ROOT, 'contracts'), DESCRIPTOR), 'repeated provider protocol registration')
    }
    finally {
      second.name = originalName
    }
  })
})

describe('checkProviderStructs', () => {
  // This fixture supplies every field that a struct requires.
  // The real contract tests retain all other fields to detect unrelated failures.
  const spec = {
    name: 'probe-protocol',
    goPrefix: 'Probe',
    tsPrefix: 'PROBE',
    title: 'Probe',
    tables: [
      {
        key: 'supplement',
        goTable: 'Supplement',
        tsTable: 'SUPPLEMENT',
        tsType: 'ProbeSupplementField',
        doc: 'x',
      },
      {
        key: 'nested',
        goTable: 'Nested',
        tsTable: 'NESTED',
        tsType: 'ProbeNestedField',
        doc: 'y',
      },
    ],
  }
  const contract = over => ({
    supplement: { ToolCallID: 'toolCallId', Output: 'output' },
    nested: { Path: 'path' },
    ...over,
  })
  const withStructs = structs => contract({ structs })

  it('accepts a struct whose every field identifies a key of its table', () => {
    expect(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: 'string' },
        ],
      },
    }))).not.toThrow()
  })

  it('accepts a field that specifies its own table for a nested record', () => {
    expect(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: 'string' },
          { key: 'Path', type: 'string', table: 'nested' },
        ],
      },
    }))).not.toThrow()
  })

  // A field without a table key emits a tag that the browser never reads.
  // Reject it to keep both readers consistent.
  it('rejects a field that identifies no key of its table', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'Missing', type: 'string' },
        ],
      },
    })), 'is not a key of the supplement table')
  })

  // The emitter aligns the fields of a struct by the widest one, so a struct
  // must state at least one field.
  it('rejects a struct that lists no field', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [],
      },
    })), 'structs.Probe lists no field')
  })

  // A struct without a field list reaches the same check, so the generator
  // reports the contract instead of failing on the absent list.
  it('rejects a struct that states no field list', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
      },
    })), 'structs.Probe lists no field')
  })

  it('rejects a table the domain does not declare', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'absent',
        fields: [
          { key: 'ToolCallID', type: 'string' },
        ],
      },
    })), 'is not a declared table')
  })

  it('rejects a Go type a generated struct may not take', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: 'chan int' },
        ],
      },
    })), 'is not one a generated struct may take')
  })

  it.each(['int64', '*int64'])('accepts the fixed-width integer field type %s', (type) => {
    expect(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type },
        ],
      },
    }))).not.toThrow()
  })

  it('rejects a reference to a struct the domain does not declare', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: '#Absent' },
        ],
      },
    })), 'which this domain does not declare')
  })

  it('rejects one key listed twice', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: 'string' },
          { key: 'ToolCallID', type: 'string' },
        ],
      },
    })), 'lists ToolCallID twice')
  })

  // A struct with a constant's name redeclares it.
  // The compiler reports the generated file without identifying its contract.
  it('rejects a struct name that collides with a constant the domain emits', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      ProbeSupplementOutput: {
        table: 'supplement',
        fields: [
          { key: 'Output', type: 'string' },
        ],
      },
    })), 'takes the name of a generated declaration this domain already emits')
  })

  // emitGoProviderProtocol emits var <Prefix><Table>Keys for a goSlice table.
  // That variable shares its package with the structs.
  // Check its name also to prevent a generated declaration collision.
  it('rejects a struct name that collides with a goSlice key slice', () => {
    const sliced = {
      ...spec,
      tables: [
        { ...spec.tables[0], goSlice: true },
        spec.tables[1],
      ],
    }
    expectContractError(() => checkProviderStructs(sliced, withStructs({
      ProbeSupplementKeys: {
        table: 'supplement',
        fields: [
          { key: 'Output', type: 'string' },
        ],
      },
    })), 'takes the name of a generated declaration this domain already emits')
  })

  // A #Name field embeds its value. Go rejects a cycle as an invalid recursive type.
  // Detect the cycle before generation produces a file that cannot compile.
  it('rejects a struct that refers to itself by value', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: '#Probe' },
        ],
      },
    })), 'is a cycle of by-value references')
  })

  it('rejects a cycle that runs through a second struct', () => {
    expectContractError(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: '#Other' },
        ],
      },
      Other: {
        table: 'nested',
        fields: [
          { key: 'Path', type: '#Probe' },
        ],
      },
    })), 'Probe -> Other -> Probe')
  })

  // A slice header and a map header are pointers, so either one breaks the recursion
  // and Go compiles the struct.
  it('accepts a self-reference behind a slice', () => {
    expect(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: '[]#Probe' },
        ],
      },
    }))).not.toThrow()
  })

  it('accepts a self-reference behind a map', () => {
    expect(() => checkProviderStructs(spec, withStructs({
      Probe: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: 'map[string]#Probe' },
        ],
      },
    }))).not.toThrow()
  })

  // Two structs can refer to the same third struct without a cycle.
  // A second visit alone does not prove a cycle.
  it('accepts two structs that refer to the same third one', () => {
    expect(() => checkProviderStructs(spec, withStructs({
      Leaf: {
        table: 'nested',
        fields: [
          { key: 'Path', type: 'string' },
        ],
      },
      Left: {
        table: 'supplement',
        fields: [
          { key: 'ToolCallID', type: '#Leaf' },
        ],
      },
      Right: {
        table: 'supplement',
        fields: [
          { key: 'Output', type: '#Leaf' },
        ],
      },
    }))).not.toThrow()
  })

  it('accepts a domain that declares no struct at all', () => {
    expect(() => checkProviderStructs(spec, contract())).not.toThrow()
  })
})

describe('emitted structs', () => {
  const files = generate(join(ROOT, 'contracts'), DESCRIPTOR)

  // The tags come from the table, so the struct and the browser's reader move together.
  it('takes each json tag from the contract table', () => {
    const go = files['backend/generated/contracts/codex-protocol.go']
    expect(go).toContain('type CodexToolSupplement struct {')
    expect(go).toContain('ItemID           string `json:"itemId"`')
    expect(go).toContain('AggregatedOutput string `json:"aggregatedOutput"`')
  })

  // A rename reaches the browser only through a table that the browser reads, so the
  // comment of a struct whose table only the worker reads names no browser reader.
  it('names the browser reader only for a table that the browser reads', () => {
    const struct = (go, name) => go.slice(0, go.indexOf(`type ${name} struct {`)).split('\n\n').at(-1)
    const browser = 'reaches this struct and the browser\'s reader in ONE change.'
    const codex = struct(files['backend/generated/contracts/codex-protocol.go'], 'CodexToolSupplement')
    expect(codex).toContain(browser)
  })

  it('carries omitempty only where the contract asks for it', () => {
    const go = files['backend/generated/contracts/pi-protocol.go']
    expect(go).toMatch(/ToolCallID\s+string\s+`json:"toolCallId"`/)
    expect(go).toMatch(/PartialResult\s+json\.RawMessage\s+`json:"partialResult,omitempty"`/)
    expect(files['backend/generated/contracts/codex-protocol.go'])
      .toMatch(/Input\s+\*string\s+`json:"input"`/)
  })

  it('omits complete-output storage structs after their provider readers are removed', () => {
    for (const name of ['claude', 'copilot']) {
      const go = files[`backend/generated/contracts/${name}-protocol.go`]
      const ts = files[`frontend/src/generated/contracts/${name}-protocol.ts`]
      expect(go).not.toMatch(/type \w*(?:OutputFile|CompleteOutput)\w* struct/u)
      expect(ts).not.toMatch(/export const \w+_(?:SUPPLEMENT|OUTPUT_FILE)\b/u)
    }
  })

  it('generates the exact DeepSeek image receipt keys for both languages', () => {
    const go = files['backend/generated/contracts/deepseek-harness-protocol.go']
    const ts = files['frontend/src/generated/contracts/deepseek-harness-protocol.ts']
    expect(go).toMatch(/DeepseekHarnessImageReceiptFieldCallID\s+=\s+"callId"/u)
    expect(go).toMatch(/DeepseekHarnessImageReceiptFieldToolCallID\s+=\s+"toolCallId"/u)
    expect(ts).toContain('export const DEEPSEEK_HARNESS_IMAGE_RECEIPT_FIELD')
    expect(ts).toContain('export const DEEPSEEK_HARNESS_IMAGE_POSITION_FIELD')
    expect(ts).toContain('export const DEEPSEEK_HARNESS_IMAGE_REFERENCE_FIELD')
    expect(ts).toContain('export const DEEPSEEK_HARNESS_IMAGE_VALUE_FIELD')
    expect(ts).not.toContain('OutputFile:')
  })

  it('imports encoding/json only for a domain whose structs need it', () => {
    expect(files['backend/generated/contracts/pi-protocol.go']).toContain('import "encoding/json"')
    expect(files['backend/generated/contracts/codex-protocol.go']).toContain('import "encoding/json"')
    expect(files['backend/generated/contracts/claude-protocol.go']).not.toContain('import "encoding/json"')
  })

  const probe = {
    name: 'probe-protocol',
    goPrefix: 'Probe',
    tsPrefix: 'PROBE',
    title: 'Probe',
    tables: [
      {
        key: 'fields',
        goTable: 'Field',
        tsTable: 'FIELD',
        tsType: 'ProbeField',
        doc: 'native fields',
      },
    ],
  }
  const probeContract = (type, omitempty) => ({
    fields: { Value: 'native_value' },
    structs: {
      ProbeValue: {
        table: 'fields',
        fields: [
          { key: 'Value', type, omitempty },
        ],
      },
    },
  })

  it.each([false, true])('preserves an explicit optional tag choice: %s', (omitempty) => {
    const go = emitGoProviderProtocol(probe, probeContract('*string', omitempty))
    expect(go).toContain(`Value *string \`json:"native_value${omitempty ? ',omitempty' : ''}"\``)
  })

  it.each([
    'string',
    '*string',
    'json.RawMessage',
    '[]json.RawMessage',
  ])('imports JSON only for the emitted field type: %s', (type) => {
    const go = emitGoProviderProtocol(probe, probeContract(type, false))
    expect(go.includes('import "encoding/json"')).toBe(type.includes('json.RawMessage'))
    expect(go).toContain(`Value ${type} \`json:"native_value"\``)
  })

  it('resolves a struct reference to the generated type', () => {
    expect(files['backend/generated/contracts/zcode-protocol.go'])
      .toMatch(/NativeTool\s+ZCodeStoredTool/)
  })
})

describe('checkUserSettings', () => {
  // Replace one setting and retain every other contract entry.
  // Each assertion requires the intended validation failure.
  const withSetting = (name, patch) => ({
    ...USER_SETTINGS,
    settings: {
      ...USER_SETTINGS.settings,
      [name]: {
        ...USER_SETTINGS.settings[name],
        ...patch,
      },
    },
  })

  it('accepts the shipped contract', () => {
    expect(() => checkUserSettings(USER_SETTINGS, DESKTOP_FOR_SETTINGS)).not.toThrow()
  })

  // The hub returns the default for an unset key. The browser uses that default also.
  // A default outside the vocabulary cannot survive parsing.
  it('rejects an enum default outside its own values', () => {
    expectContractError(
      () => checkUserSettings(withSetting('quakeOrientation', { default: 'diagonal' }), DESKTOP_FOR_SETTINGS),
      'is not one of its values',
    )
  })

  it('rejects a numeric default outside its own limits', () => {
    expectContractError(
      () => checkUserSettings(withSetting('quakeSizePercent', { default: 5 }), DESKTOP_FOR_SETTINGS),
      'is outside its limits',
    )
  })

  it('rejects a numeric limit that does not match the declared precision', () => {
    expectContractError(
      () => checkUserSettings(withSetting('terminalFontSize', { min: 6.005 }), DESKTOP_FOR_SETTINGS),
      'min must fit in 2 decimal places',
    )
  })

  it.each([2 ** 45, 2 ** 46])('rejects an unsafe decimal grid starting at %s', (min) => {
    expectContractError(
      () => checkUserSettings(withSetting('terminalFontSize', { min, default: min, max: min + 1 }), DESKTOP_FOR_SETTINGS),
      'too large to preserve every decimal step',
    )
  })

  it('rejects limits that are the wrong way round', () => {
    expectContractError(
      () => checkUserSettings(withSetting('quakeAnimationMs', { min: 2000, max: 0 }), DESKTOP_FOR_SETTINGS),
      'min must be below max',
    )
  })

  it('rejects two settings that claim one proto key', () => {
    expectContractError(
      () => checkUserSettings(withSetting('quakeSizePercent', { protoKey: 'quake_animation_ms' }), DESKTOP_FOR_SETTINGS),
      'two settings share the proto key',
    )
  })

  // The three desktop enums supply their defaults here.
  // desktop.json holds their tokens because the Rust shell reads them also.
  // Compare the contracts without copying their tokens.
  it('rejects a desktop default that desktop.json does not list', () => {
    expectContractError(
      () => checkUserSettings(withSetting('trayOnClose', { default: 'minimize' }), DESKTOP_FOR_SETTINGS),
      'is not a windowBehavior token',
    )
  })

  it('rejects a desktop block that does not exist', () => {
    expectContractError(
      () => checkUserSettings(withSetting('trayOnClose', { desktopSetting: 'trayOnExplode' }), DESKTOP_FOR_SETTINGS),
      'windowBehavior has no trayOnExplode block',
    )
  })
})

describe('checkProviders', () => {
  const PROVIDERS = readContract('providers')
  const ENUM = ['AGENT_PROVIDER_UNSPECIFIED', 'AGENT_PROVIDER_CLAUDE_CODE', 'AGENT_PROVIDER_CODEX']

  it('accepts coverage of every non-UNSPECIFIED enum value', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: {
          displayName: 'Claude Code',
          cliAlias: 'claude-code',
          executables: ['claude'],
          parseAliases: [],
        },
        AGENT_PROVIDER_CODEX: {
          displayName: 'Codex',
          cliAlias: 'codex',
          executables: ['codex', 'codex-x86_64-pc-windows-msvc'],
          parseAliases: [],
        },
      },
    }
    expect(() => checkProviders(p, ENUM)).not.toThrow()
  })

  // The Worker could never find an agent whose provider states no executable.
  it('rejects a provider without an executable', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: {
          displayName: 'Claude Code',
          cliAlias: 'claude-code',
          executables: [],
          parseAliases: [],
        },
        AGENT_PROVIDER_CODEX: {
          displayName: 'Codex',
          cliAlias: 'codex',
          executables: ['codex'],
          parseAliases: [],
        },
      },
    }
    expectContractError(() => checkProviders(p, ENUM), 'AGENT_PROVIDER_CLAUDE_CODE states no executable')
  })

  // Two providers that probe one name would each find the program of the other.
  it('rejects an executable that two providers probe', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: {
          displayName: 'Claude Code',
          cliAlias: 'claude-code',
          executables: ['agent'],
          parseAliases: [],
        },
        AGENT_PROVIDER_CODEX: {
          displayName: 'Codex',
          cliAlias: 'codex',
          executables: ['codex', 'agent'],
          parseAliases: [],
        },
      },
    }
    expectContractError(() => checkProviders(p, ENUM), 'executable "agent" is probed by both AGENT_PROVIDER_CLAUDE_CODE and AGENT_PROVIDER_CODEX')
  })

  it('emits the executables of each provider for Go and TypeScript, in the order of the contract', () => {
    const agentEnum = enumValues(DESCRIPTOR, 'leapmux/v1/agent.proto', 'AgentProvider')
    expect(emitGoProviders(PROVIDERS, agentEnum)).toMatch(/leapmuxv1\.AgentProvider_AGENT_PROVIDER_CODEX:\s+\{"codex", "codex-x86_64-pc-windows-msvc"\},/)
    expect(emitTsProviders(PROVIDERS, agentEnum, providerGroups)).toContain('[AgentProvider.COMMAND_CODE]: ["command-code", "commandcode", "cmdc"],')
  })

  it('rejects a proto enum value with no entry', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: { displayName: 'X', cliAlias: 'x', parseAliases: [] },
      },
    }
    expectContractError(() => checkProviders(p, ENUM), 'AGENT_PROVIDER_CODEX has no entry')
  })

  it('rejects a provider whose prefix-stripped suffix is not a valid TS member', () => {
    // emitTsProviders inserts the suffix into AgentProvider.<suffix>. Protobuf
    // permits an initial digit, but TypeScript does not. Reject it before Go and
    // TypeScript produce different results.
    const p = {
      providers: {
        AGENT_PROVIDER_2FA_CODEX: { displayName: 'X', cliAlias: 'x', parseAliases: [] },
      },
    }
    expectContractError(() => checkProviders(p, ['AGENT_PROVIDER_UNSPECIFIED', 'AGENT_PROVIDER_2FA_CODEX']), 'not a valid TS member name')
  })

  it('rejects an entry whose enum value no longer exists', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: { displayName: 'X', cliAlias: 'x', parseAliases: [] },
        AGENT_PROVIDER_CODEX: { displayName: 'Y', cliAlias: 'y', parseAliases: [] },
        AGENT_PROVIDER_RETIRED: { displayName: 'Z', cliAlias: 'z', parseAliases: [] },
      },
    }
    expectContractError(() => checkProviders(p, ENUM), 'AGENT_PROVIDER_RETIRED')
  })

  it('rejects an alias claimed by two providers', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: {
          displayName: 'X',
          cliAlias: 'x',
          parseAliases: ['dup'],
        },
        AGENT_PROVIDER_CODEX: {
          displayName: 'Y',
          cliAlias: 'y',
          parseAliases: ['dup'],
        },
      },
    }
    expectContractError(() => checkProviders(p, ENUM), 'claimed by both')
  })

  it('rejects an alias repeated inside one provider (cliAlias duplicated in parseAliases)', () => {
    const p = {
      providers: {
        AGENT_PROVIDER_CLAUDE_CODE: {
          displayName: 'X',
          cliAlias: 'x',
          parseAliases: ['x'],
        },
        AGENT_PROVIDER_CODEX: { displayName: 'Y', cliAlias: 'y', parseAliases: [] },
      },
    }
    expectContractError(() => checkProviders(p, ENUM), 'claimed by both')
  })

  it('passes on the shipped contract against the real enum', () => {
    expect(() => checkProviders(PROVIDERS, enumValues(DESCRIPTOR, 'leapmux/v1/agent.proto', 'AgentProvider'))).not.toThrow()
  })
})

describe('checkScopes / checkTheme / checkValidate', () => {
  it('accepts the shipped contracts', () => {
    const d = DESCRIPTOR
    expect(() => checkScopes(readContract('scopes'), enumValues(d, 'leapmux/v1/scope.proto', 'Scope'))).not.toThrow()
    expect(() => checkDesignTokens(readContract('design-tokens'))).not.toThrow()
    expect(() => checkTheme(readContract('theme-default'))).not.toThrow()
    expect(() => checkValidate(readContract('validate'))).not.toThrow()
  })

  it('rejects non-monotonic values and backquotes in design-tokens', () => {
    const shipped = readContract('design-tokens')

    const invertedRadii = structuredClone(shipped)
    invertedRadii.radii.large = '0.2rem'
    expectContractError(() => checkDesignTokens(invertedRadii), 'design-tokens.json: radii.pill must be smaller than radii.large')

    const invertedPill = structuredClone(shipped)
    invertedPill.radii.pill = '0.2rem'
    expectContractError(() => checkDesignTokens(invertedPill), 'design-tokens.json: radii.medium must be smaller than radii.pill')

    const invertedOverlay = structuredClone(shipped)
    invertedOverlay.radii.overlay = '0.4rem'
    expectContractError(() => checkDesignTokens(invertedOverlay), 'design-tokens.json: radii.large must be smaller than radii.overlay')

    const invertedType = structuredClone(shipped)
    invertedType.typography.sectionHeaderSize = '0.9rem'
    expectContractError(() => checkDesignTokens(invertedType), 'design-tokens.json: typography.sectionHeaderSize must be smaller than typography.chromeSize')

    const invertedCode = structuredClone(shipped)
    invertedCode.code.cardTintPercent = 5
    expectContractError(() => checkDesignTokens(invertedCode), 'design-tokens.json: code.blockTintPercent must be less than code.cardTintPercent')

    const invertedAlpha = structuredClone(shipped)
    invertedAlpha.scrollbar.thumbAlpha = 0.6
    expectContractError(() => checkDesignTokens(invertedAlpha), 'design-tokens.json: scrollbar.thumbAlpha must be less than scrollbar.thumbHoverAlpha')

    const oversizedInset = structuredClone(shipped)
    oversizedInset.scrollbar.thumbInsetPx = 4
    expectContractError(() => checkDesignTokens(oversizedInset), 'design-tokens.json: scrollbar.thumbInsetPx * 2 must be less than scrollbar.widthPx')

    const invertedMotion = structuredClone(shipped)
    invertedMotion.motion.drawerMs = 140
    expectContractError(() => checkDesignTokens(invertedMotion), 'design-tokens.json: motion.overlayMs must be less than motion.drawerMs')

    const backquote = structuredClone(shipped)
    backquote.typography.sansStack = 'ui-sans-serif, `bad`'
    expectContractError(() => checkDesignTokens(backquote), 'design-tokens.json: typography.sansStack must not contain a backquote')

    const scrimBackquote = structuredClone(shipped)
    scrimBackquote.scrim.light = 'rgb(0 0 0 / `0.3`)'
    expectContractError(() => checkDesignTokens(scrimBackquote), 'design-tokens.json: scrim.light must not contain a backquote')

    const badUnit = structuredClone(shipped)
    badUnit.radii.small = '4vw'
    expectContractError(() => checkDesignTokens(badUnit), 'design-tokens.json: radii.small must be a px, rem, or em length')

    const equalClearance = structuredClone(shipped)
    equalClearance.richCard.floatingToolbarClearancePx = equalClearance.richCard.floatingToolbarButtonPx
    expectContractError(
      () => checkDesignTokens(equalClearance),
      'design-tokens.json: richCard.floatingToolbarClearancePx must be greater than richCard.floatingToolbarButtonPx',
    )

    const smallerClearance = structuredClone(shipped)
    smallerClearance.richCard.floatingToolbarClearancePx = smallerClearance.richCard.floatingToolbarButtonPx - 4
    expectContractError(
      () => checkDesignTokens(smallerClearance),
      'design-tokens.json: richCard.floatingToolbarClearancePx must be greater than richCard.floatingToolbarButtonPx',
    )
  })

  it('emits DESIGN_TOKENS and all seven derived OKLab expressions in emitTsDesignTokens', () => {
    const ts = emitTsDesignTokens(readContract('design-tokens'))
    expect(ts).toContain('export const DESIGN_TOKENS = {')
    expect(ts).toContain('"richCard": {')
    expect(ts).toContain('"maxStageHeightPx": 480')
    expect(ts).toContain('"floatingToolbarButtonPx": 28')
    expect(ts).toContain('"floatingToolbarClearancePx": 44')
    expect(ts).toContain('export const PRIMARY_HOVER_EXPR = "color-mix(in oklab, var(--primary), var(--foreground) 15%)" as const')
    expect(ts).toContain('export const WARNING_TEXT_EXPR = "color-mix(in oklab, var(--warning), var(--foreground) 45%)" as const')
    expect(ts).toContain('export const SUCCESS_TEXT_EXPR = "color-mix(in oklab, var(--success), var(--foreground) 35%)" as const')
    expect(ts).toContain('export const DANGER_TEXT_EXPR = "color-mix(in oklab, var(--danger), var(--foreground) 35%)" as const')
    expect(ts).toContain('export const HOVER_VEIL_EXPR = "color-mix(in oklab, var(--foreground) 7%, transparent)" as const')
    expect(ts).toContain('export const PRIMARY_SUBTLE_EXPR = "color-mix(in oklab, var(--primary) 8%, var(--card))" as const')
    expect(ts).toContain('export const PRIMARY_BORDER_EXPR = "color-mix(in oklab, var(--primary) 32%, var(--border))" as const')
    expect(ts).not.toMatch(/^import\s/m)
  })

  it('emits OAuthPagePaletteCSS with semantic success and danger tokens in emitGoTheme', () => {
    const theme = readContract('theme-default')
    const go = emitGoTheme(theme)
    expect(go).toContain('const OAuthPagePaletteCSS = `:root {')
    expect(go).toContain(`--success: ${theme.light['--success']};`)
    expect(go).toContain(`--success: ${theme.dark['--success']};`)
    expect(go).toContain(`--success-subtle: ${theme.light['--lm-success-subtle']};`)
    expect(go).toContain(`--success-subtle: ${theme.dark['--lm-success-subtle']};`)
    expect(go).toContain(`--danger-subtle: ${theme.light['--lm-danger-subtle']};`)
    expect(go).toContain(`--danger-subtle: ${theme.dark['--lm-danger-subtle']};`)
  })

  it('emits OAuthPageDesignTokensCSS with the OAuth-safe tokens in emitGoDesignTokens', () => {
    const go = emitGoDesignTokens(readContract('design-tokens'))
    expect(go).toContain('const OAuthPageDesignTokensCSS = `:root {')
    expect(go).toContain('--radius-small: 0.125rem;')
    expect(go).toContain('--radius-medium: 0.25rem;')
    expect(go).toContain('--radius-large: 0.5rem;')
    expect(go).toContain('--radius-full: 9999px;')
    expect(go).toContain('--font-sans: ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif;')
    expect(go).toContain('--font-mono: "Hack NF", "Hack", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;')
    expect(go).toContain('--primary-hover: color-mix(in oklab, var(--primary), var(--foreground) 15%);')
    expect(go).toContain('--success-text: color-mix(in oklab, var(--success), var(--foreground) 35%);')
    expect(go).toContain('--danger-text: color-mix(in oklab, var(--danger), var(--foreground) 35%);')
    expect(go).toContain('--focus-halo: 0 0 0 2px rgb(from var(--ring) r g b / 0.25);')
    expect(go).not.toContain('--warning-text')
  })

  it('rejects a proto enum value in neither scopes nor nonGrantable', () => {
    // The partition check covers every Protocol Buffer scope. Without it, a new
    // scope can pass generation but disappear from every user interface.
    const scopes = {
      SCOPE_ACCOUNT_READ: { token: 'account:read', description: 'd', consentSentence: 'c' },
    }
    expectContractError(() => checkScopes({
      nonGrantable: ['SCOPE_UNSPECIFIED'],
      scopes,
      categories: [
        {
          label: 'Account',
          scopes: ['SCOPE_ACCOUNT_READ'],
        },
      ],
      impliedBy: {},
    }, ['SCOPE_UNSPECIFIED', 'SCOPE_ACCOUNT_READ', 'SCOPE_NEW_UNCOVERED']), 'SCOPE_NEW_UNCOVERED')
  })

  it('rejects a browser scope that no category lists', () => {
    // The categories must partition the grantable scopes, so a consent screen
    // can never omit the scope that lets an app act as the user in a browser.
    const shipped = readContract('scopes')
    const categories = shipped.categories.map(category => ({
      ...category,
      scopes: category.scopes.filter(scope => scope !== 'SCOPE_BROWSER_READ'),
    }))
    expectContractError(
      () => checkScopes({ ...shipped, categories }, enumValues(DESCRIPTOR, 'leapmux/v1/scope.proto', 'Scope')),
      'SCOPE_BROWSER_READ',
    )
  })

  it('rejects an oauthPage token missing from one palette variant', () => {
    const theme = {
      light: { '--background': 'a', '--accent': 'b' },
      dark: { '--background': 'c' },
      oauthPage: {
        tokens: ['--background', '--accent'],
        renames: {},
      },
    }
    expectContractError(() => checkTheme(theme), 'missing from the dark palette')
  })

  it('rejects a rename target no palette carries', () => {
    const theme = {
      light: { '--background': 'a' },
      dark: { '--background': 'c' },
      oauthPage: {
        tokens: ['--danger-subtle'],
        renames: { '--danger-subtle': '--lm-danger-subtle' },
      },
    }
    expectContractError(() => checkTheme(theme), '--lm-danger-subtle')
  })

  it('rejects missing or invalid terminal ANSI colors in theme-default', () => {
    const shipped = readContract('theme-default')
    const withoutTerminal = { ...shipped, terminal: undefined }
    expectContractError(() => checkTheme(withoutTerminal), 'terminal ANSI palettes are missing')
    const withoutLight = structuredClone(shipped)
    withoutLight.terminal.light = undefined
    expectContractError(() => checkTheme(withoutLight), 'terminal.light palette is missing')
    const missingKey = structuredClone(shipped)
    delete missingKey.terminal.light.black
    expectContractError(() => checkTheme(missingKey), 'terminal.light.black must be a 6-digit hex color')
    const shortHex = structuredClone(shipped)
    shortHex.terminal.light.white = '#fff'
    expectContractError(() => checkTheme(shortHex), 'terminal.light.white must be a 6-digit hex color')
    const badHex = structuredClone(shipped)
    badHex.terminal.dark.brightCyan = 'cyan'
    expectContractError(() => checkTheme(badHex), 'terminal.dark.brightCyan must be a 6-digit hex color')
  })

  it('emits lightAnsi and darkAnsi terminal palettes in emitTsTheme', () => {
    const ts = emitTsTheme(readContract('theme-default'))
    expect(ts).toContain('export const lightAnsi = {')
    expect(ts).toContain('  brightCyan: "#19b8d0",')
    expect(ts).toContain('export const darkAnsi = {')
    expect(ts).toContain('  brightWhite: "#dee3e4",')
  })

  it('emits the light primary color as Go RGB in emitGoTheme', () => {
    const go = emitGoTheme(readContract('theme-default'))
    expect(go).toContain('var PrimaryLightRGB = [3]uint8{15, 118, 110}')
    const hex = structuredClone(readContract('theme-default'))
    hex.light['--primary'] = '#0f766e'
    expectContractError(() => emitGoTheme(hex), 'light --primary must be an rgb(R G B) color')
    const outOfRange = structuredClone(readContract('theme-default'))
    outOfRange.light['--primary'] = 'rgb(15 300 110)'
    expectContractError(() => emitGoTheme(outOfRange), 'light --primary must be an rgb(R G B) color')
  })

  it('takes each channel of the light primary color up to 255', () => {
    const theme = structuredClone(readContract('theme-default'))
    theme.light['--primary'] = 'rgb(255 0 255)'
    expect(emitGoTheme(theme)).toContain('var PrimaryLightRGB = [3]uint8{255, 0, 255}')
    for (const primary of [
      'rgb(0 0 256)',
      'rgb(15, 118, 110)',
      'rgb(15 118)',
      ' rgb(15 118 110)',
      undefined,
    ]) {
      const refused = structuredClone(readContract('theme-default'))
      if (primary === undefined)
        delete refused.light['--primary']
      else
        refused.light['--primary'] = primary
      expectContractError(() => emitGoTheme(refused), 'light --primary must be an rgb(R G B) color')
    }
  })

  it('emits decimal RGB channels when the CSS numbers have leading zeros', () => {
    const theme = structuredClone(readContract('theme-default'))
    theme.light['--primary'] = 'rgb(015 00118 0110)'
    expect(emitGoTheme(theme)).toContain('var PrimaryLightRGB = [3]uint8{15, 118, 110}')
  })

  it('rejects an impliedBy cycle', () => {
    expectContractError(() => checkScopes({
      nonGrantable: [],
      scopes: {
        A: { token: 'a:x', description: 'd', consentSentence: 'c' },
        B: { token: 'b:x', description: 'd', consentSentence: 'c' },
      },
      categories: [
        {
          label: 'L',
          scopes: ['A', 'B'],
        },
      ],
      impliedBy: {
        A: ['B'],
        B: ['A'],
      },
    }, ['A', 'B']), 'cycle')
  })

  it('rejects overlapping ranges in the validate contract', () => {
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [10, 20],
          [15, 30],
        ],
        whitespaceFold: [
          [1, 2],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 2,
        invisibleFormat: [
          [1, 1],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
    }), 'non-overlapping')
  })

  it('rejects an astral code point both emitters would mis-encode', () => {
    // tsClassSource emits four-digit Unicode escapes. An astral point becomes a
    // Basic Multilingual Plane escape plus a digit. goRangeTable also writes
    // uint16 fields. Reject astral points before the languages disagree.
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [128545, 128545],
        ],
        whitespaceFold: [
          [1, 2],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 2,
        invisibleFormat: [
          [1, 1],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
    }), 'leaves the BMP')
  })

  it('rejects an astral refusedAscii code point', () => {
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [1, 2],
        ],
        whitespaceFold: [
          [3, 4],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 2,
        invisibleFormat: [
          [1, 2],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [128545, 128545],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
    }), 'leaves the BMP')
  })

  it('rejects a refusedAscii range whose hi end alone is astral', () => {
    // The old guard checked only `lo`. Thus, [34, 128545] passed and emitted an
    // incorrect JavaScript range. Check both ends before the languages receive
    // different character sets.
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [1, 2],
        ],
        whitespaceFold: [
          [3, 4],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 2,
        invisibleFormat: [
          [1, 2],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [34, 128545],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
    }), 'leaves the BMP')
  })

  it('rejects an inverted refusedAscii range', () => {
    // An inverted entry makes the browser reject its character class. Go would
    // instead omit the rune. Reject the entry during generation.
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [1, 2],
        ],
        whitespaceFold: [
          [3, 4],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 2,
        invisibleFormat: [
          [1, 2],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [126, 34],
        ],
      },
    }), 'inverted')
  })

  it('rejects a session file-path cap that is not larger than the token cap', () => {
    // These caps form one relation. A session file path contains a directory
    // prefix that a token lacks. The file-path cap must stay above the token cap.
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [1, 2],
        ],
        whitespaceFold: [
          [3, 4],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 1,
        invisibleFormat: [
          [1, 2],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      usernames: { systemReserved: {}, publicReserved: {} },
    }), 'filePathByteLimit must be > session.byteLimit')
  })

  it.each([
    ['ci-bot', 'UsernameCiBot', 'USERNAME_CI_BOT'],
    ['ci--bot', 'UsernameCiBot', 'USERNAME_CI__BOT'],
    ['ci-', 'UsernameCi', 'USERNAME_CI_'],
  ])('accepts and emits the schema-valid reserved username %s', (name, goName, tsName) => {
    const v = readContract('validate')
    v.usernames.systemReserved = { [name]: 'Test reservation' }
    v.usernames.publicReserved = {}
    expect(() => checkValidate(v)).not.toThrow()
    expect(emitGoValidate(v)).toContain(`${goName} = "${name}"`)
    expect(emitGoValidate(v)).toContain(`${goName}:`)
    expect(emitTsValidate(v)).toContain(`${tsName} = "${name}"`)
  })

  it.each([
    ['a-1', 'a1'],
    ['ci-bot', 'ci--bot'],
  ])('rejects colliding Go identifiers for %s and %s across reservation groups', (first, second) => {
    const v = readContract('validate')
    v.usernames.systemReserved = { [first]: 'First' }
    v.usernames.publicReserved = { [second]: 'Second' }
    expectContractError(() => checkValidate(v), 'collide')
    v.usernames.systemReserved[second] = 'Second'
    v.usernames.publicReserved = {}
    expectContractError(() => checkValidate(v), 'collide')
  })

  it.each(['', '-ci', 'Ci', 'ci_bot', 'ci.bot'])('rejects an invalid reserved username %j with a contract error', (name) => {
    const v = readContract('validate')
    v.usernames.systemReserved = { [name]: 'Test reservation' }
    v.usernames.publicReserved = {}
    expectContractError(() => checkValidate(v), 'reserved username')
  })

  it('generates both languages for schema-valid hyphenated reservations', () => {
    const directory = contractScratchDirectory('contracts-usernames-')
    try {
      cpSync(join(ROOT, 'contracts'), directory, { recursive: true })
      const v = readContract('validate')
      v.usernames.systemReserved = { 'ci--bot': 'Build account', 'runner-': 'Runner account' }
      v.usernames.publicReserved = {}
      writeFileSync(join(directory, 'validate.json'), JSON.stringify(v))
      const files = generate(directory, DESCRIPTOR)
      expect(files['backend/generated/contracts/validate.go']).toMatch(/UsernameCiBot\s+= "ci--bot"/)
      expect(files['backend/generated/contracts/validate.go']).toContain('UsernameRunner = "runner-"')
      expect(files['frontend/src/generated/contracts/validate.ts']).toContain('USERNAME_CI__BOT = "ci--bot"')
    }
    finally {
      rmSync(directory, { recursive: true, force: true })
    }
  })

  it('rejects a session.invisibleFormat that diverges from the frozen name rule', () => {
    // This repetition is intentional. A change to the identifier rules must not
    // change the token rules. The generator checks both beside the data.
    expectContractError(() => checkValidate({
      name: {
        byteLimit: 1,
        invisibleFormat: [
          [1, 2],
        ],
        whitespaceFold: [
          [3, 4],
        ],
      },
      session: {
        byteLimit: 1,
        filePathByteLimit: 2,
        invisibleFormat: [
          [1, 3],
        ],
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      password: {
        minLength: 1,
        maxLength: 2,
        printableAsciiMin: 32,
        printableAsciiMax: 126,
      },
      branch: {
        byteLimit: 1,
        refusedControl: [
          [0, 1],
        ],
        refusedAscii: [
          [2, 2],
        ],
      },
      usernames: { systemReserved: {}, publicReserved: {} },
    }), 'FROZEN')
  })

  it('rejects a rename for a page token the contract never lists', () => {
    // A rename outside oauthPage.tokens is unused data. The emitter iterates the
    // token list, so the page would omit the corresponding CSS variable.
    const theme = {
      light: { '--background': 'a', '--lm-danger-subtle': 'x' },
      dark: { '--background': 'c', '--lm-danger-subtle': 'y' },
      oauthPage: {
        tokens: ['--background'],
        renames: { '--danger-subtle': '--lm-danger-subtle' },
      },
    }
    expectContractError(() => checkTheme(theme), 'not in oauthPage.tokens')
  })

  it('rejects a scope whose prefix-stripped suffix is not a valid TS member', () => {
    // emitTsScopes inserts the suffix into Scope.<suffix>. Protocol Buffers
    // permit an initial digit, but TypeScript does not. Reject the value before
    // only one language fails.
    expectContractError(() => checkScopes({
      nonGrantable: ['SCOPE_UNSPECIFIED'],
      scopes: {
        SCOPE_2FA: { token: 'account:2fa', description: 'd', consentSentence: 'c' },
      },
      categories: [
        {
          label: 'Account',
          scopes: ['SCOPE_2FA'],
        },
      ],
      impliedBy: {},
    }, ['SCOPE_UNSPECIFIED', 'SCOPE_2FA']), 'not a valid TS member name')
  })
})

describe('subtractRanges / nameStripClass', () => {
  it('removes the whitespace folds from Cc, keeping the format set whole', () => {
    const v = readContract('validate')
    const cls = nameStripClass(v)
    // Freeze the browser class from before contracts existed. It contains C0
    // without the fold block, C1 without the Next Line control, and the format
    // characters. Only the format half receives annotations from the contract.
    expect(cls).toEqual([
      [0, 8],
      [14, 31],
      [127, 132],
      [134, 159],
      [173, 173, 'SOFT HYPHEN'],
      [1564, 1564, 'ARABIC LETTER MARK'],
      [6158, 6158, 'MONGOLIAN VOWEL SEPARATOR'],
      [8203, 8203, 'ZERO WIDTH SPACE'],
      [8206, 8207, 'LEFT-TO-RIGHT MARK, RIGHT-TO-LEFT MARK'],
      [8234, 8238, 'LEFT-TO-RIGHT EMBEDDING, RIGHT-TO-LEFT EMBEDDING, POP DIRECTIONAL FORMATTING, LEFT-TO-RIGHT OVERRIDE, RIGHT-TO-LEFT OVERRIDE'],
      [8288, 8288, 'WORD JOINER'],
      [8294, 8297, 'LEFT-TO-RIGHT ISOLATE, RIGHT-TO-LEFT ISOLATE, FIRST-STRONG ISOLATE, POP DIRECTIONAL ISOLATE'],
      [65279, 65279, 'ZERO WIDTH NO-BREAK SPACE'],
    ])
  })

  it('emits the range annotations on both sides: Go trailing comments, TS companion blocks', () => {
    const v = readContract('validate')
    const go = emitGoValidate(v)
    expect(go).toContain('{Lo: 0x00AD, Hi: 0x00AD, Stride: 1}, // SOFT HYPHEN')
    expect(go).toContain('{Lo: 0x0009, Hi: 0x000D, Stride: 1}, // TAB, LF, VERTICAL TAB, FORM FEED, CARRIAGE RETURN')
    // The contract also supplies the labels for refused ASCII runes. The Go
    // comments therefore stay consistent with the JSON.
    expect(go).toContain('var SessionRefusedASCII = []rune{0x0022, 0x0024, 0x0025, 0x005C} // QUOTATION MARK, DOLLAR SIGN, PERCENT SIGN, REVERSE SOLIDUS')
    const ts = emitTsValidate(v)
    // TypeScript emits the same labels in a comment above each class constant.
    // The class body contains only regular-expression syntax.
    expect(ts).toContain('*   \\u00ad  SOFT HYPHEN')
    expect(ts).toContain('*   \\u0022  QUOTATION MARK')
    const classLine = ts.split('\n').find(l => l.includes('SESSION_FORBIDDEN_CLASS ='))
    expect(classLine).not.toContain('SOFT HYPHEN')
    expect(ts).toContain('NAME_INVISIBLE_CLASS')
  })

  it('emits the reserved usernames as consts, lookup maps, and TS arrays', () => {
    const v = readContract('validate')
    const go = emitGoValidate(v)
    expect(go).toContain('UsernameSolo = "solo"')
    expect(go).toContain('UsernameAdmin = "admin"')
    expect(go).toContain('var UsernamesSystemReserved = map[string]bool{')
    const ts = emitTsValidate(v)
    expect(ts).toContain('SYSTEM_RESERVED_USERNAMES: readonly string[] = ["solo"]')
    expect(ts).toContain('PUBLIC_RESERVED_USERNAMES: readonly string[] = ["admin"]')
  })
})

describe('checkSessionInfo', () => {
  /** Each test changes one table in this complete contract. */
  function sessionInfo(overrides = {}) {
    return {
      keys: { TotalCostUsd: 'total_cost_usd', ThinkingTokens: 'thinking_tokens', RunningTool: 'running_tool' },
      contextUsageFields: { InputTokens: 'input_tokens' },
      rateLimitFields: { Status: 'status' },
      rateLimitTypes: { FiveHour: 'five_hour', SevenDay: 'seven_day' },
      rateLimitStatuses: { Allowed: 'allowed', AllowedWarning: 'allowed_warning', Exceeded: 'exceeded' },
      rateLimitUpdateFields: { Mode: 'mode', Values: 'values' },
      rateLimitUpdateModes: { Merge: 'merge', Replace: 'replace' },
      runningToolFields: { SpanId: 'span_id' },
      runningToolRetryFields: { Attempt: 'attempt' },
      goalProgressFields: { TokensUsed: 'tokens_used' },
      turnRetryOfferFields: { TurnId: 'turn_id' },
      autoCompactFields: { Window: 'window' },
      compactionFields: { Trigger: 'trigger' },
      promptSuggestionFields: { Text: 'text' },
      modelApiRetryFields: { Phase: 'phase', Attempt: 'attempt' },
      modelApiRetryPhases: { Waiting: 'waiting', Running: 'running' },
      ...overrides,
    }
  }

  it('accepts the shipped contract', () => {
    expect(() => checkSessionInfo(readContract('session-info'))).not.toThrow()
  })

  it('rejects two entries of one table sharing a wire token', () => {
    expectContractError(
      () => checkSessionInfo(sessionInfo({
        keys: { A: 'same_token', B: 'same_token' },
      })),
      'two keys entries share one wire token',
    )
  })

  it('rejects a duplicate token in a NESTED table too', () => {
    for (const [table, fields] of [
      [
        'rateLimitFields',
        { A: 'status', B: 'status' },
      ],
      [
        'turnRetryOfferFields',
        { A: 'turn_id', B: 'turn_id' },
      ],
      [
        'autoCompactFields',
        { A: 'window', B: 'window' },
      ],
      [
        'compactionFields',
        { A: 'trigger', B: 'trigger' },
      ],
      [
        'promptSuggestionFields',
        { A: 'text', B: 'text' },
      ],
    ]) {
      expectContractError(
        () => checkSessionInfo(sessionInfo({ [table]: fields })),
        `two ${table} entries share one wire token`,
      )
    }
  })

  it('accepts the same token in two DIFFERENT tables', () => {
    // Fields in different objects can use the same key. Only a repeated key in
    // one object is ambiguous. Do not reject a key across separate tables.
    expect(() => checkSessionInfo(sessionInfo({
      runningToolFields: { ToolName: 'tool_name' },
      rateLimitFields: { ToolName: 'tool_name' },
    }))).not.toThrow()
  })

  it('rejects an empty table rather than emitting an empty const block', () => {
    // goConstBlock applies Math.max to the list. An empty list produces
    // negative infinity and invalid Go. Reject it before emission.
    expectContractError(
      () => checkSessionInfo(sessionInfo({ contextUsageFields: {} })),
      'contextUsageFields must hold at least one entry',
    )
  })

  // LeapMux does not own this token. Claude Code writes `total_cost_usd` in its
  // result. The worker stores it unchanged. The browser uses this constant, but
  // Go uses a literal struct tag. This assertion prevents a one-sided rename.
  it('rejects a rename of the cost token Claude Code itself writes', () => {
    expectContractError(
      () => checkSessionInfo(sessionInfo({
        keys: { TotalCostUsd: 'cost_usd', ThinkingTokens: 'thinking_tokens', RunningTool: 'running_tool' },
      })),
      'Claude Code writes that spelling on its own result line',
    )
  })

  // A table outside SESSION_INFO_TABLES emits no Go or TypeScript. The compiler
  // would report an undefined constant without identifying the contract. Make
  // generation report the missing registration.
  it('rejects a contract table that no SESSION_INFO_TABLES entry renders', () => {
    expectContractError(
      () => checkSessionInfo(sessionInfo({
        probeFutureFields: { PreTokens: 'pre_tokens' },
      })),
      'probeFutureFields has no SESSION_INFO_TABLES entry',
    )
  })

  it('emits one Go constant and one TS entry per table entry', () => {
    const s = readContract('session-info')
    const go = emitGoSessionInfo(s)
    const ts = emitTsSessionInfo(s)
    for (const table of SESSION_INFO_TABLES) {
      for (const [name, token] of Object.entries(s[table.json])) {
        expect(go).toContain(`${table.goPrefix}${name}`)
        expect(go).toContain(JSON.stringify(token))
        expect(ts).toContain(`${name}: ${JSON.stringify(token)},`)
      }
      expect(ts).toContain(`export const ${table.ts} = {`)
      expect(ts).toContain(`export type ${table.tsType} =`)
    }
  })

  it('emits normalized quota types and statuses for both consumers', () => {
    const contract = sessionInfo({
      rateLimitTypes: { FiveHour: 'five_hour', SevenDay: 'seven_day' },
      rateLimitStatuses: { Allowed: 'allowed', AllowedWarning: 'allowed_warning', Exceeded: 'exceeded' },
    })
    const go = emitGoSessionInfo(contract)
    const ts = emitTsSessionInfo(contract)
    expect(go).toContain('RateLimitTypeFiveHour')
    expect(go).toContain('RateLimitStatusAllowedWarning')
    expect(ts).toContain('export const RATE_LIMIT_TYPE =')
    expect(ts).toContain('export const RATE_LIMIT_STATUS =')
  })

  it('emits the running_tool vocabulary the Claude tool_progress path needs', () => {
    // The badge reads these fields from the wire. A one-sided rename can stop
    // its updates. Use a regular expression because goConstBlock aligns each
    // equals sign with the longest identifier.
    const go = emitGoSessionInfo(readContract('session-info'))
    for (const [name, token] of [
      ['SessionInfoKeyRunningTool', 'running_tool'],
      ['RunningToolFieldSpanId', 'span_id'],
      ['RunningToolFieldElapsedMs', 'elapsed_ms'],
      ['RunningToolFieldRetry', 'retry'],
      ['RunningToolRetryFieldMaxRetries', 'max_retries'],
    ]) {
      expect(go).toMatch(new RegExp(`\\b${name} += "${token}"$`, 'm'))
    }
  })

  // The worker fills the turn_retry_offer fields in providers/codex/output.go,
  // and the browser reads them in hooks/agentEvents.ts. The permission_check
  // field rides the running_tool object to the same two sides. A wrong table
  // prefix in SESSION_INFO_TABLES renames every constant and fails only at a
  // language build. Pin the names and spellings that each reader imports.
  it('emits the turn_retry_offer and permission_check vocabulary their readers import', () => {
    const s = readContract('session-info')
    const go = emitGoSessionInfo(s)
    const ts = emitTsSessionInfo(s)
    for (const [name, token] of [
      ['SessionInfoKeyTurnRetryOffer', 'turn_retry_offer'],
      ['TurnRetryOfferFieldTurnId', 'turn_id'],
      ['TurnRetryOfferFieldModel', 'model'],
      ['TurnRetryOfferFieldLearnMoreUrl', 'learn_more_url'],
      ['RunningToolFieldPermissionCheck', 'permission_check'],
    ]) {
      expect(go).toMatch(new RegExp(`\\b${name} += "${token}"$`, 'm'))
    }
    expect(ts).toContain('TurnRetryOffer: "turn_retry_offer",')
    expect(ts).toContain('PermissionCheck: "permission_check",')
    expect(ts).toContain(`export const TURN_RETRY_OFFER_FIELD = {
  TurnId: "turn_id",
  Model: "model",
  LearnMoreUrl: "learn_more_url",
} as const

export type TurnRetryOfferField = typeof TURN_RETRY_OFFER_FIELD[keyof typeof TURN_RETRY_OFFER_FIELD]`)
  })
})

describe('checkWorkerAppearance', () => {
  it('checks the full built-in icon ID against the limit, including its prefix', () => {
    const contract = readContract('worker-appearance')
    const colors = Object.keys(contract.colors)
    const prefix = contract.prefixes.platform
    const id = prefix + 'a'.repeat(contract.maxIconLength - prefix.length)
    contract.customIcons.push(id)
    expect(() => checkWorkerAppearance(contract, colors)).not.toThrow()
    contract.customIcons.push(`${id}b`)
    expectContractError(() => checkWorkerAppearance(contract, colors), 'exceeds maxIconLength')
  })
})

describe('checkWorkerVocab / checkDesktop', () => {
  const backgroundTaskEnumValues = enumValues(DESCRIPTOR, 'leapmux/v1/agent.proto', 'BackgroundTaskStatus')
  const workerVocab = overrides => ({
    backgroundTaskStatusTokens: readContract('worker-vocab').backgroundTaskStatusTokens,
    compactionEndOutcomes: readContract('worker-vocab').compactionEndOutcomes,
    controlDecisionSources: readContract('worker-vocab').controlDecisionSources,
    notificationTypes: { AgentError: 'agent_error' },
    workerWrittenNotificationTypes: ['AgentError'],
    goalStatusTokens: { None: '', Running: 'running' },
    goalTransitions: { GoalCreated: 'goal_created', GoalUpdated: 'goal_updated' },
    messageMetadataFields: { DurationMs: 'duration_ms', ToolUses: 'num_tool_uses', ToolOutcome: 'tool_outcome' },
    messageSupplementFields: { Provider: 'provider', Metadata: 'metadata' },
    notificationFields: { PlanTitle: 'plan_title', PlanFilePath: 'plan_file_path' },
    assembledMessage: {
      fields: {
        Type: 'type',
        Kind: 'kind',
        Text: 'text',
        Completion: 'completion',
      },
      types: { Assembled: 'assembled_message' },
      kinds: { Text: 'text', Reasoning: 'reasoning', Plan: 'plan' },
      completions: {
        Complete: 'complete',
        Interrupted: 'interrupted',
        Error: 'error',
        Finished: 'finished',
      },
    },
    notificationThreadWrapperType: 'notification_thread',
    turnEndWithoutFrameType: 'turn_end_without_frame',
    modelSentinels: { accountDefaultModel: 'default', effortAuto: 'auto' },
    ...overrides,
  })

  // Supply a valid windowBehavior block to each negative desktop fixture. Each
  // fixture must fail with its expected ContractError, not an unrelated
  // TypeError after check order changes.
  const behavior = () => ({
    trayOnClose: { tray: 'tray', quit: 'quit' },
    trayOnMinimize: { tray: 'tray', taskbar: 'taskbar' },
    startMinimized: { window: 'window', minimized: 'minimized' },
  })

  // Supply valid launchVisibility and windowMode blocks too. The later checks
  // must remain reachable without a TypeError.
  const launch = () => ({
    normal: 'normal',
    minimized: 'minimized',
    hidden: 'hidden',
  })
  const windowMode = () => ({
    normal: 'normal',
    maximized: 'maximized',
    fullscreen: 'fullscreen',
  })
  const sshAuth = () => ({
    keyIdleTimeout: {
      m15: '15m',
      h1: '1h',
      h4: '4h',
      untilQuit: 'until-quit',
    },
    keyMaxLifetime: {
      h4: '4h',
      h8: '8h',
      h12: '12h',
      untilQuit: 'until-quit',
    },
    signInAction: { connect: 'connect', test: 'test', adoptTest: 'adopt_test' },
    promptKind: {
      keyPassphrase: 'key_passphrase',
      serverPassword: 'server_password',
      keyboardInteractive: 'keyboard_interactive',
      securityKeyTouch: 'security_key_touch',
      hardwarePin: 'hardware_pin',
    },
    credentialPersistence: { once: 'once', session: 'session', osKeyring: 'os_keyring' },
    agentSource: {
      none: 'none',
      sshConfig: 'ssh_config',
      loginShell: 'login_shell',
      processEnv: 'process_env',
      osDefault: 'os_default',
    },
    promptCloseReason: {
      cancelled: 'cancelled',
      expired: 'expired',
      completed: 'completed',
      superseded: 'superseded',
    },
  })
  const envVars = () => ({
    devEndpoint: 'A_X',
    binaryHash: 'B_Y',
    devFrontend: 'C_Z',
    logFile: 'E_V',
    sshAskpassHelper: 'F_U',
    sshConfig: 'G_T',
  })
  // Supply every event when a fixture must pass the tauriEvents coverage check.
  const events = () => ({
    sidecarLog: 's:l',
    browserAuthResult: 'b:r',
    menuShowAbout: 'm:a',
    menuShowPreferences: 'm:p',
    menuShowDeveloperTools: 'm:d',
    menuShowTroubleshooting: 'm:t',
    menuGoBack: 'm:b',
    menuGoForward: 'm:f',
    tunnelsChanged: 't:c',
    localWorkerStatusChanged: 'l:w',
    appConfirmQuit: 'a:q',
    sshAuthPrompt: 's:p',
    sshAuthPromptClosed: 's:c',
    sshAuthStateChanged: 's:s',
  })

  const menuIds = () => ({
    showAbout: 'show-about',
    showPreferences: 'show-preferences',
    showDeveloperTools: 'show-developer-tools',
    showTroubleshooting: 'show-troubleshooting',
    goBack: 'go-back',
    goForward: 'go-forward',
  })

  const ipcHeaders = () => ({
    method: 'x-method',
    path: 'x-path',
    headers: 'x-headers',
    relayId: 'x-relay-id',
    requestId: 'x-request-id',
    sessionBinding: 'x-session-binding',
  })

  it('rejects two control decision sources with one token', () => {
    expectContractError(
      () => checkWorkerVocab(workerVocab({ controlDecisionSources: { LeapMux: 'leapmux', Other: 'leapmux' } }), backgroundTaskEnumValues),
      'two control decision sources share one wire token',
    )
  })

  it('rejects a missing IPC header table with a contract error', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'ipcHeaders must be an object')
  })

  it('rejects a missing or empty DEV frontend URL', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'devFrontendUrl must be a non-empty URL string')
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: '',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'devFrontendUrl must be a non-empty URL string')
  })

  it('rejects a worker-written type that is not a notification type', () => {
    expectContractError(() => checkWorkerVocab(workerVocab({
      workerWrittenNotificationTypes: ['NotAType'],
    }), backgroundTaskEnumValues), 'not a notificationTypes key')
  })

  it('rejects two notification types sharing one token', () => {
    expectContractError(() => checkWorkerVocab(workerVocab({
      notificationTypes: { A: 'same_token', B: 'same_token' },
      workerWrittenNotificationTypes: ['A'],
    }), backgroundTaskEnumValues), 'share one wire token')
  })

  it('rejects a thread-wrapper token that collides with a notification type', () => {
    // The browser routes thread probes through NOTIFICATION_THREAD_TYPE. An
    // equal notification token would enter the wrong processing case.
    expectContractError(() => checkWorkerVocab(workerVocab({
      notificationTypes: { AgentError: 'notification_thread' },
    }), backgroundTaskEnumValues), 'collides with a notificationTypes token')
  })

  it('rejects model sentinels that collide', () => {
    expectContractError(() => checkWorkerVocab(workerVocab({
      modelSentinels: { accountDefaultModel: 'same', effortAuto: 'same' },
    }), backgroundTaskEnumValues), 'sentinels must be distinct')
  })

  it('rejects duplicate notification fields', () => {
    expectContractError(() => checkWorkerVocab(workerVocab({
      notificationFields: { PlanTitle: 'same', PlanFilePath: 'same' },
    }), backgroundTaskEnumValues), 'two notification fields share one wire token')
  })

  it('rejects duplicate assembled-message tokens', () => {
    const assembledMessage = workerVocab({}).assembledMessage
    expectContractError(() => checkWorkerVocab(workerVocab({
      assembledMessage: {
        ...assembledMessage,
        kinds: { Text: 'same', Reasoning: 'same', Plan: 'plan' },
      },
    }), backgroundTaskEnumValues), 'assembled-message kinds entries share one wire token')
  })

  it('emits assembled-message constants for Go and TypeScript', () => {
    const vocab = readContract('worker-vocab')
    expect(emitGoWorkerVocab(vocab)).toContain('AssembledMessageCompletionInterrupted = "interrupted"')
    expect(emitTsWorkerVocab(vocab)).toContain('CompletionInterrupted: "interrupted"')
    expect(emitGoWorkerVocab(vocab)).toMatch(/^\tAssembledMessageCompletionFinished\s+= "finished"$/m)
    expect(emitTsWorkerVocab(vocab)).toContain('CompletionFinished: "finished"')
  })

  it('requires the finished completion in the worker vocabulary schema', () => {
    const schema = JSON.parse(readFileSync(join(ROOT, 'contracts/worker-vocab.schema.json'), 'utf8'))
    const validate = buildAjv().compile(schema)
    const vocab = readContract('worker-vocab')
    vocab.assembledMessage.completions.Finished = 'finished'
    expect(validate(vocab)).toBe(true)
    delete vocab.assembledMessage.completions.Finished
    expect(validate(vocab)).toBe(false)
    expect(validate.errors).toContainEqual(expect.objectContaining({
      keyword: 'required',
      params: { missingProperty: 'Finished' },
    }))
  })

  it('rejects two Tauri events sharing one name', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: {
        ...events(),
        sidecarLog: 'same:event',
        browserAuthResult: 'same:event',
      },
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'share one name')
  })

  it('rejects two desktop env vars sharing one name', () => {
    expectContractError(() => checkDesktop({
      envVars: {
        ...envVars(),
        devEndpoint: 'SAME_X',
        binaryHash: 'SAME_X',
      },
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'two env vars share one name')
  })

  it('rejects a desktop value with no name-table entry instead of emitting nothing', () => {
    expectContractError(() => checkDesktop({
      envVars: {
        ...envVars(),
        extra: 'D_W',
      },
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'has no DESKTOP_GO_ENV_NAMES entry')
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: {
        ...events(),
        extra: 'e:x',
      },
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'has no DESKTOP_RS_EVENT_NAMES entry')
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: {
        ...behavior(),
        extra: { one: 'x', two: 'y' },
      },
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'has no DESKTOP_GO_BEHAVIOR_NAMES entry')
  })

  it('rejects a macOS-only event key that no name table carries', () => {
    // An incorrect DESKTOP_RS_MACOS_ONLY_EVENTS key would omit its annotation.
    // Clippy would then report the constant outside macOS.
    DESKTOP_RS_MACOS_ONLY_EVENTS.add('noSuchEvent')
    try {
      expectContractError(() => checkDesktop({
        envVars: envVars(),
        devFrontendUrl: 'http://localhost:4328',
        tauriEvents: events(),
        ipcHeaders: ipcHeaders(),
        windowBehavior: behavior(),
        launchVisibility: launch(),
        windowMode: windowMode(),
        sshAuth: sshAuth(),
      }), 'missing from DESKTOP_RS_EVENT_NAMES')
    }
    finally {
      DESKTOP_RS_MACOS_ONLY_EVENTS.delete('noSuchEvent')
    }
  })

  it('rejects one setting whose two tokens are the same string', () => {
    // Equal tokens give the pill group two options that store one value.
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: {
        ...behavior(),
        trayOnClose: { tray: 'tray', quit: 'tray' },
      },
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'windowBehavior.trayOnClose declares one token twice')
  })

  // The data now supplies the groups. Therefore, the checker can process a new
  // setting before its name-table entry exists. The old checker table skipped
  // that setting.
  it('checks token uniqueness for a setting no name table knows yet', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: {
        ...behavior(),
        closeToDock: { dock: 'dock', tray: 'dock' },
      },
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'windowBehavior.closeToDock declares one token twice')
  })

  it('accepts one token shared by two DIFFERENT settings', () => {
    // The shipped contract uses `tray` for close-to-tray and minimize-to-tray.
    // Check uniqueness inside each setting, not across the full block.
    const d = readContract('desktop')
    expect(Object.keys(d.windowBehavior)).toEqual(['trayOnClose', 'trayOnMinimize', 'startMinimized'])
    expect(d.windowBehavior.trayOnClose.tray).toBe(d.windowBehavior.trayOnMinimize.tray)
    expect(() => checkDesktop(d)).not.toThrow()
  })

  // launchVisibility is one choice, unlike windowBehavior. Each token must
  // differ. Equal wire values would make `parseLaunchVisibility` return the
  // wrong state.
  it('rejects two launch-visibility states sharing one token', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: {
        ...launch(),
        hidden: 'normal',
      },
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'launchVisibility declares one token twice')
  })

  it('rejects a launch-visibility key with no name-table entry', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: {
        ...launch(),
        extra: 'x',
      },
      windowMode: windowMode(),
      sshAuth: sshAuth(),
    }), 'has no DESKTOP_RS_LAUNCH_NAMES entry')
  })

  // windowMode is one choice in three languages. Go stores the token, Rust
  // reads it at launch, and the webview reads and writes it. The contract
  // replaces three manual copies.
  it('rejects two window modes sharing one token', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: {
        ...windowMode(),
        fullscreen: 'maximized',
      },
      sshAuth: sshAuth(),
    }), 'windowMode declares one token twice')
  })

  it('rejects duplicate tokens inside an sshAuth group', () => {
    expectContractError(() => checkDesktop({
      envVars: envVars(),
      devFrontendUrl: 'http://localhost:4328',
      tauriEvents: events(),
      menuIds: menuIds(),
      ipcHeaders: ipcHeaders(),
      windowBehavior: behavior(),
      launchVisibility: launch(),
      windowMode: windowMode(),
      sshAuth: {
        ...sshAuth(),
        signInAction: { connect: 'connect', test: 'connect', adoptTest: 'adopt_test' },
      },
    }), 'sshAuth.signInAction declares one token twice')
  })

  it('emits the window-mode tokens to all three languages', () => {
    const d = readContract('desktop')
    expect(emitGoDesktop(d)).toMatch(/WindowModeMaximized += "maximized"/)
    expect(emitRsDesktop(d)).toContain('pub const WINDOW_MODE_FULLSCREEN: &str = "fullscreen"')
    expect(emitTsDesktop(d)).toContain('export const WINDOW_MODE_NORMAL = "normal" as const')
  })

  // Rust writes these values through `LaunchVisibility::as_str`. The webview
  // reads them through `parseLaunchVisibility`. An unknown value falls back to
  // `normal`, so a one-sided change can hide a window without an error.
  it('emits the launch-visibility tokens for both Rust and TS', () => {
    const d = readContract('desktop')
    expect(emitRsDesktop(d)).toContain('pub const LAUNCH_VISIBILITY_HIDDEN: &str = "hidden"')
    expect(emitTsDesktop(d)).toContain('export const LAUNCH_VISIBILITY_HIDDEN = "hidden" as const')
  })

  it('emits the Rust module without inner doc comments (include! cannot take them)', () => {
    const d = readContract('desktop')
    const rs = emitRsDesktop(d)
    expect(rs).toContain('pub const ENV_DEV_ENDPOINT: &str = "LEAPMUX_DESKTOP_DEV_ENDPOINT"')
    expect(rs).toContain('pub const ENV_DEV_FRONTEND: &str = "LEAPMUX_HUB_DEV_FRONTEND"')
    expect(rs).toContain('pub const EVENT_BROWSER_AUTH_RESULT: &str = "browser-auth:result"')
    expect(rs).not.toContain('//!')
  })

  it('emits the hub DevFrontend env var to Go and Rust', () => {
    // The debug sidecar writes this value. Solo mode reads it into
    // `--dev-frontend`. A one-sided change leaves TCP extras on the embedded
    // single-page application.
    const d = readContract('desktop')
    expect(d.envVars.devFrontend).toBe('LEAPMUX_HUB_DEV_FRONTEND')
    expect(emitGoDesktop(d)).toMatch(/EnvDevFrontend += "LEAPMUX_HUB_DEV_FRONTEND"/)
    expect(emitRsDesktop(d)).toContain('pub const ENV_DEV_FRONTEND: &str = "LEAPMUX_HUB_DEV_FRONTEND"')
  })

  it('emits no Hub session-cookie name, which headers.json owns', () => {
    const d = readContract('desktop')
    expect(d.sessionCookies).toBeUndefined()
    expect(emitGoDesktop(d)).not.toContain('SessionCookieName')
    // The Rust shell reads no Hub cookie: the sidecar's jar holds the session.
    expect(emitRsDesktop(d)).not.toContain('SESSION_COOKIE_NAME')
    expect(emitRsDesktop(d)).not.toContain('SECURE_SESSION_COOKIE_NAME')
  })

  it('emits the SSH askpass helper variables to Go and Rust', () => {
    // The Worker sets these for SSH askpass, and Rust removes inherited copies from
    // the sidecar. A one-sided change lets an inherited env var turn the
    // sidecar into a helper.
    const d = readContract('desktop')
    expect(d.envVars.sshAskpassHelper).toBe('LEAPMUX_SSH_ASKPASS_HELPER')
    expect(d.envVars.sshConfig).toBe('LEAPMUX_SSH_CONFIG')
    expect(emitGoDesktop(d)).toContain('EnvSshAskpassHelper = "LEAPMUX_SSH_ASKPASS_HELPER"')
    expect(emitGoDesktop(d)).toContain('EnvSshConfig        = "LEAPMUX_SSH_CONFIG"')
    expect(emitRsDesktop(d)).toContain('pub const ENV_SSH_ASKPASS_HELPER: &str = "LEAPMUX_SSH_ASKPASS_HELPER"')
    expect(emitRsDesktop(d)).toContain('pub const ENV_SSH_CONFIG: &str = "LEAPMUX_SSH_CONFIG"')
  })

  it('emits the interactive SSH auth enum tokens across Go, Rust, and TypeScript', () => {
    const d = readContract('desktop')
    const go = emitGoDesktop(d)
    const rs = emitRsDesktop(d)
    const ts = emitTsDesktop(d)
    expect(go).toMatch(/SshKeyIdleTimeout15m += "15m"/)
    expect(go).toMatch(/SshKeyMaxLifetime12h += "12h"/)
    expect(go).toMatch(/SshSignInActionAdoptTest += "adopt_test"/)
    expect(go).not.toContain('SshAuthPromptKind')
    expect(rs).toContain('pub const SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT: &str = "until-quit";')
    expect(rs).toContain('pub const SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH: &str = "security_key_touch";')
    expect(rs).toContain('pub const SSH_AGENT_SOURCE_SSH_CONFIG: &str = "ssh_config";')
    expect(rs).toContain('pub const SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED: &str = "superseded";')
    expect(ts).toContain('export const SSH_KEY_MAX_LIFETIME_UNTIL_QUIT = "until-quit" as const')
    expect(ts).toContain('export const SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING = "os_keyring" as const')
    expect(ts).toContain('export const SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED = "expired" as const')
  })

  it('emits the interactive SSH auth events to Rust and TypeScript', () => {
    const d = readContract('desktop')
    const rs = emitRsDesktop(d)
    const ts = emitTsDesktop(d)
    expect(rs).toContain('pub const EVENT_SSH_AUTH_PROMPT: &str = "ssh-auth:prompt";')
    expect(rs).toContain('pub const EVENT_SSH_AUTH_PROMPT_CLOSED: &str = "ssh-auth:prompt-closed";')
    expect(rs).toContain('pub const EVENT_SSH_AUTH_STATE_CHANGED: &str = "ssh-auth:state-changed";')
    expect(ts).toContain('export const TAURI_EVENT_SSH_AUTH_PROMPT = "ssh-auth:prompt" as const')
    expect(ts).toContain('export const TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED = "ssh-auth:prompt-closed" as const')
    expect(ts).toContain('export const TAURI_EVENT_SSH_AUTH_STATE_CHANGED = "ssh-auth:state-changed" as const')
  })

  it('emits the frame cap to Go and Rust from one contract value', () => {
    // The frame budget once had three manual copies. One contract value now
    // supplies the Go and Rust outputs.
    const d = readContract('desktop')
    expect(emitGoDesktop(d)).toContain(`const MaxFrameSizeBytes = ${d.maxFrameSizeBytes}`)
    expect(emitRsDesktop(d)).toContain(`pub const MAX_FRAME_SIZE_BYTES: u64 = ${d.maxFrameSizeBytes};`)
  })

  it('emits the DEV frontend URL to Go and Rust from one contract value', () => {
    // The debug webview and sidecar DevProxy must share this origin. A one-sided
    // change sends Network Access extras to the wrong Vite port.
    const d = readContract('desktop')
    expect(d.devFrontendUrl).toBe('http://localhost:4328')
    expect(emitGoDesktop(d)).toContain('DevFrontendURL = "http://localhost:4328"')
    expect(emitRsDesktop(d)).toContain('pub const DEV_FRONTEND_URL: &str = "http://localhost:4328";')
  })

  it('emits the tunnel change event to Rust and TypeScript', () => {
    const d = readContract('desktop')
    expect(emitTsDesktop(d)).toContain('export const TAURI_EVENT_TUNNELS_CHANGED = "tunnel:changed" as const')
    expect(emitRsDesktop(d)).toContain('pub const EVENT_TUNNELS_CHANGED: &str = "tunnel:changed"')
  })

  it('emits the quit confirmation event to Rust and TypeScript without a macOS-only guard', () => {
    const d = readContract('desktop')
    const rs = emitRsDesktop(d)
    expect(rs).toContain('pub const EVENT_APP_CONFIRM_QUIT: &str = "app:confirm-quit";')
    expect(rs).not.toContain('#[cfg_attr(not(target_os = "macos"), allow(dead_code, reason = "only the macOS menu emits this event"))]\npub const EVENT_APP_CONFIRM_QUIT')
    expect(emitTsDesktop(d)).toContain('export const TAURI_EVENT_APP_CONFIRM_QUIT = "app:confirm-quit" as const')
  })

  it('emits the window-behaviour tokens to all three languages from one contract value', () => {
    // Three languages use this setting family. These outputs keep the hub
    // validator, webview parser, and shell matcher on the same strings.
    const d = readContract('desktop')
    const go = emitGoDesktop(d)
    const ts = emitTsDesktop(d)
    const rs = emitRsDesktop(d)
    // The name tables use flat `<setting><Value>` keys. The contract keeps one
    // nested object for each setting. Only emitted identifiers remain flat.
    const flat = {
      trayOnCloseTray: d.windowBehavior.trayOnClose.tray,
      trayOnCloseQuit: d.windowBehavior.trayOnClose.quit,
      trayOnMinimizeTray: d.windowBehavior.trayOnMinimize.tray,
      trayOnMinimizeTaskbar: d.windowBehavior.trayOnMinimize.taskbar,
      startMinimizedWindow: d.windowBehavior.startMinimized.window,
      startMinimizedMinimized: d.windowBehavior.startMinimized.minimized,
    }
    for (const [key, token] of Object.entries(flat)) {
      // goConstBlock aligns the identifiers in a column. Match the separator
      // without depending on that spacing.
      expect(go).toMatch(new RegExp(`${DESKTOP_GO_BEHAVIOR_NAMES[key]} += "${token}"`))
      expect(ts).toContain(`export const ${DESKTOP_TS_BEHAVIOR_NAMES[key]} = "${token}" as const`)
      expect(rs).toContain(`pub const ${DESKTOP_RS_BEHAVIOR_NAMES[key]}: &str = "${token}";`)
    }
  })

  it('gives every window-behaviour key a distinct name in each language', () => {
    // A repeated table entry emits one constant twice and omits another token.
    // The coverage check cannot find this because both keys exist.
    for (const table of [DESKTOP_GO_BEHAVIOR_NAMES, DESKTOP_RS_BEHAVIOR_NAMES, DESKTOP_TS_BEHAVIOR_NAMES]) {
      const names = Object.values(table)
      expect(new Set(names).size).toBe(names.length)
    }
  })
})

describe('enumValues', () => {
  it('reads the current provider enum from a buf descriptor', () => {
    // The real descriptor supplies provider metadata coverage.
    const set = DESCRIPTOR
    const names = enumValues(set, 'leapmux/v1/agent.proto', 'AgentProvider')
    expect(names).toContain('AGENT_PROVIDER_CLAUDE_CODE')
    expect(names.filter(n => n.includes('RESERVED'))).toEqual([])
    expect(names).toContain('AGENT_PROVIDER_GITHUB_COPILOT')
    expect(names).toContain('AGENT_PROVIDER_UNSPECIFIED')
  })

  it('fails with a ContractError for an unknown enum or file', () => {
    expectContractError(() => enumValues({ file: [] }, 'nope.proto', 'X'), 'not found')
  })
})

// The id vocabulary was hand-written twice before this contract -- the three
// Go spec tables and the browser's icon table -- paired only by a comment.
describe('checkExternalApps', () => {
  function contract(overrides = {}) {
    return {
      _readme: 'x',
      kinds: {
        EXTERNAL_APP_KIND_EDITOR: 'an editor',
        EXTERNAL_APP_KIND_FILE_MANAGER: 'the file manager',
      },
      apps: {
        'file-manager': {
          kind: 'EXTERNAL_APP_KIND_FILE_MANAGER',
          oses: ['darwin', 'linux', 'windows'],
        },
        'vscode': {
          kind: 'EXTERNAL_APP_KIND_EDITOR',
          oses: ['darwin', 'linux', 'windows'],
        },
      },
      ...overrides,
    }
  }

  it('accepts a contract that covers every kind and every OS', () => {
    expect(() => checkExternalApps(contract())).not.toThrow()
  })

  it('rejects the unset value as a kinds entry', () => {
    const c = contract()
    c.kinds.EXTERNAL_APP_KIND_UNSPECIFIED = 'nothing'
    expect(() => checkExternalApps(c)).toThrow(/is the unset value/)
  })

  it('rejects an app whose kind is not a kinds entry', () => {
    const c = contract()
    c.apps.vscode.kind = 'EXTERNAL_APP_KIND_MYSTERY'
    expect(() => checkExternalApps(c)).toThrow(/carries kind EXTERNAL_APP_KIND_MYSTERY/)
  })

  it('rejects a kind no app carries, because the menu can never show it', () => {
    const c = contract()
    delete c.apps['file-manager']
    expect(() => checkExternalApps(c)).toThrow(/is carried by no app/)
  })

  // The app menu renders the file manager as its own always-present group, so
  // a platform without one leaves that group empty and two make it a choice.
  it('rejects an OS with no file manager', () => {
    const c = contract()
    c.apps['file-manager'].oses = ['darwin', 'windows']
    expect(() => checkExternalApps(c)).toThrow(/linux must carry exactly one/)
  })

  it('rejects an OS with two file managers', () => {
    const c = contract()
    c.apps.finder = {
      kind: 'EXTERNAL_APP_KIND_FILE_MANAGER',
      oses: ['darwin'],
    }
    expect(() => checkExternalApps(c)).toThrow(/darwin must carry exactly one/)
  })

  // The schema's `oses` enum and the generator's EXTERNAL_APP_OSES are two
  // copies of one vocabulary. Widening the schema alone used to pass silently:
  // both emitters iterate the generator's list, so the new platform got no
  // table, an app exclusive to it vanished from the sidecar's own spec-table
  // comparison, and the file-manager check never looked at it -- that platform
  // could then ship none or two.
  it('rejects an os token no emitter writes a table for', () => {
    const c = contract()
    c.apps.vscode.oses = [
      'darwin',
      'linux',
      'windows',
      'freebsd',
    ]
    expect(() => checkExternalApps(c)).toThrow(/app vscode lists os freebsd/)
  })
})

describe('generation trace vocabulary', () => {
  const contract = () => ({
    enabledEnv: 'LEAPMUX_TRACE_UNIT',
    marker: 'unit_generation',
    fields: {
      Scope: 'scope',
      Kind: 'kind',
      SHA256: 'sha256',
      Bytes: 'bytes',
    },
  })

  it.each([
    'time',
    'level',
    'msg',
    'source',
    'marker',
  ])('rejects a field that replaces logger metadata: %s', (field) => {
    const value = contract()
    value.fields.Scope = field
    expect(() => checkGenerationTrace(value)).toThrow('trace field names must not replace logger fields')
  })

  it('rejects duplicate field names that would overwrite a receipt value', () => {
    const value = contract()
    value.fields.SHA256 = value.fields.Scope
    expect(() => checkGenerationTrace(value)).toThrow('trace field names must be distinct')
  })

  it('emits the same changed vocabulary for Go and TypeScript', () => {
    const value = contract()
    value.fields.Scope = 'native_scope'
    checkGenerationTrace(value)
    const go = emitGoGenerationTrace(value)
    const ts = emitTsGenerationTrace(value)
    expect(go).toMatch(/GenerationTraceFieldScope\s*=\s*"native_scope"/)
    expect(ts).toContain('"Scope": "native_scope"')
    for (const token of [
      value.enabledEnv,
      value.marker,
      ...Object.values(value.fields),
    ]) {
      expect(go).toContain(JSON.stringify(token))
      expect(ts).toContain(JSON.stringify(token))
    }
  })
})

describe('emitGoExternalApps and emitTsExternalApps', () => {
  const c = {
    _readme: 'x',
    kinds: {
      EXTERNAL_APP_KIND_EDITOR: 'an editor',
      EXTERNAL_APP_KIND_FILE_MANAGER: 'the file manager',
    },
    apps: {
      'file-manager': {
        kind: 'EXTERNAL_APP_KIND_FILE_MANAGER',
        oses: ['darwin', 'linux', 'windows'],
      },
      'vscode': {
        kind: 'EXTERNAL_APP_KIND_EDITOR',
        oses: ['darwin', 'linux', 'windows'],
      },
      'xcode': {
        kind: 'EXTERNAL_APP_KIND_EDITOR',
        oses: ['darwin'],
      },
    },
  }

  // The kind is read by the browser alone, so it is emitted for TypeScript
  // only. Go used to carry a table of it purely to stamp each app it reported.
  it('maps every id to its kind, for TypeScript only', () => {
    const ts = emitTsExternalApps(c)
    expect(ts).toContain('"vscode": "EXTERNAL_APP_KIND_EDITOR",')
    expect(ts).toContain('"file-manager": "EXTERNAL_APP_KIND_FILE_MANAGER",')
    expect(emitGoExternalApps(c)).not.toContain('ExternalAppKind')
  })

  // A union of the declared kinds, so a comparison against a kind the contract
  // never declares is a type error rather than a silently false test.
  it('types the kind as a union of the declared kinds', () => {
    expect(emitTsExternalApps(c)).toContain(
      'export type ExternalAppKind = "EXTERNAL_APP_KIND_EDITOR" | "EXTERNAL_APP_KIND_FILE_MANAGER"',
    )
  })

  it('lists each OS only the ids that OS carries', () => {
    const go = emitGoExternalApps(c)
    const linux = go.slice(go.indexOf('"linux": {'), go.indexOf('"windows": {'))
    expect(linux).toContain('"vscode"')
    expect(linux).not.toContain('"xcode"')
    expect(go.slice(go.indexOf('"darwin": {'), go.indexOf('"linux": {'))).toContain('"xcode"')
  })

  // Both sides must agree on the vocabulary; that agreement is the whole
  // reason the table left the two hand-written copies.
  it('emits the same id set to both languages', () => {
    const ts = emitTsExternalApps(c)
    for (const id of Object.keys(c.apps)) {
      expect(ts).toContain(`"${id}",`)
      expect(emitGoExternalApps(c)).toContain(`"${id}"`)
    }
    expect(ts).toContain('export type ExternalAppId')
  })

  it('is deterministic', () => {
    const first = structuredClone(c)
    const second = structuredClone(c)
    const firstBefore = structuredClone(first)
    const secondBefore = structuredClone(second)
    const go = emitGoExternalApps(first)
    const ts = emitTsExternalApps(second)
    expect(go).toBe(emitGoExternalApps(second))
    expect(ts).toBe(emitTsExternalApps(first))
    expect(go).toContain(`var ExternalAppIDsByOS = map[string][]string{
\t"darwin": {
\t\t"file-manager",
\t\t"vscode",
\t\t"xcode",
\t},
\t"linux": {
\t\t"file-manager",
\t\t"vscode",
\t},
\t"windows": {
\t\t"file-manager",
\t\t"vscode",
\t},
}`)
    expect(ts).toContain(`export const SUPPORTED_EXTERNAL_APP_IDS = [
  "file-manager",
  "vscode",
  "xcode",
] as const`)
    expect(ts).toContain(`export const EXTERNAL_APP_KIND_BY_ID: Record<ExternalAppId, ExternalAppKind> = {
  "file-manager": "EXTERNAL_APP_KIND_FILE_MANAGER",
  "vscode": "EXTERNAL_APP_KIND_EDITOR",
  "xcode": "EXTERNAL_APP_KIND_EDITOR",
}`)
    expect(first).toEqual(firstBefore)
    expect(second).toEqual(secondBefore)
  })
})

describe('background-task status vocabulary', () => {
  it('emits the compaction end outcomes', () => {
    const vocab = readContract('worker-vocab')
    const go = emitGoWorkerVocab(vocab)
    const ts = emitTsWorkerVocab(vocab)
    expect(go).toMatch(/^\tCompactionEndOutcomeFailed\s+= "failed"$/m)
    expect(go).toMatch(/^\tCompactionEndOutcomeAborted\s+= "aborted"$/m)
    expect(ts).toContain('export const COMPACTION_END_OUTCOME = {\n  Failed: "failed",\n  Aborted: "aborted",\n} as const')
  })

  const tokens = {
    Unspecified: '',
    Pending: 'pending',
    Running: 'running',
    Paused: 'paused',
    Succeeded: 'succeeded',
    Failed: 'failed',
    Stopped: 'stopped',
    Interrupted: 'interrupted',
    EndedWithUnknownOutcome: 'ended_with_unknown_outcome',
  }
  const enumNames = [
    'BACKGROUND_TASK_STATUS_UNSPECIFIED',
    'BACKGROUND_TASK_STATUS_PENDING',
    'BACKGROUND_TASK_STATUS_RUNNING',
    'BACKGROUND_TASK_STATUS_PAUSED',
    'BACKGROUND_TASK_STATUS_SUCCEEDED',
    'BACKGROUND_TASK_STATUS_FAILED',
    'BACKGROUND_TASK_STATUS_STOPPED',
    'BACKGROUND_TASK_STATUS_INTERRUPTED',
    'BACKGROUND_TASK_STATUS_ENDED_WITH_UNKNOWN_OUTCOME',
  ]
  const vocabulary = () => ({
    ...readContract('worker-vocab'),
    backgroundTaskStatusTokens: { ...tokens },
  })

  it('emits the distinct success and unknown-outcome tokens for Go and TypeScript', () => {
    const vocab = vocabulary()
    const go = emitGoWorkerVocab(vocab)
    const ts = emitTsWorkerVocab(vocab)
    expect(go).toMatch(/^\tBackgroundTaskStatusTokenSucceeded\s+= "succeeded"$/m)
    expect(go).toMatch(/^\tBackgroundTaskStatusTokenEndedWithUnknownOutcome\s+= "ended_with_unknown_outcome"$/m)
    expect(ts).toContain('export const BACKGROUND_TASK_STATUS_TOKEN = {')
    expect(ts).toContain('Succeeded: "succeeded"')
    expect(ts).toContain('EndedWithUnknownOutcome: "ended_with_unknown_outcome"')
    expect(ts).toContain('export type BackgroundTaskStatusToken =')
  })

  it('accepts the complete enum vocabulary without changing assembled-message finality', () => {
    const vocab = vocabulary()
    expect(() => checkWorkerVocab(vocab, enumNames)).not.toThrow()
    expect(emitGoWorkerVocab(vocab)).toMatch(/^\tAssembledMessageCompletionFinished\s+= "finished"$/m)
    expect(emitTsWorkerVocab(vocab)).toContain('CompletionFinished: "finished"')
  })

  it('rejects two background-task states that share one token', () => {
    const vocab = vocabulary()
    vocab.backgroundTaskStatusTokens.EndedWithUnknownOutcome = vocab.backgroundTaskStatusTokens.Succeeded
    expectContractError(() => checkWorkerVocab(vocab, enumNames), 'two background-task statuses share one wire token')
  })

  it('rejects an unspecified background-task token that claims an outcome', () => {
    const vocab = vocabulary()
    vocab.backgroundTaskStatusTokens.Unspecified = 'unspecified'
    expectContractError(() => checkWorkerVocab(vocab, enumNames), 'backgroundTaskStatusTokens.Unspecified must be the empty token')
  })

  it('rejects a missing background-task enum entry', () => {
    const vocab = vocabulary()
    delete vocab.backgroundTaskStatusTokens.EndedWithUnknownOutcome
    expectContractError(() => checkWorkerVocab(vocab, enumNames), 'BACKGROUND_TASK_STATUS_ENDED_WITH_UNKNOWN_OUTCOME has no backgroundTaskStatusTokens entry')
  })

  it('rejects a background-task entry that the enum does not declare', () => {
    const vocab = vocabulary()
    vocab.backgroundTaskStatusTokens.Invented = 'invented'
    expectContractError(() => checkWorkerVocab(vocab, enumNames), 'backgroundTaskStatusTokens.Invented matches no BackgroundTaskStatus enum value')
  })

  it('requires the complete background-task table in the Worker vocabulary schema', () => {
    const schema = JSON.parse(readFileSync(join(ROOT, 'contracts/worker-vocab.schema.json'), 'utf8'))
    const validate = buildAjv().compile(schema)
    const vocab = vocabulary()
    expect(validate(vocab)).toBe(true)
    delete vocab.backgroundTaskStatusTokens
    expect(validate(vocab)).toBe(false)
    expect(validate.errors).toContainEqual(expect.objectContaining({
      keyword: 'required',
      params: { missingProperty: 'backgroundTaskStatusTokens' },
    }))
  })
})

describe('typed string vocabulary', () => {
  const table = {
    key: 'kinds',
    goTable: 'Kind',
    goType: 'Kind',
    tsTable: 'KIND',
    tsType: 'ProbeKind',
    doc: 'attachment kinds',
  }
  const spec = {
    name: 'probe-protocol',
    title: 'Probe',
    goPrefix: 'Probe',
    tsPrefix: 'PROBE',
    tables: [table],
  }
  const data = {
    kinds: { Text: 'text', Audio: 'audio' },
  }

  it('emits a defined string type and typed constants', () => {
    const code = emitGoProviderProtocol(spec, data)
    expect(code).toContain('type ProbeKind string')
    expect(code).toMatch(/ProbeKindText\s+ProbeKind\s+= "text"/)
    expect(code).toMatch(/ProbeKindAudio\s+ProbeKind\s+= "audio"/)
  })

  it('uses the declared type for ordered memberships and subsets', () => {
    const marked = {
      ...spec,
      tables: [
        { ...table, goSlice: true },
        {
          key: 'limited',
          subsetOf: 'kinds',
          goTable: 'LimitedKind',
          tsTable: 'LIMITED_KIND',
          doc: 'limited kinds',
        },
      ],
    }
    const code = emitGoProviderProtocol(marked, {
      ...data,
      limited: ['Audio'],
    })
    expect(code).toContain('var ProbeKindKeys = []ProbeKind{')
    expect(code).toContain('var ProbeLimitedKindMembers = []ProbeKind{')
  })

  it.each([
    '',
    'string',
    '[]string',
    'Kind.Name',
    null,
    false,
    0,
    -1,
  ])('refuses an invalid generated type: %j', (goType) => {
    expectContractError(() => checkProviderProtocol({
      ...spec,
      tables: [
        { ...table, goType },
      ],
    }, data), 'goType')
  })

  it('rejects a struct that takes the generated type identifier', () => {
    expectContractError(() => checkProviderStructs(spec, {
      ...data,
      structs: {
        ProbeKind: {
          table: 'kinds',
          fields: [
            { key: 'Text', type: 'string' },
          ],
        },
      },
    }), 'ProbeKind')
  })
})

describe('emitTsProviderProtocol', () => {
  const table = {
    key: 'tools',
    goTable: 'Tool',
    tsTable: 'TOOL',
    doc: 'native tools',
  }
  const descriptor = {
    name: 'type-probe-protocol',
    title: 'Probe',
    goPrefix: 'Probe',
    tsPrefix: 'PROBE',
    tables: [table],
  }
  const data = {
    tools: { Read: 'read' },
  }

  it.each([
    undefined,
    null,
    42,
    '',
    ' ',
    'undefined',
    'Has Space',
  ])('refuses the invalid type alias %j before emitting a table', (tsType) => {
    const spec = {
      ...descriptor,
      tables: [
        { ...table, tsType },
      ],
    }
    expectContractError(() => emitTsProviderProtocol(spec, data), 'table tools.tsType')
  })

  it('emits a declared type alias and keeps Go emission independent of it', () => {
    const emitted = emitTsProviderProtocol({
      ...descriptor,
      tables: [
        { ...table, tsType: 'ProbeTool' },
      ],
    }, data)
    expect(emitted).toContain('export type ProbeTool = typeof PROBE_TOOL[keyof typeof PROBE_TOOL]')
    expect(emitted).not.toContain('export type undefined')
    expect(emitGoProviderProtocol(descriptor, data)).toContain('ProbeToolRead = "read"')
  })
})

describe('background task role capabilities', () => {
  const members = [
    'BACKGROUND_TASK_ROLE_UNSPECIFIED',
    'BACKGROUND_TASK_ROLE_TASK_OUTCOME',
    'BACKGROUND_TASK_ROLE_CHILD_TASK',
    'BACKGROUND_TASK_ROLE_CHILD_ACTIVITY',
  ]
  const fixture = () => ({
    roles: {
      TaskOutcome: { countsAsTask: true, canonicalChildActivity: false },
      ChildTask: { countsAsTask: true, canonicalChildActivity: true },
      ChildActivity: { countsAsTask: false, canonicalChildActivity: true },
    },
  })
  it('covers every nonzero enum role and emits typed capability readers', () => {
    expect(() => checkBackgroundTaskRoles(fixture(), members)).not.toThrow()
    expect(emitGoBackgroundTaskRoles(fixture())).toContain('BackgroundTaskRole_BACKGROUND_TASK_ROLE_CHILD_ACTIVITY')
    expect(emitGoBackgroundTaskRoles(fixture())).toContain('CountsAsTask: false, CanonicalChildActivity: true')
    expect(emitTsBackgroundTaskRoles(fixture())).toContain('[BackgroundTaskRole.CHILD_ACTIVITY]')
  })
  it('rejects missing enum coverage and unrelated metadata', () => {
    expect(() => checkBackgroundTaskRoles(fixture(), [...members, 'BACKGROUND_TASK_ROLE_NEW'])).toThrow('cover every nonzero')
    const missing = fixture()
    delete missing.roles.ChildTask
    expect(() => checkBackgroundTaskRoles(missing, members)).toThrow('matches no roles key')
  })
  it('rejects roles without work, duplicate capabilities and nonboolean values', () => {
    const empty = fixture()
    empty.roles.TaskOutcome.countsAsTask = false
    expect(() => checkBackgroundTaskRoles(empty, members)).toThrow('contributes neither')
    const duplicate = fixture()
    duplicate.roles.ChildActivity.countsAsTask = true
    expect(() => checkBackgroundTaskRoles(duplicate, members)).toThrow('repeats another')
    const malformed = fixture()
    malformed.roles.ChildTask.countsAsTask = 'true'
    expect(() => checkBackgroundTaskRoles(malformed, members)).toThrow('must be boolean')
  })
})

describe('checkMentions / emitGoMentions / emitTsMentions', () => {
  const MENTIONS = readContract('mentions')

  it('accepts the shipped contract and emits valid Go and TypeScript', () => {
    expect(() => checkMentions(MENTIONS)).not.toThrow()
    const go = emitGoMentions(MENTIONS)
    const ts = emitTsMentions(MENTIONS)
    expect(go).toContain('MentionScheme')
    expect(go).toContain('MentionAllowedParams')
    expect(go).toContain('MentionNeutralizedLabelChars')
    expect(ts).toContain('export const MENTION_SCHEME = "leapmux:" as const')
    expect(ts).toContain('export type MentionKind = typeof MENTION_KINDS[number]')
    expect(ts).toContain('export const MENTION_ALLOWED_PARAMS')
  })

  it('rejects a pathBearingKinds entry outside kinds or mismatched allowedParams', () => {
    expectContractError(
      () => checkMentions({ ...MENTIONS, pathBearingKinds: ['unknown'] }),
      'is not in kinds',
    )
    expectContractError(
      () => checkMentions({ ...MENTIONS, allowedParams: { ...MENTIONS.allowedParams, unknown: [] } }),
      'matches no entry in kinds',
    )
  })
})
