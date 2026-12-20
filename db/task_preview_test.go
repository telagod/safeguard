package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

// Simulate a disconnected result stream after a valid first row. No task
// count should be published if the rest of the batch could not be read.
type previewStream struct {
	calls int
	err   error
}

func (p *previewStream) Driver() driver.Driver                        { return p }
func (p *previewStream) Connect(context.Context) (driver.Conn, error) { return p, nil }
func (p *previewStream) Open(string) (driver.Conn, error)             { return p, nil }
func (*previewStream) Begin() (driver.Tx, error)                      { return nil, errors.New("unused") }
func (*previewStream) Prepare(string) (driver.Stmt, error)            { return nil, errors.New("unused") }
func (*previewStream) Close() error                                   { return nil }
func (*previewStream) CheckNamedValue(*driver.NamedValue) error       { return nil }

func (p *previewStream) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	p.calls++
	return &previewStreamRows{err: p.err}, nil
}

type previewStreamRows struct {
	sent bool
	err  error
}

func (*previewStreamRows) Columns() []string {
	return []string{"id", "last_activity", "total", "met", "running", "pending", "state", "reason"}
}
func (*previewStreamRows) Close() error { return nil }

func (r *previewStreamRows) Next(values []driver.Value) error {
	if r.sent {
		return r.err
	}
	r.sent = true
	copy(values, []driver.Value{int64(1), int64(5), int64(3), int64(2), int64(0), false, "", ""})
	return nil
}

func TestTaskPreviewMetricsEmptyCanceledAndPartial(t *testing.T) {
	stream := &previewStream{err: errors.New("simulated interrupted batch")}
	d := &DB{DB: sql.OpenDB(stream)}
	t.Cleanup(func() { _ = d.Close() })

	if got, err := d.TaskPreviewMetricsByID(t.Context(), nil); err != nil || len(got) != 0 || stream.calls != 0 {
		t.Fatalf("empty scope: metrics=%v err=%v calls=%d", got, err, stream.calls)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := d.TaskPreviewMetricsByID(ctx, []int64{1}); !errors.Is(err, context.Canceled) || got != nil || stream.calls != 0 {
		t.Fatalf("canceled request: metrics=%v err=%v calls=%d", got, err, stream.calls)
	}
	got, err := d.TaskPreviewMetricsByID(t.Context(), []int64{1, 2})
	if !errors.Is(err, stream.err) || got != nil || stream.calls != 1 {
		t.Fatalf("partial batch: metrics=%v err=%v calls=%d", got, err, stream.calls)
	}
}
