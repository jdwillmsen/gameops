package promquery

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
)

type gate bool

func (g gate) Operator(*http.Request) (auth.Operator, bool) { return auth.Operator{}, bool(g) }

func ask(base string, signed bool, query string) *httptest.ResponseRecorder {
	a := New(base, func(u string) bool { return u == "crew-01" }, logging.New("error"))
	a.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	mux := http.NewServeMux()
	a.MountOperator(mux, gate(signed))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/metrics/query?"+query, nil))
	return rec
}

func TestQuerySendsTheAllowListedExpression(t *testing.T) {
	var got url.Values
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = r.PostForm
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"unit":"crew-01","pod":"x"},"values":[[1800000000,"0.5"],[1800000060,"NaN"]]}]}}`))
	}))
	defer prom.Close()
	rec := ask(prom.URL, true, "metric=throughput&unit=crew-01")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	want := `60 * sum by (unit) (rate(crew_fleet_tasks_finished_total{outcome="done",unit="crew-01"}[300s]))`
	if got.Get("query") != want || got.Get("step") != "180s" || got.Get("start") != "1799913600" {
		t.Fatalf("sent %v", got)
	}
	var out result
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Series) != 1 || len(out.Series[0].Points) != 1 || out.Series[0].Points[0] != [2]float64{1800000000000, 0.5} || out.Series[0].Labels["pod"] != "" {
		t.Fatalf("result = %+v", out)
	}
}

func TestEveryMetricBuildsWithAndWithoutAUnit(t *testing.T) {
	for name, q := range queries {
		if e := q.expr("", "300s"); strings.Contains(e, "%!") || strings.Contains(e, "unit=") {
			t.Errorf("%s: %s", name, e)
		}
		if e := q.expr("crew-01", "300s"); q.perUnit != strings.Contains(e, `unit="crew-01"`) || strings.Contains(e, "%!") {
			t.Errorf("%s: %s", name, e)
		}
	}
}

func TestQueryRefusals(t *testing.T) {
	if rec := ask("http://prom", false, "metric=throughput"); rec.Code != 401 {
		t.Errorf("anonymous: %d", rec.Code)
	}
	for q, want := range map[string]int{
		"metric=up":                            400,
		"metric=throughput&unit=crew-99":       404,
		`metric=throughput&unit=a"}or+up{b="`:  404,
		"metric=failures&unit=crew-01":         400,
		"metric=throughput&range=1m":           400,
		"metric=throughput&range=720h":         400,
		"metric=throughput&step=1s":            400,
		"metric=throughput&range=168h&step=1m": 400,
		"metric=throughput&range=1h&step=2h":   400,
		"metric=throughput&step=876000h":       400,
		"metric=throughput&range=nope":         400,
	} {
		if rec := ask("http://prom", true, q); rec.Code != want {
			t.Errorf("%s: %d, want %d", q, rec.Code, want)
		}
	}
	if rec := ask("", true, "metric=throughput"); rec.Code != 503 {
		t.Errorf("unconfigured: %d", rec.Code)
	}
}

func TestPrometheusErrorsStayOutOfTheAnswer(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "secret internal detail", http.StatusBadRequest)
	}))
	defer prom.Close()
	rec := ask(prom.URL, true, "metric=deaths")
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
