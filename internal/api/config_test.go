package api

import (
	"net/http"
	"testing"
)

func TestClientConfigBackfillMaxDays(t *testing.T) {
	cfg := testCfg()
	cfg.BackfillMaxDays = 45
	ts := newAuthTestServer(t, newFakeAuthStore(), cfg, nil)

	resp, body := doReq(t, "GET", ts.URL+"/api/v1/config", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body=%s", resp.StatusCode, body)
	}
	m := decodeMap(t, body)
	requireNum(t, m, "backfill_max_days", 45)
}
