// @vitest-environment happy-dom
//
// CandidateTable — the video billing mismatch display: on a model that serves
// video alone, a mapping whose billing cannot price a delivered video arrives
// with routable=false / blocked_by="video_billing_mismatch" from the server.
// The table renders that one reason itself — the row dims and names the
// repair inline under the name (the fix is a reprice in this table's own edit
// dialog, not the hover-covered provider/key/probe work) — so the copy must
// come from the shared blockedBy locale key in BOTH languages, and no other
// blocked reason (and no provider-page row, which carries no routable fields
// at all) may dim.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import naive, { NConfigProvider, NDialogProvider, NMessageProvider } from 'naive-ui'
import { defineComponent, h } from 'vue'

import CandidateTable from './CandidateTable.vue'
import zhCN from '../../locales/zh-CN'
import en from '../../locales/en'
import { useClientPagination, type ClientPagination } from '../../composables/useClientPagination'
import type { ModelCandidate } from '../../api/models'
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

function mountTable(
  locale: 'zh-CN' | 'en',
  candidates: ModelCandidate[],
): ClientPagination {
  const messages = locale === 'zh-CN' ? zhCN : en
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: locale, messages: { [locale]: messages } })
  const { pagination } = useClientPagination()
  const MODEL_ID = 7
  const Host = defineComponent({
    name: 'CandidateTableHost',
    setup() {
      return () =>
        h(NConfigProvider, null, () =>
          h(NMessageProvider, null, () =>
            h(NDialogProvider, null, () =>
              h(CandidateTable, {
                rows: candidates,
                pagination,
                rowIds: (row: ModelCandidate) => ({ candidateId: row.id, modelId: MODEL_ID }),
                nameFields: (row: ModelCandidate) => [row.provider_name, row.provider_model_name],
                searchPlaceholder: `${messages.models.provider} / ${messages.models.providerModelName}`,
                emptyTitle: messages.models.routeChainEmpty,
                priceColumn: {
                  title: messages.models.billingPriceColumn,
                  tip: messages.models.billingPriceColumn_tip,
                  showBillingModeTag: true,
                },
                showCapabilityColumns: true,
              } as never),
            ),
          ),
        )
    },
  })
  wrapper = mount(Host, { attachTo: document.body, global: { plugins: [i18n, naive] } })
  return pagination
}

// The body row rendering a candidate, located by its provider model name
// (unique in every fixture here).
function rowTr(providerModelName: string): HTMLTableRowElement {
  const tr = [...document.body.querySelectorAll('tr')].find((el) => (el.textContent ?? '').includes(providerModelName))
  expect(tr, `row for ${providerModelName} rendered`).toBeTruthy()
  return tr!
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
    mountTable('zh-CN', [
      modelCandidate({ id: 1, provider_model_name: 'mismatch-row', routable: false, blocked_by: 'video_billing_mismatch' }),
      // The control: a different blocked reason is the status column's hover
      // territory — no dim, no inline copy.
      modelCandidate({ id: 2, provider_name: 'beta', provider_model_name: 'other-reason-row', routable: false, blocked_by: 'not_verified' }),
      // And a routable row stays untouched too.
      modelCandidate({ id: 3, provider_name: 'gamma', provider_model_name: 'routable-row' }),
    ])

    const mismatch = rowTr('mismatch-row')
    expect(mismatch.getAttribute('style') ?? '', 'the mismatched row dims').toContain('opacity')
    expect(mismatch.textContent ?? '', 'the repair copy renders in the row').toContain(
      zhCN.models.blockedBy.video_billing_mismatch,
    )

    const other = rowTr('other-reason-row')
    expect(other.getAttribute('style') ?? '', 'another blocked reason does not dim').not.toContain('opacity')
    expect(other.textContent ?? '', 'no video billing copy on another reason').not.toContain(
      zhCN.models.blockedBy.video_billing_mismatch,
    )

    const routable = rowTr('routable-row')
    expect(routable.getAttribute('style') ?? '', 'a routable row does not dim').not.toContain('opacity')
  })

  it('renders the English copy for the mismatched row (en)', () => {
    mountTable('en', [
      modelCandidate({ id: 1, provider_model_name: 'en-mismatch-row', routable: false, blocked_by: 'video_billing_mismatch' }),
    ])

    const tr = rowTr('en-mismatch-row')
    expect(tr.textContent ?? '', 'the repair copy renders in English').toContain(
      en.models.blockedBy.video_billing_mismatch,
    )
    expect(tr.getAttribute('style') ?? '', 'the row dims under the en locale too').toContain('opacity')
  })
})
