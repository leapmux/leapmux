import { describe, expect, it } from 'vitest'
import { EPISODE_STATE_PRESENTATION, EPISODE_WITHOUT_PROMPT_LABEL, LANDMARK_PRESENTATION } from './landmarkPresentation'

describe('LANDMARK_PRESENTATION', () => {
  it('gives every role a non-empty label distinct from every other role', () => {
    const entries = Object.values(LANDMARK_PRESENTATION)
    const labels = new Set<string>()
    for (const entry of entries) {
      expect(entry.label.trim()).not.toBe('')
      expect(entry.tone.startsWith('--')).toBe(true)
      labels.add(entry.label)
    }
    expect(labels.size).toBe(entries.length)
    expect(LANDMARK_PRESENTATION['turn-waiting'].tone).toBe('--success-text')
    expect(LANDMARK_PRESENTATION['turn-interrupted'].tone).toBe('--warning-text')
    expect(LANDMARK_PRESENTATION['turn-failed'].tone).toBe('--danger-text')
  })

  it('keeps the wording of reader labels and exposes episode states', () => {
    expect(LANDMARK_PRESENTATION.prompt.label).toBe('Your message')
    expect(LANDMARK_PRESENTATION.answer.label).toBe('Your response')
    expect(EPISODE_WITHOUT_PROMPT_LABEL).toBe('Before the first prompt')
    expect(EPISODE_STATE_PRESENTATION.working.label).toBe('Working')
    expect(EPISODE_STATE_PRESENTATION.done.label).toBe('Done')
  })
})
