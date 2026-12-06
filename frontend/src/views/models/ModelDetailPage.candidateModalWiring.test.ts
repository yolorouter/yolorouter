// @vitest-environment happy-dom
//
// The model detail page's wiring of the mapping editor: the editor judges a
// mapping's billing against the model's declared outputs — which video
// billing modes it may offer, whether the row can be enabled — and that
// declaration reaches the adding editor through exactly one seam: the page
// passing the loaded model's output_modalities as the editor's prop. The
// editor's own suite injects the prop through a test host, so without this
// case a page that dropped the binding would go unnoticed. The editor is
// stubbed out here: the page's props are the subject, not the editor's
// behavior.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import naive from 'naive-ui'
import { defineComponent, nextTick } from 'vue'

import { getModel, getModelImpact, type Model } from '../../api/models'
import { listModelsForProvider } from '../../api/providers'

vi.mock('../../api/models', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/models')>()
  return { ...actual, getModel: vi.fn(), getModelImpact: vi.fn() }
})

vi.mock('../../api/providers', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/providers')>()
  return { ...actual, listModelsForProvider: vi.fn() }
})

const getModelMock = vi.mocked(getModel)
const getImpactMock = vi.mocked(getModelImpact)
const catalogueMock = vi.mocked(listModelsForProvider)

// Must be imported after the vi.mock factories are registered.
import ModelDetailPage from './ModelDetailPage.vue'
import CandidateEditModal from '../../components/models/CandidateEditModal.vue'
import zhCN from '../../locales/zh-CN'

const MODEL_ID = 7

// App.vue nests pages under n-config-provider > n-message-provider >
// n-dialog-provider; the page's useMessage()/useDialog() throw without that
// ancestry.
const Host = defineComponent({
  components: { ModelDetailPage },
  template:
    '<NConfigProvider><NMessageProvider><NDialogProvider><ModelDetailPage /></NDialogProvider></NMessageProvider></NConfigProvider>',
})

let wrapper: VueWrapper | null = null

function stubMatchMedia() {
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

function videoOnlyModel(): Model {
  return {
    id: MODEL_ID,
    name: 'video-demo',
    management_status: 1,
    running_status: 'available',
    scheduling_mode: 'failover',
    supports_image_input: null,
    // The declaration the editor's rules key on: a model whose only output
    // is video.
    output_modalities: ['video'],
    context_length: null,
    input_modalities: null,
    supports_tools: null,
    supports_reasoning: null,
    temperature: null,
    candidates: [],
    created_at: '2026-09-01T00:00:00Z',
  }
}

beforeEach(() => {
  stubMatchMedia()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('ModelDetailPage mapping-editor wiring', () => {
  it('hands the loaded model output declaration to the mapping editor', async () => {
    getModelMock.mockResolvedValue(videoOnlyModel())
    getImpactMock.mockResolvedValue({
      allowlisted_keys: [],
      allow_all_key_count: 0,
      candidate_count: 0,
      recent_request_count: 0,
      recent_window_days: 30,
    })
    catalogueMock.mockResolvedValue({ models: [], outcome: null, detail: '' })
    const i18n = createI18n({ legacy: false, locale: 'zh-CN', fallbackLocale: 'zh-CN', messages: { 'zh-CN': zhCN } })
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { template: '<div />' } },
        { path: '/models', component: { template: '<div />' } },
        { path: '/models/:id', component: { template: '<div />' } },
      ],
    })
    await router.push(`/models/${MODEL_ID}`)
    await router.isReady()
    const pinia = createPinia()
    setActivePinia(pinia)
    wrapper = mount(Host, {
      attachTo: document.body,
      global: {
        plugins: [pinia, router, i18n, naive],
        // The editor starts closed, and its own catalog-loading chain is not
        // this case's subject; stubbing it keeps the assertion on the page's
        // prop alone.
        stubs: { CandidateEditModal: true },
      },
    })
    // The editors render only once the model has loaded, so the wait doubles
    // as the load barrier. The page mounts two: the first adds a mapping and
    // is handed the declaration, the second edits an existing mapping and
    // opens on that mapping's current billing mode instead.
    await vi.waitFor(() => {
      const editors = wrapper!.findAllComponents(CandidateEditModal)
      expect(editors, 'mapping editors rendered').toHaveLength(2)
      expect(editors[0].props('outputModalities')).toEqual(['video'])
    })
    await nextTick()
  })
})
