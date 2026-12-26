package model

// IssuedIndexMetrics compares an issued index value (base day_index or
// personal_day_index) with actual ratings on dates where that index is present.
// Mean/last baselines use the same comparable dates as the index.
type IssuedIndexMetrics struct {
	Count                  int      `json:"count"`
	MAE                    float64  `json:"mae"`
	Bias                   float64  `json:"bias"`
	MeanBaselineMAE        *float64 `json:"mean_baseline_mae,omitempty"`
	LastBaselineMAE        *float64 `json:"last_baseline_mae,omitempty"`
	DirectionAccuracy      *float64 `json:"direction_accuracy,omitempty"`
	LowDayRecall           *float64 `json:"low_day_recall,omitempty"`
	RelativeGainMean       *float64 `json:"relative_gain_vs_mean,omitempty"`
	RelativeGainLast       *float64 `json:"relative_gain_vs_last,omitempty"`
	RelativeGainPrediction *float64 `json:"relative_gain_vs_prediction,omitempty"`
}

// PersonalAudit compares the base day_index and personal.personal_day_index
// issued for target dates with the ratings later submitted for those dates.
type PersonalAudit struct {
	RefreshedDays    int                 `json:"refreshed_days"`
	MeanMaxDrift     *float64            `json:"mean_max_drift,omitempty"`
	DayIndex         *IssuedIndexMetrics `json:"day_index,omitempty"`
	PersonalDayIndex *IssuedIndexMetrics `json:"personal_day_index,omitempty"`
	ComparableCount  int                 `json:"comparable_count"`
	PersonalGain     *float64            `json:"personal_gain_vs_day_index,omitempty"`
}

// IssuedReplayReport extends IssuedReplayMetrics with the personal index audit.
// The embedded metrics stay flat in JSON to keep issued_replay backward compatible.
type IssuedReplayReport struct {
	IssuedReplayMetrics
	PersonalAudit *PersonalAudit `json:"personal_audit,omitempty"`
}
