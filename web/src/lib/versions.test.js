import { describe, expect, test } from 'vitest'
import { versionAvailable } from './versions.js'

describe('versionAvailable', () => {
  test('a version whose zip is gone cannot be used', () => {
    expect(versionAvailable({ id: 'a', available: false })).toBe(false)
  })
  test('available, or a panel that does not send the flag', () => {
    expect(versionAvailable({ id: 'a', available: true })).toBe(true)
    expect(versionAvailable({ id: 'a' })).toBe(true)
    expect(versionAvailable(null)).toBe(false)
  })
})
