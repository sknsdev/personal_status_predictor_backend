package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"psp/internal/store"
)

const telegramCodeTTL = 10 * time.Minute

var telegramCodeAlphabet = []byte("ABCDEFGHJKLMNPQRSTUVWXYZ23456789")

func randomTelegramCode(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = telegramCodeAlphabet[int(b)%len(telegramCodeAlphabet)]
	}
	return string(out), nil
}

func newTelegramSessionToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// telegramLinkCode issues a one-time code shown in the signed-in app. The
// database stores only its SHA-256 hash.
func (s *Server) telegramLinkCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	code, err := randomTelegramCode(8)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	expires := time.Now().UTC().Add(telegramCodeTTL)
	if err := s.store.CreateTelegramLink(r.Context(), id, tokenHash(code), expires); err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":       code,
		"expires_at": expires,
		"expires_in": int(telegramCodeTTL.Seconds()),
	})
}

// telegramRedeem exchanges a one-time code for a scoped bot session token.
// It is public because the bot is a separate service, but the code is
// single-use, short-lived, high-entropy, and rate limited by IP.
func (s *Server) telegramRedeem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_json")
		return
	}
	code := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(req.Code), " ", ""))
	if code == "" {
		s.fail(w, r, http.StatusBadRequest, "telegram_code_invalid")
		return
	}
	sessionToken, err := newTelegramSessionToken()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	u, err := s.store.RedeemTelegramLink(r.Context(), tokenHash(code), tokenHash(sessionToken))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, http.StatusBadRequest, "telegram_code_invalid")
			return
		}
		s.fail(w, r, http.StatusInternalServerError, "internal")
		return
	}
	copyUser := *u
	copyUser.ApiToken = ""
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "linked",
		"user":      &copyUser,
		"api_token": sessionToken,
	})
}

func (s *Server) telegramStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	linked, err := s.store.HasTelegramSession(r.Context(), id)
	if err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"linked":                linked,
		"link_code_ttl_seconds": int(telegramCodeTTL.Seconds()),
	})
}

// telegramUnlink revokes either the current bot session (when called by the
// bot) or every Telegram session and pending code (when called from the app).
func (s *Server) telegramUnlink(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "invalid_id")
		return
	}
	u, ok := s.authUser(w, r, id)
	if !ok {
		return
	}
	token := tokenFrom(r)
	var revokeHash []byte
	if subtle.ConstantTimeCompare([]byte(token), []byte(u.ApiToken)) != 1 {
		revokeHash = tokenHash(token)
	}
	if err := s.store.RevokeTelegramSession(r.Context(), id, revokeHash); err != nil {
		s.failUser(w, r, u, http.StatusInternalServerError, "internal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"linked": false})
}
