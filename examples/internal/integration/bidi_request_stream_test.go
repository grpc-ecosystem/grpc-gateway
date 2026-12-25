package integration_test

import (
	"context"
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
	"google.golang.org/grpc/credentials/insecure"
)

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
				handler = http.MaxBytesHandler(handler, tc.maxBytes)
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
