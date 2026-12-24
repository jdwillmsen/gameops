package operators

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestBridge_AsksWithTheTokenAndReadsTheMap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/permissions" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"` + steve + `":"operator","` + alex + `":"member"}`))
	}))
	defer srv.Close()
	got, err := NewBridge(srv.URL+"/", "tok").Permissions(t.Context())
	if err != nil || got[steve] != "operator" || got[alex] != "member" {
		t.Fatalf("Permissions = %v, %v", got, err)
	}
}

// A deleted file is an outage to ride out on the last-known-good list, not
// a list with nobody on it.
func TestBridge_AMissingFileIsAnErrorNotAnEmptyList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "permissions.json not found", http.StatusNotFound)
	}))
	defer srv.Close()
	got, err := NewBridge(srv.URL, "tok").Permissions(t.Context())
	if !errors.Is(err, ErrNoFile) || got != nil {
		t.Fatalf("Permissions = %v, %v; want ErrNoFile", got, err)
	}
}

// `null` is no list at all, where `{}` is a list with nobody on it.
func TestBridge_ANullAnswerIsAnErrorAndAnEmptyObjectIsNot(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	b := NewBridge(srv.URL, "tok")

	body = "null\n"
	if got, err := b.Permissions(t.Context()); err == nil {
		t.Errorf("null: Permissions = %v, want an error", got)
	}
	body = "{}\n"
	if got, err := b.Permissions(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("{}: Permissions = %v, %v; want an empty list", got, err)
	}
}

func TestList_ANullAnswerKeepsTheLastGoodListAndAnEmptyObjectReplacesIt(t *testing.T) {
	body := `{"` + steve + `":"operator"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	path := filepath.Join(t.TempDir(), "operators.json")
	l, err := Open(path, NewBridge(srv.URL, "tok"), c.now, quiet())
	if err != nil {
		t.Fatal(err)
	}
	l.Refresh(t.Context())

	body = "null"
	c.add(CacheFor)
	if got, src := l.IsOperator(t.Context(), steve); !got || src != LastKnownGood {
		t.Errorf("after null: admin %v from %s, want true from last_known_good", got, src)
	}
	if kept := read(t, path).XUIDs; len(kept) != 1 {
		t.Errorf("after null the kept list is %v", kept)
	}

	body = "{}"
	c.add(CacheFor)
	if got, src := l.IsOperator(t.Context(), steve); got || src != Live {
		t.Errorf("after {}: admin %v from %s, want false from live", got, src)
	}
	if kept := read(t, path).XUIDs; len(kept) != 0 {
		t.Errorf("after {} the kept list is %v", kept)
	}
}
