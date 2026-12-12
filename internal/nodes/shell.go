package nodes

import (
	"context"
	"errors"
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

// Shell is an interactive login shell on a node: a PTY over SSH. It is what a
// terminal in the browser talks to. Close ends the shell and the connection.
type Shell struct {
	client *ssh.Client
	sess   *ssh.Session
	in     io.WriteCloser
	out    io.Reader
	once   sync.Once
	done   chan struct{}
	err    error
}

// OpenShell logs in to a node as its SSH user, with the same host key checks
// as every other connection, and starts a shell of the given size.
func (m *Manager) OpenShell(ctx context.Context, nodeID int64, cols, rows int) (*Shell, error) {
	node, err := m.store.Node(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	client, _, err := m.connect(ctx, node)
	if err != nil {
		return nil, err
	}
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, err
	}
	fail := func(err error) (*Shell, error) {
		sess.Close()
		client.Close()
		return nil, err
	}
	if cols < 1 || rows < 1 {
		cols, rows = 80, 24
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		return fail(err)
	}
	in, err := sess.StdinPipe()
	if err != nil {
		return fail(err)
	}
	// With a PTY the remote side sends stderr down the same stream.
	out, err := sess.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	if err := sess.Shell(); err != nil {
		return fail(err)
	}
	sh := &Shell{client: client, sess: sess, in: in, out: out, done: make(chan struct{})}
	go func() {
		sh.err = sess.Wait()
		close(sh.done)
	}()
	return sh, nil
}

func (s *Shell) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *Shell) Write(p []byte) (int, error) { return s.in.Write(p) }

// Resize tells the remote shell the size of the terminal.
func (s *Shell) Resize(cols, rows int) error {
	if cols < 1 || rows < 1 || cols > 1000 || rows > 1000 {
		return errors.New("bad terminal size")
	}
	return s.sess.WindowChange(rows, cols)
}

// Done is closed when the shell has ended.
func (s *Shell) Done() <-chan struct{} { return s.done }

func (s *Shell) Close() {
	s.once.Do(func() {
		s.sess.Close()
		s.client.Close()
	})
}
