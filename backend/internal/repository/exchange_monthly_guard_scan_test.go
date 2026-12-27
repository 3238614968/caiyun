package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMonthlyGuardUintScanner(t *testing.T) {
	maximum := uint64(^uint(0))
	for _, tc := range []struct {
		value any
		want  uint
	}{
		{nil, 0}, {uint64(0), 0}, {uint64(42), 42}, {int64(17), 17}, {uint64(maximum), uint(maximum)},
		{strconv.FormatUint(maximum, 10), uint(maximum)}, {[]byte("123"), 123}, {"7", 7}, {float64(9), 9},
	} {
		got := uint(99)
		scanner := monthlyGuardUintScanner{target: &got}
		if err := scanner.Scan(tc.value); err != nil || got != tc.want {
			t.Fatalf("numeric scan %T: got %d / %v, want %d", tc.value, got, err, tc.want)
		}
	}
	for _, value := range []any{int64(-1), "-1", "+7", "", []byte("private-malformed-value"), "18446744073709551616", float64(1.5), true} {
		var got uint
		if err := (&monthlyGuardUintScanner{target: &got}).Scan(value); !errors.Is(err, errMonthlyGuardID) || strings.Contains(err.Error(), "private-malformed-value") {
			t.Fatalf("invalid numeric input %T was accepted or exposed: %v", value, err)
		}
	}
	if strconv.IntSize == 32 {
		var got uint
		if err := (&monthlyGuardUintScanner{target: &got}).Scan(uint64(1) << 32); !errors.Is(err, errMonthlyGuardID) {
			t.Fatal("identifier overflow wrapped across owners")
		}
	}
}

func TestMonthlyGuardRawColumnsOwnBytesAndResetNull(t *testing.T) {
	buffer := newMonthlyGuardScanBuffer()
	for _, text := range []string{"", "failed", "success", "unknown", "rejected", "not_submitted", "accepted", "FAILED", "奖品单日已耗尽", "new-value\xff"} {
		borrowed := []byte(text)
		for i := range buffer.texts {
			buffer.texts[i] = borrowed
		}
		row := buffer.snapshot()
		clear(borrowed)
		for _, got := range []string{row.PrizeName, row.Status, row.Outcome, row.Message, row.ProductCategory} {
			if got != text {
				t.Fatalf("raw column kept borrowed bytes or normalized a value: %q, want %q", got, text)
			}
		}
	}
	clear(buffer.texts[:])
	if row := buffer.snapshot(); row != (ExchangeMonthlyGuardRow{}) {
		t.Fatalf("NULL inherited the previous row's strings: %+v", row)
	}
}

func TestMonthlyGuardCursorPreservesScalarStringConversions(t *testing.T) {
	instant := time.Date(2026, 12, 27, 12, 30, 0, 123, time.UTC)
	f := &guardCursorFixture{values: [][]driver.Value{{int64(7), int64(11), "name", true, float64(9), instant, nil, nil}}}
	repo := newGuardCursorRepository(t, f)
	rows, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}}, time.Now(), time.Now().Add(time.Hour))
	if err != nil || len(rows) != 1 {
		t.Fatalf("scalar column read: rows=%v err=%v", rows, err)
	}
	if row := rows[0]; row.PrizeName != "name" || row.Status != "true" || row.Outcome != "9" || row.Message != instant.Format(time.RFC3339Nano) {
		t.Fatalf("database/sql scalar-to-text conversion changed: %+v", row)
	}
}

func TestMonthlyGuardKnownByteValuesDoNotAllocate(t *testing.T) {
	status, outcome := []byte("failed"), []byte("unknown")
	if got := testing.AllocsPerRun(1000, func() {
		if monthlyGuardStatusText(status) != "failed" || monthlyGuardOutcomeText(outcome) != "unknown" {
			t.Fatal("canonical value changed")
		}
	}); got != 0 {
		t.Fatalf("known immutable values allocated %.1f times", got)
	}
}

type guardCursorFixture struct {
	tracedSQL         string
	columns           []string
	values            [][]driver.Value
	nextErr, closeErr error
	closed            int
	query             *gorm.DB
	traceCalls        int
	tracedRows        int64
	tracedErr         error
}

type guardCursorConnector struct{ fixture *guardCursorFixture }
type guardCursorDriver struct{}
type guardCursorConn struct{ fixture *guardCursorFixture }
type guardCursorRows struct {
	fixture *guardCursorFixture
	index   int
}

func (c guardCursorConnector) Connect(context.Context) (driver.Conn, error) {
	return guardCursorConn{c.fixture}, nil
}
func (guardCursorConnector) Driver() driver.Driver         { return guardCursorDriver{} }
func (guardCursorDriver) Open(string) (driver.Conn, error) { return nil, errors.New("connector only") }
func (guardCursorConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("query context only")
}
func (guardCursorConn) Close() error              { return nil }
func (guardCursorConn) Begin() (driver.Tx, error) { return nil, errors.New("read only") }
func (c guardCursorConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &guardCursorRows{fixture: c.fixture}, nil
}
func (r *guardCursorRows) Columns() []string { return r.fixture.columns }
func (r *guardCursorRows) Close() error {
	r.fixture.closed++
	return r.fixture.closeErr
}
func (r *guardCursorRows) Next(values []driver.Value) error {
	if r.index >= len(r.fixture.values) {
		if r.fixture.nextErr != nil {
			return r.fixture.nextErr
		}
		return io.EOF
	}
	copy(values, r.fixture.values[r.index])
	r.index++
	return nil
}

func (f *guardCursorFixture) LogMode(logger.LogLevel) logger.Interface { return f }
func (*guardCursorFixture) Info(context.Context, string, ...any)       {}
func (*guardCursorFixture) Warn(context.Context, string, ...any)       {}
func (*guardCursorFixture) Error(context.Context, string, ...any)      {}
func (f *guardCursorFixture) Trace(_ context.Context, _ time.Time, result func() (string, int64), err error) {
	f.tracedSQL, f.tracedRows = result()
	f.tracedErr = err
	f.traceCalls++
}

func newGuardCursorRepository(t *testing.T, f *guardCursorFixture) *ExchangeRecordRepository {
	t.Helper()
	if f.columns == nil {
		f.columns = []string{"user_id", "exchange_rule_id", "prize_name", "status", "outcome", "message", "Product__id", "Product__category"}
	}
	pool := sql.OpenDB(guardCursorConnector{fixture: f})
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: pool, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true, Logger: f})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Row().After("gorm:row").Register("test:cursor-metadata", func(tx *gorm.DB) { f.query = tx }); err != nil {
		t.Fatal(err)
	}
	return NewExchangeRecordRepository(db)
}

func TestMonthlyGuardCursorSnapshotsMetadataAndClose(t *testing.T) {
	f := &guardCursorFixture{values: [][]driver.Value{
		{uint64(7), uint64(11), []byte("QQ音乐月卡"), []byte("failed"), []byte("unknown"), []byte("本次结果待核对"), uint64(1), []byte("音乐类会员")},
		{int64(8), int64(12), []byte("视频会员"), []byte("success"), nil, nil, nil, nil},
	}}
	repo := newGuardCursorRepository(t, f)
	rows, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}, {8, 12}}, time.Now(), time.Now().Add(time.Hour))
	if err != nil || len(rows) != 2 {
		t.Fatalf("cursor read: rows=%+v err=%v", rows, err)
	}
	if rows[0] == rows[1] || rows[0].UserID != 7 || rows[0].Outcome != "unknown" || rows[1].UserID != 8 || rows[1].Outcome != "" || rows[1].Message != "" || rows[1].ProductID != 0 || rows[1].ProductCategory != "" {
		t.Fatalf("row snapshots or NULL semantics changed: %+v / %+v", rows[0], rows[1])
	}
	if !strings.Contains(f.tracedSQL, "IN ((?,?),(?,?))") || strings.Contains(f.tracedSQL, "IN ((7,11),(8,12))") {
		t.Fatalf("logging formatted private scope bindings instead of SQL shape: %s", f.tracedSQL)
	}
	clear(f.values[0][2].([]byte))
	if rows[0].PrizeName != "QQ音乐月卡" || f.closed != 1 || f.traceCalls != 1 || f.tracedRows != 2 || f.tracedErr != nil || f.query.RowsAffected != 2 || f.query.Error != nil {
		t.Fatalf("owned bytes, close or trace metadata lost: closed=%d traces=%d rows=%d err=%v", f.closed, f.traceCalls, f.tracedRows, f.tracedErr)
	}
}

func TestMonthlyGuardCursorSpanCoversDecodeFailureWithoutSQLOrPayload(t *testing.T) {
	oldProvider := otel.GetTracerProvider()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(oldProvider)
		_ = provider.Shutdown(context.Background())
	})
	f := &guardCursorFixture{values: [][]driver.Value{{int64(7), int64(11), "private-fixture-name", "failed", "unknown", "private-fixture-message", nil, nil}}, nextErr: context.Canceled}
	repo := newGuardCursorRepository(t, f)
	if _, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}}, time.Now(), time.Now().Add(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Fatalf("decode failure was swallowed: %v", err)
	}
	spans := exporter.GetSpans()
	if len(spans) != 1 || spans[0].Name != "exchange.monthly_guard.read" || spans[0].Status.Code != codes.Error {
		t.Fatalf("decode/close stage is missing from the error span: %+v", spans)
	}
	for _, field := range spans[0].Attributes {
		if string(field.Key) != "db.collection.name" || field.Value.AsString() != "exchange_records" {
			t.Fatalf("SQL or user data entered span attributes: %+v", field)
		}
	}
	for _, event := range spans[0].Events {
		for _, field := range event.Attributes {
			if strings.Contains(field.Value.Emit(), "private-fixture-") {
				t.Fatal("row payload entered a span error event")
			}
		}
	}
}

func TestMonthlyGuardCursorCanceledBeforeQuery(t *testing.T) {
	f := &guardCursorFixture{}
	repo := newGuardCursorRepository(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rows, err := repo.WithContext(ctx).FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}}, time.Now(), time.Now().Add(time.Hour))
	if !errors.Is(err, context.Canceled) || rows != nil || f.closed != 0 || f.traceCalls != 1 || !errors.Is(f.tracedErr, context.Canceled) {
		t.Fatalf("pre-query cancellation changed: rows=%+v closes=%d traces=%d err=%v", rows, f.closed, f.traceCalls, err)
	}
}

func TestMonthlyGuardCursorPropagatesReadScanAndCloseFailures(t *testing.T) {
	readErr, closeErr := errors.New("fixture cursor read failed"), errors.New("fixture cursor close failed")
	for _, tc := range []struct {
		name    string
		fixture guardCursorFixture
		want    error
	}{
		{"read", guardCursorFixture{nextErr: readErr}, readErr},
		{"partial-read", guardCursorFixture{values: [][]driver.Value{{int64(7), int64(11), "name", "failed", "unknown", nil, nil, nil}}, nextErr: readErr}, readErr},
		{"cancel", guardCursorFixture{nextErr: context.Canceled}, context.Canceled},
		{"scan-and-close", guardCursorFixture{values: [][]driver.Value{{int64(-1), int64(11), "name", "failed", "unknown", nil, nil, nil}}, closeErr: closeErr}, errMonthlyGuardID},
		{"close", guardCursorFixture{closeErr: closeErr}, closeErr},
		{"scan", guardCursorFixture{values: [][]driver.Value{{int64(-1), int64(11), "name", "failed", "unknown", nil, nil, nil}}}, errMonthlyGuardID},
		{"columns", guardCursorFixture{columns: []string{"user_id"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &tc.fixture
			repo := newGuardCursorRepository(t, f)
			rows, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}}, time.Now(), time.Now().Add(time.Hour))
			if err == nil || rows != nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("cursor failure swallowed: rows=%+v err=%v", rows, err)
			}
			if tc.fixture.closeErr != nil && !errors.Is(err, tc.fixture.closeErr) {
				t.Fatal("cursor close failure was discarded")
			}
			if f.closed != 1 || f.traceCalls != 1 || f.tracedErr == nil || f.query.Error == nil {
				t.Fatalf("failure escaped close/trace metadata: closed=%d traces=%d err=%v", f.closed, f.traceCalls, f.tracedErr)
			}
		})
	}
}
