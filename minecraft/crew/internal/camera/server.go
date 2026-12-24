package camera

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

//go:embed web/index.html
var page []byte

//go:embed web/mesher.js
var mesher []byte

//go:embed web/entities.js
var entitiesJS []byte

//go:embed web/sky.js
var skyJS []byte

//go:embed web/equip.js
var equipJS []byte

//go:embed web/molang.js
var molangJS []byte

//go:embed web/quality.js
var qualityJS []byte

//go:embed web/blockent.js
var blockEntJS []byte

// A browser that stops reading must not pin a goroutine and a socket forever.
const writeTimeout = 5 * time.Second

// The page's quality levels each start at their own radius. Only this column
// of the page's table is needed here: it sizes the first replay, before the
// page can send its own radius. An explicit r still wins.
var qualityRadius = map[string]int{"low": 2, "med": 3, "high": 4}

// Mount adds the camera routes to the status API handler. It is the only way
// the camera becomes reachable: nothing registers itself.
func Mount(base http.Handler, h *Hub) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", base)
	mux.HandleFunc("GET /camera", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /v1/camera/mesher.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(mesher)
	})
	mux.HandleFunc("GET /v1/camera/entities.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(entitiesJS)
	})
	mux.HandleFunc("GET /v1/camera/sky.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(skyJS)
	})
	mux.HandleFunc("GET /v1/camera/equip.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(equipJS)
	})
	mux.HandleFunc("GET /v1/camera/molang.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(molangJS)
	})
	mux.HandleFunc("GET /v1/camera/quality.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(qualityJS)
	})
	mux.HandleFunc("GET /v1/camera/blockent.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(blockEntJS)
	})
	mux.HandleFunc("GET /v1/camera/pack.png", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.packData, "image/png", func(png, _ []byte) []byte { return png })
	})
	mux.HandleFunc("GET /v1/camera/pack.json", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.packData, "application/json", func(_, doc []byte) []byte { return doc })
	})
	mux.HandleFunc("GET /v1/camera/entities.png", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.modelData, "image/png", func(png, _ []byte) []byte { return png })
	})
	mux.HandleFunc("GET /v1/camera/entities.json", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.modelData, "application/json", func(_, doc []byte) []byte { return doc })
	})
	mux.HandleFunc("GET /v1/camera/stats", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(h.Stats())
	})
	mux.HandleFunc("GET /v1/camera/atlas.png", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.atlasData, "image/png", func(png, _ []byte) []byte { return png })
	})
	mux.HandleFunc("GET /v1/camera/atlas.json", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.atlasData, "application/json", func(_, doc []byte) []byte { return doc })
	})
	mux.HandleFunc("GET /v1/camera/items.png", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.itemData, "image/png", func(png, _ []byte) []byte { return png })
	})
	mux.HandleFunc("GET /v1/camera/items.json", func(w http.ResponseWriter, _ *http.Request) {
		serveSheet(w, h.itemData, "application/json", func(_, doc []byte) []byte { return doc })
	})
	mux.HandleFunc("GET /v1/camera/ws", h.serveWS)
	return mux
}

func (h *Hub) serveWS(w http.ResponseWriter, r *http.Request) {
	// A refused websocket handshake gives the page no status, so it probes
	// with a plain GET. Answered without Attach, which builds a full head and
	// counts a refusal, so a tile retrying every few seconds costs nothing.
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		if h.Full() {
			http.Error(w, "viewer limit reached", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "websocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	// Checked before the upgrade so a refused viewer gets a plain status the
	// page can act on, and no websocket state is allocated for it.
	v, err := h.Attach()
	if errors.Is(err, ErrFull) {
		http.Error(w, "viewer limit reached", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, "camera unavailable", http.StatusInternalServerError)
		return
	}
	defer v.Close()
	// Parsed at 8 bits so the value is bounded where it enters, not only by
	// SetRadius's clamp further in.
	query := r.URL.Query()
	if r, err := strconv.ParseUint(query.Get("r"), 10, 8); err == nil {
		v.SetRadius(int(r))
	} else if radius, ok := qualityRadius[query.Get("q")]; ok {
		v.SetRadius(radius)
	}

	// Accept refuses a cross-origin page by default; the viewer is served from
	// this same origin.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	// A page announces the newest wire version it reads. One that says nothing
	// was loaded before version 4 existed and is sent version 3.
	var down *v3Downgrader
	if wv, err := strconv.ParseUint(r.URL.Query().Get("wire"), 10, 8); err != nil || byte(wv) < wireVersion {
		down = &v3Downgrader{}
	}

	// The only thing a viewer says is how far it wants to see; the read loop
	// also keeps control frames answered.
	conn.SetReadLimit(16)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		for {
			_, msg, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if len(msg) == 2 && msg[0] == cmdRadius {
				v.SetRadius(int(msg[1]))
			}
		}
	}()
	for {
		m, err := v.Next(ctx)
		if err != nil {
			if errors.Is(err, ErrTooSlow) {
				_ = conn.Close(websocket.StatusTryAgainLater, "too slow")
			}
			return
		}
		if down != nil {
			if m, err = down.convert(m); err != nil {
				return
			}
		}
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		err = conn.Write(wctx, websocket.MessageBinary, m)
		cancel()
		if err != nil {
			return
		}
	}
}

// serveSheet answers 404 until the background build has finished, which a
// page only requests after the atlas frame, so a miss means a stale page.
func serveSheet(w http.ResponseWriter, data func() (png, doc []byte, ok bool), contentType string, pick func(png, doc []byte) []byte) {
	png, doc, ok := data()
	if !ok {
		http.Error(w, "no atlas", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	// The atlas changes only when the server version does, which restarts
	// the camera's viewers anyway.
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(pick(png, doc))
}
