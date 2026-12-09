<template>
  <div class="flex justify-between gap-2">
    <span class="text-gray-500 dark:text-gray-400">{{ label }}</span>
    <span class="font-mono">{{ display }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { formatScaled } from '@/utils/pricing'

const props = withDefaults(
  defineProps<{
    label: string
    value: number | null
    unit: string
    scale: number
    /** 展示货币：模型目录价以 USD 存储，可用渠道页展示原始美元价格。 */
    currency?: 'CNY' | 'USD'
  }>(),
  { value: null, currency: 'USD' }
)

const display = computed(() =>
  props.value == null ? '-' : `${formatScaled(props.value, props.scale, 0, props.currency)} ${props.unit}`
)
</script>
