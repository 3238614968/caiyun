//go:build go1.27

package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// The direct-column API never calls Rows.Next. Like the MySQL implementation,
// this fixture reuses packet storage and only borrows it for RawBytes targets.
// Legacy destination conversion still goes through database/sql.
type guardColumnFixture struct {
	guardCursorFixture
	scanErr   error
	scanCalls int
	nextCalls int
}

type guardColumnConnector struct{ fixture *guardColumnFixture }
type guardColumnConn struct {
	guardCursorConn
	fixture *guardColumnFixture
}
type guardColumnRows struct {
	fixture *guardColumnFixture
	index   int
	packet  [8][]byte
}

var _ driver.RowsColumnScanner = (*guardColumnRows)(nil)

func (c guardColumnConnector) Connect(context.Context) (driver.Conn, error) {
	return guardColumnConn{guardCursorConn{&c.fixture.guardCursorFixture}, c.fixture}, nil
}
func (guardColumnConnector) Driver() driver.Driver { return guardCursorDriver{} }
func (c guardColumnConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &guardColumnRows{fixture: c.fixture}, nil
}
func (r *guardColumnRows) Columns() []string { return r.fixture.columns }
func (r *guardColumnRows) Close() error {
	r.fixture.closed++
	for i := range r.packet {
		clear(r.packet[i])
	}
	return r.fixture.closeErr
}
func (*guardColumnRows) Next([]driver.Value) error {
	return errors.New("direct-column fixture must not use legacy Next")
}
func (r *guardColumnRows) NextRow() error {
	r.fixture.nextCalls++
	if r.index >= len(r.fixture.values) {
		if r.fixture.nextErr != nil {
			return r.fixture.nextErr
		}
		return io.EOF
	}
	for i, value := range r.fixture.values[r.index] {
		if data, ok := value.([]byte); ok {
			r.packet[i] = append(r.packet[i][:0], data...)
		}
	}
	r.index++
	return nil
}
func (r *guardColumnRows) ScanColumn(ctx driver.ScanContext, i int, dest any) error {
	r.fixture.scanCalls++
	if r.fixture.scanErr != nil && i == 5 {
		return r.fixture.scanErr
	}
	value := r.fixture.values[r.index-1][i]
	if _, bytes := value.([]byte); bytes {
		if raw, ok := dest.(*sql.RawBytes); ok {
			*raw = r.packet[i]
			return nil
		}
		value = r.packet[i]
	}
	return sql.ConvertAssign(ctx, dest, value)
}

func newGuardColumnRepository(t *testing.T, f *guardColumnFixture) *ExchangeRecordRepository {
	t.Helper()
	f.columns = []string{"user_id", "exchange_rule_id", "prize_name", "status", "outcome", "message", "Product__id", "Product__category"}
	pool := sql.OpenDB(guardColumnConnector{f})
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: pool, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true, Logger: &f.guardCursorFixture})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Row().After("gorm:row").Register("test:column-cursor-metadata", func(tx *gorm.DB) { f.query = tx }); err != nil {
		t.Fatal(err)
	}
	return NewExchangeRecordRepository(db)
}

func TestMonthlyGuardDirectColumnsOwnBytesAndResetNull(t *testing.T) {
	f := &guardColumnFixture{guardCursorFixture: guardCursorFixture{values: [][]driver.Value{
		{uint64(7), uint64(11), []byte("QQ音乐月卡"), []byte("failed"), []byte("unknown"), []byte("本次结果待核对"), uint64(1), []byte("音乐类会员")},
		{int64(8), int64(12), []byte("视频会员"), []byte("FAILED"), []byte("new-outcome\xff"), []byte("new-message\xff"), int64(2), []byte("视频类会员")},
		{int64(9), int64(13), nil, nil, nil, nil, nil, nil},
	}}}
	repo := newGuardColumnRepository(t, f)
	rows, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}, {8, 12}, {9, 13}}, time.Now(), time.Now().Add(time.Hour))
	if err != nil || len(rows) != 3 {
		t.Fatalf("direct-column read: rows=%v err=%v", rows, err)
	}
	want := []ExchangeMonthlyGuardRow{
		{UserID: 7, ExchangeAccountID: 11, PrizeName: "QQ音乐月卡", Status: "failed", Outcome: "unknown", Message: "本次结果待核对", ProductID: 1, ProductCategory: "音乐类会员"},
		{UserID: 8, ExchangeAccountID: 12, PrizeName: "视频会员", Status: "FAILED", Outcome: "new-outcome\xff", Message: "new-message\xff", ProductID: 2, ProductCategory: "视频类会员"},
		{UserID: 9, ExchangeAccountID: 13},
	}
	for i, row := range rows {
		if *row != want[i] || i > 0 && row == rows[i-1] {
			t.Fatalf("direct-column row %d lost ownership/NULL/exact-value semantics: %+v", i, row)
		}
	}
	if f.closed != 1 || f.nextCalls != 4 || f.scanCalls != 24 || f.traceCalls != 1 || f.tracedRows != 3 || f.tracedErr != nil || f.query.RowsAffected != 3 {
		t.Fatalf("direct-column metadata changed: %+v", f)
	}
}

func TestMonthlyGuardDirectColumnsPropagateScanAndCloseErrors(t *testing.T) {
	scanErr, closeErr := errors.New("direct column scan failed"), errors.New("direct column close failed")
	f := &guardColumnFixture{guardCursorFixture: guardCursorFixture{
		values:   [][]driver.Value{{int64(7), int64(11), []byte("name"), []byte("failed"), []byte("unknown"), []byte("message"), nil, nil}},
		closeErr: closeErr,
	}, scanErr: scanErr}
	repo := newGuardColumnRepository(t, f)
	rows, err := repo.FindMonthlyGuardRows([]ExchangeRecordScope{{7, 11}}, time.Now(), time.Now().Add(time.Hour))
	if rows != nil || !errors.Is(err, scanErr) || !errors.Is(err, closeErr) || f.closed != 1 || f.traceCalls != 1 || !errors.Is(f.query.Error, scanErr) || !errors.Is(f.tracedErr, closeErr) {
		t.Fatalf("direct-column failure escaped complete read trace: rows=%v err=%v metadata=%+v", rows, err, f)
	}
}
