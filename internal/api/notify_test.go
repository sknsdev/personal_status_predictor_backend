package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"psp/internal/model"
)

func notifyUser(f *fakeAuthStore, hour *int, webhook *string) (model.User, string) {
	u := f.addUser(model.User{
		Name:       "Notify User",
		Locale:     "en",
		NotifyHour: hour,
		WebhookURL: webhook,
		CreatedAt:  time.Now().UTC(),
	})
	return *u, u.ApiToken
}

func postNotify(t *testing.T, tsURL, token string, body any) (*http.Response, []byte) {
	t.Helper()
	return doReq(t, "POST", tsURL+"/api/v1/users/1/notify", body, withToken(token))
}

func TestUserNotifyPartialUpdate(t *testing.T) {
	f := newFakeAuthStore()
	ts := newAuthTestServer(t, f, testCfg(), nil)
	_, token := notifyUser(f, intPtr(8), strPtr("https://old.example/hook"))

	t.Run("hour only keeps existing webhook", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"hour": 7})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 7)
		if m["webhook_url"] != "https://old.example/hook" {
			t.Errorf("webhook_url = %v, want kept old webhook", m["webhook_url"])
		}
		requireNoToken(t, m)
	})

	t.Run("webhook only keeps existing hour", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"webhook_url": " https://new.example/hook "})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 7)
		if m["webhook_url"] != "https://new.example/hook" {
			t.Errorf("webhook_url = %v, want trimmed new webhook", m["webhook_url"])
		}
	})

	t.Run("empty object keeps both", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 7)
		if m["webhook_url"] != "https://new.example/hook" {
			t.Errorf("webhook_url = %v, want unchanged", m["webhook_url"])
		}
	})

	t.Run("hour null disables and keeps webhook", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"hour": nil})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireAbsent(t, m, "notify_hour")
		if m["webhook_url"] != "https://new.example/hook" {
			t.Errorf("webhook_url = %v, want kept", m["webhook_url"])
		}
	})

	t.Run("webhook null clears and keeps hour", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"hour": 9})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("re-enable: status = %d, body=%s", resp.StatusCode, body)
		}
		resp, body = postNotify(t, ts.URL, token, map[string]any{"webhook_url": nil})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireNum(t, m, "notify_hour", 9)
		requireAbsent(t, m, "webhook_url")
	})

	t.Run("both null clear both", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"hour": 8, "webhook_url": "https://again.example/hook"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("enable: status = %d, body=%s", resp.StatusCode, body)
		}
		resp, body = postNotify(t, ts.URL, token, map[string]any{"hour": nil, "webhook_url": nil})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
		}
		m := decodeMap(t, body)
		requireAbsent(t, m, "notify_hour")
		requireAbsent(t, m, "webhook_url")
	})
}

func TestUserNotifyValidation(t *testing.T) {
	f := newFakeAuthStore()
	ts := newAuthTestServer(t, f, testCfg(), nil)
	_, token := notifyUser(f, nil, nil)

	t.Run("hour without any webhook requires webhook", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"hour": 8})
		requireErr(t, resp, body, http.StatusBadRequest, "webhook_required", "en")
		got, err := f.GetUser(context.Background(), 1)
		if err != nil {
			t.Fatalf("GetUser: %v", err)
		}
		if got.NotifyHour != nil {
			t.Errorf("notify_hour changed after rejected request: %v", *got.NotifyHour)
		}
	})

	t.Run("hour with cleared webhook requires webhook", func(t *testing.T) {
		resp, body := postNotify(t, ts.URL, token, map[string]any{"hour": 8, "webhook_url": nil})
		requireErr(t, resp, body, http.StatusBadRequest, "webhook_required", "en")
		resp, body = postNotify(t, ts.URL, token, map[string]any{"hour": 8, "webhook_url": "   "})
		requireErr(t, resp, body, http.StatusBadRequest, "webhook_required", "en")
	})

	t.Run("invalid webhook rejected without hour", func(t *testing.T) {
		for _, body := range []map[string]any{
			{"webhook_url": "ftp://example.com/hook"},
			{"webhook_url": "not-a-url"},
			{"hour": nil, "webhook_url": "https://"},
		} {
			resp, raw := postNotify(t, ts.URL, token, body)
			requireErr(t, resp, raw, http.StatusBadRequest, "webhook_invalid", "en")
		}
	})

	t.Run("bad types and ranges", func(t *testing.T) {
		cases := []struct {
			name string
			body map[string]any
			code string
		}{
			{"hour string", map[string]any{"hour": "eight"}, "invalid_json"},
			{"hour float", map[string]any{"hour": 8.5}, "invalid_json"},
			{"webhook number", map[string]any{"webhook_url": 42}, "invalid_json"},
			{"hour negative", map[string]any{"hour": -1}, "hour_range"},
			{"hour too big", map[string]any{"hour": 24}, "hour_range"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resp, raw := postNotify(t, ts.URL, token, tc.body)
				requireErr(t, resp, raw, http.StatusBadRequest, tc.code, "en")
			})
		}
	})

	t.Run("null body is invalid_json", func(t *testing.T) {
		resp, raw := doReq(t, "POST", ts.URL+"/api/v1/users/1/notify", "null", withToken(token))
		requireErr(t, resp, raw, http.StatusBadRequest, "invalid_json", "en")
	})
}

func TestAdminNotifyUsesPartialUpdate(t *testing.T) {
	f := newFakeAuthStore()
	u := f.addUser(model.User{
		Name:       "Admin Notify",
		Locale:     "en",
		NotifyHour: intPtr(9),
		WebhookURL: strPtr("https://old.example/hook"),
		CreatedAt:  time.Now().UTC(),
	})
	ts := adminServer(t, f, adminTestCfg())

	resp, body := adminDo(t, ts, "POST", "/api/v1/admin/users/"+strconv.FormatInt(u.ID, 10)+"/notify", map[string]any{"hour": 8})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNum(t, m, "notify_hour", 8)
	if m["webhook_url"] != "https://old.example/hook" {
		t.Errorf("webhook_url = %v, want kept", m["webhook_url"])
	}

	resp, body = adminDo(t, ts, "POST", "/api/v1/admin/users/"+strconv.FormatInt(u.ID, 10)+"/notify", map[string]any{"webhook_url": "not-a-url"})
	requireErr(t, resp, body, http.StatusBadRequest, "webhook_invalid", "en")
}
