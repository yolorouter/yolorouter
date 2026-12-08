// @vitest-environment happy-dom
//
// CandidateTable — the video billing mismatch display: on a model that serves
// video alone, a mapping whose billing cannot price a delivered video arrives
// with routable=false / blocked_by="video_billing_mismatch" from the server.
// The table renders that one reason itself — the row dims and names the
// repair inline under the name (the fix is a reprice in this table's own edit
// dialog, not the hover-covered provider/key/probe work) — so the copy must
// come from the shared blockedBy locale key in BOTH languages, and nothing
// else may dim: another blocked reason, a routable row, or the provider
// page's row shape (whose synthesized blocked_by is always empty) must all
// stay untouched.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import naive, { NConfigProvider, NDialogProvider, NMessageProvider } from 'naive-ui'
import { defineComponent, h } from 'vue'

import CandidateTable from './CandidateTable.vue'
import ResponsiveDropdown from '../common/ResponsiveDropdown.vue'
import zhCN from '../../locales/zh-CN'
import en from '../../locales/en'
import { useClientPagination, type ClientPagination } from '../../composables/useClientPagination'
import type { ModelCandidate, ProviderCandidate } from '../../api/models'
import { CANDIDATE_STATUS_ENABLED, VERIFICATION_PASSED } from '../../api/candidateStatus'

let wrapper: VueWrapper | null = null

// A controllable MediaQueryList (same stub shape as the shared table's own
// suite): the desktop table branches are the default.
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

// A model-page candidate row — the rows ARE the candidates of one model, and
// only they carry the routability fields the dim reads.
function modelCandidate(overrides: Partial<ModelCandidate> = {}): ModelCandidate {
  return {
    id: 1,
    provider_id: 10,
    provider_name: 'alpha',
    provider_model_name: 'alpha-model',
    input_price: 1.5,
    output_price: 2.5,
    cache_write_price: null,
    cache_read_price: 0.1,
    max_output: 4096,
    billing_mode: 'token',
    image_pricing_tiers: null,
    video_pricing_tiers: null,
    audio_unit_price: null,
    supports_streaming: true,
    supports_function_calling: null,
    management_status: CANDIDATE_STATUS_ENABLED,
    sort_order: 1,
    verification_status: VERIFICATION_PASSED,
    routable: true,
    blocked_by: '',
    last_test_result: 0,
    last_test_duration_ms: 120,
    last_tested_at: '2026-09-01T00:00:00Z',
    binding_count: 0,
    ...overrides,
  }
}

// The provider page's mapping-row shape: no routable flag of its own, and the
// page synthesizes blocked_by as an empty string (the model page's candidate
// list is where a real reason can appear). The synthesized fields ride the
// row objects at runtime beyond the API type, hence the local intersection.
type ProviderPageRow = ProviderCandidate & { routable: boolean; blocked_by: string }

function providerRow(overrides: Partial<ProviderPageRow> = {}): ProviderPageRow {
  return {
    candidate_id: 1,
    model_id: 100,
    model_name: 'model-one',
    provider_model_name: 'up-one',
    input_price: 1.5,
    output_price: 2.5,
    cache_write_price: null,
    cache_read_price: null,
    billing_mode: 'token',
    image_pricing_tiers: null,
    video_pricing_tiers: null,
    audio_unit_price: null,
    max_output: 4096,
    management_status: CANDIDATE_STATUS_ENABLED,
    verification_status: VERIFICATION_PASSED,
    last_test_result: 0,
    last_tested_at: '2026-09-01T00:00:00Z',
    last_test_error: null,
    queue_state: '',
    auto_enable_on_pass: false,
    routable: false,
    blocked_by: '',
    ...overrides,
  }
}

interface TableConfig {
  rows: unknown[]
  rowIds: (row: never) => { candidateId: number; modelId: number }
  nameFields: (row: never) => string[]
  searchPlaceholder: string
  emptyTitle: string
  priceColumn: { title: string; tip: string; showBillingModeTag?: boolean }
  busyRowId?: number | null
}

function mountTable(locale: 'zh-CN' | 'en', config: TableConfig): ClientPagination {
  const messages = locale === 'zh-CN' ? zhCN : en
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: locale, messages: { [locale]: messages } })
  const { pagination } = useClientPagination()
  const Host = defineComponent({
    name: 'CandidateTableHost',
    setup() {
      return () =>
        h(NConfigProvider, null, () =>
          h(NMessageProvider, null, () =>
            h(NDialogProvider, null, () =>
              h(CandidateTable, { ...config, busyRowId: config.busyRowId ?? null, pagination } as never),
            ),
          ),
        )
    },
  })
  wrapper = mount(Host, { attachTo: document.body, global: { plugins: [i18n, naive] } })
  return pagination
}

// The model page's injection shape: model-row identity adapter (row.id + the
// page's one model id) and the capability tri-state columns on.
const MODEL_ID = 7
function mountModelTable(
  locale: 'zh-CN' | 'en',
  candidates: ModelCandidate[],
  busyRowId: number | null = null,
): ClientPagination {
  const messages = locale === 'zh-CN' ? zhCN : en
  return mountTable(locale, {
    rows: candidates,
    rowIds: (row: ModelCandidate) => ({ candidateId: row.id, modelId: MODEL_ID }),
    nameFields: (row: ModelCandidate) => [row.provider_name, row.provider_model_name],
    searchPlaceholder: `${messages.models.provider} / ${messages.models.providerModelName}`,
    emptyTitle: messages.models.routeChainEmpty,
    priceColumn: {
      title: messages.models.billingPriceColumn,
      tip: messages.models.billingPriceColumn_tip,
      showBillingModeTag: true,
    },
    busyRowId,
  })
}

// The provider page's injection shape: the provider-row identity adapter and
// the probe badge column config (the capability columns stay off — its rows
// carry the queue fields, not the capability flags).
function mountProviderTable(rows: ProviderPageRow[]): ClientPagination {
  return mountTable('zh-CN', {
    rows,
    rowIds: (row: ProviderPageRow) => ({ candidateId: row.candidate_id, modelId: row.model_id }),
    nameFields: (row: ProviderPageRow) => [row.model_name, row.provider_model_name],
    searchPlaceholder: `${zhCN.models.name} / ${zhCN.models.providerModelName}`,
    emptyTitle: zhCN.providers.modelsEmpty,
    priceColumn: { title: zhCN.providers.candidatePrice, tip: zhCN.providers.candidatePrice_tip },
  })
}

// The body row rendering a candidate, located by its provider model name
// (unique in every fixture here).
function rowTr(providerModelName: string): HTMLTableRowElement {
  const tr = [...document.body.querySelectorAll('tr')].find((el) => (el.textContent ?? '').includes(providerModelName))
  expect(tr, `row for ${providerModelName} rendered`).toBeTruthy()
  return tr!
}

// The blocked row's dim lives on the row's own CONTENT cells — the name
// block (first column, with the inline copy) and the price cell (second
// column) — not on the tr, and not on the operation cells, which render
// full-strength. These helpers find them; each is asserted on its own so a
// converter that drops one dim cannot hide behind the other.
function nameCell(tr: HTMLTableRowElement): HTMLElement | null {
  return tr.querySelector('td:first-child > div')
}

function priceCell(tr: HTMLTableRowElement): HTMLElement | null {
  return tr.querySelector('td:nth-child(2) > div')
}

function actionsCell(tr: HTMLTableRowElement): HTMLElement | null {
  return tr.querySelector('td:last-child > div')
}

beforeEach(() => {
  stubMatchMedia()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

describe('CandidateTable video billing mismatch row (blocked copy + dim)', () => {
  it('dims the mismatched row, names the repair inline, and leaves other reasons alone (zh-CN)', () => {
    mountModelTable('zh-CN', [
      modelCandidate({ id: 1, provider_model_name: 'mismatch-row', routable: false, blocked_by: 'video_billing_mismatch' }),
      // The control: a different blocked reason is the status column's hover
      // territory — no dim, no inline copy.
      modelCandidate({ id: 2, provider_name: 'beta', provider_model_name: 'other-reason-row', routable: false, blocked_by: 'not_verified' }),
      // And a routable row stays untouched too.
      modelCandidate({ id: 3, provider_name: 'gamma', provider_model_name: 'routable-row' }),
    ])

    const mismatch = rowTr('mismatch-row')
    const mismatchName = nameCell(mismatch)
    expect(mismatchName?.getAttribute('style') ?? '', 'the mismatched row\u2019s name block dims').toContain('opacity')
    expect(mismatch.textContent ?? '', 'the repair copy renders in the row').toContain(
      zhCN.models.blockedBy.video_billing_mismatch,
    )
    // The operation cells stay full-strength: the actions cell renders
    // without the dim, so the four operations read as clickable.
    const mismatchActions = actionsCell(mismatch)
    expect(mismatchActions?.getAttribute('style') ?? '', 'the actions cell renders undimmed').not.toContain('opacity: 0.55')

    const other = rowTr('other-reason-row')
    expect(nameCell(other)?.getAttribute('style') ?? '', 'no name-cell dim on another reason').not.toContain('opacity')
    expect(priceCell(other)?.getAttribute('style') ?? '', 'no price-cell dim on another reason').not.toContain('opacity')
    expect(other.textContent ?? '', 'no video billing copy on another reason').not.toContain(
      zhCN.models.blockedBy.video_billing_mismatch,
    )

    const routable = rowTr('routable-row')
    expect(nameCell(routable)?.getAttribute('style') ?? '', 'a routable row’s name block stays undimmed').not.toContain('opacity')
    expect(priceCell(routable)?.getAttribute('style') ?? '', 'a routable row’s price cell stays undimmed').not.toContain('opacity')
  })

  it('renders the English copy for the mismatched row (en)', () => {
    mountModelTable('en', [
      modelCandidate({ id: 1, provider_model_name: 'en-mismatch-row', routable: false, blocked_by: 'video_billing_mismatch' }),
    ])

    const tr = rowTr('en-mismatch-row')
    expect(tr.textContent ?? '', 'the repair copy renders in English').toContain(
      en.models.blockedBy.video_billing_mismatch,
    )
    expect(nameCell(tr)?.getAttribute('style') ?? '', 'the name block dims under the en locale too').toContain('opacity')
    expect(priceCell(tr)?.getAttribute('style') ?? '', 'the price cell dims under the en locale too').toContain('opacity')
  })

  it('pins the blockedBy copy in both locales verbatim', () => {
    expect(zhCN.models.blockedBy.video_billing_mismatch).toBe(
      '\u8ba1\u8d39\u65b9\u5f0f\u9700\u4e3a\u6309\u79d2\uff08\u89c6\u9891\uff09\u6216\u6309 token\uff08\u89c6\u9891\uff09',
    )
    expect(en.models.blockedBy.video_billing_mismatch).toBe(
      'Billing mode must be per second (video) or per million tokens (video)',
    )
  })

  it('never dims a provider-page row: its synthesized blocked_by is empty', () => {
    mountProviderTable([
      providerRow({ candidate_id: 11, provider_model_name: 'up-provider-row', routable: false, blocked_by: '' }),
    ])

    const tr = rowTr('up-provider-row')
    expect(nameCell(tr)?.getAttribute('style') ?? '', 'a provider-page row’s name block does not dim').not.toContain('opacity')
    expect(priceCell(tr)?.getAttribute('style') ?? '', 'its price cell does not dim either').not.toContain('opacity')
    expect(tr.textContent ?? '', 'no repair copy on the provider page').not.toContain(
      zhCN.models.blockedBy.video_billing_mismatch,
    )
  })

  // The dim is display-only: on a blocked row the row-end operations stay
  // clickable — the actions trigger is not disabled, its edit/retest/delete
  // entries are all operable — with busy as the ONLY thing that disables
  // them. The repair is a reprice in this table's own dialog; the dim must
  // not read as "everything here is dead".
  it('keeps the row-end operations operable on the blocked row', () => {
    mountModelTable('zh-CN', [
      modelCandidate({ id: 1, provider_model_name: 'blocked-operable', routable: false, blocked_by: 'video_billing_mismatch' }),
    ])
    const tr = rowTr('blocked-operable')
    expect(nameCell(tr)?.getAttribute('style') ?? '', 'the blocked row still dims (display-only)').toContain('opacity')
    const actions = actionsCell(tr)
    expect(actions?.getAttribute('style') ?? '', 'the actions cell renders undimmed').not.toContain('opacity: 0.55')

    const dropdown = wrapper!.findAllComponents(ResponsiveDropdown)[0]
    expect(dropdown.props('disabled'), 'the actions dropdown is not disabled on a blocked row').toBe(false)
    const options = (dropdown.props('options') as Array<{ key?: string; type?: string; disabled?: boolean }>).filter(
      (o) => o.type !== 'divider',
    )
    const labels = options.map((o) => o.key)
    expect(labels, 'edit / retest / delete all ride the menu').toEqual(
      expect.arrayContaining(['edit', 'retest', 'delete']),
    )
    for (const opt of options) {
      expect(opt.disabled, `${opt.key} stays operable on a blocked row`).toBeFalsy()
    }

    const trigger = tr.querySelector('button.n-button')
    expect(trigger, 'the actions trigger renders').toBeTruthy()
    expect(trigger!.hasAttribute('disabled'), 'the trigger is not disabled on a blocked row').toBe(false)
    expect(trigger!.classList.contains('n-button--disabled'), 'the trigger renders enabled').toBe(false)
  })

  it('disables the blocked row’s operations only when that row is busy', () => {
    mountModelTable('zh-CN', [
      modelCandidate({ id: 1, provider_model_name: 'blocked-busy', routable: false, blocked_by: 'video_billing_mismatch' }),
    ], 1)

    const dropdown = wrapper!.findAllComponents(ResponsiveDropdown)[0]
    expect(dropdown.props('disabled'), 'the busy row’s own trigger is disabled').toBe(true)
    const tr = rowTr('blocked-busy')
    const trigger = tr.querySelector('button.n-button')
    expect(trigger!.hasAttribute('disabled') || trigger!.classList.contains('n-button--disabled'),
      'the busy trigger renders disabled').toBe(true)
  })
})
