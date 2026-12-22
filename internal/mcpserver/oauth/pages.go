package oauth

import (
	"html/template"
	"net/http"
)

// The pages load nothing from elsewhere and run no script, so the CSP can
// forbid both; frame-ancestors keeps the password form out of other sites'
// frames.
const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"

var pages = template.Must(template.New("layout").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in to RCS</title>
<style>
  body { font-family: system-ui, -apple-system, "Segoe UI", sans-serif; background: #f5f5f4; color: #1c1917; margin: 0;
         min-height: 100vh; display: flex; align-items: center; justify-content: center; }
  main { background: #fff; border: 1px solid #e7e5e4; border-radius: 12px; padding: 32px; width: 100%; max-width: 360px; box-sizing: border-box; }
  h1 { font-size: 20px; margin: 0 0 4px; }
  p { color: #57534e; font-size: 14px; line-height: 1.5; margin: 0 0 20px; }
  label { display: block; font-size: 14px; font-weight: 600; margin: 0 0 6px; }
  input[type=text], input[type=password] { width: 100%; box-sizing: border-box; padding: 10px 12px; font-size: 15px;
         border: 1px solid #d6d3d1; border-radius: 8px; margin: 0 0 16px; }
  input:focus { outline: 2px solid #2563eb; outline-offset: 1px; }
  button { width: 100%; padding: 11px; font-size: 15px; font-weight: 600; color: #fff; background: #1c1917; border: 0; border-radius: 8px; cursor: pointer; }
  .error { background: #fef2f2; color: #991b1b; border: 1px solid #fecaca; border-radius: 8px; padding: 10px 12px; font-size: 14px; margin: 0 0 16px; }
</style>
</head>
<body><main>{{template "content" .}}</main></body>
</html>`))

var loginTmpl = template.Must(template.Must(pages.Clone()).Parse(`{{define "content"}}
<h1>Sign in to RCS</h1>
<p>Claude is asking to use RCS on your behalf. Sign in with your company username and password.</p>
{{if .Error}}<div class="error" role="alert">{{.Error}}</div>{{end}}
<form method="post" action="/oauth/login">
  <input type="hidden" name="request" value="{{.Request}}">
  <label for="username">Username</label>
  <input type="text" id="username" name="username" value="{{.Username}}" autocomplete="username" autocapitalize="none" required autofocus>
  <label for="password">Password</label>
  <input type="password" id="password" name="password" autocomplete="current-password" required>
  <button type="submit">Sign in</button>
</form>
{{end}}`))

var errorTmpl = template.Must(template.Must(pages.Clone()).Parse(`{{define "content"}}
<h1>Can't sign in to RCS</h1>
<div class="error" role="alert">{{.}}</div>
<p>You can close this window.</p>
{{end}}`))

type loginView struct {
	Request  string
	Username string
	Error    string
}

func pageHeaders(w http.ResponseWriter, status int) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", pageCSP)
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
}

func (s *Server) loginPage(w http.ResponseWriter, status int, v loginView) {
	pageHeaders(w, status)
	if err := loginTmpl.ExecuteTemplate(w, "layout", v); err != nil {
		s.log.Error("oauth: rendering login page", "error", err)
	}
}

func (s *Server) errorPage(w http.ResponseWriter, status int, msg string) {
	pageHeaders(w, status)
	if err := errorTmpl.ExecuteTemplate(w, "layout", msg); err != nil {
		s.log.Error("oauth: rendering error page", "error", err)
	}
}
