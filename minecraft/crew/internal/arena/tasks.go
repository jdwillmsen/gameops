package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// UnitTasks runs one task on a unit and waits for it to end.
type UnitTasks interface {
	Run(ctx context.Context, unit string, body []byte) error
}

const (
	taskWait = time.Minute
	taskPoll = time.Second
	maxReply = 1 << 20
)

// HTTPTasks is the units' own task API.
type HTTPTasks struct {
	// URLs is each unit's base URL by name.
	URLs  map[string]string
	Token string

	Client *http.Client
	Poll   time.Duration
}

// NewHTTPTasks reads "Name=url,Name=url". The token is sent to these URLs, so
// a malformed one stops the run before anything moves.
func NewHTTPTasks(spec, token string) (*HTTPTasks, error) {
	if token == "" {
		return nil, errors.New("the task API needs a token")
	}
	h := &HTTPTasks{URLs: map[string]string{}, Token: token}
	for _, pair := range strings.Split(spec, ",") {
		name, raw, ok := strings.Cut(strings.TrimSpace(pair), "=")
		u, err := url.Parse(raw)
		if !ok || name == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("tasks url %q is not name=http(s)://host", pair)
		}
		if err := ValidateLabTaskHost(u.Hostname()); err != nil {
			return nil, err
		}
		h.URLs[name] = strings.TrimSuffix(raw, "/")
	}
	return h, nil
}

type taskState struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

func (h *HTTPTasks) call(ctx context.Context, method, url string, body []byte, into any) error {
	ctx, cancel := context.WithTimeout(ctx, damageReadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	reply, err := io.ReadAll(io.LimitReader(res.Body, maxReply))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(reply)))
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(reply, into)
}

func (h *HTTPTasks) Run(ctx context.Context, unit string, body []byte) error {
	base, ok := h.URLs[unit]
	if !ok {
		return fmt.Errorf("no tasks url for %s", unit)
	}
	var sent taskState
	if err := h.call(ctx, http.MethodPost, base+"/v1/tasks", body, &sent); err != nil {
		return err
	}
	poll := h.Poll
	if poll <= 0 {
		poll = taskPoll
	}
	deadline := time.After(taskWait)
	for {
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), h.cancel(base, sent.ID))
		case <-deadline:
			return errors.Join(fmt.Errorf("the task did not end within %s", taskWait), h.cancel(base, sent.ID))
		case <-time.After(poll):
		}
		var tasks []taskState
		if err := h.call(ctx, http.MethodGet, base+"/v1/tasks", nil, &tasks); err != nil {
			return errors.Join(err, h.cancel(base, sent.ID))
		}
		for _, t := range tasks {
			if t.ID != sent.ID {
				continue
			}
			switch t.State {
			case "done":
				return nil
			case "queued", "running":
			default:
				return fmt.Errorf("task %s: %s", t.State, t.Reason)
			}
		}
	}
}

// cancel uses its own context: the caller's is often the reason to cancel.
func (h *HTTPTasks) cancel(base, id string) error {
	return h.call(context.Background(), http.MethodPost, base+"/v1/tasks/"+url.PathEscape(id)+"/cancel", nil, nil)
}
