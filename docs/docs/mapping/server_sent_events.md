---
layout: default
title: Server-sent events
nav_order: 6
parent: Mapping
---

# Server-sent events

By default, the gateway sends the messages of a server-streaming method as newline-delimited JSON. Browsers have an API for streams, [`EventSource`](https://developer.mozilla.org/en-US/docs/Web/API/EventSource), but it only reads [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html). Use `runtime.WithServerSentEvents` to support it:

```go
mux := runtime.NewServeMux(
	runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{
		KeepAlive: 15 * time.Second,
	}),
)
```

A client that sends the header `Accept: text/event-stream`, like `EventSource` does, now gets an event for every message. Other clients still get JSON.

```sh
$ curl -H 'Accept: text/event-stream' http://localhost:8080/v1/jobs/7/logs
data: {"result":{"line":1,"text":"Building"}}

data: {"result":{"line":2,"text":"Testing"}}

```

The data of an event is the JSON object that would be a line of the stream otherwise, so the schema in the generated OpenAPI definition applies to it. An error after the first message is an event too, with `error` instead of `result`:

```js
const source = new EventSource("/v1/jobs/7/logs");
source.onmessage = (event) => {
  const { result, error } = JSON.parse(event.data);
  if (error) {
    source.close();
    console.error(error.message);
    return;
  }
  console.log(result.text);
};
```

`EventSource` can only send `GET` requests and can't set headers. For other methods, use `fetch` with the `Accept` header and a parser for server-sent events.

These responses are the same as without the option:

- The response of a unary method.
- An error before the first message. It has the HTTP status for the error, and `EventSource` doesn't connect again after it.
- A stream of [`google.api.HttpBody`](httpbody_messages.md) messages with another content type than `text/event-stream`, for example a file.

The JSON comes from the marshaler for the request. If your default marshaler doesn't produce text, register one that does for `text/event-stream`. Don't register one that writes events itself, because its output is put into events again.

## End of the stream

`EventSource` doesn't know if a stream is complete. When it ends, or when the connection is lost, `EventSource` connects again after a few seconds and the gateway calls the method again. There are two ways to stop this:

- Call `source.close()` in the browser, for example after the last message or an error.
- End the stream without a message when the method is called again. The gateway then responds with the status `204 No Content`, which tells `EventSource` to stop. The next section shows how the gRPC server knows what the client already has.

The status can't be 204 if the gateway has already sent a comment to keep the connection open, see [Proxies](#proxies). End the stream before that.

## Event IDs and types

Set `Event` to give the events an ID, a type or both:

```go
runtime.WithServerSentEvents(runtime.ServerSentEventsOptions{
	Event: func(_ context.Context, msg proto.Message) runtime.ServerSentEvent {
		if line, ok := msg.(*pb.LogLine); ok {
			return runtime.ServerSentEvent{ID: strconv.Itoa(int(line.GetLine()))}
		}
		return runtime.ServerSentEvent{}
	},
})
```

When `EventSource` connects again, it sends the last ID it received in the `Last-Event-ID` header. The gRPC server gets it as metadata and can continue after that message:

```go
func (s *server) Logs(req *pb.LogsRequest, stream pb.Jobs_LogsServer) error {
	var last int
	if md, ok := metadata.FromIncomingContext(stream.Context()); ok {
		if ids := md.Get("grpcgateway-last-event-id"); len(ids) > 0 {
			last, _ = strconv.Atoi(ids[0])
		}
	}
	// linesAfter waits for new lines until the job is done.
	for line := range s.linesAfter(stream.Context(), req.GetJob(), last) {
		if err := stream.Send(line); err != nil {
			return err
		}
	}
	return nil
}
```

If you use `runtime.WithIncomingHeaderMatcher`, your matcher has to forward `Last-Event-Id`. `runtime.DefaultHeaderMatcher` does.

An event with a type is only passed to the listeners for this type, for example `source.addEventListener("added", ...)`. Errors don't have a type, so they still go to `onmessage`.

The gRPC server can also write events itself, for example to set the `retry` field. It sends them in `google.api.HttpBody` messages with the content type `text/event-stream`. The gateway adds a line break to every message, so each one must consist of complete events.

## Proxies

Many proxies close a connection after it was idle for a minute or so. With `KeepAlive`, the gateway sends a comment when there was no message for this long. Clients ignore it.

The gateway can't respond before the gRPC server has sent its header, and a gRPC server sends it with the first message by default. If the first message can take a while, call `stream.SendHeader(nil)` at the start of the method. The response can then start with a comment. After that it stays an event stream with the status 200, also for an error or a file.

So that proxies don't cache the events, the gateway sets `Cache-Control: no-cache`. To send something else, set the header in a [forward response option](customizing_your_gateway.md#set-http-headers).

Some proxies also buffer responses, which delays the events. For nginx, turn this off with [`proxy_buffering off`](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_buffering).
