package wellbeing

import (
	"math"
	"time"
)

// ReplayMetrics оценивает связь с наблюдавшимися условиями. Для проверки
// точности метеопрогноза понадобились бы сохранённые прогнозы накануне.
type ReplayMetrics struct {
	Days      int             `json:"days"`
	BadDays   int             `json:"bad_days"`
	Changes   int             `json:"changes"`
	MAE       float64         `json:"mae"`
	Bias      float64         `json:"bias"`
	Baseline  float64         `json:"baseline_mae"`
	Recall    *float64        `json:"bad_day_recall"`
	Miss      *float64        `json:"bad_day_above_75"`
	Direction *float64        `json:"direction_accuracy"`
	Gain      *float64        `json:"relative_gain"`
	Meets     map[string]bool `json:"meets_targets"`
}

// Последние 30 оценённых дат. Обучение использует только уже полученные
// оценки. Пропущенные дни и одинаковые оценки не образуют пару для тренда.
func Replay(samples []TrainSample) *ReplayMetrics {
	m := &ReplayMetrics{}
	var hits, misses, correct int
	var prevDay time.Time
	var prevActual, prevPred float64
	for i := max(5, len(samples)-30); i < len(samples); i++ {
		s := samples[i]
		day, err := time.Parse(time.DateOnly, s.Day)
		if err != nil || len(s.X) < 2 {
			continue
		}
		train := make([]TrainSample, 0, i)
		var sum float64
		for _, p := range samples[:i] {
			if p.Day < s.Day && p.Submitted != "" && p.Submitted < s.Day {
				train = append(train, p)
				sum += p.Y
			}
		}
		if len(train) < 5 {
			continue
		}
		pred, _ := Predict(train, s.X, s.X[1]*20)
		m.Days++
		m.MAE += math.Abs(pred.Value - s.Y)
		m.Bias += pred.Value - s.Y
		m.Baseline += math.Abs(sum/float64(len(train)) - s.Y)
		if s.Y < 40 {
			m.BadDays++
			if pred.Value < 40 {
				hits++
			}
			if pred.Value > 75 {
				misses++
			}
		}
		if day.Sub(prevDay) == 24*time.Hour && prevActual != s.Y {
			m.Changes++
			if (s.Y-prevActual)*(pred.Value-prevPred) > 0 {
				correct++
			}
		}
		prevDay, prevActual, prevPred = day, s.Y, pred.Value
	}
	if m.Days == 0 {
		return nil
	}
	m.MAE /= float64(m.Days)
	m.Bias /= float64(m.Days)
	m.Baseline /= float64(m.Days)
	m.Meets = map[string]bool{"mae": m.MAE <= 12, "bias": math.Abs(m.Bias) <= 5}
	ratio := func(a, b int) *float64 { v := float64(a) / float64(b); return &v }
	if m.BadDays > 0 {
		m.Recall = ratio(hits, m.BadDays)
		m.Miss = ratio(misses, m.BadDays)
		m.Meets["bad_day_recall"] = *m.Recall >= 0.8
		m.Meets["bad_day_above_75"] = *m.Miss <= 0.05
	}
	if m.Changes > 0 {
		m.Direction = ratio(correct, m.Changes)
		m.Meets["direction_accuracy"] = *m.Direction >= 0.7
	}
	if m.Baseline > 0 {
		gain := 1 - m.MAE/m.Baseline
		m.Gain = &gain
		m.Meets["relative_gain"] = gain >= 0.15
	}
	return m
}
