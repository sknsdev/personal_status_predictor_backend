package i18n

import (
	"strings"
	"testing"

	"psp/internal/wellbeing"
)

func TestNegotiate(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"", Default},
		{"ru-RU,ru;q=0.9,en;q=0.8", "ru"},
		{"en-US,en;q=0.9", "en"},
		{"fr-FR,fr;q=0.9,en;q=0.5", "en"}, // язык не поддержан → fallback внутри списка
		{"*", Default},
		{"*;q=0.5, ru;q=0.9", "ru"}, // ru выше, чем *
		{"de-DE", Default},          // ничего не поддержано
		{"ru", "ru"},
		{"RU_ru", "ru"},              // регистр и нижнее подчёркивание
		{"xx-XX,ru;q=0.2", "ru"},     // мусорный тег игнорируется
		{"en;q=0", Default},          // q=0 — язык отвергнут
		{"ru;q=abc", Default},        // битый q → 0 → язык отвергнут
		{"en;q=1.0, ru;q=0.9", "en"}, // порядок приоритета сохранён
		{"  en-US,en;q=0.8  ", "en"}, // пробелы
	}
	for _, c := range cases {
		if got := Negotiate(c.header); got != c.want {
			t.Errorf("Negotiate(%q) = %q, want %q", c.header, got, c.want)
		}
	}
}

func TestNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ru-RU", "ru"},
		{"EN-us", "en"},
		{"ru", "ru"},
		{"  de-CH  ", "de"},
		{"", ""},
		{"xx_yy", "xx"},
	}
	for _, c := range cases {
		if got := normalize(c.in); got != c.want {
			t.Errorf("normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestParseQ(t *testing.T) {
	cases := []struct {
		in   string
		want float64
	}{
		{"1", 1},
		{"0.9", 0.9},
		{".5", 0.5},
		{"0", 0},
		{"abc", 0},
		{"2.5", 1}, // капается в 1
		{"", 0},
	}
	for _, c := range cases {
		if got := parseQ(c.in); got != c.want {
			t.Errorf("parseQ(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestGetFallback(t *testing.T) {
	if got := Get("fr").Language; got != Default {
		t.Errorf("Get(fr).Language = %q, want %q", got, Default)
	}
	if got := Get("ru").Language; got != "ru" {
		t.Errorf("Get(ru).Language = %q, want ru", got)
	}
}

func TestMessage(t *testing.T) {
	ru := Message("ru", "user_not_found")
	if ru != "пользователь не найден" {
		t.Errorf("ru user_not_found = %q", ru)
	}
	en := Message("en", "user_not_found")
	if en != "user not found" {
		t.Errorf("en user_not_found = %q", en)
	}
	if got := Message("ru", "no_such_code"); got != "no_such_code" {
		t.Errorf("unknown code must pass through, got %q", got)
	}
}

func TestFactorCatalogCompleteness(t *testing.T) {
	// все факторы, которые может вернуть индекс качества дня
	ids := []string{
		"pressure_deviation", "pressure_trend", "cold", "heat", "dry_air",
		"humid_air", "wind", "uv", "short_daylight", "precipitation",
		"air_quality", "pm2_5", "pollen", "geomagnetic_kp", "solar_xray",
		"seismic", "smoke",
	}
	for _, lang := range Supported() {
		c := Get(lang)
		for _, id := range ids {
			if _, ok := c.Factors[id]; !ok {
				t.Errorf("factor %q missing in catalog %q", id, lang)
			}
		}
	}
}

func TestPersonalMLFactorCatalogCompleteness(t *testing.T) {
	// все имена personal.ml_factors (wellbeing.PersonalFeatureNames + LevelOnly)
	ids := append([]string{}, wellbeing.PersonalFeatureNames...)
	ids = append(ids, "personal_level", "index_sensitivity")
	for _, lang := range Supported() {
		c := Get(lang)
		for _, id := range ids {
			label, ok := c.Factors[id]
			if !ok || strings.TrimSpace(label) == "" {
				t.Errorf("personal ML factor %q missing or empty in catalog %q", id, lang)
			}
		}
	}
}
