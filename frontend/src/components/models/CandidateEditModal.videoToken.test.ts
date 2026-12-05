// @vitest-environment happy-dom
//
// CandidateEditModal — the per-million-tokens video billing mode's editor
// surface:
//
//   - the billing-mode dropdown carries five entries, and the per-million-
//     tokens one is greyed out with its reason spelled out wherever the
//     upstream is not Ark (the same host rule the save path enforces);
//   - a video model's NEW mapping starts on the mode its provider can
//     settle: per-million tokens on Ark, per second on the seconds-settled
//     video vendors, plain token anywhere else;
//   - an existing mapping opens on its stored mode;
//   - the tier name is picked from the closed vocabulary plus the generic
//     tier, a stored name outside it renders marked and removable only and
//     blocks the save, and the price labels follow the mode's unit;
//   - crossing the video unit boundary clears the tier prices.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { ComponentPublicInstance } from 'vue'
import { createI18n } from 'vue-i18n'
import naive, { NInputNumber, NSelect } from 'naive-ui'
import { defineComponent } from 'vue'

import type { ModelCandidate, VideoPricingTiers } from '../../api/models'
import { CANDIDATE_STATUS_DISABLED } from '../../api/candidateStatus'
import FilterSelectField from '../common/FilterSelectField.vue'

// Captured at the store boundary: the payload a save hands over, plus the
// provider rows the preselection and the Ark rule judge. vi.hoisted because
// the vi.mock factory lifts above every const here.
const { updateCandidateMock, providersStoreStub } = vi.hoisted(() => ({
  updateCandidateMock: vi.fn(),
  providersStoreStub: {
    list: [] as unknown[],
    fetchList: vi.fn(async () => undefined),
    listModelsForProvider: vi.fn(async () => ({ models: [] as string[] })),
  },
}))
vi.mock('../../store/models', () => ({
  useModelsStore: () => ({
    updateCandidate: updateCandidateMock,
    createCandidate: vi.fn(),
    testAndCreateCandidate: vi.fn(),
  }),
}))
vi.mock('../../store/providers', () => ({ useProvidersStore: () => providersStoreStub }))

// Picking a provider kicks off the price look-up; a settled "nothing known
// about this pair" answer keeps it off the network and leaves the form quiet.
vi.mock('../../api/models', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api/models')>()
  return {
    ...actual,
    suggestCandidatePrice: vi.fn(async () => ({
      input_price: 0,
      output_price: 0,
      cache_write_price: null,
      cache_read_price: null,
      audio_unit_price: null,
      source: '' as const,
      catalog_updated_at: '',
    })),
  }
})

// Must be imported after the vi.mock factories are registered.
import CandidateEditModal from './CandidateEditModal.vue'
import en from '../../locales/en'

// One provider per rule the editor derives from: Ark (per-million tokens),
// the three seconds-settled video vendors, and an unrelated upstream
// (plain token).
function providerFixture(id: number, name: string, baseUrl: string) {
  return { id, name, base_url: baseUrl, management_status: 1, running_status: 'available', keys: [] }
}

const ARK = providerFixture(1, 'ark', 'https://ark.cn-beijing.volces.com/api/v3')
const DASHSCOPE = providerFixture(2, 'dashscope', 'https://dashscope.aliyuncs.com/compatible-mode/v1')
const KLING = providerFixture(3, 'kling', 'https://api.klingai.com')
const MINIMAX = providerFixture(4, 'minimax', 'https://api.minimax.cn')
const OTHER = providerFixture(5, 'other', 'https://api.example.com/v1')

function candidateFixture(overrides: Partial<ModelCandidate> = {}): ModelCandidate {
  return {
    id: 42,
    provider_id: ARK.id,
    provider_name: 'ark',
    provider_model_name: 'up-alpha',
    input_price: 0,
    output_price: 0,
    cache_write_price: null,
    cache_read_price: null,
    max_output: 0,
    billing_mode: 'video',
    image_pricing_tiers: null,
    video_pricing_tiers: null,
    audio_unit_price: null,
    supports_streaming: null,
    supports_function_calling: null,
    management_status: CANDIDATE_STATUS_DISABLED,
    sort_order: 1,
    verification_status: 0,
    routable: false,
    blocked_by: '',
    last_test_result: null,
    last_test_duration_ms: null,
    last_tested_at: null,
    binding_count: 0,
    ...overrides,
  }
}

function videoTiers(rows: Array<{ resolution: string; purchase_price: number; sell_price: number }>): VideoPricingTiers {
  return { tiers: rows }
}

const Host = defineComponent({
  components: { CandidateEditModal },
  template:
    '<NConfigProvider><NMessageProvider><NDialogProvider><CandidateEditModal :show="show" :model-id="1" model-name="video-model" :output-modalities="modalities" :editing-candidate="candidate" /></NDialogProvider></NMessageProvider></NConfigProvider>',
  props: {
    candidate: { type: Object as () => ModelCandidate | null, default: null },
    show: { type: Boolean, default: false },
    modalities: { type: Array as () => string[] | undefined, default: undefined },
  },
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

async function mountModal(props: { candidate?: ModelCandidate | null; modalities?: string[] } = {}) {
  const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en } })
  wrapper = mount(Host, {
    attachTo: document.body,
    props: { candidate: props.candidate ?? null, modalities: props.modalities },
    global: { plugins: [i18n, naive] },
  })
  // The seed watch keys on show; reproduce the real open transition
  // (show false → true) rather than mounting mid-open.
  await wrapper.setProps({ show: true })
  await vi.waitFor(() => expect(wrapper!.findComponent(CandidateEditModal).exists()).toBe(true))
}

// The billing-mode select: the NSelect whose value is one of the five modes
// (the other selects hold a provider id, a model name, or a tier name).
function billingSelect() {
  const modes = ['token', 'image', 'video', 'video_token', 'audio']
  const select = wrapper!
    .findAllComponents(NSelect)
    .find((s) => modes.includes(String(s.props('value'))))
  expect(select, 'billing mode select rendered').toBeDefined()
  return select!
}

async function expectBillingMode(mode: string) {
  await vi.waitFor(() => expect(String(billingSelect().props('value'))).toBe(mode))
}

// The provider picker's wrapper: findAllComponents always returns VueWrapper
// instances at runtime, but the generic component's inferred type degrades
// to DOMWrapper<Node>; the cast supplies the one prop this helper reads.
type ProviderFieldWrapper = VueWrapper<unknown, ComponentPublicInstance<{ value?: number | string | null }>>
function providerField(): ProviderFieldWrapper {
  const fields = wrapper!.findAllComponents(FilterSelectField) as unknown as ProviderFieldWrapper[]
  expect(fields.length, 'provider select rendered').toBeGreaterThan(0)
  return fields[0]!
}

async function pickProvider(id: number) {
  const field = providerField()
  field.vm.$emit('update:value', id)
  await vi.waitFor(() => expect(field.props('value')).toBe(id))
}

function modeOption(options: unknown, value: string) {
  const list = options as Array<{ label: string; value: string; disabled?: boolean }>
  const found = list.find((o) => o.value === value)
  expect(found, `mode option ${value} present`).toBeDefined()
  return found!
}

// The tier rows' number inputs sit after the token grid's five (input,
// output, cache write, cache read, max output); absent when no row is
// editable.
function tierPriceControls() {
  return wrapper!.findAllComponents(NInputNumber).slice(5)
}

// The modal's rendered content lives in a teleport at document.body, so
// visible text is read off the body rather than off the component's root.
function bodyText(): string {
  return document.body.textContent ?? ''
}

function submit() {
  const buttons = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button'))
  const save = buttons.filter((b) => (b.textContent ?? '').trim() === en.models.save)
  expect(save.length, 'save button rendered').toBeGreaterThan(0)
  save[0]!.dispatchEvent(new Event('click'))
}

beforeEach(() => {
  stubDesktopMatchMedia()
  providersStoreStub.list = [ARK, DASHSCOPE, KLING, MINIMAX, OTHER]
  updateCandidateMock.mockReset()
  updateCandidateMock.mockResolvedValue({
    candidate: { management_status: CANDIDATE_STATUS_DISABLED },
    report: null,
    report_applied: true,
  })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.clearAllMocks()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

describe('CandidateEditModal per-million-token video billing', () => {
  it('offers five billing modes and greys the per-million-token one out off Ark', async () => {
    await mountModal({ modalities: ['video'] })
    const options = billingSelect().props('options')
    expect((options as unknown[]).length).toBe(5)
    expect((options as Array<{ value: string }>).map((o) => o.value)).toEqual([
      'token',
      'image',
      'video',
      'video_token',
      'audio',
    ])
    // No provider picked yet: nothing is known about the upstream, so the
    // entry starts greyed with the reason spelled out.
    const option = modeOption(options, 'video_token')
    expect(option.disabled).toBe(true)
    expect(option.label).toBe(en.models.billingModeVideoTokenDisabled)
  })

  it('offers the per-million-token mode once an Ark provider is picked', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    const option = modeOption(billingSelect().props('options'), 'video_token')
    expect(option.disabled).toBe(false)
    expect(option.label).toBe(en.models.billingModeVideoToken)
  })

  it.each([
    ['ark preselects per-million tokens', ARK.id, 'video_token'],
    ['dashscope preselects per second', DASHSCOPE.id, 'video'],
    ['kling preselects per second', KLING.id, 'video'],
    ['minimax preselects per second', MINIMAX.id, 'video'],
    ['an unrelated upstream preselects plain token', OTHER.id, 'token'],
  ])('%s', async (_name, providerId, want) => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(providerId as number)
    await expectBillingMode(want as string)
  })

  it('leaves a model without video output on plain token billing', async () => {
    await mountModal({ modalities: ['text'] })
    await pickProvider(ARK.id)
    await expectBillingMode('token')
    const option = modeOption(billingSelect().props('options'), 'video_token')
    // The Ark rule is about the upstream, not the model: still offerable.
    expect(option.disabled).toBe(false)
  })

  it('drops a manually picked per-million-token mode when the provider switches to one that cannot settle it', async () => {
    await mountModal({ modalities: ['text'] })
    await pickProvider(ARK.id)
    billingSelect().vm.$emit('update:value', 'video_token')
    await expectBillingMode('video_token')
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('token')
  })

  it('opens an existing mapping on its stored mode', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video_token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 40, sell_price: 70 },
      ]) }),
    })
    await expectBillingMode('video_token')
  })

  it('picks the tier from the closed vocabulary plus the generic tier, and the choice reaches the payload', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const tierSelect = wrapper!
      .findAllComponents(NSelect)
      .find((s) => (s.props('options') as Array<{ value: string }> | undefined)?.some((o) => o.value === '480P'))
    expect(tierSelect, 'tier name select rendered').toBeDefined()
    expect((tierSelect!.props('options') as Array<{ value: string }>).map((o) => o.value)).toEqual([
      '480P',
      '720P',
      '1080P',
      '4K',
      '',
    ])
    tierSelect!.vm.$emit('update:value', '4K')
    await vi.waitFor(() => expect(String(tierSelect!.props('value'))).toBe('4K'))
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '4K', purchase_price: 0.4, sell_price: 0.6 }],
    })
  })

  it('labels the tier prices per million tokens under the per-million-token mode', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video_token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 40, sell_price: 70 },
      ]) }),
    })
    await expectBillingMode('video_token')
    const body = bodyText()
    expect(body).toContain(en.models.videoTokenTiers)
    const prices = tierPriceControls()
    expect(prices).toHaveLength(2)
    expect(prices[0]!.props('placeholder')).toBe(en.models.videoTokenTierPurchase)
    expect(prices[1]!.props('placeholder')).toBe(en.models.videoTokenTierSell)
  })

  it('labels the tier prices per second under the per-second mode', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const prices = tierPriceControls()
    expect(prices).toHaveLength(2)
    expect(prices[0]!.props('placeholder')).toBe(en.models.videoTierPurchase)
    expect(prices[1]!.props('placeholder')).toBe(en.models.videoTierSell)
  })

  it('clears the tier prices when the mode crosses the video unit boundary', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    billingSelect().vm.$emit('update:value', 'video_token')
    await expectBillingMode('video_token')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
    // The rows survive the sweep — only the numbers' unit was the problem.
    const tierSelect = wrapper!
      .findAllComponents(NSelect)
      .find((s) => String(s.props('value')) === '720P')
    expect(tierSelect, 'tier row kept').toBeDefined()

    // And back: the same digits would be misread per second, so the slots
    // stay empty in that direction too.
    billingSelect().vm.$emit('update:value', 'video')
    await expectBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })

    // Saving the cleared table stores explicit zeros — the only number the
    // wire carries; the admin is expected to re-enter the new unit's rates.
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720P', purchase_price: 0, sell_price: 0 }],
    })
  })

  it('renders a stored non-standard tier marked and removable only, and blocks the save', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '768P', purchase_price: 1, sell_price: 2 },
      ]) }),
    })
    const body = bodyText()
    expect(body).toContain(en.models.videoTierNonStandardTag)
    expect(body).toContain('768P')
    // Only the model-name and billing-mode selects remain: no tier dropdown,
    // no price inputs — the row offers nothing but its remove button.
    expect(wrapper!.findAllComponents(NSelect)).toHaveLength(2)
    expect(tierPriceControls()).toHaveLength(0)
    submit()
    await vi.waitFor(() => {
      const body2 = bodyText()
      expect(body2).toContain(en.models.videoTierNonStandard)
    })
    expect(updateCandidateMock).not.toHaveBeenCalled()
  })

  it('still prices and saves a stored tier spelled in a vendor dialect', async () => {
    // The vocabulary folds case, so a stored '720p' is a standard tier: it
    // keeps its stored spelling end to end.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720p', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const tierSelect = wrapper!
      .findAllComponents(NSelect)
      .find((s) => String(s.props('value')) === '720p')
    expect(tierSelect, 'dialect-spelled row stays a tier dropdown').toBeDefined()
    expect(tierPriceControls()).toHaveLength(2)
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720p', purchase_price: 0.4, sell_price: 0.6 }],
    })
  })
})
