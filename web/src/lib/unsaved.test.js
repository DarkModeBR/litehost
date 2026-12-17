import { beforeEach, describe, expect, test, vi } from 'vitest'
import { get } from 'svelte/store'
import { cancelLeave, confirmLeave, guardLeave, hasUnsaved, leaveAsk, markDirty } from './unsaved.js'
import { followHash, route, parseRoute, resetShown } from './router.js'

beforeEach(() => {
  markDirty('a', false)
  markDirty('b', false)
  cancelLeave()
})

describe('guardLeave', () => {
  test('goes on at once with nothing unsaved', () => {
    const go = vi.fn()
    expect(guardLeave(go)).toBe(true)
    expect(go).toHaveBeenCalledOnce()
    expect(get(leaveAsk)).toBe(null)
  })

  test('asks first while an editor is dirty, naming the file', () => {
    markDirty('a', 'config.json')
    expect(hasUnsaved()).toBe(true)
    const go = vi.fn()
    expect(guardLeave(go)).toBe(false)
    expect(go).not.toHaveBeenCalled()
    expect(get(leaveAsk)).toEqual({ name: 'config.json' })
  })

  test('staying keeps the edits and drops the pending step', () => {
    markDirty('a', 'config.json')
    const go = vi.fn()
    guardLeave(go)
    cancelLeave()
    expect(get(leaveAsk)).toBe(null)
    expect(hasUnsaved()).toBe(true)
    confirmLeave() // nothing pending any more
    expect(go).not.toHaveBeenCalled()
  })

  test('discarding clears the dirty marks and then goes on', () => {
    markDirty('a', 'config.json')
    markDirty('b', 'index.js')
    let seen = null
    guardLeave(() => (seen = hasUnsaved()))
    confirmLeave()
    expect(seen).toBe(false) // the step runs with the guard already open
    expect(get(leaveAsk)).toBe(null)
  })

  test('a clean editor (or one that unmounts) stops guarding', () => {
    markDirty('a', 'config.json')
    markDirty('a', false)
    expect(hasUnsaved()).toBe(false)
  })
})

describe('followHash', () => {
  const env = () => ({ replace: vi.fn(), go: vi.fn() })

  test('follows a hash change when nothing is unsaved', () => {
    resetShown('#/bots')
    const e = env()
    followHash('#/machines', e)
    expect(get(route)).toEqual(parseRoute('#/machines'))
    expect(e.replace).not.toHaveBeenCalled()
  })

  test('with unsaved edits puts the shown page back and asks; discarding goes on', () => {
    resetShown('#/bots/ab12cd34')
    route.set(parseRoute('#/bots/ab12cd34'))
    markDirty('a', 'config.json')
    const e = env()
    followHash('#/machines', e)
    expect(get(route)).toEqual(parseRoute('#/bots/ab12cd34')) // still on the bot
    expect(e.replace).toHaveBeenCalledWith('#/bots/ab12cd34')
    expect(get(leaveAsk)).toEqual({ name: 'config.json' })
    confirmLeave()
    expect(e.go).toHaveBeenCalledWith('#/machines')
    followHash('#/machines', e) // the hashchange that go() causes
    expect(get(route)).toEqual(parseRoute('#/machines'))
  })

  test('staying leaves the route alone', () => {
    resetShown('#/bots/ab12cd34')
    route.set(parseRoute('#/bots/ab12cd34'))
    markDirty('a', 'config.json')
    const e = env()
    followHash('#/settings', e)
    cancelLeave()
    expect(e.go).not.toHaveBeenCalled()
    expect(get(route)).toEqual(parseRoute('#/bots/ab12cd34'))
  })
})
