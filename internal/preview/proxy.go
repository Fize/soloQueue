package preview

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
)

// Headers and cookies that carry the ingress login. The console and every
// preview share one Access application, so a token seen by a dev server
// (or a package it loads) could be replayed against the console.
var strippedHeaders = []string{"Cf-Access-Jwt-Assertion"}

const strippedCookie = "CF_Authorization"

// ServePreview proxies r to preview id. The caller has already matched the
// Host with ParseHost; id may be empty or unknown.
func (m *Manager) ServePreview(w http.ResponseWriter, r *http.Request, id string) {
	if !validID(id) {
		statusPage(w, http.StatusNotFound, "Preview not found",
			"This address does not name a preview. Preview addresses look like p-xxxxxxxx.")
		return
	}
	e, status, ok := m.lookup(id)
	if !ok {
		statusPage(w, http.StatusNotFound, "Preview not found",
			"No preview p-"+id+" is registered. It may have been stopped.")
		return
	}
	switch status {
	case StatusStarting:
		w.Header().Set("Retry-After", "2")
		statusPage(w, http.StatusServiceUnavailable, "Preview is starting",
			e.Name+" is starting. This page will work once its port accepts connections; reload in a moment.")
		return
	case StatusExited:
		statusPage(w, http.StatusBadGateway, "Preview has exited",
			e.Name+" is no longer running. Check its log in the SoloQueue console.")
		return
	}
	e.proxy.ServeHTTP(w, r)
}

func newProxy(port int) *httputil.ReverseProxy {
	target := &url.URL{Scheme: "http", Host: "localhost:" + strconv.Itoa(port)}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
			// Dev servers check Host (Vite's allowedHosts): present the
			// address they listen on, and the public one as X-Forwarded-Host.
			pr.Out.Host = target.Host
			if proto := pr.In.Header.Get("X-Forwarded-Proto"); proto != "" {
				pr.Out.Header.Set("X-Forwarded-Proto", proto)
			}
			for _, h := range strippedHeaders {
				pr.Out.Header.Del(h)
			}
			stripCookie(pr.Out, strippedCookie)
		},
		FlushInterval: -1, // stream SSE and chunked responses as they arrive
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			statusPage(w, http.StatusBadGateway, "Preview unreachable",
				fmt.Sprintf("Nothing answered on local port %d.", port))
		},
	}
}

func stripCookie(r *http.Request, name string) {
	cookies := r.Cookies()
	if len(cookies) == 0 {
		return
	}
	kept := make([]string, 0, len(cookies))
	for _, c := range cookies {
		if c.Name != name {
			kept = append(kept, c.Name+"="+c.Value)
		}
	}
	r.Header.Del("Cookie")
	if len(kept) > 0 {
		r.Header.Set("Cookie", strings.Join(kept, "; "))
	}
}

func statusPage(w http.ResponseWriter, code int, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:36rem;margin:15vh auto;padding:0 1.5rem;color:#333}h1{font-size:1.25rem}</style></head>
<body><h1>%s</h1><p>%s</p></body></html>`, html.EscapeString(title), html.EscapeString(title), html.EscapeString(msg))
}
