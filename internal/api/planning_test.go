package api

import (
	"net/http"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPlanningWindowsRouteValidation(t *testing.T) {
	ts := newAuthTestServer(t, newFakeAuthStore(), testCfg(), nil)
	for _, tc := range []struct {
		name   string
		query  string
		status int
		code   string
	}{
		{"no point", "", http.StatusBadRequest, "point_required"},
		{"half point", "?lat=55.75", http.StatusBadRequest, "point_required"},
		{"bad coords", "?lat=91&lon=37.62", http.StatusBadRequest, "point_required"},
		{"bad user id", "?user_id=nope", http.StatusBadRequest, "invalid_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := doReq(t, "GET", ts.URL+"/api/v1/planning-windows"+tc.query, nil)
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d, body=%s", resp.StatusCode, tc.status, body)
			}
			m := decodeMap(t, body)
			e, ok := m["error"].(map[string]any)
			if !ok || e["code"] != tc.code {
				t.Fatalf("error = %v, want code %s", m["error"], tc.code)
			}
		})
	}
}

func TestOpenAPIIncludesPlanningAndOfficialAlerts(t *testing.T) {
	var spec struct {
		Paths      map[string]map[string]any `yaml:"paths"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `yaml:"properties"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(openapiSpec, &spec); err != nil {
		t.Fatal(err)
	}
	path, ok := spec.Paths["/api/v1/planning-windows"]
	if !ok || path["get"] == nil {
		t.Fatal("openapi.yaml lacks GET /api/v1/planning-windows")
	}
	for _, schema := range []string{"OfficialAlert", "OfficialAlerts", "PlanningWindows", "PlanningWindow", "PlanningMetrics", "PlanningDataQuality", "PreviousDay"} {
		if _, ok := spec.Components.Schemas[schema]; !ok {
			t.Errorf("openapi.yaml lacks schema %s", schema)
		}
	}
	if _, ok := spec.Components.Schemas["Conditions"].Properties["official_alerts"]; !ok {
		t.Error("Conditions schema lacks official_alerts")
	}
	if _, ok := spec.Components.Schemas["ForecastResponse"].Properties["planning_windows"]; !ok {
		t.Error("ForecastResponse schema lacks planning_windows")
	}
	if _, ok := spec.Components.Schemas["WeeklyForecastDay"].Properties["personal_day_index"]; !ok {
		t.Error("WeeklyForecastDay schema lacks personal_day_index")
	}
	if _, ok := spec.Components.Schemas["ForecastResponse"].Properties["previous_days"]; !ok {
		t.Error("ForecastResponse schema lacks previous_days")
	}
	for _, field := range []string{"date", "day_index", "personal_day_index"} {
		if _, ok := spec.Components.Schemas["PreviousDay"].Properties[field]; !ok {
			t.Errorf("PreviousDay schema lacks %s", field)
		}
	}
}
