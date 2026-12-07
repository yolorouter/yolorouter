package videos

// Pins for the capability tables: every documented row's resolution
// words (a listed tier answers its wire word, an unlisted tier maps
// nothing, an unlisted name passes at the dialect's own casing), every
// row's seconds range, the one submit rule all four dialects share —
// a referenced submit never states an aspect — and, per dialect, the
// two hand-maintained lists held against each other: every model list
// name has a row of its own, and every row belongs to a listed name.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDialectModelListsHaveCapabilityRows(t *testing.T) {
	// Each dialect's model list and its capability table are maintained by
	// hand as two separate lists, and a name added to one but not the other
	// fails silently: the gateway admits the name but judges no range for
	// it (or judges it by a shorter row's prefix), while a row left behind
	// after its name is dropped is data no request ever reaches. The
	// matcher lowercases a name before comparing prefixes, so both
	// directions here compare the lowercased spellings — and they compare
	// the raw data rather than going through the lookup, because a lookup
	// resolves through prefix matching and would bless exactly the drift
	// this pin exists to catch.
	for _, dialect := range []struct {
		name   string
		models []string
		rows   []capabilityEntry
	}{
		{"kling", klingModels, klingCapabilities},
		{"minimax", miniMaxModels, miniMaxCapabilities},
	} {
		t.Run(dialect.name, func(t *testing.T) {
			loweredModels := make([]string, len(dialect.models))
			for i, model := range dialect.models {
				loweredModels[i] = strings.ToLower(model)
			}
			// Every name on the model list appears verbatim in some row's
			// prefix list.
			for _, model := range dialect.models {
				lowered := strings.ToLower(model)
				found := slices.ContainsFunc(dialect.rows, func(entry capabilityEntry) bool {
					return slices.Contains(entry.prefixes, lowered)
				})
				if !found {
					t.Errorf("model %q is on the dialect model list but appears verbatim in no capability row's prefixes", model)
				}
			}
			// Every table prefix is itself a listed name. The comparison is
			// verbatim rather than "some listed name starts with it" on
			// purpose: the model lists are exact lists, so a row no listed
			// name spells is a row nobody reaches — and a name dropped from
			// the list while its row stays would hide behind a longer
			// sibling (kling-3.0-turbo still starts with kling-3.0) under
			// the prefix reading.
			for _, entry := range dialect.rows {
				for _, prefix := range entry.prefixes {
					if !slices.Contains(loweredModels, prefix) {
						t.Errorf("capability prefix %q is the name of no model on the dialect model list", prefix)
					}
				}
			}
		})
	}
}

func TestRangeRefusalWalksReferenceTierSeconds(t *testing.T) {
	// The shared range judge walks reference, tier, then seconds, and its
	// verdicts are the sentences both of its callers quote: the first
	// mismatch wins, an empty tier (a size that folds to none) skips the
	// tier gate, and an optional stance accepts both reference shapes.
	i2v, listed := DashScopeModelCapability("wan2.7-i2v")
	if !listed {
		t.Fatal("the table must list wan2.7-i2v")
	}
	if _, ok := i2v.RangeRefusal("wan2.7-i2v", "720P", 4, true); !ok {
		t.Error("a first-frame model with its frame must pass")
	}
	if reason, ok := i2v.RangeRefusal("wan2.7-i2v", "720P", 4, false); ok ||
		reason != "wan2.7-i2v generates video from a first frame image; the request carries none" {
		t.Errorf("missing frame verdict = %q,%v", reason, ok)
	}
	// The tier gate answers before the seconds gate: one ask outside both
	// reports the tier, not the length.
	if reason, ok := i2v.RangeRefusal("wan2.7-i2v", "4K", 20, true); ok ||
		reason != "wan2.7-i2v does not generate 4K video" {
		t.Errorf("tier verdict = %q,%v", reason, ok)
	}
	if reason, ok := i2v.RangeRefusal("wan2.7-i2v", "720P", 20, true); ok ||
		reason != "wan2.7-i2v generates 2 to 15 second clips; 20 seconds is not one it can make" {
		t.Errorf("seconds verdict = %q,%v", reason, ok)
	}
	if _, ok := i2v.RangeRefusal("wan2.7-i2v", "", 4, true); !ok {
		t.Error("an empty tier must skip the tier gate")
	}
	t2v, listed := DashScopeModelCapability("wan2.7-t2v")
	if !listed {
		t.Fatal("the table must list wan2.7-t2v")
	}
	if reason, ok := t2v.RangeRefusal("wan2.7-t2v", "720P", 4, true); ok ||
		reason != "wan2.7-t2v generates video from text only; the request carries a reference image" {
		t.Errorf("carried-reference verdict = %q,%v", reason, ok)
	}
	if _, ok := t2v.RangeRefusal("wan2.7-t2v", "720P", 4, false); !ok {
		t.Error("a text-only model without a reference must pass")
	}
}

func TestVendorResolutionWords(t *testing.T) {
	// One size per tier; a listed model answers the row's wire word or
	// nothing at all.
	tierSizes := map[string]string{
		Tier480P: "854x480", Tier720P: "1280x720", Tier1080P: "1920x1080", Tier4K: "3840x2160",
	}
	tiers := []string{Tier480P, Tier720P, Tier1080P, Tier4K}
	type modelRow struct {
		model string
		words map[string]string
	}
	cases := []struct {
		name   string
		mapFor func(string, string) (string, string, bool)
		models []modelRow
	}{
		{
			name:   "ark",
			mapFor: MapArkSize,
			models: []modelRow{
				{"doubao-seedance-2-5-flash-251028", map[string]string{Tier480P: "480p", Tier720P: "720p"}},
				{"doubao-seedance-2-5-251028", map[string]string{Tier480P: "480p", Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"}},
				{"doubao-seedance-2-0-fast-260128", map[string]string{Tier480P: "480p", Tier720P: "720p"}},
				{"doubao-seedance-2-0-mini-260128", map[string]string{Tier480P: "480p", Tier720P: "720p"}},
				{"doubao-seedance-2-0-260128", map[string]string{Tier480P: "480p", Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"}},
				// prefix matching ignores the caller's casing
				{"DOUBAO-SEEDANCE-2-5-251028", map[string]string{Tier480P: "480p", Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"}},
			},
		},
		{
			name:   "dashscope",
			mapFor: MapDashScopeSize,
			models: []modelRow{
				{"wan3.0-video", map[string]string{Tier480P: "480P", Tier720P: "720P", Tier1080P: "1080P"}},
				{"wan3.0-video-prime", map[string]string{Tier480P: "480P", Tier720P: "720P", Tier1080P: "1080P"}},
				{"wan2.7-t2v", map[string]string{Tier720P: "720P", Tier1080P: "1080P"}},
				{"wan2.7-t2v-2025-08-15", map[string]string{Tier720P: "720P", Tier1080P: "1080P"}},
				{"wan2.7-i2v", map[string]string{Tier720P: "720P", Tier1080P: "1080P"}},
			},
		},
		{
			name:   "kling",
			mapFor: MapKlingSize,
			models: []modelRow{
				{"kling-4.0-flash", map[string]string{Tier720P: "720p"}},
				{"kling-4.0", map[string]string{Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"}},
				{"kling-3.0", map[string]string{Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"}},
				{"kling-3.0-turbo", map[string]string{Tier720P: "720p", Tier1080P: "1080p"}},
			},
		},
		{
			name:   "minimax",
			mapFor: MapMiniMaxSize,
			models: []modelRow{
				// The base row carries no small tier: its floor is the 768P
				// word, and the large tier is its own 2K spelling.
				{"MiniMax-H3", map[string]string{Tier720P: "768P", Tier1080P: "2K"}},
				{"MiniMax-H3-Highspeed", map[string]string{Tier480P: "480P", Tier720P: "768P"}},
				{"MiniMax-H3-Lite", map[string]string{Tier480P: "480P", Tier720P: "768P"}},
				{"MiniMax-H3-Max", map[string]string{Tier480P: "480P", Tier720P: "768P"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, m := range tc.models {
				for _, tier := range tiers {
					want, wantOK := m.words[tier]
					got, _, ok := tc.mapFor(m.model, tierSizes[tier])
					if ok != wantOK || (wantOK && got != want) {
						t.Errorf("%s tier %s: got %q,%v; want %q,%v", m.model, tier, got, ok, want, wantOK)
					}
				}
			}
		})
	}

	// A name no row lists passes the tier at the dialect's own casing —
	// lowercase for ark and kling, uppercase for dashscope. A minimax
	// name outside the body enum maps nothing at all.
	if res, _, ok := MapArkSize("ep-20260101111111", "3840x2160"); !ok || res != "4k" {
		t.Errorf("unlisted ark name: got %q,%v; want 4k,true", res, ok)
	}
	if res, _, ok := MapDashScopeSize("wan2.5-t2v-preview", "3840x2160"); !ok || res != "4K" {
		t.Errorf("unlisted dashscope name: got %q,%v; want 4K,true", res, ok)
	}
	if res, _, ok := MapKlingSize("kling-2.6-master", "3840x2160"); !ok || res != "4k" {
		t.Errorf("unlisted kling name: got %q,%v; want 4k,true", res, ok)
	}
	if _, _, ok := MapMiniMaxSize("MiniMax-Hailuo-2.3", "3840x2160"); ok {
		t.Error("unlisted minimax name must not map")
	}
}

func TestVendorSecondsRange(t *testing.T) {
	// Every listed model: the documented floor and ceiling pass, one step
	// outside either fails.
	cases := []struct {
		model  string
		lookup func(string) (ModelCapability, bool)
		min    int
		max    int
	}{
		{"doubao-seedance-2-5-flash-251028", ArkModelCapability, 4, 30},
		{"doubao-seedance-2-5-251028", ArkModelCapability, 4, 30},
		{"doubao-seedance-2-0-fast-260128", ArkModelCapability, 4, 15},
		{"doubao-seedance-2-0-mini-260128", ArkModelCapability, 4, 15},
		{"doubao-seedance-2-0-260128", ArkModelCapability, 4, 15},
		{"wan3.0-video", DashScopeModelCapability, 2, 30},
		{"wan3.0-video-prime", DashScopeModelCapability, 2, 30},
		{"wan2.7-t2v", DashScopeModelCapability, 2, 15},
		{"wan2.7-i2v", DashScopeModelCapability, 2, 15},
		{"kling-3.0", KlingModelCapability, 3, 15},
		{"kling-3.0-turbo", KlingModelCapability, 3, 15},
		{"kling-4.0", KlingModelCapability, 3, 30},
		{"kling-4.0-flash", KlingModelCapability, 3, 20},
		{"MiniMax-H3", MiniMaxModelCapability, 4, 15},
		{"MiniMax-H3-Highspeed", MiniMaxModelCapability, 4, 15},
		{"MiniMax-H3-Lite", MiniMaxModelCapability, 4, 15},
		{"MiniMax-H3-Max", MiniMaxModelCapability, 5, 15},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			capability, listed := tc.lookup(tc.model)
			if !listed {
				t.Fatalf("the table must list %q", tc.model)
			}
			if capability.MinSeconds != tc.min || capability.MaxSeconds != tc.max {
				t.Fatalf("%s range = [%d,%d], want [%d,%d]", tc.model, capability.MinSeconds, capability.MaxSeconds, tc.min, tc.max)
			}
			for _, seconds := range []int{tc.min, tc.max} {
				if !capability.SupportsSeconds(seconds) {
					t.Errorf("%s must accept %d seconds", tc.model, seconds)
				}
			}
			for _, seconds := range []int{tc.min - 1, tc.max + 1} {
				if capability.SupportsSeconds(seconds) {
					t.Errorf("%s must refuse %d seconds", tc.model, seconds)
				}
			}
		})
	}
	// The prefix rows cannot shadow each other: the flash, fast, mini,
	// and turbo spellings must resolve to their own row, not the shorter
	// family they extend. The word count tells the rows apart where the
	// seconds ranges coincide — each specific row carries exactly two
	// resolution words where its family carries three or four.
	for _, tc := range []struct {
		model  string
		lookup func(string) (ModelCapability, bool)
	}{
		{"doubao-seedance-2-5-flash-251028", ArkModelCapability},
		{"doubao-seedance-2-0-fast-260128", ArkModelCapability},
		{"doubao-seedance-2-0-mini-260128", ArkModelCapability},
		{"kling-3.0-turbo", KlingModelCapability},
	} {
		capability, listed := tc.lookup(tc.model)
		if !listed {
			t.Fatalf("the table must list %q", tc.model)
		}
		if len(capability.ResolutionWords) != 2 {
			t.Errorf("%s must resolve to its own two-word row, not the family it extends (got %d words)", tc.model, len(capability.ResolutionWords))
		}
	}
	// The kling flash spelling extends the 4.0 name the same way: it must
	// resolve to its own row — a single small-tier word and a twenty-second
	// ceiling — and not to the three-word, thirty-second row it extends.
	flash, listed := KlingModelCapability("kling-4.0-flash")
	if !listed {
		t.Fatal("the table must list kling-4.0-flash")
	}
	if len(flash.ResolutionWords) != 1 || flash.MaxSeconds != 20 {
		t.Errorf("kling-4.0-flash must resolve to its own one-word, twenty-second row (got %d words, max %d)", len(flash.ResolutionWords), flash.MaxSeconds)
	}
	if capability, _ := MiniMaxModelCapability("MiniMax-H3-Max"); capability.MinSeconds != 5 {
		t.Error("the max row must win over the H3 row it extends")
	}
	// The MiniMax siblings extend the H3 family the same way, where word
	// counts alone cannot tell the rows apart — every MiniMax row spells
	// two words — so each sibling must resolve to a row that spells the
	// small tier and not the large one, the two facts that set its row
	// apart from the family row.
	for _, model := range []string{"MiniMax-H3-Highspeed", "MiniMax-H3-Lite"} {
		capability, listed := MiniMaxModelCapability(model)
		if !listed {
			t.Fatalf("the table must list %q", model)
		}
		if _, has := capability.ResolutionWord(Tier480P); !has {
			t.Errorf("%s must resolve to its own row carrying a 480P word, not the family row", model)
		}
		if _, has := capability.ResolutionWord(Tier1080P); has {
			t.Errorf("%s must resolve to its own row without a 1080P word, not the family row's 2K", model)
		}
	}
}

func TestVendorAspectSets(t *testing.T) {
	// The aspect vocabularies are data, spelled once per row: the wan
	// text model folds inside the three-word set without 21:9, and the
	// kling turbo row spells the same two-word set as its base row.
	wanText, listed := DashScopeModelCapability("wan2.7-t2v")
	if !listed {
		t.Fatal("the table must list wan2.7-t2v")
	}
	wantWords := []string{"16:9", "4:3", "1:1"}
	if len(wanText.Aspects) != len(wantWords) {
		t.Fatalf("wan2.7-t2v aspect set carries %d words, want %d", len(wanText.Aspects), len(wantWords))
	}
	for i, want := range wantWords {
		if wanText.Aspects[i].word != want {
			t.Fatalf("wan2.7-t2v aspect[%d] = %s, want %s", i, wanText.Aspects[i].word, want)
		}
	}
	// Its portrait sizes carry the mirrors, a landscape size answers the
	// word directly, and a 21:9-shaped landscape folds onto the widest
	// word the set does spell.
	for _, tc := range []struct{ size, want string }{
		{"720x1280", "9:16"},
		{"834x1112", "3:4"},
		{"640x640", "1:1"},
		{"2100x900", "16:9"},
		{"1280x720", "16:9"},
	} {
		width, height, ok := ParseSize(tc.size)
		if !ok {
			t.Fatalf("ParseSize(%q) refused a vector size", tc.size)
		}
		if got := ratioForSize(width, height, wanText.Aspects); got != tc.want {
			t.Errorf("wan2.7-t2v %s ratio = %q, want %q", tc.size, got, tc.want)
		}
	}
	turbo, listed := KlingModelCapability("kling-3.0-turbo")
	if !listed {
		t.Fatal("the table must list kling-3.0-turbo")
	}
	if len(turbo.Aspects) != 2 || turbo.Aspects[0].word != "16:9" || turbo.Aspects[1].word != "1:1" {
		t.Fatalf("kling turbo aspect set wrong: %+v", turbo.Aspects)
	}
	// The two kling 4.0 rows spell the four-word full set, and their fold
	// walks it: 21:9 survives a 21:9-shaped landscape, 4:3 survives on
	// both orientations, and a 3:2 landscape — nearer 4:3 than anything
	// the set spells wider — folds onto 4:3, the answer the two-word 3.0
	// set cannot give (it answers 16:9 for the same ask).
	for _, model := range []string{"kling-4.0", "kling-4.0-flash"} {
		capability, listed := KlingModelCapability(model)
		if !listed {
			t.Fatalf("the table must list %q", model)
		}
		if !slices.Equal(capability.Aspects, aspectSetFull) {
			t.Fatalf("%s aspect set = %+v, want the full set %+v", model, capability.Aspects, aspectSetFull)
		}
		for _, tc := range []struct{ size, want string }{
			{"2100x900", "21:9"},
			{"1112x834", "4:3"},
			{"834x1112", "3:4"},
			{"1500x1000", "4:3"},
		} {
			width, height, ok := ParseSize(tc.size)
			if !ok {
				t.Fatalf("ParseSize(%q) refused a vector size", tc.size)
			}
			if got := ratioForSize(width, height, capability.Aspects); got != tc.want {
				t.Errorf("%s %s ratio = %q, want %q", model, tc.size, got, tc.want)
			}
		}
	}
	// The two MiniMax siblings spell the four-word full set, row for row.
	for _, model := range []string{"MiniMax-H3-Highspeed", "MiniMax-H3-Lite"} {
		capability, listed := MiniMaxModelCapability(model)
		if !listed {
			t.Fatalf("the table must list %q", model)
		}
		if !slices.Equal(capability.Aspects, aspectSetFull) {
			t.Fatalf("%s aspect set = %+v, want the full set %+v", model, capability.Aspects, aspectSetFull)
		}
	}
}

func TestVendorReferencePolicies(t *testing.T) {
	// The reference stance is data too: exactly one listed model requires
	// a first frame, exactly one forbids one, and every other row takes a
	// submit with or without.
	cases := []struct {
		model  string
		lookup func(string) (ModelCapability, bool)
		want   ReferencePolicy
	}{
		{"doubao-seedance-2-5-flash-251028", ArkModelCapability, ReferenceOptional},
		{"doubao-seedance-2-5-251028", ArkModelCapability, ReferenceOptional},
		{"doubao-seedance-2-0-fast-260128", ArkModelCapability, ReferenceOptional},
		{"doubao-seedance-2-0-mini-260128", ArkModelCapability, ReferenceOptional},
		{"doubao-seedance-2-0-260128", ArkModelCapability, ReferenceOptional},
		{"wan3.0-video", DashScopeModelCapability, ReferenceOptional},
		{"wan3.0-video-prime", DashScopeModelCapability, ReferenceOptional},
		{"wan2.7-t2v", DashScopeModelCapability, ReferenceForbidden},
		{"wan2.7-i2v", DashScopeModelCapability, ReferenceRequired},
		{"kling-3.0", KlingModelCapability, ReferenceOptional},
		{"kling-3.0-turbo", KlingModelCapability, ReferenceOptional},
		{"kling-4.0", KlingModelCapability, ReferenceOptional},
		{"kling-4.0-flash", KlingModelCapability, ReferenceOptional},
		{"MiniMax-H3", MiniMaxModelCapability, ReferenceOptional},
		{"MiniMax-H3-Highspeed", MiniMaxModelCapability, ReferenceOptional},
		{"MiniMax-H3-Lite", MiniMaxModelCapability, ReferenceOptional},
		{"MiniMax-H3-Max", MiniMaxModelCapability, ReferenceOptional},
	}
	for _, tc := range cases {
		capability, listed := tc.lookup(tc.model)
		if !listed {
			t.Fatalf("the table must list %q", tc.model)
		}
		if capability.References != tc.want {
			t.Errorf("%s reference policy = %d, want %d", tc.model, capability.References, tc.want)
		}
	}
}

func TestReferencedSubmitOmitsRatio(t *testing.T) {
	// A submit carrying a reference image never states an aspect in any
	// dialect — the first frame decides it. The size mapping still runs
	// and the resolution knob rides, so each encoder is handed a
	// non-empty ratio and must drop it anyway.
	decode := func(t *testing.T, body []byte) map[string]any {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatalf("decode submit body: %v (%s)", err, body)
		}
		return doc
	}

	arkRes, arkRatio, ok := MapArkSize("doubao-seedance-2-5-251028", "1280x720")
	if !ok || arkRatio == "" {
		t.Fatalf("ark mapping: %q,%q,%v", arkRes, arkRatio, ok)
	}
	arkBody, err := EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p",
		Resolution: arkRes, Ratio: arkRatio, Duration: 4,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode ark: %v", err)
	}
	if _, has := decode(t, arkBody)["ratio"]; has {
		t.Fatalf("a referenced ark submit must not state a ratio: %s", arkBody)
	}

	dsRes, dsRatio, ok := MapDashScopeSize("wan3.0-video", "1280x720")
	if !ok || dsRatio == "" {
		t.Fatalf("dashscope mapping: %q,%q,%v", dsRes, dsRatio, ok)
	}
	dsBody, err := EncodeDashScopeSubmit(DashScopeSubmitRequest{
		Model: "wan3.0-video", Prompt: "p",
		Resolution: dsRes, Ratio: dsRatio, Duration: 4,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode dashscope: %v", err)
	}
	if _, has := decode(t, dsBody)["ratio"]; has {
		t.Fatalf("a referenced dashscope submit must not state a ratio: %s", dsBody)
	}

	klRes, klRatio, ok := MapKlingSize("kling-3.0", "1280x720")
	if !ok || klRatio == "" {
		t.Fatalf("kling mapping: %q,%q,%v", klRes, klRatio, ok)
	}
	klBody, err := EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0", Prompt: "p",
		Resolution: klRes, Ratio: klRatio, Duration: 4,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode kling: %v", err)
	}
	klDoc := decode(t, klBody)
	settings, _ := klDoc["settings"].(map[string]any)
	if settings == nil {
		t.Fatalf("a kling submit must carry its settings block: %s", klBody)
	}
	if _, has := settings["aspect_ratio"]; has {
		t.Fatalf("a referenced kling submit must not state an aspect: %s", klBody)
	}

	mmRes, mmRatio, ok := MapMiniMaxSize(MiniMaxH3Model, "1280x720")
	if !ok || mmRatio == "" {
		t.Fatalf("minimax mapping: %q,%q,%v", mmRes, mmRatio, ok)
	}
	mmBody, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: MiniMaxH3Model, Prompt: "p",
		Resolution: mmRes, Ratio: mmRatio, Duration: 4,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode minimax: %v", err)
	}
	if _, has := decode(t, mmBody)["ratio"]; has {
		t.Fatalf("a referenced minimax submit must not state a ratio: %s", mmBody)
	}
}
