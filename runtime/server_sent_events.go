package runtime

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/textproto"
	"strings"
	"time"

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
	// gRPC server. It is not called for errors.
	Event func(ctx context.Context, msg proto.Message) ServerSentEvent

	// KeepAlive is how long a stream can be idle until the client is sent a
	// comment, which it ignores. This prevents proxies from closing the
	// connection. The HTML standard recommends 15 seconds or so. No comments are
	// sent if it is 0.
	//
	// There are no comments until the gRPC server has sent its header, which it
	// does with the first message unless it calls SendHeader. A comment before
	// the first message starts the response. After that, an error is sent as an
	// event instead of an HTTP status.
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
// Other responses don't change: the ones of unary methods, errors before the
// first message, and streams of google.api.HttpBody messages.
//
// EventSource connects again when a stream ends, which calls the method again.
// The status of a stream that ends without a message is 204 No Content, which
// tells EventSource to stop.
func WithServerSentEvents(opts ServerSentEventsOptions) ServeMuxOption {
	return func(mux *ServeMux) {
		mux.serverSentEvents = &opts
	}
}

// event returns the ID and the type of the event for msg.
func (o *ServerSentEventsOptions) event(ctx context.Context, msg proto.Message) ServerSentEvent {
	if o.Event == nil || msg == nil {
		return ServerSentEvent{}
	}
	// With response_body, msg is a generated type that wraps the message.
	return o.Event(ctx, msg.ProtoReflect().Interface())
}

// acceptsServerSentEvents reports whether the Accept header of req has
// text/event-stream.
func acceptsServerSentEvents(req *http.Request) bool {
	for _, accept := range req.Header[acceptHeader] {
		for mediaRange := range strings.SplitSeq(accept, ",") {
			mediaType, _, _ := strings.Cut(mediaRange, ";")
			if strings.EqualFold(textproto.TrimString(mediaType), eventStreamContentType) {
				return true
			}
		}
	}
	return false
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

// recvWithKeepAlive calls recv, and keepAlive after every interval until recv
// returns. keepAlive runs in the goroutine of the caller, so it can write to the
// client like the caller does.
func recvWithKeepAlive(recv func() (proto.Message, error), interval time.Duration, keepAlive func()) (proto.Message, error) {
	var (
		msg  proto.Message
		err  error
		done = make(chan struct{})
	)
	go func() {
		defer close(done)
		msg, err = recv()
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return msg, err
		case <-ticker.C:
			keepAlive()
		}
	}
}
