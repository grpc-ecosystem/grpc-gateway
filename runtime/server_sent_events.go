package runtime

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/proto"
)

const (
	eventStreamContentType = "text/event-stream"

	// eventStreamComment is ignored by clients, it only keeps the connection busy.
	eventStreamComment = ": keep-alive\n\n"
)

// ServerSentEvent has the optional fields of a server-sent event. The data of
// the event is always the message.
type ServerSentEvent struct {
	// ID is the ID of the event. A client that lost the connection sends the
	// last ID it received in the Last-Event-ID header when it connects again.
	// The gRPC server finds it in the metadata as grpcgateway-last-event-id, if
	// it only has printable ASCII characters, and can continue from there.
	ID string

	// Type is the type of the event. Clients use "message" if it is empty.
	Type string
}

// ServerSentEventsOptions configures WithServerSentEvents. The zero value is
// valid.
type ServerSentEventsOptions struct {
	// Event returns the ID and the type of the event for msg, a message from the
	// gRPC server. It is not called for errors and google.api.HttpBody messages.
	Event func(ctx context.Context, msg proto.Message) ServerSentEvent

	// KeepAlive is how long a stream can be idle until the client is sent a
	// comment, which it ignores. This prevents proxies from closing the
	// connection. The HTML standard recommends 15 seconds or so. No comments are
	// sent if it is 0. It must not be negative.
	//
	// There are no comments until the gRPC server has sent its header, which it
	// does with the first message unless it calls SendHeader. A comment before
	// the first message starts the response, as an event stream with the status
	// 200. That can't change afterwards, so an error is an event then.
	KeepAlive time.Duration
}

// WithServerSentEvents returns a ServeMuxOption that sends a stream as
// server-sent events if the client accepts text/event-stream, like the
// EventSource API of browsers does.
//
// The data of an event is what would be a line of the stream otherwise, for
// example {"result": ...} or {"error": ...}. It is encoded with the marshaler
// for the request, which has to produce text.
//
// The gRPC server can also write events itself, in google.api.HttpBody messages
// with the content type text/event-stream. Each message must consist of complete
// events.
//
// Other responses don't change: the ones of unary methods, errors before the
// first message, and google.api.HttpBody streams with another content type.
//
// EventSource connects again when a stream ends, which calls the method again.
// The status of a stream that ends without a message is 204 No Content, which
// tells EventSource to stop.
//
// The Cache-Control header of these responses is no-cache, unless something else
// has set it, for example a forward response option.
func WithServerSentEvents(opts ServerSentEventsOptions) ServeMuxOption {
	if opts.KeepAlive < 0 {
		panic(fmt.Sprintf("runtime: invalid keep-alive interval %v; must not be negative", opts.KeepAlive))
	}
	return func(mux *ServeMux) {
		mux.serverSentEvents = &opts
	}
}

// event returns the ID and the type of the event for msg.
func (o *ServerSentEventsOptions) event(ctx context.Context, msg proto.Message) ServerSentEvent {
	if o.Event == nil {
		return ServerSentEvent{}
	}
	// With response_body, msg is a generated type that wraps the message.
	return o.Event(ctx, msg.ProtoReflect().Interface())
}

// acceptsServerSentEvents reports whether the Accept header of req has
// text/event-stream, with a weight other than 0.
func acceptsServerSentEvents(req *http.Request) bool {
	for _, accept := range req.Header[acceptHeader] {
		for mediaRange := range strings.SplitSeq(accept, ",") {
			mediaType, params, _ := strings.Cut(mediaRange, ";")
			if strings.EqualFold(textproto.TrimString(mediaType), eventStreamContentType) && !hasZeroWeight(params) {
				return true
			}
		}
	}
	return false
}

// hasZeroWeight reports whether params, the parameters of a media range in an
// Accept header, have the weight 0, which means "not acceptable" (RFC 9110,
// section 12.4.2).
//
// It doesn't use mime.ParseMediaType, which allocates many times the size of a
// header with a large number of parameters.
func hasZeroWeight(params string) bool {
	for param := range strings.SplitSeq(params, ";") {
		name, value, _ := strings.Cut(param, "=")
		if strings.EqualFold(textproto.TrimString(name), "q") {
			weight, err := strconv.ParseFloat(textproto.TrimString(value), 64)
			return err == nil && weight == 0
		}
	}
	return false
}

// setNoCache keeps caches from reusing the response, unless the header already
// says something else about caching.
func setNoCache(h http.Header) {
	if _, ok := h["Cache-Control"]; !ok {
		h.Set("Cache-Control", "no-cache")
	}
}

// isEventStream reports whether contentType is text/event-stream.
func isEventStream(contentType string) bool {
	mediaType, err := parseMediaType(contentType)
	return err == nil && mediaType == eventStreamContentType
}

// eventMarshaler marshals the messages and errors of a stream as server-sent
// events. The data of the events comes from Marshaler.
type eventMarshaler struct {
	Marshaler
}

// Marshal returns an event with v as its data and no other fields.
func (m *eventMarshaler) Marshal(v interface{}) ([]byte, error) {
	return m.marshalEvent(ServerSentEvent{}, v)
}

// eventDataLines starts every line of the data with the name of the field.
var eventDataLines = strings.NewReplacer("\r\n", "\ndata: ", "\r", "\ndata: ", "\n", "\ndata: ")

func (m *eventMarshaler) marshalEvent(event ServerSentEvent, v interface{}) ([]byte, error) {
	// A line break would end the field, and a client ignores an ID with a NUL.
	if strings.ContainsAny(event.Type, "\r\n") {
		return nil, fmt.Errorf("invalid server-sent event type %q", event.Type)
	}
	if strings.ContainsAny(event.ID, "\r\n\x00") {
		return nil, fmt.Errorf("invalid server-sent event ID %q", event.ID)
	}
	data, err := m.Marshaler.Marshal(v)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if event.Type != "" {
		buf.WriteString("event: " + event.Type + "\n")
	}
	if event.ID != "" {
		buf.WriteString("id: " + event.ID + "\n")
	}
	buf.WriteString("data: ")
	_, _ = eventDataLines.WriteString(&buf, string(data)) // a Buffer doesn't fail
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// Delimiter returns the line break that makes a blank line, the end of an event.
func (*eventMarshaler) Delimiter() []byte {
	return []byte("\n")
}

// StreamContentType returns the content type of server-sent events.
func (*eventMarshaler) StreamContentType(interface{}) string {
	return eventStreamContentType
}

// keepAlive calls send after every interval that the handler waits for recv.
//
// recv runs in the goroutine of the handler as usual, and send in the one of a
// timer, like the delayed flushes of httputil.ReverseProxy. send only runs while
// the handler waits, so they never write to the client at the same time.
type keepAlive struct {
	recv     func() (proto.Message, error)
	send     func() error
	interval time.Duration

	mu       sync.Mutex // protects the fields below, and is held during send
	timer    *time.Timer
	waiting  bool
	panicked any
}

// next returns what recv returns.
func (k *keepAlive) next() (proto.Message, error) {
	k.start()
	defer k.stop()
	return k.recv()
}

func (k *keepAlive) start() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.waiting = true
	if k.timer == nil {
		k.timer = time.AfterFunc(k.interval, k.tick)
	} else {
		k.timer.Reset(k.interval)
	}
}

func (k *keepAlive) tick() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.waiting { // stop was called after the timer had fired
		return
	}
	// A panic in this goroutine would end the process, so stop panics instead.
	defer func() { k.panicked = recover() }()
	if err := k.send(); err != nil {
		// Sending the next message fails too, which ends the stream.
		grpclog.Errorf("Failed to send keep-alive comment: %v", err)
		return
	}
	k.timer.Reset(k.interval)
}

func (k *keepAlive) stop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.waiting = false
	k.timer.Stop()
	if k.panicked != nil {
		panic(k.panicked)
	}
}
