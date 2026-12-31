package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/examples/internal/proto/examplepb"
	"github.com/grpc-ecosystem/grpc-gateway/v2/examples/internal/proto/sub"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// maxBytesHandler limits the request body size without passing the
// http.ResponseWriter to http.MaxBytesReader. Bidirectional streaming handlers
// read r.Body in a background goroutine while ForwardResponseStream writes to
// w; passing w would cause maxBytesReader.Read to call requestTooLarge()
// concurrently with response writes.
func maxBytesHandler(h http.Handler, n int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(nil, r.Body, n)
		h.ServeHTTP(w, r)
	})
}

type bidiRecvResult struct {
	count int
	err   error
}

type bidiRecorder struct {
	examplepb.UnimplementedStreamServiceServer
	done chan bidiRecvResult
}

func (s *bidiRecorder) BulkEcho(stream grpc.BidiStreamingServer[sub.StringMessage, sub.StringMessage]) error {
	for count := 0; ; count++ {
		msg, err := stream.Recv()
		if err != nil {
			s.done <- bidiRecvResult{count: count, err: err}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := stream.Send(msg); err != nil {
			s.done <- bidiRecvResult{count: count, err: err}
			return err
		}
	}
}

func TestBidiStreamingRequestStream(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	recorder := &bidiRecorder{done: make(chan bidiRecvResult, 1)}
	grpcServer := grpc.NewServer()
	examplepb.RegisterStreamServiceServer(grpcServer, recorder)
	go func() { _ = grpcServer.Serve(listener) }()
	defer grpcServer.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mux := runtime.NewServeMux()
	opts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	if err := examplepb.RegisterStreamServiceHandlerFromEndpoint(ctx, mux, listener.Addr().String(), opts); err != nil {
		t.Fatal(err)
	}

	const message = `{"value":"row"}` + "\n"
	for _, tc := range []struct {
		name     string
		body     string
		maxBytes int64
		// count is the number of messages a complete request carries, or
		// zero for a request the server must not see as complete.
		count int
	}{
		{name: "complete", body: strings.Repeat(message, 2), count: 2},
		{name: "complete and longer than the first response", body: strings.Repeat(message, 10000), count: 10000},
		{name: "malformed message", body: message + message + `{"value":`},
		{name: "body over the size limit", body: strings.Repeat(message, 3), maxBytes: int64(2 * len(message))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var handler http.Handler = mux
			if tc.maxBytes > 0 {
				handler = maxBytesHandler(handler, tc.maxBytes)
			}
			server := httptest.NewServer(handler)
			defer server.Close()

			resp, err := server.Client().Post(server.URL+"/v1/example/a_bit_of_everything/echo", "application/json", strings.NewReader(tc.body))
			if err == nil {
				// The response to an incomplete request may be an error.
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			} else if tc.count > 0 {
				t.Fatal(err)
			}

			select {
			case got := <-recorder.done:
				complete := tc.count > 0
				if clean := errors.Is(got.err, io.EOF); clean != complete {
					t.Errorf("server saw a clean end of stream = %v (error %v after %d messages), want %v", clean, got.err, got.count, complete)
				}
				if complete && got.count != tc.count {
					t.Errorf("server received %d messages, want %d", got.count, tc.count)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for the server")
			}
		})
	}
}

// TestBidiStreamingRequestError checks that the client is told why its request
// was aborted, and not only that it was.
func TestBidiStreamingRequestError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	grpcServer := grpc.NewServer()
	examplepb.RegisterStreamServiceServer(grpcServer, &bidiRecorder{done: make(chan bidiRecvResult, 10)})
	go func() { _ = grpcServer.Serve(listener) }()
	defer grpcServer.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	streamErrs := make(chan error, 1)
	mux := runtime.NewServeMux(runtime.WithStreamErrorHandler(func(ctx context.Context, err error) *status.Status {
		streamErrs <- err
		return runtime.DefaultStreamErrorHandler(ctx, err)
	}))
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(1000)),
	}
	if err := examplepb.RegisterStreamServiceHandlerFromEndpoint(ctx, mux, listener.Addr().String(), opts); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(maxBytesHandler(mux, 2000))
	defer server.Close()
	url := server.URL + "/v1/example/a_bit_of_everything/echo"

	const message = `{"value":"row"}` + "\n"
	for _, tc := range []struct {
		name    string
		body    string
		code    codes.Code
		message string
	}{
		{name: "malformed first message", body: `{"value":`, code: codes.InvalidArgument, message: "unexpected EOF"},
		{name: "wrong type", body: `{"value":5}`, code: codes.InvalidArgument, message: "invalid value for string field value"},
		{name: "malformed later message", body: message + message + `{"value":`, code: codes.InvalidArgument, message: "unexpected EOF"},
		{name: "body over the size limit", body: strings.Repeat(message, 200), code: codes.InvalidArgument, message: "request body too large"},
		{name: "message over the send limit", body: `{"value":"` + strings.Repeat("x", 1500) + `"}`, code: codes.ResourceExhausted, message: "larger than max"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := server.Client().Post(url, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			<-streamErrs

			// Replies to earlier messages may come before the error.
			var last struct {
				Result json.RawMessage
				Error  *struct {
					Code    codes.Code
					Message string
				}
			}
			replies := 0
			for dec := json.NewDecoder(resp.Body); last.Error == nil; {
				if err := dec.Decode(&last); err != nil {
					t.Fatalf("no error in the response: %v", err)
				}
				if last.Error == nil {
					replies++
				}
			}
			if last.Error.Code != tc.code || !strings.Contains(last.Error.Message, tc.message) {
				t.Errorf("got error %v %q, want %v with %q", last.Error.Code, last.Error.Message, tc.code, tc.message)
			}
			if want := runtime.HTTPStatusFromCode(tc.code); replies == 0 && resp.StatusCode != want {
				t.Errorf("got HTTP status %d, want %d", resp.StatusCode, want)
			}
		})
	}

	t.Run("client disconnects", func(t *testing.T) {
		reqCtx, disconnect := context.WithCancel(context.Background())
		defer disconnect()
		body, w := io.Pipe()
		defer w.Close()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		go func() { _, _ = io.WriteString(w, message+`{"value":`) }()
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(new(json.RawMessage)); err != nil {
			t.Fatal(err)
		}
		disconnect()

		select {
		case err := <-streamErrs:
			if got := status.Code(err); got != codes.Canceled {
				t.Errorf("got code %v (%v), want %v", got, err, codes.Canceled)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for the stream to end")
		}
	})
}
