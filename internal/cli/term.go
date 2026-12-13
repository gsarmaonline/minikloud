package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"
)

// exitError makes mk exit with the status a remote command ended with,
// without printing a message.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func (c *Client) wsURL(path string, q url.Values) string {
	u := c.Base + path
	switch {
	case strings.HasPrefix(u, "https://"):
		u = "wss://" + strings.TrimPrefix(u, "https://")
	case strings.HasPrefix(u, "http://"):
		u = "ws://" + strings.TrimPrefix(u, "http://")
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// terminalSize is the size of this terminal, or 80x24.
func terminalSize() (cols, rows int) {
	if c, r, err := term.GetSize(int(os.Stdout.Fd())); err == nil && c > 0 && r > 0 {
		return c, r
	}
	return 80, 24
}

// session runs a command or shell on the server over a WebSocket and returns
// how it ended. With tty the local terminal is put in raw mode and resized
// with the window; with stdin, what is typed or piped is sent.
func (c *Client) session(path string, q url.Values, tty, stdin bool, stdout io.Writer) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if tty {
		cols, rows := terminalSize()
		q.Set("cols", fmt.Sprint(cols))
		q.Set("rows", fmt.Sprint(rows))
	}
	h := http.Header{}
	if c.Token != "" {
		h.Set("Authorization", "Bearer "+c.Token)
	}
	conn, resp, err := websocket.Dial(ctx, c.wsURL(path, q), &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			resp.Body.Close()
			return 0, apiError(resp.StatusCode, body)
		}
		return 0, fmt.Errorf("cannot reach %s: %w", c.Base, err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)

	if tty && isTTY(os.Stdin) {
		if old, err := term.MakeRaw(int(os.Stdin.Fd())); err == nil {
			defer term.Restore(int(os.Stdin.Fd()), old)
		}
	}

	var wmu sync.Mutex
	send := func(kind websocket.MessageType, b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
		defer wcancel()
		return conn.Write(wctx, kind, b)
	}
	if tty {
		stop := onResize(func() {
			cols, rows := terminalSize()
			b, _ := json.Marshal(map[string]any{"type": "resize", "cols": cols, "rows": rows})
			_ = send(websocket.MessageText, b)
		})
		defer stop()
	}
	if stdin {
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := os.Stdin.Read(buf)
				if n > 0 {
					if send(websocket.MessageBinary, buf[:n]) != nil {
						return
					}
				}
				if err != nil {
					if !tty {
						_ = send(websocket.MessageText, []byte(`{"type":"eof"}`))
					}
					return
				}
			}
		}()
	}

	code := -1
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			if code >= 0 || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
				return code, nil
			}
			if websocket.CloseStatus(err) == websocket.StatusInternalError {
				return 0, errors.New(strings.TrimSpace(err.Error()))
			}
			return code, err
		}
		if kind == websocket.MessageBinary {
			if _, err := stdout.Write(data); err != nil {
				return code, err
			}
			continue
		}
		var m struct {
			Type string `json:"type"`
			Code int    `json:"code"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "exit" {
			code = m.Code
		}
	}
}
