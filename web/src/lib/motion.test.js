import { expect, test } from 'vitest'
import { motion, prefersReducedMotion } from './motion.js'

test('motion durations collapse to 0 under reduced motion', () => {
  expect(motion(180, false)).toBe(180)
  expect(motion(180, true)).toBe(0)
})

test('prefersReducedMotion reads the media query and tolerates its absence', () => {
  expect(prefersReducedMotion((q) => ({ matches: q.includes('reduce') }))).toBe(true)
  expect(prefersReducedMotion(() => ({ matches: false }))).toBe(false)
  expect(prefersReducedMotion(undefined)).toBe(false)
  expect(
    prefersReducedMotion(() => {
      throw new Error('x')
    }),
  ).toBe(false)
})
