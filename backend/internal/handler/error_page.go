package handler

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/imansyaefulloh/url-shortener/backend/internal/middleware"
)

type errorPageData struct {
	Status      int
	StatusLabel string
	Title       string
	Description string
	RequestID   string
}

var errorPageTmpl = template.Must(template.New("errorPage").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>{{.Status}} — {{.Title}} | URL Shortener</title>
  <style>
    :root { color-scheme: light; }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 24px;
      background: #fafafa;
      background-image: radial-gradient(#e4e4e7 1px, transparent 1px);
      background-size: 20px 20px;
      color: #09090b;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Inter, sans-serif;
      -webkit-font-smoothing: antialiased;
    }
    .card {
      width: 100%;
      max-width: 440px;
      background: #ffffff;
      border: 1px solid #e4e4e7;
      border-radius: 16px;
      padding: 32px;
      box-shadow: 0 1px 2px rgba(9, 9, 11, 0.04);
      text-align: center;
    }
    .brand {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      margin-bottom: 24px;
      font-size: 14px;
      font-weight: 600;
      color: #09090b;
      text-decoration: none;
    }
    .brand-mark {
      width: 28px;
      height: 28px;
      border-radius: 8px;
      background: #09090b;
      color: #ffffff;
      display: inline-flex;
      align-items: center;
      justify-content: center;
    }
    .badge {
      display: inline-block;
      padding: 4px 10px;
      border-radius: 9999px;
      background: #f4f4f5;
      border: 1px solid #e4e4e7;
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      font-size: 12px;
      font-weight: 600;
      color: #52525b;
      margin-bottom: 14px;
    }
    h1 {
      margin: 0 0 10px;
      font-size: 24px;
      font-weight: 700;
      letter-spacing: -0.025em;
      color: #09090b;
    }
    p {
      margin: 0 0 24px;
      font-size: 14px;
      line-height: 1.6;
      color: #52525b;
    }
    .actions {
      display: flex;
      gap: 10px;
      justify-content: center;
      flex-wrap: wrap;
    }
    .btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      padding: 10px 16px;
      border-radius: 10px;
      font-size: 14px;
      font-weight: 500;
      text-decoration: none;
      transition: background-color 150ms ease, border-color 150ms ease;
    }
    .btn-primary {
      background: #09090b;
      color: #ffffff;
      border: 1px solid #09090b;
    }
    .btn-primary:hover { background: #27272a; }
    .btn-secondary {
      background: #ffffff;
      color: #18181b;
      border: 1px solid #e4e4e7;
    }
    .btn-secondary:hover { background: #f4f4f5; }
    .meta {
      margin-top: 24px;
      padding-top: 16px;
      border-top: 1px solid #f4f4f5;
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      font-size: 11px;
      color: #71717a;
    }
  </style>
</head>
<body>
  <main class="card">
    <a href="/" class="brand">
      <span class="brand-mark" aria-hidden="true">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
          <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/>
          <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>
        </svg>
      </span>
      URL Shortener
    </a>
    <div><span class="badge">{{.StatusLabel}}</span></div>
    <h1>{{.Title}}</h1>
    <p>{{.Description}}</p>
    <div class="actions">
      <a href="/" class="btn btn-primary">Go back home</a>
      <a href="/register" class="btn btn-secondary">Create an account</a>
    </div>
    {{if .RequestID}}
    <div class="meta">Request ID: {{.RequestID}}</div>
    {{end}}
  </main>
</body>
</html>
`))

func acceptsHTML(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

// WriteErrorPage renders an HTML error page for browser navigation requests.
func WriteErrorPage(w http.ResponseWriter, r *http.Request, status int, title, description string) {
	var buf bytes.Buffer
	err := errorPageTmpl.Execute(&buf, errorPageData{
		Status:      status,
		StatusLabel: "HTTP " + strconv.Itoa(status),
		Title:       title,
		Description: description,
		RequestID:   middleware.GetRequestID(r.Context()),
	})
	if err != nil {
		http.Error(w, title, status)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}
