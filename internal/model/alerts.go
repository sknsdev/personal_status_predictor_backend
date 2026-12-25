package model

import "time"

// OfficialAlert — официальное предупреждение CAP 1.2 (Росгидромет / Meteoinfo),
// отфильтрованное по точке пользователя.
type OfficialAlert struct {
	ID          string     `json:"id"` // CAP identifier
	Event       string     `json:"event"`
	Severity    string     `json:"severity"` // Minor/Moderate/Severe/Extreme/Unknown
	Urgency     string     `json:"urgency"`
	Certainty   string     `json:"certainty"`
	MsgType     string     `json:"msg_type"` // Alert/Update/Cancel
	Headline    string     `json:"headline"`
	Description string     `json:"description"`
	Instruction string     `json:"instruction,omitempty"`
	Area        string     `json:"area"`
	Onset       *time.Time `json:"onset,omitempty"`
	Expires     *time.Time `json:"expires,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Source      string     `json:"source"` // "Росгидромет / Meteoinfo"
	URL         string     `json:"url"`    // original CAP document URL
}

// OfficialAlerts — блок официальных предупреждений для точки.
type OfficialAlerts struct {
	FetchedAt time.Time       `json:"fetched_at"`
	SourceURL string          `json:"source_url"`
	Alerts    []OfficialAlert `json:"alerts"` // never null, [] when empty
}
