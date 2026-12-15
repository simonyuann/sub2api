import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import type { NodeResources } from '@/api/admin/ops'
import zh from '@/i18n/locales/zh/admin/ops'
import en from '@/i18n/locales/en/admin/ops'
import OpsNodeResources from '../OpsNodeResources.vue'

const gb = 2 ** 30
const sample: NodeResources = {
  captured_at: '2026-12-15T04:45:00Z',
  cores: 8,
  host: { cpu_percent: 15, used_bytes: gb * 3, limit_bytes: gb * 8 },
  gateway: { cpu_percent: 6.2, used_bytes: 1.25 * gb, limit_bytes: gb * 6.25 },
  application: { cpu_percent: 0.6, used_bytes: 64 * 2 ** 20, limit_bytes: gb * 3 },
  postgres: { cpu_percent: 1.2, used_bytes: gb, limit_bytes: null },
  redis: { cpu_percent: null, used_bytes: 12 * 2 ** 20, limit_bytes: null },
}

function view(snapshot: NodeResources, locale = 'zh') {
  const i18n = createI18n({ legacy: false, locale, messages: { zh: { admin: zh }, en: { admin: en } } })
  return mount(OpsNodeResources, { props: { snapshot }, global: { plugins: [i18n] } })
}

describe('server resource readings', () => {
  it('distinguishes host and service denominators', () => {
    const w = view(sample)
    const card = (k: string) => w.get('[data-testid="resource-' + k + '"]').text()
    expect(card('host')).toContain('37.5%')
    expect(card('gateway')).toContain('20%')
    expect(card('gateway')).toContain('6.25 GiB')
    expect(card('application')).toContain('64 MiB')
    expect(card('application')).toContain('3 GiB')
    expect(card('postgres')).toContain('12.5%')
    expect(card('postgres')).toContain('共享整机')
    expect(card('redis')).toContain('—')
    expect(w.text()).not.toContain('NaN')
  })
  it('separates missing components from zero usage', () => {
    const w = view({ ...sample, gateway: null }, 'en')
    expect(w.get('[data-testid="resource-gateway"]').text()).toContain('No sample')
    expect(w.text()).toContain('Main application')
  })
  it('shows one combined reading and a four-column layout only when explicitly configured', () => {
    const snapshot = { ...sample, combined: true, application: { cpu_percent: 12, used_bytes: 1.5 * gb, limit_bytes: 6 * gb } }
    const w = view(snapshot)
    expect(w.findAll('[data-testid^="resource-"]')).toHaveLength(4)
    expect(w.find('[data-testid="resource-gateway"]').exists()).toBe(false)
    expect(w.get('[data-testid="resource-application"]').text()).toContain('主应用（含模型网关）')
    expect(w.text()).toContain('25%')
    expect(w.text()).toContain('6 GiB')
    expect(w.text()).not.toContain('6.25 GiB')
    expect(w.html()).toContain('xl:grid-cols-4')
    expect(w.findAll('p')).toHaveLength(0)
    expect(view({ ...snapshot, gateway: null }, 'en').text()).toContain('Application and gateway')
  })
  it('does not show stale measurements', () => {
    const w = view({ ...sample, host: null })
    expect(w.text()).toContain('暂时无法')
    expect(w.text()).not.toContain('GiB')
  })
})
