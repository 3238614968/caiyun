<template>
  <el-card
    shadow="hover"
    class="product-card"
    :class="{ 'sold-out': isSoldOut, mobile: isMobile }"
  >
    <div
      class="product-layout"
      :class="{ mobile: isMobile }"
    >
      <div
        class="product-image"
        :class="{ mobile: isMobile, 'has-image': imageUrl }"
      >
        <picture
          v-if="imageUrl"
          class="product-picture"
        >
          <source
            v-if="imageSource?.avifSrc"
            :srcset="imageSource.avifSrc"
            type="image/avif"
          >
          <img
            :src="imageUrl"
            :alt="product.prize_name"
            class="product-img"
            loading="lazy"
            decoding="async"
            fetchpriority="low"
            @error="handleProductImageError"
          >
        </picture>
        <div class="product-image-fallback">
          <el-icon
            :size="isMobile ? 36 : 48"
            color="#409EFF"
          >
            <Present />
          </el-icon>
        </div>
      </div>

      <div
        class="product-content"
        :class="{ mobile: isMobile }"
      >
        <div class="product-title">
          {{ product.prize_name }}
        </div>
        <div
          class="product-meta"
          :class="{ mobile: isMobile }"
        >
          <el-tag
            size="small"
            effect="plain"
            type="info"
          >
            {{ product.category }}
          </el-tag>
          <span class="product-price">
            <el-icon><Cloudy /></el-icon>
            <span class="price-value">{{ product.p_order }}</span>
          </span>
        </div>

        <div class="product-stock">
          <div class="stock-header">
            <span>同步库存</span>
            <span
              class="stock-value"
              :class="{ low: product.daily_remainder_count <= 10, empty: product.daily_remainder_count === 0 }"
            >
              {{ product.daily_remainder_count }}/{{ stockLimit }}
            </span>
          </div>
          <el-progress
            :percentage="stockPercentage"
            :status="stockStatus"
            :stroke-width="isMobile ? 6 : 10"
            :show-text="false"
            class="stock-progress"
          />
          <div class="stock-note">
            <span>{{ referenceTime ? `参考场次 ${referenceTime}` : '场次未提供' }}</span>
            <span v-if="product.last_stock_check">{{ formatExchangeDateTime(product.last_stock_check) }} 同步</span>
          </div>
        </div>

        <div
          v-loading="!!busy"
          class="exchange-actions"
          :aria-busy="busy"
        >
          <el-button
            :type="isSoldOut ? 'warning' : 'primary'"
            class="exchange-btn"
            :disabled="busy"
            :aria-label="`${isSoldOut ? '预定' : '定时抢兑'}：${product.prize_name}`"
            :size="isMobile ? 'small' : 'default'"
            @click="isSoldOut ? emit('reserve', product) : emit('createTask', product)"
          >
            {{ isSoldOut ? '预定' : '定时抢兑' }}
          </el-button>
          <el-button
            v-if="!isSoldOut && immediateEnabled"
            type="success"
            class="exchange-btn"
            :disabled="busy"
            :aria-label="`立即兑换：${product.prize_name}`"
            :size="isMobile ? 'small' : 'default'"
            @click="emit('immediate', product)"
          >
            立即兑换
          </el-button>
        </div>
      </div>
    </div>
  </el-card>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { Cloudy, Present } from '@element-plus/icons-vue'
import type { Product } from '@/api/exchange'
import type { ProductImageSource } from '@/utils/product-image'
import { exchangeMinute, formatExchangeDateTime } from '@/utils/exchange-schedule'

type ProductWithDailyCount = Product & { daily_count?: number }

const props = defineProps<{
  product: ProductWithDailyCount
  imageSource?: ProductImageSource | null
  isMobile: boolean
  immediateEnabled: boolean
  busy?: boolean
}>()

const emit = defineEmits<{
  reserve: [product: ProductWithDailyCount]
  immediate: [product: ProductWithDailyCount]
  createTask: [product: ProductWithDailyCount]
}>()

const imageUrl = computed(() => props.imageSource?.src || '')
const isSoldOut = computed(() => props.product.stock_status === 'sold_out' || props.product.daily_remainder_count === 0)
const stockLimit = computed(() => props.product.daily_count || props.product.daily_limit_count || '-')
const stockPercentage = computed(() => {
  const limit = props.product.daily_limit_count || 0
  if (limit <= 0) {
    return props.product.daily_remainder_count > 0 ? 50 : 0
  }
  return Math.round((props.product.daily_remainder_count / limit) * 100)
})
const stockStatus = computed(() => {
  if (isSoldOut.value) return 'exception'
  if (stockPercentage.value <= 20) return 'exception'
  if (stockPercentage.value <= 50) return 'warning'
  return 'success'
})
const referenceTime = computed(() => exchangeMinute(props.product.restock_time))

const handleProductImageError = (event: Event) => {
  const image = event.target as HTMLImageElement | null
  if (image) {
    const picture = image.closest('picture')
    if (picture) {
      const pictureElement = picture as HTMLElement
      pictureElement.style.display = 'none'
    } else {
      image.style.display = 'none'
    }
  }
}
</script>

<style scoped>
.product-card {
  overflow: hidden;
  transition: transform .2s ease, box-shadow .2s ease, border-color .2s ease;
}

.product-card :deep(.el-card__body) {
  padding: 14px;
  height: 100%;
}

.product-card:hover {
  transform: translateY(-2px);
}

.product-card.sold-out {
  opacity: 1;
}

.product-card.sold-out .product-image {
  filter: grayscale(100%);
}

.product-layout {
  display: flex;
  flex-direction: column;
  height: 100%;
}

.product-layout.mobile {
  flex-direction: row;
  align-items: stretch;
  gap: 12px;
}

.product-image {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 122px;
  margin: -14px -14px 14px;
  overflow: hidden;
  border-radius: 22px 22px 0 0;
  background: linear-gradient(135deg, rgba(224, 242, 254, .72) 0%, rgba(239, 246, 255, .5) 100%);
  border-bottom: 1px solid rgba(255, 255, 255, .72);
}

.product-image.mobile {
  width: 88px;
  height: 88px;
  margin: 0;
  border-radius: 16px;
  flex-shrink: 0;
  border-bottom: none;
}

.product-img {
  width: 100%;
  height: 100%;
  object-fit: contain;
  padding: 14px;
  transition: transform .2s ease;
  position: relative;
  z-index: 1;
}

.product-card:hover .product-img {
  transform: scale(1.05);
}

.product-picture {
  display: contents;
}

.product-image-fallback {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: linear-gradient(135deg, rgba(224, 242, 254, .52), rgba(186, 230, 253, .3));
  z-index: 0;
}

.product-image.has-image .product-image-fallback {
  z-index: -1;
}

.product-content {
  display: flex;
  flex-direction: column;
  gap: 10px;
  height: 100%;
}

.product-content.mobile {
  min-width: 0;
  flex: 1;
  gap: 8px;
}

.product-title {
  font-size: 15px;
  font-weight: 700;
  color: #303133;
  line-height: 1.45;
  min-height: 44px;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.product-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.product-price {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  font-size: 14px;
  font-weight: 700;
  color: #409eff;
  background: rgba(239, 246, 255, .92);
  padding: 5px 10px;
  border-radius: 999px;
  border: 1px solid rgba(191, 219, 254, .9);
}

.product-stock {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: auto;
  padding: 10px 12px;
  border-radius: 14px;
  background: rgba(248, 250, 252, .84);
  border: 1px solid rgba(226, 232, 240, .8);
  font-size: 12px;
  color: #64748b;
}

.stock-header,
.stock-note {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
}

.stock-value {
  font-size: 13px;
  font-weight: 700;
  color: #059669;
}

.stock-value.low {
  color: #d97706;
}

.stock-value.empty {
  color: #dc2626;
}

.stock-progress {
  border-radius: 999px;
  overflow: hidden;
}

.stock-note span:first-child {
  color: #334155;
  font-weight: 600;
}

.exchange-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.exchange-actions .exchange-btn {
  flex: 1 1 86px;
  margin: 0;
  min-height: 40px;
  border-radius: 14px;
  font-weight: 700;
}

@media (max-width: 768px) {
  .product-layout.mobile {
    flex-direction: row;
  }

  .product-image.mobile {
    width: 84px;
    height: 84px;
  }

  .product-title {
    min-height: auto;
    font-size: 14px;
  }
}
</style>
