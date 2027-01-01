---
layout: default
title: Security considerations
nav_order: 6
parent: Operations
---

# Security considerations

Things worth knowing about the defaults before you put a gateway in front of a
service that matters.

## Unknown JSON fields are dropped, and nothing says so

By default the gateway unmarshals JSON with `protojson` configured as
`DiscardUnknown: true`. A field that the target message does not define is
removed during transcoding and the request continues as if it had never been
sent.

Given this service:

```proto
message Command {
  string action = 1;
  int32  amount = 2;
}

service Gateway {
  rpc Send(Command) returns (Ack) {
    option (google.api.http) = {
      post: "/v1/send"
      body: "*"
    };
  }
}
```

a request carrying a third field:

```
POST /v1/send  {"action":"transfer","amount":1,"auth":"..."}
```

reaches the backend as `action` and `amount` only. The `auth` field is gone,
the backend sees a well formed message, and the client gets `200 OK`. Neither
end is told that anything was removed.

This is the behaviour the proto3 JSON mapping describes, and other JSON to gRPC
transcoders default the same way, so a client that works against one of them
will behave the same here. It is worth stating plainly because it is more
lenient than the `protojson` library the gateway wraps, which rejects unknown
fields by default.

### When this matters

The case to watch for is a client that puts something in the request expecting
the server to act on it, where the field is not in the schema. A token added by
an intermediary, a tenant identifier, a signature over the body, a flag a newer
client sends to an older backend. All of these disappear quietly, and the
request still succeeds, so the failure does not look like a failure.

It also matters when the schema changes. Removing or renaming a field does not
break clients that still send it. That is often the point, but it means a
rename can silently stop delivering data that the backend used to receive.

### Rejecting unknown fields instead

Set `DiscardUnknown` to false on the marshaler:

```go
mux := runtime.NewServeMux(
	runtime.WithMarshalerOption(runtime.MIMEWildcard, &runtime.JSONPb{
		MarshalOptions: protojson.MarshalOptions{
			UseProtoNames: true,
		},
		UnmarshalOptions: protojson.UnmarshalOptions{
			DiscardUnknown: false,
		},
	}),
)
```

The same request now returns `400` with `unknown field "auth"`.

This is a good default for an internal API where every client is yours and a
stray field means someone made a mistake. It is a poor default for a public API
where clients you do not control may send extra fields for reasons of their
own, since it turns forward compatibility into an error.

### Noticing without rejecting

If rejecting is too strict but silence is too quiet, you can unmarshal twice and
log the difference: once with `DiscardUnknown: false` to see whether the strict
parse would have failed, then with the permissive setting for the request that
actually proceeds. That costs an extra parse per request, so it suits a
canary or a sampled fraction of traffic rather than everything.

## Request headers become gRPC metadata, under a prefix

The default incoming header matcher forwards the permanent HTTP headers
(`Authorization`, `Cookie`, `User-Agent` and so on) to the backend as gRPC
metadata under the `grpcgateway-` prefix, plus `Authorization` under the bare
`authorization` key. Everything else is dropped. A backend can therefore tell a
value that came from the HTTP client (`grpcgateway-cookie`) apart from one it
set itself.

Before this default changed, any header of the form `Grpc-Metadata-<key>` was
also forwarded as the bare key `<key>`. That let a client choose the metadata
key, so a backend that read, say, `md["user"]` expecting an interceptor to have
put it there could be handed a value from `Grpc-Metadata-User` instead.
[CVE-2026-18972](https://docs.velociraptor.app/announcements/advisories/cve-2026-18972/)
was exactly this.

If you rely on `Grpc-Metadata-` forwarding, `WithLegacyHeaderMatching` restores
it:

```go
mux := runtime.NewServeMux(
	runtime.WithLegacyHeaderMatching(),
)
```

Before doing so, check that nothing on the gRPC side trusts a metadata key the
client could now set. The safer option is a custom matcher that forwards the
specific headers you need, see
[Mapping from HTTP request headers to gRPC client metadata](../mapping/customizing_your_gateway.md#mapping-from-http-request-headers-to-grpc-client-metadata).
A matcher that keeps the old default alongside your own rules should fall back
to `runtime.LegacyHeaderMatcher` rather than `runtime.DefaultHeaderMatcher`.

## `X-Forwarded-*` headers are taken from any client

The gateway sends the address of the HTTP client to the backend as
`x-forwarded-for` metadata and the host as `x-forwarded-host`. If the request
already has an `X-Forwarded-For` header, the address of the peer is added to the
end, and an `X-Forwarded-Host` header replaces the host. By default this happens
whoever sent the headers, so a client can choose the host and every address but
the last one. A backend that uses the first address for rate limits, audit logs
or allow lists can be told any address.

`WithTrustedProxies` limits this to the proxies in front of the gateway:

```go
mux := runtime.NewServeMux(
	runtime.WithTrustedProxies(netip.MustParsePrefix("10.0.0.0/8")),
)
```

- If a request comes from any other address, both headers are ignored.
- If it comes from a trusted proxy, only the part of `X-Forwarded-For` that
  trusted proxies have added is kept. The first address in the metadata is then
  the client, as seen by the outermost trusted proxy.

Use `runtime.WithTrustedProxies()` without arguments if clients connect to the
gateway directly. List only addresses of proxies, since anyone who can connect
from a trusted address can set the headers. The proxies have to add the address
of their peer to `X-Forwarded-For`, and set or remove `X-Forwarded-Host`, which
is used as it is.

## OAuth 2.0 and JWT validation

The gateway does not validate OAuth tokens or JWTs itself. It forwards the
incoming `Authorization` header to the gRPC service as the `authorization`
metadata key; the service is responsible for authenticating the token and
checking its scopes. OpenAPI security schemes describe the API to documentation
readers, but they do not enforce authentication.

Validate the token in a gRPC interceptor. The following unary example shows
where the gateway-provided value enters the service:

```go
func authUnaryInterceptor(
	ctx context.Context,
	req any,
	info *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "missing metadata")
	}

	values := md.Get("authorization")
	if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") {
		return nil, status.Error(codes.Unauthenticated, "missing bearer token")
	}

	// verifyToken must check the signature, issuer, audience and expiry, and
	// return the authenticated principal and its scopes.
	principal, err := verifyToken(strings.TrimPrefix(values[0], "Bearer "))
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid token")
	}

	ctx = context.WithValue(ctx, principalContextKey{}, principal)
	return handler(ctx, req)
}
```

Register the interceptor when creating the gRPC server, and add the equivalent
stream interceptor if the service has streaming RPCs:

```go
grpcServer := grpc.NewServer(
	grpc.UnaryInterceptor(authUnaryInterceptor),
)
```

Authorization belongs in the service or in a second interceptor that examines
the authenticated principal and the RPC method. Checking only that a token is
valid does not check whether it has the scope required for that operation.
The same metadata is available to stream interceptors through
`metadata.FromIncomingContext`.

## Mutual TLS and client identity

Mutual TLS is configured on the gateway's HTTP server. Require and verify
client certificates there, then use `runtime.WithMetadata` to pass only the
identity that the gRPC service needs:

```go
tlsConfig := &tls.Config{
	ClientAuth: tls.RequireAndVerifyClientCert,
	ClientCAs:  clientCAs, // a *x509.CertPool containing trusted client CAs
}

httpServer := &http.Server{
	Addr:      ":8443",
	Handler:   mux,
	TLSConfig: tlsConfig,
}
```

```go
mux := runtime.NewServeMux(
	runtime.WithMetadata(func(_ context.Context, r *http.Request) metadata.MD {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			return nil
		}
		cert := r.TLS.PeerCertificates[0]
		return metadata.Pairs("client-cert-subject", cert.Subject.String())
	}),
)
```

The gRPC service can read `client-cert-subject` with
`metadata.FromIncomingContext` and apply its own authorization policy. The
gateway's connection to the gRPC backend is a separate connection: the HTTP
client's certificate is not forwarded as a TLS client certificate. Forward a
verified identity or another explicitly selected certificate field as
metadata instead of forwarding the certificate itself.

## See also

- [Customizing your gateway](../mapping/customizing_your_gateway.md), which shows
  where the marshaler options go.
- [Custom marshalers](../mapping/custom_marshalers.md).
