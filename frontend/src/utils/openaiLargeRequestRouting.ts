export interface OpenAILargeRequestRouting {
  enabled: boolean
  threshold_mib: number
  account_ids: number[]
}

export function largeRequestRoutingDraft(value?: OpenAILargeRequestRouting): OpenAILargeRequestRouting {
  return {
    enabled: value?.enabled ?? false,
    threshold_mib: value?.threshold_mib ?? 32,
    account_ids: [...(value?.account_ids ?? [])]
  }
}

export function largeRequestRoutingError(value: OpenAILargeRequestRouting): string | undefined {
  const { threshold_mib: size, account_ids: ids } = value
  if (!Number.isInteger(size) || size < 1 || size > 4096) return 'autoConfig.largeRequest.invalidSize'
  if (value.enabled && !ids.length) return 'autoConfig.largeRequest.choose'
  if (ids.length > 200 || ids.some(id => !Number.isSafeInteger(id) || id <= 0) || new Set(ids).size !== ids.length) {
    return 'autoConfig.largeRequest.invalidAccounts'
  }
}
