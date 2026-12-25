package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"psp/internal/config"
	"psp/internal/model"
)

const testAlertFeed = `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Meteoinfo CAP</title>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-1</id>
    <updated>2026-12-25T09:30:00Z</updated>
    <link rel="alternate" type="text/html" href="https://meteoinfo.ru/alert/1"/>
    <link rel="related" type="application/cap+xml" href="/cap/1.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-2</id>
    <updated>2026-12-25T08:00:00Z</updated>
    <link rel="enclosure" type="application/cap+xml" href="https://meteoinfo.ru/cap/2.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-3</id>
    <updated>2026-12-25T07:00:00Z</updated>
    <link rel="alternate" type="application/cap+xml" href="https://meteoinfo.ru/cap/3.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-4</id>
    <updated>2026-12-25T06:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/4.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-5</id>
    <updated>2026-12-25T05:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/5.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-6</id>
    <updated>2026-12-25T04:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/6.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-7</id>
    <updated>2026-12-25T03:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/7.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-8</id>
    <updated>2026-12-25T02:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/8.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-9</id>
    <updated>2026-12-25T01:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/9.xml"/>
  </entry>
  <entry>
    <id>tag:meteoinfo.ru,2026:cap-10</id>
    <updated>2026-12-25T00:00:00Z</updated>
    <link href="https://meteoinfo.ru/cap/10.xml"/>
  </entry>
</feed>`

func capDocFixture(identifier, status, msgType, severity, event, expires, areas string) string {
	expiresXML := ""
	if expires != "" {
		expiresXML = "<expires>" + expires + "</expires>"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<alert xmlns="urn:oasis:names:tc:emergency:cap:1.2">
  <identifier>%s</identifier>
  <sender>meteoinfo@test</sender>
  <sent>2026-12-25T09:00:00+03:00</sent>
  <status>%s</status>
  <msgType>%s</msgType>
  <scope>Public</scope>
  <info>
    <language>en-US</language>
    <category>Met</category>
    <event>English event</event>
    <urgency>Expected</urgency>
    <severity>%s</severity>
    <certainty>Likely</certainty>
    <headline>English headline</headline>
    <description>English description</description>
  </info>
  <info>
    <language>ru-RU</language>
    <category>Met</category>
    <event>%s</event>
    <urgency>Immediate</urgency>
    <severity>%s</severity>
    <certainty>Observed</certainty>
    <onset>2026-12-25T10:00:00+03:00</onset>
    %s
    <headline>Заголовок %s</headline>
    <description>Описание %s</description>
    <instruction>Инструкция %s</instruction>
    <parameter><valueName>test</valueName><value>1</value></parameter>
    %s
  </info>
</alert>`, identifier, status, msgType, severity, event, severity, expiresXML, identifier, identifier, identifier, areas)
}

func alertsFixtureTransport(t *testing.T) weatherTransport {
	t.Helper()
	return weatherTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/hmc-output/cap/cap-feed/ru/atom.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(testAlertFeed))}, nil
		case "/cap/1.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-1", "Actual", "Alert", "Severe", "Сильный снег",
				"2026-12-25T18:00:00+03:00",
				`<area><areaDesc>Москва</areaDesc><circle>55.75,37.62 30</circle></area>
				 <area><areaDesc>Дальний Восток</areaDesc><polygon>43.0,131.0 44.0,131.0 44.0,132.0 43.0,132.0 43.0,131.0</polygon></area>`)))}, nil
		case "/cap/2.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-2", "Actual", "Alert", "Extreme", "Ураган",
				"2026-12-25T20:00:00+03:00",
				`<area><areaDesc>Московская область</areaDesc><polygon>55.0,37.0 56.0,37.0 56.0,38.0 55.0,38.0 55.0,37.0</polygon></area>`)))}, nil
		case "/cap/3.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<alert><info><broken></alert>`))}, nil
		case "/cap/4.xml":
			return nil, errors.New("upstream error")
		case "/cap/5.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-5", "Actual", "Alert", "Severe", "Без геометрии",
				"2026-12-25T20:00:00+03:00",
				`<area><areaDesc>Неизвестный регион</areaDesc></area>`)))}, nil
		case "/cap/6.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-6", "Actual", "Alert", "Severe", "Истёк",
				"2026-12-25T10:00:00Z",
				`<area><areaDesc>Москва</areaDesc><circle>55.75,37.62 30</circle></area>`)))}, nil
		case "/cap/7.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-7", "Actual", "Cancel", "Severe", "Отмена",
				"2026-12-25T20:00:00+03:00",
				`<area><areaDesc>Москва</areaDesc><circle>55.75,37.62 30</circle></area>`)))}, nil
		case "/cap/8.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-8", "Exercise", "Alert", "Severe", "Учения",
				"2026-12-25T20:00:00+03:00",
				`<area><areaDesc>Москва</areaDesc><circle>55.75,37.62 30</circle></area>`)))}, nil
		case "/cap/9.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-9", "Actual", "Alert", "Extreme", "Чужой регион",
				"2026-12-25T20:00:00+03:00",
				`<area><areaDesc>Калининград</areaDesc><circle>10.0,10.0 20</circle></area>`)))}, nil
		case "/cap/10.xml":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(capDocFixture(
				"CAP-10", "Actual", "Update", "Moderate", "Без срока",
				"",
				`<area><areaDesc>Москва и область</areaDesc><circle>55.75,37.62 50</circle></area>`)))}, nil
		default:
			t.Fatalf("unexpected request: %s", r.URL.String())
			return nil, errors.New("unexpected")
		}
	})
}

func TestOfficialAlertsFixtureParsingAndPointFilter(t *testing.T) {
	c := NewClient(time.Second)
	c.http.Transport = alertsFixtureTransport(t)
	snap, err := c.fetchOfficialAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Битые CAP-документы (3 — XML, 4 — сеть) пропущены, остальные разобраны.
	if len(snap.records) != 8 {
		t.Fatalf("expected 8 parsed docs, got %d", len(snap.records))
	}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	alerts := filterOfficialAlerts(snap, 55.75, 37.62, now)
	if alerts.Alerts == nil {
		t.Fatal("alerts must never be nil")
	}
	if len(alerts.Alerts) != 3 {
		t.Fatalf("expected 3 active located alerts, got %d: %+v", len(alerts.Alerts), alerts.Alerts)
	}
	if alerts.SourceURL != officialAlertsFeedURL || alerts.FetchedAt.IsZero() {
		t.Fatalf("envelope: %+v", alerts)
	}
	// Сортировка: Extreme → Severe → Moderate.
	if alerts.Alerts[0].ID != "CAP-2" || alerts.Alerts[1].ID != "CAP-1" || alerts.Alerts[2].ID != "CAP-10" {
		t.Fatalf("severity order: %+v", []string{alerts.Alerts[0].ID, alerts.Alerts[1].ID, alerts.Alerts[2].ID})
	}
	severe := alerts.Alerts[1]
	if severe.Event != "Сильный снег" || severe.Severity != "Severe" || severe.Urgency != "Immediate" ||
		severe.Certainty != "Observed" || severe.MsgType != "Alert" ||
		severe.Headline != "Заголовок CAP-1" || severe.Description != "Описание CAP-1" ||
		severe.Instruction != "Инструкция CAP-1" || severe.Area != "Москва" ||
		severe.Source != officialAlertsSourceName || severe.URL != "https://meteoinfo.ru/cap/1.xml" {
		t.Fatalf("severe alert fields: %+v", severe)
	}
	if severe.Onset == nil || !severe.Onset.Equal(time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("onset: %v", severe.Onset)
	}
	if severe.Expires == nil || !severe.Expires.Equal(time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("expires: %v", severe.Expires)
	}
	if !severe.UpdatedAt.Equal(time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("updated_at: %v", severe.UpdatedAt)
	}
	if alerts.Alerts[0].Area != "Московская область" {
		t.Fatalf("polygon area: %+v", alerts.Alerts[0])
	}
	if alerts.Alerts[2].Expires != nil || alerts.Alerts[2].MsgType != "Update" {
		t.Fatalf("missing expires must be allowed: %+v", alerts.Alerts[2])
	}
	// Вне зоны действия — пустой, но не nil список.
	far := filterOfficialAlerts(snap, 0, 0, now)
	if far.Alerts == nil || len(far.Alerts) != 0 {
		t.Fatalf("far point: %+v", far.Alerts)
	}
}

func TestOfficialAlertsFilterDedupSortAndCap(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	expires := now.Add(2 * time.Hour)
	mk := func(id, severity string, exp *time.Time) officialAlertRecord {
		return officialAlertRecord{
			alert: model.OfficialAlert{
				ID: id, Event: "event", Severity: severity, Source: officialAlertsSourceName, Expires: exp,
			},
			status:  "Actual",
			msgType: "Alert",
			areas: []officialAlertArea{{
				desc:    "Зона " + id,
				circles: []officialAlertCircle{{lat: 0, lon: 0, radiusKm: 100}},
			}},
		}
	}
	severities := []string{"Minor", "Moderate", "Severe", "Extreme", "Unknown"}
	var records []officialAlertRecord
	for i := 0; i < 12; i++ {
		exp := expires.Add(time.Duration(i) * time.Minute)
		records = append(records, mk(fmt.Sprintf("ID-%02d", i), severities[i%len(severities)], &exp))
	}
	// Дубликат по CAP identifier.
	records = append(records, mk("ID-00", "Extreme", &expires))
	snap := &officialAlertsSnapshot{fetchedAt: now, sourceURL: "feed", records: records}
	out := filterOfficialAlerts(snap, 0, 0, now)
	if len(out.Alerts) != 10 {
		t.Fatalf("expected cap of 10 alerts, got %d", len(out.Alerts))
	}
	seen := map[string]bool{}
	prevRank := 5
	for _, a := range out.Alerts {
		if seen[a.ID] {
			t.Fatalf("duplicate alert id %s", a.ID)
		}
		seen[a.ID] = true
		r := severityRank(a.Severity)
		if r > prevRank {
			t.Fatalf("alerts not sorted by severity: %+v", out.Alerts)
		}
		prevRank = r
	}
}

func TestOfficialAlertsFeedFailureLandsInConditionsErrors(t *testing.T) {
	a := NewAggregator(config.Config{
		HTTPTimeout: 50 * time.Millisecond, GridStep: 0.05,
		WeatherTTL: time.Minute, AQTTL: time.Minute, GlobalTTL: time.Minute,
		ClimateTTL: time.Hour, ForecastTTL: time.Hour,
		SeismicRadiusKm: 1000, SeismicLimit: 10, OpenAQRadiusM: 25000,
	})
	a.client.http.Transport = weatherTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})
	conds := a.Conditions(context.Background(), 55.75, 37.62)
	if conds.Errors["official_alerts"] == "" {
		t.Fatalf("feed failure must be reported under official_alerts: %+v", conds.Errors)
	}
	if conds.OfficialAlerts != nil {
		t.Fatalf("failed source must not set block: %+v", conds.OfficialAlerts)
	}
	// Имена источников уникальны (ключ Errors/кэша/метрики).
	names := map[string]bool{}
	for _, src := range a.sources {
		if names[src.name()] {
			t.Fatalf("duplicate source name %q", src.name())
		}
		names[src.name()] = true
	}
	if !names["official_alerts"] {
		t.Fatal("official_alerts source is not registered")
	}
}

func TestParseAlertFeedKeepsFortyNewest(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">`)
	base := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 45; i++ {
		ts := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&b, `<entry><id>e%d</id><updated>%s</updated><link rel="alternate" type="application/cap+xml" href="https://meteoinfo.ru/cap/%d.xml"/></entry>`, i, ts, i)
	}
	b.WriteString(`</feed>`)
	entries, err := parseAlertFeed([]byte(b.String()), officialAlertsFeedURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != officialAlertsMaxEntries {
		t.Fatalf("expected %d entries, got %d", officialAlertsMaxEntries, len(entries))
	}
	if entries[0].ID != "e44" || entries[len(entries)-1].ID != "e5" {
		t.Fatalf("expected newest 40 entries, got first=%s last=%s", entries[0].ID, entries[len(entries)-1].ID)
	}
	if entries[0].Link != "https://meteoinfo.ru/cap/44.xml" {
		t.Fatalf("link resolution: %s", entries[0].Link)
	}
}

func TestParseCAPTimeVariants(t *testing.T) {
	cases := map[string]time.Time{
		"2026-12-25T09:00:00+03:00": time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC),
		"2026-12-25T09:00:00+0300":  time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC),
		"2026-12-25T09:00:00Z":      time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC),
		"2026-12-25T09:00:00":       time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC),
		"2026-12-25 09:00:00+03:00": time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC),
	}
	for raw, want := range cases {
		got := parseCAPTime(raw)
		if got == nil || !got.Equal(want) {
			t.Errorf("parseCAPTime(%q) = %v, want %v", raw, got, want)
		}
	}
	if parseCAPTime("") != nil || parseCAPTime("not-a-time") != nil {
		t.Fatal("invalid times must be nil")
	}
	if normalizeSeverity(" severe ") != "Severe" || normalizeSeverity("bogus") != "Unknown" {
		t.Fatal("severity normalization")
	}
}
