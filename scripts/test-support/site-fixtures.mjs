// The feature matrix fixture that the tests of more than one check of the built site read.

export const SUPPORT_STATES = [
  { id: 'supported', symbol: '✅', label: 'Supported' },
  { id: 'agent-limit', symbol: '🚫', label: 'The agent does not offer it' },
  { id: 'leapmux-limit', symbol: '🚧', label: 'LeapMux does not support it yet' },
]

export const CELL_DETAIL = 'Maintainer evidence that the website must never show.'

export const PROVIDER_DETAIL = 'Provider evidence that stays with the maintainers.'

export const checklist = {
  supportStates: SUPPORT_STATES,
  providerGroups: [
    [
      {
        id: 'pi',
        label: 'Pi',
        url: 'https://pi.dev/',
        icon: '/icons/agents/pi.svg',
        userNote: 'Provider note.',
        detailNote: PROVIDER_DETAIL,
      },
    ],
  ],
  cells: {
    'mcp-input-request': {
      pi: { support: 'agent-limit', userNote: 'Cell-specific **value**. See [the issue](https://pi.dev/issues/1).', detailNote: CELL_DETAIL },
    },
  },
}
