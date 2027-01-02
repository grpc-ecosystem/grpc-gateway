package runtime_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc/metadata"
)

const (
	emptyForwardMetaCount = 1
)

func TestAnnotateContext_WorksWithEmpty(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	expectedHTTPPathPattern := "/v1"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}
	request.Header.Add("Some-Irrelevant-Header", "some value")
	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName, runtime.WithHTTPPathPattern(expectedHTTPPathPattern))
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount, md)
	}
}

func TestAnnotateContext_WorksWithNoIncomingHeaders(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	expectedHTTPPathPattern := "/v1"
	md1 := func(context.Context, *http.Request) metadata.MD { return metadata.New(map[string]string{"foo": "bar"}) }
	expected := metadata.New(map[string]string{"foo": "bar"})
	request, err := http.NewRequestWithContext(ctx, "GET", "/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "/v1", err)
	}
	serveMux := runtime.NewServeMux(runtime.WithMetadata(md1))
	annotated, err := runtime.AnnotateContext(ctx, serveMux, request, expectedRPCName, runtime.WithHTTPPathPattern(expectedHTTPPathPattern))
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	actual, _ := metadata.FromOutgoingContext(annotated)
	for key, e := range expected {
		if a, ok := actual[key]; !ok || !reflect.DeepEqual(e, a) {
			t.Errorf("metadata.MD[%s] = %v; want %v", key, a, e)
		}
	}
}

func TestAnnotateContext_ForwardsGrpcMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	expectedHTTPPathPattern := "/v1"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}
	request.Header.Add("Some-Irrelevant-Header", "some value")
	request.Header.Add("Grpc-Metadata-FooBar", "Value1")
	request.Header.Add("Grpc-Metadata-Foo-BAZ", "Value2")
	request.Header.Add("Grpc-Metadata-foo-bAz", "Value3")
	request.Header.Add("Authorization", "Token 1234567890")
	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName, runtime.WithHTTPPathPattern(expectedHTTPPathPattern))
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if got, want := len(md), emptyForwardMetaCount+4; !ok || got != want {
		t.Errorf("metadata items in context = %d want %d: %v", got, want, md)
	}
	if got, want := md["foobar"], []string{"Value1"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-foobar"] = %q; want %q`, got, want)
	}
	if got, want := md["foo-baz"], []string{"Value2", "Value3"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-foo-baz"] = %q want %q`, got, want)
	}
	if got, want := md["grpcgateway-authorization"], []string{"Token 1234567890"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-authorization"] = %q want %q`, got, want)
	}
	if got, want := md["authorization"], []string{"Token 1234567890"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["authorization"] = %q want %q`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}

	if m, ok := runtime.HTTPPathPattern(annotated); !ok {
		t.Errorf("runtime.HTTPPathPattern(annotated) failed with no value; want %s", expectedHTTPPathPattern)
	} else if m != expectedHTTPPathPattern {
		t.Errorf("runtime.HTTPPathPattern(annotated) failed with %s; want %s", m, expectedHTTPPathPattern)
	}
}

func TestAnnotateContext_DefaultMatcherDropsGrpcMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}
	// With the default matcher a client must not be able to pick the metadata
	// key a backend reads, so a Grpc-Metadata- header is not forwarded at all,
	// while a permanent header still lands under the grpcgateway- prefix.
	request.Header.Add("Grpc-Metadata-User", "admin")
	request.Header.Add("Grpc-Metadata-Test-Bin", base64.StdEncoding.EncodeToString([]byte("abc")))
	request.Header.Add("Accept", "application/json")
	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Fatalf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok {
		t.Fatal("metadata.FromOutgoingContext failed")
	}
	for _, key := range []string{"user", "test-bin", "grpc-metadata-user"} {
		if got, ok := md[key]; ok {
			t.Errorf("md[%q] = %q; want it to be absent", key, got)
		}
	}
	if got, want := md["grpcgateway-accept"], []string{"application/json"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-accept"] = %q; want %q`, got, want)
	}
}

// EventSource sends the header when it reconnects, so that a stream can continue
// after the last event the client received.
func TestAnnotateContext_ForwardsLastEventID(t *testing.T) {
	ctx := context.Background()
	request := httptest.NewRequest(http.MethodGet, "/v1", nil)
	request.Header.Set("Last-Event-ID", "42")
	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, "/example.Example/Example")
	if err != nil {
		t.Fatalf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
	}
	md, _ := metadata.FromOutgoingContext(annotated)
	if got, want := md["grpcgateway-last-event-id"], []string{"42"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-last-event-id"] = %q; want %q`, got, want)
	}
}

func TestAnnotateContext_ForwardGrpcBinaryMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}

	binData := []byte("\x00test-binary-data")
	request.Header.Add("Grpc-Metadata-Test-Bin", base64.StdEncoding.EncodeToString(binData))

	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount+1 {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount+1, md)
	}
	if got, want := md["test-bin"], []string{string(binData)}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["test-bin"] = %q want %q`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateContext_AddsXForwardedHeaders(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com", err)
	}
	request.RemoteAddr = "192.0.2.100:12345" // client

	serveMux := runtime.NewServeMux(runtime.WithIncomingHeaderMatcher(func(key string) (string, bool) {
		return key, true
	}))

	annotated, err := runtime.AnnotateContext(ctx, serveMux, request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount+1 {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount+1, md)
	}
	if got, want := md["x-forwarded-host"], []string{"bar.foo.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["host"] = %v; want %v`, got, want)
	}
	if got, want := md["x-forwarded-for"], []string{"192.0.2.100"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %v want %v`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateContext_AppendsToExistingXForwardedHeaders(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com", err)
	}
	request.Header.Add("X-Forwarded-Host", "qux.example.com")
	request.Header.Add("X-Forwarded-For", "192.0.2.100")              // client
	request.Header.Add("X-Forwarded-For", "192.0.2.101, 192.0.2.102") // intermediate proxies
	request.RemoteAddr = "192.0.2.200:12345"                          // final proxy

	serveMux := runtime.NewServeMux(runtime.WithIncomingHeaderMatcher(func(key string) (string, bool) {
		return key, true
	}))

	annotated, err := runtime.AnnotateContext(ctx, serveMux, request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount+1 {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount+1, md)
	}
	if got, want := md["x-forwarded-host"], []string{"qux.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["host"] = %v; want %v`, got, want)
	}
	// Note: it must be in order client, proxy1, proxy2
	if got, want := md["x-forwarded-for"], []string{"192.0.2.100, 192.0.2.101, 192.0.2.102, 192.0.2.200"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %v want %v`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateContext_SkipsInvalidForwardedValues(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com/v1", err)
	}
	// 0x7f (DEL) and 0x01 are outside the printable ASCII range gRPC allows for
	// metadata values, so these must not be forwarded, matching how the regular
	// header loop already skips such values.
	request.Header.Set("Authorization", "tok\x01en")
	request.Header.Set("X-Forwarded-Host", "bad\x7fhost")
	request.Header.Set("X-Forwarded-For", "192.0.2.100\x7f")

	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok {
		t.Fatal("metadata.FromOutgoingContext failed")
	}
	if got := md["authorization"]; got != nil {
		t.Errorf(`md["authorization"] = %q; want no value for a non-ASCII header`, got)
	}
	// The invalid X-Forwarded-Host is dropped, so the value falls back to the request Host.
	if got, want := md["x-forwarded-host"], []string{"bar.foo.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-host"] = %q; want %q`, got, want)
	}
	if got := md["x-forwarded-for"]; got != nil {
		t.Errorf(`md["x-forwarded-for"] = %q; want no value for a non-ASCII header`, got)
	}
}

func TestAnnotateContext_TrustedProxies(t *testing.T) {
	prefixes := func(s ...string) []netip.Prefix {
		var ps []netip.Prefix
		for _, p := range s {
			ps = append(ps, netip.MustParsePrefix(p))
		}
		return ps
	}
	const host = "gateway.example.com"
	for _, tt := range []struct {
		name       string
		proxies    []netip.Prefix
		remoteAddr string
		xff        []string
		wantXFF    string
		// trusted is whether X-Forwarded-Host is used.
		trusted bool
	}{
		{
			name:       "no proxies",
			remoteAddr: "192.0.2.1:1234",
			xff:        []string{"198.51.100.1"},
			wantXFF:    "192.0.2.1",
		},
		{
			name:       "peer is not trusted",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "192.0.2.1:1234",
			xff:        []string{"198.51.100.1, 10.0.0.2"},
			wantXFF:    "192.0.2.1",
		},
		{
			name:       "trusted peer without X-Forwarded-For",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			wantXFF:    "10.0.0.1",
			trusted:    true,
		},
		{
			name:       "client behind one proxy",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"192.0.2.1"},
			wantXFF:    "192.0.2.1, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "addresses from the client are dropped",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"10.0.0.9, 198.51.100.1", "198.51.100.2, 192.0.2.1,10.0.0.2"},
			wantXFF:    "192.0.2.1, 10.0.0.2, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "chain over several header lines",
			proxies:    prefixes("10.0.0.0/8", "172.16.0.1/32"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"198.51.100.1", "192.0.2.1", "172.16.0.1", "10.0.0.2"},
			wantXFF:    "192.0.2.1, 172.16.0.1, 10.0.0.2, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "only trusted addresses",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"10.0.0.3, 10.0.0.2"},
			wantXFF:    "10.0.0.3, 10.0.0.2, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "stops at a value that is not an address",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"192.0.2.1, unknown, 10.0.0.2"},
			wantXFF:    "10.0.0.2, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "stops at a zone that is not valid in metadata",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"fe80::1%\u00e9"},
			wantXFF:    "10.0.0.1",
			trusted:    true,
		},
		{
			name:       "empty elements",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"198.51.100.1, 192.0.2.1,, ,10.0.0.2,", ""},
			wantXFF:    "192.0.2.1, 10.0.0.2, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "ports",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"[2001:db8::1]:4567, 10.0.0.2:4567"},
			wantXFF:    "2001:db8::1, 10.0.0.2, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "IPv6",
			proxies:    prefixes("fd00::/8"),
			remoteAddr: "[fd00::1]:1234",
			xff:        []string{"2001:db8::2, 2001:db8::1, fd00::2"},
			wantXFF:    "2001:db8::1, fd00::2, fd00::1",
			trusted:    true,
		},
		{
			name:       "link-local peer with a zone",
			proxies:    prefixes("fe80::/10"),
			remoteAddr: "[fe80::1%eth0]:1234",
			xff:        []string{"2001:db8::1"},
			wantXFF:    "2001:db8::1, fe80::1%eth0",
			trusted:    true,
		},
		{
			name:       "IPv4-mapped peer",
			proxies:    prefixes("10.0.0.0/8"),
			remoteAddr: "[::ffff:10.0.0.1]:1234",
			xff:        []string{"192.0.2.1"},
			wantXFF:    "192.0.2.1, ::ffff:10.0.0.1",
			trusted:    true,
		},
		{
			name:       "IPv4-mapped prefix",
			proxies:    []netip.Prefix{netip.PrefixFrom(netip.MustParseAddr("::ffff:10.0.0.0"), 104)},
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"192.0.2.1"},
			wantXFF:    "192.0.2.1, 10.0.0.1",
			trusted:    true,
		},
		{
			name:       "IPv6 prefix does not include IPv4",
			proxies:    prefixes("::/0"),
			remoteAddr: "10.0.0.1:1234",
			xff:        []string{"192.0.2.1"},
			wantXFF:    "10.0.0.1",
		},
		{
			name:       "peer without an address",
			proxies:    prefixes("0.0.0.0/0", "::/0"),
			remoteAddr: "@",
			xff:        []string{"192.0.2.1"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+host, nil)
			if err != nil {
				t.Fatalf("http.NewRequestWithContext() failed with %v; want success", err)
			}
			request.RemoteAddr = tt.remoteAddr
			for _, v := range tt.xff {
				request.Header.Add("X-Forwarded-For", v)
			}
			request.Header.Set("X-Forwarded-Host", "forwarded.example.com")

			mux := runtime.NewServeMux(runtime.WithTrustedProxies(tt.proxies...))
			annotated, err := runtime.AnnotateContext(context.Background(), mux, request, "/example.Example/Example")
			if err != nil {
				t.Fatalf("runtime.AnnotateContext() failed with %v; want success", err)
			}
			md, _ := metadata.FromOutgoingContext(annotated)

			var wantXFF []string
			if tt.wantXFF != "" {
				wantXFF = []string{tt.wantXFF}
			}
			if got := md["x-forwarded-for"]; !reflect.DeepEqual(got, wantXFF) {
				t.Errorf(`md["x-forwarded-for"] = %q; want %q`, got, wantXFF)
			}
			wantHost := host
			if tt.trusted {
				wantHost = "forwarded.example.com"
			}
			if got, want := md["x-forwarded-host"], []string{wantHost}; !reflect.DeepEqual(got, want) {
				t.Errorf(`md["x-forwarded-host"] = %q; want %q`, got, want)
			}
		})
	}
}

func TestWithTrustedProxies_Repeated(t *testing.T) {
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext() failed with %v; want success", err)
	}
	request.RemoteAddr = "10.0.0.1:1234"
	request.Header.Set("X-Forwarded-For", "198.51.100.1, 192.0.2.1, 172.16.0.1")

	mux := runtime.NewServeMux(
		runtime.WithTrustedProxies(netip.MustParsePrefix("10.0.0.0/8")),
		runtime.WithTrustedProxies(netip.MustParsePrefix("172.16.0.0/12")),
		runtime.WithTrustedProxies(),
	)
	annotated, err := runtime.AnnotateIncomingContext(context.Background(), mux, request, "/example.Example/Example")
	if err != nil {
		t.Fatalf("runtime.AnnotateIncomingContext() failed with %v; want success", err)
	}
	md, _ := metadata.FromIncomingContext(annotated)
	if got, want := md["x-forwarded-for"], []string{"192.0.2.1, 172.16.0.1, 10.0.0.1"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %q; want %q`, got, want)
	}
}

func TestWithTrustedProxies_InvalidPrefix(t *testing.T) {
	for _, p := range []netip.Prefix{
		{},
		netip.PrefixFrom(netip.MustParseAddr("10.0.0.1"), 33),
		netip.PrefixFrom(netip.MustParseAddr("::ffff:10.0.0.0"), 95),
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("runtime.WithTrustedProxies(%v) did not panic", p)
				}
			}()
			runtime.WithTrustedProxies(p)
		}()
	}
}

func TestAnnotateContext_KeepsRemoteAddrWithInvalidXForwardedFor(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com", err)
	}
	// net/http accepts non-ASCII header values, but they are not valid gRPC
	// metadata. Dropping the client-supplied value must not also drop the
	// remote address the gateway appends.
	request.Header.Add("X-Forwarded-For", "é")
	request.Header.Add("X-Forwarded-For", "192.0.2.101")
	request.RemoteAddr = "192.0.2.200:12345"

	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok {
		t.Fatal("metadata.FromOutgoingContext failed")
	}
	if got, want := md["x-forwarded-for"], []string{"192.0.2.101, 192.0.2.200"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %q; want %q`, got, want)
	}
}

func TestAnnotateContext_DropsSpoofedXForwardedHeaders(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com", err)
	}
	request.RemoteAddr = "192.0.2.100:12345" // real client, gateway-set
	// LegacyHeaderMatcher strips the Grpc-Metadata- prefix, so these would
	// otherwise map to x-forwarded-for / x-forwarded-host and land ahead of the
	// gateway-set values, letting a client spoof the host/IP a backend trusts.
	request.Header.Set("Grpc-Metadata-X-Forwarded-For", "66.66.66.66")
	request.Header.Set("Grpc-Metadata-X-Forwarded-Host", "evil.example.com")

	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok {
		t.Fatal("metadata.FromOutgoingContext failed")
	}
	if got, want := md["x-forwarded-for"], []string{"192.0.2.100"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %q; want %q`, got, want)
	}
	if got, want := md["x-forwarded-host"], []string{"bar.foo.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-host"] = %q; want %q`, got, want)
	}
}

func TestAnnotateContext_SkipsEmptyMetadataKey(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}
	// LegacyHeaderMatcher strips the Grpc-Metadata- prefix, so this maps to an
	// empty metadata key, which gRPC rejects by failing the whole call.
	request.Header.Set("Grpc-Metadata-", "value")
	request.Header.Set("Grpc-Metadata-Foo", "kept")

	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName)
	if err != nil {
		t.Fatalf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok {
		t.Fatal("metadata.FromOutgoingContext failed")
	}
	if got, ok := md[""]; ok {
		t.Errorf(`md[""] = %q; want it to be absent`, got)
	}
	if got, want := md["foo"], []string{"kept"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["foo"] = %q; want %q`, got, want)
	}
}

func TestAnnotateContext_AuthorizationPrecedesForwardedMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	// The header loop iterates a map, so without an explicit order the
	// Grpc-Metadata-Authorization value (forwarded as bare "authorization" by
	// LegacyHeaderMatcher) lands ahead of the Authorization header's value in
	// a fraction of runs. Repeat so that a regression shows up reliably.
	for i := 0; i < 100; i++ {
		request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com", nil)
		if err != nil {
			t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
		}
		request.Header.Set("Authorization", "Bearer real")
		request.Header.Set("Grpc-Metadata-Authorization", "Bearer forwarded")

		annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName)
		if err != nil {
			t.Fatalf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		}
		md, ok := metadata.FromOutgoingContext(annotated)
		if !ok {
			t.Fatal("metadata.FromOutgoingContext failed")
		}
		if got, want := md["authorization"], []string{"Bearer real", "Bearer forwarded"}; !reflect.DeepEqual(got, want) {
			t.Fatalf(`md["authorization"] = %q; want %q`, got, want)
		}
	}
}

func TestAnnotateContext_SupportsTimeouts(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
	if err != nil {
		t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
	}
	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	if _, ok := annotated.Deadline(); ok {
		// no deadline by default
		t.Errorf("annotated.Deadline() = _, true; want _, false")
	}

	const acceptableError = 50 * time.Millisecond
	runtime.DefaultContextTimeout = 10 * time.Second
	annotated, err = runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	deadline, ok := annotated.Deadline()
	if !ok {
		t.Errorf("annotated.Deadline() = _, false; want _, true")
	}
	if got, want := time.Until(deadline), runtime.DefaultContextTimeout; got-want > acceptableError || got-want < -acceptableError {
		t.Errorf("time.Until(deadline) = %v; want %v; with error %v", got, want, acceptableError)
	}

	for _, spec := range []struct {
		timeout string
		want    time.Duration
	}{
		{
			timeout: "17H",
			want:    17 * time.Hour,
		},
		{
			timeout: "19M",
			want:    19 * time.Minute,
		},
		{
			timeout: "23S",
			want:    23 * time.Second,
		},
		{
			timeout: "1009m",
			want:    1009 * time.Millisecond,
		},
		{
			timeout: "1000003u",
			want:    1000003 * time.Microsecond,
		},
		{
			timeout: "100000007n",
			want:    100000007 * time.Nanosecond,
		},
	} {
		request.Header.Set("Grpc-Timeout", spec.timeout)
		annotated, err = runtime.AnnotateContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
		if err != nil {
			t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
			return
		}
		deadline, ok := annotated.Deadline()
		if !ok {
			t.Errorf("annotated.Deadline() = _, false; want _, true; timeout = %q", spec.timeout)
		}
		if got, want := time.Until(deadline), spec.want; got-want > acceptableError || got-want < -acceptableError {
			t.Errorf("time.Until(deadline) = %v; want %v; with error %v; timeout= %q", got, want, acceptableError, spec.timeout)
		}
		if m, ok := runtime.RPCMethod(annotated); !ok {
			t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
		} else if m != expectedRPCName {
			t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
		}
	}
}

// TestAnnotateContext_PerServeMuxDefaultTimeout covers WithDefaultContextTimeout:
// two muxes with different defaults, the global fallback when the option is not
// set, an explicit zero, precedence of Grpc-Timeout, and earlier parent deadlines.
func TestAnnotateContext_PerServeMuxDefaultTimeout(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	newRequest := func() *http.Request {
		request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
		if err != nil {
			t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
		}
		return request
	}
	const acceptableError = 50 * time.Millisecond
	assertDeadline := func(t *testing.T, annotated context.Context, want time.Duration, wantSet bool) {
		t.Helper()
		deadline, ok := annotated.Deadline()
		if !ok {
			if wantSet {
				t.Errorf("annotated.Deadline() = _, false; want _, true")
			}
			return
		}
		if !wantSet {
			t.Errorf("annotated.Deadline() = %v, true; want _, false", deadline)
			return
		}
		if got := time.Until(deadline); got-want > acceptableError || got-want < -acceptableError {
			t.Errorf("time.Until(deadline) = %v; want %v; with error %v", got, want, acceptableError)
		}
	}
	annotate := func(t *testing.T, mux *runtime.ServeMux, request *http.Request) context.Context {
		t.Helper()
		annotated, err := runtime.AnnotateContext(ctx, mux, request, expectedRPCName)
		if err != nil {
			t.Fatalf("runtime.AnnotateContext returned an error: %v; want success", err)
		}
		return annotated
	}

	// Two muxes with different defaults at the same time.
	mux10s := runtime.NewServeMux(runtime.WithDefaultContextTimeout(10 * time.Second))
	mux60s := runtime.NewServeMux(runtime.WithDefaultContextTimeout(60 * time.Second))
	assertDeadline(t, annotate(t, mux10s, newRequest()), 10*time.Second, true)
	assertDeadline(t, annotate(t, mux60s, newRequest()), 60*time.Second, true)

	// A mux without the option reads the global default at request time, so a
	// change after construction still applies.
	globalDefault := runtime.DefaultContextTimeout
	t.Cleanup(func() {
		runtime.DefaultContextTimeout = globalDefault
	})
	runtime.DefaultContextTimeout = 0
	muxFallback := runtime.NewServeMux()
	assertDeadline(t, annotate(t, muxFallback, newRequest()), 0, false)
	runtime.DefaultContextTimeout = 15 * time.Second
	assertDeadline(t, annotate(t, muxFallback, newRequest()), 15*time.Second, true)

	// An explicit zero disables the default for that mux, even when the global
	// default is set.
	muxDisabled := runtime.NewServeMux(runtime.WithDefaultContextTimeout(0))
	assertDeadline(t, annotate(t, muxDisabled, newRequest()), 0, false)
	assertDeadline(t, annotate(t, muxFallback, newRequest()), 15*time.Second, true)
	assertDeadline(t, annotate(t, mux10s, newRequest()), 10*time.Second, true)

	// A valid Grpc-Timeout keeps taking precedence over the mux default.
	request := newRequest()
	request.Header.Set("Grpc-Timeout", "19M")
	assertDeadline(t, annotate(t, mux10s, request), 19*time.Minute, true)

	// An invalid Grpc-Timeout keeps its existing behavior.
	request = newRequest()
	request.Header.Set("Grpc-Timeout", "shazbot")
	if _, err := runtime.AnnotateContext(ctx, mux10s, request, expectedRPCName); err == nil {
		t.Errorf("runtime.AnnotateContext with an invalid Grpc-Timeout returned no error; want one")
	}

	// A parent deadline earlier than the mux default is not extended.
	parentCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	annotated, err := runtime.AnnotateContext(parentCtx, mux10s, newRequest(), expectedRPCName)
	if err != nil {
		t.Fatalf("runtime.AnnotateContext returned an error: %v; want success", err)
	}
	assertDeadline(t, annotated, 100*time.Millisecond, true)

	// A negative duration is rejected when the option is constructed.
	func() {
		defer func() {
			if recover() == nil {
				t.Errorf("runtime.WithDefaultContextTimeout(-1) did not panic; want a panic")
			}
		}()
		runtime.NewServeMux(runtime.WithDefaultContextTimeout(-1))
	}()
}

func TestAnnotateContext_ZeroTimeout(t *testing.T) {
	defaultTimeout := runtime.DefaultContextTimeout
	t.Cleanup(func() { runtime.DefaultContextTimeout = defaultTimeout })

	ctx := context.Background()
	for _, spec := range []struct {
		name           string
		defaultTimeout time.Duration
		timeout        string
	}{
		{name: "no default", timeout: "0n"},
		{name: "no default, seconds", timeout: "0S"},
		{name: "with default", defaultTimeout: 10 * time.Second, timeout: "0n"},
	} {
		t.Run(spec.name, func(t *testing.T) {
			runtime.DefaultContextTimeout = spec.defaultTimeout
			request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
			if err != nil {
				t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
			}
			request.Header.Set("Grpc-Timeout", spec.timeout)
			for name, annotate := range map[string]func(context.Context, *runtime.ServeMux, *http.Request, string, ...runtime.AnnotateContextOption) (context.Context, error){
				"AnnotateContext":         runtime.AnnotateContext,
				"AnnotateIncomingContext": runtime.AnnotateIncomingContext,
			} {
				annotated, err := annotate(ctx, runtime.NewServeMux(), request, "/example.Example/Example")
				if err != nil {
					t.Fatalf("runtime.%s(ctx, %#v) failed with %v; want success", name, request, err)
				}
				if _, ok := annotated.Deadline(); !ok {
					t.Errorf("runtime.%s: annotated.Deadline() = _, false; want _, true; timeout = %q", name, spec.timeout)
				}
				if err := annotated.Err(); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("runtime.%s: annotated.Err() = %v; want %v; timeout = %q", name, err, context.DeadlineExceeded, spec.timeout)
				}
			}
		})
	}
}

func TestAnnotateContext_SupportsCustomAnnotators(t *testing.T) {
	ctx := context.Background()
	md1 := func(context.Context, *http.Request) metadata.MD { return metadata.New(map[string]string{"foo": "bar"}) }
	md2 := func(context.Context, *http.Request) metadata.MD { return metadata.New(map[string]string{"baz": "qux"}) }
	expected := metadata.New(map[string]string{"foo": "bar", "baz": "qux"})
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
	if err != nil {
		t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
	}
	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithMetadata(md1), runtime.WithMetadata(md2)), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	actual, _ := metadata.FromOutgoingContext(annotated)
	for key, e := range expected {
		if a, ok := actual[key]; !ok || !reflect.DeepEqual(e, a) {
			t.Errorf("metadata.MD[%s] = %v; want %v", key, a, e)
		}
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateContext_CustomAnnotatorsOverrideForwardedMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	annotator := func(ctx context.Context, _ *http.Request) metadata.MD {
		method, _ := runtime.RPCMethod(ctx)
		return metadata.Pairs("method", method)
	}
	request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
	if err != nil {
		t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
	}
	// LegacyHeaderMatcher strips the Grpc-Metadata- prefix, so this would
	// otherwise land ahead of the value the annotator sets for the same key.
	request.Header.Set("Grpc-Metadata-Method", "/example.Admin/Delete")
	request.Header.Set("Grpc-Metadata-Other", "kept")

	annotated, err := runtime.AnnotateContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching(), runtime.WithMetadata(annotator)), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromOutgoingContext(annotated)
	if !ok {
		t.Fatal("metadata.FromOutgoingContext failed")
	}
	if got, want := md["method"], []string{expectedRPCName}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["method"] = %q; want %q`, got, want)
	}
	if got, want := md["other"], []string{"kept"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["other"] = %q; want %q`, got, want)
	}
}

func TestAnnotateIncomingContext_WorksWithEmpty(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	expectedHTTPPathPattern := "/v1"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}
	request.Header.Add("Some-Irrelevant-Header", "some value")
	annotated, err := runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(), request, expectedRPCName, runtime.WithHTTPPathPattern(expectedHTTPPathPattern))
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromIncomingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount, md)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateIncomingContext_ForwardsGrpcMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	expectedHTTPPathPattern := "/v1"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com/v1", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}
	request.Header.Add("Some-Irrelevant-Header", "some value")
	request.Header.Add("Grpc-Metadata-FooBar", "Value1")
	request.Header.Add("Grpc-Metadata-Foo-BAZ", "Value2")
	request.Header.Add("Grpc-Metadata-foo-bAz", "Value3")
	request.Header.Add("Authorization", "Token 1234567890")
	annotated, err := runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName, runtime.WithHTTPPathPattern(expectedHTTPPathPattern))
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromIncomingContext(annotated)
	if got, want := len(md), emptyForwardMetaCount+4; !ok || got != want {
		t.Errorf("metadata items in context = %d want %d: %v", got, want, md)
	}
	if got, want := md["foobar"], []string{"Value1"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-foobar"] = %q; want %q`, got, want)
	}
	if got, want := md["foo-baz"], []string{"Value2", "Value3"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-foo-baz"] = %q want %q`, got, want)
	}
	if got, want := md["grpcgateway-authorization"], []string{"Token 1234567890"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["grpcgateway-authorization"] = %q want %q`, got, want)
	}
	if got, want := md["authorization"], []string{"Token 1234567890"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["authorization"] = %q want %q`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
	if m, ok := runtime.HTTPPathPattern(annotated); !ok {
		t.Errorf("runtime.HTTPPathPattern(annotated) failed with no value; want %s", expectedHTTPPathPattern)
	} else if m != expectedHTTPPathPattern {
		t.Errorf("runtime.HTTPPathPattern(annotated) failed with %s; want %s", m, expectedHTTPPathPattern)
	}
}

func TestAnnotateIncomingContext_ForwardGrpcBinaryMetadata(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://www.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://www.example.com", err)
	}

	binData := []byte("\x00test-binary-data")
	request.Header.Add("Grpc-Metadata-Test-Bin", base64.StdEncoding.EncodeToString(binData))

	annotated, err := runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(runtime.WithLegacyHeaderMatching()), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromIncomingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount+1 {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount+1, md)
	}
	if got, want := md["test-bin"], []string{string(binData)}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["test-bin"] = %q want %q`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateIncomingContext_AddsXForwardedHeaders(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com", err)
	}
	request.RemoteAddr = "192.0.2.100:12345" // client

	serveMux := runtime.NewServeMux(runtime.WithIncomingHeaderMatcher(func(key string) (string, bool) {
		return key, true
	}))

	annotated, err := runtime.AnnotateIncomingContext(ctx, serveMux, request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromIncomingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount+1 {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount+1, md)
	}
	if got, want := md["x-forwarded-host"], []string{"bar.foo.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["host"] = %v; want %v`, got, want)
	}
	if got, want := md["x-forwarded-for"], []string{"192.0.2.100"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %v want %v`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateIncomingContext_AppendsToExistingXForwardedHeaders(t *testing.T) {
	ctx := context.Background()
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://bar.foo.example.com", nil)
	if err != nil {
		t.Fatalf("http.NewRequestWithContext(ctx, %q, %q, nil) failed with %v; want success", "GET", "http://bar.foo.example.com", err)
	}
	request.Header.Add("X-Forwarded-Host", "qux.example.com")
	request.Header.Add("X-Forwarded-For", "192.0.2.100")              // client
	request.Header.Add("X-Forwarded-For", "192.0.2.101, 192.0.2.102") // intermediate proxies
	request.RemoteAddr = "192.0.2.200:12345"                          // final proxy

	serveMux := runtime.NewServeMux(runtime.WithIncomingHeaderMatcher(func(key string) (string, bool) {
		return key, true
	}))

	annotated, err := runtime.AnnotateIncomingContext(ctx, serveMux, request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	md, ok := metadata.FromIncomingContext(annotated)
	if !ok || len(md) != emptyForwardMetaCount+1 {
		t.Errorf("Expected %d metadata items in context; got %v", emptyForwardMetaCount+1, md)
	}
	if got, want := md["x-forwarded-host"], []string{"qux.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["host"] = %v; want %v`, got, want)
	}
	// Note: it must be in order client, proxy1, proxy2
	if got, want := md["x-forwarded-for"], []string{"192.0.2.100, 192.0.2.101, 192.0.2.102, 192.0.2.200"}; !reflect.DeepEqual(got, want) {
		t.Errorf(`md["x-forwarded-for"] = %v want %v`, got, want)
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

func TestAnnotateIncomingContext_SupportsTimeouts(t *testing.T) {
	// While run all test, TestAnnotateContext_SupportsTimeouts() will change the DefaultContextTimeout, so reset it to zero.
	runtime.DefaultContextTimeout = 0 * time.Second
	expectedRPCName := "/example.Example/Example"
	ctx := context.Background()
	request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
	if err != nil {
		t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
	}
	annotated, err := runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	if _, ok := annotated.Deadline(); ok {
		// no deadline by default
		t.Errorf("annotated.Deadline() = _, true; want _, false")
	}

	const acceptableError = 50 * time.Millisecond
	runtime.DefaultContextTimeout = 10 * time.Second
	annotated, err = runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	deadline, ok := annotated.Deadline()
	if !ok {
		t.Errorf("annotated.Deadline() = _, false; want _, true")
	}
	if got, want := time.Until(deadline), runtime.DefaultContextTimeout; got-want > acceptableError || got-want < -acceptableError {
		t.Errorf("time.Until(deadline) = %v; want %v; with error %v", got, want, acceptableError)
	}

	for _, spec := range []struct {
		timeout string
		want    time.Duration
	}{
		{
			timeout: "17H",
			want:    17 * time.Hour,
		},
		{
			timeout: "19M",
			want:    19 * time.Minute,
		},
		{
			timeout: "23S",
			want:    23 * time.Second,
		},
		{
			timeout: "1009m",
			want:    1009 * time.Millisecond,
		},
		{
			timeout: "1000003u",
			want:    1000003 * time.Microsecond,
		},
		{
			timeout: "100000007n",
			want:    100000007 * time.Nanosecond,
		},
	} {
		request.Header.Set("Grpc-Timeout", spec.timeout)
		annotated, err = runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(), request, expectedRPCName)
		if err != nil {
			t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
			return
		}
		deadline, ok := annotated.Deadline()
		if !ok {
			t.Errorf("annotated.Deadline() = _, false; want _, true; timeout = %q", spec.timeout)
		}
		if got, want := time.Until(deadline), spec.want; got-want > acceptableError || got-want < -acceptableError {
			t.Errorf("time.Until(deadline) = %v; want %v; with error %v; timeout= %q", got, want, acceptableError, spec.timeout)
		}
		if m, ok := runtime.RPCMethod(annotated); !ok {
			t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
		} else if m != expectedRPCName {
			t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
		}
	}
}
func TestAnnotateIncomingContext_SupportsCustomAnnotators(t *testing.T) {
	ctx := context.Background()
	md1 := func(context.Context, *http.Request) metadata.MD { return metadata.New(map[string]string{"foo": "bar"}) }
	md2 := func(context.Context, *http.Request) metadata.MD { return metadata.New(map[string]string{"baz": "qux"}) }
	expected := metadata.New(map[string]string{"foo": "bar", "baz": "qux"})
	expectedRPCName := "/example.Example/Example"
	request, err := http.NewRequestWithContext(ctx, "GET", "http://example.com", nil)
	if err != nil {
		t.Fatalf(`http.NewRequestWithContext(ctx, "GET", "http://example.com", nil) failed with %v; want success`, err)
	}
	annotated, err := runtime.AnnotateIncomingContext(ctx, runtime.NewServeMux(runtime.WithMetadata(md1), runtime.WithMetadata(md2)), request, expectedRPCName)
	if err != nil {
		t.Errorf("runtime.AnnotateIncomingContext(ctx, %#v) failed with %v; want success", request, err)
		return
	}
	actual, _ := metadata.FromIncomingContext(annotated)
	for key, e := range expected {
		if a, ok := actual[key]; !ok || !reflect.DeepEqual(e, a) {
			t.Errorf("metadata.MD[%s] = %v; want %v", key, a, e)
		}
	}
	if m, ok := runtime.RPCMethod(annotated); !ok {
		t.Errorf("runtime.RPCMethod(annotated) failed with no value; want %s", expectedRPCName)
	} else if m != expectedRPCName {
		t.Errorf("runtime.RPCMethod(annotated) failed with %s; want %s", m, expectedRPCName)
	}
}

// benchAnnotateRequest is a request shaped like one a browser or a service mesh sends: a
// handful of permanent headers the default matcher forwards, one Grpc-Metadata- header, a Host
// and a RemoteAddr. Every one of those feeds annotateContext.
func benchAnnotateRequest() *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/echo", nil)
	req.Host = "api.example.com"
	req.RemoteAddr = "192.0.2.10:54321"
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Authorization", "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "session=abc123; csrf=def456")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("X-Request-Id", "req-0123456789abcdef")
	req.Header.Set("Grpc-Metadata-Tenant", "acme")
	return req
}

// BenchmarkAnnotateContext measures the per-request conversion of HTTP headers into gRPC
// metadata. Every request served by a generated handler goes through it exactly once, so
// whatever it allocates is paid per request.
func BenchmarkAnnotateContext(b *testing.B) {
	mux := runtime.NewServeMux()
	req := benchAnnotateRequest()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := runtime.AnnotateContext(ctx, mux, req, "/bench.Service/Echo", runtime.WithHTTPPathPattern("/v1/echo")); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkAnnotateContextWithAnnotator covers the path where a metadata annotator is
// registered, so that the join of annotator metadata over header metadata stays measured.
func BenchmarkAnnotateContextWithAnnotator(b *testing.B) {
	annotator := func(context.Context, *http.Request) metadata.MD {
		return metadata.Pairs("x-tenant-tier", "gold")
	}
	mux := runtime.NewServeMux(runtime.WithMetadata(annotator))
	req := benchAnnotateRequest()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := runtime.AnnotateContext(ctx, mux, req, "/bench.Service/Echo", runtime.WithHTTPPathPattern("/v1/echo")); err != nil {
			b.Fatal(err)
		}
	}
}
