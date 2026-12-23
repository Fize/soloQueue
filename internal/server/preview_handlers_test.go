package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/preview"
)

func newPreviewMux(t *testing.T) (*Mux, *preview.Manager) {
	t.Helper()
	pm, err := preview.NewManager(context.Background(), preview.Options{LogDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pm.Shutdown)
	mux := NewMux(t.TempDir(), nil, WithPreviews(pm))
	t.Cleanup(func() { _ = mux.Close() })
	return mux, pm
}

func TestPreviewHostsNeverReachConsole(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "app:"+r.URL.Path)
	}))
	defer backend.Close()
	u, _ := url.Parse(backend.URL)
	port, _ := strconv.Atoi(u.Port())

	mux, pm := newPreviewMux(t)
	p, err := pm.Register(context.Background(), "app", port)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		host     string
		path     string
		wantCode int
		wantBody string
	}{
		{"p-" + p.ID + ".example.com", "/api/previews", http.StatusOK, "app:/api/previews"},
		{"p-" + p.ID + ".localhost:57647", "/healthz", http.StatusOK, "app:/healthz"},
		{"p-abcd2345.example.com", "/healthz", http.StatusNotFound, "Preview not found"},
		{"p-nonsense.example.com", "/api/previews", http.StatusNotFound, "Preview not found"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.path, nil)
		req.Host = c.host
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != c.wantCode || !strings.Contains(rec.Body.String(), c.wantBody) {
			t.Errorf("%s%s = %d %q", c.host, c.path, rec.Code, rec.Body.String())
		}
	}

	// Without a manager, preview hosts are still kept away from the console.
	plain := NewMux(t.TempDir(), nil)
	t.Cleanup(func() { _ = plain.Close() })
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Host = "p-" + p.ID + ".example.com"
	rec := httptest.NewRecorder()
	plain.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("preview host without manager = %d", rec.Code)
	}
}

func TestSameOriginWriteGuard(t *testing.T) {
	mux, _ := newPreviewMux(t)
	cases := []struct {
		name   string
		method string
		origin string
		want   int
	}{
		{"no origin", http.MethodPost, "", http.StatusCreated},
		{"same host", http.MethodPost, "https://console.example.com", http.StatusCreated},
		{"loopback dev server", http.MethodPost, "http://localhost:5173", http.StatusCreated},
		{"preview subdomain", http.MethodPost, "https://p-abcd2345.example.com", http.StatusForbidden},
		{"other site", http.MethodPost, "https://evil.test", http.StatusForbidden},
		{"opaque origin", http.MethodPost, "null", http.StatusForbidden},
		{"preview subdomain read", http.MethodGet, "https://p-abcd2345.example.com", http.StatusOK},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var body io.Reader
			if c.method == http.MethodPost {
				body = strings.NewReader(`{"name":"x","port":` + strconv.Itoa(41000+i) + `}`)
			}
			req := httptest.NewRequest(c.method, "/api/previews", body)
			req.Host = "console.example.com"
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, c.want, rec.Body.String())
			}
		})
	}
}

func TestPreviewAPI(t *testing.T) {
	mux, _ := newPreviewMux(t)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, newLocalhostRequest(method, path, r))
		return rec
	}

	rec := do(http.MethodPost, "/api/previews", `{"name":"docs","port":4000}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register = %d %s", rec.Code, rec.Body.String())
	}
	var created struct{ Preview preview.Preview }
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	id := created.Preview.ID

	if rec := do(http.MethodPost, "/api/previews", `{"port":4000}`); rec.Code != http.StatusConflict {
		t.Errorf("duplicate port = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/previews", `{"port":0}`); rec.Code != http.StatusBadRequest {
		t.Errorf("port 0 = %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/previews", `nope`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad body = %d", rec.Code)
	}

	rec = do(http.MethodGet, "/api/previews", "")
	var list struct{ Previews []preview.Preview }
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Previews) != 1 || list.Previews[0].ID != id || list.Previews[0].Name != "docs" {
		t.Fatalf("list = %s", rec.Body.String())
	}

	if rec := do(http.MethodGet, "/api/previews/"+id+"/logs", ""); rec.Code != http.StatusOK {
		t.Errorf("logs = %d", rec.Code)
	}
	if rec := do(http.MethodDelete, "/api/previews/"+id, ""); rec.Code != http.StatusOK {
		t.Errorf("stop = %d", rec.Code)
	}
	if rec := do(http.MethodDelete, "/api/previews/"+id, ""); rec.Code != http.StatusNotFound {
		t.Errorf("second stop = %d", rec.Code)
	}

	none := NewMux(t.TempDir(), nil)
	t.Cleanup(func() { _ = none.Close() })
	rec = httptest.NewRecorder()
	none.ServeHTTP(rec, newLocalhostRequest(http.MethodGet, "/api/previews", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without manager = %d", rec.Code)
	}
}
