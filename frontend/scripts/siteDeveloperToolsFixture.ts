import type { setupClient as realSetupClient, SetupDestination } from '../src/api/developerTools'
import { create } from '@bufbuild/protobuf'
import { InspectSetupResponseSchema, PreviewSetupResponseSchema, SetupAction, SetupDirectory, SetupShell, SetupState, SetupTool } from '../src/generated/proto/leapmux/v1/setup_pb'

export { checkedReceipt, reconcileSetupRoutes, reviewedRequest, setupPickerRoutes, visitSetupDestinations } from '../src/api/developerTools'

const windows = create(InspectSetupResponseSchema, {
  account: 'dev',
  hostname: 'build-win',
  os: 'Windows',
  home: 'C:\\Users\\dev',
  destinationId: 'windows',
  workerId: 'build-win',
  recoveryScopeId: 'windows-review',
  options: [
    {
      key: {
        option: { case: 'tool', value: SetupTool.COMMANDS },
      },
      applicable: true,
      selectedByDefault: true,
    },
    {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      applicable: true,
      selectedByDefault: true,
    },
  ],
  resources: [
    {
      name: 'lmx.exe',
      path: 'C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\lmx.exe',
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      state: SetupState.ABSENT,
    },
    {
      name: 'PowerShell profile',
      key: {
        option: { case: 'startupProfileId', value: 'windows-powershell' },
      },
      state: SetupState.NEEDS_REVIEW,
      reason: 'Confirm the profile in the intended PowerShell host.',
    },
    {
      name: 'leapmux-review',
      key: {
        option: { case: 'skillName', value: 'leapmux-review' },
      },
      state: SetupState.MODIFIED,
    },
  ],
})
const linux = create(InspectSetupResponseSchema, {
  account: 'builder',
  hostname: 'build-linux',
  os: 'Linux',
  home: '/home/builder',
  destinationId: 'linux',
  workerId: 'build-linux',
  recoveryScopeId: 'linux-review',
  options: [
    {
      key: {
        option: { case: 'tool', value: SetupTool.COMPLETION },
      },
      applicable: true,
      selectedByDefault: true,
    },
    {
      key: {
        option: { case: 'completion', value: SetupShell.ZSH },
      },
      applicable: true,
      selectedByDefault: true,
    },
  ],
  resources: [
    {
      name: 'lmx',
      path: '/home/builder/.local/bin/lmx',
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      state: SetupState.CURRENT,
    },
    {
      name: 'zsh completion',
      key: {
        option: { case: 'completion', value: SetupShell.ZSH },
      },
      state: SetupState.UNVERIFIED,
      path: '/home/builder/.zsh/completions/_leapmux',
    },
    {
      name: 'leapmux-review',
      key: {
        option: { case: 'skillName', value: 'leapmux-review' },
      },
      state: SetupState.CURRENT,
    },
  ],
})
const hosts = [
  {
    inventory: linux,
    tool: SetupTool.COMPLETION,
    notes: [],
    change: {
      action: SetupAction.EDIT_PROFILE,
      backsUpOriginal: true,
      summary: 'Update the zsh startup file.',
      paths: ['/home/builder/.zshrc'],
      diff: '+fpath=(\'/home/builder/.zsh/completions\' $fpath)',
      actionable: true,
    },
  },
  {
    inventory: windows,
    tool: SetupTool.COMMANDS,
    notes: ['Confirm the PowerShell profile before editing its startup file.'],
    change: {
      action: SetupAction.INSTALL_COMMAND,
      summary: 'Install both commands in the user CLI directory.',
      paths: [
        'C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\leapmux.exe',
        'C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\lmx.exe',
      ],
      actionable: true,
    },
  },
]

export async function inspectDestinations() {
  const destinations: SetupDestination[] = hosts.map(({ inventory }) => ({
    route: inventory.workerId,
    workerId: inventory.workerId,
    label: `${inventory.os} build · ${inventory.account}@${inventory.hostname}`,
    online: true,
    inventory,
  }))
  return { destinations }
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

export function setupSession() {
  return {
    signal,
    readHistory: async () => ({ batches: [], invalidBatchIds: [] }),
    history: readOnly,
  }
}

export function setupClient(workerId?: string): ReturnType<typeof realSetupClient> {
  const host = hosts.find(({ inventory }) => inventory.workerId === workerId)
  if (!host)
    throw new Error('Unknown documentation destination.')
  return {
    inspectSetup: async () => host.inventory,
    previewSetup: async ({ intent }) => {
      if (intent?.destinationId !== host.inventory.destinationId)
        throw new Error('The preview does not belong to this documentation destination.')
      return create(PreviewSetupResponseSchema, {
        destinationId: host.inventory.destinationId,
        recoveryScopeId: host.inventory.recoveryScopeId,
        notes: host.notes,
        changes: intent.tools?.includes(host.tool)
          ? [host.change]
          : [],
      })
    },
    applySetup: readOnly,
    getSetupResult: readOnly,
    listSetupResults: readOnly,
    resumeSetup: readOnly,
    retireSetup: readOnly,
    verifySetup: readOnly,
  }
}
