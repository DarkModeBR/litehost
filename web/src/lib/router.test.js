import { test, expect } from 'vitest'
import { parseRoute } from './router.js'

test('parseRoute maps every hash route', () => {
  expect(parseRoute('#/login')).toEqual({ name: 'login', params: {} })
  expect(parseRoute('#/bots')).toEqual({ name: 'bots', params: {} })
  expect(parseRoute('')).toEqual({ name: 'bots', params: {} })
  expect(parseRoute('#/')).toEqual({ name: 'bots', params: {} })
  expect(parseRoute('#/bots/new')).toEqual({ name: 'newBot', params: {} })
  expect(parseRoute('#/bots/ab12cd34')).toEqual({ name: 'bot', params: { id: 'ab12cd34' } })
  expect(parseRoute('#/machines')).toEqual({ name: 'machines', params: {} })
  expect(parseRoute('#/settings/')).toEqual({ name: 'settings', params: {} })
  expect(parseRoute('#/bots/../x').name).toBe('notFound')
  expect(parseRoute('#/bots/UPPER123').name).toBe('notFound')
})
