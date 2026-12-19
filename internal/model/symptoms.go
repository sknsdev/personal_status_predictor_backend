package model

type Checklist struct {
	Consent       bool     `json:"consent"`
	Symptoms      []string `json:"symptoms"`
	Circumstances []string `json:"circumstances,omitempty"`
}

type DiaryDay struct {
	Date          string   `json:"date"`
	Submitted     string   `json:"submitted"`
	Symptoms      []string `json:"symptoms"`
	Circumstances []string `json:"circumstances,omitempty"`
}
