import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import GroupOptionItem from '../GroupOptionItem.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string, values?: { rate: number }) => values ? `${key}:${values.rate}` : key }),
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ cachedPublicSettings: null }),
}))

describe('GroupOptionItem description layout', () => {
  it('applies multiline and overflow-safe text styles', () => {
    const description = 'First section\nvery-long-unbroken-description-value-that-must-not-overflow'
    const wrapper = mount(GroupOptionItem, {
      props: {
        name: 'Example group',
        platform: 'openai',
        description,
      },
      global: {
        stubs: {
          GroupBadge: true,
        },
      },
    })

    const descriptionElement = wrapper
      .findAll('span')
      .find((element) => element.text() === description)

    expect(descriptionElement).toBeDefined()
    expect(descriptionElement?.classes()).toContain('whitespace-pre-line')
    expect(descriptionElement?.classes()).toContain('[overflow-wrap:anywhere]')
    expect(descriptionElement?.classes()).toContain('line-clamp-3')
    expect(wrapper.find('[title]').attributes('title')).toBe(description)
  })
})

describe('user-facing group rate', () => {
  it('shows the OpenAI reference label and keeps the effective billing rate in the tooltip', async () => {
    const wrapper = mount(GroupOptionItem, {
      props: { name: 'OpenAI', platform: 'openai', userDisplayGroupId: 4, rateMultiplier: 0.22, userRateMultiplier: 0.18 },
      global: { stubs: { GroupBadge: true } },
    })
    expect(wrapper.text()).toContain('common.groupReferenceRate:0.1')
    expect(wrapper.find('[title="common.groupBillingRateHint:0.18"]').exists()).toBe(true)
    await wrapper.setProps({ userDisplayGroupId: 9 })
    expect(wrapper.text()).toContain('0.18x')
    expect(wrapper.text()).not.toContain('common.groupReferenceRate')
    await wrapper.setProps({ userDisplayGroupId: undefined })
    expect(wrapper.text()).toContain('0.22x')
  })
})
