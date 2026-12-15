<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { NodeResources } from '@/api/admin/ops'

const props = defineProps<{ snapshot: NodeResources }>()
const { t, locale } = useI18n()
const keys = ['host', 'gateway', 'application', 'postgres', 'redis'] as const
const captured = computed(() => new Date(props.snapshot.captured_at).toLocaleTimeString(locale.value, { hour12: false }))
const combined = computed(() => props.snapshot.combined === true)
const rows = computed(() => keys.filter(key => !combined.value || key !== 'gateway').map(key => {
  const data = props.snapshot[key]
  const capacity = data?.limit_bytes ?? props.snapshot.host?.limit_bytes
  const percent = data && capacity ? data.used_bytes / capacity * 100 : null
  return { key, data, percent }
}))

function size(bytes: number) {
  const mib = bytes / 1048576
  return mib >= 1024 ? Number((mib / 1024).toFixed(2)) + ' GiB' : Number(mib.toFixed(1)) + ' MiB'
}

function percentText(value: number | null) {
  if (value == null) return '—'
  return value > 0 && value < 0.1 ? '<0.1%' : Number(value.toFixed(1)) + '%'
}

function bar(value: number | null, memory = false) {
  if (value != null && value >= 95) return 'bg-rose-500'
  if (value != null && value >= (memory ? 85 : 80)) return 'bg-amber-500'
  return memory ? 'bg-teal-500' : 'bg-blue-500'
}
</script>

<template>
  <section class="mb-4" data-testid="node-resources">
    <div class="mb-2 flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
      <h3 class="text-sm font-bold text-gray-900 dark:text-gray-100">
        {{ t('admin.ops.resources.title') }}
        <span v-if="snapshot.host" class="ml-1 text-xs font-medium text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.resources.cores', { count: snapshot.cores }) }}
        </span>
      </h3>
      <span v-if="snapshot.host" class="text-xs tabular-nums text-gray-500 dark:text-gray-400">
        {{ t('admin.ops.resources.sampled', { time: captured }) }}
      </span>
    </div>
    <p v-if="!snapshot.host" class="rounded-lg bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:bg-amber-900/20 dark:text-amber-200">
      {{ t('admin.ops.resources.unavailable') }}
    </p>
    <template v-else>
      <div class="grid grid-cols-2 gap-2 sm:gap-3" :class="combined ? 'xl:grid-cols-4' : 'xl:grid-cols-5'">
        <div
          v-for="row in rows" :key="row.key" :data-testid="'resource-' + row.key"
          class="min-w-0 rounded-xl p-3 tabular-nums"
          :class="row.key === 'host' ? ['bg-blue-50/80 dark:bg-blue-950/40', { 'col-span-2 xl:col-span-1': !combined }] : 'bg-gray-50 dark:bg-dark-900'"
        >
          <div class="text-sm font-bold text-gray-900 dark:text-white">
            {{ combined && row.key === 'application' ? t('admin.ops.resources.combinedApp') : t('admin.ops.resources.' + row.key) }}
          </div>
          <template v-if="row.data">
            <div class="mt-2 flex justify-between text-xs text-gray-600 dark:text-gray-300">
              <span>CPU</span><strong>{{ percentText(row.data.cpu_percent) }}</strong>
            </div>
            <div class="mt-1 h-1 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-700" aria-hidden="true">
              <div class="h-full rounded-full" :class="bar(row.data.cpu_percent)" :style="{ width: (row.data.cpu_percent ?? 0) + '%' }" />
            </div>
            <div class="mt-2 flex justify-between text-xs text-gray-600 dark:text-gray-300">
              <span>{{ t('admin.ops.memory') }}</span><strong>{{ percentText(row.percent) }}</strong>
            </div>
            <div class="mt-1 h-1 overflow-hidden rounded-full bg-gray-200 dark:bg-dark-700" aria-hidden="true">
              <div class="h-full rounded-full" :class="bar(row.percent, true)" :style="{ width: Math.min(100, row.percent ?? 0) + '%' }" />
            </div>
            <div class="mt-2 flex flex-wrap gap-x-1 text-xs text-gray-600 dark:text-gray-300">
              <span class="whitespace-nowrap">{{ size(row.data.used_bytes) }}</span>
              <span v-if="row.data.limit_bytes != null" class="whitespace-nowrap">/ {{ size(row.data.limit_bytes) }}</span>
              <span v-else class="text-gray-500 dark:text-gray-400">· {{ t('admin.ops.resources.shared') }}</span>
            </div>
          </template>
          <p v-else class="mt-4 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.ops.resources.missing') }}</p>
        </div>
      </div>
      <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ combined ? t('admin.ops.resources.combinedScope') : t('admin.ops.resources.scope') }}</p>
    </template>
  </section>
</template>
