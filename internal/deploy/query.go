package deploy

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// MaxQueryRows is how many rows of a result are returned.
const MaxQueryRows = 500

// maxSQL is the longest statement accepted.
const maxSQL = 20000

// QueryResult is what a statement returned. A statement that returns rows
// fills Columns and Rows; any other gives its own output in Text, such as
// "UPDATE 3".
type QueryResult struct {
	Columns []string    `json:"columns,omitempty"`
	Rows    [][]*string `json:"rows,omitempty"`
	// Truncated is true when there were more rows than are returned.
	Truncated bool   `json:"truncated,omitempty"`
	Text      string `json:"text,omitempty"`
	Millis    int64  `json:"ms"`
}

const (
	nullMark = "@@NULL@@"
	exitMark = "@@EXIT "
)

var firstWord = regexp.MustCompile(`^[A-Za-z]+`)

// returnsRows says whether the statement gives a result set, so it can be
// shown as a table: it looks at the first word, past comments and brackets.
func returnsRows(sql string) bool {
	s := sql
	for {
		s = strings.TrimLeft(s, " \t\r\n(")
		switch {
		case strings.HasPrefix(s, "--"):
			_, s, _ = strings.Cut(s, "\n")
		case strings.HasPrefix(s, "/*"):
			var ok bool
			if _, s, ok = strings.Cut(s, "*/"); !ok {
				return false
			}
		default:
			switch strings.ToLower(firstWord.FindString(s)) {
			case "select", "with", "values", "table", "show", "explain":
				return true
			}
			return false
		}
	}
}

func querySQL(sql string) (string, error) {
	sql = strings.TrimSpace(sql)
	switch {
	case sql == "":
		return "", errors.New("write a statement to run")
	case len(sql) > maxSQL:
		return "", fmt.Errorf("the statement is longer than %d characters", maxSQL)
	case strings.ContainsRune(sql, 0) || strings.Contains(sql, "MK_SQL") || strings.Contains(sql, heredocEnd):
		return "", errors.New("the statement has text that cannot be sent")
	}
	return sql, nil
}

// postgresQuery runs a statement in the database. Unless write is set it runs
// in a read-only session, which stops a mistake, but is not a barrier against
// a statement that sets the session back.
func postgresQuery(app, attachment, sql string, write bool) (string, bool, error) {
	sql, err := querySQL(sql)
	if err != nil {
		return "", false, err
	}
	rows := returnsRows(sql)
	opts := "-c statement_timeout=15000"
	if !write {
		opts += " -c default_transaction_read_only=on"
	}
	format := ""
	if rows {
		format = fmt.Sprintf("-q --csv -P null=%s", nullMark)
	}
	inner := fmt.Sprintf(`export PGOPTIONS='%s'
SQL=$(cat <<'MK_SQL'
%s
MK_SQL
)
psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -X %s -v ON_ERROR_STOP=1 -c "$SQL" 2>&1
rc=$?
echo
echo "%s$rc"`, opts, sql, format, exitMark)
	return inPod(app, attachment, "data", inner), rows, nil
}

func parseQuery(out []byte, rows bool, took time.Duration) (QueryResult, error) {
	text := string(out)
	res := QueryResult{Millis: took.Milliseconds()}
	cutOff := false
	i := strings.LastIndex(text, "\n"+exitMark)
	if i < 0 {
		cutOff = true // the output was cut short by the size limit
	} else {
		code, _ := strconv.Atoi(strings.TrimSpace(text[i+1+len(exitMark):]))
		text = text[:i]
		if code != 0 {
			return QueryResult{}, fmt.Errorf("%w: %s", errBrowse, strings.TrimSpace(cleanPsqlError(text)))
		}
	}
	if !rows {
		res.Text = cut(strings.TrimSpace(text), 20000)
		return res, nil
	}
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		res.Text = strings.TrimSpace(text)
		return res, nil
	}
	res.Columns = header
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			cutOff = true
			break
		}
		if len(res.Rows) == MaxQueryRows {
			res.Truncated = true
			break
		}
		row := make([]*string, len(header))
		for j := range row {
			if j >= len(rec) || rec[j] == nullMark {
				continue
			}
			c := cut(rec[j], maxCell)
			row[j] = &c
		}
		res.Rows = append(res.Rows, row)
	}
	if cutOff {
		res.Truncated = true
	}
	return res, nil
}

// cleanPsqlError drops the "psql:" prefix psql puts before its messages.
func cleanPsqlError(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "psql: ") {
			l = strings.TrimPrefix(l, "psql: ")
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// ErrProtectedWrite is returned for a change to the data of a protected environment.
var ErrProtectedWrite = &store.Precondition{Msg: "this environment is protected: its data can be read here, but changed only from outside minikloud"}

// Query runs one statement in a data service of an app. Only Postgres takes
// statements. It is read only unless write is set, and a protected
// environment is never written.
func (e *Engine) Query(ctx context.Context, app store.App, attachment, sql string, write bool) (QueryResult, error) {
	s, err := e.Spec(app)
	if err != nil {
		return QueryResult{}, err
	}
	a, ok := s.Attachments[attachment]
	if !ok {
		return QueryResult{}, invalid("the app has no attachment %q", attachment)
	}
	if a.Engine != spec.EnginePostgres {
		return QueryResult{}, invalid("statements can only be run in Postgres, not %s", a.Engine)
	}
	if write && app.Protected {
		return QueryResult{}, ErrProtectedWrite
	}
	script, rows, err := postgresQuery(app.Name, attachment, sql, write)
	if err != nil {
		return QueryResult{}, invalid("%v", err)
	}
	var out bytes.Buffer
	start := time.Now()
	if err := e.runner.RunOnServer(ctx, app.ClusterID, script, &out); err != nil && out.Len() == 0 {
		return QueryResult{}, err
	}
	return parseQuery(out.Bytes(), rows, time.Since(start))
}
