package preview

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func newTestManager(t *testing.T, store Store) *Manager {
	t.Helper()
	m, err := NewManager(context.Background(), Options{LogDir: t.TempDir(), Store: store})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	return m
}

func backendPort(t *testing.T, h http.Handler) int {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return port
}

func TestProxyForwardsAndStripsAccessCredentials(t *testing.T) {
	var got *http.Request
	port := backendPort(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		io.WriteString(w, "hello from "+r.URL.Path)
	}))
	m := newTestManager(t, nil)
	p, err := m.Register(context.Background(), "app", port)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "https://p-"+p.ID+".example.com/a/b?x=1", nil)
	req.Header.Set("Cf-Access-Jwt-Assertion", "secret-jwt")
	req.Header.Set("Cookie", "CF_Authorization=secret; app_session=keep")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	m.ServePreview(rec, req, p.ID)

	if rec.Code != http.StatusOK || rec.Body.String() != "hello from /a/b" {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	if got.URL.RawQuery != "x=1" {
		t.Errorf("query = %q", got.URL.RawQuery)
	}
	if got.Host != "localhost:"+strconv.Itoa(port) {
		t.Errorf("Host = %q, want the local address", got.Host)
	}
	if h := got.Header.Get("X-Forwarded-Host"); h != "p-"+p.ID+".example.com" {
		t.Errorf("X-Forwarded-Host = %q", h)
	}
	if h := got.Header.Get("X-Forwarded-Proto"); h != "https" {
		t.Errorf("X-Forwarded-Proto = %q", h)
	}
	if h := got.Header.Get("Cf-Access-Jwt-Assertion"); h != "" {
		t.Errorf("Access JWT forwarded: %q", h)
	}
	if c := got.Header.Get("Cookie"); strings.Contains(c, "CF_Authorization") || !strings.Contains(c, "app_session=keep") {
		t.Errorf("Cookie = %q", c)
	}
}

func TestProxyWebSocket(t *testing.T) {
	up := websocket.Upgrader{}
	port := backendPort(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mt, msg, err := c.ReadMessage()
		if err == nil {
			_ = c.WriteMessage(mt, append([]byte("echo:"), msg...))
		}
	}))
	m := newTestManager(t, nil)
	p, err := m.Register(context.Background(), "ws", port)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.ServePreview(w, r, p.ID)
	}))
	defer front.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(front.URL, "http")+"/hmr", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := conn.ReadMessage()
	if err != nil || string(msg) != "echo:hi" {
		t.Fatalf("message = %q, %v", msg, err)
	}
}

func TestServePreviewStatusPages(t *testing.T) {
	m := newTestManager(t, nil)
	for _, c := range []struct {
		id   string
		code int
	}{
		{"", http.StatusNotFound},
		{"bad!", http.StatusNotFound},
		{"abcd2345", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		m.ServePreview(rec, httptest.NewRequest(http.MethodGet, "/", nil), c.id)
		if rec.Code != c.code || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
			t.Errorf("id %q: %d %s", c.id, rec.Code, rec.Header().Get("Content-Type"))
		}
	}

	// A registered port with nothing listening is a 502, not a hang.
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Register(context.Background(), "down", port)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	m.ServePreview(rec, httptest.NewRequest(http.MethodGet, "/", nil), p.ID)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("unreachable port: %d", rec.Code)
	}
}

type memStore struct{ items map[string]Manual }

func (s *memStore) ListManual(context.Context) ([]Manual, error) {
	var out []Manual
	for _, m := range s.items {
		out = append(out, m)
	}
	return out, nil
}
func (s *memStore) SaveManual(_ context.Context, m Manual) error { s.items[m.ID] = m; return nil }
func (s *memStore) DeleteManual(_ context.Context, id string) error {
	delete(s.items, id)
	return nil
}

func TestManualPreviewsPersist(t *testing.T) {
	store := &memStore{items: map[string]Manual{}}
	m := newTestManager(t, store)
	p, err := m.Register(context.Background(), "", 3000)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "port 3000" || len(store.items) != 1 {
		t.Fatalf("registered %+v, store %v", p, store.items)
	}
	if _, err := m.Register(context.Background(), "again", 3000); err == nil {
		t.Fatal("second preview on the same port was accepted")
	}

	reloaded := newTestManager(t, store)
	got, ok := reloaded.Get(p.ID)
	if !ok || got.Port != 3000 || got.Source != SourceManual || got.Status != StatusRunning {
		t.Fatalf("reloaded = %+v, %v", got, ok)
	}
	if err := reloaded.Stop(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	if len(store.items) != 0 {
		t.Fatalf("store after stop = %v", store.items)
	}
	if err := reloaded.Stop(context.Background(), p.ID); err != ErrNotFound {
		t.Fatalf("second stop = %v", err)
	}
	if _, err := m.Register(context.Background(), "x", 0); err == nil {
		t.Fatal("port 0 accepted")
	}
}

func TestReservedPortsAreRefused(t *testing.T) {
	m, err := NewManager(context.Background(), Options{LogDir: t.TempDir(), ReservedPorts: []int{57647}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Register(context.Background(), "console", 57647); !errors.Is(err, ErrPortReserved) {
		t.Fatalf("register console port = %v", err)
	}
	if _, err := m.Start(context.Background(), StartRequest{Command: "true", WorkDir: t.TempDir(), Port: 57647}); !errors.Is(err, ErrPortReserved) {
		t.Fatalf("start on console port = %v", err)
	}
	if len(m.List()) != 0 {
		t.Fatal("refused preview was listed")
	}
}
