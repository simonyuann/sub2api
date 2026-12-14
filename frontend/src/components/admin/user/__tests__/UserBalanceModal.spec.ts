import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import UserBalanceModal from '../UserBalanceModal.vue'
import type { AdminUser } from '@/types'
const mocks = vi.hoisted(() => ({ updateBalance: vi.fn(), recordOfflineTransfer: vi.fn(), showError: vi.fn(), showSuccess: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { users: mocks } }))
vi.mock('@/api/admin/payment', () => ({ adminPaymentAPI: { recordOfflineTransfer: mocks.recordOfflineTransfer } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => mocks }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.clearAllMocks(); vi.spyOn(console, 'error').mockImplementation(() => {}) })
afterEach(() => vi.restoreAllMocks())
describe('balance operation error feedback', () => {
  it('emits the server balance and prevents duplicate submissions while a deposit is pending', async () => {
    const committed = { id: 1, email: 'a@example.com', balance: 5.75 } as AdminUser
    let finish!: (user: AdminUser) => void
    mocks.updateBalance.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const w = mount(UserBalanceModal, { props: { show: true, operation: 'add', user: { ...committed, balance: 5 } },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } } })
    await w.get('input[type="number"]').setValue('1')
    await w.get('form').trigger('submit')
    await w.get('form').trigger('submit')
    expect(mocks.updateBalance).toHaveBeenCalledOnce()
    finish(committed)
    await flushPromises()
    expect(w.emitted('success')).toEqual([[committed]])
    expect(w.emitted('close')).toHaveLength(1)
  })
  it.each([
    [{ message: 'User balance changed; retry' }, 'User balance changed; retry'],
    [{ response: { data: { detail: 'Legacy detail' } } }, 'Legacy detail'],
    [{}, 'common.error'],
  ])('shows the available API error and keeps the dialog open', async (error, message) => {
    mocks.updateBalance.mockRejectedValueOnce(error)
    const w = mount(UserBalanceModal, { props: { show: true, operation: 'add', user: { id: 1, email: 'a@example.com', balance: 5 } as AdminUser },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } } })
    await w.get('input[type="number"]').setValue('1')
    await w.get('form').trigger('submit'); await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith(message)
    expect(w.emitted('success')).toBeUndefined(); expect(w.emitted('close')).toBeUndefined()
    expect(w.get('button[type="submit"]').attributes('disabled')).toBeUndefined()
  })
})

it('sends offline receipts through the payment API without also changing the balance directly', async () => {
  const wrapper = mount(UserBalanceModal, {
    props: { show: true, operation: 'add', user: { id: 1, email: 'a@example.com', balance: 5 } as AdminUser },
    global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } }
  })
  await wrapper.get('input[type="number"]').setValue('110')
  await wrapper.get('input[type="checkbox"]').setValue(true)
  await wrapper.findAll('input[type="number"]')[1].setValue('100')
  await wrapper.get('input[type="text"]').setValue('EXAMPLE-123')
  await wrapper.get('form').trigger('submit')
  await flushPromises()

  expect(mocks.recordOfflineTransfer).toHaveBeenCalledTimes(1)
  expect(mocks.recordOfflineTransfer).toHaveBeenCalledWith({
    user_id: 1,
    credited_amount: 110,
    received_amount: 100,
    received_at: undefined,
    transfer_reference: 'EXAMPLE-123',
    notes: ''
  })
  expect(mocks.updateBalance).not.toHaveBeenCalled()
  expect(wrapper.emitted('success')).toHaveLength(1)
})
