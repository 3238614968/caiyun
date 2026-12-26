import type { ExchangeTask } from '@/api/exchange'

interface ScheduleForm {
  restock_times: string[]
}

const beijingClock = new Intl.DateTimeFormat('en-GB', {
  timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'
})
const beijingDateTime = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'
})

export function formatExchangeDateTime(value?: string): string {
  const timestamp = value ? Date.parse(value) : NaN
  return Number.isFinite(timestamp) ? beijingDateTime.format(timestamp) : '-'
}

export function exchangeMinute(value?: string): string {
  const time = typeof value === 'string' ? value.trim() : ''
  return /^([01]\d|2[0-3]):[0-5]\d(:00)?$/.test(time) ? time.slice(0, 5) : ''
}

export function normalizeExchangeTime(value: string): string {
  const minute = exchangeMinute(value)
  if (!minute) throw new Error('抢兑时间格式应为 HH:mm，例如 10:00、16:00')
  return `${minute}:00`
}

// New tasks are daily. The current minute has already fired, even if the
// browser is in another time zone. Existing tasks use the API's next_run_at.
export function nextExchangeSlotLabel(times: string[], now: Date): string {
  const slots = times.map(exchangeMinute).filter(Boolean).sort()
  if (!slots.length) return ''
  const current = beijingClock.format(now)
  const next = slots.find(slot => slot > current)
  return next ? `今天 ${next}` : `明天 ${slots[0]}`
}

// Mirror the worker's precedence for old tasks with both time fields set.
export function exchangeTaskSlots(task: ExchangeTask): string[] {
  const rule = task.exchange_rule || task.exchange_account
  const slots = String(task.restock_times || '').split(/[,，;；\r\n\t]/).map(item => item.trim()).filter(Boolean)
  if (slots.length <= 1 && task.scheduled_exchange_time) return [task.scheduled_exchange_time.slice(0, 5)]
  const times = slots.length ? slots : [rule?.exchange_time_1, rule?.exchange_time_2]
  return [...new Set(times.map(time => time?.slice(0, 5) || '').filter(Boolean))].sort()
}

export function normalizeExchangeSchedule(form: ScheduleForm) {
  const slots = [...new Set(form.restock_times.map(normalizeExchangeTime))].sort()
  if (slots.length === 0) throw new Error('请至少选择一个抢兑时间')
  if (slots.length > 100) throw new Error('抢兑时间不能超过 100 个')
  return {
    scheduled_exchange_time: slots.length === 1 ? slots[0] : undefined,
    restock_times: slots,
    restock_cycle: 'daily' as const,
    calendar_policy: 'all' as const
  }
}
