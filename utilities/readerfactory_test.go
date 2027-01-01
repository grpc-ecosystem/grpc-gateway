package utilities

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestIOReaderFactoryReadsLazily(t *testing.T) {
	src := &countingReader{r: bytes.NewReader([]byte("hello"))}
	newReader, err := IOReaderFactory(src)
	if err != nil {
		t.Fatalf("IOReaderFactory() error = %v; want nil", err)
	}
	if src.n != 0 {
		t.Fatalf("IOReaderFactory() read %d bytes eagerly; want 0", src.n)
	}

	buf := make([]byte, 1)
	n, err := newReader().Read(buf)
	if err != nil {
		t.Fatalf("Read() error = %v; want nil", err)
	}
	if n != 1 || buf[0] != 'h' {
		t.Fatalf("Read() = %d, %q; want 1, 'h'", n, buf[:n])
	}
	if src.n != 1 {
		t.Fatalf("Read() consumed %d source bytes; want 1", src.n)
	}
}

func TestIOReaderFactoryReplaysToLaterReaders(t *testing.T) {
	src := &countingReader{r: strings.NewReader("hello world")}
	newReader, err := IOReaderFactory(src)
	if err != nil {
		t.Fatalf("IOReaderFactory() error = %v; want nil", err)
	}

	first, err := io.ReadAll(newReader())
	if err != nil {
		t.Fatalf("first ReadAll() error = %v; want nil", err)
	}
	second, err := io.ReadAll(newReader())
	if err != nil {
		t.Fatalf("second ReadAll() error = %v; want nil", err)
	}
	if string(first) != "hello world" || string(second) != "hello world" {
		t.Fatalf("ReadAll() = %q and %q; want both %q", first, second, "hello world")
	}
	if src.n != len("hello world") {
		t.Fatalf("source was read %d times; want it read only once (%d bytes)", src.n, len("hello world"))
	}
}

func TestIOReaderFactoryLaterReaderCanExtendSource(t *testing.T) {
	newReader, err := IOReaderFactory(strings.NewReader("hello world"))
	if err != nil {
		t.Fatalf("IOReaderFactory() error = %v; want nil", err)
	}

	first := make([]byte, 5)
	if _, err := io.ReadFull(newReader(), first); err != nil {
		t.Fatalf("first ReadFull() error = %v; want nil", err)
	}
	second, err := io.ReadAll(newReader())
	if err != nil {
		t.Fatalf("second ReadAll() error = %v; want nil", err)
	}
	if string(first) != "hello" || string(second) != "hello world" {
		t.Fatalf("reads = %q and %q; want %q and %q", first, second, "hello", "hello world")
	}
}

func TestIOReaderFactoryStopsBeforeBufferingMalformedJSON(t *testing.T) {
	body := append([]byte("x"), bytes.Repeat([]byte(" "), 1<<20)...)
	src := &countingReader{r: bytes.NewReader(body)}
	newReader, err := IOReaderFactory(src)
	if err != nil {
		t.Fatalf("IOReaderFactory() error = %v; want nil", err)
	}

	var raw json.RawMessage
	if err := json.NewDecoder(newReader()).Decode(&raw); err == nil {
		t.Fatal("Decode() succeeded for malformed JSON; want error")
	}
	if src.n > 1024 {
		t.Fatalf("Decode() consumed %d bytes of malformed body; want at most 1024", src.n)
	}
}

type failAfterReader struct {
	data []byte
	err  error
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestIOReaderFactoryReplaysReadError(t *testing.T) {
	readErr := errors.New("read failed")
	newReader, err := IOReaderFactory(&failAfterReader{data: []byte("partial"), err: readErr})
	if err != nil {
		t.Fatalf("IOReaderFactory() error = %v; want nil", err)
	}

	got, err := io.ReadAll(newReader())
	if !errors.Is(err, readErr) {
		t.Fatalf("ReadAll() error = %v; want %v", err, readErr)
	}
	if string(got) != "partial" {
		t.Fatalf("ReadAll() = %q; want %q", got, "partial")
	}

	got, err = io.ReadAll(newReader())
	if !errors.Is(err, readErr) {
		t.Fatalf("replayed ReadAll() error = %v; want %v", err, readErr)
	}
	if string(got) != "partial" {
		t.Fatalf("replayed ReadAll() = %q; want %q", got, "partial")
	}
}
