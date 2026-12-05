// @vitest-environment happy-dom
//
// The provider detail page's import-dialog wiring: the dialog judges a
// video-only row's pricing by the provider's upstream base url, and that
// fact reaches the dialog through exactly one seam — the page passing its
// loaded provider's base_url as the dialog's baseUrl prop. The dialog's own
// suite injects the prop through a test host, so without this case a caller
// that dropped the binding would go unnoticed. The dialog is stubbed out
// here: the page's props are the subject, not the dialog's behavior.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import naive from 'naive-ui'
import { defineComponent } from 'vue'

import { getProvider, type Provider } from '../../api/providers'
import { listProviderCandidates } from '../../api/models'
import { getOutboundProxy } from '../../api/systemSettings'

vi.mock('../../api/providers', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/providers')>()
  return { ...actual, getProvider: vi.fn() }
})

vi.mock('../../api/models', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/models')>()
  return { ...actual, listProviderCandidates: vi.fn(), retestCandidate: vi.fn() }
})

vi.mock('../../api/systemSettings', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/systemSettings')>()
  return { ...actual, getOutboundProxy: vi.fn() }
})

const getProviderMock = vi.mocked(getProvider)
const listCandidatesMock = vi.mocked(listProviderCandidates)
const getProxyMock = vi.mocked(getOutboundProxy)

// Must be imported after the vi.mock factories are registered.
import ProviderDetailPage from './ProviderDetailPage.vue'
import ImportModelsModal from '../../components/models/ImportModelsModal.vue'
import zhCN from '../../locales/zh-CN'
import { CANDIDATE_STATUS_ENABLED } from '../../api/candidateStatus'

const PROVIDER_ID = 5

// App.vue nests pages under n-config-provider > n-message-provider >
// n-dialog-provider; the page's useMessage()/useDialog() throw without that
// ancestry.
const Host = defineComponent({
  components: { ProviderDetailPage },
  template:
    '<NConfigProvider><NMessageProvider><NDialogProvider><ProviderDetailPage /></NDialogProvider></NMessageProvider></NConfigProvider>',
})

let wrapper: VueWrapper | null = null

function stubDesktopMatchMedia() {
  const mql = {
    matches: false,
    media: '(max-width: 768px)',
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => true,
  }
  vi.stubGlobal('matchMedia', vi.fn(() => mql))
}

function providerFixture(): Provider {
  return {
    id: PROVIDER_ID,
    name: 'demo-provider',
    provider_type: 'openai',
    base_url: 'https://api.example.com',
    note: '',
    management_status: CANDIDATE_STATUS_ENABLED,
    running_status: 'available',
    keys: [],
    created_at: '2026-09-01T00:00:00Z',
    protocol_endpoints: '',
    proxy_mode: 'off',
    proxy_url: '',
  }
}

beforeEach(() => {
  stubDesktopMatchMedia()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('ProviderDetailPage import-dialog wiring', () => {
  it('hands the loaded provider base url to the import dialog', async () => {
    getProviderMock.mockResolvedValue(providerFixture())
    listCandidatesMock.mockResolvedValue({ list: [] })
    getProxyMock.mockResolvedValue({ mode: 'off', url: '', version: 1 })
    const i18n = createI18n({ legacy: false, locale: 'zh-CN', fallbackLocale: 'zh-CN', messages: { 'zh-CN': zhCN } })
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { template: '<div />' } },
        { path: '/providers', component: { template: '<div />' } },
        { path: '/providers/:id', component: { template: '<div />' } },
      ],
    })
    await router.push(`/providers/${PROVIDER_ID}`)
    await router.isReady()
    const pinia = createPinia()
    setActivePinia(pinia)
    wrapper = mount(Host, {
      attachTo: document.body,
      global: {
        plugins: [pinia, router, i18n, naive],
        // The dialog itself stays closed on this page (show starts false),
        // but stubbing it keeps the assertion on the page's prop alone and
        // spares the dialog's catalogue-loading chain any mocks.
        stubs: { ImportModelsModal: true },
      },
    })
    // The modal renders only once the provider has loaded (the page's own
    // v-if), so the wait doubles as the load barrier.
    await vi.waitFor(() => {
      const dialog = wrapper!.findComponent(ImportModelsModal)
      expect(dialog.exists(), 'import dialog rendered').toBe(true)
      expect(dialog.props('baseUrl')).toBe('https://api.example.com')
    })
  })
})
