package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	pb "github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"google.golang.org/genproto/googleapis/api/httpbody"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// streamStep is what a call of recv returns, after a delay.
type streamStep struct {
	delay time.Duration
	msg   proto.Message
	err   error
}

// forwardStream forwards the steps, and the end of the stream after them, to a
// client that accepts server-sent events.
func forwardStream(t *testing.T, mux *runtime.ServeMux, marshaler runtime.Marshaler, steps ...streamStep) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/event-stream")
	return forwardStreamTo(t, req, mux, marshaler, steps...)
}

func forwardStreamTo(t *testing.T, req *http.Request, mux *runtime.ServeMux, marshaler runtime.Marshaler, steps ...streamStep) *httptest.ResponseRecorder {
	t.Helper()
	recv := func() (proto.Message, error) {
		if len(steps) == 0 {
			return nil, io.EOF
		}
		step := steps[0]
		steps = steps[1:]
		time.Sleep(step.delay)
		return step.msg, step.err
	}
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	resp := httptest.NewRecorder()
	runtime.ForwardResponseStream(ctx, mux, marshaler, resp, req, recv)
	return resp
}

// pipeMarshaler is a marshaler with its own delimiter and content type for streams.
type pipeMarshaler struct {
	runtime.HTTPBodyMarshaler
}

func (*pipeMarshaler) Delimiter() []byte            { return []byte("|") }
func (*pipeMarshaler) StreamContentType(any) string { return "text/x-pipe" }

// textMarshaler marshals everything as the same text.
type textMarshaler struct {
	runtime.JSONPb
	text string
}

func (m *textMarshaler) Marshal(any) ([]byte, error) { return []byte(m.text), nil }

func TestServerSentEvents(t *testing.T) {
	json := &runtime.JSONPb{}
	one := streamStep{msg: &pb.SimpleMessage{Id: "One"}}
	two := streamStep{msg: &pb.SimpleMessage{Id: "Two"}}
	custom := streamStep{msg: &httpbody.HttpBody{
		ContentType: "Text/Event-Stream; charset=utf-8",
		Data:        []byte("retry: 1000\ndata: custom\n\n"),
	}}
	outOfRange := streamStep{err: status.Error(codes.OutOfRange, "too far")}

	for _, tt := range []struct {
		name      string
		marshaler runtime.Marshaler
		steps     []streamStep
		want      string
	}{
		{
			name:      "messages",
			marshaler: json,
			steps:     []streamStep{one, two},
			want:      "data: {\"result\":{\"id\":\"One\"}}\n\ndata: {\"result\":{\"id\":\"Two\"}}\n\n",
		},
		{
			name:      "error after a message",
			marshaler: json,
			steps:     []streamStep{one, outOfRange},
			want:      "data: {\"result\":{\"id\":\"One\"}}\n\ndata: {\"error\":{\"code\":11,\"message\":\"too far\"}}\n\n",
		},
		{
			name:      "response_body",
			marshaler: json,
			steps:     []streamStep{{msg: fakeResponseBodyWrapper{one.msg}}},
			want:      "data: {\"result\":\"One\"}\n\n",
		},
		{
			name:      "empty response",
			marshaler: json,
			steps:     []streamStep{{}, two},
			want:      "data: {\"error\":{\"code\":13,\"message\":\"empty response\"}}\n\ndata: {\"result\":{\"id\":\"Two\"}}\n\n",
		},
		{
			name:      "marshaler with its own delimiter and stream content type",
			marshaler: &pipeMarshaler{runtime.HTTPBodyMarshaler{Marshaler: json}},
			steps:     []streamStep{one, outOfRange},
			want:      "data: {\"result\":{\"id\":\"One\"}}\n\ndata: {\"error\":{\"code\":11,\"message\":\"too far\"}}\n\n",
		},
		{
			// The delimiter after the custom event is one more blank line.
			name:      "HttpBody with events",
			marshaler: &pipeMarshaler{runtime.HTTPBodyMarshaler{Marshaler: json}},
			steps:     []streamStep{custom, one, outOfRange},
			want:      "retry: 1000\ndata: custom\n\n\ndata: {\"result\":{\"id\":\"One\"}}\n\ndata: {\"error\":{\"code\":11,\"message\":\"too far\"}}\n\n",
		},
		{
			name:      "data with more than one line",
			marshaler: &textMarshaler{text: "a\nb\r\nc\rd\n\ne"},
			steps:     []streamStep{one},
			want:      "data: a\ndata: b\ndata: c\ndata: d\ndata: \ndata: e\n\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{}))
			resp := forwardStream(t, mux, tt.marshaler, tt.steps...)
			if resp.Code != http.StatusOK {
				t.Errorf("status = %d, want %d", resp.Code, http.StatusOK)
			}
			if got, want := resp.Header().Get("Content-Type"), "text/event-stream"; got != want {
				t.Errorf("Content-Type = %q, want %q", got, want)
			}
			if got, want := resp.Result().Header.Get("Cache-Control"), "no-cache"; got != want {
				t.Errorf("Cache-Control = %q, want %q", got, want)
			}
			if diff := cmp.Diff(tt.want, resp.Body.String()); diff != "" {
				t.Errorf("unexpected body (-want +got):\n%s", diff)
			}
		})
	}
}

// EventSource connects again when a stream ends, unless the status is 204.
func TestServerSentEventsWithoutMessages(t *testing.T) {
	mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{}))
	resp := forwardStream(t, mux, &runtime.JSONPb{})
	if resp.Code != http.StatusNoContent {
		t.Errorf("status = %d, want %d", resp.Code, http.StatusNoContent)
	}
	if body := resp.Body.String(); body != "" {
		t.Errorf("body = %q, want none", body)
	}
	for _, h := range []string{"Content-Type", "Transfer-Encoding"} {
		if v := resp.Header().Get(h); v != "" {
			t.Errorf("%s = %q, want none", h, v)
		}
	}
	// A cached response would stop other clients too.
	if got, want := resp.Result().Header.Get("Cache-Control"), "no-cache"; got != want {
		t.Errorf("Cache-Control = %q, want %q", got, want)
	}
}

func TestServerSentEventsCacheControlAlreadySet(t *testing.T) {
	const want = "no-store"
	mux := runtime.NewServeMux(
		runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{KeepAlive: 10 * time.Second}),
		runtime.WithOutgoingHeaderMatcher(func(key string) (string, bool) { return key, true }),
	)
	one := &pb.SimpleMessage{Id: "One"}

	for _, tt := range []struct {
		name     string
		metadata metadata.MD
		opts     []func(context.Context, http.ResponseWriter, proto.Message) error
	}{
		{
			name:     "response metadata",
			metadata: metadata.Pairs("cache-control", want),
		},
		{
			name: "forward response option",
			opts: []func(context.Context, http.ResponseWriter, proto.Message) error{
				func(_ context.Context, w http.ResponseWriter, _ proto.Message) error {
					w.Header().Set("Cache-Control", want)
					return nil
				},
			},
		},
	} {
		for _, start := range []struct {
			name string
			step streamStep
		}{
			{"event", streamStep{msg: one}},
			{"comment", streamStep{delay: 15 * time.Second, msg: one}},
			{"no message", streamStep{err: io.EOF}},
		} {
			t.Run(tt.name+", "+start.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{HeaderMD: tt.metadata})
					req := httptest.NewRequest(http.MethodGet, "/", nil)
					req.Header.Set("Accept", "text/event-stream")
					resp := httptest.NewRecorder()
					steps := []streamStep{start.step, {err: io.EOF}}
					runtime.ForwardResponseStream(ctx, mux, &runtime.JSONPb{}, resp, req, func() (proto.Message, error) {
						step := steps[0]
						steps = steps[1:]
						time.Sleep(step.delay)
						return step.msg, step.err
					}, tt.opts...)
					if diff := cmp.Diff([]string{want}, resp.Result().Header.Values("Cache-Control")); diff != "" {
						t.Errorf("unexpected Cache-Control (-want +got):\n%s", diff)
					}
				})
			})
		}
	}
}

// These responses have to be the same as without the option, although the
// client accepts server-sent events.
func TestServerSentEventsNotUsed(t *testing.T) {
	json := &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}}
	pipe := &pipeMarshaler{*json}
	chunk := streamStep{msg: &httpbody.HttpBody{ContentType: "text/csv", Data: []byte("1,2")}}
	outOfRange := streamStep{err: status.Error(codes.OutOfRange, "too far")}

	for _, tt := range []struct {
		name      string
		marshaler runtime.Marshaler
		steps     []streamStep
	}{
		{"error before a message, own delimiter", pipe, []streamStep{outOfRange}},
		{"first message with invalid UTF-8", json, []streamStep{{msg: &pb.SimpleMessage{Id: "\xff"}}}},
		{"HttpBody, own delimiter", pipe, []streamStep{chunk, chunk}},
		{"HttpBody, then an error", json, []streamStep{chunk, outOfRange}},
		{"HttpBody as response_body", json, []streamStep{{msg: fakeHTTPBodyResponseWrapper{
			Message: &pb.SimpleMessage{Id: "One"},
			body:    chunk.msg.(*httpbody.HttpBody),
		}}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{
				Event: func(context.Context, proto.Message) runtime.ServerSentEvent {
					return runtime.ServerSentEvent{ID: "1", Type: "test"}
				},
				KeepAlive: time.Hour,
			}))
			want := forwardStream(t, runtime.NewServeMux(), tt.marshaler, tt.steps...)
			got := forwardStream(t, mux, tt.marshaler, tt.steps...)
			if got.Code != want.Code {
				t.Errorf("status = %d, want %d", got.Code, want.Code)
			}
			if diff := cmp.Diff(want.Header(), got.Header()); diff != "" {
				t.Errorf("unexpected header (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(want.Body.String(), got.Body.String()); diff != "" {
				t.Errorf("unexpected body (-want +got):\n%s", diff)
			}
		})
	}
}

// Event gets the message from the gRPC server, not what a rewriter makes of it.
func TestServerSentEventsRewriter(t *testing.T) {
	mux := runtime.NewServeMux(
		runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{
			Event: func(ctx context.Context, msg proto.Message) runtime.ServerSentEvent {
				if _, ok := runtime.ServerMetadataFromContext(ctx); !ok {
					t.Error("Event didn't get the context of the request")
				}
				return runtime.ServerSentEvent{ID: msg.(*pb.SimpleMessage).GetId()}
			},
		}),
		runtime.WithForwardResponseRewriter(func(_ context.Context, msg proto.Message) (any, error) {
			if msg.(*pb.SimpleMessage).GetId() == "custom" {
				return &httpbody.HttpBody{ContentType: "text/event-stream", Data: []byte("data: custom\n\n")}, nil
			}
			return map[string]string{"rewritten": "yes"}, nil
		}),
	)
	message := func(id string) streamStep { return streamStep{msg: &pb.SimpleMessage{Id: id}} }
	resp := forwardStream(t, mux, &runtime.JSONPb{}, message("custom"), message("One"), message("custom"), message("Two"))
	want := "data: custom\n\n\nid: One\ndata: {\"result\":{\"rewritten\":\"yes\"}}\n\n" +
		"data: custom\n\n\nid: Two\ndata: {\"result\":{\"rewritten\":\"yes\"}}\n\n"
	if diff := cmp.Diff(want, resp.Body.String()); diff != "" {
		t.Errorf("unexpected body (-want +got):\n%s", diff)
	}
}

func TestServerSentEventsAccept(t *testing.T) {
	enabled := runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{})
	for _, tt := range []struct {
		name   string
		accept []string
		opts   []runtime.ServeMuxOption
		want   bool
	}{
		{"EventSource", []string{"text/event-stream"}, []runtime.ServeMuxOption{enabled}, true},
		{"list", []string{"application/json, text/event-stream"}, []runtime.ServeMuxOption{enabled}, true},
		{"parameters", []string{"Text/Event-Stream ;q=0.9,*/*;q=0.1"}, []runtime.ServeMuxOption{enabled}, true},
		{"second header", []string{"application/json", "text/event-stream"}, []runtime.ServeMuxOption{enabled}, true},
		{"smallest weight", []string{"text/event-stream;q=0.001"}, []runtime.ServeMuxOption{enabled}, true},
		{"weight 0", []string{"text/event-stream;q=0, application/json"}, []runtime.ServeMuxOption{enabled}, false},
		{"weight 0.0", []string{"text/event-stream; q=0.0"}, []runtime.ServeMuxOption{enabled}, false},
		{"weight 0.000", []string{"text/event-stream;charset=utf-8;Q=0.000"}, []runtime.ServeMuxOption{enabled}, false},
		{"spaces around the weight", []string{"text/event-stream ; q=0 , application/json"}, []runtime.ServeMuxOption{enabled}, false},
		{"weight 0 and an invalid parameter", []string{"text/event-stream;x;q=0"}, []runtime.ServeMuxOption{enabled}, false},
		{"invalid parameter", []string{"text/event-stream;q"}, []runtime.ServeMuxOption{enabled}, true},
		{"no header", nil, []runtime.ServeMuxOption{enabled}, false},
		{"wildcard", []string{"*/*"}, []runtime.ServeMuxOption{enabled}, false},
		{"other type", []string{"text/event-stream-2"}, []runtime.ServeMuxOption{enabled}, false},
		{"not enabled", []string{"text/event-stream"}, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header["Accept"] = tt.accept
			resp := forwardStreamTo(t, req, runtime.NewServeMux(tt.opts...), &runtime.JSONPb{},
				streamStep{msg: &pb.SimpleMessage{Id: "One"}})
			contentType, body := "application/json", "{\"result\":{\"id\":\"One\"}}\n"
			if tt.want {
				contentType, body = "text/event-stream", "data: {\"result\":{\"id\":\"One\"}}\n\n"
			}
			if got := resp.Header().Get("Content-Type"); got != contentType {
				t.Errorf("Content-Type = %q, want %q", got, contentType)
			}
			if got := resp.Body.String(); got != body {
				t.Errorf("body = %q, want %q", got, body)
			}
		})
	}
}

// The client chooses the Accept header, so checking it must not allocate in
// proportion to the media ranges and parameters in it.
func TestServerSentEventsAcceptAllocs(t *testing.T) {
	const n = 10000
	var params, ranges strings.Builder
	for i := range n {
		fmt.Fprintf(&params, ";p%d*0=v", i)
		ranges.WriteString("text/event-stream;q=0,")
	}
	mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{}))
	for _, tt := range []struct{ name, accept string }{
		{"parameters", "text/event-stream" + params.String()},
		{"parameters of another type", "application/json" + params.String()},
		{"media ranges", ranges.String()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept", tt.accept)
			allocs := testing.AllocsPerRun(10, func() {
				forwardStreamTo(t, req, mux, &runtime.JSONPb{})
			})
			if allocs > 100 {
				t.Errorf("%v allocations with %d %s in Accept, want at most 100", allocs, n, tt.name)
			}
		})
	}
}

func TestServerSentEventsEvent(t *testing.T) {
	// The ID of a message has the form "<event ID>/<event type>".
	mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{
		Event: func(_ context.Context, msg proto.Message) runtime.ServerSentEvent {
			id, eventType, _ := strings.Cut(msg.(*pb.SimpleMessage).GetId(), "/")
			return runtime.ServerSentEvent{ID: id, Type: eventType}
		},
	}))
	message := func(id string) streamStep { return streamStep{msg: &pb.SimpleMessage{Id: id}} }
	invalid := func(field, value string) string {
		return `data: {"error":{"code":2,"message":"invalid server-sent event ` + field + ` \"` + value + `\""}}` + "\n\n"
	}

	for _, tt := range []struct {
		name string
		step streamStep
		want string
	}{
		{"ID and type", message("7/added"), "event: added\nid: 7\ndata: {\"result\":{\"id\":\"7/added\"}}\n\n"},
		{"ID", message("7/"), "id: 7\ndata: {\"result\":{\"id\":\"7/\"}}\n\n"},
		{"type", message("/added"), "event: added\ndata: {\"result\":{\"id\":\"/added\"}}\n\n"},
		{"neither", message("/"), "data: {\"result\":{\"id\":\"/\"}}\n\n"},
		{
			"response_body",
			streamStep{msg: fakeResponseBodyWrapper{&pb.SimpleMessage{Id: "7/added"}}},
			"event: added\nid: 7\ndata: {\"result\":\"7/added\"}\n\n",
		},
		{"LF in the ID", message("7\ndata: x/added"), invalid("ID", `7\\ndata: x`)},
		{"CR in the ID", message("7\rdata: x/added"), invalid("ID", `7\\rdata: x`)},
		{"NUL in the ID", message("7\x00/added"), invalid("ID", `7\\x00`)},
		{"LF in the type", message("7/added\ndata: x"), invalid("type", `added\\ndata: x`)},
		{"CR in the type", message("7/added\rdata: x"), invalid("type", `added\\rdata: x`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const first = "id: 1\ndata: {\"result\":{\"id\":\"1/\"}}\n\n"
			resp := forwardStream(t, mux, &runtime.JSONPb{}, message("1/"), tt.step)
			if diff := cmp.Diff(first+tt.want, resp.Body.String()); diff != "" {
				t.Errorf("unexpected body (-want +got):\n%s", diff)
			}
		})
	}
}

func TestServerSentEventsKeepAlive(t *testing.T) {
	const (
		events  = "text/event-stream"
		event   = "data: {\"result\":{\"id\":\"One\"}}\n\n"
		comment = ": keep-alive\n\n"
	)
	one := &pb.SimpleMessage{Id: "One"}
	outOfRange := status.Error(codes.OutOfRange, "too far")
	chunk := &httpbody.HttpBody{ContentType: "text/plain", Data: []byte("chunk")}
	custom := &httpbody.HttpBody{ContentType: "text/event-stream", Data: []byte("data: custom\n\n")}

	for _, tt := range []struct {
		name        string
		keepAlive   time.Duration
		steps       []streamStep
		statusCode  int
		contentType string
		want        string
	}{
		{
			"idle stream", 10 * time.Second,
			[]streamStep{{msg: one}, {delay: 25 * time.Second, msg: one}, {delay: 15 * time.Second, msg: one}},
			http.StatusOK, events, event + comment + comment + event + comment + event,
		},
		{
			"busy stream", 10 * time.Second,
			[]streamStep{{msg: one}, {delay: 9 * time.Second, msg: one}, {delay: 9 * time.Second, msg: one}},
			http.StatusOK, events, event + event + event,
		},
		{
			"before the first message", 10 * time.Second,
			[]streamStep{{delay: 15 * time.Second, msg: one}},
			http.StatusOK, events, comment + event,
		},
		{
			"before an error", 10 * time.Second,
			[]streamStep{{delay: 15 * time.Second, err: outOfRange}},
			http.StatusOK, events, comment + "data: {\"error\":{\"code\":11,\"message\":\"too far\"}}\n\n",
		},
		{
			"before the end of the stream", 10 * time.Second,
			[]streamStep{{delay: 15 * time.Second, err: io.EOF}},
			http.StatusOK, events, comment,
		},
		{
			"before an HttpBody", 10 * time.Second,
			[]streamStep{{delay: 15 * time.Second, msg: chunk}, {delay: 25 * time.Second, msg: chunk}},
			http.StatusOK, events, comment + "chunk\n" + comment + comment + "chunk\n",
		},
		{
			"HttpBody with events", 10 * time.Second,
			[]streamStep{{msg: custom}, {delay: 15 * time.Second, msg: custom}},
			http.StatusOK, events, "data: custom\n\n\n" + comment + "data: custom\n\n\n",
		},
		{
			"HttpBody", 10 * time.Second,
			[]streamStep{{msg: chunk}, {delay: 25 * time.Second, msg: chunk}},
			http.StatusOK, "text/plain", "chunk\nchunk\n",
		},
		{
			"early error", 10 * time.Second,
			[]streamStep{{delay: 5 * time.Second, err: outOfRange}},
			http.StatusBadRequest, "application/json", "{\"error\":{\"code\":11,\"message\":\"too far\"}}\n",
		},
		{
			"not enabled", 0,
			[]streamStep{{msg: one}, {delay: time.Hour, msg: one}},
			http.StatusOK, events, event + event,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{
					KeepAlive: tt.keepAlive,
				}))
				resp := forwardStream(t, mux, &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}}, tt.steps...)
				if resp.Code != tt.statusCode {
					t.Errorf("status = %d, want %d", resp.Code, tt.statusCode)
				}
				if got := resp.Header().Get("Content-Type"); got != tt.contentType {
					t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
				}
				cacheControl := ""
				if tt.contentType == events {
					cacheControl = "no-cache"
				}
				if got := resp.Result().Header.Get("Cache-Control"); got != cacheControl {
					t.Errorf("Cache-Control = %q, want %q", got, cacheControl)
				}
				if got := resp.Header().Get("Transfer-Encoding"); got != "chunked" {
					t.Errorf("Transfer-Encoding = %q, want %q", got, "chunked")
				}
				if resp.Code == http.StatusOK && !resp.Flushed {
					t.Error("the response was not flushed")
				}
				if diff := cmp.Diff(tt.want, resp.Body.String()); diff != "" {
					t.Errorf("unexpected body (-want +got):\n%s", diff)
				}
			})
		})
	}
}

// writerFunc is a ResponseWriter with its own Write.
type writerFunc struct {
	http.ResponseWriter
	write func() (int, error)
}

func (w writerFunc) Write([]byte) (int, error) { return w.write() }

// A handler can't use the ResponseWriter anymore when it has returned. Here the
// stream ends at the same time as the timer for the comment fires.
func TestServerSentEventsKeepAliveAfterTheEnd(t *testing.T) {
	for range 500 {
		synctest.Test(t, func(t *testing.T) {
			var returned bool
			w := writerFunc{httptest.NewRecorder(), func() (int, error) {
				if returned {
					t.Error("the comment was sent after the handler had returned")
				}
				return 0, nil
			}}
			forwardStreamWithKeepAlive(w, func() (proto.Message, error) {
				time.Sleep(10 * time.Second)
				return nil, io.EOF
			})
			returned = true
			synctest.Wait()
		})
	}
}

func TestServerSentEventsKeepAliveClientGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var writes int
		w := writerFunc{httptest.NewRecorder(), func() (int, error) {
			writes++
			return 0, errors.New("broken pipe")
		}}
		forwardStreamWithKeepAlive(w, func() (proto.Message, error) {
			time.Sleep(time.Hour)
			return nil, io.EOF
		})
		if writes != 1 {
			t.Errorf("got %d writes, want 1", writes)
		}
	})
}

// net/http only recovers from a panic in the goroutine of the handler, any
// other ends the process.
func TestServerSentEventsKeepAlivePanic(t *testing.T) {
	for _, tt := range []struct {
		name  string
		write func() (int, error)
		recv  func() (proto.Message, error)
	}{
		{
			name: "recv",
			write: func() (int, error) {
				t.Error("a comment was sent after the handler had ended")
				return 0, nil
			},
			recv: func() (proto.Message, error) { panic(http.ErrAbortHandler) },
		},
		{
			name:  "Write",
			write: func() (int, error) { panic(http.ErrAbortHandler) },
			recv: func() (proto.Message, error) {
				time.Sleep(time.Hour)
				return nil, io.EOF
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				defer func() {
					if got := recover(); got != http.ErrAbortHandler {
						t.Errorf("recover() = %v, want %v", got, http.ErrAbortHandler)
					}
					time.Sleep(time.Hour) // for a timer that wasn't stopped
				}()
				forwardStreamWithKeepAlive(writerFunc{httptest.NewRecorder(), tt.write}, tt.recv)
			})
		})
	}
}

func forwardStreamWithKeepAlive(w http.ResponseWriter, recv func() (proto.Message, error)) {
	mux := runtime.NewServeMux(runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{KeepAlive: 10 * time.Second}))
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/event-stream")
	runtime.ForwardResponseStream(ctx, mux, &runtime.JSONPb{}, w, req, recv)
}

func TestServerSentEventsNegativeKeepAlive(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("WithServerSentEvents did not panic; want a panic")
		}
	}()
	runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{KeepAlive: -1})
}
