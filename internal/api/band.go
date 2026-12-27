package api

import (
	"bytes"
	"encoding/json"

	"psp/internal/model"
	"psp/internal/wellbeing"
)

// reclassifyDayIndex returns an index whose band matches score under the
// current shared bounds. It never mutates the input: persisted legacy bands
// stay as they are in storage and only the response view changes.
func reclassifyDayIndex(di *model.DayIndex) *model.DayIndex {
	if di == nil {
		return nil
	}
	band := wellbeing.BandForScore(di.Score)
	if di.Band == band {
		return di
	}
	cp := *di
	cp.Band = band
	return &cp
}

// reclassifyConditionsPayload mirrors reclassifyDayIndex for a persisted raw
// conditions snapshot served from history/export. Only day_index.band is
// recalculated from a valid numeric day_index.score; all other keys and values
// are preserved. A missing, null, or non-numeric score leaves the payload
// untouched.
func reclassifyConditionsPayload(payload []byte) json.RawMessage {
	if len(payload) == 0 {
		return json.RawMessage(payload)
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(payload, &top) != nil {
		return json.RawMessage(payload)
	}
	var idx map[string]json.RawMessage
	if json.Unmarshal(top["day_index"], &idx) != nil || idx == nil {
		return json.RawMessage(payload)
	}
	score, ok := rawDayIndexScore(idx["score"])
	if !ok {
		return json.RawMessage(payload)
	}
	band := wellbeing.BandForScore(score)
	if rawBand, ok := idx["band"]; ok {
		var existing string
		if json.Unmarshal(rawBand, &existing) == nil && existing == band {
			return json.RawMessage(payload)
		}
	}
	bandRaw, err := json.Marshal(band)
	if err != nil {
		return json.RawMessage(payload)
	}
	idx["band"] = bandRaw
	dayRaw, err := json.Marshal(idx)
	if err != nil {
		return json.RawMessage(payload)
	}
	top["day_index"] = dayRaw
	out, err := json.Marshal(top)
	if err != nil {
		return json.RawMessage(payload)
	}
	return out
}

func rawDayIndexScore(raw json.RawMessage) (float64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, false
	}
	var score float64
	if json.Unmarshal(raw, &score) != nil {
		return 0, false
	}
	return score, true
}

func dayIndexScoreValid(payload []byte) bool {
	var top map[string]json.RawMessage
	if json.Unmarshal(payload, &top) != nil {
		return false
	}
	var idx map[string]json.RawMessage
	if json.Unmarshal(top["day_index"], &idx) != nil || idx == nil {
		return false
	}
	_, ok := rawDayIndexScore(idx["score"])
	return ok
}
