package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"psp/internal/config"
)

func TestRateLimitKeepsExistingBucketsAtCapacity(t *testing.T) {
	s := &Server{cfg: config.Config{RateRPS: 0.001, RateBurst: 1}}
	handler := s.rateMW(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-API-Key", token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for i := 0; i <= rateClientCapacity; i++ {
		if got := request(strconv.Itoa(i)).Code; got != http.StatusNoContent {
			t.Fatalf("request %d returned %d", i, got)
		}
	}
	for _, token := range []string{"0", "overflow"} {
		w := request(token)
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: status=%d, Retry-After=%q", token, w.Code, w.Header().Get("Retry-After"))
		}
	}
}
