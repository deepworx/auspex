package sink

import (
	"context"
	"errors"
	"fmt"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/deepworx/auspex/internal/row"
)

// driverWarehouse is the warehouse behind a clickhouse-go connection pool.
type driverWarehouse struct {
	conn   driver.Conn
	table  string
	insert string
}

func (w driverWarehouse) describe(ctx context.Context) (map[string]string, error) {
	rows, err := w.conn.Query(ctx, "DESCRIBE TABLE "+w.table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	types := map[string]string{}
	fields := make([]string, len(rows.Columns()))
	dest := make([]any, len(fields))
	for i := range fields {
		dest[i] = &fields[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		types[fields[0]] = fields[1]
	}
	return types, rows.Err()
}

func (w driverWarehouse) send(ctx context.Context, token string, columns []clickhouse.ColumnNameAndType, rows []*row.Row) error {
	ctx = clickhouse.Context(ctx,
		clickhouse.WithSettings(clickhouse.Settings{"insert_deduplication_token": token}),
		clickhouse.WithColumnNamesAndTypes(columns),
	)
	batch, err := w.conn.PrepareBatch(ctx, w.insert)
	if err != nil {
		return fmt.Errorf("prepare batch: %w", err)
	}
	for _, r := range rows {
		if err := batch.AppendStruct(r); err != nil {
			return errors.Join(fmt.Errorf("append row: %w", err), batch.Abort())
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("send batch: %w", err)
	}
	return nil
}

func (w driverWarehouse) close() error { return w.conn.Close() }
