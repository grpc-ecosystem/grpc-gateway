package runtime

import (
	"errors"
	"mime"
	"net/http"
	"strings"
	"unicode"

	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/encoding/protojson"
)

// MIMEWildcard is the fallback MIME type used for requests which do not match
// a registered MIME type.
const (
	MIMEWildcard   = "*"
	MIMEUrlEncoded = "application/x-www-form-urlencoded"
)

var (
	acceptHeader      = http.CanonicalHeaderKey("Accept")
	contentTypeHeader = http.CanonicalHeaderKey("Content-Type")

	defaultJsonPbMarshaler = &JSONPb{
		MarshalOptions: protojson.MarshalOptions{
			EmitUnpopulated: true,
		},
		UnmarshalOptions: protojson.UnmarshalOptions{
			DiscardUnknown: true,
		},
	}

	defaultMarshaler = &HTTPBodyMarshaler{
		Marshaler: defaultJsonPbMarshaler,
	}

	urlEncodedMarshaler = &UrlEncodeMarshal{
		Marshaler: defaultJsonPbMarshaler,
	}
)

// MarshalerForRequest returns the inbound/outbound marshalers for this request.
// It checks the registry on the ServeMux for the MIME type set by the Content-Type header.
// If it isn't set (or the request Content-Type is empty), checks for "*".
// If there are multiple Content-Type headers set, choose the first one that it can
// exactly match in the registry.
// Otherwise, it follows the above logic for "*"/InboundMarshaler/OutboundMarshaler.
func MarshalerForRequest(mux *ServeMux, r *http.Request) (inbound Marshaler, outbound Marshaler) {
	for _, acceptVal := range r.Header[acceptHeader] {
		if m, ok := mux.marshalers.mimeMap[acceptVal]; ok {
			outbound = m
			break
		}
	}

	for _, contentTypeVal := range r.Header[contentTypeHeader] {
		// A header that is already exactly a registered media type -- "application/json",
		// which is what clients send -- needs no parsing. mime.ParseMediaType allocates a
		// parameter map even when the value carries no parameters, and it would return this
		// value unchanged, so the lookup below would be the same one.
		//
		// This is also what the Accept loop above already does: the registry is keyed by the
		// strings passed to WithMarshalerOption, and that loop matches the header value
		// against them directly.
		if m, ok := mux.marshalers.mimeMap[contentTypeVal]; ok {
			inbound = m
			break
		}
		contentType, err := parseMediaType(contentTypeVal)
		if err != nil {
			grpclog.Errorf("Failed to parse Content-Type %s: %v", contentTypeVal, err)
			continue
		}
		if m, ok := mux.marshalers.mimeMap[contentType]; ok {
			inbound = m
			break
		}
	}

	if inbound == nil {
		inbound = mux.marshalers.mimeMap[MIMEWildcard]
	}
	if outbound == nil {
		outbound = inbound
	}

	return inbound, outbound
}

// parseMediaType returns the media type of a Content-Type header value,
// lowercased and without its parameters. Like mime.ParseMediaType, it returns
// an error if the media type or a parameter is malformed.
//
// Only the part before the first semicolon is given to mime.ParseMediaType.
// The parameters are not used, and mime.ParseMediaType allocates many times
// the size of a header with a large number of them, which lets a client make
// the gateway spend memory out of proportion to the request. They are only
// checked for syntax here.
func parseMediaType(contentType string) (string, error) {
	base, params, _ := strings.Cut(contentType, ";")
	mediaType, _, err := mime.ParseMediaType(base)
	if err != nil {
		return "", err
	}
	if !validMediaTypeParams(params) {
		return "", mime.ErrInvalidMediaParameter
	}
	return mediaType, nil
}

// validMediaTypeParams reports whether params, the part of a media type after
// its first semicolon, is a list of well-formed parameters. A trailing
// semicolon is allowed.
func validMediaTypeParams(params string) bool {
	for {
		params = strings.TrimLeftFunc(params, unicode.IsSpace)
		if params == "" {
			return true
		}

		// attribute "=" value, where value is a token or a quoted-string.
		n := mediaTypeTokenLen(params)
		if n == 0 {
			return false
		}
		params = strings.TrimLeftFunc(params[n:], unicode.IsSpace)
		if !strings.HasPrefix(params, "=") {
			return false
		}
		params = strings.TrimLeftFunc(params[1:], unicode.IsSpace)
		if strings.HasPrefix(params, `"`) {
			n = mediaTypeQuotedStringLen(params)
		} else {
			n = mediaTypeTokenLen(params)
		}
		if n == 0 {
			return false
		}

		params = strings.TrimLeftFunc(params[n:], unicode.IsSpace)
		if params == "" {
			return true
		}
		if params[0] != ';' {
			return false
		}
		params = params[1:]
	}
}

// mediaTypeTokenLen returns the length of the RFC 2045 token at the start of s.
func mediaTypeTokenLen(s string) int {
	for i := 0; i < len(s); i++ {
		// A token is made of US-ASCII characters other than space,
		// control characters and tspecials.
		if c := s[i]; c <= ' ' || c >= 0x7f || strings.IndexByte(`()<>@,;:\"/[]?=`, c) >= 0 {
			return i
		}
	}
	return len(s)
}

// mediaTypeQuotedStringLen returns the length of the quoted-string at the
// start of s, including its quotes, or 0 if it is not terminated.
func mediaTypeQuotedStringLen(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			return i + 1
		case '\\':
			if i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
			}
		case '\r', '\n':
			return 0
		}
	}
	return 0
}

// marshalerRegistry is a mapping from MIME types to Marshalers.
type marshalerRegistry struct {
	mimeMap map[string]Marshaler
}

// add adds a marshaler for a case-sensitive MIME type string ("*" to match any
// MIME type).
func (m marshalerRegistry) add(mime string, marshaler Marshaler) error {
	if len(mime) == 0 {
		return errors.New("empty MIME type")
	}

	m.mimeMap[mime] = marshaler

	return nil
}

// makeMarshalerMIMERegistry returns a new registry of marshalers.
// It allows for a mapping of case-sensitive Content-Type MIME type string to runtime.Marshaler interfaces.
//
// For example, you could allow the client to specify the use of the runtime.JSONPb marshaler
// with an "application/jsonpb" Content-Type and the use of the runtime.JSONBuiltin marshaler
// with an "application/json" Content-Type.
// "*" can be used to match any Content-Type.
// This can be attached to a ServerMux with the marshaler option.
func makeMarshalerMIMERegistry() marshalerRegistry {
	return marshalerRegistry{
		mimeMap: map[string]Marshaler{
			MIMEWildcard:   defaultMarshaler,
			MIMEUrlEncoded: urlEncodedMarshaler,
		},
	}
}

// WithMarshalerOption returns a ServeMuxOption which associates inbound and outbound
// Marshalers to a MIME type in mux.
func WithMarshalerOption(mime string, marshaler Marshaler) ServeMuxOption {
	return func(mux *ServeMux) {
		if err := mux.marshalers.add(mime, marshaler); err != nil {
			panic(err)
		}
	}
}
