package source

import (
	"context"
	"errors"
	"testing"
	"time"

	"psp/internal/model"
)

// fakeSource — источник с программируемым поведением: тесты реестра
// не ходят в сеть.
type fakeSource struct {
	n     string
	apply func(m *model.Conditions)
	err   error
}

func (f *fakeSource) name() string { return f.n }

func (f *fakeSource) run(context.Context, *Aggregator, float64, float64) (func(*model.Conditions), error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.apply, nil
}

func (f *fakeSource) warm(context.Context, *Aggregator) {}

// TestConditionsFanOut — работающий источник применяет значение,
// отказавший попадает в Errors и не рушит остальные блоки.
func TestConditionsFanOut(t *testing.T) {
	a := &Aggregator{gridStep: 0.05}
	a.sources = []runtimeSource{
		&fakeSource{n: "ok", apply: func(m *model.Conditions) {
			m.Weather = &model.Weather{Timezone: "Europe/Riga"}
		}},
		&fakeSource{n: "boom", err: errors.New("source down")},
	}

	conds := a.Conditions(context.Background(), 56.95, 24.10)

	if conds.Weather == nil || conds.Weather.Timezone != "Europe/Riga" {
		t.Fatalf("working source must apply its value, got %+v", conds.Weather)
	}
	if conds.Errors["boom"] != "source down" {
		t.Fatalf("failing source must land in Errors, got %+v", conds.Errors)
	}
	if _, has := conds.Errors["ok"]; has {
		t.Fatal("working source must not produce an error")
	}
	if conds.DayIndex == nil {
		t.Fatal("day index must always be computed")
	}
}

// TestConditionsAllFail — при отказе всех источников ответ всё равно
// валиден: пустые блоки, все ошибки в Errors.
func TestConditionsAllFail(t *testing.T) {
	a := &Aggregator{gridStep: 0.05}
	a.sources = []runtimeSource{
		&fakeSource{n: "one", err: errors.New("nope")},
		&fakeSource{n: "two", err: errors.New("nah")},
	}
	conds := a.Conditions(context.Background(), 1, 2)
	if conds.Weather != nil {
		t.Fatal("no weather expected")
	}
	if conds.DayIndex != nil {
		t.Fatal("no score when all sources fail")
	}
	if len(conds.Errors) != 2 {
		t.Fatalf("two errors expected, got %v", conds.Errors)
	}
}

// TestGridKey — соседние точки внутри одной ячейки сетки дают один ключ.
func TestGridKey(t *testing.T) {
	a := &Aggregator{gridStep: 0.05}
	k1 := a.gridKey(55.7558, 37.6173)
	k2 := a.gridKey(55.75, 37.60)
	if k1 != k2 {
		t.Fatalf("grid keys of neighboring points differ: %q vs %q", k1, k2)
	}
}

// TestTimezoneAt — таймзона берётся из кэша погоды; при отказе источника — UTC.
func TestTimezoneAt(t *testing.T) {
	a := &Aggregator{gridStep: 0.05, client: NewClient(time.Second)}
	a.weather = newPointSource("weather", time.Minute,
		func(ctx context.Context, c *Client, lat, lon float64) (*model.Weather, error) {
			return &model.Weather{Timezone: "America/New_York"}, nil
		},
		func(m *model.Conditions, w *model.Weather) { m.Weather = w },
	)
	if got := a.TimezoneAt(context.Background(), 40.71, -74.01); got != "America/New_York" {
		t.Fatalf("TimezoneAt = %q, want America/New_York", got)
	}

	// тот же источник, но недоступный
	a2 := &Aggregator{gridStep: 0.05, client: NewClient(time.Second)}
	a2.weather = newPointSource("weather", time.Minute,
		func(ctx context.Context, c *Client, lat, lon float64) (*model.Weather, error) {
			return nil, errors.New("weather source down")
		},
		func(m *model.Conditions, w *model.Weather) { m.Weather = w },
	)
	if got := a2.TimezoneAt(context.Background(), 40.71, -74.01); got != "UTC" {
		t.Fatalf("TimezoneAt fallback = %q, want UTC", got)
	}
}
