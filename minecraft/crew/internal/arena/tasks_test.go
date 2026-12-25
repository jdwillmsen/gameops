package arena

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPTasksWaitsForTheTaskToEnd(t *testing.T) {
	for state, want := range map[string]string{"done": "", "failed": "task failed: no dice"} {
		polls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer t" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"id":"a","state":"queued"}`)
				return
			}
			now := "running"
			if polls++; polls > 1 {
				now = state
			}
			_, _ = io.WriteString(w, `[{"id":"a","state":"`+now+`","reason":"no dice"}]`)
		}))
		h, err := NewHTTPTasks("Rusty="+srv.URL, "t")
		if err != nil {
			t.Fatal(err)
		}
		h.Poll = time.Millisecond
		err = h.Run(context.Background(), "Rusty", []byte(`{}`))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: Run = %v", state, err)
		}
		if err := h.Run(context.Background(), "Slate", nil); err == nil {
			t.Error("Run ran on a unit with no url")
		}
		srv.Close()
	}
}

func TestNewHTTPTasksRejectsWhatItCannotUse(t *testing.T) {
	for _, spec := range []string{"", "Rusty", "Rusty=ftp://localhost", "=http://localhost", "Rusty=http://units.example.com", "Rusty=http://10.0.0.7:8080"} {
		if _, err := NewHTTPTasks(spec, "t"); err == nil {
			t.Errorf("%q was accepted", spec)
		}
	}
	if _, err := NewHTTPTasks("Rusty=http://localhost", ""); err == nil {
		t.Error("an empty token was accepted")
	}
}
