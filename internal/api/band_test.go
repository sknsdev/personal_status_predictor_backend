package api

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"psp/internal/model"
)

func TestReclassifyDayIndexDoesNotMutateLegacyBand(t *testing.T) {
	orig := &model.DayIndex{Score: 50, Band: "fair", Coverage: 85, Components: map[string]float64{"air": 100}}
	got := reclassifyDayIndex(orig)
	if got == orig || got.Band != "normal" || got.Score != 50 || got.Coverage != 85 {
		t.Fatalf("reclassified = %+v", got)
	}
	if orig.Band != "fair" {
		t.Fatalf("original band mutated to %q", orig.Band)
	}
}

func TestReclassifyConditionsPayloadPreservesScoreAndKeys(t *testing.T) {
	payload := []byte(`{"day_index":{"score":50,"band":"fair","coverage":85},"weather":{"temperature":20},"personal":{"personal_day_index":52}}`)
	got := reclassifyConditionsPayload(payload)
	if strings.Contains(string(got), `"band":"fair"`) || !strings.Contains(string(got), `"score":50`) {
		t.Fatalf("reclassified payload = %s", got)
	}
	var parsed struct {
		DayIndex struct {
			Score    float64 `json:"score"`
			Band     string  `json:"band"`
			Coverage float64 `json:"coverage"`
		} `json:"day_index"`
		Weather struct {
			Temperature float64 `json:"temperature"`
		} `json:"weather"`
		Personal struct {
			PersonalDayIndex float64 `json:"personal_day_index"`
		} `json:"personal"`
	}
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.DayIndex.Score != 50 || parsed.DayIndex.Band != "normal" || parsed.DayIndex.Coverage != 85 ||
		parsed.Weather.Temperature != 20 || parsed.Personal.PersonalDayIndex != 52 {
		t.Fatalf("parsed payload = %+v", parsed)
	}
	if !strings.Contains(string(payload), `"band":"fair"`) {
		t.Fatal("input payload mutated")
	}
}

func TestReclassifyConditionsPayloadRealZeroVersusNull(t *testing.T) {
	realZero := []byte(`{"day_index":{"score":0,"band":"fair"},"weather":{"temperature":20}}`)
	got := reclassifyConditionsPayload(realZero)
	if !strings.Contains(string(got), `"band":"extreme"`) {
		t.Fatalf("real score 0 should be reclassified: %s", got)
	}

	unchanged := []string{
		`{"day_index":{"score":null,"band":"fair"},"weather":{"temperature":20}}`,
		`{"day_index":{"band":"fair"},"weather":{"temperature":20}}`,
		`{"day_index":{"score":"bad","band":"fair"},"weather":{"temperature":20}}`,
		`{"day_index":{"score":{},"band":"fair"},"weather":{"temperature":20}}`,
		`{"day_index":null,"weather":{"temperature":20}}`,
	}
	for _, payload := range unchanged {
		got := reclassifyConditionsPayload([]byte(payload))
		if !bytes.Equal(got, []byte(payload)) {
			t.Errorf("payload changed:\n got: %s\nwant: %s", got, payload)
		}
	}
}
