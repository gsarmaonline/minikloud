package deploy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"minikloud/internal/spec"
	"minikloud/internal/store"
)

// Browsing reads what a data service of an app holds. It only reads: a
// Postgres session is read-only, and a Redis or S3 command that writes is
// never built. The reads run inside the service's own pod, so nothing has to
// be opened to the network.

const (
	// MaxRows is the most rows of a table one request returns.
	MaxRows = 100
	// maxKeys is how many keys one Redis scan asks for.
	maxKeys = 500
	// maxCell cuts a long value so one row cannot fill the page.
	maxCell = 500
	// previewBytes is how much of an object or a Redis string is read.
	previewBytes = 64 * 1024
	// maxOutput bounds what one read sends back through the shell.
	maxOutput = 4 << 20
)

// BrowseQuery says what to read. Which fields count depends on the engine.
type BrowseQuery struct {
	// Postgres: Table is "schema.name"; without it the tables are listed.
	Table  string
	Offset int
	Limit  int
	// Redis: Match is a key pattern, Cursor continues a scan, and Key is
	// the key to show.
	Match  string
	Cursor string
	Key    string
	// S3: Prefix is the folder to list, and Key the object to show.
	Prefix string
}

type TableInfo struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Rows   int64  `json:"rows"`
	Bytes  int64  `json:"bytes"`
}

type RedisKey struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	TTL   int64  `json:"ttl"` // seconds; -1 never expires
	Size  int64  `json:"size"`
	Value any    `json:"value"`
	// Cut is true when only the start of a large value is shown.
	Cut bool `json:"cut,omitempty"`
}

type S3Object struct {
	Name     string `json:"name"`
	Dir      bool   `json:"dir,omitempty"`
	Size     int64  `json:"size"`
	Modified string `json:"modified,omitempty"`
	Type     string `json:"type,omitempty"`
}

type S3Preview struct {
	S3Object
	Key string `json:"key"`
	// Text is the start of the object when it is text; Binary says it is not.
	Text   string `json:"text,omitempty"`
	Binary bool   `json:"binary,omitempty"`
	Cut    bool   `json:"cut,omitempty"`
}

// DataView is what a data service holds, in the shape of its engine.
type DataView struct {
	Engine string `json:"engine"`

	Tables  []TableInfo `json:"tables,omitempty"`
	Table   string      `json:"table,omitempty"`
	Columns []string    `json:"columns,omitempty"`
	Rows    [][]*string `json:"rows,omitempty"`
	Offset  int         `json:"offset,omitempty"`
	Limit   int         `json:"limit,omitempty"`
	HasMore bool        `json:"has_more,omitempty"`

	DBSize *int64    `json:"db_size,omitempty"`
	Keys   []string  `json:"keys,omitempty"`
	Cursor string    `json:"cursor,omitempty"`
	Key    *RedisKey `json:"key,omitempty"`

	Prefix  string     `json:"prefix,omitempty"`
	Bucket  string     `json:"bucket,omitempty"`
	Objects []S3Object `json:"objects,omitempty"`
	Object  *S3Preview `json:"object,omitempty"`
}

var (
	pgIdent    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
	redisCurs  = regexp.MustCompile(`^[0-9]{1,20}$`)
	errBrowse  = errors.New("cannot browse")
	heredocEnd = "MK_BROWSE_EOF"
)

// shq quotes a value for a POSIX shell.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// inPod runs a script inside a container of the attachment's pod.
func inPod(app, attachment, container, inner string) string {
	return fmt.Sprintf("kubectl -n %s exec -i %s-0 -c %s -- sh -s 2>&1 <<'%s' | head -c %d\n%s\n%s\n",
		Namespace(app), attachment, container, heredocEnd, maxOutput, inner, heredocEnd)
}

// Browse reads from one data service of an app.
func (e *Engine) Browse(ctx context.Context, app store.App, attachment string, q BrowseQuery) (DataView, error) {
	s, err := e.Spec(app)
	if err != nil {
		return DataView{}, err
	}
	a, ok := s.Attachments[attachment]
	if !ok {
		return DataView{}, invalid("the app has no attachment %q", attachment)
	}
	var script string
	switch a.Engine {
	case spec.EnginePostgres:
		script, err = postgresScript(app.Name, attachment, q)
	case spec.EngineRedis:
		script, err = redisScript(app.Name, attachment, q)
	case spec.EngineS3:
		script, err = s3Script(app.Name, attachment, a.Database, q)
	default:
		return DataView{}, invalid("%s cannot be browsed", a.Engine)
	}
	if err != nil {
		return DataView{}, invalid("%v", err)
	}
	var out bytes.Buffer
	if err := e.runner.RunOnServer(ctx, app.ClusterID, script, &out); err != nil {
		if out.Len() > 0 {
			return DataView{}, fmt.Errorf("%w: %s", errBrowse, strings.TrimSpace(firstLines(out.String(), 4)))
		}
		return DataView{}, err
	}
	switch a.Engine {
	case spec.EnginePostgres:
		return parsePostgres(out.Bytes(), q)
	case spec.EngineRedis:
		return parseRedis(out.Bytes(), q)
	default:
		return parseS3(out.Bytes(), a.Database, q)
	}
}

// IsBrowseError reports whether err came from the service refusing the read.
func IsBrowseError(err error) bool { return errors.Is(err, errBrowse) }

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// ---- Postgres

const pgTables = `select coalesce(json_agg(t), '[]') from (
  select n.nspname as schema, c.relname as name, greatest(c.reltuples, 0)::bigint as rows,
         pg_total_relation_size(c.oid) as bytes
  from pg_class c join pg_namespace n on n.oid = c.relnamespace
  where c.relkind in ('r', 'p', 'm', 'v') and n.nspname not in ('pg_catalog', 'information_schema')
    and n.nspname not like 'pg_toast%' and n.nspname not like 'pg_temp%'
  order by 1, 2) t;`

func splitTable(t string) (schema, name string, err error) {
	schema, name, ok := strings.Cut(t, ".")
	if !ok || !pgIdent.MatchString(schema) || !pgIdent.MatchString(name) {
		return "", "", fmt.Errorf("table %q is not schema.name", t)
	}
	return schema, name, nil
}

func clampLimit(n int) int {
	if n < 1 {
		return 50
	}
	if n > MaxRows {
		return MaxRows
	}
	return n
}

func postgresScript(app, attachment string, q BrowseQuery) (string, error) {
	sql := pgTables
	if q.Table != "" {
		schema, name, err := splitTable(q.Table)
		if err != nil {
			return "", err
		}
		if q.Offset < 0 {
			q.Offset = 0
		}
		sql = fmt.Sprintf(`select json_agg(attname order by attnum) from pg_attribute
  where attrelid = '"%[1]s"."%[2]s"'::regclass and attnum > 0 and not attisdropped;
select row_to_json(t) from (select * from "%[1]s"."%[2]s" offset %[3]d limit %[4]d) t;`,
			schema, name, q.Offset, clampLimit(q.Limit)+1)
	}
	inner := fmt.Sprintf(`export PGOPTIONS='-c default_transaction_read_only=on -c statement_timeout=10000'
psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -X -q -At -v ON_ERROR_STOP=1 <<'MK_SQL'
%s
MK_SQL`, sql)
	return inPod(app, attachment, "data", inner), nil
}

func parsePostgres(out []byte, q BrowseQuery) (DataView, error) {
	v := DataView{Engine: string(spec.EnginePostgres)}
	text := strings.TrimSpace(string(out))
	if q.Table == "" {
		if err := json.Unmarshal([]byte(text), &v.Tables); err != nil {
			return DataView{}, fmt.Errorf("%w: %s", errBrowse, firstLines(text, 3))
		}
		return v, nil
	}
	lines := strings.Split(text, "\n")
	if err := json.Unmarshal([]byte(lines[0]), &v.Columns); err != nil || len(v.Columns) == 0 {
		return DataView{}, fmt.Errorf("%w: %s", errBrowse, firstLines(text, 3))
	}
	limit := clampLimit(q.Limit)
	v.Table, v.Offset, v.Limit = q.Table, max(q.Offset, 0), limit
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(v.Rows) == limit {
			v.HasMore = true
			break
		}
		row, err := orderedRow(line, v.Columns)
		if err != nil {
			return DataView{}, fmt.Errorf("%w: unreadable row", errBrowse)
		}
		v.Rows = append(v.Rows, row)
	}
	return v, nil
}

// orderedRow reads one JSON object into cells in the order of columns.
func orderedRow(line string, columns []string) ([]*string, error) {
	var m map[string]json.RawMessage
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	row := make([]*string, len(columns))
	for i, c := range columns {
		raw, ok := m[c]
		if !ok || string(raw) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			s = string(raw) // a number, a boolean, an object or an array
		}
		s = cut(s, maxCell)
		row[i] = &s
	}
	return row, nil
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ---- Redis

func redisScript(app, attachment string, q BrowseQuery) (string, error) {
	head := `if [ -n "$REDIS_PASSWORD" ]; then export REDISCLI_AUTH="$REDIS_PASSWORD"; fi
r() { echo "@@$1"; shift; redis-cli --no-auth-warning --json "$@"; echo; }
`
	var body string
	if q.Key == "" {
		cursor := q.Cursor
		if cursor == "" {
			cursor = "0"
		}
		if !redisCurs.MatchString(cursor) {
			return "", fmt.Errorf("invalid cursor")
		}
		match := q.Match
		if match == "" {
			match = "*"
		}
		if len(match) > 200 || strings.ContainsRune(match, 0) {
			return "", fmt.Errorf("invalid pattern")
		}
		body = fmt.Sprintf("r size dbsize\nr scan scan %s match %s count %d\n", cursor, shq(match), maxKeys)
	} else {
		if len(q.Key) > 512 || strings.ContainsRune(q.Key, 0) {
			return "", fmt.Errorf("invalid key")
		}
		k := shq(q.Key)
		body = fmt.Sprintf(`r type type %[1]s
r ttl ttl %[1]s
case "$(redis-cli --no-auth-warning type %[1]s)" in
string) r size strlen %[1]s; r value getrange %[1]s 0 %[2]d ;;
list) r size llen %[1]s; r value lrange %[1]s 0 99 ;;
set) r size scard %[1]s; r value sscan %[1]s 0 count 100 ;;
hash) r size hlen %[1]s; r value hscan %[1]s 0 count 100 ;;
zset) r size zcard %[1]s; r value zrange %[1]s 0 99 withscores ;;
stream) r size xlen %[1]s; r value xrange %[1]s - + count 50 ;;
esac
`, k, previewBytes-1)
	}
	return inPod(app, attachment, "data", head+body), nil
}

// sections splits the output of the redis script into its named replies.
func sections(out []byte) map[string]string {
	m := map[string]string{}
	name := ""
	var b strings.Builder
	flush := func() {
		if name != "" {
			m[name] = strings.TrimSpace(b.String())
		}
		b.Reset()
	}
	for _, line := range strings.Split(string(out), "\n") {
		if rest, ok := strings.CutPrefix(line, "@@"); ok {
			flush()
			name = rest
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	flush()
	return m
}

func parseRedis(out []byte, q BrowseQuery) (DataView, error) {
	v := DataView{Engine: string(spec.EngineRedis)}
	sec := sections(out)
	if q.Key == "" {
		var n int64
		if err := json.Unmarshal([]byte(sec["size"]), &n); err != nil {
			return DataView{}, fmt.Errorf("%w: %s", errBrowse, firstLines(string(out), 3))
		}
		v.DBSize = &n
		var scan []json.RawMessage
		if err := json.Unmarshal([]byte(sec["scan"]), &scan); err != nil || len(scan) != 2 {
			return DataView{}, fmt.Errorf("%w: %s", errBrowse, firstLines(sec["scan"], 3))
		}
		var cursor string
		_ = json.Unmarshal(scan[0], &cursor)
		if err := json.Unmarshal(scan[1], &v.Keys); err != nil {
			return DataView{}, fmt.Errorf("%w: unreadable keys", errBrowse)
		}
		if cursor != "0" {
			v.Cursor = cursor
		}
		return v, nil
	}
	var typ string
	if err := json.Unmarshal([]byte(sec["type"]), &typ); err != nil || typ == "none" {
		return DataView{}, fmt.Errorf("%w: no key %q", errBrowse, q.Key)
	}
	k := &RedisKey{Key: q.Key, Type: typ}
	_ = json.Unmarshal([]byte(sec["ttl"]), &k.TTL)
	_ = json.Unmarshal([]byte(sec["size"]), &k.Size)
	var val any
	if raw := sec["value"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &val); err != nil {
			return DataView{}, fmt.Errorf("%w: unreadable value", errBrowse)
		}
	}
	switch typ {
	case "string":
		s, _ := val.(string)
		k.Cut = k.Size > int64(len(s))
		val = s
	case "set", "hash":
		// SSCAN and HSCAN answer [cursor, [items]].
		if pair, ok := val.([]any); ok && len(pair) == 2 {
			if cur, _ := pair[0].(string); cur != "0" {
				k.Cut = true
			}
			val = pair[1]
		}
		if typ == "hash" {
			val = pairs(val)
		}
	case "list", "zset", "stream":
		if n, ok := val.([]any); ok && int64(len(n)) < k.Size && typ != "zset" {
			k.Cut = true
		} else if ok && typ == "zset" {
			k.Cut = int64(len(n)/2) < k.Size
			val = zpairs(val)
		}
	}
	k.Value = val
	v.Key = k
	return v, nil
}

// pairs turns a flat [field, value, ...] reply into a list of pairs.
func pairs(v any) any {
	flat, _ := v.([]any)
	out := make([][2]any, 0, len(flat)/2)
	for i := 0; i+1 < len(flat); i += 2 {
		out = append(out, [2]any{flat[i], flat[i+1]})
	}
	return out
}

func zpairs(v any) any { return pairs(v) }

// ---- S3

func safeKey(k string) error {
	if len(k) > 1024 || strings.ContainsRune(k, 0) {
		return fmt.Errorf("invalid key")
	}
	for _, seg := range strings.Split(k, "/") {
		if seg == ".." {
			return fmt.Errorf("invalid key")
		}
	}
	return nil
}

func s3Script(app, attachment, bucket string, q BrowseQuery) (string, error) {
	if bucket == "" {
		return "", fmt.Errorf("the attachment has no bucket")
	}
	var body string
	if q.Key == "" {
		prefix := strings.Trim(q.Prefix, "/")
		if err := safeKey(prefix); err != nil {
			return "", err
		}
		path := bucket
		if prefix != "" {
			path += "/" + prefix
		}
		body = "echo @@list\nrclone -q lsjson " + shq("s3:"+path) + "\n"
	} else {
		if err := safeKey(q.Key); err != nil {
			return "", err
		}
		p := shq("s3:" + bucket + "/" + q.Key)
		body = fmt.Sprintf("echo @@meta\nrclone -q lsjson %[1]s\necho @@data\nrclone -q cat --count %[2]d %[1]s | base64\n", p, previewBytes)
	}
	return inPod(app, attachment, "bucket", body), nil
}

type rcloneEntry struct {
	Name    string `json:"Name"`
	Size    int64  `json:"Size"`
	Mime    string `json:"MimeType"`
	ModTime string `json:"ModTime"`
	IsDir   bool   `json:"IsDir"`
}

func (r rcloneEntry) object() S3Object {
	o := S3Object{Name: r.Name, Dir: r.IsDir, Type: r.Mime}
	if !r.IsDir {
		o.Size, o.Modified = r.Size, r.ModTime
	} else {
		o.Type = ""
	}
	return o
}

func parseS3(out []byte, bucket string, q BrowseQuery) (DataView, error) {
	v := DataView{Engine: string(spec.EngineS3), Bucket: bucket}
	sec := sections(out)
	if q.Key == "" {
		var list []rcloneEntry
		if err := json.Unmarshal([]byte(sec["list"]), &list); err != nil {
			return DataView{}, fmt.Errorf("%w: %s", errBrowse, firstLines(string(out), 3))
		}
		v.Prefix = strings.Trim(q.Prefix, "/")
		for _, e := range list {
			v.Objects = append(v.Objects, e.object())
		}
		sort.SliceStable(v.Objects, func(i, j int) bool {
			if v.Objects[i].Dir != v.Objects[j].Dir {
				return v.Objects[i].Dir
			}
			return v.Objects[i].Name < v.Objects[j].Name
		})
		return v, nil
	}
	var meta []rcloneEntry
	if err := json.Unmarshal([]byte(sec["meta"]), &meta); err != nil || len(meta) != 1 || meta[0].IsDir {
		return DataView{}, fmt.Errorf("%w: no object %q", errBrowse, q.Key)
	}
	p := &S3Preview{S3Object: meta[0].object(), Key: q.Key}
	data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(sec["data"], "\n", ""))
	if err != nil {
		return DataView{}, fmt.Errorf("%w: unreadable object", errBrowse)
	}
	p.Cut = p.Size > int64(len(data))
	// A cut in the middle of a character is not binary.
	body := data
	for i := 0; i < 3 && len(body) > 0 && !utf8.Valid(body); i++ {
		body = body[:len(body)-1]
	}
	if bytes.IndexByte(body, 0) >= 0 || !utf8.Valid(body) {
		p.Binary = true
	} else {
		p.Text = string(body)
	}
	v.Object = p
	return v, nil
}
