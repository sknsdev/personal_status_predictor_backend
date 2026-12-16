package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAuthIntegration — интеграционный тест email/пароля и OAuth-хранилища
// (миграция 007_auth.sql) против реальной PostgreSQL.
//
// Запускается ТОЛЬКО при заданном PSP_TEST_DB_URL, иначе t.Skip. Тест
// применяет миграции (идемпотентны), создаёт данные с уникальным суффиксом и
// удаляет их за собой; можно запускать на тестовой БД многократно.
func TestAuthIntegration(t *testing.T) {
	url := os.Getenv("PSP_TEST_DB_URL")
	if url == "" {
		t.Skip("PSP_TEST_DB_URL не задан — интеграционный тест пропущен")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	st, err := Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	email1 := "it-auth-" + suffix + "@example.com"
	email2 := "it-auth2-" + suffix + "@example.com"
	raceEmail := "it-auth-race-" + suffix + "@example.com"
	statesPrefix := "it-" + suffix + "-"
	defer func() {
		bg, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_, _ = st.pool.Exec(bg, `DELETE FROM users WHERE email = ANY($1)`, []string{email1, email2, raceEmail})
		_, _ = st.pool.Exec(bg, `DELETE FROM oauth_flows WHERE state LIKE $1`, statesPrefix+"%")
	}()

	f := func(v float64) *float64 { return &v }
	birth := "1990-05-17"

	// --- CreateUserWithAuth: нормализация email, nullable координаты ---
	u1, err := st.CreateUserWithAuth(ctx, "  "+email1+"  ", "hash-one", "Alice", nil, nil, "", "", &birth, "taurus")
	if err != nil {
		t.Fatalf("CreateUserWithAuth: %v", err)
	}
	if u1.Email != email1 {
		t.Errorf("email = %q, want normalized %q", u1.Email, email1)
	}
	if !u1.HasPassword {
		t.Error("HasPassword = false, want true")
	}
	if u1.LocationSet {
		t.Error("LocationSet = true for user without coordinates")
	}
	if u1.Latitude != 0 || u1.Longitude != 0 {
		t.Errorf("lat/lon = %v/%v, want 0/0", u1.Latitude, u1.Longitude)
	}
	if u1.Timezone != "UTC" || u1.Locale != "en" {
		t.Errorf("tz/locale = %q/%q, want UTC/en", u1.Timezone, u1.Locale)
	}
	if u1.BirthDate == nil || *u1.BirthDate != birth || u1.SunSign != "taurus" {
		t.Errorf("birth/sun = %v/%q, want %q/taurus", u1.BirthDate, u1.SunSign, birth)
	}
	if len(u1.OAuthProviders) != 0 {
		t.Errorf("oauth_providers = %v, want empty", u1.OAuthProviders)
	}
	if u1.ApiToken == "" {
		t.Error("api_token is empty")
	}

	// --- Дубликат email (регистр/пробелы) → ErrEmailTaken ---
	if _, err := st.CreateUserWithAuth(ctx, "  "+strings.ToUpper(email1)+" ", "h", "Dup", nil, nil, "", "", nil, ""); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("duplicate email: err = %v, want ErrEmailTaken", err)
	}

	// --- Гонка на уникальном email: ровно один успех ---
	const racers = 4
	var wg sync.WaitGroup
	errs := make([]error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = st.CreateUserWithAuth(ctx, raceEmail, "h", fmt.Sprintf("Racer%d", i), nil, nil, "", "", nil, "")
		}(i)
	}
	wg.Wait()
	okCount := 0
	for i, e := range errs {
		switch {
		case e == nil:
			okCount++
		case errors.Is(e, ErrEmailTaken):
		default:
			t.Errorf("race[%d]: unexpected error: %v", i, e)
		}
	}
	if okCount != 1 {
		t.Errorf("race: %d successes, want exactly 1", okCount)
	}

	// --- GetUserByEmail ---
	got, err := st.GetUserByEmail(ctx, "  "+strings.ToUpper(email1)+" ")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if got.ID != u1.ID {
		t.Errorf("GetUserByEmail id = %d, want %d", got.ID, u1.ID)
	}
	if _, err := st.GetUserByEmail(ctx, "it-missing-"+suffix+"@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetUserByEmail(unknown): err = %v, want ErrNotFound", err)
	}
	if _, err := st.GetUserByEmail(ctx, "   "); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetUserByEmail(blank): err = %v, want ErrNotFound", err)
	}

	// --- UpdatePasswordHash ---
	upd, err := st.UpdatePasswordHash(ctx, u1.ID, "hash-two")
	if err != nil {
		t.Fatalf("UpdatePasswordHash: %v", err)
	}
	if !upd.HasPassword {
		t.Error("UpdatePasswordHash: HasPassword = false")
	}
	got, err = st.GetUser(ctx, u1.ID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.PasswordHash != "hash-two" {
		t.Errorf("PasswordHash = %q, want hash-two", got.PasswordHash)
	}

	// --- OAuth-only пользователь с координатами ---
	u2, err := st.CreateUserWithAuth(ctx, email2, "", "Bob", f(55.75), f(37.61), "Europe/Moscow", "ru", nil, "")
	if err != nil {
		t.Fatalf("CreateUserWithAuth (oauth-only): %v", err)
	}
	if u2.HasPassword {
		t.Error("HasPassword = true for OAuth-only user")
	}
	if !u2.LocationSet || u2.Latitude != 55.75 || u2.Longitude != 37.61 {
		t.Errorf("location = set:%v %v/%v, want true 55.75/37.61", u2.LocationSet, u2.Latitude, u2.Longitude)
	}
	if u2.Timezone != "Europe/Moscow" || u2.Locale != "ru" {
		t.Errorf("tz/locale = %q/%q, want Europe/Moscow/ru", u2.Timezone, u2.Locale)
	}

	// --- OAuth flows: create/get/update/delete ---
	pollToken := "poll-" + suffix
	sum := sha256.Sum256([]byte(pollToken))
	linkID := u2.ID
	state1 := statesPrefix + "authorized"
	now := time.Now().UTC()
	if err := st.CreateOAuthFlow(ctx, OAuthFlow{
		State: state1, PollTokenHash: hex.EncodeToString(sum[:]), Provider: "yandex",
		Mode: "link", LinkUserID: &linkID, Locale: "ru", CodeVerifier: "verifier-1",
		CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(9 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateOAuthFlow: %v", err)
	}

	fl, err := st.GetOAuthFlowByState(ctx, state1)
	if err != nil {
		t.Fatalf("GetOAuthFlowByState: %v", err)
	}
	if fl.Provider != "yandex" || fl.Mode != "link" || fl.Locale != "ru" || fl.CodeVerifier != "verifier-1" || fl.Status != "pending" {
		t.Errorf("flow = %+v", fl)
	}
	if fl.LinkUserID == nil || *fl.LinkUserID != u2.ID {
		t.Errorf("flow.LinkUserID = %v, want %d", fl.LinkUserID, u2.ID)
	}
	if fl.PollTokenHash != hex.EncodeToString(sum[:]) {
		t.Errorf("PollTokenHash = %q, want sha256 hex", fl.PollTokenHash)
	}

	byPoll, err := st.GetOAuthFlowByPollToken(ctx, pollToken)
	if err != nil {
		t.Fatalf("GetOAuthFlowByPollToken: %v", err)
	}
	if byPoll.State != state1 {
		t.Errorf("flow by poll token state = %q, want %q", byPoll.State, state1)
	}
	if _, err := st.GetOAuthFlowByPollToken(ctx, "wrong-"+suffix); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetOAuthFlowByPollToken(wrong): err = %v, want ErrNotFound", err)
	}

	// Update → authorized.
	resID := u2.ID
	if err := st.UpdateOAuthFlow(ctx, state1, "authorized", &resID, ""); err != nil {
		t.Fatalf("UpdateOAuthFlow(authorized): %v", err)
	}
	fl, err = st.GetOAuthFlowByState(ctx, state1)
	if err != nil {
		t.Fatalf("GetOAuthFlowByState after update: %v", err)
	}
	if fl.Status != "authorized" || fl.ResultUserID == nil || *fl.ResultUserID != u2.ID || fl.ErrorCode != "" {
		t.Errorf("flow after authorized update = %+v", fl)
	}
	if err := st.UpdateOAuthFlow(ctx, statesPrefix+"missing", "error", nil, "denied"); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateOAuthFlow(unknown state): err = %v, want ErrNotFound", err)
	}

	// Error flow: статус и код сохраняются.
	stateErr := statesPrefix + "error"
	if err := st.CreateOAuthFlow(ctx, OAuthFlow{State: stateErr, PollTokenHash: "h-" + suffix, Provider: "vk", Mode: "login", Locale: "en"}); err != nil {
		t.Fatalf("CreateOAuthFlow(error): %v", err)
	}
	if err := st.UpdateOAuthFlow(ctx, stateErr, "error", nil, "already_linked"); err != nil {
		t.Fatalf("UpdateOAuthFlow(error): %v", err)
	}
	fl, err = st.GetOAuthFlowByState(ctx, stateErr)
	if err != nil {
		t.Fatalf("GetOAuthFlowByState(error): %v", err)
	}
	if fl.Status != "error" || fl.ErrorCode != "already_linked" || fl.ResultUserID != nil {
		t.Errorf("error flow = %+v", fl)
	}
	if fl.Mode != "login" || fl.Locale != "en" || fl.Provider != "vk" {
		t.Errorf("error flow defaults = %+v", fl)
	}

	// DeleteOAuthFlow.
	if err := st.DeleteOAuthFlow(ctx, state1); err != nil {
		t.Fatalf("DeleteOAuthFlow: %v", err)
	}
	if _, err := st.GetOAuthFlowByState(ctx, state1); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetOAuthFlowByState after delete: err = %v, want ErrNotFound", err)
	}

	// DeleteExpiredOAuthFlows удаляет только просроченные.
	expiredState := statesPrefix + "expired"
	if err := st.CreateOAuthFlow(ctx, OAuthFlow{
		State: expiredState, PollTokenHash: "h-exp-" + suffix, Provider: "google", Mode: "login",
		CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("CreateOAuthFlow(expired): %v", err)
	}
	if err := st.DeleteExpiredOAuthFlows(ctx); err != nil {
		t.Fatalf("DeleteExpiredOAuthFlows: %v", err)
	}
	if _, err := st.GetOAuthFlowByState(ctx, expiredState); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired flow not deleted: err = %v", err)
	}
	if _, err := st.GetOAuthFlowByState(ctx, stateErr); err != nil {
		t.Errorf("fresh flow was deleted by DeleteExpiredOAuthFlows: %v", err)
	}

	// --- LinkOAuth / GetOAuthLink / GetUserByOAuth / список провайдеров ---
	if _, _, err := st.GetOAuthLink(ctx, "yandex", "pu-"+suffix); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetOAuthLink(missing): err = %v, want ErrNotFound", err)
	}
	if err := st.LinkOAuth(ctx, u2.ID, "yandex", "pu-"+suffix, "  LINK@Example.COM "); err != nil {
		t.Fatalf("LinkOAuth: %v", err)
	}
	uid, linkEmail, err := st.GetOAuthLink(ctx, "yandex", "pu-"+suffix)
	if err != nil {
		t.Fatalf("GetOAuthLink: %v", err)
	}
	if uid != u2.ID || linkEmail != "link@example.com" {
		t.Errorf("GetOAuthLink = (%d, %q), want (%d, link@example.com)", uid, linkEmail, u2.ID)
	}
	// Тот же пользователь + провайдер повторно.
	if err := st.LinkOAuth(ctx, u2.ID, "yandex", "pu2-"+suffix, ""); !errors.Is(err, ErrOAuthAlreadyLinked) {
		t.Errorf("LinkOAuth duplicate user+provider: err = %v, want ErrOAuthAlreadyLinked", err)
	}
	// Аккаунт провайдера уже привязан к другому пользователю.
	if err := st.LinkOAuth(ctx, u1.ID, "yandex", "pu-"+suffix, ""); !errors.Is(err, ErrOAuthAlreadyLinked) {
		t.Errorf("LinkOAuth provider account taken: err = %v, want ErrOAuthAlreadyLinked", err)
	}
	if err := st.LinkOAuth(ctx, u2.ID, "vk", "vk-"+suffix, ""); err != nil {
		t.Fatalf("LinkOAuth(vk): %v", err)
	}

	provs, err := st.GetOAuthProviders(ctx, u2.ID)
	if err != nil {
		t.Fatalf("GetOAuthProviders: %v", err)
	}
	if len(provs) != 2 || provs[0] != "vk" || provs[1] != "yandex" {
		t.Errorf("GetOAuthProviders = %v, want [vk yandex]", provs)
	}
	byOAuth, err := st.GetUserByOAuth(ctx, "yandex", "pu-"+suffix)
	if err != nil {
		t.Fatalf("GetUserByOAuth: %v", err)
	}
	if byOAuth.ID != u2.ID {
		t.Errorf("GetUserByOAuth id = %d, want %d", byOAuth.ID, u2.ID)
	}
	if len(byOAuth.OAuthProviders) != 2 || byOAuth.OAuthProviders[0] != "vk" || byOAuth.OAuthProviders[1] != "yandex" {
		t.Errorf("GetUserByOAuth oauth_providers = %v, want [vk yandex]", byOAuth.OAuthProviders)
	}
	if _, err := st.GetUserByOAuth(ctx, "yandex", "pu-missing-"+suffix); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetUserByOAuth(missing): err = %v, want ErrNotFound", err)
	}
	// FK violation (несуществующий user_id) → ErrNotFound.
	if err := st.LinkOAuth(ctx, 9223372036854775807, "google", "g-"+suffix, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("LinkOAuth(missing user): err = %v, want ErrNotFound", err)
	}

	// --- UnlinkOAuth: защита от потери последнего способа входа ---
	if err := st.UnlinkOAuth(ctx, u2.ID, "google"); !errors.Is(err, ErrNotFound) {
		t.Errorf("UnlinkOAuth(not linked): err = %v, want ErrNotFound", err)
	}
	if err := st.UnlinkOAuth(ctx, u2.ID, "vk"); err != nil {
		t.Fatalf("UnlinkOAuth(vk): %v", err)
	}
	if err := st.UnlinkOAuth(ctx, u2.ID, "yandex"); !errors.Is(err, ErrOAuthLastMethod) {
		t.Errorf("UnlinkOAuth(last method): err = %v, want ErrOAuthLastMethod", err)
	}
	if _, _, err := st.GetOAuthLink(ctx, "yandex", "pu-"+suffix); err != nil {
		t.Errorf("last link was removed despite ErrOAuthLastMethod: %v", err)
	}

	// Пользователь с паролем может отвязать последний OAuth.
	if err := st.LinkOAuth(ctx, u1.ID, "google", "g-"+suffix, ""); err != nil {
		t.Fatalf("LinkOAuth(u1 google): %v", err)
	}
	if err := st.UnlinkOAuth(ctx, u1.ID, "google"); err != nil {
		t.Errorf("UnlinkOAuth with password: %v", err)
	}

	// После установки пароля user2 может отвязать последний OAuth.
	if _, err := st.UpdatePasswordHash(ctx, u2.ID, "hash-bob"); err != nil {
		t.Fatalf("UpdatePasswordHash(u2): %v", err)
	}
	if err := st.UnlinkOAuth(ctx, u2.ID, "yandex"); err != nil {
		t.Errorf("UnlinkOAuth after password set: %v", err)
	}
	provs, err = st.GetOAuthProviders(ctx, u2.ID)
	if err != nil {
		t.Fatalf("GetOAuthProviders(after unlink): %v", err)
	}
	if len(provs) != 0 {
		t.Errorf("providers after unlink = %v, want empty", provs)
	}
}
