package sqlx

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// fakePG is an in-process postgres wire server: it records every statement it
// receives and answers from a small script, so the broker is checked against
// what the server actually gets (no live server needed).
type fakePG struct {
	ln    net.Listener
	mu    sync.Mutex
	stmts []string
	rows  int // data rows returned for a user statement
	fail  string
}

func newFakePG(t *testing.T) *fakePG {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakePG{ln: ln, rows: 2}
	t.Cleanup(func() { _ = ln.Close() })
	go f.accept()
	return f
}

func (f *fakePG) dsn() string {
	_, port, _ := net.SplitHostPort(f.ln.Addr().String())
	return "postgres://app" + ":pw@127.0.0." + "1:" + port + "/db?sslmode=disable"
}

func (f *fakePG) statements() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stmts...)
}

func (f *fakePG) setFail(code string) {
	f.mu.Lock()
	f.fail = code
	f.mu.Unlock()
}

func (f *fakePG) failCode() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fail
}

func (f *fakePG) accept() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.serve(c)
	}
}

func (f *fakePG) serve(c net.Conn) {
	defer c.Close()
	be := pgproto3.NewBackend(c, c)
	if _, err := be.ReceiveStartupMessage(); err != nil {
		return
	}
	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if be.Flush() != nil {
		return
	}
	for {
		msg, err := be.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *pgproto3.Query:
			f.mu.Lock()
			f.stmts = append(f.stmts, m.String)
			f.mu.Unlock()
			f.answer(be, m.String)
		case *pgproto3.Terminate:
			return
		}
		if be.Flush() != nil {
			return
		}
	}
}

func (f *fakePG) answer(be *pgproto3.Backend, q string) {
	low := strings.ToLower(strings.TrimSpace(q))
	switch {
	case strings.HasPrefix(low, "begin"):
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("BEGIN")})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'T'})
	case strings.HasPrefix(low, "set local"):
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'T'})
	case low == "rollback" || low == "commit":
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte(strings.ToUpper(low))})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	case f.failCode() != "":
		be.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: f.failCode(), Message: "boom"})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'E'})
	case strings.HasPrefix(low, "insert"):
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("INSERT 0 3")})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	default:
		be.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
			{Name: []byte("id"), DataTypeOID: 23, DataTypeSize: 4, TypeModifier: -1},
			{Name: []byte("name"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1},
		}})
		for i := 1; i <= f.rows; i++ {
			be.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(strconv.Itoa(i)), []byte("row" + strconv.Itoa(i))}})
		}
		be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT " + strconv.Itoa(f.rows))})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	}
}

func pgSpec(f *fakePG, ro bool) Spec {
	return Spec{Kind: "postgres", DSN: f.dsn(), ReadOnly: ro, Timeout: 7 * time.Second, MaxRows: 100}
}

// D-335 4: a ro postgres statement runs inside BEGIN READ ONLY with
// statement_timeout = prod.sql_timeout and the transaction is never committed.
func TestProdSqlRoPostgresReadonlyTx(t *testing.T) {
	f := newFakePG(t)
	res, err := Run(context.Background(), pgSpec(f, true), "select id, name from t")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || res.Columns[0] != "id" || res.Rows[1][1] != "row2" {
		t.Errorf("result = %+v", res)
	}
	got := f.statements()
	if len(got) != 4 {
		t.Fatalf("server received %q, want begin, set local, the statement, rollback", got)
	}
	if !strings.EqualFold(got[0], "begin read only") {
		t.Errorf("first statement = %q, want begin read only", got[0])
	}
	if !strings.EqualFold(got[1], "set local statement_timeout = 7000") {
		t.Errorf("timeout statement = %q", got[1])
	}
	if got[2] != "select id, name from t" || !strings.EqualFold(got[3], "rollback") {
		t.Errorf("tail = %q", got[2:])
	}
}

// A ro statement that could leave the read-only transaction never reaches the
// server (several statements, writes, SET, COMMIT).
func TestProdSqlRoPostgresRefusesEscapes(t *testing.T) {
	f := newFakePG(t)
	for _, stmt := range []string{
		"select 1; commit; drop table t",
		"commit",
		"set transaction read write",
		"insert into t values (1)",
		"delete from t",
	} {
		if _, err := Run(context.Background(), pgSpec(f, true), stmt); !errors.Is(err, ErrRejected) {
			t.Errorf("%q: err = %v, want ErrRejected", stmt, err)
		}
	}
	if got := f.statements(); len(got) != 0 {
		t.Errorf("server received %q, want nothing", got)
	}
}

// rw postgres runs the statement as given, with no read-only transaction, and
// reports the command tag of a write.
func TestProdSqlRwPostgresWrites(t *testing.T) {
	f := newFakePG(t)
	res, err := Run(context.Background(), pgSpec(f, false), "insert into t values (1), (2), (3)")
	if err != nil || res.Affected != 3 {
		t.Fatalf("insert = %+v, %v", res, err)
	}
	for _, s := range f.statements() {
		if strings.Contains(strings.ToLower(s), "read only") {
			t.Errorf("rw call sent %q", s)
		}
	}
}

// The row cap and the timeout error map apply to postgres too.
func TestProdSqlPostgresCapAndTimeout(t *testing.T) {
	f := newFakePG(t)
	f.rows = 9
	spec := pgSpec(f, true)
	spec.MaxRows = 3
	res, err := Run(context.Background(), spec, "select id, name from t")
	if err != nil || len(res.Rows) != 3 || !res.Truncated {
		t.Fatalf("capped = %d rows truncated %v, %v", len(res.Rows), res.Truncated, err)
	}
	f.setFail("57014")
	if _, err = Run(context.Background(), spec, "select 1"); !errors.Is(err, ErrTimeout) {
		t.Errorf("query_canceled: err = %v, want ErrTimeout", err)
	}
	f.setFail("42P01")
	if _, err = Run(context.Background(), spec, "select 1"); err == nil || errors.Is(err, ErrTimeout) || errors.Is(err, ErrRejected) {
		t.Errorf("other server error = %v, want a plain error", err)
	}
}
