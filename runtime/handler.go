package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"

	"google.golang.org/genproto/googleapis/api/httpbody"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/grpclog"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ForwardResponseStream forwards the stream from gRPC server to REST client.
func ForwardResponseStream(ctx context.Context, mux *ServeMux, marshaler Marshaler, w http.ResponseWriter, req *http.Request, recv func() (proto.Message, error), opts ...func(context.Context, http.ResponseWriter, proto.Message) error) {
	rc := http.NewResponseController(w)
	md, ok := ServerMetadataFromContext(ctx)
	if !ok {
		grpclog.Error("Failed to extract ServerMetadata from context")
		http.Error(w, "unexpected error", http.StatusInternalServerError)
		return
	}
	handleForwardResponseServerMetadata(w, mux, md)

	if !mux.disableChunkedEncoding {
		w.Header().Set("Transfer-Encoding", "chunked")
	}
	if err := handleForwardResponseOptions(ctx, w, nil, opts); err != nil {
		HTTPError(ctx, mux, marshaler, w, req, err)
		return
	}

	var wroteHeader bool
	keepAlive := func() {
		if !wroteHeader {
			w.Header().Set("Content-Type", eventStreamContentType)
			wroteHeader = true
		}
		// If the client is gone the context is canceled, and recv returns.
		if _, err := io.WriteString(w, eventStreamComment); err != nil {
			grpclog.Errorf("Failed to send keep-alive comment: %v", err)
			return
		}
		if err := rc.Flush(); err != nil {
			grpclog.Errorf("Failed to flush keep-alive comment: %v", err)
		}
	}

	next := recv
	// events is set if the messages are sent as server-sent events.
	var events *eventMarshaler
	if mux.serverSentEvents != nil && acceptsServerSentEvents(req) {
		events = &eventMarshaler{marshaler}
		marshaler = events
		if interval := mux.serverSentEvents.KeepAlive; interval > 0 {
			next = func() (proto.Message, error) {
				return recvWithKeepAlive(recv, interval, keepAlive)
			}
		}
	}
	delimiter := streamDelimiter(marshaler)

	for first := true; ; first = false {
		resp, err := next()
		if errors.Is(err, io.EOF) {
			if events != nil && !wroteHeader {
				// EventSource connects again when a stream ends, unless the
				// status is 204.
				w.Header().Del("Transfer-Encoding")
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		if err != nil {
			handleForwardResponseStreamError(ctx, wroteHeader, marshaler, w, req, mux, err, delimiter)
			return
		}
		if err := handleForwardResponseOptions(ctx, w, resp, opts); err != nil {
			handleForwardResponseStreamError(ctx, wroteHeader, marshaler, w, req, mux, err, delimiter)
			return
		}

		respRw, err := mux.forwardResponseRewriter(ctx, resp)
		if err != nil {
			grpclog.Errorf("Rewrite error: %v", err)
			handleForwardResponseStreamError(ctx, wroteHeader, marshaler, w, req, mux, err, delimiter)
			return
		}

		var body any = respRw
		if rb, ok := respRw.(responseBody); ok {
			body = rb.XXX_ResponseBody()
		}

		httpBody, isHTTPBody := body.(*httpbody.HttpBody)
		if first && isHTTPBody && events != nil {
			// The bytes are sent as they are. They may be events already.
			marshaler, events, next = events.Marshaler, nil, recv
			delimiter = streamDelimiter(marshaler)
		}

		if !wroteHeader {
			w.Header().Set("Content-Type", streamContentType(marshaler, body))
		}

		var buf []byte
		switch {
		case respRw == nil:
			buf, err = marshaler.Marshal(errorChunk(status.New(codes.Internal, "empty response")))
		case isHTTPBody:
			buf = httpBody.GetData()
		case events != nil:
			buf, err = events.marshalEvent(mux.serverSentEvents.event(ctx, resp), map[string]interface{}{"result": body})
		default:
			buf, err = marshaler.Marshal(map[string]interface{}{"result": body})
		}

		if err != nil {
			grpclog.Errorf("Failed to marshal response chunk: %v", err)
			handleForwardResponseStreamError(ctx, wroteHeader, marshaler, w, req, mux, err, delimiter)
			return
		}
		if _, err := w.Write(buf); err != nil {
			grpclog.Errorf("Failed to send response chunk: %v", err)
			return
		}
		wroteHeader = true
		if _, err := w.Write(delimiter); err != nil {
			grpclog.Errorf("Failed to send delimiter chunk: %v", err)
			return
		}
		err = rc.Flush()
		if err != nil {
			if errors.Is(err, http.ErrNotSupported) {
				grpclog.Errorf("Flush not supported in %T", w)
				handleForwardResponseStreamError(ctx, wroteHeader, marshaler, w, req, mux, status.Error(codes.Internal, "unexpected type of web server"), delimiter)
				return
			}
			grpclog.Errorf("Failed to flush response to client: %v", err)
			return
		}
	}
}

func handleForwardResponseServerMetadata(w http.ResponseWriter, mux *ServeMux, md ServerMetadata) {
	for k, vs := range md.HeaderMD {
		if h, ok := mux.outgoingHeaderMatcher(k); ok {
			for _, v := range vs {
				w.Header().Add(h, v)
			}
		}
	}
}

func handleForwardResponseTrailerHeader(w http.ResponseWriter, mux *ServeMux, md ServerMetadata) {
	for k := range md.TrailerMD {
		if h, ok := mux.outgoingTrailerMatcher(k); ok {
			w.Header().Add("Trailer", textproto.CanonicalMIMEHeaderKey(h))
		}
	}
}

func handleForwardResponseTrailer(w http.ResponseWriter, mux *ServeMux, md ServerMetadata) {
	for k, vs := range md.TrailerMD {
		if h, ok := mux.outgoingTrailerMatcher(k); ok {
			for _, v := range vs {
				w.Header().Add(h, v)
			}
		}
	}
}

// responseBody interface contains method for getting field for marshaling to the response body
// this method is generated for response struct from the value of `response_body` in the `google.api.HttpRule`
type responseBody interface {
	XXX_ResponseBody() interface{}
}

// ForwardResponseMessage forwards the message "resp" from gRPC server to REST client.
func ForwardResponseMessage(ctx context.Context, mux *ServeMux, marshaler Marshaler, w http.ResponseWriter, req *http.Request, resp proto.Message, opts ...func(context.Context, http.ResponseWriter, proto.Message) error) {
	md, ok := ServerMetadataFromContext(ctx)
	if ok {
		handleForwardResponseServerMetadata(w, mux, md)
	}

	// RFC 7230 https://tools.ietf.org/html/rfc7230#section-4.1.2
	// Unless the request includes a TE header field indicating "trailers"
	// is acceptable, as described in Section 4.3, a server SHOULD NOT
	// generate trailer fields that it believes are necessary for the user
	// agent to receive.
	doForwardTrailers := requestAcceptsTrailers(req)

	if ok && doForwardTrailers {
		handleForwardResponseTrailerHeader(w, mux, md)
		w.Header().Set("Transfer-Encoding", "chunked")
	}

	var initialBody any = resp
	if rb, ok := resp.(responseBody); ok {
		initialBody = rb.XXX_ResponseBody()
	}
	contentType := marshaler.ContentType(initialBody)
	w.Header().Set("Content-Type", contentType)

	if err := handleForwardResponseOptions(ctx, w, resp, opts); err != nil {
		HTTPError(ctx, mux, marshaler, w, req, err)
		return
	}
	respRw, err := mux.forwardResponseRewriter(ctx, resp)
	if err != nil {
		grpclog.Errorf("Rewrite error: %v", err)
		HTTPError(ctx, mux, marshaler, w, req, err)
		return
	}
	var body any = respRw
	if rb, ok := respRw.(responseBody); ok {
		body = rb.XXX_ResponseBody()
	}
	if vals := w.Header()["Content-Type"]; len(vals) == 1 && vals[0] == contentType {
		if bodyContentType := marshaler.ContentType(body); bodyContentType != contentType {
			w.Header().Set("Content-Type", bodyContentType)
		}
	}
	buf, err := marshaler.Marshal(body)
	if err != nil {
		grpclog.Errorf("Marshal error: %v", err)
		HTTPError(ctx, mux, marshaler, w, req, err)
		return
	}

	if !doForwardTrailers && mux.writeContentLength {
		w.Header().Set("Content-Length", strconv.Itoa(len(buf)))
	}

	if _, err = w.Write(buf); err != nil && !errors.Is(err, http.ErrBodyNotAllowed) {
		grpclog.Errorf("Failed to write response: %v", err)
	}

	if ok && doForwardTrailers {
		handleForwardResponseTrailer(w, mux, md)
	}
}

func requestAcceptsTrailers(req *http.Request) bool {
	// RFC 9110 section 10.1.4: "trailers" must be a complete TE list member.
	// A transfer coding's quoted parameters can themselves contain commas.
	for _, value := range req.Header.Values("Te") {
		start := 0
		quoted := false
		for i := 0; i <= len(value); i++ {
			if i == len(value) || (value[i] == ',' && !quoted) {
				if strings.EqualFold(textproto.TrimString(value[start:i]), "trailers") {
					return true
				}
				start = i + 1
				continue
			}
			switch value[i] {
			case '"':
				quoted = !quoted
			case '\\':
				if quoted {
					i++ // Skip the escaped byte.
				}
			}
		}
	}
	return false
}

func handleForwardResponseOptions(ctx context.Context, w http.ResponseWriter, resp proto.Message, opts []func(context.Context, http.ResponseWriter, proto.Message) error) error {
	if len(opts) == 0 {
		return nil
	}
	for _, opt := range opts {
		if err := opt(ctx, w, resp); err != nil {
			return fmt.Errorf("error handling ForwardResponseOptions: %w", err)
		}
	}
	return nil
}

func streamContentType(marshaler Marshaler, v any) string {
	if sct, ok := marshaler.(StreamContentType); ok {
		return sct.StreamContentType(v)
	}
	return marshaler.ContentType(v)
}

// streamDelimiter returns the delimiter of marshaler if it implements Delimited,
// otherwise a newline.
func streamDelimiter(marshaler Marshaler) []byte {
	if d, ok := marshaler.(Delimited); ok {
		return d.Delimiter()
	}
	return []byte("\n")
}

func handleForwardResponseStreamError(ctx context.Context, wroteHeader bool, marshaler Marshaler, w http.ResponseWriter, req *http.Request, mux *ServeMux, err error, delimiter []byte) {
	st := mux.streamErrorHandler(ctx, err)
	msg := errorChunk(st)
	if !wroteHeader {
		if events, ok := marshaler.(*eventMarshaler); ok {
			// Without a message this is an error response, not a stream of events.
			marshaler = events.Marshaler
			delimiter = streamDelimiter(marshaler)
		}
		w.Header().Set("Content-Type", streamContentType(marshaler, msg))
		w.WriteHeader(HTTPStatusFromCode(st.Code()))
	}
	buf, err := marshalStreamError(marshaler, st)
	if err != nil {
		grpclog.Errorf("Failed to marshal an error: %v", err)
		return
	}
	if _, err := w.Write(buf); err != nil {
		grpclog.Errorf("Failed to notify error to client: %v", err)
		return
	}
	if _, err := w.Write(delimiter); err != nil {
		grpclog.Errorf("Failed to send delimiter chunk: %v", err)
		return
	}
}

// marshalStreamError marshals the error chunk of st, without its details if they cannot be marshalled.
func marshalStreamError(marshaler Marshaler, st *status.Status) ([]byte, error) {
	buf, err := marshaler.Marshal(errorChunk(st))
	if err == nil {
		return buf, nil
	}
	grpclog.Errorf("Failed to marshal error %q: %v", st, err)
	return marshaler.Marshal(errorChunk(status.New(st.Code(), st.Message())))
}

func errorChunk(st *status.Status) map[string]proto.Message {
	return map[string]proto.Message{"error": st.Proto()}
}
