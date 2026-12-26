package model

type Checklist struct {
	Consent          bool     `json:"consent"`
	Symptoms         []string `json:"symptoms"`
	Circumstances    []string `json:"circumstances,omitempty"`
	Stress           *int     `json:"stress,omitempty"`
	Fatigue          *int     `json:"fatigue,omitempty"`
	PhysicalActivity *int     `json:"physical_activity,omitempty"`
	Mood             *int     `json:"mood,omitempty"`
}

type DiaryDay struct {
	Date             string   `json:"date"`
	Submitted        string   `json:"submitted"`
	Symptoms         []string `json:"symptoms"`
	Circumstances    []string `json:"circumstances,omitempty"`
	Stress           *int     `json:"stress,omitempty"`
	Fatigue          *int     `json:"fatigue,omitempty"`
	PhysicalActivity *int     `json:"physical_activity,omitempty"`
	Mood             *int     `json:"mood,omitempty"`
}
