package utilities

import (
	"io"
	"sync"
)

// IOReaderFactory takes in an io.Reader and returns a function that will allow you to create a new reader that begins
// at the start of the stream.
//
// The input is read lazily as the returned readers are read, and every byte
// read is retained so that later readers can replay it. This lets the first
// reader stop as soon as decoding rejects the input instead of buffering the
// whole stream upfront.
func IOReaderFactory(r io.Reader) (func() io.Reader, error) {
	replay := &replayReader{r: r}
	return func() io.Reader {
		return &replayReaderAt{r: replay}
	}, nil
}

// replayReader records bytes read from the source so they can be served to
// multiple readers from the beginning.
type replayReader struct {
	mu  sync.Mutex
	r   io.Reader
	buf []byte
	err error
}

// replayReaderAt reads from the shared replay buffer and extends it from the
// source when it reaches the end.
type replayReaderAt struct {
	r   *replayReader
	off int
}

func (r *replayReaderAt) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	r.r.mu.Lock()
	defer r.r.mu.Unlock()

	if r.off < len(r.r.buf) {
		n := copy(p, r.r.buf[r.off:])
		r.off += n
		return n, nil
	}
	if r.r.err != nil {
		return 0, r.r.err
	}

	n, err := r.r.r.Read(p)
	if n > 0 {
		r.r.buf = append(r.r.buf, p[:n]...)
		r.off += n
		if err != nil {
			r.r.err = err
		}
		return n, nil
	}
	if err != nil {
		r.r.err = err
	}
	return 0, err
}
