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

// Every quoted literal ending in .js, however it is loaded: matching the ways of
// loading one by one would miss the next way. The first group is what stands
// before it.
var scriptLiteral = regexp.MustCompile("(new\\s+(?:Shared)?Worker\\s*\\(\\s*)?['\"`]([^'\"`\\s]+\\.js)['\"`]")

// scriptRefs is the unit's scripts that src names, as paths under the page's
// directory. base is src's own directory there, "" for the page. A worker's
// path resolves against the page whoever starts it, and a bare 'three' or a
// full URL is not the unit's to serve.
func scriptRefs(src []byte, base string) []string {
	var out []string
	for _, m := range scriptLiteral.FindAllSubmatch(src, -1) {
		ref := string(m[2])
		if strings.Contains(ref, "://") || strings.HasPrefix(ref, "//") {
			continue
		}
		from := base
		if len(m[1]) > 0 {
			from = ""
		}
		if !strings.HasPrefix(ref, "/") {
			ref = path.Join(from, ref)
		}
		out = append(out, strings.TrimPrefix(ref, "/"))
	}
	return out
}

func TestScriptRefsFindEveryWayOfLoading(t *testing.T) {
	const src = `import a from './a.js';
		await import(` + "`./b.js`" + `);
		import(new URL("./c.js", import.meta.url));
		new Worker(new URL('./d.js', import.meta.url));
		importScripts('e.js', 'f.js');
		new Worker('v1/camera/g.js');
		new SharedWorker("v1/camera/h.js");
		<script src="v1/camera/i.js"></script>
		import * as THREE from 'three';
		import x from 'https://example.org/x.js';`
	want := []string{"v1/camera/a.js", "v1/camera/b.js", "v1/camera/c.js", "v1/camera/d.js", "v1/camera/e.js", "v1/camera/f.js",
		"v1/camera/g.js", "v1/camera/h.js", "v1/camera/v1/camera/i.js"}
	// The script tag belongs to the page, so it is read from there.
	got := scriptRefs([]byte(src), "v1/camera")
	if !slices.Equal(got, want) {
		t.Errorf("from a module: %q", got)
	}
	got = scriptRefs([]byte(`<script src="v1/camera/i.js"></script> new Worker('v1/camera/g.js')`), "")
	if !slices.Equal(got, []string{"v1/camera/i.js", "v1/camera/g.js"}) {
		t.Errorf("from the page: %q", got)
	}
}

// pageScripts is every script the page loads from the unit, followed through
// the scripts that load others.
func pageScripts(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	var walk func(src []byte, base string)
	walk = func(src []byte, base string) {
		for _, ref := range scriptRefs(src, base) {
			name, ok := strings.CutPrefix(ref, "v1/camera/")
			if !ok {
				t.Fatalf("the page loads %q, which is outside v1/camera/", ref)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			body, err := os.ReadFile("web/" + name)
			if err != nil {
				t.Fatalf("the page loads %q: %v", ref, err)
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
