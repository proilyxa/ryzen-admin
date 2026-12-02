import type { Preset, Status } from './api'

// Not a preset card, just an id in active.presetId; values come from status.factorySet.
export const FACTORY_ID = 'factory'

export const isFactoryActive = (s: Status | null | undefined) =>
  s?.active.kind === 'preset' && s.active.presetId === FACTORY_ID

// null if factory values aren't read.
export function factoryPreset(s: Status | null | undefined): Preset | null {
  if (!s?.factorySet) return null
  return { id: FACTORY_ID, name: '', builtin: true, set: s.factorySet }
}
