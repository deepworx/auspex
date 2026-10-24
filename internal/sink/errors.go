package sink

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// transientCodes are ClickHouse exception codes that can succeed on retry.
var transientCodes = []int32{
	3,   // UNEXPECTED_END_OF_FILE
	32,  // ATTEMPT_TO_READ_AFTER_EOF
	159, // TIMEOUT_EXCEEDED
	164, // READONLY
	202, // TOO_MANY_SIMULTANEOUS_QUERIES
	209, // SOCKET_TIMEOUT
	210, // NETWORK_ERROR
	225, // NO_ZOOKEEPER
	236, // ABORTED
	241, // MEMORY_LIMIT_EXCEEDED
	242, // TABLE_IS_READ_ONLY
	252, // TOO_MANY_PARTS
	279, // ALL_CONNECTION_TRIES_FAILED
	285, // TOO_FEW_LIVE_REPLICAS
	319, // UNKNOWN_STATUS_OF_INSERT
	394, // QUERY_WAS_CANCELLED
	425, // SYSTEM_ERROR
	999, // KEEPER_EXCEPTION
}

// retryable reports whether resending the batch may succeed: the warehouse
// was unreachable or too slow, or it failed with a server-side (5xx-type)
// or transient error. Everything else, such as a schema or type mismatch, a
// 4xx-type answer or a row the client can't encode, is final.
func retryable(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if httpErr, ok := errors.AsType[*clickhouse.HTTPError](err); ok {
		return httpErr.StatusCode >= http.StatusInternalServerError
	}
	if exception, ok := errors.AsType[*clickhouse.Exception](err); ok {
		return slices.Contains(transientCodes, exception.Code)
	}
	_, isNet := errors.AsType[net.Error](err)
	return isNet
}
