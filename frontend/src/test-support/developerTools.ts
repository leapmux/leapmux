import { create } from '@bufbuild/protobuf'
import { InspectSetupResponseSchema, SetupShell, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'

export function setupHost(id: string, withNu = true, optOut = false) {
  return create(InspectSetupResponseSchema, {
    destinationId: id,
    recoveryScopeId: `scope-${id}`,
    workerId: id,
    account: 'developer',
    hostname: id,
    os: 'linux',
    options: [
      {
        key: {
          option: { case: 'startupUpdates', value: {} },
        },
        applicable: true,
        savedChoice: false,
      },
      ...[SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS].map(value => ({
        key: {
          option: { case: 'tool' as const, value },
        },
        applicable: true,
        selectedByDefault: value !== SetupTool.SKILLS,
      })),
      ...(withNu
        ? [
            {
              key: {
                option: { case: 'completion' as const, value: SetupShell.NUSHELL },
              },
              applicable: true,
              selectedByDefault: true,
            },
            {
              key: {
                option: { case: 'startupProfileId' as const, value: `${id}-profile` },
              },
              applicable: true,
              selectedByDefault: true,
              ...(optOut
                ? { savedChoice: false }
                : {}),
              resolvedPaths: [`/${id}/config.nu`],
            },
          ]
        : []),
    ],
    resources: withNu
      ? [
          {
            id: `${id}-profile`,
            revision: 'profile-revision',
            key: {
              option: { case: 'startupProfileId', value: `${id}-profile` },
            },
          },
        ]
      : [],
    installedShells: withNu
      ? [
          {
            shell: SetupShell.NUSHELL,
            edition: 'nu',
            profileScope: 'interactive',
            profileId: `${id}-profile`,
            profileResolved: true,
          },
        ]
      : [],
  })
}
