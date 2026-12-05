package videos

// Pins for the size folding, one case per vector row: the pixel count
// grades onto the nearest tier, and the aspect folds onto each of the
// three documented vocabularies — the full set, the wan text-to-video
// set without 21:9, and the kling set of 16:9 and 1:1. The rows at the
// table's end are the tier boundaries' nearest neighbors on both sides,
// including an exact midpoint (which grades up) and a portrait extreme
// (which must not compete against the mirrorless 21:9); the final block
// pins the exact-midpoint rules themselves.

import "testing"

func TestSizeToTierAndRatio(t *testing.T) {
	cases := []struct {
		size    string
		tier    string
		full    string // the full landscape vocabulary
		wanText string // wan text-to-video: no 21:9
		kling   string // kling: 16:9 and 1:1 only
	}{
		{"720x1280", Tier720P, "9:16", "9:16", "9:16"},
		{"1280x720", Tier720P, "16:9", "16:9", "16:9"},
		{"1024x1792", Tier1080P, "9:16", "9:16", "9:16"},
		{"1792x1024", Tier1080P, "16:9", "16:9", "16:9"},
		{"854x480", Tier480P, "16:9", "16:9", "16:9"},
		{"480x854", Tier480P, "9:16", "9:16", "9:16"},
		{"752x560", Tier480P, "4:3", "4:3", "1:1"},
		{"640x640", Tier480P, "1:1", "1:1", "1:1"},
		{"992x432", Tier480P, "21:9", "16:9", "16:9"},
		{"960x960", Tier720P, "1:1", "1:1", "1:1"},
		{"1112x834", Tier720P, "4:3", "4:3", "1:1"},
		{"834x1112", Tier720P, "3:4", "3:4", "1:1"},
		{"1470x630", Tier720P, "21:9", "16:9", "16:9"},
		{"1920x1080", Tier1080P, "16:9", "16:9", "16:9"},
		{"1080x1920", Tier1080P, "9:16", "9:16", "9:16"},
		{"1440x1440", Tier1080P, "1:1", "1:1", "1:1"},
		{"1664x1248", Tier1080P, "4:3", "4:3", "1:1"},
		{"2206x946", Tier1080P, "21:9", "16:9", "16:9"},
		{"3840x2160", Tier4K, "16:9", "16:9", "16:9"},
		{"2160x3840", Tier4K, "9:16", "9:16", "9:16"},
		{"2880x2880", Tier4K, "1:1", "1:1", "1:1"},
		{"4398x1886", Tier4K, "21:9", "16:9", "16:9"},
		{"2000x1000", Tier1080P, "16:9", "16:9", "16:9"},
		{"2100x900", Tier1080P, "21:9", "16:9", "16:9"},
		{"1500x1000", Tier1080P, "4:3", "4:3", "16:9"},
		{"1440x960", Tier720P, "4:3", "4:3", "16:9"},
		{"1600x1000", Tier1080P, "16:9", "16:9", "16:9"},
		{"1200x1000", Tier720P, "4:3", "4:3", "1:1"},
		{"1100x1000", Tier720P, "1:1", "1:1", "1:1"},
		{"900x1000", Tier720P, "1:1", "1:1", "1:1"},
		{"1x1", Tier480P, "1:1", "1:1", "1:1"},
		{"99999x99999", Tier4K, "1:1", "1:1", "1:1"},
		{"1x3840", Tier480P, "9:16", "9:16", "9:16"},
		{"665x1001", Tier480P, "3:4", "3:4", "9:16"},
		{"665x1002", Tier720P, "3:4", "3:4", "9:16"},
		{"1500x998", Tier720P, "4:3", "4:3", "16:9"},
		{"1500x999", Tier1080P, "4:3", "4:3", "16:9"},
		{"2160x2399", Tier1080P, "1:1", "1:1", "1:1"},
		{"2160x2400", Tier4K, "1:1", "1:1", "1:1"},
		// The exact-midpoint pins: a pixel count sitting exactly on a tier
		// midpoint grades up, and an aspect sitting exactly between two
		// words grades to the wider one.
		{"73x9120", Tier720P, "9:16", "9:16", "9:16"},
		{"960x1560", Tier1080P, "9:16", "9:16", "9:16"},
		{"1400x900", Tier720P, "16:9", "16:9", "16:9"},
		{"700x600", Tier480P, "4:3", "4:3", "1:1"},
		{"1850x900", Tier1080P, "21:9", "16:9", "16:9"},
	}
	for _, tc := range cases {
		t.Run(tc.size, func(t *testing.T) {
			width, height, ok := ParseSize(tc.size)
			if !ok {
				t.Fatalf("ParseSize(%q) refused a vector size", tc.size)
			}
			if got := SizeToTier(width, height); got != tc.tier {
				t.Fatalf("SizeToTier(%s) = %s, want %s", tc.size, got, tc.tier)
			}
			for _, set := range []struct {
				name string
				set  aspectSet
				want string
			}{
				{"full", aspectSetFull, tc.full},
				{"wanText", aspectSetWanText, tc.wanText},
				{"kling", aspectSetKling, tc.kling},
			} {
				if got := ratioForSize(width, height, set.set); got != set.want {
					t.Fatalf("ratioForSize(%s, %s) = %s, want %s", tc.size, set.name, got, set.want)
				}
			}
		})
	}
}
