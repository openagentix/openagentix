package core

import (
	"embed"
	"html/template"
	"net/http"
)

//go:embed desk/index.html desk/app.js desk/app.css
var deskFS embed.FS

// DeskConfig is what a domain gives the desk page: the name shown in the header, and whether the domain has a ledger.
type DeskConfig struct {
	Title  string
	Ledger bool
}

const deskCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func deskHeaders(w http.ResponseWriter, contentType string) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Security-Policy", deskCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

// MountDesk adds the approvals desk page to a domain's REST mux: GET /desk and its two files. The page only calls
// the REST routes that already exist, in the browser, from the same origin. It adds no API and changes no auth rule.
// Mount it before the mux is wrapped by RESTGuard, so the page sits behind the same checks as every other route.
func MountDesk(mux *http.ServeMux, cfg DeskConfig) {
	page := template.Must(template.ParseFS(deskFS, "desk/index.html"))
	asset := func(name, contentType string) http.HandlerFunc {
		body, err := deskFS.ReadFile("desk/" + name)
		if err != nil {
			panic(err)
		}
		return func(w http.ResponseWriter, r *http.Request) {
			deskHeaders(w, contentType)
			_, _ = w.Write(body)
		}
	}
	ledger := "0"
	if cfg.Ledger {
		ledger = "1"
	}
	data := struct{ Title, Ledger string }{cfg.Title, ledger}
	mux.HandleFunc("GET /desk", func(w http.ResponseWriter, r *http.Request) {
		deskHeaders(w, "text/html; charset=utf-8")
		_ = page.Execute(w, data)
	})
	mux.HandleFunc("GET /desk/app.js", asset("app.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /desk/app.css", asset("app.css", "text/css; charset=utf-8"))
}
