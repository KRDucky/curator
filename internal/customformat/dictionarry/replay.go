// Package dictionarry reads the published Profilarr Compliant Database (PCD)
// in an isolated, disposable SQLite connection. It never writes to Curator's
// PostgreSQL database; accepted guide changes go through package guide.
package dictionarry

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KRDucky/curator/internal/guide"
	"modernc.org/libc"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	maxOperationBytes = 8 << 20
	maxInputBytes     = 96 << 20
	maxOperations     = 5000
	replayTimeout     = 90 * time.Second
	// SQLite-owned heap across all replay connections, including sorters and
	// temporary b-trees. SQLite is used only by the PCD reader in Curator.
	maxSQLiteHeap = 128 << 20
)

type operation struct {
	name  string
	order uint64
	sql   string
}

// operations reads immediate SQL files, ordered numerically. Unnumbered
// tweaks run last in filename order; schema and base operations stay strict.
// Reject aliases, links and ambiguous ordering rather than silently selecting
// an operation. The caller must provide an immutable filesystem while reading.
func operations(fsys fs.FS, dir string, optional bool, total *int) ([]operation, error) {
	root, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	found := false
	for _, e := range root {
		if e.Name() == dir {
			found = true
			if !e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
				return nil, fmt.Errorf("%s: unsafe operation directory", dir)
			}
		}
	}
	if !found && optional {
		return nil, nil
	}
	if !found {
		return nil, fmt.Errorf("missing %s directory", dir)
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxOperations {
		return nil, fmt.Errorf("too many entries in %s", dir)
	}
	var result []operation
	seen := map[uint64]bool{}
	var unnumbered []operation
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		if !e.Type().IsRegular() || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00/") {
			return nil, fmt.Errorf("unsafe operation %s/%s", dir, name)
		}
		prefix, _, ok := strings.Cut(name, ".")
		n, parseErr := strconv.ParseUint(prefix, 10, 64)
		numbered := ok && prefix != "" && strings.Trim(prefix, "0123456789") == ""
		if numbered {
			if parseErr != nil || seen[n] {
				return nil, fmt.Errorf("invalid or duplicate operation number: %s/%s", dir, name)
			}
			seen[n] = true
		} else if dir != "tweaks" {
			return nil, fmt.Errorf("invalid operation number: %s/%s", dir, name)
		}
		p := dir + "/" + name
		f, err := fsys.Open(p)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, maxOperationBytes+1))
		closeErr := f.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if len(b) > maxOperationBytes || len(b) > maxInputBytes-*total {
			return nil, fmt.Errorf("PCD operation size limit exceeded at %s", p)
		}
		if len(strings.TrimSpace(string(b))) == 0 {
			return nil, fmt.Errorf("empty operation %s", p)
		}
		if strings.ContainsRune(string(b), 0) {
			return nil, fmt.Errorf("NUL in operation %s", p)
		}
		*total += len(b)
		if numbered {
			result = append(result, operation{p, n, string(b)})
		} else {
			unnumbered = append(unnumbered, operation{p, 0, string(b)})
		}
	}
	if len(result) == 0 && !optional {
		return nil, fmt.Errorf("no SQL operations in %s", dir)
	}
	slices.SortFunc(result, func(a, b operation) int { return intCompare(a.order, b.order) })
	slices.SortFunc(unnumbered, func(a, b operation) int { return strings.Compare(a.name, b.name) })
	return append(result, unnumbered...), nil
}
func intCompare(a, b uint64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// readContext also bounds the database work when invoked by a download job.
func Read(schema, database fs.FS, revision string) (guide.Snapshot, error) {
	return ReadContext(context.Background(), schema, database, revision)
}
func ReadContext(ctx context.Context, schema, database fs.FS, revision string) (guide.Snapshot, error) {
	return readWithReplay(ctx, schema, database, revision, nil)
}

// inspect is an optional test-only observer of the completed isolated database.
func readWithReplay(ctx context.Context, schema, database fs.FS, revision string, inspect func(context.Context, *sql.Conn, guide.Snapshot) error) (guide.Snapshot, error) {
	callerCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, replayTimeout)
	defer cancel()
	if revision == "" {
		return guide.Snapshot{}, fmt.Errorf("missing Dictionarry revision")
	}
	total := 0
	ddl, err := operations(schema, "ops", false, &total)
	if err != nil {
		return guide.Snapshot{}, err
	}
	base, err := operations(database, "ops", false, &total)
	if err != nil {
		return guide.Snapshot{}, err
	}
	tweaks, err := operations(database, "tweaks", true, &total)
	if err != nil {
		return guide.Snapshot{}, err
	}
	db, c, lineage, policy, err := openReplay(ctx)
	if err != nil {
		return guide.Snapshot{}, err
	}
	defer db.Close()
	defer c.Close()
	for _, layer := range []struct {
		name   string
		ops    []operation
		schema bool
	}{{"schema", ddl, true}, {"base", base, false}, {"tweaks", tweaks, false}} {
		policy.schema = layer.schema
		for _, op := range layer.ops {
			if err := ctx.Err(); err != nil {
				return guide.Snapshot{}, err
			}
			policy.denied = ""
			if _, err := c.ExecContext(ctx, op.sql); err != nil {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				return guide.Snapshot{}, fmt.Errorf("replay Dictionarry %s %s: %w (policy: %s)", layer.name, op.name, err, policy.denied)
			}
			if lineage.err != nil {
				return guide.Snapshot{}, fmt.Errorf("%s: identity history: %w", op.name, lineage.err)
			}
		}
	}
	snapshot, err := readSnapshot(ctx, c, lineage, revision)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return guide.Snapshot{}, err
	}
	if inspect != nil {
		// The optional parity/corpus observer is not part of production replay.
		if err := inspect(callerCtx, c, snapshot); err != nil {
			return guide.Snapshot{}, err
		}
	}
	return snapshot, nil
}

type replayPolicy struct {
	schema bool
	denied string
}

func (p *replayPolicy) authorize(action sqlite.AuthorizerActionCode, arg1, arg2, db, source string) sqlite.AuthorizerReturnCode {
	// Only persistent main-memory tables; no virtual tables, temp objects,
	// PRAGMAs, ATTACH, DETACH, transaction instructions, or extension functions.
	// Even an upstream schema is untrusted. Only its DDL may change schema.
	allowed := false
	if db == "" || db == "main" {
		switch action {
		case sqlite.AuthSelect, sqlite.AuthRead, sqlite.AuthInsert, sqlite.AuthUpdate, sqlite.AuthDelete:
			allowed = true
		case sqlite.AuthCreateTable, sqlite.AuthCreateIndex, sqlite.AuthAlterTable, sqlite.AuthDropTable, sqlite.AuthDropIndex, sqlite.AuthReindex:
			allowed = p.schema
		case sqlite.AuthFunction:
			// Explicit allowlist: no filesystem, extension, virtual-table or
			// runtime-configuration functions even if a future SQLite adds one.
			switch strings.ToLower(arg2) {
			case "printf":
				allowed = p.schema // SQLite uses this internally during ALTER TABLE.
			case "abs", "cast", "char", "coalesce", "group_concat", "count", "current_timestamp", "current_date", "current_time", "date", "datetime", "glob", "ifnull", "iif", "instr", "json", "json_array", "json_extract", "json_object", "json_valid", "length", "like", "lower", "ltrim", "max", "min", "nullif", "replace", "round", "rtrim", "strftime", "substr", "substring", "sum", "total", "trim", "typeof", "unixepoch", "upper":
				allowed = true
			}
		}
	}
	if allowed {
		return sqlite.AuthorizerOK
	}
	p.denied = fmt.Sprintf("action %d (%s, %s)", action, arg1, arg2)
	return sqlite.AuthorizerDeny
}

// The pure-Go driver is built with SQLITE_DEFAULT_MEMSTATUS=0. Setting
// hard_heap_limit without enabling memory accounting can report success while
// imposing no limit at all. Configure once before the first SQLite connection;
// if another consumer has already initialized SQLite, fail closed.
var configureSQLiteMemory = sync.OnceValue(func() error {
	tls := libc.NewTLS()
	defer tls.Close()
	// ccgo's varargs ABI uses an eight-byte aligned slot for this integer.
	args := libc.Xmalloc(tls, 8)
	if args == 0 {
		return fmt.Errorf("could not allocate SQLite configuration argument")
	}
	defer libc.Xfree(tls, args)
	if rc := sqlite3.Xsqlite3_config(tls, sqlite3.SQLITE_CONFIG_MEMSTATUS, libc.VaList(args, int32(1))); rc != sqlite3.SQLITE_OK {
		return fmt.Errorf("could not enable SQLite memory accounting (code %d)", rc)
	}
	return nil
})

func openReplay(ctx context.Context) (*sql.DB, *sql.Conn, *history, *replayPolicy, error) {
	if err := configureSQLiteMemory(); err != nil {
		return nil, nil, nil, nil, err
	}
	db, err := sql.Open("sqlite", "file::memory:?mode=memory&cache=private&_defensive=1")
	if err != nil {
		return nil, nil, nil, nil, err
	}
	db.SetMaxOpenConns(1)
	c, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, nil, nil, nil, err
	}
	fail := func(e error) (*sql.DB, *sql.Conn, *history, *replayPolicy, error) {
		c.Close()
		db.Close()
		return nil, nil, nil, nil, e
	}
	// A database page limit alone does not cover in-memory SQL sorts.
	// PRAGMA hard_heap_limit is global to this SQLite library and can only
	// lower the limit. Do not restore it: concurrent replays must share
	// the ceiling, and no untrusted SQL can change it after authorization.
	var heapLimit int64
	if e := c.QueryRowContext(ctx, fmt.Sprintf("PRAGMA hard_heap_limit=%d", maxSQLiteHeap)).Scan(&heapLimit); e != nil {
		return fail(fmt.Errorf("set SQLite heap limit: %w", e))
	}
	if e := c.QueryRowContext(ctx, "PRAGMA hard_heap_limit").Scan(&heapLimit); e != nil || heapLimit <= 0 || heapLimit > maxSQLiteHeap {
		return fail(fmt.Errorf("could not verify SQLite heap limit (%d): %v", heapLimit, e))
	}
	tls := libc.NewTLS()
	used := sqlite3.Xsqlite3_memory_used(tls)
	tls.Close()
	if used <= 0 || used > maxSQLiteHeap {
		return fail(fmt.Errorf("could not verify SQLite memory accounting (%d bytes)", used))
	}
	for _, pragma := range []string{"PRAGMA foreign_keys=ON", "PRAGMA temp_store=MEMORY", "PRAGMA trusted_schema=OFF", "PRAGMA max_page_count=16384", "PRAGMA cache_size=-8192"} {
		if _, e := c.ExecContext(ctx, pragma); e != nil {
			return fail(e)
		}
	}
	for _, lim := range []struct{ id, n int }{{sqlite3.SQLITE_LIMIT_ATTACHED, 0}, {sqlite3.SQLITE_LIMIT_LENGTH, 8 << 20}, {sqlite3.SQLITE_LIMIT_SQL_LENGTH, maxOperationBytes}, {sqlite3.SQLITE_LIMIT_COLUMN, 128}, {sqlite3.SQLITE_LIMIT_EXPR_DEPTH, 100}, {sqlite3.SQLITE_LIMIT_COMPOUND_SELECT, 100}, {sqlite3.SQLITE_LIMIT_VDBE_OP, 250000}, {sqlite3.SQLITE_LIMIT_FUNCTION_ARG, 32}, {sqlite3.SQLITE_LIMIT_TRIGGER_DEPTH, 20}, {sqlite3.SQLITE_LIMIT_LIKE_PATTERN_LENGTH, 4096}, {sqlite3.SQLITE_LIMIT_VARIABLE_NUMBER, 128}} {
		if _, e := sqlite.Limit(c, lim.id, lim.n); e != nil {
			return fail(e)
		}
		actual, e := sqlite.Limit(c, lim.id, -1)
		if e != nil || actual > lim.n {
			return fail(fmt.Errorf("could not enforce SQLite limit %d", lim.id))
		}
	}
	h := newHistory()
	p := &replayPolicy{}
	err = c.Raw(func(raw any) error {
		a, ok := raw.(sqlite.AuthorizerRegisterer)
		if !ok {
			return fmt.Errorf("SQLite authorizer unavailable")
		}
		if err := a.RegisterAuthorizer(p.authorize); err != nil {
			return err
		}
		hooks, ok := raw.(sqlite.HookRegisterer)
		if !ok {
			return fmt.Errorf("SQLite identity hook unavailable")
		}
		hooks.RegisterPreUpdateHook(h.update)
		return nil
	})
	if err != nil {
		return fail(err)
	}
	// Verify isolation without touching a path on disk.
	if _, e := c.ExecContext(ctx, "ATTACH ':memory:' AS isolation_probe"); e == nil {
		return fail(fmt.Errorf("SQLite isolation probe succeeded"))
	}
	p.denied = ""
	return db, c, h, p, nil
}
