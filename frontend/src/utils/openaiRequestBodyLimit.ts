export const maxOpenAIRequestBodyMiB = 4096

export function validOpenAIRequestBodyLimit(value: unknown): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= maxOpenAIRequestBodyMiB
}
