package runtime

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/httprule"
)

func mustCompilePattern(t testing.TB, tmpl string, opts ...PatternOpt) Pattern {
	t.Helper()
	compiler, err := httprule.Parse(tmpl)
	if err != nil {
		t.Fatalf("httprule.Parse(%q): %v", tmpl, err)
	}
	tp := compiler.Compile()
	pat, err := NewPatternWithOptions(tp.Version, tp.OpCodes, tp.Pool, tp.Verb, opts...)
	if err != nil {
		t.Fatalf("NewPatternWithOptions(%q): %v", tmpl, err)
	}
	return pat
}

// withoutRouteIndex returns a shallow copy of s with routeIndexes disabled so
// tests and benchmarks can compare directly against the pre-index linear scan.
func withoutRouteIndex(s *ServeMux) *ServeMux {
	cloned := *s
	cloned.routeIndexes = nil
	return &cloned
}

func TestServeMuxRouteIndexMatchesLinearScan(t *testing.T) {
	patterns := []struct {
		method string
		tmpl   string
		opts   []PatternOpt
	}{
		{http.MethodGet, "/v1/projects/{project}/things/{id}", nil},
		{http.MethodGet, "/v1/projects/{project}/things/{id}:cancel", nil},
		{http.MethodGet, "/v1/projects/{project}/things/special:cancel", nil},
		{http.MethodGet, "/v1/projects/{project}/things/special", nil},
		{http.MethodGet, "/v1/projects/{project}/colon:sub:verb", nil},
		{http.MethodGet, "/v1/files/{path=**}", nil},
		{http.MethodGet, "/v1/strict/{path=**}", []PatternOpt{WithStrictDeepWildcard()}},
		{http.MethodGet, "/v1/tail/{path=**}/meta", nil},
		{http.MethodGet, "/v1/deepverb/{path=**}:export", nil},
		{http.MethodGet, "/v1/deepverb/fixed:export", nil},
		{http.MethodGet, "/v1/{name=shelves/*/books/*}", nil},
		{http.MethodGet, "/v1/{name=shelves/*/books/*}:archive", nil},
		{http.MethodGet, "/v1/overlap/{a}/{b}", nil},
		{http.MethodGet, "/v1/overlap/{x}/{y}", nil}, // newer registration must win
		{http.MethodPost, "/v1/projects/{project}/things/{id}", nil},
		{http.MethodPost, "/v1/items:batchGet", nil},
		{http.MethodDelete, "/v1/onlydelete/{id}", nil},
		{http.MethodGet, "/", nil},
	}

	// Add 200 distinct routes to exercise non-trivial trie fan-out, plus 20
	// overlapping wildcard patterns to exercise the >16 sort path.
	for i := 0; i < 200; i++ {
		patterns = append(patterns, struct {
			method string
			tmpl   string
			opts   []PatternOpt
		}{
			method: http.MethodGet,
			tmpl:   fmt.Sprintf("/v1/projects/{project}/res%d/{id}", i),
		})
	}
	for i := 0; i < 20; i++ {
		patterns = append(patterns, struct {
			method string
			tmpl   string
			opts   []PatternOpt
		}{
			method: http.MethodGet,
			tmpl:   fmt.Sprintf("/v1/many/{p%d}", i),
		})
	}

	modes := []UnescapingMode{
		UnescapingModeLegacy,
		UnescapingModeAllExceptReserved,
		UnescapingModeAllExceptSlash,
		UnescapingModeAllCharacters,
	}

	requests := []struct {
		method      string
		path        string
		rawPath     string
		contentType string
		override    string
	}{
		{http.MethodGet, "/", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/things/t1", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/things/t1:cancel", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/things/special:cancel", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/things/special", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/things/:cancel", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/colon:sub:verb", "", "", ""},
		{http.MethodGet, "/v1/files", "", "", ""},
		{http.MethodGet, "/v1/files/a/b/c", "", "", ""},
		{http.MethodGet, "/v1/strict", "", "", ""},
		{http.MethodGet, "/v1/strict/a/b", "", "", ""},
		{http.MethodGet, "/v1/tail/a/b/meta", "", "", ""},
		{http.MethodGet, "/v1/tail/meta", "", "", ""},
		{http.MethodGet, "/v1/deepverb:export", "", "", ""},
		{http.MethodGet, "/v1/deepverb/a/b:export", "", "", ""},
		{http.MethodGet, "/v1/deepverb/fixed:export", "", "", ""},
		{http.MethodGet, "/v1/shelves/s1/books/b1", "", "", ""},
		{http.MethodGet, "/v1/shelves/s1/books/b1:archive", "", "", ""},
		{http.MethodGet, "/v1/overlap/one/two", "", "", ""},
		{http.MethodGet, "/v1/many/item", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/res0/id0", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/res199/id199", "", "", ""},
		{http.MethodGet, "/v1/projects/p1/unknown/id", "", "", ""},       // 404
		{http.MethodGet, "/v1/onlydelete/42", "", "", ""},                // 405
		{http.MethodPut, "/v1/projects/p1/things/t1", "", "", ""},        // 405
		{http.MethodPost, "/v1/items:batchGet", "", "", ""},              // exact verb
		{http.MethodPost, "/v1/projects/p1/res5/abc", "", "application/x-www-form-urlencoded", ""},
		{http.MethodPost, "/v1/projects/p1/res5/abc", "", "application/x-www-form-urlencoded", "GET"},
		{http.MethodGet, "/v1/projects/p1/things//escaped", "/v1/projects/p1/things/%2Fescaped", "", ""},
		{http.MethodGet, "/v1/projects/p1/things/bad%ZZescape", "/v1/projects/p1/things/bad%ZZescape", "", ""}, // malformed escape -> 400
	}

	for _, mode := range modes {
		mux := NewServeMux(WithUnescapingMode(mode))
		for i, p := range patterns {
			idx := i
			tmpl := p.tmpl
			mux.Handle(p.method, mustCompilePattern(t, tmpl, p.opts...), func(w http.ResponseWriter, r *http.Request, params map[string]string) {
				w.Header().Set("X-Handler-Idx", fmt.Sprintf("%d", idx))
				w.Header().Set("X-Template", tmpl)
				for k, v := range params {
					w.Header().Set("X-Param-"+k, v)
				}
				w.WriteHeader(http.StatusOK)
			})
		}
		linearMux := withoutRouteIndex(mux)

		for _, tc := range requests {
			makeReq := func() *http.Request {
				req := &http.Request{
					Method: tc.method,
					Host:   "example.com",
					URL: &url.URL{
						Scheme:  "http",
						Host:    "example.com",
						Path:    tc.path,
						RawPath: tc.rawPath,
					},
					Header: make(http.Header),
					Body:   io.NopCloser(strings.NewReader("a=1")),
				}
				if tc.contentType != "" {
					req.Header.Set("Content-Type", tc.contentType)
				}
				if tc.override != "" {
					req.Header.Set("X-Http-Method-Override", tc.override)
				}
				return req
			}

			gotRec := httptest.NewRecorder()
			mux.ServeHTTP(gotRec, makeReq())

			wantRec := httptest.NewRecorder()
			linearMux.ServeHTTP(wantRec, makeReq())

			if gotRec.Code != wantRec.Code {
				t.Fatalf("mode=%v %s %s (raw=%s): status got=%d want=%d (got body=%q want body=%q)",
					mode, tc.method, tc.path, tc.rawPath, gotRec.Code, wantRec.Code, gotRec.Body.String(), wantRec.Body.String())
			}
			if gotRec.Header().Get("X-Handler-Idx") != wantRec.Header().Get("X-Handler-Idx") {
				t.Fatalf("mode=%v %s %s: handler got=%q(%s) want=%q(%s)",
					mode, tc.method, tc.path,
					gotRec.Header().Get("X-Handler-Idx"), gotRec.Header().Get("X-Template"),
					wantRec.Header().Get("X-Handler-Idx"), wantRec.Header().Get("X-Template"))
			}
			for k, wantVals := range wantRec.Header() {
				if strings.HasPrefix(k, "X-Param-") && gotRec.Header().Get(k) != wantVals[0] {
					t.Fatalf("mode=%v %s %s: param %s got=%q want=%q",
						mode, tc.method, tc.path, k, gotRec.Header().Get(k), wantVals[0])
				}
			}
		}
	}
}

func TestServeMuxRouteIndexMiddlewareRewrapAndConcurrency(t *testing.T) {
	mw := func(next HandlerFunc) HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request, pathParams map[string]string) {
			w.Header().Set("X-MW", "applied")
			next(w, r, pathParams)
		}
	}
	earlyRegister := func(mux *ServeMux) {
		mux.Handle(http.MethodGet, mustCompilePattern(t, "/v1/early/{id}"), func(w http.ResponseWriter, r *http.Request, params map[string]string) {
			w.Header().Set("X-ID", params["id"])
			w.WriteHeader(http.StatusOK)
		})
	}

	// Register route option BEFORE WithMiddlewares so NewServeMux rewraps in place.
	mux := NewServeMux(earlyRegister, WithMiddlewares(mw))
	for i := 0; i < 64; i++ {
		idx := i
		mux.Handle(http.MethodGet, mustCompilePattern(t, fmt.Sprintf("/v1/r%d/{id}", i)), func(w http.ResponseWriter, r *http.Request, params map[string]string) {
			w.Header().Set("X-Route", fmt.Sprintf("%d:%s", idx, params["id"]))
			w.WriteHeader(http.StatusOK)
		})
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.com/v1/early/42", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-MW") != "applied" || rec.Header().Get("X-ID") != "42" {
		t.Fatalf("rewrapped early route mismatch: code=%d mw=%q id=%q", rec.Code, rec.Header().Get("X-MW"), rec.Header().Get("X-ID"))
	}

	var wg sync.WaitGroup
	errCh := make(chan string, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 64; i++ {
				target := fmt.Sprintf("http://example.com/v1/r%d/w%d", i, worker)
				r := httptest.NewRecorder()
				mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, target, nil))
				want := fmt.Sprintf("%d:w%d", i, worker)
				if r.Code != http.StatusOK || r.Header().Get("X-Route") != want || r.Header().Get("X-MW") != "applied" {
					select {
					case errCh <- fmt.Sprintf("worker=%d i=%d code=%d route=%q mw=%q", worker, i, r.Code, r.Header().Get("X-Route"), r.Header().Get("X-MW")):
					default:
					}
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}
}

func BenchmarkServeMux1000Routes(b *testing.B) {
	mux := NewServeMux()
	noop := func(w http.ResponseWriter, r *http.Request, _ map[string]string) {
		w.WriteHeader(http.StatusOK)
	}
	for i := 0; i < 1000; i++ {
		mux.Handle(http.MethodGet, mustCompilePattern(b, fmt.Sprintf("/v1/projects/{project}/things%d/{id}", i)), noop)
	}
	linearMux := withoutRouteIndex(mux)

	cases := []struct {
		name   string
		method string
		path   string
		target *ServeMux
	}{
		{"Indexed/EarlyRoute", http.MethodGet, "/v1/projects/p/things0/abc", mux},
		{"Indexed/LateRoute", http.MethodGet, "/v1/projects/p/things999/abc", mux},
		{"Indexed/NotFound", http.MethodGet, "/v1/projects/p/unknown/abc", mux},
		{"Indexed/MethodNotAllowed", http.MethodDelete, "/v1/projects/p/things0/abc", mux},
		{"Linear/EarlyRoute", http.MethodGet, "/v1/projects/p/things0/abc", linearMux},
		{"Linear/LateRoute", http.MethodGet, "/v1/projects/p/things999/abc", linearMux},
		{"Linear/NotFound", http.MethodGet, "/v1/projects/p/unknown/abc", linearMux},
		{"Linear/MethodNotAllowed", http.MethodDelete, "/v1/projects/p/things0/abc", linearMux},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequest(tc.method, "http://example.com"+tc.path, nil)
			rec := httptest.NewRecorder()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rec.Code = 0
				tc.target.ServeHTTP(rec, req)
			}
		})
	}
}
