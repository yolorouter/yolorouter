// @vitest-environment happy-dom
//
// Mounted-DOM coverage for how a video-settled request-log row renders its
// usage and unit price, in BOTH locales (zh-CN and en ship different copy,
// so each is asserted on the copy itself):
//
//   - list page usage column: a per-second video row reads "seconds × unit
//     price" with the seconds taken from the millisecond observation (not
//     the rounded whole-second column) and the unit price taken from the
//     settlement's pricing snapshot (never re-derived from cost ÷
//     seconds); a token-billed video row keeps the vertical token
//     breakdown and appends its per-million-tokens unit price underneath;
//     a missing or unusable snapshot renders the em-dash mark
//   - detail page usage section: the same duration reading (5500 ms shows
//     "5.5", not "6") and the same unit-price wording; a token-billed
//     video row shows the unit-price field without a duration field
//
// The snapshot JSON spells exactly what the backend writes at video
// settlement ({billing_mode, resolution, unit_price}); fixtures pin both
// billing modes plus the no-snapshot and broken-JSON arms.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import naive from 'naive-ui'
import { defineComponent, nextTick } from 'vue'

import {
  getRequestLogDetail,
  listRequestLogs,
  type RequestLogDetail,
  type RequestLogPage,
  type RequestLogRow,
} from '../../api/requestLogs'
import { listProviders } from '../../api/providers'
import { listAPIKeys } from '../../api/apiKeys'

vi.mock('../../api/requestLogs', () => ({
  listRequestLogs: vi.fn(),
  exportRequestLogsCSV: vi.fn(),
  getRequestLogDetail: vi.fn(),
  streamRequestLogBody: vi.fn(),
}))
vi.mock('../../api/providers', () => ({
  listProviders: vi.fn(),
}))
vi.mock('../../api/apiKeys', () => ({
  listAPIKeys: vi.fn(),
  toAPIKeyOptions: () => [],
}))
vi.mock('../../composables/useUserOptions', () => ({
  useUserOptions: () => ({ userOptions: [], loadUserOptions: vi.fn() }),
}))

const listMock = vi.mocked(listRequestLogs)
const detailMock = vi.mocked(getRequestLogDetail)
const providersMock = vi.mocked(listProviders)
const apiKeysMock = vi.mocked(listAPIKeys)

// Must be imported after the vi.mock factories are registered.
import RequestLogDetailPage from './RequestLogDetailPage.vue'
import RequestLogListPage from './RequestLogListPage.vue'
import en from '../../locales/en'
import zhCN from '../../locales/zh-CN'

const REQUEST_ID = 'req-video-usage-1'

// The settlement snapshot JSON shapes, byte-for-byte what the backend's
// video settlement stamps into the row.
const SNAPSHOT_VIDEO = '{"billing_mode":"video","resolution":"720P","unit_price":1.2}'
const SNAPSHOT_TOKEN = '{"billing_mode":"video_token","resolution":"720P","unit_price":70}'

type Locale = 'en' | 'zh-CN'
const copy = { en: en.requestLogs, 'zh-CN': zhCN.requestLogs } as const

// Expected cell strings, composed from the locale module values: these pin
// the key names and the {price}/{n} assembly; the literal wording itself is
// pinned by the escaped-literal cases at the bottom of this file.
function perSecondPrice(locale: Locale, price: string): string {
  return copy[locale].usageVideoSecondsUnitPrice.replaceAll('{price}', price)
}
function perMillionPrice(locale: Locale, price: string): string {
  return copy[locale].usageVideoTokenUnitPrice.replaceAll('{price}', price)
}
function secondsLine(locale: Locale, seconds: string, unitPrice: string): string {
  return copy[locale].usageVideoLine.replaceAll('{n}', seconds).replaceAll('{price}', unitPrice)
}

let wrapper: VueWrapper | null = null

// App.vue nests pages under n-config-provider > n-message-provider; the
// pages' useMessage() throws without that ancestry. Each page gets its own
// Host because the two pages need different router routes.
const DetailHost = defineComponent({
  components: { RequestLogDetailPage },
  template: '<NConfigProvider><NMessageProvider><RequestLogDetailPage /></NMessageProvider></NConfigProvider>',
})
const ListHost = defineComponent({
  components: { RequestLogListPage },
  template: '<NConfigProvider><NMessageProvider><RequestLogListPage /></NMessageProvider></NConfigProvider>',
})

// Desktop viewport (same stub shape as the trace-id / agent-client tests):
// the list page takes the desktop NDataTable branch, and useIsMobile (also
// used by FilterSelectField / ResponsiveDataTable) needs matchMedia.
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

async function makeRouter(startPath: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/request-logs', component: { template: '<div />' } },
      { path: '/request-logs/:requestId', component: { template: '<div />' } },
    ],
  })
  await router.push(startPath)
  await router.isReady()
  return router
}

async function mountHost(host: ReturnType<typeof defineComponent>, locale: Locale, startPath: string) {
  const i18n = createI18n({ legacy: false, locale, fallbackLocale: 'zh-CN', messages: { en, 'zh-CN': zhCN } })
  const router = await makeRouter(startPath)
  const pinia = createPinia()
  setActivePinia(pinia)
  wrapper = mount(host, { attachTo: document.body, global: { plugins: [pinia, router, i18n, naive] } })
  await nextTick()
  await nextTick()
}

// A full RequestLogRow wire shape; every video scenario below overrides
// just the settlement digest fields on top of this quiet token baseline.
function rowFixture(overrides: Partial<RequestLogRow>): RequestLogRow {
  return {
    request_id: REQUEST_ID,
    api_key_id: 1,
    username: 'alice',
    model_name: 'video-demo',
    request_path: '/v1/videos',
    source: '',
    parent_request_id: '',
    provider_id: 1,
    provider_name: 'demo-provider',
    is_stream: false,
    status_code: 200,
    status_class: 'success',
    input_tokens: 0,
    output_tokens: 0,
    cache_write_tokens: 0,
    cache_read_tokens: 0,
    image_count: 0,
    usage_seconds: 0,
    usage_ms: null,
    video_pricing_snapshot: '',
    usage_characters: 0,
    image_unit_price: null,
    cost_micros: 0,
    cost_known: true,
    fail_reason: null,
    attempts: 1,
    key_switches: 0,
    failovers: 0,
    final_provider_model: 'video-demo-upstream',
    duration_ms: 123000,
    created_at: '2026-12-01T00:00:00Z',
    ...overrides,
  }
}

// A full RequestLogDetail wire shape; the video settlement digest fields
// are the arms under test, overridden per scenario.
function detailFixture(overrides: Partial<RequestLogDetail>): RequestLogDetail {
  return {
    request_id: REQUEST_ID,
    api_key_id: 1,
    username: 'alice',
    model_name: 'video-demo',
    request_path: '/v1/videos',
    source: '',
    parent_request_id: '',
    provider_id: 1,
    provider_name: 'demo-provider',
    is_stream: false,
    status_code: 200,
    status_class: 'success',
    input_tokens: 0,
    output_tokens: 0,
    cache_write_tokens: 0,
    cache_read_tokens: 0,
    image_count: 0,
    usage_seconds: 0,
    usage_ms: null,
    video_pricing_snapshot: '',
    usage_characters: 0,
    image_unit_price: null,
    cost_micros: 6600000,
    cost_known: true,
    fail_reason: null,
    attempts: 1,
    key_switches: 0,
    failovers: 0,
    final_provider_model: 'video-demo-upstream',
    duration_ms: 123000,
    created_at: '2026-12-01T00:00:00Z',
    w3c_trace_id: '',
    agent_client: '',
    agent_session_id: '',
    usage_meter: '',
    attempts_detail: [],
    settled_input_price: null,
    settled_output_price: null,
    settled_cache_write_price: null,
    settled_cache_read_price: null,
    image_pricing_snapshot: '',
    upstream_url: 'https://upstream.example/v1/videos',
    request_headers: '',
    request_body: '',
    upstream_request_body: '',
    response_body: '',
    upstream_response_body: '',
    stream_body_path: '',
    stream_body_truncated: false,
    has_stream_body: false,
    stream_body: '',
    compress_estimated_tokens_saved: 0,
    compress_estimated_cost_saved_micros: 0,
    compress_skip_reason: '',
    compressors_applied: '',
    compressed_request_body: '',
    ...overrides,
  }
}

function pageOf(row: RequestLogRow): RequestLogPage {
  return { total: 1, page: 1, page_size: 20, list: [row] }
}

beforeEach(() => {
  stubDesktopMatchMedia()
  listMock.mockResolvedValue(pageOf(rowFixture({})))
  detailMock.mockResolvedValue(detailFixture({}))
  providersMock.mockResolvedValue({ list: [] })
  apiKeysMock.mockResolvedValue({ list: [], total: 0, page: 1, page_size: 200 })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.clearAllMocks()
  document.body.innerHTML = ''
})

describe.each<Locale>(['zh-CN', 'en'])('RequestLogListPage video usage cell (%s)', (locale) => {
  it('reads fractional seconds from the millisecond observation and the price from the snapshot', async () => {
    // 5500 ms rounds to 6 whole seconds, but the money was computed from
    // 5.5 — the cell must say 5.5, and the price must be the snapshot's
    // 1.2, not a cost ÷ seconds quotient.
    listMock.mockResolvedValue(
      pageOf(
        rowFixture({
          usage_ms: 5500,
          usage_seconds: 6,
          video_pricing_snapshot: SNAPSHOT_VIDEO,
          cost_micros: 47300000,
        }),
      ),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(secondsLine(locale, '5.5', perSecondPrice(locale, '1.2'))))
  })

  it('renders a whole-second millisecond observation without a decimal', async () => {
    listMock.mockResolvedValue(pageOf(rowFixture({ usage_ms: 12000, usage_seconds: 12, video_pricing_snapshot: SNAPSHOT_VIDEO })))
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(secondsLine(locale, '12', perSecondPrice(locale, '1.2'))))
  })

  it('falls back to the rounded whole-second column for a row without milliseconds', async () => {
    listMock.mockResolvedValue(pageOf(rowFixture({ usage_ms: null, usage_seconds: 7, video_pricing_snapshot: SNAPSHOT_VIDEO })))
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(secondsLine(locale, '7', perSecondPrice(locale, '1.2'))))
  })

  it('shows the no-snapshot mark instead of a cost-derived price when the snapshot is empty', async () => {
    // 43 CNY over 6 rounded seconds would back-derive 7.1667 per second —
    // the cell must show the em-dash mark and none of that quotient.
    listMock.mockResolvedValue(
      pageOf(
        rowFixture({
          usage_ms: 5500,
          usage_seconds: 6,
          video_pricing_snapshot: '',
          cost_micros: 43000000,
        }),
      ),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(secondsLine(locale, '5.5', '—')))
    const text = document.body.textContent ?? ''
    expect(text, 'no cost ÷ seconds quotient may leak into the price slot').not.toContain('7.1667')
    expect(text, 'the quotient never replaces the mark in the composed line').not.toContain(
      secondsLine(locale, '5.5', perSecondPrice(locale, '7.1667')),
    )
  })

  it('shows the no-snapshot mark for an unusable snapshot (broken JSON)', async () => {
    listMock.mockResolvedValue(
      pageOf(rowFixture({ usage_ms: 5500, usage_seconds: 6, video_pricing_snapshot: '{"billing_mode":"video"' })),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(secondsLine(locale, '5.5', '—')))
  })

  it('keeps the vertical token breakdown and appends the per-million price for a token-billed video row', async () => {
    // usage_seconds reads 0 on these rows — the snapshot is the only place
    // the billing mode is named, so the branch must key off it.
    listMock.mockResolvedValue(
      pageOf(
        rowFixture({
          usage_ms: null,
          usage_seconds: 0,
          input_tokens: 12000,
          output_tokens: 108000,
          video_pricing_snapshot: SNAPSHOT_TOKEN,
        }),
      ),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(perMillionPrice(locale, '70')))
    const text = document.body.textContent ?? ''
    expect(text, 'the input token count renders in the vertical breakdown').toContain(
      `${copy[locale].tokenRowIn}12000`,
    )
    expect(text, 'the output token count renders in the vertical breakdown').toContain(
      `${copy[locale].tokenRowOut}108000`,
    )
    expect(text, 'a token-billed row shows no seconds line').not.toContain(
      secondsLine(locale, '0', perMillionPrice(locale, '70')),
    )
  })

  it('treats zero milliseconds as unobserved and shows no seconds line', async () => {
    // usage_ms 0 is "nothing observed", not a zero-second delivery — the
    // cell falls through to the unmeasured rendering instead of a
    // "0 s × price" line.
    listMock.mockResolvedValue(
      pageOf(rowFixture({ usage_ms: 0, usage_seconds: 0, video_pricing_snapshot: SNAPSHOT_VIDEO })),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain('demo-provider'))
    expect(document.body.textContent ?? '').not.toContain(secondsLine(locale, '0', perSecondPrice(locale, '1.2')))
  })

  it('reads a zero-millisecond row from the whole-second column', async () => {
    // usage_ms 0 with a non-zero whole-second column: the zero reading is
    // "not observed", so the cell renders the rounded seconds — not a
    // "0 s × price" line.
    listMock.mockResolvedValue(
      pageOf(rowFixture({ usage_ms: 0, usage_seconds: 5, video_pricing_snapshot: SNAPSHOT_VIDEO })),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(secondsLine(locale, '5', perSecondPrice(locale, '1.2'))))
  })

  it('reads a token-billed row only by tokens even when it carries duration numbers', async () => {
    // One row, one unit: the token branch returns before the seconds line
    // can render, so a stray duration on a token-billed row stays hidden.
    listMock.mockResolvedValue(
      pageOf(
        rowFixture({
          usage_ms: 5500,
          usage_seconds: 6,
          input_tokens: 12000,
          output_tokens: 108000,
          video_pricing_snapshot: SNAPSHOT_TOKEN,
        }),
      ),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(perMillionPrice(locale, '70')))
    const text = document.body.textContent ?? ''
    // Price-independent skeleton of the seconds line with an empty {n}
    // slot — no rendering of the line (whatever fills {n}) may appear for
    // this token-billed row.
    const secondsSkeleton = copy[locale].usageVideoLine.replaceAll('{price}', '').replaceAll('{n}', '')
    expect(text, 'a token-billed row shows no seconds line, duration or not').not.toContain(secondsSkeleton)
    expect(text, 'the per-million price still renders').toContain(perMillionPrice(locale, '70'))
  })

  it('renders just the per-token unit price when settlement stamped no usage numbers', async () => {
    // When the completion response carried no usable token counts,
    // settlement still stamps the snapshot but writes no usage numbers —
    // such a row shows only the unit-price line, on purpose.
    listMock.mockResolvedValue(
      pageOf(
        rowFixture({
          usage_ms: null,
          usage_seconds: 0,
          input_tokens: 0,
          output_tokens: 0,
          video_pricing_snapshot: SNAPSHOT_TOKEN,
        }),
      ),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(perMillionPrice(locale, '70')))
  })

  it('reads a milliseconds-only row as a fraction of a second', async () => {
    // 400 ms with a zeroed whole-second column: the fraction comes from the
    // millisecond observation, the price from the snapshot.
    listMock.mockResolvedValue(
      pageOf(rowFixture({ usage_ms: 400, usage_seconds: 0, video_pricing_snapshot: SNAPSHOT_VIDEO })),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain(secondsLine(locale, '0.4', perSecondPrice(locale, '1.2'))),
    )
  })

  it('keeps a plain token row on the token breakdown with no video decoration', async () => {
    listMock.mockResolvedValue(
      pageOf(
        rowFixture({
          input_tokens: 12000,
          output_tokens: 340,
          usage_seconds: 0,
          usage_ms: null,
          video_pricing_snapshot: '',
        }),
      ),
    )
    await mountHost(ListHost, locale, '/')
    await vi.waitFor(() => expect(document.body.textContent).toContain(`${copy[locale].tokenRowIn}12000`))
    const text = document.body.textContent ?? ''
    expect(text, 'the output token count renders in the vertical breakdown').toContain(
      `${copy[locale].tokenRowOut}340`,
    )
    // Price-independent skeleton of the seconds line with an empty {n} slot
    // — no variant of the seconds line may render for this row.
    const emptySecondsSkeleton = copy[locale].usageVideoLine.replaceAll('{price}', '').replaceAll('{n}', '')
    expect(text, 'no seconds line for a plain token row').not.toContain(emptySecondsSkeleton)
    expect(text, 'no per-second price on a snapshotless row').not.toContain(perSecondPrice(locale, '1.2'))
    expect(text, 'no per-token price without a token snapshot').not.toContain(perMillionPrice(locale, '70'))
  })
})

describe.each<Locale>(['zh-CN', 'en'])('RequestLogDetailPage video usage fields (%s)', (locale) => {
  it('shows the millisecond-precision duration and the snapshot unit price', async () => {
    detailMock.mockResolvedValue(
      detailFixture({ usage_ms: 5500, usage_seconds: 6, video_pricing_snapshot: SNAPSHOT_VIDEO }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    // 5500 ms renders "5.5" next to the duration label, never the rounded
    // "6"; the unit price reads the snapshot's 1.2 per second.
    expect(text).toContain(`${copy[locale].fieldVideoSeconds}5.5`)
    expect(text, 'the rounded whole-second value must not stand in for the milliseconds').not.toContain(
      `${copy[locale].fieldVideoSeconds}6`,
    )
    expect(text).toContain(`${copy[locale].fieldVideoUnitPrice}${perSecondPrice(locale, '1.2')}`)
  })

  it('shows the unit price without a duration field for a token-billed video row', async () => {
    detailMock.mockResolvedValue(
      detailFixture({
        usage_ms: null,
        usage_seconds: 0,
        input_tokens: 12000,
        output_tokens: 108000,
        video_pricing_snapshot: SNAPSHOT_TOKEN,
      }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text, 'token-billed rows carry no duration field').not.toContain(copy[locale].fieldVideoSeconds)
    expect(text).toContain(`${copy[locale].fieldVideoUnitPrice}${perMillionPrice(locale, '70')}`)
  })

  it('shows the no-snapshot mark for a video row without a readable snapshot', async () => {
    detailMock.mockResolvedValue(detailFixture({ usage_ms: 5500, usage_seconds: 6, video_pricing_snapshot: '' }))
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    expect(document.body.textContent ?? '').toContain(`${copy[locale].fieldVideoUnitPrice}—`)
  })

  it('shows neither video field for a plain token row', async () => {
    detailMock.mockResolvedValue(detailFixture({}))
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text).not.toContain(copy[locale].fieldVideoSeconds)
    expect(text).not.toContain(copy[locale].fieldVideoUnitPrice)
  })

  it('treats zero milliseconds as unobserved: no duration field, price only via the snapshot', async () => {
    detailMock.mockResolvedValue(
      detailFixture({ usage_ms: 0, usage_seconds: 0, video_pricing_snapshot: SNAPSHOT_VIDEO }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text, 'a zero-millisecond row carries no duration field').not.toContain(copy[locale].fieldVideoSeconds)
    expect(text, 'the readable snapshot still prices the row').toContain(
      `${copy[locale].fieldVideoUnitPrice}${perSecondPrice(locale, '1.2')}`,
    )
  })

  it('shows no duration field for a token-billed row even when it carries duration numbers', async () => {
    // One row, one unit: a token-billed row never grows the duration field,
    // even when settlement stamped milliseconds on it.
    detailMock.mockResolvedValue(
      detailFixture({
        usage_ms: 5500,
        usage_seconds: 6,
        input_tokens: 12000,
        output_tokens: 108000,
        video_pricing_snapshot: SNAPSHOT_TOKEN,
      }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text, 'the duration field stays hidden for a token-billed row').not.toContain(copy[locale].fieldVideoSeconds)
    expect(text, 'the per-million price still renders').toContain(
      `${copy[locale].fieldVideoUnitPrice}${perMillionPrice(locale, '70')}`,
    )
  })

  it('renders just the unit-price field when settlement stamped no usage numbers', async () => {
    // When the completion response carried no usable token counts,
    // settlement still stamps the snapshot but writes no usage numbers —
    // the detail page mirrors the list cell: the unit-price field shows,
    // no duration field.
    detailMock.mockResolvedValue(
      detailFixture({
        usage_ms: null,
        usage_seconds: 0,
        input_tokens: 0,
        output_tokens: 0,
        video_pricing_snapshot: SNAPSHOT_TOKEN,
      }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text).toContain(`${copy[locale].fieldVideoUnitPrice}${perMillionPrice(locale, '70')}`)
    expect(text).not.toContain(copy[locale].fieldVideoSeconds)
  })

  it('shows a milliseconds-only row as a fractional duration', async () => {
    detailMock.mockResolvedValue(
      detailFixture({ usage_ms: 400, usage_seconds: 0, video_pricing_snapshot: SNAPSHOT_VIDEO }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    expect(document.body.textContent ?? '').toContain(`${copy[locale].fieldVideoSeconds}0.4`)
  })

  it('shows a legacy row from the rounded whole-second column with its per-second price', async () => {
    // A row written before the millisecond column existed: the duration
    // falls back to the rounded seconds, the price still reads the
    // snapshot.
    detailMock.mockResolvedValue(
      detailFixture({ usage_ms: null, usage_seconds: 7, video_pricing_snapshot: SNAPSHOT_VIDEO }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text).toContain(`${copy[locale].fieldVideoSeconds}7`)
    expect(text).toContain(`${copy[locale].fieldVideoUnitPrice}${perSecondPrice(locale, '1.2')}`)
  })

  it('shows the duration and the no-snapshot mark together when duration exists without a snapshot', async () => {
    // A milliseconds-only row (400 ms) with no readable snapshot: the
    // duration field renders from the millisecond observation and the
    // unit-price field shows the em-dash mark beside it.
    detailMock.mockResolvedValue(detailFixture({ usage_ms: 400, usage_seconds: 0, video_pricing_snapshot: '' }))
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text).toContain(`${copy[locale].fieldVideoSeconds}0.4`)
    expect(text).toContain(`${copy[locale].fieldVideoUnitPrice}—`)
  })

  it('shows the legacy rounded-seconds duration and the no-snapshot mark together', async () => {
    // A pre-millisecond legacy row (usage_ms null, 7 whole seconds) with
    // no readable snapshot — how rows written across the upgrade read:
    // duration from the rounded column, unit price the em-dash mark.
    detailMock.mockResolvedValue(detailFixture({ usage_ms: null, usage_seconds: 7, video_pricing_snapshot: '' }))
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text).toContain(`${copy[locale].fieldVideoSeconds}7`)
    expect(text).toContain(`${copy[locale].fieldVideoUnitPrice}—`)
  })

  it('shows neither video field when nothing was observed and no snapshot exists', async () => {
    detailMock.mockResolvedValue(detailFixture({ usage_ms: 0, usage_seconds: 0, video_pricing_snapshot: '' }))
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    const text = document.body.textContent ?? ''
    expect(text).not.toContain(copy[locale].fieldVideoSeconds)
    expect(text).not.toContain(copy[locale].fieldVideoUnitPrice)
  })

  it('reads a zero-millisecond row from the whole-second column', async () => {
    detailMock.mockResolvedValue(
      detailFixture({ usage_ms: 0, usage_seconds: 5, video_pricing_snapshot: SNAPSHOT_VIDEO }),
    )
    await mountHost(DetailHost, locale, `/request-logs/${REQUEST_ID}`)
    await vi.waitFor(() => expect(detailMock).toHaveBeenCalledTimes(1))
    await nextTick()
    expect(document.body.textContent ?? '').toContain(`${copy[locale].fieldVideoSeconds}5`)
  })
})

// The exact user-facing wording of the video keys, pinned as escaped
// literals (same shape as utils/candidatePriceLines.test.ts) so the copy is
// on record in this file without any non-escaped locale text.
describe('requestLogs video wording literals', () => {
  it('pins the zh-CN copy as escaped literals', () => {
    expect(zhCN.requestLogs.usageVideoSecondsUnitPrice).toBe('{price} \u5143/\u79d2')
    expect(zhCN.requestLogs.usageVideoTokenUnitPrice).toBe('{price} \u5143/\u767e\u4e07 token')
    expect(zhCN.requestLogs.fieldVideoUnitPrice).toBe('\u89c6\u9891\u5355\u4ef7')
    expect(zhCN.requestLogs.usageVideoLine).toBe('{n} \u79d2 \u00d7 {price}')
  })

  it('pins the en copy', () => {
    expect(en.requestLogs.usageVideoSecondsUnitPrice).toBe('{price} CNY/s')
    expect(en.requestLogs.usageVideoTokenUnitPrice).toBe('{price} CNY/M tokens')
    expect(en.requestLogs.fieldVideoUnitPrice).toBe('Video unit price')
    expect(en.requestLogs.usageVideoLine).toBe('{n} s \u00d7 {price}')
  })

  it('keeps the yen sign out of the video usage wording in both locales', () => {
    for (const messages of [zhCN.requestLogs, en.requestLogs]) {
      expect(messages.usageVideoSecondsUnitPrice).not.toContain('\u00A5')
      expect(messages.usageVideoTokenUnitPrice).not.toContain('\u00A5')
      expect(messages.usageVideoLine).not.toContain('\u00A5')
      expect(messages.usageVideoSecondsUnitPrice).not.toContain('\uFFE5')
      expect(messages.usageVideoTokenUnitPrice).not.toContain('\uFFE5')
      expect(messages.usageVideoLine).not.toContain('\uFFE5')
    }
  })
})
