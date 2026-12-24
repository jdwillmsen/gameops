package camera

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/pkg/cameraroutes"
)

// A script named by an import, a dynamic import or a worker. Bare names such as
// 'three' come from the page's import map and are not the unit's to serve.
var scriptRef = regexp.MustCompile(`(?:\bfrom|\bimport|\bimportScripts\s*\(|\bimport\s*\(|new\s+(?:Shared)?Worker\s*\()\s*['"]((?:\./|\.\./|/|v1/)[^'"]+)['"]`)

// pageScripts is every script the page loads from the unit, followed through
// the scripts that load others.
func pageScripts(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	var walk func(src []byte, base string)
	walk = func(src []byte, base string) {
		for _, m := range scriptRef.FindAllSubmatch(src, -1) {
			ref := string(m[1])
			if !strings.HasPrefix(ref, "/") {
				ref = path.Join(base, ref)
			}
			name, ok := strings.CutPrefix(strings.TrimPrefix(ref, "/"), "v1/camera/")
			if !ok {
				t.Fatalf("the page loads %q, which is outside v1/camera/", m[1])
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			body, err := os.ReadFile("web/" + name)
			if err != nil {
				t.Fatalf("the page loads %q: %v", m[1], err)
			}
			walk(body, "v1/camera")
		}
	}
	walk(page, "")
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func TestEveryScriptThePageLoadsIsServedAndPublished(t *testing.T) {
	scripts := pageScripts(t)
	// Guards the walk itself: the page's own import, its worker, and a script
	// only another script imports.
	for _, want := range []string{"entities.js", "mesher.js", "molang.js"} {
		if !slices.Contains(scripts, want) {
			t.Fatalf("the walk found %v, without %s", scripts, want)
		}
	}
	h, _ := newTestHub(t, 1)
	srv := httptest.NewServer(Mount(okBase(), h))
	defer srv.Close()
	for _, name := range scripts {
		if !slices.Contains(cameraroutes.Files, name) {
			t.Errorf("%s is not in cameraroutes.Files, so the console will not publish it", name)
		}
		res, err := http.Get(srv.URL + "/v1/camera/" + name)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
			t.Errorf("%s = %d %q", name, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
}
