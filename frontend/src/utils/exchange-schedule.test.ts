import { expect, it } from 'vitest'
import type { ExchangeTask } from '@/api/exchange'
import { exchangeTaskSlots, formatExchangeDateTime, nextExchangeSlotLabel, normalizeExchangeSchedule, normalizeExchangeTime } from './exchange-schedule'

it('previews the next future slot in Beijing, including midnight and rollover', () => {
  const times = ['16:00:00', '00:00:00', '10:00:00']
  expect(nextExchangeSlotLabel(times, new Date('2026-12-27T07:59:59Z'))).toBe('今天 16:00')
  expect(nextExchangeSlotLabel(times, new Date('2026-12-27T08:00:00Z'))).toBe('明天 00:00')
  expect(nextExchangeSlotLabel(times, new Date('2026-12-27T16:00:00Z'))).toBe('今天 10:00')
  expect(nextExchangeSlotLabel([], new Date())).toBe('')
  expect(formatExchangeDateTime('2026-12-27T16:00:00Z')).toContain('00:00')
  expect(formatExchangeDateTime('invalid')).toBe('-')
})

it('uses the same task and rule slot precedence as the worker', () => {
  const task = { exchange_account: { exchange_time_1: '10:00:00', exchange_time_2: '16:00:00' } } as ExchangeTask
  expect(exchangeTaskSlots(task)).toEqual(['10:00', '16:00'])
  task.restock_times = '10:30:00'
  expect(exchangeTaskSlots(task)).toEqual(['10:30'])
  task.scheduled_exchange_time = '17:51:00'
  expect(exchangeTaskSlots(task)).toEqual(['17:51'])
  task.restock_times = '16:30:00，10:00:00'
  expect(exchangeTaskSlots(task)).toEqual(['10:00', '16:30'])
})

it('normalizes one daily slot', () => {
  expect(normalizeExchangeSchedule({ restock_times: ['17:51'] })).toEqual({
    scheduled_exchange_time: '17:51:00', restock_times: ['17:51:00'], restock_cycle: 'daily', calendar_policy: 'all'
  })
})

it.each(['fixed', 'long_term'])('supports multiple slots for %s and ignores obsolete hidden fields', (taskType) => {
  const form = { task_type: taskType, scheduled_exchange_time: '17:51:00', restock_times: ['16:00', '10:00', '16:00:00'], custom_cron: '30 10 * * 5', calendar_policy: 'workday' }
  expect(normalizeExchangeSchedule(form)).toEqual({
    scheduled_exchange_time: undefined, restock_times: ['10:00:00', '16:00:00'], restock_cycle: 'daily', calendar_policy: 'all'
  })
})

it('requires valid minute slots and accepts midnight', () => {
  expect(normalizeExchangeTime('00:00')).toBe('00:00:00')
  expect(() => normalizeExchangeSchedule({ restock_times: [] })).toThrow('至少选择')
  for (const time of ['25:00', '10:60', '10:00:05', 'invalid']) {
    expect(() => normalizeExchangeSchedule({ restock_times: [time] })).toThrow('时间格式')
  }
})
