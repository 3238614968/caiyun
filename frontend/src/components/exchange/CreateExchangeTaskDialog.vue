<template>
  <el-dialog
    v-model="visible"
    title="创建抢兑任务"
    :close-on-click-modal="!submitting"
    :close-on-press-escape="!submitting"
    :show-close="!submitting"
    :width="isMobile ? '92%' : '640px'"
  >
    <ol
      class="task-stepper"
      aria-label="任务配置进度"
    >
      <li :class="{ complete: form.product_id }">
        <i>{{ form.product_id ? '✓' : '01' }}</i>选择商品
      </li><li :class="{ complete: selectedAccountCount }">
        <i>{{ selectedAccountCount ? '✓' : '02' }}</i>选择账号
      </li><li :class="{ complete: form.restock_times.length }">
        <i>{{ form.restock_times.length ? '✓' : '03' }}</i>安排时间
      </li>
    </ol>

    <el-form
      :model="form"
      :label-position="isMobile ? 'top' : 'right'"
      :label-width="isMobile ? '80px' : '104px'"
    >
      <el-form-item
        label="兑换商品"
        required
      >
        <el-select
          v-model="form.product_id"
          placeholder="请选择商品"
          filterable
          clearable
          style="width: 100%;"
          @change="handleProductChange"
        >
          <el-option
            v-for="product in products"
            :key="product.id"
            :label="`${product.prize_name} (${product.p_order}云朵)`"
            :value="product.id"
          >
            <span>{{ product.prize_name }}</span>
            <span class="option-meta">{{ product.p_order }}云朵 · {{ product.category || '未分类' }}</span>
          </el-option>
        </el-select>
      </el-form-item>

      <el-form-item
        v-if="currentProduct"
        label="商品信息"
      >
        <div class="product-summary">
          <span>{{ currentProduct.prize_name }}</span>
          <el-tag
            size="small"
            type="primary"
          >
            {{ currentProduct.p_order }}云朵
          </el-tag>
          <el-tag
            size="small"
            :type="currentProduct.stock_status === 'available' ? 'success' : 'warning'"
          >
            {{ currentProduct.stock_status === 'available' ? '同步时有库存' : '可预定' }}
          </el-tag>
        </div>
      </el-form-item>

      <el-form-item
        v-if="hasCloudAccounts"
        label="抢兑账号"
        required
      >
        <div class="account-select-block">
          <el-select
            v-model="form.account_ids"
            placeholder="可搜索手机号/备注，支持多选"
            filterable
            clearable
            multiple
            collapse-tags
            collapse-tags-tooltip
            reserve-keyword
            :loading="userAccountsLoading"
            style="width: 100%;"
            @change="handleCloudAccountChange"
          >
            <el-option
              v-for="acc in userAccounts"
              :key="acc.id"
              :label="acc.remark ? `${acc.remark} (${acc.phone})` : acc.phone"
              :value="acc.id"
              :disabled="acc.is_active === false"
            >
              <span>{{ acc.remark ? `${acc.remark} (${acc.phone})` : acc.phone }}</span>
              <el-tag
                size="small"
                :type="acc.is_active === false ? 'danger' : 'success'"
                class="account-state"
              >
                {{ acc.is_active === false ? '停用' : '可用' }}
              </el-tag>
            </el-option>
          </el-select>
          <div class="account-actions">
            <span class="selected-count">已选择 {{ selectedAccountCount }} 个账号</span>
            <el-button
              link
              type="primary"
              @click="selectAllCloudAccounts"
            >
              全选可用账号
            </el-button>
            <el-button
              link
              @click="clearSelectedAccounts"
            >
              清空
            </el-button>
          </div>
        </div>
      </el-form-item>

      <el-form-item
        v-else-if="accounts.length > 0"
        label="抢兑规则"
        required
      >
        <div class="account-select-block">
          <el-select
            v-model="form.exchange_rule_ids"
            placeholder="请选择已有抢兑规则，支持多选"
            filterable
            clearable
            multiple
            collapse-tags
            collapse-tags-tooltip
            style="width: 100%;"
            @change="handleExchangeRuleChange"
          >
            <el-option
              v-for="acc in accounts"
              :key="acc.id"
              :label="acc.remark || acc.phone"
              :value="acc.id"
              :disabled="acc.is_active === false"
            />
          </el-select>
          <div class="account-actions">
            <span class="selected-count">已选择 {{ selectedAccountCount }} 个抢兑规则</span>
            <el-button
              link
              type="primary"
              @click="selectAllExchangeRules"
            >
              全选可用规则
            </el-button>
            <el-button
              link
              @click="clearSelectedAccounts"
            >
              清空
            </el-button>
          </div>
        </div>
      </el-form-item>

      <el-alert
        v-else
        type="warning"
        :closable="false"
        title="暂无可用云盘账号，请先到账号管理页面添加账号。"
      />

      <el-alert
        v-if="lowBalanceCount"
        class="balance-hint"
        type="warning"
        :closable="false"
        :title="`上次同步时，所选账号中有 ${lowBalanceCount} 个不足 ${currentProduct?.p_order} 云朵，请在开抢前确认余额。`"
      />

      <el-form-item
        label="抢兑时间"
        required
      >
        <div class="time-select-block">
          <div
            v-if="currentProduct"
            class="hint-text"
          >
            <template v-if="referenceTime">
              商品参考场次 <strong>{{ referenceTime }}</strong>（北京时间）
              <el-button
                v-if="!form.restock_times.includes(`${referenceTime}:00`)"
                type="primary"
                link
                @click="addTime(referenceTime)"
              >
                加入此场次
              </el-button>
            </template>
            <template v-else>
              商品未提供场次，默认时间仅供参考，请按活动页核对。
            </template>
          </div>
          <div class="selected-times">
            <el-tag
              v-for="time in form.restock_times"
              :key="time"
              closable
              size="large"
              @close="removeTime(time)"
            >
              {{ time.slice(0, 5) }}
            </el-tag>
            <span
              v-if="form.restock_times.length === 0"
              class="hint-text"
            >请添加至少一个时间点</span>
          </div>
          <div class="time-input-row">
            <input
              v-model="pendingTime"
              type="time"
              step="60"
              aria-label="新增抢兑时间"
              class="time-picker"
              @keydown.enter.prevent="addTime(pendingTime)"
            >
            <el-button
              :disabled="!pendingTime"
              @click="addTime(pendingTime)"
            >
              添加时间
            </el-button>
          </div>
          <span
            v-if="hasUnaddedTime"
            class="hint-text unadded-time"
            role="status"
          >{{ pendingTime }} 尚未加入计划，请点击「添加时间」或清空输入。</span>
        </div>
      </el-form-item>

      <el-form-item label="长期抢兑">
        <div class="long-term-option">
          <el-switch
            v-model="longTerm"
            aria-label="长期抢兑"
          />
          <span class="hint-text">{{ longTerm ? '每天执行，成功后仍可能再次消耗云朵' : '只执行最近一场，失败后不再自动换场' }}</span>
        </div>
      </el-form-item>
    </el-form>
    <template #footer>
      <div
        class="task-plan-preview"
        aria-live="polite"
      >
        <span v-if="paused">抢兑已暂停，任务保存后需等待管理员开启。</span>
        <span v-else-if="nextSlot">
          {{ longTerm ? '长期' : '单次' }} · 预计下次：<strong>{{ nextSlot }}</strong>（北京时间）
          <small>系统提前 1 分钟预热，无需手动提前。</small>
        </span>
        <span v-else>添加时间后，即可创建任务</span>
      </div>
      <el-button
        :disabled="submitting"
        @click="visible = false"
      >
        取消
      </el-button>
      <el-button
        type="primary"
        :disabled="!canSubmit"
        :loading="submitting"
        :aria-busy="submitting"
        @click="$emit('submit')"
      >
        确定
      </el-button>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { exchangeMinute, nextExchangeSlotLabel, normalizeExchangeTime } from '@/utils/exchange-schedule'
import { createExchangeReservationPreset } from '@/composables/exchange/useExchangeReservationPreset'
import { clearExchangeRuleSelection, syncCloudAccountSelection, syncExchangeRuleSelection, type ExchangeTaskForm } from '@/composables/exchange/useExchangeForms'
import type { Account } from '@/api/account'
import type { ExchangeRule, Product } from '@/api/exchange'

const visible = defineModel<boolean>({ required: true })
const form = defineModel<ExchangeTaskForm>('form', { required: true })

const props = defineProps<{
  isMobile: boolean
  accounts: ExchangeRule[]
  products: Product[]
  userAccounts: Account[]
  userAccountsLoading: boolean
  paused?: boolean
  submitting?: boolean
}>()

defineEmits<{
  submit: []
}>()

const pendingTime = ref('')
const now = ref(new Date())
let timesEdited = false
const longTerm = computed({
  get: () => form.value.task_type === 'long_term',
  set: (value: boolean) => { form.value.task_type = value ? 'long_term' : 'fixed' }
})
watch(visible, (open, _, onCleanup) => {
  if (!open) return
  pendingTime.value = ''
  timesEdited = false
  now.value = new Date()
  const timer = window.setInterval(() => { now.value = new Date() }, 1000)
  onCleanup(() => window.clearInterval(timer))
})

const hasCloudAccounts = computed(() => props.userAccounts.length > 0)
const currentProduct = computed(() => props.products.find(product => product.id === form.value.product_id))
const referenceTime = computed(() => exchangeMinute(currentProduct.value?.restock_time))
const nextSlot = computed(() => nextExchangeSlotLabel(form.value.restock_times, now.value))
const hasUnaddedTime = computed(() => Boolean(pendingTime.value && !form.value.restock_times.includes(`${pendingTime.value}:00`)))
const selectedAccountCount = computed(() => (
  hasCloudAccounts.value ? form.value.account_ids.length : form.value.exchange_rule_ids.length
))
const lowBalanceCount = computed(() => {
  const price = currentProduct.value?.p_order || 0
  const insufficient = (balance?: number) => typeof balance === 'number' && balance < price
  if (hasCloudAccounts.value) {
    return props.userAccounts.filter(account => form.value.account_ids.includes(account.id) && insufficient(account.cloud_count)).length
  }
  return props.accounts.filter(rule => form.value.exchange_rule_ids.includes(rule.id) && insufficient(rule.account?.cloud_count)).length
})
const canSubmit = computed(() => Boolean(currentProduct.value && selectedAccountCount.value && nextSlot.value && !hasUnaddedTime.value))

const handleProductChange = () => {
  if (!timesEdited && currentProduct.value) {
    form.value.restock_times = createExchangeReservationPreset(currentProduct.value).restockTimes
  }
}

const addTime = (value: string) => {
  if (!value) return
  try {
    const time = normalizeExchangeTime(value)
    if (form.value.restock_times.includes(time)) {
      ElMessage.info('该时间已添加')
    } else if (form.value.restock_times.length >= 100) {
      ElMessage.warning('抢兑时间不能超过 100 个')
      return
    } else {
      form.value.restock_times = [...form.value.restock_times, time].sort()
      timesEdited = true
    }
    if (value === pendingTime.value) pendingTime.value = ''
  } catch (error) {
    ElMessage.warning((error as Error).message)
  }
}

const removeTime = (time: string) => {
  timesEdited = true
  form.value.restock_times = form.value.restock_times.filter(value => value !== time)
}

const handleCloudAccountChange = () => {
  syncCloudAccountSelection(form.value)
  clearExchangeRuleSelection(form.value)
}

const handleExchangeRuleChange = () => {
  form.value.account_id = null
  form.value.account_ids = []
  form.value.exchange_rule_id = form.value.exchange_rule_ids[0] ?? null
  form.value.exchange_account_id = null
  form.value.exchange_account_ids = []
  syncExchangeRuleSelection(form.value)
}

const selectAllCloudAccounts = () => {
  form.value.account_ids = props.userAccounts.filter(acc => acc.is_active !== false).map(acc => acc.id)
  handleCloudAccountChange()
}

const selectAllExchangeRules = () => {
  form.value.exchange_rule_ids = props.accounts.filter(acc => acc.is_active !== false).map(acc => acc.id)
  form.value.exchange_rule_id = form.value.exchange_rule_ids[0] ?? null
  handleExchangeRuleChange()
}

const clearSelectedAccounts = () => {
  form.value.account_id = null
  form.value.account_ids = []
  clearExchangeRuleSelection(form.value)
}
</script>

<style scoped>
.balance-hint { margin-bottom: 16px; }
.time-select-block .unadded-time { color: #b45309; }
.hint-text strong, .task-plan-preview strong { color: #1d4ed8; font-variant-numeric: tabular-nums; }
.product-summary { display:flex; align-items:center; gap:8px; flex-wrap:wrap; color:#334155; }
.option-meta { float:right; color:#94a3b8; font-size:12px; margin-left:12px; }
.account-state { float:right; margin-top:3px; }
.account-select-block { width:100%; display:flex; flex-direction:column; gap:8px; }
.account-actions { display:flex; align-items:center; gap:12px; flex-wrap:wrap; }
.selected-count { color:#64748b; font-size:13px; margin-right:auto; }
.hint-text { color:#64748b; font-size:13px; line-height:1.6; }
.time-select-block { width:100%; display:flex; flex-direction:column; gap:10px; }
.selected-times { display:flex; flex-wrap:wrap; gap:8px; }
.time-input-row, .long-term-option { display:flex; align-items:center; gap:12px; flex-wrap:wrap; }
.time-picker { width:160px; height:32px; box-sizing:border-box; padding:0 10px; border:1px solid #dcdfe6; border-radius:4px; background:white; color:#334155; font:inherit; outline:none; }
.time-picker:focus { border-color:#409eff; }
@media (max-width:520px) {
  .time-input-row { gap:8px; }
  .time-picker { width:124px; }
}
.task-stepper { display: flex; justify-content: space-between; gap: 12px; list-style: none; margin: 0 0 28px; padding: 0 0 20px; border-bottom: 1px solid var(--line); }
.task-stepper li { display: flex; align-items: center; gap: 8px; font-size: 11px; color: var(--text-muted); }
.task-stepper i { font-style: normal; width: 24px; height: 24px; display: grid; place-items: center; border: 1px solid var(--line); border-radius: 50%; font-size: 9px; transition: background .2s, color .2s; }
.task-stepper .complete { color: var(--text-secondary); }
.task-stepper .complete i { background: var(--accent-soft); border-color: #c6e2ff; color: var(--accent); }
.task-plan-preview { flex: 0 0 100%; box-sizing: border-box; text-align: left; background: var(--surface-subtle); border: 1px solid var(--line); border-radius: 9px; padding: 12px; margin-bottom: 14px; font-size: 14px; color: var(--text-secondary); }
.task-plan-preview small { display: block; margin-top: 6px; line-height: 1.5; color: #64748b; font-size: 12px; }
@media (max-width: 768px) {
  .task-stepper { display: none; }
  .task-plan-preview { padding: 8px 10px; margin-bottom: 0; font-size: 13px; }
  .task-plan-preview small { margin-top: 2px; }
  .time-select-block { gap: 6px; }
}
</style>
