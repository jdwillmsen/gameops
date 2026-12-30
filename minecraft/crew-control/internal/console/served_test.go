package console

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The files are embedded from a list by hand, and a module left off it only
// shows as a blank console in a browser.
func TestEveryImportedModuleIsServed(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux)
	imports := regexp.MustCompile(`(?m)^(?:import|export)\b[^;]*?from\s+'(?:\./|/static/)([\w-]+\.js)'`)
	files, err := filepath.Glob("web/*.js")
	if err != nil || len(files) == 0 {
		t.Fatal("no modules found", err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range imports.FindAllStringSubmatch(string(src), -1) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest("GET", "/static/"+m[1], nil))
			if rec.Code != http.StatusOK {
				t.Errorf("%s imports %s, which answers %d", f, m[1], rec.Code)
			}
		}
	}
}
