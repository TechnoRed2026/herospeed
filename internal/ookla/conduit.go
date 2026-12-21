package ookla

import "context"

// conduit is one wire protocol bound to one server.
type conduit interface {
	name() string
	// latency returns n round-trip times in milliseconds.
	latency(ctx context.Context, n int) ([]float64, error)
	// download and upload run until ctx ends or an error occurs, calling add
	// with payload bytes as they are received or acknowledged.
	download(ctx context.Context, add func(int64)) error
	upload(ctx context.Context, add func(int64)) error
}
