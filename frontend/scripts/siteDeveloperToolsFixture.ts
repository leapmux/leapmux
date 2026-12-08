import type { developerToolsClient as realClient, SetupMachine } from '../src/api/developerTools'
import { create } from '@bufbuild/protobuf'
import {
  DeveloperToolsStatusSchema,
  GetDeveloperToolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupCapabilityStatusSchema,
  SetupNoteKind,
  SetupShell,
} from '../src/generated/proto/leapmux/v1/setup_pb'

const linux = create(DeveloperToolsStatusSchema, {
  destinationId: 'linux',
  workerId: 'build-linux',
  hostname: 'build-linux',
  account: 'builder',
  os: 'linux',
  home: '/home/builder',
  terminal: create(SetupCapabilityStatusSchema, {
    capability: SetupCapability.TERMINAL,
    state: SetupCapabilityState.ON,
    cliBinDir: '/home/builder/.local/bin',
    shells: [
      {
        shell: SetupShell.ZSH,
        label: 'zsh',
        profilePath: '/home/builder/.zshrc',
        includeLine: `[ -f '/home/builder/.local/share/leapmux/shell/init.zsh' ] && . '/home/builder/.local/share/leapmux/shell/init.zsh'`,
        configured: true,
        lineManaged: true,
      },
    ],
    notes: [],
  }),
  agents: create(SetupCapabilityStatusSchema, {
    capability: SetupCapability.AGENTS,
    state: SetupCapabilityState.ON,
    installedSkills: 7,
    totalSkills: 7,
    skillTargets: ['agents'],
    notes: [],
  }),
})

const windows = create(DeveloperToolsStatusSchema, {
  destinationId: 'windows',
  workerId: 'build-win',
  hostname: 'build-win',
  account: 'dev',
  os: 'windows',
  home: 'C:\\Users\\dev',
  terminal: create(SetupCapabilityStatusSchema, {
    capability: SetupCapability.TERMINAL,
    state: SetupCapabilityState.OFF,
    cliBinDir: 'C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin',
    shells: [
      {
        shell: SetupShell.POWERSHELL,
        label: 'PowerShell 7',
        profilePath: 'C:\\Users\\dev\\Documents\\PowerShell\\profile.ps1',
        includeLine: `if (Test-Path 'C:\\Users\\dev\\AppData\\Local\\LeapMux\\shell\\init.ps1') { . 'C:\\Users\\dev\\AppData\\Local\\LeapMux\\shell\\init.ps1' }`,
        configured: false,
        lineManaged: false,
      },
    ],
    notes: [],
  }),
  agents: create(SetupCapabilityStatusSchema, {
    capability: SetupCapability.AGENTS,
    state: SetupCapabilityState.ON,
    installedSkills: 6,
    totalSkills: 7,
    skillTargets: ['agents'],
    notes: [
      {
        id: 'skill:agents:leapmux-review',
        capability: SetupCapability.AGENTS,
        kind: SetupNoteKind.SKILL_EDITED,
        title: 'Locally edited skill',
        message: 'leapmux-review has local edits.',
        path: 'C:\\Users\\dev\\.agents\\skills\\leapmux-review\\SKILL.md',
        skillName: 'leapmux-review',
        skillTarget: 'agents',
        canResolve: true,
      },
    ],
  }),
})

const machines: SetupMachine[] = [
  {
    route: linux.workerId,
    workerId: linux.workerId,
    label: `Linux build · ${linux.account}@${linux.hostname}`,
    os: linux.os,
    online: true,
    loading: false,
    status: linux,
  },
  {
    route: windows.workerId,
    workerId: windows.workerId,
    label: `Windows build · ${windows.account}@${windows.hostname}`,
    os: windows.os,
    online: true,
    loading: false,
    status: windows,
  },
]

export async function inspectMachines() {
  return { machines }
}

function readOnly(): never {
  throw new Error('Documentation previews are read-only.')
}

const signal = new AbortController().signal

export function useAuth() {
  return {
    workerTrustScope: () => ({ userId: 'documentation', signal }),
  }
}

export function developerToolsClient(workerId?: string): ReturnType<typeof realClient> {
  const host = machines.find(m => m.workerId === workerId)
  if (!host?.status)
    throw new Error('Unknown documentation destination.')
  return {
    get: async () => create(GetDeveloperToolsResponseSchema, { status: host.status! }),
    set: readOnly,
    diffSkills: readOnly,
  }
}
