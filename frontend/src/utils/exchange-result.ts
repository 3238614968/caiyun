import type { TagProps } from 'element-plus'

export interface ExchangeResultDisplay {
  label: string
  type: TagProps['type']
}

const cleanResultMessage = (message?: string) => {
  return `${message ?? ''}`
    .split(' | build=')[0]
    .replace(/\s+/g, ' ')
    .trim()
}

export const formatExchangeResult = (message?: string, status?: string, outcome?: string): ExchangeResultDisplay => {
  if (outcome === 'unknown') return { label: '结果待核对', type: 'warning' }
  if (outcome === 'accepted') return { label: '兑换成功', type: 'success' }
  const raw = cleanResultMessage(message)
  const lower = raw.toLowerCase()

  if (!raw) {
    return { label: status === 'success' ? '成功' : '-', type: status === 'success' ? 'success' : 'info' }
  }

  if (raw.includes('兑换结果待确认')) {
    return { label: '结果待核对', type: 'warning' }
  }

  if (raw.includes('已安排任务') || raw.includes('正在抢兑') || raw.includes('避免同月重复兑换') || raw.includes('跳过本次执行')) {
    return { label: '本次已跳过', type: 'info' }
  }

  if (raw.includes('设备认证失败')) {
    return { label: '设备认证未完成', type: 'warning' }
  }

  if (raw.includes('兑换资格查询失败')) {
    return { label: '资格查询失败', type: 'warning' }
  }

  if (raw.includes('兑换资格校验未通过') || raw.includes('兑换条件未满足') || raw.includes('非目标用户')) {
    return { label: '兑换资格未满足', type: 'warning' }
  }

  if (raw.includes('未登录') || raw.includes('登录失效') || raw.includes('重新登录') || raw.includes('JWT') || raw.includes('Token') || raw.includes('账号失效') || raw.includes('账号已失效') || raw.includes('认证为空')) {
    return { label: '账号登录失效', type: 'danger' }
  }

  if (raw.includes('重复兑奖') || raw.includes('重复兑换') || raw.includes('已兑换') || raw.includes('今日已兑换') || raw.includes('本月已兑换')) {
    return { label: '已兑换过', type: 'warning' }
  }

  if (raw.includes('正在抢兑') || raw.includes('已锁定') || raw.includes('跳过本次') || raw.includes('跳过执行')) {
    return { label: '本次已跳过', type: 'warning' }
  }

  if (raw.includes('无库存') || raw.includes('库存不足') || raw.includes('库存已抢完') || raw.includes('已兑完') || raw.includes('已耗尽')) {
    return { label: '库存已抢完', type: 'warning' }
  }

  if (raw.includes('奖品不在线') || raw.includes('不在线') || raw.includes('已下架')) {
    return { label: '商品暂不可兑', type: 'warning' }
  }

  if (raw.includes('云朵不足') || raw.includes('余额不足')) {
    return { label: '云朵不足', type: 'warning' }
  }

  if (raw.includes('商品ID') || raw.includes('prizeId') || raw.includes('http_status=404') || lower.includes('404 not found')) {
    return { label: '商品信息需更新', type: 'warning' }
  }

  if (/code=610\b/.test(raw) || /Error Code[：:]\s*GK/i.test(raw)) {
    return { label: '活动服务拒绝（610/GK）', type: 'warning' }
  }

  if (raw.includes('活动验证未通过')) {
    return { label: '活动验证未通过', type: 'warning' }
  }

  if (raw.includes('活动异常') || raw.includes('Error Code')) {
    return { label: '活动异常', type: 'warning' }
  }

  if (raw.includes('滑块识别置信度') || raw.includes('滑块验证码识别失败') || raw.includes('验证失败')) {
    return { label: '滑块验证未通过', type: 'warning' }
  }

  if (raw.includes('请求失败') || raw.includes('请求返回异常') || raw.includes('超时') || lower.includes('timeout')) {
    return { label: '网络异常', type: 'danger' }
  }

  if (raw.includes('错误') || raw.includes('失败') || lower.includes('failed') || lower.includes('error')) {
    return { label: '兑换失败', type: 'danger' }
  }

  if (status === 'success' || raw.includes('兑换成功') || raw.includes('抢兑成功') || raw.includes('执行成功')) {
    return { label: '兑换成功', type: 'success' }
  }

  const brief = raw.split('|')[0]?.trim() || raw
  return { label: brief.length > 12 ? `${brief.slice(0, 12)}...` : brief, type: status === 'failed' ? 'danger' : 'info' }
}
