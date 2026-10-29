package sink

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/pipeline"
	"github.com/deepworx/auspex/internal/row"
)

// fakeWarehouse answers describe with types and each send with the next of
// sendErrs, succeeding once they run out.
type fakeWarehouse struct {
	mu           sync.Mutex
	types        map[string]string
	describeErrs []error
	sendErrs     []error
	describes    int
	sent         []sentBatch
}

type sentBatch struct {
	token       string
	columns     []clickhouse.ColumnNameAndType
	rows        int
	hasDeadline bool
}

func (w *fakeWarehouse) describe(context.Context) (map[string]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.describes++
	if err := pop(&w.describeErrs); err != nil {
		return nil, err
	}
	return maps.Clone(w.types), nil
}

func (w *fakeWarehouse) send(ctx context.Context, token string, columns []clickhouse.ColumnNameAndType, rows []*row.Row) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, hasDeadline := ctx.Deadline()
	w.sent = append(w.sent, sentBatch{token: token, columns: slices.Clone(columns), rows: len(rows), hasDeadline: hasDeadline})
	return pop(&w.sendErrs)
}

func (w *fakeWarehouse) close() error { return nil }

func (w *fakeWarehouse) setTypes(types map[string]string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.types = types
}

func (w *fakeWarehouse) batches() []sentBatch {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.sent)
}

func (w *fakeWarehouse) describeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.describes
}

func pop(errs *[]error) error {
	if len(*errs) == 0 {
		return nil
	}
	err := (*errs)[0]
	*errs = (*errs)[1:]
	return err
}

// stepClock is a fake clock that reports every wait on waits, so a test
// can advance it by exactly that much.
type stepClock struct {
	*clocktesting.FakeClock
	waits chan time.Duration
}

func (c *stepClock) After(d time.Duration) <-chan time.Time {
	ch := c.FakeClock.After(d)
	c.waits <- d
	return ch
}

type fixture struct {
	sink      *ClickHouse
	warehouse *fakeWarehouse
	clock     *stepClock
}

func newFixture(retries int) *fixture {
	w := &fakeWarehouse{types: tableTypes("String")}
	clk := &stepClock{FakeClock: clocktesting.NewFakeClock(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)), waits: make(chan time.Duration)}
	cfg := config.ClickHouse{Database: "auspex", Table: "access_logs", InsertTimeout: time.Minute, Retries: retries}
	return &fixture{sink: newClickHouse(w, cfg, clk, prometheus.NewRegistry()), warehouse: w, clock: clk}
}

// write runs Write to completion, advancing the clock through every backoff
// it waits for, and returns those backoffs.
func (f *fixture) write(t *testing.T, n int) ([]time.Duration, error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f.sink.Write(t.Context(), rows(n)) }()
	var waits []time.Duration
	for {
		select {
		case err := <-done:
			return waits, err
		case d := <-f.clock.waits:
			waits = append(waits, d)
			f.clock.Step(d)
		}
	}
}

func (f *fixture) attempts(result string) float64 {
	return value(f.sink.metrics.attempts.WithLabelValues(result))
}

func (f *fixture) lastSuccess() float64 { return value(f.sink.metrics.lastSuccess) }

func value(m prometheus.Metric) float64 {
	var out dto.Metric
	if err := m.Write(&out); err != nil {
		panic(err)
	}
	if out.Counter != nil {
		return out.Counter.GetValue()
	}
	return out.Gauge.GetValue()
}

func tableTypes(typ string) map[string]string {
	types := map[string]string{"column_auspex_does_not_write": "UInt8"}
	for _, name := range row.Columns {
		types[name] = typ
	}
	return types
}

func rows(n int) []*row.Row {
	rows := make([]*row.Row, n)
	for i := range rows {
		r := row.New()
		rows[i] = &r
	}
	return rows
}

func TestWriteSendsRowsWithTheTablesColumnTypes(t *testing.T) {
	f := newFixture(3)

	if _, err := f.write(t, 2); err != nil {
		t.Fatalf("Write: %v", err)
	}

	sent := f.warehouse.batches()
	if len(sent) != 1 {
		t.Fatalf("sent %d batches, want 1", len(sent))
	}
	want := make([]clickhouse.ColumnNameAndType, len(row.Columns))
	for i, name := range row.Columns {
		want[i] = clickhouse.ColumnNameAndType{Name: name, Type: "String"}
	}
	if !slices.Equal(sent[0].columns, want) {
		t.Errorf("columns = %v, want %v", sent[0].columns, want)
	}
	if sent[0].rows != 2 {
		t.Errorf("rows = %d, want 2", sent[0].rows)
	}
	if !sent[0].hasDeadline {
		t.Error("attempt has no deadline, want the insert timeout")
	}
	if sent[0].token == "" {
		t.Error("deduplication token is empty")
	}
	assertEqual(t, "ok attempts", f.attempts(resultOK), 1)
	assertEqual(t, "last success", f.lastSuccess(), float64(f.clock.Now().Unix()))
}

func TestWriteDescribesTheTableOnce(t *testing.T) {
	f := newFixture(3)

	for range 3 {
		if _, err := f.write(t, 1); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}

	assertEqual(t, "describes", f.warehouse.describeCount(), 1)
}

func TestWriteGivesUpAfterTheConfiguredRetries(t *testing.T) {
	for _, retries := range []int{0, 1, 3} {
		f := newFixture(retries)
		f.warehouse.sendErrs = slices.Repeat([]error{io.EOF}, retries+2)

		_, err := f.write(t, 1)

		if err == nil || errors.Is(err, pipeline.ErrRejected) || !errors.Is(err, io.EOF) {
			t.Errorf("retries %d: Write = %v, want the last retryable error without ErrRejected", retries, err)
		}
		assertEqual(t, "sends", len(f.warehouse.batches()), retries+1)
		assertEqual(t, "retryable attempts", f.attempts(resultRetryable), float64(retries+1))
		assertEqual(t, "fatal attempts", f.attempts(resultFatal), 0)
		assertEqual(t, "last success", f.lastSuccess(), 0)
	}
}

func TestWriteBackoffDoublesUpToTheMaximum(t *testing.T) {
	f := newFixture(7)
	f.warehouse.sendErrs = slices.Repeat([]error{io.EOF}, 8)

	waits, err := f.write(t, 1)

	if err == nil || !strings.Contains(err.Error(), "gave up after 8 attempts") {
		t.Errorf("Write = %v, want it to give up after 8 attempts", err)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	if !slices.Equal(waits, want) {
		t.Errorf("backoffs = %v, want %v", waits, want)
	}
}

func TestWriteRetriesOnlyOnceTheBackoffElapsed(t *testing.T) {
	f := newFixture(1)
	f.warehouse.sendErrs = []error{io.EOF}
	done := make(chan error, 1)
	go func() { done <- f.sink.Write(t.Context(), rows(1)) }()

	backoff := <-f.clock.waits
	f.clock.Step(backoff - time.Nanosecond)
	assertEqual(t, "sends before the backoff elapsed", len(f.warehouse.batches()), 1)
	f.clock.Step(time.Nanosecond)

	if err := <-done; err != nil {
		t.Fatalf("Write: %v", err)
	}
	assertEqual(t, "sends", len(f.warehouse.batches()), 2)
}

func TestWriteResendsTheBatchWithTheSameToken(t *testing.T) {
	f := newFixture(3)
	f.warehouse.sendErrs = []error{
		&clickhouse.HTTPError{StatusCode: 503, Err: errors.New(`response body: "unavailable"`)},
		io.ErrUnexpectedEOF,
	}

	if _, err := f.write(t, 3); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, err := f.write(t, 3); err != nil {
		t.Fatalf("second Write: %v", err)
	}

	sent := f.warehouse.batches()
	if len(sent) != 4 {
		t.Fatalf("sent %d batches, want 4", len(sent))
	}
	for i, b := range sent[:3] {
		if b.token != sent[0].token || b.rows != 3 {
			t.Errorf("attempt %d sent %d rows with token %q, want 3 rows with %q", i+1, b.rows, b.token, sent[0].token)
		}
	}
	if sent[3].token == sent[0].token {
		t.Errorf("the next batch reuses token %q", sent[0].token)
	}
	assertEqual(t, "describes", f.warehouse.describeCount(), 1)
	assertEqual(t, "retryable attempts", f.attempts(resultRetryable), 2)
	assertEqual(t, "ok attempts", f.attempts(resultOK), 2)
}

func TestWriteRejectsAFatalErrorWithoutRetrying(t *testing.T) {
	f := newFixture(3)
	shardRejection := &clickhouse.HTTPError{StatusCode: 500, Err: &clickhouse.Exception{Code: 16, Name: "NO_SUCH_COLUMN_IN_TABLE"}}
	f.warehouse.sendErrs = []error{shardRejection}

	waits, err := f.write(t, 1)

	if !errors.Is(err, pipeline.ErrRejected) {
		t.Fatalf("Write = %v, want ErrRejected", err)
	}
	if exception, ok := errors.AsType[*clickhouse.Exception](err); !ok || exception.Code != 16 {
		t.Errorf("Write = %v, want it to wrap the exception", err)
	}
	assertEqual(t, "sends", len(f.warehouse.batches()), 1)
	assertEqual(t, "backoffs", len(waits), 0)
	assertEqual(t, "fatal attempts", f.attempts(resultFatal), 1)
	assertEqual(t, "retryable attempts", f.attempts(resultRetryable), 0)
}

func TestWriteRejectsATableWithoutAColumn(t *testing.T) {
	f := newFixture(3)
	missing := row.Columns[len(row.Columns)-1]
	delete(f.warehouse.types, missing)

	_, err := f.write(t, 1)

	if !errors.Is(err, pipeline.ErrRejected) || !strings.Contains(err.Error(), "column "+missing+" is missing in auspex.access_logs") {
		t.Fatalf("Write = %v, want ErrRejected for the missing column", err)
	}
	assertEqual(t, "sends", len(f.warehouse.batches()), 0)
	assertEqual(t, "fatal attempts", f.attempts(resultFatal), 1)
	assertEqual(t, "retryable attempts", f.attempts(resultRetryable), 0)
	assertEqual(t, "last success", f.lastSuccess(), 0)

	f.warehouse.setTypes(tableTypes("String"))
	if _, err := f.write(t, 1); err != nil {
		t.Fatalf("Write after adding the column: %v", err)
	}
	assertEqual(t, "describes", f.warehouse.describeCount(), 2)
}

func TestWriteDescribesTheTableAgainAfterARejection(t *testing.T) {
	f := newFixture(3)
	if _, err := f.write(t, 1); err != nil {
		t.Fatalf("Write: %v", err)
	}
	f.warehouse.setTypes(tableTypes("LowCardinality(String)"))
	f.warehouse.sendErrs = []error{&clickhouse.HTTPError{StatusCode: 400, Err: &clickhouse.Exception{Code: 53, Name: "TYPE_MISMATCH"}}}

	if _, err := f.write(t, 1); !errors.Is(err, pipeline.ErrRejected) {
		t.Fatalf("Write = %v, want ErrRejected", err)
	}
	if _, err := f.write(t, 1); err != nil {
		t.Fatalf("Write after the rejection: %v", err)
	}

	sent := f.warehouse.batches()
	assertEqual(t, "describes", f.warehouse.describeCount(), 2)
	assertEqual(t, "type before the rejection", sent[1].columns[0].Type, "String")
	assertEqual(t, "type after the rejection", sent[2].columns[0].Type, "LowCardinality(String)")
}

func TestWriteRetriesAFailedDescribe(t *testing.T) {
	f := newFixture(3)
	f.warehouse.describeErrs = []error{context.DeadlineExceeded}

	waits, err := f.write(t, 1)

	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	assertEqual(t, "describes", f.warehouse.describeCount(), 2)
	assertEqual(t, "sends", len(f.warehouse.batches()), 1)
	assertEqual(t, "backoffs", len(waits), 1)
}

func TestWriteStopsRetryingWhenTheContextEnds(t *testing.T) {
	f := newFixture(3)
	f.warehouse.sendErrs = []error{io.EOF}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.sink.Write(ctx, rows(1)) }()

	<-f.clock.waits
	cancel()

	err := <-done
	if !errors.Is(err, context.Canceled) || !errors.Is(err, io.EOF) || errors.Is(err, pipeline.ErrRejected) {
		t.Errorf("Write = %v, want the retryable error joined with the cancellation", err)
	}
	assertEqual(t, "sends", len(f.warehouse.batches()), 1)
}

func assertEqual[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}
