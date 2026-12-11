// @vitest-environment happy-dom
//
// CandidateEditModal — the per-million-tokens video billing mode's editor
// surface:
//
//   - the billing-mode dropdown carries five entries, and the per-million-
//     tokens one is greyed out wherever the upstream is not Ark, its refusal
//     reason riding along as a separate line (the same host rule the save
//     path enforces);
//   - a video model's NEW mapping starts on the mode its provider can
//     settle: per-million tokens on Ark, per second on the seconds-settled
//     video vendors, plain token anywhere else; a mode picked by hand is the
//     admin's choice for that provider and survives the provider list
//     arriving late; edit mode opens on the stored mode, never re-derived;
//   - crossing the video unit boundary clears the tier prices no matter what
//     caused the change (dropdown pick or provider switch); switches that
//     stay within one unit keep the table; an empty price box blocks the
//     save until a number — 0 for genuinely free — is entered;
//   - the tier name is picked from the closed vocabulary plus the generic
//     tier (an editable, savable row like any other), the add-row button
//     starts on the generic tier, a stored name outside the vocabulary
//     renders marked and removable only, and the price unit shows in
//     persistent column headers above the rows.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { ComponentPublicInstance } from 'vue'
import { createI18n } from 'vue-i18n'
import naive, { NInputNumber, NSelect } from 'naive-ui'
import { defineComponent, nextTick, reactive } from 'vue'

import type { ModelCandidate, VideoPricingTiers } from '../../api/models'
import { CANDIDATE_STATUS_DISABLED } from '../../api/candidateStatus'
import FilterSelectField from '../common/FilterSelectField.vue'
import HelpLabel from '../HelpLabel.vue'

// Captured at the store boundary: the payload a save hands over, plus the
// provider rows the preselection and the Ark rule judge. The store stub is
// wrapped reactively so a provider list landing AFTER the dialog opened (the
// late-fetch case) is seen by the component. vi.hoisted because the vi.mock
// factory lifts above every const here.
const { updateCandidateMock, testAndCreateCandidateMock, providersStoreStub } = vi.hoisted(() => ({
  updateCandidateMock: vi.fn(),
  testAndCreateCandidateMock: vi.fn(),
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
    testAndCreateCandidate: testAndCreateCandidateMock,
  }),
}))
vi.mock('../../store/providers', () => ({ useProvidersStore: () => reactive(providersStoreStub) }))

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

// Writes go through this proxy, not the raw target: only proxy writes
// trigger the component's effects, so a list landing "late" is assigned
// here and is seen (and reacted to) by the mounted modal.
const providersStore = reactive(providersStoreStub)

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
const ALL_PROVIDERS = [ARK, DASHSCOPE, KLING, MINIMAX, OTHER]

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

function videoTiers(rows: Row[]): VideoPricingTiers {
  return { tiers: rows }
}

type Row = {
  resolution: string
  purchase_price: number
  sell_price: number
  input_video_purchase_price?: number
  input_video_sell_price?: number
}
const PER_SECOND: Row[] = [{ resolution: '720P', purchase_price: 0.4, sell_price: 0.6 }]
const PER_TOKEN: Row[] = [{ resolution: '720P', purchase_price: 40, sell_price: 70 }]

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
  await settle()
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

async function pickBillingMode(mode: string) {
  billingSelect().vm.$emit('update:value', mode)
  await expectBillingMode(mode)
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
  const list = options as Array<{ label: string; value: string; disabled?: boolean; reason?: string | null }>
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

function tierSelects() {
  return wrapper!.findAllComponents(NSelect).filter((s) => {
    const options = s.props('options') as Array<{ value: string }> | undefined
    return !!options?.some((o) => o.value === '480P')
  })
}

function clickButton(label: string) {
  const buttons = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button'))
  const found = buttons.filter((b) => (b.textContent ?? '').trim() === label)
  expect(found.length, `button ${label} rendered`).toBeGreaterThan(0)
  found[0]!.dispatchEvent(new Event('click'))
}

// The modal's rendered content lives in a teleport at document.body, so
// visible text is read off the body rather than off the component's root.
function bodyText(): string {
  return document.body.textContent ?? ''
}

function submit() {
  clickButton(en.models.save)
}

// A save attempt runs through validation and the price-fill wait before it
// can reach the store or a local block; let those microtasks drain so the
// next assertion observes the attempt's settled outcome.
async function settle() {
  for (let i = 0; i < 5; i++) await new Promise((resolve) => setTimeout(resolve, 0))
}

// Add one tier row and wait for its two price boxes to render.
async function addRow() {
  const before = tierPriceControls().length
  clickButton(en.models.videoTierAdd)
  // Four boxes per row now: the base pair and the input-video column.
  await vi.waitFor(() => expect(tierPriceControls().length).toBe(before + 4))
}

// Type into one row's input-video column boxes; an omitted box is left
// as it is. The column boxes follow the row's two base boxes.
async function typeColumnPrice(row: number, purchase?: number | null, sell?: number | null) {
  if (purchase !== undefined) {
    tierPriceControls()[4 * row + 2]!.vm.$emit('update:value', purchase)
    await settle()
  }
  if (sell !== undefined) {
    tierPriceControls()[4 * row + 3]!.vm.$emit('update:value', sell)
    await settle()
  }
}

// Type into one row's price boxes; an omitted box is left as it is.
async function typeTierPrice(row: number, purchase?: number | null, sell?: number | null) {
  if (purchase !== undefined) {
    tierPriceControls()[4 * row]!.vm.$emit('update:value', purchase)
    await settle()
  }
  if (sell !== undefined) {
    tierPriceControls()[4 * row + 1]!.vm.$emit('update:value', sell)
    await settle()
  }
}

// Every tier price box on screen reads empty.
function expectAllBlank() {
  const controls = tierPriceControls()
  expect(controls.length).toBeGreaterThan(0)
  for (const control of controls) expect(control.props('value')).toBeNull()
}

// The alert line(s) currently rendered in the modal.
function alertText(): string {
  return Array.from(document.body.querySelectorAll('.n-alert'))
    .map((n) => (n.textContent ?? '').trim())
    .join(' | ')
}

// The tier column header row's cells in grid order; the last cell is the
// remove button's empty spacer.
function headerRow(): string[] {
  const row = document.body.querySelector('.tier-cols')
  expect(row, 'column header row rendered').not.toBeNull()
  return Array.from(row!.querySelectorAll(':scope > span')).map((s) => (s.textContent ?? '').trim())
}

// Image tier rows on screen (the non-video rows of the tier grids).
function imageRowCount(): number {
  return document.body.querySelectorAll('.tier-row:not(.tier-row--video)').length
}

// Close the dialog and reopen it on another subject — a second opening of
// the same long-lived modal instance.
async function closeAndReopen(props: { candidate?: ModelCandidate | null; modalities?: string[] }) {
  await wrapper!.setProps({ show: false })
  await wrapper!.setProps({ candidate: props.candidate ?? null, modalities: props.modalities })
  await wrapper!.setProps({ show: true })
  await settle()
}

beforeEach(() => {
  stubDesktopMatchMedia()
  providersStore.list = [...ALL_PROVIDERS]
  updateCandidateMock.mockReset()
  updateCandidateMock.mockResolvedValue({
    candidate: { management_status: CANDIDATE_STATUS_DISABLED },
    report: null,
    report_applied: true,
  })
  testAndCreateCandidateMock.mockReset()
  testAndCreateCandidateMock.mockResolvedValue({
    report: null,
    created: true,
    candidate: { management_status: CANDIDATE_STATUS_DISABLED },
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
    // entry starts greyed with its reason riding along separately — the
    // label itself stays the plain mode name, which is what the closed
    // select shows as the current value.
    const option = modeOption(options, 'video_token')
    expect(option.disabled).toBe(true)
    expect(option.label).toBe(en.models.billingModeVideoToken)
    expect(option.reason).toBe(en.models.billingModeVideoTokenDisabled)
  })

  it('offers the per-million-token mode once an Ark provider is picked', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    const option = modeOption(billingSelect().props('options'), 'video_token')
    expect(option.disabled).toBe(false)
    expect(option.label).toBe(en.models.billingModeVideoToken)
    expect(option.reason).toBeNull()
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
    await pickBillingMode('video_token')
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('token')
  })

  it('carries the optional input-video column through load and save', async () => {
    // The stored table declares the column on its only tier: the two
    // extra boxes load it, and a save hands the column back — the
    // vendor's own two-column table, on the row the gateway prices a
    // video-carrying request with.
    await mountModal({
      candidate: candidateFixture({
        billing_mode: 'video_token',
        video_pricing_tiers: videoTiers([
          { resolution: '720P', purchase_price: 40, sell_price: 70,
            input_video_purchase_price: 28, input_video_sell_price: 28 },
        ]),
      }),
    })
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices.length).toBe(4)
      expect(prices[2]!.props('value')).toBe(28)
      expect(prices[3]!.props('value')).toBe(28)
    })
    submit()
    await settle()
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720P', purchase_price: 40, sell_price: 70,
        input_video_purchase_price: 28, input_video_sell_price: 28 }],
    })
  })

  it('submits no column keys when both column boxes are blanked', async () => {
    // Blank boxes submit no column at all — the editor's way of clearing
    // it, so the row prices video-carrying requests on the base rung.
    await mountModal({
      candidate: candidateFixture({
        billing_mode: 'video_token',
        video_pricing_tiers: videoTiers([
          { resolution: '720P', purchase_price: 40, sell_price: 70,
            input_video_purchase_price: 28, input_video_sell_price: 28 },
        ]),
      }),
    })
    await typeColumnPrice(0, null, null)
    submit()
    await settle()
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720P', purchase_price: 40, sell_price: 70 }],
    })
  })

  it('blocks an input-video column above its base price before the round trip', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await pickBillingMode('video_token')
    await addRow()
    await typeTierPrice(0, 40, 70)
    // A zero column is unset-by-zero, not free: blocked locally before
    // the round trip, like a missing base price.
    await typeColumnPrice(0, 0)
    expect(bodyText()).toContain(en.models.videoTierInputVideoNotPositive)
    // The column's cost side now sits above its base (70 > 40); the
    // sell side follows to prove both columns carry the rule.
    await typeColumnPrice(0, 70, 71)
    expect(bodyText()).toContain(en.models.videoTierInputVideoAboveBase)
    submit()
    await settle()
    expect(updateCandidateMock).not.toHaveBeenCalled()
  })

  it('keeps the tier table on a switch that stays within one unit', async () => {
    // token and the per-second mode price different things, but the tier
    // table is not the token grid's slots: a detour through token mode
    // neither clears nor misstates it, so coming back shows the same
    // numbers the admin entered.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    await pickBillingMode('token')
    await pickBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBe(0.4)
      expect(prices[1]!.props('value')).toBe(0.6)
    })

    // The same holds for the per-million side of the boundary.
    await pickBillingMode('video_token')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
    await tierPriceControls()[0]!.vm.$emit('update:value', 40)
    await tierPriceControls()[1]!.vm.$emit('update:value', 70)
    await pickBillingMode('token')
    await pickBillingMode('video_token')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBe(40)
      expect(prices[1]!.props('value')).toBe(70)
    })
  })

  it('clears prices on a provider switch that crosses the unit boundary, keeps them within one unit', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    clickButton(en.models.videoTierAdd)
    await vi.waitFor(() => expect(tierPriceControls()).toHaveLength(4))
    await tierPriceControls()[0]!.vm.$emit('update:value', 0.6)
    await tierPriceControls()[1]!.vm.$emit('update:value', 0.7)
    // Ark (per-million) to DashScope (per-second): the digits change
    // meaning, so the sweep takes them along.
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
    // DashScope to Kling stays per-second: what the admin just typed is
    // still per-second money, so it stays.
    await tierPriceControls()[0]!.vm.$emit('update:value', 0.5)
    await tierPriceControls()[1]!.vm.$emit('update:value', 0.55)
    await pickProvider(KLING.id)
    await expectBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBe(0.5)
      expect(prices[1]!.props('value')).toBe(0.55)
    })
  })

  it('sweeps edit-path prices that crossed units through a non-video detour', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video_token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.3, sell_price: 70 },
      ]) }),
    })
    await expectBillingMode('video_token')
    // Through token mode: the table hides there and nothing reinterprets
    // the numbers, so they ride along untouched.
    await pickBillingMode('token')
    // Back to a video mode — the per-second one. The digits were stamped
    // per-million tokens, so reading them per second is exactly the
    // mispricing the sweep exists for.
    await pickBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
    expect(bodyText()).toContain(en.models.videoTierPriceMissing)
    submit()
    await settle()
    expect(updateCandidateMock, 'swept boxes are not a free table').not.toHaveBeenCalled()
    await tierPriceControls()[0]!.vm.$emit('update:value', 0.3)
    await tierPriceControls()[1]!.vm.$emit('update:value', 0.6)
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720P', purchase_price: 0.3, sell_price: 0.6 }],
    })
  })

  it('reads a table on a non-video stored row as per-second numbers', async () => {
    // A table riding on a row billed in a non-video mode cannot come from
    // the API — any update that submits a billing field re-resolves the
    // declaration, and a non-video mode declares no table, so the stored
    // one is cleared. Such a row only predates per-million-token billing:
    // its digits are per-second ones, and read per second they are what
    // they always were.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.3, sell_price: 0.6 },
      ]) }),
    })
    await expectBillingMode('token')
    await pickBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBe(0.3)
      expect(prices[1]!.props('value')).toBe(0.6)
    })
  })

  it('sweeps a non-video stored row\'s table when it lands under per-million-token billing', async () => {
    // The same leftover read as per-million tokens would bill 0.6 yuan per
    // second as 0.6 yuan per million tokens — three orders of magnitude off
    // — so the sweep takes the digits and the save waits for real ones.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.3, sell_price: 0.6 },
      ]) }),
    })
    await expectBillingMode('token')
    await pickBillingMode('video_token')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
    expect(bodyText()).toContain(en.models.videoTierPriceMissing)
    submit()
    await settle()
    expect(updateCandidateMock, 'swept boxes are not a free table').not.toHaveBeenCalled()
    await tierPriceControls()[0]!.vm.$emit('update:value', 40)
    await tierPriceControls()[1]!.vm.$emit('update:value', 70)
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720P', purchase_price: 40, sell_price: 70 }],
    })
  })

  it('sweeps create-path prices across a detour into the other unit', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    clickButton(en.models.videoTierAdd)
    await vi.waitFor(() => expect(tierPriceControls()).toHaveLength(4))
    const selects = tierSelects()
    selects[0]!.vm.$emit('update:value', '720P')
    await tierPriceControls()[0]!.vm.$emit('update:value', 40)
    await tierPriceControls()[1]!.vm.$emit('update:value', 70)
    // Through an upstream that bills neither video unit: the table hides
    // and the numbers keep their stamp.
    await pickProvider(OTHER.id)
    await expectBillingMode('token')
    // The detour lands on per-second: per-million-stamped digits get swept.
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
  })

  it('keeps create-path prices on a detour that returns to the same unit', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    clickButton(en.models.videoTierAdd)
    await vi.waitFor(() => expect(tierPriceControls()).toHaveLength(4))
    await tierPriceControls()[0]!.vm.$emit('update:value', 40)
    await tierPriceControls()[1]!.vm.$emit('update:value', 70)
    await pickProvider(OTHER.id)
    await expectBillingMode('token')
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBe(40)
      expect(prices[1]!.props('value')).toBe(70)
    })
  })

  it('never re-derives on the edit path, even with the modalities known and the list arriving late', async () => {
    providersStore.list = []
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
      modalities: ['video'],
    })
    // Stored per-second on an ark provider: the derivation would say
    // per-million tokens, and the editor must not second-guess the stored
    // row — not when it opens, and not when the provider list lands.
    await expectBillingMode('video')
    providersStore.list = [...ALL_PROVIDERS]
    await nextTick()
    await nextTick()
    expect(String(billingSelect().props('value'))).toBe('video')
  })

  it('refuses a programmatic per-million-token write off Ark', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('video')
    billingSelect().vm.$emit('update:value', 'video_token')
    await settle()
    expect(String(billingSelect().props('value'))).toBe('video')
  })

  it('still derives when the provider list arrives late and nothing was picked by hand', async () => {
    providersStore.list = []
    await mountModal({ modalities: ['video'] })
    // Picked before the list loads, hands off the dropdown: the first
    // derivation has nothing to go on.
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('token')
    // The list lands — with no hand pick to protect, the derivation now
    // knows the upstream and applies.
    providersStore.list = [...ALL_PROVIDERS]
    await vi.waitFor(() => expect(String(billingSelect().props('value'))).toBe('video'))
  })

  it('requires each of the two price boxes on its own', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    await pickBillingMode('video_token')
    await vi.waitFor(() => expect(tierPriceControls()[0]!.props('value')).toBeNull())
    // Only the cost box filled: still no save.
    await tierPriceControls()[0]!.vm.$emit('update:value', 0.5)
    expect(bodyText()).toContain(en.models.videoTierPriceMissing)
    submit()
    await settle()
    expect(updateCandidateMock).not.toHaveBeenCalled()
    // Only the price box filled: still no save.
    await tierPriceControls()[0]!.vm.$emit('update:value', null)
    await tierPriceControls()[1]!.vm.$emit('update:value', 0.7)
    expect(bodyText()).toContain(en.models.videoTierPriceMissing)
    submit()
    await settle()
    expect(updateCandidateMock).not.toHaveBeenCalled()
  })

  it('attaches the resolution-picking help tip to the tier section title', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const tips = wrapper!.findAllComponents(HelpLabel).map((label) => String(label.props('tip')))
    expect(tips).toContain(en.models.videoTiersTip)
  })

  it('does not re-derive over a hand-picked mode when the provider list arrives late', async () => {
    providersStore.list = []
    await mountModal({ modalities: ['video'] })
    // Picked before the list loads: the derivation has nothing to go on and
    // leaves the token default; the admin then picks per second by hand.
    await pickProvider(DASHSCOPE.id)
    await expectBillingMode('token')
    await pickBillingMode('image')
    // The list lands. The pick was made for THIS provider, so the late
    // arrival must not override it with the derived suggestion.
    providersStore.list = [...ALL_PROVIDERS]
    await nextTick()
    await nextTick()
    expect(String(billingSelect().props('value'))).toBe('image')
    // Switching to a DIFFERENT provider re-derives from its known base URL.
    await pickProvider(KLING.id)
    await expectBillingMode('video')
  })

  it('opens a fresh create form empty after an edit of another mapping', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video_token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 40, sell_price: 70 },
      ]) }),
      modalities: ['video'],
    })
    expect(tierPriceControls()).toHaveLength(4)
    await wrapper!.setProps({ show: false })
    await wrapper!.setProps({ show: true, candidate: null })
    // The blank form carries no leftover rows and starts at the token
    // default: the provider pick re-derives from there.
    await vi.waitFor(() => expect(tierPriceControls()).toHaveLength(0))
    expect(wrapper!.findAllComponents(NInputNumber)).toHaveLength(5)
    expect(String(billingSelect().props('value'))).toBe('token')
    // The rows are gone, not merely hidden: the video table renders empty,
    // and the image table — back under its own mode — shows its "needs a
    // tier or a default price" state, which only an EMPTY declaration
    // produces, with the default-price box reading null.
    await pickProvider(ARK.id)
    await pickBillingMode('video')
    expect(tierPriceControls()).toHaveLength(0)
    expect(tierSelects()).toHaveLength(0)
    await pickBillingMode('image')
    expect(bodyText()).toContain(en.models.imageTiersEmpty)
    const imageControls = wrapper!.findAllComponents(NInputNumber)
    expect(imageControls).toHaveLength(6)
    expect(imageControls[5]!.props('value')).toBeNull()
  })

  it('opens an existing mapping on its stored mode', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video_token', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 40, sell_price: 70 },
      ]) }),
    })
    await expectBillingMode('video_token')
  })

  it('opens on the stored mode even where a fresh derivation would suggest another', async () => {
    // Stored per-second on an ark provider: the derivation would say
    // per-million tokens; the editor must not second-guess the stored row.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    await expectBillingMode('video')
  })

  it('picks the tier from the closed vocabulary plus the generic tier, and the choice reaches the payload', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const selects = tierSelects()
    expect(selects, 'tier name select rendered').toHaveLength(1)
    expect((selects[0]!.props('options') as Array<{ value: string }>).map((o) => o.value)).toEqual([
      '480P',
      '720P',
      '1080P',
      '4K',
      '',
    ])
    selects[0]!.vm.$emit('update:value', '4K')
    await vi.waitFor(() => expect(String(selects[0]!.props('value'))).toBe('4K'))
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '4K', purchase_price: 0.4, sell_price: 0.6 }],
    })
  })

  it('keeps a stored generic tier editable and submits it unchanged', async () => {
    // The generic tier is a legal row of its own, not a non-standard name:
    // it opens editable and saves as the same table.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '', purchase_price: 0.5, sell_price: 0.55 },
      ]) }),
    })
    const selects = tierSelects()
    expect(selects, 'generic row stays a tier dropdown').toHaveLength(1)
    expect(String(selects[0]!.props('value'))).toBe('')
    expect(tierPriceControls()).toHaveLength(4)
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '', purchase_price: 0.5, sell_price: 0.55 }],
    })
  })

  it('keeps a row editable after the generic tier is picked from the dropdown', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const selects = tierSelects()
    selects[0]!.vm.$emit('update:value', '')
    await vi.waitFor(() => expect(String(selects[0]!.props('value'))).toBe(''))
    expect(tierPriceControls(), 'the row stays editable').toHaveLength(4)
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '', purchase_price: 0.4, sell_price: 0.6 }],
    })
  })

  it('starts a newly added row on the generic tier', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await expectBillingMode('video_token')
    clickButton(en.models.videoTierAdd)
    await vi.waitFor(() => {
      const selects = tierSelects()
      expect(selects, 'new row rendered').toHaveLength(1)
      expect(String(selects[0]!.props('value'))).toBe('')
    })
    expect(tierPriceControls()).toHaveLength(4)
  })

  it('under per-million-token billing the cost header sits over the cost box and the price header over the price box', async () => {
    await mountModal({ candidate: candidateFixture({ billing_mode: 'video_token', video_pricing_tiers: videoTiers(PER_TOKEN) }) })
    expect(headerRow()).toEqual([en.models.videoTierColTier, en.models.videoTokenTierPurchase, en.models.videoTokenTierSell, en.models.videoTokenTierInputVideoPurchase, en.models.videoTokenTierInputVideoSell, ''])
    expect(tierPriceControls()[0]!.find('input').attributes('aria-label')).toBe(en.models.videoTokenTierPurchase)
    expect(tierPriceControls()[1]!.find('input').attributes('aria-label')).toBe(en.models.videoTokenTierSell)
    expect(tierPriceControls()[2]!.find('input').attributes('aria-label')).toBe(en.models.videoTokenTierInputVideoPurchase)
    expect(tierPriceControls()[3]!.find('input').attributes('aria-label')).toBe(en.models.videoTokenTierInputVideoSell)
  })

  it('under per-second billing the cost header sits over the cost box and the price header over the price box', async () => {
    await mountModal({ candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers(PER_SECOND) }) })
    expect(headerRow()).toEqual([en.models.videoTierColTier, en.models.videoTierPurchase, en.models.videoTierSell, en.models.videoTierInputVideoPurchase, en.models.videoTierInputVideoSell, ''])
    expect(tierPriceControls()[0]!.find('input').attributes('aria-label')).toBe(en.models.videoTierPurchase)
    expect(tierPriceControls()[1]!.find('input').attributes('aria-label')).toBe(en.models.videoTierSell)
    expect(tierPriceControls()[2]!.find('input').attributes('aria-label')).toBe(en.models.videoTierInputVideoPurchase)
    expect(tierPriceControls()[3]!.find('input').attributes('aria-label')).toBe(en.models.videoTierInputVideoSell)
  })

  it('clears the tier prices when the mode crosses the video unit boundary', async () => {
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    await pickBillingMode('video_token')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })
    // The rows survive the sweep — only the numbers' unit was the problem.
    const selects = tierSelects()
    expect(selects, 'tier row kept').toHaveLength(1)
    expect(String(selects[0]!.props('value'))).toBe('720P')

    // And back: the same digits would be misread per second, so the slots
    // stay empty in that direction too.
    await pickBillingMode('video')
    await vi.waitFor(() => {
      const prices = tierPriceControls()
      expect(prices[0]!.props('value')).toBeNull()
      expect(prices[1]!.props('value')).toBeNull()
    })

    // An empty box is not a zero: the save blocks until both boxes carry a
    // number, and the block says so.
    expect(bodyText()).toContain(en.models.videoTierPriceMissing)
    submit()
    await settle()
    expect(updateCandidateMock, 'an empty table cannot save').not.toHaveBeenCalled()
    // Explicit zeros are a real answer ("free") and save as such.
    await tierPriceControls()[0]!.vm.$emit('update:value', 0)
    await tierPriceControls()[1]!.vm.$emit('update:value', 0)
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

  it('renders a whitespace-only tier name the same way: marked and removable only', async () => {
    // Whitespace is a typo of the generic tier, not the tier itself — the
    // save path refuses it, so the editor shows it for deletion only.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: ' ', purchase_price: 1, sell_price: 2 },
      ]) }),
    })
    expect(bodyText()).toContain(en.models.videoTierNonStandardTag)
    expect(wrapper!.findAllComponents(NSelect)).toHaveLength(2)
    expect(tierPriceControls()).toHaveLength(0)
    submit()
    await settle()
    expect(updateCandidateMock).not.toHaveBeenCalled()
  })

  it('a half-filled table is swept whole when the unit changes (blank second row)', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(DASHSCOPE.id)
    await addRow()
    await addRow()
    await typeTierPrice(0, 0.4, 0.6)
    expect(tierPriceControls().map((c) => c.props('value'))).toEqual([0.4, 0.6, null, null, null, null, null, null])
    await pickProvider(ARK.id)
    expect(String(billingSelect().props('value'))).toBe('video_token')
    expectAllBlank()
  })

  it('a row with only its cost box filled is swept when the unit changes', async () => {
    await mountModal({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await addRow()
    await typeTierPrice(0, 40)
    expect(tierPriceControls().map((c) => c.props('value'))).toEqual([40, null, null, null])
    await pickProvider(DASHSCOPE.id)
    expect(String(billingSelect().props('value'))).toBe('video')
    expectAllBlank()
  })

  it('every row of a multi-row table is swept when the unit changes', async () => {
    await mountModal({
      candidate: candidateFixture({
        billing_mode: 'video',
        video_pricing_tiers: videoTiers([
          { resolution: '720P', purchase_price: 0.4, sell_price: 0.6 },
          { resolution: '', purchase_price: 0.3, sell_price: 0.5 },
        ]),
      }),
    })
    expect(tierPriceControls().map((c) => c.props('value'))).toEqual([0.4, 0.6, null, null, 0.3, 0.5, null, null])
    await pickBillingMode('video_token')
    expectAllBlank()
  })

  it('prices typed under a stored video row that carries no table are swept on the unit change', async () => {
    // A video row without a table opens on a video mode with no unit stamp
    // yet: typing is the only thing that can stamp those numbers.
    const c = candidateFixture({ billing_mode: 'video' })
    await mountModal({ candidate: { ...c, video_pricing_tiers: undefined } as unknown as ModelCandidate })
    expect(String(billingSelect().props('value'))).toBe('video')
    await addRow()
    await typeTierPrice(0, 0.4, 0.6)
    await pickBillingMode('video_token')
    expectAllBlank()
  })

  it('a cost box typed alone under such a row is swept the same way', async () => {
    const c = candidateFixture({ billing_mode: 'video' })
    await mountModal({ candidate: { ...c, video_pricing_tiers: undefined } as unknown as ModelCandidate })
    await addRow()
    await typeTierPrice(0, 0.4)
    await pickBillingMode('video_token')
    expectAllBlank()
  })

  it('a refused per-million-token write is no hand pick, so a late list still derives', async () => {
    providersStore.list = []
    await mountModal({ modalities: ['video'] })
    await pickProvider(DASHSCOPE.id)
    expect(String(billingSelect().props('value'))).toBe('token')
    billingSelect().vm.$emit('update:value', 'video_token')
    await settle()
    expect(String(billingSelect().props('value'))).toBe('token')
    providersStore.list = [...ALL_PROVIDERS]
    await settle()
    await settle()
    expect(String(billingSelect().props('value'))).toBe('video')
  })

  it('a fresh create form carries neither the previous image rows nor its default price', async () => {
    await mountModal({
      candidate: candidateFixture({
        billing_mode: 'image',
        image_pricing_tiers: {
          mode: 'per_image',
          tiers: [
            { quality: '', size: '', price: 0.2 },
            { quality: 'hd', size: '1024x1024', price: 0.4 },
          ],
          default_price: 0.3,
        },
        video_pricing_tiers: videoTiers(PER_TOKEN),
      }),
      modalities: ['video'],
    })
    expect(imageRowCount()).toBe(2)
    await closeAndReopen({ modalities: ['video'] })
    await pickProvider(ARK.id)
    await pickBillingMode('image')
    expect(imageRowCount()).toBe(0)
    expect(wrapper!.findAllComponents(NInputNumber)[5]!.props('value')).toBeNull()
  })

  it('the dropdown renders its labels through the two-line helper', async () => {
    await mountModal({ modalities: ['video'] })
    const render = billingSelect().props('renderLabel') as unknown as (o: unknown, selected: boolean) => unknown
    expect(typeof render).toBe('function')
    const options = billingSelect().props('options') as Array<{ label: string; value: string; disabled?: boolean; reason?: string | null }>
    const option = options.find((o) => o.value === 'video_token')!
    expect(option.disabled).toBe(true)
    const inMenu = render(option, false) as { children?: unknown }
    expect(Array.isArray(inMenu.children)).toBe(true)
    expect((inMenu.children as unknown[]).length).toBe(2)
    expect(render(option, true)).toBe(option.label)
  })

  it('a negative tier price blocks the save with its own message', async () => {
    await mountModal({ candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers(PER_SECOND) }) })
    await typeTierPrice(0, undefined, -1)
    expect(alertText()).toContain(en.models.videoTierNegative)
    submit()
    await settle()
    expect(updateCandidateMock).not.toHaveBeenCalled()
  })

  it('a model without video output keeps a hand-picked per-second mode across non-Ark providers', async () => {
    await mountModal({ modalities: ['text'] })
    await pickProvider(ARK.id)
    await pickBillingMode('video')
    await pickProvider(DASHSCOPE.id)
    expect(String(billingSelect().props('value'))).toBe('video')
  })

  it('still prices and saves a stored tier spelled in a vendor dialect', async () => {
    // The vocabulary folds case, so a stored '720p' is a standard tier: it
    // keeps its stored spelling end to end.
    await mountModal({
      candidate: candidateFixture({ billing_mode: 'video', video_pricing_tiers: videoTiers([
        { resolution: '720p', purchase_price: 0.4, sell_price: 0.6 },
      ]) }),
    })
    const selects = tierSelects()
    expect(selects, 'dialect-spelled row stays a tier dropdown').toHaveLength(1)
    expect(String(selects[0]!.props('value'))).toBe('720p')
    expect(tierPriceControls()).toHaveLength(4)
    submit()
    await vi.waitFor(() => expect(updateCandidateMock).toHaveBeenCalledTimes(1))
    const payload = updateCandidateMock.mock.calls[0]![2] as Record<string, unknown>
    expect(payload.video_pricing_tiers).toEqual({
      tiers: [{ resolution: '720p', purchase_price: 0.4, sell_price: 0.6 }],
    })
  })
})
