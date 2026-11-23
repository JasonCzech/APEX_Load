package api

import (
	"errors"
	"io"
)

// errCSVByteLimit is returned by csvByteLimitWriter for the write that would
// take its total past the limit.
var errCSVByteLimit = errors.New("CSV byte limit exceeded")

// csvByteLimitWriter bounds a generated CSV. It passes writes to dst, or only
// counts them when dst is nil, and refuses the write that would take the total
// past max, so a caller that builds a file before sending it can answer with a
// clean status instead of a partial file.
type csvByteLimitWriter struct {
	dst     io.Writer
	written int64
	max     int64
}

func (w *csvByteLimitWriter) Write(data []byte) (int, error) {
	if w.max <= 0 || int64(len(data)) > w.max-w.written {
		return 0, errCSVByteLimit
	}
	if w.dst != nil {
		written, err := w.dst.Write(data)
		w.written += int64(written)
		return written, err
	}
	w.written += int64(len(data))
	return len(data), nil
}
