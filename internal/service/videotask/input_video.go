package videotask

import (
	"encoding/json"
	"strings"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
)

// carriesInputVideo answers whether one task's request carried an input
// video — what a vendor's input-video price column bills on. An
// extension always does: its source film rides the submit as the input
// video. A relay submit answers from its stored request snapshot: the
// sanitized body keeps the reference_videos slot the caller sent, so
// the pick is decided from the row alone, at submit time and again at
// the served-model reprice. Reference images and audios never tip the
// answer — the column is about videos.
func carriesInputVideo(task *rows.VideoTask) bool {
	if task.RemixedFromVideoID != "" {
		return true
	}
	return snapshotNamesReferenceVideos(task.RequestSnapshot)
}

// snapshotNamesReferenceVideos reads one sanitized request snapshot for a
// non-empty reference_videos slot. A JSON body answers from the key's
// value — the same census the capability walk takes: absent or null is
// no slot, and emptiness is judged by parsing the array, not by its
// spelling, so a spaced or wrapped empty array still reads empty. A
// multipart body answers from its rendered parts, parsed by the
// renderer's own shape — a part header begins a line and follows a
// boundary line — so a prompt that happens to carry the header's words
// cannot pose as one, and a text part's value is read the two ways the
// strict parser reads it: a JSON array under the field's name, or a
// bare JSON object when the sender repeats the field per element — the
// object spelling is one reference video however thin its fields. A
// snapshot that failed to render, or reads as neither shape, answers
// no — the conservative arm prices the base rung.
func snapshotNamesReferenceVideos(raw string) bool {
	if raw == "" || strings.HasPrefix(raw, "[multipart parse error") {
		return false
	}
	if strings.HasPrefix(raw, "{") {
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			return false
		}
		value, ok := body["reference_videos"]
		if !ok {
			return false
		}
		var slot []json.RawMessage
		if err := json.Unmarshal(value, &slot); err != nil || len(slot) == 0 {
			return false
		}
		return true
	}
	search := raw
	for {
		idx := indexOfPartHeader(search, "reference_videos")
		if idx < 0 {
			return false
		}
		lineEnd := strings.Index(search[idx:], "\n")
		if lineEnd < 0 {
			lineEnd = len(search) - idx
		}
		header := search[idx : idx+lineEnd]
		rest := search[idx+lineEnd:]
		if strings.Contains(header, " filename=") {
			return true
		}
		// A text part's value begins after the blank line that closes
		// the part header and runs to the next boundary line.
		if blank := strings.Index(rest, "\n\n"); blank >= 0 {
			value := rest[blank+2:]
			if next := strings.Index(value, "\n--"); next >= 0 {
				value = value[:next]
			}
			if slotNamesReferenceVideos(strings.TrimSpace(value)) {
				return true
			}
		}
		search = rest
	}
}

// slotNamesReferenceVideos reads one rendered text part's value the two
// ways the strict parser's decodeSlotElems reads it: a JSON array names
// one reference video per element, and a bare JSON object — the spelling
// a sender repeats per element — names exactly one, whatever its fields,
// because the parser appends exactly one. Every other shape is the
// parser's own refusal, and a snapshot the door accepted never carries
// it.
func slotNamesReferenceVideos(value string) bool {
	if strings.HasPrefix(value, "[") {
		var slot []json.RawMessage
		return json.Unmarshal([]byte(value), &slot) == nil && len(slot) > 0
	}
	var elem map[string]json.RawMessage
	return json.Unmarshal([]byte(value), &elem) == nil
}

// indexOfPartHeader finds the next rendered part header naming one slot,
// by the renderer's shape: the header starts a line, and the line before
// it is the boundary line the renderer writes before every part — a
// literal inside a text part's value starts mid-line or follows a value
// line, never the boundary, and never counts.
func indexOfPartHeader(raw, slot string) int {
	marker := `name="` + slot + `"`
	searchFrom := 0
	for {
		idx := strings.Index(raw[searchFrom:], marker)
		if idx < 0 {
			return -1
		}
		idx += searchFrom
		if headerStartsLine(raw, idx) {
			return idx
		}
		searchFrom = idx + len(marker)
	}
}

// headerStartsLine answers whether the marker at pos begins a line whose
// preceding line is the boundary line "--..." the renderer emits.
func headerStartsLine(raw string, pos int) bool {
	if pos > 0 && raw[pos-1] != '\n' {
		return false
	}
	before := raw[:pos]
	if pos == 0 {
		return false // a rendered body always opens with its boundary line
	}
	prevStart := strings.LastIndex(before[:len(before)-1], "\n") + 1
	return strings.HasPrefix(before[prevStart:], "--")
}
