# Changelog

English · [简体中文](CHANGELOG_zh.md)

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.3.2] - 2026-12-11

**Upgrading:** this release runs no database migrations. Two behaviors
to know before upgrading. An extension now reserves the full bound its
page bills — the source film beside the capped output — where it
reserved the output alone, so a key near its budget may refuse an
extension the old reservation let through. And every stored price table
prices exactly as it did until the optional input-video column is
filled in; that column is a rung the vendor's own table bills
video-carrying requests on, not a price change by itself.

### Changed

- A video tier may declare an optional input-video price, per side: a
  request that carries reference videos, or extends an earlier film,
  prices its reservation and its bill on that column — the vendor's own
  table bills those requests on a column of their own — and a tier
  without one keeps its base price, so every stored table prices exactly
  as it did. The served-model reprice crosses models on the same column.
- A JSON create body may spell `seconds` and `seed` as their decimal
  strings — `"8"` reads the same as `8` — matching the answer's own
  string spelling of seconds; a fractional digit, a float, or any other
  shape stays the 400 it always was. The multipart path already read
  strings, and unknown fields stay ignored.
- A submit answer carries its job's own creation second: the `created_at`
  of the create and extension answers is the moment the row was minted,
  where it rendered Go's zero-time placeholder (-62135596800); the poll,
  cancel, and callback answers never changed.
- Extension jobs reserve the bound their pages bill: an extension's
  reservation now prices the source's observed seconds beside the capped
  output it renders (the extension pages bill the input film and the
  output film together), where it priced the output alone — a long source
  could settle for roughly twice its reservation before. Settlement still
  lands on what the upstream observes.
- The wan 2.7 video pair joins the seed rows: both of the pair's API
  references list `seed` — 0 to 2147483647, no -1 pick on their pages;
  wan 3.0 keeps its sentinel — beside the watermark and the negative
  prompt, and the readme table marks both rows.
- The Seedance 2.0 family (`doubao-seedance-2-0`, `-fast`, `-mini`)
  joins the smart-duration rows: their page's duration rules admit -1
  beside [4, 15], reserving at the row's fifteen seconds and settling on
  the observed length like the rest of the family.

## [0.3.1] - 2026-12-10

**Upgrading:** callers that rely on `MiniMax-H3` for 480P output get a 400
from this build on when no other route can serve the model — the tier is
refused at the gateway. The way out is the first entry under Changed.

Two more things to know before upgrading. A `seconds` of `-1` — refused
locally with a 400 until now — is legal vocabulary from this build on: the
rows whose documentation offers it (wan 3.0 video, Seedance 2.5) accept it
as a smart duration, reserving at the row's largest seconds and settling on
the observed length; every other model refuses it per candidate. And
MiniMax tasks that carry reference videos settle by the vendor's own
input-plus-output total rather than the output seconds alone, with an added
per-image charge for input images past the free quota — the Changed entry
below carries the numbers. The release also runs five database migrations
(00061–00065) on first start, SQLite and PostgreSQL alike. Video tasks
gain seven columns: where a task came from, the model the upstream says
served it, and the display suffix of the credential a probe submitted
with (00061, which also makes a task's key optional); the fallback
annotation, set when the served model had no usable price and the
submit-time snapshot price stood (00062); the input-image count a task
settled with (00063); the task's callback URL (00064); and the id of the
source an extension extends (00065).

### Added

- The Kling 4.0 video models are served: `kling-4.0` takes 3–30 second
  clips at the 720P, 1080P and 4K tiers, and `kling-4.0-flash` takes
  3–20 second clips at the 720P tier only — six text-to-video aspects each
  (21:9, 16:9, 9:16, 4:3, 3:4, 1:1), with a first-frame image optional.
  Neither name was routable before: it was not among the Kling video models
  the gateway recognized, so a mapping under it could not pass verification.

- Two MiniMax H3 siblings are served: `MiniMax-H3-Highspeed` and
  `MiniMax-H3-Lite`, each taking 4–15 second clips at the 480P and 720P
  tiers (720P renders as 768P). Neither name was routable before, for
  the same reason: it was not among the MiniMax video models the
  gateway recognized.

- Video probes land as recorded, billed jobs: every accepted probe render —
  the probe a candidate mapping runs when you save it, key verification, the
  background auto-recovery loop — writes the same task row a routed caller's
  submit writes (source `probe`, the submitting credential's display suffix,
  the probe's own resolution and duration as the pricing axes), the
  background sweep settles it when the upstream finishes the render, and no
  key's budget ever moves. A probe of a stored candidate prices its row on
  that candidate's purchase side, at the tier the resolution word names —
  a vendor's own spelling of a tier included, so a MiniMax probe ask for 768P
  prices the 720P rung. The probes themselves are also tuned to the cheapest
  legal ask per model: the Ark probe asks 480p (was 720p), and DashScope's
  wan families ask 480P for 2 seconds (`wan3.0`) and 720P for 2 seconds
  (`wan2.7`) instead of one flat 720P, 4-second ask.

- Video requests carry media in named slots: `first_frame` and `last_frame`
  each take one image, `middle_frames` an ordered list of images, and
  `reference_images`, `reference_videos` and `reference_audios` lists of
  their own kind — each slot takes a URL in JSON or a same-named file part
  in multipart, and the long-standing `input_reference` stays as the
  compatible alias of `first_frame`. Each model accepts only what its own
  documentation lists, judged per candidate like the existing range gates:
  a slot a model does not document, or a count past its documented cap,
  skips that candidate; a model with no documented range refuses the new
  slots outright instead of forwarding them blind, while a request carrying
  none of the new vocabulary behaves exactly as before. First and last
  frames refuse to share a submit with reference media on wan 3.0, Seedance
  and MiniMax; `kling-4.0` counts first, middle and last frames together
  against one budget of ten images; the Seedance 2.0 rows take reference
  audios only beside a reference image or video; and a request carrying any
  visual media slot states no aspect setting, the media deciding the
  framing as a first-frame request always has.

- Video requests carry explicit generation parameters: `watermark` turns
  the vendor watermark on (Ark and DashScope get `watermark: true`, Kling
  `options.watermark_info.enabled`, MiniMax `aigc_watermark`);
  `generate_audio` turns generated audio off on the rows that document the
  toggle (wan 3.0, the Ark Seedance rows, MiniMax); `seed` (-1 or 0 to
  2147483647) rides on wan 3.0 only; `negative_prompt` on the wan 2.7 pair
  only; `hdr` asks for HDR output on `kling-4.0`, at its 1080P and 4K tiers
  only. A knob left out — or set to its default — produces the request the
  gateway always sent; only a non-default value is judged, and a value a
  model does not document skips the candidate.

- `seconds` accepts `-1` as the smart-duration ask — the clip length left
  to the model — on the rows whose documentation offers it: wan 3.0 video
  and the Seedance 2.5 rows. The in-flight reservation prices the row's
  largest seconds, and settlement lands on the duration actually observed.
  Every other model refuses the sentinel per candidate with a refusal that
  says so.

- Video jobs can be cancelled: `POST /v1/videos/{id}/cancel` stops a queued
  job at its upstream — DashScope cancels a PENDING task, Ark and MiniMax a
  queued one; Kling documents no cancel route and answers 400. The gateway
  always reads the upstream's fresh state before sending the vendor's verb:
  on Ark and MiniMax that verb deletes a finished task's record rather than
  cancelling it, so a job the upstream already finished is never deleted —
  its completion settles as usual and the caller gets 409 naming the state
  that got there first; a job already rendering answers 409 and runs on to
  its ordinary settlement; an upstream that cannot be asked, or one that
  takes the verb but will not confirm the cancellation, answers 409 too and
  the job carries on; a queued job is cancelled at the upstream and
  bills nothing. A job terminal at the gateway answers 400, a foreign or
  unknown id 404 — a miss and a store failure act on nothing and write no
  audit row; every cancel that reaches a verdict leaves one.

- A completed video can be extended: `POST /v1/videos/{id}/extensions` takes
  `{prompt, seconds}` — the segment an integer from 1 to 30, and no `size`:
  the extension keeps the source's — and submits a new job through the
  source task's own candidate. Five checks guard the source: owned by the
  caller, completed, its result link still inside the 24-hour window
  `expires_at` reports, its model row documents an extension channel, and
  its observed length sits inside that channel's source bounds (wan 3.0
  extends sources of up to 15 seconds, wan 2.7 i2v of 2–10 seconds; the
  Seedance rows document no source bound). The new job's duration is the
  source's observed length plus the segment, capped at the model row's
  longest documented clip; `remixed_from_video_id` — null on every row
  until now — names the source, and it bills as a job of its own.

- Video jobs can notify a caller's endpoint: a submit naming `callback_url`
  gets one POST when the job first lands in a terminal state — completed,
  failed, cancelled and expired all notify — its payload the same JSON
  `GET /v1/videos/{id}` answers with. The POST carries three Standard
  Webhooks headers (`webhook-id`, `webhook-timestamp`, and
  `webhook-signature: v1,<base64 HMAC-SHA256>` over
  `{id}.{timestamp}.{raw body}`) signed under the submitting API key
  itself as the secret — nothing platform-minted to store or rotate. The
  delivery is one best-effort attempt, ten seconds, redirects not followed,
  never retried: the GET endpoint stays the way to read a job whatever the
  POST's fate. The target is not screened against private or loopback
  addresses — that boundary is the deployer's to keep — and the delivery
  rides the process's standard HTTP transport, inheriting the
  `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` environment semantics rather
  than the console's outbound-proxy wiring.

### Changed

- A 480P-tier ask on `MiniMax-H3` is refused at the gateway with a 400
  when no other route can serve it; previously the tier was passed through
  to MiniMax as `480P`. The official lineup gives H3 only 768P and 2K
  output, which the gateway's 720P and 1080P tiers map to. **If you rely on
  `MiniMax-H3` for 480P output, upgrading changes your answers to 400s:**
  request the 720P tier instead, or move to `MiniMax-H3-Max`,
  `MiniMax-H3-Highspeed` or `MiniMax-H3-Lite`, which serve 480P.

- A completed Kling task settles by the billable duration its answer
  states (`usage.output_duration`, the figure the 4.0-family usage block
  carries), falling back to the delivered clip's own duration and then to
  the seconds the request asked for. Previously the stated figure was
  never read. Kling 3.0-family answers carry no such field, so their
  settlement is unchanged.

- The video probe for `MiniMax-H3-Highspeed` and `MiniMax-H3-Lite` asks
  for a 480P, 4-second generation — the cheapest legal combination for
  either model. A mapping under either name is verified by this probe, and
  so is a key when the chat probe cannot serve the model.

- A video task nobody polls is still settled: the gateway's background
  sweeper now queries tasks that are due for a poll (at most 50 per round,
  claimed so a client polling the same task never doubles up), settles the
  completions it finds, and back-fills the request row with the settled
  cost. A client that stops polling no longer leaves a delivered render
  unbilled until the 7-day horizon. Expiry is tightened with it: a task
  past its horizon is expired only after a query confirms it still
  non-terminal, so "expired jobs bill nothing" stays true as a verified
  conclusion rather than the default for tasks nobody asked about.

- A completed task whose upstream answer names a different model as the one
  that actually rendered it (`usage.served_model` — the DashScope downgrade
  shape, where a busy prime model is served by its standard sibling) settles
  at that model's own price for the task's tier: the task's charge and the
  request row's cost and pricing snapshot move together. When that model
  prices nothing usable on the same provider, the recorded submission
  snapshot decides and the task row carries a fallback annotation. An
  answer with no served model, or the submitted model's own name, bills
  as before.

- A DashScope (wan) task whose terminal answer reports no duration bills the
  seconds the request asked for — the same fallback the Ark, Kling and
  MiniMax pollers already had, so all four video dialects now share it.
  Answers that do report a duration keep billing at millisecond precision.

- A submit whose price cannot be represented — a unit price beyond the
  largest amount the ledger can hold, with no seconds small enough to
  fit — is refused with a 400 and a plain-language message instead of
  reserving nothing and proceeding; when a healthy alternative exists, the
  overflowing candidate is skipped before the upstream sees anything. The
  settlement side is unchanged.

- Error code 12114 now says one thing: a video model's mapping bills in a
  mode that cannot settle video. A mapping with no price table answers the
  new code 12115. Both carry their console dictionary entries.

- A MiniMax task that carries reference videos settles by the count MiniMax
  itself reports — input plus output seconds (`usage.total_seconds`) —
  instead of the output seconds alone, and every input image past the free
  quota (five per task on `MiniMax-H3`, `MiniMax-H3-Highspeed` and
  `MiniMax-H3-Lite`, two on `MiniMax-H3-Max`) adds the pricing page's
  per-image charge (¥0.20, ¥0.20, ¥0.13 and ¥0.50). Tasks without reference
  media settle exactly as before.

## [0.3.0] - 2026-12-06

**Upgrading:** an enabled mapping on a video model that still bills in the
ordinary chat mode (Per million tokens in the console) is no longer used for
video requests — a video request that only such mappings could serve now
answers the gateway's 400 described under Changed. On a model whose only
output is video, move each such mapping to per-second or per-million-tokens
video billing with a filled-in price table, or disable it; while one stays
enabled, saving the model or any other mapping on it is refused until that
mapping is fixed — with error 12114, which the console shows as a sentence
naming the billing mode the mapping needs rather than as the number. A
model that also outputs text keeps using such a mapping for chat. Before
rolling back to a build that predates the mode, disable `video_token`
mappings first: an older gateway uses them for video as ordinary
per-million-tokens candidates and books a known zero cost.

### Added

- Video billing by million tokens, a new mode a video mapping can declare
  (`video_token`). Its price table prices each resolution tier per million
  tokens, and settlement multiplies the token count the upstream reports for
  the finished task by that tier's price — the way the Volcengine Ark
  Seedance models actually bill, with the query answer carrying the count.
  Only a successfully generated video bills; failed, cancelled, and expired
  tasks still bill nothing. A key's budget reserves every in-flight task's
  priced bound, and a token-billed task's reserve is an upper bound: the
  tier's largest frame in pixels, times the clip length at 24 frames a
  second, divided by 1024 as Volcengine estimates tokens, priced at the
  tier's rate and raised by a tenth, so it covers every aspect ratio the tier
  can render. The actual charge is usually lower, and a spend past the
  reserve is billed as observed rather than clipped — a key can finish a
  task slightly over its budget.

- The Playground's video panel follows the wider request vocabulary: seconds
  accepts 1–30, and size offers common presets per resolution tier plus a
  custom `WIDTHxHEIGHT` entry.

- The embedded price-catalog seed re-syncs from the 2026-12-05 live
  catalog: one listing arrived, minimax-m4; nothing was retired or
  repriced.

### Changed

- The request vocabulary of `POST /v1/videos` is wider. `seconds` takes any
  integer from 1 to 30 (an omitted or zero value still means the 4-second
  default; the API previously took only 4, 8, and 12), and `size` takes any
  `WIDTHxHEIGHT` — a lower-case `x` between two integers from 1 to 99999,
  written without leading zeros (previously four fixed sizes; the default
  `720x1280` is unchanged). A size prices at the resolution tier its total
  pixel area sits nearest to, clamped at both ends: under 665,760 pixels
  lands on 480P, below 1,497,600 on 720P, below 5,184,000 on 1080P, and from
  5,184,000 up on 4K — so the 480P and 4K tiers are reachable end to end.

- A video request for which every candidate the router reaches is refused at
  the gateway's own gates — the upstream speaks none of the gateway's video
  dialects or the model is not one it serves, the mapping bills some other
  quantity, the request's reference image does not match what the model
  generates from, or the requested tier or clip length sits outside the
  model's documented range — with no submit sent upstream, now answers 400
  with the error code `no_route_supports_request` and the last refusal as
  its reason. The exhausted chain used to answer 502
  `all_candidates_failed`, an upstream-failure shape that sent callers to
  debug providers that never took part. The MiniMax-H3-Max four-second
  refusal names the model as configured
  (`MiniMax-H3-Max generates 5 to 15 second clips…`).

- MiniMax-H3-Max no longer silently downgrades a 1080P-tier ask to 768P: the
  mapping is skipped — a 4K-tier ask, which the wider vocabulary now allows,
  is skipped the same way — and a model with no other route gets the 400 above.

- The wan 2.7 models' reference-image requirements are judged before submit:
  `wan2.7-i2v`, which generates from a first frame, is skipped for a request
  without a reference image, and `wan2.7-t2v`, which generates from text
  only, is skipped for one that carries a reference. Both used to be
  submitted and refused by the upstream.

- On a model whose only output is video, every path that leaves a mapping
  enabled — saving it enabled, the enable switch, the automatic enable after
  a first-passing retest, and the auto-enable an import may have armed —
  requires the mapping to bill per second or per million tokens of video
  and to carry a price table.

- While a model whose only output is video still carries an enabled mapping
  billed in the ordinary chat mode, saving the model or any other mapping on
  it is refused with error 12114 until that mapping is switched to a
  video billing mode or disabled.

- Enabled mappings that still bill in the ordinary chat mode are no longer
  used for video requests on a video model: a video request that only such
  mappings could serve answers the 400 above instead of being submitted and
  booked as a known zero cost. On a model that also outputs text, the same
  mapping keeps serving chat.

- The console follows the new mode. The mapping editor offers it in the
  billing-mode dropdown, selectable only on Volcengine Ark, and pre-selects
  a new mapping's mode from the upstream when the model outputs video — per
  million tokens on Ark, per second on DashScope, Kling and MiniMax, and the
  chat mode elsewhere; the tier is picked from a dropdown, and the price
  boxes are cleared whenever the billing unit changes. On a model whose only
  output is video, a mapping that cannot be enabled under the rule above is
  greyed out with a note naming the billing mode it needs.

- Model import offers video as an output modality and derives the billing
  mode for a video-only model from its upstream: per million tokens on
  Volcengine Ark, per second on DashScope, Kling and MiniMax; other
  upstreams keep the ordinary chat mode as before. A row priced by tier
  arrives with an empty price table and waits to be priced and enabled by
  hand, and the import dialog greys out its token price boxes and marks it
  as priced by resolution tier.

- Video price tables accept only the four tier names — `480P`, `720P`,
  `1080P`, `4K` — plus the catch-all tier the console lists as Generic, and
  tier names match case-insensitively. Previously any name could be saved,
  and names matched case-sensitively.

- The per-million-tokens video mode can only be saved on Volcengine Ark
  upstreams — the dialect whose query answers report token usage — and
  switching a mapping between per-second and per-million-tokens billing
  requires re-entering its price table, so a per-second number is never
  reinterpreted as a per-million-tokens one.

- Kling video tasks bill on the observed duration at millisecond precision;
  the observed duration used to be rounded to whole seconds before pricing.

- A video row in the request log reads its unit price from the task's pricing
  snapshot instead of back-deriving it from cost and seconds: a per-second row
  shows `CNY/s`, a token-billed row keeps its token breakdown with
  `CNY/M tokens` underneath, and a row with no readable snapshot shows an
  em-dash rather than a derived price. The detail page gains a Video unit
  price field reading the same snapshot, and an observed duration with a
  fractional second shows as `5.5 s`.

- The budget check before submission counts only the candidates that pass
  the same billing-mode and range gates as routing. An over-budget request
  is refused with 429 before anything reaches an upstream even when a
  cheaper candidate those gates would have skipped sits on the same model,
  and a request that no candidate can serve is left to answer the 400 above
  instead of being refused with 429 for reserves those
  candidates would never hold.

- Ark submits no longer carry the `camera_fixed` field.

### Fixed

- The audit rows a request leaves behind can no longer come apart on a busy
  machine. The recorder wrote the summary row, the body row, and the agent-turn
  rows under one shared five-second deadline; on a box slow enough — the public
  CI's Windows runner, where single SQLite statements run a hundred times
  slower than on Linux — that deadline could land between two writes,
  committing the summary and silently dropping the body (the write is
  best-effort, and a test process logs to a nop logger, so nothing showed
  anywhere but a "no body row" test failure). Each persistence write now
  carries its own fresh deadline, derived detached from the caller's
  cancellation and from every budget already spent, and the recorder pass's
  outer bound became a per-recorder runaway net sized never to bind a healthy
  write.

- Wan 3.0 video tasks complete. The model reports its usage duration as a
  decimal (`5.0`), which the completion parser refused — a task froze in
  processing until it expired. Durations now parse as integers or decimals,
  and a usage field that fails to parse no longer holds a completed task
  hostage: the task completes and delivers its clip, with
  the cost recorded as unknown.

- A video task that completes without a price — no tier matched, or no tier
  configured — or without observable usage records its cost as
  unknown instead of a known zero.

- A MiniMax task whose completion reports neither `output_seconds` nor a
  `duration` echo bills at the requested seconds; it used to be booked as zero
  seconds and a known zero cost.

## [0.2.9] - 2026-10-27

### Added

- The models management page now carries the full pricing surface. A
  price column summarizes each model row — the lowest priced input
  across its provider mappings ("from" it; an explicitly free candidate
  counts as 0) plus an unpriced count badge when mappings still carry no
  price (image and video candidates always carry tier prices and never
  count; with no priced token candidate only the unpriced tag shows) —
  and a filter switch narrows the list to models with unpriced
  candidates. Expanding a row turns it into the comparison surface: the
  model's candidates sort by their billing primary price (token rows by
  input price, audio rows by character price, image and video rows by
  upstream name, unpriced rows sinking) with the cheapest one tagged,
  and each row edits through the same candidate editor the mapping
  tables use. Bulk adjustment runs on a transactional server endpoint:
  tick models (everything visible under the active filter, across
  pages), scale by a factor or reset to suggested prices (recorded
  history first, the price catalog second — a row never suggests from
  itself), preview every before/after in a dry run that changes no
  prices, then apply in one audited transaction that advances the
  price-updated timestamps only where prices really changed and
  re-derives the declared-pricing flags. Image- and video-billed rows
  sit out bulk adjustment and are skipped with a reason. Admin-only;
  bulk controls are desktop-side.

- The bulk-import dialog is rebuilt as a two-pane master-detail form.
  The left pane lists the upstream catalogue as selectable rows —
  checkbox, upstream id in mono, output-modality chips, a
  configured/unconfigured status dot, and a price-suggestion badge —
  under a toolbar with select-all, a name filter, and the selected
  count; the right pane is the selected row's detail form (public
  name, capability declarations, price group), and edits land straight
  on the row so the list mirrors them live. Rows now carry
  declarations: the output axes (text / image / audio — audio
  exclusive, video not importable, an undeclared row defaults to
  text) and the input axes (undeclared stays off the wire and is never
  read as text-only); a public model name (empty publishes the
  upstream id verbatim; a row whose mapping already exists carries the
  stored public name, which is what its requeue submission addresses);
  and the model-level capability set — context length, max output,
  recommended temperature, and the tools/reasoning tri-states — every
  slot tri-state by absence, an undeclared slot simply omitted. An
  audio row swaps the token slots for a single per-character price.
  Only the six capability fields light a row's configured marker: the
  public name and output axes never count, both having fully
  default-shaped answers. A mapping still waiting on a probe verdict
  stays selectable — re-submitting it is how probes lost to a restart
  get requeued, since the probe queue is not durable.

- A standalone pre-import probe answers, before anything is stored,
  whether an upstream model name works on a provider and what it is
  good at. The endpoint writes nothing — no model row, no candidate,
  no mapping — resolves the provider's highest-priority usable key,
  rides the provider's proxy stance, and picks its endpoint family
  from the declared output modalities (audio decided first, then
  video-alone, then image-only, defaulting to chat). For a
  chat-shaped model whose basic probe passed, one extra image-input
  request answers the vision question under a whitelist: a completion
  means yes; a model-not-found or request-shape rejection means no;
  auth, quota, rate-limit, and 5xx answers describe the provider's
  health, not the model's capability, and stay unclaimed; a timeout
  means no verdict was obtained. A provider whose keys are all
  unusable renders the same way an upstream-refused probe does — an
  answered request carrying a failed report with the reason. In the
  dialog, the footer's Probe button fires it for the selected row and
  renders a verdict bar (one ✓/✗/?/— per probe); a confirmed
  capability fills the row's undeclared slot, badged "probe
  suggested" — a declared slot is never overwritten, the kept-hint
  says so instead. "Probe selected" runs the same probe over every
  checked, non-added row through a three-slot worker pool with the
  same backfill; the pool caps its failure toasts and stands down
  entirely once a probe hits a lapsed session, so surviving workers
  stop firing into the redirect.

- Candidates now record two derived facts: whether their primary price
  slots were declared at the last write, and whether the background
  probe queue still owes them a probe. Stored zeros cannot tell an
  unpriced row from an explicitly free one, so the candidate
  create/edit API moved to an absent-field contract — an absent price
  field means unpriced, a submitted 0 means free. An unpriced import
  row is probed but never auto-enabled, and the migration disarms the
  auto-enable promise on existing armed candidates without declared
  prices (image- and video-billed rows, which always carry tier
  prices, are exempt). Only a save that actually touches a price
  declaration re-derives the flag, so unrelated edits can neither
  flip it nor launder it. The unpriced badge renders from this state
  with tier-aware display.

- The request log's usage cell renders speech rows in their own
  billing unit: a per-character synthesis now shows its delivered
  character count, alongside the per-image and per-second forms.

- The embedded price-catalog seed re-syncs from the 2026-10-23 live
  catalog: minimax retired the seven m2-line listings (m2, m2.1,
  m2.1-highspeed, m2.5, m2.5-highspeed, m2.7, m2.7-highspeed),
  dashscope retired the seven qwen3 open-weight listings (8b, 14b,
  30b-a3b, 235b-a22b, both coder sizes, next-80b), and three minimax
  listings arrived (m3.1-flash, h3-regeneration, h3-context-ir).

### Fixed

- The model detail page's mobile header actions had been broken in
  production since the shared-table refactor: the dropdown's import
  was dropped, so Vue silently rendered an unknown element while 36
  resolve warnings flooded every build. The import is restored and
  pinned by a no-unresolved-component test. Alongside it, pages moved
  to route-level lazy imports — the entry chunk drops from 2.5 MB to
  about 70 kB — and a router error handler reloads the page once per
  tab session when a binary upgrade swaps asset hashes under a live
  session, instead of leaving every navigation dead.

- Creating a provider no longer silently carries the preset's
  cross-protocol extras when the base URL is edited. The default
  preset declares the three extras with empty URLs (reuse base_url),
  so editing the URL in place effectively declared all four dialects
  at the edited URL and made a single-dialect upstream's key
  impossible to verify under the all-destination gate. When the base
  URL diverges from the selected preset's, the preset-owned empty-URL
  extras now fall away and the card highlight switches to custom;
  extras with a typed URL survive.

## [0.2.8] - 2026-10-11

### Added

- Every administrative action now leaves an audit trail. Each admin
  write — and the sensitive reads — lands one append-only row: who
  (an identity snapshot that survives logout and deletion), from
  where (source IP, user agent), which request, what action, and a
  detail document run through a dual-layer redaction pipeline
  (field-name blacklist plus value sniffing for sk-/ghp_/AKIA-style
  secrets, JWTs, bcrypt hashes, and credential-bearing URLs) with
  passwords never captured in any form; typed settings saves record
  changed fields only, and login denials and lockouts are explicit
  events of their own. The console page (System Settings group)
  filters across six dimensions, exports CSV (BOM header,
  formula-injection-sanitized cells), and hosts the retention
  setting — 180 days by default, 0 keeps forever — drained by the
  same bounded-sweep machinery as request logs. Provider keys gain a
  last-4 suffix column (startup-backfilled for legacy rows) so lists
  and audit rows can name a key without its plaintext.

- Provider keys can be revealed and copied again, without the console
  ever holding the plaintext. A new reveal endpoint — admin session
  required, rate-limited to ten per minute per admin account and
  answered before any database work when over — returns the plaintext
  exactly once with no-store caching, while the audit trail records
  the action carrying only the key's last-4 suffix. The console's
  copy actions hand the plaintext straight to the clipboard: never a
  ref, never a store, never the DOM.

- Upstream traffic can ride a proxy. A two-level egress
  configuration: a global setting (off / follow the system
  environment / custom URL — http, https, socks5, socks5h, with
  reserved-range targets validated and rejected) plus a per-provider
  override that empties to inherit. The main relay, provider
  probing, and async video polling all resolve through it —
  provider-explicit beats global, probing rides the same path as
  traffic — while update-check and OAuth fetches deliberately stay
  direct. Resolution is dynamic: a config change takes effect within
  30 seconds without a restart (system mode reads the process
  environment, so container env changes need one). Setting changes
  leave an audit row with the URL redacted, and the provider list
  and detail surface a warning glyph whenever a custom proxy is in
  effect. The READMEs gain an Upstream proxy section covering all of
  it.

- A model comparison playground, in the console. Pick one of your
  own API keys and up to four models, write one prompt (a vision
  image can ride along on the text lane), and run them side by side:
  text columns stream live over SSE with per-column cancel, image
  lanes render inline media, audio synthesizes with a voice picker
  and playback, and video submits through the async task bridge with
  stop-and-wait. Each column head settles with its own figures —
  cost (per-image, per-character, or per-second as the modality
  bills), duration, usage. Runs ride the console's session and your
  key ownership — no key material changes hands — and playground
  requests show up in the request log with their own source filter
  and badge. The bench/canvas layout keeps run controls pinned left
  while the equal-split grid folds gracefully down to phones.

- Models can declare what they can do. Five capability fields —
  context length, input modalities, tool support, reasoning support,
  and a recommended temperature — editable in the model dialog (with
  32K/128K/200K/1M context presets), shown on a detail-page card
  marked informational, and mirrored onto the legacy image-input
  switch the vision-fallback path reads. Saves cross-validate the
  declarations where paths meet: an image-output model's enabled
  candidates must carry per-image pricing, a candidate's max output
  may not exceed the declared context window, and temperature stays
  inside [0, 2].

- Those declarations can now be enforced, switch by switch. Six
  system settings (all shipped off) on the General settings page
  gate the wire: a context-limit pre-gate refuses requests whose
  estimated input exceeds the declared window (plus a configurable
  safety margin) with a 413 naming the model and its window; strict
  refusals turn declared-false tools or reasoning into 400s at the
  door — asked once per request, never re-asked across failover
  candidates — each in its protocol's own dialect; the gentler
  reasoning-clear switch strips reasoning configuration per landing
  instead of refusing, so a failover target is cleared like the
  first route; and temperature default/force switches inject or
  override the caller's value from the declared recommendation (a
  Claude body carrying thinking configuration makes the whole policy
  stand down). Every change to the card lands in the audit log with
  a seven-field diff.

- Session replay grows up, replacing the per-request transcript page
  entirely. The tool-session detail now replays the whole session as
  one continuous conversation: an aggregate info bar; one collapsed
  system-prompt group whose per-request prompts fetch on demand, so
  a volatile prompt no longer floods the first screens; real user
  input as the only user-side bubbles; tool calls with highlighted
  arguments and results as cards; injected IDE context split out and
  folded to counts; resent prompts folded; and reasoning collapsed
  inside its reply — every turn signed with model, duration, tokens,
  and failure tag, deep-linkable per turn (#req-…), one hop from the
  full request log. Scale arrived with it: replay turns are derived
  at write time into turn rows (history backfilled at startup,
  cascade-deleted with retention), transcripts page over cursor
  windows under a byte budget, the page lazy-loads older and newer
  blocks with scroll compensation, and API responses compress with
  gzip engine-wide — a 72-request, ~5 MB session renders its first
  screen in ~16 ms.

- The mapping tables gain table manners. The provider-detail and
  model-detail candidate tables are now one shared component with a
  keyword search and a verification-status filter, row actions
  behind the same dropdown menu the models page uses — edit and
  delete on every row, a last-routable-candidate consequence warning
  before delete — and a batch-delete runner capped at three
  concurrent requests that reports partial failures by row.

- The embedded price-catalog seed re-syncs from the live catalog:
  dashscope retired eleven qwen-family listings (qwen-turbo,
  qwen-long, qwen3-max, the coder/math/mt variants), so the shipped
  fallback prices drop the same eleven.

## [0.2.7] - 2026-10-03

### Added

- Requests are traceable end to end. The gateway now parses the W3C
  traceparent header — strictly: version 00, a 32-digit trace-id, a
  16-digit parent-id, 2-digit flags, and any violation yields no
  trace-id at all rather than a partial one — and records it on the
  request log row, reading the same sanitized header snapshot the
  audit view stores so the column and the logged headers can never
  disagree. The logs page gains a Trace ID detail row and an
  exact-match filter (paste a trace-id, get that trace's requests);
  requests without a traceparent stay untracked, and auth-rejected
  audit rows never carry one.

- Request logs can expire on a schedule. A new system setting —
  request-log retention days, 0–3650 with 0 meaning keep forever
  (GET/PUT `/api/admin/system-settings/request-log-retention`) —
  drives a background sweep that deletes expired audit triples (log
  row, stored bodies row, stream file) in bounded batches inside
  transactions, repeating until a round deletes nothing. Keeping N
  days includes day N; shrinking the window drains the backlog over
  successive capped rounds instead of one unbounded purge; the loop
  re-reads the setting every round so a change applies without a
  restart. The shipped default keeps everything.

- Request logs know which agent tool sent them. The gateway
  recognizes the calling client — Claude Code, Codex, and OpenCode
  via their dedicated header families, with a user-agent fallback —
  and persists the tool name and, where a session header carried it,
  the tool's session id onto the row; the three session headers are
  exempt from header redaction so their values stay readable, and
  everything else redacts exactly as before. The logs page gains a
  Client Tool filter threading through the list query and the CSV
  export, and the detail page shows Client Tool and Tool Session ID
  rows when valued — tools outside the known set surface verbatim.
  History converges too: an idempotent startup backfill re-derives
  the tool — and, for Claude Code and Codex rows, the session id
  from the stored request body — onto rows written before the
  columns existed, only ever filling NULLs and leaving
  unattributable rows NULL on purpose.

- A new admin surface groups requests by tool session. The Tool
  Sessions pages (Analytics group) aggregate every recognized
  session: tool, session id, first/last seen, request and success
  counts, token sums, and the known-cost total — flagged when rows
  of unknown cost are folded in — with a client filter and
  server-side pagination. The detail view is a chronological
  timeline (time, model, five-class status, tokens, duration) on a
  waterfall bar whose rows open the conversation transcript;
  newest-first by default on desktop and mobile, one click back to
  chronological for reading top-down.

- Every logged request now has a readable transcript. A standalone
  admin page renders the stored request and response bodies — and,
  when only the stream was captured, the SSE stream merged back into
  messages — as a chat conversation: OpenAI- and Anthropic-shaped
  bodies, mixed content parts, image placeholders, and tool part
  tags. Text flows through a sanitized markdown pipeline (fenced
  code highlighted; script elements, event handlers, `javascript:`
  links, and style tags dropped), giant system-context walls clamp
  into a fading preview with a disclosure row, key facts sit in a
  bordered panel with a one-click copy on the request id, and the
  page lands at the conversation's end — where conversations open.

- System settings move behind one General page. The new admin
  General Settings page hosts the request-log retention form and the
  key auto-recovery form — moved from its sidebar modal, which is
  gone — with the same load-and-save lifecycle, plus a per-browser
  Language card that applies immediately and stays in sync with the
  sidebar language entry.

## [0.2.6] - 2026-09-26

### Added

- Migrations refuse to run without the disk space they need, and
  pre-migration backups stop piling up. Before taking a snapshot the
  migrator rotates prior pre-migration backups down to the newest three
  (pinning the name the new snapshot is about to use), then checks that
  the backup directory's filesystem holds at least 2.5× the database
  file, rounded up — probe failures fail open, an exact fit is allowed,
  a hair under is rejected, and both sizes are spelled out in
  human-readable form. The refusal lands before any snapshot is taken,
  and backup/migration failures are wrapped in a sentinel of their own
  so the exit path can tell a precheck refusal from a broken migration:
  both now exit with a dedicated code (EX_CONFIG, 78) carrying
  per-form operator guidance — the cause line first, recovery steps
  under it — while every other failure keeps exit code 1 and its
  message untouched. A missing backup directory is a silent no-op now,
  since first-time upgrades hit the rotation call. PostgreSQL
  deployments are not subject to the sqlite snapshot math and skip the
  gate.

- The admin "update now" entry refuses early when the upgrade backup
  cannot fit. The same disk precheck guards the handler: sqlite
  deployments first rotate pre-migration backups down to the keep cap,
  then size the upgrade backup against free space and refuse with a
  dedicated error code whose response data carries the required and
  free numbers plus the backup directory; postgres deployments skip
  rotation and precheck entirely, and the download/replace machinery
  stays free of database dependencies.

- The post-update restart wait explains itself. The console's inline
  wait loop is now a state machine: after roughly a minute of silence
  it shows a slow-migration reassurance line instead of counting
  quietly, and at the unchanged five-minute budget it keeps the modal
  open and swaps its body to a diagnostic guide — disk-full and
  failed-migration causes with a journalctl hint — replacing the old
  one-line timeout toast. Reopening the update dialog resets any stale
  timeout state. The 2-second poll pacing and both budgets are
  unchanged; the new strings landed in both English and Chinese.

- The systemd unit templates rate-limit restarts. Both templates
  (system and user scope) gain `StartLimitIntervalSec=300` /
  `StartLimitBurst=5` in the [Unit] section: with `RestartSec=3` the
  default five-in-ten-seconds window can never accumulate, so a
  startup loop — an upgrade whose migration aborts on every boot,
  rewriting the multi-gigabyte backup each round — restarted forever.
  Five starts within five minutes now trip the limit and leave the
  unit in failed state for an operator to clear. `Restart=always` and
  `RestartSec=3` are untouched — the limit bounds a looping unit, not
  a healthy one — and Windows and launchd installs keep their existing
  bounded behavior. All three READMEs document how to retrofit the two
  lines onto installs made before the limit existed (the detection
  grep, the exact edit, and the daemon-reload + reset-failed
  recovery).

## [0.2.5] - 2026-09-24

### Added

- Models can be deleted. `DELETE /api/admin/models/:id` removes the
  model row together with, in one transaction, every provider candidate
  under it (prices and probe history included) and every API-key model
  allowlist entry pointing at it; when the model is the one the
  vision-fallback setting designates, that setting is cleared in the
  same transaction so the feature settles back to off instead of
  dangling. No pre-disable is required, and a model deleted mid-flight
  behaves like a disabled one: in-flight requests finish, new requests
  404. Request history is fully retained under the model's name — logs
  and every per-model report key on `model_name`, not the row id — so
  totals and rows survive the deletion, and recreating the model under
  the same name seamlessly continues that history. (Provider deletion
  renders its retained history namelessly instead; the difference is
  the storage key — provider logs key on the id, model logs on the
  name — not a product stance.) The confirm dialog previews the blast
  radius — provider candidate count (disabled candidates counted too;
  the cascade does not discriminate), the allowlisting API keys by
  name (folding past five into a +N), allow-all keys when present, and
  the request volume of the last 7 days — alongside a fixed note that
  history is retained; no name retyping is asked for. Entries live in
  the model list's row menu and on the detail page; deleting from the
  detail page lands back on the list.

- The analytics model filter reaches deleted history. The dropdown's
  options are now the live model catalog unioned with every model name
  that appears on request logs from the last 90 days (new
  `GET /api/admin/analytics/history-model-names`), so a deleted model
  stays selectable and its history stays reportable without knowing
  the name in advance; a name surviving in both sources merges into a
  single option, same name meaning the same history. The desktop
  dropdown also accepts free-typed entries for names older than the
  window; the mobile bottom-sheet picker does not (accepted gap — the
  merged list itself works on both).

- Provider keys the system itself kicked out of rotation now recover
  on their own. A background loop periodically retests every provider
  key whose management switch is still on but whose verification
  status is failed — the population decisive failures demote (401
  auth, a 429 whose body says the account's quota or billing is
  exhausted) — through the very same single-key retest chain a manual
  "test connection" click runs: every routable destination, media
  fallbacks, the anti-race test CAS, and the committed last-tested
  columns. A passing probe flips verification back to passed, and the
  key immediately re-enters rotation with the gateway's in-memory
  demotion released; the management switch is never touched. Keys an
  admin manually disabled are never probed — the manual verdict is
  final — and keys awaiting re-submitted plaintext or living under a
  disabled provider are skipped. Probes within a round run serially
  with a small gap so a pool of failed keys never bursts the
  upstream, a freshly started instance waits one full interval before
  its first round, and probe outcomes land in the existing
  test-detail columns like any retest. The feature is governed by a
  new system setting — admin sidebar "System → Key auto recovery"
  opens a modal with an enable switch and a probe interval of 1–1440
  whole minutes — shipped enabled with a 30-minute interval, seeded
  by a paired migration so upgrades need no manual step, and applied
  within about a minute of saving without a restart (GET/PUT
  `/api/admin/system-settings/key-auto-recovery`, admin only, with
  the settings family's optimistic-lock conflict on concurrent
  saves).

- The legacy completions endpoint accepts a bare `prompt`. A non-empty
  top-level `prompt` now stands in for `messages` at ingress, and such
  a body is routed verbatim by path — its structural validity is the
  upstream's judgement, not the chat decoder's. On an openai-family
  passthrough the caller's own request path (trailing slash trimmed,
  empty falling back to the canonical one) becomes the egress path, so
  a legacy `/v1/completions` caller reaches the upstream's own
  completions endpoint instead of being retitled into the chat one;
  Gemini and cross-protocol egress keep the encoder's canonical path.

### Fixed

- Partial candidate edits no longer wipe the fields they omit. A
  `PATCH /api/admin/models/:id/candidates/:candidateId` body mentioning
  only some fields used to treat every omitted scalar as a zero value:
  a price-only edit silently renamed the upstream target to the model's
  public name (knocking the candidate out of routing when the next probe
  404'd), and a rename-only edit zeroed the prices. The four scalar
  fields (`provider_model_name`, `input_price`, `output_price`,
  `max_output`) now follow the same nil-means-leave-alone convention the
  status and billing fields already had: absent keeps what is stored,
  present replaces. A present empty `provider_model_name` keeps its
  documented meaning ("mirror the model's public name"). Cache prices
  keep their existing full-record semantics (absent clears - the form's
  clear operation relies on it), and the console form, which posts the
  whole record, is unaffected.

- An unrecognized action on the native Gemini route now answers 404. The
  route matches any `{model}:{action}` segment, so a typo'd method name
  used to fall through to the OpenAI protocol default — an unauthenticated
  probe got "missing API key" (indistinguishable from a real auth problem)
  and a valid key got a chat-shaped reply from a gemini URL. Unknown
  actions now receive the same `route_not_found` 404 envelope the gateway
  gives unrouted paths — and the /v1beta surface admits `x-goog-api-key`
  / `?key=` credentials even when the action segment is unrecognized,
  so a typo'd action under a valid key gets that 404 instead of a
  misleading 401 (Bearer / X-Api-Key semantics unchanged). The two
  known actions (`:generateContent`, `:streamGenerateContent`) and the
  auth-before-routing order are unchanged.

- wan2.2 video submits no longer send a duration. DashScope rejects the
  parameter on the wan2.2 family ("duration customization is not
  supported") and only after the task id came back, so a submit looked
  successful while generation silently failed. The encoder now leaves
  the parameter off for wan2.2 models (case-insensitive prefix match);
  every other family keeps the knob. The gateway's seconds field still
  drives budget precheck and task snapshots — only the wire parameter
  is dropped.

- Test-and-create candidates keep the billing the admin picked. The
  test-and-create path used to drop the billing declaration on the
  floor: BillingMode, the image/video pricing tiers, and the audio unit
  price never reached the insert, so the mapping silently landed on
  per-token defaults. The declaration now forwards into creation and
  resolves through the same validation the plain create path uses — an
  invalid declaration is rejected with 400 before any row lands, and a
  valid one lands exactly as configured.

- Validation failures explain themselves. Binding errors now name the
  field by its JSON wire name instead of the Go identifier — a caller
  that misnames a field sees the exact spelling the API expects — a
  `oneof` failure spells out the allowed values instead of the bare
  tag, and multiple failures are all reported where only the first used
  to surface. The oauth-provider configuration rejection (10015)
  likewise enumerates which checks failed — required-field blanks,
  non-absolute endpoints, malformed `extra_authorize_params` (or a
  reserved key), an invalid `userinfo_token_header` — instead of a
  bare verdict.

- The compress detector recognizes indented go sub-test results. One of
  the anchors voting "this is build output" matched `---
  PASS/FAIL/SKIP:` lines at column zero only, so a go test log whose
  sub-test result lines carry their indentation no longer counted and
  the document could be compressed as prose. The anchor now tolerates
  leading whitespace, like the anchors around it.

- The mobile hamburger names itself, and breakpoint flips no longer
  strand modal masks. The hamburger's aria-label read the first nav
  item's label ("Overview") instead of naming the button; it now reads
  "Menu" in both locales. And the layout's language picker — the only
  layer that swaps implementation between breakpoints (a modal on
  desktop, a bottom sheet on mobile) — closed itself only when leaving
  the mobile branch, so resizing mobile → desktop left an orphan modal
  mask intercepting every click; both directions of the flip now close
  the open layers.

## [0.2.4] - 2026-09-11

### Added

- Observed rate limits. When an upstream rejects with a 429, the gateway
  now parses what that response says about the key's own limits —
  OpenAI-style and Anthropic-style rate-limit headers, and Gemini's
  RetryInfo/QuotaFailure error body — and remembers them per key
  (requests and tokens meters) in a new admin page (the Rate Limits
  entry under the Models group). The remembered ceiling only ever moves
  down, so one malformed response cannot raise it; deleting a row resets
  it to be learned again. The same evidence makes the bench
  window-aware: a reset header naming a window beyond the ten-minute
  Retry-After clamp benches the key through that window instead of
  re-firing into a daily wall every ten minutes (capped at 24h; a lone
  Retry-After keeps the standing clamp), and Gemini's structured
  retryDelay lengthens the same verdict's bench once the body is read.
  A quota-flavored 429 still takes the key out for the persistent retest
  path.

- Paired pick-before-export for the CC-Switch hand-off. Both export
  entries used to fire the deep link with half the information guessed or
  missing — the models page exported a profile with no credential, and
  the API-keys page auto-picked a model from gateway discovery. Both now
  open a shared dialog that fixes the half you clicked from and asks for
  the other: the models page lists only your OWN active keys whose routing
  scope covers that model (options show the key remark, or the prefix when
  there is none; models that are management-disabled hide the entry
  entirely since no key can route to them), while the API-keys page lists
  the models the key can actually route to — gateway discovery authed with
  that key, annotated with admin-catalog availability, falling back to the
  catalog-scoped list or manual entry (empty allowed) when discovery
  flakes, with an in-modal retry rather than a silent downgrade. The
  dialog opens before any data arrives, prefetches everything during
  selection (switching a key re-arms the confirm gate until the new
  credential settles — an export can never carry one key's plaintext
  under another's name), and Confirm fires with zero awaits so the
  external-protocol navigation leaves while the click's user activation
  is still live. Legacy keys that predate plaintext storage import with
  the placeholder plus an in-modal paste-by-hand notice; transient
  failures surface in-dialog with retry and never degrade to the
  placeholder.

### Fixed

- The CC-Switch export dialog's model picker was unusable whenever it
  had options to show: the dropdown's options rendered as unclickable
  inline text. The availability tag was attached through a per-option
  `render` property, which in naive-ui replaces the ENTIRE option node —
  discarding the clickable, styled `.n-base-select-option` wrapper. The
  tag now flows through the component-level `render-label` (wrapper
  preserved), with inline styles because the menu portal lands outside
  the component's scoped-style subtree.

- The embedded price-catalog seed re-syncs from a cleaned live catalog:
  deepseek's pricing page had leaked a footnote suffix into a model id
  ("deepseek-v4-pro(2)"), which the data pipeline now strips before it
  reaches the catalog.

## [0.2.3] - 2026-09-05

### Added

- Speech generation (TTS) behind the OpenAI Speech API: `POST
  /v1/audio/speech` answers with binary audio forwarded as it arrives,
  with the header commitment held until the first validated byte. Most
  bases are spoken to in the OpenAI speech shape; SiliconFlow, Zhipu, and
  MiniMax carry their own dialects (MiniMax through the `t2a_v2` endpoint,
  its hex-encoded envelope decoded on arrival). Candidates bill per
  million counted characters in the settling provider's own counting rule
  (MiniMax bills the envelope's own `usage_characters` when present), the
  door pre-checks a key's budget ceiling before dialling, and a speech
  request never fails over to another provider — the voice is the
  caller's own choice and voices do not travel between vendors. The
  speech probe verifies audio candidates (and speech-only test models on
  ordinary bases) with one short synthesis; models declare audio output,
  bulk-imported audio rows land audio-billed with a single price, and the
  admin surface shows the modality badge, the character-price column, and
  the request log's counted characters with the meter they were counted
  in.

- API examples behind the access-info card. The API Keys page's access
  panel now shows one base-URL row per entry protocol — OpenAI
  (`/v1`), Anthropic (bare) and the new Gemini (`/v1beta`) row — each
  with an Examples button opening a modal of copy-ready samples: eight
  capability groups (chat, image generation and editing, the video
  submit/poll/download lifecycle, the model list, Anthropic-native and
  Gemini-native chat, and the Responses API including function calling) in
  curl, Python, Node and — for chat — Go, with syntax highlighting and
  per-block copy. The create-key dialog's one-time plaintext step opens
  the same modal as a nested dialog with the fresh key injected into
  every sample.

- Two more native video task dialects since 0.2.2: Kling (new-design
  endpoints, `kling-3.0` family — shipped in 0.2.2 but missing from its
  notes) and MiniMax (V2 API, `MiniMax-H3`/`MiniMax-H3-Max`), bringing
  the video surface to four dialects beside the wan and Seedance ones.

- MiniMax video notes. The two models map the door sizes differently —
  H3 rides the large sizes at its 2K top, H3-Max stays at 768P — and
  H3-Max generates 5-to-15-second clips, so a 4-second ask is refused
  for that model with that reason rather than silently rewritten.
  MiniMax carries its refusals as real HTTP statuses in an OpenAI-shaped
  body; the caller sees the status and the vendor's wording lives on the
  audit row. Video generation on MiniMax bills the pay-as-you-go balance
  only — subscriptions, credit packs, and the Hailuo resource packs do
  not cover the H3 models. The video probe and the key-verification
  media fallback cover the minimax base alongside ark, dashscope, and
  kling.

## [0.2.2] - 2026-09-04

### Added

- DashScope dialect detection covers Model Studio workspace domains
  (`{workspaceId}.{region}.maas.aliyuncs.com`), with the matching docs
  updates.

- Image editing. `POST /v1/images/edits` accepts the OpenAI multipart
  upload (reference images, mask, prompt) and forwards it to
  OpenAI-compatible providers with only the model field rewritten, the
  re-encode cached across failover attempts. DashScope providers are served
  through the native multimodal-generation dialect with the uploaded images
  carried as base64 data URIs; that dialect has no mask field, so a masked
  ask is refused per candidate rather than silently dropped. Settlement
  reuses the per-image rules, and the audit row renders the upload's shape
  — file parts become size notes — instead of its pixels.

- Image streaming. `stream=true` on the images endpoints is served as
  named-event SSE passthrough for `gpt-image-*` models (partial_image and
  completed events, on both the generation and the edit route); any other
  model keeps the 400. Usage is read from the completed events, and an
  incomplete delivery — the upstream's own error event, a stream that never
  completes an image, a broken read — bills nothing.

- Edit-shaped models are probed with a reference image attached (multipart
  on OpenAI-compatible bases, a data-URI content item in the native
  dialect), so importing e.g. qwen-image-edit no longer measures the edit
  family's own input rule as a probe failure.

- Video generation. `POST /v1/videos` submits an OpenAI Videos job and
  returns immediately with a pollable job resource (`GET /v1/videos/{id}`,
  finished clips at `GET /v1/videos/{id}/content`); both body shapes — the
  official SDK's multipart and plain JSON — parse into one request, and
  the job status stays inside the SDK's strict four-value vocabulary with
  internal retired states travelling as `failed` plus an error code. Two
  task dialects are served natively, DashScope (wan families, split
  request shapes) and Volcengine Ark (Seedance, uniform endpoint),
  including reference images; other bases refuse per candidate, and a
  submitted job is never re-submitted elsewhere.

- Video settlement. Candidates declare per-second pricing in a
  resolution-tiered table; a submit prices its job at that instant
  (the snapshot) and reserves it against the key's budget alongside every
  unfinished job's bound, an over-budget submit answering 429 with the
  full arithmetic. The charge lands exactly once — when completion is
  first observed, reaper-reconciled if nobody polls — on the seconds the
  upstream actually reports; failed, cancelled, and expired jobs bill
  nothing.

- Video probing. A video-only model is verified by the conversation a
  routed request runs: a submit the upstream accepts plus one task query
  it answers, `RUNNING` included — a render outlasting the probe budget
  is a healthy mapping, not a broken one.

- Video costs in analytics. Each video job keeps the request id of its
  submit, and settlement back-fills that request log row's cost when the
  charge lands — minutes or days later, reaper-reconciled jobs included —
  so dashboards and cost stats read video bills from the same rows every
  per-request bill already feeds. Jobs created before the column existed
  settle exactly as before, without a projection.

- Video pricing in the admin console. Video models badge as video in the
  model list, the output-modality pickers offer the video option (and
  keep it exclusive, as the server's vocabulary defines it), a
  video-billed candidate renders its billing as per-second with one line
  per resolution tier, and the candidate editor gains the per-second
  price table (resolution, cost, price) with the same local guards the
  server applies.

### Changed

- The price-catalog refresh pipeline moved to its own data repository
  ([yolorouter/price-catalog](https://github.com/yolorouter/price-catalog));
  this repo no longer takes daily price-refresh commits, and the embedded
  seed is refreshed once per release instead of daily.

### Fixed

- The video budget gate now runs before anything is dialled. It used to
  live in the task create — after the upstream submit — so an
  over-budget submit was refused with 429 while the provider rendered
  the job anyway, at the operator's cost, as an orphan nobody could poll
  or download. The door now pre-checks with the cheapest estimate across
  the model's enabled video candidates (same arithmetic, same error
  shape) and refuses only when every candidate breaks the ceiling; the
  exact gate at task create remains the authority for the routed
  candidate's own price. Refusals the precheck is certain of no longer
  reach the attempt loop at all — the path whose side effect had logged a
  budget rejection with a contradictory `conn_error` outcome beside a 200
  (the exact gate can still refuse there, by design, in the windows the
  precheck stays deliberately silent).

- Unknown admin paths no longer render a blank page: they redirect to
  the home page, where the auth guard takes over.

- Cache prices in the price catalog now deserialize: the JSON keys were
  camelCase while the Go reader expects snake_case, so `cache_write` /
  `cache_read` prefill suggestions were silently empty on both the embedded
  seed and the live-refreshed catalog.

## [0.2.1] - 2026-09-01

### Added

- Image generation is a first-class routing target. Providers expose
  image models behind `/v1/images/generations`, spoken either as the
  OpenAI images shape or as the DashScope native multimodal-generation
  dialect, chosen per provider; the credential probe speaks the same
  dialect as delivery, so a passing key means a deliverable image.
  Image models bill per delivered image against a quality/size tier
  table instead of per token (migrations 00039-00040); each request log
  carries the settlement snapshot — axes, delivered count, unit price —
  that priced it, so per-image costs stay auditable after tier edits.
  Output-modality declarations flow through model create, edit, batch
  create and bulk import, gate which endpoints a model's pool may use,
  and a bulk import refuses rows contradicting the modality a model
  already declared, surfacing the skip and its reason in the import
  progress view. The provider detail page prices image-billed mappings
  per delivered image and badges unpriced rows by billing mode.

## [0.2.0] - 2026-08-28

### Added

- Providers and their keys can now be deleted. Deleting a provider removes
  its keys and model candidates in one transaction while request history is
  fully retained — reports keep the traffic under the deleted provider's id
  with an empty name, and log details still show the recorded provider/key
  names. The confirmation dialog previews the blast radius (keys, candidates,
  affected models, models left with no routable source) and requires retyping
  the provider's name. Keys can be deleted at any time, with a warning when
  removing the provider's last usable key. Migration 00036 lifts the foreign
  key that request history held on providers; on SQLite this rebuilds the
  request_logs table, which transiently needs free disk on the order of that
  table's size.

## [0.1.9] - 2026-08-26

### Added

- Request logs capture the exact prices each request was settled at
  (input / output / cache read / cache write, migration 00033), and the
  log detail page shows the snapshot — historical costs stay auditable
  after catalog price changes.

- The dashboard gains an admin-only verified cache economics row for the
  selected window: hit rate, net saving, read saving and write premium,
  computed only over providers whose traffic and pricing actually support
  caching, with a disclosure of the providers excluded for missing cache
  metering or prices (new `/api/analytics/cache-stats`; partial indexes in
  migration 00034, created concurrently on PostgreSQL).

- Cache hit rate and net cache saving appear as columns in every analytics
  report dimension and in the cost drilldown tables; CSV exports append the
  two settled amounts after the existing columns. A shared net-saving card
  joins the analytics overview row and the cost pages' overview rows, and
  every cache figure renders an em-dash — never a fabricated 0% or ¥0.00 —
  until the window has actually recorded cache metering.

- Terminal output compression covers more runners: pytest, vitest / jest
  and npm / pnpm install logs fold their passing checks and noise lines
  into count markers while failures, errors and summaries stay verbatim,
  and the go test / pytest fold markers now carry the slowest folded
  duration.

- The setup administrator can edit any other account's display name and
  email from the Users page (both were write-once: set at creation or
  snapshotted from the identity provider's first login) — directory
  information only, so the target's sessions are untouched.

### Changed

- The cost optimization page's Concise Output card now reports the
  period's total saved cost and output tokens for the selected window
  (previously a per-million-token projection).
- The New Model dialog now defaults the scheduling mode to Balanced
  (spread by caller key) each time it opens. Failover is still selectable,
  and the API default for requests that omit the field stays `failover`.
- The Zhipu GLM preset group in the New Model dialog now lists `glm-5.3`
  and `glm-5-turbo` first; all previously listed models remain selectable.

### Fixed

- Provider key tests over the Gemini and Responses protocols now certify
  a key only against a real success body: an upstream answering 200 with
  a placeholder or empty response no longer marks the key as verified.
  Results recorded before this change may show a prompt to re-test.

## [0.1.8] - 2026-08-25

### Added

- Admins can provision local username/password accounts straight from the
  Users page — the new "Add user" dialog creates an enabled member that
  signs in with the ordinary login form, with an optional display name and
  a hand-typed or randomly generated initial password (the admin hands it
  to the user out of band; only the bcrypt hash is stored). The
  first-run-setup account is now marked as the bootstrap account (new
  `is_bootstrap` flag, migration 00032): it stays the one account that can
  never be disabled or demoted — the OAuth-failure escape hatch — while
  every other local account is fully manageable (promote, demote,
  disable) like any externally-provisioned one. Previously the local
  password account was unique by schema and admins had no way to create
  one. The create dialog also takes an optional, informational email
  (recorded for the directory; no mail is ever sent), and the bootstrap
  administrator can reset another local account's password from the same
  page — promoted admins manage roles and status but never credentials,
  and a reset ends every live session of the target.

- The API Keys page now shows where to point clients at: the gateway base
  URL in both its OpenAI-compatible (`{base}/v1`) and Anthropic-compatible
  forms, plus a copy-ready example request. The address is resolved
  server-side — the configured `server.external_url` when set, derived from
  the request otherwise — so it stays right on reverse-proxied, LAN and
  container deployments where the console's own origin is not the gateway's.
  The create-key dialog repeats it on the one-time plaintext step with the
  fresh key already filled into the example, and CC-Switch profile exports
  now carry the same resolved address instead of the console's own origin.
  Previously the address the keys were for appeared nowhere in the console,
  and an exported profile could point somewhere the gateway does not answer.

- Model mappings can be imported from a provider in bulk. The provider page
  lists what the upstream offers and imports the selection in one
  transaction, resolving prices for the whole batch in a single pass
  (previously recorded prices first, the built-in catalog second).
  Imported mappings arrive disabled and unverified, so nothing routes until
  it has been probed. Model names may now be slash-namespaced
  (`vendor/model`), and `GET /v1/models/{model}` resolves those ids.

- Imported mappings are verified by a background probe queue, and a mapping
  that passes is enabled automatically if it was armed for that at import
  time (migrations 00027-00030). The queue survives restarts by re-deriving
  itself from the armed rows, and an explicit disable always wins over a
  probe still in flight — including one started by a different instance or
  an older binary.

- Models can choose how they pick among their providers
  (`scheduling_mode`, migration 00031). The default, `failover`, behaves
  exactly as before. `balanced` spreads caller API keys across the
  providers of one model and keeps each key on the provider it landed on,
  so a key's traffic stays warm on one upstream instead of hopping; a
  provider that turns out to be a dead end is quarantined briefly and the
  key rebinds to whatever actually served it.

- The cost-optimization page now estimates what Concise Output saves, as an
  amount per million output tokens: the traffic-weighted output price of
  the window's priced traffic times a measured coefficient. Savings are
  shown as two cards, one per switch — input compression's measured
  roll-up, and this projection alongside its coefficient, priced volume and
  pricing coverage. The coefficient is the median of a paired on/off
  benchmark across five models, published in full — method and all 150 raw
  measurement pairs — in `docs/concise-output-benchmark.md` and its Chinese
  edition, so the number can be checked rather than taken on faith.

- SQLite databases are snapshotted automatically before a startup migration,
  and the migration is refused outright if the snapshot cannot be written.
  Snapshots are named after the schema version they were taken at, refreshed
  on every attempt, and pruned to the newest five only after a migration
  fully succeeds. PostgreSQL deployments are not auto-backed up — the
  official image carries no dump tooling — so startup warns to run
  `db:backup` only when an upgrade is actually pending.

### Fixed

- Update traffic no longer gives up when a configured proxy is rate-limited.
  A configured proxy used to be the only route; direct GitHub now trails it
  as a fallback. This matters for the mirror the installer writes by
  default: it answers from shared egress addresses whose GitHub quota every
  deployment behind it spends, so it can be rate-limited into 403 while the
  deployment's own path to GitHub is perfectly healthy — and the console
  then reported "check failed" indefinitely with nothing an operator could
  see or fix. The fallback is cheap to the proxy in front of it, which
  keeps three quarters of the walk budget.

- The per-account usage report no longer invents an account. Requests
  rejected before they resolved to an API key were grouped into a synthetic
  row of their own; that row is not an account and is now dropped from the
  report and its CSV export alike. The overview cards above still count that
  traffic, and a note on the table says so.

- Copy buttons work on plain-HTTP deployments. Two of them called the
  clipboard API directly, which browsers leave undefined outside a secure
  context — the typical self-hosted LAN setup — so those copies silently
  failed where the fallback would have worked.

- CC-Switch profile exports name each key by its id rather than its display
  prefix, which two distinct keys can share.

- Turning on Concise Output no longer runs the two built-in prompt examples
  together in English (`...technical detail.Prefer standard library...`).

### Changed

- The Concise Output coefficient is 12.6%, re-measured. The first benchmark
  installed only one of the two sentences the switch actually writes, so it
  described a prompt no deployment uses. Re-running it against the real one
  reverses the headline finding: every model measured now shows a positive
  median, where a reasoning model previously measured negative. Both
  editions of the published benchmark are regenerated from the raw pairs and
  now state plainly which prompt and which language were measured.

## [0.1.7] - 2026-08-19

### Added

- Update traffic — the release lookup, both asset downloads, and the About
  page's version check — now tries GitHub directly and automatically retries
  through the built-in mirror, so deployments behind a slow or blocked GitHub
  upgrade without hand-editing `update.github_proxy`. An explicitly
  configured proxy stays the sole route, and its credentials are redacted
  wherever an error could echo them. A stall watchdog turns hopeless
  transfers into prompt fallbacks instead of burned-out timeouts: header or
  body silence kills a dead route, and a rate projection abandons a transfer
  that provably cannot deliver the announced size in the time the walk has
  left — routes it kills get one projection-free retry after every
  alternative fails.

### Changed

- A provider's key pool is now a capacity pool: requests rotate their
  starting key round-robin, so load spreads across the pool instead of
  piling onto the first key until it fails. A plain 429 benches the key it
  hit for the upstream's `Retry-After` window (honoured, clamped to 1s–10m;
  fallback `gateway.key_rate_limit_cooldown`, default 60s): later requests
  walk healthier keys first, and the bench is a demotion, never an
  exclusion — an all-cooling pool still dispatches, soonest-to-recover
  first, and a benched key that serves 2xx comes off the bench. Unauthorized
  and quota-exhausted keys keep the existing persistent retest path; the
  rotation and bench state is in-process and resets on restart.
- The time-dimension analytics report runs as one grouped query per report
  instead of one query per bucket — a 90-day day window went from up to 90
  database round-trips (720 for a 30-day hour window) to one.

### Fixed

- SSE streams framed with CRLF line endings (`\r\n\r\n`) were silently
  dropped whole by the chat and Gemini stream decoders, which waited for
  `\n\n` — a shape with no two consecutive newlines in it, so no frame ever
  completed. Framing now accepts `\n\n`, `\n\r\n`, and `\r\n\r\n` alike.
- SSE `data:` frames that omit the optional space after the colon (as
  Aliyun's Anthropic-compatible endpoint sends them) are accepted by the
  Claude, chat, and Gemini decoders. Previously every frame of such a
  stream was dropped and a fully delivered, fully billed completion
  settled as `stream_ended_unannounced` with zero usage recorded.
- A candidate on a switched-off provider no longer enters the routing
  chain. It used to be walked and skipped at walk time, spending a probe
  of the request budget and writing a "provider disabled" attempt row for
  every disabled provider sorted ahead of a live one — enough of them
  could spend the whole budget before the request reached the provider
  that would have served it. When no routable candidate remains the caller
  now gets the switched-off-configuration answer (503 "no enabled route")
  instead of the 502 that reports an upstream outage nobody had.

## [0.1.6] - 2026-08-16

### Added

- Multi-user accounts. The single-admin console grows into a team system
  with two roles: admins keep the full console, members get a self-service
  view (overview, usage, costs, and their own API keys) that is enforced
  server-side — every query a member makes is pinned to their own account,
  provider/upstream details never appear in member responses, and reaching
  for another account's key is indistinguishable from a key that does not
  exist.
- External login via any OAuth2/OIDC provider (authorization-code + PKCE).
  Providers are configured in the console (with one-click OIDC discovery);
  accounts are created automatically on first login. The original password
  account stays as the local escape hatch.
- User directory for admins: origin (local / login providers), role,
  status, key count, lifetime spend and last login per account, with
  enable/disable and promote/demote actions. Disabling an account deletes
  its sessions and turns off all of its API keys immediately and
  reversibly; deletion is deliberately not offered, so keys and request
  history always stay attributable.
- Account scoping across the console: API keys and request logs carry an
  owning account, and every dashboard/analytics/cost view can be filtered
  by account.

## [0.1.5] - 2026-08-14

### Added

- Official Docker deployment. Every release now also publishes a multi-arch
  (amd64/arm64) image to `ghcr.io/yolorouter/yolorouter` (`latest` plus the
  exact version tag), and the repository gained a standalone multi-stage
  `Dockerfile` — `docker build .` works from a plain checkout — plus a
  one-file `docker-compose.yml`: single service, one bind mount holding all
  state (generated config and SQLite database), health-checked, restart on
  failure. Inside a container the version check keeps working while
  in-place self-update is disabled in favor of pulling the newer image.

- The console can now update Yolorouter in place. The sidebar gained an
  About entry (with a new-version indicator when a release is out) whose
  page shows the version, checks for updates on demand, and offers a
  one-click update: the server downloads and verifies the release, swaps
  the binary, and restarts itself so the service manager brings the new
  version up. Runtimes where an in-place swap would be wrong — containers,
  Windows, binaries carrying Linux file capabilities, non-release builds —
  get a matching upgrade hint instead of the button, and `yolorouter
  update` inside a container now points at pulling the newer image.

- Models that cannot see images can now answer image requests. Declare a
  model unable to read images and pick a vision fallback model in the
  console: the gateway describes each incoming image through that model
  (billed to the calling key as its own logged request, linked to the
  parent) and forwards the description as text — the answer still comes
  from the model the caller asked for. With no fallback model configured,
  images become explanatory placeholders instead of failing the request
  upstream. Undeclared models are never touched. The request log shows
  describe sub-calls with a badge, links them to their parent request, and
  can filter by source.

## [0.1.4] - 2026-08-12

### Added

- The console's danger actions now say what they touch before they do it.
  Disabling a model lists the API keys whose allowlist names it, how many
  allow-all keys can also call it, and how many requests asked for it in the
  last week; renaming a model leads with that live-traffic number, since
  allowlists follow the model but callers ask by name; disabling a provider
  names the models with candidates on it, flags any that would be left with
  no routable source at all, and names the keys whose allowlist contains such
  a model. The model detail page's impact tab shows the
  same facts instead of a placeholder.
- A candidate that cannot be routed to now says what blocks it — the provider
  switched off, no usable key, a missing provider-side model name, a missing
  probe, or its own switch — in the order the operator has to fix them.
- The model list can be filtered by provider, answering "which models route
  through this one" at a glance.
- List rows now expand in place. A model row opens its full candidate chain
  in route order — provider, provider-side name, and whether the gateway can
  actually route there, with the blocking reason when it can't. A provider
  row opens the mirror view: every model that routes through it and the
  provider-side name each one maps to.
- Picking a provider for a candidate now shows what you're getting into:
  each option in the dropdown carries the provider's live status (or
  "disabled" when it's switched off) and how many of its keys are actually
  usable for routing, so a candidate that would go nowhere is visible before
  it is saved.
- The dashboard and the analytics reports drill through. Every KPI card,
  trend-chart day, upstream-status figure and top-caller row on the
  dashboard now opens the page that explains it — destinations in the
  request log carry the dashboard's selected window; the cost and token
  cards open their pages on those pages' own default windows. Every row of
  the four report tables opens the request log pre-filtered to that row's
  model, provider, key or time bucket on top of the report's own filters.
  Dashboard blocks are keyboard-operable; table rows follow the console's
  existing pointer-click convention, and the trend chart is a canvas
  (pointer only).
- The request log's merged "attempts" count is split into what it was
  hiding: key switches (rotating keys within one provider) and failovers
  (moving to another provider) are different events with different fixes.
  They surface as badges on the provider column — which now also names the
  provider-side model that actually served the request — and in full in a
  new per-row expansion alongside the complete request id and cache tokens.
  The table itself was reworked to never scroll sideways. The list can also
  be filtered by API key prefix and by ingress endpoint (the fixed paths
  exactly, the Gemini-compatible family by its /v1beta/ prefix, since those
  paths embed the model name), and the CSV export carries the split columns
  in place of the merged count.
- The request log gains a cost filter (priced / unknown cost) — the
  dashboard's unknown-cost figure drills into exactly the rows it counts.
- The provider report shows how many failovers each provider caused —
  charged to the provider that failed the request, not the one that rescued
  it, with key rotation within one provider not counted. A provider every
  request failed away from now appears in the report even though it served
  nothing, because that is precisely the provider worth noticing.
- The caller ranking now leads with spend instead of call volume — the row
  to look at first is whoever costs the most — and the calls column is
  sortable for the old ordering. The model and provider report tables gain
  the same sortable calls/cost headers (their default order is unchanged),
  and on mobile, where cards have no headers, a sort selector covers all
  three tabs. The time tab stays chronological.
- A provider key's row now shows the outcome category of its last test —
  rate limited, unreachable, quota unavailable, and so on — with the
  category's actionable hint. Previously the category flashed by in a toast
  and a page reload reduced it to pass/fail.
- A model with no usable route now tells the caller which kind of unusable:
  "no enabled route" (an operator switched routing off) versus "routes not
  verified yet" (a probe has not passed). Both were one shared "model is not
  available".
- An upstream key that answers 429 with an exhausted-quota body (OpenAI's
  insufficient_quota, or a quota/billing/credit message) is now marked for
  retest and taken out of routing, exactly as a 401 is — previously it kept
  being offered and every request burned an attempt on it. A plain
  rate-limit 429 still rotates without marking, since it heals on its own.
- The per-key TPM limit is now enforced. Settled usage is tallied into a
  per-key minute window and requests are rejected with 429 once the window
  reaches the configured limit — no prompt-token estimation, so a concurrent
  burst can overshoot the window once before it starts rejecting. Previously
  the console accepted and stored the limit but nothing ever applied it.

### Fixed

- A request asking for more output than the candidate serving it allows is now
  held down to that candidate's ceiling instead of being forwarded as written.
  Upstreams disagreed about what to do with an over-large ceiling — clamp,
  refuse, or accept and bill for it — so the same request could cost wildly
  different amounts depending on which provider took it.
- An OpenAI-format request stating its output ceiling as `max_completion_tokens`
  no longer loses it on the way to a provider that speaks another format. Only
  the older `max_tokens` spelling was read, so the ceiling of exactly the
  newest requests — the reasoning models require this field and reject the old
  one — vanished during protocol conversion, and the provider's own default
  applied instead. Where a request states both, the lower is used.

### Changed

- The relay kernel keeps growing extension points rather than feature code.
  A capability can now rewrite the caller's body before any candidate is
  chosen (which is how input compression works), repair a body an upstream
  refused and have it retried against the same candidate, and be asked to admit
  a request a second time once its price is known — the point at which a
  reservation can be computed at all. Providers carry a health record the
  decision table books failures against, and every request carries a retry
  budget that table prices.

## [0.1.3] - 2026-08-09

A feature and hardening release on top of 0.1.2: the console adapts to
mobile, API keys can be re-viewed after creation, provider prices refresh
themselves, and the relay kernel is restructured around explicit extension
points with fixes to failover, usage accounting and the CLI's deployment
handling.

### Added

- Responsive mobile layout across the console: pages, tables and dialogs adapt below the desktop breakpoint, with a shared bottom-sheet pattern for actions.
- API keys can be re-viewed and copied in full from the list page after creation, with the revealed key kept out of caches. Importing a key into Claude Code Switch prefills the model and prefers one that is actually available.
- The provider price catalog refreshes itself daily through the worker, and the price prefill hints in the provider forms follow the refreshed catalog.
- Request log: a stream body viewer renders captured SSE stream bodies frame by frame, and the body viewer gained copy / expand actions.

### Changed

- The relay kernel is restructured around explicit extension points — admission, request rewrites, response observation, terminal recording — with a single closed decision table for routing verdicts, held in place by structural tests that run with the suite. No routing behaviour change is intended.
- A service error crossing into another handler's domain maps to its own error code instead of falling through to a generic 500.
- "Today" on the dashboard and in analytics is computed from one clock reading taken when the request arrives, so the day boundary can no longer drift around local midnight within a single request.

### Fixed

- Failover now triggers when an upstream refuses a payload on content-inspection grounds, instead of surfacing the refusal to the caller while other providers might accept it. The refusal does not count against the provider's circuit breaker.
- Stop reasons, usage, and cache token counts are normalised across every protocol boundary, so a caller sees the same accounting whichever upstream protocol served the request.
- The Responses API accepts a content list as `function_call_output` output.
- Credentials carried by a failed dispatch are no longer persisted with the request log.
- Actions on revoked API keys are restricted to what a revoked key can meaningfully do.
- Provider probes tell timeouts apart from unreachable destinations, so the test result names the actual failure.
- The qwen price fetcher aligns columns by header rather than position, surviving column reordering in the source.
- `stop` reported `no running instance` and exited 0 while the server was running, whenever it was invoked from a directory other than the one the service runs in. It generated a config in the working directory and probed that empty deployment's lock instead of the real one. It no longer generates anything: it reports the path it looked at, and — when the binary belongs to an installation — the `--config` line to use instead. It also prints the config it resolved alongside every result, so an answer about a deployment is never shown without the deployment it is about.
- `db:rollback` generated a config when none was there, which on a deployment whose config had been lost pointed it straight back at the database still on disk. It now requires the config to exist, and prints the config and database it is about to act on.
- `db:rollback` ran its down migrations against a live server. It now takes the same instance lock `serve` holds for its lifetime, which `db:reset` has always required, instead of dropping tables and columns out from under a running process.
- A relative `sqlite_path` now resolves to one spelling however the config was reached. The lock file and, on Windows, the name of the shutdown event `stop` signals are both derived from that string, so two spellings of one deployment could leave `stop` signalling an event nobody listens on and timing out against a healthy server.

## [0.1.2] - 2026-07-31

A maintenance release on top of 0.1.1: native Windows install and development
scripts, the hosted service as a provider preset, and fixes to usage
accounting, the documentation links and the dashboard trend chart.

### Added

- Windows PowerShell scripts: `install.ps1`, runnable as an `irm ... | iex` one-liner, which registers the server as a scheduled task and installs machine-wide or per-user depending on elevation; and `dev.ps1` for local development. Both are documented in the READMEs and CONTRIBUTING.
- The hosted service as a provider preset. It runs this same gateway, so all four protocols are declared against a single base URL through a new optional `extraProtocols` preset field, giving Anthropic, Gemini and Responses callers native passthrough instead of a cross-protocol translation. No key ships with it.
- Preset cards link to their own provider console once picked, since by then a key is the only thing left to supply.
- Actions menu on the provider list with a direct link to that provider's cost detail page.

### Changed

- The custom system prompt is now a single "Concise Output" toggle. The free-form prompt editor is gone from both the global cost-optimization modal and the per-key one; the text comes from the built-in concise and minimal-code presets instead.
- The create-provider dialog opens with the hosted preset applied, so the common path is paste a key and save. Picking "custom" now clears the preset-owned fields (name, base URL, test model, protocol config) rather than only moving the highlight, which previously let a custom provider inherit the preselected preset's values.
- The READMEs are a user-facing overview again: what the project is, how to run it, and where the full documentation lives. The build, test and local development material moved into CONTRIBUTING.md.

### Fixed

- Usage was dropped whole for OpenAI-compatible upstreams that front an Anthropic model and copy the net input count into `prompt_tokens` while reporting the cached portion only under `prompt_tokens_details`. Read under the OpenAI convention, where the cached count is a subset of the prompt, such a record had its cache subtracted from a prompt that never contained it, and went negative when the cache exceeded the prompt — at which point it was rejected entirely, zeroing the completion and cache counts along with the input and logging a successful request as costing nothing. The convention is now settled once, before pricing or persistence read the usage, and only when the inclusive reading is positively ruled out.
- The released binaries can update themselves. The repository that `update` and the update-check API look for releases in is injected at build time, and the variable holding it was never set once the repository went public, so 0.1.0 and 0.1.1 both shipped with it empty — visible only to a user who runs `update` and is told it is disabled. A release now fails outright rather than publishing artifacts that quietly cannot update.
- Documentation links in the READMEs. The documentation is a separate app the main site embeds, so every hardcoded `/docs/...` link resolved through the SPA fallback and bounced back to the homepage; all 16 now go through the embedding route, which keeps the site chrome and language preference around the page.
- Dashboard trend chart: the two Y axes picked their own tick counts, leaving the cost labels between grid lines with no reference to read the line against. Both axes now share a tick count and a pinned zero. Line smoothing is also gone — daily buckets are discrete, and the spline overshot around a zero-to-peak jump, drawing cost on days that had none.
- Both PowerShell scripts were saved in GBK. PowerShell 7 assumes UTF-8 without a byte-order mark, so every localized string decoded to replacement characters; 5.1 falls back to the system code page, which only lines up on a Chinese-locale host. They are now UTF-8 with a BOM, the one form both read correctly.

## [0.1.1] - 2026-07-31

Yolorouter becomes multi-protocol: it now accepts four wire protocols and can
translate any of them to any other on the way to the provider. Adds
cost-optimization features, deeper cost reporting, and Windows support.

### Added

- Protocol-agnostic intermediate representation with a full codec per protocol (request decode/encode, response decode/encode, and a streaming decoder/encoder pair each).
- Anthropic Messages ingress: `POST /v1/messages`, authenticated with `X-Api-Key` or `Authorization: Bearer`.
- OpenAI Responses ingress: `POST /v1/responses`.
- Native Gemini ingress: `POST /v1beta/models/{model}:generateContent` and `:streamGenerateContent`, additionally accepting `x-goog-api-key` and `?key=` auth.
- Protocol negotiation per request: the body passes through with only the model name rewritten when the caller's protocol matches the provider's, and round-trips through the IR when it does not.
- Per-provider protocol set with per-protocol endpoint configuration and verification.
- Model discovery: `GET /v1/models` and `GET /v1/models/{model}`, returning the OpenAI or the Anthropic envelope depending on the client. Read-only — no relay, no spend.
- Custom system prompt injection, set globally and overridable per API key, applied in the caller's own protocol shape.
- Input compression for bulky tool output (`go test` / build logs, git diffs, grep results, generic logs), with a savings dashboard and per-request skip reasons. Global setting, overridable per API key.
- Cost statistics page plus per-model, per-provider, and per-key cost detail pages.
- Dashboard time-range selector with range-aware KPIs and trend, and separate input / output / cache token cards.
- API keys: all-models scope as an alternative to an explicit allowlist.
- Provider preset catalogue, live upstream model-list fetch, and per-candidate capability probing with specific failure reasons.
- Preset batch model creation, provider model-name picker, and inline editing on model detail pages.
- Unified list filters across admin pages, plus owner and status filters for API keys.
- Configurable gateway timeouts covering seven independent phases (connect, TLS handshake, headers, first byte, inter-chunk idle, per-attempt, whole-request), validated for ordering at startup.
- `stop` command, and Windows and macOS cross-compilation targets.
- Optional GitHub mirror for both install and self-update (`update.github_proxy`).
- Startup log prints the bound listen address, a clickable localhost URL, and the primary LAN IPv4 URL.
- One-click hand-off of a model or API key to the CC Switch desktop app via a `ccswitch://` deep link.

### Changed

- Replaced the single 120s upstream wall clock with the staged idle-keepalive timeouts described above, so reasoning models that pause for minutes before the first token are no longer cut off mid-request.
- Candidate mappings are verified against the real upstream when saved, replacing the manual test buttons.
- Timezone is taken from a browser-supplied IANA identifier via the `X-Timezone` header instead of being inferred server-side.
- Redesigned login and first-run setup shell with a shared language switcher; the dashboard empty state is now a setup-progress funnel banner.
- Restructured the admin sidebar into grouped navigation; empty states and the setup banner gained contextual icon tiles.
- All create and edit panels unified on a modal layout, dropping the previous drawer.
- Reworked the API key form's custom-prompt and expiry layout.
- `make build-windows` now cross-compiles runnable Windows binaries for amd64 and arm64 with the frontend embedded. The previous compile-only check, which produced no artifact, is now `make build-windows-check`.
- CI runs the test suite on a Windows host in addition to Linux; cross-compiling alone cannot catch platform behavior that only differs at runtime.

### Fixed

- Windows builds could not start at all: the config file's permission check rejected every file on Windows, where Go synthesizes `0666` for any writable file and `os.Chmod` only toggles the read-only attribute. Since first run generates the config and then reads it back, the server failed before serving anything. The check is now platform-split; Windows logs a warning that permissions cannot be enforced there and continues.
- Net (non-cached) input tokens no longer deduct cache-write tokens from the prompt total. No protocol counts cache writes inside the prompt, so the deduction understated both the input line of the bill and the stored input token count. Net input is now persisted consistently across the streaming and non-streaming paths.
- DeepSeek usage mapping: `prompt_cache_miss_tokens` is the non-cached prompt remainder, not a cache write, and was being priced at the cache-write rate while driving net input to zero. `prompt_cache_hit_tokens` was never read on the passthrough path, leaving cache reads billed at the full input price.
- Upstream token counts are checked for coherence before pricing — negatives, a cache read larger than an inclusive prompt, and parts exceeding a stated total now mark usage unknown instead of producing a fabricated charge. The micros conversion is range-guarded so an out-of-range value cannot corrupt budget accounting.
- Claude streaming `input_tokens` is adopted from the terminal `message_delta` when `message_start` reports zero, which is what a translating upstream does. Total tokens are recomputed from the per-field values on each delta rather than held at a high-water mark.
- Gemini thinking and tool-use tokens are accounted for correctly.
- The provider streaming probe now requires both a non-empty content delta and a clean termination, so an endpoint that emits one delta and then hangs is no longer certified as streaming-capable. Provider URLs and transport error strings are redacted in probe logs so credentials embedded in a base URL cannot leak.
- Installer error handling, uninstall scope detection, and upgrade safety.
- Frontend: TypeScript type errors, auth layout, chart empty state, and import toast behavior.

## [0.1.0]

Initial release. The core loop is complete: configure providers, route with
failover, and observe usage and cost.

### Added

- OpenAI-compatible gateway: `POST /v1/chat/completions` with streaming (SSE) and function calling (`tools` / `tool_choice` / `parallel_tool_calls`).
- Multi-provider routing with ordered failover, keeping the public model name stable to the caller.
- Upstream API key pools with automatic rotation on rate-limit / auth-failure / quota-exhaustion.
- Model aliasing (public model name → per-provider model id) with per-candidate capability flags (streaming, function calling).
- API key management: model allowlist, request-rate and concurrency limits, cumulative budget cap, expiry, and instant revocation. Full key shown once on creation.
- Admin console: dashboard, usage & cost analytics (by model / provider / time / caller), and request logs with the full per-attempt routing trace. CSV export.
- First-run setup: create the initial admin, guided provider / model / key configuration.
- Bilingual admin UI (English / 简体中文).
- Single binary with the web console embedded via `go:embed`; SQLite or PostgreSQL storage; upstream keys encrypted at rest (AES-256).
- Self-update via the `update` command and update-check API.

[Unreleased]: https://github.com/yolorouter/yolorouter/compare/v0.3.2...HEAD
[0.3.2]: https://github.com/yolorouter/yolorouter/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/yolorouter/yolorouter/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/yolorouter/yolorouter/compare/v0.2.9...v0.3.0
[0.2.9]: https://github.com/yolorouter/yolorouter/compare/v0.2.8...v0.2.9
[0.2.8]: https://github.com/yolorouter/yolorouter/compare/v0.2.7...v0.2.8
[0.2.7]: https://github.com/yolorouter/yolorouter/compare/v0.2.6...v0.2.7
[0.2.6]: https://github.com/yolorouter/yolorouter/compare/v0.2.5...v0.2.6
[0.2.5]: https://github.com/yolorouter/yolorouter/compare/v0.2.4...v0.2.5
[0.2.4]: https://github.com/yolorouter/yolorouter/compare/v0.2.3...v0.2.4
[0.2.3]: https://github.com/yolorouter/yolorouter/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/yolorouter/yolorouter/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/yolorouter/yolorouter/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/yolorouter/yolorouter/compare/v0.1.9...v0.2.0
[0.1.9]: https://github.com/yolorouter/yolorouter/compare/v0.1.8...v0.1.9
[0.1.8]: https://github.com/yolorouter/yolorouter/compare/v0.1.7...v0.1.8
[0.1.7]: https://github.com/yolorouter/yolorouter/compare/v0.1.6...v0.1.7
[0.1.6]: https://github.com/yolorouter/yolorouter/compare/v0.1.5...v0.1.6
[0.1.5]: https://github.com/yolorouter/yolorouter/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/yolorouter/yolorouter/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/yolorouter/yolorouter/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/yolorouter/yolorouter/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/yolorouter/yolorouter/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/yolorouter/yolorouter/releases/tag/v0.1.0
