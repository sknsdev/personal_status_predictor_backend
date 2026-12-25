package source

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"psp/internal/model"
)

// alerts.go — официальные предупреждения CAP 1.2 Росгидромета (Meteoinfo):
// Atom-лента → связанные CAP XML-документы → фильтр по точке пользователя.
// Источник глобальный (лента одна на мир), без API-ключа; ошибка ленты
// попадает в Conditions.Errors["official_alerts"], битые CAP-документы
// пропускаются.

const (
	officialAlertsFeedURL     = "https://meteoinfo.ru/hmc-output/cap/cap-feed/ru/atom.xml"
	officialAlertsSourceName  = "Росгидромет / Meteoinfo"
	officialAlertsMaxEntries  = 40
	officialAlertsWorkers     = 6
	officialAlertsTimeout     = 25 * time.Second
	officialAlertsMaxPerPoint = 10
)

type alertFeedEntry struct {
	ID      string
	Updated time.Time
	Link    string
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	ID      string     `xml:"id"`
	Updated string     `xml:"updated"`
	Links   []atomLink `xml:"link"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

// officialAlertsSnapshot — закэшированное глобальное состояние: все
// разобранные алерты с геометрией; фильтрация по точке — в apply.
type officialAlertsSnapshot struct {
	fetchedAt time.Time
	sourceURL string
	records   []officialAlertRecord
}

type officialAlertRecord struct {
	alert   model.OfficialAlert
	status  string
	msgType string
	areas   []officialAlertArea
}

type officialAlertArea struct {
	desc     string
	circles  []officialAlertCircle
	polygons [][][2]float64 // [lat, lon]
}

type officialAlertCircle struct {
	lat, lon, radiusKm float64
}

type capAlert struct {
	Identifier string    `xml:"identifier"`
	Sent       string    `xml:"sent"`
	Status     string    `xml:"status"`
	MsgType    string    `xml:"msgType"`
	Info       []capInfo `xml:"info"`
}

type capInfo struct {
	Language    string    `xml:"language"`
	Event       string    `xml:"event"`
	Urgency     string    `xml:"urgency"`
	Severity    string    `xml:"severity"`
	Certainty   string    `xml:"certainty"`
	Onset       string    `xml:"onset"`
	Expires     string    `xml:"expires"`
	Headline    string    `xml:"headline"`
	Description string    `xml:"description"`
	Instruction string    `xml:"instruction"`
	Areas       []capArea `xml:"area"`
}

type capArea struct {
	Desc     string   `xml:"areaDesc"`
	Circles  []string `xml:"circle"`
	Polygons []string `xml:"polygon"`
}

func (c *Client) fetchOfficialAlerts(ctx context.Context) (*officialAlertsSnapshot, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, officialAlertsTimeout)
	defer cancel()
	feedBody, err := doGet(fetchCtx, c.http, officialAlertsFeedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("official_alerts: %w", err)
	}
	entries, err := parseAlertFeed(feedBody, officialAlertsFeedURL)
	if err != nil {
		return nil, fmt.Errorf("official_alerts: %w", err)
	}

	results := make([][]*officialAlertRecord, len(entries))
	sem := make(chan struct{}, officialAlertsWorkers)
	var wg sync.WaitGroup
	for i, entry := range entries {
		if entry.Link == "" {
			continue
		}
		wg.Add(1)
		go func(i int, entry alertFeedEntry) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-fetchCtx.Done():
				return
			}
			defer func() { <-sem }()
			body, err := doGet(fetchCtx, c.http, entry.Link, nil)
			if err != nil {
				return // один битый документ не должен ронять источник
			}
			rec, err := parseCAPAlert(body, entry.Link, entry.Updated)
			if err != nil || rec == nil {
				return
			}
			results[i] = append(results[i], rec)
		}(i, entry)
	}
	wg.Wait()

	snap := &officialAlertsSnapshot{
		fetchedAt: time.Now().UTC(),
		sourceURL: officialAlertsFeedURL,
		records:   make([]officialAlertRecord, 0, len(entries)),
	}
	for _, part := range results {
		for _, rec := range part {
			if rec != nil {
				snap.records = append(snap.records, *rec)
			}
		}
	}
	return snap, nil
}

func parseAlertFeed(body []byte, feedURL string) ([]alertFeedEntry, error) {
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}))
	var feed atomFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("parse atom feed: %w", err)
	}
	entries := make([]alertFeedEntry, 0, len(feed.Entries))
	for _, e := range feed.Entries {
		var updated time.Time
		if t := parseCAPTime(e.Updated); t != nil {
			updated = t.UTC()
		}
		entries = append(entries, alertFeedEntry{
			ID:      strings.TrimSpace(e.ID),
			Updated: updated,
			Link:    chooseAlertLink(e, feedURL),
		})
	}
	// Новые первыми; записи без даты сохраняют порядок ленты в конце.
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i].Updated, entries[j].Updated
		if a.IsZero() != b.IsZero() {
			return !a.IsZero()
		}
		if a.IsZero() {
			return false
		}
		return a.After(b)
	})
	if len(entries) > officialAlertsMaxEntries {
		entries = entries[:officialAlertsMaxEntries]
	}
	return entries, nil
}

func chooseAlertLink(e atomEntry, feedURL string) string {
	base, _ := url.Parse(feedURL)
	resolve := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ""
		}
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		if base != nil {
			u = base.ResolveReference(u)
		}
		return u.String()
	}
	var capLink, altLink, anyLink string
	for _, l := range e.Links {
		href := l.Href
		if href == "" {
			href = strings.TrimSpace(l.Text)
		}
		if href == "" {
			continue
		}
		resolved := resolve(href)
		if resolved == "" {
			continue
		}
		lt := strings.ToLower(l.Type)
		lr := strings.ToLower(l.Rel)
		path := strings.ToLower(strings.TrimSpace(l.Href))
		if strings.Contains(lt, "cap") || strings.HasSuffix(path, ".xml") {
			if capLink == "" {
				capLink = resolved
			}
			continue
		}
		if lr == "alternate" || lr == "enclosure" {
			if altLink == "" {
				altLink = resolved
			}
			continue
		}
		if anyLink == "" {
			anyLink = resolved
		}
	}
	for _, candidate := range []string{capLink, altLink, anyLink} {
		if candidate != "" {
			return candidate
		}
	}
	if strings.HasPrefix(strings.TrimSpace(e.ID), "http://") || strings.HasPrefix(strings.TrimSpace(e.ID), "https://") {
		return resolve(e.ID)
	}
	return ""
}

func parseCAPAlert(body []byte, sourceURL string, fallbackUpdated time.Time) (*officialAlertRecord, error) {
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}))
	if len(body) == 0 {
		return nil, fmt.Errorf("cap: empty document")
	}
	var doc capAlert
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("cap: %w", err)
	}
	if len(doc.Info) == 0 {
		return nil, fmt.Errorf("cap: no info block")
	}
	info := chooseCAPInfo(doc.Info)
	updated := parseCAPTime(doc.Sent)
	if updated == nil {
		if !fallbackUpdated.IsZero() {
			t := fallbackUpdated.UTC()
			updated = &t
		} else {
			t := time.Now().UTC()
			updated = &t
		}
	}
	alert := model.OfficialAlert{
		ID:          strings.TrimSpace(doc.Identifier),
		Event:       strings.TrimSpace(info.Event),
		Severity:    normalizeSeverity(info.Severity),
		Urgency:     normalizeUrgency(info.Urgency),
		Certainty:   normalizeCertainty(info.Certainty),
		MsgType:     normalizeMsgType(doc.MsgType),
		Headline:    strings.TrimSpace(info.Headline),
		Description: strings.TrimSpace(info.Description),
		Instruction: strings.TrimSpace(info.Instruction),
		Onset:       parseCAPTime(info.Onset),
		Expires:     parseCAPTime(info.Expires),
		UpdatedAt:   updated.UTC(),
		Source:      officialAlertsSourceName,
		URL:         sourceURL,
	}
	if alert.ID == "" {
		alert.ID = sourceURL
	}
	rec := &officialAlertRecord{
		alert:   alert,
		status:  strings.TrimSpace(doc.Status),
		msgType: strings.TrimSpace(doc.MsgType),
		areas:   parseCAPAreas(info.Areas),
	}
	return rec, nil
}

func chooseCAPInfo(infos []capInfo) capInfo {
	for _, info := range infos {
		lang := strings.ToLower(strings.TrimSpace(info.Language))
		if lang == "ru" || strings.HasPrefix(lang, "ru-") || strings.HasPrefix(lang, "ru_") {
			return info
		}
	}
	return infos[0]
}

func parseCAPAreas(raw []capArea) []officialAlertArea {
	out := make([]officialAlertArea, 0, len(raw))
	for _, a := range raw {
		area := officialAlertArea{desc: strings.TrimSpace(a.Desc)}
		for _, circle := range a.Circles {
			if c, ok := parseCAPCircle(circle); ok {
				area.circles = append(area.circles, c)
			}
		}
		for _, polygon := range a.Polygons {
			if p := parseCAPPolygon(polygon); len(p) >= 3 {
				area.polygons = append(area.polygons, p)
			}
		}
		out = append(out, area)
	}
	return out
}

func parseCAPCircle(raw string) (officialAlertCircle, bool) {
	fields := strings.Fields(raw)
	if len(fields) < 2 {
		return officialAlertCircle{}, false
	}
	coords := strings.Split(fields[0], ",")
	if len(coords) != 2 {
		return officialAlertCircle{}, false
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(coords[0]), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(coords[1]), 64)
	radius, err3 := strconv.ParseFloat(strings.TrimSpace(fields[1]), 64)
	if err1 != nil || err2 != nil || err3 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 || radius < 0 {
		return officialAlertCircle{}, false
	}
	return officialAlertCircle{lat: lat, lon: lon, radiusKm: radius}, true
}

func parseCAPPolygon(raw string) [][2]float64 {
	fields := strings.Fields(raw)
	if len(fields) < 3 {
		return nil
	}
	points := make([][2]float64, 0, len(fields))
	for _, field := range fields {
		coords := strings.Split(field, ",")
		if len(coords) != 2 {
			return nil
		}
		lat, err1 := strconv.ParseFloat(strings.TrimSpace(coords[0]), 64)
		lon, err2 := strconv.ParseFloat(strings.TrimSpace(coords[1]), 64)
		if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			return nil
		}
		points = append(points, [2]float64{lat, lon})
	}
	return points
}

func pointInPolygon(lat, lon float64, poly [][2]float64) bool {
	inside := false
	n := len(poly)
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		yi, xi := poly[i][0], poly[i][1]
		yj, xj := poly[j][0], poly[j][1]
		if (yi > lat) != (yj > lat) {
			x := (xj-xi)*(lat-yi)/(yj-yi) + xi
			if lon < x {
				inside = !inside
			}
		}
	}
	return inside
}

func parseCAPTime(raw string) *time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02T15:04:05Z0700",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05Z0700",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return &t
		}
	}
	return nil
}

func normalizeSeverity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "minor":
		return "Minor"
	case "moderate":
		return "Moderate"
	case "severe":
		return "Severe"
	case "extreme":
		return "Extreme"
	default:
		return "Unknown"
	}
}

func normalizeUrgency(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "immediate":
		return "Immediate"
	case "expected":
		return "Expected"
	case "future":
		return "Future"
	case "past":
		return "Past"
	default:
		return "Unknown"
	}
}

func normalizeCertainty(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "observed":
		return "Observed"
	case "likely":
		return "Likely"
	case "possible":
		return "Possible"
	case "unlikely":
		return "Unlikely"
	default:
		return "Unknown"
	}
}

func normalizeMsgType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "alert":
		return "Alert"
	case "update":
		return "Update"
	case "cancel":
		return "Cancel"
	case "ack":
		return "Ack"
	case "error":
		return "Error"
	default:
		return strings.TrimSpace(raw)
	}
}

func severityRank(severity string) int {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "extreme":
		return 4
	case "severe":
		return 3
	case "moderate":
		return 2
	case "minor":
		return 1
	default:
		return 0
	}
}

func recordMatches(rec officialAlertRecord, lat, lon float64) (bool, []string) {
	var descriptions []string
	for _, area := range rec.areas {
		matched := false
		for _, c := range area.circles {
			if haversineKm(lat, lon, c.lat, c.lon) <= c.radiusKm {
				matched = true
				break
			}
		}
		if !matched {
			for _, poly := range area.polygons {
				if pointInPolygon(lat, lon, poly) {
					matched = true
					break
				}
			}
		}
		if matched && area.desc != "" {
			descriptions = append(descriptions, area.desc)
		}
		if matched && area.desc == "" {
			descriptions = append(descriptions, "")
		}
	}
	if len(descriptions) == 0 {
		return false, nil
	}
	// Убираем пустые описания, сохраняя порядок.
	clean := descriptions[:0]
	for _, d := range descriptions {
		if d != "" {
			clean = append(clean, d)
		}
	}
	return true, clean
}

func filterOfficialAlerts(snap *officialAlertsSnapshot, lat, lon float64, now time.Time) *model.OfficialAlerts {
	out := &model.OfficialAlerts{Alerts: []model.OfficialAlert{}}
	if snap == nil {
		return out
	}
	out.FetchedAt = snap.fetchedAt
	out.SourceURL = snap.sourceURL
	seen := make(map[string]bool)
	for _, rec := range snap.records {
		if !strings.EqualFold(strings.TrimSpace(rec.status), "Actual") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(rec.msgType), "Cancel") {
			continue
		}
		a := rec.alert
		if a.Expires != nil && !now.Before(*a.Expires) {
			continue
		}
		// Алерты без распознаваемой геометрии не показываем: иначе
		// пользователь получал бы предупреждения чужих регионов.
		matched, descs := recordMatches(rec, lat, lon)
		if !matched {
			continue
		}
		if seen[a.ID] {
			continue
		}
		seen[a.ID] = true
		if len(descs) > 0 {
			a.Area = strings.Join(descs, "; ")
		}
		out.Alerts = append(out.Alerts, a)
	}
	sort.SliceStable(out.Alerts, func(i, j int) bool {
		a, b := out.Alerts[i], out.Alerts[j]
		if ra, rb := severityRank(a.Severity), severityRank(b.Severity); ra != rb {
			return ra > rb
		}
		if (a.Expires == nil) != (b.Expires == nil) {
			return a.Expires != nil
		}
		if a.Expires != nil && !a.Expires.Equal(*b.Expires) {
			return a.Expires.Before(*b.Expires)
		}
		if (a.Onset == nil) != (b.Onset == nil) {
			return a.Onset != nil
		}
		if a.Onset != nil && !a.Onset.Equal(*b.Onset) {
			return a.Onset.Before(*b.Onset)
		}
		return a.ID < b.ID
	})
	if len(out.Alerts) > officialAlertsMaxPerPoint {
		out.Alerts = out.Alerts[:officialAlertsMaxPerPoint]
	}
	return out
}
