<template>
  <section class="min-w-0 space-y-4 rounded-2xl border border-gray-200 bg-white p-5 text-gray-900 shadow-sm dark:border-dark-700 dark:bg-dark-900 dark:text-gray-100"
    data-testid="large-request-routing" aria-labelledby="large-request-heading">
    <header class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <h2 id="large-request-heading" class="text-lg font-semibold">{{ t('autoConfig.largeRequest.title') }}</h2>
        <span class="rounded-md bg-gray-100 px-2 py-1 text-xs text-gray-600 dark:bg-dark-800 dark:text-dark-200">OpenAI · HTTP</span>
      </div>
      <label class="flex items-center gap-2 text-sm">
        <input v-model="model.enabled" type="checkbox" role="switch" class="h-4 w-4 rounded text-primary-600"
          :aria-label="t('autoConfig.largeRequest.enable')" data-testid="large-request-enabled" />
        {{ t('autoConfig.enable') }}
      </label>
    </header>
    <p class="text-sm leading-6 text-gray-500 dark:text-gray-400">{{ t('autoConfig.largeRequest.hint') }}</p>
    <div class="flex min-w-0 flex-wrap gap-5">
      <div class="min-w-0 flex-[2_1_20rem] space-y-2">
        <label for="large-request-threshold" class="input-label mb-0">{{ t('autoConfig.largeRequest.threshold') }}</label>
        <div class="flex flex-wrap items-center gap-2">
          <div class="relative w-32">
            <input id="large-request-threshold" v-model.number="model.threshold_mib" type="number"
              class="input w-full pr-12 tabular-nums" min="1" max="4096" step="1" required
              data-testid="large-request-threshold" aria-describedby="large-request-unit" />
            <span id="large-request-unit" class="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm text-gray-500">MiB</span>
          </div>
          <div class="flex flex-wrap gap-1" role="group" :aria-label="t('autoConfig.largeRequest.presets')">
            <button v-for="size in [16, 32, 64, 128]" :key="size" type="button"
              class="rounded-lg border px-2.5 py-2 text-sm font-medium tabular-nums transition-colors"
              :class="model.threshold_mib === size
                ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-900/30 dark:text-primary-300'
                : 'border-gray-200 text-gray-600 hover:bg-gray-50 dark:border-dark-600 dark:text-dark-200 dark:hover:bg-dark-800'"
              :aria-label="size + ' MiB'" :aria-pressed="model.threshold_mib === size"
              :data-testid="'large-request-preset-' + size" @click="model.threshold_mib = size">
              {{ size }}
            </button>
          </div>
        </div>
      </div>
      <ApiKeyAccountPicker v-model="model.account_ids" class="flex-[3_1_25rem]" :disabled="saving" platform="openai" parents-only
        :label="t('autoConfig.largeRequest.targets')" hint="" :search-label="t('autoConfig.largeRequest.search')">
        <template #status="{ account }">
          <span v-if="!account.schedulable || account.status !== 'active'" class="shrink-0 text-xs text-amber-700 dark:text-amber-300">
            {{ t('autoConfig.largeRequest.unavailable') }}
          </span>
        </template>
      </ApiKeyAccountPicker>
    </div>
    <p v-if="validation" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t(validation) }}</p>
    <p v-else class="rounded-xl bg-gray-50 px-4 py-3 text-sm leading-6 dark:bg-dark-800" aria-live="polite" data-testid="large-request-preview">
      {{ model.enabled ? t('autoConfig.largeRequest.preview', { size: model.threshold_mib, count: model.account_ids.length }) : t('autoConfig.largeRequest.off') }}
    </p>
    <div class="flex flex-wrap items-center justify-between gap-3">
      <p class="min-w-0 flex-1 basis-80 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('autoConfig.largeRequest.limits') }}</p>
      <button type="button" class="btn btn-primary" data-testid="large-request-save"
        :disabled="saving || !!validation" @click="$emit('save')">
        {{ t(saving ? 'autoConfig.saving' : 'autoConfig.largeRequest.save') }}
      </button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ApiKeyAccountPicker from '@/components/admin/user/ApiKeyAccountPicker.vue'
import { largeRequestRoutingError, type OpenAILargeRequestRouting } from '@/utils/openaiLargeRequestRouting'

defineProps<{ saving: boolean }>()
defineEmits<{ save: [] }>()
const model = defineModel<OpenAILargeRequestRouting>({ required: true })
const { t } = useI18n()
const validation = computed(() => largeRequestRoutingError(model.value))
</script>
