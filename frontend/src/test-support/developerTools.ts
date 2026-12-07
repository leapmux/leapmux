import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import {
  DeveloperToolsStatusSchema,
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
    terminal?: MessageInitShape<typeof SetupCapabilityStatusSchema>
    agents?: MessageInitShape<typeof SetupCapabilityStatusSchema>
  },
) {
  return create(DeveloperToolsStatusSchema, {
    destinationId: overrides?.destinationId ?? id,
    workerId: overrides?.workerId ?? id,
    account: overrides?.account ?? 'developer',
    hostname: overrides?.hostname ?? id,
    os: overrides?.os ?? 'linux',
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
