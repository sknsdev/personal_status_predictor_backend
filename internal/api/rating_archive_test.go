package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"psp/internal/config"
	"psp/internal/model"
	"psp/internal/personalpredict"
	"psp/internal/store"
	"psp/internal/wellbeing"
)

func TestRatingTargetTelegramAndReplayIntegration(t *testing.T) {
	url := os.Getenv("PSP_TEST_DB_URL")
	if url == "" {
		t.Skip("PSP_TEST_DB_URL not set")
	}
	ctx := t.Context()
	st, err := store.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err = st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser(ctx, "rating target api", 0, 0, "Europe/Moscow", "ru", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer st.DeleteUser(ctx, u.ID)

	s := New(st, nil, config.Config{RateRPS: 100, RateBurst: 100})
	h := s.Routes()
	do := func(token, method, path, body string, want int) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if want != 0 && w.Code != want {
			t.Fatalf("%s %s: status %d, want %d, body %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Code, w.Body.String()
	}

	loc, _ := time.LoadLocation("Europe/Moscow")
	now := time.Now().In(loc)
	today := now.Format(time.DateOnly)
	yesterday := now.AddDate(0, 0, -1).Format(time.DateOnly)
	ratedAt := now.UTC().Format(time.RFC3339)

	ratingPath := fmt.Sprintf("/api/v1/users/%d/ratings", u.ID)
	_, body := do(u.ApiToken, "POST", ratingPath, fmt.Sprintf(`{"value":62,"note":"вчера","rated_for":%q,"rated_at":%q,"request_id":"draft-y"}`, yesterday, ratedAt), 201)
	var ry model.Rating
	if err := json.Unmarshal([]byte(body), &ry); err != nil {
		t.Fatal(err)
	}
	if ry.RatedFor != yesterday || ry.RatedOn != today || ry.ReceivedAt.IsZero() || ry.FirstReceivedAt.IsZero() {
		t.Fatalf("yesterday rating = %+v", ry)
	}
	_, body = do(u.ApiToken, "POST", ratingPath, fmt.Sprintf(`{"value":80,"rated_for":%q,"rated_at":%q,"request_id":"draft-t"}`, today, ratedAt), 201)
	var rt model.Rating
	if err := json.Unmarshal([]byte(body), &rt); err != nil {
		t.Fatal(err)
	}
	if rt.RatedFor != today || rt.ID == ry.ID {
		t.Fatalf("today rating = %+v", rt)
	}
	// Idempotent retry of the offline yesterday draft must return the original value.
	_, body = do(u.ApiToken, "POST", ratingPath, fmt.Sprintf(`{"value":11,"rated_for":%q,"request_id":"draft-y"}`, yesterday), 201)
	var retry model.Rating
	if err := json.Unmarshal([]byte(body), &retry); err != nil {
		t.Fatal(err)
	}
	if retry.ID != ry.ID || retry.Value != 62 {
		t.Fatalf("idempotent retry = %+v", retry)
	}
	// Editing yesterday uses a new request id and keeps today's entry intact.
	_, body = do(u.ApiToken, "POST", ratingPath, fmt.Sprintf(`{"value":55,"note":"edited","rated_for":%q,"rated_at":%q,"request_id":"draft-y2"}`, yesterday, ratedAt), 201)
	if err := json.Unmarshal([]byte(body), &ry); err != nil {
		t.Fatal(err)
	}
	if ry.Value != 55 || ry.RatedFor != yesterday {
		t.Fatalf("edited rating = %+v", ry)
	}
	_, body = do(u.ApiToken, "GET", ratingPath, "", 200)
	var list struct {
		Count int            `json:"count"`
		Items []model.Rating `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	if list.Count != 2 || list.Items[0].RatedFor != today || list.Items[1].RatedFor != yesterday || list.Items[1].Value != 55 {
		t.Fatalf("list = %+v", list)
	}
	revs, err := st.RatingRevisions(ctx, u.ID, ry.ID, 10)
	if err != nil || len(revs) != 1 || revs[0].Value != 62 {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}
	_, csvBody := do(u.ApiToken, "GET", fmt.Sprintf("/api/v1/users/%d/export?format=csv", u.ID), "", 200)
	if !strings.Contains(csvBody, "rated_on,rated_for,value") || !strings.Contains(csvBody, yesterday+",55") {
		t.Fatalf("csv export = %s", csvBody)
	}

	// Issued forecast archive + replay against actual ratings.
	issuedAt := time.Date(now.Year(), now.Month(), now.Day()-2, 18, 0, 0, 0, loc)
	issuedOn := issuedAt.Format(time.DateOnly)
	targetDate := issuedAt.AddDate(0, 0, 1).Format(time.DateOnly)
	row := store.ForecastArchiveRow{
		UserID: u.ID, TargetDate: targetDate, IssuedOn: issuedOn, IssuedAt: issuedAt,
		HorizonDays: 1, AlgorithmVersion: "forecast-v1", Method: "index_shift",
		Predicted: 60, Confidence: "low", RangeLow: 50, RangeHigh: 70,
		DayIndex: 65, Coverage: 85, Payload: []byte(`{"test":true}`),
	}
	if err := st.ArchiveForecast(ctx, row); err != nil {
		t.Fatal(err)
	}
	yrow := row
	yrow.TargetDate = yesterday
	yrow.IssuedOn = now.AddDate(0, 0, -2).Format(time.DateOnly)
	yrow.IssuedAt = time.Date(now.Year(), now.Month(), now.Day()-2, 18, 0, 0, 0, loc)
	yrow.Predicted = 60
	if err := st.ArchiveForecast(ctx, yrow); err != nil {
		t.Fatal(err)
	}
	replay := s.issuedForecastReplay(ctx, u)
	if replay == nil || replay.Count != 1 || replay.HorizonDays != 1 || replay.MAE != 5 || replay.IntervalHitRate == nil || *replay.IntervalHitRate != 1 {
		t.Fatalf("issued replay = %+v", replay)
	}
	tomorrow := now.AddDate(0, 0, 1).Format(time.DateOnly)
	f := &model.ForecastDay{
		ForecastWeather: &model.ForecastWeather{Date: tomorrow, WeatherModel: "best_match", TempMin: 10, TempMax: 20, DaylightSeconds: 36000},
		AQForecast:      &model.AQForecast{Date: tomorrow, EAQI: 20, PM25: 10},
		KpAssumed:       2,
		KpSource:        "forecast",
		DayIndex:        &model.DayIndex{Score: 85, Coverage: 90, DataQuality: &model.IndexDataQuality{Status: "partial", Missing: []string{"stability"}}},
	}
	week := []model.WeeklyForecastDay{{Date: tomorrow}}
	pred := wellbeing.Prediction{Value: 77, Confidence: "medium", Method: "index_shift", RangeLow: 66, RangeHigh: 88}
	s.recordForecast(ctx, u, f, week, pred, personalpredict.Result{Base: 77, Value: 77}, nil, time.Now().UTC())
	rows, err := st.ForecastArchive(ctx, u.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.TargetDate == tomorrow && row.HorizonDays == 1 && row.Predicted == 77 && row.WeatherModel == "best_match" && strings.Contains(string(row.Payload), `"stability"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("recordForecast did not archive tomorrow: %+v", rows)
	}

	// Telegram link code -> scoped session token -> status -> unlink / restrictions.
	linkPath := fmt.Sprintf("/api/v1/users/%d/telegram", u.ID)
	_, body = do(u.ApiToken, "POST", linkPath+"/link-code", "", 200)
	var codeResp struct {
		Code      string    `json:"code"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(body), &codeResp); err != nil || len(codeResp.Code) != 8 || codeResp.ExpiresAt.IsZero() {
		t.Fatalf("link code = %s, %v", body, err)
	}
	_, body = do("", "POST", "/api/v1/telegram/redeem", fmt.Sprintf(`{"code":%q}`, strings.ToLower(codeResp.Code)), 200)
	var redeem struct {
		User     model.User `json:"user"`
		APIToken string     `json:"api_token"`
	}
	if err := json.Unmarshal([]byte(body), &redeem); err != nil || redeem.APIToken == "" || redeem.User.ID != u.ID || redeem.User.ApiToken != "" {
		t.Fatalf("redeem = %s, %v", body, err)
	}
	do("", "POST", "/api/v1/telegram/redeem", fmt.Sprintf(`{"code":%q}`, codeResp.Code), 400)
	_, body = do(u.ApiToken, "GET", linkPath, "", 200)
	if !strings.Contains(body, `"linked":true`) {
		t.Fatalf("status = %s", body)
	}
	// The scoped bot token can read the profile/ratings but cannot reset the primary token or change password.
	do(redeem.APIToken, "GET", fmt.Sprintf("/api/v1/users/%d", u.ID), "", 200)
	do(redeem.APIToken, "GET", ratingPath, "", 200)
	do(redeem.APIToken, "POST", fmt.Sprintf("/api/v1/users/%d/token/reset", u.ID), "", 403)
	do(redeem.APIToken, "POST", fmt.Sprintf("/api/v1/users/%d/password", u.ID), `{"new_password":"longpassword1"}`, 403)
	// Primary client unlink revokes bot session.
	do(u.ApiToken, "POST", linkPath+"/unlink", "", 200)
	do(redeem.APIToken, "GET", fmt.Sprintf("/api/v1/users/%d", u.ID), "", 401)
	// Bot unlink revokes only its own session.
	_, body = do(u.ApiToken, "POST", linkPath+"/link-code", "", 200)
	if err := json.Unmarshal([]byte(body), &codeResp); err != nil {
		t.Fatal(err)
	}
	_, body = do("", "POST", "/api/v1/telegram/redeem", fmt.Sprintf(`{"code":%q}`, codeResp.Code), 200)
	if err := json.Unmarshal([]byte(body), &redeem); err != nil {
		t.Fatal(err)
	}
	do(redeem.APIToken, "POST", linkPath+"/unlink", "", 200)
	do(redeem.APIToken, "GET", fmt.Sprintf("/api/v1/users/%d", u.ID), "", 401)
	do(u.ApiToken, "GET", fmt.Sprintf("/api/v1/users/%d", u.ID), "", 200)
}
