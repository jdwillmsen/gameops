// Package promquery serves the fleet's metric history to the console from the
// cluster's Prometheus. The browser picks a metric by name and never sends
// PromQL, so it cannot read anything else that Prometheus holds.
package promquery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/auth"
)

const (
	defaultRange = 24 * time.Hour
	minRange     = 15 * time.Minute
	// maxRange is well inside any retention the cluster keeps and bounds the
	// cost of one query.
	maxRange = 7 * 24 * time.Hour
	// minStep is the scrape interval: a finer step only repeats samples.
	minStep = time.Minute
	// maxPoints keeps an answer small enough to draw.
	maxPoints = 500
	// minWindow is the shortest rate window that always holds two samples,
	// with room for one missed scrape.
	minWindow = 5 * time.Minute

	timeout = 5 * time.Second
	maxBody = 4 << 20
)

// query is one allow-listed metric. expr takes a label selector body and a
// rate window.
type query struct {
	// perUnit says the series carry a unit label, so a unit filter applies.
	perUnit bool
	expr    func(unit, window string) string
}

// sel joins the fixed matchers with the unit filter into one selector.
func sel(unit string, fixed ...string) string {
	if unit != "" {
		fixed = append(fixed, `unit="`+unit+`"`)
	}
	return "{" + strings.Join(fixed, ",") + "}"
}

var queries = map[string]query{
	// Tasks finished per minute, idle polls left out.
	"throughput": {true, func(u, w string) string {
		return fmt.Sprintf(`60 * sum by (unit) (rate(crew_fleet_tasks_finished_total%s[%s]))`, sel(u, `outcome="done"`), w)
	}},
	// Done over done plus failed; absent while neither happened.
	"success_rate": {true, func(u, w string) string {
		return fmt.Sprintf(`sum by (unit) (rate(crew_fleet_tasks_finished_total%s[%s])) / sum by (unit) (rate(crew_fleet_tasks_finished_total%s[%s]))`,
			sel(u, `outcome="done"`), w, sel(u, `outcome=~"done|failed"`), w)
	}},
	"failures": {false, func(_, w string) string {
		return fmt.Sprintf(`sum by (reason) (increase(crew_fleet_task_failures_total[%s]))`, w)
	}},
	// Share of the window spent idle, 0 to 1.
	"idle_time": {true, func(u, w string) string {
		return fmt.Sprintf(`sum by (unit) (rate(crew_fleet_unit_state_seconds_total%s[%s]))`, sel(u, `state="idle"`), w)
	}},
	"items_gathered": {true, func(u, w string) string {
		return fmt.Sprintf(`sum by (unit) (increase(crew_fleet_gathered_items_total%s[%s]))`, sel(u), w)
	}},
	"deaths": {true, func(u, w string) string {
		return fmt.Sprintf(`sum by (unit) (increase(crew_fleet_unit_deaths_total%s[%s]))`, sel(u), w)
	}},
	"units_online": {false, func(_, _ string) string { return `sum(crew_fleet_units_online)` }},
}

// Gate is the part of auth.Auth the route needs.
type Gate interface {
	Operator(r *http.Request) (auth.Operator, bool)
}

// API serves GET /v1/metrics/query.
type API struct {
	base      string
	client    *http.Client
	now       func() time.Time
	knownUnit func(string) bool
	log       *logging.Logger
}

// New reads from the Prometheus at base; an empty base leaves the route
// answering 503, which is a deployment with no metric history.
func New(base string, knownUnit func(string) bool, log *logging.Logger) *API {
	return &API{base: strings.TrimRight(base, "/"), client: &http.Client{Timeout: timeout}, now: time.Now, knownUnit: knownUnit, log: log}
}

type series struct {
	Labels map[string]string `json:"labels"`
	// Points are [Unix milliseconds, value].
	Points [][2]float64 `json:"points"`
}

type result struct {
	Metric string   `json:"metric"`
	StepS  int      `json:"step_s"`
	Series []series `json:"series"`
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

// MountOperator registers the route for signed-in operators.
func (a *API) MountOperator(mux *http.ServeMux, g Gate) {
	mux.HandleFunc("GET /v1/metrics/query", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := g.Operator(r); !ok {
			fail(w, http.StatusUnauthorized, "signed_out")
			return
		}
		a.query(w, r)
	})
}

// span reads an optional duration parameter.
func span(r *http.Request, name string, def time.Duration) (time.Duration, bool) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return def, true
	}
	d, err := time.ParseDuration(s)
	return d, err == nil
}

func (a *API) query(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("metric")
	q, ok := queries[name]
	if !ok {
		fail(w, http.StatusBadRequest, "unknown metric")
		return
	}
	unit := r.URL.Query().Get("unit")
	if unit != "" {
		if !q.perUnit {
			fail(w, http.StatusBadRequest, "this metric is not kept per unit")
			return
		}
		// The roster check is also what keeps the value out of PromQL syntax.
		if !a.knownUnit(unit) {
			fail(w, http.StatusNotFound, "unknown unit")
			return
		}
	}
	rng, ok := span(r, "range", defaultRange)
	if !ok || rng < minRange || rng > maxRange {
		fail(w, http.StatusBadRequest, "range must be a duration between 15m and 168h")
		return
	}
	step, ok := span(r, "step", max(minStep, (rng/maxPoints).Truncate(time.Minute)+time.Minute))
	if !ok || step < minStep || step > rng || rng/step > maxPoints {
		fail(w, http.StatusBadRequest, "step must be at least 1m, at most the range and give at most 500 points")
		return
	}
	if a.base == "" {
		fail(w, http.StatusServiceUnavailable, "metric history is not configured")
		return
	}
	got, err := a.fetch(r.Context(), q.expr(unit, seconds(max(step, minWindow))), rng, step)
	if err != nil {
		if r.Context().Err() == nil {
			a.log.Warn("metrics_query_failed", logging.Fields{"metric": name, "error": err.Error()})
			fail(w, http.StatusServiceUnavailable, "metric history unavailable")
		}
		return
	}
	reply(w, http.StatusOK, result{Metric: name, StepS: int(step.Seconds()), Series: got})
}

func seconds(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) + "s" }

func (a *API) fetch(ctx context.Context, expr string, rng, step time.Duration) ([]series, error) {
	end := a.now()
	form := url.Values{
		"query": {expr},
		"start": {strconv.FormatInt(end.Add(-rng).Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {seconds(step)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/api/v1/query_range", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("prometheus answered %d", res.StatusCode)
	}
	var body struct {
		Data struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Values [][2]any          `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&body); err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}
	out := []series{}
	for _, s := range body.Data.Result {
		got := series{Labels: map[string]string{}, Points: [][2]float64{}}
		for _, k := range []string{"unit", "reason"} {
			if v := s.Metric[k]; v != "" {
				got.Labels[k] = v
			}
		}
		for _, p := range s.Values {
			at, ok := p[0].(float64)
			text, isText := p[1].(string)
			v, err := strconv.ParseFloat(text, 64)
			// A ratio with nothing under it is NaN, which is no point at all.
			if !ok || !isText || err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				continue
			}
			got.Points = append(got.Points, [2]float64{math.Round(at * 1000), v})
		}
		out = append(out, got)
	}
	return out, nil
}
