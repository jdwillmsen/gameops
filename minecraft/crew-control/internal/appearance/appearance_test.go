package appearance

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
)

// gate signs in whoever the X-Op header names.
type gate struct{}

func (gate) Operator(r *http.Request) (auth.Operator, bool) {
	id := r.Header.Get("X-Op")
	return auth.Operator{ID: id}, id != ""
}

func (g gate) Require(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := g.Operator(r); !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

const light = `{"theme":"light","accent":"green","size":"small","motion":"reduce","patterns":"on"}`

func call(t *testing.T, dir, method, op, body string) (int, string) {
	t.Helper()
	// A fresh store each call, so what is read back came from the file.
	mux := http.NewServeMux()
	Mount(mux, NewStore(dir), gate{}, logging.New("error"))
	r := httptest.NewRequest(method, "/v1/appearance", strings.NewReader(body))
	r.Header.Set("X-Op", op)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func TestEachOperatorKeepsTheirOwnChoice(t *testing.T) {
	dir := t.TempDir()
	if code, body := call(t, dir, http.MethodGet, "ann", ""); code != 200 || body != `{"appearance":null}` {
		t.Fatalf("before saving: %d %s", code, body)
	}
	if code, body := call(t, dir, http.MethodPost, "ann", light); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	if _, body := call(t, dir, http.MethodGet, "ann", ""); body != `{"appearance":`+light+`}` {
		t.Fatalf("read back: %s", body)
	}
	if _, body := call(t, dir, http.MethodGet, "bob", ""); body != `{"appearance":null}` {
		t.Fatalf("another operator sees %s", body)
	}
}

func TestSignedOutAndBadValuesAreRefused(t *testing.T) {
	dir := t.TempDir()
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if code, _ := call(t, dir, method, "", light); code != 401 {
			t.Errorf("%s signed out: %d", method, code)
		}
	}
	for name, body := range map[string]string{
		"unknown value": strings.Replace(light, "green", "#fff", 1),
		"missing":       `{"theme":"light"}`,
		"unknown key":   strings.Replace(light, "{", `{"extra":1,`, 1),
		"two values":    light + light,
		"too long":      `{"theme":"` + strings.Repeat("a", maxBody) + `"}`,
	} {
		if code, _ := call(t, dir, http.MethodPost, "ann", body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "appearance.json")); err == nil {
		t.Error("a refused request wrote the file")
	}
}

func TestAnUnreadableFileIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "appearance.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := call(t, dir, http.MethodPost, "ann", light); code != 503 {
		t.Errorf("save: %d", code)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "{broken" {
		t.Errorf("file became %s", raw)
	}
}

func TestACustomThemeIsSavedOnlyWhenItCanBeRead(t *testing.T) {
	dir := t.TempDir()
	custom := func(colors string) string {
		return `{"theme":"custom","accent":"blue","size":"default","motion":"system","patterns":"off"` + colors + `}`
	}
	good := custom(`,"colors":{"bg":"#101418","surface":"#1a2028","text":"#e6e6e6"}`)
	if code, body := call(t, dir, http.MethodPost, "ann", good); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	if _, body := call(t, dir, http.MethodGet, "ann", ""); body != `{"appearance":`+good+`}` {
		t.Fatalf("read back: %s", body)
	}
	for name, colors := range map[string]string{
		"no colours":       "",
		"low on the page":  `,"colors":{"bg":"#e6e6e6","surface":"#1a2028","text":"#e6e6e6"}`,
		"low on the panel": `,"colors":{"bg":"#101418","surface":"#dddddd","text":"#e6e6e6"}`,
		"not a colour":     `,"colors":{"bg":"black","surface":"#1a2028","text":"#e6e6e6"}`,
		"one missing":      `,"colors":{"bg":"#101418","text":"#e6e6e6"}`,
	} {
		if code, _ := call(t, dir, http.MethodPost, "ann", custom(colors)); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
}
