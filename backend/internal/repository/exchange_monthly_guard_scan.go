package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var errMonthlyGuardID = errors.New("invalid unsigned monthly guard identifier")

// Scan into reusable, typed destinations rather than GORM's per-cell **T
// reflection targets. The query and its prepared connection pool remain GORM's.
func readMonthlyGuardRows(query *gorm.DB) (result []*ExchangeMonthlyGuardRow, err error) {
	if query.DryRun {
		var rows []*ExchangeMonthlyGuardRow
		err := query.Find(&rows).Error
		return rows, err
	}
	ctx, span := otel.Tracer("caiyun/repository").Start(query.Statement.Context, "exchange.monthly_guard.read", trace.WithSpanKind(trace.SpanKindClient))
	span.SetAttributes(attribute.String("db.collection.name", "exchange_records"))
	originalLogger := query.Logger
	recorded := &monthlyGuardTraceRecorder{Interface: originalLogger}
	// Initialized keeps the result metadata on the same query object observed
	// by Row callbacks. The parent span and trace include scan/close failures,
	// not just obtaining the cursor; no SQL or bound values enter span fields.
	query = query.WithContext(ctx).Session(&gorm.Session{Logger: recorded, Initialized: true})
	started := time.Now()
	defer func() {
		query.Error = err
		originalLogger.Trace(ctx, started, func() (string, int64) { return recorded.sql, query.RowsAffected }, err)
		if err != nil {
			result = nil
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()
	cursor, err := query.Rows()
	if err != nil {
		return nil, err
	}
	query.RowsAffected = 0
	defer func() { err = errors.Join(err, cursor.Close()) }()
	columns, err := cursor.Columns()
	if err != nil {
		return nil, err
	}
	if !slices.Equal(columns, []string{"user_id", "exchange_rule_id", "prize_name", "status", "outcome", "message", "Product__id", "Product__category"}) {
		return nil, errors.New("unexpected monthly guard projection columns")
	}
	var buffer *monthlyGuardScanBuffer
	rows := make([]*ExchangeMonthlyGuardRow, 0, 20)
	for cursor.Next() {
		if buffer == nil {
			buffer = newMonthlyGuardScanBuffer()
		}
		if err := cursor.Scan(buffer.destinations[:]...); err != nil {
			return nil, err
		}
		// Finish copying all borrowed columns before Next or Close. Only owned
		// strings leave this iteration, even if the driver reuses packet bytes.
		row := buffer.snapshot()
		rows = append(rows, &row)
		query.RowsAffected++
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

// Retain the SQL shape without eagerly formatting every bound identifier/time.
// This is a logging-only filter: query execution still receives all bindings.
// Besides lower fixed overhead, logs do not disclose scope values or user data.
type monthlyGuardTraceRecorder struct {
	logger.Interface
	sql string
}

func (r *monthlyGuardTraceRecorder) ParamsFilter(ctx context.Context, statement string, values ...any) (string, []any) {
	if filter, ok := r.Interface.(gorm.ParamsFilter); ok {
		statement, _ = filter.ParamsFilter(ctx, statement, values...)
	}
	return statement, nil
}

func (r *monthlyGuardTraceRecorder) Trace(_ context.Context, _ time.Time, result func() (string, int64), _ error) {
	r.sql, _ = result()
}

type monthlyGuardUintScanner struct{ target *uint }

func (s *monthlyGuardUintScanner) Scan(value any) error {
	var number uint64
	switch v := value.(type) {
	case nil:
		*s.target = 0
		return nil
	case uint64:
		number = v
	case int64:
		if v < 0 {
			return errMonthlyGuardID
		}
		number = uint64(v)
	case []byte:
		return s.scanText(string(v))
	case string:
		return s.scanText(v)
	default:
		// Preserve database/sql's numeric text conversion for other scalar
		// driver values without putting their contents in diagnostics.
		return s.scanText(fmt.Sprint(value))
	}
	if number > uint64(^uint(0)) {
		return errMonthlyGuardID
	}
	*s.target = uint(number)
	return nil
}

func (s *monthlyGuardUintScanner) scanText(value string) error {
	number, err := strconv.ParseUint(value, 10, strconv.IntSize)
	if err != nil {
		return errMonthlyGuardID
	}
	*s.target = uint(number)
	return nil
}

// These immutable literals preserve bytes/case exactly. Unknown values still
// receive an owned copy; there is no intern table or cross-query data cache.
func monthlyGuardStatusText(value []byte) string {
	switch string(value) {
	case "success":
		return "success"
	case "failed":
		return "failed"
	default:
		return string(value)
	}
}

func monthlyGuardOutcomeText(value []byte) string {
	switch string(value) {
	case "":
		return ""
	case "not_submitted":
		return "not_submitted"
	case "unknown":
		return "unknown"
	case "accepted":
		return "accepted"
	case "rejected":
		return "rejected"
	default:
		return string(value)
	}
}

type monthlyGuardScanBuffer struct {
	row          ExchangeMonthlyGuardRow
	numbers      [3]monthlyGuardUintScanner
	texts        [5]sql.RawBytes
	destinations [8]any
}

func newMonthlyGuardScanBuffer() *monthlyGuardScanBuffer {
	b := &monthlyGuardScanBuffer{}
	b.numbers = [3]monthlyGuardUintScanner{{&b.row.UserID}, {&b.row.ExchangeAccountID}, {&b.row.ProductID}}
	b.destinations = [8]any{&b.numbers[0], &b.numbers[1], &b.texts[0], &b.texts[1], &b.texts[2], &b.texts[3], &b.numbers[2], &b.texts[4]}
	return b
}

// On Go 1.27+, the MySQL driver's direct-column path fills RawBytes without
// first boxing each []byte into driver.Value. Earlier database/sql versions
// still support these destinations. RawBytes never escape this query-local
// buffer: snapshot copies them before the caller advances or closes the cursor.
func (b *monthlyGuardScanBuffer) snapshot() ExchangeMonthlyGuardRow {
	row := b.row
	row.PrizeName = string(b.texts[0])
	row.Status = monthlyGuardStatusText(b.texts[1])
	row.Outcome = monthlyGuardOutcomeText(b.texts[2])
	row.Message = string(b.texts[3])
	row.ProductCategory = string(b.texts[4])
	return row
}
