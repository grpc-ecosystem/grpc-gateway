package genopenapi

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
)

// extension is a single "x-*" OpenAPI specification extension: a key
// (already validated to start with "x-") paired with its already-marshaled
// JSON value. See processExtensions in annotations.go for how these are
// derived from a proto options extensions map.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#specification-extensions
type extension struct {
	key   string
	value json.RawMessage
}

// MarshalJSON renders the extension as a single-key JSON object, e.g.
// {"x-foo":"bar"}. It is a complete, valid JSON value on its own — even
// though marshalWithExtensions only ever uses it as a fragment, stripping
// the surrounding braces to splice multiple extensions inline as
// top-level siblings of a parent object's own fields (OpenAPI extensions
// are not nested under an "extensions" key in the rendered document).
func (e extension) MarshalJSON() ([]byte, error) {
	// The key is a plain Go string, already validated by processExtensions
	// to start with "x-", so quoting it is just wrapping it in double
	// quotes with any embedded quotes/backslashes/control characters
	// escaped — strconv.Quote does exactly that without going through the
	// full json.Marshal machinery (and its error return, which quoting a
	// string can never actually trigger).
	key := strconv.Quote(e.key)
	buf := make([]byte, 0, len(key)+len(e.value)+2)
	buf = append(buf, '{')
	buf = append(buf, key...)
	buf = append(buf, ':')
	buf = append(buf, e.value...)
	buf = append(buf, '}')
	return buf, nil
}

// marshalWithExtensions marshals v (typically a type-aliased copy of a
// struct so its own MarshalJSON is not re-entered) and splices the given
// extensions into the resulting JSON object as additional top-level
// "x-*" keys, using each extension's own MarshalJSON for the key/value
// encoding. extensions must already be sorted by key; processExtensions
// guarantees this.
//
// This avoids hand-maintaining a parallel struct definition per extension-
// bearing type: it marshals the real fields via the normal struct tags,
// then does a small amount of byte-level surgery to append the extension
// keys before the closing brace.
func marshalWithExtensions(v any, extensions []extension) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(extensions) == 0 {
		return data, nil
	}
	var buf bytes.Buffer
	buf.Write(data[:len(data)-1]) // drop the trailing '}'
	needsComma := len(data) > len("{}")
	for _, ext := range extensions {
		pair, err := ext.MarshalJSON()
		if err != nil {
			return nil, err
		}
		if needsComma {
			buf.WriteByte(',')
		}
		needsComma = true
		buf.Write(pair[1 : len(pair)-1]) // strip the extension's own '{' '}'
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// Document is the root OpenAPI 3.1.0 object.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#openapi-object
type Document struct {
	OpenAPI      string                `json:"openapi"`
	Info         *Info                 `json:"info"`
	Servers      []*Server             `json:"servers,omitempty"`
	Paths        *Paths                `json:"paths,omitempty"`
	Components   *Components           `json:"components,omitempty"`
	Security     []SecurityRequirement `json:"security,omitempty"`
	Tags         []*Tag                `json:"tags,omitempty"`
	ExternalDocs *ExternalDocs         `json:"externalDocs,omitempty"`

	// Extensions holds "x-*" specification extensions set via the
	// openapiv3_document annotation. Rendered inline at the top level of
	// the document by MarshalJSON.
	Extensions []extension `json:"-"`
}

// MarshalJSON renders the document with any "x-*" extensions inlined at
// the top level, alongside the regular fields.
func (d *Document) MarshalJSON() ([]byte, error) {
	type alias Document
	return marshalWithExtensions((*alias)(d), d.Extensions)
}

// NewDocument returns a Document populated with the required fields.
func NewDocument(title, version string) *Document {
	return &Document{
		OpenAPI: "3.1.0",
		Info: &Info{
			Title:   title,
			Version: version,
		},
		Paths: NewPaths(),
		Components: &Components{
			Schemas: make(map[string]*SchemaOrRef),
		},
	}
}

// Info is metadata about the API.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#info-object
type Info struct {
	Title          string   `json:"title"`
	Summary        string   `json:"summary,omitempty"`
	Description    string   `json:"description,omitempty"`
	TermsOfService string   `json:"termsOfService,omitempty"`
	Contact        *Contact `json:"contact,omitempty"`
	License        *License `json:"license,omitempty"`
	Version        string   `json:"version"`

	// Extensions holds "x-*" specification extensions set via the
	// openapiv3_document annotation's info field. Rendered inline by
	// MarshalJSON.
	Extensions []extension `json:"-"`
}

// MarshalJSON renders the info object with any "x-*" extensions inlined
// alongside the regular fields.
func (i *Info) MarshalJSON() ([]byte, error) {
	type alias Info
	return marshalWithExtensions((*alias)(i), i.Extensions)
}

// Contact is the API contact info.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#contact-object
type Contact struct {
	Name  string `json:"name,omitempty"`
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

// License is the API license info. In 3.1.0 identifier and url are mutually
// exclusive; this generator does not enforce that — set whichever is correct.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#license-object
type License struct {
	Name       string `json:"name"`
	Identifier string `json:"identifier,omitempty"`
	URL        string `json:"url,omitempty"`
}

// Server represents an API server.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#server-object
type Server struct {
	URL         string                     `json:"url"`
	Description string                     `json:"description,omitempty"`
	Variables   map[string]*ServerVariable `json:"variables,omitempty"`
}

// ServerVariable is a server URL template variable.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#server-variable-object
type ServerVariable struct {
	Enum        []string `json:"enum,omitempty"`
	Default     string   `json:"default"`
	Description string   `json:"description,omitempty"`
}

// Paths is an insertion-ordered map from URL template to PathItem. The
// ordering is exposed via a custom JSON marshaler so the generated output
// preserves RPC declaration order.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#paths-object
type Paths struct {
	items map[string]*PathItem
	order []string
}

// NewPaths constructs an empty Paths.
func NewPaths() *Paths {
	return &Paths{items: make(map[string]*PathItem)}
}

// Set inserts or replaces a PathItem at the given URL template.
func (p *Paths) Set(path string, item *PathItem) {
	if _, ok := p.items[path]; !ok {
		p.order = append(p.order, path)
	}
	p.items[path] = item
}

// Get retrieves a PathItem. The boolean is false if no item exists at path.
func (p *Paths) Get(path string) (*PathItem, bool) {
	if p == nil {
		return nil, false
	}
	item, ok := p.items[path]
	return item, ok
}

// Len reports how many paths are stored.
func (p *Paths) Len() int {
	if p == nil {
		return 0
	}
	return len(p.items)
}

// MarshalJSON serializes paths in insertion order.
func (p *Paths) MarshalJSON() ([]byte, error) {
	if p == nil || len(p.items) == 0 {
		return []byte("{}"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, path := range p.order {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(path)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		val, err := json.Marshal(p.items[path])
		if err != nil {
			return nil, err
		}
		buf.Write(val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// PathItem describes the operations available on a single URL template.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#path-item-object
type PathItem struct {
	Summary     string          `json:"summary,omitempty"`
	Description string          `json:"description,omitempty"`
	Get         *Operation      `json:"get,omitempty"`
	Put         *Operation      `json:"put,omitempty"`
	Post        *Operation      `json:"post,omitempty"`
	Delete      *Operation      `json:"delete,omitempty"`
	Options     *Operation      `json:"options,omitempty"`
	Head        *Operation      `json:"head,omitempty"`
	Patch       *Operation      `json:"patch,omitempty"`
	Trace       *Operation      `json:"trace,omitempty"`
	Servers     []*Server       `json:"servers,omitempty"`
	Parameters  []*ParameterRef `json:"parameters,omitempty"`
}

// SetOperation places op under the slot for the given HTTP method.
func (p *PathItem) SetOperation(method string, op *Operation) {
	switch method {
	case http.MethodGet:
		p.Get = op
	case http.MethodPut:
		p.Put = op
	case http.MethodPost:
		p.Post = op
	case http.MethodDelete:
		p.Delete = op
	case http.MethodOptions:
		p.Options = op
	case http.MethodHead:
		p.Head = op
	case http.MethodPatch:
		p.Patch = op
	case http.MethodTrace:
		p.Trace = op
	}
}

// Operation returns the operation in the slot for the given HTTP method,
// or nil if the slot is empty.
func (p *PathItem) Operation(method string) *Operation {
	switch method {
	case http.MethodGet:
		return p.Get
	case http.MethodPut:
		return p.Put
	case http.MethodPost:
		return p.Post
	case http.MethodDelete:
		return p.Delete
	case http.MethodOptions:
		return p.Options
	case http.MethodHead:
		return p.Head
	case http.MethodPatch:
		return p.Patch
	case http.MethodTrace:
		return p.Trace
	}
	return nil
}

// isPathItemMethod reports whether a PathItem has an operation slot for the
// given HTTP method. OpenAPI 3.1 cannot describe any other method, such as a
// custom HttpRule kind like "REPORT".
//
// The match is case-sensitive, like HTTP methods themselves (RFC 9110,
// section 9.1). The gateway only serves a custom kind for requests whose
// method matches it exactly, so a kind like "get" is not a GET operation.
func isPathItemMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPut, http.MethodPost, http.MethodDelete,
		http.MethodOptions, http.MethodHead, http.MethodPatch, http.MethodTrace:
		return true
	}
	return false
}

// Operation describes a single API operation on a path.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#operation-object
type Operation struct {
	Tags         []string                `json:"tags,omitempty"`
	Summary      string                  `json:"summary,omitempty"`
	Description  string                  `json:"description,omitempty"`
	ExternalDocs *ExternalDocs           `json:"externalDocs,omitempty"`
	OperationID  string                  `json:"operationId,omitempty"`
	Parameters   []*ParameterRef         `json:"parameters,omitempty"`
	RequestBody  *RequestBodyRef         `json:"requestBody,omitempty"`
	Responses    *Responses              `json:"responses,omitempty"`
	Callbacks    map[string]*CallbackRef `json:"callbacks,omitempty"`
	Deprecated   bool                    `json:"deprecated,omitempty"`
	Security     []SecurityRequirement   `json:"security,omitempty"`
	Servers      []*Server               `json:"servers,omitempty"`

	// Extensions holds "x-*" specification extensions set via the
	// openapiv3_operation annotation. Rendered inline by MarshalJSON.
	Extensions []extension `json:"-"`
}

// MarshalJSON renders the operation with any "x-*" extensions inlined
// alongside the regular fields.
func (o *Operation) MarshalJSON() ([]byte, error) {
	type alias Operation
	return marshalWithExtensions((*alias)(o), o.Extensions)
}

// Parameter describes one operation parameter.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#parameter-object
type Parameter struct {
	Name        string                 `json:"name"`
	In          string                 `json:"in"`
	Description string                 `json:"description,omitempty"`
	Required    bool                   `json:"required,omitempty"`
	Deprecated  bool                   `json:"deprecated,omitempty"`
	Schema      *SchemaOrRef           `json:"schema,omitempty"`
	Example     any                    `json:"example,omitempty"`
	Examples    map[string]*ExampleRef `json:"examples,omitempty"`
}

// Example is a named example of a parameter or header value.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#example-object
type Example struct {
	Summary       string `json:"summary,omitempty"`
	Description   string `json:"description,omitempty"`
	Value         any    `json:"value,omitempty"`
	ExternalValue string `json:"externalValue,omitempty"`
}

// ExampleRef is either an inline Example or a $ref to a component example.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type ExampleRef struct {
	Ref   string
	Value *Example
}

// MarshalJSON dispatches between $ref and inline value.
func (e *ExampleRef) MarshalJSON() ([]byte, error) {
	if e == nil {
		return []byte("null"), nil
	}
	if e.Ref != "" {
		return json.Marshal(map[string]string{"$ref": e.Ref})
	}
	return json.Marshal(e.Value)
}

// ParameterRef is either an inline Parameter or a $ref to a component
// parameter.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type ParameterRef struct {
	Ref   string
	Value *Parameter
}

// MarshalJSON dispatches to either {"$ref": ...} or the inline value.
func (p *ParameterRef) MarshalJSON() ([]byte, error) {
	if p == nil {
		return []byte("null"), nil
	}
	if p.Ref != "" {
		return json.Marshal(map[string]string{"$ref": p.Ref})
	}
	return json.Marshal(p.Value)
}

// RequestBody describes a single request body.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#request-body-object
type RequestBody struct {
	Description string                `json:"description,omitempty"`
	Content     map[string]*MediaType `json:"content"`
	Required    bool                  `json:"required,omitempty"`
}

// RequestBodyRef is either an inline body or a reference.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type RequestBodyRef struct {
	Ref   string
	Value *RequestBody
}

// MarshalJSON dispatches between $ref and inline value.
func (r *RequestBodyRef) MarshalJSON() ([]byte, error) {
	if r == nil {
		return []byte("null"), nil
	}
	if r.Ref != "" {
		return json.Marshal(map[string]string{"$ref": r.Ref})
	}
	return json.Marshal(r.Value)
}

// MediaType describes one media-type entry under content.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#media-type-object
type MediaType struct {
	Schema  *SchemaOrRef `json:"schema,omitempty"`
	Example any          `json:"example,omitempty"`
}

// Responses is the responses map. It is encoded with "default" first, then
// status codes in lexicographic order.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#responses-object
type Responses struct {
	Default *ResponseRef
	Codes   map[string]*ResponseRef
}

// NewResponses constructs an empty Responses container.
func NewResponses() *Responses {
	return &Responses{Codes: make(map[string]*ResponseRef)}
}

// MarshalJSON serializes responses with default first, then sorted codes.
func (r *Responses) MarshalJSON() ([]byte, error) {
	if r == nil {
		return []byte("{}"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	if r.Default != nil {
		buf.WriteString(`"default":`)
		data, err := json.Marshal(r.Default)
		if err != nil {
			return nil, err
		}
		buf.Write(data)
		first = false
	}
	codes := make([]string, 0, len(r.Codes))
	for c := range r.Codes {
		codes = append(codes, c)
	}
	sort.Strings(codes)
	for _, c := range codes {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		key, err := json.Marshal(c)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		data, err := json.Marshal(r.Codes[c])
		if err != nil {
			return nil, err
		}
		buf.Write(data)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// Response describes one response from an operation.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#response-object
type Response struct {
	Description string                `json:"description"`
	Headers     map[string]*HeaderRef `json:"headers,omitempty"`
	Content     map[string]*MediaType `json:"content,omitempty"`
	Links       map[string]*LinkRef   `json:"links,omitempty"`
}

// NewResponse constructs a Response with the required description set.
func NewResponse(description string) *Response {
	return &Response{Description: description}
}

// WithJSONSchema attaches a JSON content media type with the given schema.
func (r *Response) WithJSONSchema(schema *SchemaOrRef) *Response {
	if r.Content == nil {
		r.Content = make(map[string]*MediaType)
	}
	r.Content["application/json"] = &MediaType{Schema: schema}
	return r
}

// ResponseRef is either an inline Response or a reference.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type ResponseRef struct {
	Ref   string
	Value *Response
}

// MarshalJSON dispatches between $ref and inline value.
func (r *ResponseRef) MarshalJSON() ([]byte, error) {
	if r == nil {
		return []byte("null"), nil
	}
	if r.Ref != "" {
		return json.Marshal(map[string]string{"$ref": r.Ref})
	}
	return json.Marshal(r.Value)
}

// Link describes an operation a client can call next using values from a
// response.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#link-object
type Link struct {
	OperationID string            `json:"operationId,omitempty"`
	Parameters  map[string]string `json:"parameters,omitempty"`
	RequestBody string            `json:"requestBody,omitempty"`
	Description string            `json:"description,omitempty"`
}

// LinkRef is either an inline Link or a $ref to a component link.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type LinkRef struct {
	Ref   string
	Value *Link
}

// MarshalJSON dispatches between $ref and inline value.
func (l *LinkRef) MarshalJSON() ([]byte, error) {
	if l == nil {
		return []byte("null"), nil
	}
	if l.Ref != "" {
		return json.Marshal(map[string]string{"$ref": l.Ref})
	}
	return json.Marshal(l.Value)
}

// Header is a response header description (a Parameter without name/in).
//
// Spec: https://spec.openapis.org/oas/v3.1.0#header-object
type Header struct {
	Description string                 `json:"description,omitempty"`
	Required    bool                   `json:"required,omitempty"`
	Deprecated  bool                   `json:"deprecated,omitempty"`
	Schema      *SchemaOrRef           `json:"schema,omitempty"`
	Examples    map[string]*ExampleRef `json:"examples,omitempty"`
}

// HeaderRef is either an inline Header or a $ref to a component header.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type HeaderRef struct {
	Ref   string
	Value *Header
}

// MarshalJSON dispatches between $ref and inline value.
func (h *HeaderRef) MarshalJSON() ([]byte, error) {
	if h == nil {
		return []byte("null"), nil
	}
	if h.Ref != "" {
		return json.Marshal(map[string]string{"$ref": h.Ref})
	}
	return json.Marshal(h.Value)
}

// SchemaType is JSON Schema's type field. In 3.1.0 it can be a string ("foo")
// or an array of strings (["foo","null"]) for nullable types. We use a slice
// internally; MarshalJSON collapses single-element slices to a string.
//
// Spec: https://json-schema.org/draft/2020-12/json-schema-validation#name-type
type SchemaType []string

// MarshalJSON outputs a single string when len==1, an array otherwise.
func (t SchemaType) MarshalJSON() ([]byte, error) {
	if len(t) == 0 {
		return []byte("null"), nil
	}
	if len(t) == 1 {
		return json.Marshal(t[0])
	}
	return json.Marshal([]string(t))
}

// Schema is a JSON Schema 2020-12 object as used by OpenAPI 3.1.0.
//
// Only the fields the generator actually emits today are defined.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#schema-object
// Underlying dialect: https://json-schema.org/draft/2020-12/json-schema-core
type Schema struct {
	Type   SchemaType `json:"type,omitempty"`
	Format string     `json:"format,omitempty"`

	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`

	Default  any   `json:"default,omitempty"`
	Examples []any `json:"examples,omitempty"`
	Enum     []any `json:"enum,omitempty"`

	// Numeric and string validation. Pointers keep an explicit 0.
	MultipleOf       *float64 `json:"multipleOf,omitempty"`
	Maximum          *float64 `json:"maximum,omitempty"`
	ExclusiveMaximum *float64 `json:"exclusiveMaximum,omitempty"`
	Minimum          *float64 `json:"minimum,omitempty"`
	ExclusiveMinimum *float64 `json:"exclusiveMinimum,omitempty"`
	MaxLength        *uint64  `json:"maxLength,omitempty"`
	MinLength        *uint64  `json:"minLength,omitempty"`
	Pattern          string   `json:"pattern,omitempty"`

	// Object validation
	Properties           map[string]*SchemaOrRef `json:"properties,omitempty"`
	Required             []string                `json:"required,omitempty"`
	AdditionalProperties *AdditionalProperties   `json:"additionalProperties,omitempty"`

	// Array validation
	Items       *SchemaOrRef `json:"items,omitempty"`
	MaxItems    *uint64      `json:"maxItems,omitempty"`
	MinItems    *uint64      `json:"minItems,omitempty"`
	UniqueItems bool         `json:"uniqueItems,omitempty"`

	// Composition
	AllOf []*SchemaOrRef `json:"allOf,omitempty"`
	OneOf []*SchemaOrRef `json:"oneOf,omitempty"`
	AnyOf []*SchemaOrRef `json:"anyOf,omitempty"`
	Not   *SchemaOrRef   `json:"not,omitempty"`

	// Access / status
	ReadOnly   bool `json:"readOnly,omitempty"`
	WriteOnly  bool `json:"writeOnly,omitempty"`
	Deprecated bool `json:"deprecated,omitempty"`

	// Extensions holds "x-*" specification extensions set via an
	// openapiv3_schema or openapiv3_field annotation. Rendered inline by
	// MarshalJSON.
	Extensions []extension `json:"-"`
}

// MarshalJSON renders the schema with any "x-*" extensions inlined
// alongside the regular fields.
func (s *Schema) MarshalJSON() ([]byte, error) {
	type alias Schema
	return marshalWithExtensions((*alias)(s), s.Extensions)
}

// AdditionalProperties is the union of a boolean and a schema. JSON Schema
// 2020-12 distinguishes "no additional properties" (false) from "any
// additional properties" (true) from "additional properties matching X".
//
// Spec: https://json-schema.org/draft/2020-12/json-schema-core#name-additionalproperties
type AdditionalProperties struct {
	Bool   *bool
	Schema *SchemaOrRef
}

// MarshalJSON outputs either a boolean or a schema, never both.
func (a *AdditionalProperties) MarshalJSON() ([]byte, error) {
	if a == nil {
		return []byte("null"), nil
	}
	if a.Schema != nil {
		return json.Marshal(a.Schema)
	}
	if a.Bool != nil {
		return json.Marshal(*a.Bool)
	}
	return []byte("null"), nil
}

// SchemaOrRef is either an inline Schema or a $ref. In 3.1.0 a $ref may
// carry sibling description / summary properties; this is the simplest path
// for attaching documentation to a referenced schema, and is preferred over
// allOf wrapping when only documentation is needed.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type SchemaOrRef struct {
	Ref         string
	Summary     string
	Description string
	Value       *Schema
}

// MarshalJSON outputs a $ref (with optional siblings) or the inline schema.
func (s *SchemaOrRef) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("null"), nil
	}
	if s.Ref != "" {
		out := map[string]string{"$ref": s.Ref}
		if s.Summary != "" {
			out["summary"] = s.Summary
		}
		if s.Description != "" {
			out["description"] = s.Description
		}
		return json.Marshal(out)
	}
	return json.Marshal(s.Value)
}

// NewSchemaRef returns a SchemaOrRef pointing at #/components/schemas/<name>.
func NewSchemaRef(name string) *SchemaOrRef {
	return &SchemaOrRef{Ref: "#/components/schemas/" + name}
}

// Callback maps the runtime expression of each callback URL to the path
// item describing the requests sent to it.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#callback-object
type Callback map[string]*PathItem

// CallbackRef is either an inline Callback or a $ref to a component
// callback.
//
// Spec (reference form): https://spec.openapis.org/oas/v3.1.0#reference-object
type CallbackRef struct {
	Ref   string
	Value Callback
}

// MarshalJSON dispatches between $ref and inline value.
func (c *CallbackRef) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte("null"), nil
	}
	if c.Ref != "" {
		return json.Marshal(map[string]string{"$ref": c.Ref})
	}
	return json.Marshal(c.Value)
}

// Components is the components/* section. Schemas are built from the proto
// types; responses, parameters, examples, request bodies, headers, security
// schemes, links and callbacks come from the document annotation.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#components-object
type Components struct {
	Schemas         map[string]*SchemaOrRef    `json:"-"`
	Responses       map[string]*Response       `json:"-"`
	Parameters      map[string]*Parameter      `json:"-"`
	Examples        map[string]*Example        `json:"-"`
	RequestBodies   map[string]*RequestBody    `json:"-"`
	Headers         map[string]*Header         `json:"-"`
	SecuritySchemes map[string]*SecurityScheme `json:"-"`
	Links           map[string]*Link           `json:"-"`
	Callbacks       map[string]Callback        `json:"-"`
}

// Empty reports whether the components section has no content to emit.
func (c *Components) Empty() bool {
	return c == nil || (len(c.Schemas) == 0 && len(c.Responses) == 0 && len(c.Parameters) == 0 && len(c.Examples) == 0 && len(c.RequestBodies) == 0 && len(c.Headers) == 0 && len(c.SecuritySchemes) == 0 && len(c.Links) == 0 && len(c.Callbacks) == 0)
}

// MarshalJSON emits components sub-maps with keys in lexicographic order so
// the whole document is byte-stable across runs.
func (c *Components) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	if err := writeSortedKeys(&buf, &first, "schemas", c.Schemas); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "responses", c.Responses); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "parameters", c.Parameters); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "examples", c.Examples); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "requestBodies", c.RequestBodies); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "headers", c.Headers); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "securitySchemes", c.SecuritySchemes); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "links", c.Links); err != nil {
		return nil, err
	}
	if err := writeSortedKeys(&buf, &first, "callbacks", c.Callbacks); err != nil {
		return nil, err
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// writeSortedKeys emits a `"field":{...}` JSON object into buf with the
// entries of m sorted by key. It writes a leading comma when *first is
// false, then sets *first to false. If m is empty, nothing is written and
// *first is unchanged — callers can chain calls without tracking emptiness
// themselves.
func writeSortedKeys[V any](buf *bytes.Buffer, first *bool, field string, m map[string]V) error {
	if len(m) == 0 {
		return nil
	}
	if !*first {
		buf.WriteByte(',')
	}
	*first = false
	buf.WriteByte('"')
	buf.WriteString(field)
	buf.WriteString(`":{`)
	for i, k := range slices.Sorted(maps.Keys(m)) {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return err
		}
		buf.Write(key)
		buf.WriteByte(':')
		data, err := json.Marshal(m[k])
		if err != nil {
			return err
		}
		buf.Write(data)
	}
	buf.WriteByte('}')
	return nil
}

// SecurityScheme defines an authentication mechanism.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#security-scheme-object
type SecurityScheme struct {
	Type             string      `json:"type"`
	Description      string      `json:"description,omitempty"`
	Name             string      `json:"name,omitempty"`
	In               string      `json:"in,omitempty"`
	Scheme           string      `json:"scheme,omitempty"`
	BearerFormat     string      `json:"bearerFormat,omitempty"`
	Flows            *OAuthFlows `json:"flows,omitempty"`
	OpenIDConnectURL string      `json:"openIdConnectUrl,omitempty"`
}

// OAuthFlows declares the OAuth2 flows supported by a security scheme.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#oauth-flows-object
type OAuthFlows struct {
	Implicit          *OAuthFlow `json:"implicit,omitempty"`
	Password          *OAuthFlow `json:"password,omitempty"`
	ClientCredentials *OAuthFlow `json:"clientCredentials,omitempty"`
	AuthorizationCode *OAuthFlow `json:"authorizationCode,omitempty"`
}

// OAuthFlow describes one OAuth2 flow. Per spec, scopes is required, even
// when empty (output as {}); the missing omitempty here is deliberate.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#oauth-flow-object
type OAuthFlow struct {
	AuthorizationURL string            `json:"authorizationUrl,omitempty"`
	TokenURL         string            `json:"tokenUrl,omitempty"`
	RefreshURL       string            `json:"refreshUrl,omitempty"`
	Scopes           map[string]string `json:"scopes"`
}

// SecurityRequirement is a map of scheme name to required scopes.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#security-requirement-object
type SecurityRequirement map[string][]string

// Tag is metadata for a top-level tag in the document.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#tag-object
type Tag struct {
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	ExternalDocs *ExternalDocs `json:"externalDocs,omitempty"`

	// Extensions holds "x-*" specification extensions set via the
	// openapiv3_document annotation's tags field or the openapiv3_tag
	// annotation. Rendered inline by MarshalJSON.
	Extensions []extension `json:"-"`
}

// MarshalJSON renders the tag with any "x-*" extensions inlined alongside
// the regular fields.
func (t *Tag) MarshalJSON() ([]byte, error) {
	type alias Tag
	return marshalWithExtensions((*alias)(t), t.Extensions)
}

// ExternalDocs is a link to external documentation.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#external-documentation-object
type ExternalDocs struct {
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
}
