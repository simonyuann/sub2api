<template>
  <div>
    <div class="mb-1 flex items-center justify-between gap-3">
      <label class="input-label mb-0" :for="inputId">{{ t('admin.accounts.openai.requestBodyLimit') }}</label>
      <slot />
    </div>
    <div class="relative w-36" :class="{ 'opacity-50': disabled }">
      <input
        :id="inputId"
        v-model.number="size"
        type="number"
        min="0"
        :max="maxOpenAIRequestBodyMiB"
        step="1"
        required
        :disabled="disabled"
        :aria-describedby="inputId + '-hint'"
        :aria-invalid="!disabled && !validOpenAIRequestBodyLimit(size)"
        class="input w-full pr-14 tabular-nums"
        data-testid="openai-request-body-limit"
      />
      <span class="pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm text-gray-500 dark:text-gray-400">MiB</span>
    </div>
    <p :id="inputId + '-hint'" class="input-hint">
      {{ t('admin.accounts.openai.requestBodyLimitHint') }}
    </p>
    <p v-if="!disabled && !validOpenAIRequestBodyLimit(size)" class="mt-1 text-xs text-red-500" role="alert">
      {{ t('admin.accounts.openai.requestBodyLimitInvalid') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { maxOpenAIRequestBodyMiB, validOpenAIRequestBodyLimit } from '@/utils/openaiRequestBodyLimit'

defineProps<{ disabled?: boolean }>()
const size = defineModel<number | ''>({ required: true })
const inputId = useId()
const { t } = useI18n()
</script>
