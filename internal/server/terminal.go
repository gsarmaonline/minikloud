package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"minikloud/internal/deploy"
	"minikloud/internal/kube"
	"minikloud/internal/nodes"
	"minikloud/internal/store"
)

const (
	// maxTerminals bounds the shells open at once, each a connection to a node.
	maxTerminals = 8
	// terminalIdle closes a terminal nobody has typed in.
	terminalIdle = 30 * time.Minute
	// terminalMax closes any terminal after this long.
	terminalMax = 8 * time.Hour
)

var openTerminals atomic.Int32

// nodeTerminal opens a shell on a node and carries it over a WebSocket (see
// serveTerminal for the messages). The browser's origin must be minikloud's
// own, so a page on another site cannot open a shell with the user's login.
func (s *Server) nodeTerminal(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	node, err := s.store.Node(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no such node")
			return
		}
		s.internalError(w, "terminal", err)
		return
	}
	s.serveTerminal(w, r, "node "+node.Name, func(ctx context.Context, cols, rows int) (*nodes.Shell, error) {
		return s.nodes.OpenShell(ctx, id, cols, rows)
	})
}

// execApp runs a command in a pod of an app, over the same WebSocket as a
// node terminal. The query says which pod and what to run: pod, container,
// one arg per word of the command, tty=1 for a terminal and stdin=1 to send
// input. It is as powerful as a shell in the app, so a protected environment
// asks for the confirmation every change does.
func (s *Server) execApp(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	app, err := s.store.App(r.Context(), id)
	if s.appErr(w, "exec", err) || !s.confirmed(w, r, app) {
		return
	}
	q := r.URL.Query()
	tty, stdin := q.Get("tty") == "1", q.Get("stdin") == "1"
	args, err := kube.ExecArgs(deploy.Namespace(app.Name), q.Get("pod"), q.Get("container"), q["arg"], tty, stdin)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.serveTerminal(w, r, "pod "+q.Get("pod")+" of "+app.Name, func(ctx context.Context, cols, rows int) (*nodes.Shell, error) {
		return s.nodes.OpenKubectl(ctx, app.ClusterID, cols, rows, tty, args)
	})
}

// serveTerminal carries a session over a WebSocket: binary messages are the
// bytes of the session in both directions. A text message from the page is
// {"type":"resize","cols":80,"rows":24}, or {"type":"eof"} to end the input of
// a command. When the session ends the server sends {"type":"exit","code":N}.
func (s *Server) serveTerminal(w http.ResponseWriter, r *http.Request, what string, open func(ctx context.Context, cols, rows int) (*nodes.Shell, error)) {
	if openTerminals.Add(1) > maxTerminals {
		openTerminals.Add(-1)
		writeError(w, http.StatusTooManyRequests, "too many terminals are open; close one first")
		return
	}
	defer openTerminals.Add(-1)

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has answered
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)

	// The connection is read and written under the request's context only: a
	// WebSocket is closed when a context it is using is cancelled, and the exit
	// message must still be sent after the session's output has ended.
	ctx := r.Context()
	q := r.URL.Query()
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	connectCtx, stop := context.WithTimeout(ctx, 20*time.Second)
	sh, err := open(connectCtx, cols, rows)
	stop()
	if err != nil {
		conn.Close(websocket.StatusInternalError, truncate(err.Error(), 120))
		return
	}
	defer sh.Close()
	start := time.Now()
	s.logger.Info("terminal opened", "target", what, "remote", r.RemoteAddr)
	defer func() {
		s.logger.Info("terminal closed", "target", what, "after", time.Since(start).Round(time.Second))
	}()

	var lastInput atomic.Int64
	lastInput.Store(time.Now().UnixNano())

	// The session's output to the page. outDone closes when the output has
	// ended, so everything written is sent before the exit message.
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, 32<<10)
		for {
			n, err := sh.Read(buf)
			if n > 0 {
				if werr := conn.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// The page's keys and resizes to the session. gone closes when the page
	// has gone away.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			lastInput.Store(time.Now().UnixNano())
			switch kind {
			case websocket.MessageBinary:
				if _, err := sh.Write(data); err != nil {
					return
				}
			case websocket.MessageText:
				var c struct {
					Type       string `json:"type"`
					Cols, Rows int
				}
				if json.Unmarshal(data, &c) != nil {
					continue
				}
				switch c.Type {
				case "resize":
					_ = sh.Resize(c.Cols, c.Rows)
				case "eof":
					_ = sh.CloseWrite()
				}
			}
		}
	}()

	idle := time.NewTicker(time.Minute)
	defer idle.Stop()
	limit := time.NewTimer(terminalMax)
	defer limit.Stop()
	for {
		select {
		case <-outDone:
			// Say how it ended, if it did.
			select {
			case <-sh.Done():
			case <-time.After(2 * time.Second):
			}
			msg, _ := json.Marshal(map[string]any{"type": "exit", "code": sh.ExitCode()})
			wctx, wcancel := context.WithTimeout(ctx, 3*time.Second)
			_ = conn.Write(wctx, websocket.MessageText, msg)
			wcancel()
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-gone:
			return
		case <-ctx.Done():
			return
		case <-limit.C:
			conn.Close(websocket.StatusNormalClosure, "time limit")
			return
		case <-idle.C:
			if time.Since(time.Unix(0, lastInput.Load())) > terminalIdle {
				conn.Close(websocket.StatusNormalClosure, "idle")
				return
			}
		case <-sh.Done():
			// A session whose output never ends is cut shortly after it has.
			select {
			case <-outDone:
			case <-gone:
				return
			case <-time.After(3 * time.Second):
				conn.Close(websocket.StatusNormalClosure, "")
				return
			}
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
