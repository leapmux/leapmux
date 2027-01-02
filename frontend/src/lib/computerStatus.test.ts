import { describe, expect, it } from 'vitest'
import { ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'
import { isClearedComputerStatus } from './computerStatus'

describe('isClearedComputerStatus', () => {
  // The record lists every status, so a new one does not compile until somebody
  // decides whether it clears the frame.
  const cleared: Record<ComputerSessionStatus, boolean> = {
    [ComputerSessionStatus.UNSPECIFIED]: false,
    [ComputerSessionStatus.OFFLINE]: true,
    [ComputerSessionStatus.PREFLIGHT]: false,
    [ComputerSessionStatus.READY]: false,
    [ComputerSessionStatus.ACTIVE]: false,
    [ComputerSessionStatus.AWAITING_HANDBACK]: true,
  }

  it.each(Object.entries(cleared))('answers for the status %s with %s', (status, expected) => {
    expect(isClearedComputerStatus(Number(status))).toBe(expected)
  })
})
