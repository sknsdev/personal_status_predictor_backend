package api

import (
	"html"
	"net/http"
	"strings"
)

// oauth_html.go — HTML-страница, которую браузер показывает после OAuth-callback.
//
// Требования контракта (docs/auth-contract.md, раздел 4.3): text/html;
// charset=utf-8, мобильная вёрстка, ru/en по locale из flow, БЕЗ внешних
// ресурсов и без скриптов. Страница самодостаточна: только inline CSS.

// oauthPageText — тексты страницы для языка (ru/en); неизвестный → en.
func oauthPageText(lang string) (title, heading, body, errPrefix string) {
	if strings.EqualFold(strings.TrimSpace(lang), "ru") {
		return "PSP — вход", "Вход выполнен", "Вернитесь в приложение.", "Код ошибки"
	}
	return "PSP — sign in", "Signed in", "Return to the app.", "Error code"
}

// oauthErrorPageText — тексты страницы ошибки.
func oauthErrorPageText(lang string) (title, heading, body string) {
	if strings.EqualFold(strings.TrimSpace(lang), "ru") {
		return "PSP — вход не выполнен", "Не удалось войти", "Вернитесь в приложение и попробуйте снова."
	}
	return "PSP — sign-in failed", "Sign-in failed", "Return to the app and try again."
}

// oauthResultHTML строит HTML-страницу результата OAuth.
// ok=true — успех (200), ok=false — ошибка (400), errCode показывается
// мелким шрифтом (экранируется).
func oauthResultHTML(lang string, ok bool, errCode string) string {
	// Язык нормализуем: ru/ru-RU → ru, остальное → en.
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru") {
		lang = "ru"
	} else {
		lang = "en"
	}
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"")
	b.WriteString(lang)
	b.WriteString("\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"robots\" content=\"noindex, nofollow\">\n<title>")
	if ok {
		title, _, _, _ := oauthPageText(lang)
		b.WriteString(html.EscapeString(title))
	} else {
		title, _, _ := oauthErrorPageText(lang)
		b.WriteString(html.EscapeString(title))
	}
	b.WriteString("</title>\n<style>")
	b.WriteString(oauthPageCSS)
	b.WriteString("</style>\n</head>\n<body>\n<main class=\"card\">\n")
	b.WriteString("<div class=\"brand\">PSP</div>\n")
	if ok {
		_, heading, body, _ := oauthPageText(lang)
		b.WriteString("<div class=\"icon icon-ok\" aria-hidden=\"true\">&#10003;</div>\n")
		b.WriteString("<h1>")
		b.WriteString(html.EscapeString(heading))
		b.WriteString("</h1>\n<p class=\"lead\">")
		b.WriteString(html.EscapeString(body))
		b.WriteString("</p>\n")
	} else {
		_, heading, body := oauthErrorPageText(lang)
		b.WriteString("<div class=\"icon icon-err\" aria-hidden=\"true\">&#10005;</div>\n")
		b.WriteString("<h1>")
		b.WriteString(html.EscapeString(heading))
		b.WriteString("</h1>\n<p class=\"lead\">")
		b.WriteString(html.EscapeString(body))
		b.WriteString("</p>\n")
		if code := strings.TrimSpace(errCode); code != "" {
			_, _, _, errPrefix := oauthPageText(lang)
			b.WriteString("<p class=\"code\">")
			b.WriteString(html.EscapeString(errPrefix))
			b.WriteString(": <code>")
			b.WriteString(html.EscapeString(code))
			b.WriteString("</code></p>\n")
		}
	}
	b.WriteString("</main>\n</body>\n</html>\n")
	return b.String()
}

// oauthPageCSS — inline-стили: без внешних шрифтов, картинок и скриптов.
const oauthPageCSS = `:root{color-scheme:light dark;--bg:#f4f6fb;--card:#ffffff;--fg:#101828;--muted:#667085;--ok:#12b76a;--err:#d92d20;--brand:#4f46e5}
@media (prefers-color-scheme:dark){:root{--bg:#0b1020;--card:#141a2e;--fg:#f2f4f7;--muted:#98a2b3;--ok:#32d583;--err:#f97066;--brand:#818cf8}}
*{box-sizing:border-box}
html,body{margin:0;padding:0}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;padding:20px;background:var(--bg);color:var(--fg);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,"Noto Sans",sans-serif;line-height:1.45}
.card{width:100%;max-width:420px;background:var(--card);border-radius:20px;padding:32px 24px 28px;text-align:center;box-shadow:0 12px 40px rgba(16,24,40,.12)}
.brand{font-size:13px;font-weight:700;letter-spacing:.14em;color:var(--brand);margin-bottom:20px}
.icon{width:64px;height:64px;border-radius:50%;margin:0 auto 18px;display:flex;align-items:center;justify-content:center;font-size:30px;font-weight:700;color:#fff}
.icon-ok{background:var(--ok)}
.icon-err{background:var(--err)}
h1{font-size:22px;line-height:1.25;margin:0 0 10px}
.lead{font-size:16px;color:var(--muted);margin:0}
.code{margin:18px 0 0;font-size:12px;color:var(--muted);word-break:break-word}
.code code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;background:rgba(127,127,127,.14);padding:2px 6px;border-radius:6px}
@media (max-width:360px){.card{padding:24px 16px 22px}h1{font-size:20px}}
`

// writeHTML отдаёт HTML-ответ с корректным Content-Type.
func writeHTML(w http.ResponseWriter, status int, page string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(page))
}
