// @vitest-environment happy-dom
//
// Mounted-DOM coverage for the Playground page's video parameter axes:
// the seconds field (a free whole-second number input, default 4, no
// min/max clamping) and the size control (WIDTHxHEIGHT presets plus a
// Custom branch whose spelling is judged against the backend's own
// pattern before the run leaves). The payload is the assertion surface;
// the refusal cases pin the pre-wire gate — no request, an explained
// warning in the active locale.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import naive, { NInput, NInputNumber, NSelect, NTabs } from 'naive-ui'
import { defineComponent, nextTick, type ComponentPublicInstance } from 'vue'

import {
  listPlaygroundKeys,
  listPlaygroundModels,
  type PlaygroundKeyOption,
  type PlaygroundModelOption,
} from '../../api/playground'

vi.mock('../../api/playground', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../api/playground')>()),
  listPlaygroundKeys: vi.fn(),
  listPlaygroundModels: vi.fn(),
}))

const keysMock = vi.mocked(listPlaygroundKeys)
const modelsMock = vi.mocked(listPlaygroundModels)

// Must be imported after the vi.mock factories are registered.
import PlaygroundPage from './PlaygroundPage.vue'
import en from '../../locales/en'
import zhCN from '../../locales/zh-CN'

const copy = { en: en.playground, 'zh-CN': zhCN.playground } as const

let wrapper: VueWrapper | null = null
let i18n: ReturnType<typeof createI18n> | null = null

// App.vue nests pages under n-config-provider > n-message-provider; the
// page's useMessage() throws without that ancestry.
const Host = defineComponent({
  components: { PlaygroundPage },
  template: '<NConfigProvider><NMessageProvider><PlaygroundPage /></NMessageProvider></NConfigProvider>',
})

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

async function mountPage(locale: 'en' | 'zh-CN') {
  i18n = createI18n({ legacy: false, locale, fallbackLocale: 'zh-CN', messages: { en, 'zh-CN': zhCN } })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/playground', component: { template: '<div />' } },
    ],
  })
  await router.push('/playground')
  await router.isReady()
  const pinia = createPinia()
  setActivePinia(pinia)
  wrapper = mount(Host, { attachTo: document.body, global: { plugins: [pinia, router, i18n, naive] } })
  await nextTick()
  await nextTick()
}

const keyFixture: PlaygroundKeyOption[] = [{ id: 7, key_prefix: 'sk-yr-aaaa', remark: 'daily driver' }]

const modelFixture: PlaygroundModelOption[] = [{ name: 'video-only-model', output_modalities: ['video'] }]

type SelectProps = {
  value?: string | number | null
  options?: Array<{ label: string; value: string; disabled?: boolean }>
}
type SelectWrapper = VueWrapper<unknown, ComponentPublicInstance<SelectProps>>
function findSelect(marker: string): SelectWrapper {
  const sel = wrapper!.findAllComponents(NSelect).find((s) => s.classes().includes(marker))
  expect(sel, `select with class ${marker} rendered`).toBeTruthy()
  return sel as unknown as SelectWrapper
}

// The seconds field is the one marked NInputNumber on the page (the
// video parameter area's only number input).
type NumberInputWrapper = VueWrapper<unknown, ComponentPublicInstance<{ value?: number | null }>>
function findSecondsInput(): NumberInputWrapper {
  const inp = wrapper!.findAllComponents(NInputNumber).find((s) => s.classes().includes('pg-video-seconds'))
  expect(inp, 'seconds number input rendered').toBeTruthy()
  return inp as unknown as NumberInputWrapper
}

// The Custom branch's free spelling input, addressed by its testid (the
// prompt's textarea NInput shares the component type).
type TextInputWrapper = VueWrapper<unknown, ComponentPublicInstance<{ value?: string }>>
function findCustomSizeInput(): TextInputWrapper {
  const inp = wrapper!.findAllComponents(NInput).find((s) => s.attributes('data-testid') === 'pg-video-size-custom')
  expect(inp, 'custom size input rendered').toBeTruthy()
  return inp as unknown as TextInputWrapper
}

function sendButton() {
  const btn = wrapper!.findAll('button').find((b) => b.text() === copy.en.send)
  expect(btn, 'run button rendered').toBeTruthy()
  return btn!
}

// A sent run settles immediately: the stream answers with one done frame
// so the column never dangles in its running state across assertions.
function videoDoneBody(): string {
  return `event: done\ndata: ${JSON.stringify({
    slot: 0,
    model: 'video-only-model',
    status: 200,
    request_id: 'req-vid-0',
    usage: { input_tokens: 0, output_tokens: 0, seconds: 4 },
    cost_micros: 2000000,
    cost_known: true,
    duration_ms: 890,
    video: { url: '/api/admin/playground/video/req-vid-0', content_type: 'video/mp4', seconds: 4 },
  })}\n\n`
}

function stubRunFetch(): ReturnType<typeof vi.fn> {
  const fetchMock = vi.fn(() =>
    Promise.resolve(
      new Response(new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(new TextEncoder().encode(videoDoneBody()))
          controller.close()
        },
      }), { status: 200, headers: { 'content-type': 'text/event-stream; charset=utf-8' } }),
    ),
  )
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

// Selects the key and model dropdowns (located by marker class; the key
// select shares the NSelect component type with the models select).
function keySelect(): SelectWrapper {
  return findSelect('pg-key-select')
}
function modelsSelect(): SelectWrapper {
  return findSelect('pg-models-select')
}

// Opens the video bench: the video tab, the key, the one video model,
// and the prompt — the bare minimum for a sendable run.
async function driveVideoBench() {
  await mountPage('en')
  await vi.waitFor(() => expect(modelsMock).toHaveBeenCalledTimes(1))
  wrapper!.findAllComponents(NTabs)[0].vm.$emit('update:value', 'video')
  await nextTick()
  keySelect().vm.$emit('update:value', 7)
  modelsSelect().vm.$emit('update:value', ['video-only-model'])
  await nextTick()
  const promptBox = wrapper!.findAll('textarea')[0]
  await promptBox.setValue('a calico cat on stage')
}

type VideoRunPayload = {
  key_id: number
  modality: string
  models: string[]
  request: { prompt: string }
  params: { seconds?: number; size?: string }
}

async function sendOnce(fetchMock: ReturnType<typeof vi.fn>): Promise<VideoRunPayload> {
  await sendButton().trigger('click')
  await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
  return JSON.parse((fetchMock.mock.calls[0][1] as RequestInit).body as string) as VideoRunPayload
}

beforeEach(() => {
  stubDesktopMatchMedia()
  keysMock.mockResolvedValue({ list: keyFixture })
  modelsMock.mockResolvedValue({ list: modelFixture })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  i18n = null
  vi.unstubAllGlobals()
  vi.clearAllMocks()
  document.body.innerHTML = ''
})

describe('PlaygroundPage video seconds axis', () => {
  it('default: a video run with the axes untouched carries seconds 4 and no size', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    const payload = await sendOnce(fetchMock)
    expect(payload.params.seconds).toBe(4)
    expect('size' in payload.params, 'no size rides along by default').toBe(false)
  })

  it('a typed duration of 20 rides the payload as seconds 20', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSecondsInput().vm.$emit('update:value', 20)
    await nextTick()
    const payload = await sendOnce(fetchMock)
    expect(payload.params.seconds).toBe(20)
  })

  it('a cleared duration rides no seconds field at all (the dialect default applies upstream)', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSecondsInput().vm.$emit('update:value', null)
    await nextTick()
    const payload = await sendOnce(fetchMock)
    expect('seconds' in payload.params, 'cleared seconds stay off the wire').toBe(false)
  })

  it('a typed fractional duration survives the field unrounded and is refused at send', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    // Typed through the real inner input: a number input only commits its
    // displayed text on blur (or Enter / stepper), so blur is the moment a
    // field-side rounding bug would fire.
    const innerInput = findSecondsInput().find('input')
    await innerInput.setValue('4.5')
    await innerInput.trigger('blur')
    await nextTick()
    expect(findSecondsInput().props('value'), 'the field must keep 4.5 as typed, not a whole second').toBe(4.5)
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the fractional run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
  })

  it('a duration of 31 is refused before the wire with the explained warning, no request', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSecondsInput().vm.$emit('update:value', 31)
    await nextTick()
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the out-of-range run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
  })
})

describe('PlaygroundPage video size axis', () => {
  it('a picked preset rides the payload as its size string', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSelect('pg-video-size').vm.$emit('update:value', '1920x1080')
    await nextTick()
    const payload = await sendOnce(fetchMock)
    expect(payload.params).toEqual({ seconds: 4, size: '1920x1080' })
  })

  it('the Custom branch takes the input value, trimmed, as the size', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSelect('pg-video-size').vm.$emit('update:value', 'custom')
    await nextTick()
    // Padded on purpose: the trimmed value is what the payload must send.
    findCustomSizeInput().vm.$emit('update:value', '  720x1440  ')
    await nextTick()
    const payload = await sendOnce(fetchMock)
    expect(payload.params).toEqual({ seconds: 4, size: '720x1440' })
  })

  it('a Custom spelling the vocabulary refuses (capital X) is blocked before the wire with the explained warning', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSelect('pg-video-size').vm.$emit('update:value', 'custom')
    await nextTick()
    findCustomSizeInput().vm.$emit('update:value', '1280X720')
    await nextTick()
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the ill-spelled run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSizeInvalid)
  })

  it('the size dropdown offers exactly the ten presets followed by Custom', async () => {
    await driveVideoBench()
    const options = findSelect('pg-video-size').props('options')!
    expect(options.map((o) => o.value)).toEqual([
      '854x480',
      '480x854',
      '1280x720',
      '720x1280',
      '1920x1080',
      '1080x1920',
      '3840x2160',
      '2160x3840',
      '1024x1792',
      '1792x1024',
      'custom',
    ])
    // A preset's label is the size string itself; only Custom gets prose.
    for (const o of options.slice(0, 10)) expect(o.label).toBe(o.value)
    expect(options[10].label).toBe(copy.en.videoSizeCustom)
  })
})
