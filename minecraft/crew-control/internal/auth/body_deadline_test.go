package auth

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const testBodyTimeout = 300 * time.Millisecond

// served is the auth routes, one operator command and one stream behind a real
// server, since only a real connection has a deadline.
func served(t *testing.T) (e *env, owner *client, url string, ran chan string) {
	t.Helper()
	e = newEnv(t)
	owner, _ = enrolled(t, e, "owner", "owner-code-0001")
	e.a.bodyTimeout = testBodyTimeout
	ran = make(chan string, 16)
	e.mux.Handle("POST /command", e.a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		// Work that outlasts the body's time must not be cancelled by it.
		select {
		case <-r.Context().Done():
			ran <- "cancelled"
			return
		case <-time.After(2 * testBodyTimeout):
		}
		ran <- fmt.Sprintf("%s %v", body, err)
	})))
	e.mux.HandleFunc("GET /stream", func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		for i := range 6 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(testBodyTimeout / 2):
			}
			fmt.Fprintf(w, "tick %d\n", i)
			_ = rc.Flush()
		}
	})
	s := httptest.NewServer(e.mux)
	t.Cleanup(s.Close)
	return e, owner, s.URL, ran
}

// trickle sends a POST's headers and the start of its body, then nothing, and
// returns the status once the server answers and whether it then hung up.
func trickle(t *testing.T, url, path string, c *client) (status int, closed bool) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	head := "POST " + path + " HTTP/1.1\r\nHost: crew.example\r\nContent-Type: application/json\r\n" +
		"X-Crew-Request: 1\r\nOrigin: " + origin + "\r\nContent-Length: 100\r\n"
	if c != nil {
		for _, ck := range c.cookies {
			head += "Cookie: " + ck.Name + "=" + ck.Value + "\r\n"
		}
	}
	start := time.Now()
	if _, err := io.WriteString(conn, head+"\r\n{"); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(start.Add(20 * testBodyTimeout))
	in := bufio.NewReader(conn)
	res, err := http.ReadResponse(in, nil)
	if err != nil {
		t.Fatalf("%s: no answer to a slow body: %v", path, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_, err = in.ReadByte()
	return res.StatusCode, err == io.EOF
}

func TestASlowBodyIsCutOff(t *testing.T) {
	_, owner, url, ran := served(t)
	for name, c := range map[string]struct {
		path string
		who  *client
		want int
	}{
		"an operator command": {"/command", owner, http.StatusRequestTimeout},
		"refused before it":   {"/command", nil, http.StatusUnauthorized},
		"a sign-in route":     {"/auth/login/finish", nil, http.StatusUnauthorized},
		"an enrolment":        {"/auth/register/options", nil, http.StatusBadRequest},
		"a report":            {"/auth/report", nil, http.StatusBadRequest},
		"a sign-out":          {"/auth/logout", nil, http.StatusOK},
		"an invite":           {"/auth/invites", owner, http.StatusBadRequest},
		"a removal":           {"/auth/passkeys/remove/options", owner, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			status, closed := trickle(t, url, c.path, c.who)
			if status != c.want || !closed {
				t.Fatalf("status %d, closed %v; want %d and closed", status, closed, c.want)
			}
		})
	}
	if len(ran) != 0 {
		t.Fatalf("a command ran on half a body: %s", <-ran)
	}
}

func TestANormalBodyAndAStreamAreNotCut(t *testing.T) {
	_, owner, url, ran := served(t)
	// One connection for all of it, so that a deadline left behind would show.
	hc := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
	send := func(method, path string, body io.Reader) string {
		t.Helper()
		req, err := http.NewRequest(method, url+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Crew-Request", "1")
		for _, ck := range owner.cookies {
			req.AddCookie(&http.Cookie{Name: ck.Name, Value: ck.Value})
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %v %s", method, path, res.StatusCode, err, out)
		}
		return string(out)
	}

	send(http.MethodPost, "/command", strings.NewReader(`{"a":1}`))
	if got := <-ran; got != `{"a":1} <nil>` {
		t.Fatalf("command: %s", got)
	}
	// Slow, but inside the time.
	r, w := io.Pipe()
	go func() {
		for _, part := range []string{`{"a"`, `:`, `2}`} {
			_, _ = io.WriteString(w, part)
			time.Sleep(testBodyTimeout / 5)
		}
		_ = w.Close()
	}()
	send(http.MethodPost, "/command", r)
	if got := <-ran; got != `{"a":2} <nil>` {
		t.Fatalf("slow command: %s", got)
	}
	send(http.MethodPost, "/command", nil)
	if got := <-ran; got != ` <nil>` {
		t.Fatalf("command with no body: %s", got)
	}
	send(http.MethodPost, "/auth/invites", strings.NewReader(`{"operator":"owner"}`))
	if got := send(http.MethodGet, "/stream", nil); !strings.Contains(got, "tick 5") {
		t.Fatalf("the stream was cut: %q", got)
	}
}

// Read from the source, so that a route added without the limit fails here
// rather than being missed by a list kept by hand. It reads patterns written as
// a literal, with POST, no method or http.MethodPost.
func TestEveryPostRouteCutsASlowBody(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	route := regexp.MustCompile(`mux\.Handle(?:Func)?\(\s*(?:"(?:POST )?|http\.MethodPost\s*\+\s*" )(/[^"]+)"`)
	var paths []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(src), -1) {
			paths = append(paths, m[1])
		}
	}
	if len(paths) < 9 {
		t.Fatalf("found only %v", paths)
	}
	_, owner, url, _ := served(t)
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			if _, closed := trickle(t, url, path, owner); !closed {
				t.Fatal("the connection was left open")
			}
		})
	}
}

func TestAWriterThatCannotTakeADeadlineIsLoggedOnce(t *testing.T) {
	e := newEnv(t)
	log := e.logs()
	for range 3 {
		req := httptest.NewRequest(http.MethodPost, "/auth/report", strings.NewReader("{}"))
		e.a.boundBody(httptest.NewRecorder(), req)
	}
	if n := strings.Count(log(), "body_deadline_unavailable"); n != 1 {
		t.Fatalf("logged %d times:\n%s", n, log())
	}
}
