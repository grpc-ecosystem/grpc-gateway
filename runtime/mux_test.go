package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

func TestMuxServeHTTP(t *testing.T) {
	type stubPattern struct {
		method string
		ops    []int
		pool   []string
		verb   string
	}
	for i, spec := range []struct {
		patterns []stubPattern

		reqMethod string
		reqPath   string
		headers   map[string]string

		// reqRawPath, if set, replaces the RawPath net/url derived from reqPath.
		reqRawPath string

		respStatus  int
		respContent string

		disablePathLengthFallback bool
		unescapingMode            runtime.UnescapingMode
	}{
		{
			patterns:   nil,
			reqMethod:  "GET",
			reqPath:    "/",
			respStatus: http.StatusNotFound,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod:   "GET",
			reqPath:     "/foo",
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod:  "GET",
			reqPath:    "/bar",
			respStatus: http.StatusNotFound,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpPush), 0},
				},
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod:   "GET",
			reqPath:     "/foo",
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod:   "POST",
			reqPath:     "/foo",
			respStatus:  http.StatusOK,
			respContent: "POST /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod:  "DELETE",
			reqPath:    "/foo",
			respStatus: http.StatusNotImplemented,
		},
		{
			patterns: []stubPattern{
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
					verb:   "archive",
				},
			},
			reqMethod:  "DELETE",
			reqPath:    "/foo/bar:archive",
			respStatus: http.StatusNotImplemented,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "PUT",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded; charset=UTF-8",
			},
			respStatus: http.StatusNotImplemented,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded; charset",
			},
			respStatus: http.StatusNotImplemented,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			},
			respStatus:                http.StatusNotImplemented,
			disablePathLengthFallback: true,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			},
			respStatus:                http.StatusOK,
			respContent:               "POST /foo",
			disablePathLengthFallback: true,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type":           "application/x-www-form-urlencoded",
				"X-HTTP-Method-Override": "GET",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type":           "application/x-www-form-urlencoded; charset=UTF-8",
				"X-HTTP-Method-Override": "GET",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo",
		},
		{
			patterns: []stubPattern{
				{
					method: "DELETE",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
				{
					method: "PUT",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
				{
					method: "PATCH",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			},
			respStatus: http.StatusNotImplemented,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus: http.StatusNotImplemented,
		},
		{
			patterns: []stubPattern{
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
					verb:   "bar",
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo:bar",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:  http.StatusOK,
			respContent: "POST /foo:bar",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
				},
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
					verb:   "verb",
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/bar:verb",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo/{id=*}:verb",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/bar",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo/{id=*}",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/bar:123",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:  http.StatusOK,
			respContent: "GET /foo/{id=*}",
		},
		{
			patterns: []stubPattern{
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
				},
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
					verb:   "verb",
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo/bar:verb",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:  http.StatusOK,
			respContent: "POST /foo/{id=*}:verb",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0},
					pool:   []string{"foo"},
				},
			},
			reqMethod: "POST",
			reqPath:   "foo",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus: http.StatusBadRequest,
		},
		{
			patterns: []stubPattern{
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
				},
				{
					method: "POST",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1, int(utilities.OpCapture), 1},
					pool:   []string{"foo", "id"},
					verb:   "verb:subverb",
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo/bar:verb:subverb",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:  http.StatusOK,
			respContent: "POST /foo/{id=*}:verb:subverb",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 1, int(utilities.OpCapture), 1, int(utilities.OpLitPush), 2},
					pool:   []string{"foo", "id", "bar"},
				},
			},
			reqMethod: "POST",
			reqPath:   "/foo/404%2fwith%2Fspace/bar",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusNotFound,
			unescapingMode: runtime.UnescapingModeLegacy,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpPush), 0,
						int(utilities.OpConcatN), 1,
						int(utilities.OpCapture), 1,
						int(utilities.OpLitPush), 2},
					pool: []string{"foo", "id", "bar"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/success%2fwith%2Fspace/bar",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusOK,
			unescapingMode: runtime.UnescapingModeAllExceptReserved,
			respContent:    "GET /foo/{id=*}/bar",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpPush), 0,
						int(utilities.OpConcatN), 1,
						int(utilities.OpCapture), 1,
						int(utilities.OpLitPush), 2},
					pool: []string{"foo", "id", "bar"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/success%2fwith%2Fspace/bar",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusNotFound,
			unescapingMode: runtime.UnescapingModeAllCharacters,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpPush), 0,
						int(utilities.OpConcatN), 1,
						int(utilities.OpCapture), 1,
						int(utilities.OpLitPush), 2},
					pool: []string{"foo", "id", "bar"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/success%2fwith%2Fspace/bar",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusNotFound,
			unescapingMode: runtime.UnescapingModeLegacy,
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpPushM), 0,
						int(utilities.OpConcatN), 1,
						int(utilities.OpCapture), 1,
					},
					pool: []string{"foo", "id", "bar"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/success%2fwith%2Fspace",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusOK,
			unescapingMode: runtime.UnescapingModeAllExceptReserved,
			respContent:    "GET /foo/{id=**}",
		},
		{
			patterns: []stubPattern{
				{
					method: "POST",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpLitPush), 1,
						int(utilities.OpLitPush), 2,
						int(utilities.OpPush), 0,
						int(utilities.OpConcatN), 2,
						int(utilities.OpCapture), 3,
					},
					pool: []string{"api", "v1", "organizations", "name"},
					verb: "action",
				},
			},
			reqMethod: "POST",
			reqPath:   "/api/v1/" + url.QueryEscape("organizations/foo") + ":action",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusOK,
			unescapingMode: runtime.UnescapingModeAllCharacters,
			respContent:    "POST /api/v1/{name=organizations/*}:action",
		},
		{
			patterns: []stubPattern{
				{
					method: "POST",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpLitPush), 1,
						int(utilities.OpLitPush), 2,
					},
					pool: []string{"api", "v1", "organizations"},
					verb: "verb",
				},
				{
					method: "POST",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpLitPush), 1,
						int(utilities.OpLitPush), 2,
					},
					pool: []string{"api", "v1", "organizations"},
					verb: "",
				},
				{
					method: "POST",
					ops: []int{
						int(utilities.OpLitPush), 0,
						int(utilities.OpLitPush), 1,
						int(utilities.OpLitPush), 2,
					},
					pool: []string{"api", "v1", "dummies"},
					verb: "verb",
				},
			},
			reqMethod: "POST",
			reqPath:   "/api/v1/organizations:verb",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusOK,
			unescapingMode: runtime.UnescapingModeAllCharacters,
			respContent:    "POST /api/v1/organizations:verb",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1},
					pool:   []string{"foo", "id"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/%25",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			respStatus:     http.StatusOK,
			unescapingMode: runtime.UnescapingModeAllExceptReserved,
			respContent:    "GET /foo/*",
		},
		{
			patterns: []stubPattern{
				{
					method: "GET",
					ops:    []int{int(utilities.OpLitPush), 0, int(utilities.OpPush), 0, int(utilities.OpConcatN), 1},
					pool:   []string{"foo", "id"},
				},
			},
			reqMethod: "GET",
			reqPath:   "/foo/%25",
			headers: map[string]string{
				"Content-Type": "application/json",
			},
			// net/url rejects a malformed escape before the request gets to the
			// mux, so the only way to reach one is a RawPath set by hand.
			reqRawPath:     "/foo/%",
			respStatus:     http.StatusBadRequest,
			unescapingMode: runtime.UnescapingModeAllExceptReserved,
			respContent:    `{"code":2,"message":"malformed path escape \"%\"","details":[]}`,
		},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			var opts []runtime.ServeMuxOption
			opts = append(opts, runtime.WithUnescapingMode(spec.unescapingMode))
			if spec.disablePathLengthFallback {
				opts = append(opts,
					runtime.WithDisablePathLengthFallback(),
				)
			}
			mux := runtime.NewServeMux(opts...)
			for _, p := range spec.patterns {
				func(p stubPattern) {
					pat, err := runtime.NewPattern(1, p.ops, p.pool, p.verb)
					if err != nil {
						t.Fatalf("runtime.NewPattern(1, %#v, %#v, %q) failed with %v; want success", p.ops, p.pool, p.verb, err)
					}
					mux.Handle(p.method, pat, func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
						_, _ = fmt.Fprintf(w, "%s %s", p.method, pat.String())
					})
				}(p)
			}

			reqUrl := fmt.Sprintf("https://host.example%s", spec.reqPath)
			ctx := context.Background()
			r, err := http.NewRequestWithContext(ctx, spec.reqMethod, reqUrl, bytes.NewReader(nil))
			if err != nil {
				t.Fatalf("http.NewRequest(%q, %q, nil) failed with %v; want success", spec.reqMethod, reqUrl, err)
			}
			for name, value := range spec.headers {
				r.Header.Set(name, value)
			}
			if spec.reqRawPath != "" {
				r.URL.RawPath = spec.reqRawPath
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)

			if got, want := w.Code, spec.respStatus; got != want {
				t.Errorf("w.Code = %d; want %d; patterns=%v; req=%v", got, want, spec.patterns, r)
			}
			if spec.respContent != "" {
				got, want := w.Body.String(), spec.respContent
				var gotJSON, wantJSON map[string]any
				if json.Unmarshal([]byte(got), &gotJSON) == nil && json.Unmarshal([]byte(want), &wantJSON) == nil {
					if !reflect.DeepEqual(gotJSON, wantJSON) {
						t.Errorf("w.Body = %q; want %q; patterns=%v; req=%v", got, want, spec.patterns, r)
					}
				} else if got != want {
					t.Errorf("w.Body = %q; want %q; patterns=%v; req=%v", got, want, spec.patterns, r)
				}
			}
		})
	}
}

func TestServeHTTP_WithMethodOverrideAndFormParsing(t *testing.T) {
	r := httptest.NewRequest("POST", "/foo", strings.NewReader("bar=hoge"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-HTTP-Method-Override", "GET")
	w := httptest.NewRecorder()

	runtime.NewServeMux().ServeHTTP(w, r)

	if r.FormValue("bar") != "hoge" {
		t.Error("form is not parsed")
	}
}

func TestServeHTTP_PathLengthFallbackPrefersGET(t *testing.T) {
	mux := runtime.NewServeMux()
	for _, m := range []string{"GET", "DELETE", "PUT", "PATCH"} {
		m := m
		if err := mux.HandlePath(m, "/foo", func(w http.ResponseWriter, r *http.Request, _ map[string]string) {
			_, _ = fmt.Fprint(w, m)
		}); err != nil {
			t.Fatalf("mux.HandlePath(%q, %q) failed with %v; want success", m, "/foo", err)
		}
	}

	// The other methods are searched in map order, so repeat to make a
	// lucky ordering unlikely to hide a regression.
	for i := 0; i < 100; i++ {
		r := httptest.NewRequest("POST", "/foo", strings.NewReader("bar=hoge"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("w.Code = %d; want %d; body=%q", got, want, w.Body.String())
		}
		if got, want := w.Body.String(), "GET"; got != want {
			t.Fatalf("w.Body = %q; want %q", got, want)
		}
	}
}

var defaultHeaderMatcherTests = []struct {
	name     string
	in       string
	outValue string
	outValid bool
}{
	{
		"permanent HTTP header should return prefixed",
		"Accept",
		"grpcgateway-Accept",
		true,
	},
	{
		"key prefixed with MetadataHeaderPrefix should not return",
		"Grpc-Metadata-Custom-Header",
		"",
		false,
	},
	{
		"non-permanent HTTP header key without prefix should not return",
		"Custom-Header",
		"",
		false,
	},
}

func TestDefaultHeaderMatcher(t *testing.T) {
	for _, tt := range defaultHeaderMatcherTests {
		t.Run(tt.name, func(t *testing.T) {
			out, valid := runtime.DefaultHeaderMatcher(tt.in)
			if out != tt.outValue {
				t.Errorf("got %v, want %v", out, tt.outValue)
			}
			if valid != tt.outValid {
				t.Errorf("got %v, want %v", valid, tt.outValid)
			}
		})
	}
}

var legacyHeaderMatcherTests = []struct {
	name     string
	in       string
	outValue string
	outValid bool
}{
	{
		"permanent HTTP header should return prefixed",
		"Accept",
		"grpcgateway-Accept",
		true,
	},
	{
		"key prefixed with MetadataHeaderPrefix should return without the prefix",
		"Grpc-Metadata-Custom-Header",
		"Custom-Header",
		true,
	},
	{
		"non-permanent HTTP header key without prefix should not return",
		"Custom-Header",
		"",
		false,
	},
	{
		"key stripping into the reserved grpcgateway- namespace should not return",
		"Grpc-Metadata-grpcgateway-Host",
		"",
		false,
	},
}

func TestLegacyHeaderMatcher(t *testing.T) {
	for _, tt := range legacyHeaderMatcherTests {
		t.Run(tt.name, func(t *testing.T) {
			out, valid := runtime.LegacyHeaderMatcher(tt.in)
			if out != tt.outValue {
				t.Errorf("got %v, want %v", out, tt.outValue)
			}
			if valid != tt.outValid {
				t.Errorf("got %v, want %v", valid, tt.outValid)
			}
		})
	}
}

var defaultRouteMatcherTests = []struct {
	name   string
	method string
	path   string
	valid  bool
}{
	{
		"Test route /",
		"GET",
		"/",
		true,
	},
	{
		"Simple Endpoint",
		"GET",
		"/v1/{bucket}/do:action",
		true,
	},
	{
		"Complex Endpoint",
		"POST",
		"/v1/b/{bucket_name=buckets/*}/o/{name}",
		true,
	},
	{
		"Wildcard Endpoint",
		"GET",
		"/v1/endpoint/*",
		true,
	},
	{
		"Invalid Endpoint",
		"POST",
		"v1/b/:name/do",
		false,
	},
}

// Regression test for #7866: which handler answers a request whose last path component carries a
// ":verb" suffix must not depend on the order the patterns were registered in.
func kindOf(pattern string) string {
	if strings.HasSuffix(pattern, ":cancel") || strings.HasSuffix(pattern, ":verify") {
		return "verb"
	}
	return "variable"
}

func TestServeMux_VerbPatternTakesPrecedenceOverVerblessVariable(t *testing.T) {
	tests := []struct {
		name    string
		first   string
		second  string
		reqPath string
		wantHit string
	}{
		{"verb registered first", "/v1/{name}:cancel", "/v1/{id}", "/v1/foo:cancel", "verb"},
		{"verb registered second", "/v1/{id}", "/v1/{name}:cancel", "/v1/foo:cancel", "verb"},
		{"no verb suffix, verbless pattern answers", "/v1/{name}:cancel", "/v1/{id}", "/v1/foo", "variable"},
		{"multi-segment verb registered first", "/v1/{name=users/*}:verify", "/v1/{id=users/*}", "/v1/users/bob:verify", "verb"},
		{"multi-segment verb registered second", "/v1/{id=users/*}", "/v1/{name=users/*}:verify", "/v1/users/bob:verify", "verb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hitName atomic.Value
			serve := func(name string) runtime.HandlerFunc {
				return func(_ http.ResponseWriter, _ *http.Request, _ map[string]string) {
					hitName.Store(name)
				}
			}
			mux := runtime.NewServeMux()
			regs := [2]struct {
				pattern string
				name    string
			}{
				{tt.first, kindOf(tt.first)},
				{tt.second, kindOf(tt.second)},
			}
			for _, reg := range regs {
				if err := mux.HandlePath(http.MethodGet, reg.pattern, serve(reg.name)); err != nil {
					t.Fatalf("mux.HandlePath(%q) failed with %v; want success", reg.pattern, err)
				}
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.reqPath, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("mux.ServeHTTP(%q) returned %d; want %d", tt.reqPath, w.Code, http.StatusOK)
			}
			if got, _ := hitName.Load().(string); got != tt.wantHit {
				t.Errorf("handler reached %q; want %q", got, tt.wantHit)
			}
		})
	}
}

func TestServeMux_HandlePath(t *testing.T) {
	mux := runtime.NewServeMux()
	testFn := func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
	}
	for _, tt := range defaultRouteMatcherTests {
		t.Run(tt.name, func(t *testing.T) {
			err := mux.HandlePath(tt.method, tt.path, testFn)
			if tt.valid && err != nil {
				t.Errorf("The route %v with method %v and path %v invalid, got %v", tt.name, tt.method, tt.path, err)
			}
			if !tt.valid && err == nil {
				t.Errorf("The route %v with method %v and path %v should be invalid", tt.name, tt.method, tt.path)
			}
		})
	}
}

func TestServeMux_HandlePathStrictDeepWildcard(t *testing.T) {
	tests := []struct {
		name       string
		opts       []runtime.ServeMuxOption
		path       string
		wantStatus int
		wantParam  string
	}{
		{
			name:       "default permits zero segments",
			path:       "/v3/files",
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "strict rejects zero segments",
			opts:       []runtime.ServeMuxOption{runtime.WithStrictDeepWildcardMatching()},
			path:       "/v3/files",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "strict permits trailing empty segment",
			opts:       []runtime.ServeMuxOption{runtime.WithStrictDeepWildcardMatching()},
			path:       "/v3/files/",
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "strict permits non-empty segment",
			opts:       []runtime.ServeMuxOption{runtime.WithStrictDeepWildcardMatching()},
			path:       "/v3/files/a.txt",
			wantStatus: http.StatusNoContent,
			wantParam:  "a.txt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := runtime.NewServeMux(tt.opts...)
			var gotParam string
			if err := mux.HandlePath(http.MethodGet, "/v3/files/{path=**}", func(w http.ResponseWriter, _ *http.Request, pathParams map[string]string) {
				gotParam = pathParams["path"]
				w.WriteHeader(http.StatusNoContent)
			}); err != nil {
				t.Fatalf("mux.HandlePath failed: %v", err)
			}

			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if got, want := w.Code, tt.wantStatus; got != want {
				t.Errorf("status = %d; want %d", got, want)
			}
			if got, want := gotParam, tt.wantParam; got != want {
				t.Errorf("path parameter = %q; want %q", got, want)
			}
		})
	}
}

var healthCheckTests = []struct {
	name           string
	code           codes.Code
	status         grpc_health_v1.HealthCheckResponse_ServingStatus
	httpStatusCode int
}{
	{
		"Test grpc error code",
		codes.NotFound,
		grpc_health_v1.HealthCheckResponse_UNKNOWN,
		http.StatusNotFound,
	},
	{
		"Test HealthCheckResponse_SERVING",
		codes.OK,
		grpc_health_v1.HealthCheckResponse_SERVING,
		http.StatusOK,
	},
	{
		"Test HealthCheckResponse_NOT_SERVING",
		codes.OK,
		grpc_health_v1.HealthCheckResponse_NOT_SERVING,
		http.StatusServiceUnavailable,
	},
	{
		"Test HealthCheckResponse_UNKNOWN",
		codes.OK,
		grpc_health_v1.HealthCheckResponse_UNKNOWN,
		http.StatusServiceUnavailable,
	},
	{
		"Test HealthCheckResponse_SERVICE_UNKNOWN",
		codes.OK,
		grpc_health_v1.HealthCheckResponse_SERVICE_UNKNOWN,
		http.StatusNotFound,
	},
}

func TestWithHealthzEndpoint_codes(t *testing.T) {
	for _, tt := range healthCheckTests {
		t.Run(tt.name, func(t *testing.T) {
			mux := runtime.NewServeMux(runtime.WithHealthzEndpoint(&dummyHealthCheckClient{status: tt.status, code: tt.code}))

			r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			rr := httptest.NewRecorder()

			mux.ServeHTTP(rr, r)

			if rr.Code != tt.httpStatusCode {
				t.Errorf(
					"result http status code for grpc code %q and status %q should be %d, got %d",
					tt.code, tt.status, tt.httpStatusCode, rr.Code,
				)
			}
		})
	}
}

func TestWithHealthEndpointAt_consistentWithHealthz(t *testing.T) {
	const endpointPath = "/healthz"

	r := httptest.NewRequest(http.MethodGet, endpointPath, nil)

	for _, tt := range healthCheckTests {
		tt := tt

		t.Run(tt.name, func(t *testing.T) {
			client := &dummyHealthCheckClient{
				status: tt.status,
				code:   tt.code,
			}

			w := httptest.NewRecorder()

			runtime.NewServeMux(
				runtime.WithHealthEndpointAt(client, endpointPath),
			).ServeHTTP(w, r)

			refW := httptest.NewRecorder()

			runtime.NewServeMux(
				runtime.WithHealthzEndpoint(client),
			).ServeHTTP(refW, r)

			if w.Code != refW.Code {
				t.Errorf(
					"result http status code for grpc code %q and status %q should be equal to %d, but got %d",
					tt.code, tt.status, refW.Code, w.Code,
				)
			}
		})
	}
}

func TestWithHealthzEndpoint_serviceParam(t *testing.T) {
	service := "test"

	// trigger error to output service in body
	dummyClient := dummyHealthCheckClient{status: grpc_health_v1.HealthCheckResponse_UNKNOWN, code: codes.Unknown}
	mux := runtime.NewServeMux(runtime.WithHealthzEndpoint(&dummyClient))

	r := httptest.NewRequest(http.MethodGet, "/healthz?service="+service, nil)
	rr := httptest.NewRecorder()

	mux.ServeHTTP(rr, r)

	if !strings.Contains(rr.Body.String(), service) {
		t.Errorf(
			"service query parameter should be translated to HealthCheckRequest: expected %s to contain %s",
			rr.Body.String(), service,
		)
	}
}

func TestWithHealthzEndpoint_header(t *testing.T) {
	for _, tt := range healthCheckTests {
		t.Run(tt.name, func(t *testing.T) {
			mux := runtime.NewServeMux(runtime.WithHealthzEndpoint(&dummyHealthCheckClient{status: tt.status, code: tt.code}))

			r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			rr := httptest.NewRecorder()

			mux.ServeHTTP(rr, r)

			if actualHeader := rr.Header().Get("Content-Type"); actualHeader != "application/json" {
				t.Errorf(
					"result http header Content-Type for grpc code %q and status %q should be application/json, got %s",
					tt.code, tt.status, actualHeader,
				)
			}
		})
	}
}

var _ grpc_health_v1.HealthClient = (*dummyHealthCheckClient)(nil)

type dummyHealthCheckClient struct {
	status grpc_health_v1.HealthCheckResponse_ServingStatus
	code   codes.Code
}

func (g *dummyHealthCheckClient) Check(ctx context.Context, r *grpc_health_v1.HealthCheckRequest, opts ...grpc.CallOption) (*grpc_health_v1.HealthCheckResponse, error) {
	if g.code != codes.OK {
		return nil, status.Error(g.code, r.GetService())
	}

	return &grpc_health_v1.HealthCheckResponse{Status: g.status}, nil
}

func (g *dummyHealthCheckClient) Watch(ctx context.Context, r *grpc_health_v1.HealthCheckRequest, opts ...grpc.CallOption) (grpc_health_v1.Health_WatchClient, error) {
	return nil, status.Error(codes.Unimplemented, "unimplemented")
}
func (g *dummyHealthCheckClient) List(ctx context.Context, r *grpc_health_v1.HealthListRequest, opts ...grpc.CallOption) (*grpc_health_v1.HealthListResponse, error) {
	return nil, status.Error(codes.Unimplemented, "unimplemented")
}

func TestServeMux_HandleMiddlewares(t *testing.T) {
	var mws []int
	mux := runtime.NewServeMux(runtime.WithMiddlewares(
		func(next runtime.HandlerFunc) runtime.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
				mws = append(mws, 1)
				next(w, r, pathParams)
			}
		},
		func(next runtime.HandlerFunc) runtime.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
				mws = append(mws, 2)
				next(w, r, pathParams)
			}
		},
	))
	err := mux.HandlePath("GET", "/test", func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		if len(mws) == 0 {
			t.Errorf("middlewares not called")
		} else if mws[0] != 1 {
			t.Errorf("first middleware is not called first")
		} else if mws[1] != 2 {
			t.Errorf("second middleware is not called the second")
		}
	})
	if err != nil {
		t.Errorf("The route test with method GET and path /test invalid, got %v", err)
	}

	r := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("request not processed")
	}
}

func TestServeMux_HealthEndpointMiddlewaresOptionOrder(t *testing.T) {
	client := &dummyHealthCheckClient{status: grpc_health_v1.HealthCheckResponse_SERVING}
	for _, tt := range []struct {
		name         string
		healthBefore bool
	}{
		{name: "health endpoint before middlewares", healthBefore: true},
		{name: "health endpoint after middlewares", healthBefore: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []int
			mw := func(n int) runtime.Middleware {
				return func(next runtime.HandlerFunc) runtime.HandlerFunc {
					return func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
						calls = append(calls, n)
						next(w, r, pathParams)
					}
				}
			}
			opts := []runtime.ServeMuxOption{runtime.WithMiddlewares(mw(1)), runtime.WithMiddlewares(mw(2))}
			if tt.healthBefore {
				opts = append([]runtime.ServeMuxOption{runtime.WithHealthzEndpoint(client)}, opts...)
			} else {
				opts = append(opts, runtime.WithHealthzEndpoint(client))
			}
			mux := runtime.NewServeMux(opts...)

			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))

			if rr.Code != http.StatusOK {
				t.Errorf("rr.Code = %d; want %d", rr.Code, http.StatusOK)
			}
			if want := []int{1, 2}; !reflect.DeepEqual(calls, want) {
				t.Errorf("middleware calls = %v; want %v", calls, want)
			}
		})
	}
}

func TestServeMux_BareVerbDoesNotDependOnRegistrationOrder(t *testing.T) {
	for _, tt := range []struct {
		name     string
		patterns []string
		want     int
		wantBody string
	}{
		{
			name:     "verb pattern registered last",
			patterns: []string{"/v1/{id}", "/v1/{name}:cancel"},
			want:     http.StatusOK,
			wantBody: "/v1/{id} id=:cancel",
		},
		{
			name:     "verb pattern registered first",
			patterns: []string{"/v1/{name}:cancel", "/v1/{id}"},
			want:     http.StatusOK,
			wantBody: "/v1/{id} id=:cancel",
		},
		{
			name:     "only verb pattern",
			patterns: []string{"/v1/{name}:cancel"},
			want:     http.StatusNotFound,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mux := runtime.NewServeMux()
			for _, p := range tt.patterns {
				p := p
				if err := mux.HandlePath(http.MethodGet, p, func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
					_, _ = fmt.Fprintf(w, "%s id=%s", p, pathParams["id"])
				}); err != nil {
					t.Fatalf("mux.HandlePath(%q) failed with %v; want success", p, err)
				}
			}

			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/:cancel", nil))

			if rr.Code != tt.want {
				t.Errorf("rr.Code = %d; want %d; body=%q", rr.Code, tt.want, rr.Body.String())
			}
			if tt.wantBody != "" && rr.Body.String() != tt.wantBody {
				t.Errorf("rr.Body = %q; want %q", rr.Body.String(), tt.wantBody)
			}
		})
	}
}

func TestServeMux_InjectPattern(t *testing.T) {
	mux := runtime.NewServeMux()
	err := mux.HandlePath("GET", "/test", func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		p, ok := runtime.HTTPPattern(r.Context())
		if !ok {
			t.Errorf("pattern is not injected")
		}
		if p.String() != "/test" {
			t.Errorf("pattern not /test")
		}
	})
	if err != nil {
		t.Errorf("The route test with method GET and path /test invalid, got %v", err)
	}

	r := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("request not processed")
	}
}

func TestServeHTTP_WithDisableHTTPMethodOverride(t *testing.T) {
	// When WithDisableHTTPMethodOverride is set, X-HTTP-Method-Override
	// header should be ignored and the request should match the POST
	// handler directly.
	mux := runtime.NewServeMux(runtime.WithDisableHTTPMethodOverride())

	pat, err := runtime.NewPattern(1, []int{int(utilities.OpLitPush), 0}, []string{"foo"}, "")
	if err != nil {
		t.Fatalf("runtime.NewPattern failed: %v", err)
	}
	mux.Handle("GET", pat, func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		_, _ = fmt.Fprintf(w, "GET /foo")
	})

	postPat, err := runtime.NewPattern(1, []int{int(utilities.OpLitPush), 0}, []string{"foo"}, "")
	if err != nil {
		t.Fatalf("runtime.NewPattern failed: %v", err)
	}
	mux.Handle("POST", postPat, func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		_, _ = fmt.Fprintf(w, "POST /foo")
	})

	r := httptest.NewRequest("POST", "https://host.example/foo", bytes.NewReader(nil))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-HTTP-Method-Override", "GET")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Errorf("w.Code = %d; want %d", got, want)
	}
	if got, want := w.Body.String(), "POST /foo"; got != want {
		t.Errorf("w.Body = %q; want %q", got, want)
	}
}

func TestServeMux_DeepWildcardDoesNotShadowShorterLiteralRoute(t *testing.T) {
	// Regression test for https://github.com/grpc-ecosystem/grpc-gateway/issues/5771:
	// registering both /v3/files (literal) and /v3/files/{path=**} (deep wildcard)
	// must route a bare GET /v3/files to the literal handler, not the wildcard one.
	mux := runtime.NewServeMux(runtime.WithStrictDeepWildcardMatching())

	var shortHandlerCalled, wildcardHandlerCalled bool
	var wildcardPath string

	shortPat, err := runtime.NewPattern(1,
		[]int{int(utilities.OpLitPush), 0, int(utilities.OpLitPush), 1},
		[]string{"v3", "files"}, "")
	if err != nil {
		t.Fatalf("runtime.NewPattern (short) failed: %v", err)
	}
	mux.Handle("GET", shortPat, func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		shortHandlerCalled = true
	})

	wildcardPat, err := runtime.NewPattern(1,
		[]int{
			int(utilities.OpLitPush), 0, int(utilities.OpLitPush), 1,
			int(utilities.OpPushM), 0,
			int(utilities.OpConcatN), 1,
			int(utilities.OpCapture), 2,
		},
		[]string{"v3", "files", "path"}, "")
	if err != nil {
		t.Fatalf("runtime.NewPattern (wildcard) failed: %v", err)
	}
	mux.Handle("GET", wildcardPat, func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
		wildcardHandlerCalled = true
		wildcardPath = pathParams["path"]
	})

	// GET /v3/files (no trailing segment) must hit the literal handler, not the wildcard one.
	r := httptest.NewRequest("GET", "/v3/files", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if !shortHandlerCalled || wildcardHandlerCalled {
		t.Errorf("GET /v3/files: shortHandlerCalled=%v wildcardHandlerCalled=%v; want true, false",
			shortHandlerCalled, wildcardHandlerCalled)
	}

	shortHandlerCalled, wildcardHandlerCalled = false, false

	// GET /v3/files/a.txt must hit the wildcard handler with path=a.txt.
	r = httptest.NewRequest("GET", "/v3/files/a.txt", nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if shortHandlerCalled || !wildcardHandlerCalled || wildcardPath != "a.txt" {
		t.Errorf("GET /v3/files/a.txt: shortHandlerCalled=%v wildcardHandlerCalled=%v wildcardPath=%q; want false, true, %q",
			shortHandlerCalled, wildcardHandlerCalled, wildcardPath, "a.txt")
	}
}

func TestServeMux_PathParamUnescapedOnce(t *testing.T) {
	// net/url leaves RawPath empty when the request path is in its default
	// encoding, which is the case when its only escapes are %25. The mux then
	// routes on Path, which is unescaped already, and must not unescape it a
	// second time: %2541 is the literal "%41", not "A", and %252F is the
	// literal "%2F", not a path separator.
	for _, mode := range []runtime.UnescapingMode{
		runtime.UnescapingModeLegacy,
		runtime.UnescapingModeAllExceptReserved,
		runtime.UnescapingModeAllExceptSlash,
		runtime.UnescapingModeAllCharacters,
	} {
		for _, tt := range []struct {
			reqPath string
			want    string
		}{
			{"/v1/items/100%25", "100%"},
			{"/v1/items/a%2541", "a%41"},
			{"/v1/items/a%252Fb", "a%2Fb"},
			{"/v1/items/%252e%252e%252fadmin", "%2e%2e%2fadmin"},
		} {
			mux := runtime.NewServeMux(runtime.WithUnescapingMode(mode))
			var got string
			err := mux.HandlePath("GET", "/v1/items/{id}", func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
				got = pathParams["id"]
			})
			if err != nil {
				t.Fatalf("mux.HandlePath failed: %v", err)
			}

			r := httptest.NewRequest("GET", tt.reqPath, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusOK || got != tt.want {
				t.Errorf("unescaping mode %d, GET %s: w.Code=%d id=%q; want %d, %q",
					mode, tt.reqPath, w.Code, got, http.StatusOK, tt.want)
			}
		}
	}
}

func TestServeMux_EscapedPathSeparatorHexCase(t *testing.T) {
	// Percent-encoding is case insensitive (RFC 3986, section 6.2.2.1), so %2f
	// and %2F are the same escaped path separator. UnescapingModeAllCharacters
	// splits the request path on an escaped separator, so both spellings have
	// to split it. Otherwise the lowercase form stays inside a component and a
	// single segment capture is handed a value containing a separator.
	for _, escaped := range []string{"%2F", "%2f"} {
		mux := runtime.NewServeMux(runtime.WithUnescapingMode(runtime.UnescapingModeAllCharacters))
		var got string
		err := mux.HandlePath("GET", "/v1/items/{id}", func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
			got = pathParams["id"]
		})
		if err != nil {
			t.Fatalf("mux.HandlePath failed: %v", err)
		}

		reqPath := "/v1/items/%2e%2e" + escaped + "admin"
		r := httptest.NewRequest("GET", reqPath, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s: w.Code=%d id=%q; want %d", reqPath, w.Code, got, http.StatusNotFound)
		}
	}

	// The components an escaped separator splits off are matched literally, in
	// either spelling.
	for _, escaped := range []string{"%2F", "%2f"} {
		mux := runtime.NewServeMux(runtime.WithUnescapingMode(runtime.UnescapingModeAllCharacters))
		var called bool
		err := mux.HandlePath("GET", "/v1/shelves/s1/books", func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
			called = true
		})
		if err != nil {
			t.Fatalf("mux.HandlePath failed: %v", err)
		}

		reqPath := "/v1/shelves" + escaped + "s1" + escaped + "books"
		r := httptest.NewRequest("GET", reqPath, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !called {
			t.Errorf("GET %s: w.Code=%d called=%v; want %d, true", reqPath, w.Code, called, http.StatusOK)
		}
	}
}

func TestServeMux_MultiSegmentVariableKeepsEscapedSeparator(t *testing.T) {
	// google.api.http leaves %2F escaped in a variable spanning several
	// segments, such as {name=projects/*/secrets/*}. Decoding it in one of the
	// "*" segments would bind a name with more segments than the template
	// allows, e.g. a secret version's name on the secret's method.
	for _, mode := range []runtime.UnescapingMode{
		runtime.UnescapingModeAllExceptReserved,
		runtime.UnescapingModeAllExceptSlash,
	} {
		for _, tt := range []struct {
			reqPath string
			want    string
		}{
			{"/v1/projects/p1/secrets/s1%2Fversions%2F3", "projects/p1/secrets/s1%2Fversions%2F3"},
			{"/v1/projects/p1%2fsecrets%2fs2/secrets/s1", "projects/p1%2fsecrets%2fs2/secrets/s1"},
			{"/v1/projects/p1/secrets/a%40b", "projects/p1/secrets/a@b"},
		} {
			mux := runtime.NewServeMux(runtime.WithUnescapingMode(mode))
			var got string
			err := mux.HandlePath("GET", "/v1/{name=projects/*/secrets/*}", func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
				got = pathParams["name"]
			})
			if err != nil {
				t.Fatalf("mux.HandlePath failed: %v", err)
			}

			r := httptest.NewRequest("GET", tt.reqPath, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusOK || got != tt.want {
				t.Errorf("unescaping mode %d, GET %s: w.Code=%d name=%q; want %d, %q",
					mode, tt.reqPath, w.Code, got, http.StatusOK, tt.want)
			}
		}
	}
}

// When no handler for the request's method matches, ServeHTTP tries the
// patterns of the other methods. Rejecting those must not allocate per route.
func TestServeMux_RoutingMissAllocs(t *testing.T) {
	const routes = 100
	mux := runtime.NewServeMux()
	// Patterns that differ only in their verb are all tried.
	for i := 0; i < routes; i++ {
		if err := mux.HandlePath(http.MethodPost, fmt.Sprintf("/v1/{id}:verb%d", i), func(http.ResponseWriter, *http.Request, map[string]string) {}); err != nil {
			t.Fatal(err)
		}
	}
	// The pattern registered first is tried last.
	req := httptest.NewRequest(http.MethodGet, "/v1/abc:verb0", nil)

	var code int
	allocs := testing.AllocsPerRun(100, func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		code = w.Code
	})
	if code != http.StatusNotImplemented {
		t.Errorf("status = %d; want %d", code, http.StatusNotImplemented)
	}
	if allocs >= routes {
		t.Errorf("GET on a mux with %d POST routes: %v allocations; want fewer than one per route", routes, allocs)
	}
}

// Of many handlers, those whose pattern cannot match the path are not tried.
// Trying one whose verb the path ends in allocates.
func TestServeMux_RoutingVerbAllocs(t *testing.T) {
	const routes = 100
	mux := runtime.NewServeMux()
	for i := 0; i < routes; i++ {
		if err := mux.HandlePath(http.MethodPost, fmt.Sprintf("/v1/svc%d/{id}:cancel", i), func(http.ResponseWriter, *http.Request, map[string]string) {}); err != nil {
			t.Fatal(err)
		}
	}
	// These end before the path does.
	for i := range 20 {
		if err := mux.HandlePath(http.MethodPost, fmt.Sprintf("/v1/svc0:action%d", i), func(http.ResponseWriter, *http.Request, map[string]string) {}); err != nil {
			t.Fatal(err)
		}
	}
	// The pattern registered first is last in the order of handlers.
	req := httptest.NewRequest(http.MethodPost, "/v1/svc0/abc:cancel", nil)

	var code int
	allocs := testing.AllocsPerRun(100, func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		code = w.Code
	})
	if code != http.StatusOK {
		t.Errorf("status = %d; want %d", code, http.StatusOK)
	}
	if allocs >= routes {
		t.Errorf("POST on a mux with %d routes: %v allocations; want fewer than one per route", routes, allocs)
	}
}

// A Pattern keeps its own copy of the pool, however many handlers there are.
func TestServeMux_PoolEditedAfterHandle(t *testing.T) {
	for _, others := range []int{0, 100} {
		mux := runtime.NewServeMux()
		for i := range others {
			if err := mux.HandlePath(http.MethodGet, fmt.Sprintf("/other%d", i), func(http.ResponseWriter, *http.Request, map[string]string) {}); err != nil {
				t.Fatal(err)
			}
		}
		pool := []string{"a"}
		pattern := runtime.MustPattern(runtime.NewPattern(1, []int{int(utilities.OpLitPush), 0}, pool, ""))
		mux.Handle(http.MethodGet, pattern, func(http.ResponseWriter, *http.Request, map[string]string) {})
		pool[0] = "b"

		for path, want := range map[string]int{"/a": http.StatusOK, "/b": http.StatusNotFound} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if w.Code != want {
				t.Errorf("GET %s with %d other handlers: status = %d; want %d", path, others, w.Code, want)
			}
		}
	}
}

// A mux with many handlers must answer like the first of them, in the order
// they are tried, that does not answer 404 when it is the only one.
func TestServeMux_ManyHandlersKeepOrder(t *testing.T) {
	var patterns, others []string
	for _, first := range []string{"a", "b", "a:x/b", "{p=*}", "{p=a/*}", "{p=**}", "a/{p=**}", "{p=**}/b"} {
		for _, second := range []string{"", "/a", "/{q}"} {
			for _, verb := range []string{"", ":x", ":x:y"} {
				patterns = append(patterns, "/"+first+second+verb)
			}
		}
	}
	rand.New(rand.NewSource(1)).Shuffle(len(patterns), func(i, j int) {
		patterns[i], patterns[j] = patterns[j], patterns[i]
	})
	for i := range 100 {
		others = append(others, fmt.Sprintf("/other%d", i))
	}
	paths := []string{""}
	for range 3 {
		for _, path := range paths {
			for _, component := range []string{"a", "b", "%62", "%zz"} {
				paths = append(paths, path+"/"+component)
			}
		}
	}

	var called string
	newMux := func(patterns ...string) *runtime.ServeMux {
		mux := runtime.NewServeMux(runtime.WithUnescapingMode(runtime.UnescapingModeAllExceptReserved))
		for _, pattern := range patterns {
			if err := mux.HandlePath(http.MethodGet, pattern, func(_ http.ResponseWriter, _ *http.Request, params map[string]string) {
				called = fmt.Sprint(pattern, params)
			}); err != nil {
				t.Fatal(err)
			}
		}
		return mux
	}
	serve := func(mux *runtime.ServeMux, path string) string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL = &url.URL{Path: path, RawPath: path}
		w := httptest.NewRecorder()
		called = ""
		mux.ServeHTTP(w, req)
		return fmt.Sprint(w.Code, called)
	}

	for group := range slices.Chunk(patterns, 8) {
		many := newMux(append(group[:len(group):len(group)], others...)...)

		// Patterns with a verb go first, and the last registered first among each.
		var verb, verbless []*runtime.ServeMux
		for _, pattern := range slices.Backward(group) {
			if strings.HasSuffix(pattern, ":x") || strings.HasSuffix(pattern, ":y") {
				verb = append(verb, newMux(pattern))
			} else {
				verbless = append(verbless, newMux(pattern))
			}
		}
		alone := append(verb, verbless...)

		for _, path := range paths[1:] {
			for _, suffix := range []string{"", ":x", ":x:y", "/"} {
				want := "404"
				for _, mux := range alone {
					if want = serve(mux, path+suffix); want != "404" {
						break
					}
				}
				if got := serve(many, path+suffix); got != want {
					t.Errorf("%v: GET %s: got %s; want %s", group, path+suffix, got, want)
				}
			}
		}
	}
}

// BenchmarkMuxServeHTTP routes a request whose path splits into many
// components against a mux with many registered patterns, none of which match.
// The routing cost has to stay proportional to the path, not to the path
// multiplied by the number of handlers.
// BenchmarkServeHTTPRouting measures routing against a mux with many registered patterns.
//
// The request is built to match the pattern registered first, which is the one ServeHTTP tries
// last: the handler slice is in reverse registration order. This is what a request pays in the
// worst case and what makes any cost per registered route visible.
// The benchmark is parameterised by route count so that scaling shows up as a changing
// allocs/op rather than hiding inside one number.
func BenchmarkServeHTTPRouting(b *testing.B) {
	for _, routes := range []int{20, 100, 1000} {
		b.Run(fmt.Sprintf("routes=%d", routes), func(b *testing.B) {
			mux := runtime.NewServeMux()
			for i := 0; i < routes; i++ {
				if err := mux.HandlePath(http.MethodPost, fmt.Sprintf("/v1/svc%d/{id}", i),
					func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
						w.WriteHeader(http.StatusOK)
					}); err != nil {
					b.Fatal(err)
				}
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/svc0/abc123", nil)
			req.Header.Set("Content-Type", "application/json")

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				mux.ServeHTTP(httptest.NewRecorder(), req)
			}
		})
	}
}

func BenchmarkMuxServeHTTP(b *testing.B) {
	mux := runtime.NewServeMux()
	for i := 0; i < 100; i++ {
		err := mux.HandlePath(http.MethodGet, fmt.Sprintf("/v1/svc%d/{name}", i), func(http.ResponseWriter, *http.Request, map[string]string) {})
		if err != nil {
			b.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/"+strings.Repeat("/", 1<<20-1), nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mux.ServeHTTP(httptest.NewRecorder(), req)
	}
}
