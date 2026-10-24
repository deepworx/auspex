package pipeline

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"reflect"
	"time"

	"github.com/deepworx/auspex/internal/row"
)

// sizers estimate each column's share of a row in ClickHouse's Native
// format, which is what the byte limit bounds. Enum and LowCardinality
// columns count as plain strings, so the estimate errs on the large side.
var sizers = rowSizers()

// encodedSize estimates how many bytes r adds to an encoded batch.
func encodedSize(r *row.Row) int {
	v := reflect.ValueOf(r).Elem()
	n := 0
	for i, size := range sizers {
		n += size(v.Field(i))
	}
	return n
}

// offsetSize is the per-row offset Native stores for Array and Map columns.
const offsetSize = 8

func rowSizers() []func(reflect.Value) int {
	t := reflect.TypeFor[row.Row]()
	out := make([]func(reflect.Value) int, 0, t.NumField())
	for f := range t.Fields() {
		out = append(out, sizer(f.Type))
	}
	return out
}

func sizer(t reflect.Type) func(reflect.Value) int {
	switch t {
	case reflect.TypeFor[time.Time]():
		return fixed(8)
	case reflect.TypeFor[netip.Addr]():
		return fixed(16)
	case reflect.TypeFor[[]string]():
		return func(v reflect.Value) int {
			n := offsetSize
			for _, s := range v.Interface().([]string) {
				n += stringSize(s)
			}
			return n
		}
	case reflect.TypeFor[map[string]string]():
		return func(v reflect.Value) int {
			n := offsetSize
			for k, val := range v.Interface().(map[string]string) {
				n += stringSize(k) + stringSize(val)
			}
			return n
		}
	}
	switch t.Kind() {
	case reflect.String:
		return func(v reflect.Value) int { return stringSize(v.String()) }
	case reflect.Bool, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return fixed(int(t.Size()))
	}
	panic(fmt.Sprintf("pipeline: no size estimate for column type %s", t))
}

func fixed(n int) func(reflect.Value) int {
	return func(reflect.Value) int { return n }
}

func stringSize(s string) int {
	var buf [binary.MaxVarintLen64]byte
	return binary.PutUvarint(buf[:], uint64(len(s))) + len(s)
}
