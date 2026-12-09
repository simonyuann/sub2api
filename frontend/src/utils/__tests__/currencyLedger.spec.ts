import { afterEach, describe, expect, it, vi } from 'vitest'
import { convertUsdToCny, formatCurrency, formatCostFixed, ledgerAmount, ledgerInputAmount, refreshUsdCnyRate } from '../format'

afterEach(() => vi.unstubAllGlobals())
describe('native CNY ledger', () => {
  it('keeps balances and top-ups fixed while catalog prices follow server FX', async () => {
    const fetcher = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ data: { currency: 'CNY', usd_cny_rate: 7, rate_date: '2026-10-15', checked_at: '' } }) })
    vi.stubGlobal('fetch', fetcher)
    await refreshUsdCnyRate(true)
    expect(fetcher).toHaveBeenCalledWith('/api/v1/billing/currency', { cache: 'no-store' })
    expect(convertUsdToCny(2 * 0.3)).toBeCloseTo(4.2)
    expect(ledgerAmount(10)).toBe(10)
    expect(ledgerInputAmount(10)).toBe(10)
    expect(formatCurrency(10)).toContain('10.00')
    expect(formatCostFixed(10)).toBe('10.0000')
    fetcher.mockResolvedValue({ ok: true, json: async () => ({ data: { currency: 'CNY', usd_cny_rate: 7.1, rate_date: '2026-10-16', checked_at: '' } }) })
    await refreshUsdCnyRate(true)
    expect(convertUsdToCny(2 * 0.3)).toBeCloseTo(4.26)
    expect(ledgerAmount(10)).toBe(10)
  })
  it('retains the last verified FX when an invalid quote is returned', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ data: { currency: 'CNY', usd_cny_rate: 0 } }) }))
    await expect(refreshUsdCnyRate(true)).rejects.toThrow('Invalid billing currency')
    expect(convertUsdToCny(1)).toBeCloseTo(7.1)
  })
})
