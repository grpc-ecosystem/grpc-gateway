package runtime_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	pb "github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"google.golang.org/genproto/googleapis/api/httpbody"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type fakeResponseBodyWrapper struct {
	proto.Message
}

// XXX_ResponseBody returns id of SimpleMessage
func (r fakeResponseBodyWrapper) XXX_ResponseBody() interface{} {
	resp := r.Message.(*pb.SimpleMessage)
	return resp.Id
}

type fakeHTTPBodyResponseWrapper struct {
	proto.Message
	body *httpbody.HttpBody
}

func (r fakeHTTPBodyResponseWrapper) XXX_ResponseBody() any {
	return r.body
}

func TestForwardResponseStream(t *testing.T) {
	type msg struct {
		pb  proto.Message
		err error
	}
	tests := []struct {
		name                   string
		msgs                   []msg
		statusCode             int
		responseBody           bool
		disableChunkedEncoding bool
	}{{
		name: "encoding",
		msgs: []msg{
			{&pb.SimpleMessage{Id: "One"}, nil},
			{&pb.SimpleMessage{Id: "Two"}, nil},
		},
		statusCode: http.StatusOK,
	}, {
		name:       "empty",
		statusCode: http.StatusOK,
	}, {
		name:       "error",
		msgs:       []msg{{nil, status.Errorf(codes.OutOfRange, "400")}},
		statusCode: http.StatusBadRequest,
	}, {
		name: "stream_error",
		msgs: []msg{
			{&pb.SimpleMessage{Id: "One"}, nil},
			{nil, status.Errorf(codes.OutOfRange, "400")},
		},
		statusCode: http.StatusOK,
	}, {
		name: "response body stream case",
		msgs: []msg{
			{fakeResponseBodyWrapper{&pb.SimpleMessage{Id: "One"}}, nil},
			{fakeResponseBodyWrapper{&pb.SimpleMessage{Id: "Two"}}, nil},
		},
		responseBody: true,
		statusCode:   http.StatusOK,
	}, {
		name: "response body stream error case",
		msgs: []msg{
			{fakeResponseBodyWrapper{&pb.SimpleMessage{Id: "One"}}, nil},
			{nil, status.Errorf(codes.OutOfRange, "400")},
		},
		responseBody: true,
		statusCode:   http.StatusOK,
	}, {
		name: "disable chunked encoding",
		msgs: []msg{
			{&pb.SimpleMessage{Id: "One"}, nil},
		},
		statusCode:             http.StatusOK,
		disableChunkedEncoding: true,
	}}

	newTestRecv := func(t *testing.T, msgs []msg) func() (proto.Message, error) {
		var count int
		return func() (proto.Message, error) {
			if count == len(msgs) {
				return nil, io.EOF
			} else if count > len(msgs) {
				t.Errorf("recv() called %d times for %d messages", count, len(msgs))
			}
			count++
			msg := msgs[count-1]
			return msg.pb, msg.err
		}
	}
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	marshaler := &runtime.JSONPb{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recv := newTestRecv(t, tt.msgs)
			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			resp := httptest.NewRecorder()

			mux := runtime.NewServeMux()
			if tt.disableChunkedEncoding {
				mux = runtime.NewServeMux(runtime.WithDisableChunkedEncoding())
			}
			runtime.ForwardResponseStream(ctx, mux, marshaler, resp, req, recv)

			w := resp.Result()
			if w.StatusCode != tt.statusCode {
				t.Errorf("StatusCode %d want %d", w.StatusCode, tt.statusCode)
			}
			if !tt.disableChunkedEncoding {
				if h := w.Header.Get("Transfer-Encoding"); h != "chunked" {
					t.Errorf("ForwardResponseStream missing header chunked")
				}
			} else {
				if h := w.Header.Get("Transfer-Encoding"); h != "" {
					t.Errorf("ForwardResponseStream unexpected Transfer-Encoding header %s", h)
				}
			}
			body, err := io.ReadAll(w.Body)
			if err != nil {
				t.Errorf("Failed to read response body with %v", err)
			}
			w.Body.Close()
			if len(body) > 0 && w.Header.Get("Content-Type") != "application/json" {
				t.Errorf("Content-Type %s want application/json", w.Header.Get("Content-Type"))
			}

			var want []byte
			for i, msg := range tt.msgs {
				if msg.err != nil {
					if i == 0 {
						// Skip non-stream errors
						t.Skip("checking error encodings")
					}
					delimiter := marshaler.Delimiter()
					st := status.Convert(msg.err)
					b, err := marshaler.Marshal(map[string]proto.Message{
						"error": st.Proto(),
					})
					if err != nil {
						t.Errorf("marshaler.Marshal() failed %v", err)
					}
					errBytes := body[len(want):]
					if string(errBytes) != string(b)+string(delimiter) {
						t.Errorf("ForwardResponseStream() = \"%s\" want \"%s\"", errBytes, b)
					}

					return
				}

				var b []byte

				if tt.responseBody {
					// responseBody interface is in runtime package and test is in runtime_test package. hence can't use responseBody directly
					// So type casting to fakeResponseBodyWrapper struct to verify the data.
					rb, ok := msg.pb.(fakeResponseBodyWrapper)
					if !ok {
						t.Errorf("stream responseBody failed %v", err)
					}

					b, err = marshaler.Marshal(map[string]interface{}{"result": rb.XXX_ResponseBody()})
				} else {
					b, err = marshaler.Marshal(map[string]interface{}{"result": msg.pb})
				}

				if err != nil {
					t.Errorf("marshaler.Marshal() failed %v", err)
				}
				want = append(want, b...)
				want = append(want, marshaler.Delimiter()...)
			}

			if string(body) != string(want) {
				t.Errorf("ForwardResponseStream() = \"%s\" want \"%s\"", body, want)
			}
		})
	}
}

func TestForwardResponseStreamErrorWithUnknownDetails(t *testing.T) {
	const errorChunk = `{"error":{"code":8,"message":"quota exceeded"}}` + "\n"
	for _, tt := range []struct {
		name       string
		msgs       []string
		statusCode int
		want       string
	}{
		{name: "first", statusCode: http.StatusTooManyRequests, want: errorChunk},
		{name: "after a message", msgs: []string{"One"}, statusCode: http.StatusOK, want: `{"result":{"id":"One"}}` + "\n" + errorChunk},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
			req := httptest.NewRequest("GET", "/", nil)
			resp := httptest.NewRecorder()
			msgs := tt.msgs
			recv := func() (proto.Message, error) {
				if len(msgs) == 0 {
					return nil, quotaExceeded("example.Unknown").Err()
				}
				id := msgs[0]
				msgs = msgs[1:]
				return &pb.SimpleMessage{Id: id}, nil
			}

			runtime.ForwardResponseStream(ctx, runtime.NewServeMux(), &runtime.JSONPb{}, resp, req, recv)

			if resp.Code != tt.statusCode {
				t.Errorf("StatusCode %d want %d", resp.Code, tt.statusCode)
			}
			if got := resp.Body.String(); got != tt.want {
				t.Errorf("ForwardResponseStream() = %q want %q", got, tt.want)
			}
		})
	}
}

// nonFlushingResponseWriter hides the Flush method of the wrapped
// http.ResponseWriter and has no Unwrap method, so flushing it with
// http.ResponseController returns http.ErrNotSupported.
type nonFlushingResponseWriter struct {
	http.ResponseWriter
}

func TestForwardResponseStreamFlushNotSupported(t *testing.T) {
	var calls int
	recv := func() (proto.Message, error) {
		calls++
		switch calls {
		case 1:
			return &pb.SimpleMessage{Id: "One"}, nil
		case 2:
			return &pb.SimpleMessage{Id: "Two"}, nil
		default:
			return nil, io.EOF
		}
	}
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	marshaler := &runtime.JSONPb{}
	req := httptest.NewRequest("GET", "http://example.com/foo", nil)
	resp := httptest.NewRecorder()

	runtime.ForwardResponseStream(ctx, runtime.NewServeMux(), marshaler, nonFlushingResponseWriter{resp}, req, recv)

	if calls != 1 {
		t.Errorf("recv() called %d times, want 1", calls)
	}
	result, err := marshaler.Marshal(map[string]interface{}{"result": &pb.SimpleMessage{Id: "One"}})
	if err != nil {
		t.Fatalf("marshaler.Marshal() failed %v", err)
	}
	errChunk, err := marshaler.Marshal(map[string]proto.Message{
		"error": status.New(codes.Internal, "unexpected type of web server").Proto(),
	})
	if err != nil {
		t.Fatalf("marshaler.Marshal() failed %v", err)
	}
	delimiter := marshaler.Delimiter()
	want := string(result) + string(delimiter) + string(errChunk) + string(delimiter)
	if body := resp.Body.String(); body != want {
		t.Errorf("ForwardResponseStream() = %q want %q", body, want)
	}
}

// A custom marshaler implementation, that doesn't implement the delimited interface
type CustomMarshaler struct {
	m *runtime.JSONPb
}

func (c *CustomMarshaler) Marshal(v interface{}) ([]byte, error)      { return c.m.Marshal(v) }
func (c *CustomMarshaler) Unmarshal(data []byte, v interface{}) error { return c.m.Unmarshal(data, v) }
func (c *CustomMarshaler) NewDecoder(r io.Reader) runtime.Decoder     { return c.m.NewDecoder(r) }
func (c *CustomMarshaler) NewEncoder(w io.Writer) runtime.Encoder     { return c.m.NewEncoder(w) }
func (c *CustomMarshaler) ContentType(v interface{}) string           { return "Custom-Content-Type" }

// marshalerStreamContentType implements Marshaler, but with the addition of a custom StreamContentType.
type marshalerStreamContentType struct {
	runtime.Marshaler
	CustomStreamContentType string
}

func (m marshalerStreamContentType) StreamContentType(interface{}) string {
	return m.CustomStreamContentType
}

func TestForwardResponseStreamCustomMarshaler(t *testing.T) {
	type msg struct {
		pb  proto.Message
		err error
	}
	marshaler := &CustomMarshaler{&runtime.JSONPb{}}

	tests := []struct {
		name            string
		marshaler       runtime.Marshaler
		msgs            []msg
		statusCode      int
		wantContentType string
	}{{
		name:      "encoding",
		marshaler: marshaler,
		msgs: []msg{
			{&pb.SimpleMessage{Id: "One"}, nil},
			{&pb.SimpleMessage{Id: "Two"}, nil},
		},
		statusCode:      http.StatusOK,
		wantContentType: "Custom-Content-Type",
	}, {
		name:       "empty",
		marshaler:  marshaler,
		statusCode: http.StatusOK,
	}, {
		name:            "error",
		marshaler:       marshaler,
		msgs:            []msg{{nil, status.Errorf(codes.OutOfRange, "400")}},
		statusCode:      http.StatusBadRequest,
		wantContentType: "Custom-Content-Type",
	}, {
		name:      "stream_error",
		marshaler: marshaler,
		msgs: []msg{
			{&pb.SimpleMessage{Id: "One"}, nil},
			{nil, status.Errorf(codes.OutOfRange, "400")},
		},
		statusCode:      http.StatusOK,
		wantContentType: "Custom-Content-Type",
	}, {
		name: "stream_content_type",
		marshaler: marshalerStreamContentType{
			Marshaler:               marshaler,
			CustomStreamContentType: "Stream-Content-Type",
		},
		msgs: []msg{
			{&pb.SimpleMessage{Id: "One"}, nil},
		},
		statusCode:      http.StatusOK,
		wantContentType: "Stream-Content-Type",
	}}

	newTestRecv := func(t *testing.T, msgs []msg) func() (proto.Message, error) {
		var count int
		return func() (proto.Message, error) {
			if count == len(msgs) {
				return nil, io.EOF
			} else if count > len(msgs) {
				t.Errorf("recv() called %d times for %d messages", count, len(msgs))
			}
			count++
			msg := msgs[count-1]
			return msg.pb, msg.err
		}
	}
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recv := newTestRecv(t, tt.msgs)
			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			resp := httptest.NewRecorder()

			runtime.ForwardResponseStream(ctx, runtime.NewServeMux(), tt.marshaler, resp, req, recv)

			w := resp.Result()
			if w.StatusCode != tt.statusCode {
				t.Errorf("StatusCode %d want %d", w.StatusCode, tt.statusCode)
			}
			if h := w.Header.Get("Transfer-Encoding"); h != "chunked" {
				t.Errorf("ForwardResponseStream missing header chunked")
			}
			body, err := io.ReadAll(w.Body)
			if err != nil {
				t.Errorf("Failed to read response body with %v", err)
			}
			w.Body.Close()
			if w.Header.Get("Content-Type") != tt.wantContentType {
				t.Errorf("Content-Type %q want %q", w.Header.Get("Content-Type"), tt.wantContentType)
			}

			var want []byte
			for _, msg := range tt.msgs {
				if msg.err != nil {
					t.Skip("checking error encodings")
				}
				b, err := tt.marshaler.Marshal(map[string]proto.Message{"result": msg.pb})
				if err != nil {
					t.Errorf("marshaler.Marshal() failed %v", err)
				}
				want = append(want, b...)
				want = append(want, "\n"...)
			}

			if string(body) != string(want) {
				t.Errorf("ForwardResponseStream() = \"%s\" want \"%s\"", body, want)
			}
		})
	}
}

// delimitedStreamMarshaler implements Marshaler, but with the addition of a
// custom Delimiter and StreamContentType.
type delimitedStreamMarshaler struct {
	runtime.Marshaler
}

func (delimitedStreamMarshaler) Delimiter() []byte                    { return []byte("|") }
func (delimitedStreamMarshaler) StreamContentType(interface{}) string { return "Stream-Content-Type" }

func TestForwardResponseStreamFirstErrorContentType(t *testing.T) {
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	marshaler := delimitedStreamMarshaler{&runtime.JSONPb{}}
	st := status.New(codes.InvalidArgument, "invalid")
	recv := func() (proto.Message, error) { return nil, st.Err() }
	req := httptest.NewRequest("GET", "/", nil)
	resp := httptest.NewRecorder()

	runtime.ForwardResponseStream(ctx, runtime.NewServeMux(), marshaler, resp, req, recv)

	res := resp.Result()
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("StatusCode %d want %d", res.StatusCode, http.StatusBadRequest)
	}
	if got := res.Header.Get("Content-Type"); got != "Stream-Content-Type" {
		t.Errorf("Content-Type %q want Stream-Content-Type", got)
	}
	chunk, err := marshaler.Marshal(map[string]proto.Message{"error": st.Proto()})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := resp.Body.String(), string(chunk)+string(marshaler.Delimiter()); got != want {
		t.Errorf("ForwardResponseStream() = %q want %q", got, want)
	}
}

func TestForwardResponseStreamHTTPBodyMarshaler(t *testing.T) {
	tests := []struct {
		name            string
		marshaler       runtime.Marshaler
		msgs            []proto.Message
		wantContentType string
		wantBody        string
	}{{
		name:            "wrapped_delimited_stream_content_type",
		marshaler:       &runtime.HTTPBodyMarshaler{Marshaler: delimitedStreamMarshaler{&runtime.JSONPb{}}},
		msgs:            []proto.Message{&pb.SimpleMessage{Id: "One"}, &pb.SimpleMessage{Id: "Two"}},
		wantContentType: "Stream-Content-Type",
		wantBody:        `{"result":{"id":"One"}}|{"result":{"id":"Two"}}|`,
	}, {
		name:            "wrapped_plain",
		marshaler:       &runtime.HTTPBodyMarshaler{Marshaler: &CustomMarshaler{&runtime.JSONPb{}}},
		msgs:            []proto.Message{&pb.SimpleMessage{Id: "One"}, &pb.SimpleMessage{Id: "Two"}},
		wantContentType: "Custom-Content-Type",
		wantBody:        "{\"result\":{\"id\":\"One\"}}\n{\"result\":{\"id\":\"Two\"}}\n",
	}, {
		name:            "http_body",
		marshaler:       &runtime.HTTPBodyMarshaler{Marshaler: delimitedStreamMarshaler{&runtime.JSONPb{}}},
		msgs:            []proto.Message{&httpbody.HttpBody{ContentType: "text/csv", Data: []byte("a,b")}},
		wantContentType: "text/csv",
		wantBody:        "a,b|",
	}, {
		name:      "response_body_http_body",
		marshaler: &runtime.HTTPBodyMarshaler{Marshaler: delimitedStreamMarshaler{&runtime.JSONPb{}}},
		msgs: []proto.Message{
			fakeHTTPBodyResponseWrapper{Message: &pb.SimpleMessage{Id: "One"}, body: &httpbody.HttpBody{ContentType: "text/csv", Data: []byte("a,b")}},
			fakeHTTPBodyResponseWrapper{Message: &pb.SimpleMessage{Id: "Two"}, body: &httpbody.HttpBody{ContentType: "text/csv", Data: []byte("c,d")}},
		},
		wantContentType: "text/csv",
		wantBody:        "a,b|c,d|",
	}}

	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := tt.msgs
			recv := func() (proto.Message, error) {
				if len(msgs) == 0 {
					return nil, io.EOF
				}
				msg := msgs[0]
				msgs = msgs[1:]
				return msg, nil
			}
			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			resp := httptest.NewRecorder()

			runtime.ForwardResponseStream(ctx, runtime.NewServeMux(), tt.marshaler, resp, req, recv)

			if got := resp.Header().Get("Content-Type"); got != tt.wantContentType {
				t.Errorf("Content-Type %q want %q", got, tt.wantContentType)
			}
			if got := resp.Body.String(); got != tt.wantBody {
				t.Errorf("ForwardResponseStream() = %q want %q", got, tt.wantBody)
			}
		})
	}
}

func TestForwardResponseMessage(t *testing.T) {
	msg := &pb.SimpleMessage{Id: "One"}
	tests := []struct {
		name              string
		marshaler         runtime.Marshaler
		contentType       string
		frw               runtime.ForwardResponseRewriter
		getWantedResponse func(msg any) ([]byte, error)
	}{{
		name:        "standard marshaler",
		marshaler:   &runtime.JSONPb{},
		contentType: "application/json",
	}, {
		name:        "httpbody marshaler",
		marshaler:   &runtime.HTTPBodyMarshaler{&runtime.JSONPb{}},
		contentType: "application/json",
	}, {
		name:        "custom marshaler",
		marshaler:   &CustomMarshaler{&runtime.JSONPb{}},
		contentType: "Custom-Content-Type",
	}, {
		name:        "custom forward response rewriter",
		marshaler:   &runtime.JSONPb{},
		contentType: "application/json",
		frw: func(ctx context.Context, response proto.Message) (any, error) {
			return map[string]any{
				"ok":   true,
				"data": response,
			}, nil
		},
		getWantedResponse: func(msg any) ([]byte, error) {
			return new(runtime.JSONPb).Marshal(map[string]any{"ok": true, "data": msg})
		},
	}}

	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			resp := httptest.NewRecorder()

			opts := []runtime.ServeMuxOption{}
			if tt.frw != nil {
				opts = append(opts, runtime.WithForwardResponseRewriter(tt.frw))
			}

			runtime.ForwardResponseMessage(ctx, runtime.NewServeMux(opts...), tt.marshaler, resp, req, msg)

			w := resp.Result()
			if w.StatusCode != http.StatusOK {
				t.Errorf("StatusCode %d want %d", w.StatusCode, http.StatusOK)
			}
			if h := w.Header.Get("Content-Type"); h != tt.contentType {
				t.Errorf("Content-Type %v want %v", h, tt.contentType)
			}
			body, err := io.ReadAll(w.Body)
			if err != nil {
				t.Errorf("Failed to read response body with %v", err)
			}
			w.Body.Close()

			if tt.getWantedResponse == nil {
				tt.getWantedResponse = tt.marshaler.Marshal
			}
			want, err := tt.getWantedResponse(msg)
			if err != nil {
				t.Errorf("marshaler.Marshal() failed %v", err)
			}

			if string(body) != string(want) {
				t.Errorf("ForwardResponseMessage() = \"%s\" want \"%s\"", body, want)
			}
		})
	}
}

func TestForwardResponseMessageContentType(t *testing.T) {
	t.Parallel()

	pdfBytes := []byte("%PDF-1.7\n")
	csvBytes := []byte("id,name\n1,alice\n")

	tests := []struct {
		name            string
		resp            proto.Message
		marshaler       runtime.Marshaler
		frw             runtime.ForwardResponseRewriter
		fwdOpts         []func(context.Context, http.ResponseWriter, proto.Message) error
		wantStatus      int
		wantContentType string
		wantHasCT       bool
		wantBody        []byte
	}{
		{
			name:      "rewriter returns HttpBody updates Content-Type",
			resp:      &pb.SimpleMessage{Id: "report"},
			marshaler: &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}},
			frw: func(_ context.Context, _ proto.Message) (any, error) {
				return &httpbody.HttpBody{
					ContentType: "application/pdf",
					Data:        pdfBytes,
				}, nil
			},
			wantStatus:      http.StatusOK,
			wantContentType: "application/pdf",
			wantHasCT:       true,
			wantBody:        pdfBytes,
		},
		{
			name: "responseBody returning HttpBody updates Content-Type",
			resp: fakeHTTPBodyResponseWrapper{
				Message: &pb.SimpleMessage{Id: "export"},
				body: &httpbody.HttpBody{
					ContentType: "text/csv",
					Data:        csvBytes,
				},
			},
			marshaler:       &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}},
			wantStatus:      http.StatusOK,
			wantContentType: "text/csv",
			wantHasCT:       true,
			wantBody:        csvBytes,
		},
		{
			name: "responseBody returning HttpBody with option calling WriteHeader",
			resp: fakeHTTPBodyResponseWrapper{
				Message: &pb.SimpleMessage{Id: "export"},
				body: &httpbody.HttpBody{
					ContentType: "text/csv",
					Data:        csvBytes,
				},
			},
			marshaler: &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}},
			fwdOpts: []func(context.Context, http.ResponseWriter, proto.Message) error{
				func(_ context.Context, w http.ResponseWriter, _ proto.Message) error {
					w.WriteHeader(http.StatusCreated)
					return nil
				},
			},
			wantStatus:      http.StatusCreated,
			wantContentType: "text/csv",
			wantHasCT:       true,
			wantBody:        csvBytes,
		},
		{
			name:      "ForwardResponseOption Content-Type override preserved over rewriter",
			resp:      &pb.SimpleMessage{Id: "report"},
			marshaler: &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}},
			frw: func(_ context.Context, _ proto.Message) (any, error) {
				return &httpbody.HttpBody{
					ContentType: "application/pdf",
					Data:        pdfBytes,
				}, nil
			},
			fwdOpts: []func(context.Context, http.ResponseWriter, proto.Message) error{
				func(_ context.Context, w http.ResponseWriter, _ proto.Message) error {
					w.Header().Set("Content-Type", "application/vnd.custom+pdf")
					return nil
				},
			},
			wantStatus:      http.StatusOK,
			wantContentType: "application/vnd.custom+pdf",
			wantHasCT:       true,
			wantBody:        pdfBytes,
		},
		{
			name:      "ForwardResponseOption suppressing Content-Type stays suppressed",
			resp:      &pb.SimpleMessage{Id: "report"},
			marshaler: &runtime.HTTPBodyMarshaler{Marshaler: &runtime.JSONPb{}},
			frw: func(_ context.Context, _ proto.Message) (any, error) {
				return &httpbody.HttpBody{
					ContentType: "application/pdf",
					Data:        pdfBytes,
				}, nil
			},
			fwdOpts: []func(context.Context, http.ResponseWriter, proto.Message) error{
				func(_ context.Context, w http.ResponseWriter, _ proto.Message) error {
					w.Header()["Content-Type"] = nil
					return nil
				},
			},
			wantStatus: http.StatusOK,
			wantHasCT:  false,
			wantBody:   pdfBytes,
		},
	}

	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "http://example.com/foo", nil)
			rec := httptest.NewRecorder()

			var muxOpts []runtime.ServeMuxOption
			if tt.frw != nil {
				muxOpts = append(muxOpts, runtime.WithForwardResponseRewriter(tt.frw))
			}

			runtime.ForwardResponseMessage(ctx, runtime.NewServeMux(muxOpts...), tt.marshaler, rec, req, tt.resp, tt.fwdOpts...)

			w := rec.Result()
			defer w.Body.Close()

			if w.StatusCode != tt.wantStatus {
				t.Errorf("StatusCode = %d, want %d", w.StatusCode, tt.wantStatus)
			}
			gotCT := rec.Header().Values("Content-Type")
			if tt.wantHasCT {
				if len(gotCT) != 1 || gotCT[0] != tt.wantContentType {
					t.Errorf("Content-Type = %v, want [%q]", gotCT, tt.wantContentType)
				}
			} else if len(gotCT) != 0 {
				t.Errorf("Content-Type = %v, want header suppressed", gotCT)
			}

			body, err := io.ReadAll(w.Body)
			if err != nil {
				t.Fatalf("io.ReadAll() failed: %v", err)
			}
			if string(body) != string(tt.wantBody) {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestOutgoingHeaderMatcher(t *testing.T) {
	t.Parallel()
	msg := &pb.SimpleMessage{Id: "foo"}
	for _, tc := range []struct {
		name    string
		md      runtime.ServerMetadata
		headers http.Header
		matcher runtime.HeaderMatcherFunc
	}{
		{
			name: "default matcher",
			md: runtime.ServerMetadata{
				HeaderMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			headers: http.Header{
				"Content-Type":      []string{"application/json"},
				"Grpc-Metadata-Foo": []string{"bar"},
				"Grpc-Metadata-Baz": []string{"qux"},
			},
		},
		{
			name: "custom matcher",
			md: runtime.ServerMetadata{
				HeaderMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			headers: http.Header{
				"Content-Type": []string{"application/json"},
				"Custom-Foo":   []string{"bar"},
			},
			matcher: func(key string) (string, bool) {
				switch key {
				case "foo":
					return "custom-foo", true
				default:
					return "", false
				}
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := runtime.NewServerMetadataContext(context.Background(), tc.md)

			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			resp := httptest.NewRecorder()

			mux := runtime.NewServeMux(
				runtime.WithOutgoingHeaderMatcher(tc.matcher),
			)
			runtime.ForwardResponseMessage(ctx, mux, &runtime.JSONPb{}, resp, req, msg)

			w := resp.Result()
			defer w.Body.Close()
			if w.StatusCode != http.StatusOK {
				t.Fatalf("StatusCode %d want %d", w.StatusCode, http.StatusOK)
			}

			if !reflect.DeepEqual(w.Header, tc.headers) {
				t.Fatalf("Header %v want %v", w.Header, tc.headers)
			}
		})
	}
}

func TestOutgoingHeaderMatcherWithContentLength(t *testing.T) {
	t.Parallel()
	msg := &pb.SimpleMessage{Id: "foo"}
	for _, tc := range []struct {
		name    string
		md      runtime.ServerMetadata
		headers http.Header
		matcher runtime.HeaderMatcherFunc
	}{
		{
			name: "default matcher",
			md: runtime.ServerMetadata{
				HeaderMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			headers: http.Header{
				"Content-Length":    []string{"12"},
				"Content-Type":      []string{"application/json"},
				"Grpc-Metadata-Foo": []string{"bar"},
				"Grpc-Metadata-Baz": []string{"qux"},
			},
		},
		{
			name: "custom matcher",
			md: runtime.ServerMetadata{
				HeaderMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			headers: http.Header{
				"Content-Length": []string{"12"},
				"Content-Type":   []string{"application/json"},
				"Custom-Foo":     []string{"bar"},
			},
			matcher: func(key string) (string, bool) {
				switch key {
				case "foo":
					return "custom-foo", true
				default:
					return "", false
				}
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := runtime.NewServerMetadataContext(context.Background(), tc.md)

			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			resp := httptest.NewRecorder()

			mux := runtime.NewServeMux(
				runtime.WithOutgoingHeaderMatcher(tc.matcher),
				runtime.WithWriteContentLength(),
			)
			runtime.ForwardResponseMessage(ctx, mux, &runtime.JSONPb{}, resp, req, msg)

			w := resp.Result()
			defer w.Body.Close()
			if w.StatusCode != http.StatusOK {
				t.Fatalf("StatusCode %d want %d", w.StatusCode, http.StatusOK)
			}

			if !reflect.DeepEqual(w.Header, tc.headers) {
				t.Fatalf("Header %v want %v", w.Header, tc.headers)
			}
		})
	}
}

func TestForwardResponseTrailerNegotiation(t *testing.T) {
	t.Parallel()
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{
		TrailerMD: metadata.Pairs("foo", "bar"),
	})
	mux := runtime.NewServeMux()
	for _, tc := range []struct {
		name string
		te   []string
		want string
	}{
		{"second field line", []string{"gzip", "Trailers"}, "bar"},
		{"mixed list", []string{"gzip,\tTRAILERS , deflate"}, "bar"},
		{"different coding", []string{"x-trailers"}, ""},
		{"parameter value", []string{"gzip;name=trailers"}, ""},
		{"quoted commas", []string{`gzip;name="a,trailers,b"`}, ""},
		{"after escaped quote", []string{`gzip;name="a\",b", trailers`}, "bar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, value := range tc.te {
				req.Header.Add("TE", value)
			}
			rec := httptest.NewRecorder()
			runtime.ForwardResponseMessage(ctx, mux, &runtime.JSONPb{}, rec, req, &pb.SimpleMessage{})
			res := rec.Result()
			defer res.Body.Close()
			if got := res.Trailer.Get("Grpc-Trailer-Foo"); got != tc.want {
				t.Errorf("TE %q: got trailer %q, want %q", tc.te, got, tc.want)
			}
		})
	}
}

func TestOutgoingTrailerMatcher(t *testing.T) {
	t.Parallel()
	msg := &pb.SimpleMessage{Id: "foo"}
	for _, tc := range []struct {
		name    string
		md      runtime.ServerMetadata
		caller  http.Header
		headers http.Header
		trailer http.Header
		matcher runtime.HeaderMatcherFunc
	}{
		{
			name: "default matcher, caller accepts",
			md: runtime.ServerMetadata{
				TrailerMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			caller: http.Header{
				"Te": []string{"trailers"},
			},
			headers: http.Header{
				"Transfer-Encoding": []string{"chunked"},
				"Content-Type":      []string{"application/json"},
				"Trailer":           []string{"Grpc-Trailer-Baz", "Grpc-Trailer-Foo"},
			},
			trailer: http.Header{
				"Grpc-Trailer-Foo": []string{"bar"},
				"Grpc-Trailer-Baz": []string{"qux"},
			},
		},
		{
			name: "default matcher, caller rejects",
			md: runtime.ServerMetadata{
				TrailerMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			headers: http.Header{
				"Content-Length": []string{"12"},
				"Content-Type":   []string{"application/json"},
			},
		},
		{
			name: "custom matcher",
			md: runtime.ServerMetadata{
				TrailerMD: metadata.Pairs(
					"foo", "bar",
					"baz", "qux",
				),
			},
			caller: http.Header{
				"Te": []string{"trailers"},
			},
			headers: http.Header{
				"Transfer-Encoding": []string{"chunked"},
				"Content-Type":      []string{"application/json"},
				"Trailer":           []string{"Custom-Trailer-Foo"},
			},
			trailer: http.Header{
				"Custom-Trailer-Foo": []string{"bar"},
			},
			matcher: func(key string) (string, bool) {
				switch key {
				case "foo":
					return "custom-trailer-foo", true
				default:
					return "", false
				}
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := runtime.NewServerMetadataContext(context.Background(), tc.md)

			req := httptest.NewRequest("GET", "http://example.com/foo", nil)
			req.Header = tc.caller
			resp := httptest.NewRecorder()

			mux := runtime.NewServeMux(
				runtime.WithOutgoingTrailerMatcher(tc.matcher),
				runtime.WithWriteContentLength(),
			)
			runtime.ForwardResponseMessage(ctx, mux, &runtime.JSONPb{}, resp, req, msg)

			w := resp.Result()
			_, _ = io.Copy(io.Discard, w.Body)
			defer w.Body.Close()
			if w.StatusCode != http.StatusOK {
				t.Fatalf("StatusCode %d want %d", w.StatusCode, http.StatusOK)
			}

			// Sort to the trailer headers to ensure the test is deterministic
			sort.Strings(w.Header["Trailer"])

			if !reflect.DeepEqual(w.Header, tc.headers) {
				t.Fatalf("Header %v want %v", w.Header, tc.headers)
			}

			if !reflect.DeepEqual(w.Trailer, tc.trailer) {
				t.Fatalf("Trailer %v want %v", w.Trailer, tc.trailer)
			}
		})
	}
}

// BenchmarkForwardResponseMessage measures the unary response path: the server metadata a
// backend returns is turned into response headers, the message is marshalled and written.
//
// The withMetadata arm is the one that matters for the outgoing header matcher, which runs once
// per metadata entry.
func BenchmarkForwardResponseMessage(b *testing.B) {
	mux := runtime.NewServeMux()
	marshaler := &runtime.JSONPb{}
	req := httptest.NewRequest(http.MethodPost, "/v1/echo", nil)
	msg := &pb.SimpleMessage{Id: "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7"}

	plain := context.Background()
	withMetadata := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{
		HeaderMD: metadata.Pairs(
			"x-request-id", "req-0123456789abcdef",
			"x-trace-id", "4bf92f3577b34da6a3ce929d0e0e4736",
			"x-tenant", "acme",
		),
	})

	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"plain", plain},
		{"withMetadata", withMetadata},
	} {
		b.Run(tc.name, func(b *testing.B) {
			rec := httptest.NewRecorder()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				runtime.ForwardResponseMessage(tc.ctx, mux, marshaler, rec, req, msg)
			}
		})
	}
}

func TestForwardResponseBinaryMetadata(t *testing.T) {
	// grpc-go hands the gateway "-bin" metadata already base64 decoded, so these
	// are arbitrary bytes, several of which cannot appear in an HTTP header.
	binary := "\x00\x01\r\n\xff"
	encoded := base64.StdEncoding.EncodeToString([]byte(binary))
	md := metadata.Pairs("x-token-bin", binary, "x-token-bin", "second", "x-text", "plain")
	// A hand built metadata.MD, unlike metadata.Pairs, keeps the key's case.
	md["X-Upper-Bin"] = []string{binary}

	mux := runtime.NewServeMux(runtime.WithBinaryMetadataEncoding())
	renamingMux := runtime.NewServeMux(
		runtime.WithBinaryMetadataEncoding(),
		runtime.WithOutgoingHeaderMatcher(func(key string) (string, bool) { return "H-" + key + "-renamed", true }),
		runtime.WithOutgoingTrailerMatcher(func(key string) (string, bool) { return "T-" + key + "-renamed", true }),
	)

	for _, tc := range []struct {
		name          string
		mux           *runtime.ServeMux
		headerPrefix  string
		trailerPrefix string
		suffix        string
	}{
		{name: "default matchers", mux: mux, headerPrefix: "Grpc-Metadata-", trailerPrefix: "Grpc-Trailer-"},
		{name: "matchers that rename the key", mux: renamingMux, headerPrefix: "H-", trailerPrefix: "T-", suffix: "-Renamed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := runtime.NewServerMetadataContext(r.Context(), runtime.ServerMetadata{HeaderMD: md, TrailerMD: md})
				runtime.ForwardResponseMessage(ctx, tc.mux, &runtime.JSONPb{}, w, r, &pb.SimpleMessage{Id: "foo"})
			}))
			defer srv.Close()

			req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatalf("http.NewRequest failed: %v", err)
			}
			req.Header.Set("TE", "trailers")

			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()
			// Trailers are only populated once the body has been read.
			if _, err := io.ReadAll(resp.Body); err != nil {
				t.Fatalf("reading response failed: %v", err)
			}

			for _, got := range []struct {
				kind   string
				header http.Header
				prefix string
			}{
				{kind: "header", header: resp.Header, prefix: tc.headerPrefix},
				{kind: "trailer", header: resp.Trailer, prefix: tc.trailerPrefix},
			} {
				binKey := http.CanonicalHeaderKey(got.prefix + "x-token-bin" + tc.suffix)
				if want := []string{encoded, base64.StdEncoding.EncodeToString([]byte("second"))}; !reflect.DeepEqual(got.header[binKey], want) {
					t.Errorf("%s %s = %q, want %q", got.kind, binKey, got.header[binKey], want)
				}
				upperKey := http.CanonicalHeaderKey(got.prefix + "x-upper-bin" + tc.suffix)
				if want := []string{encoded}; !reflect.DeepEqual(got.header[upperKey], want) {
					t.Errorf("%s %s = %q, want %q", got.kind, upperKey, got.header[upperKey], want)
				}
				textKey := http.CanonicalHeaderKey(got.prefix + "x-text" + tc.suffix)
				if want := []string{"plain"}; !reflect.DeepEqual(got.header[textKey], want) {
					t.Errorf("%s %s = %q, want %q", got.kind, textKey, got.header[textKey], want)
				}
			}
		})
	}
}

func TestForwardResponseBinaryMetadataNotEncodedByDefault(t *testing.T) {
	md := metadata.Pairs("x-token-bin", "printable")
	ctx := runtime.NewServerMetadataContext(t.Context(), runtime.ServerMetadata{HeaderMD: md, TrailerMD: md})
	req := httptest.NewRequest(http.MethodGet, "http://example.com/foo", nil)
	req.Header.Set("TE", "trailers")
	rec := httptest.NewRecorder()

	runtime.ForwardResponseMessage(ctx, runtime.NewServeMux(), &runtime.JSONPb{}, rec, req, &pb.SimpleMessage{Id: "foo"})

	if got := rec.Result().Header.Get("Grpc-Metadata-X-Token-Bin"); got != "printable" {
		t.Errorf("Grpc-Metadata-X-Token-Bin = %q, want %q", got, "printable")
	}
	if got := rec.Result().Trailer.Get("Grpc-Trailer-X-Token-Bin"); got != "printable" {
		t.Errorf("Grpc-Trailer-X-Token-Bin = %q, want %q", got, "printable")
	}
}

func TestForwardResponseErrorKeepsSingleServerMetadataHeaders(t *testing.T) {
	t.Parallel()
	failOption := func(context.Context, http.ResponseWriter, proto.Message) error {
		return errors.New("forward response option failed")
	}
	want := []string{"bar", "baz"}
	for _, tc := range []struct {
		name    string
		forward func(ctx context.Context, mux *runtime.ServeMux, w http.ResponseWriter, req *http.Request)
	}{
		{
			name: "message",
			forward: func(ctx context.Context, mux *runtime.ServeMux, w http.ResponseWriter, req *http.Request) {
				runtime.ForwardResponseMessage(ctx, mux, &runtime.JSONPb{}, w, req, &pb.SimpleMessage{Id: "foo"}, failOption)
			},
		},
		{
			name: "stream",
			forward: func(ctx context.Context, mux *runtime.ServeMux, w http.ResponseWriter, req *http.Request) {
				recv := func() (proto.Message, error) { return nil, io.EOF }
				runtime.ForwardResponseStream(ctx, mux, &runtime.JSONPb{}, w, req, recv, failOption)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := runtime.NewServerMetadataContext(t.Context(), runtime.ServerMetadata{
				HeaderMD: metadata.Pairs("foo", "bar", "foo", "baz"),
			})
			req := httptest.NewRequest(http.MethodGet, "http://example.com/foo", nil)
			rec := httptest.NewRecorder()

			tc.forward(ctx, runtime.NewServeMux(), rec, req)

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("StatusCode = %d, want %d", rec.Code, http.StatusInternalServerError)
			}
			if got := rec.Result().Header.Values("Grpc-Metadata-Foo"); !reflect.DeepEqual(got, want) {
				t.Errorf("Grpc-Metadata-Foo = %q, want %q", got, want)
			}
		})
	}
}
