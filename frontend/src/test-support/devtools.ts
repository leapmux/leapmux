import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import {
  DevtoolsStatusSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupCapabilityStatusSchema,
  SetupShell,
} from '~/generated/proto/leapmux/v1/setup_pb'

export function setupHost(
  id: string,
  overrides?: {
    destinationId?: string
    workerId?: string
    account?: string
    hostname?: string
    os?: string
    home?: string
    backupDirectory?: string
    terminal?: MessageInitShape<typeof SetupCapabilityStatusSchema>
    agents?: MessageInitShape<typeof SetupCapabilityStatusSchema>
  },
) {
  return create(DevtoolsStatusSchema, {
    destinationId: overrides?.destinationId ?? id,
    workerId: overrides?.workerId ?? id,
    account: overrides?.account ?? 'developer',
    hostname: overrides?.hostname ?? id,
    os: overrides?.os ?? 'linux',
    backupDirectory: overrides?.backupDirectory ?? '',
    home: overrides?.home ?? '/home/developer',
    terminal: create(SetupCapabilityStatusSchema, overrides?.terminal ?? {
      capability: SetupCapability.TERMINAL,
      state: SetupCapabilityState.OFF,
      cliBinDir: '/home/developer/.local/bin',
      shells: [
        {
          shell: SetupShell.ZSH,
          label: 'zsh',
          profilePath: '/home/developer/.zshrc',
          includeLine: `[ -f '/home/developer/.local/share/leapmux/shell/init.zsh' ] && . '/home/developer/.local/share/leapmux/shell/init.zsh'`,
          configured: false,
          lineManaged: false,
        },
      ],
      notes: [],
    }),
    agents: create(SetupCapabilityStatusSchema, overrides?.agents ?? {
      capability: SetupCapability.AGENTS,
      state: SetupCapabilityState.OFF,
      installedSkills: 0,
      totalSkills: 7,
      skillTargets: ['agents'],
      notes: [],
    }),
  })
}
