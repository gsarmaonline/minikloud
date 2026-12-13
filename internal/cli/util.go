package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
)

// table prints rows in aligned columns.
func table(w io.Writer, header []string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ago says how long ago t was, briefly.
func ago(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	d := time.Since(*t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func isTTY(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// ask reads a line from the terminal.
func ask(prompt string) (string, error) {
	if !isTTY(os.Stdin) {
		return "", errors.New("this needs a terminal; pass the value as a flag instead")
	}
	fmt.Fprint(os.Stderr, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func askSecret(prompt string) (string, error) {
	if !isTTY(os.Stdin) {
		// A script can pipe the secret in.
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		return strings.TrimRight(string(b), "\r\n"), err
	}
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

// confirm asks for a yes unless -y was given. Without a terminal and without
// -y it refuses, so a script never destroys something by accident.
func confirm(o *options, what string) error {
	if o.yes {
		return nil
	}
	if !isTTY(os.Stdin) {
		return fmt.Errorf("%s Pass -y to confirm", strings.TrimRight(what, "?.: ")+".")
	}
	a, err := ask(what + " [y/N] ")
	if err != nil || !strings.EqualFold(a, "y") && !strings.EqualFold(a, "yes") {
		return errors.New("cancelled")
	}
	return nil
}

// typeName makes the person type a name, for the actions that cannot be undone.
func typeName(o *options, what, name string) error {
	if o.yes {
		return nil
	}
	if !isTTY(os.Stdin) {
		return fmt.Errorf("%s. Pass -y to confirm", strings.TrimRight(what, ".: "))
	}
	a, err := ask(fmt.Sprintf("%s\nType %q to confirm: ", what, name))
	if err != nil || a != name {
		return errors.New("cancelled")
	}
	return nil
}

// timeValue reads a JSON time that may be null.
type timeValue = time.Time
