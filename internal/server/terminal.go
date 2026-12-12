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

// nodeTerminal opens a shell on a node and carries it over a WebSocket:
// binary messages are the terminal's bytes in both directions, and a text
// message from the page is {"type":"resize","cols":80,"rows":24}. The
// browser's origin must be minikloud's own, so a page on another site cannot
// open a shell with the user's login.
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

	ctx, cancel := context.WithTimeout(r.Context(), terminalMax)
	defer cancel()
	q := r.URL.Query()
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	connectCtx, stop := context.WithTimeout(ctx, 20*time.Second)
	sh, err := s.nodes.OpenShell(connectCtx, id, cols, rows)
	stop()
	if err != nil {
		conn.Close(websocket.StatusInternalError, truncate(err.Error(), 120))
		return
	}
	defer sh.Close()
	start := time.Now()
	s.logger.Info("terminal opened", "node", node.Name, "remote", r.RemoteAddr)
	defer func() {
		s.logger.Info("terminal closed", "node", node.Name, "after", time.Since(start).Round(time.Second))
	}()

	var lastInput atomic.Int64
	lastInput.Store(time.Now().UnixNano())

	// The shell's output to the page.
	go func() {
		defer cancel()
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
	// Close an idle terminal.
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if time.Since(time.Unix(0, lastInput.Load())) > terminalIdle {
					cancel()
					return
				}
			}
		}
	}()
	go func() {
		select {
		case <-sh.Done():
		case <-ctx.Done():
		}
		cancel()
	}()

	// The page's keys and resizes to the shell.
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		lastInput.Store(time.Now().UnixNano())
		switch kind {
		case websocket.MessageBinary:
			if _, err := sh.Write(data); err != nil {
				cancel()
			}
		case websocket.MessageText:
			var c struct {
				Type       string `json:"type"`
				Cols, Rows int
			}
			if json.Unmarshal(data, &c) == nil && c.Type == "resize" {
				_ = sh.Resize(c.Cols, c.Rows)
			}
		}
	}
	conn.Close(websocket.StatusNormalClosure, "")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
