package api

import (
	"fmt"
	"net/http/httptest"
	"os"
	"psp/internal/config"
	"psp/internal/store"
	"strings"
	"testing"
	"time"
)

func TestDiaryIntegration(t *testing.T) {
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
	u, err := st.CreateUser(ctx, "diary integration", 0, 0, "UTC", "ru", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer st.DeleteUser(ctx, u.ID)
	h := New(st, nil, config.Config{RateRPS: 100, RateBurst: 100}).Routes()
	request := func(id int64, method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, fmt.Sprintf("/api/v1/users/%d/%s", id, path), strings.NewReader(body))
		r.Header.Set("X-API-Key", u.ApiToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	today := time.Now().UTC().Format(time.DateOnly)
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	path := "symptoms/" + today
	for _, endpoint := range []string{"symptoms", "triggers", "health-insights"} {
		request(u.ID+1, "GET", endpoint, "", 403)
	}
	request(u.ID, "PUT", path, `{"symptoms":[]}`, 400)
	request(u.ID, "PUT", path, `{"consent":true,"symptoms":["fake"]}`, 400)
	request(u.ID, "POST", "ratings", `{"value":43,"checklist":{"symptoms":[]}}`, 400)
	request(u.ID, "POST", "ratings", `{"value":43,"rated_for":"`+yesterday+`","checklist":{"consent":true,"symptoms":["sneezing"],"circumstances":["stress"]}}`, 201)
	request(u.ID, "POST", "ratings", `{"value":55}`, 201)
	request(u.ID, "PUT", path, `{"consent":true,"symptoms":[]}`, 204)
	rows, err := st.Diary(ctx, u.ID, 30)
	if err != nil || len(rows) != 2 || rows[0].Date != yesterday || rows[0].Symptoms[0] != "sneezing" || rows[1].Symptoms == nil || len(rows[1].Symptoms) != 0 {
		t.Fatal(rows, err)
	}
	if strings.Contains(request(u.ID, "GET", "ratings", "", 200), "sneezing") {
		t.Fatal("diary leaked")
	}
	request(u.ID, "GET", "symptoms", "", 200)
	request(u.ID, "GET", "triggers", "", 200)
	if !strings.Contains(request(u.ID, "GET", "health-insights?lang=ru", "", 200), "36") {
		t.Fatal("missing explanation")
	}
	request(u.ID+1, "DELETE", "symptoms", "", 403)
	request(u.ID, "DELETE", path, "", 204)
	rows, err = st.Diary(ctx, u.ID, 30)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	request(u.ID, "DELETE", "symptoms", "", 204)
	rows, err = st.Diary(ctx, u.ID, 30)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	ratings, err := st.ListRatings(ctx, u.ID, 10)
	if err != nil || len(ratings) != 2 || ratings[0].RatedFor != today || ratings[0].Value != 55 || ratings[1].RatedFor != yesterday || ratings[1].Value != 43 {
		t.Fatal(ratings, err)
	}
}
