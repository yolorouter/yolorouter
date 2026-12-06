// @vitest-environment happy-dom
//
// Mounted-DOM coverage for the Playground page's video parameter axes:
// the seconds field (a free whole-second number input, default 4, no
// min/max clamping and no precision rounding) and the size control
// (WIDTHxHEIGHT presets plus a Custom branch whose spelling is judged
// against the backend's own pattern before the run leaves). The payload
// is the assertion surface; the refusal cases pin the pre-wire gate —
// no request, an explained warning in the active locale, the page still
// idle (no stop button, run button unchanged, column set untouched),
// and a legal retry afterwards lands exactly one request. Field-typed
// cases go through the real inner input so a blur-time clamp or a
// rounding step cannot hide behind direct emit helpers.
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
// Typed through the factory below so legacy: false resolves global to a
// Composer, whose locale is a writable ref — the locale-switch lever.
function createPageI18n(locale: 'en' | 'zh-CN') {
  return createI18n({ legacy: false, locale, fallbackLocale: 'zh-CN', messages: { en, 'zh-CN': zhCN } })
}
let i18n: ReturnType<typeof createPageI18n> | null = null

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
  i18n = createPageI18n(locale)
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

const modelFixture: PlaygroundModelOption[] = [
  { name: 'video-only-model', output_modalities: ['video'] },
  // The text bench's row: the video-gate-scoping case sends a text run
  // after leaving the video tab, and the picker only offers a model that
  // declares the tab's own modality.
  { name: 'text-only-model', output_modalities: ['text'] },
]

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
type TextInputWrapper = VueWrapper<unknown, ComponentPublicInstance<{ value?: string; placeholder?: string }>>
function findCustomSizeInput(): TextInputWrapper {
  const inp = wrapper!.findAllComponents(NInput).find((s) => s.attributes('data-testid') === 'pg-video-size-custom')
  expect(inp, 'custom size input rendered').toBeTruthy()
  return inp as unknown as TextInputWrapper
}

function sendButton() {
  const btn = wrapper!.findAll('button').find((b) => b.text() === copy.en.send || b.text() === copy.en.resend)
  expect(btn, 'run button rendered').toBeTruthy()
  return btn!
}

// The page state a refused click must leave untouched: no stop button
// (it only renders mid-run), the run button still reading send (first
// run) or resend (a re-run), and the previous column set unchanged.
function expectIdleRunControls(columnsBefore: number) {
  expect(wrapper!.find('[data-testid="pg-stop"]').exists(), 'a refused run must not enter the running state').toBe(false)
  expect([copy.en.send, copy.en.resend], 'the run button keeps an idle label').toContain(sendButton().text())
  expect(wrapper!.findAll('article.pg-column').length, 'the refusal leaves the column set untouched').toBe(columnsBefore)
}

// The seconds field's real inner <input>, driven the way a browser does:
// focus, type, then leave the field. Taking the real path matters
// because the blur is where a clamp or a rounding step would fire and
// it is the moment the typed-0 display is judged; a direct emit helper
// bypasses the control entirely.
async function typeSeconds(text: string) {
  const innerInput = findSecondsInput().find('input')
  await innerInput.trigger('focus')
  await innerInput.setValue(text)
  await innerInput.trigger('blur')
  await nextTick()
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

// The text run's own stream shape: a streamed chunk, then a done frame
// carrying the usage in characters (a text column's figures) and no
// media reference — the shape a text column settles from.
function textDoneBody(): string {
  return `event: chunk\ndata: ${JSON.stringify({ slot: 0, model: 'text-only-model', delta: 'a calico answer' })}\n\n` +
    `event: done\ndata: ${JSON.stringify({
      slot: 0,
      model: 'text-only-model',
      status: 200,
      request_id: 'req-text-0',
      usage: { input_tokens: 3, output_tokens: 9, characters: 15 },
      cost_micros: 40,
      cost_known: true,
      duration_ms: 120,
    })}\n\n`
}

function stubRunFetch(body: string = videoDoneBody()): ReturnType<typeof vi.fn> {
  const fetchMock = vi.fn(() =>
    Promise.resolve(
      new Response(new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(new TextEncoder().encode(body))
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
async function driveVideoBench(locale: 'en' | 'zh-CN' = 'en') {
  await mountPage(locale)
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
    await typeSeconds('20')
    const payload = await sendOnce(fetchMock)
    expect(payload.params.seconds).toBe(20)
  })

  it('a decimal that ends in a zero settles when the field is left', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    // While it is being typed, "20.0" is held back as unfinished (the
    // control waits for the number to be complete); leaving the field is
    // what commits it and respells the box — so this case only holds
    // when the typed cases really leave the field.
    await typeSeconds('20.0')
    expect(findSecondsInput().props('value'), 'the settled decimal commits its value').toBe(20)
    expect((findSecondsInput().find('input').element as HTMLInputElement).value, 'the box settles on the plain spelling once the field is left').toBe('20')
    const payload = await sendOnce(fetchMock)
    expect(payload.params.seconds).toBe(20)
  })

  it('a duration typed while the field still has focus rides the run', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    const innerInput = findSecondsInput().find('input')
    await innerInput.trigger('focus')
    await innerInput.setValue('20')
    // No blur in between: the text commits as it is typed, so the run
    // carries what the box shows — the send gate must never read a
    // value from before the typing, wherever a click leaves the focus.
    expect(findSecondsInput().props('value'), 'the typed text is committed while typing').toBe(20)
    const payload = await sendOnce(fetchMock)
    expect(payload.params.seconds, 'the run carries the duration still in the box').toBe(20)
  })

  it('an out-of-range duration typed while the field still has focus is refused before the wire', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    const innerInput = findSecondsInput().find('input')
    await innerInput.trigger('focus')
    await innerInput.setValue('31')
    const columnsBefore = wrapper!.findAll('article.pg-column').length
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the out-of-range run never opened, focused field or not').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
    expectIdleRunControls(columnsBefore)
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
    // Three decimals: a precision of 0, 1 or 2 on the field would each
    // rewrite this value somewhere else.
    await typeSeconds('4.567')
    expect(findSecondsInput().props('value'), 'the field must keep 4.567 as typed, neither rounded nor cut').toBe(4.567)
    expect((findSecondsInput().find('input').element as HTMLInputElement).value, 'the box keeps showing 4.567 as typed').toBe('4.567')
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the fractional run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
  })

  it("the control's own respelling keeps the number: 04 reads 4 and 1e2 reads 100", async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    // The field respells what was typed its own way — a leading 0 drops,
    // an exponent is written out. The number these two spellings name
    // does not change, and the send gate judges that number, not the
    // spelling.
    await typeSeconds('04')
    expect(findSecondsInput().props('value'), 'a leading 0 is spelling, not another number').toBe(4)
    expect((findSecondsInput().find('input').element as HTMLInputElement).value).toBe('4')
    await typeSeconds('1e2')
    expect(findSecondsInput().props('value'), 'an exponent is spelling for the number it names').toBe(100)
    expect((findSecondsInput().find('input').element as HTMLInputElement).value).toBe('100')
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, '100 seconds is out of range whatever spelling produced it').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
  })

  it('a duration of 31 is refused before the wire with the explained warning, no request', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSecondsInput().vm.$emit('update:value', 31)
    await nextTick()
    const columnsBefore = wrapper!.findAll('article.pg-column').length
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the out-of-range run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
    expectIdleRunControls(columnsBefore)
    // The refusal is not a wedge: a legal value runs normally afterwards.
    findSecondsInput().vm.$emit('update:value', 20)
    await nextTick()
    await sendButton().trigger('click')
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
  })

  it('a typed 31 survives the field unclamped and is refused at send with the field still showing 31', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    await typeSeconds('31')
    expect(findSecondsInput().props('value'), 'the field must not clamp 31 down to 30').toBe(31)
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the out-of-range run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
    expect((findSecondsInput().find('input').element as HTMLInputElement).value, 'the field keeps showing what was typed').toBe('31')
  })

  it('a typed 0 stays visible in the field after the blur and is refused at send', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    await typeSeconds('0')
    // A typed 0 must still read as 0 once the field is left. The
    // library's blur path first writes an empty string into the box
    // (String(value || '')), and an empty-looking box means the
    // dialect's default stays in force — while a 0 ask is an
    // out-of-range ask that must meet its warning, not impersonate a
    // cleared field.
    expect((findSecondsInput().find('input').element as HTMLInputElement).value, 'the box keeps showing the typed 0 after the blur').toBe('0')
    expect(findSecondsInput().props('value'), 'the component value is the typed 0').toBe(0)
    const columnsBefore = wrapper!.findAll('article.pg-column').length
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the zero run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
    expectIdleRunControls(columnsBefore)
  })

  it('a typed -1 survives the field unclamped and is refused at send with the field still showing -1', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    await typeSeconds('-1')
    // The lower bound is unclamped like the upper one: a min on the field
    // would silently rewrite -1 into the range floor and let the run
    // through — the ask must meet its warning instead.
    expect(findSecondsInput().props('value'), 'the field must not raise -1 up into the range').toBe(-1)
    expect((findSecondsInput().find('input').element as HTMLInputElement).value, 'the field keeps showing the typed -1').toBe('-1')
    const columnsBefore = wrapper!.findAll('article.pg-column').length
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the below-range run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSecondsInvalid)
    expectIdleRunControls(columnsBefore)
  })

  it('after a finished run, an out-of-range re-run is refused and the finished result stays put', async () => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    await sendOnce(fetchMock)
    // Settle the first run: the button flips to resend only once the run
    // has ended with columns on screen.
    await vi.waitFor(() => expect(sendButton().text()).toBe(copy.en.resend))
    expect(wrapper!.findAll('article.pg-column').length, 'the first run settled into one column').toBe(1)
    expect(wrapper!.findAll('[data-testid="pg-video-card"]').length, 'the finished clip is on screen').toBe(1)
    await typeSeconds('31')
    expect(findSecondsInput().props('value'), 'the re-run ask is out of range').toBe(31)
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the refused re-run never opened a second request').toHaveBeenCalledTimes(1)
    expect(wrapper!.find('[data-testid="pg-stop"]').exists(), 'the refused re-run must not enter the running state').toBe(false)
    expect(sendButton().text(), 'the refused re-run keeps the button on resend').toBe(copy.en.resend)
    expect(wrapper!.findAll('article.pg-column').length, 'the refusal leaves the finished column set untouched').toBe(1)
    expect(wrapper!.findAll('[data-testid="pg-video-card"]').length, 'the finished result stays untouched').toBe(1)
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
    const columnsBefore = wrapper!.findAll('article.pg-column').length
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the ill-spelled run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSizeInvalid)
    expectIdleRunControls(columnsBefore)
    // The refusal is not a wedge: a legal spelling runs normally after.
    findCustomSizeInput().vm.$emit('update:value', '1280x720')
    await nextTick()
    await sendButton().trigger('click')
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
  })

  it.each(['', '   '])('a Custom spelling left %j (empty or blank only) is blocked before the wire with the explained warning', async (spelling) => {
    const fetchMock = stubRunFetch()
    await driveVideoBench()
    findSelect('pg-video-size').vm.$emit('update:value', 'custom')
    await nextTick()
    findCustomSizeInput().vm.$emit('update:value', spelling)
    await nextTick()
    const columnsBefore = wrapper!.findAll('article.pg-column').length
    await sendButton().trigger('click')
    await nextTick()
    expect(fetchMock, 'the empty-spelling run never opened').not.toHaveBeenCalled()
    expect(document.body.textContent ?? '').toContain(copy.en.videoSizeInvalid)
    expectIdleRunControls(columnsBefore)
    // The refusal is not a wedge: a legal spelling runs normally after.
    findCustomSizeInput().vm.$emit('update:value', '1280x720')
    await nextTick()
    await sendButton().trigger('click')
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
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

describe('PlaygroundPage video controls: locale, presence, scoping', () => {
  it('the Custom branch reads in the active locale: the option label and the free input placeholder', async () => {
    await driveVideoBench('zh-CN')
    const options = findSelect('pg-video-size').props('options')!
    expect(options[10].value).toBe('custom')
    expect(options[10].label, 'the Custom option reads in Chinese').toBe('\u81ea\u5b9a\u4e49')
    findSelect('pg-video-size').vm.$emit('update:value', 'custom')
    await nextTick()
    expect(findCustomSizeInput().props('placeholder'), 'the placeholder reads in Chinese').toBe(
      '\u5bbdx\u9ad8\uff0c\u5982 1280x720',
    )
  })

  it('a picked size keeps its value across a locale switch while the Custom label follows the locale', async () => {
    await driveVideoBench('en')
    findSelect('pg-video-size').vm.$emit('update:value', '1280x720')
    await nextTick()
    expect(findSelect('pg-video-size').props('value')).toBe('1280x720')
    expect(findSelect('pg-video-size').props('options')![10].label).toBe(copy.en.videoSizeCustom)
    i18n!.global.locale.value = 'zh-CN'
    await nextTick()
    expect(findSelect('pg-video-size').props('options')![10].label, 'the Custom option follows the locale').toBe(
      '\u81ea\u5b9a\u4e49',
    )
    expect(findSelect('pg-video-size').props('value'), 'the picked preset outlives the switch').toBe('1280x720')
  })

  it('the Custom branch free input exists only while Custom is picked', async () => {
    await driveVideoBench()
    expect(wrapper!.find('[data-testid="pg-video-size-custom"]').exists(), 'no custom input with the dropdown empty').toBe(false)
    findSelect('pg-video-size').vm.$emit('update:value', '1920x1080')
    await nextTick()
    expect(wrapper!.find('[data-testid="pg-video-size-custom"]').exists(), 'no custom input while a preset is picked').toBe(false)
    findSelect('pg-video-size').vm.$emit('update:value', 'custom')
    await nextTick()
    expect(wrapper!.find('[data-testid="pg-video-size-custom"]').exists(), 'the custom input unpacks under Custom').toBe(true)
  })

  it('a stale out-of-range duration and an ill-spelled custom size only gate video runs, never text runs', async () => {
    // The text run's own stream shape answers (a text-shaped done, not the
    // video one), so the column settles as text on screen as well.
    const fetchMock = stubRunFetch(textDoneBody())
    await driveVideoBench()
    await typeSeconds('31')
    // An ill-spelled custom size (capital X) joins the stale duration on
    // the video bench — neither axis may gate the other modality.
    findSelect('pg-video-size').vm.$emit('update:value', 'custom')
    await nextTick()
    findCustomSizeInput().vm.$emit('update:value', '1280X720')
    await nextTick()
    // Back to the text bench: the tab switch empties the selection, so a
    // text-capable model is picked afresh — the only sendable combination.
    wrapper!.findAllComponents(NTabs)[0].vm.$emit('update:value', 'text')
    await nextTick()
    modelsSelect().vm.$emit('update:value', ['text-only-model'])
    await nextTick()
    await sendButton().trigger('click')
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    const payload = JSON.parse((fetchMock.mock.calls[0][1] as RequestInit).body as string) as { modality: string }
    expect(payload.modality, 'the run that went out is a text run').toBe('text')
    // The text column renders its streamed text, not a video card.
    await vi.waitFor(() => expect(wrapper!.find('[data-testid="pg-column-output"]').exists()).toBe(true))
    expect(wrapper!.find('[data-testid="pg-column-output"]').text(), 'the streamed text is on screen').toBe('a calico answer')
    expect(wrapper!.find('[data-testid="pg-video-card"]').exists(), 'a text column must not render a video card').toBe(false)
  })
})
