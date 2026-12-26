<template>
  <el-dialog
    v-model="visible"
    :title="isEditingAccount ? '编辑抢兑规则' : '添加抢兑规则'"
    :width="width"
    :top="top"
    class="account-dialog"
    :close-on-click-modal="false"
  >
    <div class="dialog-content">
      <div class="form-section">
        <div class="section-title">
          <el-icon><User /></el-icon>
          <span>基本信息</span>
        </div>
        <el-form
          :model="form"
          label-position="top"
        >
          <el-row :gutter="16">
            <el-col :span="isMobile ? 24 : 12">
              <el-form-item
                label="云盘账号"
                required
              >
                <el-select
                  v-if="!isAdmin"
                  v-model="form.account_id"
                  placeholder="请选择云盘账号"
                  style="width: 100%;"
                  :disabled="isEditingAccount"
                  :loading="userAccountsLoading"
                  :no-data-text="userAccountsLoading ? '正在加载云盘账号...' : '暂无云盘账号，请先到账号页面添加'"
                  :size="controlSize"
                  filterable
                  clearable
                  reserve-keyword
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
                      style="float: right; margin-top: 3px;"
                    >
                      {{ acc.is_active === false ? '停用' : '可用' }}
                    </el-tag>
                  </el-option>
                </el-select>
                <el-select
                  v-else
                  v-model="form.account_id"
                  placeholder="搜索并选择云盘账号"
                  style="width: 100%;"
                  :disabled="isEditingAccount"
                  :size="controlSize"
                  filterable
                  remote
                  clearable
                  reserve-keyword
                  :remote-method="(keyword: string) => $emit('searchAccounts', keyword)"
                  :loading="accountSearchLoading"
                  no-data-text="输入手机号/备注/用户名进行搜索"
                >
                  <el-option
                    v-for="acc in allAccountsSearchResults"
                    :key="acc.id"
                    :label="acc.remark ? `${acc.remark} (${acc.phone}) [${acc.username}]` : `${acc.phone} [${acc.username}]`"
                    :value="acc.id"
                    :disabled="acc.is_active === false"
                  >
                    <span>{{ acc.remark ? `${acc.remark} (${acc.phone}) [${acc.username}]` : `${acc.phone} [${acc.username}]` }}</span>
                    <el-tag
                      size="small"
                      :type="acc.is_active === false ? 'danger' : 'success'"
                      style="float: right; margin-top: 3px;"
                    >
                      {{ acc.is_active === false ? '停用' : '可用' }}
                    </el-tag>
                  </el-option>
                </el-select>
              </el-form-item>
            </el-col>
            <el-col :span="isMobile ? 24 : 12">
              <el-form-item
                label="选择商品"
                required
              >
                <el-select
                  v-model="form.product_id"
                  placeholder="选择要兑换的商品"
                  style="width: 100%;"
                  filterable
                  :size="controlSize"
                >
                  <el-option
                    v-for="product in products"
                    :key="product.id"
                    :label="`${product.prize_name} (${product.p_order}云朵)`"
                    :value="product.id"
                  />
                </el-select>
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label="备注">
            <el-input
              v-model="form.remark"
              placeholder="给这个账号添加备注（可选）"
              :size="controlSize"
            />
          </el-form-item>
        </el-form>
      </div>

      <div class="form-section">
        <div class="section-title">
          <el-icon><Timer /></el-icon>
          <span>抢兑时间设置</span>
        </div>
        <p class="rule-hint">
          <span v-if="referenceTime">商品参考场次 {{ referenceTime }}（北京时间）。</span>
          规则时间仅用于未单独设置时间的任务。已指定时间的任务请在「抢兑任务」中核对。
        </p>
        <el-form
          :model="form"
          label-position="top"
        >
          <el-row :gutter="16">
            <el-col
              v-for="(label, key) in timeLabels"
              :key="key"
              :span="isMobile ? 24 : 12"
            >
              <el-form-item
                :label="label"
                required
              >
                <el-input
                  type="time"
                  step="60"
                  :aria-label="label"
                  :model-value="form[key]?.slice(0, 5)"
                  :size="controlSize"
                  @update:model-value="form[key] = $event ? `${$event}:00` : ''"
                />
              </el-form-item>
            </el-col>
          </el-row>
        </el-form>
      </div>

      <div
        v-if="isEditingAccount"
        class="form-section"
      >
        <div class="section-title">
          <el-icon><Setting /></el-icon>
          <span>账号状态</span>
        </div>
        <el-form
          :model="form"
          label-position="top"
        >
          <el-form-item>
            <el-switch
              v-model="form.is_active"
              active-text="启用抢兑"
              inactive-text="暂停抢兑"
              :size="controlSize"
            />
          </el-form-item>
        </el-form>
      </div>
    </div>
    <template #footer>
      <div class="dialog-footer">
        <el-button
          :size="controlSize"
          @click="visible = false"
        >
          取消
        </el-button>
        <el-button
          type="primary"
          :size="controlSize"
          :disabled="!form.exchange_time_1 || !form.exchange_time_2"
          @click="$emit('submit')"
        >
          确定
        </el-button>
      </div>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { Setting, Timer, User } from '@element-plus/icons-vue'
import { exchangeMinute } from '@/utils/exchange-schedule'
import type { Product } from '@/api/exchange'
import type { AccountSearchItem } from '@/api/account'
import type { ExchangeRuleForm } from '@/composables/exchange/useExchangeForms'

const visible = defineModel<boolean>({ required: true })
const form = defineModel<ExchangeRuleForm>('form', { required: true })

const props = defineProps<{
  isMobile: boolean
  isAdmin: boolean
  isEditingAccount: boolean
  width: string
  top: string
  controlSize: 'large' | 'default' | 'small'
  userAccounts: any[]
  userAccountsLoading: boolean
  allAccountsSearchResults: AccountSearchItem[]
  accountSearchLoading: boolean
  products: Product[]
}>()

const timeLabels = { exchange_time_1: '第一次抢兑', exchange_time_2: '第二次抢兑' }
const referenceTime = computed(() => exchangeMinute(props.products.find(item => item.id === form.value.product_id)?.restock_time))

defineEmits<{
  searchAccounts: [keyword: string]
  submit: []
}>()
</script>

<style scoped>
.dialog-content { max-height: min(70vh, 720px); overflow-y: auto; padding: 4px; }
.form-section { background: rgba(248,250,252,.85); border: 1px solid rgba(226,232,240,.9); border-radius: 18px; padding: 16px; margin-bottom: 14px; }
.section-title { display: flex; align-items: center; gap: 8px; margin-bottom: 14px; font-size: 15px; font-weight: 700; color: #0f172a; }
.section-title .el-icon { color: #409eff; }
.rule-hint { color: #64748b; margin: 0 0 12px; font-size: 13px; line-height: 1.6; }
.dialog-footer { display: flex; justify-content: flex-end; gap: 10px; }
@media (max-width: 768px) {
  .dialog-content { max-height: 76vh; padding: 0; }
  .form-section { padding: 14px; border-radius: 16px; }
  .dialog-footer { flex-direction: column-reverse; }
  .dialog-footer :deep(.el-button) { width: 100%; margin-left: 0; }
}
</style>
