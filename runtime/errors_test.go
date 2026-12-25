package runtime_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func TestDefaultHTTPError(t *testing.T) {
	ctx := context.Background()

	statusWithDetails, _ := status.New(codes.FailedPrecondition, "failed precondition").WithDetails(
		&errdetails.PreconditionFailure{},
	)

	for i, spec := range []struct {
		err                  error
		status               int
		msg                  string
		marshaler            runtime.Marshaler
		contentType          string
		details              string
		fordwardRespRewriter runtime.ForwardResponseRewriter
		extractMessage       func(*testing.T)
	}{
		{
			err:         errors.New("example error"),
			status:      http.StatusInternalServerError,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "example error",
		},
		{
			err:         status.Error(codes.NotFound, "no such resource"),
			status:      http.StatusNotFound,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "no such resource",
		},
		{
			err:         statusWithDetails.Err(),
			status:      http.StatusBadRequest,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "failed precondition",
			details:     "type.googleapis.com/google.rpc.PreconditionFailure",
		},
		{
			err:         errors.New("example error"),
			status:      http.StatusInternalServerError,
			marshaler:   &CustomMarshaler{&runtime.JSONPb{}},
			contentType: "Custom-Content-Type",
			msg:         "example error",
		},
		{
			err: &runtime.HTTPStatusError{
				HTTPStatus: http.StatusMethodNotAllowed,
				Err:        status.Error(codes.Unimplemented, http.StatusText(http.StatusMethodNotAllowed)),
			},
			status:      http.StatusMethodNotAllowed,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "Method Not Allowed",
		},
		{
			err:         status.Error(codes.InvalidArgument, "example error"),
			status:      http.StatusBadRequest,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "bad request: example error",
			fordwardRespRewriter: func(ctx context.Context, response proto.Message) (any, error) {
				if s, ok := response.(*statuspb.Status); ok && strings.HasPrefix(s.Message, "example") {
					return &statuspb.Status{
						Code:    s.Code,
						Message: "bad request: " + s.Message,
						Details: s.Details,
					}, nil
				}
				return response, nil
			},
		},
		{
			err:         context.DeadlineExceeded,
			status:      http.StatusGatewayTimeout,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "context deadline exceeded",
		},
		{
			err:         fmt.Errorf("query users: %w", context.Canceled),
			status:      499,
			marshaler:   &runtime.JSONPb{},
			contentType: "application/json",
			msg:         "query users: context canceled",
		},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			w := httptest.NewRecorder()
			req, _ := http.NewRequestWithContext(ctx, "", "", nil) // Pass in an empty request to match the signature

			opts := []runtime.ServeMuxOption{}
			if spec.fordwardRespRewriter != nil {
				opts = append(opts, runtime.WithForwardResponseRewriter(spec.fordwardRespRewriter))
			}
			mux := runtime.NewServeMux(opts...)

			runtime.HTTPError(ctx, mux, spec.marshaler, w, req, spec.err)

			if got, want := w.Header().Get("Content-Type"), spec.contentType; got != want {
				t.Errorf(`w.Header().Get("Content-Type") = %q; want %q; on spec.err=%v`, got, want, spec.err)
			}
			if got, want := w.Code, spec.status; got != want {
				t.Errorf("w.Code = %d; want %d", got, want)
			}

			var st statuspb.Status
			if err := spec.marshaler.Unmarshal(w.Body.Bytes(), &st); err != nil {
				t.Errorf("marshaler.Unmarshal(%q, &body) failed with %v; want success", w.Body.Bytes(), err)
				return
			}

			if got, want := st.Message, spec.msg; !strings.Contains(got, want) {
				t.Errorf(`st.Message = %q; want %q; on spec.err=%v`, got, want, spec.err)
			}

			if spec.details != "" {
				if len(st.Details) != 1 {
					t.Errorf(`len(st.Details) = %v; want 1`, len(st.Details))
					return
				}
				if st.Details[0].TypeUrl != spec.details {
					t.Errorf(`details.type_url = %s; want %s`, st.Details[0].TypeUrl, spec.details)
				}
			}
		})
	}
}

// quotaExceeded returns a status with one empty detail of the given type.
func quotaExceeded(detailType string) *status.Status {
	return status.FromProto(&statuspb.Status{
		Code:    int32(codes.ResourceExhausted),
		Message: "quota exceeded",
		Details: []*anypb.Any{{TypeUrl: "type.googleapis.com/" + detailType}},
	})
}

func TestDefaultHTTPErrorKeepsMarshalerContentType(t *testing.T) {
	ctx := runtime.NewServerMetadataContext(context.Background(), runtime.ServerMetadata{
		HeaderMD: metadata.Pairs("content-type", "application/grpc", "x-request-id", "r1"),
	})
	mux := runtime.NewServeMux(runtime.WithOutgoingHeaderMatcher(func(key string) (string, bool) {
		return key, true
	}))
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	runtime.HTTPError(ctx, mux, &runtime.JSONPb{}, w, req, status.Error(codes.NotFound, "no such resource"))

	if got, want := w.Header().Values("Content-Type"), []string{"application/json"}; !slices.Equal(got, want) {
		t.Errorf(`w.Header().Values("Content-Type") = %q; want %q`, got, want)
	}
	if got, want := w.Header().Get("X-Request-Id"), "r1"; got != want {
		t.Errorf(`w.Header().Get("X-Request-Id") = %q; want %q`, got, want)
	}
}

func TestHTTPStreamError(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name             string
		err              error
		expectedStatus   *status.Status
		expectedResponse []byte
	}{
		{
			name:             "Simple error",
			err:              errors.New("simple error"),
			expectedStatus:   status.New(codes.Unknown, "simple error"),
			expectedResponse: []byte(`{"error":{"code":2,"message":"simple error"}}`),
		},
		{
			name:             "Invalid request error",
			err:              status.Error(codes.InvalidArgument, "invalid request"),
			expectedStatus:   status.New(codes.InvalidArgument, "invalid request"),
			expectedResponse: []byte(`{"error":{"code":3,"message":"invalid request"}}`),
		},
		{
			name:             "Error with details",
			err:              quotaExceeded("google.rpc.ErrorInfo").Err(),
			expectedStatus:   quotaExceeded("google.rpc.ErrorInfo"),
			expectedResponse: []byte(`{"error":{"code":8,"message":"quota exceeded","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo"}]}}`),
		},
		{
			name:             "Error with details of an unknown type",
			err:              quotaExceeded("example.Unknown").Err(),
			expectedStatus:   quotaExceeded("example.Unknown"),
			expectedResponse: []byte(`{"error":{"code":8,"message":"quota exceeded"}}`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", "/", nil)

			mux := runtime.NewServeMux(runtime.WithStreamErrorHandler(
				runtime.DefaultStreamErrorHandler,
			))

			marshaler := &runtime.JSONPb{}

			runtime.HTTPStreamError(ctx, mux, marshaler, w, r, tc.err)

			if w.Code != http.StatusOK {
				t.Errorf("Expected status code %d, got %d", http.StatusOK, w.Code)
			}

			if !proto.Equal(status.Convert(tc.err).Proto(), tc.expectedStatus.Proto()) {
				t.Errorf("Expected status %v, got %v", tc.expectedStatus, status.Convert(tc.err))
			}

			if !bytes.Equal(w.Body.Bytes(), tc.expectedResponse) {
				t.Errorf("Expected response %s, got %s", tc.expectedResponse, w.Body.Bytes())
			}
		})
	}
}

// marshalerFailingOn wraps a Marshaler and fails for the values failOn reports,
// standing in for the real case: a status whose details carry an Any whose type
// the binary does not link, which protojson cannot resolve.
type marshalerFailingOn struct {
	runtime.Marshaler
	failOn func(v interface{}) bool
}

func (m marshalerFailingOn) Marshal(v interface{}) ([]byte, error) {
	if m.failOn(v) {
		return nil, errors.New(`proto: google.protobuf.Any: unable to resolve "type.googleapis.com/google.rpc.ErrorInfo": not found`)
	}
	return m.Marshaler.Marshal(v)
}

func hasDetails(v interface{}) bool {
	s, ok := v.(*statuspb.Status)
	return ok && len(s.GetDetails()) > 0
}

func TestDefaultHTTPErrorHandlerKeepsStatusWhenDetailsCannotMarshal(t *testing.T) {
	// A detail the gateway binary cannot resolve must not turn a status the
	// client can act on into one it cannot: report the code and the message,
	// and drop only the details.
	err, derr := status.New(codes.PermissionDenied, "account suspended").WithDetails(&errdetails.ErrorInfo{Reason: "SUSPENDED"})
	if derr != nil {
		t.Fatalf("status.WithDetails() failed with %v; want success", derr)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	m := marshalerFailingOn{Marshaler: &runtime.JSONPb{}, failOn: hasDetails}
	runtime.HTTPError(context.Background(), runtime.NewServeMux(), m, w, r, err.Err())

	if got, want := w.Code, http.StatusForbidden; got != want {
		t.Errorf("runtime.HTTPError(...) wrote status %d; want %d", got, want)
	}
	var got statuspb.Status
	if uerr := (&runtime.JSONPb{}).Unmarshal(w.Body.Bytes(), &got); uerr != nil {
		t.Fatalf("unmarshalling the body %q failed with %v; want success", w.Body.String(), uerr)
	}
	if want := int32(codes.PermissionDenied); got.GetCode() != want {
		t.Errorf("runtime.HTTPError(...) wrote code %d; want %d", got.GetCode(), want)
	}
	if want := "account suspended"; got.GetMessage() != want {
		t.Errorf("runtime.HTTPError(...) wrote message %q; want %q", got.GetMessage(), want)
	}
	if len(got.GetDetails()) != 0 {
		t.Errorf("runtime.HTTPError(...) wrote %d details; want none", len(got.GetDetails()))
	}
}

func TestDefaultHTTPErrorHandlerKeepsStatusWhenNothingCanMarshal(t *testing.T) {
	// Even where no body can be built, the status still reports what the
	// backend said rather than a 500 the client would retry.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	m := marshalerFailingOn{Marshaler: &runtime.JSONPb{}, failOn: func(interface{}) bool { return true }}
	runtime.HTTPError(context.Background(), runtime.NewServeMux(), m, w, r, status.Error(codes.NotFound, "no such thing"))

	if got, want := w.Code, http.StatusNotFound; got != want {
		t.Errorf("runtime.HTTPError(...) wrote status %d; want %d", got, want)
	}
	if got := w.Body.String(); !strings.Contains(got, "failed to marshal error message") {
		t.Errorf("runtime.HTTPError(...) wrote body %q; want the fallback message", got)
	}
}

func TestDefaultHTTPErrorHandlerMarshalFailureKeepsCustomStatus(t *testing.T) {
	// A status set through WithRoutingErrorHandler still wins.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	m := marshalerFailingOn{Marshaler: &runtime.JSONPb{}, failOn: func(interface{}) bool { return true }}
	err := runtime.HTTPStatusError{HTTPStatus: http.StatusTeapot, Err: status.Error(codes.NotFound, "no such thing")}
	runtime.HTTPError(context.Background(), runtime.NewServeMux(), m, w, r, &err)

	if got, want := w.Code, http.StatusTeapot; got != want {
		t.Errorf("runtime.HTTPError(...) wrote status %d; want %d", got, want)
	}
}
