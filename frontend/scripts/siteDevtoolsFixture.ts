import type { devtoolsClient as realClient, SetupMachine } from '../src/api/devtools'
import { create } from '@bufbuild/protobuf'
import {
  DevtoolsStatusSchema,
  DiffWorkerSkillsResponseSchema,
  GetDevtoolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupCapabilityStatusSchema,
  SetupCliCommandState,
  SetupNoteKind,
  SetupNoteSeverity,
  SetupShell,
} from '../src/generated/proto/leapmux/v1/setup_pb'

const linux = create(DevtoolsStatusSchema, {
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
    cliCommands: ['leapmux', 'lmx'].map(command => ({ command, path: `/home/builder/.local/bin/${command}`, state: SetupCliCommandState.CURRENT })),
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
    totalSkills: 7,
    skillTargets: ['/home/builder/.agents/skills'],
    skillHealth: { current: 7 },
    notes: [],
  }),
})

const windows = create(DevtoolsStatusSchema, {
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
    cliCommands: ['leapmux', 'lmx'].map(command => ({ command, path: `C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\${command}.exe`, state: SetupCliCommandState.MISSING })),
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
    totalSkills: 7,
    skillTargets: ['C:\\Users\\dev\\.agents\\skills'],
    skillHealth: { current: 6, modified: 1 },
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
        canDiff: true,
        severity: SetupNoteSeverity.WARNING,
      },
    ],
  }),
})

const machines: SetupMachine[] = [
  {
    route: linux.workerId,
    workerId: linux.workerId,
    label: 'Linux build',
    os: linux.os,
    online: true,
    loading: false,
    status: linux,
  },
  {
    route: windows.workerId,
    workerId: windows.workerId,
    label: 'Windows build',
    os: windows.os,
    online: true,
    loading: false,
    status: windows,
  },
]

export const workerInfoStore = {
  workerInfo(workerId: string) {
    const machine = machines.find(row => row.workerId === workerId)
    return machine
      ? { name: machine.label, os: machine.os }
      : null
  },
  getOs(workerId: string) {
    return machines.find(row => row.workerId === workerId)?.os ?? ''
  },
  getAppearance() {
    return null
  },
}

export async function inspectMachine(machine: SetupMachine) {
  return machine
}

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

export function devtoolsClient(workerId?: string): ReturnType<typeof realClient> {
  const host = machines.find(m => m.workerId === workerId)
  if (!host?.status)
    throw new Error('Unknown documentation destination.')
  return {
    get: async () => create(GetDevtoolsResponseSchema, { status: host.status! }),
    set: readOnly,
    diffSkills: async () => create(DiffWorkerSkillsResponseSchema, {
      results: host.status!.agents!.notes.map(note => ({
        path: note.path,
        name: note.skillName,
        target: note.skillTarget,
        state: 'modified',
        files: [
          { relativeFile: 'SKILL.md', unifiedDiff: '--- a/SKILL.md\n+++ b/SKILL.md\n@@ -1 +1 @@\n-Local review\n+Bundled review\n' },
        ],
      })),
    }),
  }
}
